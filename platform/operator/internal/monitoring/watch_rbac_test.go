package monitoring

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

type rbacRuleDoc struct {
	APIGroups []string `json:"apiGroups"`
	Resources []string `json:"resources"`
	Verbs     []string `json:"verbs"`
	Names     []string `json:"resourceNames"`
}

type rbacDoc struct {
	Kind     string `json:"kind"`
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Rules []rbacRuleDoc `json:"rules"`
}

func watchResourceName(obj client.Object) string {
	switch obj.(type) {
	case *appsv1.StatefulSet:
		return "statefulsets"
	case *appsv1.Deployment:
		return "deployments"
	case *corev1.Service:
		return "services"
	case *corev1.ConfigMap:
		return "configmaps"
	case *policyv1.PodDisruptionBudget:
		return "poddisruptionbudgets"
	case *networkingv1.NetworkPolicy:
		return "networkpolicies"
	case *rbacv1.Role:
		return "roles"
	case *rbacv1.RoleBinding:
		return "rolebindings"
	case *corev1.Secret:
		return "secrets"
	default:
		return ""
	}
}

func TestControllerWatchesAreCoveredByLeastPrivilegeRBACAndExcludeSecrets(t *testing.T) {
	// Secret list/watch is deliberately absent from the manager RBAC; a
	// cluster-wide Secret Owns watch would fail cache sync and crash startup.
	for _, obj := range watchedChildObjects() {
		if watchResourceName(obj) == "secrets" {
			t.Fatal("SetupWithManager must not watch Secrets (manager RBAC grants no Secret list/watch)")
		}
	}
	rolePath := filepath.Join("..", "..", "..", "..", "config", "rbac", "role.yaml")
	raw, err := os.ReadFile(rolePath)
	if err != nil {
		t.Fatalf("read %s: %v", rolePath, err)
	}
	var rules []rbacRuleDoc
	for _, part := range strings.Split(string(raw), "\n---\n") {
		if !strings.Contains(part, "kind: ClusterRole") || !strings.Contains(part, "name: operator-core-manager") {
			continue
		}
		var doc rbacDoc
		if err := yaml.Unmarshal([]byte(part), &doc); err != nil {
			t.Fatalf("parse role: %v", err)
		}
		rules = append(rules, doc.Rules...)
	}
	if len(rules) == 0 {
		t.Fatal("operator-core-manager ClusterRole rules not found")
	}
	hasVerb := func(resource, verb string) bool {
		for _, r := range rules {
			hasRes := false
			for _, res := range r.Resources {
				if res == resource {
					hasRes = true
				}
			}
			if !hasRes {
				continue
			}
			for _, v := range r.Verbs {
				if v == verb {
					return true
				}
			}
		}
		return false
	}
	for _, obj := range watchedChildObjects() {
		res := watchResourceName(obj)
		if res == "" {
			t.Fatalf("unknown watched object type %T", obj)
		}
		for _, verb := range []string{"get", "list", "watch"} {
			if !hasVerb(res, verb) {
				t.Errorf("watched kind %s requires RBAC %s verb %q but config/rbac/role.yaml lacks it", res, res, verb)
			}
		}
	}
	// The narrow Secrets exception must stay get/create/update only.
	for _, r := range rules {
		for _, res := range r.Resources {
			if res != "secrets" {
				continue
			}
			for _, v := range r.Verbs {
				switch v {
				case "get", "create", "update":
				default:
					t.Errorf("manager secrets rule must not grant %q (no list/watch/delete)", v)
				}
			}
		}
	}
}
