package certs

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
	"monitoring.platform.io/operator-core/internal/testutil"
)

func certTestMetrics() *observability.Metrics {
	return observability.NewMetrics(prometheus.NewRegistry())
}

func newTestManager(t *testing.T, store Store, clock ports.Clock, mutate func(*Options)) (*Manager, *observability.Metrics) {
	t.Helper()
	opts := Options{
		Name:        "operator-webhook-tls",
		ServiceName: "operator-core",
		Namespace:   "monitoring-system",
		Clock:       clock,
		Store:       store,
		Metrics:     certTestMetrics(),
	}
	if mutate != nil {
		mutate(&opts)
	}
	m, err := NewManager(opts)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	return m, opts.Metrics
}

func metricFloat(t *testing.T, m interface{ Write(*dto.Metric) error }) float64 {
	t.Helper()
	d := &dto.Metric{}
	if err := m.Write(d); err != nil {
		t.Fatalf("read metric: %v", err)
	}
	if d.Counter != nil {
		return d.Counter.GetValue()
	}
	if d.Gauge != nil {
		return d.Gauge.GetValue()
	}
	return 0
}

func TestEnsureGeneratesValidSelfManagedCertificate(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := ports.NewFakeClock(now)
	store := NewMemoryStore()
	m, metrics := newTestManager(t, store, clock, nil)
	bundle, err := m.Ensure(context.Background())
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if bundle.Source != SourceSelfManaged {
		t.Fatalf("source = %s, want self-managed", bundle.Source)
	}
	if !bundle.ExpiresAt.Equal(now.Add(DefaultValidity)) {
		t.Fatalf("expiry = %v, want %v", bundle.ExpiresAt, now.Add(DefaultValidity))
	}
	if !m.Ready() {
		t.Fatal("manager must be ready after Ensure")
	}
	if !strings.Contains(string(bundle.CertPEM), "BEGIN CERTIFICATE") || !strings.Contains(string(bundle.KeyPEM), "PRIVATE KEY") {
		t.Fatal("bundle must contain PEM certificate and key")
	}
	// DNS names include the service DNS names and localhost default.
	joined := strings.Join(bundle.DNSNames, ",")
	if !strings.Contains(joined, "operator-core.monitoring-system.svc") || !strings.Contains(joined, "operator-core.monitoring-system.svc.cluster.local") {
		t.Fatalf("unexpected DNS names: %v", bundle.DNSNames)
	}
	block, _ := pem.Decode(bundle.CertPEM)
	if block == nil {
		t.Fatal("leaf cert PEM invalid")
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("parse leaf: %v", err)
	}
	if leaf.IsCA {
		t.Fatal("leaf must not be a CA")
	}
	if err := leaf.VerifyHostname("operator-core.monitoring-system.svc.cluster.local"); err != nil {
		t.Fatalf("leaf does not cover service DNS: %v", err)
	}
	caBlock, _ := pem.Decode(bundle.CAPEM)
	if caBlock == nil {
		t.Fatal("CA PEM invalid")
	}
	ca, err := x509.ParseCertificate(caBlock.Bytes)
	if err != nil || !ca.IsCA {
		t.Fatalf("CA certificate invalid: %v", err)
	}
	// Stored in the store.
	stored, _ := store.Load(context.Background(), "operator-webhook-tls")
	if stored == nil || string(stored.CertPEM) != string(bundle.CertPEM) {
		t.Fatal("bundle not persisted")
	}
	if got := metricFloat(t, metrics.CertRotationTotal.WithLabelValues("success")); got != 1 {
		t.Fatalf("rotation success metric = %v, want 1", got)
	}
	if exp := metricFloat(t, metrics.WebhookTLSCertExpirySeconds); exp <= 0 || exp > DefaultValidity.Seconds()+1 {
		t.Fatalf("unexpected expiry gauge %v", exp)
	}
}

func TestEnsureReusesValidCertificateAndRotatesNearExpiry(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := ports.NewFakeClock(now)
	store := NewMemoryStore()
	m, metrics := newTestManager(t, store, clock, nil)
	first, err := m.Ensure(context.Background())
	if err != nil {
		t.Fatalf("first Ensure: %v", err)
	}
	clock.Advance(10 * 24 * time.Hour)
	second, err := m.Ensure(context.Background())
	if err != nil {
		t.Fatalf("second Ensure: %v", err)
	}
	if string(first.CertPEM) != string(second.CertPEM) {
		t.Fatal("valid certificate within renewal window must be reused")
	}
	if got := metricFloat(t, metrics.CertRotationTotal.WithLabelValues("success")); got != 1 {
		t.Fatalf("reuse must not count a rotation, got %v", got)
	}
	// Advance past expiry-renewBefore (60 days into 90-day lifetime).
	clock.Advance(55 * 24 * time.Hour)
	third, err := m.Ensure(context.Background())
	if err != nil {
		t.Fatalf("rotation Ensure: %v", err)
	}
	if string(first.CertPEM) == string(third.CertPEM) {
		t.Fatal("certificate inside renewal window must rotate")
	}
	if !third.ExpiresAt.Equal(clock.Now().Add(DefaultValidity)) {
		t.Fatalf("rotated certificate expiry wrong: %v", third.ExpiresAt)
	}
	if got := metricFloat(t, metrics.CertRotationTotal.WithLabelValues("success")); got != 2 {
		t.Fatalf("expected 2 successful rotations, got %v", got)
	}
}

func TestExpiredCertificateIsNeverServed(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := ports.NewFakeClock(now)
	store := NewMemoryStore()
	m, _ := newTestManager(t, store, clock, nil)
	if _, err := m.Ensure(context.Background()); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	clock.Advance(DefaultValidity + time.Hour)
	if m.Ready() {
		t.Fatal("expired certificate must not report ready")
	}
	if _, err := m.GetCertificate(&tls.ClientHelloInfo{}); !errors.Is(err, ErrCertificateExpired) {
		t.Fatalf("GetCertificate must refuse expired certificate, got %v", err)
	}
	if _, err := m.Ensure(context.Background()); err != nil {
		t.Fatalf("Ensure must rotate expired certificate: %v", err)
	}
	if !m.Ready() {
		t.Fatal("rotated certificate must be ready")
	}
	cert, err := m.GetCertificate(&tls.ClientHelloInfo{})
	if err != nil || cert == nil || len(cert.Certificate) == 0 {
		t.Fatalf("GetCertificate failed after rotation: %v", err)
	}
	cfg := m.TLSConfig()
	if cfg.MinVersion != tls.VersionTLS12 {
		t.Fatalf("TLS MinVersion = %x, want TLS 1.2", cfg.MinVersion)
	}
}

