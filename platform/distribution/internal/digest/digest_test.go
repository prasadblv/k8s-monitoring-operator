package digest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDigestFormattingAndValidation(t *testing.T) {
	d := OfBytes([]byte("hello"))
	if !strings.HasPrefix(d, "sha256:") || len(d) != 71 {
		t.Fatalf("unexpected digest %q", d)
	}
	if err := ValidateFormat(d); err != nil {
		t.Fatalf("valid digest rejected: %v", err)
	}
	for _, bad := range []string{"", "sha256:abc", "md5:" + strings.Repeat("a", 64), "sha256:" + strings.Repeat("A", 64), "sha256:" + strings.Repeat("g", 64)} {
		if err := ValidateFormat(bad); err == nil {
			t.Fatalf("expected invalid digest %q to fail", bad)
		}
	}
	if HexOf(d) == d || len(HexOf(d)) != 64 {
		t.Fatalf("HexOf wrong: %q", HexOf(d))
	}
}

func TestOfFileAndOfPathErrors(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(f, []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	d1, err := OfFile(f)
	if err != nil || d1 != OfBytes([]byte("abc")) {
		t.Fatalf("OfFile = %q, %v", d1, err)
	}
	d2, err := OfPath(dir)
	if err != nil {
		t.Fatal(err)
	}
	if d2 == d1 {
		t.Fatal("directory digest must differ from file digest")
	}
	if _, err := OfFile(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("expected error for missing file")
	}
	if _, err := OfDir(f); err == nil {
		t.Fatal("expected error for non-directory")
	}
	if _, err := OfDir(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("expected error for missing dir")
	}
}

func TestOfDirDeterministicAndOrderSensitive(t *testing.T) {
	dir1, dir2 := t.TempDir(), t.TempDir()
	for _, d := range []string{dir1, dir2} {
		if err := os.MkdirAll(filepath.Join(d, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		WriteMust(t, filepath.Join(d, "a.txt"), "a")
		WriteMust(t, filepath.Join(d, "sub", "b.txt"), "b")
	}
	d1, err := OfDir(dir1)
	if err != nil {
		t.Fatal(err)
	}
	d2, err := OfDir(dir2)
	if err != nil {
		t.Fatal(err)
	}
	if d1 != d2 {
		t.Fatal("same content must produce same directory digest")
	}
	WriteMust(t, filepath.Join(dir2, "a.txt"), "changed")
	d3, _ := OfDir(dir2)
	if d3 == d1 {
		t.Fatal("changed content must change digest")
	}
}

func WriteMust(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCleanRelRejectsTraversal(t *testing.T) {
	for _, ok := range []string{"a.txt", "images/x.tar"} {
		if got, err := CleanRel(ok); err != nil || got != ok {
			t.Fatalf("CleanRel(%q) = %q, %v", ok, got, err)
		}
	}
	for _, bad := range []string{"", "/abs", "../escape", "a/../../b", "a\\b"} {
		if _, err := CleanRel(bad); err == nil {
			t.Fatalf("expected CleanRel(%q) to fail", bad)
		}
	}
}

func TestWriteAndVerifyChecksumsCompleteness(t *testing.T) {
	dir := t.TempDir()
	WriteMust(t, filepath.Join(dir, "a.txt"), "alpha")
	WriteMust(t, filepath.Join(dir, "sub", "b.txt"), "beta")
	out := filepath.Join(dir, "checksums.txt")
	entries, err := WriteChecksums(dir, out, map[string]bool{})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(entries))
	}
	if _, err := VerifyChecksums(dir, out, map[string]bool{}); err != nil {
		t.Fatalf("verify failed: %v", err)
	}

	// Tampered content must fail.
	WriteMust(t, filepath.Join(dir, "a.txt"), "tampered")
	if _, err := VerifyChecksums(dir, out, map[string]bool{}); err == nil {
		t.Fatal("tampered file should fail verification")
	}
	// Missing entry (new unlisted file) must fail.
	WriteMust(t, filepath.Join(dir, "a.txt"), "alpha")
	WriteMust(t, filepath.Join(dir, "extra.txt"), "extra")
	if _, err := VerifyChecksums(dir, out, map[string]bool{}); err == nil {
		t.Fatal("unlisted file should fail completeness")
	}
	if _, err := VerifyChecksums(dir, out, map[string]bool{"extra.txt": true}); err != nil {
		t.Fatalf("excluded extra file should pass: %v", err)
	}
	// Missing listed file must fail.
	if err := os.Remove(filepath.Join(dir, "sub", "b.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyChecksums(dir, out, map[string]bool{"extra.txt": true}); err == nil {
		t.Fatal("missing listed file should fail verification")
	}
}

func TestParseChecksumsRejectsMalformed(t *testing.T) {
	good := HexBytes([]byte("x")) + "  a.txt\n"
	cases := []string{
		"",
		"not-a-line",
		strings.Repeat("a", 63) + "  a.txt\n",
		strings.Repeat("A", 64) + "  a.txt\n",
		strings.Repeat("a", 64) + "  ../escape\n",
		strings.Repeat("a", 64) + "  a.txt\n" + strings.Repeat("a", 64) + "  a.txt\n",
	}
	for i, c := range cases {
		if _, err := ParseChecksums([]byte(c)); err == nil {
			t.Fatalf("case %d expected parse error for %q", i, c)
		}
	}
	if _, err := ParseChecksums([]byte(good)); err != nil {
		t.Fatalf("valid single-line manifest rejected: %v", err)
	}
}

func TestChecksumSymlinkRejected(t *testing.T) {
	dir := t.TempDir()
	WriteMust(t, filepath.Join(dir, "target.txt"), "t")
	if err := os.Symlink(filepath.Join(dir, "target.txt"), filepath.Join(dir, "link.txt")); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	if _, err := WriteChecksums(dir, filepath.Join(dir, "checksums.txt"), nil); err == nil {
		t.Fatal("symlink should be rejected")
	}
	if _, err := OfDir(dir); err == nil {
		t.Fatal("symlink should be rejected by OfDir")
	}
}
