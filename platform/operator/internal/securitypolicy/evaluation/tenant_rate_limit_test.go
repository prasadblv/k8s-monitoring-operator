package evaluation

import (
	"sync"
	"testing"
	"time"
)

// TestTenantRateLimiterDefaults verifies the per-pod token bucket defaults
// (plan Task 4.3 option A: 500 req/s, burst 1000).
func TestTenantRateLimiterDefaults(t *testing.T) {
	limiter := NewTenantRateLimiter(RateLimitOptions{})
	if limiter.Mode() != "per-pod" {
		t.Fatalf("Mode() = %q, want per-pod", limiter.Mode())
	}
	// Use AllowAt with fixed time to avoid token refill during test.
	base := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	// Burst capacity allows exactly `burst` immediate requests.
	allowed := 0
	for i := 0; i < 1000; i++ {
		if limiter.AllowAt("tenant-a", base) {
			allowed++
		}
	}
	if allowed != 1000 {
		t.Fatalf("allowed %d within burst, want 1000", allowed)
	}
	if limiter.AllowAt("tenant-a", base) {
		t.Fatal("request beyond burst must be rejected")
	}
}

// TestTenantRateLimiterPerTenantIsolation verifies buckets are keyed per
// tenant: exhausting one tenant does not affect another.
func TestTenantRateLimiterPerTenantIsolation(t *testing.T) {
	limiter := NewTenantRateLimiter(RateLimitOptions{RatePerSecond: 1, Burst: 1})
	if !limiter.Allow("tenant-a") {
		t.Fatal("tenant-a first request must be allowed")
	}
	if limiter.Allow("tenant-a") {
		t.Fatal("tenant-a second request must be rejected")
	}
	if !limiter.Allow("tenant-b") {
		t.Fatal("tenant-b must have its own bucket")
	}
}

// TestTenantRateLimiterRefill verifies tokens refill at the configured rate.
func TestTenantRateLimiterRefill(t *testing.T) {
	base := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	limiter := NewTenantRateLimiter(RateLimitOptions{RatePerSecond: 10, Burst: 2})
	if !limiter.AllowAt("tenant-a", base) {
		t.Fatal("first request must be allowed")
	}
	if !limiter.AllowAt("tenant-a", base) {
		t.Fatal("second request within burst must be allowed")
	}
	if limiter.AllowAt("tenant-a", base) {
		t.Fatal("third request must be rejected (burst exhausted)")
	}
	// 250ms at 10/s refills 2.5 tokens (capped at burst 2).
	if !limiter.AllowAt("tenant-a", base.Add(250*time.Millisecond)) {
		t.Fatal("refilled bucket must allow a request")
	}
	if !limiter.AllowAt("tenant-a", base.Add(250*time.Millisecond)) {
		t.Fatal("second refilled token must allow a request")
	}
	if limiter.AllowAt("tenant-a", base.Add(250*time.Millisecond)) {
		t.Fatal("tokens must be capped at burst")
	}
}

// TestTenantRateLimiterEmptyKeyUsesClusterBucket verifies the empty key maps
// to the shared cluster bucket.
func TestTenantRateLimiterEmptyKeyUsesClusterBucket(t *testing.T) {
	limiter := NewTenantRateLimiter(RateLimitOptions{RatePerSecond: 1, Burst: 1})
	if !limiter.Allow("") {
		t.Fatal("cluster bucket first request must be allowed")
	}
	if limiter.Allow("") {
		t.Fatal("cluster bucket second request must be rejected")
	}
	if limiter.Allow("cluster") {
		t.Fatal("'cluster' and '' must share the same (exhausted) bucket")
	}
}

// TestTenantRateLimiterRemainingAndReset covers the introspection helpers.
func TestTenantRateLimiterRemainingAndReset(t *testing.T) {
	limiter := NewTenantRateLimiter(RateLimitOptions{RatePerSecond: 5, Burst: 3})
	if got := limiter.Remaining("tenant-x"); got != 3 {
		t.Fatalf("Remaining for unseen key = %v, want burst 3", got)
	}
	limiter.Allow("tenant-x")
	if got := limiter.Remaining("tenant-x"); got >= 3 {
		t.Fatalf("Remaining after allow = %v, want < 3", got)
	}
	limiter.Reset("tenant-x")
	if got := limiter.Remaining("tenant-x"); got != 3 {
		t.Fatalf("Remaining after reset = %v, want burst 3", got)
	}
}

// TestTenantRateLimiterConcurrent allows under the race detector: concurrent
// allows must never exceed the burst.
func TestTenantRateLimiterConcurrent(t *testing.T) {
	limiter := NewTenantRateLimiter(RateLimitOptions{RatePerSecond: 1000, Burst: 100})
	var mu sync.Mutex
	allowed := 0
	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if limiter.Allow("tenant-c") {
				mu.Lock()
				allowed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	// The burst is 100; refilling at 1000/s may add a handful of tokens while
	// the goroutines run, so the bound is generous but far below the 200
	// offered — a broken lock would admit all of them.
	if allowed > 150 {
		t.Fatalf("allowed %d concurrent requests, burst is 100", allowed)
	}
	if allowed == 0 {
		t.Fatal("some concurrent requests must be allowed")
	}
}