func TestEnsureBeforeInitialCall(t *testing.T) {
	m, _ := newTestManager(t, NewMemoryStore(), ports.NewFakeClock(time.Now()), nil)
	if m.Ready() {
		t.Fatal("fresh manager must not be ready")
	}
	if _, err := m.GetCertificate(&tls.ClientHelloInfo{}); !errors.Is(err, ErrCertificateNotReady) {
		t.Fatalf("expected ErrCertificateNotReady, got %v", err)
	}
	if m.Current() != nil || !m.Expiry().IsZero() {
		t.Fatal("fresh manager must have no current certificate")
	}
}

func TestEnsureRotatesInvalidStoredBundle(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	store := NewMemoryStore()
	_ = store.Save(context.Background(), "operator-webhook-tls", &Bundle{
		CertPEM: []byte("not a certificate"),
		KeyPEM:  []byte("not a key"),
	})
	m, _ := newTestManager(t, store, ports.NewFakeClock(now), nil)
	bundle, err := m.Ensure(context.Background())
	if err != nil {
		t.Fatalf("Ensure should regenerate invalid stored bundle: %v", err)
	}
	if err := m.validateAt(bundle, now); err != nil {
		t.Fatalf("regenerated bundle invalid: %v", err)
	}
}

func TestEnsureStoreFailureFailsClosed(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	store := NewMemoryStore()
	store.SetSaveError(errors.New("secret write denied"))
	m, metrics := newTestManager(t, store, ports.NewFakeClock(now), nil)
	if _, err := m.Ensure(context.Background()); err == nil || !strings.Contains(err.Error(), "persist certificate") {
		t.Fatalf("expected persistence error, got %v", err)
	}
	if m.Ready() {
		t.Fatal("manager must not be ready when rotation/persistence fails")
	}
	if got := metricFloat(t, metrics.CertRotationTotal.WithLabelValues("failure")); got != 1 {
		t.Fatalf("rotation failure metric = %v, want 1", got)
	}
}

func TestValidateAtErrorCases(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	m, _ := newTestManager(t, NewMemoryStore(), ports.NewFakeClock(now), nil)
	valid, err := m.generate(now)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	tests := []struct {
		name   string
		mutate func(*Bundle)
		want   error
	}{
		{"empty bundle", func(b *Bundle) { b.CertPEM = nil; b.KeyPEM = nil }, ErrCertificateInvalid},
		{"garbage cert", func(b *Bundle) { b.CertPEM = []byte("junk") }, ErrCertificateInvalid},
		{"expired", func(b *Bundle) {}, ErrCertificateExpired},
		{"bad CA PEM", func(b *Bundle) { b.CAPEM = []byte("junk") }, ErrCertificateInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := *valid
			b.CertPEM = append([]byte(nil), valid.CertPEM...)
			b.KeyPEM = append([]byte(nil), valid.KeyPEM...)
			b.CAPEM = append([]byte(nil), valid.CAPEM...)
			checkTime := now
			if tt.name == "expired" {
				checkTime = now.Add(DefaultValidity + time.Hour)
			}
			tt.mutate(&b)
			err := m.validateAt(&b, checkTime)
			if !errors.Is(err, tt.want) {
				t.Fatalf("validateAt error = %v, want %v", err, tt.want)
			}
		})
	}
	// Not-yet-valid certificate is rejected.
	m2, _ := newTestManager(t, NewMemoryStore(), ports.NewFakeClock(now.Add(-time.Hour)), nil)
	early, err := m2.generate(now)
	_ = early
	_ = err
	before := *valid
	before.NotBefore = now.Add(time.Hour)
	futurePEM, err := m.generate(now.Add(2 * time.Hour))
	if err != nil {
		t.Fatalf("generate future: %v", err)
	}
	if err := m.validateAt(futurePEM, now); err == nil {
		t.Fatal("not-yet-valid certificate must be rejected")
	}
}

func TestSelfManagedFallbackWhenCertManagerAbsent(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	store := NewMemoryStore()
	m, _ := newTestManager(t, store, ports.NewFakeClock(now), func(o *Options) {
		o.UseCertManager = true
		o.CertManagerPresent = func(context.Context) bool { return false }
	})
	bundle, err := m.Ensure(context.Background())
	if err != nil {
		t.Fatalf("fallback Ensure: %v", err)
	}
	if bundle.Source != SourceSelfManaged {
		t.Fatalf("expected self-managed fallback, got %s", bundle.Source)
	}
}

func TestCertManagerModeLoadsSecretAndFailsClosedWhenMissing(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	store := NewMemoryStore()
	m, metrics := newTestManager(t, store, ports.NewFakeClock(now), func(o *Options) {
		o.UseCertManager = true
		o.CertManagerPresent = nil // nil means "assume cert-manager present"
	})
	if _, err := m.Ensure(context.Background()); !errors.Is(err, ErrCertificateNotReady) {
		t.Fatalf("missing cert-manager secret must return not ready, got %v", err)
	}
	if m.Ready() {
		t.Fatal("must not be ready without cert-manager secret")
	}
	// Generate a valid bundle as cert-manager would and store it.
	gen, _ := newTestManager(t, NewMemoryStore(), ports.NewFakeClock(now), nil)
	valid, _ := gen.Ensure(context.Background())
	valid.Source = SourceCertManager
	_ = store.Save(context.Background(), "operator-webhook-tls", valid)
	bundle, err := m.Ensure(context.Background())
	if err != nil {
		t.Fatalf("cert-manager bundle rejected: %v", err)
	}
	if bundle.Source != SourceCertManager || !m.Ready() {
		t.Fatalf("expected cert-manager source and ready, got %+v", bundle.Source)
	}
	if got := metricFloat(t, metrics.CertRotationTotal.WithLabelValues("success")); got != 0 {
		t.Fatalf("cert-manager mode must not self-rotate, got %v", got)
	}
	// Expired cert-manager certificate fails closed (no self-managed fallback).
	clock := ports.NewFakeClock(now.Add(DefaultValidity + time.Hour))
	mExpired, _ := newTestManager(t, store, clock, func(o *Options) {
		o.UseCertManager = true
		o.CertManagerPresent = func(context.Context) bool { return true }
	})
	if _, err := mExpired.Ensure(context.Background()); !errors.Is(err, ErrCertificateExpired) {
		t.Fatalf("expired cert-manager cert must fail closed, got %v", err)
	}
}

