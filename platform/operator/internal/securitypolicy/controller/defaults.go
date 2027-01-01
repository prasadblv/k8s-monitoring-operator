package controller

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

// Secure-by-default policy names (BR3.1; functional spec §3.3). These
// system-owned policies are created at install time from the OperatorConfig
// securityPolicyEngine.defaultPolicies section.
const (
	DefaultPodSecurityPolicyName       = "default-pod-security"
	DefaultImageProvenancePolicyName   = "default-image-provenance"
	DefaultRegistryAllowlistPolicyName = "default-registry-allowlist"
)

// Default policy priorities: the pod-security baseline policy evaluates
// first, provenance and registry checks follow.
const (
	DefaultPodSecurityPriority       int32 = 100
	DefaultImageProvenancePriority   int32 = 110
	DefaultRegistryAllowlistPriority int32 = 120
)

// DefaultPolicyObjects renders the secure-by-default SecurityPolicies from
// the resolved configuration. Only enabled defaults are rendered; a disabled
// default yields no object.
func DefaultPolicyObjects(cfg *v1alpha1.SecurityPolicyEngineConfig) []v1alpha1.SecurityPolicy {
	var out []v1alpha1.SecurityPolicy
	if cfg == nil || cfg.DefaultPolicies == nil {
		return out
	}
	d := cfg.DefaultPolicies
	if d.PodSecurity != nil && d.PodSecurity.Enabled {
		level := d.PodSecurity.Level
		if level == "" {
			level = "restricted"
		}
		out = append(out, newDefaultPolicy(DefaultPodSecurityPolicyName, v1alpha1.PolicyKindPodSecurity,
			DefaultPodSecurityPriority, v1alpha1.PolicySpec{
				PodSecurity: &v1alpha1.PodSecuritySpec{Level: level},
			}))
	}
	if d.ImageProvenance != nil && d.ImageProvenance.Enabled {
		out = append(out, newDefaultPolicy(DefaultImageProvenancePolicyName, v1alpha1.PolicyKindImageProvenance,
			DefaultImageProvenancePriority, v1alpha1.PolicySpec{
				ImageProvenance: &v1alpha1.ImageProvenanceSpec{
					RequireSignatures: d.ImageProvenance.RequireSignatures,
					AllowUnsigned:     d.ImageProvenance.AllowUnsigned,
				},
			}))
	}
	if d.RegistryAllowlist != nil && d.RegistryAllowlist.Enabled {
		out = append(out, newDefaultPolicy(DefaultRegistryAllowlistPolicyName, v1alpha1.PolicyKindRegistryAllowlist,
			DefaultRegistryAllowlistPriority, v1alpha1.PolicySpec{
				RegistryAllowlist: &v1alpha1.RegistryAllowlistSpec{
					Allowlist: append([]string(nil), d.RegistryAllowlist.Allowlist...),
				},
			}))
	}
	return out
}

func newDefaultPolicy(name string, kind v1alpha1.PolicyKind, priority int32, spec v1alpha1.PolicySpec) v1alpha1.SecurityPolicy {
	return v1alpha1.SecurityPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name: name,
			Labels: map[string]string{
				SystemPolicyLabel: "true",
				ComponentLabel:    SecurityPolicyEngineComponent,
			},
		},
		Spec: v1alpha1.SecurityPolicySpec{
			Kind:         kind,
			Scope:        v1alpha1.PolicyScopeCluster,
			DecisionMode: v1alpha1.DecisionModeEnforce,
			Priority:     priority,
			Spec:         spec,
			Version:      "1",
		},
	}
}

// EnsureDefaultPolicies creates the secure-by-default SecurityPolicies when
// they do not exist (install/upgrade path, BR3.1). It is idempotent: existing
// policies are never overwritten, so tenant/cluster overrides win. It returns
// the names of the policies it created.
func EnsureDefaultPolicies(ctx context.Context, cl client.Client, cfg *v1alpha1.SecurityPolicyEngineConfig) ([]string, error) {
	if cl == nil {
		return nil, fmt.Errorf("default policy bootstrap requires a Kubernetes client")
	}
	var created []string
	for _, policy := range DefaultPolicyObjects(cfg) {
		existing := &v1alpha1.SecurityPolicy{}
		err := cl.Get(ctx, client.ObjectKey{Name: policy.Name}, existing)
		if err == nil {
			continue
		}
		if !apierrors.IsNotFound(err) {
			return created, err
		}
		obj := policy.DeepCopy()
		if err := cl.Create(ctx, obj); err != nil {
			if apierrors.IsAlreadyExists(err) {
				continue
			}
			return created, fmt.Errorf("create default security policy %s: %w", policy.Name, err)
		}
		created = append(created, policy.Name)
	}
	return created, nil
}
