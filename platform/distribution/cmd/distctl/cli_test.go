package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"monitoring.platform.io/distribution/internal/digest"
	"monitoring.platform.io/distribution/internal/signing"
	"monitoring.platform.io/distribution/internal/tag"
)

func cliRepoRoot(t *testing.T) string {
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

func cliWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func wantErr(t *testing.T, err error, label string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error for %s", label)
	}
}

func TestCLIEndToEndWorkflow(t *testing.T) {
	root := cliRepoRoot(t)
	work := t.TempDir()
	const (
		version = "0.1.0-alpha.1"
		commit  = "0123456789abcdef0123456789abcdef01234567"
		nowS    = "2027-01-01T00:00:00Z"
		pubS    = "2026-12-31T00:00:00Z"
	)
	now, _ := time.Parse(time.RFC3339, nowS)

	// digest
	if err := cmdDigest([]string{"path", filepath.Join(root, "config", "rbac", "role.yaml")}); err != nil {
		t.Fatal(err)
	}
	wantErr(t, cmdDigest([]string{"bad"}), "digest usage")

	// keygen trust fixture
	keysDir := filepath.Join(work, "keys")
	if err := cmdKeygen([]string{"trust-fixture", "--out-dir", keysDir}); err != nil {
		t.Fatal(err)
	}
	anchor := filepath.Join(keysDir, "trusted-signers.yaml")
	artKey := filepath.Join(keysDir, "artifact.key")
	tagKey := filepath.Join(keysDir, "tag.key")
	wantErr(t, cmdKeygen([]string{"bad"}), "keygen usage")
	wantErr(t, cmdKeygen([]string{"trust-fixture"}), "keygen missing out")
	if err := cmdTrustValidate([]string{"--file", anchor}); err != nil {
		t.Fatal(err)
	}
	wantErr(t, cmdTrustValidate([]string{"--file", filepath.Join(work, "missing.yaml")}), "trust validate missing")
	wantErr(t, cmdTrustValidate(nil), "trust validate no file")

	// fixture vuln db mirror
	mirror := filepath.Join(work, "mirror")
	if err := cmdFixture([]string{"vuln-db-mirror", "--out", mirror, "--published-at", pubS}); err != nil {
		t.Fatal(err)
	}
	wantErr(t, cmdFixture([]string{"bad"}), "fixture usage")
	wantErr(t, cmdFixture([]string{"vuln-db-mirror", "--out", mirror}), "fixture missing time")
	wantErr(t, cmdFixture([]string{"vuln-db-mirror", "--out", mirror, "--published-at", "bad"}), "fixture bad time")

	// multi-arch dry-run build
	buildDir := filepath.Join(work, "build")
	if err := cmdBuildMultiarch([]string{"--repo-root", root, "--version", version, "--commit", commit, "--out-dir", buildDir, "--dry-run"}); err != nil {
		t.Fatal(err)
	}
	ib, err := readImageBuild(filepath.Join(buildDir, "image-build.json"))
	if err != nil {
		t.Fatal(err)
	}
	if ib.IndexDigest == "" || ib.Platforms["linux/amd64"] == "" || ib.Platforms["linux/arm64"] == "" {
		t.Fatalf("unexpected image build info: %+v", ib)
	}
	wantErr(t, cmdBuildMultiarch([]string{"--version", version, "--commit", commit}), "build missing out")
	if _, err := exec.LookPath("docker"); err == nil {
		// Real build would need buildx; not exercised in unit tests.
	} else {
		wantErr(t, cmdBuildMultiarch([]string{"--repo-root", root, "--version", version, "--commit", commit, "--out-dir", filepath.Join(work, "realbuild")}), "real build without docker")
		if err := cmdBuildMultiarch([]string{"--repo-root", root, "--version", version, "--commit", commit, "--out-dir", filepath.Join(work, "realbuild"), "--allow-skip-missing-tools"}); err != nil {
			t.Fatalf("allow-skip missing tools should succeed with notice: %v", err)
		}
	}

	// SBOM generate + validate
	sbomPath := filepath.Join(work, "sbom.json")
	if err := cmdSBOM([]string{"generate", "--repo-root", root, "--image-build", filepath.Join(buildDir, "image-build.json"), "--out", sbomPath, "--now", nowS}); err != nil {
		t.Fatal(err)
	}
	if err := cmdSBOM([]string{"validate", "--file", sbomPath, "--repository", ib.Repository, "--index-digest", ib.IndexDigest, "--version", version}); err != nil {
		t.Fatal(err)
	}
	wantErr(t, cmdSBOM([]string{"bad"}), "sbom unknown subcommand")
	wantErr(t, cmdSBOM([]string{"generate", "--repo-root", root}), "sbom missing out")
	wantErr(t, cmdSBOM([]string{"validate"}), "sbom validate missing file")
	wantErr(t, cmdSBOM([]string{"validate", "--file", filepath.Join(work, "missing.json")}), "sbom validate missing path")

	// Sign artifact + verify artifact.
	artifact := filepath.Join(work, "checksums.txt")
	cliWrite(t, artifact, "payload\n")
	sigArt := filepath.Join(work, "checksums.sig.json")
	if err := cmdSign([]string{"artifact", "--key-file", artKey, "--key-id", "fixture-artifact-key", "--artifact", artifact, "--name", "checksums.txt", "--out", sigArt}); err != nil {
		t.Fatal(err)
	}
	if err := cmdVerify([]string{"signature", "--signature", sigArt, "--trust-anchor", anchor, "--artifact", artifact, "--name", "checksums.txt"}); err != nil {
		t.Fatal(err)
	}
	wantErr(t, cmdSign([]string{"artifact", "--key-file", artKey}), "sign artifact missing flags")
	wantErr(t, cmdSign([]string{"other"}), "sign unknown subcommand")
	wantErr(t, cmdVerify([]string{"signature", "--signature", sigArt}), "verify missing anchor")
	wantErr(t, cmdVerify([]string{"unknown"}), "verify unknown subcommand")
	badSig := filepath.Join(work, "bad.sig")
	cliWrite(t, badSig, "{")
	wantErr(t, cmdVerify([]string{"signature", "--signature", badSig, "--trust-anchor", anchor, "--artifact", artifact}), "verify malformed sig")

	// Sign image + verify image (+ reject wrong digest).
	imgSig := filepath.Join(work, "image-signature.json")
	prov := filepath.Join(work, "provenance.json")
	if err := cmdSign([]string{"image",
		"--key-file", artKey, "--key-id", "fixture-artifact-key",
		"--repository", ib.Repository, "--index-digest", ib.IndexDigest,
		"--version", version, "--commit", commit,
		"--platform", "linux/amd64=" + ib.Platforms["linux/amd64"],
		"--platform", "linux/arm64=" + ib.Platforms["linux/arm64"],
		"--sbom-ref", "oci://sbom", "--out", imgSig, "--provenance-out", prov,
		"--u1-inputs-digest", "sha256:" + strings.Repeat("4", 64),
		"--sbom-digest", "sha256:" + strings.Repeat("5", 64),
		"--invocation-id", "run-1", "--now", nowS,
	}); err != nil {
		t.Fatal(err)
	}
	if err := cmdVerify([]string{"signature", "--signature", imgSig, "--trust-anchor", anchor, "--repository", ib.Repository, "--digest", ib.IndexDigest}); err != nil {
		t.Fatal(err)
	}
	wantErr(t, cmdVerify([]string{"signature", "--signature", imgSig, "--trust-anchor", anchor, "--repository", ib.Repository, "--digest", "sha256:" + strings.Repeat("f", 64)}), "verify wrong digest")
	wantErr(t, cmdSign([]string{"image", "--key-file", artKey, "--key-id", "fixture-artifact-key", "--repository", ib.Repository, "--index-digest", ib.IndexDigest, "--version", version, "--out", imgSig, "--provenance-out", prov, "--platform", "linux/amd64=" + ib.Platforms["linux/amd64"]}), "sign image missing platform")
	wantErr(t, cmdSign([]string{"image", "--key-file", artKey, "--key-id", "fixture-artifact-key", "--repository", ib.Repository, "--index-digest", ib.IndexDigest, "--version", version, "--out", imgSig, "--provenance-out", prov, "--platform", "bad-platform", "--platform", "linux/arm64=" + ib.Platforms["linux/arm64"]}), "sign image bad platform")

	// Verify checksums command.
	chkDir := filepath.Join(work, "chk")
	cliWrite(t, filepath.Join(chkDir, "a.txt"), "a")
	if err := cmdVerify([]string{"checksums", "--dir", chkDir}); err == nil {
		// no checksums.txt file yet
	}
	cliWrite(t, filepath.Join(chkDir, "checksums.txt"), strings.Repeat("a", 64)+"  a.txt\n")
	wantErr(t, cmdVerify([]string{"checksums", "--dir", chkDir}), "checksums mismatch")
	wantErr(t, cmdVerify([]string{"checksums"}), "checksums missing dir")
	// Correct checksum.
	goodSum := digestBytes([]byte("a"))
	cliWrite(t, filepath.Join(chkDir, "checksums.txt"), goodSum+"  a.txt\n")
	if err := cmdVerify([]string{"checksums", "--dir", chkDir}); err != nil {
		t.Fatal(err)
	}

	// Tag create + verify + errors.
	tagRepo := filepath.Join(work, "gitrepo")
	if _, err := exec.LookPath("git"); err == nil {
		runGit := func(args ...string) {
			t.Helper()
			cmd := exec.Command("git", append([]string{"-C", tagRepo}, args...)...)
			cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.test", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.test")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v %s", args, err, out)
			}
		}
		if err := os.MkdirAll(tagRepo, 0o755); err != nil {
			t.Fatal(err)
		}
		runGit("init", "-q")
		cliWrite(t, filepath.Join(tagRepo, "a.txt"), "a")
		runGit("add", "a.txt")
		runGit("commit", "-q", "-m", "init")
		if err := cmdTag([]string{"create", "--repo", tagRepo, "--tag", "v1.0.0", "--commit", "HEAD", "--key-file", tagKey, "--key-id", "fixture-tag-key", "--message", "Release"}); err != nil {
			t.Fatal(err)
		}
		if err := cmdTag([]string{"verify", "--repo", tagRepo, "--tag", "v1.0.0", "--trust-anchor", anchor}); err != nil {
			t.Fatal(err)
		}
		wantErr(t, cmdTag([]string{"verify", "--repo", tagRepo, "--tag", "v9.9.9", "--trust-anchor", anchor}), "verify missing tag")
		wantErr(t, cmdTag([]string{"create", "--repo", tagRepo, "--tag", "bad", "--key-file", tagKey, "--key-id", "fixture-tag-key"}), "create bad tag")
		wantErr(t, cmdTag([]string{"create", "--repo", tagRepo, "--tag", "v1.0.1", "--key-file", tagKey}), "create missing key id")
	}
	// Tag object file verify path.
	tagPriv, err := signing.LoadPrivateKey(tagKey)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := tag.BuildMessage(tagPriv, "fixture-tag-key", "v1.2.3", strings.Repeat("a", 40), "Release")
	if err != nil {
		t.Fatal(err)
	}
	rawObj := "object " + strings.Repeat("a", 40) + "\ntype commit\ntag v1.2.3\ntagger T <t@e> 1 +0000\n\n" + msg
	objFile := filepath.Join(work, "tagobj.txt")
	cliWrite(t, objFile, rawObj)
	if err := cmdTag([]string{"verify", "--tag-object-file", objFile, "--tag", "v1.2.3", "--trust-anchor", anchor}); err != nil {
		t.Fatal(err)
	}
	wantErr(t, cmdTag([]string{"verify", "--tag", "v1.2.3"}), "tag verify missing anchor")
	wantErr(t, cmdTag([]string{"bad"}), "tag unknown subcommand")

	// Manifest compose + validate.
	manifestDir := filepath.Join(work, "manifest")
	_ = os.MkdirAll(manifestDir, 0o755)
	manifestOut := filepath.Join(manifestDir, "release-manifest.yaml")
	if err := cmdManifest([]string{"compose",
		"--repo-root", root,
		"--u1-inputs", filepath.Join(root, "config", "build", "build-inputs.yaml"),
		"--image", filepath.Join(buildDir, "image-build.json"),
		"--sbom", sbomPath, "--signature", imgSig,
		"--olm-dir", filepath.Join(root, "config", "olm"),
		"--trust-anchor", anchor, "--out", manifestOut, "--now", nowS,
	}); err != nil {
		t.Fatal(err)
	}
	if err := cmdManifest([]string{"validate", "--file", manifestOut}); err != nil {
		t.Fatal(err)
	}
	wantErr(t, cmdManifest([]string{"compose", "--repo-root", root}), "manifest compose missing flags")
	wantErr(t, cmdManifest([]string{"validate"}), "manifest validate missing file")
	wantErr(t, cmdManifest([]string{"validate", "--file", filepath.Join(work, "missing.yaml")}), "manifest validate missing path")
	wantErr(t, cmdManifest([]string{"bad"}), "manifest unknown")

	// Vuln DB fetch + validate.
	vulnOut := filepath.Join(work, "vuln-db")
	if err := cmdVulnDB([]string{"fetch", "--mirror", mirror, "--out", vulnOut, "--now", pubS}); err != nil {
		t.Fatal(err)
	}
	if err := cmdVulnDB([]string{"validate", "--dir", vulnOut, "--now", nowS, "--max-age", "168h"}); err != nil {
		t.Fatal(err)
	}
	wantErr(t, cmdVulnDB([]string{"validate"}), "vulndb validate missing dir")
	wantErr(t, cmdVulnDB([]string{"fetch", "--mirror", mirror}), "vulndb fetch missing out")
	wantErr(t, cmdVulnDB([]string{"fetch", "--mirror", mirror, "--out", vulnOut, "--now", "bad"}), "vulndb bad now")
	wantErr(t, cmdVulnDB([]string{"fetch", "--mirror", mirror, "--out", vulnOut, "--max-age", "not-duration"}), "vulndb bad max-age")
	wantErr(t, cmdVulnDB([]string{"bad"}), "vulndb unknown")

	// OLM validate + scorecard stub paths.
	olmDir := filepath.Join(root, "config", "olm")
	crdDir := filepath.Join(root, "config", "crd", "bases")
	if err := cmdOLM([]string{"validate", "--olm-dir", olmDir, "--crd-dir", crdDir}); err != nil {
		t.Fatal(err)
	}
	stub := filepath.Join(work, "scorecard-stub")
	cliWrite(t, stub, "#!/bin/sh\nexit 0\n")
	_ = os.Chmod(stub, 0o755)
	if err := cmdOLM([]string{"validate", "--olm-dir", olmDir, "--crd-dir", crdDir, "--scorecard", "--scorecard-bin", stub}); err != nil {
		t.Fatal(err)
	}
	skippedStub := filepath.Join(work, "no-such-scorecard")
	if err := cmdOLM([]string{"validate", "--olm-dir", olmDir, "--crd-dir", crdDir, "--scorecard", "--scorecard-bin", skippedStub}); err != nil {
		t.Fatalf("skipped scorecard without require should pass with notice: %v", err)
	}
	wantErr(t, cmdOLM([]string{"validate", "--olm-dir", olmDir, "--crd-dir", crdDir, "--scorecard", "--scorecard-bin", skippedStub, "--require-scorecard"}), "require scorecard missing bin")
	wantErr(t, cmdOLM([]string{"validate", "--olm-dir", filepath.Join(work, "bad-olm"), "--crd-dir", crdDir}), "olm missing dir")
	wantErr(t, cmdOLM([]string{"bad"}), "olm unknown")

	// License check.
	if err := cmdLicense([]string{"check", "--repo-root", root, "--sbom", sbomPath, "--now", nowS}); err != nil {
		t.Fatal(err)
	}
	badIC := filepath.Join(work, "ic.json")
	cliWrite(t, badIC, `{"entries":[{"name":"grafana","license":"AGPL-3.0-only"}]}`)
	wantErr(t, cmdLicense([]string{"check", "--repo-root", root, "--image-contents", badIC, "--now", nowS}), "license AGPL")
	wantErr(t, cmdLicense([]string{"check"}), "license missing allowlist")
	wantErr(t, cmdLicense([]string{"bad"}), "license unknown")

	// Hardening + no-latest.
	if err := cmdHardening([]string{"check", "--repo-root", root}); err != nil {
		t.Fatal(err)
	}
	badManifest := filepath.Join(work, "bad-manifest.yaml")
	cliWrite(t, badManifest, "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: x\nspec:\n  template:\n    spec:\n      containers:\n        - name: c\n          image: nginx:latest\n")
	wantErr(t, cmdHardening([]string{"check", "--repo-root", root, "--extra", badManifest}), "hardening bad extra")
	wantErr(t, cmdHardening([]string{"bad"}), "hardening unknown")
	if err := cmdNoLatest([]string{"check", "--path", filepath.Join(root, "config")}); err != nil {
		t.Fatal(err)
	}
	wantErr(t, cmdNoLatest([]string{"check", "--path", badManifest}), "nolatest bad")
	wantErr(t, cmdNoLatest([]string{"check"}), "nolatest missing path")
	wantErr(t, cmdNoLatest([]string{"bad"}), "nolatest unknown")

	// CVE check.
	cveGood := filepath.Join(work, "cve-good.json")
	cliWrite(t, cveGood, `{"findings":[{"id":"CVE-1","severity":"LOW","openedAt":"2026-12-31","status":"fixed"}]}`)
	if err := cmdCVE([]string{"check", "--findings", cveGood, "--now", nowS}); err != nil {
		t.Fatal(err)
	}
	cveBad := filepath.Join(work, "cve-bad.json")
	cliWrite(t, cveBad, `{"findings":[{"id":"CVE-2","severity":"CRITICAL","openedAt":"2026-12-01","status":"open"}]}`)
	wantErr(t, cmdCVE([]string{"check", "--findings", cveBad, "--now", nowS}), "cve old critical")
	wantErr(t, cmdCVE([]string{"check"}), "cve missing findings")
	wantErr(t, cmdCVE([]string{"check", "--findings", filepath.Join(work, "missing.json")}), "cve missing file")
	wantErr(t, cmdCVE([]string{"bad"}), "cve unknown")

	// Docs, secret scan, image scan.
	if err := cmdDocs([]string{"check", "--repo-root", root}); err != nil {
		t.Fatal(err)
	}
	wantErr(t, cmdDocs([]string{"check", "--repo-root", t.TempDir()}), "docs bad root")
	wantErr(t, cmdDocs([]string{"bad"}), "docs unknown")
	if err := cmdSecretScan([]string{"--repo-root", root}); err != nil {
		t.Fatal(err)
	}
	leakDir := filepath.Join(work, "leak")
	cliWrite(t, filepath.Join(leakDir, "leak.yaml"), "password: \"supersecret123\"\n")
	wantErr(t, cmdSecretScan([]string{"--repo-root", leakDir}), "secret scan leak")
	cleanReport := filepath.Join(work, "scan-clean.json")
	cliWrite(t, cleanReport, `{"image":"operator-core","source":"trivy","scannedAt":"2027-01-01T00:00:00Z","findings":[]}`)
	if err := cmdImageScan([]string{"--report", cleanReport}); err != nil {
		t.Fatal(err)
	}
	highReport := filepath.Join(work, "scan-high.json")
	cliWrite(t, highReport, `{"image":"operator-core","source":"trivy","scannedAt":"2027-01-01T00:00:00Z","findings":[{"id":"CVE-3","severity":"CRITICAL","package":"x"}]}`)
	wantErr(t, cmdImageScan([]string{"--report", highReport}), "image scan high")
	if err := cmdImageScan([]string{"--image", "x", "--allow-skip-missing-tools"}); err != nil {
		t.Fatal(err)
	}
	wantErr(t, cmdImageScan([]string{"--image", "x"}), "image scan required")

	// Gates run (PR passes; seeded failures block).
	if err := cmdGates([]string{"run", "--repo-root", root, "--mode", "pr", "--now", nowS}); err != nil {
		t.Fatal(err)
	}
	wantErr(t, cmdGates([]string{"run", "--repo-root", root, "--mode", "release", "--sbom", filepath.Join(work, "bad-sbom.json"), "--now", nowS}), "gates release bad sbom")
	cliWrite(t, filepath.Join(work, "bad-sbom.json"), "{}")
	wantErr(t, cmdGates([]string{"run", "--repo-root", root, "--mode", "release", "--sbom", filepath.Join(work, "bad-sbom.json"), "--now", nowS}), "gates release invalid sbom")
	wantErr(t, cmdGates([]string{"bad"}), "gates unknown")

	// Bundle build/validate/import/refresh via CLI.
	bundleDir := filepath.Join(work, "bundle")
	buildArgs := []string{
		"build", "--repo-root", root, "--out", bundleDir,
		"--version", version, "--commit", commit, "--repository", ib.Repository, "--index-digest", ib.IndexDigest,
		"--platform", "linux/amd64=" + ib.Platforms["linux/amd64"],
		"--platform", "linux/arm64=" + ib.Platforms["linux/arm64"],
		"--sbom", sbomPath, "--image-signature", imgSig, "--image-provenance", prov,
		"--images-file", filepath.Join(buildDir, "bundle-images.yaml"),
		"--image-archives-dir", filepath.Join(buildDir, "images"),
		"--vuln-db-dir", vulnOut,
		"--signing-key-file", artKey, "--key-id", "fixture-artifact-key",
		"--trust-anchor", anchor, "--now", nowS,
		"--upgrade-fixture-dir", filepath.Join(root, "platform", "operator", "test", "e2e", "fixtures", "upgrade"),
	}
	if err := cmdBundle(buildArgs); err != nil {
		t.Fatalf("bundle build via CLI: %v", err)
	}
	wantErr(t, cmdBundle([]string{"build", "--repo-root", root}), "bundle build missing flags")
	if err := cmdBundle([]string{"validate", "--dir", bundleDir, "--trust-anchor", anchor, "--now", nowS}); err != nil {
		t.Fatal(err)
	}
	wantErr(t, cmdBundle([]string{"validate"}), "bundle validate missing dir")
	wantErr(t, cmdBundle([]string{"validate", "--dir", filepath.Join(work, "missing-bundle"), "--trust-anchor", anchor, "--now", nowS}), "bundle validate missing dir path")
	target := filepath.Join(work, "imported")
	if err := cmdBundle([]string{"import", "--offline", "--bundle", bundleDir, "--target", target, "--trust-anchor", anchor, "--now", nowS}); err != nil {
		t.Fatal(err)
	}
	wantErr(t, cmdBundle([]string{"import", "--bundle", bundleDir, "--target", filepath.Join(work, "imp2"), "--trust-anchor", anchor, "--now", nowS}), "bundle import without offline")
	wantErr(t, cmdBundle([]string{"import"}), "bundle import missing args")
	// Refresh unchanged then updated.
	if err := cmdBundle([]string{"refresh", "--bundle", bundleDir, "--mirror", mirror, "--schedule", "security", "--trust-anchor", anchor, "--key-file", artKey, "--key-id", "fixture-artifact-key", "--now", nowS}); err != nil {
		t.Fatal(err)
	}
	mirror2 := filepath.Join(work, "mirror2")
	if err := cmdFixture([]string{"vuln-db-mirror", "--out", mirror2, "--published-at", "2026-12-31T06:00:00Z", "--trivy-version", "2027.1.1"}); err != nil {
		t.Fatal(err)
	}
	if err := cmdBundle([]string{"refresh", "--bundle", bundleDir, "--mirror", mirror2, "--schedule", "security", "--trust-anchor", anchor, "--key-file", artKey, "--key-id", "fixture-artifact-key", "--now", nowS}); err != nil {
		t.Fatal(err)
	}
	wantErr(t, cmdBundle([]string{"refresh"}), "bundle refresh missing args")
	wantErr(t, cmdBundle([]string{"refresh", "--bundle", bundleDir, "--mirror", filepath.Join(work, "missing-mirror"), "--schedule", "security", "--trust-anchor", anchor, "--key-file", artKey, "--key-id", "fixture-artifact-key", "--now", nowS}), "bundle refresh missing mirror")
	wantErr(t, cmdBundle([]string{"bad"}), "bundle unknown")
	_ = now
}

func digestBytes(b []byte) string {
	return digest.HexOf(digest.OfBytes(b))
}
