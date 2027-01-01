package testsupport

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFixtureHelpers(t *testing.T) {
	dir := t.TempDir()
	keys := NewKeys(t, dir)
	for _, p := range []string{keys.ArtifactFile, keys.TagFile, keys.AnchorFile} {
		if info, err := os.Stat(p); err != nil || info.Size() == 0 {
			t.Fatalf("missing fixture file %s: %v", p, err)
		}
	}
	if keys.Anchor == nil || keys.ArtifactKeyID == "" || keys.TagKeyID == "" {
		t.Fatal("keys fixture incomplete")
	}
	WriteFile(t, filepath.Join(dir, "sub", "x.txt"), []byte("x"))
	if raw, err := os.ReadFile(filepath.Join(dir, "sub", "x.txt")); err != nil || string(raw) != "x" {
		t.Fatalf("WriteFile failed: %v", err)
	}
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	mirror := filepath.Join(dir, "mirror")
	WriteVulnMirror(t, mirror, now, "", "")
	if _, err := os.Stat(filepath.Join(mirror, "index.json")); err != nil {
		t.Fatal(err)
	}
	WriteVulnMirror(t, mirror, now, "v1", "v2")
	if _, err := os.Stat(filepath.Join(mirror, "trivy", "trivy.db")); err != nil {
		t.Fatal(err)
	}
}
