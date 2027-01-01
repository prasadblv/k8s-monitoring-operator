package otel

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"monitoring.platform.io/operator-core/internal/ports"
)

// AnnotationCertExpiresAt matches the U1 internal/certs metadata on TLS
// Secrets.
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

// CertExpiryReporter publishes otel_cert_expiry_seconds{kind,component} with
// bounded labels for the status API, broker and collector client
// certificates. Secrets are read by name only (no list/watch).
type CertExpiryReporter struct {
	Reader       client.Reader
	Namespace    string
	StatusExpiry func() time.Time
	Metrics      *Metrics
	Clock        ports.Clock
	Interval     time.Duration
	Log          logr.Logger
}

func (r *CertExpiryReporter) clock() ports.Clock {
	if r == nil || r.Clock == nil {
		return ports.RealClock{}
	}
	return r.Clock
}

// Report publishes expiry gauges once.
func (r *CertExpiryReporter) Report(ctx context.Context) {
	if r == nil || r.Metrics == nil {
		return
	}
	now := r.clock().Now()
	if r.StatusExpiry != nil {
		if exp := r.StatusExpiry(); !exp.IsZero() {
			r.Metrics.SetCertExpiry("status", "status-api", exp.Sub(now).Seconds())
		}
	}
	if r.Reader == nil {
		return
	}
	ns := r.Namespace
	if ns == "" {
		ns = BrokerNamespace
	}
	for _, item := range []struct {
		name, kind, component string
	}{
		{BrokerTLSSecret, "broker", "monitoring-kafka"},
		{BrokerClientSecret, "collector", "otel-collector"},
	} {
		sec := &corev1.Secret{}
		if err := r.Reader.Get(ctx, client.ObjectKey{Namespace: ns, Name: item.name}, sec); err != nil {
			continue
		}
		if exp := secretCertificateExpiry(sec); !exp.IsZero() {
			r.Metrics.SetCertExpiry(item.kind, item.component, exp.Sub(now).Seconds())
		}
	}
}

// Start implements manager.Runnable.
func (r *CertExpiryReporter) Start(ctx context.Context) error {
	if r == nil {
		return nil
	}
	r.Report(ctx)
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
			r.Report(ctx)
		}
	}
}

// BrokerTLSReloader triggers a planned broker StatefulSet rolling restart when
// the rotated-at annotation of monitoring-kafka-tls changes (broker TLS keys
// cannot hot-reload). It only stamps a restart annotation on the owned
// StatefulSet; the controller remains the single writer of broker resources.
type BrokerTLSReloader struct {
	Reader    client.Reader
	Client    client.Client
	Namespace string
	Clock     ports.Clock
	Interval  time.Duration

	lastRotated string
}

// Check reads the broker TLS Secret annotations and returns true when the
// rotated-at marker changed.
func (r *BrokerTLSReloader) Check(ctx context.Context) (bool, error) {
	if r == nil || r.Reader == nil {
		return false, nil
	}
	ns := r.Namespace
	if ns == "" {
		ns = BrokerNamespace
	}
	sec := &corev1.Secret{}
	if err := r.Reader.Get(ctx, client.ObjectKey{Namespace: ns, Name: BrokerTLSSecret}, sec); err != nil {
		return false, err
	}
	rotated := sec.Annotations["monitoring.platform.io/rotated-at"]
	if rotated == "" {
		rotated = sec.Annotations[AnnotationCertExpiresAt]
	}
	if rotated != "" && rotated != r.lastRotated {
		changed := r.lastRotated != ""
		r.lastRotated = rotated
		return changed, nil
	}
	return false, nil
}
