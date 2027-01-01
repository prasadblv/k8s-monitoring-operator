package certs

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Secret annotations recording bundle metadata.
const (
	AnnotationSource  = "monitoring.platform.io/cert-source"
	AnnotationExpires = "monitoring.platform.io/cert-expires-at"
	AnnotationDNS     = "monitoring.platform.io/cert-dns-names"
)

// KubeStore persists TLS bundles in Kubernetes Secrets (type kubernetes.io/tls).
type KubeStore struct {
	Client    client.Client
	Namespace string
}

// NewKubeStore builds a Kubernetes Secret-backed store.
func NewKubeStore(c client.Client, namespace string) *KubeStore {
	return &KubeStore{Client: c, Namespace: namespace}
}

// Load reads the named TLS Secret; missing secrets return nil, nil.
func (s *KubeStore) Load(ctx context.Context, name string) (*Bundle, error) {
	secret := &corev1.Secret{}
	err := s.Client.Get(ctx, types.NamespacedName{Namespace: s.Namespace, Name: name}, secret)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("get TLS secret %s/%s: %w", s.Namespace, name, err)
	}
	bundle := &Bundle{
		CertPEM: append([]byte(nil), secret.Data[corev1.TLSCertKey]...),
		KeyPEM:  append([]byte(nil), secret.Data[corev1.TLSPrivateKeyKey]...),
		CAPEM:   append([]byte(nil), secret.Data["ca.crt"]...),
		Source:  secret.Annotations[AnnotationSource],
	}
	if raw := secret.Annotations[AnnotationExpires]; raw != "" {
		if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			bundle.ExpiresAt = t
		}
	}
	if raw := secret.Annotations[AnnotationDNS]; raw != "" {
		_ = json.Unmarshal([]byte(raw), &bundle.DNSNames)
	}
	return bundle, nil
}

// Save creates or updates the TLS Secret.
func (s *KubeStore) Save(ctx context.Context, name string, bundle *Bundle) error {
	dns, _ := json.Marshal(bundle.DNSNames)
	secret := &corev1.Secret{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{
			Namespace: s.Namespace,
			Name:      name,
			Annotations: map[string]string{
				AnnotationSource:  bundle.Source,
				AnnotationExpires: bundle.ExpiresAt.UTC().Format(time.RFC3339Nano),
				AnnotationDNS:     string(dns),
			},
		},
		Type: corev1.SecretTypeTLS,
		Data: map[string][]byte{
			corev1.TLSCertKey:       bundle.CertPEM,
			corev1.TLSPrivateKeyKey: bundle.KeyPEM,
			"ca.crt":                bundle.CAPEM,
		},
	}
	existing := &corev1.Secret{}
	err := s.Client.Get(ctx, types.NamespacedName{Namespace: s.Namespace, Name: name}, existing)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("get TLS secret %s/%s: %w", s.Namespace, name, err)
		}
		if err := s.Client.Create(ctx, secret); err != nil {
			if apierrors.IsForbidden(err) {
				return fmt.Errorf("create TLS secret %s/%s: pre-create %s (RBAC is resourceNames-scoped and does not grant create): %w", s.Namespace, name, name, err)
			}
			return fmt.Errorf("create TLS secret %s/%s: %w", s.Namespace, name, err)
		}
		return nil
	}
	// The bootstrap manifest may pre-create the Secret as Opaque with empty
	// data; populate it in place without changing its immutable type.
	if existing.Type == "" {
		existing.Type = secret.Type
	}
	existing.Data = secret.Data
	if existing.Annotations == nil {
		existing.Annotations = map[string]string{}
	}
	for k, v := range secret.Annotations {
		existing.Annotations[k] = v
	}
	if err := s.Client.Update(ctx, existing); err != nil {
		return fmt.Errorf("update TLS secret %s/%s: %w", s.Namespace, name, err)
	}
	return nil
}

// DetectCertManager reports whether the cert-manager Certificate CRD is
// installed, used to decide between cert-manager and self-managed rotation.
func DetectCertManager(c client.Client) func(context.Context) bool {
	return func(context.Context) bool {
		if c == nil {
			return false
		}
		_, err := c.RESTMapper().RESTMapping(schema.GroupKind{Group: "cert-manager.io", Kind: "Certificate"}, "v1")
		return err == nil
	}
}
