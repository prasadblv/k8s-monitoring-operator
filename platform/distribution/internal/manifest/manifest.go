// Package manifest composes and validates the Contract 28 release manifest.
// U1 supplies phase-1 build inputs (version, commit, generated CRD/RBAC/webhook
// manifests and digests); U15 is the single final writer that verifies the
// built multi-arch image, SBOM, signature and OLM bundle and writes the
// complete release manifest.
package manifest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"monitoring.platform.io/distribution/internal/digest"
	"monitoring.platform.io/distribution/internal/olm"
	"monitoring.platform.io/distribution/internal/sbom"
	"monitoring.platform.io/distribution/internal/signing"
	"monitoring.platform.io/distribution/internal/tag"
	"monitoring.platform.io/distribution/internal/trust"
)

// ManifestInput is a generated manifest ref plus its digest.
type ManifestInput struct {
	Ref    string `yaml:"ref" json:"ref"`
	Digest string `yaml:"digest" json:"digest"`
}

// ManifestsInputs are the U1-provided generated manifest refs.
type ManifestsInputs struct {
	CRD     ManifestInput `yaml:"crd"`
	RBAC    ManifestInput `yaml:"rbac"`
	Webhook ManifestInput `yaml:"webhook"`
}

// U1Inputs is the phase-1 Contract 28 handoff from U1 to U15.
type U1Inputs struct {
	Contract   string          `yaml:"contract"`
	Version    string          `yaml:"version"`
	Commit     string          `yaml:"commit"`
	Repository string          `yaml:"repository"`
	License    string          `yaml:"license"`
	Manifests  ManifestsInputs `yaml:"manifests"`
}

// ImageBuild is the multi-arch image build record produced by the build job.
type ImageBuild struct {
	Repository  string            `json:"repository"`
	Tag         string            `json:"tag"`
	Version     string            `json:"version"`
	IndexDigest string            `json:"indexDigest"`
	Commit      string            `json:"commit"`
	Platforms   map[string]string `json:"platforms"`
}

// Compatibility records the Contract 28 compatibility policy.
type Compatibility struct {
	Versioning      string `yaml:"versioning" json:"versioning"`
	VersionLabels   string `yaml:"versionLabels" json:"versionLabels"`
	AdditiveChanges string `yaml:"additiveChanges" json:"additiveChanges"`
	BreakingChanges string `yaml:"breakingChanges" json:"breakingChanges"`
}

// ReleaseManifest is the final Contract 28 release manifest written by U15.
type ReleaseManifest struct {
	Contract            string            `yaml:"contract" json:"contract"`
	Repository          string            `yaml:"repository" json:"repository"`
	Digest              string            `yaml:"digest" json:"digest"`
	Version             string            `yaml:"version" json:"version"`
	Commit              string            `yaml:"commit" json:"commit"`
	SbomRef             string            `yaml:"sbomRef" json:"sbomRef"`
	SignatureRef        string            `yaml:"signatureRef" json:"signatureRef"`
	CrdManifestsRef     string            `yaml:"crdManifestsRef" json:"crdManifestsRef"`
	RbacManifestsRef    string            `yaml:"rbacManifestsRef" json:"rbacManifestsRef"`
	WebhookManifestsRef string            `yaml:"webhookManifestsRef" json:"webhookManifestsRef"`
	OlmBundleRef        string            `yaml:"olmBundleRef" json:"olmBundleRef"`
	License             string            `yaml:"license" json:"license"`
	Platforms           map[string]string `yaml:"platforms" json:"platforms"`
	SbomDigest          string            `yaml:"sbomDigest" json:"sbomDigest"`
	SignatureDigest     string            `yaml:"signatureDigest" json:"signatureDigest"`
	Compatibility       Compatibility     `yaml:"compatibility" json:"compatibility"`
}

// ComposeOptions are the inputs to Compose.
type ComposeOptions struct {
	RepoRoot       string
	U1InputsPath   string
	ImageBuildPath string
	SBOMPath       string
	SignaturePath  string
	OLMDir         string
	OlmBundleRef   string
	SbomRef        string
	SignatureRef   string
	TrustAnchor    string
	OutPath        string
	Now            time.Time
}

func validSemver(version string) error {
	if version == "" {
		return fmt.Errorf("version is required")
	}
	if strings.HasPrefix(version, "v") {
		return fmt.Errorf("version %q must not have a leading v", version)
	}
	return tag.ValidateSemverTag("v" + version)
}

