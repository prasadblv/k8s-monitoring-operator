package signing_test

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"monitoring.platform.io/distribution/internal/signing"
	"monitoring.platform.io/distribution/internal/testsupport"
)

const (
	imageDigest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	commit      = "0123456789abcdef0123456789abcdef01234567"
)

func TestLoadPrivateKeyFormats(t *testing.T) {
	dir := t.TempDir()
	k := testsupport.NewKeys(t, dir)
	priv, err := signing.LoadPrivateKey(k.ArtifactFile)
	if err != nil {
		t.Fatalf("load raw seed key: %v", err)
	}
	if len(priv) != 64 {
		t.Fatalf("unexpected key length %d", len(priv))
	}
	raw64 := dir + "/raw64.key"
	testsupport.WriteFile(t, raw64, []byte(base64.StdEncoding.EncodeToString(priv)+"\n"))
	if _, err := signing.LoadPrivateKey(raw64); err != nil {
		t.Fatalf("load 64-byte key: %v", err)
	}
	for name, content := range map[string]string{
		"garbage": "not base64 !!",
		"short":   base64.StdEncoding.EncodeToString([]byte("short")),
		"badpem":  "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n",
	} {
		p := dir + "/" + name
		testsupport.WriteFile(t, p, []byte(content))
		if _, err := signing.LoadPrivateKey(p); err == nil {
			t.Fatalf("case %s expected key load error", name)
		}
	}
	if _, err := signing.LoadPrivateKey(dir + "/missing"); err == nil {
		t.Fatal("missing key should fail")
	}
}

func TestArtifactSignAndVerify(t *testing.T) {
	k := testsupport.NewKeys(t, t.TempDir())
	content := []byte("checksum content")
	env, err := signing.SignArtifact(k.ArtifactPriv, k.ArtifactKeyID, "checksums.txt", content)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := signing.Encode(env)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := signing.Decode(encoded)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := signing.VerifyArtifact(k.Anchor, time.Time{}, decoded, "checksums.txt", content)
	if err != nil {
		t.Fatalf("verify failed: %v", err)
	}
	if payload.SHA256 == "" || payload.SizeBytes != int64(len(content)) {
		t.Fatalf("unexpected payload: %+v", payload)
	}
	if _, err := signing.VerifyArtifact(k.Anchor, time.Time{}, decoded, "checksums.txt", []byte("tampered")); err == nil {
		t.Fatal("tampered content accepted")
	}
	if _, err := signing.VerifyArtifact(k.Anchor, time.Time{}, decoded, "other.txt", content); err == nil {
		t.Fatal("wrong artifact name accepted")
	}
	if _, err := signing.VerifyEnvelope(k.Anchor, time.Time{}, decoded, signing.PurposeImage); err == nil {
		t.Fatal("wrong purpose accepted")
	}
	_, attacker, _ := signing.GenerateKey()
	attackerEnv, err := signing.SignArtifact(attacker, k.ArtifactKeyID, "checksums.txt", content)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := signing.VerifyArtifact(k.Anchor, time.Time{}, attackerEnv, "checksums.txt", content); err == nil {
		t.Fatal("signature by wrong key accepted")
	}
	unknown, err := signing.SignArtifact(k.ArtifactPriv, "attacker-key", "checksums.txt", content)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := signing.VerifyArtifact(k.Anchor, time.Time{}, unknown, "checksums.txt", content); err == nil {
		t.Fatal("unknown key id accepted")
	}
	if _, err := signing.SignArtifact(k.ArtifactPriv, "", "x", content); err == nil {
		t.Fatal("empty key id should fail")
	}
	if _, err := signing.SignArtifact(k.ArtifactPriv, k.ArtifactKeyID, "", content); err == nil {
		t.Fatal("empty artifact name should fail")
	}
	if _, err := signing.VerifyArtifact(nil, time.Time{}, decoded, "checksums.txt", content); err == nil {
		t.Fatal("nil trust anchor should fail")
	}
}

