package tag_test

import (
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"monitoring.platform.io/distribution/internal/signing"
	"monitoring.platform.io/distribution/internal/tag"
	"monitoring.platform.io/distribution/internal/testsupport"
)

const commitSHA = "0123456789abcdef0123456789abcdef01234567"

func rawTagObject(tagName, commit, message string) string {
	return fmt.Sprintf("object %s\ntype commit\ntag %s\ntagger Test <t@example.test> 1 +0000\n\n%s", commit, tagName, message)
}

func signedTagObject(t *testing.T, k testsupport.Keys, tagName, commit, msg string) string {
	t.Helper()
	body, err := tag.BuildMessage(k.TagPriv, k.TagKeyID, tagName, commit, msg)
	if err != nil {
		t.Fatal(err)
	}
	return rawTagObject(tagName, commit, body)
}

func TestSemverTagValidation(t *testing.T) {
	valid := []string{"v0.1.0-alpha.1", "v1.2.3", "v10.20.30-rc.1+build.5"}
	for _, v := range valid {
		if err := tag.ValidateSemverTag(v); err != nil {
			t.Fatalf("valid tag %q rejected: %v", v, err)
		}
	}
	invalid := []string{"1.2.3", "v1.2", "v1.2.3.4", "v01.2.3", "v1.02.3", "latest", "v1.2.3-", "", "v1.2.3 extra"}
	for _, v := range invalid {
		if err := tag.ValidateSemverTag(v); err == nil {
			t.Fatalf("invalid tag %q accepted", v)
		}
	}
	ver, err := tag.VersionFromTag("v0.1.0-alpha.1")
	if err != nil || ver != "0.1.0-alpha.1" {
		t.Fatalf("VersionFromTag = %q, %v", ver, err)
	}
	if _, err := tag.VersionFromTag("bad"); err == nil {
		t.Fatal("VersionFromTag should fail")
	}
}

func TestVerifySignedTagObject(t *testing.T) {
	k := testsupport.NewKeys(t, t.TempDir())
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	raw := signedTagObject(t, k, "v1.2.3", commitSHA, "Release 1.2.3")
	obj, err := tag.VerifyObject(k.Anchor, now, raw, "v1.2.3", commitSHA)
	if err != nil {
		t.Fatalf("verify failed: %v", err)
	}
	if obj.Object != commitSHA || obj.Tag != "v1.2.3" {
		t.Fatalf("unexpected object: %+v", obj)
	}
	if _, err := tag.VerifyObject(k.Anchor, now, raw, "v1.2.4", ""); err == nil {
		t.Fatal("mismatched requested tag accepted")
	}
	if _, err := tag.VerifyObject(k.Anchor, now, raw, "", "ffffffffffffffffffffffffffffffffffffffff"); err == nil {
		t.Fatal("mismatched expected commit accepted")
	}
	if _, err := tag.VerifyObject(nil, now, raw, "", ""); err == nil {
		t.Fatal("nil anchor accepted")
	}
}

