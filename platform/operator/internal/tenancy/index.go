package tenancy

import (
	"errors"
	"fmt"
	"sort"
	"sync"

	v1alpha1 "monitoring.platform.io/operator-core/api/v1alpha1"
)

// Sentinel errors for namespace ownership and tenant scope (BR2.2, BR5.2).
var (
	// ErrNamespaceOwned is returned when a namespace is already owned by another tenant.
	ErrNamespaceOwned = errors.New("namespace is already owned by another tenant")
	// ErrNamespaceAlreadyMapped is returned when a namespace already has a first mapping.
	ErrNamespaceAlreadyMapped = errors.New("namespace already has a mapping (first mapping wins)")
	// ErrTenantScopeRequired is returned when a query or resolve has no tenant scope.
	ErrTenantScopeRequired = errors.New("tenant scope is required")
	// ErrCrossTenantAccess is returned when a tenant-scoped query targets another tenant.
	ErrCrossTenantAccess = errors.New("cross-tenant access denied")
)

// Index is the concurrency-safe namespace ownership and mapping index.
// Precedence: owned membership authoritatively wins over mapped; between two
// mapped claims the first mapping wins (BR2.2, BR2.3).
type Index struct {
	mu                     sync.RWMutex
	owned                  map[string]string
	mapped                 map[string]string
	ownedByTenant          map[string]map[string]struct{}
	mappingNameToNamespace map[string]string
	namespaceToMappingName map[string]string
}

// NewIndex returns an empty ownership index.
func NewIndex() *Index {
	return &Index{
		owned:                  map[string]string{},
		mapped:                 map[string]string{},
		ownedByTenant:          map[string]map[string]struct{}{},
		mappingNameToNamespace: map[string]string{},
		namespaceToMappingName: map[string]string{},
	}
}

func (i *Index) initLocked() {
	if i.owned == nil {
		i.owned = map[string]string{}
	}
	if i.mapped == nil {
		i.mapped = map[string]string{}
	}
	if i.ownedByTenant == nil {
		i.ownedByTenant = map[string]map[string]struct{}{}
	}
	if i.mappingNameToNamespace == nil {
		i.mappingNameToNamespace = map[string]string{}
	}
	if i.namespaceToMappingName == nil {
		i.namespaceToMappingName = map[string]string{}
	}
}

