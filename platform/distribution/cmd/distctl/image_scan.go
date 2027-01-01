package main

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"monitoring.platform.io/distribution/internal/gates"
)

// scanFinding is one normalised container scan finding.
type scanFinding struct {
	ID               string `json:"id"`
	Severity         string `json:"severity"`
	Package          string `json:"package"`
	InstalledVersion string `json:"installedVersion,omitempty"`
	FixedVersion     string `json:"fixedVersion,omitempty"`
	Status           string `json:"status,omitempty"`
	OpenedAt         string `json:"openedAt,omitempty"`
}

// scanReport is the normalised image scan report consumed by gates and the
// CVE patch-response check.
type scanReport struct {
	Image     string        `json:"image"`
	Source    string        `json:"source"`
	ScannedAt string        `json:"scannedAt"`
	Findings  []scanFinding `json:"findings"`
}

type cveFindingsDoc struct {
	Findings []cveFinding `json:"findings"`
}

type cveFinding struct {
	ID           string `json:"id"`
	Severity     string `json:"severity"`
	Package      string `json:"package"`
	Installed    string `json:"installedVersion,omitempty"`
	FixedVersion string `json:"fixedVersion,omitempty"`
	Status       string `json:"status"`
	OpenedAt     string `json:"openedAt"`
}

func normaliseSeverity(s string) string {
	v := strings.ToUpper(strings.TrimSpace(s))
	if v == "" {
		return "UNKNOWN"
	}
	return v
}

