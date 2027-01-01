package evaluation

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

// cachePolicy builds a SecurityPolicy fixture for cache tests.
func cachePolicy(name, uid string, priority int32, phase v1alpha1.PolicyPhase) v1alpha1.SecurityPolicy {
	p := v1alpha1.SecurityPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID(uid)},
		Spec: v1alpha1.SecurityPolicySpec{
			Kind:         v1alpha1.PolicyKindPodSecurity,
			Scope:        v1alpha1.PolicyScopeCluster,
			DecisionMode: v1alpha1.DecisionModeEnforce,
			Priority:     priority,
			Spec:         v1alpha1.PolicySpec{PodSecurity: &v1alpha1.PodSecuritySpec{Level: "restricted"}},
		},
	}
	if phase != "" {
		p.Status.Phase = phase
	}
	return p
}

// TestPolicyCacheUpsertAndGet covers the happy path: upsert by policyUid,
// retrieval by metadata.uid and by name, and deep-copy isolation.
func TestPolicyCacheUpsertAndGet(t *testing.T) {
	cache := NewPolicyCache(CacheOptions{Capacity: 10})
	p := cachePolicy("pol-a", "uid-a", 100, v1alpha1.PolicyPhaseActive)
	cache.Upsert(p)

	if cache.Len() != 1 {
		t.Fatalf("Len() = %d, want 1", cache.Len())
	}
	// Retrieve by policyUid (key), by metadata.uid and by name.
	for _, id := range []string{"uid-a", "pol-a"} {
		got, ok := cache.Get(id)
		if !ok {
			t.Fatalf("Get(%q) not found", id)
		}
		if got.Name != "pol-a" {
			t.Fatalf("Get(%q) = %q, want pol-a", id, got.Name)
		}
	}
	if _, ok := cache.Get("missing"); ok {
		t.Fatal("Get(missing) should not be found")
	}
	// Mutating the returned copy must not affect the cached entry.
	got, _ := cache.Get("uid-a")
	got.Name = "mutated"
	again, _ := cache.Get("uid-a")
	if again.Name != "pol-a" {
		t.Fatalf("cache returned a mutable reference: %q", again.Name)
	}
}

// TestPolicyCachePolicyUidKeying verifies status.policyUid takes precedence
// as the cache key.
func TestPolicyCachePolicyUidKeying(t *testing.T) {
	cache := NewPolicyCache(CacheOptions{})
	p := cachePolicy("pol-b", "uid-b", 100, v1alpha1.PolicyPhaseActive)
	p.Status.PolicyUid = "policy-uid-b"
	cache.Upsert(p)
	if cache.Len() != 1 {
		t.Fatalf("Len() = %d, want 1", cache.Len())
	}
	if _, ok := cache.Get("policy-uid-b"); !ok {
		t.Fatal("policy should be retrievable by status.policyUid")
	}
	if _, ok := cache.Get("uid-b"); !ok {
		t.Fatal("policy should still be retrievable by metadata.uid")
	}
}

// TestPolicyCacheDelete covers deletion by uid/name and broadcast wake-ups.
func TestPolicyCacheDelete(t *testing.T) {
	cache := NewPolicyCache(CacheOptions{})
	cache.Upsert(cachePolicy("pol-c", "uid-c", 100, v1alpha1.PolicyPhaseActive))
	if !cache.Delete("uid-c") {
		t.Fatal("Delete(uid-c) = false, want true")
	}
	if cache.Len() != 0 {
		t.Fatalf("Len() = %d after delete, want 0", cache.Len())
	}
	if cache.Delete("uid-c") {
		t.Fatal("second Delete should report false")
	}
	// Delete by name resolves through findKeyLocked.
	cache.Upsert(cachePolicy("pol-d", "uid-d", 100, v1alpha1.PolicyPhaseActive))
	if !cache.Delete("pol-d") {
		t.Fatal("Delete(pol-d) = false, want true")
	}
}

