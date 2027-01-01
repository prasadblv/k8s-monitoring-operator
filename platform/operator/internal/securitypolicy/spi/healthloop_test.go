package spi

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// slowHealthEvaluator blocks HealthCheck beyond the loop budget.
type slowHealthEvaluator struct {
	name string
}

func (e *slowHealthEvaluator) Name() string { return e.name }
func (e *slowHealthEvaluator) Kind() string { return "Custom" }
func (e *slowHealthEvaluator) Evaluate(context.Context, EvalRequest) (EvalResult, error) {
	return EvalResult{Decision: DecisionDeny}, nil
}
func (e *slowHealthEvaluator) ValidateConfig(map[string]string) error { return nil }
func (e *slowHealthEvaluator) HealthCheck(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

// panickingHealthEvaluator panics inside HealthCheck.
type panickingHealthEvaluator struct {
	name string
}

func (e *panickingHealthEvaluator) Name() string { return e.name }
func (e *panickingHealthEvaluator) Kind() string { return "Custom" }
func (e *panickingHealthEvaluator) Evaluate(context.Context, EvalRequest) (EvalResult, error) {
	return EvalResult{Decision: DecisionDeny}, nil
}
func (e *panickingHealthEvaluator) ValidateConfig(map[string]string) error { return nil }
func (e *panickingHealthEvaluator) HealthCheck(context.Context) error      { panic("health boom") }

// TestHealthLoopCheckOnceSweep verifies one sweep records every evaluator's
// outcome (BR4.4).
func TestHealthLoopCheckOnceSweep(t *testing.T) {
	reg := NewRegistry()
	_ = reg.RegisterExternal("healthy", &testEvaluator{name: "healthy"})
	_ = reg.RegisterExternal("unhealthy", &testEvaluator{name: "unhealthy", healthErr: errors.New("503")})

	var mu sync.Mutex
	observed := map[string]bool{}
	loop := NewHealthLoop(reg, 10*time.Millisecond)
	loop.SetObserver(ObserverFunc(func(name string, healthy bool) {
		mu.Lock()
		observed[name] = healthy
		mu.Unlock()
	}))

	out := loop.CheckOnce(context.Background())
	if len(out) != 2 {
		t.Fatalf("sweep covered %d evaluators, want 2", len(out))
	}
	if out["healthy"] != nil {
		t.Fatalf("healthy evaluator reported %v", out["healthy"])
	}
	if out["unhealthy"] == nil {
		t.Fatal("unhealthy evaluator must report an error")
	}
	if reg.Health("unhealthy") == nil {
		t.Fatal("registry must record the unhealthy state")
	}
	mu.Lock()
	defer mu.Unlock()
	if !observed["healthy"] || observed["unhealthy"] {
		t.Fatalf("observer outcomes wrong: %+v", observed)
	}
}

// TestHealthLoopTimeoutBudget verifies a HealthCheck exceeding the budget is
// recorded unhealthy (fail closed). The recorded error is either the loop's
// ErrHealthCheckTimeout or the evaluator's own deadline error, depending on
// which fires first — both are non-nil unhealthy outcomes.
func TestHealthLoopTimeoutBudget(t *testing.T) {
	reg := NewRegistry()
	_ = reg.RegisterExternal("slow", &slowHealthEvaluator{name: "slow"})
	loop := NewHealthLoop(reg, time.Minute)
	loop.SetCallBudget(50 * time.Millisecond)
	out := loop.CheckOnce(context.Background())
	err := out["slow"]
	if err == nil {
		t.Fatal("slow evaluator must be recorded unhealthy")
	}
	if !errors.Is(err, ErrHealthCheckTimeout) && !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("slow evaluator = %v, want ErrHealthCheckTimeout or DeadlineExceeded", err)
	}
}

// TestHealthLoopPanicRecovered verifies a panicking HealthCheck fails closed
// with ErrHealthCheckPanicked instead of crashing the loop.
func TestHealthLoopPanicRecovered(t *testing.T) {
	reg := NewRegistry()
	_ = reg.RegisterExternal("panicky", &panickingHealthEvaluator{name: "panicky"})
	loop := NewHealthLoop(reg, time.Minute)
	out := loop.CheckOnce(context.Background())
	if !errors.Is(out["panicky"], ErrHealthCheckPanicked) {
		t.Fatalf("panicking evaluator = %v, want ErrHealthCheckPanicked", out["panicky"])
	}
}

// TestHealthLoopRunAndStop verifies Run sweeps immediately, ticks on the
// interval and ends on Stop.
func TestHealthLoopRunAndStop(t *testing.T) {
	reg := NewRegistry()
	_ = reg.RegisterExternal("healthy", &testEvaluator{name: "healthy"})
	loop := NewHealthLoop(reg, 20*time.Millisecond)

	var calls int
	var mu sync.Mutex
	loop.SetObserver(ObserverFunc(func(string, bool) {
		mu.Lock()
		calls++
		mu.Unlock()
	}))

	done := make(chan error, 1)
	go func() { done <- loop.Run(context.Background()) }()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := calls
		mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	loop.Stop()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop after Stop()")
	}
	mu.Lock()
	defer mu.Unlock()
	if calls < 2 {
		t.Fatalf("loop ticked %d times, want >= 2", calls)
	}
}

// TestHealthLoopRunContextCancel verifies Run returns on context cancellation.
func TestHealthLoopRunContextCancel(t *testing.T) {
	reg := NewRegistry()
	loop := NewHealthLoop(reg, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- loop.Run(ctx) }()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}

// TestHealthLoopNoRegistry verifies the nil-registry guard.
func TestHealthLoopNoRegistry(t *testing.T) {
	loop := NewHealthLoop(nil, time.Second)
	if err := loop.Run(context.Background()); !errors.Is(err, ErrHealthLoopNoRegistry) {
		t.Fatalf("Run with nil registry = %v, want ErrHealthLoopNoRegistry", err)
	}
	if out := loop.CheckOnce(context.Background()); len(out) != 0 {
		t.Fatalf("CheckOnce with nil registry = %v, want empty", out)
	}
}

// TestHealthLoopDefaultInterval verifies the interval fallback and accessor.
func TestHealthLoopDefaultInterval(t *testing.T) {
	loop := NewHealthLoop(NewRegistry(), 0)
	if loop.Interval() != DefaultHealthCheckInterval {
		t.Fatalf("Interval() = %v, want %v", loop.Interval(), DefaultHealthCheckInterval)
	}
}

// TestHealthLoopStopIdempotent verifies Stop can be called repeatedly.
func TestHealthLoopStopIdempotent(t *testing.T) {
	loop := NewHealthLoop(NewRegistry(), time.Hour)
	loop.Stop()
	loop.Stop()
}