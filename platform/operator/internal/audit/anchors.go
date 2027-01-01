package audit

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"sort"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/observability"
	"monitoring.platform.io/operator-core/internal/ports"
)

// Signer signs and verifies audit anchor payloads.
type Signer interface {
	Sign(payload []byte) (string, error)
	Verify(payload []byte, signature string) error
	ID() string
}

// Ed25519Signer signs anchor payloads with an Ed25519 key.
type Ed25519Signer struct {
	id   string
	priv ed25519.PrivateKey
	pub  ed25519.PublicKey
}

// NewEd25519Signer generates a fresh Ed25519 signer. Keys are never logged.
func NewEd25519Signer(id string) (*Ed25519Signer, error) {
	if id == "" {
		return nil, fmt.Errorf("signer id is required")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate ed25519 key: %w", err)
	}
	return &Ed25519Signer{id: id, priv: priv, pub: pub}, nil
}

// NewEd25519SignerFromKey wraps an existing private key.
func NewEd25519SignerFromKey(id string, priv ed25519.PrivateKey) (*Ed25519Signer, error) {
	if id == "" {
		return nil, fmt.Errorf("signer id is required")
	}
	if len(priv) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("invalid ed25519 private key size")
	}
	pub, _ := priv.Public().(ed25519.PublicKey)
	return &Ed25519Signer{id: id, priv: priv, pub: pub}, nil
}

// ID returns the signer identity recorded in SignedBy.
func (s *Ed25519Signer) ID() string { return s.id }

// PublicKey returns a copy of the Ed25519 public key used for verification.
func (s *Ed25519Signer) PublicKey() ed25519.PublicKey {
	if s == nil {
		return nil
	}
	return append(ed25519.PublicKey(nil), s.pub...)
}

// KeyIDVerifier resolves the verification key by the anchor's SignedBy key id.
// Keyrings implement it so anchors signed by a previous leader or before a
// restart remain verifiable.
type KeyIDVerifier interface {
	VerifyByID(keyID string, payload []byte, signature string) error
}

// Sign returns a base64 Ed25519 signature over payload.
func (s *Ed25519Signer) Sign(payload []byte) (string, error) {
	if s == nil || len(s.priv) != ed25519.PrivateKeySize {
		return "", fmt.Errorf("signer is not initialised")
	}
	return base64.StdEncoding.EncodeToString(ed25519.Sign(s.priv, payload)), nil
}

// Verify checks a base64 Ed25519 signature over payload.
func (s *Ed25519Signer) Verify(payload []byte, signature string) error {
	if s == nil || len(s.pub) != ed25519.PublicKeySize {
		return fmt.Errorf("signer is not initialised")
	}
	sig, err := base64.StdEncoding.DecodeString(signature)
	if err != nil {
		return fmt.Errorf("%w: decode anchor signature: %v", ErrTamperDetected, err)
	}
	if !ed25519.Verify(s.pub, payload, sig) {
		return fmt.Errorf("%w: anchor signature verification failed", ErrTamperDetected)
	}
	return nil
}

// Anchorer seals replica segment heads into signed anchor records. It runs
// under leader election and never blocks admission requests.
type Anchorer struct {
	Store   Store
	Clock   ports.Clock
	Signer  Signer
	Metrics *observability.Metrics
}

// Seal creates a signed anchor for every replica whose head is not yet
// anchored. It is idempotent: re-sealing an unchanged head is a no-op.
func (a *Anchorer) Seal(ctx context.Context) ([]v1alpha1.AuditAnchor, error) {
	if a.Signer == nil {
		return nil, fmt.Errorf("anchorer requires a signer")
	}
	if a.Clock == nil {
		a.Clock = ports.RealClock{}
	}
	now := a.Clock.Now().UTC()
	replicas, err := a.Store.ListReplicas(ctx)
	if err != nil {
		a.failure()
		return nil, fmt.Errorf("list audit replicas: %w", err)
	}
	existingAnchors, err := a.Store.ListAnchors(ctx)
	if err != nil {
		a.failure()
		return nil, fmt.Errorf("list audit anchors: %w", err)
	}
	anchored := map[string]int64{}
	for _, an := range existingAnchors {
		if an.Spec.SegmentSequence > anchored[an.Spec.ReplicaId] {
			anchored[an.Spec.ReplicaId] = an.Spec.SegmentSequence
		}
	}
	var sealed []v1alpha1.AuditAnchor
	for _, replica := range replicas {
		entries, err := a.Store.List(ctx, replica)
		if err != nil {
			a.failure()
			return sealed, fmt.Errorf("list audit segment %s: %w", replica, err)
		}
		if len(entries) == 0 {
			continue
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].SegmentSequence < entries[j].SegmentSequence })
		head := entries[len(entries)-1]
		if anchored[replica] >= head.SegmentSequence {
			continue
		}
		spec := v1alpha1.AuditAnchorSpec{
			AnchorId:        AnchorID(replica, head.SegmentSequence),
			ReplicaId:       replica,
			SegmentSequence: head.SegmentSequence,
			HeadDigest:      head.Digest,
			SignedBy:        a.Signer.ID(),
			SignedAt:        metav1.NewTime(now),
		}
		sig, err := a.Signer.Sign([]byte(spec.CanonicalAnchorPayload()))
		if err != nil {
			a.failure()
			return sealed, fmt.Errorf("sign audit anchor for replica %s: %w", replica, err)
		}
		spec.Signature = sig
		anchor := v1alpha1.AuditAnchor{
			TypeMeta:   metaType("AuditAnchor"),
			ObjectMeta: objMeta(AnchorName(spec.AnchorId), nil),
			Spec:       spec,
		}
		if err := a.Store.SaveAnchor(ctx, anchor); err != nil {
			a.failure()
			return sealed, fmt.Errorf("save audit anchor %s: %w", spec.AnchorId, err)
		}
		sealed = append(sealed, anchor)
	}
	if a.Metrics != nil {
		a.Metrics.AuditAnchorLagSeconds.Set(0)
	}
	return sealed, nil
}

