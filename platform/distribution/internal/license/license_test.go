package license_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"monitoring.platform.io/distribution/internal/license"
	"monitoring.platform.io/distribution/internal/sbom"
	"monitoring.platform.io/distribution/internal/testsupport"
)

const repoRel = "../../../.."

func repoRoot(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs(repoRel)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(abs, "release-policy", "license-allowlist.yaml")); err != nil {
		t.Fatalf("repo root %s missing release policy: %v", abs, err)
	}
	return abs
}

func baseCheckOpts(t *testing.T) license.Options {
	t.Helper()
	root := repoRoot(t)
	return license.Options{
		RepoRoot:               root,
		GoModPath:              filepath.Join(root, "platform", "operator", "go.mod"),
		DependencyLicensesPath: filepath.Join(root, "release-policy", "dependency-licenses.yaml"),
		AllowlistPath:          filepath.Join(root, "release-policy", "license-allowlist.yaml"),
		ExceptionsPaths:        []string{filepath.Join(root, "config", "license-exceptions.yaml"), filepath.Join(root, "config", "build", "license-exceptions.yaml")},
		Now:                    time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
	}
}

func writeSBOM(t *testing.T, extra []sbom.Component, dropLicense bool) string {
	t.Helper()
	bom, err := sbom.Generate(sbom.GenerateOptions{
		Version: "0.1.0-alpha.1", Commit: "c", Repository: "registry.local/platform/operator-core",
		IndexDigest: "sha256:" + strings.Repeat("1", 64),
		Platforms: map[string]string{
			"linux/amd64": "sha256:" + strings.Repeat("2", 64),
			"linux/arm64": "sha256:" + strings.Repeat("3", 64),
		},
		ChartName: "operator-core", ChartVersion: "0.1.0-alpha.1", ChartDigest: "sha256:" + strings.Repeat("4", 64),
		Timestamp: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if dropLicense {
		bom.Components = append(bom.Components, sbom.Component{Type: "library", BOMRef: "lib:nolicense", Name: "lib-nolicense", Version: "1.0.0"})
	}
	bom.Components = append(bom.Components, extra...)
	data, err := sbom.Marshal(bom)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "sbom.json")
	testsupport.WriteFile(t, path, data)
	return path
}

func licComp(name, bomRef, licenseID string) sbom.Component {
	c := sbom.Component{Type: "library", BOMRef: bomRef, Name: name, Version: "1.0.0"}
	if licenseID != "" {
		c.Licenses = []sbom.LicenseChoice{{License: &sbom.License{ID: licenseID}}}
	}
	return c
}

func TestRepoDependencyGatePasses(t *testing.T) {
	opts := baseCheckOpts(t)
	rep, err := license.Check(opts)
	if err != nil {
		t.Fatalf("check failed: %v", err)
	}
	if b := rep.Blocking(); len(b) > 0 {
		t.Fatalf("repo license gate should pass, got %+v", b)
	}
	if rep.CheckedModules == 0 {
		t.Fatal("expected dependency modules to be checked")
	}
	// Clean SBOM passes.
	opts.SBOMPaths = []string{writeSBOM(t, nil, false)}
	rep, err = license.Check(opts)
	if err != nil {
		t.Fatal(err)
	}
	if b := rep.Blocking(); len(b) > 0 {
		t.Fatalf("clean SBOM should pass: %+v", b)
	}
}

func TestSGPLAndDeniedLicensesBlocked(t *testing.T) {
	opts := baseCheckOpts(t)
	cases := []struct {
		name string
		sbom string
	}{
		{"AGPL dependency", writeSBOM(t, []sbom.Component{licComp("some-agpl-lib", "lib:agpl", "AGPL-3.0-only")}, false)},
		{"GPL dependency", writeSBOM(t, []sbom.Component{licComp("some-gpl-lib", "lib:gpl", "GPL-3.0-only")}, false)},
		{"grafana in operator sbom", writeSBOM(t, []sbom.Component{licComp("grafana", "lib:grafana", "Apache-2.0")}, false)},
		{"grafana with agpl", writeSBOM(t, []sbom.Component{licComp("grafana", "lib:grafana2", "AGPL-3.0-only")}, false)},
		{"undeclared license", writeSBOM(t, nil, true)},
		{"disallowed non-exceptioned", writeSBOM(t, []sbom.Component{licComp("eupl-lib", "lib:eupl", "EUPL-1.2")}, false)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o := opts
			o.SBOMPaths = []string{tc.sbom}
			rep, err := license.Check(o)
			if err != nil {
				t.Fatal(err)
			}
			if len(rep.Blocking()) == 0 {
				t.Fatalf("expected blocking license finding for %s", tc.name)
			}
		})
	}
}

