// Package signing implements ed25519 signatures, cosign-compatible image
// signature payloads, SLSA-style provenance and signature verification against
// a pre-pinned trust anchor.
package signing

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
	"strings"
	"time"

	"monitoring.platform.io/distribution/internal/digest"
	"monitoring.platform.io/distribution/internal/trust"
)

const (
	// EnvelopeType identifies the signature envelope schema.
	EnvelopeType = "distribution.signature/v1"
	// PurposeArtifact signs checksum/artifact files.
	PurposeArtifact = "artifact"
	// PurposeImage signs the multi-arch OCI image index digest.
	PurposeImage = "image"
	// PurposeTag signs git annotated tag objects.
	PurposeTag = "tag"
	// CosignSimpleSigningType is the critical.type of a cosign simple-signing payload.
	CosignSimpleSigningType = "cosign container image signature"
)

// Envelope is the signed payload container. Verification looks up KeyID only
// in the trusted-signers trust anchor; no key material is accepted from the
// envelope or bundle being verified.
type Envelope struct {
	Type      string `json:"type"`
	Purpose   string `json:"purpose"`
	KeyID     string `json:"keyId"`
	Algorithm string `json:"algorithm"`
	Payload   string `json:"payload"`
	Signature string `json:"signature"`
}

// ArtifactPayload binds a signature to a named file's content digest.
type ArtifactPayload struct {
	Type      string `json:"type"`
	Name      string `json:"name"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"sizeBytes"`
}

// ImageIdentity is the cosign simple-signing identity.
type ImageIdentity struct {
	DockerReference string `json:"docker-reference"`
}

// ImageRef is the cosign simple-signing image reference.
type ImageRef struct {
	DockerManifestDigest string `json:"docker-manifest-digest"`
}

// ImageCritical is the signed critical portion of an image signature.
type ImageCritical struct {
	Type     string        `json:"type"`
	Image    ImageRef      `json:"image"`
	Identity ImageIdentity `json:"identity"`
}

// ImageOptional carries non-critical release metadata bound to the signature.
type ImageOptional struct {
	Version   string   `json:"version,omitempty"`
	Commit    string   `json:"commit,omitempty"`
	SbomRef   string   `json:"sbomRef,omitempty"`
	Platforms []string `json:"platforms,omitempty"`
}

// ImagePayload is the cosign-compatible simple-signing payload.
type ImagePayload struct {
	Critical ImageCritical `json:"critical"`
	Optional ImageOptional `json:"optional"`
}

// TagPayload binds a signed tag object to a target commit.
type TagPayload struct {
	Type       string `json:"type"`
	Tag        string `json:"tag"`
	Object     string `json:"object"`
	ObjectType string `json:"objectType"`
}

// LoadPrivateKey reads an ed25519 private key from a raw base64 seed, raw
// base64 64-byte private key, or PKCS#8 PEM file. The key file is expected to
// come from a CI secret/KMS-backed file, never from the repository.
func LoadPrivateKey(path string) (ed25519.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read signing key: %w", err)
	}
	text := strings.TrimSpace(string(raw))
	if strings.Contains(text, "BEGIN") {
		block, _ := pem.Decode([]byte(text))
		if block == nil {
			return nil, fmt.Errorf("signing key PEM could not be decoded")
		}
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse PKCS8 signing key: %w", err)
		}
		ed, ok := key.(ed25519.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("signing key is not ed25519")
		}
		return ed, nil
	}
	var decoded []byte
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding} {
		if b, err := enc.DecodeString(text); err == nil {
			decoded = b
			break
		}
	}
	if decoded == nil {
		return nil, fmt.Errorf("signing key is not valid base64 or PEM")
	}
	switch len(decoded) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(decoded), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(decoded), nil
	default:
		return nil, fmt.Errorf("signing key must decode to 32-byte seed or 64-byte key, got %d bytes", len(decoded))
	}
}

// GenerateKey returns a fresh key pair for tests and dry-run fixtures.
func GenerateKey() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		return nil, nil, err
	}
	return pub, priv, nil
}

// EncodePrivateKeySeed returns the base64 raw seed form used by CI secret files.
func EncodePrivateKeySeed(priv ed25519.PrivateKey) string {
	return base64.StdEncoding.EncodeToString(priv.Seed())
}

