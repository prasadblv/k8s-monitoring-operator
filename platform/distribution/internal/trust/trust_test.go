package trust_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"monitoring.platform.io/distribution/internal/testsupport"
	"monitoring.platform.io/distribution/internal/trust"
)

func TestParseValidAnchor(t *testing.T) {
	dir := t.TempDir()
	k := testsupport.NewKeys(t, dir)
	if len(k.Anchor.Signers.ArtifactSigning) != 1 || len(k.Anchor.Signers.TagSigning) != 1 {
		t.Fatal("expected one artifact and one tag key")
	}
	if len(k.Anchor.Signers.ArtifactSigning[0].Fingerprint) != 71 {
		t.Fatalf("unexpected fingerprint %q", k.Anchor.Signers.ArtifactSigning[0].Fingerprint)
	}
	if !k.Anchor.RotationPolicy.DualApproval {
		t.Fatal("dual approval must be true")
	}
}

func validAnchorYAML(k testsupport.Keys) string {
	return fmt.Sprintf(`schemaVersion: 1
rotationPolicy:
  dualApproval: true
  overlapDays: 30
signers:
  artifact-signing:
    - keyId: a1
      algorithm: ed25519
      publicKey: %s
      fingerprint: %s
      status: active
  tag-signing:
    - keyId: t1
      algorithm: ed25519
      publicKey: %s
      fingerprint: %s
      status: active
`, k.Anchor.Signers.ArtifactSigning[0].PublicKey, k.Anchor.Signers.ArtifactSigning[0].Fingerprint,
		k.Anchor.Signers.TagSigning[0].PublicKey, k.Anchor.Signers.TagSigning[0].Fingerprint)
}

func TestParseRejectsInvalidAnchors(t *testing.T) {
	k := testsupport.NewKeys(t, t.TempDir())
	valid := validAnchorYAML(k)
	if _, err := trust.Parse([]byte(valid)); err != nil {
		t.Fatalf("valid anchor rejected: %v", err)
	}
	artPub := k.Anchor.Signers.ArtifactSigning[0].PublicKey
	artFP := k.Anchor.Signers.ArtifactSigning[0].Fingerprint
	tagPub := k.Anchor.Signers.TagSigning[0].PublicKey
	tagFP := k.Anchor.Signers.TagSigning[0].Fingerprint
	cases := map[string]string{
		"bad schema":          strings.Replace(valid, "schemaVersion: 1", "schemaVersion: 2", 1),
		"dual approval":       strings.Replace(valid, "dualApproval: true", "dualApproval: false", 1),
		"bad fingerprint":     strings.Replace(valid, artFP, "sha256:"+strings.Repeat("0", 64), 1),
		"bad algorithm":       strings.Replace(valid, "algorithm: ed25519", "algorithm: rsa", 1),
		"bad public key":      strings.Replace(valid, artPub, "not-base64", 1),
		"bad status":          strings.Replace(valid, "status: active", "status: retired", 1),
		"duplicate key":       strings.Replace(valid, "keyId: t1", "keyId: a1", 1),
		"empty tag keys":      fmt.Sprintf("schemaVersion: 1\nrotationPolicy:\n  dualApproval: true\nsigners:\n  artifact-signing:\n    - keyId: a1\n      algorithm: ed25519\n      publicKey: %s\n      fingerprint: %s\n      status: active\n", artPub, artFP),
		"empty artifact keys": fmt.Sprintf("schemaVersion: 1\nrotationPolicy:\n  dualApproval: true\nsigners:\n  tag-signing:\n    - keyId: t1\n      algorithm: ed25519\n      publicKey: %s\n      fingerprint: %s\n      status: active\n", tagPub, tagFP),
		"bad validFrom":       strings.Replace(valid, "status: active", "status: active\n      validFrom: yesterday", 1),
		"bad time range":      strings.Replace(valid, "status: active", "status: active\n      validFrom: \"2026-02-01T00:00:00Z\"\n      validUntil: \"2026-01-01T00:00:00Z\"", 1),
		"bad role":            strings.Replace(valid, "status: active", "status: active\n      roles: [tag]", 1),
		"bad public bytes":    strings.Replace(valid, artPub, "YWJj", 1),
	}
	for name, yamlDoc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := trust.Parse([]byte(yamlDoc)); err == nil {
				t.Fatalf("expected parse error for %s", name)
			}
		})
	}
}

