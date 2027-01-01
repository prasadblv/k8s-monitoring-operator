package monitoring

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func TestEnsureGrafanaAdminSecretCreateAndReuse(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	owner := []metav1.OwnerReference{{Kind: "MonitoringStack", Name: "stack-a", UID: types.UID("uid-1")}}
	sec, rotated, err := EnsureGrafanaAdminSecret("ns-a", "stack-a", nil, now, owner)
	if err != nil {
		t.Fatalf("create admin secret: %v", err)
	}
	if !rotated {
		t.Fatal("new secret must report rotated=true")
	}
	if sec.Name != "monitoring-stack-stack-a-grafana-admin" || sec.Namespace != "ns-a" {
		t.Fatalf("secret name/namespace wrong: %s/%s", sec.Namespace, sec.Name)
	}
	if string(sec.Data[GrafanaAdminUserKey]) != "admin" {
		t.Fatalf("admin-user = %q", sec.Data[GrafanaAdminUserKey])
	}
	password := string(sec.Data[GrafanaAdminPasswordKey])
	decoded, derr := base64.StdEncoding.DecodeString(password)
	if derr != nil || len(decoded) != SecretTokenBytes {
		t.Fatalf("admin-password must be base64 of 32 bytes: len=%d err=%v", len(decoded), derr)
	}
	if sec.Labels[LabelManagedBy] != ManagedByValue || sec.Labels[LabelStack] != "stack-a" {
		t.Fatalf("secret labels wrong: %+v", sec.Labels)
	}
	if len(sec.OwnerReferences) != 1 {
		t.Fatalf("owner references missing: %+v", sec.OwnerReferences)
	}
	if sec.Annotations[AnnotationCredentialRotatedAt] != now.Format(time.RFC3339) {
		t.Fatalf("rotated-at annotation wrong: %+v", sec.Annotations)
	}

	// Reuse within 90 days.
	reuse, rotated, err := EnsureGrafanaAdminSecret("ns-a", "stack-a", sec, now.Add(10*24*time.Hour), owner)
	if err != nil {
		t.Fatalf("reuse: %v", err)
	}
	if rotated {
		t.Fatal("must not rotate before 90 days")
	}
	if string(reuse.Data[GrafanaAdminPasswordKey]) != password {
		t.Fatal("reuse must keep the same password")
	}
	// Rotate after 90 days.
	rotatedSec, rotated, err := EnsureGrafanaAdminSecret("ns-a", "stack-a", sec, now.Add(91*24*time.Hour), owner)
	if err != nil {
		t.Fatalf("rotate: %v", err)
	}
	if !rotated || string(rotatedSec.Data[GrafanaAdminPasswordKey]) == password {
		t.Fatal("secret must rotate after 90 days with a new password")
	}
	if rotatedSec.ResourceVersion != sec.ResourceVersion {
		// no resource version on the in-memory fixture; rotation keeps existing RV
		_ = rotatedSec
	}
	// Missing/short password triggers rotation even within the window.
	short := sec.DeepCopy()
	short.Data[GrafanaAdminPasswordKey] = []byte(base64.StdEncoding.EncodeToString([]byte("short")))
	if _, rotated, err := EnsureGrafanaAdminSecret("ns-a", "stack-a", short, now.Add(time.Hour), owner); err != nil || !rotated {
		t.Fatalf("short password must rotate: rotated=%v err=%v", rotated, err)
	}
	missing := sec.DeepCopy()
	delete(missing.Data, GrafanaAdminPasswordKey)
	if _, rotated, err := EnsureGrafanaAdminSecret("ns-a", "stack-a", missing, now.Add(time.Hour), owner); err != nil || !rotated {
		t.Fatalf("missing password must rotate: rotated=%v err=%v", rotated, err)
	}
	// Existing secret with missing admin-user gets admin-user restored.
	noUser := sec.DeepCopy()
	delete(noUser.Data, GrafanaAdminUserKey)
	fixed, rotated, err := EnsureGrafanaAdminSecret("ns-a", "stack-a", noUser, now.Add(time.Hour), owner)
	if err != nil || rotated || string(fixed.Data[GrafanaAdminUserKey]) != "admin" {
		t.Fatalf("admin-user repair wrong: rotated=%v user=%q err=%v", rotated, fixed.Data[GrafanaAdminUserKey], err)
	}
}

func TestEnsureTenantProxyTokenSecret(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	owner := []metav1.OwnerReference{{Kind: "MonitoringStack", Name: "stack-b", UID: types.UID("uid-b")}}
	sec, rotated, err := EnsureTenantProxyTokenSecret("ns-b", "stack-b", nil, now, owner)
	if err != nil || !rotated {
		t.Fatalf("create token secret: rotated=%v err=%v", rotated, err)
	}
	if sec.Name != "monitoring-stack-stack-b-tenant-proxy-token" {
		t.Fatalf("token secret name = %s", sec.Name)
	}
	decoded, derr := base64.StdEncoding.DecodeString(string(sec.Data[TenantProxyTokenKey]))
	if derr != nil || len(decoded) != SecretTokenBytes {
		t.Fatalf("token must be base64 32 bytes: %v", derr)
	}
	reuse, rotated, err := EnsureTenantProxyTokenSecret("ns-b", "stack-b", sec, now.Add(time.Hour), owner)
	if err != nil || rotated || string(reuse.Data[TenantProxyTokenKey]) != string(sec.Data[TenantProxyTokenKey]) {
		t.Fatalf("token reuse wrong: rotated=%v err=%v", rotated, err)
	}
	rotatedSec, rotated, err := EnsureTenantProxyTokenSecret("ns-b", "stack-b", sec, now.Add(91*24*time.Hour), owner)
	if err != nil || !rotated || string(rotatedSec.Data[TenantProxyTokenKey]) == string(sec.Data[TenantProxyTokenKey]) {
		t.Fatal("token must rotate after 90 days")
	}
	// Two generated values are distinct.
	a, _ := GenerateRandomSecret(32)
	b, _ := GenerateRandomSecret(32)
	if string(a) == string(b) {
		t.Fatal("random secrets must be unique")
	}
	if got, err := GenerateRandomSecret(0); err != nil || len(got) == 0 {
		t.Fatalf("zero size should default: %v", err)
	}
}

