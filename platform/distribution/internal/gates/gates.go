// Package gates runs the packaging pipeline gates (PR and release dry-run) and
// reports blocking failures with deterministic ordering.
package gates

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"monitoring.platform.io/distribution/internal/bundle"
	"monitoring.platform.io/distribution/internal/cve"
	"monitoring.platform.io/distribution/internal/docscheck"
	"monitoring.platform.io/distribution/internal/hardening"
	"monitoring.platform.io/distribution/internal/license"
	"monitoring.platform.io/distribution/internal/olm"
	"monitoring.platform.io/distribution/internal/sbom"
	"monitoring.platform.io/distribution/internal/yamlutil"
)

// GateResult is one gate outcome.
type GateResult struct {
	Name     string `json:"name"`
	Status   string `json:"status"` // passed | failed | skipped
	Blocking bool   `json:"blocking"`
	Message  string `json:"message,omitempty"`
}

// Overrides lets tests and release jobs point gates at built artifacts.
type Overrides struct {
	SBOMFiles       []string
	LicenseSBOMs    []string
	ImageContents   string
	ScanReport      string
	CVEFindingsFile string
	BundleDir       string
	TrustAnchorPath string
	HardeningExtra  []string
	NoLatestExtra   []string
	Now             time.Time
}

// Result is the pipeline result.
type Result struct {
	Mode   string       `json:"mode"`
	Gates  []GateResult `json:"gates"`
	Passed bool         `json:"passed"`
}

// Blocked reports whether any blocking gate failed. In release mode a
// blocking gate that was not evaluated ("skipped") also blocks: a release can
// never be reported as passed while a mandatory gate was skipped.
func (r Result) Blocked() bool {
	for _, g := range r.Gates {
		if !g.Blocking {
			continue
		}
		switch g.Status {
		case "failed":
			return true
		case "skipped":
			if r.Mode == "release" {
				return true
			}
		}
	}
	return false
}

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
}

// secretAssignmentRe matches quoted credential assignments with a literal
// value (environment indirections such as token="${VAR}" are not secrets).
var secretAssignmentRe = regexp.MustCompile(`(?i)(?:password|passwd|secret|api[_-]?key|token)\s*[:=]\s*["']([^"']{8,})["']`)

var binaryExtensions = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".ico": true,
	".zip": true, ".gz": true, ".tgz": true, ".tar": true, ".bin": true,
	".exe": true, ".so": true, ".dylib": true, ".pdf": true, ".woff": true,
	".woff2": true, ".ttf": true, ".db": true, ".sqlite": true, ".sig": true,
}

