package spi

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

var (
	// ErrDuplicateEvaluator indicates a name is already registered.
	ErrDuplicateEvaluator = errors.New("evaluator already registered")
	// ErrBuiltinOverride indicates an external evaluator tried to override a
	// compiled-in evaluator name (override protection).
	ErrBuiltinOverride = errors.New("cannot override built-in evaluator")
	// ErrUnknownEvaluator indicates no evaluator is registered for a name.
	ErrUnknownEvaluator = errors.New("unknown evaluator")
)

// Registry holds the built-in evaluators and CRD-registered external ones.
// Override protection: external registration may never replace a built-in
// name (plan Task 6.1).
type Registry struct {
	mu       sync.RWMutex
	builtin  map[string]Evaluator
	external map[string]Evaluator
	health   map[string]error
}

// NewRegistry creates an empty evaluator registry.
func NewRegistry() *Registry {
	return &Registry{
		builtin:  map[string]Evaluator{},
		external: map[string]Evaluator{},
		health:   map[string]error{},
	}
}

// RegisterBuiltin registers a compiled-in evaluator. Built-in names are
// protected from external override.
func (r *Registry) RegisterBuiltin(e Evaluator) error {
	if e == nil {
		return fmt.Errorf("builtin evaluator is nil")
	}
	name := e.Name()
	if name == "" {
		return fmt.Errorf("builtin evaluator name is empty")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.builtin[name]; ok {
		return fmt.Errorf("%w: %s", ErrDuplicateEvaluator, name)
	}
	if _, ok := r.external[name]; ok {
		return fmt.Errorf("%w: %s", ErrDuplicateEvaluator, name)
	}
	r.builtin[name] = e
	return nil
}

// RegisterExternal registers an external evaluator under name. It rejects any
// name that collides with a built-in evaluator or an existing registration.
func (r *Registry) RegisterExternal(name string, e Evaluator) error {
	if name == "" || e == nil {
		return fmt.Errorf("external evaluator name and implementation are required")
	}
	if v1alpha1.IsBuiltinEvaluatorName(name) {
		return fmt.Errorf("%w: %s", ErrBuiltinOverride, name)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.builtin[name]; ok {
		return fmt.Errorf("%w: %s", ErrBuiltinOverride, name)
	}
	if _, ok := r.external[name]; ok {
		return fmt.Errorf("%w: %s", ErrDuplicateEvaluator, name)
	}
	r.external[name] = e
	return nil
}

// ReplaceExternal updates an already-registered external evaluator (CRD
// update path). Built-in names are never replaced.
func (r *Registry) ReplaceExternal(name string, e Evaluator) error {
	if name == "" || e == nil {
		return fmt.Errorf("external evaluator name and implementation are required")
	}
	if v1alpha1.IsBuiltinEvaluatorName(name) {
		return fmt.Errorf("%w: %s", ErrBuiltinOverride, name)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.builtin[name]; ok {
		return fmt.Errorf("%w: %s", ErrBuiltinOverride, name)
	}
	if _, ok := r.external[name]; !ok {
		return fmt.Errorf("%w: %s", ErrUnknownEvaluator, name)
	}
	r.external[name] = e
	return nil
}

// UnregisterExternal removes an external evaluator (CRD delete path).
func (r *Registry) UnregisterExternal(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.external, name)
	delete(r.health, name)
}

// Get resolves an evaluator preferring built-ins.
func (r *Registry) Get(name string) (Evaluator, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if e, ok := r.builtin[name]; ok {
		return e, true
	}
	e, ok := r.external[name]
	return e, ok
}

// Names returns sorted registered evaluator names.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.builtin)+len(r.external))
	for n := range r.builtin {
		out = append(out, n)
	}
	for n := range r.external {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// BuiltinNames returns sorted compiled-in evaluator names.
func (r *Registry) BuiltinNames() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.builtin))
	for n := range r.builtin {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// IsBuiltin reports whether name is a registered built-in evaluator.
func (r *Registry) IsBuiltin(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.builtin[name]
	return ok
}

// SetHealth records the latest health-check outcome for an evaluator.
func (r *Registry) SetHealth(name string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.health[name] = err
}

// Health returns the last recorded health-check error for name.
func (r *Registry) Health(name string) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.health[name]
}

// CheckHealth runs the evaluator's HealthCheck and records the result.
func (r *Registry) CheckHealth(ctx context.Context, name string) error {
	e, ok := r.Get(name)
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknownEvaluator, name)
	}
	err := e.HealthCheck(ctx)
	r.SetHealth(name, err)
	return err
}

// CheckAllHealth runs HealthCheck for every registered evaluator.
func (r *Registry) CheckAllHealth(ctx context.Context) map[string]error {
	out := map[string]error{}
	for _, name := range r.Names() {
		out[name] = r.CheckHealth(ctx, name)
	}
	return out
}