func TestDecodeRejectsMalformedEnvelopes(t *testing.T) {
	sig64 := base64.StdEncoding.EncodeToString(make([]byte, 64))
	cases := map[string]string{
		"invalid json": "{",
		"bad type":     `{"type":"other","purpose":"artifact","keyId":"k","algorithm":"ed25519","payload":"YQ==","signature":"` + sig64 + `"}`,
		"bad alg":      `{"type":"distribution.signature/v1","purpose":"artifact","keyId":"k","algorithm":"rsa","payload":"YQ==","signature":"` + sig64 + `"}`,
		"bad purpose":  `{"type":"distribution.signature/v1","purpose":"other","keyId":"k","algorithm":"ed25519","payload":"YQ==","signature":"` + sig64 + `"}`,
		"missing key":  `{"type":"distribution.signature/v1","purpose":"artifact","algorithm":"ed25519","payload":"YQ==","signature":"` + sig64 + `"}`,
		"bad payload":  `{"type":"distribution.signature/v1","purpose":"artifact","keyId":"k","algorithm":"ed25519","payload":"!!!","signature":"` + sig64 + `"}`,
		"bad sig b64":  `{"type":"distribution.signature/v1","purpose":"image","keyId":"k","algorithm":"ed25519","payload":"YQ==","signature":"!!!"}`,
		"short sig":    `{"type":"distribution.signature/v1","purpose":"tag","keyId":"k","algorithm":"ed25519","payload":"YQ==","signature":"` + base64.StdEncoding.EncodeToString([]byte("short")) + `"}`,
	}
	for name, raw := range cases {
		if _, err := signing.Decode([]byte(raw)); err == nil {
			t.Fatalf("%s: expected decode error", name)
		}
	}
}

func TestImageSignVerify(t *testing.T) {
	k := testsupport.NewKeys(t, t.TempDir())
	platforms := []string{"linux/amd64", "linux/arm64"}
	env, err := signing.SignImage(k.ArtifactPriv, k.ArtifactKeyID, "registry.local/platform/operator-core", imageDigest, "0.1.0-alpha.1", commit, "oci://sbom", platforms)
	if err != nil {
		t.Fatal(err)
	}
	p, err := signing.VerifyImage(k.Anchor, time.Time{}, env, "registry.local/platform/operator-core", imageDigest)
	if err != nil {
		t.Fatalf("verify image failed: %v", err)
	}
	if p.Critical.Type != signing.CosignSimpleSigningType || p.Optional.Version != "0.1.0-alpha.1" {
		t.Fatalf("unexpected payload: %+v", p)
	}
	if _, err := signing.VerifyImage(k.Anchor, time.Time{}, env, "registry.local/platform/other", imageDigest); err == nil {
		t.Fatal("wrong repository accepted")
	}
	if _, err := signing.VerifyImage(k.Anchor, time.Time{}, env, "", "sha256:"+strings.Repeat("2", 64)); err == nil {
		t.Fatal("wrong image digest accepted")
	}
	if _, err := signing.VerifyImage(k.Anchor, time.Time{}, env, "", ""); err != nil {
		t.Fatalf("empty expectations should verify: %v", err)
	}
	if _, err := signing.SignImage(k.ArtifactPriv, k.ArtifactKeyID, "repo", "md5:abc", "0.1.0", "c", "s", platforms); err == nil {
		t.Fatal("bad index digest should fail")
	}
	if _, err := signing.SignImage(k.ArtifactPriv, k.ArtifactKeyID, "", imageDigest, "0.1.0", "c", "s", platforms); err == nil {
		t.Fatal("empty repository should fail")
	}
}

