package controller

import (
	"context"
	"time"

	logr "github.com/go-logr/logr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/securitypolicy/evaluation"
)

// DefaultPolicyCacheResyncPeriod is the periodic full-resync interval for the
// policy cache (plan Task 4.1; functional spec §7 — cache TTL 10s).
const DefaultPolicyCacheResyncPeriod = 10 * time.Second

// SyncPolicyCache performs the initial full list of SecurityPolicies into the
// cache. Suspended/Failed policies are excluded (only enforceable policies
// participate in evaluation).
func SyncPolicyCache(ctx context.Context, cl client.Client, cache *evaluation.PolicyCache) error {
	if cl == nil || cache == nil {
		return nil
	}
	list := &v1alpha1.SecurityPolicyList{}
	if err := cl.List(ctx, list); err != nil {
		return err
	}
	policies := make([]v1alpha1.SecurityPolicy, 0, len(list.Items))
	for i := range list.Items {
		p := list.Items[i]
		if !p.DeletionTimestamp.IsZero() || !evaluation.IsActive(p) {
			continue
		}
		policies = append(policies, p)
	}
	cache.Resync(policies)
	return nil
}

// RunPolicyCacheResync periodically full-resyncs the policy cache until ctx is
// done. The periodic resync guarantees convergence even when watch events are
// missed (functional spec §7). interval <= 0 uses DefaultPolicyCacheResyncPeriod.
func RunPolicyCacheResync(ctx context.Context, cl client.Client, cache *evaluation.PolicyCache, interval time.Duration, logger logr.Logger) error {
	if cl == nil || cache == nil {
		return nil
	}
	if interval <= 0 {
		interval = DefaultPolicyCacheResyncPeriod
	}
	if logger.GetSink() == nil {
		logger = log.Log.WithName("securitypolicy-cache-resync")
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if err := SyncPolicyCache(ctx, cl, cache); err != nil {
				// A failed resync is retried on the next tick; surface it in the log.
				logger.Error(err, "policy cache resync failed; retrying on next tick")
			}
		}
	}
}
