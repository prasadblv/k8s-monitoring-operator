package audit

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Persistent anchor signing key material names and data keys. The private key
// lives in a Secret; the public key is published in a ConfigMap beside the
// anchors so any replica or external verifier can validate anchors across
// restarts and leader failover.
const (
	SigningKeySecretName    = "operator-audit-anchor-signing-key"
	PublicKeysConfigMapName = "operator-audit-anchor-public-keys"
	SigningKeyDataKey       = "ed25519-private-key"
	PublicKeyDataKey        = "ed25519-public-key"
	KeyIDDataKey            = "key-id"
)

// KubeKeyStore persists the anchor signing key in a Secret and publishes the
// corresponding public keys in a ConfigMap.
type KubeKeyStore struct {
	Client        client.Client
	Namespace     string
	SecretName    string
	ConfigMapName string
}

// NewKubeKeyStore builds a Kubernetes-backed signing key store.
func NewKubeKeyStore(c client.Client, namespace string) *KubeKeyStore {
	return &KubeKeyStore{
		Client:        c,
		Namespace:     namespace,
		SecretName:    SigningKeySecretName,
		ConfigMapName: PublicKeysConfigMapName,
	}
}

func (s *KubeKeyStore) secretName() string {
	if s.SecretName != "" {
		return s.SecretName
	}
	return SigningKeySecretName
}

func (s *KubeKeyStore) configMapName() string {
	if s.ConfigMapName != "" {
		return s.ConfigMapName
	}
	return PublicKeysConfigMapName
}

// KeyID derives a stable identifier from an Ed25519 public key.
func KeyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return "anchor-key-" + hex.EncodeToString(sum[:8])
}

// EnsureSigner loads the persisted signing key or creates one on first use,
// publishes its public key, and returns a signer whose ID is the persistent key
// id (never a per-process identity). A pre-created empty Secret (the
// bootstrap manifest) is populated via update because RBAC is
// resourceNames-scoped and does not grant create.
func (s *KubeKeyStore) EnsureSigner(ctx context.Context) (*Ed25519Signer, error) {
	if s == nil || s.Client == nil {
		return nil, fmt.Errorf("anchor key store has no client")
	}
	secret := &corev1.Secret{}
	err := s.Client.Get(ctx, types.NamespacedName{Namespace: s.Namespace, Name: s.secretName()}, secret)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("get anchor signing key secret %s/%s: %w", s.Namespace, s.secretName(), err)
		}
		secret, err = s.createSignerSecret(ctx)
		if err != nil {
			return nil, err
		}
	} else if len(secret.Data[SigningKeyDataKey]) == 0 {
		data, genErr := generateSignerData()
		if genErr != nil {
			return nil, genErr
		}
		secret.Data = data
		if updateErr := s.Client.Update(ctx, secret); updateErr != nil {
			return nil, fmt.Errorf("populate pre-created anchor signing key secret %s/%s: %w", s.Namespace, s.secretName(), updateErr)
		}
	}
	signer, err := signerFromSecret(secret)
	if err != nil {
		return nil, err
	}
	if err := s.publishPublicKey(ctx, signer); err != nil {
		return nil, err
	}
	return signer, nil
}

func generateSignerData() (map[string][]byte, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate anchor signing key: %w", err)
	}
	return map[string][]byte{
		SigningKeyDataKey: priv,
		PublicKeyDataKey:  pub,
		KeyIDDataKey:      []byte(KeyID(pub)),
	}, nil
}

func (s *KubeKeyStore) createSignerSecret(ctx context.Context) (*corev1.Secret, error) {
	data, err := generateSignerData()
	if err != nil {
		return nil, err
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: s.Namespace,
			Name:      s.secretName(),
			Labels:    map[string]string{"app.kubernetes.io/name": "operator-core", "monitoring.platform.io/component": "audit-anchor-key"},
		},
		Type: corev1.SecretTypeOpaque,
		Data: data,
	}
	if err := s.Client.Create(ctx, secret); err != nil {
		if apierrors.IsAlreadyExists(err) {
			existing := &corev1.Secret{}
			if getErr := s.Client.Get(ctx, types.NamespacedName{Namespace: s.Namespace, Name: s.secretName()}, existing); getErr != nil {
				return nil, fmt.Errorf("read existing anchor signing key secret %s/%s: %w", s.Namespace, s.secretName(), getErr)
			}
			return existing, nil
		}
		if apierrors.IsForbidden(err) {
			return nil, fmt.Errorf("create anchor signing key secret %s/%s: pre-create %s (RBAC is resourceNames-scoped and does not grant create): %w", s.Namespace, s.secretName(), s.secretName(), err)
		}
		return nil, fmt.Errorf("create anchor signing key secret %s/%s: %w", s.Namespace, s.secretName(), err)
	}
	return secret, nil
}

