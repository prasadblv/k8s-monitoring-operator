// Package cve enforces CVE patch-response targets: open Critical/High
// findings must be patched within 7 days, all others within 30 days, unless a
// documented, unexpired exception with owner and justification exists.
package cve

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

const (
	HighTarget  = 7 * 24 * time.Hour
	OtherTarget = 30 * 24 * time.Hour
)

// Exception is a documented exception approval for a patch-response finding.
type Exception struct {
	Owner         string `json:"owner"`
	Justification string `json:"justification"`
	Expiry        string `json:"expiry"`
}

// Finding is one vulnerability finding.
type Finding struct {
	ID        string     `json:"id"`
	Severity  string     `json:"severity"`
	Package   string     `json:"package"`
	Status    string     `json:"status"`
	OpenedAt  string     `json:"openedAt"`
	Exception *Exception `json:"exception,omitempty"`
}

// File is the findings JSON document.
type File struct {
	Findings []Finding `json:"findings"`
}

// Violation is one failed patch-response check.
type Violation struct {
	ID       string `json:"id"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
}

// Result is the check outcome.
type Result struct {
	Checked           int         `json:"checked"`
	Violations        []Violation `json:"violations"`
	ExceptionsApplied []string    `json:"exceptionsApplied"`
	Passed            bool        `json:"passed"`
}

// LoadFile reads a findings JSON file (object with findings or bare array).
func LoadFile(path string) ([]Finding, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read findings: %w", err)
	}
	var f File
	if err := json.Unmarshal(raw, &f); err == nil && f.Findings != nil {
		return f.Findings, nil
	}
	var arr []Finding
	if err := json.Unmarshal(raw, &arr); err != nil {
		return nil, fmt.Errorf("parse findings: %w", err)
	}
	return arr, nil
}

func parseTime(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("must be RFC3339 or YYYY-MM-DD")
}

func severityClass(sev string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(sev)) {
	case "CRITICAL", "HIGH":
		return "high", nil
	case "MEDIUM", "LOW", "INFO", "OTHER":
		return "other", nil
	case "":
		return "", fmt.Errorf("severity is required")
	default:
		return "", fmt.Errorf("severity %q is not one of CRITICAL/HIGH/MEDIUM/LOW/INFO", sev)
	}
}

func isFixed(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "fixed", "closed", "resolved":
		return true
	}
	return false
}

// Check evaluates findings at now.
func Check(findings []Finding, now time.Time) Result {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	res := Result{Passed: true}
	for i, f := range findings {
		label := f.ID
		if label == "" {
			label = fmt.Sprintf("finding[%d]", i)
		}
		if isFixed(f.Status) {
			continue
		}
		res.Checked++
		class, err := severityClass(f.Severity)
		if err != nil {
			res.Violations = append(res.Violations, Violation{ID: label, Severity: f.Severity, Message: err.Error()})
			continue
		}
		opened, err := parseTime(f.OpenedAt)
		if err != nil {
			res.Violations = append(res.Violations, Violation{ID: label, Severity: f.Severity, Message: "openedAt: " + err.Error()})
			continue
		}
		target := OtherTarget
		sevName := strings.ToUpper(f.Severity)
		if class == "high" {
			target = HighTarget
		}
		if f.Exception != nil {
			ex := f.Exception
			if strings.TrimSpace(ex.Owner) == "" || strings.TrimSpace(ex.Justification) == "" || strings.TrimSpace(ex.Expiry) == "" {
				res.Violations = append(res.Violations, Violation{ID: label, Severity: sevName, Message: "exception requires owner, justification and expiry"})
				continue
			}
			exp, err := parseTime(ex.Expiry)
			if err != nil {
				res.Violations = append(res.Violations, Violation{ID: label, Severity: sevName, Message: "exception expiry: " + err.Error()})
				continue
			}
			if now.After(exp.Add(24*time.Hour - time.Second)) {
				res.Violations = append(res.Violations, Violation{ID: label, Severity: sevName, Message: fmt.Sprintf("exception expired on %s", ex.Expiry)})
				continue
			}
			res.ExceptionsApplied = append(res.ExceptionsApplied, fmt.Sprintf("%s owner %s until %s", label, ex.Owner, ex.Expiry))
			continue
		}
		if age := now.Sub(opened); age > target {
			res.Violations = append(res.Violations, Violation{ID: label, Severity: sevName,
				Message: fmt.Sprintf("open %s finding older than %s target (age %s)", sevName, target, age.Round(time.Hour))})
		}
	}
	res.Passed = len(res.Violations) == 0
	return res
}