func TestManagerDefaultOptionsAndSaveLoadErrors(t *testing.T) {
	m, err := NewManager(Options{})
	if err != nil {
		t.Fatalf("NewManager defaults: %v", err)
	}
	if len(m.hosts) == 0 {
		t.Fatal("default hosts must include localhost/service")
	}
	_, _ = m.Ensure(context.Background())
	if m.Current() == nil || m.Current().Source != SourceSelfManaged {
		t.Fatal("default manager should self-manage with defaults")
	}
	bundle, _ := m.store.Load(context.Background(), "operator-webhook-tls")
	if bundle == nil {
		t.Fatal("default manager bundle not stored")
	}
	// Load error propagates.
	failingStore := &errStore{loadErr: errors.New("secret get failed")}
	m2, _ := newTestManager(t, failingStore, ports.NewFakeClock(time.Now()), nil)
	if _, err := m2.Ensure(context.Background()); err == nil || !strings.Contains(err.Error(), "load certificate") {
		t.Fatalf("expected load error, got %v", err)
	}
}

type errStore struct {
	loadErr error
	saveErr error
}

func (e *errStore) Load(context.Context, string) (*Bundle, error) { return nil, e.loadErr }
func (e *errStore) Save(context.Context, string, *Bundle) error   { return e.saveErr }

func TestKubeStoreRoundTrip(t *testing.T) {
	scheme := testutil.Scheme()
	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	store := NewKubeStore(cl, "monitoring-system")
	ctx := context.Background()
	if bundle, err := store.Load(ctx, "operator-webhook-tls"); err != nil || bundle != nil {
		t.Fatalf("missing secret must return nil,nil; got bundle=%+v err=%v", bundle, err)
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	gen, _ := newTestManager(t, NewMemoryStore(), ports.NewFakeClock(now), nil)
	bundle, err := gen.Ensure(ctx)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if err := store.Save(ctx, "operator-webhook-tls", bundle); err != nil {
		t.Fatalf("Save create: %v", err)
	}
	secret := &corev1.Secret{}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "monitoring-system", Name: "operator-webhook-tls"}, secret); err != nil {
		t.Fatalf("get secret: %v", err)
	}
	if secret.Type != corev1.SecretTypeTLS || len(secret.Data[corev1.TLSCertKey]) == 0 || len(secret.Data[corev1.TLSPrivateKeyKey]) == 0 {
		t.Fatalf("secret not populated as TLS secret: %+v", secret)
	}
	if secret.Annotations[AnnotationSource] != SourceSelfManaged || secret.Annotations[AnnotationExpires] == "" {
		t.Fatalf("secret annotations missing: %+v", secret.Annotations)
	}
	loaded, err := store.Load(ctx, "operator-webhook-tls")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded == nil || string(loaded.CertPEM) != string(bundle.CertPEM) || string(loaded.KeyPEM) != string(bundle.KeyPEM) ||
		string(loaded.CAPEM) != string(bundle.CAPEM) || !loaded.ExpiresAt.Equal(bundle.ExpiresAt) {
		t.Fatalf("round-trip mismatch: %+v", loaded)
	}
	if len(loaded.DNSNames) != len(bundle.DNSNames) {
		t.Fatalf("DNS names not round-tripped: %v", loaded.DNSNames)
	}
	// Update path: rotate bundle and save again.
	clock := ports.NewFakeClock(now.Add(80 * 24 * time.Hour))
	gen2, _ := newTestManager(t, NewMemoryStore(), clock, nil)
	rotated, err := gen2.Ensure(ctx)
	if err != nil {
		t.Fatalf("generate rotated: %v", err)
	}
	if err := store.Save(ctx, "operator-webhook-tls", rotated); err != nil {
		t.Fatalf("Save update: %v", err)
	}
	loaded2, _ := store.Load(ctx, "operator-webhook-tls")
	if string(loaded2.CertPEM) != string(rotated.CertPEM) {
		t.Fatal("secret update did not replace certificate")
	}
}

func TestKubeStorePopulatesPreCreatedOpaqueSecret(t *testing.T) {
	scheme := testutil.Scheme()
	ctx := context.Background()
	pre := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "monitoring-system", Name: "operator-webhook-tls"},
		Type:       corev1.SecretTypeOpaque,
	}
	base := fake.NewClientBuilder().WithScheme(scheme).WithObjects(pre).Build()
	cl := interceptor.NewClient(base, interceptor.Funcs{
		Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
			return apierrors.NewForbidden(corev1.Resource("secrets"), "operator-webhook-tls", errors.New("create not granted"))
		},
	})
	store := NewKubeStore(cl, "monitoring-system")
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	gen, _ := newTestManager(t, NewMemoryStore(), ports.NewFakeClock(now), nil)
	bundle, err := gen.Ensure(ctx)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if err := store.Save(ctx, "operator-webhook-tls", bundle); err != nil {
		t.Fatalf("Save must populate pre-created Secret via update: %v", err)
	}
	loaded, err := store.Load(ctx, "operator-webhook-tls")
	if err != nil || loaded == nil || !bytes.Equal(loaded.CertPEM, bundle.CertPEM) {
		t.Fatalf("pre-created TLS secret not populated/loaded: %+v err=%v", loaded, err)
	}
}

