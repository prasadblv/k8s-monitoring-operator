package gates_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"monitoring.platform.io/distribution/internal/gates"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func validScanReportJSON(findings string) string {
	if findings == "" {
		findings = "[]"
	}
	return `{"image":"operator-core@sha256:1111111111111111111111111111111111111111111111111111111111111111","source":"trivy","scannedAt":"2027-01-01T00:00:00Z","findings":` + findings + `}`
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	raw, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func fixtureRoot(t *testing.T) string {
	t.Helper()
	root := repoRoot(t)
	dest := t.TempDir()
	if err := os.CopyFS(filepath.Join(dest, "config"), os.DirFS(filepath.Join(root, "config"))); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(dest, "docs"), os.DirFS(filepath.Join(root, "docs"))); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(dest, "release-policy"), os.DirFS(filepath.Join(root, "release-policy"))); err != nil {
		t.Fatal(err)
	}
	copyFile(t, filepath.Join(root, "SECURITY.md"), filepath.Join(dest, "SECURITY.md"))
	copyFile(t, filepath.Join(root, "platform", "operator", "go.mod"), filepath.Join(dest, "platform", "operator", "go.mod"))
	copyFile(t, filepath.Join(root, "platform", "operator", "Dockerfile"), filepath.Join(dest, "platform", "operator", "Dockerfile"))
	return dest
}

