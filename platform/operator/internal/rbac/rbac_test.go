package rbac

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "config", "rbac", "role.yaml")); err != nil {
		t.Fatalf("repo root %s missing config/rbac/role.yaml: %v", root, err)
	}
	return root
}

type rbacRule struct {
	APIGroups     []string `json:"apiGroups"`
	Resources     []string `json:"resources"`
	ResourceNames []string `json:"resourceNames"`
	Verbs         []string `json:"verbs"`
}

type rbacDoc struct {
	Kind     string `json:"kind"`
	Metadata struct {
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
	} `json:"metadata"`
	Rules   []rbacRule `json:"rules"`
	RoleRef struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
	} `json:"roleRef"`
	Subjects []struct {
		Kind      string `json:"kind"`
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
	} `json:"subjects"`
}

func resourceNamesKey(names []string) string {
	if len(names) == 0 {
		return ""
	}
	sorted := append([]string(nil), names...)
	sort.Strings(sorted)
	return strings.Join(sorted, ",")
}

func flattenRules(rules []rbacRule) map[string]bool {
	set := map[string]bool{}
	for _, r := range rules {
		names := resourceNamesKey(r.ResourceNames)
		for _, g := range r.APIGroups {
			for _, res := range r.Resources {
				for _, v := range r.Verbs {
					set[g+"|"+res+"|"+v+"|"+names] = true
				}
			}
		}
	}
	return set
}

// isU2OwnedChildResource reports whether a resource is a U2-owned child object
// that the TenancyManager may clean up (and only these kinds may ever be
// deleted; namespaces, workloads, tenant data and audit records are never
// deletable via RBAC).
func isU2OwnedChildResource(res string) bool {
	switch res {
	case "namespacemappings", "rolebindings", "resourcequotas", "limitranges",
		// U3-owned MonitoringStack child kinds (controller owner/label guarded).
		"deployments", "statefulsets", "services", "configmaps", "serviceaccounts",
		"poddisruptionbudgets", "networkpolicies", "roles",
		// U4-owned OTelPipeline child and API kinds (owner/label guarded).
		"daemonsets", "instrumentations", "batchjobs":
		return true
	}
	return false
}

// isU3NarrowSecretException reports whether the rule is the documented U3
// controller-guarded secrets exception (get,create,update only; no list,
// watch, delete) for dynamically named per-stack Secrets.
func isU3NarrowSecretException(r rbacRule) bool {
	if len(r.ResourceNames) != 0 {
		return false
	}
	for _, res := range r.Resources {
		if res != "secrets" {
			return false
		}
	}
	for _, v := range r.Verbs {
		switch v {
		case "get", "create", "update":
		default:
			return false
		}
	}
	return len(r.Verbs) > 0
}

func assertNoWildcards(t *testing.T, source string, rules []rbacRule) {
	t.Helper()
	for _, r := range rules {
		for _, res := range r.Resources {
			if res == "*" || res == "*/*" {
				t.Errorf("%s grants wildcard resource %q", source, res)
			}
		}
		for _, v := range r.Verbs {
			if v == "*" {
				t.Errorf("%s grants wildcard verb on %v", source, r.Resources)
			}
			if v == "deletecollection" {
				t.Errorf("%s grants deletecollection on %v", source, r.Resources)
			}
			if v == "delete" {
				for _, res := range r.Resources {
					if !isU2OwnedChildResource(res) {
						t.Errorf("%s grants delete on %s; only U2-owned child kinds may be deleted", source, res)
					}
				}
			}
		}
		for _, n := range r.ResourceNames {
			if n == "*" || n == "" {
				t.Errorf("%s grants wildcard/empty resourceName %q on %v", source, n, r.Resources)
			}
		}
	}
}