func TestKubeStoreErrorPaths(t *testing.T) {
	scheme := testutil.Scheme()
	ctx := context.Background()
	base := fake.NewClientBuilder().WithScheme(scheme).Build()
	// Get error.
	getFail := interceptor.NewClient(base, interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return errors.New("rbac denied")
		},
	})
	store := NewKubeStore(getFail, "monitoring-system")
	if _, err := store.Load(ctx, "x"); err == nil || !strings.Contains(err.Error(), "get TLS secret") {
		t.Fatalf("expected get error, got %v", err)
	}
	if err := store.Save(ctx, "x", &Bundle{}); err == nil || !strings.Contains(err.Error(), "get TLS secret") {
		t.Fatalf("expected wrapped get error on save, got %v", err)
	}
	// Create error.
	createFail := interceptor.NewClient(base, interceptor.Funcs{
		Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
			return errors.New("quota exceeded")
		},
	})
	store2 := NewKubeStore(createFail, "monitoring-system")
	if err := store2.Save(ctx, "x", &Bundle{ExpiresAt: time.Now()}); err == nil || !strings.Contains(err.Error(), "create TLS secret") {
		t.Fatalf("expected create error, got %v", err)
	}
	// Update error.
	gen, _ := newTestManager(t, NewMemoryStore(), ports.NewFakeClock(time.Now()), nil)
	b, _ := gen.Ensure(ctx)
	seeded := fake.NewClientBuilder().WithScheme(scheme).Build()
	_ = NewKubeStore(seeded, "monitoring-system").Save(ctx, "x", b)
	updateFail := interceptor.NewClient(seeded, interceptor.Funcs{
		Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error {
			return errors.New("conflict")
		},
	})
	if err := NewKubeStore(updateFail, "monitoring-system").Save(ctx, "x", b); err == nil || !strings.Contains(err.Error(), "update TLS secret") {
		t.Fatalf("expected update error, got %v", err)
	}
	// NotFound from a client returning NotFound for Get is treated as missing.
	notFound := interceptor.NewClient(base, interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return apierrors.NewNotFound(corev1.Resource("secrets"), "x")
		},
	})
	if bundle, err := NewKubeStore(notFound, "monitoring-system").Load(ctx, "x"); err != nil || bundle != nil {
		t.Fatalf("not found must be nil,nil, got %v %v", bundle, err)
	}
}

func TestDetectCertManagerReturnsBool(t *testing.T) {
	cl := fake.NewClientBuilder().WithScheme(testutil.Scheme()).Build()
	detect := DetectCertManager(cl)
	// The fake client does not serve cert-manager resources; detection must
	// return false without panicking.
	if detect(context.Background()) {
		t.Fatal("cert-manager should not be detected on a fake cluster without CRDs")
	}
}

func webhookRegistration(caBundle []byte) *admissionregistrationv1.ValidatingWebhookConfiguration {
	return &admissionregistrationv1.ValidatingWebhookConfiguration{
		ObjectMeta: metav1.ObjectMeta{Name: DefaultWebhookConfigurationName},
		Webhooks: []admissionregistrationv1.ValidatingWebhook{{
			Name:                    "admission.operator-core.monitoring.platform.io",
			AdmissionReviewVersions: []string{"v1"},
			SideEffects: func() *admissionregistrationv1.SideEffectClass {
				s := admissionregistrationv1.SideEffectClassNone
				return &s
			}(),
			FailurePolicy: func() *admissionregistrationv1.FailurePolicyType { p := admissionregistrationv1.Fail; return &p }(),
			ClientConfig:  admissionregistrationv1.WebhookClientConfig{CABundle: caBundle, Service: &admissionregistrationv1.ServiceReference{Name: "operator-core", Namespace: "monitoring-system", Path: strPtr(v1alpha1.AdmissionPath), Port: int32Ptr(8443)}},
		}},
	}
}

func mutatingWebhookRegistration(caBundle []byte) *admissionregistrationv1.MutatingWebhookConfiguration {
	ignore := admissionregistrationv1.Ignore
	none := admissionregistrationv1.SideEffectClassNone
	return &admissionregistrationv1.MutatingWebhookConfiguration{
		ObjectMeta: metav1.ObjectMeta{Name: DefaultMutatingWebhookConfigurationName},
		Webhooks: []admissionregistrationv1.MutatingWebhook{{
			Name:                    "instrumentation.operator-core.monitoring.platform.io",
			AdmissionReviewVersions: []string{"v1"},
			SideEffects:             &none,
			FailurePolicy:           &ignore,
			ClientConfig:            admissionregistrationv1.WebhookClientConfig{CABundle: caBundle, Service: &admissionregistrationv1.ServiceReference{Name: "operator-core", Namespace: "monitoring-system", Path: strPtr("/api/v1/instrumentation/mutate"), Port: int32Ptr(8443)}},
		}},
	}
}

func strPtr(s string) *string { return &s }
func int32Ptr(i int32) *int32 { return &i }