func TestRunRepoPRGatesPass(t *testing.T) {
	res, err := gates.Run(repoRoot(t), "pr", gates.Overrides{Now: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	if res.Blocked() || !res.Passed {
		t.Fatalf("repo PR gates should pass: %+v", res.Gates)
	}
	byName := map[string]gates.GateResult{}
	for _, g := range res.Gates {
		byName[g.Name] = g
	}
	for _, name := range []string{"secret-scan", "license", "hardening", "no-latest", "olm", "docs"} {
		if byName[name].Status != "passed" {
			t.Fatalf("gate %s status = %s (%s)", name, byName[name].Status, byName[name].Message)
		}
	}
	if byName["image-scan"].Status != "skipped" {
		t.Fatalf("image-scan should be skipped without report, got %+v", byName["image-scan"])
	}
}

func TestSeededGateFailuresBlockRelease(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	type seed struct {
		name     string
		mode     string
		mutate   func(t *testing.T, root string) gates.Overrides
		failGate string
	}
	cases := []seed{
		{"secret", "pr", func(t *testing.T, root string) gates.Overrides {
			copyFileContent(t, filepath.Join(root, "config", "leaked.yaml"), "api_key: \"AKIAABCDEFGHIJKLMNOP\"\n")
			return gates.Overrides{Now: now}
		}, "secret-scan"},
		{"license", "pr", func(t *testing.T, root string) gates.Overrides {
			p := filepath.Join(root, "image-contents.json")
			copyFileContent(t, p, `{"entries":[{"name":"grafana","license":"AGPL-3.0-only"}]}`)
			return gates.Overrides{Now: now, ImageContents: p}
		}, "license"},
		{"image", "release", func(t *testing.T, root string) gates.Overrides {
			p := filepath.Join(root, "scan.json")
			copyFileContent(t, p, validScanReportJSON(`[{"id":"CVE-1","severity":"HIGH","package":"x"}]`))
			return gates.Overrides{Now: now, SBOMFiles: []string{writeValidSBOM(t, root)}, ScanReport: p}
		}, "image-scan"},
		{"image-wrong-schema", "release", func(t *testing.T, root string) gates.Overrides {
			p := filepath.Join(root, "scan-raw-trivy.json")
			copyFileContent(t, p, `{"SchemaVersion":2,"Results":[{"Vulnerabilities":[{"VulnerabilityID":"CVE-RAW-1","Severity":"CRITICAL","PkgName":"x"}]}]}`)
			return gates.Overrides{Now: now, SBOMFiles: []string{writeValidSBOM(t, root)}, ScanReport: p}
		}, "image-scan"},
		{"olm", "pr", func(t *testing.T, root string) gates.Overrides {
			p := filepath.Join(root, "config", "olm", "csv.yaml")
			raw, _ := os.ReadFile(p)
			copyFileContent(t, p, strings.Replace(string(raw), "  version: 0.1.0-alpha.1", "  version: latest", 1))
			return gates.Overrides{Now: now}
		}, "olm"},
		{"sbom", "release", func(t *testing.T, root string) gates.Overrides {
			p := filepath.Join(root, "bad-sbom.json")
			copyFileContent(t, p, "{}")
			return gates.Overrides{Now: now, SBOMFiles: []string{p}}
		}, "sbom"},
		{"release-missing-sbom", "release", func(t *testing.T, root string) gates.Overrides {
			return gates.Overrides{Now: now}
		}, "sbom"},
		{"hardening", "pr", func(t *testing.T, root string) gates.Overrides {
			p := filepath.Join(root, "config", "manager", "manager.yaml")
			raw, _ := os.ReadFile(p)
			copyFileContent(t, p, strings.Replace(string(raw), "readOnlyRootFilesystem: true", "readOnlyRootFilesystem: false", 1))
			return gates.Overrides{Now: now}
		}, "hardening"},
		{"no-latest", "pr", func(t *testing.T, root string) gates.Overrides {
			copyFileContent(t, filepath.Join(root, "config", "extra.yaml"), "image: nginx:latest\n")
			return gates.Overrides{Now: now}
		}, "no-latest"},
		{"cve", "release", func(t *testing.T, root string) gates.Overrides {
			p := filepath.Join(root, "cve.json")
			copyFileContent(t, p, `{"findings":[{"id":"CVE-9","severity":"CRITICAL","openedAt":"2026-12-01T00:00:00Z","status":"open"}]}`)
			return gates.Overrides{Now: now, SBOMFiles: []string{writeValidSBOM(t, root)}, CVEFindingsFile: p}
		}, "cve-patch-response"},
		{"docs", "pr", func(t *testing.T, root string) gates.Overrides {
			if err := os.Remove(filepath.Join(root, "SECURITY.md")); err != nil {
				t.Fatal(err)
			}
			return gates.Overrides{Now: now}
		}, "docs"},
		{"bundle", "pr", func(t *testing.T, root string) gates.Overrides {
			return gates.Overrides{Now: now, BundleDir: t.TempDir()}
		}, "bundle"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := fixtureRoot(t)
			ov := tc.mutate(t, root)
			res, err := gates.Run(root, tc.mode, ov)
			if err != nil {
				t.Fatal(err)
			}
			if !res.Blocked() || res.Passed {
				t.Fatalf("pipeline should be blocked for seeded %s: %+v", tc.name, res.Gates)
			}
			found := false
			for _, g := range res.Gates {
				if g.Name == tc.failGate && g.Status == "failed" && g.Blocking {
					found = true
				}
			}
			if !found {
				t.Fatalf("expected gate %s failed for seeded %s: %+v", tc.failGate, tc.name, res.Gates)
			}
		})
	}
}

func copyFileContent(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeValidSBOM(t *testing.T, root string) string {
	t.Helper()
	p := filepath.Join(root, "sbom.json")
	copyFileContent(t, p, `{
  "bomFormat": "CycloneDX",
  "specVersion": "1.5",
  "version": 1,
  "metadata": {
    "timestamp": "2027-01-01T00:00:00Z",
    "tools": [{"vendor":"monitoring-platform","name":"distctl","version":"1.0.0"}],
    "component": {
      "type": "container",
      "bom-ref": "operator-core-image",
      "name": "operator-core",
      "version": "0.1.0-alpha.1",
      "hashes": [{"alg":"SHA-256","content":"1111111111111111111111111111111111111111111111111111111111111111"}],
      "licenses": [{"license":{"id":"Apache-2.0"}}],
      "properties": [
        {"name":"oci:repository","value":"registry.local/platform/operator-core"},
        {"name":"oci:indexDigest","value":"sha256:1111111111111111111111111111111111111111111111111111111111111111"},
        {"name":"oci:platformDigest:linux/amd64","value":"sha256:2222222222222222222222222222222222222222222222222222222222222222"},
        {"name":"oci:platformDigest:linux/arm64","value":"sha256:3333333333333333333333333333333333333333333333333333333333333333"}
      ]
    }
  },
  "components": [
    {"type":"application","bom-ref":"operator-core-chart","name":"operator-core-chart","version":"0.1.0-alpha.1","licenses":[{"license":{"id":"Apache-2.0"}}],"properties":[{"name":"artifact:kind","value":"helm-chart"}]},
    {"type":"file","bom-ref":"crd-manifests","name":"crd-manifests","version":"0.1.0-alpha.1","licenses":[{"license":{"id":"Apache-2.0"}}],"properties":[{"name":"artifact:kind","value":"kubernetes-manifests"}]}
  ]
}`)
	return p
}

func TestReleaseGatesFailClosedWhenMandatoryInputsMissing(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name     string
		mutate   func(t *testing.T, root string) gates.Overrides
		failGate string
	}{
		{"missing image scan report", func(t *testing.T, root string) gates.Overrides {
			return gates.Overrides{Now: now, SBOMFiles: []string{writeValidSBOM(t, root)}}
		}, "image-scan"},
		{"missing cve findings", func(t *testing.T, root string) gates.Overrides {
			p := filepath.Join(root, "scan-clean.json")
			copyFileContent(t, p, validScanReportJSON("[]"))
			return gates.Overrides{Now: now, SBOMFiles: []string{writeValidSBOM(t, root)}, ScanReport: p}
		}, "cve-patch-response"},
		{"missing bundle dir", func(t *testing.T, root string) gates.Overrides {
			scan := filepath.Join(root, "scan-clean.json")
			copyFileContent(t, scan, validScanReportJSON("[]"))
			cveFile := filepath.Join(root, "cve-clean.json")
			copyFileContent(t, cveFile, `{"findings":[]}`)
			return gates.Overrides{Now: now, SBOMFiles: []string{writeValidSBOM(t, root)}, ScanReport: scan, CVEFindingsFile: cveFile}
		}, "bundle"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := fixtureRoot(t)
			res, err := gates.Run(root, "release", tc.mutate(t, root))
			if err != nil {
				t.Fatal(err)
			}
			if !res.Blocked() || res.Passed {
				t.Fatalf("release gates must block when %s: %+v", tc.name, res.Gates)
			}
			var found *gates.GateResult
			for i := range res.Gates {
				if res.Gates[i].Name == tc.failGate {
					found = &res.Gates[i]
				}
			}
			if found == nil {
				t.Fatalf("gate %s not present: %+v", tc.failGate, res.Gates)
			}
			if found.Status != "failed" {
				t.Fatalf("release mode gate %s must be failed (not skipped) when its mandatory input is missing, got %+v", tc.failGate, *found)
			}
			if !found.Blocking {
				t.Fatalf("gate %s must be blocking: %+v", tc.failGate, *found)
			}
		})
	}
}