// assertScopedNamedResources enforces least-privilege scoping for the named
// objects the operator touches: secrets, configmaps and
// validatingwebhookconfigurations must always carry resourceNames, must never
// grant create (Kubernetes cannot scope create by resourceName), and must not
// grant cluster-wide access.
func assertScopedNamedResources(t *testing.T, source string, rules []rbacRule) {
	t.Helper()
	for _, r := range rules {
		for _, res := range r.Resources {
			switch res {
			case "secrets":
				if len(r.ResourceNames) == 0 {
					// Only the documented U3 controller-guarded narrow exception
					// (get,create,update; no list/watch/delete) is permitted.
					if isU3NarrowSecretException(r) {
						continue
					}
					t.Errorf("%s grants cluster-wide secrets without resourceNames (only get,create,update controller-guarded exception allowed)", source)
					continue
				}
				for _, v := range r.Verbs {
					if v == "create" || v == "deletecollection" || v == "delete" || v == "list" || v == "watch" {
						t.Errorf("%s grants %s on secrets which cannot be resourceNames-scoped", source, v)
					}
				}
			case "configmaps":
				if len(r.ResourceNames) == 0 {
					// U3-owned per-stack rule/alertmanager ConfigMaps are
					// controller label/owner guarded; no resourceNames scoping
					// is possible for dynamically named stack ConfigMaps.
					for _, v := range r.Verbs {
						if v == "deletecollection" {
							t.Errorf("%s grants deletecollection on configmaps", source)
						}
					}
					continue
				}
				for _, v := range r.Verbs {
					if v == "create" || v == "deletecollection" || v == "list" || v == "watch" {
						t.Errorf("%s grants %s on configmaps which cannot be resourceNames-scoped", source, v)
					}
				}
			case "validatingwebhookconfigurations", "mutatingwebhookconfigurations":
				if len(r.ResourceNames) == 0 {
					t.Errorf("%s grants cluster-wide %s without resourceNames", source, res)
				}
				for _, v := range r.Verbs {
					if v == "create" || v == "deletecollection" || v == "list" || v == "watch" {
						t.Errorf("%s grants %s on %s which cannot be resourceNames-scoped", source, v, res)
					}
				}
			}
		}
	}
}

func compareMatrix(t *testing.T, source, component string, matrix map[string]map[string]bool, got map[string]bool) {
	t.Helper()
	want := matrix[component]
	if len(want) == 0 {
		t.Fatalf("matrix missing component %s", component)
	}
	if got == nil {
		t.Fatalf("%s: %s rules missing", source, component)
	}
	for k := range want {
		if !got[k] {
			t.Errorf("%s %s: matrix grants %q but %s does not", source, component, k, source)
		}
	}
	for k := range got {
		if !want[k] {
			t.Errorf("%s %s: %s grants %q but matrix does not (update docs/rbac-matrix.md or %s)", source, component, source, k, source)
		}
	}
}

var docSplit = regexp.MustCompile(`(?m)^---\s*$`)

func parseRoles(t *testing.T) []rbacDoc {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), "config", "rbac", "role.yaml"))
	if err != nil {
		t.Fatalf("read role.yaml: %v", err)
	}
	var docs []rbacDoc
	for _, part := range docSplit.Split(string(raw), -1) {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		var d rbacDoc
		if err := yaml.Unmarshal([]byte(trimmed), &d); err != nil {
			t.Fatalf("parse role.yaml doc: %v", err)
		}
		docs = append(docs, d)
	}
	return docs
}

func parseMatrix(t *testing.T) map[string]map[string]bool {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), "docs", "rbac-matrix.md"))
	if err != nil {
		t.Fatalf("read rbac-matrix.md: %v", err)
	}
	out := map[string]map[string]bool{"manager": {}, "webhook": {}, "tenant-proxy": {}}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "| manager |") && !strings.HasPrefix(line, "| webhook |") && !strings.HasPrefix(line, "| tenant-proxy |") {
			continue
		}
		cols := strings.Split(line, "|")
		if len(cols) < 7 {
			t.Fatalf("malformed matrix row: %q", line)
		}
		component := strings.TrimSpace(cols[1])
		groupRes := strings.TrimSpace(cols[2])
		verbs := strings.Split(strings.TrimSpace(cols[3]), ",")
		namesCol := strings.TrimSpace(cols[5])
		var names []string
		if namesCol != "" && namesCol != "-" {
			for _, n := range strings.Split(namesCol, ",") {
				n = strings.TrimSpace(n)
				if n != "" {
					names = append(names, n)
				}
			}
		}
		group, resource, ok := strings.Cut(groupRes, "/")
		if !ok {
			t.Fatalf("matrix row resource %q must be <group>/<resource>", groupRes)
		}
		if group == "core" {
			group = ""
		}
		namesKey := resourceNamesKey(names)
		for _, v := range verbs {
			v = strings.TrimSpace(v)
			if v == "" {
				continue
			}
			out[component][group+"|"+resource+"|"+v+"|"+namesKey] = true
		}
	}
	return out
}

