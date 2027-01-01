package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"monitoring.platform.io/distribution/internal/digest"
	"monitoring.platform.io/distribution/internal/sbom"
	"monitoring.platform.io/distribution/internal/signing"
	"monitoring.platform.io/distribution/internal/tag"
	"monitoring.platform.io/distribution/internal/trust"
	"monitoring.platform.io/distribution/internal/yamlutil"
)

func cmdDigest(args []string) error {
	if len(args) < 2 || args[0] != "path" {
		return fmt.Errorf("usage: distctl digest path <path>")
	}
	d, err := digest.OfPath(args[1])
	if err != nil {
		return err
	}
	fmt.Println(d)
	return nil
}

func cmdSBOM(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: distctl sbom generate|validate ...")
	}
	switch args[0] {
	case "generate":
		return sbomGenerate(args[1:])
	case "validate":
		return sbomValidate(args[1:])
	default:
		return fmt.Errorf("unknown sbom subcommand %q", args[0])
	}
}

func loadManifestRefs(root string) (map[string]string, error) {
	m, err := yamlutil.ParseOne(filepath.Join(root, "config", "build", "manifest-refs.yaml"))
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, k := range []string{"repository", "digest", "version"} {
		out[k] = yamlutil.String(m, k)
	}
	return out, nil
}

