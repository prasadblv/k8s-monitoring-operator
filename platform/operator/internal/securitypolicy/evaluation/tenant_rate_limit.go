package evaluation

import (
	"sync"
	"time"
)

// RateLimitOptions configures the per-pod tenant token bucket (option A).
type RateLimitOptions struct {
	// RatePerSecond is the sustained rate per tenant (default 500).
	RatePerSecond float64
	// Burst is the bucket capacity (default 1000).
	Burst int
	// Mode is informational: per-pod | redis | k8s-priority (default per-pod).
	Mode string
	// Now overrides the clock (tests).
	Now func() time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
}

// TenantRateLimiter is an in-process token bucket keyed by tenant.
type TenantRateLimiter struct {
	mu      sync.Mutex
	rate    float64
	burst   float64
	mode    string
	now     func() time.Time
	buckets map[string]*bucket
}

// NewTenantRateLimiter creates a limiter with the given options.
func NewTenantRateLimiter(opts RateLimitOptions) *TenantRateLimiter {
	if opts.RatePerSecond <= 0 {
		opts.RatePerSecond = 500
	}
	if opts.Burst <= 0 {
		opts.Burst = 1000
	}
	if opts.Mode == "" {
		opts.Mode = "per-pod"
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &TenantRateLimiter{
		rate:    opts.RatePerSecond,
		burst:   float64(opts.Burst),
		mode:    opts.Mode,
		now:     opts.Now,
		buckets: map[string]*bucket{},
	}
}

// Mode returns the configured limiter mode.
func (l *TenantRateLimiter) Mode() string { return l.mode }

// Allow reports whether a request for key may proceed now.
func (l *TenantRateLimiter) Allow(key string) bool {
	return l.AllowAt(key, l.now())
}

// AllowAt reports whether a request for key may proceed at time now.
func (l *TenantRateLimiter) AllowAt(key string, now time.Time) bool {
	if key == "" {
		key = "cluster"
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	elapsed := now.Sub(b.last).Seconds()
	if elapsed > 0 {
		b.tokens += elapsed * l.rate
		if b.tokens > l.burst {
			b.tokens = l.burst
		}
		b.last = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// Remaining returns the current token balance for key.
func (l *TenantRateLimiter) Remaining(key string) float64 {
	if key == "" {
		key = "cluster"
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[key]
	if !ok {
		return l.burst
	}
	return b.tokens
}

// Reset clears the bucket for key.
func (l *TenantRateLimiter) Reset(key string) {
	if key == "" {
		key = "cluster"
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.buckets, key)
}
