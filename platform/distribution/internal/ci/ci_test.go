package ci_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"monitoring.platform.io/distribution/internal/yamlutil"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestWorkflowAndConfigYAMLParse(t *testing.T) {
	root := repoRoot(t)
	// Workflow files parse and carry required pipeline stages.
	pr := readFile(t, filepath.Join(root, ".gitea", "workflows", "pr-validation.yml"))
	if _, err := yamlutil.ParseDocs([]byte(pr)); err != nil {
		t.Fatalf("pr workflow yaml: %v", err)
	}
	for _, want := range []string{
		"secret-scan", "package-lint", "package-test", "package-sbom", "package-license",
		"LICENSE_SBOM", "image-scan", "package-olm", "package-build-dryrun",
		"package-test-offline", "SECURITY.md", "cve-check",
		"--image operator-core:pr", "--report-out", "--cve-findings-out", "--require-scanner",
	} {
		if !strings.Contains(strings.ToLower(pr), strings.ToLower(want)) {
			t.Fatalf("PR workflow missing %q", want)
		}
	}
	if strings.Contains(pr, "testdata/cve-findings.json") {
		t.Fatal("PR workflow must not feed the committed unit-test CVE fixture into the gate")
	}

	rel := readFile(t, filepath.Join(root, ".gitea", "workflows", "release.yml"))
	if _, err := yamlutil.ParseDocs([]byte(rel)); err != nil {
		t.Fatalf("release workflow yaml: %v", err)
	}
	for _, want := range []string{
		"ci-release.sh tag-verify", "ci-release.sh build", "ci-release.sh sbom-sign",
		"ci-release.sh scan", "ci-release.sh vuln-db", "ci-release.sh bundle",
		"ci-release.sh manifest", "ci-release.sh gates", "ci-release.sh publish",
		"ci-release.sh post-release", "upload-artifact", "download-artifact",
	} {
		if !strings.Contains(rel, want) {
			t.Fatalf("release workflow missing %q", want)
		}
	}
	if strings.Contains(rel, "--dry-run") {
		t.Fatal("release workflow must publish for real (no --dry-run)")
	}

	// Scheduled refresh workflow: inputs must be bound from repository
	// variables (vars.*) with documented defaults, and each job must invoke
	// the scheduled-refresh.sh entrypoint with the right schedule.
	ref := readFile(t, filepath.Join(root, ".gitea", "workflows", "scheduled-refresh.yml"))
	refDocs, err := yamlutil.ParseDocs([]byte(ref))
	if err != nil || len(refDocs) != 1 {
		t.Fatalf("scheduled refresh workflow yaml: %v docs=%d", err, len(refDocs))
	}
	for _, want := range []string{"cron", "scheduled-refresh.sh", "security", "general", "U15 Release", "vars.BUNDLE_DIR", "vars.VULN_DB_MIRROR"} {
		if !strings.Contains(ref, want) {
			t.Fatalf("scheduled refresh workflow missing %q", want)
		}
	}
	topEnv := yamlutil.Map(refDocs[0], "env")
	for _, key := range []string{"DEFAULT_BUNDLE_DIR", "DEFAULT_VULN_DB_MIRROR"} {
		v := yamlutil.String(topEnv, key)
		if v == "" || !strings.HasPrefix(v, "/") {
			t.Fatalf("scheduled refresh workflow env %s must be an absolute default path, got %q", key, v)
		}
	}
	jobs := yamlutil.Map(refDocs[0], "jobs")
	for _, jc := range []struct{ job, schedule string }{
		{"security-refresh", "security"},
		{"general-refresh", "general"},
	} {
		job := yamlutil.Map(jobs, jc.job)
		if job == nil {
			t.Fatalf("scheduled refresh workflow missing job %s", jc.job)
		}
		foundRun := false
		for _, rawStep := range yamlutil.Slice(job, "steps") {
			step, _ := rawStep.(map[string]interface{})
			run := yamlutil.String(step, "run")
			if !strings.Contains(run, "scheduled-refresh.sh") {
				continue
			}
			foundRun = true
			if !strings.Contains(run, "--schedule "+jc.schedule) {
				t.Fatalf("job %s run does not pass --schedule %s: %q", jc.job, jc.schedule, run)
			}
			stepEnv := yamlutil.Map(step, "env")
			if got := yamlutil.String(stepEnv, "BUNDLE_DIR"); got != "${{ vars.BUNDLE_DIR }}" {
				t.Fatalf("job %s must bind BUNDLE_DIR from vars.BUNDLE_DIR, got %q", jc.job, got)
			}
			if got := yamlutil.String(stepEnv, "VULN_DB_MIRROR"); got != "${{ vars.VULN_DB_MIRROR }}" {
				t.Fatalf("job %s must bind VULN_DB_MIRROR from vars.VULN_DB_MIRROR, got %q", jc.job, got)
			}
			if got := yamlutil.String(stepEnv, "RELEASE_SIGNING_KEY_FILE"); !strings.Contains(got, "secrets.RELEASE_ARTIFACT_SIGNING_KEY_FILE") {
				t.Fatalf("job %s must bind RELEASE_SIGNING_KEY_FILE from the CI secret, got %q", jc.job, got)
			}
			if got := yamlutil.String(stepEnv, "REFRESH_SCHEDULE"); got != jc.schedule {
				t.Fatalf("job %s REFRESH_SCHEDULE = %q, want %q", jc.job, got, jc.schedule)
			}
		}
		if !foundRun {
			t.Fatalf("job %s does not invoke scheduled-refresh.sh", jc.job)
		}
	}

	// GitLab CI template.
	gitlab := readFile(t, filepath.Join(root, ".gitlab-ci.yml"))
	if _, err := yamlutil.ParseDocs([]byte(gitlab)); err != nil {
		t.Fatalf("gitlab ci yaml: %v", err)
	}
	for _, want := range []string{
		"secret-scan", "license-gate", "LICENSE_SBOM", "image-scan", "olm-validation",
		"sbom-sign-dryrun", "airgap-offline-validation", "docs-checks", "release",
		"ci-release.sh all", "--require-scanner", "--report-out", "--cve-findings-out",
		"refresh-security", "refresh-general", "scheduled-refresh.sh",
		"DEFAULT_BUNDLE_DIR", "DEFAULT_VULN_DB_MIRROR",
	} {
		if !strings.Contains(gitlab, want) {
			t.Fatalf("gitlab ci missing %q", want)
		}
	}
	if strings.Contains(gitlab, "testdata/cve-findings.json") {
		t.Fatal("GitLab CI must not feed the committed unit-test CVE fixture into the gate")
	}
	if !strings.Contains(readFile(t, filepath.Join(root, "platform", "distribution", "scripts", "ci-release.sh")), "publish.sh") {
		t.Fatal("ci-release.sh must invoke publish.sh for the real publish stage")
	}

	// Every packaging script referenced by any workflow/ci-release must exist.
	scriptRe := regexp.MustCompile(`platform/distribution/scripts/[a-z0-9-]+\.sh`)
	for _, content := range []string{pr, rel, ref, gitlab, readFile(t, filepath.Join(root, "platform", "distribution", "scripts", "ci-release.sh"))} {
		for _, ref := range scriptRe.FindAllString(content, -1) {
			if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(ref))); err != nil {
				t.Fatalf("workflow references missing script %s", ref)
			}
		}
	}
}

