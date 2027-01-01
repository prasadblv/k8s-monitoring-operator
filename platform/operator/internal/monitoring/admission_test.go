package monitoring

import (
	"context"
	"strings"
	"testing"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/ports"
)

type fakeNextEvaluator struct {
	called bool
	req    ports.EvaluationRequest
	result ports.EvaluationResult
	err    error
}

func (f *fakeNextEvaluator) Evaluate(_ context.Context, req ports.EvaluationRequest) (ports.EvaluationResult, error) {
	f.called = true
	f.req = req
	return f.result, f.err
}

func TestAdmissionEvaluatorMonitoringStack(t *testing.T) {
	ctx := context.Background()
	eval := NewAdmissionEvaluator(nil)
	validManaged := map[string]interface{}{
		"apiVersion": "monitoring.platform.io/v1alpha1",
		"kind":       "MonitoringStack",
		"metadata":   map[string]interface{}{"name": "stack-a"},
		"spec":       map[string]interface{}{"mode": "managed"},
	}
	res, err := eval.Evaluate(ctx, ports.EvaluationRequest{Operation: "CREATE", Name: "stack-a", Object: validManaged})
	if err != nil || !res.Allowed || res.PolicyId != PolicyMonitoringValidation {
		t.Fatalf("valid managed stack = %+v err=%v", res, err)
	}
	if !eval.BypassDecisionCache(ports.EvaluationRequest{Object: validManaged}) {
		t.Fatal("MonitoringStack decisions must bypass cache")
	}
	if eval.BypassDecisionCache(ports.EvaluationRequest{Object: map[string]interface{}{"apiVersion": "v1", "kind": "Pod"}}) {
		t.Fatal("non-MonitoringStack must not bypass cache")
	}
	// Valid attach with C2-A1 credential ref.
	validAttach := map[string]interface{}{
		"apiVersion": "monitoring.platform.io/v1alpha1",
		"kind":       "MonitoringStack",
		"metadata":   map[string]interface{}{"name": "stack-a"},
		"spec": map[string]interface{}{
			"mode": "attach",
			"grafana": map[string]interface{}{
				"endpoint":            "https://grafana.internal:3000",
				"credentialSecretRef": map[string]interface{}{"name": "monitoring-stack-credentials", "key": "grafana"},
			},
			"prometheus": map[string]interface{}{"endpoint": "https://prom.internal"},
			"loki":       map[string]interface{}{"endpoint": "https://loki.internal"},
			"tempo":      map[string]interface{}{"endpoint": "https://tempo.internal"},
		},
	}
	res, err = eval.Evaluate(ctx, ports.EvaluationRequest{Operation: "UPDATE", Name: "stack-a", Object: validAttach})
	if err != nil || !res.Allowed {
		t.Fatalf("valid attach stack = %+v err=%v", res, err)
	}
	// Invalid cases denied with secret-free reasons.
	invalid := []struct {
		name string
		obj  map[string]interface{}
		op   string
		want string
	}{
		{"invalid mode", map[string]interface{}{"apiVersion": "monitoring.platform.io/v1alpha1", "kind": "MonitoringStack", "metadata": map[string]interface{}{"name": "s"}, "spec": map[string]interface{}{"mode": "purge"}}, "CREATE", "must be managed or attach"},
		{"attach missing endpoint", map[string]interface{}{"apiVersion": "monitoring.platform.io/v1alpha1", "kind": "MonitoringStack", "metadata": map[string]interface{}{"name": "s"}, "spec": map[string]interface{}{"mode": "attach"}}, "CREATE", "endpoint is required in attach mode"},
		{"bad credential secret name", map[string]interface{}{
			"apiVersion": "monitoring.platform.io/v1alpha1", "kind": "MonitoringStack", "metadata": map[string]interface{}{"name": "s"},
			"spec": map[string]interface{}{
				"mode":    "managed",
				"grafana": map[string]interface{}{"credentialSecretRef": map[string]interface{}{"name": "other-secret"}},
			},
		}, "CREATE", "monitoring-stack-credentials"},
		{"bad credential key", map[string]interface{}{
			"apiVersion": "monitoring.platform.io/v1alpha1", "kind": "MonitoringStack", "metadata": map[string]interface{}{"name": "s"},
			"spec": map[string]interface{}{
				"mode": "managed",
				"loki": map[string]interface{}{"credentialSecretRef": map[string]interface{}{"name": "monitoring-stack-credentials", "key": "tempo"}},
			},
		}, "CREATE", "credentialSecretRef.key for loki"},
		{"bad backend", map[string]interface{}{
			"apiVersion": "monitoring.platform.io/v1alpha1", "kind": "MonitoringStack", "metadata": map[string]interface{}{"name": "s"},
			"spec": map[string]interface{}{"mode": "managed", "prometheus": map[string]interface{}{"backend": "thanos"}},
		}, "CREATE", "backend must be prometheus or mimir"},
		{"http endpoint", map[string]interface{}{
			"apiVersion": "monitoring.platform.io/v1alpha1", "kind": "MonitoringStack", "metadata": map[string]interface{}{"name": "s"},
			"spec": map[string]interface{}{"mode": "attach", "grafana": map[string]interface{}{"endpoint": "http://insecure"}},
		}, "CREATE", "must use https"},
		{"nil object", nil, "CREATE", "object is missing"},
		{"missing name", map[string]interface{}{"apiVersion": "monitoring.platform.io/v1alpha1", "kind": "MonitoringStack", "spec": map[string]interface{}{"mode": "managed"}}, "CREATE", "metadata.name is required"},
	}
	for _, tt := range invalid {
		t.Run(tt.name, func(t *testing.T) {
			res, err := eval.Evaluate(ctx, ports.EvaluationRequest{Operation: tt.op, Object: tt.obj})
			if err != nil {
				// A missing/malformed object with no detectable kind fails
				// closed through the DenyAllEvaluator error path.
				if res.Allowed {
					t.Fatalf("error path must not allow: %+v", res)
				}
				return
			}
			if res.Allowed || !strings.Contains(res.Reason, tt.want) {
				t.Fatalf("result = %+v, want deny containing %q", res, tt.want)
			}
		})
	}
	// Delete is admitted when the MonitoringStack kind is present.
	res, err = eval.Evaluate(ctx, ports.EvaluationRequest{Operation: "DELETE", Name: "stack-a", OldObject: validManaged})
	if err != nil || !res.Allowed {
		t.Fatalf("DELETE should be allowed: %+v err=%v", res, err)
	}
	// Malformed object decode path.
	res, _ = eval.Evaluate(ctx, ports.EvaluationRequest{Operation: "CREATE", Name: "x", Object: map[string]interface{}{"apiVersion": "monitoring.platform.io/v1alpha1", "kind": "MonitoringStack", "spec": "not-an-object"}})
	if res.Allowed {
		t.Fatal("malformed spec must be denied")
	}
	// Metadata name falls back to request Name when absent.
	nameOnly := map[string]interface{}{"apiVersion": "monitoring.platform.io/v1alpha1", "kind": "MonitoringStack", "spec": map[string]interface{}{"mode": "managed"}}
	res, err = eval.Evaluate(ctx, ports.EvaluationRequest{Operation: "CREATE", Name: "from-request", Object: nameOnly})
	if err != nil || !res.Allowed {
		t.Fatalf("name fallback failed: %+v err=%v", res, err)
	}
}

