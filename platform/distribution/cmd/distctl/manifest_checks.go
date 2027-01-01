package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"monitoring.platform.io/distribution/internal/cve"
	"monitoring.platform.io/distribution/internal/docscheck"
	"monitoring.platform.io/distribution/internal/gates"
	"monitoring.platform.io/distribution/internal/hardening"
	"monitoring.platform.io/distribution/internal/license"
	"monitoring.platform.io/distribution/internal/manifest"
	"monitoring.platform.io/distribution/internal/olm"
	"monitoring.platform.io/distribution/internal/vulndb"
)

func cmdManifest(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: distctl manifest compose|validate ...")
	}
	switch args[0] {
	case "compose":
		fs := newFlagSet("manifest compose")
		root := fs.String("repo-root", ".", "repository root")
		u1Inputs := fs.String("u1-inputs", "", "U1 build inputs YAML (default <root>/config/build/build-inputs.yaml)")
		image := fs.String("image", "", "image build record JSON")
		sbomFile := fs.String("sbom", "", "CycloneDX SBOM file")
		signature := fs.String("signature", "", "image signature file")
		olmDir := fs.String("olm-dir", "", "OLM directory")
		olmRef := fs.String("olm-bundle-ref", "", "explicit olm bundle ref")
		sbomRef := fs.String("sbom-ref", "", "explicit sbom ref")
		sigRef := fs.String("signature-ref", "", "explicit signature ref")
		anchor := fs.String("trust-anchor", "", "trusted-signers.yaml")
		out := fs.String("out", "", "output release manifest YAML")
		nowStr := fs.String("now", "", "composition time RFC3339")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *image == "" || *sbomFile == "" || *signature == "" || *out == "" {
			return fmt.Errorf("--image, --sbom, --signature and --out are required")
		}
		now, err := parseNow(*nowStr)
		if err != nil {
			return err
		}
		u1Path := *u1Inputs
		if u1Path == "" {
			u1Path = filepath.Join(*root, "config", "build", "build-inputs.yaml")
		}
		olmDirectory := *olmDir
		if olmDirectory == "" {
			olmDirectory = filepath.Join(*root, "config", "olm")
		}
		anchorPath := *anchor
		if anchorPath == "" {
			anchorPath = filepath.Join(*root, "release-policy", "trusted-signers.yaml")
		}
		m, err := manifest.Compose(manifest.ComposeOptions{
			RepoRoot: *root, U1InputsPath: u1Path, ImageBuildPath: *image, SBOMPath: *sbomFile,
			SignaturePath: *signature, OLMDir: olmDirectory, OlmBundleRef: *olmRef, SbomRef: *sbomRef,
			SignatureRef: *sigRef, TrustAnchor: anchorPath, OutPath: *out, Now: now,
		})
		if err != nil {
			return err
		}
		fmt.Printf("wrote release manifest %s (version %s, digest %s, sbomRef %s, signatureRef %s, olmBundleRef %s)\n",
			*out, m.Version, m.Digest, m.SbomRef, m.SignatureRef, m.OlmBundleRef)
		return nil
	case "validate":
		fs := newFlagSet("manifest validate")
		file := fs.String("file", "", "release manifest YAML")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *file == "" {
			return fmt.Errorf("--file is required")
		}
		raw, err := os.ReadFile(*file)
		if err != nil {
			return err
		}
		m, err := manifest.ParseManifest(raw)
		if err != nil {
			return err
		}
		if err := manifest.ValidateReleaseManifest(m); err != nil {
			return err
		}
		fmt.Printf("release manifest valid: %s (version %s)\n", *file, m.Version)
		return nil
	default:
		return fmt.Errorf("unknown manifest subcommand %q", args[0])
	}
}

