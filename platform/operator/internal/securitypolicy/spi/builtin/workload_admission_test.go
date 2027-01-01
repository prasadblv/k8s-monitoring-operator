package builtin

import (
	"context"
	"strings"
	"testing"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/securitypolicy/spi"
)

// sampleWorkload is a Deployment-shaped workload used by the rule tests.
func sampleWorkload() map[string]interface{} {
	return map[string]interface{}{
		"apiVersion": "apps/v1",
		"kind":       "Deployment",
		"metadata":   map[string]interface{}{"name": "web", "namespace": "prod"},
		"spec": map[string]interface{}{
			"template": map[string]interface{}{
				"spec": map[string]interface{}{
					"containers": []interface{}{
						map[string]interface{}{
							"name":  "app",
							"image": "ghcr.io/org/app:1.2.3",
							"securityContext": map[string]interface{}{
								"privileged":   false,
								"runAsNonRoot": true,
							},
						},
						map[string]interface{}{
							"name":  "sidecar",
							"image": "docker.io/library/envoy:1",
						},
					},
				},
			},
		},
	}
}

func evalRules(t *testing.T, rules ...v1alpha1.AdmissionRule) spi.EvalResult {
	t.Helper()
	policy := workloadAdmissionPolicy(rules...)
	res, err := NewWorkloadAdmissionEvaluator().Evaluate(context.Background(), spi.EvalRequest{
		Policy:   policy,
		Workload: sampleWorkload(),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	return res
}

// TestWorkloadAdmissionOperators covers the seven rule operators (plan
// Task 5.2).
func TestWorkloadAdmissionOperators(t *testing.T) {
	t.Run("Equals matches", func(t *testing.T) {
		res := evalRules(t, v1alpha1.AdmissionRule{
			FieldPath: "spec.template.spec.containers[*].securityContext.privileged",
			Operator:  "Equals",
			Values:    []string{"false"},
			Message:   "privileged containers not allowed",
		})
		if res.Decision != spi.DecisionAllow {
			t.Fatalf("Equals false should match, got %+v", res)
		}
	})

	t.Run("Equals mismatch denies with rule message", func(t *testing.T) {
		res := evalRules(t, v1alpha1.AdmissionRule{
			FieldPath: "spec.template.spec.containers[*].securityContext.privileged",
			Operator:  "Equals",
			Values:    []string{"true"},
			Message:   "privileged containers not allowed",
		})
		if res.Decision != spi.DecisionDeny {
			t.Fatalf("Equals true must not match, got %+v", res)
		}
		if res.Reason != "privileged containers not allowed" {
			t.Fatalf("deny must carry the rule message, got %q", res.Reason)
		}
	})

	t.Run("NotEquals", func(t *testing.T) {
		res := evalRules(t, v1alpha1.AdmissionRule{
			FieldPath: "spec.template.spec.containers[0].name",
			Operator:  "NotEquals",
			Values:    []string{"root"},
			Message:   "no root containers",
		})
		if res.Decision != spi.DecisionAllow {
			t.Fatalf("NotEquals should match, got %+v", res)
		}
	})

	t.Run("In", func(t *testing.T) {
		res := evalRules(t, v1alpha1.AdmissionRule{
			FieldPath: "spec.template.spec.containers[*].image",
			Operator:  "In",
			Values:    []string{"ghcr.io/org/app:1.2.3", "docker.io/library/envoy:1"},
			Message:   "images must be from allowed repos",
		})
		if res.Decision != spi.DecisionAllow {
			t.Fatalf("In should match all images, got %+v", res)
		}
	})

	t.Run("In mismatch", func(t *testing.T) {
		res := evalRules(t, v1alpha1.AdmissionRule{
			FieldPath: "spec.template.spec.containers[*].image",
			Operator:  "In",
			Values:    []string{"ghcr.io/org/app:1.2.3"},
			Message:   "images must be from allowed repos",
		})
		if res.Decision != spi.DecisionDeny {
			t.Fatalf("In with one allowed image must deny the other, got %+v", res)
		}
	})

	t.Run("NotIn", func(t *testing.T) {
		res := evalRules(t, v1alpha1.AdmissionRule{
			FieldPath: "spec.template.spec.containers[*].image",
			Operator:  "NotIn",
			Values:    []string{"evil.io/bad:1"},
			Message:   "no evil images",
		})
		if res.Decision != spi.DecisionAllow {
			t.Fatalf("NotIn should match, got %+v", res)
		}
	})

	t.Run("Exists", func(t *testing.T) {
		res := evalRules(t, v1alpha1.AdmissionRule{
			FieldPath: "spec.template.spec.containers[*].securityContext.runAsNonRoot",
			Operator:  "Exists",
			Message:   "runAsNonRoot must be set",
		})
		if res.Decision != spi.DecisionAllow {
			t.Fatalf("Exists should match, got %+v", res)
		}
	})

	t.Run("NotExists", func(t *testing.T) {
		res := evalRules(t, v1alpha1.AdmissionRule{
			FieldPath: "spec.template.spec.containers[*].securityContext.unsafeField",
			Operator:  "NotExists",
			Message:   "unsafe fields forbidden",
		})
		if res.Decision != spi.DecisionAllow {
			t.Fatalf("NotExists should match missing field, got %+v", res)
		}
	})

	t.Run("Regex", func(t *testing.T) {
		res := evalRules(t, v1alpha1.AdmissionRule{
			FieldPath: "spec.template.spec.containers[*].image",
			Operator:  "Regex",
			Values:    []string{"^ghcr\\.io/.*"},
			Message:   "ghcr images only",
		})
		if res.Decision != spi.DecisionAllow {
			t.Fatalf("Regex should match at least one image, got %+v", res)
		}
	})

	t.Run("unknown operator denies", func(t *testing.T) {
		res := evalRules(t, v1alpha1.AdmissionRule{
			FieldPath: "metadata.name",
			Operator:  "Smells",
			Values:    []string{"x"},
			Message:   "m",
		})
		if res.Decision != spi.DecisionDeny {
			t.Fatalf("unknown operator must deny, got %+v", res)
		}
	})
}

// TestWorkloadAdmissionFieldPaths covers path extraction: dotted paths,
// [*] fan-out, [n] indexing and malformed paths.
func TestWorkloadAdmissionFieldPaths(t *testing.T) {
	cases := []struct {
		name      string
		fieldPath string
		wantAllow bool
	}{
		{"dotted path", "metadata.name", true},
		{"array index", "spec.template.spec.containers[0].name", true},
		{"array fan-out", "spec.template.spec.containers[*].name", true},
		{"leading dot", ".metadata.name", true},
		{"missing field", "metadata.labels.team", false},
		{"empty path", "", false},
		{"malformed segment", "metadata[name", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := evalRules(t, v1alpha1.AdmissionRule{
				FieldPath: tc.fieldPath,
				Operator:  "Exists",
				Message:   "must exist",
			})
			allowed := res.Decision == spi.DecisionAllow
			if allowed != tc.wantAllow {
				t.Fatalf("fieldPath %q: allowed=%v, want %v (%+v)", tc.fieldPath, allowed, tc.wantAllow, res)
			}
		})
	}
}

// TestWorkloadAdmissionEdgeCases covers missing spec, empty message fallback
// and value-requiring operators without values.
func TestWorkloadAdmissionEdgeCases(t *testing.T) {
	evaluator := NewWorkloadAdmissionEvaluator()

	t.Run("missing policy spec denies", func(t *testing.T) {
		res, err := evaluator.Evaluate(context.Background(), spi.EvalRequest{Workload: sampleWorkload()})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Decision != spi.DecisionDeny {
			t.Fatalf("missing spec must deny, got %+v", res)
		}
	})

	t.Run("operator without values denies", func(t *testing.T) {
		res := evalRules(t, v1alpha1.AdmissionRule{
			FieldPath: "metadata.name",
			Operator:  "Equals",
			Message:   "m",
		})
		if res.Decision != spi.DecisionDeny {
			t.Fatalf("Equals without values must deny, got %+v", res)
		}
	})

	t.Run("invalid regex denies", func(t *testing.T) {
		res := evalRules(t, v1alpha1.AdmissionRule{
			FieldPath: "metadata.name",
			Operator:  "Regex",
			Values:    []string{"([unclosed"},
			Message:   "m",
		})
		if res.Decision != spi.DecisionDeny {
			t.Fatalf("invalid regex must deny, got %+v", res)
		}
	})

	t.Run("deny metadata carries fieldPath and operator", func(t *testing.T) {
		res := evalRules(t, v1alpha1.AdmissionRule{
			FieldPath: "spec.template.spec.containers[*].securityContext.privileged",
			Operator:  "Equals",
			Values:    []string{"true"},
			Message:   "privileged containers not allowed",
		})
		if res.Metadata["fieldPath"] == "" || res.Metadata["operator"] != "Equals" {
			t.Fatalf("deny metadata wrong: %+v", res.Metadata)
		}
	})

	t.Run("reason fallback when message empty", func(t *testing.T) {
		policy := workloadAdmissionPolicy(v1alpha1.AdmissionRule{
			FieldPath: "metadata.labels.team", Operator: "Exists", Message: "",
		})
		res, err := evaluator.Evaluate(context.Background(), spi.EvalRequest{Policy: policy, Workload: sampleWorkload()})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Decision != spi.DecisionDeny || !strings.Contains(res.Reason, "violates") {
			t.Fatalf("fallback reason wrong: %+v", res)
		}
	})
}