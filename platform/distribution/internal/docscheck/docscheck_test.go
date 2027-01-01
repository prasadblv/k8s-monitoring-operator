package docscheck_test

import (
	"os"
	"path/filepath"
	"testing"

	"monitoring.platform.io/distribution/internal/docscheck"
	"monitoring.platform.io/distribution/internal/testsupport"
)

func writeValidTree(t *testing.T, root string) {
	t.Helper()
	testsupport.WriteFile(t, filepath.Join(root, "SECURITY.md"), []byte("Contact security@example.test privately. Critical/High patched within 7 days, others within 30 days.\n"))
	readme := "# Docs\n\nSee [SECURITY.md](../SECURITY.md).\n"
	testsupport.WriteFile(t, filepath.Join(root, "docs", "README.md"), []byte(readme))
	for _, n := range []string{"air-gapped-refresh.md", "release-runbook.md", "trust-anchor-key-rotation.md", "distribution-packaging.md"} {
		testsupport.WriteFile(t, filepath.Join(root, "docs", n), []byte("# "+n+"\n\ncontent\n"))
	}
	testsupport.WriteFile(t, filepath.Join(root, "docs", "traceability.json"), []byte(`{"criteria":[]}`))
}

func TestCheckPassesValidTree(t *testing.T) {
	root := t.TempDir()
	writeValidTree(t, root)
	if errs := docscheck.Check(root); len(errs) != 0 {
		t.Fatalf("expected no violations, got %v", errs)
	}
}

func TestCheckFindsMissingAndInvalidDocs(t *testing.T) {
	root := t.TempDir()
	writeValidTree(t, root)
	if err := os.Remove(filepath.Join(root, "docs", "release-runbook.md")); err != nil {
		t.Fatal(err)
	}
	if errs := docscheck.Check(root); len(errs) == 0 {
		t.Fatal("missing runbook should fail")
	}
	writeValidTree(t, root)
	testsupport.WriteFile(t, filepath.Join(root, "SECURITY.md"), []byte("no channel and no targets\n"))
	if errs := docscheck.Check(root); len(errs) < 2 {
		t.Fatalf("SECURITY.md should report missing channel and targets: %v", errs)
	}
	writeValidTree(t, root)
	testsupport.WriteFile(t, filepath.Join(root, "docs", "traceability.json"), []byte("{"))
	if errs := docscheck.Check(root); len(errs) == 0 {
		t.Fatal("invalid traceability JSON should fail")
	}
	writeValidTree(t, root)
	testsupport.WriteFile(t, filepath.Join(root, "docs", "traceability.json"), []byte(`{"unit":"x"}`))
	if errs := docscheck.Check(root); len(errs) == 0 {
		t.Fatal("traceability without criteria should fail")
	}
	writeValidTree(t, root)
	testsupport.WriteFile(t, filepath.Join(root, "docs", "README.md"), []byte("no security link\n"))
	if errs := docscheck.Check(root); len(errs) == 0 {
		t.Fatal("README without SECURITY.md reference should fail")
	}
}
