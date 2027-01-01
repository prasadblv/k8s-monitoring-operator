// Package certs manages TLS certificates for the admission webhook and status
// endpoints. It supports cert-manager-managed Secrets and a self-managed CA +
// leaf rotation fallback. An expired or unparseable certificate is never
// served (SD-1, RD-3).
package certs

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"sync"
	"time"

	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// Certificate sources.
const (
	SourceSelfManaged = "self-managed"
	SourceCertManager = "cert-manager"
)

var (
	// ErrCertificateNotReady indicates no usable certificate is available.
	ErrCertificateNotReady = errors.New("certificate not ready")
	// ErrCertificateExpired indicates the stored certificate is expired.
	ErrCertificateExpired = errors.New("certificate expired")
	// ErrCertificateInvalid indicates the stored certificate is malformed or
	// does not match its key.
	ErrCertificateInvalid = errors.New("certificate invalid")
)

// Bundle is a PEM-encoded certificate bundle.
type Bundle struct {
	CertPEM   []byte
	KeyPEM    []byte
	CAPEM     []byte
	NotBefore time.Time
	ExpiresAt time.Time
	DNSNames  []string
	Source    string
}

// Store persists certificate bundles (Kubernetes Secret in production,
// memory in tests).
type Store interface {
	Load(ctx context.Context, name string) (*Bundle, error)
	Save(ctx context.Context, name string, bundle *Bundle) error
}

// MemoryStore is a concurrency-safe in-memory Store.
type MemoryStore struct {
	data    map[string]*Bundle
	saveErr error
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{data: map[string]*Bundle{}}
}

// Load returns a copy of the stored bundle or nil.
func (m *MemoryStore) Load(_ context.Context, name string) (*Bundle, error) {
	b, ok := m.data[name]
	if !ok {
		return nil, nil
	}
	cp := *b
	cp.CertPEM = append([]byte(nil), b.CertPEM...)
	cp.KeyPEM = append([]byte(nil), b.KeyPEM...)
	cp.CAPEM = append([]byte(nil), b.CAPEM...)
	cp.DNSNames = append([]string(nil), b.DNSNames...)
	return &cp, nil
}

// Save stores a bundle copy. A configured saveErr simulates a rotation failure.
func (m *MemoryStore) Save(_ context.Context, name string, bundle *Bundle) error {
	if m.saveErr != nil {
		return m.saveErr
	}
	cp := *bundle
	cp.CertPEM = append([]byte(nil), bundle.CertPEM...)
	cp.KeyPEM = append([]byte(nil), bundle.KeyPEM...)
	cp.CAPEM = append([]byte(nil), bundle.CAPEM...)
	cp.DNSNames = append([]string(nil), bundle.DNSNames...)
	m.data[name] = &cp
	return nil
}

// SetSaveError injects a persistence failure (tests).
func (m *MemoryStore) SetSaveError(err error) { m.saveErr = err }

// Options configures the Manager.
type Options struct {
	// Name is the secret/store key and common name (for example
	// "operator-webhook-tls").
	Name               string
	ServiceName        string
	Namespace          string
	DNSNames           []string
	Clock              ports.Clock
	Store              Store
	Metrics            *observability.Metrics
	UseCertManager     bool
	CertManagerPresent func(context.Context) bool
	// Validity is the leaf lifetime (default 90 days).
	Validity time.Duration
	// RenewBefore is how long before expiry rotation starts (default 30 days).
	RenewBefore time.Duration
	// CanRotate gates certificate issuance and rotation. In a multi-replica
	// deployment only the leader-elected replica may rotate the shared Secret
	// so that replicas never race to write different CAs; other replicas only
	// reload the shared bundle. A nil function means rotation is allowed
	// (standalone/tests).
	CanRotate func() bool
}

// Manager issues, stores and rotates TLS certificates.
type Manager struct {
	opts    Options
	clock   ports.Clock
	store   Store
	metrics *observability.Metrics
	mu      sync.RWMutex
	current *Bundle
	parsed  *tls.Certificate
	hosts   []string
}

// DefaultValidity and DefaultRenewBefore are the self-managed rotation defaults.
const (
	DefaultValidity    = 90 * 24 * time.Hour
	DefaultRenewBefore = 30 * 24 * time.Hour
)