func TestResultBlockedNeverPassesReleaseWithSkippedGate(t *testing.T) {
	res := gates.Result{Mode: "release", Gates: []gates.GateResult{{Name: "image-scan", Status: "skipped", Blocking: true}}}
	if !res.Blocked() {
		t.Fatal("release result with a skipped mandatory gate must be blocked")
	}
	pr := gates.Result{Mode: "pr", Gates: []gates.GateResult{{Name: "image-scan", Status: "skipped", Blocking: true}}}
	if pr.Blocked() {
		t.Fatal("pr result with a skipped optional gate may pass")
	}
	nonBlocking := gates.Result{Mode: "release", Gates: []gates.GateResult{{Name: "optional", Status: "skipped", Blocking: false}}}
	if nonBlocking.Blocked() {
		t.Fatal("non-blocking skipped gate must not block")
	}
}

func TestSecretScanScansByContentNotExtension(t *testing.T) {
	dir := t.TempDir()
	if findings, err := gates.SecretScan(dir); err != nil || len(findings) != 0 {
		t.Fatalf("empty dir: %v %v", findings, err)
	}
	for name, content := range map[string]string{
		"keys/server.key":           "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n",
		"deploy/creds.env":          "DB_PASSWORD=\"supersecretvalue\"\n",
		"infra/vars.tf":             "password = \"terraformsecretvalue\"\n",
		"config/settings.toml":      "api_key = 'abcdefgh12345678'\n",
		"credentials/aws_creds.txt": "AKIAABCDEFGHIJKLMNOP\n",
		"extensions/no-extension":   "secret: \"anothersecretvalue\"\n",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		copyFileContent(t, p, content)
		if findings, err := gates.SecretScan(dir); err != nil || len(findings) == 0 {
			t.Fatalf("secret in %s not detected: %v %v", name, findings, err)
		}
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	// Binary artifacts and explicit test fixtures are skipped.
	copyFileContent(t, filepath.Join(dir, "blob.bin"), "\x00\x01AKIAABCDEFGHIJKLMNOP")
	if findings, err := gates.SecretScan(dir); err != nil || len(findings) != 0 {
		t.Fatalf("binary content should be skipped: %v %v", findings, err)
	}
	copyFileContent(t, filepath.Join(dir, "testdata", "fixture.pem"), "-----BEGIN PRIVATE KEY-----\nAAAA\n")
	if findings, err := gates.SecretScan(dir); err != nil || len(findings) != 0 {
		t.Fatalf("testdata fixture dir should be skipped: %v %v", findings, err)
	}
}

func TestRunImageScanReportRejectsWrongSchema(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		body string
	}{
		{"empty object", `{}`},
		{"raw trivy critical", `{"SchemaVersion":2,"Results":[{"Target":"distroless","Vulnerabilities":[{"VulnerabilityID":"CVE-2026-9999","Severity":"CRITICAL","PkgName":"libbad","InstalledVersion":"1.0"}]}]}`},
		{"raw grype critical", `{"matches":[{"vulnerability":{"id":"CVE-2026-9999","severity":"Critical"},"artifact":{"name":"libbad","version":"1.0"}}]}`},
		{"missing findings", `{"image":"operator-core","source":"trivy","scannedAt":"2027-01-01T00:00:00Z"}`},
		{"findings null", `{"image":"operator-core","source":"trivy","scannedAt":"2027-01-01T00:00:00Z","findings":null}`},
		{"findings object", `{"image":"operator-core","source":"trivy","scannedAt":"2027-01-01T00:00:00Z","findings":{}}`},
		{"missing metadata", `{"findings":[]}`},
		{"missing image", `{"image":"","source":"trivy","scannedAt":"2027-01-01T00:00:00Z","findings":[]}`},
		{"unknown source", `{"image":"operator-core","source":"manual","scannedAt":"2027-01-01T00:00:00Z","findings":[]}`},
		{"invalid scannedAt", `{"image":"operator-core","source":"trivy","scannedAt":"yesterday","findings":[]}`},
		{"unrecognised severity", `{"image":"operator-core","source":"trivy","scannedAt":"2027-01-01T00:00:00Z","findings":[{"id":"CVE-1","severity":"SUPERBAD","package":"x"}]}`},
		{"missing finding id", `{"image":"operator-core","source":"trivy","scannedAt":"2027-01-01T00:00:00Z","findings":[{"severity":"LOW","package":"x"}]}`},
		{"missing finding package", `{"image":"operator-core","source":"trivy","scannedAt":"2027-01-01T00:00:00Z","findings":[{"id":"CVE-1","severity":"LOW"}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "-")+".json")
			copyFileContent(t, p, tc.body)
			blocked, err := gates.RunImageScanReport(p)
			if err == nil {
				t.Fatalf("wrong-schema report must be rejected, got blocked=%v", blocked)
			}
			if len(blocked) != 0 {
				t.Fatalf("rejected report must not produce findings: %v", blocked)
			}
		})
	}
}

func TestRunImageScanReportAndSecretScan(t *testing.T) {
	dir := t.TempDir()
	clean := filepath.Join(dir, "clean.json")
	copyFileContent(t, clean, validScanReportJSON(`[{"id":"CVE-1","severity":"LOW","package":"x"}]`))
	if blocked, err := gates.RunImageScanReport(clean); err != nil || len(blocked) != 0 {
		t.Fatalf("clean report blocked: %v %v", blocked, err)
	}
	high := filepath.Join(dir, "high.json")
	copyFileContent(t, high, validScanReportJSON(`[{"id":"CVE-1","severity":"HIGH","package":"x"},{"id":"CVE-2","severity":"critical","package":"y"}]`))
	if blocked, err := gates.RunImageScanReport(high); err != nil || len(blocked) != 2 {
		t.Fatalf("high report should block 2: %v %v", blocked, err)
	}
	// A normalised report with an empty findings array is valid and clean.
	empty := filepath.Join(dir, "empty-findings.json")
	copyFileContent(t, empty, validScanReportJSON(""))
	if blocked, err := gates.RunImageScanReport(empty); err != nil || len(blocked) != 0 {
		t.Fatalf("clean empty-findings report blocked: %v %v", blocked, err)
	}
	if _, err := gates.RunImageScanReport(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("missing report should error")
	}
	bad := filepath.Join(dir, "bad.json")
	copyFileContent(t, bad, "{")
	if _, err := gates.RunImageScanReport(bad); err == nil {
		t.Fatal("bad JSON report should error")
	}
	// Secret scan clean dir vs finding.
	cleanDir := filepath.Join(dir, "repo-clean")
	copyFileContent(t, filepath.Join(cleanDir, "a.yaml"), "name: ok\n")
	if findings, err := gates.SecretScan(cleanDir); err != nil || len(findings) != 0 {
		t.Fatalf("clean secret scan: %v %v", findings, err)
	}
	copyFileContent(t, filepath.Join(cleanDir, "leak.yaml"), "password: \"supersecret123\"\n")
	if findings, err := gates.SecretScan(cleanDir); err != nil || len(findings) == 0 {
		t.Fatalf("expected secret finding: %v %v", findings, err)
	}
	// ChartVersion helper.
	if v := gates.ChartVersion(repoRoot(t)); v != "0.1.0-alpha.1" {
		t.Fatalf("ChartVersion = %q", v)
	}
	if v := gates.ChartVersion(t.TempDir()); v != "" {
		t.Fatalf("ChartVersion missing = %q", v)
	}
}
