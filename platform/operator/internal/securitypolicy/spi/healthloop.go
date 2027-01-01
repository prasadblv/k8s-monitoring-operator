package spi

import (
	"context"
	"errors"
	"sync"
	"time"
)

var (
	// ErrHealthCheckTimeout indicates an evaluator health check exceeded
	// HealthCheckTimeout; the evaluator is treated as unhealthy.
	ErrHealthCheckTimeout = errors.New("evaluator health check timed out")
	// ErrHealthLoopNoRegistry indicates the loop was built without a registry.
	ErrHealthLoopNoRegistry = errors.New("spi health loop has no registry")
	// ErrHealthCheckPanicked indicates an evaluator panicked during HealthCheck.
	ErrHealthCheckPanicked = errors.New("evaluator health check panicked")
)

// SPI health-check bounds (functional spec §8.4, BR4.4).
const (
	// HealthCheckTimeout bounds a single evaluator HealthCheck call; a call
	// that exceeds it is recorded unhealthy (fail closed).
	HealthCheckTimeout = 5 * time.Second
	// DefaultHealthCheckInterval is the background loop period when the
	// OperatorConfig spi.healthCheckIntervalSeconds knob is unset.
	DefaultHealthCheckInterval = 30 * time.Second
)

// HealthObserver observes health-check outcomes (metrics, tests). It is
// called once per evaluator per loop tick with the latest outcome.
type HealthObserver interface {
	ObserveEvaluatorHealth(name string, healthy bool)
}

// ObserverFunc adapts a function to HealthObserver.
type ObserverFunc func(name string, healthy bool)

// ObserveEvaluatorHealth calls f.
func (f ObserverFunc) ObserveEvaluatorHealth(name string, healthy bool) { f(name, healthy) }

// HealthLoop runs the SPI background health check: every Interval it calls
// HealthCheck on every registered evaluator with a HealthCheckTimeout budget
// and records the outcome in the registry (unhealthy evaluators are excluded
// from routing by the fail-closed wrapper).
type HealthLoop struct {
	registry   *Registry
	interval   time.Duration
	observer   HealthObserver
	callBudget time.Duration

	mu      sync.Mutex
	stopped chan struct{}
}

// NewHealthLoop creates a health loop. interval <= 0 falls back to
// DefaultHealthCheckInterval; a nil registry is rejected.
func NewHealthLoop(registry *Registry, interval time.Duration) *HealthLoop {
	if interval <= 0 {
		interval = DefaultHealthCheckInterval
	}
	return &HealthLoop{registry: registry, interval: interval, callBudget: HealthCheckTimeout, stopped: make(chan struct{})}
}

// SetCallBudget overrides the per-evaluator HealthCheck budget (tests only;
// production uses HealthCheckTimeout).
func (h *HealthLoop) SetCallBudget(d time.Duration) {
	if d > 0 {
		h.callBudget = d
	}
}

// SetObserver attaches the health observer (metrics/tests).
func (h *HealthLoop) SetObserver(o HealthObserver) { h.observer = o }

// Interval returns the configured loop interval.
func (h *HealthLoop) Interval() time.Duration { return h.interval }

// Run ticks until ctx is done or Stop is called. It is safe to run in a
// goroutine; CheckOnce performs a single full sweep.
func (h *HealthLoop) Run(ctx context.Context) error {
	if h.registry == nil {
		return ErrHealthLoopNoRegistry
	}
	ticker := time.NewTicker(h.interval)
	defer ticker.Stop()
	for {
		h.CheckOnce(ctx)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-h.stopped:
			return nil
		case <-ticker.C:
		}
	}
}

// Stop ends a running loop.
func (h *HealthLoop) Stop() {
	h.mu.Lock()
	defer h.mu.Unlock()
	select {
	case <-h.stopped:
	default:
		close(h.stopped)
	}
}

// CheckOnce runs one full sweep over every registered evaluator. Each
// HealthCheck gets its own HealthCheckTimeout budget; timeouts and errors are
// recorded unhealthy and reported to the observer.
func (h *HealthLoop) CheckOnce(ctx context.Context) map[string]error {
	out := map[string]error{}
	if h.registry == nil {
		return out
	}
	for _, name := range h.registry.Names() {
		ev, ok := h.registry.Get(name)
		if !ok {
			continue
		}
		err := h.checkOne(ctx, ev)
		h.registry.SetHealth(name, err)
		out[name] = err
		if h.observer != nil {
			h.observer.ObserveEvaluatorHealth(name, err == nil)
		}
	}
	return out
}

func (h *HealthLoop) checkOne(ctx context.Context, ev Evaluator) error {
	budget := h.callBudget
	if budget <= 0 {
		budget = HealthCheckTimeout
	}
	checkCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	type outcome struct{ err error }
	ch := make(chan outcome, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				ch <- outcome{err: ErrHealthCheckPanicked}
			}
		}()
		ch <- outcome{err: ev.HealthCheck(checkCtx)}
	}()
	select {
	case o := <-ch:
		return o.err
	case <-checkCtx.Done():
		return ErrHealthCheckTimeout
	}
}
