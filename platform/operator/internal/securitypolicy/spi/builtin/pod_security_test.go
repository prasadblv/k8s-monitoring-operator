package builtin

import (
	"context"
	"strings"
	"testing"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
	"monitoring.platform.io/operator-core/internal/securitypolicy/spi"
)

// restrictedContainer returns a container spec satisfying the restricted PSS.
func restrictedContainer(name, image string) map[string]interface{} {
	return container(name, image, map[string]interface{}{
		"privileged":             boolInterface(false),
		"allowPrivilegeEscalation": boolInterface(false),
		"runAsNonRoot":           boolInterface(true),
		"capabilities": map[string]interface{}{
			"drop": stringSliceInterface("ALL"),
		},
		"seccompProfile": map[string]interface{}{"type": "RuntimeDefault"},
	})
}

// TestPodSecurityEvaluatorRestricted covers the restricted-level checks
// (unit-test instructions §3.3, plan Task 5.1).
func TestPodSecurityEvaluatorRestricted(t *testing.T) {
	evaluator := NewPodSecurityEvaluator()
	if evaluator.Name() != "pod-security" || evaluator.Kind() != "PodSecurity" {
		t.Fatalf("evaluator identity wrong: %s/%s", evaluator.Name(), evaluator.Kind())
	}

	t.Run("restricted denies privileged", func(t *testing.T) {
		pod := podWorkload("priv", container("app", "ghcr.io/org/app:1", map[string]interface{}{"privileged": boolInterface(true)}))
		res, err := evaluator.Evaluate(context.Background(), spi.EvalRequest{
			Policy:   podSecurityPolicy("restricted"),
			Workload: pod,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Decision != spi.DecisionDeny {
			t.Fatalf("privileged container must be denied, got %+v", res)
		}
		if !strings.Contains(res.Reason, "privileged") {
			t.Fatalf("reason must mention privileged: %q", res.Reason)
		}
	})

	t.Run("restricted denies missing runAsNonRoot", func(t *testing.T) {
		pod := podWorkload("noroot", restrictedContainer("app", "ghcr.io/org/app:1"))
		// Remove runAsNonRoot from the container and pod level.
		sc := pod["spec"].(map[string]interface{})["containers"].([]interface{})[0].(map[string]interface{})["securityContext"].(map[string]interface{})
		delete(sc, "runAsNonRoot")
		res, err := evaluator.Evaluate(context.Background(), spi.EvalRequest{Policy: podSecurityPolicy("restricted"), Workload: pod})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Decision != spi.DecisionDeny || !strings.Contains(res.Reason, "runAsNonRoot") {
			t.Fatalf("missing runAsNonRoot must be denied, got %+v", res)
		}
	})

	t.Run("restricted allows compliant pod", func(t *testing.T) {
		pod := podWorkload("good", restrictedContainer("app", "ghcr.io/org/app:1"))
		res, err := evaluator.Evaluate(context.Background(), spi.EvalRequest{Policy: podSecurityPolicy("restricted"), Workload: pod})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Decision != spi.DecisionAllow {
			t.Fatalf("compliant restricted pod must be allowed, got %+v", res)
		}
	})

	t.Run("restricted denies privilege escalation", func(t *testing.T) {
		c := restrictedContainer("app", "ghcr.io/org/app:1")
		c["securityContext"].(map[string]interface{})["allowPrivilegeEscalation"] = boolInterface(true)
		res, err := evaluator.Evaluate(context.Background(), spi.EvalRequest{
			Policy:   podSecurityPolicy("restricted"),
			Workload: podWorkload("escalate", c),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Decision != spi.DecisionDeny || !strings.Contains(res.Reason, "allowPrivilegeEscalation") {
			t.Fatalf("allowPrivilegeEscalation=true must be denied, got %+v", res)
		}
	})

	t.Run("restricted denies added capabilities", func(t *testing.T) {
		c := restrictedContainer("app", "ghcr.io/org/app:1")
		c["securityContext"].(map[string]interface{})["capabilities"].(map[string]interface{})["add"] = stringSliceInterface("NET_ADMIN")
		res, err := evaluator.Evaluate(context.Background(), spi.EvalRequest{
			Policy:   podSecurityPolicy("restricted"),
			Workload: podWorkload("caps", c),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Decision != spi.DecisionDeny || !strings.Contains(res.Reason, "NET_ADMIN") {
			t.Fatalf("added capability must be denied, got %+v", res)
		}
	})

	t.Run("restricted denies missing seccomp", func(t *testing.T) {
		c := restrictedContainer("app", "ghcr.io/org/app:1")
		delete(c["securityContext"].(map[string]interface{}), "seccompProfile")
		res, err := evaluator.Evaluate(context.Background(), spi.EvalRequest{
			Policy:   podSecurityPolicy("restricted"),
			Workload: podWorkload("noseccomp", c),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Decision != spi.DecisionDeny || !strings.Contains(res.Reason, "seccompProfile") {
			t.Fatalf("missing seccompProfile must be denied, got %+v", res)
		}
	})

	t.Run("restricted honors pod-level seccomp and runAsNonRoot", func(t *testing.T) {
		c := container("app", "ghcr.io/org/app:1", map[string]interface{}{
			"privileged":             boolInterface(false),
			"allowPrivilegeEscalation": boolInterface(false),
			"capabilities": map[string]interface{}{
				"drop": stringSliceInterface("ALL"),
			},
		})
		pod := podWorkload("podlevel", c)
		pod["spec"].(map[string]interface{})["securityContext"] = map[string]interface{}{
			"runAsNonRoot": boolInterface(true),
			"seccompProfile": map[string]interface{}{"type": "RuntimeDefault"},
		}
		res, err := evaluator.Evaluate(context.Background(), spi.EvalRequest{Policy: podSecurityPolicy("restricted"), Workload: pod})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Decision != spi.DecisionAllow {
			t.Fatalf("pod-level seccomp/runAsNonRoot must satisfy restricted, got %+v", res)
		}
	})
}

// TestPodSecurityEvaluatorBaseline covers baseline-level host namespace and
// capability checks (unit-test instructions §3.3).
func TestPodSecurityEvaluatorBaseline(t *testing.T) {
	evaluator := NewPodSecurityEvaluator()

	t.Run("baseline allows privileged=false", func(t *testing.T) {
		pod := podWorkload("base", container("app", "nginx", map[string]interface{}{"privileged": boolInterface(false)}))
		res, err := evaluator.Evaluate(context.Background(), spi.EvalRequest{Policy: podSecurityPolicy("baseline"), Workload: pod})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Decision != spi.DecisionAllow {
			t.Fatalf("baseline pod without host namespaces must be allowed, got %+v", res)
		}
	})

	t.Run("baseline denies hostNetwork", func(t *testing.T) {
		pod := podWorkload("hostnet", container("app", "nginx", nil))
		pod["spec"].(map[string]interface{})["hostNetwork"] = boolInterface(true)
		res, err := evaluator.Evaluate(context.Background(), spi.EvalRequest{Policy: podSecurityPolicy("baseline"), Workload: pod})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Decision != spi.DecisionDeny || !strings.Contains(res.Reason, "hostNetwork") {
			t.Fatalf("hostNetwork must be denied at baseline, got %+v", res)
		}
	})

	t.Run("baseline denies privileged", func(t *testing.T) {
		pod := podWorkload("priv", container("app", "nginx", map[string]interface{}{"privileged": boolInterface(true)}))
		res, err := evaluator.Evaluate(context.Background(), spi.EvalRequest{Policy: podSecurityPolicy("baseline"), Workload: pod})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Decision != spi.DecisionDeny {
			t.Fatalf("privileged container must be denied at baseline, got %+v", res)
		}
	})

	t.Run("baseline allows baseline capabilities", func(t *testing.T) {
		c := container("app", "nginx", map[string]interface{}{
			"capabilities": map[string]interface{}{"add": stringSliceInterface("NET_BIND_SERVICE")},
		})
		res, err := evaluator.Evaluate(context.Background(), spi.EvalRequest{Policy: podSecurityPolicy("baseline"), Workload: podWorkload("caps", c)})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Decision != spi.DecisionAllow {
			t.Fatalf("baseline capability must be allowed, got %+v", res)
		}
	})

	t.Run("baseline denies non-baseline capabilities", func(t *testing.T) {
		c := container("app", "nginx", map[string]interface{}{
			"capabilities": map[string]interface{}{"add": stringSliceInterface("SYS_ADMIN")},
		})
		res, err := evaluator.Evaluate(context.Background(), spi.EvalRequest{Policy: podSecurityPolicy("baseline"), Workload: podWorkload("caps", c)})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Decision != spi.DecisionDeny {
			t.Fatalf("SYS_ADMIN must be denied at baseline, got %+v", res)
		}
	})
}

// TestPodSecurityEvaluatorPrivilegedLevel verifies the privileged level
// permits everything.
func TestPodSecurityEvaluatorPrivilegedLevel(t *testing.T) {
	evaluator := NewPodSecurityEvaluator()
	pod := podWorkload("priv", container("app", "nginx", map[string]interface{}{"privileged": boolInterface(true)}))
	res, err := evaluator.Evaluate(context.Background(), spi.EvalRequest{Policy: podSecurityPolicy("privileged"), Workload: pod})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Decision != spi.DecisionAllow {
		t.Fatalf("privileged level must allow all, got %+v", res)
	}
}

// TestPodSecurityEvaluatorEdgeCases covers missing spec, unknown level,
// exemptions and empty workloads.
func TestPodSecurityEvaluatorEdgeCases(t *testing.T) {
	evaluator := NewPodSecurityEvaluator()

	t.Run("missing policy spec denies", func(t *testing.T) {
		res, err := evaluator.Evaluate(context.Background(), spi.EvalRequest{
			Policy:   policyWith(v1alpha1.PolicyKindPodSecurity, v1alpha1.PolicySpec{}),
			Workload: podWorkload("x"),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Decision != spi.DecisionDeny {
			t.Fatalf("missing podSecurity spec must deny, got %+v", res)
		}
	})

	t.Run("nil policy denies", func(t *testing.T) {
		res, err := evaluator.Evaluate(context.Background(), spi.EvalRequest{Workload: podWorkload("x")})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Decision != spi.DecisionDeny {
			t.Fatalf("nil policy must deny, got %+v", res)
		}
	})

	t.Run("unknown level denies", func(t *testing.T) {
		res, err := evaluator.Evaluate(context.Background(), spi.EvalRequest{
			Policy:   podSecurityPolicy("mystery"),
			Workload: podWorkload("x"),
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Decision != spi.DecisionDeny {
			t.Fatalf("unknown level must deny, got %+v", res)
		}
	})

	t.Run("namespace exemption allows", func(t *testing.T) {
		pod := podWorkload("priv", container("app", "nginx", map[string]interface{}{"privileged": boolInterface(true)}))
		res, err := evaluator.Evaluate(context.Background(), spi.EvalRequest{
			Policy:    podSecurityPolicy("restricted", "kube-system", "namespace:monitoring"),
			Namespace: "kube-system",
			Workload:  pod,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Decision != spi.DecisionAllow {
			t.Fatalf("exempt namespace must be allowed, got %+v", res)
		}
	})

	t.Run("namespace prefixed exemption allows", func(t *testing.T) {
		pod := podWorkload("priv", container("app", "nginx", map[string]interface{}{"privileged": boolInterface(true)}))
		res, err := evaluator.Evaluate(context.Background(), spi.EvalRequest{
			Policy:    podSecurityPolicy("restricted", "namespace:monitoring"),
			Namespace: "monitoring",
			Workload:  pod,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Decision != spi.DecisionAllow {
			t.Fatalf("namespace:-prefixed exemption must be allowed, got %+v", res)
		}
	})

	t.Run("workload without containers allows", func(t *testing.T) {
		pod := map[string]interface{}{
			"kind": "Pod",
			"spec": map[string]interface{}{},
		}
		res, err := evaluator.Evaluate(context.Background(), spi.EvalRequest{Policy: podSecurityPolicy("restricted"), Workload: pod})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Decision != spi.DecisionAllow {
			t.Fatalf("workload without containers must allow, got %+v", res)
		}
	})
}

// TestPodSecurityEvaluatorDeployment verifies the evaluator finds the pod
// spec inside Deployment and CronJob workloads (plan Task 5.1).
func TestPodSecurityEvaluatorDeployment(t *testing.T) {
	evaluator := NewPodSecurityEvaluator()
	deployment := map[string]interface{}{
		"apiVersion": "apps/v1",
		"kind":       "Deployment",
		"metadata":   map[string]interface{}{"name": "web", "namespace": "default"},
		"spec": map[string]interface{}{
			"template": map[string]interface{}{
				"metadata": map[string]interface{}{"name": "web-pod"},
				"spec": map[string]interface{}{
					"containers": []interface{}{
						container("app", "nginx", map[string]interface{}{"privileged": boolInterface(true)}),
					},
				},
			},
		},
	}
	res, err := evaluator.Evaluate(context.Background(), spi.EvalRequest{Policy: podSecurityPolicy("baseline"), Workload: deployment})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Decision != spi.DecisionDeny {
		t.Fatalf("privileged container in Deployment must be denied, got %+v", res)
	}

	cronJob := map[string]interface{}{
		"apiVersion": "batch/v1",
		"kind":       "CronJob",
		"metadata":   map[string]interface{}{"name": "job", "namespace": "default"},
		"spec": map[string]interface{}{
			"jobTemplate": map[string]interface{}{
				"spec": map[string]interface{}{
					"template": map[string]interface{}{
						"spec": map[string]interface{}{
							"containers": []interface{}{
								container("app", "nginx", map[string]interface{}{"privileged": boolInterface(true)}),
							},
						},
					},
				},
			},
		},
	}
	res, err = evaluator.Evaluate(context.Background(), spi.EvalRequest{Policy: podSecurityPolicy("baseline"), Workload: cronJob})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Decision != spi.DecisionDeny {
		t.Fatalf("privileged container in CronJob must be denied, got %+v", res)
	}
}

// TestPodSecurityEvaluatorHealthAndConfig covers the trivial SPI surface.
func TestPodSecurityEvaluatorHealthAndConfig(t *testing.T) {
	evaluator := NewPodSecurityEvaluator()
	if err := evaluator.HealthCheck(context.Background()); err != nil {
		t.Fatalf("HealthCheck: %v", err)
	}
	if err := evaluator.ValidateConfig(nil); err != nil {
		t.Fatalf("ValidateConfig: %v", err)
	}
}