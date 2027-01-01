package tenancy

import (
	"errors"
	"testing"
	"time"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

func TestEnforcerQuotaEnforcement(t *testing.T) {
	clock := bddClock()
	var breaches []BreachEvent
	enf := NewEnforcer(clock, func(ev BreachEvent) { breaches = append(breaches, ev) })
	pods := int32(2)
	if changed := enf.SetQuota("tenant-a", &v1alpha1.TenantQuotas{CPU: "1", Memory: "1Gi", Pods: &pods, Storage: "10Gi"}); !changed {
		t.Fatal("first SetQuota must report change")
	}
	if changed := enf.SetQuota("tenant-a", &v1alpha1.TenantQuotas{CPU: "1", Memory: "1Gi", Pods: &pods, Storage: "10Gi"}); changed {
		t.Fatal("identical SetQuota must not report change")
	}
	if got := enf.QuotaStatus("tenant-a"); got != v1alpha1.EnforcementStatusEnforced {
		t.Fatalf("configured quota must be Enforced, got %q", got)
	}
	enf.SetQuota("tenant-b", &v1alpha1.TenantQuotas{Pods: int32Ptr(100)})

	exceeds := []struct {
		name  string
		usage ResourceUsage
	}{
		{"cpu", ResourceUsage{CPU: "1500m"}},
		{"memory", ResourceUsage{Memory: "2Gi"}},
		{"pods", ResourceUsage{Pods: 3}},
		{"storage", ResourceUsage{Storage: "20Gi"}},
	}
	for _, tc := range exceeds {
		t.Run(tc.name, func(t *testing.T) {
			if err := enf.CheckQuota("tenant-a", tc.usage); !errors.Is(err, ErrQuotaExceeded) {
				t.Fatalf("expected ErrQuotaExceeded, got %v", err)
			}
			if got := enf.QuotaStatus("tenant-a"); got != v1alpha1.EnforcementStatusExceeded {
				t.Fatalf("status must be Exceeded, got %q", got)
			}
			// Noisy neighbour isolation: tenant-b stays within its own quota.
			if err := enf.CheckQuota("tenant-b", ResourceUsage{Pods: 5}); err != nil {
				t.Fatalf("tenant-b must be unaffected: %v", err)
			}
			if got := enf.QuotaStatus("tenant-b"); got != v1alpha1.EnforcementStatusEnforced {
				t.Fatalf("tenant-b status must stay Enforced, got %q", got)
			}
		})
	}
	if len(breaches) == 0 || breaches[0].Kind != "quota" || breaches[0].TenantId != "tenant-a" {
		t.Fatalf("breach callback must receive quota breach events: %+v", breaches)
	}
	if err := enf.CheckQuota("tenant-a", ResourceUsage{CPU: "500m", Memory: "512Mi", Pods: 1, Storage: "1Gi"}); err != nil {
		t.Fatalf("within-limits usage must recover: %v", err)
	}
	if got := enf.QuotaStatus("tenant-a"); got != v1alpha1.EnforcementStatusEnforced {
		t.Fatalf("status must recover to Enforced, got %q", got)
	}
	// Invalid usage fails closed.
	if err := enf.CheckQuota("tenant-a", ResourceUsage{CPU: "not-a-quantity"}); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("invalid usage must fail closed: %v", err)
	}
	if err := enf.CheckQuota("tenant-a", ResourceUsage{Memory: "not-a-quantity"}); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("invalid memory usage must fail closed: %v", err)
	}
	// Tenant with no quota configured allows usage.
	enf.SetQuota("tenant-c", nil)
	if err := enf.CheckQuota("tenant-c", ResourceUsage{Pods: 1000}); err != nil {
		t.Fatalf("tenant without quotas must allow: %v", err)
	}
}

