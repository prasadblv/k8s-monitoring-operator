// Package bundle builds, validates, imports and refreshes the air-gapped OCI
// bundle layout: images/ charts/ manifests/ olm/ vuln-db/ docs/ plus checksums
// and signatures bound to the pre-pinned trust anchor.
package bundle

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"monitoring.platform.io/distribution/internal/digest"
	"monitoring.platform.io/distribution/internal/hardening"
	"monitoring.platform.io/distribution/internal/olm"
	"monitoring.platform.io/distribution/internal/sbom"
	"monitoring.platform.io/distribution/internal/signing"
	"monitoring.platform.io/distribution/internal/tag"
	"monitoring.platform.io/distribution/internal/trust"
	"monitoring.platform.io/distribution/internal/vulndb"
	"monitoring.platform.io/distribution/internal/yamlutil"
)

const (
	// SchemaVersion is the bundle index schema version.
	SchemaVersion = 1
	// IndexFile is the bundle index filename.
	IndexFile = "bundle-index.json"
	// ChecksumsFile is the checksum manifest filename.
	ChecksumsFile = "checksums.txt"
	// SignatureFile is the bundle signature filename.
	SignatureFile = "bundle-signature.json"
	// ProvenanceFile is the image provenance filename.
	ProvenanceFile = "provenance.json"
	// ImportReportFile is written on bundle import and excluded from checksums.
	ImportReportFile = "import-report.json"
)

// ChecksumExcluded lists paths not covered by checksums.txt (self-referential
// or created after checksum generation; copies are verified for equality).
var ChecksumExcluded = map[string]bool{
	"checksums.txt":                      true,
	"bundle-signature.json":              true,
	"docs/release/checksums.txt":         true,
	"docs/release/bundle-signature.json": true,
	"import-report.json":                 true,
}

// Artifact is one file recorded in the bundle index.
type Artifact struct {
	Path      string `json:"path"`
	Type      string `json:"type"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"sizeBytes"`
}

// ImageEntry describes one digest-pinned release image.
type ImageEntry struct {
	Name             string   `json:"name" yaml:"name"`
	Role             string   `json:"role" yaml:"role"`
	Repository       string   `json:"repository" yaml:"repository"`
	Version          string   `json:"version" yaml:"version"`
	Digest           string   `json:"digest" yaml:"digest"`
	Platforms        []string `json:"platforms" yaml:"platforms"`
	Archive          string   `json:"archive,omitempty" yaml:"-"`
	ArchiveSHA256    string   `json:"archiveSha256,omitempty" yaml:"-"`
	ArchiveSizeBytes int64    `json:"archiveSizeBytes,omitempty" yaml:"-"`
}

// ImagesManifest is images/images.json and the build input file.
type ImagesManifest struct {
	SchemaVersion int          `json:"schemaVersion"`
	Images        []ImageEntry `json:"images"`
}

// ChartEntry records a packaged chart.
type ChartEntry struct {
	Name       string `json:"name"`
	Version    string `json:"version"`
	AppVersion string `json:"appVersion"`
	Digest     string `json:"digest"`
	Path       string `json:"path"`
}

// ChartsIndex is charts/index.json.
type ChartsIndex struct {
	SchemaVersion int          `json:"schemaVersion"`
	Charts        []ChartEntry `json:"charts"`
}

// OLMIndex is olm/olm-index.json.
type OLMIndex struct {
	SchemaVersion int      `json:"schemaVersion"`
	PackageName   string   `json:"packageName"`
	Version       string   `json:"version"`
	Channels      []string `json:"channels"`
	CSVDigest     string   `json:"csvDigest"`
}

// VulnDB summary recorded in the bundle index.
type VulnDBSummary struct {
	SchemaVersion int                     `json:"schemaVersion"`
	GeneratedAt   string                  `json:"generatedAt,omitempty"`
	Databases     []VulnDBDatabaseSummary `json:"databases"`
}

// VulnDBDatabaseSummary summarises one scanner DB.
type VulnDBDatabaseSummary struct {
	Scanner     string `json:"scanner"`
	DBType      string `json:"dbType"`
	DBVersion   string `json:"dbVersion"`
	PublishedAt string `json:"publishedAt"`
}

// RefreshSchedule records the scheduled refresh cadence and owner.
type RefreshSchedule struct {
	Security string `json:"security"`
	General  string `json:"general"`
	Owner    string `json:"owner"`
}

// DefaultRefreshSchedule is weekly security / monthly general refresh owned by
// U15 Release.
func DefaultRefreshSchedule() RefreshSchedule {
	return RefreshSchedule{Security: "weekly", General: "monthly", Owner: "U15 Release"}
}

// Index is bundle-index.json.
type Index struct {
	SchemaVersion       int               `json:"schemaVersion"`
	Version             string            `json:"version"`
	Commit              string            `json:"commit"`
	Repository          string            `json:"repository"`
	OperatorImageDigest string            `json:"operatorImageDigest"`
	OperatorPlatforms   map[string]string `json:"operatorPlatforms"`
	License             string            `json:"license"`
	CreatedAt           string            `json:"createdAt"`
	RefreshedAt         string            `json:"refreshedAt,omitempty"`
	RefreshSchedule     RefreshSchedule   `json:"refreshSchedule"`
	VulnDB              VulnDBSummary     `json:"vulnDb"`
	SBOMRef             string            `json:"sbomRef"`
	ImageSignatureRef   string            `json:"imageSignatureRef"`
	Artifacts           []Artifact        `json:"artifacts"`
	ChecksumsFile       string            `json:"checksumsFile"`
	SignatureFile       string            `json:"signatureFile"`
}

// BuildOptions configures bundle assembly.
type BuildOptions struct {
	OutDir              string
	RepoRoot            string
	Version             string
	Commit              string
	Repository          string
	IndexDigest         string
	Platforms           map[string]string
	SBOMFile            string
	ImageSignatureFile  string
	ImageProvenanceFile string
	ChartDir            string
	CRDDir              string
	RBACFile            string
	WebhookFile         string
	ManagerDir          string
	OLMDir              string
	VulnDBDir           string
	DocsDir             string
	SecurityFile        string
	ImagesFile          string
	ImageArchivesDir    string
	UpgradeFixtureDir   string
	SigningKeyFile      string
	KeyID               string
	TrustAnchorPath     string
	Now                 time.Time
}

func validVersion(v string) error {
	if v == "" || strings.HasPrefix(v, "v") {
		return fmt.Errorf("version %q must be semver without leading v", v)
	}
	return tag.ValidateSemverTag("v" + v)
}

// IsExternalRegistry reports whether a repository points at a public external
// registry that air-gapped bundles must not use.
func IsExternalRegistry(repo string) bool {
	lower := strings.ToLower(repo)
	if strings.Contains(lower, "://") {
		return true
	}
	for _, bad := range []string{"docker.io/", "index.docker.io/", "ghcr.io/", "quay.io/", "gcr.io/", "public.ecr.aws/", "registry-1.docker.io/"} {
		if strings.HasPrefix(lower, bad) {
			return true
		}
	}
	return false
}