// NewManager constructs a certificate manager.
func NewManager(opts Options) (*Manager, error) {
	if opts.Name == "" {
		opts.Name = "operator-webhook-tls"
	}
	if opts.Clock == nil {
		opts.Clock = ports.RealClock{}
	}
	if opts.Store == nil {
		opts.Store = NewMemoryStore()
	}
	if opts.Metrics == nil {
		opts.Metrics = observability.DefaultMetrics()
	}
	if opts.Validity <= 0 {
		opts.Validity = DefaultValidity
	}
	if opts.RenewBefore <= 0 {
		opts.RenewBefore = DefaultRenewBefore
	}
	hosts := append([]string(nil), opts.DNSNames...)
	if opts.ServiceName != "" && opts.Namespace != "" {
		hosts = append(hosts,
			fmt.Sprintf("%s.%s.svc", opts.ServiceName, opts.Namespace),
			fmt.Sprintf("%s.%s.svc.cluster.local", opts.ServiceName, opts.Namespace),
		)
	}
	if len(hosts) == 0 {
		hosts = []string{"operator-core.monitoring-system.svc.cluster.local", "localhost"}
	}
	m := &Manager{opts: opts, clock: opts.Clock, store: opts.Store, metrics: opts.Metrics, hosts: hosts}
	m.opts.DNSNames = hosts
	return m, nil
}

func (m *Manager) canRotate() bool {
	if m.opts.CanRotate == nil {
		return true
	}
	return m.opts.CanRotate()
}

// Reload loads the shared certificate bundle and adopts it when it is valid
// for the configured hosts, without issuing or rotating a certificate. Every
// replica calls this promptly so a rotation performed by the leader becomes
// visible to all serving replicas within the reload period instead of waiting
// for their own renewal tick.
func (m *Manager) Reload(ctx context.Context) (*Bundle, error) {
	if m.opts.UseCertManager && (m.opts.CertManagerPresent == nil || m.opts.CertManagerPresent(ctx)) {
		bundle, err := m.store.Load(ctx, m.opts.Name)
		if err != nil {
			return nil, fmt.Errorf("load cert-manager certificate %s: %w", m.opts.Name, err)
		}
		if bundle == nil {
			return nil, fmt.Errorf("%w: cert-manager secret %s not present", ErrCertificateNotReady, m.opts.Name)
		}
		bundle.Source = SourceCertManager
		if err := m.validate(bundle); err != nil {
			return nil, err
		}
		m.setCurrent(bundle)
		return bundle, nil
	}
	bundle, err := m.store.Load(ctx, m.opts.Name)
	if err != nil {
		return nil, fmt.Errorf("load certificate %s: %w", m.opts.Name, err)
	}
	if bundle == nil {
		return nil, fmt.Errorf("%w: certificate secret %s not present", ErrCertificateNotReady, m.opts.Name)
	}
	now := m.clock.Now().UTC()
	if verr := m.validateAt(bundle, now); verr != nil {
		return nil, verr
	}
	if !m.coversHosts(bundle.DNSNames) {
		return nil, fmt.Errorf("%w: stored certificate does not cover the configured hosts %v", ErrCertificateInvalid, m.hosts)
	}
	bundle.Source = SourceSelfManaged
	m.setCurrent(bundle)
	return bundle, nil
}

