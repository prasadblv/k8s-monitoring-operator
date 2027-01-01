package olm_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"monitoring.platform.io/distribution/internal/olm"
	"monitoring.platform.io/distribution/internal/testsupport"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "config", "olm", "csv.yaml")); err != nil {
		t.Fatalf("repo root %s missing config/olm: %v", root, err)
	}
	return root
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	testsupport.WriteFile(t, dst, raw)
}

func setupOLM(t *testing.T) (olmDir, crdDir string) {
	t.Helper()
	root := repoRoot(t)
	olmDir = filepath.Join(t.TempDir(), "olm")
	crdDir = filepath.Join(t.TempDir(), "crd")
	copyFile(t, filepath.Join(root, "config", "olm", "csv.yaml"), filepath.Join(olmDir, "csv.yaml"))
	copyFile(t, filepath.Join(root, "config", "olm", "prerequisites.yaml"), filepath.Join(olmDir, "prerequisites.yaml"))
	copyFile(t, filepath.Join(root, "config", "olm", "bundle", "metadata", "annotations.yaml"), filepath.Join(olmDir, "bundle", "metadata", "annotations.yaml"))
	entries, err := os.ReadDir(filepath.Join(root, "config", "crd", "bases"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		copyFile(t, filepath.Join(root, "config", "crd", "bases", e.Name()), filepath.Join(crdDir, e.Name()))
	}
	return olmDir, crdDir
}

func TestValidateRepoConfigHappy(t *testing.T) {
	root := repoRoot(t)
	rep, err := olm.Validate(olm.Options{OLMDir: filepath.Join(root, "config", "olm"), CRDDir: filepath.Join(root, "config", "crd", "bases"), Version: "0.1.0-alpha.1"})
	if err != nil {
		t.Fatalf("repo OLM config failed validation: %v", err)
	}
	if rep.Version != "0.1.0-alpha.1" || len(rep.OwnedCRDs) < 3 || rep.PackageName != "monitoring-operator" {
		t.Fatalf("unexpected report: %+v", rep)
	}
	if len(rep.Channels) == 0 {
		t.Fatal("expected channels")
	}
	// Missing options.
	if _, err := olm.Validate(olm.Options{CRDDir: "x"}); err == nil {
		t.Fatal("missing olm dir should fail")
	}
	if _, err := olm.Validate(olm.Options{OLMDir: "x"}); err == nil {
		t.Fatal("missing crd dir should fail")
	}
}

func TestValidateRejectsCSVMutations(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(csv string) string
		opts   func(o *olm.Options)
	}{
		{"wrong apiVersion", func(s string) string { return strings.Replace(s, "operators.coreos.com/v1alpha1", "v1", 1) }, nil},
		{"wrong kind", func(s string) string { return strings.Replace(s, "kind: ClusterServiceVersion", "kind: Deployment", 1) }, nil},
		{"missing name", func(s string) string {
			return strings.Replace(s, "  name: operator-core.v0.1.0-alpha.1", "  name: \"\"", 1)
		}, nil},
		{"bad alm-examples", func(s string) string { return strings.Replace(s, "alm-examples: '[{", "alm-examples: 'not-json", 1) }, nil},
		{"containerImage no digest", func(s string) string {
			i := strings.Index(s, "containerImage:")
			j := strings.Index(s[i:], "\n")
			return s[:i] + "containerImage: registry.local/platform/operator-core:v1" + s[i+j:]
		}, nil},
		{"license annotation missing", func(s string) string {
			return strings.Replace(s, "monitoring.platform.io/license: Apache-2.0", "monitoring.platform.io/license: MIT", 1)
		}, nil},
		{"version not semver", func(s string) string { return strings.Replace(s, "  version: 0.1.0-alpha.1", "  version: latest", 1) }, nil},
		{"version mismatch option", func(s string) string { return s }, func(o *olm.Options) { o.Version = "9.9.9" }},
		{"license name wrong", func(s string) string {
			return strings.Replace(s, "  license:\n    name: Apache-2.0", "  license:\n    name: GPL-3.0", 1)
		}, nil},
		{"missing replaces", func(s string) string {
			return strings.Replace(s, "  replaces: operator-core.v0.0.9-alpha.1", "  replaces: \"\"", 1)
		}, nil},
		{"missing displayName", func(s string) string {
			return strings.Replace(s, "  displayName: Monitoring Platform Operator Core", "  displayName: \"\"", 1)
		}, nil},
		{"wrong install strategy", func(s string) string { return strings.Replace(s, "    strategy: deployment", "    strategy: helm", 1) }, nil},
		{"no deployments", func(s string) string {
			i := strings.Index(s, "      deployments:")
			rest := s[i:]
			nl := strings.Index(rest, "\n")
			return s[:i] + "      deployments: []" + s[i+nl:]
		}, nil},
		{"container image unpinned", func(s string) string {
			return strings.Replace(s, "image: registry.local/platform/operator-core@sha256:", "image: registry.local/platform/operator-core:latest #", 1)
		}, nil},
		{"container privileged", func(s string) string {
			return strings.Replace(s, "readOnlyRootFilesystem: true", "readOnlyRootFilesystem: true\n                      privileged: true", 1)
		}, nil},
		{"missing owned crds", func(s string) string {
			i := strings.Index(s, "  customresourcedefinitions:")
			if i < 0 {
				return s
			}
			return s[:i] + "  customresourcedefinitions:\n    owned: []\n"
		}, nil},
		{"unknown owned crd", func(s string) string {
			return strings.Replace(s, "operatorconfigs.monitoring.platform.io", "nonexistent.monitoring.platform.io", 1)
		}, nil},
		{"missing prerequisites file", func(s string) string { return s }, func(o *olm.Options) { o.OLMDir = "" }},
		{"wrong package", func(s string) string { return s }, func(o *olm.Options) { o.PackageName = "other" }},
		{"missing bundle metadata", func(s string) string { return s }, func(o *olm.Options) { o.BundleMetadataPath = "/nonexistent/annotations.yaml" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			olmDir, crdDir := setupOLM(t)
			csvPath := filepath.Join(olmDir, "csv.yaml")
			raw, err := os.ReadFile(csvPath)
			if err != nil {
				t.Fatal(err)
			}
			testsupport.WriteFile(t, csvPath, []byte(tc.mutate(string(raw))))
			opts := olm.Options{OLMDir: olmDir, CRDDir: crdDir}
			if tc.opts != nil {
				tc.opts(&opts)
			}
			if tc.name == "missing prerequisites file" {
				opts.OLMDir = olmDir
				_ = os.Remove(filepath.Join(olmDir, "prerequisites.yaml"))
			}
			if _, err := olm.Validate(opts); err == nil {
				t.Fatalf("expected validation failure for %s", tc.name)
			}
		})
	}
	// Missing csv file.
	olmDir, crdDir := setupOLM(t)
	_ = os.Remove(filepath.Join(olmDir, "csv.yaml"))
	if _, err := olm.Validate(olm.Options{OLMDir: olmDir, CRDDir: crdDir}); err == nil {
		t.Fatal("missing csv should fail")
	}
}