// RegisterOwned records owned membership of namespace by tenant. A namespace
// owned by a different tenant is rejected with ErrNamespaceOwned. Owned
// membership takes precedence over any existing mapping (BR2.3).
func (i *Index) RegisterOwned(tenant, namespace string) error {
	if tenant == "" || namespace == "" {
		return fmt.Errorf("%w: tenant and namespace are required", ErrTenantScopeRequired)
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	i.initLocked()
	if existing, ok := i.owned[namespace]; ok && existing != tenant {
		return fmt.Errorf("%w: namespace %q is owned by tenant %q; tenant %q claim rejected", ErrNamespaceOwned, namespace, existing, tenant)
	}
	i.owned[namespace] = tenant
	if i.ownedByTenant[tenant] == nil {
		i.ownedByTenant[tenant] = map[string]struct{}{}
	}
	i.ownedByTenant[tenant][namespace] = struct{}{}
	return nil
}

// RegisterMapped records a mapped namespace claim for tenant. A namespace
// owned by a different tenant rejects with ErrNamespaceOwned (owned wins). A
// namespace already mapped by a different tenant rejects with
// ErrNamespaceAlreadyMapped (first mapping wins). A same-tenant mapping for a
// namespace already owned by that tenant is recorded but resolution keeps
// owned precedence.
func (i *Index) RegisterMapped(tenant, namespace string) error {
	if tenant == "" || namespace == "" {
		return fmt.Errorf("%w: tenant and namespace are required", ErrTenantScopeRequired)
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	i.initLocked()
	if owner, ok := i.owned[namespace]; ok && owner != tenant {
		return fmt.Errorf("%w: namespace %q is owned by tenant %q; mapping by tenant %q rejected", ErrNamespaceOwned, namespace, owner, tenant)
	}
	if existing, ok := i.mapped[namespace]; ok && existing != tenant {
		return fmt.Errorf("%w: namespace %q is already mapped to tenant %q; tenant %q conflict rejected", ErrNamespaceAlreadyMapped, namespace, existing, tenant)
	}
	i.mapped[namespace] = tenant
	return nil
}

// RegisterOwnedMappingName associates a NamespaceMapping object name with a
// namespace so deletion of the object can unregister it.
func (i *Index) RegisterMappingName(mappingName, namespace string) {
	if mappingName == "" || namespace == "" {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	i.initLocked()
	i.mappingNameToNamespace[mappingName] = namespace
	i.namespaceToMappingName[namespace] = mappingName
}

// RemoveMappingName unregisters a NamespaceMapping object; mapped resolution
// for its namespace is removed when this object was the recorded mapping.
func (i *Index) RemoveMappingName(mappingName string) {
	if mappingName == "" {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	i.initLocked()
	ns, ok := i.mappingNameToNamespace[mappingName]
	if !ok {
		return
	}
	delete(i.mappingNameToNamespace, mappingName)
	if i.namespaceToMappingName[ns] == mappingName {
		delete(i.namespaceToMappingName, ns)
		delete(i.mapped, ns)
	}
}

// RemoveTenant removes all owned and mapped memberships for a tenant.
func (i *Index) RemoveTenant(tenant string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.initLocked()
	for ns := range i.ownedByTenant[tenant] {
		if i.owned[ns] == tenant {
			delete(i.owned, ns)
		}
	}
	delete(i.ownedByTenant, tenant)
	for ns, t := range i.mapped {
		if t == tenant {
			delete(i.mapped, ns)
		}
	}
}

// SetTenantOwned atomically replaces owned membership for tenant. Conflicts
// with another tenant's ownership return ErrNamespaceOwned without mutating
// the index (no partial state, BR2.2).
func (i *Index) SetTenantOwned(tenant string, namespaces []string) error {
	if tenant == "" {
		return fmt.Errorf("%w: tenant is required", ErrTenantScopeRequired)
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	i.initLocked()
	desired := make(map[string]struct{}, len(namespaces))
	for _, ns := range namespaces {
		if ns == "" {
			return fmt.Errorf("namespace must be non-empty")
		}
		if existing, ok := i.owned[ns]; ok && existing != tenant {
			return fmt.Errorf("%w: namespace %q is owned by tenant %q; tenant %q claim rejected", ErrNamespaceOwned, ns, existing, tenant)
		}
		desired[ns] = struct{}{}
	}
	for ns := range i.ownedByTenant[tenant] {
		if _, keep := desired[ns]; !keep && i.owned[ns] == tenant {
			delete(i.owned, ns)
		}
	}
	if i.ownedByTenant[tenant] == nil {
		i.ownedByTenant[tenant] = map[string]struct{}{}
	}
	for ns := range desired {
		i.owned[ns] = tenant
		i.ownedByTenant[tenant][ns] = struct{}{}
	}
	return nil
}

// Resolve returns the tenant that owns or maps a namespace, whether the
// resolution is owned membership, and whether the namespace is known. Owned
// membership always takes precedence over mapping (BR2.3).
func (i *Index) Resolve(namespace string) (tenant string, owned bool, ok bool) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	if t, found := i.owned[namespace]; found {
		return t, true, true
	}
	if t, found := i.mapped[namespace]; found {
		return t, false, true
	}
	return "", false, false
}

// TenantScope resolves the tenant scope for a namespace and fails closed with
// ErrTenantScopeRequired when the namespace is unmapped (BR5.2).
func (i *Index) TenantScope(namespace string) (string, error) {
	tenant, _, ok := i.Resolve(namespace)
	if !ok || tenant == "" {
		return "", fmt.Errorf("%w: namespace %q is not mapped to a tenant", ErrTenantScopeRequired, namespace)
	}
	return tenant, nil
}

// CheckQueryScope enforces that a query carries a tenant scope and that it
// matches the authenticated tenant; unscoped or cross-tenant queries are
// rejected (BR5.1, BR5.2).
func (i *Index) CheckQueryScope(tenant, requestedTenant string) error {
	if tenant == "" || requestedTenant == "" {
		return fmt.Errorf("%w: queries must carry an explicit tenant scope and never default to all tenants", ErrTenantScopeRequired)
	}
	if tenant != requestedTenant {
		return fmt.Errorf("%w: tenant %q cannot read tenant %q data", ErrCrossTenantAccess, tenant, requestedTenant)
	}
	return nil
}

// TenantNamespaces returns the deterministic sorted union of owned and mapped
// namespaces for a tenant.
func (i *Index) TenantNamespaces(tenant string) []string {
	i.mu.RLock()
	defer i.mu.RUnlock()
	set := map[string]struct{}{}
	for ns := range i.ownedByTenant[tenant] {
		set[ns] = struct{}{}
	}
	for ns, t := range i.mapped {
		if t == tenant {
			set[ns] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for ns := range set {
		out = append(out, ns)
	}
	sort.Strings(out)
	return out
}

// Len returns the number of known namespaces (owned or mapped).
func (i *Index) Len() int {
	i.mu.RLock()
	defer i.mu.RUnlock()
	set := map[string]struct{}{}
	for ns := range i.owned {
		set[ns] = struct{}{}
	}
	for ns := range i.mapped {
		set[ns] = struct{}{}
	}
	return len(set)
}

// Rebuild deterministically rebuilds the index from Tenant and
// NamespaceMapping resources: owned memberships first (Tenant specs, then
// owned mapping records), then mapped records sorted by creation time/name so
// the first mapping wins deterministically. It returns the first conflict
// error encountered while keeping the valid entries.
func (i *Index) Rebuild(tenants []v1alpha1.Tenant, mappings []v1alpha1.NamespaceMapping) error {
	i.mu.Lock()
	i.owned = map[string]string{}
	i.mapped = map[string]string{}
	i.ownedByTenant = map[string]map[string]struct{}{}
	i.mappingNameToNamespace = map[string]string{}
	i.namespaceToMappingName = map[string]string{}
	i.mu.Unlock()

	sortedTenants := append([]v1alpha1.Tenant(nil), tenants...)
	sort.Slice(sortedTenants, func(a, b int) bool { return sortedTenants[a].Name < sortedTenants[b].Name })
	var firstErr error
	for idx := range sortedTenants {
		t := &sortedTenants[idx]
		i.mu.Lock()
		i.initLocked()
		for _, ns := range t.Spec.Namespaces {
			if existing, ok := i.owned[ns]; ok && existing != t.Name {
				if firstErr == nil {
					firstErr = fmt.Errorf("%w: namespace %q is owned by tenant %q; tenant %q claim rejected", ErrNamespaceOwned, ns, existing, t.Name)
				}
				continue
			}
			i.owned[ns] = t.Name
			if i.ownedByTenant[t.Name] == nil {
				i.ownedByTenant[t.Name] = map[string]struct{}{}
			}
			i.ownedByTenant[t.Name][ns] = struct{}{}
		}
		i.mu.Unlock()
	}

	ownedMappings := make([]v1alpha1.NamespaceMapping, 0, len(mappings))
	mappedMappings := make([]v1alpha1.NamespaceMapping, 0, len(mappings))
	for _, m := range mappings {
		if m.Spec.MappingType == v1alpha1.NamespaceMappingTypeOwned || m.Spec.OwnedByTenant {
			ownedMappings = append(ownedMappings, m)
		} else {
			mappedMappings = append(mappedMappings, m)
		}
	}
	sortMappings := func(in []v1alpha1.NamespaceMapping) {
		sort.Slice(in, func(a, b int) bool {
			if !in[a].CreationTimestamp.Equal(&in[b].CreationTimestamp) {
				return in[a].CreationTimestamp.Before(&in[b].CreationTimestamp)
			}
			return in[a].Name < in[b].Name
		})
	}
	sortMappings(ownedMappings)
	sortMappings(mappedMappings)
	for idx := range ownedMappings {
		m := &ownedMappings[idx]
		i.RegisterMappingName(m.Name, m.Spec.Namespace)
		if err := i.RegisterOwned(m.Spec.TenantId, m.Spec.Namespace); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for idx := range mappedMappings {
		m := &mappedMappings[idx]
		i.RegisterMappingName(m.Name, m.Spec.Namespace)
		if err := i.RegisterMapped(m.Spec.TenantId, m.Spec.Namespace); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
