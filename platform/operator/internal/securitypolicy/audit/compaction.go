package audit

import (
	"context"
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

// DefaultRetentionDays is the default marker-based compaction retention
// (BR10.1 audit.retentionDays).
const DefaultRetentionDays int32 = 90

// CompactAnchors marks anchors older than retention as compacted while
// preserving every anchor and its hash chain (marker-based compaction, plan
// Task 7.4). Anchors are never deleted or re-anchored: the compaction marker
// is the only mutation, and the query layer filters compacted anchors by
// default (FilterAnchors).
//
// Physical deletion after a grace period is intentionally NOT implemented:
// AuditAnchor records are immutable append-only audit records (BR5.3); the
// validating webhook rejects UPDATE/DELETE of chain fields and RBAC grants no
// delete verb on auditanchors. Deleting anchors would break the tamper-evident
// chain guarantee, so marker-based compaction is the terminal state.
func CompactAnchors(anchors []v1alpha1.AuditAnchor, now time.Time, retention time.Duration) []v1alpha1.AuditAnchor {
	if retention <= 0 {
		retention = time.Duration(DefaultRetentionDays) * 24 * time.Hour
	}
	cutoff := now.Add(-retention)
	out := make([]v1alpha1.AuditAnchor, 0, len(anchors))
	for _, a := range anchors {
		if a.Spec.Compacted {
			out = append(out, a)
			continue
		}
		ts := a.Spec.SignedAt.Time
		if a.Spec.Timestamp != nil {
			ts = a.Spec.Timestamp.Time
		}
		if ts.Before(cutoff) {
			t := metav1.NewTime(now.UTC())
			a.Spec.Compacted = true
			a.Spec.CompactedAt = &t
		}
		out = append(out, a)
	}
	return out
}

// FilterAnchors returns non-compacted anchors unless includeCompacted is set.
func FilterAnchors(anchors []v1alpha1.AuditAnchor, includeCompacted bool) []v1alpha1.AuditAnchor {
	out := make([]v1alpha1.AuditAnchor, 0, len(anchors))
	for _, a := range anchors {
		if !includeCompacted && a.Spec.Compacted {
			continue
		}
		out = append(out, a)
	}
	return out
}

// AnchorLister lists persisted audit anchors.
type AnchorLister interface {
	ListAuditAnchors(ctx context.Context) ([]v1alpha1.AuditAnchor, error)
}

// AnchorUpdater persists an audit anchor with the compaction marker set. Only
// the Compacted/CompactedAt fields may change (the validating webhook rejects
// any other anchor mutation).
type AnchorUpdater interface {
	UpdateAuditAnchor(ctx context.Context, anchor *v1alpha1.AuditAnchor) error
}

// CompactionResult reports one compaction sweep.
type CompactionResult struct {
	// Scanned is the number of anchors listed.
	Scanned int
	// Marked is the number of anchors newly marked compacted.
	Marked int
	// Errors collects per-anchor update failures (sweep continues past them).
	Errors []error
}

// ChainCompactor runs marker-based compaction sweeps (plan Task 7.4, invoked
// daily by the audit-compaction CronJob per tenant/cluster). It marks anchors
// older than the retention as compacted; it never deletes anchors and never
// rewrites the hash chain.
type ChainCompactor struct {
	retention time.Duration
	lister    AnchorLister
	updater   AnchorUpdater
	now       func() time.Time
}

// NewChainCompactor creates a compactor. retention <= 0 falls back to
// DefaultRetentionDays; a nil lister or updater is rejected at Compact time.
func NewChainCompactor(retention time.Duration, lister AnchorLister, updater AnchorUpdater) *ChainCompactor {
	if retention <= 0 {
		retention = time.Duration(DefaultRetentionDays) * 24 * time.Hour
	}
	return &ChainCompactor{retention: retention, lister: lister, updater: updater, now: func() time.Time { return time.Now().UTC() }}
}

// SetNow overrides the compaction clock (tests).
func (c *ChainCompactor) SetNow(now func() time.Time) { c.now = now }

// Retention returns the configured retention.
func (c *ChainCompactor) Retention() time.Duration { return c.retention }

// Compact runs one sweep: list all anchors, mark those older than the
// retention as compacted, and persist each marker update. The hash chain is
// preserved untouched (no genesis replacement, no deletion).
func (c *ChainCompactor) Compact(ctx context.Context) (CompactionResult, error) {
	if c.lister == nil || c.updater == nil {
		return CompactionResult{}, fmt.Errorf("chain compactor requires a lister and an updater")
	}
	anchors, err := c.lister.ListAuditAnchors(ctx)
	if err != nil {
		return CompactionResult{}, fmt.Errorf("list audit anchors: %w", err)
	}
	result := CompactionResult{Scanned: len(anchors)}
	now := c.now().UTC()
	cutoff := now.Add(-c.retention)
	for i := range anchors {
		a := anchors[i]
		if a.Spec.Compacted {
			continue
		}
		ts := a.Spec.SignedAt.Time
		if a.Spec.Timestamp != nil {
			ts = a.Spec.Timestamp.Time
		}
		if !ts.Before(cutoff) {
			continue
		}
		compactedAt := metav1.NewTime(now)
		updated := a.DeepCopy()
		updated.Spec.Compacted = true
		updated.Spec.CompactedAt = &compactedAt
		if err := c.updater.UpdateAuditAnchor(ctx, updated); err != nil {
			result.Errors = append(result.Errors, fmt.Errorf("mark anchor %s compacted: %w", a.Name, err))
			continue
		}
		result.Marked++
	}
	return result, nil
}

// KubeAnchorLister lists AuditAnchor CRDs through a Kubernetes client.
type KubeAnchorLister struct {
	Client client.Client
}

// ListAuditAnchors lists every AuditAnchor.
func (k KubeAnchorLister) ListAuditAnchors(ctx context.Context) ([]v1alpha1.AuditAnchor, error) {
	list := &v1alpha1.AuditAnchorList{}
	if err := k.Client.List(ctx, list); err != nil {
		return nil, err
	}
	out := make([]v1alpha1.AuditAnchor, 0, len(list.Items))
	for _, item := range list.Items {
		out = append(out, *item.DeepCopy())
	}
	return out, nil
}

// KubeAnchorUpdater updates AuditAnchor CRDs through a Kubernetes client.
// Only the compaction marker fields change; the update is guarded by the
// AuditAnchor validating webhook (chain fields immutable).
type KubeAnchorUpdater struct {
	Client client.Client
}

// UpdateAuditAnchor persists the anchor update.
func (k KubeAnchorUpdater) UpdateAuditAnchor(ctx context.Context, anchor *v1alpha1.AuditAnchor) error {
	return k.Client.Update(ctx, anchor)
}

// NewKubeChainCompactor builds a ChainCompactor over the Kubernetes API.
func NewKubeChainCompactor(retention time.Duration, cl client.Client) *ChainCompactor {
	return NewChainCompactor(retention, KubeAnchorLister{Client: cl}, KubeAnchorUpdater{Client: cl})
}
