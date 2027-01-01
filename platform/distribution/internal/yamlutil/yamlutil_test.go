package yamlutil

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseDocsAndHelpers(t *testing.T) {
	docs, err := ParseDocs([]byte("a: 1\nb: [x, y]\n---\nkind: Test\nmetadata:\n  name: n\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 2 {
		t.Fatalf("expected 2 docs, got %d", len(docs))
	}
	if got := String(docs[0], "a"); got != "1" {
		// yaml numbers decode as int; String only handles strings.
		if String(docs[0], "a") != "" {
			t.Fatalf("unexpected a=%q", got)
		}
	}
	if m := Map(docs[1], "metadata"); String(m, "name") != "n" {
		t.Fatalf("nested map lookup failed: %#v", docs[1])
	}
	if Slice(docs[0], "b") == nil || len(StringSlice(Slice(docs[0], "b"))) != 2 {
		t.Fatalf("slice helper failed: %#v", docs[0])
	}
	if Map(nil, "x") != nil || Slice(nil, "x") != nil || String(nil, "x") != "" {
		t.Fatal("nil helpers should return zero values")
	}
	if len(StringSlice("not-a-slice")) != 0 {
		t.Fatal("StringSlice should ignore non-slice")
	}
	// Parse errors and non-mapping docs.
	if _, err := ParseDocs([]byte("a: [")); err == nil {
		t.Fatal("invalid yaml should fail")
	}
	if _, err := ParseDocs([]byte("- a\n- b\n")); err == nil {
		t.Fatal("sequence document should fail")
	}
	// Normalize map[interface{}]interface{} and nested slices.
	n := Normalize(map[interface{}]interface{}{"k": []interface{}{map[interface{}]interface{}{"x": 1}}})
	if nm, ok := n.(map[string]interface{}); !ok || nm["k"] == nil {
		t.Fatalf("normalize failed: %#v", n)
	}
	// File parsing.
	dir := t.TempDir()
	p := filepath.Join(dir, "one.yaml")
	if err := os.WriteFile(p, []byte("k: v\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	one, err := ParseOne(p)
	if err != nil || String(one, "k") != "v" {
		t.Fatalf("ParseOne failed: %#v %v", one, err)
	}
	if _, err := ParseFile(filepath.Join(dir, "missing.yaml")); err == nil {
		t.Fatal("missing file should fail")
	}
	two := filepath.Join(dir, "two.yaml")
	_ = os.WriteFile(two, []byte("a: 1\n---\nb: 2\n"), 0o644)
	if _, err := ParseOne(two); err == nil {
		t.Fatal("ParseOne should reject multi-doc files")
	}
	if _, err := ParseDocs([]byte("")); err != nil {
		// empty input yields no docs without error
		t.Fatalf("empty yaml should parse: %v", err)
	}
}
