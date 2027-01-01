package builtin

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"monitoring.platform.io/operator-core/internal/securitypolicy/spi"
)

// WorkloadAdmissionEvaluator evaluates declarative field constraints.
type WorkloadAdmissionEvaluator struct{}

// NewWorkloadAdmissionEvaluator returns the built-in workload-admission evaluator.
func NewWorkloadAdmissionEvaluator() *WorkloadAdmissionEvaluator {
	return &WorkloadAdmissionEvaluator{}
}

// Name returns the evaluator name.
func (*WorkloadAdmissionEvaluator) Name() string { return "workload-admission" }

// Kind returns the PolicyKind handled.
func (*WorkloadAdmissionEvaluator) Kind() string { return "WorkloadAdmission" }

// ValidateConfig accepts no configuration keys.
func (*WorkloadAdmissionEvaluator) ValidateConfig(map[string]string) error { return nil }

// HealthCheck always reports healthy.
func (*WorkloadAdmissionEvaluator) HealthCheck(context.Context) error { return nil }

// Evaluate checks every AdmissionRule against the workload object.
func (e *WorkloadAdmissionEvaluator) Evaluate(_ context.Context, req spi.EvalRequest) (spi.EvalResult, error) {
	if req.Policy == nil || req.Policy.Spec.Spec.WorkloadAdmission == nil {
		return spi.EvalResult{Decision: spi.DecisionDeny, Reason: "workload-admission policy spec missing"}, nil
	}
	rules := req.Policy.Spec.Spec.WorkloadAdmission.Rules
	for _, rule := range rules {
		values, err := extractFieldPath(req.Workload, rule.FieldPath)
		if err != nil {
			return spi.EvalResult{Decision: spi.DecisionDeny, Reason: fmt.Sprintf("rule fieldPath %q: %v", rule.FieldPath, err)}, nil
		}
		ok, err := evalOperator(rule.Operator, values, rule.Values)
		if err != nil {
			return spi.EvalResult{Decision: spi.DecisionDeny, Reason: fmt.Sprintf("rule %q: %v", rule.FieldPath, err)}, nil
		}
		if !ok {
			msg := rule.Message
			if msg == "" {
				msg = fmt.Sprintf("field %s violates %s", rule.FieldPath, rule.Operator)
			}
			return spi.EvalResult{Decision: spi.DecisionDeny, Reason: msg, Metadata: map[string]string{"fieldPath": rule.FieldPath, "operator": rule.Operator}}, nil
		}
	}
	return spi.EvalResult{Decision: spi.DecisionAllow, Reason: "all workload admission rules satisfied"}, nil
}

func evalOperator(op string, values []interface{}, expected []string) (bool, error) {
	switch op {
	case "Exists":
		return len(values) > 0, nil
	case "NotExists":
		return len(values) == 0, nil
	}
	if len(expected) == 0 {
		return false, fmt.Errorf("operator %s requires values", op)
	}
	switch op {
	case "Equals":
		for _, v := range values {
			if fmt.Sprint(v) == expected[0] {
				return true, nil
			}
		}
		return false, nil
	case "NotEquals":
		for _, v := range values {
			if fmt.Sprint(v) == expected[0] {
				return false, nil
			}
		}
		return true, nil
	case "In":
		if len(values) == 0 {
			return false, nil
		}
		for _, v := range values {
			s := fmt.Sprint(v)
			found := false
			for _, ev := range expected {
				if s == ev {
					found = true
					break
				}
			}
			if !found {
				return false, nil
			}
		}
		return true, nil
	case "NotIn":
		if len(values) == 0 {
			return true, nil
		}
		for _, v := range values {
			s := fmt.Sprint(v)
			for _, ev := range expected {
				if s == ev {
					return false, nil
				}
			}
		}
		return true, nil
	case "Regex":
		re, err := regexp.Compile(expected[0])
		if err != nil {
			return false, fmt.Errorf("invalid regex %q: %w", expected[0], err)
		}
		for _, v := range values {
			if re.MatchString(fmt.Sprint(v)) {
				return true, nil
			}
		}
		return false, nil
	default:
		return false, fmt.Errorf("unknown operator %q", op)
	}
}

// extractFieldPath resolves a dotted path with optional [*] fan-out and [n]
// indexing. A leading dot is permitted.
func extractFieldPath(obj interface{}, path string) ([]interface{}, error) {
	p := strings.TrimPrefix(strings.TrimSpace(path), ".")
	if p == "" {
		return nil, fmt.Errorf("empty fieldPath")
	}
	segments := strings.Split(p, ".")
	current := []interface{}{obj}
	for _, seg := range segments {
		if seg == "" {
			return nil, fmt.Errorf("malformed fieldPath %q", path)
		}
		name := seg
		var indices []string
		if idx := strings.Index(seg, "["); idx >= 0 {
			if !strings.HasSuffix(seg, "]") {
				return nil, fmt.Errorf("malformed segment %q", seg)
			}
			name = seg[:idx]
			rest := seg[idx:]
			for strings.HasPrefix(rest, "[") {
				end := strings.Index(rest, "]")
				if end < 0 {
					return nil, fmt.Errorf("malformed segment %q", seg)
				}
				indices = append(indices, rest[1:end])
				rest = rest[end+1:]
			}
		}
		next := make([]interface{}, 0, len(current))
		for _, c := range current {
			m, ok := asMap(c)
			if !ok {
				continue
			}
			v, ok := m[name]
			if !ok {
				continue
			}
			if len(indices) == 0 {
				next = append(next, v)
				continue
			}
			vals := []interface{}{v}
			for _, idx := range indices {
				var expanded []interface{}
				for _, item := range vals {
					if idx == "*" {
						s, ok := asSlice(item)
						if !ok {
							continue
						}
						expanded = append(expanded, s...)
						continue
					}
					n, err := strconv.Atoi(idx)
					if err != nil {
						return nil, fmt.Errorf("invalid index %q", idx)
					}
					s, ok := asSlice(item)
					if !ok || n < 0 || n >= len(s) {
						continue
					}
					expanded = append(expanded, s[n])
				}
				vals = expanded
			}
			next = append(next, vals...)
		}
		current = next
	}
	return current, nil
}