func TestExceptionsSchemaExpiryAndMatching(t *testing.T) {
	root := t.TempDir()
	allowPath := filepath.Join(root, "allowlist.yaml")
	testsupport.WriteFile(t, allowPath, []byte("allowed:\n  - Apache-2.0\ndenied:\n  - AGPL-3.0-only\nagplComponents:\n  - grafana\n"))
	exceptions := func(entries string) string {
		p := filepath.Join(t.TempDir(), "exceptions.yaml")
		testsupport.WriteFile(t, p, []byte("exceptions:\n"+entries))
		return p
	}
	sbomPath := writeSBOM(t, []sbom.Component{licComp("eupl-lib", "lib:eupl", "EUPL-1.2")}, false)
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	check := func(exPath string) license.Report {
		rep, err := license.Check(license.Options{
			AllowlistPath: allowPath, SBOMPaths: []string{sbomPath}, ExceptionsPaths: []string{exPath}, Now: now,
		})
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	// Valid exception with future expiry allows the license.
	valid := exceptions("  - id: EXC-1\n    component: eupl-lib\n    license: EUPL-1.2\n    justification: approved by legal\n    owner: security-lead\n    expiry: 2027-06-30\n")
	rep := check(valid)
	if len(rep.Blocking()) != 0 || len(rep.ExceptionsApplied) != 1 {
		t.Fatalf("valid exception should apply: blocking=%+v applied=%+v", rep.Blocking(), rep.ExceptionsApplied)
	}
	// Expired exception fails.
	expired := exceptions("  - id: EXC-2\n    component: eupl-lib\n    license: EUPL-1.2\n    justification: approved\n    owner: sec\n    expiry: 2026-12-31\n")
	if len(check(expired).Blocking()) == 0 {
		t.Fatal("expired exception should fail")
	}
	// Missing owner / justification / expiry / malformed id.
	for name, entry := range map[string]string{
		"missing owner":         "  - id: E\n    component: eupl-lib\n    license: EUPL-1.2\n    justification: j\n    expiry: 2027-06-30\n",
		"missing justification": "  - id: E\n    component: eupl-lib\n    license: EUPL-1.2\n    owner: o\n    expiry: 2027-06-30\n",
		"missing expiry":        "  - id: E\n    component: eupl-lib\n    license: EUPL-1.2\n    justification: j\n    owner: o\n",
		"bad expiry":            "  - id: E\n    component: eupl-lib\n    license: EUPL-1.2\n    justification: j\n    owner: o\n    expiry: next-year\n",
		"missing id":            "  - component: eupl-lib\n    license: EUPL-1.2\n    justification: j\n    owner: o\n    expiry: 2027-06-30\n",
		"missing target":        "  - id: E\n    justification: j\n    owner: o\n    expiry: 2027-06-30\n",
	} {
		t.Run(name, func(t *testing.T) {
			if len(check(exceptions(entry)).Blocking()) < 2 {
				t.Fatal("malformed exception should produce blocking findings (schema + unmatched license)")
			}
		})
	}
	// Exception cannot override AGPL/denied or grafana boundary.
	agplSBOM := writeSBOM(t, []sbom.Component{licComp("eupl-lib", "lib:eupl", "EUPL-1.2"), licComp("agpl-lib", "lib:agpl", "AGPL-3.0-only"), licComp("grafana", "lib:grafana", "Apache-2.0")}, false)
	rep, err := license.Check(license.Options{
		AllowlistPath: allowPath, SBOMPaths: []string{agplSBOM},
		ExceptionsPaths: []string{exceptions("  - id: E\n    license: AGPL-3.0-only\n    justification: j\n    owner: o\n    expiry: 2027-06-30\n  - id: G\n    component: grafana\n    justification: j\n    owner: o\n    expiry: 2027-06-30\n")},
		Now:             now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Blocking()) < 2 {
		t.Fatalf("AGPL/grafana must not be exceptionable: %+v", rep.Blocking())
	}
}

func TestGoModAndImageContentsAndDeclarations(t *testing.T) {
	root := t.TempDir()
	allow := filepath.Join(root, "allow.yaml")
	testsupport.WriteFile(t, allow, []byte("allowed: [Apache-2.0, MIT]\ndenied: [AGPL-3.0-only]\nagplComponents: [grafana]\n"))
	gomod := filepath.Join(root, "go.mod")
	testsupport.WriteFile(t, gomod, []byte("module x\n\ngo 1.26.0\n\nrequire (\n\tgithub.com/grafana/grafana v1.0.0\n\texample.test/unknown v1.0.0\n\texample.test/gpl v1.0.0\n)\n"))
	dep := filepath.Join(root, "dep.yaml")
	testsupport.WriteFile(t, dep, []byte("modules:\n  github.com/grafana/grafana: Apache-2.0\n  example.test/gpl: GPL-3.0-only\n"))
	rep, err := license.Check(license.Options{AllowlistPath: allow, GoModPath: gomod, DependencyLicensesPath: dep})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Blocking()) < 3 {
		t.Fatalf("expected grafana/unknown/gpl blocking findings, got %+v", rep.Blocking())
	}
	// Image contents.
	ic := filepath.Join(root, "image-contents.json")
	_ = os.WriteFile(ic, []byte(`{"entries":[{"name":"grafana","license":"AGPL-3.0-only"},{"name":"busybox","license":"MIT"}]}`), 0o644)
	rep, err = license.Check(license.Options{AllowlistPath: allow, ImageContentsPath: ic})
	if err != nil || len(rep.Blocking()) == 0 {
		t.Fatalf("image contents AGPL should block: %+v, %v", rep.Blocking(), err)
	}
	// Valid image contents only.
	goodIC := filepath.Join(root, "good.json")
	_ = os.WriteFile(goodIC, []byte(`{"entries":[{"name":"busybox","license":"MIT"}]}`), 0o644)
	rep, err = license.Check(license.Options{AllowlistPath: allow, ImageContentsPath: goodIC})
	if err != nil || len(rep.Blocking()) != 0 {
		t.Fatalf("good image contents failed: %+v, %v", rep.Blocking(), err)
	}
	// Missing declarations in repo root.
	emptyRepo := t.TempDir()
	rep, err = license.Check(license.Options{RepoRoot: emptyRepo, AllowlistPath: allow})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Blocking()) < 3 {
		t.Fatalf("missing declarations should block: %+v", rep.Blocking())
	}
	// Load errors.
	if _, err := license.Check(license.Options{AllowlistPath: "/nonexistent"}); err == nil {
		t.Fatal("missing allowlist should fail")
	}
	if _, err := license.LoadDependencyLicenses("/nonexistent"); err == nil {
		t.Fatal("missing dependency licenses should fail")
	}
	if _, err := license.LoadExceptions([]string{filepath.Join(root, "missing.yaml")}, true); err == nil {
		t.Fatal("required missing exceptions should fail")
	}
	// Scanning an SBOM with missing license path errors.
	if _, err := license.Check(license.Options{AllowlistPath: allow, SBOMPaths: []string{"/nonexistent.json"}}); err == nil {
		t.Fatal("missing sbom should fail")
	}
}

func TestImageContentsBadJSON(t *testing.T) {
	dir := t.TempDir()
	allow := filepath.Join(dir, "allow.yaml")
	testsupport.WriteFile(t, allow, []byte("allowed: [MIT]\ndenied: [AGPL-3.0-only]\n"))
	bad := filepath.Join(dir, "bad.json")
	testsupport.WriteFile(t, bad, []byte("{"))
	if _, err := license.Check(license.Options{AllowlistPath: allow, ImageContentsPath: bad}); err == nil {
		t.Fatal("bad image contents should fail")
	}
	// SBOM with invalid structure.
	badSBOM := filepath.Join(dir, "sbom.json")
	testsupport.WriteFile(t, badSBOM, []byte(`{"bomFormat":"CycloneDX"}`))
	rep, err := license.Check(license.Options{AllowlistPath: allow, SBOMPaths: []string{badSBOM}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Blocking()) == 0 {
		t.Fatal("invalid SBOM should produce blocking finding")
	}
	_ = json.Valid
}