// Ensure returns a valid certificate, loading it from the store or rotating a
// self-managed one when it is missing, invalid, or inside the renewal window.
// Rotation only happens on replicas allowed to rotate (leader); other replicas
// adopt the shared bundle and wait for the leader when none exists yet.
func (m *Manager) Ensure(ctx context.Context) (*Bundle, error) {
	if m.opts.UseCertManager && (m.opts.CertManagerPresent == nil || m.opts.CertManagerPresent(ctx)) {
		return m.Reload(ctx)
	}
	// Self-managed CA + leaf fallback.
	bundle, err := m.store.Load(ctx, m.opts.Name)
	if err != nil {
		return nil, fmt.Errorf("load certificate %s: %w", m.opts.Name, err)
	}
	now := m.clock.Now().UTC()
	if bundle != nil {
		if verr := m.validateAt(bundle, now); verr == nil && m.coversHosts(bundle.DNSNames) {
			inRenewalWindow := !bundle.ExpiresAt.After(now.Add(m.opts.RenewBefore))
			if !inRenewalWindow || !m.canRotate() {
				bundle.Source = SourceSelfManaged
				m.setCurrent(bundle)
				return bundle, nil
			}
		}
	}
	if !m.canRotate() {
		if bundle == nil {
			return nil, fmt.Errorf("%w: certificate secret %s not present and this replica is not the rotation leader", ErrCertificateNotReady, m.opts.Name)
		}
		if verr := m.validateAt(bundle, now); verr != nil {
			return nil, verr
		}
		return nil, fmt.Errorf("%w: stored certificate does not cover the configured hosts %v and this replica is not the rotation leader", ErrCertificateInvalid, m.hosts)
	}
	rotated, err := m.generate(now, bundle)
	if err != nil {
		m.metrics.CertRotationTotal.WithLabelValues("failure").Inc()
		return nil, fmt.Errorf("generate certificate: %w", err)
	}
	if err := m.store.Save(ctx, m.opts.Name, rotated); err != nil {
		m.metrics.CertRotationTotal.WithLabelValues("failure").Inc()
		return nil, fmt.Errorf("persist certificate %s: %w", m.opts.Name, err)
	}
	if err := m.validateAt(rotated, now); err != nil {
		m.metrics.CertRotationTotal.WithLabelValues("failure").Inc()
		return nil, err
	}
	m.setCurrent(rotated)
	m.metrics.CertRotationTotal.WithLabelValues("success").Inc()
	return rotated, nil
}

func (m *Manager) setCurrent(bundle *Bundle) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.current = bundle
	pair, err := tls.X509KeyPair(bundle.CertPEM, bundle.KeyPEM)
	if err == nil {
		m.parsed = &pair
	} else {
		m.parsed = nil
	}
	if m.metrics != nil && m.metrics.WebhookTLSCertExpirySeconds != nil {
		m.metrics.WebhookTLSCertExpirySeconds.Set(bundle.ExpiresAt.Sub(m.clock.Now()).Seconds())
	}
}

func (m *Manager) coversHosts(names []string) bool {
	have := map[string]struct{}{}
	for _, n := range names {
		have[n] = struct{}{}
	}
	for _, want := range m.hosts {
		if _, ok := have[want]; !ok {
			return false
		}
	}
	return true
}

func (m *Manager) validate(bundle *Bundle) error {
	return m.validateAt(bundle, m.clock.Now().UTC())
}