func loadImagesFile(path string) ([]ImageEntry, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read images file: %w", err)
	}
	var im ImagesManifest
	if err := yaml.Unmarshal(raw, &im); err != nil {
		return nil, fmt.Errorf("parse images file: %w", err)
	}
	if len(im.Images) == 0 {
		return nil, fmt.Errorf("images file %s has no images", path)
	}
	return im.Images, nil
}

func validateImageEntries(images []ImageEntry, opts BuildOptions) error {
	names := map[string]bool{}
	roles := map[string]bool{}
	for i, img := range images {
		label := fmt.Sprintf("images[%d]", i)
		if img.Name == "" {
			return fmt.Errorf("%s: name is required", label)
		}
		label = img.Name
		if names[img.Name] {
			return fmt.Errorf("duplicate image name %q", img.Name)
		}
		names[img.Name] = true
		if img.Role == "" {
			return fmt.Errorf("image %s: role is required", label)
		}
		roles[img.Role] = true
		if img.Repository == "" {
			return fmt.Errorf("image %s: repository is required", label)
		}
		if IsExternalRegistry(img.Repository) {
			return fmt.Errorf("image %s: external registry %q is forbidden in an air-gapped bundle", label, img.Repository)
		}
		if err := digest.ValidateFormat(img.Digest); err != nil {
			return fmt.Errorf("image %s digest: %w", label, err)
		}
		if img.Version == "" || strings.EqualFold(img.Version, "latest") || strings.Contains(img.Version, ":latest") {
			return fmt.Errorf("image %s: version %q must be pinned, never latest", label, img.Version)
		}
		if len(img.Platforms) == 0 {
			return fmt.Errorf("image %s: platforms must not be empty", label)
		}
	}
	if !roles["operator"] {
		return fmt.Errorf("images file must include an operator role image")
	}
	if !roles["scanner"] {
		return fmt.Errorf("images file must include a scanner role image")
	}
	for _, img := range images {
		if img.Role != "operator" {
			continue
		}
		if opts.Repository != "" && img.Repository != opts.Repository {
			return fmt.Errorf("operator image repository %q does not match %q", img.Repository, opts.Repository)
		}
		if opts.Version != "" && img.Version != opts.Version {
			return fmt.Errorf("operator image version %q does not match %q", img.Version, opts.Version)
		}
		if opts.IndexDigest != "" && img.Digest != opts.IndexDigest {
			return fmt.Errorf("operator image digest %q does not match image index digest %q", img.Digest, opts.IndexDigest)
		}
	}
	return nil
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		out := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(out, 0o755)
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink not allowed in bundle input: %s", p)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("non-regular file in bundle input: %s", p)
		}
		return copyFile(p, out)
	})
}

func copyFile(src, dst string) error {
	raw, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dst, raw, 0o644)
}

