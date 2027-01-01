// Package sbom generates and validates CycloneDX 1.5 JSON SBOMs for the
// operator image index (including per-platform digests), Helm chart, manifests
// and Go module dependencies.
package sbom

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"monitoring.platform.io/distribution/internal/digest"
)

// DefaultSpecVersion is the CycloneDX spec version emitted.
const DefaultSpecVersion = "1.5"

// Hash is a CycloneDX hash entry.
type Hash struct {
	Alg     string `json:"alg"`
	Content string `json:"content"`
}

// License describes one SPDX license.
type License struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
}

// LicenseChoice is a CycloneDX license choice.
type LicenseChoice struct {
	License    *License `json:"license,omitempty"`
	Expression string   `json:"expression,omitempty"`
}

// Property is a CycloneDX name/value property.
type Property struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Component is a CycloneDX component.
type Component struct {
	Type       string          `json:"type"`
	BOMRef     string          `json:"bom-ref,omitempty"`
	Name       string          `json:"name"`
	Version    string          `json:"version,omitempty"`
	Purl       string          `json:"purl,omitempty"`
	Hashes     []Hash          `json:"hashes,omitempty"`
	Licenses   []LicenseChoice `json:"licenses,omitempty"`
	Properties []Property      `json:"properties,omitempty"`
}