func (in U1Inputs) validate() error {
	if in.Contract != "" && in.Contract != "28" {
		return fmt.Errorf("U1 inputs contract %q must be 28", in.Contract)
	}
	if err := validSemver(in.Version); err != nil {
		return fmt.Errorf("U1 inputs version: %w", err)
	}
	if len(in.Commit) != 40 {
		return fmt.Errorf("U1 inputs commit %q must be a 40-hex git commit", in.Commit)
	}
	for _, r := range in.Commit {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return fmt.Errorf("U1 inputs commit %q must be lowercase hex", in.Commit)
		}
	}
	if in.Repository == "" {
		return fmt.Errorf("U1 inputs repository is required")
	}
	if in.License != "Apache-2.0" {
		return fmt.Errorf("U1 inputs license %q must be Apache-2.0", in.License)
	}
	for _, item := range []struct {
		name string
		in   ManifestInput
	}{
		{"crd", in.Manifests.CRD},
		{"rbac", in.Manifests.RBAC},
		{"webhook", in.Manifests.Webhook},
	} {
		if item.in.Ref == "" {
			return fmt.Errorf("U1 inputs manifests.%s.ref is required", item.name)
		}
		if err := digest.ValidateFormat(item.in.Digest); err != nil {
			return fmt.Errorf("U1 inputs manifests.%s.digest: %w", item.name, err)
		}
	}
	return nil
}

// LoadU1Inputs parses a phase-1 build inputs YAML file.
func LoadU1Inputs(path string) (U1Inputs, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return U1Inputs{}, fmt.Errorf("read U1 inputs: %w", err)
	}
	var in U1Inputs
	if err := yaml.Unmarshal(raw, &in); err != nil {
		return U1Inputs{}, fmt.Errorf("parse U1 inputs: %w", err)
	}
	return in, nil
}

// ValidateU1Inputs validates the inputs and recomputes the referenced manifest
// digests from the repository tree to detect drift.
func ValidateU1Inputs(root string, in U1Inputs) error {
	if err := in.validate(); err != nil {
		return err
	}
	for _, item := range []struct {
		name string
		in   ManifestInput
	}{
		{"crd", in.Manifests.CRD},
		{"rbac", in.Manifests.RBAC},
		{"webhook", in.Manifests.Webhook},
	} {
		clean := filepath.Clean(item.in.Ref)
		if filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") {
			return fmt.Errorf("U1 inputs manifests.%s.ref %q must be repository-relative", item.name, item.in.Ref)
		}
		full := filepath.Join(root, clean)
		actual, err := digest.OfPath(full)
		if err != nil {
			return fmt.Errorf("U1 inputs manifests.%s.ref %q: %w", item.name, item.in.Ref, err)
		}
		if actual != item.in.Digest {
			return fmt.Errorf("U1 inputs manifests.%s digest mismatch for %s: inputs %s, actual %s", item.name, item.in.Ref, item.in.Digest, actual)
		}
	}
	return nil
}

// LoadImageBuild parses an image build record.
func LoadImageBuild(path string) (ImageBuild, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ImageBuild{}, fmt.Errorf("read image build record: %w", err)
	}
	var b ImageBuild
	if err := json.Unmarshal(raw, &b); err != nil {
		return ImageBuild{}, fmt.Errorf("parse image build record: %w", err)
	}
	return b, nil
}

func (b ImageBuild) validate(in U1Inputs) error {
	if b.Repository != in.Repository {
		return fmt.Errorf("image build repository %q does not match U1 repository %q", b.Repository, in.Repository)
	}
	if b.Version != in.Version {
		return fmt.Errorf("image build version %q does not match U1 version %q", b.Version, in.Version)
	}
	if b.Tag != "v"+in.Version {
		return fmt.Errorf("image build tag %q must match v%s", b.Tag, in.Version)
	}
	if err := tag.ValidateSemverTag(b.Tag); err != nil {
		return fmt.Errorf("image build tag: %w", err)
	}
	if b.Commit != in.Commit {
		return fmt.Errorf("image build commit %q does not match U1 commit %q", b.Commit, in.Commit)
	}
	if err := digest.ValidateFormat(b.IndexDigest); err != nil {
		return fmt.Errorf("image build indexDigest: %w", err)
	}
	for _, p := range []string{"linux/amd64", "linux/arm64"} {
		d, ok := b.Platforms[p]
		if !ok {
			return fmt.Errorf("image build missing platform %s digest", p)
		}
		if err := digest.ValidateFormat(d); err != nil {
			return fmt.Errorf("image build platform %s digest: %w", p, err)
		}
	}
	if strings.Contains(b.Tag, "latest") {
		return fmt.Errorf("image build tag must not contain latest")
	}
	return nil
}

func checkRef(name, ref string) error {
	if ref == "" {
		return fmt.Errorf("%s is required", name)
	}
	if strings.Contains(ref, ":latest") || strings.HasSuffix(ref, ":latest") {
		return fmt.Errorf("%s %q must not use latest", name, ref)
	}
	at := strings.LastIndex(ref, "@sha256:")
	if at < 0 {
		return fmt.Errorf("%s %q must be digest-pinned (@sha256:)", name, ref)
	}
	return digest.ValidateFormat(ref[at+1:])
}

