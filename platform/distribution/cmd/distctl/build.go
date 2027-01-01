package main

import (
	"archive/tar"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"monitoring.platform.io/distribution/internal/bundle"
	"monitoring.platform.io/distribution/internal/digest"
	"monitoring.platform.io/distribution/internal/gates"
	"monitoring.platform.io/distribution/internal/trust"
	"monitoring.platform.io/distribution/internal/vulndb"
)

func cmdBuildMultiarch(args []string) error {
	fs := newFlagSet("build-multiarch")
	root := fs.String("repo-root", ".", "repository root")
	version := fs.String("version", "", "release version (semver without v)")
	commit := fs.String("commit", "", "source commit")
	repository := fs.String("repository", "", "operator image repository")
	outDir := fs.String("out-dir", "", "output directory")
	dryRun := fs.Bool("dry-run", false, "write synthetic dry-run artifacts")
	imagesFile := fs.String("images-file", "", "release images YAML")
	allowSkip := fs.Bool("allow-skip-missing-tools", false, "skip with explicit notice when docker/buildx is absent")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *outDir == "" {
		return fmt.Errorf("--out-dir is required")
	}
	if *version == "" || *commit == "" {
		return fmt.Errorf("--version and --commit are required")
	}
	refs, err := loadManifestRefs(*root)
	if err != nil && *repository == "" {
		return fmt.Errorf("resolve repository default: %w", err)
	}
	if *repository == "" {
		*repository = refs["repository"]
	}
	imagesPath := *imagesFile
	if imagesPath == "" {
		imagesPath = filepath.Join(*root, "config", "build", "bundle-images.yaml")
	}
	rawImages, err := os.ReadFile(imagesPath)
	if err != nil {
		return fmt.Errorf("read images file: %w", err)
	}
	var im bundle.ImagesManifest
	if err := yaml.Unmarshal(rawImages, &im); err != nil {
		return fmt.Errorf("parse images file: %w", err)
	}
	if !*dryRun {
		if _, err := exec.LookPath("docker"); err != nil {
			msg := "NOTICE: SKIPPED docker buildx multi-arch build: docker not installed (dry-run only; not counted as a passed build)"
			if *allowSkip {
				fmt.Println(msg)
				return nil
			}
			return fmt.Errorf("docker/buildx is required for a real multi-arch build; install docker buildx or use --dry-run for fixtures")
		}
		return realMultiarchBuild(*root, *repository, *version, *commit, *outDir, imagesPath)
	}
	if err := os.MkdirAll(filepath.Join(*outDir, "images"), 0o755); err != nil {
		return err
	}
	platforms := map[string]string{
		"linux/amd64": digest.OfBytes([]byte(fmt.Sprintf("operator-core-image:%s:%s:linux/amd64", *version, *commit))),
		"linux/arm64": digest.OfBytes([]byte(fmt.Sprintf("operator-core-image:%s:%s:linux/arm64", *version, *commit))),
	}
	indexDigest := digest.OfBytes([]byte(fmt.Sprintf("operator-core-index:%s:%s:%s:%s|%s", *repository, *version, *commit, platforms["linux/amd64"], platforms["linux/arm64"])))
	for i := range im.Images {
		if im.Images[i].Role == "operator" {
			im.Images[i].Repository = *repository
			im.Images[i].Version = *version
			im.Images[i].Digest = indexDigest
			im.Images[i].Platforms = []string{"linux/amd64", "linux/arm64"}
		}
		archivePath := filepath.Join(*outDir, "images", im.Images[i].Name+".tar")
		if err := writeSyntheticArchive(archivePath, im.Images[i], *version, *commit); err != nil {
			return err
		}
	}
	outImages, err := yaml.Marshal(&im)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(*outDir, "bundle-images.yaml"), outImages, 0o644); err != nil {
		return err
	}
	build := map[string]interface{}{
		"repository":  *repository,
		"tag":         "v" + *version,
		"version":     *version,
		"indexDigest": indexDigest,
		"commit":      *commit,
		"platforms":   platforms,
		"dryRun":      true,
		"targets":     []string{"linux/amd64", "linux/arm64"},
		"note":        "synthetic dry-run artifacts; not a release build",
	}
	out, _ := json.MarshalIndent(build, "", "  ")
	if err := os.WriteFile(filepath.Join(*outDir, "image-build.json"), append(out, '\n'), 0o644); err != nil {
		return err
	}
	fmt.Printf("DRY-RUN multi-arch build metadata written to %s (index %s; synthetic artifacts, not a release)\n", *outDir, indexDigest)
	return nil
}

