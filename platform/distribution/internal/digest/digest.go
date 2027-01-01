// Package digest provides deterministic SHA-256 digests for files, canonical
// directory trees and checksum manifests used by the distribution packager.
package digest

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

const Prefix = "sha256:"

// HexBytes returns the lowercase hex SHA-256 of b.
func HexBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// OfBytes returns a "sha256:<hex>" digest of b.
func OfBytes(b []byte) string {
	return Prefix + HexBytes(b)
}

// ValidateFormat checks that d is a lowercase "sha256:" + 64 hex digest.
func ValidateFormat(d string) error {
	if !strings.HasPrefix(d, Prefix) {
		return fmt.Errorf("digest %q must start with %q", d, Prefix)
	}
	h := strings.TrimPrefix(d, Prefix)
	if len(h) != 64 {
		return fmt.Errorf("digest %q must have 64 hex characters", d)
	}
	for _, r := range h {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return fmt.Errorf("digest %q must be lowercase hex", d)
		}
	}
	return nil
}

// HexOf strips the sha256: prefix when present.
func HexOf(d string) string {
	return strings.TrimPrefix(d, Prefix)
}

// OfFile returns the sha256 digest of a regular file.
func OfFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", fmt.Errorf("open %s: %w", p, err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("hash %s: %w", p, err)
	}
	return Prefix + hex.EncodeToString(h.Sum(nil)), nil
}

// OfDir returns a canonical digest over the sorted relative paths and content
// digests of every regular file below dir. The canonical byte stream is one
// "<relpath>\0<sha256-hex>\n" line per file using forward-slash paths.
func OfDir(dir string) (string, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return "", fmt.Errorf("stat %s: %w", dir, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory", dir)
	}
	var rels []string
	err = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink not allowed in digest tree: %s", p)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("non-regular file not allowed in digest tree: %s", p)
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rels = append(rels, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(rels)
	h := sha256.New()
	for _, rel := range rels {
		d, err := OfFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s\x00%s\n", rel, HexOf(d))
	}
	return Prefix + hex.EncodeToString(h.Sum(nil)), nil
}

// OfPath returns OfDir for directories and OfFile for regular files.
func OfPath(p string) (string, error) {
	info, err := os.Stat(p)
	if err != nil {
		return "", fmt.Errorf("stat %s: %w", p, err)
	}
	if info.IsDir() {
		return OfDir(p)
	}
	return OfFile(p)
}

// Entry is one line of a checksum manifest.
type Entry struct {
	Path   string
	Digest string // sha256:<hex>
}

// CleanRel validates and normalises a manifest-relative path.
func CleanRel(p string) (string, error) {
	if p == "" {
		return "", fmt.Errorf("empty path in checksum manifest")
	}
	if strings.Contains(p, "\\") {
		return "", fmt.Errorf("path %q must use forward slashes", p)
	}
	if strings.HasPrefix(p, "/") || filepath.IsAbs(p) {
		return "", fmt.Errorf("absolute path %q not allowed", p)
	}
	clean := path.Clean(p)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("path %q escapes root", p)
	}
	return clean, nil
}

// WriteChecksums writes a sorted sha256sum-compatible manifest covering every
// regular file below root except outPath and paths present in excluded.
func WriteChecksums(root, outPath string, excluded map[string]bool) ([]Entry, error) {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	outRel, err := filepath.Rel(rootAbs, outPath)
	if err != nil {
		return nil, err
	}
	outRel = filepath.ToSlash(outRel)
	var entries []Entry
	err = filepath.WalkDir(rootAbs, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 || !d.Type().IsRegular() {
			return fmt.Errorf("non-regular file in bundle: %s", p)
		}
		rel, err := filepath.Rel(rootAbs, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == outRel || excluded[rel] {
			return nil
		}
		dg, err := OfFile(p)
		if err != nil {
			return err
		}
		entries = append(entries, Entry{Path: rel, Digest: dg})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	var b strings.Builder
	for _, e := range entries {
		fmt.Fprintf(&b, "%s  %s\n", HexOf(e.Digest), e.Path)
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(outPath, []byte(b.String()), 0o644); err != nil {
		return nil, err
	}
	return entries, nil
}

// ParseChecksums parses a sha256sum-compatible manifest.
func ParseChecksums(data []byte) ([]Entry, error) {
	var entries []Entry
	seen := map[string]bool{}
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	line := 0
	for sc.Scan() {
		line++
		raw := strings.TrimRight(sc.Text(), "\r")
		if strings.TrimSpace(raw) == "" {
			continue
		}
		fields := strings.SplitN(raw, "  ", 2)
		if len(fields) != 2 {
			return nil, fmt.Errorf("checksum line %d malformed", line)
		}
		h, rel := fields[0], fields[1]
		if len(h) != 64 {
			return nil, fmt.Errorf("checksum line %d has invalid digest", line)
		}
		if err := ValidateFormat(Prefix + h); err != nil {
			return nil, fmt.Errorf("checksum line %d: %w", line, err)
		}
		clean, err := CleanRel(rel)
		if err != nil {
			return nil, fmt.Errorf("checksum line %d: %w", line, err)
		}
		if clean != rel {
			return nil, fmt.Errorf("checksum line %d path %q is not canonical", line, rel)
		}
		if seen[clean] {
			return nil, fmt.Errorf("checksum line %d duplicates path %q", line, clean)
		}
		seen[clean] = true
		entries = append(entries, Entry{Path: clean, Digest: Prefix + h})
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("checksum manifest is empty")
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return entries, nil
}

// VerifyChecksums verifies a manifest covers root completely and correctly.
func VerifyChecksums(root, checksumsPath string, excluded map[string]bool) ([]Entry, error) {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(checksumsPath)
	if err != nil {
		return nil, fmt.Errorf("read checksums: %w", err)
	}
	entries, err := ParseChecksums(raw)
	if err != nil {
		return nil, err
	}
	cpRel, err := filepath.Rel(rootAbs, checksumsPath)
	if err != nil {
		return nil, err
	}
	cpRel = filepath.ToSlash(cpRel)
	listed := map[string]bool{}
	for _, e := range entries {
		listed[e.Path] = true
		full := filepath.Join(rootAbs, filepath.FromSlash(e.Path))
		info, err := os.Lstat(full)
		if err != nil {
			return nil, fmt.Errorf("checksum entry %q missing: %w", e.Path, err)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("checksum entry %q is not a regular file", e.Path)
		}
		got, err := OfFile(full)
		if err != nil {
			return nil, err
		}
		if got != e.Digest {
			return nil, fmt.Errorf("checksum mismatch for %q: got %s want %s", e.Path, got, e.Digest)
		}
	}
	err = filepath.WalkDir(rootAbs, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 || !d.Type().IsRegular() {
			return fmt.Errorf("non-regular file in bundle: %s", p)
		}
		rel, err := filepath.Rel(rootAbs, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == cpRel || excluded[rel] {
			return nil
		}
		if !listed[rel] {
			return fmt.Errorf("file %q is not covered by checksum manifest", rel)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return entries, nil
}
