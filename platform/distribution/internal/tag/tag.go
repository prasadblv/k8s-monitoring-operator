// Package tag verifies signed annotated semver release tags against the
// pre-pinned tag-signing trust anchor and rejects unsigned, malformed or
// mismatched tags.
package tag

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"monitoring.platform.io/distribution/internal/signing"
	"monitoring.platform.io/distribution/internal/trust"
)

const (
	tagSigBegin = "-----BEGIN DISTRIBUTION TAG SIGNATURE-----"
	tagSigEnd   = "-----END DISTRIBUTION TAG SIGNATURE-----"
)

var semverTagRe = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-((?:0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)(?:\.(?:0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*))*))?(?:\+([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?$`)

// ValidateSemverTag checks the required vMAJOR.MINOR.PATCH semver tag shape.
func ValidateSemverTag(tag string) error {
	if !semverTagRe.MatchString(tag) {
		return fmt.Errorf("tag %q must be a signed annotated semver tag vMAJOR.MINOR.PATCH", tag)
	}
	return nil
}

// VersionFromTag returns the Contract 28 version (semver without leading v).
func VersionFromTag(tag string) (string, error) {
	if err := ValidateSemverTag(tag); err != nil {
		return "", err
	}
	return strings.TrimPrefix(tag, "v"), nil
}

// Object represents a git annotated tag object.
type Object struct {
	Object  string
	Type    string
	Tag     string
	Tagger  string
	Message string
	Raw     string
}

// ParseObject parses the raw text of a git tag object.
func ParseObject(raw string) (Object, error) {
	obj := Object{Raw: raw}
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	parts := strings.SplitN(normalized, "\n\n", 2)
	if len(parts) != 2 {
		return Object{}, fmt.Errorf("tag object has no message separator")
	}
	headers := parts[0]
	obj.Message = parts[1]
	sc := bufio.NewScanner(strings.NewReader(headers))
	for sc.Scan() {
		line := sc.Text()
		key, value, ok := strings.Cut(line, " ")
		if !ok {
			return Object{}, fmt.Errorf("malformed tag header %q", line)
		}
		switch key {
		case "object":
			obj.Object = value
		case "type":
			obj.Type = value
		case "tag":
			obj.Tag = value
		case "tagger":
			obj.Tagger = value
		}
	}
	if err := sc.Err(); err != nil {
		return Object{}, err
	}
	if obj.Object == "" || obj.Type == "" || obj.Tag == "" {
		return Object{}, fmt.Errorf("tag object missing object/type/tag headers")
	}
	return obj, nil
}

func extractEnvelope(message string) (signing.Envelope, error) {
	start := strings.Index(message, tagSigBegin)
	if start < 0 {
		return signing.Envelope{}, fmt.Errorf("tag is not signed with a distribution tag signature")
	}
	rest := message[start+len(tagSigBegin):]
	end := strings.Index(rest, tagSigEnd)
	if end < 0 {
		return signing.Envelope{}, fmt.Errorf("tag signature block is not terminated")
	}
	block := strings.TrimSpace(rest[:end])
	var b strings.Builder
	for _, line := range strings.Split(block, "\n") {
		b.WriteString(strings.TrimSpace(line))
	}
	encoded := b.String()
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		// The block may be the base64 of the envelope JSON directly.
		return signing.Decode([]byte(encoded))
	}
	if env, err := signing.Decode(decoded); err == nil {
		return env, nil
	}
	return signing.Decode([]byte(encoded))
}

// BuildMessage returns the signed tag message block binding tag and commit.
func BuildMessage(priv []byte, keyID, tagName, commit, message string) (string, error) {
	if err := ValidateSemverTag(tagName); err != nil {
		return "", err
	}
	if len(priv) == 0 {
		return "", fmt.Errorf("signing key is required")
	}
	env, err := signing.SignTag(ed25519PrivateKey(priv), keyID, tagName, commit, "commit")
	if err != nil {
		return "", err
	}
	envBytes, err := json.Marshal(env)
	if err != nil {
		return "", err
	}
	block := base64.StdEncoding.EncodeToString(envBytes)
	var b strings.Builder
	b.WriteString(strings.TrimRight(message, "\n"))
	if b.Len() > 0 {
		b.WriteString("\n\n")
	}
	b.WriteString(tagSigBegin)
	b.WriteString("\n")
	for i := 0; i < len(block); i += 76 {
		end := i + 76
		if end > len(block) {
			end = len(block)
		}
		b.WriteString(block[i:end])
		b.WriteString("\n")
	}
	b.WriteString(tagSigEnd)
	b.WriteString("\n")
	return b.String(), nil
}

// VerifyObject verifies a raw annotated tag object against the tag-signing
// trust anchor. It rejects lightweight/unsigned tags, malformed semver tags,
// unknown/revoked keys (including artifact keys) and tag/commit mismatches.
func VerifyObject(anchor *trust.Anchor, now time.Time, raw string, requestedTag, expectedCommit string) (Object, error) {
	if anchor == nil {
		return Object{}, fmt.Errorf("trust anchor is required")
	}
	obj, err := ParseObject(raw)
	if err != nil {
		return Object{}, err
	}
	if obj.Type != "commit" {
		return Object{}, fmt.Errorf("tag %q points to %s, expected commit", obj.Tag, obj.Type)
	}
	if requestedTag != "" && obj.Tag != requestedTag {
		return Object{}, fmt.Errorf("tag object name %q does not match requested tag %q", obj.Tag, requestedTag)
	}
	if err := ValidateSemverTag(obj.Tag); err != nil {
		return Object{}, err
	}
	if expectedCommit != "" && obj.Object != expectedCommit {
		return Object{}, fmt.Errorf("tag %q points to commit %s, expected %s", obj.Tag, obj.Object, expectedCommit)
	}
	env, err := extractEnvelope(obj.Message)
	if err != nil {
		return Object{}, err
	}
	if env.Purpose != signing.PurposeTag {
		return Object{}, fmt.Errorf("tag signature purpose %q invalid", env.Purpose)
	}
	if _, err := signing.VerifyTagPayload(anchor, now, env, obj.Tag, obj.Object); err != nil {
		return Object{}, err
	}
	return obj, nil
}

// RepoObject reads a tag object from a git repository. Lightweight tags
// (which git resolves directly to a commit) are rejected.
func RepoObject(repo, tagName string) (string, error) {
	if err := ValidateSemverTag(tagName); err != nil {
		return "", err
	}
	ref := "refs/tags/" + tagName
	kind, err := gitOutput(repo, "cat-file", "-t", ref)
	if err != nil {
		return "", fmt.Errorf("tag %q not found: %w", tagName, err)
	}
	if strings.TrimSpace(kind) != "tag" {
		return "", fmt.Errorf("tag %q is a lightweight/unsigned tag (object type %s), annotated signed tag required", tagName, strings.TrimSpace(kind))
	}
	raw, err := gitOutput(repo, "cat-file", "-p", ref)
	if err != nil {
		return "", fmt.Errorf("read tag object %q: %w", tagName, err)
	}
	return raw, nil
}

// VerifyRepo verifies a tag in a git repository.
func VerifyRepo(anchor *trust.Anchor, now time.Time, repo, tagName, expectedCommit string) (Object, error) {
	raw, err := RepoObject(repo, tagName)
	if err != nil {
		return Object{}, err
	}
	return VerifyObject(anchor, now, raw, tagName, expectedCommit)
}

// CreateRepoTag creates a signed annotated tag in repo.
func CreateRepoTag(priv []byte, keyID, repo, tagName, commit, message string) error {
	if err := ValidateSemverTag(tagName); err != nil {
		return err
	}
	if commit == "" {
		commit = "HEAD"
	}
	// Resolve the commit to a full SHA first so the signature binds the digest.
	resolved, err := gitOutput(repo, "rev-parse", commit+"^{commit}")
	if err != nil {
		return fmt.Errorf("resolve commit %q: %w", commit, err)
	}
	resolved = strings.TrimSpace(resolved)
	signed, err := BuildMessage(priv, keyID, tagName, resolved, message)
	if err != nil {
		return err
	}
	cmd := exec.Command("git", "-C", repo, "tag", "-a", tagName, resolved, "-F", "-")
	cmd.Stdin = strings.NewReader(signed)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("create annotated tag: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

func gitOutput(repo string, args ...string) (string, error) {
	full := append([]string{"-C", repo}, args...)
	cmd := exec.Command("git", full...)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}