func scanOpenedAt(raw string, fallback time.Time) string {
	raw = strings.TrimSpace(raw)
	if raw != "" {
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
		if t, err := time.Parse("2006-01-02", raw); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return fallback.UTC().Format(time.RFC3339)
}

// parseTrivyFindings normalises trivy JSON (`trivy image --format json`).
func parseTrivyFindings(raw []byte, now time.Time) ([]scanFinding, error) {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, fmt.Errorf("parse trivy json: %w", err)
	}
	if _, ok := probe["SchemaVersion"]; !ok {
		if _, resultsOK := probe["Results"]; !resultsOK {
			return nil, fmt.Errorf("parse trivy json: document is not a trivy report (missing SchemaVersion/Results)")
		}
	}
	var doc struct {
		Results []struct {
			Target          string `json:"Target"`
			Vulnerabilities []struct {
				VulnerabilityID  string `json:"VulnerabilityID"`
				Severity         string `json:"Severity"`
				PkgName          string `json:"PkgName"`
				InstalledVersion string `json:"InstalledVersion"`
				FixedVersion     string `json:"FixedVersion"`
				PublishedDate    string `json:"PublishedDate"`
			} `json:"Vulnerabilities"`
		} `json:"Results"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse trivy json: %w", err)
	}
	var out []scanFinding
	for _, res := range doc.Results {
		for _, v := range res.Vulnerabilities {
			id := strings.TrimSpace(v.VulnerabilityID)
			if id == "" {
				continue
			}
			out = append(out, scanFinding{
				ID:               id,
				Severity:         normaliseSeverity(v.Severity),
				Package:          strings.TrimSpace(v.PkgName),
				InstalledVersion: v.InstalledVersion,
				FixedVersion:     v.FixedVersion,
				Status:           "open",
				OpenedAt:         scanOpenedAt(v.PublishedDate, now),
			})
		}
	}
	return out, nil
}

// parseGrypeFindings normalises grype JSON (`grype -o json`).
func parseGrypeFindings(raw []byte, now time.Time) ([]scanFinding, error) {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return nil, fmt.Errorf("parse grype json: %w", err)
	}
	if _, ok := probe["matches"]; !ok {
		return nil, fmt.Errorf("parse grype json: document is not a grype report (missing matches)")
	}
	var doc struct {
		Matches []struct {
			Vulnerability struct {
				ID            string `json:"id"`
				Severity      string `json:"severity"`
				PublishedDate string `json:"publishedDate"`
				Fix           struct {
					Versions []string `json:"versions"`
				} `json:"fix"`
			} `json:"vulnerability"`
			Artifact struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"artifact"`
		} `json:"matches"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse grype json: %w", err)
	}
	var out []scanFinding
	for _, m := range doc.Matches {
		id := strings.TrimSpace(m.Vulnerability.ID)
		if id == "" {
			continue
		}
		out = append(out, scanFinding{
			ID:               id,
			Severity:         normaliseSeverity(m.Vulnerability.Severity),
			Package:          strings.TrimSpace(m.Artifact.Name),
			InstalledVersion: m.Artifact.Version,
			FixedVersion:     strings.Join(m.Vulnerability.Fix.Versions, ","),
			Status:           "open",
			OpenedAt:         scanOpenedAt(m.Vulnerability.PublishedDate, now),
		})
	}
	return out, nil
}

func mergeAndSortFindings(groups ...[]scanFinding) []scanFinding {
	seen := map[string]bool{}
	var out []scanFinding
	for _, g := range groups {
		for _, f := range g {
			key := f.ID + "|" + f.Package + "|" + f.InstalledVersion
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, f)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].ID != out[j].ID {
			return out[i].ID < out[j].ID
		}
		if out[i].Package != out[j].Package {
			return out[i].Package < out[j].Package
		}
		return out[i].InstalledVersion < out[j].InstalledVersion
	})
	return out
}

func blockingFindings(findings []scanFinding) []string {
	var blocked []string
	for _, f := range findings {
		sev := strings.ToUpper(strings.TrimSpace(f.Severity))
		if sev == "CRITICAL" || sev == "HIGH" {
			blocked = append(blocked, fmt.Sprintf("%s %s in %s", sev, f.ID, f.Package))
		}
	}
	return blocked
}

func writeScanOutputs(findings []scanFinding, image, source string, now time.Time, reportOut, cveOut string) error {
	if reportOut != "" {
		rep := scanReport{
			Image:     image,
			Source:    source,
			ScannedAt: now.UTC().Format(time.RFC3339),
			Findings:  findings,
		}
		if rep.Findings == nil {
			rep.Findings = []scanFinding{}
		}
		data, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			return err
		}
		if err := writeFile(reportOut, append(data, '\n')); err != nil {
			return err
		}
	}
	if cveOut != "" {
		doc := cveFindingsDoc{Findings: []cveFinding{}}
		for _, f := range findings {
			opened := f.OpenedAt
			if opened == "" {
				opened = now.UTC().Format(time.RFC3339)
			}
			doc.Findings = append(doc.Findings, cveFinding{
				ID:           f.ID,
				Severity:     f.Severity,
				Package:      f.Package,
				Installed:    f.InstalledVersion,
				FixedVersion: f.FixedVersion,
				Status:       "open",
				OpenedAt:     opened,
			})
		}
		data, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return err
		}
		if err := writeFile(cveOut, append(data, '\n')); err != nil {
			return err
		}
	}
	return nil
}

func cmdImageScan(args []string) error {
	fs := newFlagSet("image-scan")
	report := fs.String("report", "", "normalised image scan report JSON")
	image := fs.String("image", "", "image reference scanned (for labels)")
	trivyJSON := fs.String("trivy-json", "", "raw trivy JSON output to normalise and evaluate")
	grypeJSON := fs.String("grype-json", "", "raw grype JSON output to normalise and evaluate")
	reportOut := fs.String("report-out", "", "write normalised scan report JSON")
	cveOut := fs.String("cve-findings-out", "", "write CVE patch-response findings JSON")
	nowStr := fs.String("now", "", "scan time RFC3339")
	allowSkip := fs.Bool("allow-skip-missing-tools", false, "print an explicit SKIPPED notice when no report/scanner output is supplied")
	if err := fs.Parse(args); err != nil {
		return err
	}
	now, err := parseNow(*nowStr)
	if err != nil {
		return err
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	if *trivyJSON != "" || *grypeJSON != "" {
		var groups [][]scanFinding
		var sources []string
		if *trivyJSON != "" {
			raw, err := os.ReadFile(*trivyJSON)
			if err != nil {
				return fmt.Errorf("read trivy json: %w", err)
			}
			f, err := parseTrivyFindings(raw, now)
			if err != nil {
				return err
			}
			groups = append(groups, f)
			sources = append(sources, "trivy")
		}
		if *grypeJSON != "" {
			raw, err := os.ReadFile(*grypeJSON)
			if err != nil {
				return fmt.Errorf("read grype json: %w", err)
			}
			f, err := parseGrypeFindings(raw, now)
			if err != nil {
				return err
			}
			groups = append(groups, f)
			sources = append(sources, "grype")
		}
		findings := mergeAndSortFindings(groups...)
		if err := writeScanOutputs(findings, *image, strings.Join(sources, "+"), now, *reportOut, *cveOut); err != nil {
			return err
		}
		blocked := blockingFindings(findings)
		if len(blocked) > 0 {
			for _, b := range blocked {
				fmt.Println("blocked finding:", b)
			}
			return fmt.Errorf("image scan found %d Critical/High findings", len(blocked))
		}
		fmt.Printf("image scan clean: %d finding(s) evaluated, 0 Critical/High\n", len(findings))
		return nil
	}

	if *report != "" {
		blocked, err := gates.RunImageScanReport(*report)
		if err != nil {
			return err
		}
		if *cveOut != "" {
			raw, err := os.ReadFile(*report)
			if err != nil {
				return fmt.Errorf("read image scan report: %w", err)
			}
			var parsed scanReport
			if err := json.Unmarshal(raw, &parsed); err != nil {
				return fmt.Errorf("parse image scan report: %w", err)
			}
			if err := writeScanOutputs(parsed.Findings, parsed.Image, parsed.Source, now, "", *cveOut); err != nil {
				return err
			}
		}
		if len(blocked) > 0 {
			for _, b := range blocked {
				fmt.Println("blocked finding:", b)
			}
			return fmt.Errorf("image scan found %d Critical/High findings", len(blocked))
		}
		fmt.Printf("image scan report clean: %s\n", *report)
		return nil
	}

	if *allowSkip {
		fmt.Println("NOTICE: SKIPPED image scan: no --report and no scanner result supplied (not counted as passed)")
		return nil
	}
	return fmt.Errorf("image scan required: supply --report or scanner output (--trivy-json/--grype-json); use --allow-skip-missing-tools only for an explicit local skip")
}
