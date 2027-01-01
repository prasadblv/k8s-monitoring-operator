package audit

import (
	"context"
	"fmt"
	"sort"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

// ReplicaLabel is attached to persisted audit objects for querying.
const ReplicaLabel = "monitoring.platform.io/replica-id"

// KubeStore persists audit records and anchors as immutable Kubernetes
// objects (cluster-scoped AuditDecisionRecord / AuditAnchor CRs). No external
// datastore is required (RD-1).
type KubeStore struct {
	Client client.Client
}

// NewKubeStore wraps a controller-runtime client.
func NewKubeStore(c client.Client) *KubeStore {
	return &KubeStore{Client: c}
}

// Append creates the AuditDecisionRecord if absent; identical existing records
// are idempotent, differing content is rejected as immutable.
func (s *KubeStore) Append(ctx context.Context, e Entry) error {
	rec := RecordFromEntry(e, map[string]string{ReplicaLabel: labelValue(e.ReplicaId)})
	existing := &v1alpha1.AuditDecisionRecord{}
	err := s.Client.Get(ctx, types.NamespacedName{Name: rec.Name}, existing)
	if err == nil {
		if existing.Spec.DecisionId == e.DecisionId && existing.Spec.Digest == e.Digest {
			return nil
		}
		return fmt.Errorf("%w: decision %s already exists with different content", ErrImmutableRecord, e.DecisionId)
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("get audit decision %s: %w", e.DecisionId, err)
	}
	if err := s.Client.Create(ctx, rec); err != nil {
		if apierrors.IsAlreadyExists(err) {
			again := &v1alpha1.AuditDecisionRecord{}
			if getErr := s.Client.Get(ctx, types.NamespacedName{Name: rec.Name}, again); getErr != nil {
				return fmt.Errorf("re-read audit decision %s: %w", e.DecisionId, getErr)
			}
			if again.Spec.DecisionId == e.DecisionId && again.Spec.Digest == e.Digest {
				return nil
			}
			return fmt.Errorf("%w: decision %s already exists with different content", ErrImmutableRecord, e.DecisionId)
		}
		return fmt.Errorf("create audit decision %s: %w", e.DecisionId, err)
	}
	return nil
}

// List returns entries for one replica ordered by segment sequence.
func (s *KubeStore) List(ctx context.Context, replicaID string) ([]Entry, error) {
	list := &v1alpha1.AuditDecisionRecordList{}
	if err := s.Client.List(ctx, list); err != nil {
		return nil, fmt.Errorf("list audit decisions: %w", err)
	}
	var out []Entry
	for i := range list.Items {
		if list.Items[i].Spec.ReplicaId != replicaID {
			continue
		}
		out = append(out, RecordSpecToEntry(list.Items[i].Spec))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SegmentSequence < out[j].SegmentSequence })
	return out, nil
}

// ListReplicas returns sorted replica identifiers present in persisted records.
func (s *KubeStore) ListReplicas(ctx context.Context) ([]string, error) {
	list := &v1alpha1.AuditDecisionRecordList{}
	if err := s.Client.List(ctx, list); err != nil {
		return nil, fmt.Errorf("list audit decisions: %w", err)
	}
	seen := map[string]struct{}{}
	for i := range list.Items {
		if id := list.Items[i].Spec.ReplicaId; id != "" {
			seen[id] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	return out, nil
}

// SaveAnchor persists an anchor immutably.
func (s *KubeStore) SaveAnchor(ctx context.Context, anchor v1alpha1.AuditAnchor) error {
	obj := &v1alpha1.AuditAnchor{
		TypeMeta:   metaType("AuditAnchor"),
		ObjectMeta: objMeta(AnchorName(anchor.Spec.AnchorId), map[string]string{ReplicaLabel: labelValue(anchor.Spec.ReplicaId)}),
		Spec:       anchor.Spec,
	}
	existing := &v1alpha1.AuditAnchor{}
	err := s.Client.Get(ctx, types.NamespacedName{Name: obj.Name}, existing)
	if err == nil {
		if existing.Spec.HeadDigest == anchor.Spec.HeadDigest && existing.Spec.Signature == anchor.Spec.Signature {
			return nil
		}
		return fmt.Errorf("%w: anchor %s already exists with different content", ErrImmutableRecord, anchor.Spec.AnchorId)
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("get audit anchor %s: %w", anchor.Spec.AnchorId, err)
	}
	if err := s.Client.Create(ctx, obj); err != nil {
		if apierrors.IsAlreadyExists(err) {
			again := &v1alpha1.AuditAnchor{}
			if getErr := s.Client.Get(ctx, types.NamespacedName{Name: obj.Name}, again); getErr != nil {
				return fmt.Errorf("re-read audit anchor %s: %w", anchor.Spec.AnchorId, getErr)
			}
			if again.Spec.HeadDigest == anchor.Spec.HeadDigest && again.Spec.Signature == anchor.Spec.Signature {
				return nil
			}
			return fmt.Errorf("%w: anchor %s already exists with different content", ErrImmutableRecord, anchor.Spec.AnchorId)
		}
		return fmt.Errorf("create audit anchor %s: %w", anchor.Spec.AnchorId, err)
	}
	return nil
}

// ListAnchors returns all persisted anchors.
func (s *KubeStore) ListAnchors(ctx context.Context) ([]v1alpha1.AuditAnchor, error) {
	list := &v1alpha1.AuditAnchorList{}
	if err := s.Client.List(ctx, list); err != nil {
		return nil, fmt.Errorf("list audit anchors: %w", err)
	}
	out := make([]v1alpha1.AuditAnchor, 0, len(list.Items))
	out = append(out, list.Items...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Spec.ReplicaId != out[j].Spec.ReplicaId {
			return out[i].Spec.ReplicaId < out[j].Spec.ReplicaId
		}
		return out[i].Spec.SegmentSequence < out[j].Spec.SegmentSequence
	})
	return out, nil
}

// RecordName returns a DNS-1123 object name derived from a decision id.
func RecordName(decisionID string) string {
	name := "audit-" + sanitize(decisionID)
	return truncateName(name)
}

// AnchorName returns a DNS-1123 object name derived from an anchor id.
func AnchorName(anchorID string) string {
	name := sanitize(anchorID)
	if !strings.HasPrefix(name, "anchor-") {
		name = "anchor-" + name
	}
	return truncateName(name)
}

func sanitize(in string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(in) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-.")
	if out == "" {
		return "x"
	}
	return out
}

func truncateName(in string) string {
	if len(in) <= 253 {
		return in
	}
	return strings.TrimRight(in[:253], "-.")
}

func labelValue(in string) string {
	v := sanitize(in)
	if len(v) > 63 {
		v = strings.TrimRight(v[:63], "-.")
	}
	if v == "" {
		v = "x"
	}
	return v
}

func metaType(kind string) metav1.TypeMeta {
	return metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: kind}
}

func objMeta(name string, labels map[string]string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: name, Labels: labels}
}
