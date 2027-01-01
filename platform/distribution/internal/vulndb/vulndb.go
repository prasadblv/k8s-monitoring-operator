// Package vulndb validates, fetches and atomically installs the scanner
// vulnerability database layout consumed by the vulnerability gate:
//
//	vuln-db/index.json
//	vuln-db/trivy/...
//	vuln-db/grype/...
package vulndb

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"

	"monitoring.platform.io/distribution/internal/digest"
)

// SupportedSchemaVersion is the only accepted index schema version.
const SupportedSchemaVersion = 1

// DefaultMaxAge is the weekly security freshness threshold.
const DefaultMaxAge = 7 * 24 * time.Hour

// File describes one database artifact file.
type File struct {
	Path          string `json:"path"`
	SHA256        string `json:"sha256"`
	SizeBytes     int64  `json:"sizeBytes"`
	FormatVersion int    `json:"formatVersion"`
}

// Database describes one scanner's vulnerability database.
type Database struct {
	Scanner     string `json:"scanner"`
	DBType      string `json:"dbType"`
	DBVersion   string `json:"dbVersion"`
	PublishedAt string `json:"publishedAt"`
	Files       []File `json:"files"`
}

// Index is the vuln-db/index.json document. The top-level fields mirror the
// first database entry so simple consumers can read a single-scanner shape,
// while databases lists every scanner database (trivy + grype).
type Index struct {
	SchemaVersion int        `json:"schemaVersion"`
	GeneratedAt   string     `json:"generatedAt,omitempty"`
	Scanner       string     `json:"scanner"`
	DBType        string     `json:"dbType"`
	DBVersion     string     `json:"dbVersion"`
	PublishedAt   string     `json:"publishedAt"`
	Files         []File     `json:"files"`
	Databases     []Database `json:"databases"`
}

// Normalize fills Databases from the top-level entry when absent and mirrors
// the first database into the top-level fields.
func (idx *Index) Normalize() {
	if len(idx.Databases) == 0 {
		idx.Databases = []Database{{
			Scanner:     idx.Scanner,
			DBType:      idx.DBType,
			DBVersion:   idx.DBVersion,
			PublishedAt: idx.PublishedAt,
			Files:       idx.Files,
		}}
	}
	sort.Slice(idx.Databases, func(i, j int) bool { return idx.Databases[i].Scanner < idx.Databases[j].Scanner })
	first := idx.Databases[0]
	idx.Scanner = first.Scanner
	idx.DBType = first.DBType
	idx.DBVersion = first.DBVersion
	idx.PublishedAt = first.PublishedAt
	idx.Files = append([]File(nil), first.Files...)
}

// Load reads and decodes index.json from dir.
func Load(dir string) (*Index, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if err != nil {
		return nil, fmt.Errorf("read vuln-db index: %w", err)
	}
	var idx Index
	if err := json.Unmarshal(raw, &idx); err != nil {
		return nil, fmt.Errorf("parse vuln-db index: %w", err)
	}
	return &idx, nil
}

