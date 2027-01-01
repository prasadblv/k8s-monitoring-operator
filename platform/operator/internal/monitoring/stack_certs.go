package monitoring

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"monitoring.platform.io/operator-core/internal/ports"
)

const (
	stackCALifetime   = 10 * 365 * 24 * time.Hour
	stackLeafLifetime = 90 * 24 * time.Hour
	stackRenewBefore  = 30 * 24 * time.Hour
)

type stackCAMaterial struct {
	cert    *x509.Certificate
	key     *ecdsa.PrivateKey
	certPEM []byte
	keyPEM  []byte
}

// LocalStackCertManager implements per-stack TLS certificate issuance and
// rotation (RD-5) using crypto/x509 self-signed CA + ECDSA P-256 leaves:
// monitoring-stack-<stack>-ca (ca.crt/ca.key, 10y), per-component leaf
// Secrets monitoring-stack-<stack>-<component>-tls and the dedicated
// monitoring-stack-<stack>-tenant-proxy-tls (90d, renewed before 30d
// remaining, SANs per ComponentDNSNames). Secret values are never logged or
// written to status.
type LocalStackCertManager struct {
	Client  client.Client
	Clock   ports.Clock
	Metrics *Metrics
	Log     logr.Logger
}

func (m *LocalStackCertManager) clock() ports.Clock {
	if m == nil || m.Clock == nil {
		return ports.RealClock{}
	}
	return m.Clock
}

func certSecretLabels(stackName, component string) map[string]string {
	return map[string]string{
		LabelManagedBy: ManagedByValue,
		LabelStack:     stackName,
		LabelComponent: component,
	}
}

func randomSerial() (*big.Int, error) {
	return rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
}

func encodeCertPEM(der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func encodeECKeyPEM(key *ecdsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("marshal EC key: %w", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), nil
}

func generateStackCA(stackName string, now time.Time) (*stackCAMaterial, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate stack CA key: %w", err)
	}
	serial, err := randomSerial()
	if err != nil {
		return nil, fmt.Errorf("generate stack CA serial: %w", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: StackCASecretName(stackName), Organization: []string{"monitoring.platform.io"}},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.Add(stackCALifetime),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, fmt.Errorf("create stack CA certificate: %w", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, fmt.Errorf("parse stack CA certificate: %w", err)
	}
	keyPEM, err := encodeECKeyPEM(key)
	if err != nil {
		return nil, err
	}
	return &stackCAMaterial{cert: cert, key: key, certPEM: encodeCertPEM(der), keyPEM: keyPEM}, nil
}

func parseStoredCA(secret *corev1.Secret, now time.Time) (*stackCAMaterial, bool) {
	if secret == nil {
		return nil, false
	}
	certBlock, _ := pem.Decode(secret.Data["ca.crt"])
	if certBlock == nil {
		return nil, false
	}
	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil || !cert.IsCA || !cert.NotAfter.After(now.Add(stackRenewBefore)) {
		return nil, false
	}
	keyBlock, _ := pem.Decode(secret.Data["ca.key"])
	if keyBlock == nil {
		return nil, false
	}
	key, err := x509.ParseECPrivateKey(keyBlock.Bytes)
	if err != nil {
		return nil, false
	}
	pub, ok := cert.PublicKey.(*ecdsa.PublicKey)
	if !ok || !pub.Equal(&key.PublicKey) {
		return nil, false
	}
	return &stackCAMaterial{cert: cert, key: key, certPEM: append([]byte(nil), secret.Data["ca.crt"]...), keyPEM: append([]byte(nil), secret.Data["ca.key"]...)}, true
}

func leafValid(secret *corev1.Secret, requiredSANs []string, ca *stackCAMaterial, now time.Time) bool {
	if secret == nil || ca == nil {
		return false
	}
	certBlock, _ := pem.Decode(secret.Data["tls.crt"])
	keyBlock, _ := pem.Decode(secret.Data["tls.key"])
	if certBlock == nil || keyBlock == nil {
		return false
	}
	leaf, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		return false
	}
	key, err := x509.ParseECPrivateKey(keyBlock.Bytes)
	if err != nil {
		return false
	}
	pub, ok := leaf.PublicKey.(*ecdsa.PublicKey)
	if !ok || !pub.Equal(&key.PublicKey) {
		return false
	}
	if !leaf.NotAfter.After(now.Add(stackRenewBefore)) || leaf.NotBefore.After(now.Add(time.Minute)) {
		return false
	}
	if err := leaf.CheckSignatureFrom(ca.cert); err != nil {
		return false
	}
	if !bytes.Equal(secret.Data["ca.crt"], ca.certPEM) {
		return false
	}
	haveSAN := map[string]bool{}
	for _, san := range leaf.DNSNames {
		haveSAN[san] = true
	}
	for _, want := range requiredSANs {
		if !haveSAN[want] {
			return false
		}
	}
	return true
}

func generateLeaf(stackName, component string, sans []string, ca *stackCAMaterial, now time.Time) (certPEM, keyPEM []byte, notAfter time.Time, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, time.Time{}, fmt.Errorf("generate %s leaf key: %w", component, err)
	}
	serial, err := randomSerial()
	if err != nil {
		return nil, nil, time.Time{}, fmt.Errorf("generate %s leaf serial: %w", component, err)
	}
	cn := ComponentServiceName(stackName, component)
	if len(sans) > 0 {
		cn = sans[0]
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: cn, Organization: []string{"monitoring.platform.io"}},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.Add(stackLeafLifetime),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		DNSNames:              append([]string(nil), sans...),
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		return nil, nil, time.Time{}, fmt.Errorf("create %s leaf certificate: %w", component, err)
	}
	keyPEM, err = encodeECKeyPEM(key)
	if err != nil {
		return nil, nil, time.Time{}, err
	}
	return encodeCertPEM(der), keyPEM, tmpl.NotAfter, nil
}