func TestAllConfigYAMLAndJSONParse(t *testing.T) {
	root := repoRoot(t)
	dirs := []string{"config", "release-policy"}
	count := 0
	for _, dir := range dirs {
		err := filepath.WalkDir(filepath.Join(root, dir), func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "templates" {
					// Helm templates are Go templates, not standalone YAML.
					return filepath.SkipDir
				}
				return nil
			}
			ext := strings.ToLower(filepath.Ext(p))
			if ext == ".yaml" || ext == ".yml" {
				if _, err := yamlutil.ParseFile(p); err != nil {
					t.Errorf("parse %s: %v", p, err)
				}
				count++
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if count < 20 {
		t.Fatalf("expected config yaml files to be parsed, got %d", count)
	}
	// JSON docs parse.
	for _, rel := range []string{"docs/traceability.json", "platform/distribution/testdata/cve-findings.json"} {
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if !json.Valid(raw) {
			t.Fatalf("%s is not valid JSON", rel)
		}
	}
	// Trust anchor validates.
	trustRaw, err := os.ReadFile(filepath.Join(root, "release-policy", "trusted-signers.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	docs, err := yamlutil.ParseDocs(trustRaw)
	if err != nil || len(docs) != 1 {
		t.Fatalf("trust anchor parse: %v docs=%d", err, len(docs))
	}
}