func TestWebhookCAPublisherInjectsServedCABundleOnIssueAndRotation(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := ports.NewFakeClock(now)
	store := NewMemoryStore()
	m, _ := newTestManager(t, store, clock, nil)
	bundle, err := m.Ensure(context.Background())
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	// Ship a placeholder caBundle as the manifest did before runtime injection.
	wh := webhookRegistration([]byte("Cg=="))
	mwh := mutatingWebhookRegistration(nil)
	cl := fake.NewClientBuilder().WithScheme(testutil.Scheme()).WithObjects(wh, mwh).Build()
	pub := NewWebhookCAPublisher(cl, "")
	changed, err := pub.Publish(context.Background(), bundle.CAPEM)
	if err != nil || !changed {
		t.Fatalf("Publish: changed=%v err=%v", changed, err)
	}
	got := &admissionregistrationv1.ValidatingWebhookConfiguration{}
	if err := cl.Get(context.Background(), types.NamespacedName{Name: DefaultWebhookConfigurationName}, got); err != nil {
		t.Fatalf("get registration: %v", err)
	}
	if len(got.Webhooks) != 1 || !bytes.Equal(got.Webhooks[0].ClientConfig.CABundle, bundle.CAPEM) {
		t.Fatalf("installed caBundle does not match serving CA")
	}
	// The U1-owned mutating webhook configuration operator-core-instrumentation
	// is populated from the same serving CA, and its failurePolicy stays Ignore.
	gotMutating := &admissionregistrationv1.MutatingWebhookConfiguration{}
	if err := cl.Get(context.Background(), types.NamespacedName{Name: DefaultMutatingWebhookConfigurationName}, gotMutating); err != nil {
		t.Fatalf("get mutating registration: %v", err)
	}
	if len(gotMutating.Webhooks) != 1 || !bytes.Equal(gotMutating.Webhooks[0].ClientConfig.CABundle, bundle.CAPEM) {
		t.Fatalf("mutating webhook caBundle does not match serving CA: %+v", gotMutating.Webhooks)
	}
	if gotMutating.Webhooks[0].FailurePolicy == nil || *gotMutating.Webhooks[0].FailurePolicy != admissionregistrationv1.Ignore {
		t.Fatal("mutating webhook failurePolicy must remain Ignore")
	}
	// The installed caBundle verifies the served leaf certificate.
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(got.Webhooks[0].ClientConfig.CABundle) {
		t.Fatal("installed caBundle is not a valid PEM CA")
	}
	leafBlock, _ := pem.Decode(bundle.CertPEM)
	leaf, err := x509.ParseCertificate(leafBlock.Bytes)
	if err != nil {
		t.Fatalf("parse leaf: %v", err)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots:       roots,
		DNSName:     "operator-core.monitoring-system.svc",
		KeyUsages:   []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		CurrentTime: now,
	}); err != nil {
		t.Fatalf("served leaf does not verify against installed caBundle: %v", err)
	}
	if err := pub.Check(context.Background(), bundle.CAPEM); err != nil {
		t.Fatalf("Check after publish: %v", err)
	}
	changed, err = pub.Publish(context.Background(), bundle.CAPEM)
	if err != nil || changed {
		t.Fatalf("idempotent publish: changed=%v err=%v", changed, err)
	}
	// Rotation inside the renewal window republishes the new CA while the
	// previous CA remains accepted during the overlap window. Both webhook
	// configurations must stay current after rotation.
	clock.Advance(DefaultValidity - DefaultRenewBefore + time.Hour)
	rotated, err := m.Ensure(context.Background())
	if err != nil {
		t.Fatalf("rotate Ensure: %v", err)
	}
	if bytes.Equal(rotated.CAPEM, bundle.CAPEM) {
		t.Fatal("test expects a rotated CA")
	}
	if !bytes.Contains(rotated.CAPEM, bundle.CAPEM) {
		t.Fatal("rotated bundle must retain the previous CA for the overlap window")
	}
	changed, err = pub.Publish(context.Background(), rotated.CAPEM)
	if err != nil || !changed {
		t.Fatalf("publish rotated CA: changed=%v err=%v", changed, err)
	}
	_ = cl.Get(context.Background(), types.NamespacedName{Name: DefaultMutatingWebhookConfigurationName}, gotMutating)
	if !caBundleCovers(gotMutating.Webhooks[0].ClientConfig.CABundle, rotated.CAPEM) {
		t.Fatal("mutating webhook caBundle not updated after rotation")
	}
	if err := pub.Check(context.Background(), rotated.CAPEM); err != nil {
		t.Fatalf("Check rotated CA: %v", err)
	}
	if err := pub.Check(context.Background(), bundle.CAPEM); err != nil {
		t.Fatalf("previous CA must remain accepted during the overlap window, got %v", err)
	}
	// An unrelated CA is still reported stale.
	other, _ := newTestManager(t, NewMemoryStore(), ports.NewFakeClock(now), nil)
	otherBundle, _ := other.Ensure(context.Background())
	if err := pub.Check(context.Background(), otherBundle.CAPEM); !errors.Is(err, ErrWebhookCABundleStale) {
		t.Fatalf("unrelated CA must be stale, got %v", err)
	}
}

func TestWebhookCAPublisherErrorPaths(t *testing.T) {
	ctx := context.Background()
	// Missing webhook configuration.
	cl := fake.NewClientBuilder().WithScheme(testutil.Scheme()).Build()
	pub := NewWebhookCAPublisher(cl, "")
	if _, err := pub.Publish(ctx, []byte("ca")); !errors.Is(err, ErrWebhookConfigNotFound) {
		t.Fatalf("missing config Publish = %v, want ErrWebhookConfigNotFound", err)
	}
	if err := pub.Check(ctx, []byte("ca")); !errors.Is(err, ErrWebhookConfigNotFound) {
		t.Fatalf("missing config Check = %v, want ErrWebhookConfigNotFound", err)
	}
	// Empty CA rejected.
	if _, err := pub.Publish(ctx, nil); !errors.Is(err, ErrWebhookCABundleMissing) {
		t.Fatalf("empty CA Publish = %v", err)
	}
	if err := pub.Check(ctx, nil); !errors.Is(err, ErrWebhookCABundleMissing) {
		t.Fatalf("empty CA Check = %v", err)
	}
	// No webhooks registered.
	empty := &admissionregistrationv1.ValidatingWebhookConfiguration{ObjectMeta: metav1.ObjectMeta{Name: DefaultWebhookConfigurationName}}
	clEmpty := fake.NewClientBuilder().WithScheme(testutil.Scheme()).WithObjects(empty, mutatingWebhookRegistration(nil)).Build()
	if err := NewWebhookCAPublisher(clEmpty, "").Check(ctx, []byte("ca")); !errors.Is(err, ErrWebhookCABundleMissing) {
		t.Fatalf("no webhooks Check = %v", err)
	}
	// Missing caBundle and stale caBundle.
	whNoCA := webhookRegistration(nil)
	clNoCA := fake.NewClientBuilder().WithScheme(testutil.Scheme()).WithObjects(whNoCA, mutatingWebhookRegistration([]byte("ca"))).Build()
	if err := NewWebhookCAPublisher(clNoCA, "").Check(ctx, []byte("ca")); !errors.Is(err, ErrWebhookCABundleMissing) {
		t.Fatalf("missing caBundle Check = %v", err)
	}
	whStale := webhookRegistration([]byte("other-ca"))
	clStale := fake.NewClientBuilder().WithScheme(testutil.Scheme()).WithObjects(whStale, mutatingWebhookRegistration([]byte("other-ca"))).Build()
	if err := NewWebhookCAPublisher(clStale, "").Check(ctx, []byte("ca")); !errors.Is(err, ErrWebhookCABundleStale) {
		t.Fatalf("stale caBundle Check = %v", err)
	}
	// Missing mutating webhook configuration reports ErrWebhookConfigNotFound.
	clNoMutating := fake.NewClientBuilder().WithScheme(testutil.Scheme()).WithObjects(webhookRegistration([]byte("ca"))).Build()
	if err := NewWebhookCAPublisher(clNoMutating, "").Check(ctx, []byte("ca")); !errors.Is(err, ErrWebhookConfigNotFound) {
		t.Fatalf("missing mutating registration Check = %v", err)
	}
	// Missing/stale caBundle on the mutating webhook is detected too.
	clMutatingStale := fake.NewClientBuilder().WithScheme(testutil.Scheme()).WithObjects(webhookRegistration([]byte("ca")), mutatingWebhookRegistration(nil)).Build()
	if err := NewWebhookCAPublisher(clMutatingStale, "").Check(ctx, []byte("ca")); !errors.Is(err, ErrWebhookCABundleMissing) {
		t.Fatalf("mutating missing caBundle Check = %v", err)
	}
	// Update error wraps.
	clFail := interceptor.NewClient(clStale, interceptor.Funcs{
		Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error {
			return errors.New("rbac denied")
		},
	})
	if _, err := NewWebhookCAPublisher(clFail, "").Publish(ctx, []byte("ca")); err == nil || !strings.Contains(err.Error(), "update ValidatingWebhookConfiguration") {
		t.Fatalf("update failure = %v", err)
	}
	// Nil client.
	if _, err := (&WebhookCAPublisher{}).Publish(ctx, []byte("ca")); err == nil {
		t.Fatal("nil client Publish must fail")
	}
	if err := (&WebhookCAPublisher{}).Check(ctx, []byte("ca")); err == nil {
		t.Fatal("nil client Check must fail")
	}
}

