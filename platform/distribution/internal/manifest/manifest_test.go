package manifest_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"monitoring.platform.io/distribution/internal/digest"
	"monitoring.platform.io/distribution/internal/manifest"
	"monitoring.platform.io/distribution/internal/sbom"
	"monitoring.platform.io/distribution/internal/signing"
	"monitoring.platform.io/distribution/internal/testsupport"
)

const (
	version = "0.1.0-alpha.1"
	commit  = "0123456789abcdef0123456789abcdef01234567"
	repo    = "registry.local/platform/operator-core"
	idxDig  = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	amdDig  = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	armDig  = "sha256:3333333333333333333333333333333333333333333333333333333333333333"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

type fixture struct {
	dir       string
	keys      testsupport.Keys
	imagePath string
	sbomPath  string
	sigPath   string
	u1Path    string
	now       time.Time
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	dir := t.TempDir()
	keys := testsupport.NewKeys(t, filepath.Join(dir, "keys"))
	f := fixture{dir: dir, keys: keys, now: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}
	f.u1Path = filepath.Join(repoRoot(t), "config", "build", "build-inputs.yaml")
	img := manifest.ImageBuild{
		Repository: repo, Tag: "v" + version, Version: version, IndexDigest: idxDig, Commit: commit,
		Platforms: map[string]string{"linux/amd64": amdDig, "linux/arm64": armDig},
	}
	imgData, _ := json.MarshalIndent(img, "", "  ")
	f.imagePath = filepath.Join(dir, "image-build.json")
	testsupport.WriteFile(t, f.imagePath, append(imgData, '\n'))
	bom, err := sbom.Generate(sbom.GenerateOptions{
		Version: version, Commit: commit, Repository: repo, IndexDigest: idxDig,
		Platforms: map[string]string{"linux/amd64": amdDig, "linux/arm64": armDig},
		ChartName: "operator-core", ChartVersion: version, ChartDigest: "sha256:" + strings.Repeat("4", 64),
		Manifests: map[string]string{"crd": "sha256:" + strings.Repeat("5", 64)},
		Timestamp: f.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	sbomData, _ := sbom.Marshal(bom)
	f.sbomPath = filepath.Join(dir, "sbom.json")
	testsupport.WriteFile(t, f.sbomPath, sbomData)
	env, err := signing.SignImage(keys.ArtifactPriv, keys.ArtifactKeyID, repo, idxDig, version, commit, "oci://sbom", []string{"linux/amd64", "linux/arm64"})
	if err != nil {
		t.Fatal(err)
	}
	sigData, _ := signing.Encode(env)
	f.sigPath = filepath.Join(dir, "signature.json")
	testsupport.WriteFile(t, f.sigPath, sigData)
	return f
}

func (f fixture) options(t *testing.T) manifest.ComposeOptions {
	return manifest.ComposeOptions{
		RepoRoot: repoRoot(t), U1InputsPath: f.u1Path, ImageBuildPath: f.imagePath,
		SBOMPath: f.sbomPath, SignaturePath: f.sigPath, OLMDir: filepath.Join(repoRoot(t), "config", "olm"),
		TrustAnchor: f.keys.AnchorFile, OutPath: filepath.Join(f.dir, "release-manifest.yaml"), Now: f.now,
	}
}

func TestComposeHappyPath(t *testing.T) {
	f := newFixture(t)
	m, err := manifest.Compose(f.options(t))
	if err != nil {
		t.Fatalf("compose failed: %v", err)
	}
	if m.Version != version || m.Digest != idxDig || m.License != "Apache-2.0" || !strings.Contains(m.OlmBundleRef, "@sha256:") {
		t.Fatalf("unexpected manifest: %+v", m)
	}
	if m.CrdManifestsRef != "config/crd/bases" || m.RbacManifestsRef != "config/rbac/role.yaml" || m.WebhookManifestsRef != "config/webhook/webhook.yaml" {
		t.Fatalf("unexpected manifest refs: %+v", m)
	}
	if !strings.HasPrefix(m.SbomRef, "oci://"+repo+"-sbom@sha256:") || !strings.HasPrefix(m.SignatureRef, "oci://"+repo+"-signatures@sha256:") {
		t.Fatalf("unexpected computed refs: %s %s", m.SbomRef, m.SignatureRef)
	}
	raw, err := os.ReadFile(f.options(t).OutPath)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := manifest.ParseManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := manifest.ValidateReleaseManifest(parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Compatibility.Versioning != "semver" {
		t.Fatalf("compatibility not set: %+v", parsed.Compatibility)
	}
	// Explicit refs accepted; latest rejected.
	o := f.options(t)
	o.SbomRef = "oci://" + repo + "-sbom@sha256:" + strings.Repeat("9", 64)
	o.SignatureRef = "oci://" + repo + "-signatures@sha256:" + strings.Repeat("8", 64)
	o.OlmBundleRef = "oci://" + repo + "-olm-bundle@sha256:" + strings.Repeat("7", 64)
	if _, err := manifest.Compose(o); err != nil {
		t.Fatalf("explicit refs should pass: %v", err)
	}
	o.SbomRef = "oci://" + repo + "-sbom:latest"
	if _, err := manifest.Compose(o); err == nil {
		t.Fatal("latest sbomRef should fail")
	}
	o = f.options(t)
	o.OlmBundleRef = "not-a-digest-ref"
	if _, err := manifest.Compose(o); err == nil {
		t.Fatal("undigested olmBundleRef should fail")
	}
}

func TestComposeRejectsMissingAndMismatchedU1Inputs(t *testing.T) {
	f := newFixture(t)
	// Missing required option paths.
	o := f.options(t)
	o.U1InputsPath = ""
	if _, err := manifest.Compose(o); err == nil {
		t.Fatal("empty U1 inputs path should fail")
	}
	o = f.options(t)
	o.TrustAnchor = ""
	if _, err := manifest.Compose(o); err == nil {
		t.Fatal("missing trust anchor should fail")
	}
	// Mutate U1 inputs copy.
	raw, _ := os.ReadFile(f.u1Path)
	mutateU1 := func(mutate func(string) string) string {
		p := filepath.Join(t.TempDir(), "u1.yaml")
		testsupport.WriteFile(t, p, []byte(mutate(string(raw))))
		return p
	}
	cases := map[string]func(string) string{
		"digest mismatch": func(s string) string {
			old := "sha256:a8dc7341c05f32fb377b68ef1d57be52003eb401ac91893028148b6804773586"
			return strings.Replace(s, old, "sha256:"+strings.Repeat("0", 64), 1)
		},
		"missing version": func(s string) string { return strings.Replace(s, "version: 0.1.0-alpha.1", "version: \"\"", 1) },
		"bad commit": func(s string) string {
			return strings.Replace(s, "commit: 0123456789abcdef0123456789abcdef01234567", "commit: zzz", 1)
		},
		"license wrong":   func(s string) string { return strings.Replace(s, "license: Apache-2.0", "license: MIT", 1) },
		"bad contract":    func(s string) string { return strings.Replace(s, "contract: \"28\"", "contract: \"1\"", 1) },
		"missing crd ref": func(s string) string { return strings.Replace(s, "ref: config/crd/bases", "ref: \"\"", 1) },
		"missing crd file": func(s string) string {
			return strings.Replace(s, "ref: config/crd/bases", "ref: config/crd/missing", 1)
		},
		"v prefixed": func(s string) string {
			return strings.Replace(s, "version: 0.1.0-alpha.1", "version: v0.1.0-alpha.1", 1)
		},
		"bad digest format": func(s string) string {
			old := "sha256:656a0018e01c03b54bdbc11d60b11cd9814468dd459925069346bb2f4e718e02"
			return strings.Replace(s, old, "sha256:short", 1)
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			o := f.options(t)
			o.U1InputsPath = mutateU1(mutate)
			if _, err := manifest.Compose(o); err == nil {
				t.Fatalf("expected failure for %s", name)
			}
		})
	}
	o = f.options(t)
	o.U1InputsPath = filepath.Join(t.TempDir(), "missing.yaml")
	if _, err := manifest.Compose(o); err == nil {
		t.Fatal("missing U1 inputs file should fail")
	}
	o = f.options(t)
	o.U1InputsPath = filepath.Join(t.TempDir(), "bad.yaml")
	testsupport.WriteFile(t, o.U1InputsPath, []byte("contract: ["))
	if _, err := manifest.Compose(o); err == nil {
		t.Fatal("malformed U1 inputs should fail")
	}
}

func TestComposeRejectsImageBuildMismatches(t *testing.T) {
	f := newFixture(t)
	base := manifest.ImageBuild{
		Repository: repo, Tag: "v" + version, Version: version, IndexDigest: idxDig, Commit: commit,
		Platforms: map[string]string{"linux/amd64": amdDig, "linux/arm64": armDig},
	}
	cases := map[string]func(*manifest.ImageBuild){
		"wrong repository":    func(b *manifest.ImageBuild) { b.Repository = "registry.local/other" },
		"wrong version":       func(b *manifest.ImageBuild) { b.Version = "9.9.9" },
		"wrong tag":           func(b *manifest.ImageBuild) { b.Tag = "latest" },
		"wrong commit":        func(b *manifest.ImageBuild) { b.Commit = strings.Repeat("f", 40) },
		"bad index digest":    func(b *manifest.ImageBuild) { b.IndexDigest = "md5:x" },
		"missing amd64":       func(b *manifest.ImageBuild) { delete(b.Platforms, "linux/amd64") },
		"missing arm64":       func(b *manifest.ImageBuild) { delete(b.Platforms, "linux/arm64") },
		"bad platform digest": func(b *manifest.ImageBuild) { b.Platforms["linux/arm64"] = "nope" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			b := base
			b.Platforms = map[string]string{"linux/amd64": amdDig, "linux/arm64": armDig}
			mutate(&b)
			raw, _ := json.Marshal(b)
			p := filepath.Join(t.TempDir(), "image.json")
			testsupport.WriteFile(t, p, raw)
			o := f.options(t)
			o.ImageBuildPath = p
			if _, err := manifest.Compose(o); err == nil {
				t.Fatalf("expected image mismatch failure for %s", name)
			}
		})
	}
	o := f.options(t)
	o.ImageBuildPath = filepath.Join(t.TempDir(), "missing.json")
	if _, err := manifest.Compose(o); err == nil {
		t.Fatal("missing image build should fail")
	}
	bad := filepath.Join(t.TempDir(), "bad.json")
	testsupport.WriteFile(t, bad, []byte("{"))
	o = f.options(t)
	o.ImageBuildPath = bad
	if _, err := manifest.Compose(o); err == nil {
		t.Fatal("malformed image build should fail")
	}
}

func TestComposeRejectsSBOMAndSignatureProblems(t *testing.T) {
	f := newFixture(t)
	// Missing SBOM.
	o := f.options(t)
	o.SBOMPath = filepath.Join(t.TempDir(), "missing.json")
	if _, err := manifest.Compose(o); err == nil {
		t.Fatal("missing SBOM should fail")
	}
	// Invalid SBOM JSON.
	inv := filepath.Join(t.TempDir(), "invalid.json")
	testsupport.WriteFile(t, inv, []byte("{"))
	o = f.options(t)
	o.SBOMPath = inv
	if _, err := manifest.Compose(o); err == nil {
		t.Fatal("invalid SBOM should fail")
	}
	// SBOM with wrong index digest.
	bom, err := sbom.Generate(sbom.GenerateOptions{
		Version: version, Commit: commit, Repository: repo, IndexDigest: "sha256:" + strings.Repeat("9", 64),
		Platforms: map[string]string{"linux/amd64": amdDig, "linux/arm64": armDig},
		ChartName: "operator-core", ChartVersion: version, ChartDigest: "sha256:" + strings.Repeat("4", 64),
		Manifests: map[string]string{"crd": "sha256:" + strings.Repeat("5", 64)}, Timestamp: f.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := sbom.Marshal(bom)
	wrongSBOM := filepath.Join(t.TempDir(), "wrong.json")
	testsupport.WriteFile(t, wrongSBOM, data)
	o = f.options(t)
	o.SBOMPath = wrongSBOM
	if _, err := manifest.Compose(o); err == nil {
		t.Fatal("SBOM with wrong index digest should fail")
	}
	// Signature signed by a different key / different anchor.
	other := testsupport.NewKeys(t, filepath.Join(t.TempDir(), "other"))
	env, err := signing.SignImage(other.ArtifactPriv, other.ArtifactKeyID, repo, idxDig, version, commit, "s", []string{"linux/amd64", "linux/arm64"})
	if err != nil {
		t.Fatal(err)
	}
	envBytes, _ := signing.Encode(env)
	wrongSig := filepath.Join(t.TempDir(), "wrong.sig")
	testsupport.WriteFile(t, wrongSig, envBytes)
	o = f.options(t)
	o.SignaturePath = wrongSig
	if _, err := manifest.Compose(o); err == nil {
		t.Fatal("signature from untrusted anchor should fail")
	}
	env2, err := signing.SignImage(f.keys.ArtifactPriv, f.keys.ArtifactKeyID, repo, "sha256:"+strings.Repeat("8", 64), version, commit, "s", []string{"linux/amd64", "linux/arm64"})
	if err != nil {
		t.Fatal(err)
	}
	sig2, _ := signing.Encode(env2)
	wrongDigestSig := filepath.Join(t.TempDir(), "wrong-digest.sig")
	testsupport.WriteFile(t, wrongDigestSig, sig2)
	o = f.options(t)
	o.SignaturePath = wrongDigestSig
	if _, err := manifest.Compose(o); err == nil {
		t.Fatal("signature bound to a different digest should fail")
	}
	env3, err := signing.SignImage(f.keys.ArtifactPriv, f.keys.ArtifactKeyID, repo, idxDig, "9.9.9", commit, "s", []string{"linux/amd64", "linux/arm64"})
	if err != nil {
		t.Fatal(err)
	}
	sig3, _ := signing.Encode(env3)
	wrongVerSig := filepath.Join(t.TempDir(), "wrong-version.sig")
	testsupport.WriteFile(t, wrongVerSig, sig3)
	o = f.options(t)
	o.SignaturePath = wrongVerSig
	if _, err := manifest.Compose(o); err == nil {
		t.Fatal("signature bound to a different version should fail")
	}
	// Malformed signature file.
	badSig := filepath.Join(t.TempDir(), "bad.sig")
	testsupport.WriteFile(t, badSig, []byte("{"))
	o = f.options(t)
	o.SignaturePath = badSig
	if _, err := manifest.Compose(o); err == nil {
		t.Fatal("malformed signature should fail")
	}
	o = f.options(t)
	o.SignaturePath = filepath.Join(t.TempDir(), "missing.sig")
	if _, err := manifest.Compose(o); err == nil {
		t.Fatal("missing signature should fail")
	}
}

func TestComposeRejectsOLMVersionMismatch(t *testing.T) {
	f := newFixture(t)
	// Use a different release version everywhere except OLM (repo CSV is 0.1.0-alpha.1).
	v2 := "0.1.0-alpha.2"
	rawU1, _ := os.ReadFile(f.u1Path)
	u1 := filepath.Join(t.TempDir(), "u1.yaml")
	testsupport.WriteFile(t, u1, []byte(strings.Replace(string(rawU1), version, v2, 1)))
	img := manifest.ImageBuild{Repository: repo, Tag: "v" + v2, Version: v2, IndexDigest: idxDig, Commit: commit,
		Platforms: map[string]string{"linux/amd64": amdDig, "linux/arm64": armDig}}
	imgRaw, _ := json.Marshal(img)
	imgPath := filepath.Join(t.TempDir(), "img.json")
	testsupport.WriteFile(t, imgPath, imgRaw)
	bom, err := sbom.Generate(sbom.GenerateOptions{
		Version: v2, Commit: commit, Repository: repo, IndexDigest: idxDig,
		Platforms: map[string]string{"linux/amd64": amdDig, "linux/arm64": armDig},
		ChartName: "operator-core", ChartVersion: v2, ChartDigest: "sha256:" + strings.Repeat("4", 64),
		Manifests: map[string]string{"crd": "sha256:" + strings.Repeat("5", 64)}, Timestamp: f.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	sbomRaw, _ := sbom.Marshal(bom)
	sbomPath := filepath.Join(t.TempDir(), "sbom.json")
	testsupport.WriteFile(t, sbomPath, sbomRaw)
	env, err := signing.SignImage(f.keys.ArtifactPriv, f.keys.ArtifactKeyID, repo, idxDig, v2, commit, "s", []string{"linux/amd64", "linux/arm64"})
	if err != nil {
		t.Fatal(err)
	}
	sigRaw, _ := signing.Encode(env)
	sigPath := filepath.Join(t.TempDir(), "sig.json")
	testsupport.WriteFile(t, sigPath, sigRaw)
	o := f.options(t)
	o.U1InputsPath = u1
	o.ImageBuildPath = imgPath
	o.SBOMPath = sbomPath
	o.SignaturePath = sigPath
	if _, err := manifest.Compose(o); err == nil {
		t.Fatal("OLM CSV version mismatch should fail compose")
	}
	o.OLMDir = filepath.Join(t.TempDir(), "missing-olm")
	if _, err := manifest.Compose(o); err == nil {
		t.Fatal("missing OLM dir should fail compose")
	}
}

func TestValidateReleaseManifestErrors(t *testing.T) {
	m := manifest.ReleaseManifest{
		Contract: "28", Repository: repo, Digest: idxDig, Version: version, Commit: commit,
		SbomRef:         "oci://" + repo + "-sbom@sha256:" + strings.Repeat("1", 64),
		SignatureRef:    "oci://" + repo + "-signatures@sha256:" + strings.Repeat("2", 64),
		CrdManifestsRef: "config/crd/bases", RbacManifestsRef: "config/rbac/role.yaml",
		WebhookManifestsRef: "config/webhook/webhook.yaml",
		OlmBundleRef:        "oci://" + repo + "-olm-bundle@sha256:" + strings.Repeat("3", 64),
		License:             "Apache-2.0",
		Platforms:           map[string]string{"linux/amd64": amdDig, "linux/arm64": armDig},
		Compatibility:       manifest.Compatibility{Versioning: "semver", VersionLabels: "x", AdditiveChanges: "a", BreakingChanges: "b"},
	}
	if err := manifest.ValidateReleaseManifest(m); err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}
	cases := map[string]func(*manifest.ReleaseManifest){
		"missing repository": func(x *manifest.ReleaseManifest) { x.Repository = "" },
		"bad digest":         func(x *manifest.ReleaseManifest) { x.Digest = "sha256:abc" },
		"bad version":        func(x *manifest.ReleaseManifest) { x.Version = "latest" },
		"wrong license":      func(x *manifest.ReleaseManifest) { x.License = "AGPL-3.0" },
		"missing sbomRef":    func(x *manifest.ReleaseManifest) { x.SbomRef = "" },
		"missing crdRef":     func(x *manifest.ReleaseManifest) { x.CrdManifestsRef = "" },
		"latest sig ref":     func(x *manifest.ReleaseManifest) { x.SignatureRef = "oci://latest" },
		"undigested olm ref": func(x *manifest.ReleaseManifest) { x.OlmBundleRef = "oci://repo-olm:0.1.0" },
		"missing platform":   func(x *manifest.ReleaseManifest) { delete(x.Platforms, "linux/arm64") },
		"bad compat":         func(x *manifest.ReleaseManifest) { x.Compatibility.Versioning = "" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			c := m
			c.Platforms = map[string]string{"linux/amd64": amdDig, "linux/arm64": armDig}
			mutate(&c)
			if err := manifest.ValidateReleaseManifest(c); err == nil {
				t.Fatalf("expected validation failure for %s", name)
			}
		})
	}
	// WriteManifestFile + ParseManifest round trip.
	out := filepath.Join(t.TempDir(), "manifest.yaml")
	if err := manifest.WriteManifestFile(out, m); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(out)
	parsed, err := manifest.ParseManifest(raw)
	if err != nil || parsed.Version != version {
		t.Fatalf("round trip failed: %+v, %v", parsed, err)
	}
	var generic map[string]interface{}
	if err := yaml.Unmarshal(raw, &generic); err != nil {
		t.Fatal(err)
	}
	// Load U1Inputs invalid.
	if _, err := manifest.LoadU1Inputs("/nonexistent"); err == nil {
		t.Fatal("missing U1 inputs should fail")
	}
	// Digest helper sanity.
	if _, err := digest.OfFile(out); err != nil || digest.ValidateFormat(amdDig) != nil {
		t.Fatal("digest helper sanity failed")
	}
}