func sbomGenerate(args []string) error {
	fs := newFlagSet("sbom generate")
	root := fs.String("repo-root", ".", "repository root")
	version := fs.String("version", "", "release version (semver without v)")
	commit := fs.String("commit", "unknown", "source commit")
	repository := fs.String("repository", "", "operator repository")
	indexDigest := fs.String("index-digest", "", "operator image index digest")
	platformsFlags := multiFlag{}
	fs.Var(&platformsFlags, "platform", "platform=digest (repeatable)")
	imageBuild := fs.String("image-build", "", "optional image build JSON for platform digests")
	chartDir := fs.String("chart-dir", "", "Helm chart dir")
	crdRef := fs.String("crd", "config/crd/bases", "CRD manifests ref")
	rbacRef := fs.String("rbac", "config/rbac/role.yaml", "RBAC manifest ref")
	webhookRef := fs.String("webhook", "config/webhook/webhook.yaml", "webhook manifest ref")
	managerRef := fs.String("manager", "config/manager", "operator manifests dir")
	goMod := fs.String("gomod", "platform/operator/go.mod", "operator go.mod")
	depLicenses := fs.String("dep-licenses", "release-policy/dependency-licenses.yaml", "dependency license mapping")
	out := fs.String("out", "", "output SBOM file")
	nowStr := fs.String("now", "", "timestamp (RFC3339, reproducible builds)")
	licenseID := fs.String("license", "Apache-2.0", "artifact license")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *out == "" {
		return fmt.Errorf("--out is required")
	}
	now, err := parseNow(*nowStr)
	if err != nil {
		return err
	}
	platforms := map[string]string{}
	for _, p := range platformsFlags {
		kv := strings.SplitN(p, "=", 2)
		if len(kv) != 2 {
			return fmt.Errorf("--platform %q must be platform=sha256:...", p)
		}
		platforms[kv[0]] = kv[1]
	}
	if *imageBuild != "" {
		ib, err := readImageBuild(*imageBuild)
		if err != nil {
			return err
		}
		if *version == "" {
			*version = ib.Version
		}
		if *repository == "" {
			*repository = ib.Repository
		}
		if *indexDigest == "" {
			*indexDigest = ib.IndexDigest
		}
		if *commit == "unknown" || *commit == "" {
			*commit = ib.Commit
		}
		for k, v := range ib.Platforms {
			if _, exists := platforms[k]; !exists {
				platforms[k] = v
			}
		}
	}
	refs, err := loadManifestRefs(*root)
	if err != nil && (*version == "" || *repository == "" || *indexDigest == "") {
		return fmt.Errorf("manifest-refs fallback failed: %w", err)
	}
	if *version == "" {
		*version = refs["version"]
	}
	if *repository == "" {
		*repository = refs["repository"]
	}
	if *indexDigest == "" {
		*indexDigest = refs["digest"]
	}
	for _, p := range []string{"linux/amd64", "linux/arm64"} {
		if _, ok := platforms[p]; !ok {
			platforms[p] = digest.OfBytes([]byte("platform-placeholder:" + p + ":" + *indexDigest))
		}
	}
	if *chartDir == "" {
		*chartDir = filepath.Join(*root, "config", "helm", "operator-core")
	}
	chart, err := yamlutil.ParseOne(filepath.Join(*chartDir, "Chart.yaml"))
	if err != nil {
		return err
	}
	chartName := yamlutil.String(chart, "name")
	chartVersion := yamlutil.String(chart, "version")
	chartDigest, err := digest.OfDir(*chartDir)
	if err != nil {
		return err
	}
	manifests := map[string]string{}
	for role, ref := range map[string]string{"crd": *crdRef, "rbac": *rbacRef, "webhook": *webhookRef} {
		p := ref
		if !filepath.IsAbs(p) {
			p = filepath.Join(*root, p)
		}
		d, err := digest.OfPath(p)
		if err != nil {
			return fmt.Errorf("%s manifests: %w", role, err)
		}
		manifests[role] = d
	}
	managerPath := *managerRef
	if !filepath.IsAbs(managerPath) {
		managerPath = filepath.Join(*root, managerPath)
	}
	if d, err := digest.OfDir(managerPath); err == nil {
		manifests["operator"] = d
	}
	depLicMap := map[string]string{}
	depPath := *depLicenses
	if !filepath.IsAbs(depPath) {
		depPath = filepath.Join(*root, depPath)
	}
	if raw, err := os.ReadFile(depPath); err == nil {
		var doc struct {
			Modules map[string]string `yaml:"modules"`
		}
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			return fmt.Errorf("parse dependency licenses: %w", err)
		}
		depLicMap = doc.Modules
	} else {
		return fmt.Errorf("dependency license mapping: %w", err)
	}
	goModPath := *goMod
	if !filepath.IsAbs(goModPath) {
		goModPath = filepath.Join(*root, goModPath)
	}
	bom, err := sbom.Generate(sbom.GenerateOptions{
		Version: *version, Commit: *commit, Repository: *repository, IndexDigest: *indexDigest,
		Platforms: platforms, ChartName: chartName, ChartVersion: chartVersion, ChartDigest: chartDigest,
		Manifests: manifests, GoModPath: goModPath, DepLicenses: depLicMap, Timestamp: now, License: *licenseID,
	})
	if err != nil {
		return err
	}
	if err := sbom.Validate(bom, &sbom.Expectation{Repository: *repository, IndexDigest: *indexDigest, Version: *version,
		RequireKinds: []string{"helm-chart", "kubernetes-manifests"}}); err != nil {
		return fmt.Errorf("generated sbom invalid: %w", err)
	}
	data, err := sbom.Marshal(bom)
	if err != nil {
		return err
	}
	if err := writeFile(*out, data); err != nil {
		return err
	}
	fmt.Printf("wrote cyclonedx sbom %s (sha256:%s)\n", *out, digest.HexBytes(data))
	return nil
}

func sbomValidate(args []string) error {
	fs := newFlagSet("sbom validate")
	file := fs.String("file", "", "SBOM file")
	repository := fs.String("repository", "", "expected repository")
	indexDigest := fs.String("index-digest", "", "expected index digest")
	version := fs.String("version", "", "expected version")
	requireKinds := multiFlag{}
	fs.Var(&requireKinds, "require-kind", "required artifact kind")
	requirePlatforms := multiFlag{}
	fs.Var(&requirePlatforms, "require-platform", "required platform")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *file == "" {
		return fmt.Errorf("--file is required")
	}
	exp := &sbom.Expectation{Repository: *repository, IndexDigest: *indexDigest, Version: *version,
		RequireKinds: requireKinds, RequirePlatform: requirePlatforms}
	if _, err := sbom.ValidateFile(*file, exp); err != nil {
		return err
	}
	fmt.Printf("sbom valid: %s\n", *file)
	return nil
}