func TestTagEnvelopeAndProvenance(t *testing.T) {
	k := testsupport.NewKeys(t, t.TempDir())
	tagEnv, err := signing.SignTag(k.TagPriv, k.TagKeyID, "v1.2.3", commit, "commit")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := signing.VerifyTagPayload(k.Anchor, time.Time{}, tagEnv, "v1.2.3", commit); err != nil {
		t.Fatalf("tag payload verify failed: %v", err)
	}
	if _, err := signing.VerifyTagPayload(k.Anchor, time.Time{}, tagEnv, "v1.2.4", commit); err == nil {
		t.Fatal("tag mismatch accepted")
	}
	if _, err := signing.VerifyTagPayload(k.Anchor, time.Time{}, tagEnv, "v1.2.3", "ffffffffffffffffffffffffffffffffffffffff"); err == nil {
		t.Fatal("commit mismatch accepted")
	}
	if _, err := signing.VerifyTagPayload(k.Anchor, time.Time{}, tagEnv, "", ""); err != nil {
		t.Fatalf("empty expectations should verify: %v", err)
	}
	if _, err := signing.SignTag(k.TagPriv, k.TagKeyID, "", "c", "commit"); err == nil {
		t.Fatal("empty tag should fail")
	}

	prov, err := signing.BuildProvenance(signing.ProvenanceInput{
		Repository: "registry.local/platform/operator-core", IndexDigest: imageDigest,
		Version: "0.1.0-alpha.1", Tag: "v0.1.0-alpha.1", Commit: commit,
		Platforms: map[string]string{
			"linux/amd64": "sha256:" + strings.Repeat("2", 64),
			"linux/arm64": "sha256:" + strings.Repeat("3", 64),
		},
		U1InputsDigest: "sha256:" + strings.Repeat("4", 64),
		SBOMDigest:     "sha256:" + strings.Repeat("5", 64),
		Started:        time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
		Finished:       time.Date(2027, 1, 1, 0, 5, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if data, err := signing.EncodeProvenance(prov); err != nil || len(data) == 0 {
		t.Fatalf("encode provenance: %v", err)
	}
	if err := signing.ValidateProvenance(prov, "registry.local/platform/operator-core", imageDigest, "0.1.0-alpha.1", commit, []string{"linux/amd64", "linux/arm64"}); err != nil {
		t.Fatalf("provenance invalid: %v", err)
	}
	if err := signing.ValidateProvenance(prov, "registry.local/other", imageDigest, "0.1.0-alpha.1", commit, []string{"linux/amd64", "linux/arm64"}); err == nil {
		t.Fatal("wrong repository provenance accepted")
	}
	if err := signing.ValidateProvenance(prov, "", "", "9.9.9", "", []string{"linux/amd64", "linux/arm64"}); err == nil {
		t.Fatal("wrong version provenance accepted")
	}
	if err := signing.ValidateProvenance(prov, "", "", "", "", []string{"linux/s390x"}); err == nil {
		t.Fatal("missing platform provenance accepted")
	}
	if _, err := signing.BuildProvenance(signing.ProvenanceInput{IndexDigest: "bad", Repository: "r", Version: "1.0.0", Tag: "v1.0.0", Commit: "c", Platforms: map[string]string{"a": imageDigest, "b": imageDigest}}); err == nil {
		t.Fatal("bad provenance digest accepted")
	}
	if _, err := signing.BuildProvenance(signing.ProvenanceInput{IndexDigest: imageDigest, Repository: "r", Version: "1.0.0", Tag: "v1.0.0", Commit: "c", Platforms: map[string]string{"a": imageDigest}}); err == nil {
		t.Fatal("single platform provenance accepted")
	}
	if _, err := signing.BuildProvenance(signing.ProvenanceInput{IndexDigest: imageDigest, Repository: "r", Version: "1.0.0", Tag: "v1.0.0", Commit: "c", Platforms: map[string]string{"a": imageDigest, "b": "bad"}}); err == nil {
		t.Fatal("bad platform digest provenance accepted")
	}
	bad := prov
	bad.Subject = nil
	if err := signing.ValidateProvenance(bad, "", "", "", "", nil); err == nil {
		t.Fatal("provenance without subject accepted")
	}
	bad2 := prov
	bad2.Predicate.BuildDefinition.ExternalParameters.Tag = "v9.9.9"
	if err := signing.ValidateProvenance(bad2, "", "", "", "", nil); err == nil {
		t.Fatal("provenance tag/version mismatch accepted")
	}
}