// TestPolicyCacheLRUEviction verifies the least-recently-used entry is
// evicted when capacity is exceeded.
func TestPolicyCacheLRUEviction(t *testing.T) {
	cache := NewPolicyCache(CacheOptions{Capacity: 2})
	cache.Upsert(cachePolicy("pol-1", "uid-1", 100, v1alpha1.PolicyPhaseActive))
	cache.Upsert(cachePolicy("pol-2", "uid-2", 100, v1alpha1.PolicyPhaseActive))
	// Touch pol-1 so pol-2 becomes the least recently used.
	if _, ok := cache.Get("uid-1"); !ok {
		t.Fatal("Get(uid-1) not found")
	}
	cache.Upsert(cachePolicy("pol-3", "uid-3", 100, v1alpha1.PolicyPhaseActive))
	if cache.Len() != 2 {
		t.Fatalf("Len() = %d, want capacity 2", cache.Len())
	}
	if _, ok := cache.Get("uid-2"); ok {
		t.Fatal("LRU entry pol-2 should have been evicted")
	}
	if _, ok := cache.Get("uid-1"); !ok {
		t.Fatal("recently used pol-1 must remain")
	}
	if _, ok := cache.Get("uid-3"); !ok {
		t.Fatal("newest pol-3 must remain")
	}
}

// TestPolicyCacheGetActiveFiltersPhases verifies GetActive only returns
// enforceable policies (Active or unset phase).
func TestPolicyCacheGetActiveFiltersPhases(t *testing.T) {
	cache := NewPolicyCache(CacheOptions{})
	cache.Upsert(cachePolicy("active-pol", "uid-active", 100, v1alpha1.PolicyPhaseActive))
	cache.Upsert(cachePolicy("unset-pol", "uid-unset", 100, ""))
	cache.Upsert(cachePolicy("suspended-pol", "uid-susp", 100, v1alpha1.PolicyPhaseSuspended))
	cache.Upsert(cachePolicy("failed-pol", "uid-failed", 100, v1alpha1.PolicyPhaseFailed))

	for _, id := range []string{"uid-active", "uid-unset"} {
		if _, ok := cache.GetActive(id); !ok {
			t.Fatalf("GetActive(%q) should succeed for enforceable phases", id)
		}
	}
	for _, id := range []string{"uid-susp", "uid-failed"} {
		if _, ok := cache.GetActive(id); ok {
			t.Fatalf("GetActive(%q) should reject non-active phases", id)
		}
	}
}

// TestPolicyCacheListActiveSortsByPriority verifies active policies are
// returned in ascending priority order, then by name.
func TestPolicyCacheListActiveSortsByPriority(t *testing.T) {
	cache := NewPolicyCache(CacheOptions{})
	cache.Upsert(cachePolicy("zzz-low", "uid-1", 300, v1alpha1.PolicyPhaseActive))
	cache.Upsert(cachePolicy("aaa-high", "uid-2", 10, v1alpha1.PolicyPhaseActive))
	cache.Upsert(cachePolicy("mmm-mid", "uid-3", 100, v1alpha1.PolicyPhaseActive))
	cache.Upsert(cachePolicy("suspended", "uid-4", 5, v1alpha1.PolicyPhaseSuspended))

	list := cache.ListActive()
	if len(list) != 3 {
		t.Fatalf("ListActive() = %d policies, want 3 (suspended excluded)", len(list))
	}
	want := []string{"aaa-high", "mmm-mid", "zzz-low"}
	for i, name := range want {
		if list[i].Name != name {
			t.Fatalf("ListActive()[%d] = %q, want %q", i, list[i].Name, name)
		}
	}
}

// TestPolicyCacheTieBreakByName verifies equal priorities order by name.
func TestPolicyCacheTieBreakByName(t *testing.T) {
	cache := NewPolicyCache(CacheOptions{})
	cache.Upsert(cachePolicy("b-policy", "uid-b", 50, v1alpha1.PolicyPhaseActive))
	cache.Upsert(cachePolicy("a-policy", "uid-a", 50, v1alpha1.PolicyPhaseActive))
	list := cache.ListActive()
	if len(list) != 2 || list[0].Name != "a-policy" || list[1].Name != "b-policy" {
		t.Fatalf("equal-priority ordering wrong: %+v", list)
	}
}