func TestWebhookCABundleSyncerReportsConditionAndEvent(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := ports.NewFakeClock(now)
	m, _ := newTestManager(t, NewMemoryStore(), clock, nil)
	cfg := &v1alpha1.OperatorConfig{
		ObjectMeta: metav1.ObjectMeta{Name: DefaultOperatorConfigName, Generation: 1, UID: "uid-operator-config"},
		Spec:       v1alpha1.OperatorConfigSpec{Mode: v1alpha1.OperatorConfigModeNormal},
	}
	wh := webhookRegistration(nil)
	cl := fake.NewClientBuilder().WithScheme(testutil.Scheme()).
		WithStatusSubresource(&v1alpha1.OperatorConfig{}).
		WithObjects(cfg, wh, mutatingWebhookRegistration(nil)).Build()
	rec, events := testutil.FakeRecorder()
	syncer := &WebhookCABundleSyncer{
		Certs:              m,
		Publisher:          NewWebhookCAPublisher(cl, ""),
		Client:             cl,
		Recorder:           rec,
		Clock:              clock,
		OperatorConfigName: DefaultOperatorConfigName,
	}
	if err := syncer.Sync(context.Background()); err != nil {
		t.Fatalf("Sync with placeholder caBundle: %v", err)
	}
	bundle := m.Current()
	if bundle == nil {
		t.Fatal("syncer must ensure a certificate bundle")
	}
	got := &admissionregistrationv1.ValidatingWebhookConfiguration{}
	_ = cl.Get(context.Background(), types.NamespacedName{Name: DefaultWebhookConfigurationName}, got)
	if !bytes.Equal(got.Webhooks[0].ClientConfig.CABundle, bundle.CAPEM) {
		t.Fatal("syncer did not publish caBundle")
	}
	gotCfg := &v1alpha1.OperatorConfig{}
	_ = cl.Get(context.Background(), types.NamespacedName{Name: DefaultOperatorConfigName}, gotCfg)
	cond := meta.FindStatusCondition(gotCfg.Status.Conditions, v1alpha1.ConditionWebhookCABundle)
	if cond == nil || cond.Status != metav1.ConditionTrue || cond.Reason != v1alpha1.ReasonWebhookCABundleSynced {
		t.Fatalf("expected WebhookCABundle=True Synced, got %+v", cond)
	}
	if !strings.Contains(strings.Join(testutil.DrainEvents(events), "\n"), v1alpha1.ReasonWebhookCABundleSynced) {
		t.Fatal("expected WebhookCABundleSynced event")
	}
	// A second Sync at the same state emits no duplicate event.
	if err := syncer.Sync(context.Background()); err != nil {
		t.Fatalf("second Sync: %v", err)
	}
	if evts := strings.Join(testutil.DrainEvents(events), "\n"); strings.Contains(evts, v1alpha1.ReasonWebhookCABundleSynced) {
		t.Fatalf("unchanged condition must not emit duplicate event, got %q", evts)
	}
	// Missing webhook registration reports terminal condition and warning event.
	_ = cl.Delete(context.Background(), got)
	if err := syncer.Sync(context.Background()); !errors.Is(err, ErrWebhookConfigNotFound) {
		t.Fatalf("Sync with missing registration = %v, want ErrWebhookConfigNotFound", err)
	}
	gotCfg = &v1alpha1.OperatorConfig{}
	_ = cl.Get(context.Background(), types.NamespacedName{Name: DefaultOperatorConfigName}, gotCfg)
	cond = meta.FindStatusCondition(gotCfg.Status.Conditions, v1alpha1.ConditionWebhookCABundle)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != v1alpha1.ReasonWebhookCABundleMissing ||
		!strings.Contains(cond.Message, "fail-closed") {
		t.Fatalf("expected terminal WebhookCABundleMissing condition, got %+v", cond)
	}
	if !strings.Contains(strings.Join(testutil.DrainEvents(events), "\n"), v1alpha1.ReasonWebhookCABundleMissing) {
		t.Fatal("expected WebhookCABundleMissing warning event")
	}
	// Update failure during publish reports sync failure condition.
	restored := webhookRegistration([]byte("stale-ca"))
	failClient := interceptor.NewClient(fake.NewClientBuilder().WithScheme(testutil.Scheme()).
		WithStatusSubresource(&v1alpha1.OperatorConfig{}).
		WithObjects(cfg, restored, mutatingWebhookRegistration([]byte("stale-ca"))).Build(), interceptor.Funcs{
		Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error {
			return errors.New("forbidden to update webhook configuration")
		},
	})
	// Reset cfg conditions in the failing client's copy.
	_ = failClient.Get(context.Background(), types.NamespacedName{Name: DefaultOperatorConfigName}, gotCfg)
	gotCfg.Status.Conditions = nil
	_ = failClient.Status().Update(context.Background(), gotCfg)
	syncer2 := &WebhookCABundleSyncer{
		Certs: m, Publisher: NewWebhookCAPublisher(failClient, ""), Client: failClient,
		Recorder: rec, Clock: clock, OperatorConfigName: DefaultOperatorConfigName,
	}
	if err := syncer2.Sync(context.Background()); err == nil {
		t.Fatal("Sync must fail when caBundle update is rejected")
	}
	_ = failClient.Get(context.Background(), types.NamespacedName{Name: DefaultOperatorConfigName}, gotCfg)
	cond = meta.FindStatusCondition(gotCfg.Status.Conditions, v1alpha1.ConditionWebhookCABundle)
	if cond == nil || cond.Status != metav1.ConditionFalse || !strings.Contains(cond.Message, "fail-closed") {
		t.Fatalf("expected failure condition with fail-closed note, got %+v", cond)
	}
	// Missing syncer dependencies are reported as errors, not panics.
	if err := (&WebhookCABundleSyncer{}).Sync(context.Background()); err == nil {
		t.Fatal("Sync without dependencies must fail")
	}
}