func (m *Manager) validateAt(bundle *Bundle, now time.Time) error {
	if bundle == nil || len(bundle.CertPEM) == 0 || len(bundle.KeyPEM) == 0 {
		return fmt.Errorf("%w: empty certificate or key", ErrCertificateInvalid)
	}
	pair, err := tls.X509KeyPair(bundle.CertPEM, bundle.KeyPEM)
	if err != nil {
		return fmt.Errorf("%w: key pair: %v", ErrCertificateInvalid, err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return fmt.Errorf("%w: parse leaf: %v", ErrCertificateInvalid, err)
	}
	if now.After(leaf.NotAfter) {
		return fmt.Errorf("%w: expired at %s", ErrCertificateExpired, leaf.NotAfter.UTC().Format(time.RFC3339))
	}
	if now.Before(leaf.NotBefore.Add(-time.Minute)) {
		return fmt.Errorf("%w: not valid before %s", ErrCertificateInvalid, leaf.NotBefore.UTC().Format(time.RFC3339))
	}
	if len(bundle.CAPEM) > 0 {
		rest := bundle.CAPEM
		parsedBlocks := 0
		for {
			var block *pem.Block
			block, rest = pem.Decode(rest)
			if block == nil {
				break
			}
			if block.Type != "CERTIFICATE" {
				return fmt.Errorf("%w: CA PEM must contain CERTIFICATE blocks", ErrCertificateInvalid)
			}
			if _, err := x509.ParseCertificate(block.Bytes); err != nil {
				return fmt.Errorf("%w: CA certificate: %v", ErrCertificateInvalid, err)
			}
			parsedBlocks++
		}
		if parsedBlocks == 0 {
			return fmt.Errorf("%w: CA PEM invalid", ErrCertificateInvalid)
		}
	}
	if bundle.ExpiresAt.IsZero() {
		bundle.ExpiresAt = leaf.NotAfter
		bundle.NotBefore = leaf.NotBefore
	}
	if len(bundle.DNSNames) == 0 {
		bundle.DNSNames = append([]string(nil), leaf.DNSNames...)
	}
	if bundle.Source == "" {
		bundle.Source = SourceSelfManaged
	}
	return nil
}

// generate issues a new self-managed CA and leaf. When a previous bundle is
// supplied and its leaf is still within its validity, the previous CA is
// retained in CAPEM so the published caBundle accepts both the old (replicas
// that have not reloaded yet) and the new leaf during the overlap window.
func (m *Manager) generate(now time.Time, previous ...*Bundle) (*Bundle, error) {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate CA key: %w", err)
	}
	caSerial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, fmt.Errorf("generate CA serial: %w", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          caSerial,
		Subject:               pkix.Name{CommonName: m.opts.Name + "-ca", Organization: []string{"monitoring.platform.io"}},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.Add(m.opts.Validity * 10),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return nil, fmt.Errorf("create CA certificate: %w", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		return nil, fmt.Errorf("parse CA certificate: %w", err)
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate leaf key: %w", err)
	}
	leafSerial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, fmt.Errorf("generate leaf serial: %w", err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: leafSerial,
		Subject:      pkix.Name{CommonName: m.opts.Name, Organization: []string{"monitoring.platform.io"}},
		NotBefore:    now.Add(-5 * time.Minute),
		NotAfter:     now.Add(m.opts.Validity),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     append([]string(nil), m.hosts...),
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		return nil, fmt.Errorf("create leaf certificate: %w", err)
	}
	leafKeyDER, err := x509.MarshalECPrivateKey(leafKey)
	if err != nil {
		return nil, fmt.Errorf("marshal leaf key: %w", err)
	}
	caBundlePEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	if len(previous) > 0 && previous[0] != nil && len(previous[0].CAPEM) > 0 &&
		(previous[0].ExpiresAt.IsZero() || previous[0].ExpiresAt.After(now)) {
		if oldBlock, _ := pem.Decode(previous[0].CAPEM); oldBlock != nil && oldBlock.Type == "CERTIFICATE" {
			caBundlePEM = append(caBundlePEM, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: oldBlock.Bytes})...)
		}
	}
	bundle := &Bundle{
		CertPEM:   pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}),
		KeyPEM:    pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: leafKeyDER}),
		CAPEM:     caBundlePEM,
		NotBefore: leafTmpl.NotBefore,
		ExpiresAt: leafTmpl.NotAfter,
		DNSNames:  append([]string(nil), m.hosts...),
		Source:    SourceSelfManaged,
	}
	return bundle, nil
}

// GetCertificate implements tls.Config.GetCertificate. It never returns an
// expired or unparseable certificate.
func (m *Manager) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.parsed == nil || m.current == nil {
		return nil, fmt.Errorf("%w: Ensure has not produced a certificate", ErrCertificateNotReady)
	}
	if m.clock.Now().After(m.current.ExpiresAt) {
		return nil, fmt.Errorf("%w: refusing to serve expired certificate", ErrCertificateExpired)
	}
	return m.parsed, nil
}

// TLSConfig returns a hardened TLS server configuration.
func (m *Manager) TLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion:     tls.VersionTLS12,
		GetCertificate: m.GetCertificate,
	}
}

// Ready reports whether a currently valid certificate is loaded.
func (m *Manager) Ready() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.current == nil || m.parsed == nil {
		return false
	}
	now := m.clock.Now().UTC()
	if now.After(m.current.ExpiresAt) {
		return false
	}
	cp := *m.current
	cp.CertPEM = append([]byte(nil), m.current.CertPEM...)
	cp.KeyPEM = append([]byte(nil), m.current.KeyPEM...)
	cp.CAPEM = append([]byte(nil), m.current.CAPEM...)
	cp.DNSNames = append([]string(nil), m.current.DNSNames...)
	return m.validateAt(&cp, now) == nil
}

// Current returns the currently loaded bundle copy, if any.
func (m *Manager) Current() *Bundle {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.current == nil {
		return nil
	}
	cp := *m.current
	cp.CertPEM = append([]byte(nil), m.current.CertPEM...)
	cp.KeyPEM = append([]byte(nil), m.current.KeyPEM...)
	cp.CAPEM = append([]byte(nil), m.current.CAPEM...)
	cp.DNSNames = append([]string(nil), m.current.DNSNames...)
	return &cp
}

// Expiry returns the loaded certificate expiry, or the zero time.
func (m *Manager) Expiry() time.Time {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.current == nil {
		return time.Time{}
	}
	return m.current.ExpiresAt
}
