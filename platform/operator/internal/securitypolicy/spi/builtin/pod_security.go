package builtin

import (
	"context"
	"fmt"
	"strings"

	"monitoring.platform.io/operator-core/internal/securitypolicy/spi"
)

// PodSecurityEvaluator enforces Kubernetes Pod Security Standards levels.
type PodSecurityEvaluator struct{}

// NewPodSecurityEvaluator returns the built-in pod-security evaluator.
func NewPodSecurityEvaluator() *PodSecurityEvaluator { return &PodSecurityEvaluator{} }

// Name returns the compiled-in evaluator name.
func (*PodSecurityEvaluator) Name() string { return "pod-security" }

// Kind returns the PolicyKind handled.
func (*PodSecurityEvaluator) Kind() string { return "PodSecurity" }

// ValidateConfig accepts no configuration keys.
func (*PodSecurityEvaluator) ValidateConfig(cfg map[string]string) error { return nil }

// HealthCheck always reports healthy.
func (*PodSecurityEvaluator) HealthCheck(context.Context) error { return nil }

var baselineCapabilities = map[string]bool{
	"AUDIT_WRITE": true, "CHOWN": true, "DAC_OVERRIDE": true, "FOWNER": true,
	"FSETID": true, "KILL": true, "MKNOD": true, "NET_BIND_SERVICE": true,
	"SETFCAP": true, "SETGID": true, "SETPCAP": true, "SETUID": true, "SYS_CHROOT": true,
}

// Evaluate checks the workload against the configured PSS level.
func (e *PodSecurityEvaluator) Evaluate(_ context.Context, req spi.EvalRequest) (spi.EvalResult, error) {
	if req.Policy == nil || req.Policy.Spec.Spec.PodSecurity == nil {
		return spi.EvalResult{Decision: spi.DecisionDeny, Reason: "pod-security policy spec missing"}, nil
	}
	spec := req.Policy.Spec.Spec.PodSecurity
	level := strings.ToLower(spec.Level)
	if level == "privileged" {
		return spi.EvalResult{Decision: spi.DecisionAllow, Reason: "privileged level permits all pods"}, nil
	}
	if level != "restricted" && level != "baseline" {
		return spi.EvalResult{Decision: spi.DecisionDeny, Reason: fmt.Sprintf("unknown pod security level %q", spec.Level)}, nil
	}
	if namespaceExempt(req.Namespace, spec.Exemptions) {
		return spi.EvalResult{Decision: spi.DecisionAllow, Reason: "namespace exempt from pod security evaluation"}, nil
	}
	ps, ok := podSpec(req.Workload)
	if !ok {
		return spi.EvalResult{Decision: spi.DecisionAllow, Reason: "workload has no pod spec to evaluate"}, nil
	}
	podSC, _ := asMap(ps["securityContext"])
	violations := make([]string, 0, 4)

	if level == "baseline" {
		if b, ok := asBool(ps["hostNetwork"]); ok && b {
			violations = append(violations, "hostNetwork is not allowed")
		}
		if b, ok := asBool(ps["hostPID"]); ok && b {
			violations = append(violations, "hostPID is not allowed")
		}
		if b, ok := asBool(ps["hostIPC"]); ok && b {
			violations = append(violations, "hostIPC is not allowed")
		}
	}

	containers := workloadContainers(req.Workload)
	if len(containers) == 0 {
		return spi.EvalResult{Decision: spi.DecisionAllow, Reason: "workload has no containers to evaluate"}, nil
	}
	for _, c := range containers {
		sc, _ := asMap(c.Raw["securityContext"])
		prefix := c.Name + ": "
		if b, ok := asBool(sc["privileged"]); ok && b {
			violations = append(violations, prefix+"privileged container is not allowed")
		}
		if capsMap, ok := asMap(sc["capabilities"]); ok {
			if add, ok := asSlice(capsMap["add"]); ok {
				for _, a := range add {
					capName, _ := asString(a)
					if level == "restricted" {
						violations = append(violations, prefix+fmt.Sprintf("capability %s must not be added", capName))
					} else if !baselineCapabilities[capName] {
						violations = append(violations, prefix+fmt.Sprintf("capability %s is not allowed in baseline", capName))
					}
				}
			}
		}
		if level == "restricted" {
			if b, ok := asBool(sc["allowPrivilegeEscalation"]); !ok || b {
				violations = append(violations, prefix+"allowPrivilegeEscalation must be false")
			}
			if !boolEffective(sc, podSC, "runAsNonRoot") {
				violations = append(violations, prefix+"runAsNonRoot must be true")
			}
			if !hasDropAll(sc) {
				violations = append(violations, prefix+"capabilities.drop must include ALL")
			}
			if !hasRestrictedSeccomp(sc, podSC) {
				violations = append(violations, prefix+"seccompProfile must be RuntimeDefault or Localhost")
			}
		}
	}
	if len(violations) > 0 {
		return spi.EvalResult{
			Decision: spi.DecisionDeny,
			Reason:   strings.Join(violations, "; "),
			Metadata: map[string]string{"level": level},
		}, nil
	}
	return spi.EvalResult{Decision: spi.DecisionAllow, Reason: "pod satisfies " + level + " policy", Metadata: map[string]string{"level": level}}, nil
}

func asBool(v interface{}) (bool, bool) {
	b, ok := v.(bool)
	return b, ok
}

func namespaceExempt(ns string, exemptions []string) bool {
	for _, ex := range exemptions {
		ex = strings.TrimSpace(ex)
		if ex == "" {
			continue
		}
		if ex == ns {
			return true
		}
		if strings.HasPrefix(ex, "namespace:") && strings.TrimPrefix(ex, "namespace:") == ns {
			return true
		}
	}
	return false
}

func boolEffective(sc, podSC map[string]interface{}, key string) bool {
	if v, ok := asBool(sc[key]); ok {
		return v
	}
	if v, ok := asBool(podSC[key]); ok {
		return v
	}
	return false
}

func hasDropAll(sc map[string]interface{}) bool {
	capsMap, ok := asMap(sc["capabilities"])
	if !ok {
		return false
	}
	drop, ok := asSlice(capsMap["drop"])
	if !ok {
		return false
	}
	for _, d := range drop {
		if s, ok := asString(d); ok && strings.EqualFold(s, "ALL") {
			return true
		}
	}
	return false
}

func hasRestrictedSeccomp(sc, podSC map[string]interface{}) bool {
	for _, m := range []map[string]interface{}{sc, podSC} {
		prof, ok := asMap(m["seccompProfile"])
		if !ok {
			continue
		}
		if t, ok := asString(prof["type"]); ok && (t == "RuntimeDefault" || t == "Localhost") {
			return true
		}
	}
	return false
}
