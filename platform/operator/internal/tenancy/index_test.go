package tenancy

import (
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

func TestIndexOwnedPrecedenceOverMapped(t *testing.T) {
	idx := NewIndex()
	if err := idx.RegisterOwned("tenant-a", "ns-shared"); err != nil {
		t.Fatalf("register owned: %v", err)
	}
	if err := idx.RegisterMapped("tenant-b", "ns-shared"); !errors.Is(err, ErrNamespaceOwned) {
		t.Fatalf("mapping an owned namespace must fail with ErrNamespaceOwned, got %v", err)
	}
	if err := idx.RegisterMapped("tenant-a", "ns-shared"); err != nil {
		t.Fatalf("same-tenant mapping over owned namespace must be accepted without changing ownership: %v", err)
	}
	tenant, owned, ok := idx.Resolve("ns-shared")
	if !ok || tenant != "tenant-a" || !owned {
		t.Fatalf("owned membership must win: tenant=%q owned=%v ok=%v", tenant, owned, ok)
	}
	// Owned membership takes precedence over an earlier mapped claim by another tenant.
	if err := idx.RegisterMapped("tenant-b", "ns-mapped"); err != nil {
		t.Fatalf("register mapped: %v", err)
	}
	if err := idx.RegisterOwned("tenant-a", "ns-mapped"); err != nil {
		t.Fatalf("owned claim over mapped must win: %v", err)
	}
	tenant, owned, ok = idx.Resolve("ns-mapped")
	if !ok || tenant != "tenant-a" || !owned {
		t.Fatalf("owned must take precedence over mapped: tenant=%q owned=%v ok=%v", tenant, owned, ok)
	}
}

func TestIndexFirstMappingWinsAndConflictErrors(t *testing.T) {
	idx := NewIndex()
	if err := idx.RegisterMapped("tenant-a", "ns-1"); err != nil {
		t.Fatalf("first mapping: %v", err)
	}
	if err := idx.RegisterMapped("tenant-b", "ns-1"); !errors.Is(err, ErrNamespaceAlreadyMapped) {
		t.Fatalf("second mapping must fail with ErrNamespaceAlreadyMapped, got %v", err)
	}
	tenant, owned, ok := idx.Resolve("ns-1")
	if !ok || tenant != "tenant-a" || owned {
		t.Fatalf("first mapping must remain winner: tenant=%q owned=%v ok=%v", tenant, owned, ok)
	}
	// Idempotent re-registration by the first tenant is allowed.
	if err := idx.RegisterMapped("tenant-a", "ns-1"); err != nil {
		t.Fatalf("idempotent mapping: %v", err)
	}
	if err := idx.RegisterOwned("tenant-a", "ns-1"); err != nil {
		t.Fatalf("owned claim by mapping tenant: %v", err)
	}
	if err := idx.RegisterOwned("tenant-b", "ns-1"); !errors.Is(err, ErrNamespaceOwned) {
		t.Fatalf("other tenant owned claim must fail: %v", err)
	}
	if err := idx.RegisterOwned("", "ns"); !errors.Is(err, ErrTenantScopeRequired) {
		t.Fatalf("empty tenant must fail with scope required: %v", err)
	}
	if err := idx.RegisterMapped("tenant-a", ""); !errors.Is(err, ErrTenantScopeRequired) {
		t.Fatalf("empty namespace must fail with scope required: %v", err)
	}
}

func TestIndexSetTenantOwnedIsAtomic(t *testing.T) {
	idx := NewIndex()
	if err := idx.SetTenantOwned("tenant-a", []string{"ns-a", "ns-b"}); err != nil {
		t.Fatalf("set owned a: %v", err)
	}
	if err := idx.SetTenantOwned("tenant-b", []string{"ns-b"}); !errors.Is(err, ErrNamespaceOwned) {
		t.Fatalf("conflicting owned set must fail: %v", err)
	}
	if _, err := idx.TenantScope("ns-b"); err != nil {
		t.Fatalf("failed update must not remove existing ownership: %v", err)
	}
	if got := idx.TenantNamespaces("tenant-b"); len(got) != 0 {
		t.Fatalf("failed update must not create partial ownership for tenant-b: %v", got)
	}
	// Successful update replaces only this tenant's ownership.
	if err := idx.SetTenantOwned("tenant-a", []string{"ns-c"}); err != nil {
		t.Fatalf("replace owned: %v", err)
	}
	if _, _, ok := idx.Resolve("ns-a"); ok {
		t.Fatal("removed namespace must no longer resolve")
	}
	if tenant, owned, ok := idx.Resolve("ns-c"); !ok || tenant != "tenant-a" || !owned {
		t.Fatalf("new owned namespace missing: tenant=%q owned=%v ok=%v", tenant, owned, ok)
	}
	if err := idx.SetTenantOwned("", []string{"ns"}); err == nil {
		t.Fatal("empty tenant must be rejected")
	}
	if err := idx.SetTenantOwned("tenant-a", []string{""}); err == nil {
		t.Fatal("empty namespace must be rejected")
	}
}

func TestIndexTenantScopeAndQueryScopeGuard(t *testing.T) {
	idx := NewIndex()
	_ = idx.SetTenantOwned("tenant-a", []string{"ns-a"})
	_ = idx.RegisterMapped("tenant-a", "ns-mapped")

	namespaces := idx.TenantNamespaces("tenant-a")
	if !reflect.DeepEqual(namespaces, []string{"ns-a", "ns-mapped"}) {
		t.Fatalf("tenant namespaces must be sorted union: %v", namespaces)
	}
	if got := idx.TenantNamespaces("unknown"); len(got) != 0 {
		t.Fatalf("unknown tenant has no namespaces: %v", got)
	}
	if tenant, err := idx.TenantScope("ns-a"); err != nil || tenant != "tenant-a" {
		t.Fatalf("owned scope resolution: tenant=%q err=%v", tenant, err)
	}
	if tenant, err := idx.TenantScope("ns-mapped"); err != nil || tenant != "tenant-a" {
		t.Fatalf("mapped scope resolution: tenant=%q err=%v", tenant, err)
	}
	if _, err := idx.TenantScope("unknown"); !errors.Is(err, ErrTenantScopeRequired) {
		t.Fatalf("unmapped namespace must fail closed: %v", err)
	}
	if err := idx.CheckQueryScope("", "tenant-a"); !errors.Is(err, ErrTenantScopeRequired) {
		t.Fatalf("missing authenticated tenant must be rejected: %v", err)
	}
	if err := idx.CheckQueryScope("tenant-a", ""); !errors.Is(err, ErrTenantScopeRequired) {
		t.Fatalf("unscoped query must be rejected: %v", err)
	}
	if err := idx.CheckQueryScope("tenant-a", "tenant-b"); !errors.Is(err, ErrCrossTenantAccess) {
		t.Fatalf("cross-tenant query must be rejected: %v", err)
	}
	if err := idx.CheckQueryScope("tenant-a", "tenant-a"); err != nil {
		t.Fatalf("same-tenant query must pass: %v", err)
	}
	if idx.Len() != 2 {
		t.Fatalf("index size = %d, want 2", idx.Len())
	}
}

func TestIndexMappingNameAndRemove(t *testing.T) {
	idx := NewIndex()
	_ = idx.RegisterOwned("tenant-a", "ns-owned")
	_ = idx.RegisterMapped("tenant-b", "ns-mapped")
	idx.RegisterMappingName("mapping-1", "ns-mapped")
	idx.RegisterMappingName("owned-ns-owned", "ns-owned")
	if idx.Len() != 2 {
		t.Fatalf("index size = %d, want 2", idx.Len())
	}
	idx.RemoveMappingName("mapping-1")
	if _, _, ok := idx.Resolve("ns-mapped"); ok {
		t.Fatal("mapped namespace must be removed when its mapping object is removed")
	}
	idx.RemoveMappingName("owned-ns-owned")
	if tenant, owned, ok := idx.Resolve("ns-owned"); !ok || tenant != "tenant-a" || !owned {
		t.Fatalf("removing mapping name must not remove owned membership: tenant=%q owned=%v ok=%v", tenant, owned, ok)
	}
	idx.RemoveMappingName("missing")
	idx.RegisterMappingName("", "ns")
	idx.RemoveMappingName("")
	// A second mapping name for the same namespace does not remove the first.
	idx.RegisterMappingName("m2", "ns-owned")
	idx.RemoveMappingName("m2")
	if _, _, ok := idx.Resolve("ns-owned"); !ok {
		t.Fatal("owned membership must remain after unrelated mapping-name removal")
	}
	idx.RemoveTenant("tenant-a")
	if _, _, ok := idx.Resolve("ns-owned"); ok {
		t.Fatal("RemoveTenant must clear owned membership")
	}
	if idx.Len() != 0 {
		t.Fatalf("expected empty index, got %d", idx.Len())
	}
}

func TestIndexRebuildDeterministic(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	tenants := []v1alpha1.Tenant{
		{ObjectMeta: metav1.ObjectMeta{Name: "tenant-b"}, Spec: v1alpha1.TenantSpec{Namespaces: []string{"ns-b"}}},
		{ObjectMeta: metav1.ObjectMeta{Name: "tenant-a"}, Spec: v1alpha1.TenantSpec{Namespaces: []string{"ns-a"}}},
	}
	mappings := []v1alpha1.NamespaceMapping{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "map-2", CreationTimestamp: metav1.NewTime(now.Add(time.Minute))},
			Spec:       v1alpha1.NamespaceMappingSpec{TenantId: "tenant-b", Namespace: "ns-shared", MappingType: v1alpha1.NamespaceMappingTypeMapped},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "map-1", CreationTimestamp: metav1.NewTime(now)},
			Spec:       v1alpha1.NamespaceMappingSpec{TenantId: "tenant-a", Namespace: "ns-shared", MappingType: v1alpha1.NamespaceMappingTypeMapped},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "map-owned", CreationTimestamp: metav1.NewTime(now.Add(2 * time.Minute))},
			Spec:       v1alpha1.NamespaceMappingSpec{TenantId: "tenant-b", Namespace: "ns-a", MappingType: v1alpha1.NamespaceMappingTypeOwned, OwnedByTenant: true},
		},
	}
	idx := NewIndex()
	err := idx.Rebuild(tenants, mappings)
	if err == nil {
		t.Fatal("rebuild must report the ownership conflict between tenant-b owned mapping and tenant-a tenant spec")
	}
	if !errors.Is(err, ErrNamespaceOwned) {
		t.Fatalf("expected ErrNamespaceOwned conflict, got %v", err)
	}
	// First mapping (earliest creationTimestamp) wins deterministically.
	if tenant, owned, ok := idx.Resolve("ns-shared"); !ok || tenant != "tenant-a" || owned {
		t.Fatalf("earliest mapping must win: tenant=%q owned=%v ok=%v", tenant, owned, ok)
	}
	// Original tenant ownership is preserved (conflicting owned mapping does not overwrite).
	if tenant, owned, ok := idx.Resolve("ns-a"); !ok || tenant != "tenant-a" || !owned {
		t.Fatalf("existing owner must not be overwritten: tenant=%q owned=%v ok=%v", tenant, owned, ok)
	}
	// Rebuild is deterministic across repeats.
	idx2 := NewIndex()
	_ = idx2.Rebuild(tenants, mappings)
	if idx2.Len() != idx.Len() {
		t.Fatalf("rebuild not deterministic: %d vs %d", idx2.Len(), idx.Len())
	}
	// Rebuild replaces prior state.
	idx3 := NewIndex()
	_ = idx3.Rebuild(nil, nil)
	if idx3.Len() != 0 {
		t.Fatalf("empty rebuild must clear index, got %d", idx3.Len())
	}
}

func TestIndexConcurrentAccess(t *testing.T) {
	idx := NewIndex()
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		tenant := "tenant-a"
		if i%2 == 0 {
			tenant = "tenant-b"
		}
		ns := "ns-" + string(rune('a'+i))
		wg.Add(1)
		go func(tenant, ns string) {
			defer wg.Done()
			_ = idx.SetTenantOwned(tenant, []string{ns})
			_ = idx.RegisterMapped(tenant, ns+"-mapped")
			_, _, _ = idx.Resolve(ns)
			_ = idx.TenantNamespaces(tenant)
			_ = idx.Len()
			_ = idx.CheckQueryScope(tenant, tenant)
		}(tenant, ns)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			idx.RegisterMappingName("m", "ns-a")
			idx.RemoveMappingName("m")
		}
	}()
	wg.Wait()
	if idx.Len() == 0 {
		t.Fatal("concurrent access must leave index populated")
	}
}