func (a *Anchorer) failure() {
	if a.Metrics != nil {
		a.Metrics.AuditAnchorFailures.Inc()
	}
}

// AnchorID returns the deterministic anchor identifier for a segment head.
func AnchorID(replicaID string, seq int64) string {
	return fmt.Sprintf("anchor-%s-%d", sanitize(replicaID), seq)
}

// VerifyAnchors validates signatures, head linkage and ordering of anchors
// against the supplied per-replica entries. Tampering with an anchor, pointing
// an anchor at a missing entry, or reordering/duplicating anchors is detected.
func VerifyAnchors(anchors []v1alpha1.AuditAnchor, entriesByReplica map[string][]Entry, signer Signer) error {
	if signer == nil {
		return fmt.Errorf("%w: no signer supplied for anchor verification", ErrTamperDetected)
	}
	byReplica := map[string][]v1alpha1.AuditAnchor{}
	for _, an := range anchors {
		if an.Spec.ReplicaId == "" || an.Spec.SegmentSequence < 1 || an.Spec.HeadDigest == "" {
			return fmt.Errorf("%w: anchor %s is incomplete", ErrTamperDetected, an.Spec.AnchorId)
		}
		if an.Spec.SignedAt.IsZero() {
			return fmt.Errorf("%w: anchor %s has no signedAt", ErrTamperDetected, an.Spec.AnchorId)
		}
		var verifyErr error
		if kv, ok := signer.(KeyIDVerifier); ok {
			verifyErr = kv.VerifyByID(an.Spec.SignedBy, []byte(an.Spec.CanonicalAnchorPayload()), an.Spec.Signature)
		} else {
			verifyErr = signer.Verify([]byte(an.Spec.CanonicalAnchorPayload()), an.Spec.Signature)
		}
		if verifyErr != nil {
			return fmt.Errorf("anchor %s: %w", an.Spec.AnchorId, verifyErr)
		}
		byReplica[an.Spec.ReplicaId] = append(byReplica[an.Spec.ReplicaId], an)
	}
	for replica, list := range byReplica {
		sort.Slice(list, func(i, j int) bool { return list[i].Spec.SegmentSequence < list[j].Spec.SegmentSequence })
		entries := entriesByReplica[replica]
		if len(entries) == 0 {
			return fmt.Errorf("%w: anchors exist for replica %s but its segment is missing", ErrTamperDetected, replica)
		}
		bySeq := map[int64]Entry{}
		for _, e := range entries {
			bySeq[e.SegmentSequence] = e
		}
		var lastSeq int64
		for _, an := range list {
			if an.Spec.SegmentSequence <= lastSeq {
				return fmt.Errorf("%w: anchor sequence %d for replica %s is duplicated or reordered", ErrTamperDetected, an.Spec.SegmentSequence, replica)
			}
			lastSeq = an.Spec.SegmentSequence
			entry, ok := bySeq[an.Spec.SegmentSequence]
			if !ok {
				return fmt.Errorf("%w: anchor %s references missing entry %d of replica %s", ErrTamperDetected, an.Spec.AnchorId, an.Spec.SegmentSequence, replica)
			}
			if entry.Digest != an.Spec.HeadDigest {
				return fmt.Errorf("%w: anchor %s head digest does not match entry %d of replica %s", ErrTamperDetected, an.Spec.AnchorId, an.Spec.SegmentSequence, replica)
			}
		}
	}
	return nil
}

// AnchorSealInterval is the periodic anchor cadence (RD-5).
const AnchorSealInterval = 30 * time.Second
