package monitoring

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func certPEMExpiringAt(t *testing.T, expiry time.Time) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(7),
		Subject:      pkix.Name{CommonName: "expiry-test"},
		NotBefore:    expiry.Add(-time.Hour),
		NotAfter:     expiry,
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func TestReportCertificateExpiry(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	metrics := testMetrics()
	stack := managedStack("stack-a", "ns-a")
	promExpiry := now.Add(90 * 24 * time.Hour)
	secrets := newMemSecretReader(
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name: ComponentTLSSecretName("stack-a", ComponentPrometheus), Namespace: "ns-a",
				Annotations: map[string]string{AnnotationCertExpiresAt: promExpiry.Format(time.RFC3339Nano)},
			},
			Data: map[string][]byte{"tls.crt": []byte("pem")},
		},
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name: ComponentTLSSecretName("stack-a", ComponentTenantProxy), Namespace: "ns-a",
			},
			Data: map[string][]byte{"tls.crt": certPEMExpiringAt(t, now.Add(3600*time.Second))},
		},
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name: ComponentTLSSecretName("stack-a", ComponentLoki), Namespace: "ns-a",
			},
			Data: map[string][]byte{"tls.crt": []byte("not-a-pem")},
		},
	)
	ReportCertificateExpiry(context.Background(), stack, secrets, metrics, now)
	if got := gaugeValue(metrics.EntityTLSCertExpiry.WithLabelValues("component", ComponentPrometheus)); got < 90*24*3600-1 || got > 90*24*3600+1 {
		t.Fatalf("prometheus cert expiry gauge = %v, want ~90d", got)
	}
	proxyVal := gaugeValue(metrics.EntityTLSCertExpiry.WithLabelValues("proxy", ComponentTenantProxy))
	if proxyVal < 3599 || proxyVal > 3601 {
		t.Fatalf("proxy cert expiry gauge = %v, want ~3600", proxyVal)
	}
	if got := gaugeValue(metrics.EntityTLSCertExpiry.WithLabelValues("component", ComponentLoki)); got != 0 {
		t.Fatalf("invalid cert must not set gauge, got %v", got)
	}
	// Nil/invalid inputs are tolerated.
	ReportCertificateExpiry(context.Background(), nil, secrets, metrics, now)
	ReportCertificateExpiry(context.Background(), stack, nil, metrics, now)
	ReportCertificateExpiry(context.Background(), stack, secrets, nil, now)
	if !secretCertificateExpiry(nil).IsZero() {
		t.Fatal("nil secret expiry must be zero")
	}
}

func TestCertExpiryReporter(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	metrics := testMetrics()
	reporter := &CertExpiryReporter{
		Expiry:  func() time.Time { return now.Add(3600 * time.Second) },
		Metrics: metrics,
		Clock:   fixedClock{now: now},
	}
	reporter.Report()
	if got := gaugeValue(metrics.EntityTLSCertExpiry.WithLabelValues("status", "status-api")); got != 3600 {
		t.Fatalf("status cert expiry gauge = %v, want 3600", got)
	}
	// Nil-safe and zero expiry leaves gauge unchanged.
	(*CertExpiryReporter)(nil).Report()
	(&CertExpiryReporter{}).Report()
	zero := &CertExpiryReporter{Expiry: func() time.Time { return time.Time{} }, Metrics: metrics, Clock: fixedClock{now: now}}
	zero.Report()
	if got := gaugeValue(metrics.EntityTLSCertExpiry.WithLabelValues("status", "status-api")); got != 3600 {
		t.Fatalf("zero expiry must not overwrite gauge: %v", got)
	}
	// Start reports immediately and exits on context cancel.
	ctx, cancel := context.WithCancel(context.Background())
	reporter.Interval = 5 * time.Millisecond
	done := make(chan error, 1)
	go func() { done <- reporter.Start(ctx) }()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("reporter start: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("reporter did not stop on cancel")
	}
	if err := (*CertExpiryReporter)(nil).Start(context.Background()); err != nil {
		t.Fatalf("nil reporter start: %v", err)
	}
}