func collectArtifacts(root string, skipIndex bool) ([]Artifact, error) {
	var out []Artifact
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 || !d.Type().IsRegular() {
			return fmt.Errorf("non-regular file in bundle: %s", p)
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if ChecksumExcluded[rel] || (skipIndex && rel == IndexFile) {
			return nil
		}
		if strings.HasPrefix(rel, "docs/release/") {
			// docs copies of checksums/signature are excluded; artifacts list
			// otherwise follows the payload directory naming.
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		dg, err := digest.OfFile(p)
		if err != nil {
			return err
		}
		out = append(out, Artifact{Path: rel, Type: artifactType(rel), SHA256: dg, SizeBytes: info.Size()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func artifactType(rel string) string {
	switch {
	case strings.HasPrefix(rel, "images/"):
		return "image"
	case strings.HasPrefix(rel, "charts/"):
		return "chart"
	case strings.HasPrefix(rel, "manifests/"):
		return "manifest"
	case strings.HasPrefix(rel, "olm/"):
		return "olm"
	case strings.HasPrefix(rel, "vuln-db/"):
		return "vuln-db"
	case rel == "docs/release/sbom.json":
		return "sbom"
	case rel == "docs/release/signature.json":
		return "image-signature"
	case rel == "docs/release/provenance.json" || rel == ProvenanceFile:
		return "provenance"
	case strings.HasPrefix(rel, "docs/"):
		return "doc"
	default:
		return "other"
	}
}

func validateProvenanceFile(path string, repo, indexDigest, version, commit string, platforms map[string]string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read provenance: %w", err)
	}
	var p signing.Provenance
	if err := json.Unmarshal(raw, &p); err != nil {
		return fmt.Errorf("parse provenance: %w", err)
	}
	plats := []string{"linux/amd64", "linux/arm64"}
	return signing.ValidateProvenance(p, repo, indexDigest, version, commit, plats)
}

func vulnSummary(idx *vulndb.Index) VulnDBSummary {
	sum := VulnDBSummary{SchemaVersion: idx.SchemaVersion, GeneratedAt: idx.GeneratedAt}
	for _, db := range idx.Databases {
		sum.Databases = append(sum.Databases, VulnDBDatabaseSummary{
			Scanner: db.Scanner, DBType: db.DBType, DBVersion: db.DBVersion, PublishedAt: db.PublishedAt,
		})
	}
	return sum
}

func releaseNotes(opts BuildOptions, vuln VulnDBSummary, sbomRef, imgSigRef string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Release %s\n\n", opts.Version)
	fmt.Fprintf(&b, "- Version: `%s` (tag `v%s`)\n", opts.Version, opts.Version)
	fmt.Fprintf(&b, "- Commit: `%s`\n", opts.Commit)
	fmt.Fprintf(&b, "- Operator image: `%s@%s`\n", opts.Repository, opts.IndexDigest)
	fmt.Fprintf(&b, "- SBOM: `%s` (CycloneDX)\n", sbomRef)
	fmt.Fprintf(&b, "- Image signature: `%s`\n", imgSigRef)
	fmt.Fprintf(&b, "- License: Apache-2.0 (AGPL components such as Grafana are deployed separately and never in the operator image)\n")
	fmt.Fprintf(&b, "- Platforms: linux/amd64, linux/arm64\n\n")
	b.WriteString("## Vulnerability database snapshot\n\n")
	for _, db := range vuln.Databases {
		fmt.Fprintf(&b, "- %s: %s (%s, published %s)\n", db.Scanner, db.DBVersion, db.DBType, db.PublishedAt)
	}
	b.WriteString("\n## Air-gapped install\n\nImport the bundle with `scripts/bundle-import.sh --offline --bundle <dir> --target <mirror-dir>` (verifies checksums and signatures against the pre-pinned trust anchor). Refresh cadence: weekly security, monthly general (`docs/air-gapped-refresh.md`).\n")
	return b.String()
}

// Build assembles an offline OCI bundle atomically into opts.OutDir.
func Build(opts BuildOptions) (*Index, error) {
	if opts.OutDir == "" || opts.RepoRoot == "" {
		return nil, fmt.Errorf("out dir and repo root are required")
	}
	if err := validVersion(opts.Version); err != nil {
		return nil, err
	}
	if len(opts.Commit) != 40 {
		return nil, fmt.Errorf("commit %q must be 40 hex chars", opts.Commit)
	}
	if err := digest.ValidateFormat(opts.IndexDigest); err != nil {
		return nil, fmt.Errorf("operator index digest: %w", err)
	}
	for _, p := range []string{"linux/amd64", "linux/arm64"} {
		if err := digest.ValidateFormat(opts.Platforms[p]); err != nil {
			return nil, fmt.Errorf("operator platform %s digest: %w", p, err)
		}
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if opts.TrustAnchorPath == "" || opts.SigningKeyFile == "" || opts.KeyID == "" {
		return nil, fmt.Errorf("trust anchor, signing key and key ID are required")
	}
	anchor, err := trust.Load(opts.TrustAnchorPath)
	if err != nil {
		return nil, err
	}
	priv, err := signing.LoadPrivateKey(opts.SigningKeyFile)
	if err != nil {
		return nil, err
	}
	// Validate release artifacts.
	sbomBytes, err := os.ReadFile(opts.SBOMFile)
	if err != nil {
		return nil, fmt.Errorf("read SBOM: %w", err)
	}
	bom, err := sbom.Parse(sbomBytes)
	if err != nil {
		return nil, err
	}
	if err := sbom.Validate(bom, &sbom.Expectation{
		Repository: opts.Repository, IndexDigest: opts.IndexDigest, Version: opts.Version,
		RequireKinds: []string{"helm-chart", "kubernetes-manifests"},
	}); err != nil {
		return nil, fmt.Errorf("SBOM: %w", err)
	}
	imgSigBytes, err := os.ReadFile(opts.ImageSignatureFile)
	if err != nil {
		return nil, fmt.Errorf("read image signature: %w", err)
	}
	env, err := signing.Decode(imgSigBytes)
	if err != nil {
		return nil, err
	}
	payload, err := signing.VerifyImage(anchor, now, env, opts.Repository, opts.IndexDigest)
	if err != nil {
		return nil, fmt.Errorf("image signature: %w", err)
	}
	if payload.Optional.Version != "" && payload.Optional.Version != opts.Version {
		return nil, fmt.Errorf("image signature version %q does not match %q", payload.Optional.Version, opts.Version)
	}
	if payload.Optional.Commit != "" && payload.Optional.Commit != opts.Commit {
		return nil, fmt.Errorf("image signature commit %q does not match %q", payload.Optional.Commit, opts.Commit)
	}
	if err := validateProvenanceFile(opts.ImageProvenanceFile, opts.Repository, opts.IndexDigest, opts.Version, opts.Commit, opts.Platforms); err != nil {
		return nil, err
	}
	images, err := loadImagesFile(opts.ImagesFile)
	if err != nil {
		return nil, err
	}
	if err := validateImageEntries(images, opts); err != nil {
		return nil, err
	}
	olmReport, err := olm.Validate(olm.Options{OLMDir: opts.OLMDir, CRDDir: opts.CRDDir, Version: opts.Version})
	if err != nil {
		return nil, fmt.Errorf("OLM validation: %w", err)
	}
	vulnIdx, err := vulndb.ValidateDir(opts.VulnDBDir, vulndb.ValidateOptions{Now: now, MaxAge: vulndb.DefaultMaxAge})
	if err != nil {
		return nil, fmt.Errorf("vulnerability database: %w", err)
	}
	// Validate manifest hardening plus Helm chart.
	for _, f := range []string{filepath.Join(opts.ManagerDir, "manager.yaml"), opts.WebhookFile, filepath.Join(opts.OLMDir, "csv.yaml")} {
		if errs := hardening.ValidateManifestFile(f); len(errs) > 0 {
			return nil, fmt.Errorf("hardening: %s", strings.Join(errs, "; "))
		}
	}
	if errs := hardening.ValidateHelmChart(opts.ChartDir); len(errs) > 0 {
		return nil, fmt.Errorf("helm hardening: %s", strings.Join(errs, "; "))
	}
	if errs, err := hardening.CheckNoLatest([]string{opts.ManagerDir, opts.CRDDir, opts.WebhookFile, opts.OLMDir}); err != nil {
		return nil, err
	} else if len(errs) > 0 {
		return nil, fmt.Errorf("no-latest check: %s", strings.Join(errs, "; "))
	}
	// Chart metadata.
	chartMeta, err := yamlutil.ParseOne(filepath.Join(opts.ChartDir, "Chart.yaml"))
	if err != nil {
		return nil, err
	}
	chartName := yamlutil.String(chartMeta, "name")
	chartVersion := yamlutil.String(chartMeta, "version")
	chartAppVersion := yamlutil.String(chartMeta, "appVersion")
	if chartName == "" || chartVersion == "" {
		return nil, fmt.Errorf("chart Chart.yaml requires name and version")
	}
	if chartAppVersion != "" && chartAppVersion != opts.Version {
		return nil, fmt.Errorf("chart appVersion %q does not match release version %q", chartAppVersion, opts.Version)
	}
	chartDigest, err := digest.OfDir(opts.ChartDir)
	if err != nil {
		return nil, err
	}

	outParent := filepath.Dir(opts.OutDir)
	if err := os.MkdirAll(outParent, 0o755); err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp(outParent, ".bundle-stage-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	mustMkdir := func(rel string) error { return os.MkdirAll(filepath.Join(stage, rel), 0o755) }
	for _, dir := range []string{"images", "charts", "manifests", "olm", "vuln-db", "docs/release"} {
		if err := mustMkdir(dir); err != nil {
			return nil, err
		}
	}

	// Images and archives.
	for i := range images {
		archiveSrc := filepath.Join(opts.ImageArchivesDir, images[i].Name+".tar")
		info, err := os.Stat(archiveSrc)
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("missing image archive for %s: %s", images[i].Name, archiveSrc)
		}
		dg, err := digest.OfFile(archiveSrc)
		if err != nil {
			return nil, err
		}
		relArchive := filepath.ToSlash(filepath.Join("images", images[i].Name+".tar"))
		if err := copyFile(archiveSrc, filepath.Join(stage, relArchive)); err != nil {
			return nil, err
		}
		images[i].Archive = relArchive
		images[i].ArchiveSHA256 = dg
		images[i].ArchiveSizeBytes = info.Size()
	}
	imagesJSON, err := json.MarshalIndent(ImagesManifest{SchemaVersion: SchemaVersion, Images: images}, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(stage, "images", "images.json"), append(imagesJSON, '\n'), 0o644); err != nil {
		return nil, err
	}

	// Charts.
	if err := copyTree(opts.ChartDir, filepath.Join(stage, "charts", chartName)); err != nil {
		return nil, err
	}
	chartsIdx, _ := json.MarshalIndent(ChartsIndex{SchemaVersion: SchemaVersion, Charts: []ChartEntry{{
		Name: chartName, Version: chartVersion, AppVersion: chartAppVersion, Digest: chartDigest, Path: "charts/" + chartName,
	}}}, "", "  ")
	if err := os.WriteFile(filepath.Join(stage, "charts", "index.json"), append(chartsIdx, '\n'), 0o644); err != nil {
		return nil, err
	}

	// Manifests.
	if err := copyTree(opts.CRDDir, filepath.Join(stage, "manifests", "crd")); err != nil {
		return nil, err
	}
	if err := copyFile(opts.RBACFile, filepath.Join(stage, "manifests", "rbac", "role.yaml")); err != nil {
		return nil, err
	}
	if err := copyFile(opts.WebhookFile, filepath.Join(stage, "manifests", "webhook", "webhook.yaml")); err != nil {
		return nil, err
	}
	if err := copyTree(opts.ManagerDir, filepath.Join(stage, "manifests", "operator")); err != nil {
		return nil, err
	}

	// OLM bundle.
	for _, rel := range []string{"csv.yaml", "prerequisites.yaml", "bundle/metadata/annotations.yaml"} {
		if err := copyFile(filepath.Join(opts.OLMDir, filepath.FromSlash(rel)), filepath.Join(stage, "olm", filepath.FromSlash(rel))); err != nil {
			return nil, err
		}
	}
	csvDigest, err := digest.OfFile(filepath.Join(opts.OLMDir, "csv.yaml"))
	if err != nil {
		return nil, err
	}
	olmIdx, _ := json.MarshalIndent(OLMIndex{
		SchemaVersion: SchemaVersion, PackageName: olmReport.PackageName, Version: olmReport.Version,
		Channels: olmReport.Channels, CSVDigest: csvDigest,
	}, "", "  ")
	if err := os.WriteFile(filepath.Join(stage, "olm", "olm-index.json"), append(olmIdx, '\n'), 0o644); err != nil {
		return nil, err
	}

	// Vulnerability DB snapshot.
	if err := copyTree(opts.VulnDBDir, filepath.Join(stage, "vuln-db")); err != nil {
		return nil, err
	}
	vuln := vulnSummary(vulnIdx)

	// Docs.
	docFiles := map[string]string{
		"air-gapped-refresh.md":        filepath.Join(opts.DocsDir, "air-gapped-refresh.md"),
		"release-runbook.md":           filepath.Join(opts.DocsDir, "release-runbook.md"),
		"distribution-packaging.md":    filepath.Join(opts.DocsDir, "distribution-packaging.md"),
		"trust-anchor-key-rotation.md": filepath.Join(opts.DocsDir, "trust-anchor-key-rotation.md"),
		"README.md":                    filepath.Join(opts.DocsDir, "README.md"),
		"rbac-matrix.md":               filepath.Join(opts.DocsDir, "rbac-matrix.md"),
	}
	for name, src := range docFiles {
		if _, err := os.Stat(src); err != nil {
			if name == "rbac-matrix.md" {
				continue
			}
			return nil, fmt.Errorf("required doc missing: %s", src)
		}
		if err := copyFile(src, filepath.Join(stage, "docs", name)); err != nil {
			return nil, err
		}
	}
	if err := copyFile(opts.SecurityFile, filepath.Join(stage, "docs", "SECURITY.md")); err != nil {
		return nil, fmt.Errorf("SECURITY.md: %w", err)
	}
	sbomDigestOfFile := digest.OfBytes(sbomBytes)
	imgSigDigest := digest.OfBytes(imgSigBytes)
	sbomRef := fmt.Sprintf("oci://%s-sbom@sha256:%s", opts.Repository, digest.HexOf(sbomDigestOfFile))
	imgSigRef := fmt.Sprintf("oci://%s-signatures@sha256:%s", opts.Repository, digest.HexOf(imgSigDigest))
	if err := os.WriteFile(filepath.Join(stage, "docs", "release", "sbom.json"), sbomBytes, 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(stage, "docs", "release", "signature.json"), imgSigBytes, 0o644); err != nil {
		return nil, err
	}
	provBytes, err := os.ReadFile(opts.ImageProvenanceFile)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(stage, "docs", "release", "provenance.json"), provBytes, 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(stage, ProvenanceFile), provBytes, 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(stage, "docs", "release-notes.md"), []byte(releaseNotes(opts, vuln, sbomRef, imgSigRef)), 0o644); err != nil {
		return nil, err
	}
	if opts.UpgradeFixtureDir != "" {
		if err := copyTree(opts.UpgradeFixtureDir, filepath.Join(stage, "docs", "upgrade", "previous-minor")); err != nil {
			return nil, fmt.Errorf("upgrade fixture: %w", err)
		}
	}

	// Bundle index and checksums.
	artifacts, err := collectArtifacts(stage, true)
	if err != nil {
		return nil, err
	}
	idx := Index{
		SchemaVersion:       SchemaVersion,
		Version:             opts.Version,
		Commit:              opts.Commit,
		Repository:          opts.Repository,
		OperatorImageDigest: opts.IndexDigest,
		OperatorPlatforms:   opts.Platforms,
		License:             "Apache-2.0",
		CreatedAt:           now.UTC().Format(time.RFC3339),
		RefreshSchedule:     DefaultRefreshSchedule(),
		VulnDB:              vuln,
		SBOMRef:             sbomRef,
		ImageSignatureRef:   imgSigRef,
		Artifacts:           artifacts,
		ChecksumsFile:       ChecksumsFile,
		SignatureFile:       SignatureFile,
	}
	idxBytes, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(stage, IndexFile), append(idxBytes, '\n'), 0o644); err != nil {
		return nil, err
	}
	excluded := map[string]bool{}
	for k, v := range ChecksumExcluded {
		excluded[k] = v
	}
	if _, err := digest.WriteChecksums(stage, filepath.Join(stage, ChecksumsFile), excluded); err != nil {
		return nil, err
	}
	checksumsBytes, err := os.ReadFile(filepath.Join(stage, ChecksumsFile))
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(stage, "docs", "release", "checksums.txt"), checksumsBytes, 0o644); err != nil {
		return nil, err
	}
	sigEnv, err := signing.SignArtifact(priv, opts.KeyID, ChecksumsFile, checksumsBytes)
	if err != nil {
		return nil, err
	}
	sigBytes, err := signing.Encode(sigEnv)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(stage, SignatureFile), sigBytes, 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(stage, "docs", "release", "bundle-signature.json"), sigBytes, 0o644); err != nil {
		return nil, err
	}
	// Validate the assembled bundle before publishing it atomically.
	if _, err := Validate(ValidateOptions{Dir: stage, TrustAnchorPath: opts.TrustAnchorPath, Now: now}); err != nil {
		return nil, fmt.Errorf("assembled bundle failed validation: %w", err)
	}
	if err := vulndb.SwapDir(stage, opts.OutDir); err != nil {
		return nil, err
	}
	return &idx, nil
}

// ValidateOptions configures bundle validation.
type ValidateOptions struct {
	Dir             string
	TrustAnchorPath string
	Now             time.Time
	MaxVulnDBAge    time.Duration
	RequireScanners []string
	ExpectedVersion string
}

func loadIndex(dir string) (*Index, error) {
	raw, err := os.ReadFile(filepath.Join(dir, IndexFile))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", IndexFile, err)
	}
	var idx Index
	if err := json.Unmarshal(raw, &idx); err != nil {
		return nil, fmt.Errorf("parse %s: %w", IndexFile, err)
	}
	if err := idx.validateFields(); err != nil {
		return nil, err
	}
	return &idx, nil
}