func TestCertificateReferencesAndNames(t *testing.T) {
	if got := ComponentDNSNames("stack-a", "ns-a", "prometheus"); len(got) != 4 ||
		got[0] != "monitoring-stack-stack-a-prometheus" ||
		got[1] != "monitoring-stack-stack-a-prometheus.ns-a" ||
		got[2] != "monitoring-stack-stack-a-prometheus.ns-a.svc" ||
		got[3] != "monitoring-stack-stack-a-prometheus.ns-a.svc.cluster.local" {
		t.Fatalf("DNS names wrong: %v", got)
	}
	refs := CertificateReferences("stack-a", "ns-a")
	if len(refs) != 1+len(TLSComponents) {
		t.Fatalf("expected CA + %d leaf refs, got %d", len(TLSComponents), len(refs))
	}
	if refs[0].Component != "ca" || refs[0].SecretName != "monitoring-stack-stack-a-ca" || refs[0].Keys[0] != "ca.crt" {
		t.Fatalf("CA reference wrong: %+v", refs[0])
	}
	foundProxy := false
	for _, ref := range refs {
		if ref.Component == "tenant-proxy" {
			foundProxy = true
			if ref.SecretName != "monitoring-stack-stack-a-tenant-proxy-tls" {
				t.Fatalf("proxy leaf secret name = %s", ref.SecretName)
			}
			if len(ref.SANs) != 4 || ref.SANs[3] != "monitoring-stack-stack-a-tenant-proxy.ns-a.svc.cluster.local" {
				t.Fatalf("proxy SANs wrong: %v", ref.SANs)
			}
		}
		for _, san := range ref.SANs {
			if strings.Contains(san, "tenant-proxy") && ref.Component != "tenant-proxy" {
				t.Fatalf("proxy SAN leaked into component %s: %v", ref.Component, ref.SANs)
			}
		}
	}
	if !foundProxy {
		t.Fatal("tenant-proxy certificate reference missing")
	}
	gotRefs, err := (ReferenceOnlyStackCertManager{}).EnsureStackCertificates(context.Background(), "stack-a", "ns-a", nil)
	if err != nil || len(gotRefs) != len(refs) {
		t.Fatalf("reference-only cert manager wrong: %v", err)
	}
}

func TestClientSecretReaderAndTokenProvider(t *testing.T) {
	cl := newFakeClient(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "s1", Namespace: "ns-a"},
		Data:       map[string][]byte{TenantProxyTokenKey: []byte("tok-value")},
	})
	reader := ClientSecretReader{Reader: cl}
	sec, err := reader.GetSecret(context.Background(), "ns-a", "s1")
	if err != nil || string(sec.Data[TenantProxyTokenKey]) != "tok-value" {
		t.Fatalf("get existing secret: %v", err)
	}
	_, err = reader.GetSecret(context.Background(), "ns-a", "missing")
	if !errors.Is(err, ErrSecretUnavailable) {
		t.Fatalf("missing secret error = %v", err)
	}
	if _, err := (ClientSecretReader{}).GetSecret(context.Background(), "ns-a", "s1"); err == nil {
		t.Fatal("nil reader must fail")
	}
	provider := SecretTokenProvider{Secrets: ClientSecretReader{Reader: cl}, Namespace: "ns-a", SecretName: "s1"}
	tok, err := provider.Token(context.Background())
	if err != nil || tok != "tok-value" {
		t.Fatalf("token provider = %q err=%v", tok, err)
	}
	bad := SecretTokenProvider{Secrets: ClientSecretReader{Reader: cl}, Namespace: "ns-a", SecretName: "missing"}
	if _, err := bad.Token(context.Background()); !errors.Is(err, ErrProxyUnauthorized) {
		t.Fatalf("missing token error = %v", err)
	}
	empty := SecretTokenProvider{Secrets: newMemSecretReader(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "s2", Namespace: "ns-a"}, Data: map[string][]byte{}}), Namespace: "ns-a", SecretName: "s2"}
	if _, err := empty.Token(context.Background()); !errors.Is(err, ErrProxyUnauthorized) {
		t.Fatalf("empty token error = %v", err)
	}
	if _, err := (SecretTokenProvider{}).Token(context.Background()); !errors.Is(err, ErrProxyUnauthorized) {
		t.Fatal("nil secrets provider must fail closed")
	}
	static := StaticTokenProvider{TokenValue: "static"}
	if v, err := static.Token(context.Background()); err != nil || v != "static" {
		t.Fatalf("static token = %q err=%v", v, err)
	}
	if _, err := (StaticTokenProvider{}).Token(context.Background()); err == nil {
		t.Fatal("empty static token must fail")
	}
}
