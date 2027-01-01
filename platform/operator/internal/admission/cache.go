package admission

import (
	"container/list"
	"sync"
	"time"

	"monitoring.platform.io/operator-core/internal/ports"
)

// DecisionCache is a bounded LRU cache with TTL for admission evaluation
// results. Evaluator errors/timeouts are never cached. Every cached decision is
// still audited on every request.
type DecisionCache struct {
	mu      sync.Mutex
	max     int
	ttl     time.Duration
	clock   ports.Clock
	ll      *list.List
	entries map[string]*list.Element
}

type cacheEntry struct {
	key       string
	result    ports.EvaluationResult
	expiresAt time.Time
}

// NewDecisionCache builds a bounded LRU/TTL cache. ttl <= 0 or max <= 0
// disables caching.
func NewDecisionCache(max int, ttl time.Duration, clock ports.Clock) *DecisionCache {
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &DecisionCache{
		max:     max,
		ttl:     ttl,
		clock:   clock,
		ll:      list.New(),
		entries: map[string]*list.Element{},
	}
}

// Enabled reports whether caching is active.
func (c *DecisionCache) Enabled() bool { return c.max > 0 && c.ttl > 0 }

// Get returns a cached result when present and unexpired.
func (c *DecisionCache) Get(key string) (ports.EvaluationResult, bool) {
	if !c.Enabled() {
		return ports.EvaluationResult{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.entries[key]
	if !ok {
		return ports.EvaluationResult{}, false
	}
	ent := el.Value.(*cacheEntry)
	if !c.clock.Now().Before(ent.expiresAt) {
		c.ll.Remove(el)
		delete(c.entries, key)
		return ports.EvaluationResult{}, false
	}
	c.ll.MoveToFront(el)
	return cloneResult(ent.result), true
}

// Set inserts or refreshes a result, evicting the least-recently-used entry
// when at capacity.
func (c *DecisionCache) Set(key string, result ports.EvaluationResult) {
	if !c.Enabled() {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	expires := c.clock.Now().Add(c.ttl)
	if el, ok := c.entries[key]; ok {
		ent := el.Value.(*cacheEntry)
		ent.result = cloneResult(result)
		ent.expiresAt = expires
		c.ll.MoveToFront(el)
		return
	}
	for c.ll.Len() >= c.max {
		oldest := c.ll.Back()
		if oldest == nil {
			break
		}
		c.ll.Remove(oldest)
		delete(c.entries, oldest.Value.(*cacheEntry).key)
	}
	el := c.ll.PushFront(&cacheEntry{key: key, result: cloneResult(result), expiresAt: expires})
	c.entries[key] = el
}

// Len returns the number of live cache entries.
func (c *DecisionCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ll.Len()
}

// PurgeExpired removes expired entries.
func (c *DecisionCache) PurgeExpired() {
	if !c.Enabled() {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock.Now()
	for key, el := range c.entries {
		if !now.Before(el.Value.(*cacheEntry).expiresAt) {
			c.ll.Remove(el)
			delete(c.entries, key)
		}
	}
}

func cloneResult(r ports.EvaluationResult) ports.EvaluationResult {
	out := r
	if r.Inputs != nil {
		out.Inputs = make(map[string]string, len(r.Inputs))
		for k, v := range r.Inputs {
			out.Inputs[k] = v
		}
	}
	return out
}