// Encode serialises a canonical index document.
func Encode(idx Index) ([]byte, error) {
	idx.Normalize()
	out, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

func validScanner(s string) bool { return s == "trivy" || s == "grype" }

// ValidateOptions controls validation strictness.
type ValidateOptions struct {
	Now             time.Time
	MaxAge          time.Duration
	RequireScanners []string
	ValidateFiles   bool // default true via helper
}

func defaultRequire(list []string) []string {
	if len(list) == 0 {
		return []string{"trivy", "grype"}
	}
	return list
}

// ValidateIndex checks the index schema, freshness and (optionally) file
// digests/sizes below dir.
func ValidateIndex(idx *Index, dir string, opts ValidateOptions) error {
	if idx == nil {
		return fmt.Errorf("vuln-db index is nil")
	}
	if idx.SchemaVersion != SupportedSchemaVersion {
		return fmt.Errorf("vuln-db schemaVersion %d unsupported (want %d)", idx.SchemaVersion, SupportedSchemaVersion)
	}
	origTop := Database{
		Scanner: idx.Scanner, DBType: idx.DBType, DBVersion: idx.DBVersion, PublishedAt: idx.PublishedAt, Files: idx.Files,
	}
	hasTop := idx.Scanner != "" || idx.DBType != "" || idx.DBVersion != "" || idx.PublishedAt != "" || len(idx.Files) > 0
	if len(idx.Databases) == 0 && !hasTop {
		return fmt.Errorf("vuln-db index has no database entries")
	}
	if len(idx.Databases) == 0 {
		idx.Databases = []Database{origTop}
	}
	if hasTop {
		if idx.Scanner == "" || idx.DBType == "" || idx.DBVersion == "" || idx.PublishedAt == "" || len(idx.Files) == 0 {
			return fmt.Errorf("vuln-db index top-level fields scanner/dbType/dbVersion/publishedAt/files are required")
		}
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	maxAge := opts.MaxAge
	if maxAge <= 0 {
		maxAge = DefaultMaxAge
	}
	seenScanners := map[string]bool{}
	seenPaths := map[string]bool{}
	for i, db := range idx.Databases {
		label := fmt.Sprintf("databases[%d]", i)
		if !validScanner(db.Scanner) {
			return fmt.Errorf("%s: scanner %q must be trivy or grype", label, db.Scanner)
		}
		if seenScanners[db.Scanner] {
			return fmt.Errorf("%s: duplicate scanner %q", label, db.Scanner)
		}
		seenScanners[db.Scanner] = true
		if db.DBType == "" {
			return fmt.Errorf("%s (%s): dbType is required", label, db.Scanner)
		}
		if db.DBVersion == "" {
			return fmt.Errorf("%s (%s): dbVersion is required", label, db.Scanner)
		}
		published, err := time.Parse(time.RFC3339, db.PublishedAt)
		if err != nil {
			return fmt.Errorf("%s (%s): publishedAt must be RFC3339: %w", label, db.Scanner, err)
		}
		if published.After(now.Add(5 * time.Minute)) {
			return fmt.Errorf("%s (%s): publishedAt %s is in the future", label, db.Scanner, db.PublishedAt)
		}
		if age := now.Sub(published); age > maxAge {
			return fmt.Errorf("%s (%s): database is stale (published %s, age %s > max %s)", label, db.Scanner, db.PublishedAt, age.Round(time.Second), maxAge)
		}
		if len(db.Files) == 0 {
			return fmt.Errorf("%s (%s): files must not be empty", label, db.Scanner)
		}
		for j, f := range db.Files {
			flabel := fmt.Sprintf("%s.files[%d]", label, j)
			clean, err := digest.CleanRel(f.Path)
			if err != nil {
				return fmt.Errorf("%s: %w", flabel, err)
			}
			if clean != f.Path {
				return fmt.Errorf("%s: path %q must be canonical", flabel, f.Path)
			}
			if !strings.HasPrefix(f.Path, db.Scanner+"/") {
				return fmt.Errorf("%s: path %q must live under %s/", flabel, f.Path, db.Scanner)
			}
			if seenPaths[f.Path] {
				return fmt.Errorf("%s: duplicate file path %q", flabel, f.Path)
			}
			seenPaths[f.Path] = true
			shaForCheck := f.SHA256
			if !strings.HasPrefix(shaForCheck, "sha256:") {
				shaForCheck = "sha256:" + shaForCheck
			}
			if err := digest.ValidateFormat(shaForCheck); err != nil {
				return fmt.Errorf("%s: sha256 %q must be 64 lowercase hex chars: %w", flabel, f.SHA256, err)
			}
			if f.SizeBytes <= 0 {
				return fmt.Errorf("%s: sizeBytes must be > 0", flabel)
			}
			if f.FormatVersion < 1 {
				return fmt.Errorf("%s: formatVersion must be >= 1", flabel)
			}
			if opts.ValidateFiles && dir != "" {
				full := filepath.Join(dir, filepath.FromSlash(f.Path))
				info, err := os.Lstat(full)
				if err != nil {
					return fmt.Errorf("%s: database file %q missing: %w", flabel, f.Path, err)
				}
				if !info.Mode().IsRegular() {
					return fmt.Errorf("%s: database file %q is not a regular file", flabel, f.Path)
				}
				if info.Size() != f.SizeBytes {
					return fmt.Errorf("%s: database file %q size %d does not match index %d", flabel, f.Path, info.Size(), f.SizeBytes)
				}
				got, err := digest.OfFile(full)
				if err != nil {
					return err
				}
				want := f.SHA256
				if !strings.HasPrefix(want, "sha256:") {
					want = "sha256:" + want
				}
				if got != want {
					return fmt.Errorf("%s: database file %q checksum %s does not match index %s", flabel, f.Path, got, want)
				}
			}
		}
	}
	for _, want := range defaultRequire(opts.RequireScanners) {
		if !seenScanners[want] {
			return fmt.Errorf("vuln-db index is missing required scanner %q", want)
		}
	}
	if hasTop {
		// Canonical output mirrors the sorted first database; a mismatch means
		// the top-level fields do not describe the first database.
		norm := *idx
		norm.Normalize()
		if norm.Scanner != origTop.Scanner || norm.DBType != origTop.DBType || norm.DBVersion != origTop.DBVersion ||
			norm.PublishedAt != origTop.PublishedAt || !reflect.DeepEqual(norm.Files, origTop.Files) {
			return fmt.Errorf("vuln-db index top-level fields do not match databases[0]")
		}
	}
	if idx.GeneratedAt != "" {
		if _, err := time.Parse(time.RFC3339, idx.GeneratedAt); err != nil {
			return fmt.Errorf("generatedAt must be RFC3339: %w", err)
		}
	}
	return nil
}

// ValidateDir loads and validates dir/index.json and its referenced files.
func ValidateDir(dir string, opts ValidateOptions) (*Index, error) {
	idx, err := Load(dir)
	if err != nil {
		return nil, err
	}
	if opts.ValidateFiles == false {
		// callers wanting file validation use the default; zero value is false,
		// so treat explicit only via ValidateFilesOff helper; here always validate.
	}
	opts.ValidateFiles = true
	if err := ValidateIndex(idx, dir, opts); err != nil {
		return nil, err
	}
	idx.Normalize()
	return idx, nil
}

// DatabasesEqual compares scanner/db metadata ignoring generatedAt.
func DatabasesEqual(a, b []Database) bool {
	na := append([]Database(nil), a...)
	nb := append([]Database(nil), b...)
	sort.Slice(na, func(i, j int) bool { return na[i].Scanner < na[j].Scanner })
	sort.Slice(nb, func(i, j int) bool { return nb[i].Scanner < nb[j].Scanner })
	return reflect.DeepEqual(na, nb)
}

// Fetch validates a mirror's vuln-db snapshot and atomically installs it into
// outDir. No network access is performed: the mirror is a local filesystem
// path (offline mirror directory / mounted bundle). Failed validation leaves
// any existing outDir untouched.
func Fetch(mirrorDir, outDir string, opts ValidateOptions) (*Index, error) {
	mirrorIdx, err := Load(mirrorDir)
	if err != nil {
		return nil, fmt.Errorf("mirror: %w", err)
	}
	opts.ValidateFiles = true
	if err := ValidateIndex(mirrorIdx, mirrorDir, opts); err != nil {
		return nil, fmt.Errorf("mirror validation: %w", err)
	}
	mirrorIdx.Normalize()
	outParent := filepath.Dir(outDir)
	if err := os.MkdirAll(outParent, 0o755); err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp(outParent, ".vuln-db-stage-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	for _, db := range mirrorIdx.Databases {
		for _, f := range db.Files {
			src := filepath.Join(mirrorDir, filepath.FromSlash(f.Path))
			dst := filepath.Join(stage, filepath.FromSlash(f.Path))
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return nil, err
			}
			if err := copyFile(src, dst); err != nil {
				return nil, fmt.Errorf("copy %s: %w", f.Path, err)
			}
		}
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	out := *mirrorIdx
	out.Databases = append([]Database(nil), mirrorIdx.Databases...)
	out.GeneratedAt = now.UTC().Format(time.RFC3339)
	out.Normalize()
	encoded, err := Encode(out)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(stage, "index.json"), encoded, 0o644); err != nil {
		return nil, err
	}
	// Validate the staged tree before swapping it in.
	if _, err := ValidateDir(stage, opts); err != nil {
		return nil, fmt.Errorf("staged vuln-db validation: %w", err)
	}
	if err := swapDir(stage, outDir); err != nil {
		return nil, err
	}
	return &out, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Sync()
}

// swapDir replaces target with stage atomically where possible, restoring the
// previous directory if the swap fails.
func swapDir(stage, target string) error {
	var backup string
	if _, err := os.Stat(target); err == nil {
		backup = target + ".old-" + fmt.Sprint(time.Now().UnixNano())
		if err := os.Rename(target, backup); err != nil {
			return fmt.Errorf("backup existing %s: %w", target, err)
		}
	}
	if err := os.Rename(stage, target); err != nil {
		if backup != "" {
			_ = os.Rename(backup, target)
		}
		return fmt.Errorf("install %s: %w", target, err)
	}
	if backup != "" {
		_ = os.RemoveAll(backup)
	}
	return nil
}

// SwapDir is exported for the bundle refresh atomic swap.
func SwapDir(stage, target string) error { return swapDir(stage, target) }