func parseScanners(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func cmdVulnDB(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: distctl vulndb validate|fetch ...")
	}
	switch args[0] {
	case "validate":
		fs := newFlagSet("vulndb validate")
		dir := fs.String("dir", "", "vuln-db directory")
		nowStr := fs.String("now", "", "validation time RFC3339")
		maxAgeStr := fs.String("max-age", "168h", "maximum DB age")
		scanners := fs.String("scanners", "trivy,grype", "required scanners")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *dir == "" {
			return fmt.Errorf("--dir is required")
		}
		now, err := parseNow(*nowStr)
		if err != nil {
			return err
		}
		maxAge, err := time.ParseDuration(*maxAgeStr)
		if err != nil {
			return fmt.Errorf("--max-age: %w", err)
		}
		idx, err := vulndb.ValidateDir(*dir, vulndb.ValidateOptions{Now: now, MaxAge: maxAge, RequireScanners: parseScanners(*scanners)})
		if err != nil {
			return err
		}
		printJSON(idx)
		return nil
	case "fetch":
		fs := newFlagSet("vulndb fetch")
		mirror := fs.String("mirror", "", "offline mirror directory")
		out := fs.String("out", "", "output vuln-db directory")
		nowStr := fs.String("now", "", "fetch time RFC3339")
		maxAgeStr := fs.String("max-age", "168h", "maximum DB age")
		scanners := fs.String("scanners", "trivy,grype", "required scanners")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *mirror == "" || *out == "" {
			return fmt.Errorf("--mirror and --out are required")
		}
		now, err := parseNow(*nowStr)
		if err != nil {
			return err
		}
		maxAge, err := time.ParseDuration(*maxAgeStr)
		if err != nil {
			return fmt.Errorf("--max-age: %w", err)
		}
		idx, err := vulndb.Fetch(*mirror, *out, vulndb.ValidateOptions{Now: now, MaxAge: maxAge, RequireScanners: parseScanners(*scanners)})
		if err != nil {
			return err
		}
		fmt.Printf("fetched vuln-db to %s (generatedAt %s, scanners %d)\n", *out, idx.GeneratedAt, len(idx.Databases))
		return nil
	default:
		return fmt.Errorf("unknown vulndb subcommand %q", args[0])
	}
}

func cmdOLM(args []string) error {
	if len(args) < 1 || args[0] != "validate" {
		return fmt.Errorf("usage: distctl olm validate ...")
	}
	fs := newFlagSet("olm validate")
	root := fs.String("repo-root", ".", "repository root")
	olmDir := fs.String("olm-dir", "", "OLM directory")
	crdDir := fs.String("crd-dir", "", "CRD directory")
	version := fs.String("version", "", "expected CSV version")
	pkg := fs.String("package", "", "expected bundle package name")
	runScorecard := fs.Bool("scorecard", false, "run operator-sdk scorecard")
	scorecardBin := fs.String("scorecard-bin", "", "scorecard binary (default operator-sdk)")
	requireScorecard := fs.Bool("require-scorecard", false, "fail if scorecard is unavailable")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	od := *olmDir
	if od == "" {
		od = filepath.Join(*root, "config", "olm")
	}
	cd := *crdDir
	if cd == "" {
		cd = filepath.Join(*root, "config", "crd", "bases")
	}
	opts := olm.Options{OLMDir: od, CRDDir: cd, Version: *version, PackageName: *pkg}
	rep, err := olm.Validate(opts)
	if err != nil {
		return err
	}
	fmt.Printf("OLM validation passed: CSV %s (%s), CRDs %d, package %s\n", rep.Name, rep.Version, len(rep.OwnedCRDs), rep.PackageName)
	if !*runScorecard {
		return nil
	}
	parent := filepath.Dir(od)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(parent, ".olm-bundle-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := olm.StageBundle(opts, stage); err != nil {
		return err
	}
	res, err := olm.RunScorecard(*scorecardBin, stage)
	if err != nil {
		return err
	}
	switch res.Status {
	case "skipped":
		fmt.Println("NOTICE: " + res.Message)
		if *requireScorecard {
			return fmt.Errorf("operator-sdk scorecard is required but unavailable")
		}
	case "passed":
		fmt.Println("OLM scorecard passed")
	}
	return nil
}

