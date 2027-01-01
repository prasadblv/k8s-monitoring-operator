package main

import (
	"fmt"
	"path/filepath"
	"time"

	"monitoring.platform.io/distribution/internal/bundle"
)

func bundleBuild(args []string) error {
	fs := newFlagSet("bundle build")
	root := fs.String("repo-root", ".", "repository root")
	out := fs.String("out", "", "output bundle directory")
	version := fs.String("version", "", "release version (semver without v)")
	commit := fs.String("commit", "", "source commit")
	repository := fs.String("repository", "", "operator image repository")
	indexDigest := fs.String("index-digest", "", "operator image index digest")
	platformFlags := multiFlag{}
	fs.Var(&platformFlags, "platform", "platform=digest (repeatable)")
	sbomFile := fs.String("sbom", "", "CycloneDX SBOM file")
	imageSig := fs.String("image-signature", "", "image signature file")
	imageProv := fs.String("image-provenance", "", "image provenance file")
	chartDir := fs.String("chart-dir", "", "Helm chart directory")
	crdDir := fs.String("crd-dir", "", "CRD manifests directory")
	rbacFile := fs.String("rbac-file", "", "RBAC manifest file")
	webhookFile := fs.String("webhook-file", "", "webhook manifest file")
	managerDir := fs.String("manager-dir", "", "operator manifests directory")
	olmDir := fs.String("olm-dir", "", "OLM directory")
	vulnDir := fs.String("vuln-db-dir", "", "vulnerability DB directory")
	docsDir := fs.String("docs-dir", "", "docs directory")
	securityFile := fs.String("security-file", "", "SECURITY.md path")
	imagesFile := fs.String("images-file", "", "release images manifest YAML")
	archivesDir := fs.String("image-archives-dir", "", "directory with <name>.tar image archives")
	upgradeFixture := fs.String("upgrade-fixture-dir", "", "previous-minor upgrade fixture directory copied into docs/upgrade/previous-minor")
	signingKey := fs.String("signing-key-file", "", "artifact signing private key file")
	keyFileAlias := fs.String("key-file", "", "alias for --signing-key-file")
	keyID := fs.String("key-id", "", "signing key id")
	anchor := fs.String("trust-anchor", "", "trusted-signers.yaml")
	nowStr := fs.String("now", "", "build time RFC3339")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *signingKey == "" && *keyFileAlias != "" {
		*signingKey = *keyFileAlias
	}
	required := map[string]string{
		"--out": *out, "--version": *version, "--commit": *commit, "--repository": *repository,
		"--index-digest": *indexDigest, "--sbom": *sbomFile, "--image-signature": *imageSig,
		"--image-provenance": *imageProv, "--images-file": *imagesFile, "--image-archives-dir": *archivesDir,
		"--signing-key-file": *signingKey, "--key-id": *keyID,
	}
	for name, val := range required {
		if val == "" {
			return fmt.Errorf("%s is required", name)
		}
	}
	now, err := parseNow(*nowStr)
	if err != nil {
		return err
	}
	platforms, err := parsePlatformFlags(platformFlags)
	if err != nil {
		return err
	}
	opt := bundle.BuildOptions{
		OutDir: *out, RepoRoot: *root, Version: *version, Commit: *commit, Repository: *repository,
		IndexDigest: *indexDigest, Platforms: platforms, SBOMFile: *sbomFile, ImageSignatureFile: *imageSig,
		ImageProvenanceFile: *imageProv, ChartDir: orDefault(*chartDir, filepath.Join(*root, "config", "helm", "operator-core")),
		CRDDir:       orDefault(*crdDir, filepath.Join(*root, "config", "crd", "bases")),
		RBACFile:     orDefault(*rbacFile, filepath.Join(*root, "config", "rbac", "role.yaml")),
		WebhookFile:  orDefault(*webhookFile, filepath.Join(*root, "config", "webhook", "webhook.yaml")),
		ManagerDir:   orDefault(*managerDir, filepath.Join(*root, "config", "manager")),
		OLMDir:       orDefault(*olmDir, filepath.Join(*root, "config", "olm")),
		VulnDBDir:    orDefault(*vulnDir, filepath.Join(*root, "config", "vuln-db")),
		DocsDir:      orDefault(*docsDir, filepath.Join(*root, "docs")),
		SecurityFile: orDefault(*securityFile, filepath.Join(*root, "SECURITY.md")),
		ImagesFile:   *imagesFile, ImageArchivesDir: *archivesDir, UpgradeFixtureDir: *upgradeFixture, SigningKeyFile: *signingKey,
		KeyID: *keyID, TrustAnchorPath: orDefault(*anchor, filepath.Join(*root, "release-policy", "trusted-signers.yaml")),
		Now: now,
	}
	idx, err := bundle.Build(opt)
	if err != nil {
		return err
	}
	fmt.Printf("assembled bundle %s (version %s, artifacts %d, checksum file %s)\n", *out, idx.Version, len(idx.Artifacts), idx.ChecksumsFile)
	return nil
}