func (m *LocalStackCertManager) applyCertSecret(ctx context.Context, stackName, namespace, component, name string, owner []metav1.OwnerReference, data map[string][]byte, notAfter time.Time) error {
	labels := certSecretLabels(stackName, component)
	annotations := map[string]string{AnnotationCertExpiresAt: notAfter.UTC().Format(time.RFC3339Nano)}
	desired := &corev1.Secret{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: namespace, Labels: labels, Annotations: annotations, OwnerReferences: owner,
		},
		Type: corev1.SecretTypeOpaque,
		Data: data,
	}
	existing := &corev1.Secret{}
	err := m.Client.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, existing)
	if err != nil {
		if apierrors.IsNotFound(err) {
			if cerr := m.Client.Create(ctx, desired); cerr != nil {
				return fmt.Errorf("create certificate Secret %s/%s: %w", namespace, name, cerr)
			}
			return nil
		}
		return fmt.Errorf("get certificate Secret %s/%s: %w", namespace, name, err)
	}
	if labels := existing.Labels; labels != nil {
		if mb, ok := labels[LabelManagedBy]; ok && mb != ManagedByValue {
			return fmt.Errorf("refusing to update certificate Secret %s/%s: foreign managed-by marker", namespace, name)
		}
		if st, ok := labels[LabelStack]; ok && st != stackName {
			return fmt.Errorf("refusing to update certificate Secret %s/%s: foreign stack marker", namespace, name)
		}
	}
	changedData := !secretDataEqual(existing.Data, data)
	changedMeta := len(existing.OwnerReferences) == 0 && len(owner) > 0 || !labelsSubset(existing.Labels, labels) || !annotationsEqual(existing.Annotations, annotations)
	if !changedData && !changedMeta {
		return nil
	}
	updated := existing.DeepCopy()
	updated.Labels = labels
	updated.Annotations = annotations
	updated.OwnerReferences = mergeOwnerRefs(existing.OwnerReferences, owner)
	if updated.Type == "" {
		updated.Type = corev1.SecretTypeOpaque
	}
	if changedData {
		updated.Data = data
	}
	if err := m.Client.Update(ctx, updated); err != nil {
		return fmt.Errorf("update certificate Secret %s/%s: %w", namespace, name, err)
	}
	return nil
}

func secretDataEqual(a, b map[string][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		bv, ok := b[k]
		if !ok || !bytes.Equal(v, bv) {
			return false
		}
	}
	return true
}

func labelsSubset(have, want map[string]string) bool {
	for k, v := range want {
		if have[k] != v {
			return false
		}
	}
	return true
}

func annotationsEqual(have, want map[string]string) bool {
	if len(have) != len(want) {
		return false
	}
	for k, v := range want {
		if have[k] != v {
			return false
		}
	}
	return true
}

// EnsureStackCertificates issues or rotates the per-stack CA and leaf Secrets
// and returns the deterministic Secret references (RD-5).
func (m *LocalStackCertManager) EnsureStackCertificates(ctx context.Context, stackName, namespace string, owner []metav1.OwnerReference) ([]CertificateReference, error) {
	if stackName == "" || namespace == "" {
		return nil, fmt.Errorf("stack name and namespace are required for certificate issuance")
	}
	if m == nil || m.Client == nil {
		return nil, fmt.Errorf("stack certificate manager client is not configured")
	}
	now := m.clock().Now().UTC()
	caName := StackCASecretName(stackName)
	existingCA := &corev1.Secret{}
	caSecretExists := true
	if err := m.Client.Get(ctx, types.NamespacedName{Namespace: namespace, Name: caName}, existingCA); err != nil {
		if apierrors.IsNotFound(err) {
			caSecretExists = false
		} else {
			return nil, fmt.Errorf("get stack CA Secret %s/%s: %w", namespace, caName, err)
		}
	}
	var ca *stackCAMaterial
	caChanged := false
	if caSecretExists {
		if parsed, ok := parseStoredCA(existingCA, now); ok {
			ca = parsed
		}
	}
	if ca == nil {
		generated, err := generateStackCA(stackName, now)
		if err != nil {
			return nil, err
		}
		ca = generated
		caChanged = true
		if err := m.applyCertSecret(ctx, stackName, namespace, "ca", caName, owner, map[string][]byte{
			"ca.crt": ca.certPEM,
			"ca.key": ca.keyPEM,
		}, ca.cert.NotAfter); err != nil {
			return nil, err
		}
	}
	refs := CertificateReferences(stackName, namespace)
	for _, ref := range refs {
		if ref.Component == "ca" {
			continue
		}
		leafName := ref.SecretName
		existing := &corev1.Secret{}
		leafExists := true
		if err := m.Client.Get(ctx, types.NamespacedName{Namespace: namespace, Name: leafName}, existing); err != nil {
			if apierrors.IsNotFound(err) {
				leafExists = false
			} else {
				return nil, fmt.Errorf("get leaf certificate Secret %s/%s: %w", namespace, leafName, err)
			}
		}
		if leafExists && !caChanged && leafValid(existing, ref.SANs, ca, now) {
			continue
		}
		certPEM, keyPEM, notAfter, err := generateLeaf(stackName, ref.Component, ref.SANs, ca, now)
		if err != nil {
			return nil, err
		}
		if err := m.applyCertSecret(ctx, stackName, namespace, ref.Component, leafName, owner, map[string][]byte{
			"tls.crt": certPEM,
			"tls.key": keyPEM,
			"ca.crt":  ca.certPEM,
		}, notAfter); err != nil {
			return nil, err
		}
	}
	return refs, nil
}

var _ StackCertManager = (*LocalStackCertManager)(nil)
