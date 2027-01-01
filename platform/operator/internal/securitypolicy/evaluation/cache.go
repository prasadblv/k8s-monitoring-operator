// Package evaluation implements the U5 policy cache, SPI router, fail-closed
// wrapper, tenant rate limiter and evaluation pipeline.
package evaluation

import (
	"context"
	"sync"
	"time"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

// CacheOptions configures the PolicyCache.
type CacheOptions struct {
	// Capacity bounds the number of cached policies (default 1000).
	Capacity int
	// ResyncPeriod is the periodic full-resync interval (default 10s).
	ResyncPeriod time.Duration
	// TTL optionally expires idle entries (0 disables).
	TTL time.Duration
}

// PolicyCache is an in-memory policy cache keyed by policyUid with LRU
// eviction and watch-driven invalidation (sync.Cond broadcast).
type PolicyCache struct {
	mu       sync.RWMutex
	cond     *sync.Cond
	policies map[string]v1alpha1.SecurityPolicy
	lru      map[string]uint64
	clock    uint64
	capacity int
	ttl      time.Duration
	version  uint64
	lastSync time.Time
}

// NewPolicyCache creates a cache with the given options.
func NewPolicyCache(opts CacheOptions) *PolicyCache {
	if opts.Capacity <= 0 {
		opts.Capacity = 1000
	}
	c := &PolicyCache{
		policies: map[string]v1alpha1.SecurityPolicy{},
		lru:      map[string]uint64{},
		capacity: opts.Capacity,
		ttl:      opts.TTL,
		lastSync: time.Now().UTC(),
	}
	c.cond = sync.NewCond(&c.mu)
	return c
}

// Upsert inserts or updates a policy and broadcasts the change to waiters.
func (c *PolicyCache) Upsert(p v1alpha1.SecurityPolicy) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := p.PolicyUID()
	cp := p.DeepCopy()
	c.policies[key] = *cp
	c.clock++
	c.lru[key] = c.clock
	if len(c.policies) > c.capacity {
		c.evictLocked()
	}
	c.version++
	c.cond.Broadcast()
}

func (c *PolicyCache) evictLocked() {
	var oldestKey string
	var oldest uint64
	first := true
	for k, v := range c.lru {
		if first || v < oldest {
			oldest = v
			oldestKey = k
			first = false
		}
	}
	if oldestKey != "" {
		delete(c.policies, oldestKey)
		delete(c.lru, oldestKey)
	}
}

// Delete removes a policy by uid or name and broadcasts the change.
func (c *PolicyCache) Delete(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	key, ok := c.findKeyLocked(id)
	if !ok {
		return false
	}
	delete(c.policies, key)
	delete(c.lru, key)
	c.version++
	c.cond.Broadcast()
	return true
}

// findKeyLocked resolves id against policyUid, metadata.uid and metadata.name.
func (c *PolicyCache) findKeyLocked(id string) (string, bool) {
	if _, ok := c.policies[id]; ok {
		return id, true
	}
	for k, p := range c.policies {
		if string(p.UID) == id || p.Name == id || p.Status.PolicyUid == id {
			return k, true
		}
	}
	return "", false
}

// Get returns the policy by policyUid, metadata.uid or metadata.name.
func (c *PolicyCache) Get(id string) (v1alpha1.SecurityPolicy, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	k, ok := c.findKeyLocked(id)
	if !ok {
		return v1alpha1.SecurityPolicy{}, false
	}
	c.clock++
	c.lru[k] = c.clock
	stored := c.policies[k]
	return *stored.DeepCopy(), true
}

// GetActive returns the policy only when its phase is Active (or unset, which
// the cache treats as active for tests/watch-ordered setups).
func (c *PolicyCache) GetActive(id string) (v1alpha1.SecurityPolicy, bool) {
	p, ok := c.Get(id)
	if !ok {
		return v1alpha1.SecurityPolicy{}, false
	}
	if !IsActive(p) {
		return v1alpha1.SecurityPolicy{}, false
	}
	return p, true
}

// IsActive reports whether a policy is enforceable.
func IsActive(p v1alpha1.SecurityPolicy) bool {
	return p.Status.Phase == "" || p.Status.Phase == v1alpha1.PolicyPhaseActive
}

// List returns a snapshot of all cached policies.
func (c *PolicyCache) List() []v1alpha1.SecurityPolicy {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]v1alpha1.SecurityPolicy, 0, len(c.policies))
	for _, p := range c.policies {
		out = append(out, *p.DeepCopy())
	}
	return out
}

// ListActive returns active policies sorted by ascending priority, then name.
func (c *PolicyCache) ListActive() []v1alpha1.SecurityPolicy {
	out := make([]v1alpha1.SecurityPolicy, 0)
	for _, p := range c.List() {
		if IsActive(p) {
			out = append(out, p)
		}
	}
	sortPolicies(out)
	return out
}

func sortPolicies(out []v1alpha1.SecurityPolicy) {
	// insertion sort keeps the dependency footprint tiny and stable.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0; j-- {
			a, b := out[j-1], out[j]
			if policyLess(b, a) {
				out[j-1], out[j] = b, a
				continue
			}
			break
		}
	}
}

func policyLess(a, b v1alpha1.SecurityPolicy) bool {
	if a.Spec.Priority != b.Spec.Priority {
		return a.Spec.Priority < b.Spec.Priority
	}
	return a.Name < b.Name
}

// Len returns the number of cached policies.
func (c *PolicyCache) Len() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.policies)
}

// Version returns the monotonically increasing cache version.
func (c *PolicyCache) Version() uint64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.version
}

// Invalidate bumps the cache version and wakes waiters (watch event hook).
func (c *PolicyCache) Invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.version++
	c.cond.Broadcast()
}

// WaitForChange blocks until the cache version exceeds since or ctx is done.
// It returns the latest version.
func (c *PolicyCache) WaitForChange(ctx context.Context, since uint64) uint64 {
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			c.mu.Lock()
			c.cond.Broadcast()
			c.mu.Unlock()
		case <-done:
		}
	}()
	c.mu.Lock()
	defer c.mu.Unlock()
	for c.version <= since {
		if ctx.Err() != nil {
			return c.version
		}
		c.cond.Wait()
	}
	return c.version
}

// Resync replaces the cache contents with a full watch list snapshot.
func (c *PolicyCache) Resync(policies []v1alpha1.SecurityPolicy) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.policies = make(map[string]v1alpha1.SecurityPolicy, len(policies))
	c.lru = make(map[string]uint64, len(policies))
	for i, p := range policies {
		key := p.PolicyUID()
		cp := p.DeepCopy()
		c.policies[key] = *cp
		c.lru[key] = uint64(i + 1)
	}
	for len(c.policies) > c.capacity {
		c.evictLocked()
	}
	c.clock = uint64(len(policies))
	c.version++
	c.lastSync = time.Now().UTC()
	c.cond.Broadcast()
}

// LastSync returns the time of the last Resync.
func (c *PolicyCache) LastSync() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.lastSync
}