func (idx *Index) validateFields() error {
	if idx.SchemaVersion != SchemaVersion {
		return fmt.Errorf("bundle index schemaVersion %d unsupported (want %d)", idx.SchemaVersion, SchemaVersion)
	}
	if err := validVersion(idx.Version); err != nil {
		return fmt.Errorf("bundle index version: %w", err)
	}
	if len(idx.Commit) != 40 {
		return fmt.Errorf("bundle index commit %q must be 40 hex chars", idx.Commit)
	}
	if idx.Repository == "" || IsExternalRegistry(idx.Repository) {
		return fmt.Errorf("bundle index repository %q must be an internal registry reference", idx.Repository)
	}
	if err := digest.ValidateFormat(idx.OperatorImageDigest); err != nil {
		return fmt.Errorf("bundle index operatorImageDigest: %w", err)
	}
	for _, p := range []string{"linux/amd64", "linux/arm64"} {
		if err := digest.ValidateFormat(idx.OperatorPlatforms[p]); err != nil {
			return fmt.Errorf("bundle index operatorPlatforms[%s]: %w", p, err)
		}
	}
	if idx.License != "Apache-2.0" {
		return fmt.Errorf("bundle index license %q must be Apache-2.0", idx.License)
	}
	if _, err := time.Parse(time.RFC3339, idx.CreatedAt); err != nil {
		return fmt.Errorf("bundle index createdAt must be RFC3339: %w", err)
	}
	if idx.RefreshedAt != "" {
		if _, err := time.Parse(time.RFC3339, idx.RefreshedAt); err != nil {
			return fmt.Errorf("bundle index refreshedAt must be RFC3339: %w", err)
		}
	}
	if idx.RefreshSchedule.Security != "weekly" || idx.RefreshSchedule.General != "monthly" || idx.RefreshSchedule.Owner == "" {
		return fmt.Errorf("bundle index refreshSchedule must record weekly security, monthly general and an owner")
	}
	if idx.ChecksumsFile != ChecksumsFile || idx.SignatureFile != SignatureFile {
		return fmt.Errorf("bundle index checksumsFile/signatureFile must be %s/%s", ChecksumsFile, SignatureFile)
	}
	if len(idx.Artifacts) == 0 {
		return fmt.Errorf("bundle index artifacts must not be empty")
	}
	for _, ref := range []struct{ name, val string }{{"sbomRef", idx.SBOMRef}, {"imageSignatureRef", idx.ImageSignatureRef}} {
		at := strings.LastIndex(ref.val, "@sha256:")
		if at < 0 {
			return fmt.Errorf("bundle index %s %q must be digest-pinned", ref.name, ref.val)
		}
		if err := digest.ValidateFormat(ref.val[at+1:]); err != nil {
			return fmt.Errorf("bundle index %s: %w", ref.name, err)
		}
		if strings.Contains(ref.val, "latest") {
			return fmt.Errorf("bundle index %s must not use latest", ref.name)
		}
	}
	return nil
}