func cmdSign(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: distctl sign artifact|image ...")
	}
	switch args[0] {
	case "artifact":
		fs := newFlagSet("sign artifact")
		keyFile := fs.String("key-file", "", "ed25519 private key file")
		keyID := fs.String("key-id", "", "trusted key id")
		artifact := fs.String("artifact", "", "artifact file")
		name := fs.String("name", "", "artifact name bound in signature")
		out := fs.String("out", "", "signature output file")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *keyFile == "" || *keyID == "" || *artifact == "" || *out == "" {
			return fmt.Errorf("--key-file, --key-id, --artifact and --out are required")
		}
		priv, err := signing.LoadPrivateKey(*keyFile)
		if err != nil {
			return err
		}
		content, err := os.ReadFile(*artifact)
		if err != nil {
			return err
		}
		if *name == "" {
			*name = filepath.Base(*artifact)
		}
		env, err := signing.SignArtifact(priv, *keyID, *name, content)
		if err != nil {
			return err
		}
		data, err := signing.Encode(env)
		if err != nil {
			return err
		}
		if err := writeFile(*out, data); err != nil {
			return err
		}
		fmt.Printf("signed artifact %s -> %s (key %s)\n", *artifact, *out, *keyID)
		return nil
	case "image":
		fs := newFlagSet("sign image")
		keyFile := fs.String("key-file", "", "ed25519 private key file")
		keyID := fs.String("key-id", "", "trusted key id")
		repository := fs.String("repository", "", "image repository")
		indexDigest := fs.String("index-digest", "", "image index digest")
		version := fs.String("version", "", "release version")
		commit := fs.String("commit", "unknown", "source commit")
		sbomRef := fs.String("sbom-ref", "", "SBOM reference")
		tagName := fs.String("tag", "", "tag (default v<version>)")
		platformFlags := multiFlag{}
		fs.Var(&platformFlags, "platform", "platform=digest (repeatable)")
		out := fs.String("out", "", "signature output")
		provOut := fs.String("provenance-out", "", "provenance output")
		u1Digest := fs.String("u1-inputs-digest", "", "U1 build inputs digest")
		sbomDigest := fs.String("sbom-digest", "", "SBOM digest")
		invocation := fs.String("invocation-id", "", "CI invocation id")
		nowStr := fs.String("now", "", "build timestamp RFC3339")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *keyFile == "" || *keyID == "" || *repository == "" || *indexDigest == "" || *version == "" || *out == "" || *provOut == "" {
			return fmt.Errorf("--key-file, --key-id, --repository, --index-digest, --version, --out and --provenance-out are required")
		}
		now, err := parseNow(*nowStr)
		if err != nil {
			return err
		}
		if now.IsZero() {
			now = time.Now().UTC()
		}
		priv, err := signing.LoadPrivateKey(*keyFile)
		if err != nil {
			return err
		}
		platforms := map[string]string{}
		var platformNames []string
		for _, p := range platformFlags {
			kv := strings.SplitN(p, "=", 2)
			if len(kv) != 2 {
				return fmt.Errorf("--platform %q must be platform=sha256:...", p)
			}
			platforms[kv[0]] = kv[1]
			platformNames = append(platformNames, kv[0])
		}
		if len(platforms) < 2 {
			return fmt.Errorf("image signing requires at least linux/amd64 and linux/arm64 platform digests")
		}
		env, err := signing.SignImage(priv, *keyID, *repository, *indexDigest, *version, *commit, *sbomRef, platformNames)
		if err != nil {
			return err
		}
		data, err := signing.Encode(env)
		if err != nil {
			return err
		}
		if err := writeFile(*out, data); err != nil {
			return err
		}
		tagNameVal := *tagName
		if tagNameVal == "" {
			tagNameVal = "v" + *version
		}
		prov, err := signing.BuildProvenance(signing.ProvenanceInput{
			Repository: *repository, IndexDigest: *indexDigest, Version: *version, Tag: tagNameVal,
			Commit: *commit, Platforms: platforms, U1InputsDigest: *u1Digest, SBOMDigest: *sbomDigest,
			InvocationID: *invocation, Started: now, Finished: now,
		})
		if err != nil {
			return err
		}
		provBytes, err := signing.EncodeProvenance(prov)
		if err != nil {
			return err
		}
		if err := writeFile(*provOut, provBytes); err != nil {
			return err
		}
		fmt.Printf("signed image %s@%s -> %s, provenance -> %s\n", *repository, *indexDigest, *out, *provOut)
		return nil
	default:
		return fmt.Errorf("unknown sign subcommand %q", args[0])
	}
}

