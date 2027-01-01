package spi

import (
	"context"
	"errors"
	"reflect"
	"testing"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

// testEvaluator is a minimal spi.Evaluator for registry tests.
type testEvaluator struct {
	name      string
	kind      string
	healthErr error
	evaluated bool
}

func (e *testEvaluator) Name() string { return e.name }
func (e *testEvaluator) Kind() string { return e.kind }
func (e *testEvaluator) Evaluate(context.Context, EvalRequest) (EvalResult, error) {
	e.evaluated = true
	return EvalResult{Decision: DecisionAllow, Reason: "ok", EvaluatorName: e.name}, nil
}
func (e *testEvaluator) ValidateConfig(map[string]string) error { return nil }
func (e *testEvaluator) HealthCheck(context.Context) error      { return e.healthErr }

// TestRegistryRegisterBuiltin covers built-in registration (BR4.1).
func TestRegistryRegisterBuiltin(t *testing.T) {
	reg := NewRegistry()
	if err := reg.RegisterBuiltin(&testEvaluator{name: "pod-security", kind: "PodSecurity"}); err != nil {
		t.Fatalf("RegisterBuiltin: %v", err)
	}
	if err := reg.RegisterBuiltin(&testEvaluator{name: "pod-security", kind: "PodSecurity"}); !errors.Is(err, ErrDuplicateEvaluator) {
		t.Fatalf("duplicate builtin = %v, want ErrDuplicateEvaluator", err)
	}
	if err := reg.RegisterBuiltin(nil); err == nil {
		t.Fatal("nil evaluator must be rejected")
	}
	if err := reg.RegisterBuiltin(&testEvaluator{name: "", kind: "X"}); err == nil {
		t.Fatal("empty-name evaluator must be rejected")
	}
	if !reg.IsBuiltin("pod-security") {
		t.Fatal("IsBuiltin(pod-security) = false")
	}
	if reg.IsBuiltin("other") {
		t.Fatal("IsBuiltin(other) = true")
	}
}

// TestRegistryRegisterExternal covers external registration and duplicate
// rejection.
func TestRegistryRegisterExternal(t *testing.T) {
	reg := NewRegistry()
	ext := &testEvaluator{name: "custom-check", kind: "Custom"}
	if err := reg.RegisterExternal("custom-check", ext); err != nil {
		t.Fatalf("RegisterExternal: %v", err)
	}
	if err := reg.RegisterExternal("custom-check", ext); !errors.Is(err, ErrDuplicateEvaluator) {
		t.Fatalf("duplicate external = %v, want ErrDuplicateEvaluator", err)
	}
	if err := reg.RegisterExternal("", ext); err == nil {
		t.Fatal("empty name must be rejected")
	}
	if err := reg.RegisterExternal("x", nil); err == nil {
		t.Fatal("nil evaluator must be rejected")
	}
	got, ok := reg.Get("custom-check")
	if !ok || got.Name() != "custom-check" {
		t.Fatalf("Get(custom-check) = %v, %v", got, ok)
	}
}

// TestRegistryOverrideProtection verifies external evaluators can never
// override built-in names (plan Task 6.1, Task 11.2).
func TestRegistryOverrideProtection(t *testing.T) {
	reg := NewRegistry()
	builtin := &testEvaluator{name: "pod-security", kind: "PodSecurity"}
	if err := reg.RegisterBuiltin(builtin); err != nil {
		t.Fatalf("RegisterBuiltin: %v", err)
	}
	for _, name := range v1alpha1.BuiltinEvaluatorNames {
		err := reg.RegisterExternal(name, &testEvaluator{name: name, kind: "Custom"})
		if !errors.Is(err, ErrBuiltinOverride) {
			t.Fatalf("RegisterExternal(%q) = %v, want ErrBuiltinOverride", name, err)
		}
	}
	// Even a non-built-in registered name in the builtin map is protected.
	err := reg.ReplaceExternal("pod-security", &testEvaluator{name: "pod-security"})
	if !errors.Is(err, ErrBuiltinOverride) {
		t.Fatalf("ReplaceExternal(builtin) = %v, want ErrBuiltinOverride", err)
	}
	// The built-in remains resolvable and unchanged.
	got, ok := reg.Get("pod-security")
	if !ok {
		t.Fatal("built-in must remain registered")
	}
	if got != Evaluator(builtin) {
		t.Fatal("built-in evaluator was replaced")
	}
}

// TestRegistryReplaceExternal covers the CRD update path.
func TestRegistryReplaceExternal(t *testing.T) {
	reg := NewRegistry()
	if err := reg.RegisterExternal("custom-check", &testEvaluator{name: "custom-check"}); err != nil {
		t.Fatalf("RegisterExternal: %v", err)
	}
	replacement := &testEvaluator{name: "custom-check", kind: "Custom"}
	if err := reg.ReplaceExternal("custom-check", replacement); err != nil {
		t.Fatalf("ReplaceExternal: %v", err)
	}
	got, _ := reg.Get("custom-check")
	if got != Evaluator(replacement) {
		t.Fatal("replacement not installed")
	}
	// Replacing an unregistered evaluator fails.
	if err := reg.ReplaceExternal("never-registered", replacement); !errors.Is(err, ErrUnknownEvaluator) {
		t.Fatalf("ReplaceExternal(unknown) = %v, want ErrUnknownEvaluator", err)
	}
}

// TestRegistryUnregisterExternal covers the CRD delete path: external
// evaluators are removed, built-ins are never unregistered.
func TestRegistryUnregisterExternal(t *testing.T) {
	reg := NewRegistry()
	_ = reg.RegisterBuiltin(&testEvaluator{name: "pod-security"})
	_ = reg.RegisterExternal("custom-check", &testEvaluator{name: "custom-check"})
	reg.SetHealth("custom-check", errors.New("down"))

	reg.UnregisterExternal("custom-check")
	if _, ok := reg.Get("custom-check"); ok {
		t.Fatal("external evaluator must be unregistered")
	}
	if reg.Health("custom-check") != nil {
		t.Fatal("health record must be cleared on unregister")
	}
	reg.UnregisterExternal("pod-security")
	if _, ok := reg.Get("pod-security"); !ok {
		t.Fatal("UnregisterExternal must not remove built-ins")
	}
}

// TestRegistryGetPrefersBuiltin verifies built-ins win name collisions.
func TestRegistryGetPrefersBuiltin(t *testing.T) {
	reg := NewRegistry()
	builtin := &testEvaluator{name: "pod-security", kind: "PodSecurity"}
	_ = reg.RegisterBuiltin(builtin)
	got, ok := reg.Get("pod-security")
	if !ok || got != Evaluator(builtin) {
		t.Fatal("Get must return the built-in evaluator")
	}
}

// TestRegistryNames covers sorted name listing.
func TestRegistryNames(t *testing.T) {
	reg := NewRegistry()
	_ = reg.RegisterBuiltin(&testEvaluator{name: "zeus"})
	_ = reg.RegisterBuiltin(&testEvaluator{name: "apollo"})
	_ = reg.RegisterExternal("hermes", &testEvaluator{name: "hermes"})
	want := []string{"apollo", "hermes", "zeus"}
	if got := reg.Names(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Names() = %v, want %v", got, want)
	}
	if got := reg.BuiltinNames(); !reflect.DeepEqual(got, []string{"apollo", "zeus"}) {
		t.Fatalf("BuiltinNames() = %v", got)
	}
}

// TestRegistryHealthRecording covers health set/get/check.
func TestRegistryHealthRecording(t *testing.T) {
	reg := NewRegistry()
	healthy := &testEvaluator{name: "healthy"}
	unhealthy := &testEvaluator{name: "unhealthy", healthErr: errors.New("503")}
	_ = reg.RegisterExternal("healthy", healthy)
	_ = reg.RegisterExternal("unhealthy", unhealthy)

	if err := reg.CheckHealth(context.Background(), "healthy"); err != nil {
		t.Fatalf("CheckHealth(healthy): %v", err)
	}
	if err := reg.CheckHealth(context.Background(), "unhealthy"); err == nil {
		t.Fatal("CheckHealth(unhealthy) must report the failure")
	}
	if reg.Health("healthy") != nil {
		t.Fatal("healthy health record must be nil")
	}
	if reg.Health("unhealthy") == nil {
		t.Fatal("unhealthy health record must be set")
	}
	if err := reg.CheckHealth(context.Background(), "missing"); !errors.Is(err, ErrUnknownEvaluator) {
		t.Fatalf("CheckHealth(missing) = %v, want ErrUnknownEvaluator", err)
	}
	all := reg.CheckAllHealth(context.Background())
	if len(all) != 2 {
		t.Fatalf("CheckAllHealth = %d entries, want 2", len(all))
	}
	if all["unhealthy"] == nil {
		t.Fatal("CheckAllHealth must surface the unhealthy evaluator")
	}
}

// TestIsBuiltinEvaluatorName covers the reserved-name list.
func TestIsBuiltinEvaluatorName(t *testing.T) {
	for _, name := range []string{"pod-security", "workload-admission", "registry-allowlist", "image-provenance"} {
		if !v1alpha1.IsBuiltinEvaluatorName(name) {
			t.Fatalf("IsBuiltinEvaluatorName(%q) = false", name)
		}
	}
	for _, name := range []string{"", "custom", "opa-gatekeeper", "PodSecurity"} {
		if v1alpha1.IsBuiltinEvaluatorName(name) {
			t.Fatalf("IsBuiltinEvaluatorName(%q) = true", name)
		}
	}
}

