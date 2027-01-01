package architecture

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const modulePath = "monitoring.platform.io/operator-core"

func moduleRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve module root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("module root %s missing go.mod: %v", root, err)
	}
	return root
}

type fileImports struct {
	path    string
	relPath string
	imports []string
}

func collectImports(t *testing.T, root string) []fileImports {
	t.Helper()
	var out []fileImports
	for _, dir := range []string{"api", "internal", "cmd"} {
		base := filepath.Join(root, dir)
		err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			fi := fileImports{path: path, relPath: rel}
			for _, imp := range f.Imports {
				fi.imports = append(fi.imports, strings.Trim(imp.Path.Value, `"`))
			}
			out = append(out, fi)
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", base, err)
		}
	}
	return out
}

var forbiddenImports = []string{
	"github.com/aws/",
	"github.com/Azure/",
	"github.com/azure/",
	"cloud.google.com/go",
	"google.golang.org/api",
	"github.com/grafana/",
	"k8s.io/cloud-provider",
	"sigs.k8s.io/cloud-provider",
	"github.com/hashicorp/terraform",
	"helm.sh/",
}

func TestCoreImportsNoConcreteAdapterOrCloudSDK(t *testing.T) {
	root := moduleRoot(t)
	files := collectImports(t, root)
	if len(files) < 10 {
		t.Fatalf("expected to scan core Go files, found only %d", len(files))
	}
	for _, fi := range files {
		for _, imp := range fi.imports {
			for _, bad := range forbiddenImports {
				if strings.HasPrefix(imp, bad) {
					t.Errorf("%s imports forbidden concrete adapter/cloud/AGPL dependency %q", fi.relPath, imp)
				}
			}
			if strings.Contains(imp, "/adapters/") || strings.HasPrefix(imp, modulePath+"/internal/adapters") {
				t.Errorf("%s imports concrete adapter package %q (port/adapter boundary)", fi.relPath, imp)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(root, "internal", "adapters")); err == nil {
		t.Fatal("core module must not ship concrete adapter implementations under internal/adapters")
	}
}

func TestPortsPackageDependsOnlyOnStdlib(t *testing.T) {
	root := moduleRoot(t)
	portsDir := filepath.Join(root, "internal", "ports")
	entries, err := os.ReadDir(portsDir)
	if err != nil {
		t.Fatalf("read ports dir: %v", err)
	}
	seen := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		seen++
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(portsDir, e.Name()), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", e.Name(), err)
		}
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			first := p
			if idx := strings.Index(p, "/"); idx >= 0 {
				first = p[:idx]
			}
			if strings.Contains(first, ".") {
				t.Errorf("internal/ports/%s imports non-stdlib package %q", e.Name(), p)
			}
		}
	}
	if seen == 0 {
		t.Fatal("no ports source files found")
	}
	readme, err := os.ReadFile(filepath.Join(portsDir, "evaluator.go"))
	if err != nil {
		t.Fatalf("read evaluator.go: %v", err)
	}
	content := string(readme)
	for _, want := range []string{
		"type DecisionEvaluator interface",
		"Evaluate(ctx context.Context, req EvaluationRequest) (EvaluationResult, error)",
		"Fail-closed contract",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("ports/evaluator.go missing %q", want)
		}
	}
}

