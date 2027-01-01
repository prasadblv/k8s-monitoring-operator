package monitoring

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"monitoring.platform.io/operator-core/internal/ports"
)

func parseCertPEM(t *testing.T, raw []byte) *x509.Certificate {
	t.Helper()
	block, _ := pem.Decode(raw)
	if block == nil {
		t.Fatal("certificate PEM decode failed")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	return cert
}

func TestLocalStackCertManagerIssuesAndRotates(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	cl := newFakeClient()
	clock := ports.NewFakeClock(now)
	mgr := &LocalStackCertManager{Client: cl, Clock: clock}
	stack := managedStack("stack-a", "ns-a")
	owner := ownerRefs(stack)

	refs, err := mgr.EnsureStackCertificates(ctx, stack.Name, stack.Namespace, owner)
	if err != nil {
		t.Fatalf("EnsureStackCertificates: %v", err)
	}
	wantRefs := CertificateReferences("stack-a", "ns-a")
	if len(refs) != len(wantRefs) {
		t.Fatalf("refs = %d, want %d", len(refs), len(wantRefs))
	}
	// Every referenced Secret (CA + component leaves) must exist with the
	// expected keys, labels, owner refs and expiry annotation.
	var caSecret *corev1.Secret
	leaves := map[string]*corev1.Secret{}
	for _, ref := range refs {
		sec := &corev1.Secret{}
		if err := cl.Get(ctx, types.NamespacedName{Namespace: stack.Namespace, Name: ref.SecretName}, sec); err != nil {
			t.Fatalf("secret %s missing: %v", ref.SecretName, err)
		}
		if sec.Labels[LabelManagedBy] != ManagedByValue || sec.Labels[LabelStack] != "stack-a" {
			t.Fatalf("secret %s labels wrong: %+v", ref.SecretName, sec.Labels)
		}
		if len(sec.OwnerReferences) == 0 {
			t.Fatalf("secret %s missing owner refs", ref.SecretName)
		}
		for _, key := range ref.Keys {
			if len(sec.Data[key]) == 0 {
				t.Fatalf("secret %s missing key %q", ref.SecretName, key)
			}
		}
		if sec.Annotations[AnnotationCertExpiresAt] == "" {
			t.Fatalf("secret %s missing expiry annotation", ref.SecretName)
		}
		if ref.Component == "ca" {
			if _, ok := sec.Data["ca.key"]; !ok {
				t.Fatalf("CA secret must carry ca.key for signing: %+v", sec.Data)
			}
			caSecret = sec
		} else {
			leaves[ref.Component] = sec
		}
	}
	if caSecret == nil {
		t.Fatal("CA secret was not created")
	}
	caCert := parseCertPEM(t, caSecret.Data["ca.crt"])
	if !caCert.IsCA {
		t.Fatal("CA certificate must have IsCA")
	}
	if caCert.NotAfter.Sub(caCert.NotBefore) < 9*365*24*time.Hour {
		t.Fatalf("CA lifetime too short: %s", caCert.NotAfter.Sub(caCert.NotBefore))
	}
	if _, ok := leaves[ComponentTenantProxy]; !ok {
		t.Fatalf("tenant-proxy leaf missing: %+v", leaves)
	}
	for comp, sec := range leaves {
		leaf := parseCertPEM(t, sec.Data["tls.crt"])
		if leaf.IsCA {
			t.Fatalf("%s leaf must not be a CA", comp)
		}
		if err := leaf.CheckSignatureFrom(caCert); err != nil {
			t.Fatalf("%s leaf not signed by stack CA: %v", comp, err)
		}
		remaining := leaf.NotAfter.Sub(leaf.NotBefore)
		if remaining < 89*24*time.Hour || remaining > 91*24*time.Hour {
			t.Fatalf("%s leaf lifetime = %s, want 90d", comp, remaining)
		}
		wantSANs := ComponentDNSNames("stack-a", "ns-a", comp)
		if len(leaf.DNSNames) != len(wantSANs) {
			t.Fatalf("%s SANs = %v, want %v", comp, leaf.DNSNames, wantSANs)
		}
		for i, san := range wantSANs {
			if leaf.DNSNames[i] != san {
				t.Fatalf("%s SAN[%d] = %q, want %q", comp, i, leaf.DNSNames[i], san)
			}
		}
		if !bytes.Equal(sec.Data["ca.crt"], caSecret.Data["ca.crt"]) {
			t.Fatalf("%s leaf secret ca.crt does not match stack CA", comp)
		}
	}

	// Re-ensuring at the same time is a no-op (no mutation of leaf secrets).
	proxyBefore := leaves[ComponentTenantProxy].DeepCopy()
	if _, err := mgr.EnsureStackCertificates(ctx, stack.Name, stack.Namespace, owner); err != nil {
		t.Fatalf("second EnsureStackCertificates: %v", err)
	}
	proxyAfter := &corev1.Secret{}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: stack.Namespace, Name: proxyBefore.Name}, proxyAfter); err != nil {
		t.Fatalf("get proxy leaf: %v", err)
	}
	if !bytes.Equal(proxyBefore.Data["tls.crt"], proxyAfter.Data["tls.crt"]) {
		t.Fatal("leaf rotated before renewal window")
	}

	// Advance into the 30-day renewal window: leaf rotates, CA stays.
	clock.Advance(61 * 24 * time.Hour)
	if _, err := mgr.EnsureStackCertificates(ctx, stack.Name, stack.Namespace, owner); err != nil {
		t.Fatalf("rotation EnsureStackCertificates: %v", err)
	}
	caAfter := &corev1.Secret{}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: stack.Namespace, Name: StackCASecretName("stack-a")}, caAfter); err != nil {
		t.Fatalf("get CA: %v", err)
	}
	if !bytes.Equal(caAfter.Data["ca.crt"], caSecret.Data["ca.crt"]) {
		t.Fatal("CA must not rotate while outside renewal window")
	}
	proxyRotated := &corev1.Secret{}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: stack.Namespace, Name: proxyBefore.Name}, proxyRotated); err != nil {
		t.Fatalf("get rotated proxy leaf: %v", err)
	}
	if bytes.Equal(proxyRotated.Data["tls.crt"], proxyBefore.Data["tls.crt"]) {
		t.Fatal("leaf was not rotated inside renewal window")
	}
	rotatedLeaf := parseCertPEM(t, proxyRotated.Data["tls.crt"])
	if err := rotatedLeaf.CheckSignatureFrom(caCert); err != nil {
		t.Fatalf("rotated leaf not signed by existing CA: %v", err)
	}
	if !rotatedLeaf.NotAfter.After(clock.Now().Add(30 * 24 * time.Hour)) {
		t.Fatalf("rotated leaf expires too soon: %s", rotatedLeaf.NotAfter)
	}
}

func TestLocalStackCertManagerValidationAndForeignGuard(t *testing.T) {
	ctx := context.Background()
	mgr := &LocalStackCertManager{Client: newFakeClient()}
	if _, err := mgr.EnsureStackCertificates(ctx, "", "ns", nil); err == nil {
		t.Fatal("empty stack name must fail")
	}
	foreign := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      StackCASecretName("stack-x"),
			Namespace: "ns",
			Labels:    map[string]string{LabelManagedBy: "someone-else", LabelStack: "stack-x"},
		},
		Data: map[string][]byte{"ca.crt": []byte("not-a-ca")},
	}
	cl := newFakeClient(foreign)
	mgr = &LocalStackCertManager{Client: cl}
	if _, err := mgr.EnsureStackCertificates(ctx, "stack-x", "ns", nil); err == nil {
		t.Fatal("foreign labelled CA secret must be refused")
	}
}
