package tenancy

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/ports"
)

// Limit enforcement sentinel errors (BR4.1).
var (
	// ErrQuotaExceeded is returned when a tenant resource quota is exceeded.
	ErrQuotaExceeded = errors.New("tenant quota exceeded")
	// ErrRateLimited is returned when a tenant rate/concurrency/cardinality limit is exceeded.
	ErrRateLimited = errors.New("tenant rate limit exceeded")
	// ErrTenantSuspended is returned when requests are made for a suspended tenant.
	ErrTenantSuspended = errors.New("tenant is suspended")
)

// ResourceUsage is the usage sample checked against a Tenant resource quota.
type ResourceUsage struct {
	CPU     string
	Memory  string
	Storage string
	Pods    int32
}

// BreachEvent describes a quota or rate-limit breach for metrics/status hooks.
type BreachEvent struct {
	TenantId string
	Kind     string // "quota" or "rate"
	Status   string
	Reason   string
}

// BreachCallback receives enforcement breach events.
type BreachCallback func(BreachEvent)

type tenantLimitState struct {
	hasQuota   bool
	quota      v1alpha1.TenantQuotas
	hasRate    bool
	rate       v1alpha1.TenantRateLimits
	quotaState string
	rateState  string

	tokens     float64
	lastRefill time.Time

	ingestUsed   int64
	ingestDay    string
	ingestLimit  int64
	hasIngestCap bool

	activeQueries int32
	suspended     bool
}

// Enforcer holds per-tenant quota/rate-limit enforcement state. State is
// strictly per tenant so a breach by one tenant never affects another
// (BR4.2 noisy-neighbour isolation).
type Enforcer struct {
	mu       sync.Mutex
	clock    ports.Clock
	onBreach BreachCallback
	tenants  map[string]*tenantLimitState
}

// NewEnforcer constructs an Enforcer using clock for token-bucket refill and
// daily ingest windows. A nil clock uses the real clock.
func NewEnforcer(clock ports.Clock, onBreach BreachCallback) *Enforcer {
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &Enforcer{clock: clock, onBreach: onBreach, tenants: map[string]*tenantLimitState{}}
}

func (e *Enforcer) stateLocked(tenantId string) *tenantLimitState {
	st, ok := e.tenants[tenantId]
	if !ok {
		st = &tenantLimitState{
			quotaState: v1alpha1.EnforcementStatusPending,
			rateState:  v1alpha1.EnforcementStatusPending,
		}
		e.tenants[tenantId] = st
	}
	return st
}

func (e *Enforcer) now() time.Time {
	if e == nil || e.clock == nil {
		return time.Now().UTC()
	}
	return e.clock.Now().UTC()
}

func (e *Enforcer) emit(ev BreachEvent) {
	if e != nil && e.onBreach != nil {
		e.onBreach(ev)
	}
}

func (e *Enforcer) emitAsync(ev BreachEvent) {
	// Call outside the lock to keep callbacks deadlock-free.
	e.emit(ev)
}

func quotaEqual(a, b v1alpha1.TenantQuotas) bool {
	return a.CPU == b.CPU && a.Memory == b.Memory && a.Storage == b.Storage && int32PtrEqual(a.Pods, b.Pods)
}

func rateLimitsEqual(a, b v1alpha1.TenantRateLimits) bool {
	return a.IngestBytesPerDay == b.IngestBytesPerDay &&
		int32PtrEqual(a.RequestsPerMinute, b.RequestsPerMinute) &&
		int32PtrEqual(a.CardinalityLimit, b.CardinalityLimit) &&
		int32PtrEqual(a.QueryConcurrencyLimit, b.QueryConcurrencyLimit)
}

func int32PtrEqual(a, b *int32) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func copyQuota(q *v1alpha1.TenantQuotas) v1alpha1.TenantQuotas {
	if q == nil {
		return v1alpha1.TenantQuotas{}
	}
	out := v1alpha1.TenantQuotas{CPU: q.CPU, Memory: q.Memory, Storage: q.Storage}
	if q.Pods != nil {
		v := *q.Pods
		out.Pods = &v
	}
	return out
}