func TestLookupRolesAndValidity(t *testing.T) {
	k := testsupport.NewKeys(t, t.TempDir())
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := k.Anchor.Lookup("artifact", k.ArtifactKeyID, now); err != nil {
		t.Fatalf("artifact lookup failed: %v", err)
	}
	if _, err := k.Anchor.Lookup("tag", k.TagKeyID, now); err != nil {
		t.Fatalf("tag lookup failed: %v", err)
	}
	if _, err := k.Anchor.Lookup("tag", k.ArtifactKeyID, now); err == nil {
		t.Fatal("artifact key must not be valid for tag signing")
	}
	if _, err := k.Anchor.Lookup("artifact", k.TagKeyID, now); err == nil {
		t.Fatal("tag key must not be valid for artifact signing")
	}
	if _, err := k.Anchor.Lookup("artifact", "unknown", now); err == nil {
		t.Fatal("unknown key must fail")
	}
	if _, err := k.Anchor.Lookup("artifact", "", now); err == nil {
		t.Fatal("empty key id must fail")
	}
	if _, err := k.Anchor.Lookup("bogus", k.ArtifactKeyID, now); err == nil {
		t.Fatal("unknown role must fail")
	}
	pub := k.Anchor.Signers.ArtifactSigning[0].PublicKey
	fp := k.Anchor.Signers.ArtifactSigning[0].Fingerprint
	expired := fmt.Sprintf(`schemaVersion: 1
rotationPolicy:
  dualApproval: true
signers:
  artifact-signing:
    - keyId: old
      algorithm: ed25519
      publicKey: %s
      fingerprint: %s
      status: active
      validFrom: "2026-01-01T00:00:00Z"
      validUntil: "2026-06-01T00:00:00Z"
  tag-signing:
    - keyId: t
      algorithm: ed25519
      publicKey: %s
      fingerprint: %s
      status: active
`, pub, fp, k.Anchor.Signers.TagSigning[0].PublicKey, k.Anchor.Signers.TagSigning[0].Fingerprint)
	a, err := trust.Parse([]byte(expired))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Lookup("artifact", "old", now); err == nil {
		t.Fatal("expired key should fail lookup")
	}
	if _, err := a.Lookup("artifact", "old", time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("key inside validity window should work: %v", err)
	}
	// Revoked key.
	revoked := strings.Replace(validAnchorYAML(k), "status: active", "status: revoked", 1)
	if _, err := trust.Parse([]byte(revoked)); err == nil {
		// revoked is structurally valid if an active key remains; here both were
		// active strings? only first replaced, tag remains active, so parse may
		// pass; Lookup must reject revoked artifact key.
	}
	// Explicit revoked test with one revoked artifact key and one active.
	withRevoked := fmt.Sprintf(`schemaVersion: 1
rotationPolicy:
  dualApproval: true
signers:
  artifact-signing:
    - keyId: gone
      algorithm: ed25519
      publicKey: %s
      fingerprint: %s
      status: revoked
    - keyId: live
      algorithm: ed25519
      publicKey: %s
      fingerprint: %s
      status: active
  tag-signing:
    - keyId: t
      algorithm: ed25519
      publicKey: %s
      fingerprint: %s
      status: active
`, pub, fp, pub, fp, k.Anchor.Signers.TagSigning[0].PublicKey, k.Anchor.Signers.TagSigning[0].Fingerprint)
	ar, err := trust.Parse([]byte(withRevoked))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ar.Lookup("artifact", "gone", now); err == nil {
		t.Fatal("revoked key must fail lookup")
	}
}

func TestLoadMissingAndBadFile(t *testing.T) {
	if _, err := trust.Load("/nonexistent/trusted-signers.yaml"); err == nil {
		t.Fatal("expected load error")
	}
	dir := t.TempDir()
	bad := dir + "/bad.yaml"
	testsupport.WriteFile(t, bad, []byte("schemaVersion: ["))
	if _, err := trust.Load(bad); err == nil {
		t.Fatal("expected parse error")
	}
}