func writeSyntheticArchive(path string, img bundle.ImageEntry, version, commit string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	meta := map[string]interface{}{
		"name": img.Name, "role": img.Role, "repository": img.Repository, "version": img.Version,
		"digest": img.Digest, "platforms": img.Platforms, "releaseVersion": version,
		"commit": commit, "mode": "dry-run-fixture",
	}
	raw, _ := json.MarshalIndent(meta, "", "  ")
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	tw := tar.NewWriter(f)
	hdr := &tar.Header{Name: "metadata.json", Mode: 0o644, Size: int64(len(raw) + 1), ModTime: time.Unix(0, 0).UTC()}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	if _, err := tw.Write(append(raw, '\n')); err != nil {
		return err
	}
	return tw.Close()
}

// readTarEntry streams a tar archive and returns the content of the named entry.
func readTarEntry(path, name string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	tr := tar.NewReader(f)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if strings.TrimPrefix(hdr.Name, "./") == name {
			return io.ReadAll(io.LimitReader(tr, 64<<20))
		}
	}
	return nil, fmt.Errorf("%s not found in %s", name, path)
}

type ociIndexManifest struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Platform  *struct {
		OS           string `json:"os"`
		Architecture string `json:"architecture"`
	} `json:"platform"`
}

func collectOCIPlatformDigests(manifests []ociIndexManifest, out map[string]string) {
	for _, m := range manifests {
		if m.Platform == nil {
			continue
		}
		if m.Platform.OS != "linux" {
			continue
		}
		if m.Platform.Architecture != "amd64" && m.Platform.Architecture != "arm64" {
			continue
		}
		if digest.ValidateFormat(m.Digest) != nil {
			continue
		}
		out[m.Platform.OS+"/"+m.Platform.Architecture] = m.Digest
	}
}

// parseOCIIndexArchive reads the OCI image index from a buildx OCI archive and
// returns the linux/amd64 and linux/arm64 manifest digests.
func parseOCIIndexArchive(archivePath string) (map[string]string, error) {
	raw, err := readTarEntry(archivePath, "index.json")
	if err != nil {
		return nil, fmt.Errorf("read OCI index from %s: %w", archivePath, err)
	}
	var idx struct {
		Manifests []ociIndexManifest `json:"manifests"`
	}
	if err := json.Unmarshal(raw, &idx); err != nil {
		return nil, fmt.Errorf("parse OCI index %s: %w", archivePath, err)
	}
	platforms := map[string]string{}
	collectOCIPlatformDigests(idx.Manifests, platforms)
	// buildx may emit a top-level OCI index whose single entry is a nested
	// image index (attestations/provenance manifests live beside it).
	for _, m := range idx.Manifests {
		if m.Platform != nil || !strings.Contains(m.MediaType, "image.index") {
			continue
		}
		if err := digest.ValidateFormat(m.Digest); err != nil {
			continue
		}
		blobRaw, err := readTarEntry(archivePath, "blobs/sha256/"+strings.TrimPrefix(m.Digest, "sha256:"))
		if err != nil {
			return nil, fmt.Errorf("read nested OCI index blob for %s: %w", archivePath, err)
		}
		var nested struct {
			Manifests []ociIndexManifest `json:"manifests"`
		}
		if err := json.Unmarshal(blobRaw, &nested); err != nil {
			return nil, fmt.Errorf("parse nested OCI index in %s: %w", archivePath, err)
		}
		collectOCIPlatformDigests(nested.Manifests, platforms)
	}
	for _, p := range []string{"linux/amd64", "linux/arm64"} {
		if _, ok := platforms[p]; !ok {
			return nil, fmt.Errorf("OCI archive %s is missing platform %s", archivePath, p)
		}
	}
	return platforms, nil
}

