package evaluation

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/ports"
	"monitoring.platform.io/operator-core/internal/securitypolicy/spi"
)

// newTestPipeline wires a pipeline over the given cache and stub evaluators.
func newTestPipeline(t *testing.T, cache *PolicyCache, stubs ...*stubEvaluator) *Pipeline {
	t.Helper()
	reg := newTestRegistry(stubs...)
	return NewPipeline(PipelineOptions{
		Cache:   cache,
		Registry: reg,
		Wrapper: NewFailClosedWrapper(WrapperOptions{Router: NewRouter(reg), SkipHealthCheck: true}),
		Limiter: NewTenantRateLimiter(RateLimitOptions{Burst: 10000}),
		Clock:   ports.RealClock{},
	})
}

// TestPipelineNoMatchingPolicies allows admission when nothing matches.
func TestPipelineNoMatchingPolicies(t *testing.T) {
	cache := NewPolicyCache(CacheOptions{})
	p := newTestPipeline(t, cache)
	res := p.Evaluate(context.Background(), spi.EvalRequest{TenantScope: "tenant-a"})
	if !res.Allowed || res.Decision != spi.DecisionAllow {
		t.Fatalf("empty pipeline must allow, got %+v", res)
	}
	if len(res.Results) != 0 {
		t.Fatalf("expected no policy results, got %+v", res.Results)
	}
}

// TestPipelinePriorityOrder verifies policies evaluate in ascending priority
// and the first Enforce DENY short-circuits the rest (BR2.2).
func TestPipelinePriorityOrder(t *testing.T) {
	denyLow := &stubEvaluator{name: EvaluatorPodSecurity, kind: "PodSecurity", decision: spi.DecisionDeny, reason: "denied by low priority"}
	allowHigh := &stubEvaluator{name: EvaluatorRegistryAllowlist, kind: "RegistryAllowlist", decision: spi.DecisionAllow, reason: "allowed"}
	cache := NewPolicyCache(CacheOptions{})
	// Priority 200 (later) would allow; priority 100 (earlier) denies.
	cache.Upsert(testPolicy("low-priority-deny", v1alpha1.PolicyKindPodSecurity, v1alpha1.PolicyScopeCluster, "",
		v1alpha1.DecisionModeEnforce, 100, false,
		v1alpha1.PolicySpec{PodSecurity: &v1alpha1.PodSecuritySpec{Level: "restricted"}}))
	cache.Upsert(testPolicy("high-priority-allow", v1alpha1.PolicyKindRegistryAllowlist, v1alpha1.PolicyScopeCluster, "",
		v1alpha1.DecisionModeEnforce, 200, false,
		v1alpha1.PolicySpec{RegistryAllowlist: &v1alpha1.RegistryAllowlistSpec{Allowlist: []string{"ghcr.io"}}}))
	p := newTestPipeline(t, cache, denyLow, allowHigh)

	res := p.Evaluate(context.Background(), spi.EvalRequest{TenantScope: "cluster"})
	if res.Allowed || res.Decision != spi.DecisionDeny {
		t.Fatalf("first Enforce DENY must short-circuit, got %+v", res)
	}
	if len(res.Results) != 1 || res.Results[0].PolicyName != "low-priority-deny" {
		t.Fatalf("pipeline must stop at the first denial, got %+v", res.Results)
	}
}

// TestPipelineEnforceDenyShortCircuit verifies a DENY from any Enforce policy
// denies admission with the policy reason.
func TestPipelineEnforceDenyShortCircuit(t *testing.T) {
	deny := &stubEvaluator{name: EvaluatorPodSecurity, kind: "PodSecurity", decision: spi.DecisionDeny, reason: "privileged container is not allowed"}
	cache := NewPolicyCache(CacheOptions{})
	cache.Upsert(podSecurityPolicy("pss-restricted", "restricted", false))
	p := newTestPipeline(t, cache, deny)

	res := p.Evaluate(context.Background(), spi.EvalRequest{TenantScope: "cluster"})
	if res.Allowed {
		t.Fatal("Enforce DENY must deny admission")
	}
	if !strings.Contains(res.Reason, "privileged container") {
		t.Fatalf("deny reason must surface the policy reason, got %q", res.Reason)
	}
	if len(res.Results) != 1 || res.Results[0].Decision != spi.DecisionDeny || res.Results[0].Mode != string(v1alpha1.DecisionModeEnforce) {
		t.Fatalf("unexpected policy results %+v", res.Results)
	}
}