// SecretScan scans all repository text files regardless of extension for
// obvious committed secrets (cloud keys, private-key markers and quoted
// credential assignments). Known binary/generated artifacts and explicit test
// fixtures (testdata directories and *_test.go files) are skipped.
func SecretScan(root string) ([]string, error) {
	var findings []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			name := d.Name()
			switch name {
			case ".git", ".aidlc", "node_modules", "stage-u15", "dist", "bin", "testdata":
				return filepath.SkipDir
			}
			for _, prefix := range []string{".verify.", ".offline-test.", ".scan.", ".wf-dryrun.", ".publish.", ".defects.", ".olm-bundle-"} {
				if strings.HasPrefix(name, prefix) {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		base := d.Name()
		// Test files and explicit test fixture directories are excluded as
		// test fixtures; everything else is scanned by content, not by a
		// narrow extension allowlist, so .pem/.key/.env/.toml/.tf files cannot
		// bypass the gate.
		if strings.HasSuffix(base, "_test.go") {
			return nil
		}
		if binaryExtensions[strings.ToLower(filepath.Ext(base))] {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if len(raw) > 2*1024*1024 {
			return nil
		}
		head := raw
		if len(head) > 8192 {
			head = head[:8192]
		}
		if bytes.IndexByte(head, 0) >= 0 {
			return nil
		}
		text := string(raw)
		matched := false
		for _, re := range secretPatterns {
			if loc := re.FindString(text); loc != "" {
				// Avoid self-matching documentation about the pattern.
				if strings.Contains(loc, "PRIVATE KEY-----") && strings.Contains(rel, "docs/") {
					continue
				}
				findings = append(findings, fmt.Sprintf("secret pattern %q matched in %s", re.String(), rel))
				matched = true
				break
			}
		}
		if matched {
			return nil
		}
		for _, m := range secretAssignmentRe.FindAllStringSubmatch(text, -1) {
			if strings.Contains(m[1], "$") {
				continue
			}
			findings = append(findings, fmt.Sprintf("secret pattern %q matched in %s", secretAssignmentRe.String(), rel))
			break
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return findings, nil
}

func rel(root, p string) string {
	if filepath.IsAbs(p) || p == "" {
		return p
	}
	return filepath.Join(root, p)
}

type scanReportFinding struct {
	ID       string `json:"id"`
	Severity string `json:"severity"`
	Package  string `json:"package"`
}

type normalisedScanReport struct {
	Image     string              `json:"image"`
	Source    string              `json:"source"`
	ScannedAt string              `json:"scannedAt"`
	Findings  []scanReportFinding `json:"findings"`
}

var allowedScanSources = map[string]bool{
	"trivy": true, "grype": true, "trivy+grype": true,
}

var allowedScanSeverities = map[string]bool{
	"CRITICAL": true, "HIGH": true, "MEDIUM": true, "LOW": true,
	"UNKNOWN": true, "NEGLIGIBLE": true, "INFO": true,
}

// decodeImageScanReport parses and validates a normalised image scan report.
// Any other JSON document (including raw trivy/grype scanner output and empty
// objects) is rejected: a wrong-schema report must fail the gate closed, never
// be treated as a clean scan.
func decodeImageScanReport(raw []byte) (normalisedScanReport, error) {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return normalisedScanReport{}, fmt.Errorf("parse image scan report: %w", err)
	}
	if probe == nil {
		return normalisedScanReport{}, fmt.Errorf("invalid image scan report: expected a JSON object")
	}
	for _, rawKey := range []string{"SchemaVersion", "Results", "matches"} {
		if _, ok := probe[rawKey]; ok {
			return normalisedScanReport{}, fmt.Errorf("invalid image scan report: raw scanner output (%s present); normalise with distctl image-scan --trivy-json/--grype-json", rawKey)
		}
	}
	findingsRaw, ok := probe["findings"]
	if !ok {
		return normalisedScanReport{}, fmt.Errorf("invalid image scan report: missing findings array")
	}
	trimmed := bytes.TrimSpace(findingsRaw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return normalisedScanReport{}, fmt.Errorf("invalid image scan report: findings must be a JSON array")
	}
	var doc normalisedScanReport
	if err := json.Unmarshal(raw, &doc); err != nil {
		return normalisedScanReport{}, fmt.Errorf("parse image scan report: %w", err)
	}
	if strings.TrimSpace(doc.Image) == "" {
		return normalisedScanReport{}, fmt.Errorf("invalid image scan report: missing image metadata")
	}
	source := strings.ToLower(strings.TrimSpace(doc.Source))
	if !allowedScanSources[source] {
		return normalisedScanReport{}, fmt.Errorf("invalid image scan report: unknown source %q (want trivy, grype or trivy+grype)", doc.Source)
	}
	if _, err := time.Parse(time.RFC3339, strings.TrimSpace(doc.ScannedAt)); err != nil {
		return normalisedScanReport{}, fmt.Errorf("invalid image scan report: scannedAt %q must be RFC3339: %w", doc.ScannedAt, err)
	}
	for i, f := range doc.Findings {
		if strings.TrimSpace(f.ID) == "" {
			return normalisedScanReport{}, fmt.Errorf("invalid image scan report: findings[%d] missing id", i)
		}
		sev := strings.ToUpper(strings.TrimSpace(f.Severity))
		if !allowedScanSeverities[sev] {
			return normalisedScanReport{}, fmt.Errorf("invalid image scan report: findings[%d] (%s) has unrecognised severity %q", i, f.ID, f.Severity)
		}
		if strings.TrimSpace(f.Package) == "" {
			return normalisedScanReport{}, fmt.Errorf("invalid image scan report: findings[%d] (%s) missing package", i, f.ID)
		}
	}
	return doc, nil
}

// RunImageScanReport evaluates a normalised image scan report. A report that
// is not in the normalised schema is an error (fail closed).
func RunImageScanReport(path string) (blocked []string, err error) {
	if path == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read image scan report: %w", err)
	}
	report, err := decodeImageScanReport(raw)
	if err != nil {
		return nil, err
	}
	for _, f := range report.Findings {
		sev := strings.ToUpper(strings.TrimSpace(f.Severity))
		if sev == "CRITICAL" || sev == "HIGH" {
			blocked = append(blocked, fmt.Sprintf("%s %s in %s", sev, f.ID, f.Package))
		}
	}
	return blocked, nil
}

func failed(name string, msg string) GateResult {
	return GateResult{Name: name, Status: "failed", Blocking: true, Message: msg}
}
func passed(name string) GateResult { return GateResult{Name: name, Status: "passed", Blocking: true} }
func skipped(name, msg string) GateResult {
	return GateResult{Name: name, Status: "skipped", Blocking: true, Message: msg}
}

// missingInput returns a failed (blocking) gate in release mode and a skipped
// gate in PR mode when a mandatory input artifact was not supplied.
func missingInput(name, mode, msg string) GateResult {
	if mode == "release" {
		return failed(name, msg)
	}
	return skipped(name, msg)
}

// Run executes the pipeline gates against root. In "release" mode required
// artifacts (SBOM, signature/inspection inputs, scan report, CVE findings and
// offline bundle) are enforced: a missing mandatory input is a failed blocking
// gate, never skipped. In "pr" mode absent optional artifacts are reported as
// skipped, never passed.
func Run(root, mode string, ov Overrides) (Result, error) {
	if mode == "" {
		mode = "pr"
	}
	now := ov.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	res := Result{Mode: mode}

	// 1. Secret scan.
	if findings, err := SecretScan(root); err != nil {
		return res, err
	} else if len(findings) > 0 {
		res.Gates = append(res.Gates, failed("secret-scan", strings.Join(findings, "; ")))
	} else {
		res.Gates = append(res.Gates, passed("secret-scan"))
	}

	// 2. License gate.
	licOpts := license.Options{
		RepoRoot:               root,
		SBOMPaths:              ov.LicenseSBOMs,
		ImageContentsPath:      ov.ImageContents,
		GoModPath:              filepath.Join(root, "platform", "operator", "go.mod"),
		DependencyLicensesPath: filepath.Join(root, "release-policy", "dependency-licenses.yaml"),
		AllowlistPath:          filepath.Join(root, "release-policy", "license-allowlist.yaml"),
		ExceptionsPaths: []string{
			filepath.Join(root, "config", "license-exceptions.yaml"),
			filepath.Join(root, "config", "build", "license-exceptions.yaml"),
		},
		Now: now,
	}
	if _, err := os.Stat(licOpts.GoModPath); err != nil {
		licOpts.GoModPath = ""
	}
	if rep, err := license.Check(licOpts); err != nil {
		res.Gates = append(res.Gates, failed("license", err.Error()))
	} else if b := rep.Blocking(); len(b) > 0 {
		var msgs []string
		for _, f := range b {
			msgs = append(msgs, f.Message)
		}
		res.Gates = append(res.Gates, failed("license", strings.Join(msgs, "; ")))
	} else {
		res.Gates = append(res.Gates, passed("license"))
	}

	// 3. Hardening (manifests, Helm chart, CSV) + Dockerfile.
	var hardErrs []string
	for _, p := range []string{
		filepath.Join(root, "config", "manager", "manager.yaml"),
		filepath.Join(root, "config", "olm", "csv.yaml"),
	} {
		if _, err := os.Stat(p); err != nil {
			hardErrs = append(hardErrs, fmt.Sprintf("missing %s", p))
			continue
		}
		hardErrs = append(hardErrs, hardening.ValidateManifestFile(p)...)
	}
	for _, p := range ov.HardeningExtra {
		info, err := os.Stat(p)
		if err != nil {
			hardErrs = append(hardErrs, err.Error())
			continue
		}
		if info.IsDir() {
			_ = filepath.WalkDir(p, func(fp string, d os.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				ext := strings.ToLower(filepath.Ext(fp))
				if ext == ".yaml" || ext == ".yml" {
					hardErrs = append(hardErrs, hardening.ValidateManifestFile(fp)...)
				}
				return nil
			})
		} else {
			hardErrs = append(hardErrs, hardening.ValidateManifestFile(p)...)
		}
	}
	hardErrs = append(hardErrs, hardening.ValidateHelmChart(filepath.Join(root, "config", "helm", "operator-core"))...)
	df := filepath.Join(root, "platform", "operator", "Dockerfile")
	if _, err := os.Stat(df); err == nil {
		hardErrs = append(hardErrs, hardening.CheckDockerfile(df)...)
	}
	if len(hardErrs) > 0 {
		res.Gates = append(res.Gates, failed("hardening", strings.Join(hardErrs, "; ")))
	} else {
		res.Gates = append(res.Gates, passed("hardening"))
	}

	// 4. No latest tags.
	noLatestPaths := []string{filepath.Join(root, "config")}
	noLatestPaths = append(noLatestPaths, ov.NoLatestExtra...)
	if errs, err := hardening.CheckNoLatest(noLatestPaths); err != nil {
		res.Gates = append(res.Gates, failed("no-latest", err.Error()))
	} else if len(errs) > 0 {
		res.Gates = append(res.Gates, failed("no-latest", strings.Join(errs, "; ")))
	} else {
		res.Gates = append(res.Gates, passed("no-latest"))
	}

	// 5. OLM validation.
	olmDir := filepath.Join(root, "config", "olm")
	crdDir := filepath.Join(root, "config", "crd", "bases")
	if _, err := olm.Validate(olm.Options{OLMDir: olmDir, CRDDir: crdDir}); err != nil {
		res.Gates = append(res.Gates, failed("olm", err.Error()))
	} else {
		res.Gates = append(res.Gates, passed("olm"))
	}

	// 6. SBOM validation (required in release mode).
	if len(ov.SBOMFiles) == 0 {
		if mode == "release" {
			res.Gates = append(res.Gates, failed("sbom", "release requires a CycloneDX SBOM"))
		} else {
			res.Gates = append(res.Gates, skipped("sbom", "no SBOM supplied to PR gate"))
		}
	} else {
		var sbomErrs []string
		for _, p := range ov.SBOMFiles {
			if _, err := sbom.ValidateFile(p, &sbom.Expectation{RequireKinds: []string{"helm-chart", "kubernetes-manifests"}}); err != nil {
				sbomErrs = append(sbomErrs, fmt.Sprintf("%s: %v", p, err))
			}
		}
		if len(sbomErrs) > 0 {
			res.Gates = append(res.Gates, failed("sbom", strings.Join(sbomErrs, "; ")))
		} else {
			res.Gates = append(res.Gates, passed("sbom"))
		}
	}

	// 7. Image scan.
	if strings.TrimSpace(ov.ScanReport) == "" {
		res.Gates = append(res.Gates, missingInput("image-scan", mode, "no image scan report supplied (produce one with scripts/image-scan.sh; install trivy/grype on the release runner)"))
	} else if blocked, err := RunImageScanReport(ov.ScanReport); err != nil {
		res.Gates = append(res.Gates, failed("image-scan", err.Error()))
	} else if len(blocked) > 0 {
		res.Gates = append(res.Gates, failed("image-scan", "Critical/High image findings: "+strings.Join(blocked, "; ")))
	} else {
		res.Gates = append(res.Gates, passed("image-scan"))
	}

	// 8. CVE patch-response check.
	if strings.TrimSpace(ov.CVEFindingsFile) == "" {
		res.Gates = append(res.Gates, missingInput("cve-patch-response", mode, "no CVE findings file supplied (produce one from the image scan / findings ledger)"))
	} else if findings, err := cve.LoadFile(ov.CVEFindingsFile); err != nil {
		res.Gates = append(res.Gates, failed("cve-patch-response", err.Error()))
	} else if out := cve.Check(findings, now); !out.Passed {
		var msgs []string
		for _, v := range out.Violations {
			msgs = append(msgs, v.Message)
		}
		res.Gates = append(res.Gates, failed("cve-patch-response", strings.Join(msgs, "; ")))
	} else {
		res.Gates = append(res.Gates, passed("cve-patch-response"))
	}

	// 9. Docs/SECURITY check.
	if errs := docscheck.Check(root); len(errs) > 0 {
		res.Gates = append(res.Gates, failed("docs", strings.Join(errs, "; ")))
	} else {
		res.Gates = append(res.Gates, passed("docs"))
	}

	// 10. Bundle validation / offline contract.
	if strings.TrimSpace(ov.BundleDir) == "" {
		res.Gates = append(res.Gates, missingInput("bundle", mode, "no offline bundle directory supplied (assemble it with scripts/bundle.sh before release gates)"))
	} else {
		anchor := ov.TrustAnchorPath
		if anchor == "" {
			anchor = filepath.Join(root, "release-policy", "trusted-signers.yaml")
		}
		if _, err := bundle.Validate(bundle.ValidateOptions{Dir: ov.BundleDir, TrustAnchorPath: anchor, Now: now}); err != nil {
			res.Gates = append(res.Gates, failed("bundle", err.Error()))
		} else {
			res.Gates = append(res.Gates, passed("bundle"))
		}
	}

	res.Passed = !res.Blocked()
	return res, nil
}

// ChartVersion reads the operator chart appVersion for gate defaults.
func ChartVersion(root string) string {
	chart, err := yamlutil.ParseOne(filepath.Join(root, "config", "helm", "operator-core", "Chart.yaml"))
	if err != nil {
		return ""
	}
	if v := yamlutil.String(chart, "appVersion"); v != "" {
		return v
	}
	return yamlutil.String(chart, "version")
}
