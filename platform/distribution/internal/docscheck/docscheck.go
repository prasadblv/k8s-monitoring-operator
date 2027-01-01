// Package docscheck verifies required release documentation and the SECURITY.md
// disclosure channels and CVE patch-response targets.
package docscheck

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var emailRe = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)

var requiredDocs = []string{
	"SECURITY.md",
	"docs/air-gapped-refresh.md",
	"docs/release-runbook.md",
	"docs/trust-anchor-key-rotation.md",
	"docs/distribution-packaging.md",
	"docs/traceability.json",
	"docs/README.md",
}

// Check validates required docs, SECURITY.md content and traceability JSON.
func Check(root string) []string {
	var errs []string
	for _, rel := range requiredDocs {
		p := filepath.Join(root, filepath.FromSlash(rel))
		info, err := os.Stat(p)
		if err != nil || !info.Mode().IsRegular() {
			errs = append(errs, fmt.Sprintf("missing required doc %s", rel))
			continue
		}
		if info.Size() == 0 {
			errs = append(errs, fmt.Sprintf("required doc %s is empty", rel))
		}
	}
	secPath := filepath.Join(root, "SECURITY.md")
	if raw, err := os.ReadFile(secPath); err == nil {
		text := string(raw)
		lower := strings.ToLower(text)
		if !emailRe.MatchString(text) && !strings.Contains(lower, "private security advisory") && !strings.Contains(lower, "security advisory") {
			errs = append(errs, "SECURITY.md must name a private disclosure channel (email or security advisory)")
		}
		if !strings.Contains(lower, "7 days") || !strings.Contains(lower, "30 days") {
			errs = append(errs, "SECURITY.md must state Critical/High <=7 days and other <=30 days patch targets")
		}
	}
	readme := filepath.Join(root, "docs", "README.md")
	if raw, err := os.ReadFile(readme); err == nil && !strings.Contains(string(raw), "SECURITY.md") {
		errs = append(errs, "docs/README.md must reference SECURITY.md")
	}
	trace := filepath.Join(root, "docs", "traceability.json")
	if raw, err := os.ReadFile(trace); err == nil {
		var doc map[string]interface{}
		if err := json.Unmarshal(raw, &doc); err != nil {
			errs = append(errs, fmt.Sprintf("docs/traceability.json is not valid JSON: %v", err))
		} else if _, ok := doc["criteria"]; !ok {
			errs = append(errs, "docs/traceability.json must contain criteria")
		}
	}
	return errs
}