// TestPipelineAuditModeAllowsButRecords verifies Audit mode logs the violation
// without denying admission (BR2.3).
func TestPipelineAuditModeAllowsButRecords(t *testing.T) {
	deny := &stubEvaluator{name: EvaluatorPodSecurity, kind: "PodSecurity", decision: spi.DecisionDeny, reason: "would violate"}
	cache := NewPolicyCache(CacheOptions{})
	cache.Upsert(testPolicy("audit-pol", v1alpha1.PolicyKindPodSecurity, v1alpha1.PolicyScopeCluster, "",
		v1alpha1.DecisionModeAudit, 100, false,
		v1alpha1.PolicySpec{PodSecurity: &v1alpha1.PodSecuritySpec{Level: "restricted"}}))
	p := newTestPipeline(t, cache, deny)

	res := p.Evaluate(context.Background(), spi.EvalRequest{TenantScope: "cluster"})
	if !res.Allowed || res.Decision != spi.DecisionAllow {
		t.Fatalf("Audit mode must allow admission, got %+v", res)
	}
	if len(res.Results) != 1 || res.Results[0].Decision != spi.DecisionDeny {
		t.Fatalf("Audit mode must record the violation decision, got %+v", res.Results)
	}
}

// TestPipelineWarnModeAnnotates verifies Warn mode allows admission and adds
// the warning annotation keyed by policy uid (BR2.4, plan Task 3.3).
func TestPipelineWarnModeAnnotates(t *testing.T) {
	deny := &stubEvaluator{name: EvaluatorPodSecurity, kind: "PodSecurity", decision: spi.DecisionDeny, reason: "seccomp missing"}
	cache := NewPolicyCache(CacheOptions{})
	pol := testPolicy("warn-pol", v1alpha1.PolicyKindPodSecurity, v1alpha1.PolicyScopeCluster, "",
		v1alpha1.DecisionModeWarn, 100, false,
		v1alpha1.PolicySpec{PodSecurity: &v1alpha1.PodSecuritySpec{Level: "restricted"}})
	cache.Upsert(pol)
	p := newTestPipeline(t, cache, deny)

	res := p.Evaluate(context.Background(), spi.EvalRequest{TenantScope: "cluster"})
	if !res.Allowed {
		t.Fatalf("Warn mode must allow admission, got %+v", res)
	}
	key := WarningAnnotationPrefix + pol.PolicyUID()
	if reason, ok := res.Annotations[key]; !ok || reason != "seccomp missing" {
		t.Fatalf("expected warning annotation %q, got %+v", key, res.Annotations)
	}
}

// TestPipelineTenantScopeMatching verifies tenant-scoped policies apply only
// to their tenant and cluster-scoped policies apply everywhere (BR6.1).
func TestPipelineTenantScopeMatching(t *testing.T) {
	allow := &stubEvaluator{name: EvaluatorRegistryAllowlist, kind: "RegistryAllowlist", decision: spi.DecisionAllow, reason: "ok"}
	deny := &stubEvaluator{name: EvaluatorRegistryAllowlist, kind: "RegistryAllowlist", decision: spi.DecisionDeny, reason: "registry not allowlisted"}
	cache := NewPolicyCache(CacheOptions{})
	cache.Upsert(testPolicy("tenant-policy", v1alpha1.PolicyKindRegistryAllowlist, v1alpha1.PolicyScopeTenant, "tenant-a",
		v1alpha1.DecisionModeEnforce, 100, false,
		v1alpha1.PolicySpec{RegistryAllowlist: &v1alpha1.RegistryAllowlistSpec{Allowlist: []string{"ghcr.io"}}}))
	p := newTestPipeline(t, cache, allow, deny)

	// tenant-a matches the tenant policy (allow stub).
	res := p.Evaluate(context.Background(), spi.EvalRequest{TenantScope: "tenant-a"})
	if !res.Allowed || len(res.Results) != 1 {
		t.Fatalf("tenant-a must match the tenant policy, got %+v", res)
	}
	// tenant-b matches nothing.
	res = p.Evaluate(context.Background(), spi.EvalRequest{TenantScope: "tenant-b"})
	if !res.Allowed || len(res.Results) != 0 {
		t.Fatalf("tenant-b must not match tenant-a policy, got %+v", res)
	}
}