func TestEnforcerTokenBucketRateLimits(t *testing.T) {
	clock := bddClock()
	var breaches []BreachEvent
	enf := NewEnforcer(clock, func(ev BreachEvent) { breaches = append(breaches, ev) })
	// Unconfigured tenant is unlimited.
	if err := enf.AllowRequest("tenant-unconfigured"); err != nil {
		t.Fatalf("unconfigured tenant must not be throttled: %v", err)
	}
	if got := enf.QuotaStatus("unknown"); got != v1alpha1.EnforcementStatusPending {
		t.Fatalf("unknown tenant quota status must be Pending, got %q", got)
	}
	if got := enf.RateLimitStatus("unknown"); got != v1alpha1.EnforcementStatusPending {
		t.Fatalf("unknown tenant rate status must be Pending, got %q", got)
	}
	// nil requestsPerMinute is unlimited.
	enf.SetRateLimits("tenant-unlimited", &v1alpha1.TenantRateLimits{})
	if err := enf.AllowRequest("tenant-unlimited"); err != nil {
		t.Fatalf("nil requestsPerMinute must be unlimited: %v", err)
	}
	// requestsPerMinute 0 denies every request.
	enf.SetRateLimits("tenant-zero", &v1alpha1.TenantRateLimits{RequestsPerMinute: int32Ptr(0)})
	if err := enf.AllowRequest("tenant-zero"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("zero requestsPerMinute must throttle, got %v", err)
	}
	// 60 rpm => capacity 60, 1 token/second refill.
	if changed := enf.SetRateLimits("tenant-a", &v1alpha1.TenantRateLimits{RequestsPerMinute: int32Ptr(60)}); !changed {
		t.Fatal("first SetRateLimits must report change")
	}
	if changed := enf.SetRateLimits("tenant-a", &v1alpha1.TenantRateLimits{RequestsPerMinute: int32Ptr(60)}); changed {
		t.Fatal("identical SetRateLimits must not report change")
	}
	for i := 0; i < 60; i++ {
		if err := enf.AllowRequest("tenant-a"); err != nil {
			t.Fatalf("request %d within limit: %v", i, err)
		}
	}
	if err := enf.AllowRequest("tenant-a"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("over-limit request must be throttled: %v", err)
	}
	if got := enf.RateLimitStatus("tenant-a"); got != v1alpha1.EnforcementStatusThrottled {
		t.Fatalf("status must be Throttled, got %q", got)
	}
	// Neighbour tenant unaffected.
	enf.SetRateLimits("tenant-b", &v1alpha1.TenantRateLimits{RequestsPerMinute: int32Ptr(60)})
	if err := enf.AllowRequest("tenant-b"); err != nil {
		t.Fatalf("tenant-b must be unaffected by tenant-a throttle: %v", err)
	}
	clock.Advance(time.Second)
	if err := enf.AllowRequest("tenant-a"); err != nil {
		t.Fatalf("bucket must refill over time: %v", err)
	}
	if got := enf.RateLimitStatus("tenant-a"); got != v1alpha1.EnforcementStatusEnforced {
		t.Fatalf("status must recover to Enforced, got %q", got)
	}
	if len(breaches) == 0 || breaches[0].Kind != "rate" {
		t.Fatalf("breach callback must receive rate events: %+v", breaches)
	}
}

func TestEnforcerIngestCardinalityAndConcurrency(t *testing.T) {
	clock := bddClock()
	enf := NewEnforcer(clock, nil)
	enf.SetRateLimits("tenant-a", &v1alpha1.TenantRateLimits{
		IngestBytesPerDay:     "100",
		CardinalityLimit:      int32Ptr(1000),
		QueryConcurrencyLimit: int32Ptr(1),
	})
	// Ingest within limit then exceed.
	if err := enf.RecordIngest("tenant-a", 60); err != nil {
		t.Fatalf("ingest within limit: %v", err)
	}
	if err := enf.RecordIngest("tenant-a", 60); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("ingest over daily limit must throttle: %v", err)
	}
	if err := enf.RecordIngest("tenant-a", -1); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("negative ingest bytes must be rejected: %v", err)
	}
	// New UTC day resets the daily budget.
	clock.Advance(24 * time.Hour)
	if err := enf.RecordIngest("tenant-a", 50); err != nil {
		t.Fatalf("new day must reset ingest budget: %v", err)
	}
	// Unlimited tenant allows ingest.
	if err := enf.RecordIngest("tenant-b", 1<<40); err != nil {
		t.Fatalf("unconfigured tenant ingest must pass: %v", err)
	}
	// Invalid configured ingest limit fails closed (denies non-zero ingest).
	enf.SetRateLimits("tenant-invalid", &v1alpha1.TenantRateLimits{IngestBytesPerDay: "not-bytes"})
	if err := enf.RecordIngest("tenant-invalid", 1); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("invalid ingest limit must fail closed: %v", err)
	}

	// Cardinality.
	if err := enf.CheckCardinality("tenant-a", 1000); err != nil {
		t.Fatalf("cardinality at limit must pass: %v", err)
	}
	if err := enf.CheckCardinality("tenant-a", 1001); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("cardinality over limit must throttle: %v", err)
	}
	if err := enf.CheckCardinality("tenant-a", 10); err != nil {
		t.Fatalf("cardinality recovery: %v", err)
	}
	if err := enf.CheckCardinality("tenant-b", 1000000); err != nil {
		t.Fatalf("tenant without cardinality limit must pass: %v", err)
	}

	// Query concurrency.
	release, err := enf.AcquireQuerySlot("tenant-a")
	if err != nil {
		t.Fatalf("first concurrency slot: %v", err)
	}
	if _, err := enf.AcquireQuerySlot("tenant-a"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("second concurrent query over limit must throttle: %v", err)
	}
	// Another tenant has independent concurrency.
	releaseB, err := enf.AcquireQuerySlot("tenant-b")
	if err != nil {
		t.Fatalf("tenant-b concurrency must be independent: %v", err)
	}
	releaseB()
	release()
	release() // double release is safe
	release2, err := enf.AcquireQuerySlot("tenant-a")
	if err != nil {
		t.Fatalf("slot must be released: %v", err)
	}
	release2()
}

