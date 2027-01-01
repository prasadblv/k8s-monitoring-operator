package external

import (
	"fmt"
	"sort"
	"sync"

	"monitoring.platform.io/operator-core/internal/securitypolicy/spi"
)

// AdapterFactory builds an adapter instance from options.
type AdapterFactory func(opts AdapterOptions) (spi.Evaluator, error)

var (
	adapterMu        sync.RWMutex
	adapterFactories = map[string]AdapterFactory{}
)

// RegisterAdapter registers an adapter factory under name. The OPA
// Gatekeeper and Kyverno factories register themselves from build-tag-gated
// files; the default build registers failing stubs so a CRD referencing an
// uncompiled adapter fails closed with a clear reason (plan Task 6.5).
func RegisterAdapter(name string, f AdapterFactory) {
	adapterMu.Lock()
	defer adapterMu.Unlock()
	adapterFactories[name] = f
}

// AdapterNames returns the sorted registered adapter names.
func AdapterNames() []string {
	adapterMu.RLock()
	defer adapterMu.RUnlock()
	out := make([]string, 0, len(adapterFactories))
	for n := range adapterFactories {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// NewAdapter builds the named adapter. It returns ErrAdapterNotCompiled-wrapped
// errors for adapters whose build tag is absent (stub factory).
func NewAdapter(name string, opts AdapterOptions) (spi.Evaluator, error) {
	adapterMu.RLock()
	f, ok := adapterFactories[name]
	adapterMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: no adapter factory for %q", spi.ErrUnknownEvaluator, name)
	}
	ev, err := f(opts)
	if err != nil {
		return nil, err
	}
	if ev.Name() == "" {
		return nil, fmt.Errorf("adapter %q returned an evaluator with an empty name", name)
	}
	return ev, nil
}