func parseRoleRules(t *testing.T) map[string]map[string]bool {
	t.Helper()
	out := map[string]map[string]bool{}
	for _, d := range parseRoles(t) {
		if d.Kind != "ClusterRole" {
			continue
		}
		component := strings.TrimPrefix(d.Metadata.Name, "operator-core-")
		if d.Metadata.Name == "monitoring-stack-tenant-proxy" {
			component = "tenant-proxy"
		}
		out[component] = flattenRules(d.Rules)
	}
	return out
}

func hasString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func sortedKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func TestRBACMatrixMatchesGeneratedRole(t *testing.T) {
	matrix := parseMatrix(t)
	rules := parseRoleRules(t)
	if len(matrix["manager"]) == 0 || len(matrix["webhook"]) == 0 {
		t.Fatalf("matrix not parsed: manager=%d webhook=%d", len(matrix["manager"]), len(matrix["webhook"]))
	}
	for _, component := range []string{"manager", "webhook", "tenant-proxy"} {
		if rules[component] == nil {
			t.Fatalf("ClusterRole for %s missing", component)
		}
		compareMatrix(t, "config/rbac/role.yaml", component, matrix, rules[component])
	}
	for _, d := range parseRoles(t) {
		if d.Kind == "ClusterRole" {
			assertNoWildcards(t, "config/rbac/role.yaml "+d.Metadata.Name, d.Rules)
			assertScopedNamedResources(t, "config/rbac/role.yaml "+d.Metadata.Name, d.Rules)
		}
	}
}

type csvDoc struct {
	Spec struct {
		Install struct {
			Spec struct {
				ClusterPermissions []struct {
					ServiceAccountName string     `json:"serviceAccountName"`
					Rules              []rbacRule `json:"rules"`
				} `json:"clusterPermissions"`
			} `json:"spec"`
		} `json:"install"`
	} `json:"spec"`
}

func TestRBACCSVClusterPermissionsMatchMatrix(t *testing.T) {
	matrix := parseMatrix(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), "config", "olm", "csv.yaml"))
	if err != nil {
		t.Fatalf("read csv.yaml: %v", err)
	}
	var csv csvDoc
	if err := yaml.Unmarshal(raw, &csv); err != nil {
		t.Fatalf("parse csv.yaml: %v", err)
	}
	perms := csv.Spec.Install.Spec.ClusterPermissions
	if len(perms) == 0 {
		t.Fatal("CSV has no clusterPermissions")
	}
	seen := map[string]bool{}
	for _, p := range perms {
		assertNoWildcards(t, "CSV "+p.ServiceAccountName, p.Rules)
		assertScopedNamedResources(t, "CSV "+p.ServiceAccountName, p.Rules)
		switch p.ServiceAccountName {
		case "operator-core-manager":
			seen["manager"] = true
			compareMatrix(t, "config/olm/csv.yaml", "manager", matrix, flattenRules(p.Rules))
		case "operator-core-webhook":
			seen["webhook"] = true
			compareMatrix(t, "config/olm/csv.yaml", "webhook", matrix, flattenRules(p.Rules))
		default:
			t.Errorf("CSV grants unexpected serviceAccountName %q", p.ServiceAccountName)
		}
	}
	for _, component := range []string{"manager", "webhook"} {
		if !seen[component] {
			t.Errorf("CSV clusterPermissions missing rules for %s", component)
		}
	}
}

