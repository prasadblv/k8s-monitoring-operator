package vulndb_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"monitoring.platform.io/distribution/internal/digest"
	"monitoring.platform.io/distribution/internal/testsupport"
	"monitoring.platform.io/distribution/internal/vulndb"
)

func TestValidateDirHappyAndEquality(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "vuln-db")
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	testsupport.WriteVulnMirror(t, dir, now.Add(-24*time.Hour), "", "")
	idx, err := vulndb.ValidateDir(dir, vulndb.ValidateOptions{Now: now, MaxAge: 168 * time.Hour})
	if err != nil {
		t.Fatalf("validate failed: %v", err)
	}
	if len(idx.Databases) != 2 || idx.SchemaVersion != 1 {
		t.Fatalf("unexpected index: %+v", idx)
	}
	if !vulndb.DatabasesEqual(idx.Databases, idx.Databases) {
		t.Fatal("databases should equal themselves")
	}
	changed := append([]vulndb.Database(nil), idx.Databases...)
	changed[0].DBVersion = "different"
	if vulndb.DatabasesEqual(idx.Databases, changed) {
		t.Fatal("changed databases should not compare equal")
	}
}

func TestValidateRejectsBadIndexSchema(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	makeDir := func(mutate func(*vulndb.Index)) string {
		dir := filepath.Join(t.TempDir(), "vdb")
		testsupport.WriteVulnMirror(t, dir, now.Add(-time.Hour), "", "")
		idx, err := vulndb.Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		mutate(idx)
		raw, _ := json.Marshal(idx)
		if err := os.WriteFile(filepath.Join(dir, "index.json"), raw, 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	cases := map[string]func(*vulndb.Index){
		"bad schema":         func(i *vulndb.Index) { i.SchemaVersion = 2 },
		"missing scanner":    func(i *vulndb.Index) { i.Databases = i.Databases[1:]; i.Normalize() },
		"bad scanner":        func(i *vulndb.Index) { i.Databases[0].Scanner = "snyk" },
		"duplicate scanner":  func(i *vulndb.Index) { i.Databases[1].Scanner = i.Databases[0].Scanner },
		"missing dbVersion":  func(i *vulndb.Index) { i.Databases[0].DBVersion = "" },
		"missing dbType":     func(i *vulndb.Index) { i.Databases[0].DBType = "" },
		"bad publishedAt":    func(i *vulndb.Index) { i.Databases[0].PublishedAt = "yesterday" },
		"future published":   func(i *vulndb.Index) { i.Databases[0].PublishedAt = now.Add(72 * time.Hour).Format(time.RFC3339) },
		"no files":           func(i *vulndb.Index) { i.Databases[0].Files = nil },
		"bad file path":      func(i *vulndb.Index) { i.Databases[0].Files[0].Path = "../escape" },
		"wrong scanner dir":  func(i *vulndb.Index) { i.Databases[0].Files[0].Path = "trivy/other.db" },
		"bad sha":            func(i *vulndb.Index) { i.Databases[0].Files[0].SHA256 = "zz" },
		"negative size":      func(i *vulndb.Index) { i.Databases[0].Files[0].SizeBytes = 0 },
		"bad formatVersion":  func(i *vulndb.Index) { i.Databases[0].Files[0].FormatVersion = 0 },
		"top-level mismatch": func(i *vulndb.Index) { i.Scanner = "trivy" },
		"empty databases": func(i *vulndb.Index) {
			i.Databases = nil
			i.Scanner = ""
			i.DBType = ""
			i.DBVersion = ""
			i.PublishedAt = ""
			i.Files = nil
		},
		"top-level missing": func(i *vulndb.Index) { i.Scanner = "" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			dir := makeDir(mutate)
			if _, err := vulndb.ValidateDir(dir, vulndb.ValidateOptions{Now: now, MaxAge: 168 * time.Hour}); err == nil {
				t.Fatalf("expected validation failure for %s", name)
			}
		})
	}
}

func TestValidateRejectsStaleAndFileTampering(t *testing.T) {
	now := time.Date(2027, 1, 10, 0, 0, 0, 0, time.UTC)
	dir := filepath.Join(t.TempDir(), "vdb")
	testsupport.WriteVulnMirror(t, dir, now.Add(-3*24*time.Hour), "", "")
	if _, err := vulndb.ValidateDir(dir, vulndb.ValidateOptions{Now: now, MaxAge: 168 * time.Hour}); err != nil {
		t.Fatalf("fresh DB rejected: %v", err)
	}
	if _, err := vulndb.ValidateDir(dir, vulndb.ValidateOptions{Now: now, MaxAge: 24 * time.Hour}); err == nil {
		t.Fatal("stale DB accepted")
	}
	// Wrong file content.
	staleDir := filepath.Join(t.TempDir(), "vdb")
	testsupport.WriteVulnMirror(t, staleDir, now.Add(-3*24*time.Hour), "", "")
	testsupport.WriteFile(t, filepath.Join(staleDir, "trivy", "trivy.db"), []byte("tampered"))
	if _, err := vulndb.ValidateDir(staleDir, vulndb.ValidateOptions{Now: now, MaxAge: 168 * time.Hour}); err == nil {
		t.Fatal("tampered DB file accepted")
	}
	// Missing file.
	missingDir := filepath.Join(t.TempDir(), "vdb")
	testsupport.WriteVulnMirror(t, missingDir, now.Add(-time.Hour), "", "")
	if err := os.Remove(filepath.Join(missingDir, "grype", "vulnerability.db")); err != nil {
		t.Fatal(err)
	}
	if _, err := vulndb.ValidateDir(missingDir, vulndb.ValidateOptions{Now: now, MaxAge: 168 * time.Hour}); err == nil {
		t.Fatal("missing DB file accepted")
	}
	// Missing index.
	if _, err := vulndb.ValidateDir(t.TempDir(), vulndb.ValidateOptions{Now: now}); err == nil {
		t.Fatal("missing index accepted")
	}
	// Corrupt index JSON.
	corrupt := filepath.Join(t.TempDir(), "vdb")
	testsupport.WriteFile(t, filepath.Join(corrupt, "index.json"), []byte("{"))
	if _, err := vulndb.ValidateDir(corrupt, vulndb.ValidateOptions{Now: now}); err == nil {
		t.Fatal("corrupt index accepted")
	}
}

func TestFetchAtomicAndFailClosed(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	base := t.TempDir()
	mirror := filepath.Join(base, "mirror")
	testsupport.WriteVulnMirror(t, mirror, now.Add(-time.Hour), "", "")
	out := filepath.Join(base, "vuln-db")
	idx, err := vulndb.Fetch(mirror, out, vulndb.ValidateOptions{Now: now, MaxAge: 168 * time.Hour})
	if err != nil {
		t.Fatalf("fetch failed: %v", err)
	}
	if idx.GeneratedAt != now.Format(time.RFC3339) {
		t.Fatalf("generatedAt = %q", idx.GeneratedAt)
	}
	before, _ := digest.OfFile(filepath.Join(out, "trivy", "trivy.db"))
	// Bad mirror leaves existing output untouched.
	badMirror := filepath.Join(base, "bad-mirror")
	testsupport.WriteVulnMirror(t, badMirror, now.Add(-time.Hour), "", "")
	testsupport.WriteFile(t, filepath.Join(badMirror, "grype", "vulnerability.db"), []byte("tampered"))
	if _, err := vulndb.Fetch(badMirror, out, vulndb.ValidateOptions{Now: now, MaxAge: 168 * time.Hour}); err == nil {
		t.Fatal("tampered mirror should fail fetch")
	}
	after, _ := digest.OfFile(filepath.Join(out, "trivy", "trivy.db"))
	if before != after {
		t.Fatal("failed fetch modified existing db")
	}
	if _, err := vulndb.Fetch(filepath.Join(base, "missing"), out, vulndb.ValidateOptions{Now: now}); err == nil {
		t.Fatal("missing mirror should fail")
	}
	// Stale mirror rejected.
	staleMirror := filepath.Join(base, "stale")
	testsupport.WriteVulnMirror(t, staleMirror, now.Add(-10*24*time.Hour), "", "")
	if _, err := vulndb.Fetch(staleMirror, out, vulndb.ValidateOptions{Now: now, MaxAge: 168 * time.Hour}); err == nil {
		t.Fatal("stale mirror should fail fetch")
	}
	// Missing required scanner.
	one := filepath.Join(base, "one")
	testsupport.WriteVulnMirror(t, one, now.Add(-time.Hour), "", "")
	raw, _ := os.ReadFile(filepath.Join(one, "index.json"))
	var idxDoc map[string]interface{}
	_ = json.Unmarshal(raw, &idxDoc)
	idxDoc["databases"] = []interface{}{idxDoc["databases"].([]interface{})[0]}
	testsupport.WriteFile(t, filepath.Join(one, "index.json"), []byte(strings.Replace(string(raw), `"scanner": "trivy"`, `"scanner": "trivy"`, 1)))
	encoded, _ := json.Marshal(idxDoc)
	testsupport.WriteFile(t, filepath.Join(one, "index.json"), encoded)
	if _, err := vulndb.Fetch(one, out, vulndb.ValidateOptions{Now: now, MaxAge: 168 * time.Hour}); err == nil {
		t.Fatal("mirror missing a required scanner should fail")
	}
}
