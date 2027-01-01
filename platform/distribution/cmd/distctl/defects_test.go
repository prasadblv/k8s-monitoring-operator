package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func readDefects(t *testing.T, path string) defectsDoc {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc defectsDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse defects output: %v", err)
	}
	return doc
}

func TestDefectsCollectNormalisesIssueExports(t *testing.T) {
	work := t.TempDir()
	input := filepath.Join(work, "issues.json")
	cliWrite(t, input, `[
	  {"number":42,"title":"crash on upgrade","state":"open","labels":[{"name":"priority/P0"},{"name":"bug"}]},
	  {"number":43,"title":"old closed issue","state":"closed","labels":[{"name":"P1"}]},
	  {"number":44,"title":"docs typo","state":"open","labels":["P3"]},
	  {"number":45,"title":"secret leak","state":"open","labels":["priority:P1"]}
	]`)
	out := filepath.Join(work, "defects.json")
	if err := cmdDefects([]string{"collect", "--input", input, "--out", out, "--now", "2027-01-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	doc := readDefects(t, out)
	if len(doc.Defects) != 4 {
		t.Fatalf("expected 4 defects, got %+v", doc.Defects)
	}
	byID := map[string]defectRecord{}
	for _, d := range doc.Defects {
		byID[d.ID] = d
	}
	if byID["42"].Priority != "P0" || byID["42"].Status != "open" {
		t.Fatalf("unexpected defect 42: %+v", byID["42"])
	}
	if byID["43"].Status != "closed" || byID["43"].Priority != "P1" {
		t.Fatalf("unexpected defect 43: %+v", byID["43"])
	}
	if byID["44"].Priority != "P3" {
		t.Fatalf("unexpected defect 44: %+v", byID["44"])
	}
	if byID["45"].Priority != "P1" || byID["45"].Status != "open" {
		t.Fatalf("unexpected defect 45: %+v", byID["45"])
	}
}

func TestDefectsCollectSearchResultAndExplicitDoc(t *testing.T) {
	work := t.TempDir()
	search := filepath.Join(work, "search.json")
	cliWrite(t, search, `{"items":[{"number":7,"title":"upgrade stuck","state":"open","labels":[{"name":"priority/P1"}]}]}`)
	out := filepath.Join(work, "defects-search.json")
	if err := cmdDefects([]string{"collect", "--input", search, "--out", out, "--now", "2027-01-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	doc := readDefects(t, out)
	if len(doc.Defects) != 1 || doc.Defects[0].ID != "7" || doc.Defects[0].Priority != "P1" {
		t.Fatalf("unexpected search defects: %+v", doc.Defects)
	}

	explicit := filepath.Join(work, "defects-in.json")
	cliWrite(t, explicit, `{"defects":[{"id":"DEF-1","priority":"P0","status":"open","title":"blocker"},{"id":"DEF-2","priority":"P2","status":"fixed"}]}`)
	out2 := filepath.Join(work, "defects-explicit.json")
	if err := cmdDefects([]string{"collect", "--input", explicit, "--out", out2, "--now", "2027-01-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	doc2 := readDefects(t, out2)
	if len(doc2.Defects) != 2 || doc2.Defects[0].Priority != "P0" || doc2.Defects[1].Status != "fixed" {
		t.Fatalf("unexpected explicit defects: %+v", doc2.Defects)
	}
}

func TestDefectsCollectRejectsMalformedInput(t *testing.T) {
	work := t.TempDir()
	out := filepath.Join(work, "defects.json")
	bad := filepath.Join(work, "bad.json")
	cliWrite(t, bad, `{"unexpected": true}`)
	if err := cmdDefects([]string{"collect", "--input", bad, "--out", out}); err == nil {
		t.Fatal("unrecognised defects document must be rejected")
	}
	broken := filepath.Join(work, "broken.json")
	cliWrite(t, broken, `[{"number": 1,`)
	if err := cmdDefects([]string{"collect", "--input", broken, "--out", out}); err == nil {
		t.Fatal("malformed issue export must be rejected")
	}
	if err := cmdDefects([]string{"collect", "--input", filepath.Join(work, "missing.json"), "--out", out}); err == nil {
		t.Fatal("missing input must be rejected")
	}
	if err := cmdDefects([]string{"collect", "--input", bad}); err == nil {
		t.Fatal("missing --out must be rejected")
	}
	if err := cmdDefects([]string{"bad"}); err == nil {
		t.Fatal("unknown subcommand must be rejected")
	}
}
