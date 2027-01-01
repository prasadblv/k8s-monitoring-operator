package certs

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"sort"
	"time"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"monitoring.platform.io/operator-core/internal/ports"
)

// DefaultWebhookConfigurationName is the shipped ValidatingWebhookConfiguration
// whose clientConfig.caBundle is populated with the serving certificate CA.
const DefaultWebhookConfigurationName = "operator-core-admission"

// DefaultMutatingWebhookConfigurationName is the U1-owned
// MutatingWebhookConfiguration for auto-instrumentation whose
// clientConfig.caBundle is populated with the same serving certificate CA.
const DefaultMutatingWebhookConfigurationName = "operator-core-instrumentation"

var (
	// ErrWebhookConfigNotFound indicates the ValidatingWebhookConfiguration is
	// not installed; admission remains fail-closed and the operator reports a
	// terminal condition (WF-1, BR4.3).
	ErrWebhookConfigNotFound = errors.New("webhook configuration not found")
	// ErrWebhookCABundleMissing indicates the webhook registration has no
	// caBundle, so the API server cannot verify the serving certificate.
	ErrWebhookCABundleMissing = errors.New("webhook caBundle missing")
	// ErrWebhookCABundleStale indicates the registered caBundle does not include
	// the CA(s) that sign the certificate currently served.
	ErrWebhookCABundleStale = errors.New("webhook caBundle stale")
)

// WebhookCAPublisher writes the serving certificate's CA bundle into the
// registered ValidatingWebhookConfiguration and the U1-owned
// MutatingWebhookConfiguration (operator-core-instrumentation), and checks
// both for missing/stale values. Publishing is additive over the CAs already
// registered so an older replica or syncer can never remove a CA that another
// serving replica still needs during a rotation overlap. It is safe to call on
// every issue and rotation.
type WebhookCAPublisher struct {
	Client client.Client
	Name   string
	// MutatingName is the MutatingWebhookConfiguration updated alongside the
	// validating configuration (default operator-core-instrumentation).
	MutatingName string
	// Clock, when set, prunes expired extra CA certificates from the merged
	// caBundle. Nil keeps all previously registered CAs.
	Clock ports.Clock
}

// NewWebhookCAPublisher constructs a publisher for the named validating webhook
// configuration (default operator-core-admission) and the default
// MutatingWebhookConfiguration operator-core-instrumentation.
func NewWebhookCAPublisher(c client.Client, name string) *WebhookCAPublisher {
	if name == "" {
		name = DefaultWebhookConfigurationName
	}
	return &WebhookCAPublisher{Client: c, Name: name, MutatingName: DefaultMutatingWebhookConfigurationName}
}

func (p *WebhookCAPublisher) configName() string {
	if p.Name == "" {
		return DefaultWebhookConfigurationName
	}
	return p.Name
}

func (p *WebhookCAPublisher) mutatingConfigName() string {
	if p.MutatingName == "" {
		return DefaultMutatingWebhookConfigurationName
	}
	return p.MutatingName
}

// ensureClient reports whether the publisher is usable.
func (p *WebhookCAPublisher) ensureClient() error {
	if p == nil || p.Client == nil {
		return fmt.Errorf("webhook CA publisher has no client")
	}
	return nil
}

// Publish updates every webhook entry's clientConfig.caBundle to a merged
// bundle containing caPEM plus any still-valid CA already registered when it
// differs. It returns changed=true only when an update was issued.
func (p *WebhookCAPublisher) Publish(ctx context.Context, caPEM []byte) (bool, error) {
	if err := p.ensureClient(); err != nil {
		return false, err
	}
	if len(bytes.TrimSpace(caPEM)) == 0 {
		return false, fmt.Errorf("%w: serving CA bundle is empty", ErrWebhookCABundleMissing)
	}
	cfg := &admissionregistrationv1.ValidatingWebhookConfiguration{}
	name := p.configName()
	if err := p.Client.Get(ctx, types.NamespacedName{Name: name}, cfg); err != nil {
		if apierrors.IsNotFound(err) {
			return false, fmt.Errorf("%w: %s", ErrWebhookConfigNotFound, name)
		}
		return false, fmt.Errorf("get ValidatingWebhookConfiguration %s: %w", name, err)
	}
	changed := false
	now := p.now()
	for i := range cfg.Webhooks {
		desired := mergeCABundle(cfg.Webhooks[i].ClientConfig.CABundle, caPEM, now, p.Clock != nil)
		if !bytes.Equal(cfg.Webhooks[i].ClientConfig.CABundle, desired) {
			cfg.Webhooks[i].ClientConfig.CABundle = desired
			changed = true
		}
	}
	if changed {
		if err := p.Client.Update(ctx, cfg); err != nil {
			return false, fmt.Errorf("update ValidatingWebhookConfiguration %s caBundle: %w", name, err)
		}
	}
	mcfg := &admissionregistrationv1.MutatingWebhookConfiguration{}
	mname := p.mutatingConfigName()
	if err := p.Client.Get(ctx, types.NamespacedName{Name: mname}, mcfg); err != nil {
		if apierrors.IsNotFound(err) {
			return false, fmt.Errorf("%w: %s", ErrWebhookConfigNotFound, mname)
		}
		return false, fmt.Errorf("get MutatingWebhookConfiguration %s: %w", mname, err)
	}
	mchanged := false
	for i := range mcfg.Webhooks {
		desired := mergeCABundle(mcfg.Webhooks[i].ClientConfig.CABundle, caPEM, now, p.Clock != nil)
		if !bytes.Equal(mcfg.Webhooks[i].ClientConfig.CABundle, desired) {
			mcfg.Webhooks[i].ClientConfig.CABundle = desired
			mchanged = true
		}
	}
	if mchanged {
		if err := p.Client.Update(ctx, mcfg); err != nil {
			return false, fmt.Errorf("update MutatingWebhookConfiguration %s caBundle: %w", mname, err)
		}
		changed = true
	}
	return changed, nil
}