// TestPolicyCacheVersionAndWaitForChange covers the watch-driven invalidation
// contract: every mutation bumps the version and wakes WaitForChange.
func TestPolicyCacheVersionAndWaitForChange(t *testing.T) {
	cache := NewPolicyCache(CacheOptions{})
	v0 := cache.Version()
	cache.Upsert(cachePolicy("pol-w", "uid-w", 100, v1alpha1.PolicyPhaseActive))
	if cache.Version() <= v0 {
		t.Fatal("Upsert must bump the cache version")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	go func() {
		time.Sleep(20 * time.Millisecond)
		cache.Invalidate()
	}()
	v := cache.WaitForChange(ctx, cache.Version()-1)
	if v == 0 {
		t.Fatal("WaitForChange returned zero version")
	}
}

// TestPolicyCacheWaitForChangeContextDone verifies WaitForChange returns when
// the context is cancelled without any mutation.
func TestPolicyCacheWaitForChangeContextDone(t *testing.T) {
	cache := NewPolicyCache(CacheOptions{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	v := cache.WaitForChange(ctx, cache.Version())
	if v != cache.Version() {
		t.Fatalf("WaitForChange with done ctx = %d, want current %d", v, cache.Version())
	}
}

// TestPolicyCacheResync replaces cache contents atomically and bumps the
// version (periodic full resync, plan Task 4.1).
func TestPolicyCacheResync(t *testing.T) {
	cache := NewPolicyCache(CacheOptions{Capacity: 10})
	cache.Upsert(cachePolicy("stale", "uid-stale", 100, v1alpha1.PolicyPhaseActive))
	before := cache.Version()

	fresh := []v1alpha1.SecurityPolicy{
		cachePolicy("fresh-1", "uid-f1", 10, v1alpha1.PolicyPhaseActive),
		cachePolicy("fresh-2", "uid-f2", 20, v1alpha1.PolicyPhaseActive),
	}
	cache.Resync(fresh)

	if cache.Len() != 2 {
		t.Fatalf("Len() after resync = %d, want 2", cache.Len())
	}
	if _, ok := cache.Get("uid-stale"); ok {
		t.Fatal("resync must drop policies absent from the snapshot")
	}
	if cache.Version() <= before {
		t.Fatal("resync must bump the version")
	}
	if cache.LastSync().IsZero() {
		t.Fatal("LastSync must be set after resync")
	}
}

// TestPolicyCacheResyncRespectsCapacity verifies resync trims to capacity.
func TestPolicyCacheResyncRespectsCapacity(t *testing.T) {
	cache := NewPolicyCache(CacheOptions{Capacity: 2})
	many := make([]v1alpha1.SecurityPolicy, 0, 5)
	for i := 0; i < 5; i++ {
		many = append(many, cachePolicy(policyName(i), policyUID(i), int32(i), v1alpha1.PolicyPhaseActive))
	}
	cache.Resync(many)
	if cache.Len() != 2 {
		t.Fatalf("Len() = %d, want capacity 2", cache.Len())
	}
}

// TestPolicyCacheConcurrentUpserts exercises the cache under concurrent
// writers and readers (race detector coverage).
func TestPolicyCacheConcurrentUpserts(t *testing.T) {
	cache := NewPolicyCache(CacheOptions{Capacity: 64})
	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				cache.Upsert(cachePolicy(policyName(worker*100+i), policyUID(worker*100+i), int32(i), v1alpha1.PolicyPhaseActive))
				cache.ListActive()
				cache.Delete(policyUID(worker*100 + i))
			}
		}(w)
	}
	wg.Wait()
}

// TestIsActive covers the phase enforceability rule.
func TestIsActive(t *testing.T) {
	cases := []struct {
		phase v1alpha1.PolicyPhase
		want  bool
	}{
		{"", true},
		{v1alpha1.PolicyPhaseActive, true},
		{v1alpha1.PolicyPhasePending, false},
		{v1alpha1.PolicyPhaseSuspended, false},
		{v1alpha1.PolicyPhaseFailed, false},
		{v1alpha1.PolicyPhaseDeleting, false},
	}
	for _, tc := range cases {
		p := cachePolicy("p", "u", 1, tc.phase)
		if got := IsActive(p); got != tc.want {
			t.Fatalf("IsActive(phase=%q) = %v, want %v", tc.phase, got, tc.want)
		}
	}
}

func policyName(i int) string { return "pol-" + strconv.Itoa(i) }

func policyUID(i int) string { return "uid-" + strconv.Itoa(i) }