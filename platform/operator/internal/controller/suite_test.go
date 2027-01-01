//go:build integration

package controller_test

import (
	"context"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/types"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

// TestIntegrationSuiteCRDsInstalled verifies the envtest API server loaded every
// generated CRD from config/crd/bases and that U1 types are usable.
func TestIntegrationSuiteCRDsInstalled(t *testing.T) {
	ie := startEnv(t)
	ctx := context.Background()
	crds := &apiextensionsv1.CustomResourceDefinitionList{}
	if err := ie.client.List(ctx, crds); err != nil {
		t.Fatalf("list CRDs: %v", err)
	}
	want := map[string]bool{
		"operatorconfigs.monitoring.platform.io":               false,
		"managedclusters.monitoring.platform.io":               false,
		"crdversions.monitoring.platform.io":                   false,
		"discoverysnapshots.monitoring.platform.io":            false,
		"admissionwebhookregistrations.monitoring.platform.io": false,
		"auditdecisionrecords.monitoring.platform.io":          false,
		"auditanchors.monitoring.platform.io":                  false,
		"upgraderecords.monitoring.platform.io":                false,
		"tenants.monitoring.platform.io":                       false,
		"monitoringstacks.monitoring.platform.io":              false,
		"otelcollectors.monitoring.platform.io":                false,
		"vulnerabilitygatepolicies.monitoring.platform.io":     false,
	}
	for i := range crds.Items {
		name := crds.Items[i].Name
		if _, ok := want[name]; ok {
			want[name] = true
		}
	}
	for name, found := range want {
		if !found {
			t.Errorf("CRD %s not established in envtest API server", name)
		}
	}
	// Scheme round-trip: create and fetch a ManagedCluster.
	mc := &v1alpha1.ManagedCluster{}
	mc.Name = "roundtrip"
	mc.Spec.ClusterId = "cluster-rt"
	mc.Spec.KubernetesVersion = "1.30.0"
	mc.Spec.OperatorVersion = "0.1.0-alpha.1"
	mc.Spec.AggregationApiVersion = v1alpha1.AggregationAPIVersion
	if err := ie.client.Create(ctx, mc); err != nil {
		t.Fatalf("create ManagedCluster: %v", err)
	}
	if err := ie.client.Get(ctx, types.NamespacedName{Name: "roundtrip"}, &v1alpha1.ManagedCluster{}); err != nil {
		t.Fatalf("get ManagedCluster: %v", err)
	}
}
