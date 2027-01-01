package cve_test

import (
	"testing"
	"time"

	"monitoring.platform.io/distribution/internal/cve"
	"monitoring.platform.io/distribution/internal/testsupport"
)

func TestPatchResponseTargets(t *testing.T) {
	now := time.Date(2027, 1, 10, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name      string
		finding   cve.Finding
		violation bool
	}{
		{"fresh critical passes", cve.Finding{ID: "CVE-1", Severity: "CRITICAL", OpenedAt: "2027-01-08T00:00:00Z", Status: "open"}, false},
		{"critical older than 7 days fails", cve.Finding{ID: "CVE-2", Severity: "CRITICAL", OpenedAt: "2027-01-01T00:00:00Z", Status: "open"}, true},
		{"high older than 7 days fails", cve.Finding{ID: "CVE-3", Severity: "HIGH", OpenedAt: "2027-01-02T00:00:00Z", Status: "open"}, true},
		{"medium 20 days passes", cve.Finding{ID: "CVE-4", Severity: "MEDIUM", OpenedAt: "2026-12-21T00:00:00Z", Status: "open"}, false},
		{"medium older than 30 days fails", cve.Finding{ID: "CVE-5", Severity: "MEDIUM", OpenedAt: "2026-12-01T00:00:00Z", Status: "open"}, true},
		{"fixed finding ignored", cve.Finding{ID: "CVE-6", Severity: "CRITICAL", OpenedAt: "2026-01-01T00:00:00Z", Status: "fixed"}, false},
		{"valid exception passes", cve.Finding{ID: "CVE-7", Severity: "HIGH", OpenedAt: "2026-12-01T00:00:00Z", Status: "open", Exception: &cve.Exception{Owner: "sec", Justification: "mitigated", Expiry: "2027-02-01"}}, false},
		{"expired exception fails", cve.Finding{ID: "CVE-8", Severity: "HIGH", OpenedAt: "2026-12-01T00:00:00Z", Status: "open", Exception: &cve.Exception{Owner: "sec", Justification: "mitigated", Expiry: "2027-01-01"}}, true},
		{"exception missing owner fails", cve.Finding{ID: "CVE-9", Severity: "HIGH", OpenedAt: "2027-01-09T00:00:00Z", Status: "open", Exception: &cve.Exception{Justification: "j", Expiry: "2027-02-01"}}, true},
		{"invalid severity fails", cve.Finding{ID: "CVE-10", Severity: "URGENT", OpenedAt: "2027-01-09T00:00:00Z", Status: "open"}, true},
		{"invalid openedAt fails", cve.Finding{ID: "CVE-11", Severity: "LOW", OpenedAt: "yesterday", Status: "open"}, true},
		{"missing id still checked", cve.Finding{Severity: "LOW", OpenedAt: "2027-01-09T00:00:00Z", Status: "open"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := cve.Check([]cve.Finding{tc.finding}, now)
			if tc.violation && res.Passed {
				t.Fatalf("expected violation, got pass")
			}
			if !tc.violation && !res.Passed {
				t.Fatalf("expected pass, got violations %+v", res.Violations)
			}
		})
	}
}

func TestLoadFileAndCheckDefaults(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/findings.json"
	testsupport.WriteFile(t, path, []byte(`{"findings":[{"id":"CVE-1","severity":"LOW","openedAt":"2027-01-09","status":"open"}]}`))
	findings, err := cve.LoadFile(path)
	if err != nil || len(findings) != 1 {
		t.Fatalf("LoadFile = %d, %v", len(findings), err)
	}
	res := cve.Check(findings, time.Time{})
	if !res.Passed {
		t.Fatalf("fresh low finding should pass with default now: %+v", res.Violations)
	}
	arr := dir + "/array.json"
	testsupport.WriteFile(t, arr, []byte(`[{"id":"CVE-2","severity":"LOW","openedAt":"2020-01-01","status":"open"}]`))
	findings, err = cve.LoadFile(arr)
	if err != nil || len(findings) != 1 {
		t.Fatalf("array LoadFile = %d, %v", len(findings), err)
	}
	if _, err := cve.LoadFile(dir + "/missing"); err == nil {
		t.Fatal("missing findings file should fail")
	}
	bad := dir + "/bad.json"
	testsupport.WriteFile(t, bad, []byte("{"))
	if _, err := cve.LoadFile(bad); err == nil {
		t.Fatal("invalid JSON should fail")
	}
}
