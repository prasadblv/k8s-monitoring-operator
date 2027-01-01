package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

const scanTestNow = "2027-01-01T00:00:00Z"

func readScanReport(t *testing.T, path string) scanReport {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var rep scanReport
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatalf("parse report: %v", err)
	}
	return rep
}

func readCVEFindings(t *testing.T, path string) cveFindingsDoc {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc cveFindingsDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse cve findings: %v", err)
	}
	return doc
}

func TestImageScanNormaliseTrivyCleanAndBlocking(t *testing.T) {
	work := t.TempDir()
	clean := filepath.Join(work, "trivy-clean.json")
	cliWrite(t, clean, `{
  "SchemaVersion": 2,
  "Results": [
    {"Target": "distroless", "Vulnerabilities": [
      {"VulnerabilityID":"CVE-2026-0001","Severity":"LOW","PkgName":"libfoo","InstalledVersion":"1.0","FixedVersion":"1.1","PublishedDate":"2026-12-20T00:00:00Z"},
      {"VulnerabilityID":"CVE-2026-0002","Severity":"MEDIUM","PkgName":"libbar","InstalledVersion":"2.0","PublishedDate":"2026-12-15T00:00:00Z"}
    ]}
  ]
}`)
	reportOut := filepath.Join(work, "report.json")
	cveOut := filepath.Join(work, "cve.json")
	if err := cmdImageScan([]string{"--trivy-json", clean, "--image", "operator-core@sha256:aaa", "--report-out", reportOut, "--cve-findings-out", cveOut, "--now", scanTestNow}); err != nil {
		t.Fatalf("clean scan should pass: %v", err)
	}
	rep := readScanReport(t, reportOut)
	if rep.Image != "operator-core@sha256:aaa" || rep.Source != "trivy" || len(rep.Findings) != 2 {
		t.Fatalf("unexpected report: %+v", rep)
	}
	// OpenedAt is taken from the vulnerability publication date, not the scan time.
	if rep.Findings[0].OpenedAt != "2026-12-20T00:00:00Z" {
		t.Fatalf("expected published date as openedAt, got %+v", rep.Findings[0])
	}
	doc := readCVEFindings(t, cveOut)
	if len(doc.Findings) != 2 || doc.Findings[0].Status != "open" || doc.Findings[0].OpenedAt == "" {
		t.Fatalf("unexpected cve findings: %+v", doc)
	}

	high := filepath.Join(work, "trivy-high.json")
	cliWrite(t, high, `{
  "SchemaVersion": 2,
  "Results": [
    {"Vulnerabilities": [
      {"VulnerabilityID":"CVE-2026-9999","Severity":"CRITICAL","PkgName":"libbad","InstalledVersion":"1.0","PublishedDate":"2026-12-30T00:00:00Z"},
      {"VulnerabilityID":"CVE-2026-9998","Severity":"HIGH","PkgName":"libworse","InstalledVersion":"1.0"}
    ]}
  ]
}`)
	highReport := filepath.Join(work, "high-report.json")
	highCVE := filepath.Join(work, "high-cve.json")
	if err := cmdImageScan([]string{"--trivy-json", high, "--image", "operator-core@sha256:bbb", "--report-out", highReport, "--cve-findings-out", highCVE, "--now", scanTestNow}); err == nil {
		t.Fatal("Critical/High findings must fail the image scan")
	}
	// Outputs are still written for audit even when the scan fails.
	repHigh := readScanReport(t, highReport)
	if len(repHigh.Findings) != 2 {
		t.Fatalf("expected 2 findings recorded, got %+v", repHigh.Findings)
	}
	// A finding without PublishedDate falls back to scan time.
	var fallback *scanFinding
	for i := range repHigh.Findings {
		if repHigh.Findings[i].ID == "CVE-2026-9998" {
			fallback = &repHigh.Findings[i]
		}
	}
	if fallback == nil || fallback.OpenedAt != scanTestNow {
		t.Fatalf("expected scan time fallback for CVE-2026-9998, got %+v", repHigh.Findings)
	}
	if len(readCVEFindings(t, highCVE).Findings) != 2 {
		t.Fatal("cve findings should be written even on blocking scan")
	}
}