// Tool is a CycloneDX tool entry.
type Tool struct {
	Vendor  string `json:"vendor"`
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Metadata is the CycloneDX metadata section.
type Metadata struct {
	Timestamp  string     `json:"timestamp"`
	Tools      []Tool     `json:"tools"`
	Component  Component  `json:"component"`
	Properties []Property `json:"properties,omitempty"`
}

// BOM is a CycloneDX JSON document.
type BOM struct {
	BOMFormat    string      `json:"bomFormat"`
	SpecVersion  string      `json:"specVersion"`
	SerialNumber string      `json:"serialNumber,omitempty"`
	Version      int         `json:"version"`
	Metadata     Metadata    `json:"metadata"`
	Components   []Component `json:"components"`
}

// GenerateOptions describes the release artifacts covered by an SBOM.
type GenerateOptions struct {
	Version      string
	Commit       string
	Repository   string
	IndexDigest  string
	Platforms    map[string]string // platform -> per-platform digest
	ChartName    string
	ChartVersion string
	ChartDigest  string
	Manifests    map[string]string // role (crd, rbac, webhook, operator) -> digest
	GoModPath    string
	DepLicenses  map[string]string // module path -> SPDX id
	Timestamp    time.Time
	License      string // artifact license, default Apache-2.0
}

// Module is a Go module requirement.
type Module struct {
	Path     string
	Version  string
	Indirect bool
}

// ParseGoMod extracts required modules from a go.mod file.
func ParseGoMod(path string) ([]Module, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open go.mod: %w", err)
	}
	defer f.Close()
	var mods []Module
	inRequire := false
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "require (") {
			inRequire = true
			continue
		}
		if inRequire {
			if line == ")" {
				inRequire = false
				continue
			}
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				mods = append(mods, Module{Path: fields[0], Version: fields[1]})
			}
			continue
		}
		if strings.HasPrefix(line, "require ") {
			fields := strings.Fields(strings.TrimPrefix(line, "require "))
			if len(fields) >= 2 {
				mods = append(mods, Module{Path: fields[0], Version: fields[1]})
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return mods, nil
}

func licenseChoices(id string) []LicenseChoice {
	if id == "" {
		return nil
	}
	return []LicenseChoice{{License: &License{ID: id}}}
}

func overallLicense(in string) string {
	if in == "" {
		return "Apache-2.0"
	}
	return in
}

func platformComponentName(base, platform string) string {
	return base + "-image-" + strings.NewReplacer("/", "-", "_", "-").Replace(platform)
}

// Generate builds a deterministic CycloneDX BOM.
func Generate(opts GenerateOptions) (BOM, error) {
	if opts.Version == "" || opts.Repository == "" {
		return BOM{}, fmt.Errorf("version and repository are required")
	}
	if err := digest.ValidateFormat(opts.IndexDigest); err != nil {
		return BOM{}, fmt.Errorf("index digest: %w", err)
	}
	for _, p := range []string{"linux/amd64", "linux/arm64"} {
		d, ok := opts.Platforms[p]
		if !ok {
			return BOM{}, fmt.Errorf("missing per-platform digest for %s", p)
		}
		if err := digest.ValidateFormat(d); err != nil {
			return BOM{}, fmt.Errorf("platform %s digest: %w", p, err)
		}
	}
	if opts.ChartName == "" || opts.ChartVersion == "" {
		return BOM{}, fmt.Errorf("chart name and version are required")
	}
	if err := digest.ValidateFormat(opts.ChartDigest); err != nil {
		return BOM{}, fmt.Errorf("chart digest: %w", err)
	}
	ts := opts.Timestamp
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	license := overallLicense(opts.License)
	repoBase := opts.Repository
	if i := strings.LastIndex(repoBase, "/"); i >= 0 {
		repoBase = repoBase[i+1:]
	}
	if repoBase == "" {
		repoBase = "operator-core"
	}
	props := []Property{
		{Name: "oci:repository", Value: opts.Repository},
		{Name: "oci:indexDigest", Value: opts.IndexDigest},
		{Name: "contract:version", Value: opts.Version},
		{Name: "contract:commit", Value: opts.Commit},
		{Name: "license", Value: license},
	}
	platforms := make([]string, 0, len(opts.Platforms))
	for p := range opts.Platforms {
		platforms = append(platforms, p)
	}
	sort.Strings(platforms)
	for _, p := range platforms {
		props = append(props, Property{Name: "oci:platformDigest:" + p, Value: opts.Platforms[p]})
	}
	mainComp := Component{
		Type:       "container",
		BOMRef:     repoBase + "-image",
		Name:       repoBase,
		Version:    opts.Version,
		Purl:       fmt.Sprintf("pkg:oci/%s@sha256:%s?repository_url=%s", repoBase, digest.HexOf(opts.IndexDigest), opts.Repository),
		Hashes:     []Hash{{Alg: "SHA-256", Content: digest.HexOf(opts.IndexDigest)}},
		Licenses:   licenseChoices(license),
		Properties: append([]Property(nil), props...),
	}
	serialSeed := sha256.Sum256([]byte(opts.Repository + "|" + opts.IndexDigest + "|" + opts.Version + "|" + opts.Commit))
	hexSeed := fmt.Sprintf("%x", serialSeed[:])
	serial := fmt.Sprintf("urn:uuid:%s-%s-5%s-a%s-%s", hexSeed[0:8], hexSeed[8:12], hexSeed[13:16], hexSeed[17:20], hexSeed[20:32])

	var components []Component
	for _, p := range platforms {
		d := opts.Platforms[p]
		components = append(components, Component{
			Type:     "container",
			BOMRef:   platformComponentName(repoBase, p),
			Name:     platformComponentName(repoBase, p),
			Version:  opts.Version,
			Purl:     fmt.Sprintf("pkg:oci/%s@sha256:%s?repository_url=%s&platform=%s", repoBase, digest.HexOf(d), opts.Repository, p),
			Hashes:   []Hash{{Alg: "SHA-256", Content: digest.HexOf(d)}},
			Licenses: licenseChoices(license),
			Properties: []Property{
				{Name: "oci:platform", Value: p},
				{Name: "oci:platformDigest", Value: d},
			},
		})
	}
	components = append(components, Component{
		Type:       "application",
		BOMRef:     opts.ChartName + "-chart",
		Name:       opts.ChartName + "-chart",
		Version:    opts.ChartVersion,
		Purl:       fmt.Sprintf("pkg:helm/%s@%s", opts.ChartName, opts.ChartVersion),
		Hashes:     []Hash{{Alg: "SHA-256", Content: digest.HexOf(opts.ChartDigest)}},
		Licenses:   licenseChoices(license),
		Properties: []Property{{Name: "artifact:kind", Value: "helm-chart"}},
	})
	roles := make([]string, 0, len(opts.Manifests))
	for r := range opts.Manifests {
		roles = append(roles, r)
	}
	sort.Strings(roles)
	for _, r := range roles {
		d := opts.Manifests[r]
		if err := digest.ValidateFormat(d); err != nil {
			return BOM{}, fmt.Errorf("manifest %s digest: %w", r, err)
		}
		components = append(components, Component{
			Type:       "file",
			BOMRef:     r + "-manifests",
			Name:       r + "-manifests",
			Version:    opts.Version,
			Hashes:     []Hash{{Alg: "SHA-256", Content: digest.HexOf(d)}},
			Licenses:   licenseChoices(license),
			Properties: []Property{{Name: "artifact:kind", Value: "kubernetes-manifests"}, {Name: "artifact:role", Value: r}},
		})
	}
	if opts.GoModPath != "" {
		mods, err := ParseGoMod(opts.GoModPath)
		if err != nil {
			return BOM{}, err
		}
		for _, m := range mods {
			lic := ""
			if opts.DepLicenses != nil {
				lic = opts.DepLicenses[m.Path]
			}
			components = append(components, Component{
				Type:     "library",
				BOMRef:   "golang:" + m.Path + "@" + m.Version,
				Name:     m.Path,
				Version:  m.Version,
				Purl:     fmt.Sprintf("pkg:golang/%s@%s", m.Path, m.Version),
				Licenses: licenseChoices(lic),
				Properties: []Property{
					{Name: "dependency:ecosystem", Value: "golang"},
				},
			})
		}
	}
	sort.Slice(components, func(i, j int) bool { return components[i].BOMRef < components[j].BOMRef })
	return BOM{
		BOMFormat:    "CycloneDX",
		SpecVersion:  DefaultSpecVersion,
		SerialNumber: serial,
		Version:      1,
		Metadata: Metadata{
			Timestamp:  ts.UTC().Format(time.RFC3339),
			Tools:      []Tool{{Vendor: "monitoring-platform", Name: "distctl", Version: "1.0.0"}},
			Component:  mainComp,
			Properties: append([]Property(nil), props...),
		},
		Components: components,
	}, nil
}

// Marshal encodes a BOM as indented JSON with a trailing newline.
func Marshal(bom BOM) ([]byte, error) {
	out, err := json.MarshalIndent(bom, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// Parse decodes a CycloneDX JSON SBOM.
func Parse(data []byte) (BOM, error) {
	var bom BOM
	if err := json.Unmarshal(data, &bom); err != nil {
		return BOM{}, fmt.Errorf("parse sbom: %w", err)
	}
	return bom, nil
}

// Expectation binds a BOM to the image/version it must describe.
type Expectation struct {
	Repository      string
	IndexDigest     string
	Version         string
	RequirePlatform []string
	RequireKinds    []string
}

func propMap(props []Property) map[string]string {
	m := map[string]string{}
	for _, p := range props {
		m[p.Name] = p.Value
	}
	return m
}

// Validate checks CycloneDX structure, per-platform digests, index binding and
// uniqueness of components.
func Validate(bom BOM, exp *Expectation) error {
	if bom.BOMFormat != "CycloneDX" {
		return fmt.Errorf("bomFormat %q must be CycloneDX", bom.BOMFormat)
	}
	switch bom.SpecVersion {
	case "1.4", "1.5", "1.6":
	default:
		return fmt.Errorf("specVersion %q unsupported (want 1.4-1.6)", bom.SpecVersion)
	}
	if bom.Version < 1 {
		return fmt.Errorf("bom version must be >= 1")
	}
	if _, err := time.Parse(time.RFC3339, bom.Metadata.Timestamp); err != nil {
		return fmt.Errorf("metadata.timestamp must be RFC3339: %w", err)
	}
	if len(bom.Metadata.Tools) == 0 {
		return fmt.Errorf("metadata.tools must not be empty")
	}
	mc := bom.Metadata.Component
	if mc.Name == "" || mc.Type == "" || mc.Version == "" {
		return fmt.Errorf("metadata.component requires name, type and version")
	}
	if len(mc.Hashes) == 0 || mc.Hashes[0].Alg != "SHA-256" || len(mc.Hashes[0].Content) != 64 {
		return fmt.Errorf("metadata.component requires a SHA-256 hash")
	}
	props := propMap(mc.Properties)
	if props["oci:repository"] == "" {
		return fmt.Errorf("metadata.component missing oci:repository")
	}
	indexDigest := props["oci:indexDigest"]
	if err := digest.ValidateFormat(indexDigest); err != nil {
		return fmt.Errorf("metadata.component oci:indexDigest: %w", err)
	}
	if mc.Hashes[0].Content != digest.HexOf(indexDigest) {
		return fmt.Errorf("metadata.component hash does not match oci:indexDigest")
	}
	requiredPlatforms := []string{"linux/amd64", "linux/arm64"}
	if exp != nil && len(exp.RequirePlatform) > 0 {
		requiredPlatforms = exp.RequirePlatform
	}
	for _, p := range requiredPlatforms {
		d := props["oci:platformDigest:"+p]
		if d == "" {
			return fmt.Errorf("sbom missing per-platform digest property oci:platformDigest:%s", p)
		}
		if err := digest.ValidateFormat(d); err != nil {
			return fmt.Errorf("oci:platformDigest:%s: %w", p, err)
		}
	}
	if exp != nil {
		if exp.Repository != "" && props["oci:repository"] != exp.Repository {
			return fmt.Errorf("sbom repository %q does not match expected %q", props["oci:repository"], exp.Repository)
		}
		if exp.IndexDigest != "" && indexDigest != exp.IndexDigest {
			return fmt.Errorf("sbom index digest %q does not match expected %q", indexDigest, exp.IndexDigest)
		}
		if exp.Version != "" && mc.Version != exp.Version {
			return fmt.Errorf("sbom version %q does not match expected %q", mc.Version, exp.Version)
		}
	}
	if len(bom.Components) == 0 {
		return fmt.Errorf("sbom has no components")
	}
	refs := map[string]bool{}
	kinds := map[string]bool{}
	roles := map[string]bool{}
	for i, c := range bom.Components {
		if c.Name == "" || c.Type == "" {
			return fmt.Errorf("component[%d] requires name and type", i)
		}
		if c.BOMRef == "" {
			return fmt.Errorf("component[%d] (%s) missing bom-ref", i, c.Name)
		}
		if refs[c.BOMRef] {
			return fmt.Errorf("duplicate bom-ref %q", c.BOMRef)
		}
		refs[c.BOMRef] = true
		for _, h := range c.Hashes {
			if h.Alg != "SHA-256" || len(h.Content) != 64 {
				return fmt.Errorf("component %s has invalid hash", c.Name)
			}
		}
		for _, l := range c.Licenses {
			if l.License == nil && l.Expression == "" {
				return fmt.Errorf("component %s has an empty license entry", c.Name)
			}
			if l.License != nil && l.License.ID == "" && l.License.Name == "" {
				return fmt.Errorf("component %s has an empty license", c.Name)
			}
		}
		cp := propMap(c.Properties)
		if cp["artifact:kind"] != "" {
			kinds[cp["artifact:kind"]] = true
		}
		if cp["artifact:role"] != "" {
			roles[cp["artifact:role"]] = true
		}
	}
	if exp != nil {
		for _, k := range exp.RequireKinds {
			if !kinds[k] {
				return fmt.Errorf("sbom missing required artifact kind %q", k)
			}
		}
	}
	return nil
}

// ValidateFile loads and validates an SBOM file.
func ValidateFile(path string, exp *Expectation) (BOM, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return BOM{}, fmt.Errorf("read sbom: %w", err)
	}
	bom, err := Parse(raw)
	if err != nil {
		return BOM{}, err
	}
	if err := Validate(bom, exp); err != nil {
		return BOM{}, err
	}
	return bom, nil
}

// ResolvePath joins path relative to root unless already absolute.
func ResolvePath(root, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(root, path)
}