func cmdVerify(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: distctl verify signature|checksums ...")
	}
	switch args[0] {
	case "trust":
		return cmdTrustValidate(args[1:])
	case "signature":
		fs := newFlagSet("verify signature")
		sigFile := fs.String("signature", "", "signature file")
		anchorPath := fs.String("trust-anchor", "", "trusted-signers.yaml")
		artifact := fs.String("artifact", "", "artifact file to verify (artifact signature)")
		name := fs.String("name", "", "expected artifact name")
		repository := fs.String("repository", "", "expected image repository")
		digestStr := fs.String("digest", "", "expected image index digest")
		nowStr := fs.String("now", "", "verification time RFC3339")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *sigFile == "" || *anchorPath == "" {
			return fmt.Errorf("--signature and --trust-anchor are required")
		}
		now, err := parseNow(*nowStr)
		if err != nil {
			return err
		}
		anchor, err := trust.Load(*anchorPath)
		if err != nil {
			return err
		}
		raw, err := os.ReadFile(*sigFile)
		if err != nil {
			return err
		}
		env, err := signing.Decode(raw)
		if err != nil {
			return err
		}
		switch {
		case *artifact != "":
			content, err := os.ReadFile(*artifact)
			if err != nil {
				return err
			}
			if _, err := signing.VerifyArtifact(anchor, now, env, *name, content); err != nil {
				return err
			}
			fmt.Printf("artifact signature valid: %s (key %s)\n", *artifact, env.KeyID)
			return nil
		case *digestStr != "":
			if _, err := signing.VerifyImage(anchor, now, env, *repository, *digestStr); err != nil {
				return err
			}
			fmt.Printf("image signature valid: %s@%s (key %s)\n", *repository, *digestStr, env.KeyID)
			return nil
		default:
			return fmt.Errorf("provide --artifact or --digest")
		}
	case "checksums":
		fs := newFlagSet("verify checksums")
		dir := fs.String("dir", "", "root directory")
		file := fs.String("file", "", "checksums file (default <dir>/checksums.txt)")
		excludes := multiFlag{}
		fs.Var(&excludes, "exclude", "relative path to exclude (repeatable)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *dir == "" {
			return fmt.Errorf("--dir is required")
		}
		checksumsPath := *file
		if checksumsPath == "" {
			checksumsPath = filepath.Join(*dir, "checksums.txt")
		}
		excl := map[string]bool{}
		for _, e := range excludes {
			excl[e] = true
		}
		entries, err := digest.VerifyChecksums(*dir, checksumsPath, excl)
		if err != nil {
			return err
		}
		fmt.Printf("checksums valid: %d entries verified\n", len(entries))
		return nil
	default:
		return fmt.Errorf("unknown verify subcommand %q", args[0])
	}
}

