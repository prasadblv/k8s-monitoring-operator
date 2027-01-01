// Package controller implements the U5 SecurityPolicyEngine reconcilers: the
// SecurityPolicy controller (plan Task 2.1), the SecurityPolicyEvaluator
// controller (Task 2.2) and the webhook registration controller (Task 2.3),
// plus the secure-by-default policy bootstrap and the policy cache source.
package controller

import (
	"context"
	"errors"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

// DefaultOperatorConfigName is the recommended singleton OperatorConfig name.
const DefaultOperatorConfigName = "operator-config"

// ConfigProvider resolves the OperatorConfig securityPolicyEngine section. A
// nil result with a nil error means "no OperatorConfig present; use compiled
// defaults".
type ConfigProvider interface {
	SecurityPolicyEngineConfig(ctx context.Context) (*v1alpha1.SecurityPolicyEngineConfig, error)
}

// ConfigProviderFunc adapts a function to ConfigProvider.
type ConfigProviderFunc func(ctx context.Context) (*v1alpha1.SecurityPolicyEngineConfig, error)

// SecurityPolicyEngineConfig calls f.
func (f ConfigProviderFunc) SecurityPolicyEngineConfig(ctx context.Context) (*v1alpha1.SecurityPolicyEngineConfig, error) {
	return f(ctx)
}

// KubeConfigProvider reads the OperatorConfig singleton through a Kubernetes
// client. When multiple OperatorConfigs exist the first listed one wins (the
// CRD is a singleton per cluster).
type KubeConfigProvider struct {
	Client client.Client
	// Name optionally pins the OperatorConfig name; empty lists all.
	Name string
}

// SecurityPolicyEngineConfig reads spec.securityPolicyEngine. A missing
// OperatorConfig yields (nil, nil): the caller falls back to defaults.
func (p KubeConfigProvider) SecurityPolicyEngineConfig(ctx context.Context) (*v1alpha1.SecurityPolicyEngineConfig, error) {
	if p.Client == nil {
		return nil, errors.New("config provider has no Kubernetes client")
	}
	if p.Name != "" {
		cfg := &v1alpha1.OperatorConfig{}
		err := p.Client.Get(ctx, types.NamespacedName{Name: p.Name}, cfg)
		if err != nil {
			if apierrors.IsNotFound(err) {
				return nil, nil
			}
			return nil, err
		}
		return cfg.Spec.SecurityPolicyEngine, nil
	}
	list := &v1alpha1.OperatorConfigList{}
	if err := p.Client.List(ctx, list); err != nil {
		return nil, err
	}
	for i := range list.Items {
		if list.Items[i].Spec.SecurityPolicyEngine != nil {
			return list.Items[i].Spec.SecurityPolicyEngine, nil
		}
	}
	if len(list.Items) > 0 {
		return list.Items[0].Spec.SecurityPolicyEngine, nil
	}
	return nil, nil
}

// ResolvedSecurityPolicyEngineConfig returns the effective configuration:
// the OperatorConfig section when present, otherwise the BR10.1 defaults with
// defaults applied.
func ResolvedSecurityPolicyEngineConfig(ctx context.Context, provider ConfigProvider) (*v1alpha1.SecurityPolicyEngineConfig, error) {
	var cfg *v1alpha1.SecurityPolicyEngineConfig
	if provider != nil {
		var err error
		cfg, err = provider.SecurityPolicyEngineConfig(ctx)
		if err != nil {
			return nil, err
		}
	}
	if cfg == nil {
		cfg = v1alpha1.DefaultSecurityPolicyEngineConfig()
	} else {
		cfg = cfg.DeepCopy()
		cfg.ApplyDefaults()
	}
	return cfg, nil
}