func cmdLicense(args []string) error {
	if len(args) < 1 || args[0] != "check" {
		return fmt.Errorf("usage: distctl license check ...")
	}
	fs := newFlagSet("license check")
	root := fs.String("repo-root", ".", "repository root")
	sboms := multiFlag{}
	fs.Var(&sboms, "sbom", "SBOM file to scan (repeatable)")
	imageContents := fs.String("image-contents", "", "image contents JSON")
	gomod := fs.String("gomod", "", "go.mod path (default <root>/platform/operator/go.mod)")
	depLicenses := fs.String("dep-licenses", "", "dependency license mapping")
	allowlist := fs.String("allowlist", "", "license allowlist YAML")
	exceptions := multiFlag{}
	fs.Var(&exceptions, "exceptions", "exceptions YAML (repeatable)")
	nowStr := fs.String("now", "", "check time RFC3339")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	now, err := parseNow(*nowStr)
	if err != nil {
		return err
	}
	gm := *gomod
	if gm == "" {
		gm = filepath.Join(*root, "platform", "operator", "go.mod")
	}
	if _, err := os.Stat(gm); err != nil {
		gm = ""
	}
	dl := *depLicenses
	if dl == "" {
		dl = filepath.Join(*root, "release-policy", "dependency-licenses.yaml")
	}
	al := *allowlist
	if al == "" {
		al = filepath.Join(*root, "release-policy", "license-allowlist.yaml")
	}
	exPaths := []string(exceptions)
	if len(exPaths) == 0 {
		exPaths = []string{
			filepath.Join(*root, "config", "license-exceptions.yaml"),
			filepath.Join(*root, "config", "build", "license-exceptions.yaml"),
		}
	}
	rep, err := license.Check(license.Options{
		RepoRoot: *root, SBOMPaths: sboms, ImageContentsPath: *imageContents,
		GoModPath: gm, DependencyLicensesPath: dl, AllowlistPath: al,
		ExceptionsPaths: exPaths, Now: now,
	})
	if err != nil {
		return err
	}
	printJSON(rep)
	if b := rep.Blocking(); len(b) > 0 {
		return fmt.Errorf("license gate failed: %d blocking findings", len(b))
	}
	return nil
}

