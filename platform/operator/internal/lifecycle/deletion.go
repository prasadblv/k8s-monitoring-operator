// Package lifecycle reconciles OperatorConfig modes (normal/degraded/uninstall
// with audited explicit deletion) and UpgradeRecord state transitions.
package lifecycle

import (
	"context"
	"fmt"
	"strings"

	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

// DeletionRequest is the audited explicit-deletion request passed to the
// deletion executor after the immutable AuditDecisionRecord is persisted.
type DeletionRequest struct {
	DecisionId   string
	ConfigName   string
	Reason       string
	Consequences string
}

// DeletionResult lists the ordered steps that completed.
type DeletionResult struct {
	Steps []string
}

// DeletionExecutor executes explicit deletion in a documented order. The
// immutable AuditDecisionRecord is persisted before Execute is called and is
// never deleted by the executor.
type DeletionExecutor interface {
	Execute(ctx context.Context, req DeletionRequest) (DeletionResult, error)
}

// DeletionStep is one named step in the documented deletion order.
type DeletionStep struct {
	Name string
	Run  func(ctx context.Context, req DeletionRequest) error
}

// StepwiseExecutor runs deletion steps in order and stops at the first
// failure, preserving the audit record.
type StepwiseExecutor struct {
	Steps []DeletionStep
}

// Execute runs each step in order; on failure it returns the completed steps
// and a wrapped error naming the failed step.
func (e *StepwiseExecutor) Execute(ctx context.Context, req DeletionRequest) (DeletionResult, error) {
	res := DeletionResult{}
	for _, step := range e.Steps {
		if step.Run != nil {
			if err := step.Run(ctx, req); err != nil {
				return res, fmt.Errorf("explicit deletion step %q failed: %w", step.Name, err)
			}
		}
		res.Steps = append(res.Steps, step.Name)
	}
	return res, nil
}

// DefaultDeletionSteps is the documented explicit-deletion order. Unit-owned
// data removers are injected as optional steps; the audit record is preserved
// as evidence last.
func DefaultDeletionSteps(removers []DeletionStep) []DeletionStep {
	steps := []DeletionStep{
		{Name: "record-deletion-start", Run: func(context.Context, DeletionRequest) error { return nil }},
	}
	steps = append(steps, removers...)
	steps = append(steps, DeletionStep{
		Name: "preserve-audit-records",
		Run:  func(context.Context, DeletionRequest) error { return nil },
	})
	return steps
}

// PausedChecker returns a function that reads the singleton OperatorConfig and
// reports whether reconciliation is paused (degraded or uninstall mode) and
// the current mode. Absent OperatorConfig means normal (not paused).
func PausedChecker(c client.Client) func(ctx context.Context) (bool, string, error) {
	return func(ctx context.Context) (bool, string, error) {
		list := &v1alpha1.OperatorConfigList{}
		if err := c.List(ctx, list); err != nil {
			return false, "", fmt.Errorf("list OperatorConfig: %w", err)
		}
		if len(list.Items) == 0 {
			return false, string(v1alpha1.OperatorConfigModeNormal), nil
		}
		cfg := selectOperatorConfig(list.Items)
		paused := cfg.Spec.Mode == v1alpha1.OperatorConfigModeDegraded || cfg.Spec.Mode == v1alpha1.OperatorConfigModeUninstall
		return paused, string(cfg.Spec.Mode), nil
	}
}

// selectOperatorConfig picks the singleton: the recommended name if present,
// otherwise the first by name.
func selectOperatorConfig(items []v1alpha1.OperatorConfig) *v1alpha1.OperatorConfig {
	for i := range items {
		if items[i].Name == v1alpha1.OperatorConfigDefaultName {
			return &items[i]
		}
	}
	best := &items[0]
	for i := range items {
		if strings.Compare(items[i].Name, best.Name) < 0 {
			best = &items[i]
		}
	}
	return best
}