// Validate verifies the complete bundle: layout, checksums completeness,
// trust-anchor signature, image/signature/SBOM/provenance bindings, hardening,
// OLM, vulnerability database freshness and docs presence.
func Validate(opts ValidateOptions) (*Index, error) {
	if opts.Dir == "" {
		return nil, fmt.Errorf("bundle dir is required")
	}
	if opts.TrustAnchorPath == "" {
		return nil, fmt.Errorf("trust anchor path is required")
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	anchor, err := trust.Load(opts.TrustAnchorPath)
	if err != nil {
		return nil, err
	}
	for _, rel := range []string{"images", "charts", "manifests", "olm", "vuln-db", "docs"} {
		info, err := os.Stat(filepath.Join(opts.Dir, rel))
		if err != nil || !info.IsDir() {
			return nil, fmt.Errorf("bundle missing required directory %s/", rel)
		}
	}
	idx, err := loadIndex(opts.Dir)
	if err != nil {
		return nil, err
	}
	if opts.ExpectedVersion != "" && idx.Version != opts.ExpectedVersion {
		return nil, fmt.Errorf("bundle version %q does not match expected %q", idx.Version, opts.ExpectedVersion)
	}
	// Checksums completeness + copies.
	checksumsPath := filepath.Join(opts.Dir, ChecksumsFile)
	if _, err := digest.VerifyChecksums(opts.Dir, checksumsPath, ChecksumExcluded); err != nil {
		return nil, err
	}
	checksumsBytes, err := os.ReadFile(checksumsPath)
	if err != nil {
		return nil, err
	}
	copyChecksums, err := os.ReadFile(filepath.Join(opts.Dir, "docs", "release", "checksums.txt"))
	if err != nil {
		return nil, fmt.Errorf("docs/release/checksums.txt missing: %w", err)
	}
	if string(copyChecksums) != string(checksumsBytes) {
		return nil, fmt.Errorf("docs/release/checksums.txt does not match root %s", ChecksumsFile)
	}
	sigBytes, err := os.ReadFile(filepath.Join(opts.Dir, SignatureFile))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", SignatureFile, err)
	}
	copySig, err := os.ReadFile(filepath.Join(opts.Dir, "docs", "release", "bundle-signature.json"))
	if err != nil {
		return nil, fmt.Errorf("docs/release/bundle-signature.json missing: %w", err)
	}
	if string(copySig) != string(sigBytes) {
		return nil, fmt.Errorf("docs/release/bundle-signature.json does not match root %s", SignatureFile)
	}
	env, err := signing.Decode(sigBytes)
	if err != nil {
		return nil, err
	}
	if _, err := signing.VerifyArtifact(anchor, now, env, ChecksumsFile, checksumsBytes); err != nil {
		return nil, fmt.Errorf("bundle signature: %w", err)
	}
	// Index artifacts must exist and match.
	for _, a := range idx.Artifacts {
		clean, err := digest.CleanRel(a.Path)
		if err != nil || clean != a.Path {
			return nil, fmt.Errorf("bundle index artifact path %q is invalid", a.Path)
		}
		full := filepath.Join(opts.Dir, filepath.FromSlash(a.Path))
		info, err := os.Stat(full)
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("bundle index artifact %q missing", a.Path)
		}
		got, err := digest.OfFile(full)
		if err != nil {
			return nil, err
		}
		if got != a.SHA256 || info.Size() != a.SizeBytes {
			return nil, fmt.Errorf("bundle index artifact %q digest/size mismatch", a.Path)
		}
	}
	// Provenance.
	if err := validateProvenanceFile(filepath.Join(opts.Dir, ProvenanceFile), idx.Repository, idx.OperatorImageDigest, idx.Version, idx.Commit, idx.OperatorPlatforms); err != nil {
		return nil, err
	}
	rootProv, _ := os.ReadFile(filepath.Join(opts.Dir, ProvenanceFile))
	copyProv, err := os.ReadFile(filepath.Join(opts.Dir, "docs", "release", "provenance.json"))
	if err != nil || string(rootProv) != string(copyProv) {
		return nil, fmt.Errorf("docs/release/provenance.json missing or differs from root provenance")
	}
	// Images manifest and archives.
	var im ImagesManifest
	raw, err := os.ReadFile(filepath.Join(opts.Dir, "images", "images.json"))
	if err != nil {
		return nil, fmt.Errorf("images/images.json: %w", err)
	}
	if err := json.Unmarshal(raw, &im); err != nil {
		return nil, fmt.Errorf("parse images/images.json: %w", err)
	}
	if im.SchemaVersion != SchemaVersion {
		return nil, fmt.Errorf("images/images.json schemaVersion unsupported")
	}
	if err := validateImageEntries(im.Images, BuildOptions{Repository: idx.Repository, Version: idx.Version, IndexDigest: idx.OperatorImageDigest}); err != nil {
		return nil, err
	}
	for _, img := range im.Images {
		if img.Archive == "" {
			return nil, fmt.Errorf("image %s has no archive", img.Name)
		}
		clean, err := digest.CleanRel(img.Archive)
		if err != nil || !strings.HasPrefix(clean, "images/") {
			return nil, fmt.Errorf("image %s archive path %q invalid", img.Name, img.Archive)
		}
		full := filepath.Join(opts.Dir, filepath.FromSlash(clean))
		info, err := os.Stat(full)
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("image %s archive %q missing", img.Name, img.Archive)
		}
		got, err := digest.OfFile(full)
		if err != nil {
			return nil, err
		}
		if got != img.ArchiveSHA256 || info.Size() != img.ArchiveSizeBytes {
			return nil, fmt.Errorf("image %s archive %q digest/size mismatch", img.Name, img.Archive)
		}
	}
	// Charts.
	var charts ChartsIndex
	raw, err = os.ReadFile(filepath.Join(opts.Dir, "charts", "index.json"))
	if err != nil {
		return nil, fmt.Errorf("charts/index.json: %w", err)
	}
	if err := json.Unmarshal(raw, &charts); err != nil {
		return nil, fmt.Errorf("parse charts/index.json: %w", err)
	}
	if charts.SchemaVersion != SchemaVersion || len(charts.Charts) == 0 {
		return nil, fmt.Errorf("charts/index.json must list at least one chart")
	}
	for _, c := range charts.Charts {
		if c.Name == "" || c.Version == "" || c.Path == "" {
			return nil, fmt.Errorf("chart entry incomplete")
		}
		clean, err := digest.CleanRel(c.Path)
		if err != nil || !strings.HasPrefix(clean, "charts/") {
			return nil, fmt.Errorf("chart %s path %q invalid", c.Name, c.Path)
		}
		d, err := digest.OfDir(filepath.Join(opts.Dir, filepath.FromSlash(clean)))
		if err != nil {
			return nil, err
		}
		if d != c.Digest {
			return nil, fmt.Errorf("chart %s digest mismatch", c.Name)
		}
	}
	// Manifests present + hardening + no latest.
	for _, rel := range []string{"manifests/crd", "manifests/rbac/role.yaml", "manifests/webhook/webhook.yaml", "manifests/operator/manager.yaml"} {
		if _, err := os.Stat(filepath.Join(opts.Dir, filepath.FromSlash(rel))); err != nil {
			return nil, fmt.Errorf("bundle missing %s", rel)
		}
	}
	if err := filepath.WalkDir(filepath.Join(opts.Dir, "manifests"), func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(p))
		if ext == ".yaml" || ext == ".yml" {
			if errs := hardening.ValidateManifestFile(p); len(errs) > 0 {
				return fmt.Errorf("manifest hardening %s: %s", p, strings.Join(errs, "; "))
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if errs, err := hardening.CheckNoLatest([]string{filepath.Join(opts.Dir, "manifests"), filepath.Join(opts.Dir, "olm"), filepath.Join(opts.Dir, "charts"), filepath.Join(opts.Dir, "images", "images.json")}); err != nil {
		return nil, err
	} else if len(errs) > 0 {
		return nil, fmt.Errorf("no-latest violations: %s", strings.Join(errs, "; "))
	}
	// OLM bundle.
	if _, err := olm.Validate(olm.Options{OLMDir: filepath.Join(opts.Dir, "olm"), CRDDir: filepath.Join(opts.Dir, "manifests", "crd"), Version: idx.Version}); err != nil {
		return nil, fmt.Errorf("bundle OLM: %w", err)
	}
	// Vulnerability DB.
	vulnIdx, err := vulndb.ValidateDir(filepath.Join(opts.Dir, "vuln-db"), vulndb.ValidateOptions{
		Now: now, MaxAge: opts.MaxVulnDBAge, RequireScanners: opts.RequireScanners,
	})
	if err != nil {
		return nil, fmt.Errorf("bundle vuln-db: %w", err)
	}
	if len(idx.VulnDB.Databases) != len(vulnIdx.Databases) {
		return nil, fmt.Errorf("bundle index vuln-db summary does not match vuln-db/index.json")
	}
	for i, db := range vulnIdx.Databases {
		s := idx.VulnDB.Databases[i]
		if s.Scanner != db.Scanner || s.DBVersion != db.DBVersion || s.PublishedAt != db.PublishedAt || s.DBType != db.DBType {
			return nil, fmt.Errorf("bundle index vuln-db summary mismatch for %s", db.Scanner)
		}
	}
	// Docs and release copies.
	for _, rel := range []string{
		"docs/air-gapped-refresh.md", "docs/release-runbook.md", "docs/distribution-packaging.md",
		"docs/SECURITY.md", "docs/release-notes.md", "docs/release/sbom.json",
		"docs/release/signature.json", "docs/release/provenance.json",
	} {
		if info, err := os.Stat(filepath.Join(opts.Dir, filepath.FromSlash(rel))); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return nil, fmt.Errorf("bundle missing required doc %s", rel)
		}
	}
	sbomRaw, err := os.ReadFile(filepath.Join(opts.Dir, "docs", "release", "sbom.json"))
	if err != nil {
		return nil, err
	}
	bom, err := sbom.Parse(sbomRaw)
	if err != nil {
		return nil, err
	}
	if err := sbom.Validate(bom, &sbom.Expectation{
		Repository: idx.Repository, IndexDigest: idx.OperatorImageDigest, Version: idx.Version,
		RequireKinds: []string{"helm-chart", "kubernetes-manifests"},
	}); err != nil {
		return nil, fmt.Errorf("bundle SBOM: %w", err)
	}
	wantSBOMRef := fmt.Sprintf("oci://%s-sbom@sha256:%s", idx.Repository, digest.HexOf(digest.OfBytes(sbomRaw)))
	if idx.SBOMRef != wantSBOMRef {
		return nil, fmt.Errorf("bundle index sbomRef %q does not match SBOM digest (%q)", idx.SBOMRef, wantSBOMRef)
	}
	imgSigRaw, err := os.ReadFile(filepath.Join(opts.Dir, "docs", "release", "signature.json"))
	if err != nil {
		return nil, err
	}
	imgEnv, err := signing.Decode(imgSigRaw)
	if err != nil {
		return nil, err
	}
	imgPayload, err := signing.VerifyImage(anchor, now, imgEnv, idx.Repository, idx.OperatorImageDigest)
	if err != nil {
		return nil, fmt.Errorf("bundle image signature: %w", err)
	}
	if imgPayload.Optional.Version != "" && imgPayload.Optional.Version != idx.Version {
		return nil, fmt.Errorf("bundle image signature version mismatch")
	}
	if imgPayload.Optional.Commit != "" && imgPayload.Optional.Commit != idx.Commit {
		return nil, fmt.Errorf("bundle image signature commit mismatch")
	}
	wantImgSigRef := fmt.Sprintf("oci://%s-signatures@sha256:%s", idx.Repository, digest.HexOf(digest.OfBytes(imgSigRaw)))
	if idx.ImageSignatureRef != wantImgSigRef {
		return nil, fmt.Errorf("bundle index imageSignatureRef %q does not match image signature digest (%q)", idx.ImageSignatureRef, wantImgSigRef)
	}
	return idx, nil
}