func TestWebhookCABundleSyncerStartRepublishesOnTicker(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	m, _ := newTestManager(t, NewMemoryStore(), ports.NewFakeClock(now), nil)
	if _, err := m.Ensure(context.Background()); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	wh := webhookRegistration([]byte("stale"))
	cl := fake.NewClientBuilder().WithScheme(testutil.Scheme()).WithObjects(wh, mutatingWebhookRegistration([]byte("stale"))).Build()
	syncer := &WebhookCABundleSyncer{
		Certs: m, Publisher: NewWebhookCAPublisher(cl, ""), Client: cl,
		Interval: 5 * time.Millisecond,
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- syncer.Start(ctx) }()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if NewWebhookCAPublisher(cl, "").Check(context.Background(), m.Current().CAPEM) == nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := NewWebhookCAPublisher(cl, "").Check(context.Background(), m.Current().CAPEM); err != nil {
		t.Fatalf("ticker did not sync caBundle: %v", err)
	}
}

func verifyServedLeaf(t *testing.T, bundle *Bundle, caBundle []byte, dnsName string, now time.Time) {
	t.Helper()
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caBundle) {
		t.Fatal("registered caBundle is not valid PEM")
	}
	leafBlock, _ := pem.Decode(bundle.CertPEM)
	if leafBlock == nil {
		t.Fatal("leaf PEM invalid")
	}
	leaf, err := x509.ParseCertificate(leafBlock.Bytes)
	if err != nil {
		t.Fatalf("parse served leaf: %v", err)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots:       roots,
		DNSName:     dnsName,
		CurrentTime: now,
		KeyUsages:   []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}); err != nil {
		t.Fatalf("served leaf does not verify against registered caBundle: %v", err)
	}
}

func registeredCABundle(t *testing.T, cl client.Client) []byte {
	t.Helper()
	got := &admissionregistrationv1.ValidatingWebhookConfiguration{}
	if err := cl.Get(context.Background(), types.NamespacedName{Name: DefaultWebhookConfigurationName}, got); err != nil {
		t.Fatalf("get webhook registration: %v", err)
	}
	if len(got.Webhooks) != 1 {
		t.Fatalf("expected one webhook entry, got %d", len(got.Webhooks))
	}
	return got.Webhooks[0].ClientConfig.CABundle
}

func TestMultiReplicaSharedStoreRotationKeepsCABundleVerifyingAllReplicas(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := ports.NewFakeClock(now)
	store := NewMemoryStore()
	leader, _ := newTestManager(t, store, clock, nil)
	follower, _ := newTestManager(t, store, clock, func(o *Options) {
		o.CanRotate = func() bool { return false }
	})
	ctx := context.Background()

	first, err := leader.Ensure(ctx)
	if err != nil {
		t.Fatalf("leader initial Ensure: %v", err)
	}
	followerFirst, err := follower.Ensure(ctx)
	if err != nil {
		t.Fatalf("follower initial Ensure: %v", err)
	}
	if !bytes.Equal(first.CertPEM, followerFirst.CertPEM) {
		t.Fatal("both replicas must serve the same shared initial certificate")
	}

	// A follower never rotates the shared Secret even inside the renewal window.
	clock.Advance(DefaultValidity - DefaultRenewBefore + time.Hour)
	followerDuringRenewal, err := follower.Ensure(ctx)
	if err != nil {
		t.Fatalf("follower Ensure inside renewal window: %v", err)
	}
	if !bytes.Equal(followerFirst.CertPEM, followerDuringRenewal.CertPEM) {
		t.Fatal("non-leader replica must not rotate the shared certificate")
	}

	// The leader rotates and publishes the new CA set (new + previous).
	rotated, err := leader.Ensure(ctx)
	if err != nil {
		t.Fatalf("leader rotation Ensure: %v", err)
	}
	if bytes.Equal(rotated.CertPEM, first.CertPEM) {
		t.Fatal("leader must rotate inside the renewal window")
	}
	wh := webhookRegistration([]byte("Cg=="))
	cl := fake.NewClientBuilder().WithScheme(testutil.Scheme()).WithObjects(wh, mutatingWebhookRegistration([]byte("Cg=="))).Build()
	pub := NewWebhookCAPublisher(cl, "")
	if _, err := pub.Publish(ctx, rotated.CAPEM); err != nil {
		t.Fatalf("publish rotated CA: %v", err)
	}
	caBundle := registeredCABundle(t, cl)

	// During the overlap both the rotated leader leaf and the not-yet-reloaded
	// follower leaf verify against the registered caBundle.
	verifyServedLeaf(t, rotated, caBundle, "operator-core.monitoring-system.svc", clock.Now())
	verifyServedLeaf(t, follower.Current(), caBundle, "operator-core.monitoring-system.svc", clock.Now())

	// The follower reloads the shared Secret promptly and serves the new leaf.
	reloaded, err := follower.Reload(ctx)
	if err != nil {
		t.Fatalf("follower Reload: %v", err)
	}
	if !bytes.Equal(reloaded.CertPEM, rotated.CertPEM) {
		t.Fatal("follower must adopt the rotated shared certificate on reload")
	}
	if err := pub.Check(ctx, reloaded.CAPEM); err != nil {
		t.Fatalf("registered caBundle must verify reloaded replica: %v", err)
	}
	served, err := follower.GetCertificate(&tls.ClientHelloInfo{})
	if err != nil {
		t.Fatalf("follower GetCertificate: %v", err)
	}
	if len(served.Certificate) == 0 {
		t.Fatal("follower serves no certificate")
	}
	servedBundle := &Bundle{CertPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: served.Certificate[0]})}
	verifyServedLeaf(t, servedBundle, registeredCABundle(t, cl), "operator-core.monitoring-system.svc", clock.Now())
}