// exportImageArchive mirrors one digest-pinned release-scope image into an
// OCI/docker archive using skopeo (preferred, preserves all platforms) or
// docker. Digests are pulled by manifest digest, so the exported content is
// content-addressed and cannot drift from the pinned digest.
func exportImageArchive(reference, digestValue, dest string) error {
	ref := reference + "@" + digestValue
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	if _, err := exec.LookPath("skopeo"); err == nil {
		cmd := exec.Command("skopeo", "copy", "--all", "docker://"+ref, "oci-archive:"+dest)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("skopeo copy %s: %w", ref, err)
		}
	} else if _, err := exec.LookPath("docker"); err == nil {
		pull := exec.Command("docker", "pull", ref)
		pull.Stdout = os.Stdout
		pull.Stderr = os.Stderr
		if err := pull.Run(); err != nil {
			return fmt.Errorf("docker pull %s: %w", ref, err)
		}
		save := exec.Command("docker", "save", "-o", dest, ref)
		save.Stdout = os.Stdout
		save.Stderr = os.Stderr
		if err := save.Run(); err != nil {
			return fmt.Errorf("docker save %s: %w", ref, err)
		}
	} else {
		return fmt.Errorf("skopeo or docker is required to mirror release-scope image %s", ref)
	}
	info, err := os.Stat(dest)
	if err != nil || info.Size() == 0 {
		return fmt.Errorf("image archive %s was not written for %s", dest, ref)
	}
	return nil
}

func realMultiarchBuild(root, repository, version, commit, outDir, imagesPath string) error {
	// Real build: buildx builds one OCI image index for linux/amd64 +
	// linux/arm64 and writes an OCI layout archive; every other release-scope
	// image in bundle-images.yaml is mirrored by manifest digest so the offline
	// bundle can archive all of them.
	if err := os.MkdirAll(filepath.Join(outDir, "images"), 0o755); err != nil {
		return err
	}
	target := filepath.Join(outDir, "images", "operator-core.tar")
	metaPath := filepath.Join(outDir, "buildx-metadata.json")
	args := []string{
		"buildx", "build",
		"--platform", "linux/amd64,linux/arm64",
		"-t", repository + ":v" + version,
		"--build-arg", "VERSION=" + version,
		"--metadata-file", metaPath,
		"--output", "type=oci,dest=" + target,
		filepath.Join(root, "platform", "operator"),
	}
	cmd := exec.Command("docker", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("docker buildx build failed: %w", err)
	}
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		return fmt.Errorf("read buildx metadata: %w", err)
	}
	var meta map[string]interface{}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return fmt.Errorf("parse buildx metadata: %w", err)
	}
	indexDigest, _ := meta["containerimage.digest"].(string)
	if err := digest.ValidateFormat(indexDigest); err != nil {
		return fmt.Errorf("buildx metadata missing containerimage.digest: %w", err)
	}
	platforms, err := parseOCIIndexArchive(target)
	if err != nil {
		return err
	}
	rawImages, err := os.ReadFile(imagesPath)
	if err != nil {
		return fmt.Errorf("read images file: %w", err)
	}
	var im bundle.ImagesManifest
	if err := yaml.Unmarshal(rawImages, &im); err != nil {
		return fmt.Errorf("parse images file: %w", err)
	}
	for i := range im.Images {
		img := &im.Images[i]
		if img.Role == "operator" {
			img.Repository = repository
			img.Version = version
			img.Digest = indexDigest
			img.Platforms = []string{"linux/amd64", "linux/arm64"}
			continue
		}
		if err := digest.ValidateFormat(img.Digest); err != nil {
			return fmt.Errorf("release image %s digest: %w", img.Name, err)
		}
		if strings.Contains(img.Version, "latest") {
			return fmt.Errorf("release image %s must not use latest", img.Name)
		}
		dest := filepath.Join(outDir, "images", img.Name+".tar")
		if err := exportImageArchive(img.Repository, img.Digest, dest); err != nil {
			return err
		}
	}
	outImages, err := yaml.Marshal(&im)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(outDir, "bundle-images.yaml"), outImages, 0o644); err != nil {
		return err
	}
	build := map[string]interface{}{
		"repository": repository, "tag": "v" + version, "version": version,
		"indexDigest": indexDigest, "commit": commit,
		"platforms": platforms,
		"archive":   target, "dryRun": false,
	}
	out, _ := json.MarshalIndent(build, "", "  ")
	if err := os.WriteFile(filepath.Join(outDir, "image-build.json"), append(out, '\n'), 0o644); err != nil {
		return err
	}
	fmt.Printf("built multi-arch operator image index %s (%s@v%s)\n", indexDigest, repository, version)
	return nil
}