func TestEnforcerSuspensionAndRemoval(t *testing.T) {
	clock := bddClock()
	enf := NewEnforcer(clock, nil)
	enf.SetQuota("tenant-a", &v1alpha1.TenantQuotas{Pods: int32Ptr(10)})
	enf.SetRateLimits("tenant-a", &v1alpha1.TenantRateLimits{RequestsPerMinute: int32Ptr(60)})
	enf.SetSuspended("tenant-a", true)
	if err := enf.AllowRequest("tenant-a"); !errors.Is(err, ErrTenantSuspended) {
		t.Fatalf("suspended tenant request must be denied: %v", err)
	}
	if err := enf.RecordIngest("tenant-a", 1); !errors.Is(err, ErrTenantSuspended) {
		t.Fatalf("suspended tenant ingest must be denied: %v", err)
	}
	if err := enf.CheckCardinality("tenant-a", 1); !errors.Is(err, ErrTenantSuspended) {
		t.Fatalf("suspended tenant cardinality must be denied: %v", err)
	}
	if err := enf.CheckQuota("tenant-a", ResourceUsage{Pods: 1}); !errors.Is(err, ErrTenantSuspended) {
		t.Fatalf("suspended tenant quota check must be denied: %v", err)
	}
	if _, err := enf.AcquireQuerySlot("tenant-a"); !errors.Is(err, ErrTenantSuspended) {
		t.Fatalf("suspended tenant concurrency must be denied: %v", err)
	}
	// Other tenant unaffected.
	if err := enf.AllowRequest("tenant-b"); err != nil {
		t.Fatalf("tenant-b must not be affected by tenant-a suspension: %v", err)
	}
	enf.SetSuspended("tenant-a", false)
	if err := enf.AllowRequest("tenant-a"); err != nil {
		t.Fatalf("resumed tenant must be allowed: %v", err)
	}
	enf.RemoveTenant("tenant-a")
	if got := enf.QuotaStatus("tenant-a"); got != v1alpha1.EnforcementStatusPending {
		t.Fatalf("removed tenant status must reset to Pending, got %q", got)
	}
	if got := enf.RateLimitStatus("tenant-a"); got != v1alpha1.EnforcementStatusPending {
		t.Fatalf("removed tenant rate status must reset to Pending, got %q", got)
	}
}

func TestEnforcerNilSafetyAndClockDefault(t *testing.T) {
	var nilEnforcer *Enforcer
	if nilEnforcer.SetQuota("t", nil) || nilEnforcer.SetRateLimits("t", nil) {
		t.Fatal("nil enforcer change calls must return false")
	}
	nilEnforcer.SetSuspended("t", true)
	nilEnforcer.RemoveTenant("t")
	if err := nilEnforcer.CheckQuota("t", ResourceUsage{Pods: 1}); err != nil {
		t.Fatalf("nil enforcer CheckQuota must be no-op: %v", err)
	}
	if err := nilEnforcer.AllowRequest("t"); err != nil {
		t.Fatalf("nil enforcer AllowRequest must be no-op: %v", err)
	}
	if err := nilEnforcer.RecordIngest("t", 1); err != nil {
		t.Fatalf("nil enforcer RecordIngest must be no-op: %v", err)
	}
	if err := nilEnforcer.CheckCardinality("t", 1); err != nil {
		t.Fatalf("nil enforcer CheckCardinality must be no-op: %v", err)
	}
	release, err := nilEnforcer.AcquireQuerySlot("t")
	if err != nil {
		t.Fatalf("nil enforcer AcquireQuerySlot must be no-op: %v", err)
	}
	release()
	if got := nilEnforcer.QuotaStatus("t"); got != v1alpha1.EnforcementStatusPending {
		t.Fatalf("nil enforcer status must be Pending, got %q", got)
	}
	if got := nilEnforcer.RateLimitStatus("t"); got != v1alpha1.EnforcementStatusPending {
		t.Fatalf("nil enforcer rate status must be Pending, got %q", got)
	}
	// Real clock default works.
	real := NewEnforcer(nil, nil)
	real.SetRateLimits("t", &v1alpha1.TenantRateLimits{RequestsPerMinute: int32Ptr(60)})
	if err := real.AllowRequest("t"); err != nil {
		t.Fatalf("real clock enforcer request: %v", err)
	}
}