// signPayload creates a signed envelope around payload.
func signPayload(priv ed25519.PrivateKey, keyID, purpose string, payload interface{}) (Envelope, []byte, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return Envelope{}, nil, fmt.Errorf("invalid ed25519 private key length %d", len(priv))
	}
	if keyID == "" {
		return Envelope{}, nil, fmt.Errorf("keyId is required")
	}
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return Envelope{}, nil, fmt.Errorf("marshal payload: %w", err)
	}
	sig := ed25519.Sign(priv, payloadBytes)
	env := Envelope{
		Type:      EnvelopeType,
		Purpose:   purpose,
		KeyID:     keyID,
		Algorithm: "ed25519",
		Payload:   base64.StdEncoding.EncodeToString(payloadBytes),
		Signature: base64.StdEncoding.EncodeToString(sig),
	}
	return env, payloadBytes, nil
}

// SignArtifact signs content as a named artifact (for example checksums.txt).
func SignArtifact(priv ed25519.PrivateKey, keyID, name string, content []byte) (Envelope, error) {
	if name == "" {
		return Envelope{}, fmt.Errorf("artifact name is required")
	}
	payload := ArtifactPayload{Type: PurposeArtifact, Name: name, SHA256: digest.OfBytes(content), SizeBytes: int64(len(content))}
	env, _, err := signPayload(priv, keyID, PurposeArtifact, payload)
	return env, err
}

// SignImage signs a multi-arch OCI image index digest with a cosign-compatible
// simple-signing payload.
func SignImage(priv ed25519.PrivateKey, keyID, repository, indexDigest, version, commit, sbomRef string, platforms []string) (Envelope, error) {
	if err := digest.ValidateFormat(indexDigest); err != nil {
		return Envelope{}, fmt.Errorf("image index digest: %w", err)
	}
	if repository == "" {
		return Envelope{}, fmt.Errorf("repository is required")
	}
	payload := ImagePayload{
		Critical: ImageCritical{
			Type:     CosignSimpleSigningType,
			Image:    ImageRef{DockerManifestDigest: indexDigest},
			Identity: ImageIdentity{DockerReference: repository},
		},
		Optional: ImageOptional{Version: version, Commit: commit, SbomRef: sbomRef, Platforms: platforms},
	}
	env, _, err := signPayload(priv, keyID, PurposeImage, payload)
	return env, err
}

// SignTag signs tag payload data.
func SignTag(priv ed25519.PrivateKey, keyID, tag, commit, objectType string) (Envelope, error) {
	if tag == "" || commit == "" {
		return Envelope{}, fmt.Errorf("tag and commit are required")
	}
	if objectType == "" {
		objectType = "commit"
	}
	payload := TagPayload{Type: PurposeTag, Tag: tag, Object: commit, ObjectType: objectType}
	env, _, err := signPayload(priv, keyID, PurposeTag, payload)
	return env, err
}

// Encode serialises an envelope deterministically.
func Encode(env Envelope) ([]byte, error) {
	out, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// Decode parses and structurally validates an envelope without verifying it.
func Decode(data []byte) (Envelope, error) {
	var env Envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return Envelope{}, fmt.Errorf("parse signature envelope: %w", err)
	}
	if env.Type != EnvelopeType {
		return Envelope{}, fmt.Errorf("signature envelope type %q unsupported", env.Type)
	}
	if env.Algorithm != "ed25519" {
		return Envelope{}, fmt.Errorf("signature algorithm %q unsupported", env.Algorithm)
	}
	switch env.Purpose {
	case PurposeArtifact, PurposeImage, PurposeTag:
	default:
		return Envelope{}, fmt.Errorf("signature purpose %q unsupported", env.Purpose)
	}
	if env.KeyID == "" {
		return Envelope{}, fmt.Errorf("signature envelope missing keyId")
	}
	if _, err := base64.StdEncoding.DecodeString(env.Payload); err != nil {
		return Envelope{}, fmt.Errorf("signature payload is not base64: %w", err)
	}
	sig, err := base64.StdEncoding.DecodeString(env.Signature)
	if err != nil {
		return Envelope{}, fmt.Errorf("signature bytes are not base64: %w", err)
	}
	if len(sig) != ed25519.SignatureSize {
		return Envelope{}, fmt.Errorf("signature length %d is not ed25519", len(sig))
	}
	return env, nil
}

// VerifyEnvelope checks the envelope signature using only trust anchor keys
// authorised for the envelope's purpose.
func VerifyEnvelope(anchor *trust.Anchor, now time.Time, env Envelope, expectedPurpose string) ([]byte, error) {
	if anchor == nil {
		return nil, fmt.Errorf("trust anchor is required")
	}
	if expectedPurpose != "" && env.Purpose != expectedPurpose {
		return nil, fmt.Errorf("signature purpose %q does not match expected %q", env.Purpose, expectedPurpose)
	}
	role := "artifact"
	switch env.Purpose {
	case PurposeArtifact, PurposeImage:
		role = "artifact"
	case PurposeTag:
		role = "tag"
	default:
		return nil, fmt.Errorf("unsupported signature purpose %q", env.Purpose)
	}
	pub, err := anchor.Lookup(role, env.KeyID, now)
	if err != nil {
		return nil, err
	}
	payloadBytes, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil {
		return nil, fmt.Errorf("decode payload: %w", err)
	}
	sig, err := base64.StdEncoding.DecodeString(env.Signature)
	if err != nil {
		return nil, fmt.Errorf("decode signature: %w", err)
	}
	if !ed25519.Verify(pub, payloadBytes, sig) {
		return nil, fmt.Errorf("signature verification failed for key %q", env.KeyID)
	}
	return payloadBytes, nil
}