// TestPipelineTenantPolicyDenies verifies the deny path for a tenant policy.
func TestPipelineTenantPolicyDenies(t *testing.T) {
	deny := &stubEvaluator{name: EvaluatorRegistryAllowlist, kind: "RegistryAllowlist", decision: spi.DecisionDeny, reason: "registry not allowlisted"}
	cache := NewPolicyCache(CacheOptions{})
	cache.Upsert(testPolicy("tenant-deny", v1alpha1.PolicyKindRegistryAllowlist, v1alpha1.PolicyScopeTenant, "tenant-a",
		v1alpha1.DecisionModeEnforce, 100, false,
		v1alpha1.PolicySpec{RegistryAllowlist: &v1alpha1.RegistryAllowlistSpec{Allowlist: []string{"ghcr.io"}}}))
	p := newTestPipeline(t, cache, deny)
	res := p.Evaluate(context.Background(), spi.EvalRequest{TenantScope: "tenant-a"})
	if res.Allowed {
		t.Fatal("tenant policy DENY must deny admission")
	}
}

// TestPipelinePolicyMatches covers the scope matching matrix directly.
func TestPipelinePolicyMatches(t *testing.T) {
	cluster := testPolicy("c", v1alpha1.PolicyKindPodSecurity, v1alpha1.PolicyScopeCluster, "", v1alpha1.DecisionModeEnforce, 1, false,
		v1alpha1.PolicySpec{PodSecurity: &v1alpha1.PodSecuritySpec{Level: "restricted"}})
	tenant := testPolicy("t", v1alpha1.PolicyKindPodSecurity, v1alpha1.PolicyScopeTenant, "tenant-a", v1alpha1.DecisionModeEnforce, 1, false,
		v1alpha1.PolicySpec{PodSecurity: &v1alpha1.PodSecuritySpec{Level: "restricted"}})
	noTenant := testPolicy("nt", v1alpha1.PolicyKindPodSecurity, v1alpha1.PolicyScopeTenant, "", v1alpha1.DecisionModeEnforce, 1, false,
		v1alpha1.PolicySpec{PodSecurity: &v1alpha1.PodSecuritySpec{Level: "restricted"}})

	cases := []struct {
		name   string
		policy v1alpha1.SecurityPolicy
		req    spi.EvalRequest
		want   bool
	}{
		{"cluster matches any scope", cluster, spi.EvalRequest{TenantScope: "tenant-x"}, true},
		{"tenant matches its own scope", tenant, spi.EvalRequest{TenantScope: "tenant-a"}, true},
		{"tenant matches by TenantID", tenant, spi.EvalRequest{TenantID: "tenant-a"}, true},
		{"tenant rejects other scopes", tenant, spi.EvalRequest{TenantScope: "tenant-b"}, false},
		{"tenant without ref matches nothing", noTenant, spi.EvalRequest{TenantScope: "tenant-a"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := PolicyMatches(tc.policy, tc.req); got != tc.want {
				t.Fatalf("PolicyMatches = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestPipelineSuspendedPolicyNotEvaluated verifies Suspended policies leave
// the enforcement path.
func TestPipelineSuspendedPolicyNotEvaluated(t *testing.T) {
	deny := &stubEvaluator{name: EvaluatorPodSecurity, kind: "PodSecurity", decision: spi.DecisionDeny, reason: "no"}
	cache := NewPolicyCache(CacheOptions{})
	pol := podSecurityPolicy("suspended-pol", "restricted", false)
	pol.Status.Phase = v1alpha1.PolicyPhaseSuspended
	cache.Upsert(pol)
	p := newTestPipeline(t, cache, deny)
	res := p.Evaluate(context.Background(), spi.EvalRequest{TenantScope: "cluster"})
	if !res.Allowed || len(res.Results) != 0 {
		t.Fatalf("suspended policy must not evaluate, got %+v", res)
	}
}

// TestPipelineRateLimitDeny verifies the tenant token bucket denial path
// (plan Task 4.3: HTTP 429 maps to admission DENY with a fixed reason).
func TestPipelineRateLimitDeny(t *testing.T) {
	allow := &stubEvaluator{name: EvaluatorPodSecurity, kind: "PodSecurity", decision: spi.DecisionAllow, reason: "ok"}
	cache := NewPolicyCache(CacheOptions{})
	cache.Upsert(podSecurityPolicy("rate-pol", "restricted", false))
	reg := newTestRegistry(allow)
	p := NewPipeline(PipelineOptions{
		Cache:   cache,
		Registry: reg,
		Wrapper: NewFailClosedWrapper(WrapperOptions{Router: NewRouter(reg), SkipHealthCheck: true}),
		Limiter: NewTenantRateLimiter(RateLimitOptions{RatePerSecond: 1, Burst: 1}),
		Clock:   ports.RealClock{},
	})
	req := spi.EvalRequest{TenantScope: "tenant-a"}
	if res := p.Evaluate(context.Background(), req); !res.Allowed {
		t.Fatalf("first request within burst must be allowed, got %+v", res)
	}
	res := p.Evaluate(context.Background(), req)
	if res.Allowed || !res.RateLimited || res.Reason != "Tenant rate limit exceeded" {
		t.Fatalf("exhausted bucket must deny with rate limit reason, got %+v", res)
	}
}

// TestPipelineEvaluatorFailureDenies verifies a failing evaluator fails closed
// through the pipeline (BR2.1).
func TestPipelineEvaluatorFailureDenies(t *testing.T) {
	broken := &stubEvaluator{name: EvaluatorPodSecurity, kind: "PodSecurity", err: errors.New("boom")}
	cache := NewPolicyCache(CacheOptions{})
	cache.Upsert(podSecurityPolicy("broken-pol", "restricted", false))
	p := newTestPipeline(t, cache, broken)
	res := p.Evaluate(context.Background(), spi.EvalRequest{TenantScope: "cluster"})
	if res.Allowed {
		t.Fatal("evaluator failure must deny admission (fail closed)")
	}
}

// TestPipelineEvaluateByID covers the Contract 5 single-policy resolution:
// unknown/inactive policies are not found (404 upstream).
func TestPipelineEvaluateByID(t *testing.T) {
	ev := &stubEvaluator{name: EvaluatorPodSecurity, kind: "PodSecurity", decision: spi.DecisionDeny, reason: "denied"}
	cache := NewPolicyCache(CacheOptions{})
	pol := podSecurityPolicy("pol-by-id", "restricted", false)
	cache.Upsert(pol)
	susp := podSecurityPolicy("pol-susp", "restricted", false)
	susp.Status.Phase = v1alpha1.PolicyPhaseSuspended
	cache.Upsert(susp)
	p := newTestPipeline(t, cache, ev)

	res, found := p.EvaluateByID(context.Background(), pol.PolicyUID(), spi.EvalRequest{})
	if !found || res.Decision != spi.DecisionDeny || res.PolicyID != pol.PolicyUID() {
		t.Fatalf("EvaluateByID = %+v found=%v", res, found)
	}
	if _, found := p.EvaluateByID(context.Background(), "no-such-policy", spi.EvalRequest{}); found {
		t.Fatal("unknown policy must not be found")
	}
	if _, found := p.EvaluateByID(context.Background(), susp.PolicyUID(), spi.EvalRequest{}); found {
		t.Fatal("suspended policy must not be found")
	}
}

// TestPipelineEvaluateByIDDetailed verifies the error surface used to map
// timeout/unhealthy to 504/503 at the SPI endpoint.
func TestPipelineEvaluateByIDDetailed(t *testing.T) {
	slow := &stubEvaluator{name: EvaluatorPodSecurity, kind: "PodSecurity", decision: spi.DecisionAllow, delay: 200 * time.Millisecond}
	cache := NewPolicyCache(CacheOptions{})
	pol := podSecurityPolicy("slow-pol", "restricted", false)
	cache.Upsert(pol)
	reg := newTestRegistry(slow)
	p := NewPipeline(PipelineOptions{
		Cache:    cache,
		Registry: reg,
		Wrapper:  NewFailClosedWrapper(WrapperOptions{Router: NewRouter(reg), DefaultTimeout: 50 * time.Millisecond, SkipHealthCheck: true}),
		Limiter:  NewTenantRateLimiter(RateLimitOptions{}),
		Clock:    ports.RealClock{},
	})
	res, err, found := p.EvaluateByIDDetailed(context.Background(), pol.PolicyUID(), spi.EvalRequest{})
	if !found {
		t.Fatal("policy must be found")
	}
	if !errors.Is(err, ErrEvaluationTimeout) {
		t.Fatalf("error = %v, want ErrEvaluationTimeout", err)
	}
	if res.Decision != spi.DecisionDeny {
		t.Fatalf("timeout must deny, got %+v", res)
	}
}

// TestPipelineNow verifies the pipeline clock accessor.
func TestPipelineNow(t *testing.T) {
	clock := ports.NewFakeClock(time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC))
	p := NewPipeline(PipelineOptions{Clock: clock})
	if !p.Now().Equal(clock.Now()) {
		t.Fatalf("Now() = %v, want %v", p.Now(), clock.Now())
	}
}