// ImportOptions configures offline bundle import.
type ImportOptions struct {
	BundleDir       string
	TargetDir       string
	TrustAnchorPath string
	Now             time.Time
	MaxVulnDBAge    time.Duration
	Offline         bool
}

// ImportReport records a verified offline import.
type ImportReport struct {
	BundleVersion     string `json:"bundleVersion"`
	Commit            string `json:"commit"`
	ImportedAt        string `json:"importedAt"`
	Target            string `json:"target"`
	ChecksumsVerified bool   `json:"checksumsVerified"`
	SignatureVerified bool   `json:"signatureVerified"`
	VulnDBVerified    bool   `json:"vulnDbVerified"`
	ArtifactsCopied   int    `json:"artifactsCopied"`
	NetworkFetches    int    `json:"networkFetches"`
	Offline           bool   `json:"offline"`
}

// Import verifies a bundle and copies it to an offline import target without
// any network access. It fails closed when --offline is not set.
func Import(opts ImportOptions) (ImportReport, error) {
	if !opts.Offline {
		return ImportReport{}, fmt.Errorf("bundle import is offline-only: --offline is required (no network fetch is ever attempted)")
	}
	if opts.BundleDir == "" || opts.TargetDir == "" {
		return ImportReport{}, fmt.Errorf("bundle dir and target dir are required")
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	idx, err := Validate(ValidateOptions{
		Dir: opts.BundleDir, TrustAnchorPath: opts.TrustAnchorPath, Now: now, MaxVulnDBAge: opts.MaxVulnDBAge,
	})
	if err != nil {
		return ImportReport{}, err
	}
	absBundle, err := filepath.Abs(opts.BundleDir)
	if err != nil {
		return ImportReport{}, err
	}
	absTarget, err := filepath.Abs(opts.TargetDir)
	if err != nil {
		return ImportReport{}, err
	}
	if absTarget == absBundle || strings.HasPrefix(absTarget+string(os.PathSeparator), absBundle+string(os.PathSeparator)) {
		return ImportReport{}, fmt.Errorf("import target %s must not be inside the bundle", opts.TargetDir)
	}
	parent := filepath.Dir(absTarget)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return ImportReport{}, err
	}
	stage, err := os.MkdirTemp(parent, ".bundle-import-*")
	if err != nil {
		return ImportReport{}, err
	}
	defer os.RemoveAll(stage)
	for _, rel := range []string{"images", "charts", "manifests", "olm", "vuln-db", "docs", IndexFile, ChecksumsFile, SignatureFile, ProvenanceFile} {
		src := filepath.Join(absBundle, rel)
		info, err := os.Stat(src)
		if err != nil {
			return ImportReport{}, err
		}
		if info.IsDir() {
			if err := copyTree(src, filepath.Join(stage, rel)); err != nil {
				return ImportReport{}, err
			}
		} else {
			if err := copyFile(src, filepath.Join(stage, rel)); err != nil {
				return ImportReport{}, err
			}
		}
	}
	// Re-validate the staged copy using the trust anchor (not bundle keys).
	if _, err := Validate(ValidateOptions{
		Dir: stage, TrustAnchorPath: opts.TrustAnchorPath, Now: now, MaxVulnDBAge: opts.MaxVulnDBAge,
	}); err != nil {
		return ImportReport{}, fmt.Errorf("staged import validation: %w", err)
	}
	report := ImportReport{
		BundleVersion: idx.Version, Commit: idx.Commit, ImportedAt: now.UTC().Format(time.RFC3339),
		Target: opts.TargetDir, ChecksumsVerified: true, SignatureVerified: true, VulnDBVerified: true,
		ArtifactsCopied: len(idx.Artifacts), NetworkFetches: 0, Offline: true,
	}
	reportBytes, _ := json.MarshalIndent(report, "", "  ")
	if err := os.WriteFile(filepath.Join(stage, ImportReportFile), append(reportBytes, '\n'), 0o644); err != nil {
		return ImportReport{}, err
	}
	if err := vulndb.SwapDir(stage, absTarget); err != nil {
		return ImportReport{}, err
	}
	return report, nil
}