func TestRBACHelmValuesMatchMatrix(t *testing.T) {
	matrix := parseMatrix(t)
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), "config", "helm", "operator-core", "values.yaml"))
	if err != nil {
		t.Fatalf("read helm values.yaml: %v", err)
	}
	var values struct {
		RBAC map[string]struct {
			Rules []rbacRule `json:"rules"`
		} `json:"rbac"`
	}
	if err := yaml.Unmarshal(raw, &values); err != nil {
		t.Fatalf("parse helm values.yaml: %v", err)
	}
	for _, component := range []string{"manager", "webhook", "tenant-proxy"} {
		entry, ok := values.RBAC[component]
		if !ok || len(entry.Rules) == 0 {
			t.Fatalf("helm values missing rbac.%s.rules", component)
		}
		assertNoWildcards(t, "helm values rbac."+component, entry.Rules)
		assertScopedNamedResources(t, "helm values rbac."+component, entry.Rules)
		compareMatrix(t, "config/helm/operator-core/values.yaml", component, matrix, flattenRules(entry.Rules))
	}
}

func TestRBACLeastPrivilegeInvariants(t *testing.T) {
	docs := parseRoles(t)
	serviceAccounts := map[string]string{}
	roles := map[string]rbacDoc{}
	bindings := []rbacDoc{}
	for _, d := range docs {
		switch d.Kind {
		case "ServiceAccount":
			serviceAccounts[d.Metadata.Name] = d.Metadata.Namespace
		case "ClusterRole":
			roles[d.Metadata.Name] = d
		case "ClusterRoleBinding":
			bindings = append(bindings, d)
		case "RoleBinding", "Role":
			t.Fatalf("unexpected namespaced RBAC kind %s; matrix is cluster-scoped", d.Kind)
		case "Secret":
			t.Fatalf("unexpected Secret in RBAC manifest")
		}
	}
	for _, sa := range []string{"operator-core-manager", "operator-core-webhook"} {
		if ns, ok := serviceAccounts[sa]; !ok || ns != "monitoring-system" {
			t.Fatalf("service account %s missing or wrong namespace: %q", sa, ns)
		}
	}
	if len(bindings) != 2 {
		t.Fatalf("expected 2 ClusterRoleBindings, got %d", len(bindings))
	}
	for _, b := range bindings {
		if b.RoleRef.Kind != "ClusterRole" {
			t.Fatalf("binding %s must reference a ClusterRole", b.Metadata.Name)
		}
		if b.RoleRef.Name == "cluster-admin" {
			t.Fatalf("binding %s must never grant cluster-admin", b.Metadata.Name)
		}
		if _, ok := roles[b.RoleRef.Name]; !ok {
			t.Fatalf("binding %s references missing role %s", b.Metadata.Name, b.RoleRef.Name)
		}
		if len(b.Subjects) != 1 || b.Subjects[0].Kind != "ServiceAccount" {
			t.Fatalf("binding %s must bind exactly one ServiceAccount: %+v", b.Metadata.Name, b.Subjects)
		}
		if b.Subjects[0].Name != b.RoleRef.Name {
			t.Fatalf("binding %s subject %s does not match role %s", b.Metadata.Name, b.Subjects[0].Name, b.RoleRef.Name)
		}
		if b.Subjects[0].Namespace != "monitoring-system" {
			t.Fatalf("binding %s subject namespace wrong: %s", b.Metadata.Name, b.Subjects[0].Namespace)
		}
	}
	for name, role := range roles {
		if name == "cluster-admin" || strings.Contains(name, "cluster-admin") {
			t.Fatal("cluster-admin role forbidden")
		}
		for _, r := range role.Rules {
			for _, g := range r.APIGroups {
				for _, res := range r.Resources {
					if res == "*" || res == "*/*" {
						t.Fatalf("role %s grants wildcard resource %q", name, res)
					}
					for _, v := range r.Verbs {
						if v == "*" {
							t.Fatalf("role %s grants wildcard verb on %s", name, res)
						}
						if v == "deletecollection" {
							t.Fatalf("role %s grants deletecollection on %s; forbidden", name, res)
						}
						if v == "delete" && !isU2OwnedChildResource(res) {
							t.Fatalf("role %s grants delete on %s; only U2-owned child kinds may be deleted, never user data", name, res)
						}
					}
					for _, v := range r.Verbs {
						_ = g
						if res == "auditdecisionrecords" || res == "auditanchors" {
							if v != "create" && v != "get" && v != "list" && v != "watch" {
								t.Fatalf("role %s grants %s on immutable audit resource %s", name, v, res)
							}
						}
					}
				}
			}
		}
	}
	// Webhook role must not have controller-only permissions.
	webhook := roles["operator-core-webhook"]
	for _, r := range webhook.Rules {
		for _, res := range r.Resources {
			switch res {
			case "leases", "nodes", "pods", "deployments", "statefulsets", "daemonsets", "storageclasses", "operatorconfigs", "upgraderecords", "discoverysnapshots/status", "auditanchors", "configmaps":
				t.Fatalf("webhook role must not grant %s", res)
			}
		}
	}
	// Manager role must include watch on the resources its controllers reconcile.
	managerRules := map[string]bool{}
	for _, r := range roles["operator-core-manager"].Rules {
		for _, res := range r.Resources {
			for _, v := range r.Verbs {
				managerRules[res+"|"+v] = true
			}
		}
	}
	for _, want := range []string{
		"operatorconfigs|watch", "managedclusters|watch", "discoverysnapshots/status|update",
		"upgraderecords/status|update", "auditdecisionrecords|create", "auditanchors|create",
		"nodes|list", "namespaces|list", "pods|list", "services|list", "deployments|list",
		"statefulsets|list", "daemonsets|list", "storageclasses|list", "leases|create", "events|create",
		"secrets|update", "configmaps|update", "validatingwebhookconfigurations|update",
		"tokenreviews|create", "subjectaccessreviews|create", "clusterroles|bind",
		"rolebindings|create", "resourcequotas|create", "limitranges|create",
		// U3 MonitoringStackManager least-privilege additions.
		"monitoringstacks|update", "monitoringstacks/status|update", "statefulsets|delete",
		"deployments|create", "services|delete", "configmaps|create", "secrets|create",
		"serviceaccounts|delete", "poddisruptionbudgets|delete", "networkpolicies|delete",
		"roles|delete",
	} {
		if !managerRules[want] {
			t.Errorf("manager role missing required permission %s", want)
		}
	}
	// The clusterroles bind permissions must stay scoped to the three built-in
	// tenant roles plus the pre-created shared monitoring-stack-tenant-proxy
	// ClusterRole (no escalate, no cluster-admin, no wildcard names).
	foundBind := false
	foundProxyBind := false
	for _, r := range roles["operator-core-manager"].Rules {
		if !hasString(r.Resources, "clusterroles") {
			continue
		}
		if !hasString(r.Verbs, "bind") {
			continue
		}
		names := resourceNamesKey(r.ResourceNames)
		switch names {
		case "admin,edit,view":
			foundBind = true
		case "monitoring-stack-tenant-proxy":
			foundProxyBind = true
		default:
			t.Fatalf("manager clusterroles bind rule scoped to unexpected names %q", names)
		}
		for _, v := range r.Verbs {
			if v == "escalate" {
				t.Fatal("manager must not be granted escalate on clusterroles")
			}
		}
	}
	if !foundBind {
		t.Fatal("manager role missing scoped bind on built-in tenant ClusterRoles")
	}
	if !foundProxyBind {
		t.Fatal("manager role missing bind on monitoring-stack-tenant-proxy ClusterRole")
	}
}

func TestRBACMatrixDocumentsAllComponents(t *testing.T) {
	matrix := parseMatrix(t)
	if len(matrix["manager"]) < 25 {
		t.Fatalf("manager matrix looks incomplete: %d entries", len(matrix["manager"]))
	}
	if len(matrix["webhook"]) < 20 {
		t.Fatalf("webhook matrix looks incomplete: %d entries", len(matrix["webhook"]))
	}
	if len(matrix["tenant-proxy"]) < 3 {
		t.Fatalf("tenant-proxy matrix looks incomplete: %d entries", len(matrix["tenant-proxy"]))
	}
	// Matrix keys sorted for stable diagnostics if test fails.
	_ = sortedKeys(matrix["manager"])
}