func orDefault(val, def string) string {
	if val == "" {
		return def
	}
	return val
}

func bundleValidate(args []string) error {
	fs := newFlagSet("bundle validate")
	dir := fs.String("dir", "", "bundle directory")
	root := fs.String("repo-root", ".", "repository root")
	anchor := fs.String("trust-anchor", "", "trusted-signers.yaml")
	nowStr := fs.String("now", "", "validation time RFC3339")
	maxAge := fs.Duration("max-vuln-age", 168*time.Hour, "maximum vulnerability DB age")
	expectedVersion := fs.String("expected-version", "", "expected bundle version")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" {
		return fmt.Errorf("--dir is required")
	}
	now, err := parseNow(*nowStr)
	if err != nil {
		return err
	}
	idx, err := bundle.Validate(bundle.ValidateOptions{
		Dir: *dir, TrustAnchorPath: orDefault(*anchor, filepath.Join(*root, "release-policy", "trusted-signers.yaml")),
		Now: now, MaxVulnDBAge: *maxAge, ExpectedVersion: *expectedVersion,
	})
	if err != nil {
		return err
	}
	fmt.Printf("bundle valid: version %s commit %s artifacts %d sbomRef %s\n", idx.Version, idx.Commit, len(idx.Artifacts), idx.SBOMRef)
	return nil
}

func bundleImport(args []string) error {
	fs := newFlagSet("bundle import")
	bundleDir := fs.String("bundle", "", "bundle directory")
	target := fs.String("target", "", "offline import target directory")
	root := fs.String("repo-root", ".", "repository root")
	anchor := fs.String("trust-anchor", "", "trusted-signers.yaml")
	offline := fs.Bool("offline", false, "confirm offline import (required; no network is used)")
	nowStr := fs.String("now", "", "import time RFC3339")
	maxAge := fs.Duration("max-vuln-age", 168*time.Hour, "maximum vulnerability DB age")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *bundleDir == "" || *target == "" {
		return fmt.Errorf("--bundle and --target are required")
	}
	now, err := parseNow(*nowStr)
	if err != nil {
		return err
	}
	rep, err := bundle.Import(bundle.ImportOptions{
		BundleDir: *bundleDir, TargetDir: *target,
		TrustAnchorPath: orDefault(*anchor, filepath.Join(*root, "release-policy", "trusted-signers.yaml")),
		Now:             now, MaxVulnDBAge: *maxAge, Offline: *offline,
	})
	if err != nil {
		return err
	}
	printJSON(rep)
	return nil
}

func bundleRefresh(args []string) error {
	fs := newFlagSet("bundle refresh")
	bundleDir := fs.String("bundle", "", "bundle directory")
	mirror := fs.String("mirror", "", "offline vulnerability DB mirror directory")
	schedule := fs.String("schedule", "", "security|general")
	root := fs.String("repo-root", ".", "repository root")
	anchor := fs.String("trust-anchor", "", "trusted-signers.yaml")
	keyFile := fs.String("key-file", "", "artifact signing key file")
	keyID := fs.String("key-id", "", "signing key id")
	nowStr := fs.String("now", "", "refresh time RFC3339")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *bundleDir == "" || *mirror == "" || *schedule == "" || *keyFile == "" || *keyID == "" {
		return fmt.Errorf("--bundle, --mirror, --schedule, --key-file and --key-id are required")
	}
	now, err := parseNow(*nowStr)
	if err != nil {
		return err
	}
	rep, err := bundle.Refresh(bundle.RefreshOptions{
		BundleDir: *bundleDir, MirrorDir: *mirror, Schedule: *schedule,
		TrustAnchorPath: orDefault(*anchor, filepath.Join(*root, "release-policy", "trusted-signers.yaml")),
		SigningKeyFile:  *keyFile, KeyID: *keyID, Now: now,
	})
	if err != nil {
		return err
	}
	printJSON(rep)
	return nil
}