// RefreshOptions configures a scheduled bundle refresh.
type RefreshOptions struct {
	BundleDir       string
	MirrorDir       string
	Schedule        string // security | general
	TrustAnchorPath string
	SigningKeyFile  string
	KeyID           string
	Now             time.Time
}

// RefreshReport reports a refresh result.
type RefreshReport struct {
	Schedule        string `json:"schedule"`
	Result          string `json:"result"` // updated | unchanged
	BundleVersion   string `json:"bundleVersion"`
	ChecksumsDigest string `json:"checksumsDigest"`
	VulnDBGenerated string `json:"vulnDbGeneratedAt"`
	RefreshedAt     string `json:"refreshedAt"`
}

func scheduleMaxAge(schedule string) (time.Duration, error) {
	switch schedule {
	case "security":
		return 7 * 24 * time.Hour, nil
	case "general":
		return 31 * 24 * time.Hour, nil
	default:
		return 0, fmt.Errorf("refresh schedule %q must be security or general", schedule)
	}
}

// Refresh fetches a validated vulnerability DB snapshot from the offline
// mirror, rebuilds and re-signs the bundle atomically, and updates the bundle
// index. Missing/invalid DB mirrors fail closed and leave the bundle intact;
// an unchanged DB snapshot is idempotent (result=unchanged).
func Refresh(opts RefreshOptions) (RefreshReport, error) {
	if opts.BundleDir == "" || opts.MirrorDir == "" {
		return RefreshReport{}, fmt.Errorf("bundle dir and mirror dir are required")
	}
	maxAge, err := scheduleMaxAge(opts.Schedule)
	if err != nil {
		return RefreshReport{}, err
	}
	if opts.TrustAnchorPath == "" || opts.SigningKeyFile == "" || opts.KeyID == "" {
		return RefreshReport{}, fmt.Errorf("trust anchor, signing key and key ID are required")
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if _, err := trust.Load(opts.TrustAnchorPath); err != nil {
		return RefreshReport{}, err
	}
	priv, err := signing.LoadPrivateKey(opts.SigningKeyFile)
	if err != nil {
		return RefreshReport{}, err
	}
	// Validate existing bundle structure/checksums/signature while tolerating a
	// stale DB snapshot (that is what refresh repairs).
	oldIdx, err := Validate(ValidateOptions{
		Dir: opts.BundleDir, TrustAnchorPath: opts.TrustAnchorPath, Now: now, MaxVulnDBAge: 100 * 365 * 24 * time.Hour,
	})
	if err != nil {
		return RefreshReport{}, fmt.Errorf("existing bundle invalid: %w", err)
	}
	oldChecksums, err := os.ReadFile(filepath.Join(opts.BundleDir, ChecksumsFile))
	if err != nil {
		return RefreshReport{}, err
	}
	// Fetch and validate the mirror DB into a temp directory first; failure
	// leaves the existing bundle untouched.
	fetchStage, err := os.MkdirTemp(filepath.Dir(opts.BundleDir), ".vuln-db-fetch-*")
	if err != nil {
		return RefreshReport{}, err
	}
	defer os.RemoveAll(fetchStage)
	newVuln, err := vulndb.Fetch(opts.MirrorDir, filepath.Join(fetchStage, "vuln-db"), vulndb.ValidateOptions{Now: now, MaxAge: maxAge})
	if err != nil {
		return RefreshReport{}, fmt.Errorf("refresh refused: %w", err)
	}
	oldVuln, err := vulndb.Load(filepath.Join(opts.BundleDir, "vuln-db"))
	if err != nil {
		return RefreshReport{}, err
	}
	if vulndb.DatabasesEqual(oldVuln.Databases, newVuln.Databases) {
		return RefreshReport{
			Schedule: opts.Schedule, Result: "unchanged", BundleVersion: oldIdx.Version,
			ChecksumsDigest: digest.OfBytes(oldChecksums), VulnDBGenerated: newVuln.GeneratedAt,
			RefreshedAt: now.UTC().Format(time.RFC3339),
		}, nil
	}
	// Build the refreshed bundle in a staging copy.
	stageParent := filepath.Dir(opts.BundleDir)
	stage, err := os.MkdirTemp(stageParent, ".bundle-refresh-*")
	if err != nil {
		return RefreshReport{}, err
	}
	defer os.RemoveAll(stage)
	if err := copyTree(opts.BundleDir, stage); err != nil {
		return RefreshReport{}, err
	}
	for _, rel := range []string{ChecksumsFile, SignatureFile, "docs/release/checksums.txt", "docs/release/bundle-signature.json", IndexFile} {
		_ = os.Remove(filepath.Join(stage, filepath.FromSlash(rel)))
	}
	// Replace vuln-db tree.
	if err := os.RemoveAll(filepath.Join(stage, "vuln-db")); err != nil {
		return RefreshReport{}, err
	}
	if err := copyTree(filepath.Join(fetchStage, "vuln-db"), filepath.Join(stage, "vuln-db")); err != nil {
		return RefreshReport{}, err
	}
	newIdx := *oldIdx
	newIdx.RefreshedAt = now.UTC().Format(time.RFC3339)
	newIdx.RefreshSchedule = DefaultRefreshSchedule()
	newIdx.VulnDB = vulnSummary(newVuln)
	// Update release notes vuln DB section before indexing artifacts.
	notes := filepath.Join(stage, "docs", "release-notes.md")
	if raw, err := os.ReadFile(notes); err == nil {
		updated := updateReleaseNotes(string(raw), newVuln)
		if err := os.WriteFile(notes, []byte(updated), 0o644); err != nil {
			return RefreshReport{}, err
		}
	}
	artifacts, err := collectArtifacts(stage, true)
	if err != nil {
		return RefreshReport{}, err
	}
	newIdx.Artifacts = artifacts
	idxBytes, err := json.MarshalIndent(newIdx, "", "  ")
	if err != nil {
		return RefreshReport{}, err
	}
	if err := os.WriteFile(filepath.Join(stage, IndexFile), append(idxBytes, '\n'), 0o644); err != nil {
		return RefreshReport{}, err
	}
	excluded := map[string]bool{}
	for k, v := range ChecksumExcluded {
		excluded[k] = v
	}
	if _, err := digest.WriteChecksums(stage, filepath.Join(stage, ChecksumsFile), excluded); err != nil {
		return RefreshReport{}, err
	}
	checksumsBytes, err := os.ReadFile(filepath.Join(stage, ChecksumsFile))
	if err != nil {
		return RefreshReport{}, err
	}
	if err := os.WriteFile(filepath.Join(stage, "docs", "release", "checksums.txt"), checksumsBytes, 0o644); err != nil {
		return RefreshReport{}, err
	}
	sigEnv, err := signing.SignArtifact(priv, opts.KeyID, ChecksumsFile, checksumsBytes)
	if err != nil {
		return RefreshReport{}, err
	}
	sigBytes, err := signing.Encode(sigEnv)
	if err != nil {
		return RefreshReport{}, err
	}
	if err := os.WriteFile(filepath.Join(stage, SignatureFile), sigBytes, 0o644); err != nil {
		return RefreshReport{}, err
	}
	if err := os.WriteFile(filepath.Join(stage, "docs", "release", "bundle-signature.json"), sigBytes, 0o644); err != nil {
		return RefreshReport{}, err
	}
	if _, err := Validate(ValidateOptions{
		Dir: stage, TrustAnchorPath: opts.TrustAnchorPath, Now: now, MaxVulnDBAge: maxAge,
	}); err != nil {
		return RefreshReport{}, fmt.Errorf("refreshed bundle failed validation: %w", err)
	}
	if err := vulndb.SwapDir(stage, opts.BundleDir); err != nil {
		return RefreshReport{}, err
	}
	return RefreshReport{
		Schedule: opts.Schedule, Result: "updated", BundleVersion: newIdx.Version,
		ChecksumsDigest: digest.OfBytes(checksumsBytes), VulnDBGenerated: newVuln.GeneratedAt,
		RefreshedAt: now.UTC().Format(time.RFC3339),
	}, nil
}

func updateReleaseNotes(existing string, vuln *vulndb.Index) string {
	marker := "## Vulnerability database snapshot"
	idx := strings.Index(existing, marker)
	prefix := existing
	if idx >= 0 {
		prefix = existing[:idx]
	}
	var b strings.Builder
	b.WriteString(prefix)
	b.WriteString(marker)
	b.WriteString("\n\n")
	for _, db := range vuln.Databases {
		fmt.Fprintf(&b, "- %s: %s (%s, published %s)\n", db.Scanner, db.DBVersion, db.DBType, db.PublishedAt)
	}
	b.WriteString("\n## Air-gapped install\n\nImport the bundle with `scripts/bundle-import.sh --offline --bundle <dir> --target <mirror-dir>` (verifies checksums and signatures against the pre-pinned trust anchor). Refresh cadence: weekly security, monthly general (`docs/air-gapped-refresh.md`).\n")
	return b.String()
}

// Ensure ed25519 import is used by helper signatures.
var _ ed25519.PrivateKey