func TestWebhookCABundleSyncerDoesNotFlipBackToOldCA(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := ports.NewFakeClock(now)
	store := NewMemoryStore()
	leader, _ := newTestManager(t, store, clock, nil)
	follower, _ := newTestManager(t, store, clock, func(o *Options) {
		o.CanRotate = func() bool { return false }
	})
	ctx := context.Background()
	oldBundle, err := leader.Ensure(ctx)
	if err != nil {
		t.Fatalf("initial Ensure: %v", err)
	}
	if _, err := follower.Ensure(ctx); err != nil {
		t.Fatalf("follower initial Ensure: %v", err)
	}
	cfg := &v1alpha1.OperatorConfig{
		ObjectMeta: metav1.ObjectMeta{Name: DefaultOperatorConfigName, Generation: 1, UID: "uid-ca-sync"},
		Spec:       v1alpha1.OperatorConfigSpec{Mode: v1alpha1.OperatorConfigModeNormal},
	}
	wh := webhookRegistration([]byte("Cg=="))
	cl := fake.NewClientBuilder().WithScheme(testutil.Scheme()).
		WithStatusSubresource(&v1alpha1.OperatorConfig{}).
		WithObjects(cfg, wh, mutatingWebhookRegistration([]byte("Cg=="))).Build()
	pub := NewWebhookCAPublisher(cl, "")
	if _, err := pub.Publish(ctx, oldBundle.CAPEM); err != nil {
		t.Fatalf("publish initial CA: %v", err)
	}

	clock.Advance(DefaultValidity - DefaultRenewBefore + time.Hour)
	rotated, err := leader.Ensure(ctx)
	if err != nil {
		t.Fatalf("leader rotation: %v", err)
	}
	if _, err := pub.Publish(ctx, rotated.CAPEM); err != nil {
		t.Fatalf("publish rotated CA: %v", err)
	}
	// The follower still holds the old process CA before its next reload; a
	// stale publish must never remove the new CA already registered.
	if follower.Current() == nil || bytes.Equal(follower.Current().CertPEM, rotated.CertPEM) {
		t.Fatal("test requires a stale follower process certificate")
	}
	if _, err := pub.Publish(ctx, oldBundle.CAPEM); err != nil {
		t.Fatalf("stale publish: %v", err)
	}
	if err := pub.Check(ctx, rotated.CAPEM); err != nil {
		t.Fatalf("stale publish must not flip caBundle back to the old CA: %v", err)
	}
	// The syncer reloads the shared store before checking/publishing.
	syncer := &WebhookCABundleSyncer{
		Certs:              follower,
		Publisher:          pub,
		Client:             cl,
		Clock:              clock,
		OperatorConfigName: DefaultOperatorConfigName,
	}
	if err := syncer.Sync(ctx); err != nil {
		t.Fatalf("Sync with stale follower process state: %v", err)
	}
	if follower.Current() == nil || !bytes.Equal(follower.Current().CertPEM, rotated.CertPEM) {
		t.Fatal("syncer must reload the rotated certificate from the shared store")
	}
	if err := pub.Check(ctx, rotated.CAPEM); err != nil {
		t.Fatalf("after sync caBundle must still accept the rotated CA: %v", err)
	}
	if err := pub.Check(ctx, oldBundle.CAPEM); err != nil {
		t.Fatalf("old CA must remain accepted during overlap: %v", err)
	}
}

func TestNonLeaderWithoutStoredCertificateFailsClosed(t *testing.T) {
	clock := ports.NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	follower, _ := newTestManager(t, NewMemoryStore(), clock, func(o *Options) {
		o.CanRotate = func() bool { return false }
	})
	if _, err := follower.Ensure(context.Background()); !errors.Is(err, ErrCertificateNotReady) {
		t.Fatalf("non-leader without stored certificate must fail closed with ErrCertificateNotReady, got %v", err)
	}
	if _, err := follower.Reload(context.Background()); !errors.Is(err, ErrCertificateNotReady) {
		t.Fatalf("Reload without stored certificate must fail closed, got %v", err)
	}
	if follower.Ready() {
		t.Fatal("replica without certificate must not be ready")
	}
}

func TestCertManagerKeyMismatchRejected(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	m, _ := newTestManager(t, NewMemoryStore(), ports.NewFakeClock(now), nil)
	a, err := m.generate(now)
	if err != nil {
		t.Fatalf("generate a: %v", err)
	}
	b, err := m.generate(now)
	if err != nil {
		t.Fatalf("generate b: %v", err)
	}
	mismatch := &Bundle{CertPEM: a.CertPEM, KeyPEM: b.KeyPEM, CAPEM: a.CAPEM}
	if err := m.validateAt(mismatch, now); !errors.Is(err, ErrCertificateInvalid) {
		t.Fatalf("mismatched key pair must be invalid, got %v", err)
	}
}