func cmdFixture(args []string) error {
	if len(args) < 1 || args[0] != "vuln-db-mirror" {
		return fmt.Errorf("usage: distctl fixture vuln-db-mirror --out DIR --published-at RFC3339")
	}
	fs := newFlagSet("fixture vuln-db-mirror")
	out := fs.String("out", "", "output mirror directory")
	published := fs.String("published-at", "", "publishedAt RFC3339")
	trivyVersion := fs.String("trivy-version", "2026.12.31.1", "trivy dbVersion")
	grypeVersion := fs.String("grype-version", "v6.0.0", "grype dbVersion")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *out == "" || *published == "" {
		return fmt.Errorf("--out and --published-at are required")
	}
	if _, err := time.Parse(time.RFC3339, *published); err != nil {
		return fmt.Errorf("--published-at must be RFC3339: %w", err)
	}
	files := []struct {
		rel     string
		content string
		scanner string
		dbType  string
		version string
	}{
		{"trivy/trivy.db", "fixture trivy vulnerability database\n", "trivy", "trivy-db", *trivyVersion},
		{"grype/vulnerability.db", "fixture grype vulnerability database\n", "grype", "grype-db", *grypeVersion},
	}
	byScanner := map[string]vulndb.Database{}
	var dbs []vulndb.Database
	for _, f := range files {
		full := filepath.Join(*out, filepath.FromSlash(f.rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(full, []byte(f.content), 0o644); err != nil {
			return err
		}
		dg, _ := digest.OfFile(full)
		info, _ := os.Stat(full)
		db := vulndb.Database{
			Scanner: f.scanner, DBType: f.dbType, DBVersion: f.version, PublishedAt: *published,
			Files: []vulndb.File{{Path: f.rel, SHA256: digest.HexOf(dg), SizeBytes: info.Size(), FormatVersion: 1}},
		}
		byScanner[f.scanner] = db
		dbs = append(dbs, db)
	}
	sort.Slice(dbs, func(i, j int) bool { return dbs[i].Scanner < dbs[j].Scanner })
	first := dbs[0]
	idx := vulndb.Index{
		SchemaVersion: vulndb.SupportedSchemaVersion,
		GeneratedAt:   *published,
		Scanner:       first.Scanner,
		DBType:        first.DBType,
		DBVersion:     first.DBVersion,
		PublishedAt:   first.PublishedAt,
		Files:         first.Files,
		Databases:     dbs,
	}
	encoded, err := vulndb.Encode(idx)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(*out, "index.json"), encoded, 0o644); err != nil {
		return err
	}
	fmt.Printf("wrote vulnerability DB fixture mirror %s (publishedAt %s)\n", *out, *published)
	return nil
}

func cmdSecretScan(args []string) error {
	fs := newFlagSet("secret-scan")
	root := fs.String("repo-root", ".", "repository root")
	if err := fs.Parse(args); err != nil {
		return err
	}
	findings, err := gates.SecretScan(*root)
	if err != nil {
		return err
	}
	if len(findings) > 0 {
		for _, f := range findings {
			fmt.Println("finding:", f)
		}
		return fmt.Errorf("secret scan failed: %d findings", len(findings))
	}
	fmt.Println("secret scan passed")
	return nil
}

func cmdTrustValidate(args []string) error {
	fs := newFlagSet("trust validate")
	file := fs.String("file", "", "trusted-signers.yaml")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *file == "" {
		return fmt.Errorf("--file is required")
	}
	a, err := trust.Load(*file)
	if err != nil {
		return err
	}
	fmt.Printf("trust anchor valid: artifact keys %d, tag keys %d, dualApproval=%v\n",
		len(a.Signers.ArtifactSigning), len(a.Signers.TagSigning), a.RotationPolicy.DualApproval)
	return nil
}

var _ = strings.TrimSpace