func signerFromSecret(secret *corev1.Secret) (*Ed25519Signer, error) {
	priv := secret.Data[SigningKeyDataKey]
	if len(priv) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("anchor signing key secret %s/%s has invalid private key size %d", secret.Namespace, secret.Name, len(priv))
	}
	pub := ed25519.PrivateKey(priv).Public().(ed25519.PublicKey)
	if stored := secret.Data[PublicKeyDataKey]; len(stored) > 0 && !bytesEqual(stored, pub) {
		return nil, fmt.Errorf("anchor signing key secret %s/%s public key does not match private key", secret.Namespace, secret.Name)
	}
	keyID := string(secret.Data[KeyIDDataKey])
	if keyID == "" {
		keyID = KeyID(pub)
	}
	return NewEd25519SignerFromKey(keyID, ed25519.PrivateKey(priv))
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (s *KubeKeyStore) publishPublicKey(ctx context.Context, signer *Ed25519Signer) error {
	encoded := base64.StdEncoding.EncodeToString(signer.PublicKey())
	cm := &corev1.ConfigMap{}
	err := s.Client.Get(ctx, types.NamespacedName{Namespace: s.Namespace, Name: s.configMapName()}, cm)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("get anchor public keys configmap %s/%s: %w", s.Namespace, s.configMapName(), err)
		}
		cm = &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: s.Namespace,
				Name:      s.configMapName(),
				Labels:    map[string]string{"app.kubernetes.io/name": "operator-core", "monitoring.platform.io/component": "audit-anchor-key"},
			},
			Data: map[string]string{signer.ID(): encoded},
		}
		if err := s.Client.Create(ctx, cm); err != nil {
			if apierrors.IsAlreadyExists(err) {
				existing := &corev1.ConfigMap{}
				if getErr := s.Client.Get(ctx, types.NamespacedName{Namespace: s.Namespace, Name: s.configMapName()}, existing); getErr != nil {
					return fmt.Errorf("read existing anchor public keys configmap: %w", getErr)
				}
				cm = existing
			} else if apierrors.IsForbidden(err) {
				return fmt.Errorf("create anchor public keys configmap %s/%s: pre-create %s (RBAC is resourceNames-scoped and does not grant create): %w", s.Namespace, s.configMapName(), s.configMapName(), err)
			} else {
				return fmt.Errorf("create anchor public keys configmap %s/%s: %w", s.Namespace, s.configMapName(), err)
			}
		} else {
			return nil
		}
	}
	if cm.Data == nil {
		cm.Data = map[string]string{}
	}
	if cm.Data[signer.ID()] == encoded {
		return nil
	}
	cm.Data[signer.ID()] = encoded
	if err := s.Client.Update(ctx, cm); err != nil {
		return fmt.Errorf("update anchor public keys configmap %s/%s: %w", s.Namespace, s.configMapName(), err)
	}
	return nil
}

// LoadKeyring builds verification material from the published ConfigMap plus
// an optional current signer. Anchors carry SignedBy key ids so a keyring can
// verify anchors signed before a restart or by a previous leader.
func (s *KubeKeyStore) LoadKeyring(ctx context.Context, current *Ed25519Signer) (*Keyring, error) {
	if s == nil || s.Client == nil {
		return nil, fmt.Errorf("anchor key store has no client")
	}
	kr := NewKeyring(current)
	cm := &corev1.ConfigMap{}
	err := s.Client.Get(ctx, types.NamespacedName{Namespace: s.Namespace, Name: s.configMapName()}, cm)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return kr, nil
		}
		return nil, fmt.Errorf("get anchor public keys configmap %s/%s: %w", s.Namespace, s.configMapName(), err)
	}
	for keyID, encoded := range cm.Data {
		if err := kr.AddEncoded(keyID, encoded); err != nil {
			return nil, err
		}
	}
	return kr, nil
}

// Keyring holds Ed25519 public keys by key id and optionally a current signer.
type Keyring struct {
	keys    map[string]ed25519.PublicKey
	current *Ed25519Signer
}

// NewKeyring constructs a keyring, optionally seeded with a current signer.
func NewKeyring(current *Ed25519Signer) *Keyring {
	kr := &Keyring{keys: map[string]ed25519.PublicKey{}}
	if current != nil {
		kr.keys[current.ID()] = current.PublicKey()
		kr.current = current
	}
	return kr
}

// AddEncoded registers a base64-encoded Ed25519 public key.
func (k *Keyring) AddEncoded(keyID, encoded string) error {
	if keyID == "" {
		return fmt.Errorf("anchor public key id is required")
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return fmt.Errorf("decode anchor public key %s: %w", keyID, err)
	}
	if len(raw) != ed25519.PublicKeySize {
		return fmt.Errorf("anchor public key %s has invalid size %d", keyID, len(raw))
	}
	k.keys[keyID] = ed25519.PublicKey(raw)
	return nil
}

// ID returns the current signer key id.
func (k *Keyring) ID() string {
	if k.current != nil {
		return k.current.ID()
	}
	return ""
}

// Sign signs with the current signer.
func (k *Keyring) Sign(payload []byte) (string, error) {
	if k.current == nil {
		return "", fmt.Errorf("keyring has no signing key")
	}
	return k.current.Sign(payload)
}

// Verify verifies a signature using the current signer key, or the only known
// key when no current signer is configured.
func (k *Keyring) Verify(payload []byte, signature string) error {
	if k.current != nil {
		return k.current.Verify(payload, signature)
	}
	if len(k.keys) == 1 {
		for id := range k.keys {
			return k.VerifyByID(id, payload, signature)
		}
	}
	return fmt.Errorf("%w: keyring has no unambiguous verification key", ErrTamperDetected)
}

// VerifyByID verifies a signature using the public key registered for keyID.
func (k *Keyring) VerifyByID(keyID string, payload []byte, signature string) error {
	pub, ok := k.keys[keyID]
	if !ok {
		return fmt.Errorf("%w: anchor signed by unknown key id %q", ErrTamperDetected, keyID)
	}
	sig, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return fmt.Errorf("%w: decode anchor signature: %v", ErrTamperDetected, err)
	}
	if !ed25519.Verify(pub, payload, sig) {
		return fmt.Errorf("%w: anchor signature verification failed for key %s", ErrTamperDetected, keyID)
	}
	return nil
}

var _ Signer = (*Keyring)(nil)