func TestStageBundleAndScorecard(t *testing.T) {
	root := repoRoot(t)
	opts := olm.Options{OLMDir: filepath.Join(root, "config", "olm"), CRDDir: filepath.Join(root, "config", "crd", "bases")}
	dest := filepath.Join(t.TempDir(), "bundle")
	if err := olm.StageBundle(opts, dest); err != nil {
		t.Fatalf("stage bundle: %v", err)
	}
	for _, rel := range []string{"metadata/annotations.yaml"} {
		if _, err := os.Stat(filepath.Join(dest, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("staged bundle missing %s: %v", rel, err)
		}
	}
	entries, err := os.ReadDir(filepath.Join(dest, "manifests"))
	if err != nil || len(entries) < 2 {
		t.Fatalf("staged manifests = %d, %v", len(entries), err)
	}

	// Stub scorecard binary: pass.
	dir := t.TempDir()
	pass := filepath.Join(dir, "fake-scorecard")
	testsupport.WriteFile(t, pass, []byte("#!/bin/sh\necho scorecard-ok\nexit 0\n"))
	if err := os.Chmod(pass, 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := olm.RunScorecard(pass, dest)
	if err != nil || res.Status != "passed" {
		t.Fatalf("scorecard pass stub: %+v, %v", res, err)
	}
	fail := filepath.Join(dir, "fake-scorecard-fail")
	testsupport.WriteFile(t, fail, []byte("#!/bin/sh\necho scorecard-failed >&2\nexit 1\n"))
	_ = os.Chmod(fail, 0o755)
	res, err = olm.RunScorecard(fail, dest)
	if err == nil || res.Status != "failed" {
		t.Fatalf("scorecard fail stub: %+v, %v", res, err)
	}
	skipped, err := olm.RunScorecard(filepath.Join(dir, "does-not-exist"), dest)
	if err != nil || skipped.Status != "skipped" {
		t.Fatalf("scorecard missing binary: %+v, %v", skipped, err)
	}
	// StageBundle validation failure propagates.
	if err := olm.StageBundle(olm.Options{OLMDir: "/nonexistent", CRDDir: "/nonexistent"}, filepath.Join(dir, "x")); err == nil {
		t.Fatal("StageBundle should fail for invalid source")
	}
}