func TestVerifyRejectsUnsignedMalformedAndWrongKeys(t *testing.T) {
	k := testsupport.NewKeys(t, t.TempDir())
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	// Unsigned annotated tag.
	unsigned := rawTagObject("v1.2.3", commitSHA, "Release without signature\n")
	if _, err := tag.VerifyObject(k.Anchor, now, unsigned, "", ""); err == nil {
		t.Fatal("unsigned tag accepted")
	}
	// Unterminated signature block.
	unterminated := rawTagObject("v1.2.3", commitSHA, "msg\n\n"+tagSigBeginForTest+"\nAAAA\n")
	if _, err := tag.VerifyObject(k.Anchor, now, unterminated, "", ""); err == nil {
		t.Fatal("unterminated signature block accepted")
	}
	// Garbage signature block.
	garbage := rawTagObject("v1.2.3", commitSHA, "msg\n\n"+tagSigBeginForTest+"\nnot-base64\n"+tagSigEndForTest+"\n")
	if _, err := tag.VerifyObject(k.Anchor, now, garbage, "", ""); err == nil {
		t.Fatal("garbage signature block accepted")
	}
	// Tag signed with artifact key under the tag key id -> signature mismatch.
	env, err := signing.SignTag(k.ArtifactPriv, k.TagKeyID, "v1.2.3", commitSHA, "commit")
	if err != nil {
		t.Fatal(err)
	}
	enc, _ := signing.Encode(env)
	block := base64.StdEncoding.EncodeToString(enc)
	wrongKey := rawTagObject("v1.2.3", commitSHA, fmt.Sprintf("msg\n\n%s\n%s\n%s\n", tagSigBeginForTest, block, tagSigEndForTest))
	if _, err := tag.VerifyObject(k.Anchor, now, wrongKey, "", ""); err == nil {
		t.Fatal("tag signed with wrong key accepted")
	}
	// Unknown key id.
	env2, err := signing.SignTag(k.TagPriv, "unknown-tag-key", "v1.2.3", commitSHA, "commit")
	if err != nil {
		t.Fatal(err)
	}
	enc2, _ := signing.Encode(env2)
	block2 := base64.StdEncoding.EncodeToString(enc2)
	unknown := rawTagObject("v1.2.3", commitSHA, fmt.Sprintf("msg\n\n%s\n%s\n%s\n", tagSigBeginForTest, block2, tagSigEndForTest))
	if _, err := tag.VerifyObject(k.Anchor, now, unknown, "", ""); err == nil {
		t.Fatal("unknown tag key accepted")
	}
	// Signed payload bound to a different tag/commit than header.
	otherEnv, err := signing.SignTag(k.TagPriv, k.TagKeyID, "v1.2.3", commitSHA, "commit")
	if err != nil {
		t.Fatal(err)
	}
	otherEnc, _ := signing.Encode(otherEnv)
	reused := rawTagObject("v1.2.4", commitSHA, fmt.Sprintf("msg\n\n%s\n%s\n%s\n", tagSigBeginForTest, base64.StdEncoding.EncodeToString(otherEnc), tagSigEndForTest))
	if _, err := tag.VerifyObject(k.Anchor, now, reused, "", ""); err == nil {
		t.Fatal("signature replay onto another tag accepted")
	}
	// Non-semver tag in signature.
	badTagEnv, err := signing.SignTag(k.TagPriv, k.TagKeyID, "latest", commitSHA, "commit")
	if err != nil {
		t.Fatal(err)
	}
	badEnc, _ := signing.Encode(badTagEnv)
	badTagObj := rawTagObject("latest", commitSHA, fmt.Sprintf("msg\n\n%s\n%s\n%s\n", tagSigBeginForTest, base64.StdEncoding.EncodeToString(badEnc), tagSigEndForTest))
	if _, err := tag.VerifyObject(k.Anchor, now, badTagObj, "", ""); err == nil {
		t.Fatal("non-semver tag accepted")
	}
	// Non-commit object type.
	nonCommit := strings.Replace(rawTagObject("v1.2.3", commitSHA, "msg"), "type commit", "type tree", 1)
	if _, err := tag.VerifyObject(k.Anchor, now, nonCommit, "", ""); err == nil {
		t.Fatal("non-commit tag object accepted")
	}
	// Malformed object.
	if _, err := tag.VerifyObject(k.Anchor, now, "no headers", "", ""); err == nil {
		t.Fatal("malformed tag object accepted")
	}
	if _, err := tag.ParseObject("object x\n\nno message"); err == nil {
		// missing type/tag headers
	}
	if _, err := tag.ParseObject("badheader\n\nmsg"); err == nil {
		t.Fatal("malformed header accepted")
	}
	// CreateRepoTag argument validation.
	if err := tag.CreateRepoTag(k.TagPriv, k.TagKeyID, t.TempDir(), "bad-tag", commitSHA, "x"); err == nil {
		t.Fatal("CreateRepoTag should reject invalid tag")
	}
}

const (
	tagSigBeginForTest = "-----BEGIN DISTRIBUTION TAG SIGNATURE-----"
	tagSigEndForTest   = "-----END DISTRIBUTION TAG SIGNATURE-----"
)

func TestVerifyRepoWithGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	dir := t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.test", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.test")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-q")
	testsupport.WriteFile(t, filepath.Join(dir, "a.txt"), []byte("a\n"))
	runGit("add", "a.txt")
	runGit("commit", "-q", "-m", "init")
	head := runGit("rev-parse", "HEAD")
	runGit("tag", "lightweight")
	k := testsupport.NewKeys(t, t.TempDir())
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := tag.CreateRepoTag(k.TagPriv, k.TagKeyID, dir, "v1.0.0", head, "Release 1.0.0"); err != nil {
		t.Fatalf("create signed tag: %v", err)
	}
	obj, err := tag.VerifyRepo(k.Anchor, now, dir, "v1.0.0", head)
	if err != nil {
		t.Fatalf("verify repo tag: %v", err)
	}
	if obj.Tag != "v1.0.0" || obj.Object != head {
		t.Fatalf("unexpected tag object: %+v", obj)
	}
	if _, err := tag.VerifyRepo(k.Anchor, now, dir, "v1.0.0", strings.Repeat("f", 40)); err == nil {
		t.Fatal("expected commit mismatch")
	}
	if _, err := tag.VerifyRepo(k.Anchor, now, dir, "lightweight", head); err == nil {
		t.Fatal("lightweight tag must be rejected")
	}
	if _, err := tag.VerifyRepo(k.Anchor, now, dir, "v9.9.9", ""); err == nil {
		t.Fatal("missing tag must fail")
	}
	if _, err := tag.RepoObject(dir, "bad-name"); err == nil {
		t.Fatal("invalid tag name must fail RepoObject")
	}
}