// VerifyArtifact verifies an artifact signature against the trust anchor and
// the artifact content bytes.
func VerifyArtifact(anchor *trust.Anchor, now time.Time, env Envelope, expectedName string, content []byte) (ArtifactPayload, error) {
	payloadBytes, err := VerifyEnvelope(anchor, now, env, PurposeArtifact)
	if err != nil {
		return ArtifactPayload{}, err
	}
	var p ArtifactPayload
	if err := json.Unmarshal(payloadBytes, &p); err != nil {
		return ArtifactPayload{}, fmt.Errorf("parse artifact payload: %w", err)
	}
	if p.Type != PurposeArtifact {
		return ArtifactPayload{}, fmt.Errorf("artifact payload type %q invalid", p.Type)
	}
	if expectedName != "" && p.Name != expectedName {
		return ArtifactPayload{}, fmt.Errorf("signature covers %q, expected %q", p.Name, expectedName)
	}
	if p.SHA256 != digest.OfBytes(content) {
		return ArtifactPayload{}, fmt.Errorf("signature digest %s does not match artifact content %s", p.SHA256, digest.OfBytes(content))
	}
	if p.SizeBytes != int64(len(content)) {
		return ArtifactPayload{}, fmt.Errorf("signature size %d does not match artifact size %d", p.SizeBytes, len(content))
	}
	return p, nil
}

// VerifyImage verifies a multi-arch image signature and requires its digest
// (and repository, when provided) to match expectations.
func VerifyImage(anchor *trust.Anchor, now time.Time, env Envelope, expectedRepository, expectedDigest string) (ImagePayload, error) {
	payloadBytes, err := VerifyEnvelope(anchor, now, env, PurposeImage)
	if err != nil {
		return ImagePayload{}, err
	}
	var p ImagePayload
	if err := json.Unmarshal(payloadBytes, &p); err != nil {
		return ImagePayload{}, fmt.Errorf("parse image payload: %w", err)
	}
	if p.Critical.Type != CosignSimpleSigningType {
		return ImagePayload{}, fmt.Errorf("image payload critical.type %q invalid", p.Critical.Type)
	}
	if err := digest.ValidateFormat(p.Critical.Image.DockerManifestDigest); err != nil {
		return ImagePayload{}, fmt.Errorf("signed image digest: %w", err)
	}
	if expectedDigest != "" && p.Critical.Image.DockerManifestDigest != expectedDigest {
		return ImagePayload{}, fmt.Errorf("signature covers image digest %s, expected %s", p.Critical.Image.DockerManifestDigest, expectedDigest)
	}
	if expectedRepository != "" && p.Critical.Identity.DockerReference != expectedRepository {
		return ImagePayload{}, fmt.Errorf("signature covers repository %q, expected %q", p.Critical.Identity.DockerReference, expectedRepository)
	}
	return p, nil
}

// VerifyTagPayload verifies a tag purpose envelope and its bound tag/commit.
func VerifyTagPayload(anchor *trust.Anchor, now time.Time, env Envelope, tag, commit string) (TagPayload, error) {
	payloadBytes, err := VerifyEnvelope(anchor, now, env, PurposeTag)
	if err != nil {
		return TagPayload{}, err
	}
	var p TagPayload
	if err := json.Unmarshal(payloadBytes, &p); err != nil {
		return TagPayload{}, fmt.Errorf("parse tag payload: %w", err)
	}
	if p.Type != PurposeTag {
		return TagPayload{}, fmt.Errorf("tag payload type %q invalid", p.Type)
	}
	if tag != "" && p.Tag != tag {
		return TagPayload{}, fmt.Errorf("signature covers tag %q, expected %q", p.Tag, tag)
	}
	if commit != "" && p.Object != commit {
		return TagPayload{}, fmt.Errorf("signature covers commit %q, expected %q", p.Object, commit)
	}
	if p.ObjectType != "commit" {
		return TagPayload{}, fmt.Errorf("tag payload objectType %q must be commit", p.ObjectType)
	}
	return p, nil
}
