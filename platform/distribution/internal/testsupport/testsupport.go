// Package testsupport provides small fixture builders shared by the packaging
// unit tests (ephemeral keys, trust anchors, vuln-db mirrors, file helpers).
package testsupport

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"monitoring.platform.io/distribution/internal/digest"
	"monitoring.platform.io/distribution/internal/trust"
	"monitoring.platform.io/distribution/internal/vulndb"
)

// Keys holds an ephemeral fixture key pair set.
type Keys struct {
	ArtifactKeyID string
	TagKeyID      string
	ArtifactPriv  ed25519.PrivateKey
	TagPriv       ed25519.PrivateKey
	ArtifactFile  string
	TagFile       string
	AnchorFile    string
	Anchor        *trust.Anchor
}

// NewKeys generates an artifact and tag key pair, writes key files and a
// trust anchor YAML into dir, and returns the paths.
func NewKeys(t *testing.T, dir string) Keys {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	artPub, artPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	tagPub, tagPriv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	k := Keys{
		ArtifactKeyID: "fixture-artifact",
		TagKeyID:      "fixture-tag",
		ArtifactPriv:  artPriv,
		TagPriv:       tagPriv,
	}
	k.ArtifactFile = filepath.Join(dir, "artifact.key")
	k.TagFile = filepath.Join(dir, "tag.key")
	k.AnchorFile = filepath.Join(dir, "trusted-signers.yaml")
	WriteFile(t, k.ArtifactFile, []byte(base64.StdEncoding.EncodeToString(artPriv.Seed())+"\n"))
	WriteFile(t, k.TagFile, []byte(base64.StdEncoding.EncodeToString(tagPriv.Seed())+"\n"))
	anchorYAML := fmt.Sprintf(`schemaVersion: 1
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
  tag-signing:
    - keyId: %s
      algorithm: ed25519
      publicKey: %s
      fingerprint: %s
      status: active
`, k.ArtifactKeyID, trust.PublicKeyBase64(artPub), trust.Fingerprint(artPub),
		k.TagKeyID, trust.PublicKeyBase64(tagPub), trust.Fingerprint(tagPub))
	WriteFile(t, k.AnchorFile, []byte(anchorYAML))
	anchor, err := trust.Parse([]byte(anchorYAML))
	if err != nil {
		t.Fatal(err)
	}
	k.Anchor = anchor
	return k
}

// WriteFile writes content, creating parent directories.
func WriteFile(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
}

// WriteVulnMirror writes a deterministic valid trivy+grype mirror fixture.
func WriteVulnMirror(t *testing.T, dir string, published time.Time, trivyVersion, grypeVersion string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if trivyVersion == "" {
		trivyVersion = "2026.12.31.1"
	}
	if grypeVersion == "" {
		grypeVersion = "v6.0.0"
	}
	pub := published.UTC().Format(time.RFC3339)
	files := []struct {
		rel, content, scanner, dbType, version string
	}{
		{"trivy/trivy.db", "fixture trivy database " + trivyVersion + "\n", "trivy", "trivy-db", trivyVersion},
		{"grype/vulnerability.db", "fixture grype database " + grypeVersion + "\n", "grype", "grype-db", grypeVersion},
	}
	var dbs []vulndb.Database
	for _, f := range files {
		full := filepath.Join(dir, filepath.FromSlash(f.rel))
		WriteFile(t, full, []byte(f.content))
		dg, err := digest.OfFile(full)
		if err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(full)
		if err != nil {
			t.Fatal(err)
		}
		dbs = append(dbs, vulndb.Database{
			Scanner: f.scanner, DBType: f.dbType, DBVersion: f.version, PublishedAt: pub,
			Files: []vulndb.File{{Path: f.rel, SHA256: digest.HexOf(dg), SizeBytes: info.Size(), FormatVersion: 1}},
		})
	}
	sort.Slice(dbs, func(i, j int) bool { return dbs[i].Scanner < dbs[j].Scanner })
	first := dbs[0]
	idx := vulndb.Index{
		SchemaVersion: vulndb.SupportedSchemaVersion, GeneratedAt: pub,
		Scanner: first.Scanner, DBType: first.DBType, DBVersion: first.DBVersion, PublishedAt: first.PublishedAt,
		Files: first.Files, Databases: dbs,
	}
	encoded, err := vulndb.Encode(idx)
	if err != nil {
		t.Fatal(err)
	}
	WriteFile(t, filepath.Join(dir, "index.json"), encoded)
}