func TestAdmissionAndControllerRespectBoundaries(t *testing.T) {
	root := moduleRoot(t)
	files := collectImports(t, root)
	allowedInternalForAdmission := map[string]bool{
		modulePath + "/api/v1alpha1":           true,
		modulePath + "/internal/observability": true,
		modulePath + "/internal/ports":         true,
	}
	admissionUsesPorts := false
	for _, fi := range files {
		if !strings.HasPrefix(fi.relPath, filepath.Join("internal", "admission")) {
			continue
		}
		for _, imp := range fi.imports {
			if imp == modulePath+"/internal/ports" {
				admissionUsesPorts = true
			}
			if strings.HasPrefix(imp, modulePath+"/") && !allowedInternalForAdmission[imp] {
				t.Errorf("%s imports %q outside the admission package boundary", fi.relPath, imp)
			}
		}
	}
	if !admissionUsesPorts {
		t.Error("internal/admission must depend on the internal/ports evaluator interface")
	}
	for _, fi := range files {
		if !strings.HasPrefix(fi.relPath, filepath.Join("internal", "controller")) {
			continue
		}
		for _, imp := range fi.imports {
			if imp == modulePath+"/internal/lifecycle" || imp == modulePath+"/internal/discovery" || imp == modulePath+"/internal/admission" {
				t.Errorf("%s must not import controller-layer sibling %q (use injected ports/callbacks)", fi.relPath, imp)
			}
		}
	}
	// API package must stay free of clients/controllers.
	for _, fi := range files {
		if !strings.HasPrefix(fi.relPath, "api"+string(filepath.Separator)) {
			continue
		}
		for _, imp := range fi.imports {
			if strings.Contains(imp, "controller-runtime/pkg/client") || strings.Contains(imp, "/internal/") {
				t.Errorf("%s imports %q; API types must stay free of clients and internal packages", fi.relPath, imp)
			}
		}
	}
	// Core production packages never import test utilities.
	for _, fi := range files {
		for _, imp := range fi.imports {
			if imp == modulePath+"/internal/testutil" {
				t.Errorf("%s imports internal/testutil from production code", fi.relPath)
			}
		}
	}
}

func TestNoConcreteDecisionEvaluatorInCore(t *testing.T) {
	root := moduleRoot(t)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		if strings.HasPrefix(rel, filepath.Join("internal", "ports")) || strings.HasPrefix(rel, filepath.Join("internal", "testutil")) {
			return nil
		}
		if strings.HasPrefix(rel, filepath.Join("cmd", "manager")) {
			// The manager wires the default fail-closed evaluator only.
			return nil
		}
		if filepath.Clean(rel) == filepath.Join("internal", "tenancy", "admission.go") {
			// U2's resource-aware evaluator validates only tenancy CRDs
			// (Tenant/NamespaceMapping/EbpfAgentPolicy) and delegates every
			// other resource to the next evaluator; it is not a U5/U6 policy
			// or vulnerability adapter.
			return nil
		}
		if filepath.Clean(rel) == filepath.Join("internal", "monitoring", "admission.go") {
			// U3's resource-aware evaluator validates only the MonitoringStack
			// CRD spec (Contract 2 C2-A1/C2-A2) and delegates every other
			// resource to the next evaluator; it is not a U5/U6 policy or
			// vulnerability adapter.
			return nil
		}
		if filepath.Clean(rel) == filepath.Join("internal", "otel", "admission.go") {
			// U4's resource-aware evaluator validates only the OTelCollector,
			// Instrumentation and BatchJob CRD specs (Contract 3 C3-A1..A4)
			// and delegates every other resource to the next evaluator; it is
			// not a U5/U6 policy or vulnerability adapter.
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		content := string(raw)
		if strings.Contains(content, "func (") && strings.Contains(content, "Evaluate(ctx context.Context") && strings.Contains(content, "EvaluationResult") {
			if !strings.Contains(content, "func (DenyAllEvaluator)") {
				t.Errorf("%s appears to implement a concrete DecisionEvaluator in core; U5/U6 adapters belong behind ports", rel)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk module: %v", err)
	}
}

func TestGoModHasNoForbiddenDependencies(t *testing.T) {
	root := moduleRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	content := strings.ToLower(string(raw))
	for _, bad := range []string{"aws-sdk", "azure-sdk", "cloud.google.com/go", "grafana", "terraform", "helm.sh"} {
		if strings.Contains(content, bad) {
			t.Errorf("go.mod contains forbidden dependency %q", bad)
		}
	}
	if !strings.Contains(content, "module "+modulePath) {
		t.Fatalf("go.mod module path changed: %s", content)
	}
}