// Compose performs the phase-2 Contract 28 manifest write-back.
func Compose(opts ComposeOptions) (ReleaseManifest, error) {
	if opts.RepoRoot == "" {
		return ReleaseManifest{}, fmt.Errorf("repo root is required")
	}
	if opts.U1InputsPath == "" || opts.ImageBuildPath == "" || opts.SBOMPath == "" || opts.SignaturePath == "" {
		return ReleaseManifest{}, fmt.Errorf("U1 inputs, image build, SBOM and signature paths are required")
	}
	if opts.TrustAnchor == "" {
		return ReleaseManifest{}, fmt.Errorf("trust anchor path is required")
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	anchor, err := trust.Load(opts.TrustAnchor)
	if err != nil {
		return ReleaseManifest{}, err
	}
	u1, err := LoadU1Inputs(opts.U1InputsPath)
	if err != nil {
		return ReleaseManifest{}, err
	}
	if err := ValidateU1Inputs(opts.RepoRoot, u1); err != nil {
		return ReleaseManifest{}, err
	}
	img, err := LoadImageBuild(opts.ImageBuildPath)
	if err != nil {
		return ReleaseManifest{}, err
	}
	if err := img.validate(u1); err != nil {
		return ReleaseManifest{}, err
	}
	// SBOM must be CycloneDX and bind the exact image index digest/version.
	sbomBytes, err := os.ReadFile(opts.SBOMPath)
	if err != nil {
		return ReleaseManifest{}, fmt.Errorf("read SBOM: %w", err)
	}
	bom, err := sbom.Parse(sbomBytes)
	if err != nil {
		return ReleaseManifest{}, err
	}
	if err := sbom.Validate(bom, &sbom.Expectation{
		Repository:      u1.Repository,
		IndexDigest:     img.IndexDigest,
		Version:         u1.Version,
		RequireKinds:    []string{"helm-chart", "kubernetes-manifests"},
		RequirePlatform: []string{"linux/amd64", "linux/arm64"},
	}); err != nil {
		return ReleaseManifest{}, fmt.Errorf("SBOM validation: %w", err)
	}
	// Image signature must verify against the trust anchor and bind the index digest.
	sigBytes, err := os.ReadFile(opts.SignaturePath)
	if err != nil {
		return ReleaseManifest{}, fmt.Errorf("read image signature: %w", err)
	}
	env, err := signing.Decode(sigBytes)
	if err != nil {
		return ReleaseManifest{}, err
	}
	imgPayload, err := signing.VerifyImage(anchor, now, env, u1.Repository, img.IndexDigest)
	if err != nil {
		return ReleaseManifest{}, fmt.Errorf("image signature verification: %w", err)
	}
	if imgPayload.Optional.Version != "" && imgPayload.Optional.Version != u1.Version {
		return ReleaseManifest{}, fmt.Errorf("image signature binds version %q, expected %q", imgPayload.Optional.Version, u1.Version)
	}
	if imgPayload.Optional.Commit != "" && imgPayload.Optional.Commit != u1.Commit {
		return ReleaseManifest{}, fmt.Errorf("image signature binds commit %q, expected %q", imgPayload.Optional.Commit, u1.Commit)
	}
	// OLM bundle/CSV must validate and match the release version.
	olmDir := opts.OLMDir
	if olmDir == "" {
		olmDir = filepath.Join(opts.RepoRoot, "config", "olm")
	}
	crdDir := filepath.Join(opts.RepoRoot, filepath.Clean(u1.Manifests.CRD.Ref))
	if _, err := olm.Validate(olm.Options{OLMDir: olmDir, CRDDir: crdDir, Version: u1.Version}); err != nil {
		return ReleaseManifest{}, fmt.Errorf("OLM validation: %w", err)
	}
	sbomDigest := digest.OfBytes(sbomBytes)
	sigDigest := digest.OfBytes(sigBytes)
	sbomRef := opts.SbomRef
	if sbomRef == "" {
		sbomRef = fmt.Sprintf("oci://%s-sbom@sha256:%s", u1.Repository, digest.HexOf(sbomDigest))
	}
	sigRef := opts.SignatureRef
	if sigRef == "" {
		sigRef = fmt.Sprintf("oci://%s-signatures@sha256:%s", u1.Repository, digest.HexOf(sigDigest))
	}
	olmRef := opts.OlmBundleRef
	if olmRef == "" {
		olmDigest, err := digest.OfDir(olmDir)
		if err != nil {
			return ReleaseManifest{}, fmt.Errorf("OLM bundle digest: %w", err)
		}
		olmRef = fmt.Sprintf("oci://%s-olm-bundle@sha256:%s", u1.Repository, digest.HexOf(olmDigest))
	}
	for _, r := range []struct{ name, ref string }{
		{"sbomRef", sbomRef}, {"signatureRef", sigRef}, {"olmBundleRef", olmRef},
	} {
		if err := checkRef(r.name, r.ref); err != nil {
			return ReleaseManifest{}, err
		}
	}
	manifest := ReleaseManifest{
		Contract:            "28",
		Repository:          u1.Repository,
		Digest:              img.IndexDigest,
		Version:             u1.Version,
		Commit:              u1.Commit,
		SbomRef:             sbomRef,
		SignatureRef:        sigRef,
		CrdManifestsRef:     u1.Manifests.CRD.Ref,
		RbacManifestsRef:    u1.Manifests.RBAC.Ref,
		WebhookManifestsRef: u1.Manifests.Webhook.Ref,
		OlmBundleRef:        olmRef,
		License:             u1.License,
		Platforms:           img.Platforms,
		SbomDigest:          sbomDigest,
		SignatureDigest:     sigDigest,
		Compatibility: Compatibility{
			Versioning:      "semver",
			VersionLabels:   "GA APIs use 1.0.0 / Kubernetes v1; pre-1.0 APIs use 0.1.0-alpha.1 / Kubernetes v1alpha1",
			AdditiveChanges: "new fields are optional; consumers ignore unknown fields",
			BreakingChanges: "major version bump (semver) for GA 1.x APIs; pre-1.0 alpha APIs advance the pre-release version (for example 0.1.0-alpha.1 to 0.2.0-alpha.1) with a deprecation period before removal",
		},
	}
	if err := ValidateReleaseManifest(manifest); err != nil {
		return ReleaseManifest{}, err
	}
	if opts.OutPath != "" {
		data, err := MarshalManifest(manifest)
		if err != nil {
			return ReleaseManifest{}, err
		}
		if err := writeAtomic(opts.OutPath, data); err != nil {
			return ReleaseManifest{}, err
		}
	}
	return manifest, nil
}

// ValidateReleaseManifest enforces Contract 28 required fields.
func ValidateReleaseManifest(m ReleaseManifest) error {
	if m.Repository == "" {
		return fmt.Errorf("release manifest repository is required")
	}
	if err := digest.ValidateFormat(m.Digest); err != nil {
		return fmt.Errorf("release manifest digest: %w", err)
	}
	if err := validSemver(m.Version); err != nil {
		return fmt.Errorf("release manifest version: %w", err)
	}
	if m.License != "Apache-2.0" {
		return fmt.Errorf("release manifest license %q must be Apache-2.0", m.License)
	}
	for _, item := range []struct{ name, val string }{
		{"sbomRef", m.SbomRef},
		{"signatureRef", m.SignatureRef},
		{"crdManifestsRef", m.CrdManifestsRef},
		{"rbacManifestsRef", m.RbacManifestsRef},
		{"webhookManifestsRef", m.WebhookManifestsRef},
		{"olmBundleRef", m.OlmBundleRef},
	} {
		if strings.TrimSpace(item.val) == "" {
			return fmt.Errorf("release manifest %s is required", item.name)
		}
		if strings.Contains(item.val, "latest") {
			return fmt.Errorf("release manifest %s must not contain latest", item.name)
		}
	}
	for _, name := range []string{"sbomRef", "signatureRef", "olmBundleRef"} {
		ref := map[string]string{"sbomRef": m.SbomRef, "signatureRef": m.SignatureRef, "olmBundleRef": m.OlmBundleRef}[name]
		if err := checkRef(name, ref); err != nil {
			return err
		}
	}
	for _, p := range []string{"linux/amd64", "linux/arm64"} {
		if err := digest.ValidateFormat(m.Platforms[p]); err != nil {
			return fmt.Errorf("release manifest platform %s digest: %w", p, err)
		}
	}
	if m.Compatibility.Versioning == "" || m.Compatibility.VersionLabels == "" ||
		m.Compatibility.AdditiveChanges == "" || m.Compatibility.BreakingChanges == "" {
		return fmt.Errorf("release manifest compatibility fields are required")
	}
	return nil
}

// MarshalManifest serialises a release manifest to YAML.
func MarshalManifest(m ReleaseManifest) ([]byte, error) {
	out, err := yaml.Marshal(&m)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ParseManifest decodes a release manifest YAML document.
func ParseManifest(data []byte) (ReleaseManifest, error) {
	var m ReleaseManifest
	if err := yaml.Unmarshal(data, &m); err != nil {
		return ReleaseManifest{}, fmt.Errorf("parse release manifest: %w", err)
	}
	return m, nil
}

func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".manifest-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

// WriteManifestFile writes a manifest atomically.
func WriteManifestFile(path string, m ReleaseManifest) error {
	data, err := MarshalManifest(m)
	if err != nil {
		return err
	}
	return writeAtomic(path, data)
}
