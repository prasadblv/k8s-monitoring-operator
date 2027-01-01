package monitoring

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/ports"
)

// AnnotationCertExpiresAt matches U1 internal/certs metadata on TLS Secrets.
const AnnotationCertExpiresAt = "monitoring.platform.io/cert-expires-at"

func secretCertificateExpiry(sec *corev1.Secret) time.Time {
	if sec == nil {
		return time.Time{}
	}
	if raw := strings.TrimSpace(sec.Annotations[AnnotationCertExpiresAt]); raw != "" {
		if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			return t
		}
	}
	block, _ := pem.Decode(sec.Data["tls.crt"])
	if block == nil {
		return time.Time{}
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return time.Time{}
	}
	return cert.NotAfter
}

// ReportCertificateExpiry publishes monitoring_entity_tls_cert_expiry_seconds
// for the per-stack component/proxy leaf Secrets with bounded kind/component
// labels (no stack or secret-name labels). Missing Secrets are skipped.
func ReportCertificateExpiry(ctx context.Context, stack *v1alpha1.MonitoringStack, secrets SecretReader, metrics *Metrics, now time.Time) {
	if stack == nil || secrets == nil || metrics == nil {
		return
	}
	for _, ref := range CertificateReferences(stack.Name, stack.Namespace) {
		if ref.Component == "ca" {
			continue
		}
		kind := "component"
		if ref.Component == "tenant-proxy" {
			kind = "proxy"
		}
		sec, err := secrets.GetSecret(ctx, stack.Namespace, ref.SecretName)
		if err != nil || sec == nil {
			continue
		}
		expiry := secretCertificateExpiry(sec)
		if expiry.IsZero() {
			continue
		}
		metrics.SetCertExpiry(kind, ref.Component, expiry.Sub(now).Seconds())
	}
}

// CertExpiryReporter periodically publishes the Contract 9 status API serving
// certificate expiry on monitoring_entity_tls_cert_expiry_seconds{kind="status",component="status-api"}.
type CertExpiryReporter struct {
	Expiry   func() time.Time
	Metrics  *Metrics
	Clock    ports.Clock
	Interval time.Duration
	Log      logr.Logger
}

// Report publishes the current status certificate expiry once.
func (r *CertExpiryReporter) Report() {
	if r == nil || r.Expiry == nil || r.Metrics == nil {
		return
	}
	expiry := r.Expiry()
	if expiry.IsZero() {
		return
	}
	clock := r.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	r.Metrics.SetCertExpiry("status", "status-api", expiry.Sub(clock.Now()).Seconds())
}

// Start implements manager.Runnable.
func (r *CertExpiryReporter) Start(ctx context.Context) error {
	if r == nil {
		return nil
	}
	r.Report()
	interval := r.Interval
	if interval <= 0 {
		interval = 12 * time.Hour
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			r.Report()
		}
	}
}