func cmdTag(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: distctl tag verify|create ...")
	}
	switch args[0] {
	case "verify":
		fs := newFlagSet("tag verify")
		tagName := fs.String("tag", "", "tag name vMAJOR.MINOR.PATCH")
		repo := fs.String("repo", "", "git repository")
		objFile := fs.String("tag-object-file", "", "raw annotated tag object file (fixture)")
		anchorPath := fs.String("trust-anchor", "", "trusted-signers.yaml")
		expectedCommit := fs.String("expected-commit", "", "expected commit SHA")
		nowStr := fs.String("now", "", "verification time RFC3339")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *tagName == "" || *anchorPath == "" {
			return fmt.Errorf("--tag and --trust-anchor are required")
		}
		now, err := parseNow(*nowStr)
		if err != nil {
			return err
		}
		anchor, err := trust.Load(*anchorPath)
		if err != nil {
			return err
		}
		if *objFile != "" {
			raw, err := os.ReadFile(*objFile)
			if err != nil {
				return err
			}
			obj, err := tag.VerifyObject(anchor, now, string(raw), *tagName, *expectedCommit)
			if err != nil {
				return err
			}
			fmt.Printf("tag valid: %s -> %s (signed annotated)\n", obj.Tag, obj.Object)
			return nil
		}
		if *repo == "" {
			return fmt.Errorf("provide --repo or --tag-object-file")
		}
		obj, err := tag.VerifyRepo(anchor, now, *repo, *tagName, *expectedCommit)
		if err != nil {
			return err
		}
		fmt.Printf("tag valid: %s -> %s (signed annotated)\n", obj.Tag, obj.Object)
		return nil
	case "create":
		fs := newFlagSet("tag create")
		repo := fs.String("repo", ".", "git repository")
		tagName := fs.String("tag", "", "tag name")
		commit := fs.String("commit", "HEAD", "target commit")
		keyFile := fs.String("key-file", "", "tag signing key file")
		keyID := fs.String("key-id", "", "tag signing key id")
		message := fs.String("message", "Release", "tag message")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *tagName == "" || *keyFile == "" || *keyID == "" {
			return fmt.Errorf("--tag, --key-file and --key-id are required")
		}
		priv, err := signing.LoadPrivateKey(*keyFile)
		if err != nil {
			return err
		}
		if err := tag.CreateRepoTag(priv, *keyID, *repo, *tagName, *commit, *message); err != nil {
			return err
		}
		fmt.Printf("created signed annotated tag %s\n", *tagName)
		return nil
	default:
		return fmt.Errorf("unknown tag subcommand %q", args[0])
	}
}

func cmdKeygen(args []string) error {
	if len(args) < 1 || args[0] != "trust-fixture" {
		return fmt.Errorf("usage: distctl keygen trust-fixture --out-dir DIR [--artifact-key-id ID] [--tag-key-id ID]")
	}
	fs := newFlagSet("keygen trust-fixture")
	outDir := fs.String("out-dir", "", "output directory")
	artifactKeyID := fs.String("artifact-key-id", "fixture-artifact-key", "artifact key id")
	tagKeyID := fs.String("tag-key-id", "fixture-tag-key", "tag key id")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *outDir == "" {
		return fmt.Errorf("--out-dir is required")
	}
	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		return err
	}
	artPub, artPriv, err := signing.GenerateKey()
	if err != nil {
		return err
	}
	tagPub, tagPriv, err := signing.GenerateKey()
	if err != nil {
		return err
	}
	artKeyPath := filepath.Join(*outDir, "artifact.key")
	tagKeyPath := filepath.Join(*outDir, "tag.key")
	anchorPath := filepath.Join(*outDir, "trusted-signers.yaml")
	if err := os.WriteFile(artKeyPath, []byte(base64.StdEncoding.EncodeToString(artPriv.Seed())+"\n"), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(tagKeyPath, []byte(base64.StdEncoding.EncodeToString(tagPriv.Seed())+"\n"), 0o600); err != nil {
		return err
	}
	anchor := fmt.Sprintf(`schemaVersion: 1
rotationPolicy:
  dualApproval: true
  overlapDays: 30
signers:
  artifact-signing:
    - keyId: %s
      algorithm: ed25519
      publicKey: %s
      fingerprint: %s
      status: active
      roles: ["artifact"]
  tag-signing:
    - keyId: %s
      algorithm: ed25519
      publicKey: %s
      fingerprint: %s
      status: active
      roles: ["tag"]
`, *artifactKeyID, trust.PublicKeyBase64(artPub), trust.Fingerprint(artPub),
		*tagKeyID, trust.PublicKeyBase64(tagPub), trust.Fingerprint(tagPub))
	if err := os.WriteFile(anchorPath, []byte(anchor), 0o644); err != nil {
		return err
	}
	printJSON(map[string]string{
		"artifactKeyFile": artKeyPath, "artifactKeyId": *artifactKeyID,
		"tagKeyFile": tagKeyPath, "tagKeyId": *tagKeyID,
		"trustAnchor": anchorPath,
		"note":        "ephemeral dry-run fixture keys; never use for production releases",
	})
	_ = ed25519.PrivateKeySize
	return nil
}
