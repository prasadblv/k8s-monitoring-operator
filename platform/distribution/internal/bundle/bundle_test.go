package bundle_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"monitoring.platform.io/distribution/internal/bundle"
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
	if _, err := os.Stat(filepath.Join(abs, "SECURITY.md")); err != nil {
		t.Fatalf("repo root %s missing SECURITY.md: %v", abs, err)
	}
	return abs
}

type fx struct {
	dir     string
	keys    testsupport.Keys
	now     time.Time
	vulnDir string
	opts    bundle.BuildOptions
}

func newFx(t *testing.T) *fx {
	t.Helper()
	root := repoRoot(t)
	dir := t.TempDir()
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	keys := testsupport.NewKeys(t, filepath.Join(dir, "keys"))
	vulnDir := filepath.Join(dir, "vuln-db")
	testsupport.WriteVulnMirror(t, vulnDir, now.Add(-24*time.Hour), "", "")
	// Images manifest with operator digest aligned to the synthetic build.
	rawImages, err := os.ReadFile(filepath.Join(root, "config", "build", "bundle-images.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var im bundle.ImagesManifest
	if err := yaml.Unmarshal(rawImages, &im); err != nil {
		t.Fatal(err)
	}
	archivesDir := filepath.Join(dir, "archives")
	for i := range im.Images {
		if im.Images[i].Role == "operator" {
			im.Images[i].Repository = repo
			im.Images[i].Version = version
			im.Images[i].Digest = idxDig
			im.Images[i].Platforms = []string{"linux/amd64", "linux/arm64"}
		}
		testsupport.WriteFile(t, filepath.Join(archivesDir, im.Images[i].Name+".tar"), []byte("archive "+im.Images[i].Name))
	}
	imagesYAML, err := yaml.Marshal(&im)
	if err != nil {
		t.Fatal(err)
	}
	imagesFile := filepath.Join(dir, "images.yaml")
	testsupport.WriteFile(t, imagesFile, imagesYAML)
	// SBOM.
	bom, err := sbom.Generate(sbom.GenerateOptions{
		Version: version, Commit: commit, Repository: repo, IndexDigest: idxDig,
		Platforms: map[string]string{"linux/amd64": amdDig, "linux/arm64": armDig},
		ChartName: "operator-core", ChartVersion: version, ChartDigest: "sha256:" + strings.Repeat("4", 64),
		Manifests: map[string]string{"crd": "sha256:" + strings.Repeat("5", 64), "rbac": "sha256:" + strings.Repeat("6", 64)},
		Timestamp: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	sbomData, _ := sbom.Marshal(bom)
	sbomFile := filepath.Join(dir, "sbom.json")
	testsupport.WriteFile(t, sbomFile, sbomData)
	env, err := signing.SignImage(keys.ArtifactPriv, keys.ArtifactKeyID, repo, idxDig, version, commit, "oci://"+repo+"-sbom@sha256:"+strings.Repeat("7", 64), []string{"linux/amd64", "linux/arm64"})
	if err != nil {
		t.Fatal(err)
	}
	sigData, _ := signing.Encode(env)
	sigFile := filepath.Join(dir, "signature.json")
	testsupport.WriteFile(t, sigFile, sigData)
	prov, err := signing.BuildProvenance(signing.ProvenanceInput{
		Repository: repo, IndexDigest: idxDig, Version: version, Tag: "v" + version, Commit: commit,
		Platforms:      map[string]string{"linux/amd64": amdDig, "linux/arm64": armDig},
		U1InputsDigest: "sha256:" + strings.Repeat("8", 64),
		Started:        now, Finished: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	provData, _ := signing.EncodeProvenance(prov)
	provFile := filepath.Join(dir, "provenance.json")
	testsupport.WriteFile(t, provFile, provData)
	opts := bundle.BuildOptions{
		OutDir: filepath.Join(dir, "bundle"), RepoRoot: root, Version: version, Commit: commit, Repository: repo,
		IndexDigest: idxDig,
		Platforms:   map[string]string{"linux/amd64": amdDig, "linux/arm64": armDig},
		SBOMFile:    sbomFile, ImageSignatureFile: sigFile, ImageProvenanceFile: provFile,
		ChartDir: filepath.Join(root, "config", "helm", "operator-core"),
		CRDDir:   filepath.Join(root, "config", "crd", "bases"), RBACFile: filepath.Join(root, "config", "rbac", "role.yaml"),
		WebhookFile: filepath.Join(root, "config", "webhook", "webhook.yaml"), ManagerDir: filepath.Join(root, "config", "manager"),
		OLMDir: filepath.Join(root, "config", "olm"), VulnDBDir: vulnDir,
		DocsDir: filepath.Join(root, "docs"), SecurityFile: filepath.Join(root, "SECURITY.md"),
		ImagesFile: imagesFile, ImageArchivesDir: archivesDir,
		UpgradeFixtureDir: filepath.Join(root, "platform", "operator", "test", "e2e", "fixtures", "upgrade"),
		SigningKeyFile:    keys.ArtifactFile, KeyID: keys.ArtifactKeyID, TrustAnchorPath: keys.AnchorFile,
		Now: now,
	}
	return &fx{dir: dir, keys: keys, now: now, vulnDir: vulnDir, opts: opts}
}

func (f *fx) build(t *testing.T) *bundle.Index {
	t.Helper()
	idx, err := bundle.Build(f.opts)
	if err != nil {
		t.Fatalf("bundle build failed: %v", err)
	}
	return idx
}

func (f *fx) validateOpts() bundle.ValidateOptions {
	return bundle.ValidateOptions{Dir: f.opts.OutDir, TrustAnchorPath: f.keys.AnchorFile, Now: f.now, MaxVulnDBAge: 168 * time.Hour}
}

func TestBuildValidateAndOfflineImportHappy(t *testing.T) {
	f := newFx(t)
	idx := f.build(t)
	if idx.Version != version || idx.Commit != commit || idx.OperatorImageDigest != idxDig || len(idx.Artifacts) == 0 {
		t.Fatalf("unexpected index: %+v", idx)
	}
	for _, rel := range []string{
		"bundle-index.json", "checksums.txt", "bundle-signature.json", "provenance.json",
		"images/images.json", "charts/index.json", "charts/operator-core/Chart.yaml",
		"manifests/crd", "manifests/rbac/role.yaml", "manifests/webhook/webhook.yaml", "manifests/operator/manager.yaml",
		"olm/csv.yaml", "olm/prerequisites.yaml", "olm/bundle/metadata/annotations.yaml", "olm/olm-index.json",
		"vuln-db/index.json", "vuln-db/trivy/trivy.db", "vuln-db/grype/vulnerability.db",
		"docs/air-gapped-refresh.md", "docs/release-runbook.md", "docs/distribution-packaging.md",
		"docs/SECURITY.md", "docs/release-notes.md", "docs/release/sbom.json", "docs/release/signature.json",
		"docs/release/provenance.json", "docs/release/checksums.txt", "docs/release/bundle-signature.json",
		"docs/upgrade/previous-minor/previous-minor.yaml",
	} {
		if _, err := os.Stat(filepath.Join(f.opts.OutDir, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("bundle missing %s: %v", rel, err)
		}
	}
	got, err := bundle.Validate(f.validateOpts())
	if err != nil {
		t.Fatalf("validate failed: %v", err)
	}
	if got.Version != version || len(got.Artifacts) != len(idx.Artifacts) {
		t.Fatalf("validated index mismatch: %+v", got)
	}
	// Expected version option.
	vo := f.validateOpts()
	vo.ExpectedVersion = "9.9.9"
	if _, err := bundle.Validate(vo); err == nil {
		t.Fatal("expected version mismatch should fail")
	}
	// Offline import.
	target := filepath.Join(f.dir, "imported")
	rep, err := bundle.Import(bundle.ImportOptions{BundleDir: f.opts.OutDir, TargetDir: target, TrustAnchorPath: f.keys.AnchorFile, Now: f.now, MaxVulnDBAge: 168 * time.Hour, Offline: true})
	if err != nil {
		t.Fatalf("import failed: %v", err)
	}
	if !rep.Offline || rep.NetworkFetches != 0 || !rep.ChecksumsVerified || !rep.SignatureVerified || !rep.VulnDBVerified {
		t.Fatalf("unexpected import report: %+v", rep)
	}
	for _, rel := range []string{"bundle-index.json", "checksums.txt", "images/images.json", "vuln-db/index.json", "olm/csv.yaml", "docs/SECURITY.md", "import-report.json"} {
		if _, err := os.Stat(filepath.Join(target, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("imported target missing %s: %v", rel, err)
		}
	}
	// Import on the imported target's bundle remains valid (import-report excluded).
	if _, err := bundle.Validate(bundle.ValidateOptions{Dir: target, TrustAnchorPath: f.keys.AnchorFile, Now: f.now, MaxVulnDBAge: 168 * time.Hour}); err != nil {
		// import-report.json is excluded from checksum coverage and completeness.
		// Validate's directory check does not require its absence.
		// (If this fails, import-report exclusion regressed.)
		t.Fatalf("revalidating imported target failed: %v", err)
	}
}

func TestValidateRejectsTamperingAndBadIndex(t *testing.T) {
	cases := map[string]func(t *testing.T, f *fx, dir string){
		"tampered doc": func(t *testing.T, f *fx, dir string) {
			p := filepath.Join(dir, "docs", "release-notes.md")
			testsupport.WriteFile(t, p, []byte("tampered\n"))
		},
		"tampered checksums": func(t *testing.T, f *fx, dir string) {
			p := filepath.Join(dir, "checksums.txt")
			testsupport.WriteFile(t, p, []byte("deadbeef  x\n"))
		},
		"missing listed file": func(t *testing.T, f *fx, dir string) {
			if err := os.Remove(filepath.Join(dir, "olm", "prerequisites.yaml")); err != nil {
				t.Fatal(err)
			}
		},
		"extra unlisted file": func(t *testing.T, f *fx, dir string) {
			testsupport.WriteFile(t, filepath.Join(dir, "extra.txt"), []byte("x"))
		},
		"bad signature": func(t *testing.T, f *fx, dir string) {
			other := testsupport.NewKeys(t, filepath.Join(t.TempDir(), "other"))
			env, err := signing.SignArtifact(other.ArtifactPriv, other.ArtifactKeyID, "checksums.txt", []byte("checksums"))
			if err != nil {
				t.Fatal(err)
			}
			data, _ := signing.Encode(env)
			// Keep docs copy consistent so copy check passes and signature check fails.
			for _, p := range []string{filepath.Join(dir, "bundle-signature.json"), filepath.Join(dir, "docs", "release", "bundle-signature.json")} {
				testsupport.WriteFile(t, p, data)
			}
		},
		"docs checksums copy mismatch": func(t *testing.T, f *fx, dir string) {
			testsupport.WriteFile(t, filepath.Join(dir, "docs", "release", "checksums.txt"), []byte("mismatch\n"))
		},
		"docs signature copy mismatch": func(t *testing.T, f *fx, dir string) {
			testsupport.WriteFile(t, filepath.Join(dir, "docs", "release", "bundle-signature.json"), []byte("{}"))
		},
		"missing required dir": func(t *testing.T, f *fx, dir string) {
			if err := os.RemoveAll(filepath.Join(dir, "charts")); err != nil {
				t.Fatal(err)
			}
		},
		"missing index": func(t *testing.T, f *fx, dir string) {
			if err := os.Remove(filepath.Join(dir, "bundle-index.json")); err != nil {
				t.Fatal(err)
			}
		},
		"bad index json": func(t *testing.T, f *fx, dir string) {
			testsupport.WriteFile(t, filepath.Join(dir, "bundle-index.json"), []byte("{"))
		},
		"bad schemaVersion": func(t *testing.T, f *fx, dir string) {
			mutateIndex(t, dir, func(m map[string]interface{}) { m["schemaVersion"] = 99 })
		},
		"bad version": func(t *testing.T, f *fx, dir string) {
			mutateIndex(t, dir, func(m map[string]interface{}) { m["version"] = "latest" })
		},
		"bad commit": func(t *testing.T, f *fx, dir string) {
			mutateIndex(t, dir, func(m map[string]interface{}) { m["commit"] = "short" })
		},
		"bad repository": func(t *testing.T, f *fx, dir string) {
			mutateIndex(t, dir, func(m map[string]interface{}) { m["repository"] = "docker.io/public/op" })
		},
		"bad license": func(t *testing.T, f *fx, dir string) {
			mutateIndex(t, dir, func(m map[string]interface{}) { m["license"] = "MIT" })
		},
		"bad createdAt": func(t *testing.T, f *fx, dir string) {
			mutateIndex(t, dir, func(m map[string]interface{}) { m["createdAt"] = "today" })
		},
		"bad refreshedAt": func(t *testing.T, f *fx, dir string) {
			mutateIndex(t, dir, func(m map[string]interface{}) { m["refreshedAt"] = "today" })
		},
		"bad refresh schedule": func(t *testing.T, f *fx, dir string) {
			mutateIndex(t, dir, func(m map[string]interface{}) {
				m["refreshSchedule"] = map[string]interface{}{"security": "daily", "general": "monthly", "owner": "x"}
			})
		},
		"bad checksumsFile": func(t *testing.T, f *fx, dir string) {
			mutateIndex(t, dir, func(m map[string]interface{}) { m["checksumsFile"] = "other.txt" })
		},
		"empty artifacts": func(t *testing.T, f *fx, dir string) {
			mutateIndex(t, dir, func(m map[string]interface{}) { m["artifacts"] = []interface{}{} })
		},
		"undigested sbom ref": func(t *testing.T, f *fx, dir string) {
			mutateIndex(t, dir, func(m map[string]interface{}) { m["sbomRef"] = "oci://repo-sbom:latest" })
		},
		"missing operator platform": func(t *testing.T, f *fx, dir string) {
			mutateIndex(t, dir, func(m map[string]interface{}) {
				plats := m["operatorPlatforms"].(map[string]interface{})
				delete(plats, "linux/arm64")
			})
		},
		"artifact hash mismatch": func(t *testing.T, f *fx, dir string) {
			mutateIndex(t, dir, func(m map[string]interface{}) {
				arts := m["artifacts"].([]interface{})
				if len(arts) > 0 {
					a := arts[0].(map[string]interface{})
					a["sha256"] = "sha256:" + strings.Repeat("0", 64)
				}
			})
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFx(t)
			f.build(t)
			mutate(t, f, f.opts.OutDir)
			if _, err := bundle.Validate(f.validateOpts()); err == nil {
				t.Fatalf("expected validation failure for %s", name)
			}
		})
	}
	// Wrong trust anchor rejects a fixture-signed bundle.
	f := newFx(t)
	f.build(t)
	vo := f.validateOpts()
	vo.TrustAnchorPath = filepath.Join(repoRoot(t), "release-policy", "trusted-signers.yaml")
	if _, err := bundle.Validate(vo); err == nil {
		t.Fatal("wrong trust anchor should reject bundle")
	}
	// Stale DB rejected when max age is exceeded.
	f2 := newFx(t)
	f2.build(t)
	vo = f2.validateOpts()
	vo.Now = f2.now.Add(10 * 24 * time.Hour)
	if _, err := bundle.Validate(vo); err == nil {
		t.Fatal("stale vuln DB should fail bundle validation")
	}
	// Validate option errors.
	for _, vo := range []bundle.ValidateOptions{
		{Dir: "", TrustAnchorPath: f.keys.AnchorFile},
		{Dir: f.opts.OutDir, TrustAnchorPath: ""},
		{Dir: filepath.Join(f.dir, "missing"), TrustAnchorPath: f.keys.AnchorFile, Now: f.now},
	} {
		if _, err := bundle.Validate(vo); err == nil {
			t.Fatalf("expected validate option error for %+v", vo)
		}
	}
}

func mutateIndex(t *testing.T, dir string, mutate func(map[string]interface{})) {
	t.Helper()
	p := filepath.Join(dir, "bundle-index.json")
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	mutate(m)
	out, _ := json.MarshalIndent(m, "", "  ")
	testsupport.WriteFile(t, p, append(out, '\n'))
}

func TestBuildRejectsInvalidInputs(t *testing.T) {
	type mutateFn func(t *testing.T, f *fx)
	cases := map[string]mutateFn{
		"missing out dir":       func(t *testing.T, f *fx) { f.opts.OutDir = "" },
		"missing repo root":     func(t *testing.T, f *fx) { f.opts.RepoRoot = "" },
		"bad version":           func(t *testing.T, f *fx) { f.opts.Version = "latest" },
		"v version":             func(t *testing.T, f *fx) { f.opts.Version = "v" + version },
		"short commit":          func(t *testing.T, f *fx) { f.opts.Commit = "abc" },
		"bad index digest":      func(t *testing.T, f *fx) { f.opts.IndexDigest = "md5:x" },
		"bad amd platform":      func(t *testing.T, f *fx) { f.opts.Platforms["linux/amd64"] = "bad" },
		"missing arm platform":  func(t *testing.T, f *fx) { delete(f.opts.Platforms, "linux/arm64") },
		"missing trust anchor":  func(t *testing.T, f *fx) { f.opts.TrustAnchorPath = "/nonexistent" },
		"missing signing key":   func(t *testing.T, f *fx) { f.opts.SigningKeyFile = "/nonexistent" },
		"missing key id":        func(t *testing.T, f *fx) { f.opts.KeyID = "" },
		"missing sbom":          func(t *testing.T, f *fx) { f.opts.SBOMFile = "/nonexistent" },
		"missing image sig":     func(t *testing.T, f *fx) { f.opts.ImageSignatureFile = "/nonexistent" },
		"missing provenance":    func(t *testing.T, f *fx) { f.opts.ImageProvenanceFile = "/nonexistent" },
		"missing images file":   func(t *testing.T, f *fx) { f.opts.ImagesFile = "/nonexistent" },
		"missing archives dir":  func(t *testing.T, f *fx) { f.opts.ImageArchivesDir = filepath.Join(f.dir, "no-archives") },
		"missing vuln db":       func(t *testing.T, f *fx) { f.opts.VulnDBDir = "/nonexistent" },
		"missing docs dir":      func(t *testing.T, f *fx) { f.opts.DocsDir = f.dir },
		"missing security file": func(t *testing.T, f *fx) { f.opts.SecurityFile = "/nonexistent" },
		"missing crd dir":       func(t *testing.T, f *fx) { f.opts.CRDDir = "/nonexistent" },
		"bad olm dir":           func(t *testing.T, f *fx) { f.opts.OLMDir = f.dir },
		"bad chart dir":         func(t *testing.T, f *fx) { f.opts.ChartDir = f.dir },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFx(t)
			mutate(t, f)
			if _, err := bundle.Build(f.opts); err == nil {
				t.Fatalf("expected build failure for %s", name)
			}
		})
	}
	// Invalid images manifest variants.
	imagesCases := map[string]string{
		"no images":         "images: []\n",
		"no operator":       "images:\n  - name: s\n    role: scanner\n    repository: registry.local/s\n    version: '1'\n    digest: sha256:" + strings.Repeat("a", 64) + "\n    platforms: [linux/amd64]\n",
		"no scanner":        "images:\n  - name: o\n    role: operator\n    repository: " + repo + "\n    version: " + version + "\n    digest: " + idxDig + "\n    platforms: [linux/amd64, linux/arm64]\n",
		"external registry": "images:\n  - name: o\n    role: operator\n    repository: docker.io/x/op\n    version: " + version + "\n    digest: " + idxDig + "\n    platforms: [linux/amd64, linux/arm64]\n  - name: s\n    role: scanner\n    repository: registry.local/s\n    version: '1'\n    digest: sha256:" + strings.Repeat("a", 64) + "\n    platforms: [linux/amd64]\n",
		"latest version":    "images:\n  - name: o\n    role: operator\n    repository: " + repo + "\n    version: latest\n    digest: " + idxDig + "\n    platforms: [linux/amd64, linux/arm64]\n  - name: s\n    role: scanner\n    repository: registry.local/s\n    version: '1'\n    digest: sha256:" + strings.Repeat("a", 64) + "\n    platforms: [linux/amd64]\n",
		"duplicate name":    "images:\n  - name: o\n    role: operator\n    repository: " + repo + "\n    version: " + version + "\n    digest: " + idxDig + "\n    platforms: [linux/amd64, linux/arm64]\n  - name: o\n    role: scanner\n    repository: registry.local/s\n    version: '1'\n    digest: sha256:" + strings.Repeat("a", 64) + "\n    platforms: [linux/amd64]\n",
	}
	for name, content := range imagesCases {
		t.Run("images "+name, func(t *testing.T) {
			f := newFx(t)
			p := filepath.Join(t.TempDir(), "images.yaml")
			testsupport.WriteFile(t, p, []byte(content))
			f.opts.ImagesFile = p
			if _, err := bundle.Build(f.opts); err == nil {
				t.Fatalf("expected build failure for images %s", name)
			}
		})
	}
	// Operator digest mismatch.
	f := newFx(t)
	f.opts.IndexDigest = "sha256:" + strings.Repeat("f", 64)
	f.opts.Platforms = map[string]string{"linux/amd64": amdDig, "linux/arm64": armDig}
	if _, err := bundle.Build(f.opts); err == nil {
		t.Fatal("operator digest mismatch should fail build")
	}
	// Hardening failure in operator manifests.
	f = newFx(t)
	mgr := filepath.Join(t.TempDir(), "manager")
	if err := os.CopyFS(mgr, os.DirFS(filepath.Join(repoRoot(t), "config", "manager"))); err != nil {
		t.Fatal(err)
	}
	mp := filepath.Join(mgr, "manager.yaml")
	raw, _ := os.ReadFile(mp)
	testsupport.WriteFile(t, mp, []byte(strings.Replace(string(raw), "readOnlyRootFilesystem: true", "readOnlyRootFilesystem: false", 1)))
	f.opts.ManagerDir = mgr
	if _, err := bundle.Build(f.opts); err == nil {
		t.Fatal("hardening violation should fail build")
	}
	// Build failure leaves existing out dir untouched.
	f = newFx(t)
	testsupport.WriteFile(t, filepath.Join(f.opts.OutDir, "marker.txt"), []byte("keep"))
	f.opts.VulnDBDir = "/nonexistent"
	if _, err := bundle.Build(f.opts); err == nil {
		t.Fatal("expected build failure")
	}
	if _, err := os.Stat(filepath.Join(f.opts.OutDir, "marker.txt")); err != nil {
		t.Fatal("failed build clobbered existing out dir")
	}
}

func TestImportFailureModes(t *testing.T) {
	f := newFx(t)
	f.build(t)
	base := bundle.ImportOptions{BundleDir: f.opts.OutDir, TargetDir: filepath.Join(f.dir, "target"), TrustAnchorPath: f.keys.AnchorFile, Now: f.now, MaxVulnDBAge: 168 * time.Hour, Offline: true}
	// Missing required flags.
	if _, err := bundle.Import(bundle.ImportOptions{}); err == nil {
		t.Fatal("empty import options should fail")
	}
	// Offline required.
	o := base
	o.Offline = false
	if _, err := bundle.Import(o); err == nil {
		t.Fatal("import without offline should fail")
	}
	// Missing bundle dir.
	o = base
	o.BundleDir = filepath.Join(f.dir, "missing")
	if _, err := bundle.Import(o); err == nil {
		t.Fatal("missing bundle should fail")
	}
	// Target inside bundle.
	o = base
	o.TargetDir = filepath.Join(f.opts.OutDir, "inside")
	if _, err := bundle.Import(o); err == nil {
		t.Fatal("target inside bundle should fail")
	}
	// Wrong trust anchor.
	o = base
	o.TrustAnchorPath = filepath.Join(repoRoot(t), "release-policy", "trusted-signers.yaml")
	if _, err := bundle.Import(o); err == nil {
		t.Fatal("wrong trust anchor import should fail")
	}
	// Tampered bundle fails and leaves existing target untouched.
	bad := filepath.Join(f.dir, "bad-bundle")
	if err := os.CopyFS(bad, os.DirFS(f.opts.OutDir)); err != nil {
		t.Fatal(err)
	}
	testsupport.WriteFile(t, filepath.Join(bad, "docs", "release-notes.md"), []byte("tampered\n"))
	existing := filepath.Join(f.dir, "existing-target")
	testsupport.WriteFile(t, filepath.Join(existing, "marker.txt"), []byte("keep"))
	o = base
	o.BundleDir = bad
	o.TargetDir = existing
	if _, err := bundle.Import(o); err == nil {
		t.Fatal("tampered bundle import should fail")
	}
	if _, err := os.Stat(filepath.Join(existing, "marker.txt")); err != nil {
		t.Fatal("failed import clobbered existing target")
	}
}

func TestRefreshIdempotentUpdatedAndFailClosed(t *testing.T) {
	f := newFx(t)
	f.build(t)
	beforeChecksum, err := os.ReadFile(filepath.Join(f.opts.OutDir, "checksums.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// Missing/invalid inputs fail before touching the bundle.
	for name, opts := range map[string]bundle.RefreshOptions{
		"missing bundle":     {BundleDir: filepath.Join(f.dir, "missing"), MirrorDir: f.vulnDir, Schedule: "security", TrustAnchorPath: f.keys.AnchorFile, SigningKeyFile: f.keys.ArtifactFile, KeyID: f.keys.ArtifactKeyID, Now: f.now},
		"missing mirror":     {BundleDir: f.opts.OutDir, MirrorDir: filepath.Join(f.dir, "missing"), Schedule: "security", TrustAnchorPath: f.keys.AnchorFile, SigningKeyFile: f.keys.ArtifactFile, KeyID: f.keys.ArtifactKeyID, Now: f.now},
		"bad schedule":       {BundleDir: f.opts.OutDir, MirrorDir: f.vulnDir, Schedule: "daily", TrustAnchorPath: f.keys.AnchorFile, SigningKeyFile: f.keys.ArtifactFile, KeyID: f.keys.ArtifactKeyID, Now: f.now},
		"missing key":        {BundleDir: f.opts.OutDir, MirrorDir: f.vulnDir, Schedule: "security", TrustAnchorPath: f.keys.AnchorFile, SigningKeyFile: "/nonexistent", KeyID: f.keys.ArtifactKeyID, Now: f.now},
		"missing anchor":     {BundleDir: f.opts.OutDir, MirrorDir: f.vulnDir, Schedule: "security", TrustAnchorPath: "/nonexistent", SigningKeyFile: f.keys.ArtifactFile, KeyID: f.keys.ArtifactKeyID, Now: f.now},
		"missing bundle dir": {BundleDir: "", MirrorDir: f.vulnDir, Schedule: "security", TrustAnchorPath: f.keys.AnchorFile, SigningKeyFile: f.keys.ArtifactFile, KeyID: f.keys.ArtifactKeyID, Now: f.now},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := bundle.Refresh(opts); err == nil {
				t.Fatalf("expected refresh failure for %s", name)
			}
		})
	}
	afterChecksum, _ := os.ReadFile(filepath.Join(f.opts.OutDir, "checksums.txt"))
	if string(beforeChecksum) != string(afterChecksum) {
		t.Fatal("failed refresh modified bundle")
	}
	// Same mirror => unchanged/idempotent.
	rep, err := bundle.Refresh(bundle.RefreshOptions{BundleDir: f.opts.OutDir, MirrorDir: f.vulnDir, Schedule: "security", TrustAnchorPath: f.keys.AnchorFile, SigningKeyFile: f.keys.ArtifactFile, KeyID: f.keys.ArtifactKeyID, Now: f.now})
	if err != nil {
		t.Fatalf("idempotent refresh failed: %v", err)
	}
	if rep.Result != "unchanged" || rep.BundleVersion != version {
		t.Fatalf("unexpected refresh report: %+v", rep)
	}
	// Tampered mirror fails closed.
	badMirror := filepath.Join(f.dir, "bad-mirror")
	testsupport.WriteVulnMirror(t, badMirror, f.now.Add(-time.Hour), "", "")
	testsupport.WriteFile(t, filepath.Join(badMirror, "trivy", "trivy.db"), []byte("tampered"))
	if _, err := bundle.Refresh(bundle.RefreshOptions{BundleDir: f.opts.OutDir, MirrorDir: badMirror, Schedule: "security", TrustAnchorPath: f.keys.AnchorFile, SigningKeyFile: f.keys.ArtifactFile, KeyID: f.keys.ArtifactKeyID, Now: f.now}); err == nil {
		t.Fatal("tampered mirror refresh should fail")
	}
	// Stale mirror fails security refresh.
	staleMirror := filepath.Join(f.dir, "stale-mirror")
	testsupport.WriteVulnMirror(t, staleMirror, f.now.Add(-10*24*time.Hour), "", "")
	if _, err := bundle.Refresh(bundle.RefreshOptions{BundleDir: f.opts.OutDir, MirrorDir: staleMirror, Schedule: "security", TrustAnchorPath: f.keys.AnchorFile, SigningKeyFile: f.keys.ArtifactFile, KeyID: f.keys.ArtifactKeyID, Now: f.now}); err == nil {
		t.Fatal("stale mirror security refresh should fail")
	}
	afterChecksum, _ = os.ReadFile(filepath.Join(f.opts.OutDir, "checksums.txt"))
	if string(beforeChecksum) != string(afterChecksum) {
		t.Fatal("failed mirror refresh modified bundle")
	}
	// Changed mirror => updated and re-signed.
	newMirror := filepath.Join(f.dir, "new-mirror")
	testsupport.WriteVulnMirror(t, newMirror, f.now.Add(-time.Hour), "2027.1.1", "v6.0.1")
	rep, err = bundle.Refresh(bundle.RefreshOptions{BundleDir: f.opts.OutDir, MirrorDir: newMirror, Schedule: "security", TrustAnchorPath: f.keys.AnchorFile, SigningKeyFile: f.keys.ArtifactFile, KeyID: f.keys.ArtifactKeyID, Now: f.now.Add(time.Hour)})
	if err != nil {
		t.Fatalf("updated refresh failed: %v", err)
	}
	if rep.Result != "updated" {
		t.Fatalf("expected updated, got %+v", rep)
	}
	if _, err := bundle.Validate(f.validateOpts()); err != nil {
		t.Fatalf("refreshed bundle invalid: %v", err)
	}
	raw, _ := os.ReadFile(filepath.Join(f.opts.OutDir, "vuln-db", "index.json"))
	if !strings.Contains(string(raw), "2027.1.1") {
		t.Fatal("refreshed bundle does not contain new vuln db version")
	}
	// Idempotent again after update (general schedule allows 31 days).
	rep, err = bundle.Refresh(bundle.RefreshOptions{BundleDir: f.opts.OutDir, MirrorDir: newMirror, Schedule: "general", TrustAnchorPath: f.keys.AnchorFile, SigningKeyFile: f.keys.ArtifactFile, KeyID: f.keys.ArtifactKeyID, Now: f.now.Add(2 * time.Hour)})
	if err != nil || rep.Result != "unchanged" {
		t.Fatalf("second refresh should be unchanged: %+v, %v", rep, err)
	}
	// Corrupt existing bundle blocks refresh.
	corrupt := filepath.Join(f.dir, "corrupt")
	if err := os.CopyFS(corrupt, os.DirFS(f.opts.OutDir)); err != nil {
		t.Fatal(err)
	}
	testsupport.WriteFile(t, filepath.Join(corrupt, "checksums.txt"), []byte("bad\n"))
	if _, err := bundle.Refresh(bundle.RefreshOptions{BundleDir: corrupt, MirrorDir: newMirror, Schedule: "security", TrustAnchorPath: f.keys.AnchorFile, SigningKeyFile: f.keys.ArtifactFile, KeyID: f.keys.ArtifactKeyID, Now: f.now}); err == nil {
		t.Fatal("corrupt existing bundle should fail refresh")
	}
}