func runHardeningCheck(root string, extra []string, noLatestExtra []string) []string {
	var violations []string
	for _, p := range []string{
		filepath.Join(root, "config", "manager", "manager.yaml"),
		filepath.Join(root, "config", "olm", "csv.yaml"),
	} {
		if _, err := os.Stat(p); err != nil {
			violations = append(violations, fmt.Sprintf("missing %s", p))
			continue
		}
		violations = append(violations, hardening.ValidateManifestFile(p)...)
	}
	for _, p := range extra {
		info, err := os.Stat(p)
		if err != nil {
			violations = append(violations, err.Error())
			continue
		}
		if info.IsDir() {
			_ = filepath.WalkDir(p, func(fp string, d os.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				ext := strings.ToLower(filepath.Ext(fp))
				if ext == ".yaml" || ext == ".yml" {
					violations = append(violations, hardening.ValidateManifestFile(fp)...)
				}
				return nil
			})
		} else {
			violations = append(violations, hardening.ValidateManifestFile(p)...)
		}
	}
	violations = append(violations, hardening.ValidateHelmChart(filepath.Join(root, "config", "helm", "operator-core"))...)
	if df := filepath.Join(root, "platform", "operator", "Dockerfile"); fileExists(df) {
		violations = append(violations, hardening.CheckDockerfile(df)...)
	}
	paths := append([]string{filepath.Join(root, "config")}, noLatestExtra...)
	if errs, err := hardening.CheckNoLatest(paths); err != nil {
		violations = append(violations, err.Error())
	} else {
		violations = append(violations, errs...)
	}
	return violations
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func cmdHardening(args []string) error {
	if len(args) < 1 || args[0] != "check" {
		return fmt.Errorf("usage: distctl hardening check ...")
	}
	fs := newFlagSet("hardening check")
	root := fs.String("repo-root", ".", "repository root")
	extra := multiFlag{}
	fs.Var(&extra, "extra", "extra manifest file or dir to validate (repeatable)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	violations := runHardeningCheck(*root, extra, extra)
	if len(violations) > 0 {
		for _, v := range violations {
			fmt.Println("violation:", v)
		}
		return fmt.Errorf("hardening check failed: %d violations", len(violations))
	}
	fmt.Println("hardening checks passed")
	return nil
}

func cmdNoLatest(args []string) error {
	if len(args) < 1 || args[0] != "check" {
		return fmt.Errorf("usage: distctl nolatest check --path <path> ...")
	}
	fs := newFlagSet("nolatest check")
	paths := multiFlag{}
	fs.Var(&paths, "path", "file or directory to scan (repeatable)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if len(paths) == 0 {
		return fmt.Errorf("at least one --path is required")
	}
	violations, err := hardening.CheckNoLatest(paths)
	if err != nil {
		return err
	}
	if len(violations) > 0 {
		for _, v := range violations {
			fmt.Println("violation:", v)
		}
		return fmt.Errorf("no-latest check failed: %d violations", len(violations))
	}
	fmt.Println("no-latest check passed")
	return nil
}

func cmdCVE(args []string) error {
	if len(args) < 1 || args[0] != "check" {
		return fmt.Errorf("usage: distctl cve check --findings <file>")
	}
	fs := newFlagSet("cve check")
	findingsFile := fs.String("findings", "", "findings JSON")
	nowStr := fs.String("now", "", "check time RFC3339")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *findingsFile == "" {
		return fmt.Errorf("--findings is required")
	}
	now, err := parseNow(*nowStr)
	if err != nil {
		return err
	}
	findings, err := cve.LoadFile(*findingsFile)
	if err != nil {
		return err
	}
	res := cve.Check(findings, now)
	printJSON(res)
	if !res.Passed {
		return fmt.Errorf("cve patch-response check failed: %d violations", len(res.Violations))
	}
	return nil
}

func cmdDocs(args []string) error {
	if len(args) < 1 || args[0] != "check" {
		return fmt.Errorf("usage: distctl docs check --repo-root <dir>")
	}
	fs := newFlagSet("docs check")
	root := fs.String("repo-root", ".", "repository root")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	errs := docscheck.Check(*root)
	if len(errs) > 0 {
		for _, e := range errs {
			fmt.Println("violation:", e)
		}
		return fmt.Errorf("docs check failed: %d violations", len(errs))
	}
	fmt.Println("docs and SECURITY.md checks passed")
	return nil
}

func cmdGates(args []string) error {
	if len(args) < 1 || args[0] != "run" {
		return fmt.Errorf("usage: distctl gates run ...")
	}
	fs := newFlagSet("gates run")
	root := fs.String("repo-root", ".", "repository root")
	mode := fs.String("mode", "pr", "pipeline mode pr|release")
	sboms := multiFlag{}
	fs.Var(&sboms, "sbom", "SBOM file (repeatable)")
	licenseSboms := multiFlag{}
	fs.Var(&licenseSboms, "license-sbom", "license gate SBOM (repeatable)")
	imageContents := fs.String("image-contents", "", "image contents JSON")
	scanReport := fs.String("scan-report", "", "image scan report JSON")
	cveFindings := fs.String("cve-findings", "", "CVE findings JSON")
	bundleDir := fs.String("bundle-dir", "", "bundle directory to validate")
	anchor := fs.String("trust-anchor", "", "trusted-signers.yaml")
	hardeningExtra := multiFlag{}
	fs.Var(&hardeningExtra, "hardening-extra", "extra manifest paths (repeatable)")
	noLatestExtra := multiFlag{}
	fs.Var(&noLatestExtra, "no-latest-extra", "extra no-latest paths (repeatable)")
	nowStr := fs.String("now", "", "evaluation time RFC3339")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	now, err := parseNow(*nowStr)
	if err != nil {
		return err
	}
	res, err := gates.Run(*root, *mode, gates.Overrides{
		SBOMFiles: sboms, LicenseSBOMs: licenseSboms, ImageContents: *imageContents,
		ScanReport: *scanReport, CVEFindingsFile: *cveFindings, BundleDir: *bundleDir,
		TrustAnchorPath: *anchor, HardeningExtra: hardeningExtra, NoLatestExtra: noLatestExtra, Now: now,
	})
	if err != nil {
		return err
	}
	printJSON(res)
	if res.Blocked() {
		return fmt.Errorf("pipeline gates blocked the %s pipeline", res.Mode)
	}
	fmt.Printf("pipeline gates passed (%s)\n", res.Mode)
	return nil
}

func cmdBundle(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: distctl bundle build|validate|import|refresh ...")
	}
	switch args[0] {
	case "build":
		return bundleBuild(args[1:])
	case "validate":
		return bundleValidate(args[1:])
	case "import":
		return bundleImport(args[1:])
	case "refresh":
		return bundleRefresh(args[1:])
	default:
		return fmt.Errorf("unknown bundle subcommand %q", args[0])
	}
}

func parsePlatformFlags(flags multiFlag) (map[string]string, error) {
	out := map[string]string{}
	for _, p := range flags {
		kv := strings.SplitN(p, "=", 2)
		if len(kv) != 2 {
			return nil, fmt.Errorf("--platform %q must be platform=sha256:...", p)
		}
		out[kv[0]] = kv[1]
	}
	return out, nil
}

func jsonPreview(v interface{}) string {
	out, _ := json.Marshal(v)
	return string(out)
}