func TestAdmissionEvaluatorDelegatesOtherResources(t *testing.T) {
	next := &fakeNextEvaluator{result: ports.EvaluationResult{Allowed: true, Reason: "next", PolicyId: "next-policy"}}
	eval := NewAdmissionEvaluator(next)
	pod := map[string]interface{}{"apiVersion": "v1", "kind": "Pod", "metadata": map[string]interface{}{"name": "p"}}
	res, err := eval.Evaluate(context.Background(), ports.EvaluationRequest{Operation: "CREATE", Object: pod})
	if err != nil || !next.called || res.PolicyId != "next-policy" {
		t.Fatalf("delegation failed: res=%+v called=%v err=%v", res, next.called, err)
	}
	if eval.BypassDecisionCache(ports.EvaluationRequest{Object: pod}) {
		t.Fatal("non-monitoring resource must not bypass cache")
	}
	// Nil next delegates to fail-closed DenyAllEvaluator.
	evalNil := NewAdmissionEvaluator(nil)
	if _, err := evalNil.Evaluate(context.Background(), ports.EvaluationRequest{Operation: "CREATE", Object: pod}); err == nil {
		t.Fatal("nil next must delegate to DenyAllEvaluator error")
	}
	// Old object with MonitoringStack kind is also recognized.
	old := map[string]interface{}{"apiVersion": v1alpha1.GroupVersion.String(), "kind": "MonitoringStack"}
	if !eval.BypassDecisionCache(ports.EvaluationRequest{OldObject: old}) {
		t.Fatal("old MonitoringStack must be recognized")
	}
	if monitoringKindOf(nil, nil) != "" {
		t.Fatal("monitoringKindOf nil must be empty")
	}
	if monitoringKindOf(map[string]interface{}{"apiVersion": "other.io/v1", "kind": "MonitoringStack"}, nil) != "" {
		t.Fatal("foreign apiVersion must not be treated as MonitoringStack")
	}
}