func copyRateLimits(r *v1alpha1.TenantRateLimits) v1alpha1.TenantRateLimits {
	if r == nil {
		return v1alpha1.TenantRateLimits{}
	}
	out := v1alpha1.TenantRateLimits{IngestBytesPerDay: r.IngestBytesPerDay}
	cp := func(p *int32) *int32 {
		if p == nil {
			return nil
		}
		v := *p
		return &v
	}
	out.RequestsPerMinute = cp(r.RequestsPerMinute)
	out.CardinalityLimit = cp(r.CardinalityLimit)
	out.QueryConcurrencyLimit = cp(r.QueryConcurrencyLimit)
	return out
}

// SetQuota applies tenant resource quota limits and returns true when the
// limits changed (used for change Events, BR4.3). An empty quota means no
// resource limits (Enforced).
func (e *Enforcer) SetQuota(tenantId string, quotas *v1alpha1.TenantQuotas) bool {
	if e == nil {
		return false
	}
	newQuota := copyQuota(quotas)
	e.mu.Lock()
	defer e.mu.Unlock()
	st := e.stateLocked(tenantId)
	changed := !st.hasQuota || !quotaEqual(st.quota, newQuota)
	st.hasQuota = true
	st.quota = newQuota
	if st.quotaState != v1alpha1.EnforcementStatusExceeded {
		st.quotaState = v1alpha1.EnforcementStatusEnforced
	}
	return changed
}

// SetRateLimits applies tenant rate limits and returns true when they changed.
func (e *Enforcer) SetRateLimits(tenantId string, limits *v1alpha1.TenantRateLimits) bool {
	if e == nil {
		return false
	}
	newRate := copyRateLimits(limits)
	e.mu.Lock()
	defer e.mu.Unlock()
	st := e.stateLocked(tenantId)
	changed := !st.hasRate || !rateLimitsEqual(st.rate, newRate)
	st.hasRate = true
	st.rate = newRate
	st.tokens = 0
	st.lastRefill = e.now()
	if rpm := newRate.RequestsPerMinute; rpm != nil {
		st.tokens = float64(*rpm)
	}
	st.hasIngestCap = false
	st.ingestLimit = 0
	if newRate.IngestBytesPerDay != "" {
		if q, err := resource.ParseQuantity(newRate.IngestBytesPerDay); err == nil && q.Sign() >= 0 {
			st.hasIngestCap = true
			st.ingestLimit = q.Value()
		} else {
			// Invalid limits fail closed (recorded by validation upstream).
			st.hasIngestCap = true
			st.ingestLimit = 0
		}
	}
	if st.rateState != v1alpha1.EnforcementStatusThrottled {
		st.rateState = v1alpha1.EnforcementStatusEnforced
	}
	return changed
}

// SetSuspended marks a tenant suspended (all enforcement calls deny,
// BR3.1) or resumed.
func (e *Enforcer) SetSuspended(tenantId string, suspended bool) {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stateLocked(tenantId).suspended = suspended
}

// RemoveTenant drops all enforcement state for a deleted tenant.
func (e *Enforcer) RemoveTenant(tenantId string) {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.tenants, tenantId)
}