func TestImageScanNormaliseGrypeAndMerge(t *testing.T) {
	work := t.TempDir()
	trivy := filepath.Join(work, "trivy.json")
	cliWrite(t, trivy, `{"SchemaVersion":2,"Results":[{"Vulnerabilities":[{"VulnerabilityID":"CVE-2026-1","Severity":"LOW","PkgName":"p","InstalledVersion":"1"}]}]}`)
	grype := filepath.Join(work, "grype.json")
	cliWrite(t, grype, `{"matches":[
	  {"vulnerability":{"id":"CVE-2026-1","severity":"low","fix":{"versions":["1.1"]}},"artifact":{"name":"p","version":"1"}},
	  {"vulnerability":{"id":"CVE-2026-2","severity":"medium","publishedDate":"2026-11-01T00:00:00Z","fix":{"versions":[]}},"artifact":{"name":"q","version":"2"}}
	]}`)
	reportOut := filepath.Join(work, "report.json")
	cveOut := filepath.Join(work, "cve.json")
	if err := cmdImageScan([]string{"--trivy-json", trivy, "--grype-json", grype, "--image", "operator-core@sha256:ccc", "--report-out", reportOut, "--cve-findings-out", cveOut, "--now", scanTestNow}); err != nil {
		t.Fatalf("merged scan should pass: %v", err)
	}
	rep := readScanReport(t, reportOut)
	if len(rep.Findings) != 2 || rep.Source != "trivy+grype" {
		t.Fatalf("expected deduped merged findings, got %+v", rep)
	}
}

func TestImageScanRejectsMalformedScannerOutputsAndMissingInputs(t *testing.T) {
	work := t.TempDir()
	notTrivy := filepath.Join(work, "not-trivy.json")
	cliWrite(t, notTrivy, `{"foo":"bar"}`)
	if err := cmdImageScan([]string{"--trivy-json", notTrivy}); err == nil {
		t.Fatal("non-trivy document must be rejected")
	}
	broken := filepath.Join(work, "broken.json")
	cliWrite(t, broken, `{`)
	if err := cmdImageScan([]string{"--trivy-json", broken}); err == nil {
		t.Fatal("malformed trivy JSON must be rejected")
	}
	if err := cmdImageScan([]string{"--grype-json", notTrivy}); err == nil {
		t.Fatal("non-grype document must be rejected")
	}
	if err := cmdImageScan([]string{"--trivy-json", filepath.Join(work, "missing.json")}); err == nil {
		t.Fatal("missing scanner file must be rejected")
	}
	if err := cmdImageScan([]string{"--image", "x"}); err == nil {
		t.Fatal("missing report/scanner output must fail by default")
	}
	if err := cmdImageScan([]string{"--image", "x", "--allow-skip-missing-tools"}); err != nil {
		t.Fatalf("explicit allow-skip should succeed with notice: %v", err)
	}
}

func TestImageScanReportDerivesCVEFindings(t *testing.T) {
	work := t.TempDir()
	report := filepath.Join(work, "scan.json")
	cliWrite(t, report, `{"image":"operator-core","source":"trivy","scannedAt":"2027-01-01T00:00:00Z","findings":[
	  {"id":"CVE-1","severity":"LOW","package":"p","openedAt":"2026-01-01T00:00:00Z"}
	]}`)
	cveOut := filepath.Join(work, "cve.json")
	if err := cmdImageScan([]string{"--report", report, "--cve-findings-out", cveOut, "--now", scanTestNow}); err != nil {
		t.Fatal(err)
	}
	if doc := readCVEFindings(t, cveOut); len(doc.Findings) != 1 || doc.Findings[0].OpenedAt != "2026-01-01T00:00:00Z" {
		t.Fatalf("unexpected derived findings: %+v", doc)
	}
}

func TestImageScanReportRejectsWrongSchema(t *testing.T) {
	work := t.TempDir()
	rawTrivy := filepath.Join(work, "raw-trivy-critical.json")
	cliWrite(t, rawTrivy, `{"SchemaVersion":2,"Results":[{"Vulnerabilities":[{"VulnerabilityID":"CVE-RAW-1","Severity":"CRITICAL","PkgName":"libbad","InstalledVersion":"1.0"}]}]}`)
	empty := filepath.Join(work, "empty.json")
	cliWrite(t, empty, `{}`)
	noMetadata := filepath.Join(work, "no-metadata.json")
	cliWrite(t, noMetadata, `{"findings":[]}`)
	for _, p := range []string{rawTrivy, empty, noMetadata} {
		if err := cmdImageScan([]string{"--report", p}); err == nil {
			t.Fatalf("wrong-schema image scan report must fail the gate: %s", p)
		}
	}
	// A valid normalised clean report passes.
	clean := filepath.Join(work, "clean.json")
	cliWrite(t, clean, `{"image":"operator-core","source":"trivy","scannedAt":"2027-01-01T00:00:00Z","findings":[]}`)
	if err := cmdImageScan([]string{"--report", clean}); err != nil {
		t.Fatalf("valid clean report should pass: %v", err)
	}
}