// Check verifies the registered caBundle is present and includes every CA in
// caPEM that signs a served certificate. Extra CAs (for example the previous
// CA retained during a rotation overlap) are accepted.
func (p *WebhookCAPublisher) Check(ctx context.Context, caPEM []byte) error {
	if err := p.ensureClient(); err != nil {
		return err
	}
	if len(bytes.TrimSpace(caPEM)) == 0 {
		return fmt.Errorf("%w: serving CA bundle is empty", ErrWebhookCABundleMissing)
	}
	cfg := &admissionregistrationv1.ValidatingWebhookConfiguration{}
	name := p.configName()
	if err := p.Client.Get(ctx, types.NamespacedName{Name: name}, cfg); err != nil {
		if apierrors.IsNotFound(err) {
			return fmt.Errorf("%w: %s", ErrWebhookConfigNotFound, name)
		}
		return fmt.Errorf("get ValidatingWebhookConfiguration %s: %w", name, err)
	}
	if len(cfg.Webhooks) == 0 {
		return fmt.Errorf("%w: %s registers no webhooks", ErrWebhookCABundleMissing, name)
	}
	for _, w := range cfg.Webhooks {
		registered := w.ClientConfig.CABundle
		if len(bytes.TrimSpace(registered)) == 0 {
			return fmt.Errorf("%w: webhook %s has no caBundle", ErrWebhookCABundleMissing, w.Name)
		}
		if !caBundleCovers(registered, caPEM) {
			return fmt.Errorf("%w: webhook %s caBundle does not include the serving certificate CA", ErrWebhookCABundleStale, w.Name)
		}
	}
	mcfg := &admissionregistrationv1.MutatingWebhookConfiguration{}
	mname := p.mutatingConfigName()
	if err := p.Client.Get(ctx, types.NamespacedName{Name: mname}, mcfg); err != nil {
		if apierrors.IsNotFound(err) {
			return fmt.Errorf("%w: %s", ErrWebhookConfigNotFound, mname)
		}
		return fmt.Errorf("get MutatingWebhookConfiguration %s: %w", mname, err)
	}
	if len(mcfg.Webhooks) == 0 {
		return fmt.Errorf("%w: %s registers no webhooks", ErrWebhookCABundleMissing, mname)
	}
	for _, w := range mcfg.Webhooks {
		registered := w.ClientConfig.CABundle
		if len(bytes.TrimSpace(registered)) == 0 {
			return fmt.Errorf("%w: webhook %s has no caBundle", ErrWebhookCABundleMissing, w.Name)
		}
		if !caBundleCovers(registered, caPEM) {
			return fmt.Errorf("%w: webhook %s caBundle does not include the serving certificate CA", ErrWebhookCABundleStale, w.Name)
		}
	}
	return nil
}

func (p *WebhookCAPublisher) now() time.Time {
	if p != nil && p.Clock != nil {
		return p.Clock.Now().UTC()
	}
	return time.Time{}
}

// mergeCABundle returns the union of the supplied CA bundle and still-valid
// certificates already registered. PEM certificate blocks are deduplicated by
// DER and ordered deterministically so repeated publishes are stable and an
// outdated caller cannot drop a CA that is already published. Non-PEM inputs
// are treated as opaque values (legacy/placeholder handling).
func mergeCABundle(existing, supplied []byte, now time.Time, pruneExpired bool) []byte {
	required := parseCABundlePEM(supplied)
	if len(required) == 0 {
		return append([]byte(nil), supplied...)
	}
	seen := map[string]bool{}
	var merged [][]byte
	for _, der := range required {
		key := string(der)
		if seen[key] {
			continue
		}
		seen[key] = true
		merged = append(merged, der)
	}
	for _, der := range parseCABundlePEM(existing) {
		key := string(der)
		if seen[key] {
			continue
		}
		if pruneExpired && !now.IsZero() {
			if cert, err := x509.ParseCertificate(der); err == nil && now.After(cert.NotAfter) {
				continue
			}
		}
		seen[key] = true
		merged = append(merged, der)
	}
	sort.Slice(merged, func(i, j int) bool { return bytes.Compare(merged[i], merged[j]) < 0 })
	return encodeCABundlePEM(merged)
}

// caBundleCovers reports whether registered includes every CA in required.
func caBundleCovers(registered, required []byte) bool {
	requiredDERs := parseCABundlePEM(required)
	if len(requiredDERs) == 0 {
		return bytes.Equal(registered, required)
	}
	registeredDERs := parseCABundlePEM(registered)
	if len(registeredDERs) == 0 {
		return false
	}
	have := make(map[string]bool, len(registeredDERs))
	for _, der := range registeredDERs {
		have[string(der)] = true
	}
	for _, der := range requiredDERs {
		if !have[string(der)] {
			return false
		}
	}
	return true
}

func parseCABundlePEM(data []byte) [][]byte {
	var ders [][]byte
	rest := data
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		if _, err := x509.ParseCertificate(block.Bytes); err != nil {
			continue
		}
		ders = append(ders, append([]byte(nil), block.Bytes...))
	}
	return ders
}

func encodeCABundlePEM(ders [][]byte) []byte {
	var out []byte
	for _, der := range ders {
		out = append(out, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
	}
	return out
}