// QuotaStatus returns the tenant quota enforcement status (default Pending).
func (e *Enforcer) QuotaStatus(tenantId string) string {
	if e == nil {
		return v1alpha1.EnforcementStatusPending
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if st, ok := e.tenants[tenantId]; ok && st.quotaState != "" {
		return st.quotaState
	}
	return v1alpha1.EnforcementStatusPending
}

// RateLimitStatus returns the tenant rate-limit enforcement status.
func (e *Enforcer) RateLimitStatus(tenantId string) string {
	if e == nil {
		return v1alpha1.EnforcementStatusPending
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if st, ok := e.tenants[tenantId]; ok && st.rateState != "" {
		return st.rateState
	}
	return v1alpha1.EnforcementStatusPending
}

func (e *Enforcer) suspendedLocked(st *tenantLimitState, tenantId string) error {
	if st.suspended {
		return fmt.Errorf("%w: tenant %q access and ingestion are stopped; data is retained per retention policy", ErrTenantSuspended, tenantId)
	}
	return nil
}

// CheckQuota evaluates usage against the tenant's resource quota. On breach it
// sets status Exceeded, invokes the breach callback and returns a clear tenant
// error; within limits it restores Enforced.
func (e *Enforcer) CheckQuota(tenantId string, usage ResourceUsage) error {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	st := e.stateLocked(tenantId)
	if err := e.suspendedLocked(st, tenantId); err != nil {
		e.mu.Unlock()
		return err
	}
	if !st.hasQuota {
		e.mu.Unlock()
		return nil
	}
	exceeded := false
	if _, err := compareQuantityLimit(st.quota.CPU, usage.CPU); err != nil {
		e.mu.Unlock()
		return err
	}
	if quantityExceeds(st.quota.CPU, usage.CPU) {
		exceeded = true
	}
	if !exceeded && quantityExceeds(st.quota.Memory, usage.Memory) {
		exceeded = true
	}
	if !exceeded && quantityExceeds(st.quota.Storage, usage.Storage) {
		exceeded = true
	}
	if !exceeded && st.quota.Pods != nil && usage.Pods > *st.quota.Pods {
		exceeded = true
	}
	if exceeded {
		st.quotaState = v1alpha1.EnforcementStatusExceeded
		e.mu.Unlock()
		e.emitAsync(BreachEvent{TenantId: tenantId, Kind: "quota", Status: v1alpha1.EnforcementStatusExceeded, Reason: "tenant resource quota exceeded"})
		return fmt.Errorf("%w: tenant %q usage exceeds its resource quota (cpu/memory/pods/storage); the request is rejected", ErrQuotaExceeded, tenantId)
	}
	st.quotaState = v1alpha1.EnforcementStatusEnforced
	e.mu.Unlock()
	return nil
}

// compareQuantityLimit validates a limit string when present. It returns an
// error only for an invalid limit (fail closed).
func compareQuantityLimit(limit, usage string) (int, error) {
	if limit == "" {
		return 0, nil
	}
	l, err := resource.ParseQuantity(limit)
	if err != nil {
		return 0, fmt.Errorf("%w: invalid configured quota limit", ErrQuotaExceeded)
	}
	if usage == "" {
		usage = "0"
	}
	u, err := resource.ParseQuantity(usage)
	if err != nil {
		return 0, fmt.Errorf("%w: invalid usage quantity", ErrQuotaExceeded)
	}
	return u.Cmp(l), nil
}

func quantityExceeds(limit, usage string) bool {
	if limit == "" {
		return false
	}
	cmp, err := compareQuantityLimit(limit, usage)
	if err != nil {
		return true // fail closed on malformed limits/usage
	}
	return cmp > 0
}

// AllowRequest consumes one request token from the tenant's requests-per-minute
// token bucket. A requestsPerMinute of 0 denies every request; unset means
// unlimited. Breaches set status Throttled and return ErrRateLimited.
func (e *Enforcer) AllowRequest(tenantId string) error {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	st := e.stateLocked(tenantId)
	if err := e.suspendedLocked(st, tenantId); err != nil {
		e.mu.Unlock()
		return err
	}
	if !st.hasRate || st.rate.RequestsPerMinute == nil {
		e.mu.Unlock()
		return nil
	}
	capacity := float64(*st.rate.RequestsPerMinute)
	now := e.now()
	if st.lastRefill.IsZero() {
		st.lastRefill = now
		st.tokens = capacity
	}
	if elapsed := now.Sub(st.lastRefill).Seconds(); elapsed > 0 {
		st.tokens += elapsed * (capacity / 60.0)
		if st.tokens > capacity {
			st.tokens = capacity
		}
		st.lastRefill = now
	}
	if st.tokens < 1 {
		st.rateState = v1alpha1.EnforcementStatusThrottled
		limit := *st.rate.RequestsPerMinute
		e.mu.Unlock()
		e.emitAsync(BreachEvent{TenantId: tenantId, Kind: "rate", Status: v1alpha1.EnforcementStatusThrottled, Reason: "requestsPerMinute exceeded"})
		return fmt.Errorf("%w: tenant %q exceeded requestsPerMinute=%d; request throttled", ErrRateLimited, tenantId, limit)
	}
	st.tokens--
	st.rateState = v1alpha1.EnforcementStatusEnforced
	e.mu.Unlock()
	return nil
}

// RecordIngest consumes bytes from the tenant's daily ingest budget
// (ingestBytesPerDay). A zero budget denies any ingest; unset means unlimited.
func (e *Enforcer) RecordIngest(tenantId string, bytes int64) error {
	if e == nil {
		return nil
	}
	if bytes < 0 {
		return fmt.Errorf("%w: ingest bytes must be non-negative", ErrRateLimited)
	}
	e.mu.Lock()
	st := e.stateLocked(tenantId)
	if err := e.suspendedLocked(st, tenantId); err != nil {
		e.mu.Unlock()
		return err
	}
	if !st.hasRate || !st.hasIngestCap {
		e.mu.Unlock()
		return nil
	}
	day := e.now().Format("2006-01-02")
	if st.ingestDay != day {
		st.ingestDay = day
		st.ingestUsed = 0
	}
	if st.ingestUsed+bytes > st.ingestLimit {
		st.rateState = v1alpha1.EnforcementStatusThrottled
		e.mu.Unlock()
		e.emitAsync(BreachEvent{TenantId: tenantId, Kind: "rate", Status: v1alpha1.EnforcementStatusThrottled, Reason: "ingestBytesPerDay exceeded"})
		return fmt.Errorf("%w: tenant %q exceeded ingestBytesPerDay; ingest throttled", ErrRateLimited, tenantId)
	}
	st.ingestUsed += bytes
	st.rateState = v1alpha1.EnforcementStatusEnforced
	e.mu.Unlock()
	return nil
}

// CheckCardinality rejects when current active series exceed the tenant's
// cardinalityLimit.
func (e *Enforcer) CheckCardinality(tenantId string, current int) error {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	st := e.stateLocked(tenantId)
	if err := e.suspendedLocked(st, tenantId); err != nil {
		e.mu.Unlock()
		return err
	}
	if !st.hasRate || st.rate.CardinalityLimit == nil {
		e.mu.Unlock()
		return nil
	}
	if int32(current) > *st.rate.CardinalityLimit {
		st.rateState = v1alpha1.EnforcementStatusThrottled
		limit := *st.rate.CardinalityLimit
		e.mu.Unlock()
		e.emitAsync(BreachEvent{TenantId: tenantId, Kind: "rate", Status: v1alpha1.EnforcementStatusThrottled, Reason: "cardinalityLimit exceeded"})
		return fmt.Errorf("%w: tenant %q exceeded cardinalityLimit=%d; ingest throttled", ErrRateLimited, tenantId, limit)
	}
	st.rateState = v1alpha1.EnforcementStatusEnforced
	e.mu.Unlock()
	return nil
}

// AcquireQuerySlot reserves a query concurrency slot for the tenant and
// returns a release function. It rejects when queryConcurrencyLimit is reached.
func (e *Enforcer) AcquireQuerySlot(tenantId string) (func(), error) {
	if e == nil {
		return func() {}, nil
	}
	e.mu.Lock()
	st := e.stateLocked(tenantId)
	if err := e.suspendedLocked(st, tenantId); err != nil {
		e.mu.Unlock()
		return nil, err
	}
	if st.hasRate && st.rate.QueryConcurrencyLimit != nil {
		limit := *st.rate.QueryConcurrencyLimit
		if st.activeQueries+1 > limit {
			st.rateState = v1alpha1.EnforcementStatusThrottled
			e.mu.Unlock()
			e.emitAsync(BreachEvent{TenantId: tenantId, Kind: "rate", Status: v1alpha1.EnforcementStatusThrottled, Reason: "queryConcurrencyLimit exceeded"})
			return nil, fmt.Errorf("%w: tenant %q reached queryConcurrencyLimit=%d; query throttled", ErrRateLimited, tenantId, limit)
		}
	}
	st.activeQueries++
	st.rateState = v1alpha1.EnforcementStatusEnforced
	e.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			e.mu.Lock()
			if s, ok := e.tenants[tenantId]; ok && s.activeQueries > 0 {
				s.activeQueries--
			}
			e.mu.Unlock()
		})
	}, nil
}
