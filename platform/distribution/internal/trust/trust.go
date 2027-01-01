// Package trust loads and validates the out-of-band trusted-signers trust
// anchor used by every signature verification path. Keys are only ever read
// from this pre-pinned file, never from the artifact or bundle being verified.
package trust

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Key is one trusted signing key entry.
type Key struct {
	KeyID       string   `yaml:"keyId"`
	Algorithm   string   `yaml:"algorithm"`
	PublicKey   string   `yaml:"publicKey"`
	Fingerprint string   `yaml:"fingerprint"`
	Status      string   `yaml:"status"` // active | rotating | revoked
	ValidFrom   string   `yaml:"validFrom,omitempty"`
	ValidUntil  string   `yaml:"validUntil,omitempty"`
	Roles       []string `yaml:"roles,omitempty"`
}

// RotationPolicy records the dual-approval rotation requirement.
type RotationPolicy struct {
	DualApproval bool `yaml:"dualApproval"`
	OverlapDays  int  `yaml:"overlapDays"`
}

// Signers holds role-scoped key lists.
type Signers struct {
	ArtifactSigning []Key `yaml:"artifact-signing"`
	TagSigning      []Key `yaml:"tag-signing"`
}

// Anchor is the trusted-signers.yaml document.
type Anchor struct {
	SchemaVersion  int            `yaml:"schemaVersion"`
	RotationPolicy RotationPolicy `yaml:"rotationPolicy"`
	Signers        Signers        `yaml:"signers"`
}

// Parse decodes and validates a trust anchor document.
func Parse(data []byte) (*Anchor, error) {
	var a Anchor
	if err := yaml.Unmarshal(data, &a); err != nil {
		return nil, fmt.Errorf("parse trust anchor: %w", err)
	}
	if err := a.Validate(); err != nil {
		return nil, err
	}
	return &a, nil
}

// Load reads, parses and validates a trust anchor file.
func Load(path string) (*Anchor, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read trust anchor %s: %w", path, err)
	}
	a, err := Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("trust anchor %s: %w", path, err)
	}
	return a, nil
}

// Validate checks structural invariants of the trust anchor.
func (a *Anchor) Validate() error {
	if a.SchemaVersion != 1 {
		return fmt.Errorf("trust anchor schemaVersion %d unsupported (want 1)", a.SchemaVersion)
	}
	if !a.RotationPolicy.DualApproval {
		return fmt.Errorf("rotationPolicy.dualApproval must be true")
	}
	if a.RotationPolicy.OverlapDays < 0 {
		return fmt.Errorf("rotationPolicy.overlapDays must be >= 0")
	}
	if len(a.Signers.ArtifactSigning) == 0 {
		return fmt.Errorf("signers.artifact-signing must list at least one key")
	}
	if len(a.Signers.TagSigning) == 0 {
		return fmt.Errorf("signers.tag-signing must list at least one key")
	}
	seen := map[string]bool{}
	roles := []struct {
		name string
		keys []Key
		role string
	}{
		{"artifact-signing", a.Signers.ArtifactSigning, "artifact"},
		{"tag-signing", a.Signers.TagSigning, "tag"},
	}
	for _, group := range roles {
		active := 0
		for i, k := range group.keys {
			label := fmt.Sprintf("%s[%d]", group.name, i)
			if k.KeyID == "" {
				return fmt.Errorf("%s: keyId is required", label)
			}
			if seen[k.KeyID] {
				return fmt.Errorf("%s: duplicate keyId %q", label, k.KeyID)
			}
			seen[k.KeyID] = true
			if k.Algorithm != "ed25519" {
				return fmt.Errorf("%s (%s): algorithm %q unsupported (want ed25519)", label, k.KeyID, k.Algorithm)
			}
			raw, err := base64.StdEncoding.DecodeString(k.PublicKey)
			if err != nil || len(raw) != ed25519.PublicKeySize {
				return fmt.Errorf("%s (%s): publicKey must be base64 of a 32-byte ed25519 key", label, k.KeyID)
			}
			wantFP := Fingerprint(ed25519.PublicKey(raw))
			if k.Fingerprint != wantFP {
				return fmt.Errorf("%s (%s): fingerprint %q does not match public key (%s)", label, k.KeyID, k.Fingerprint, wantFP)
			}
			switch k.Status {
			case "active", "rotating":
				active++
			case "revoked":
			default:
				return fmt.Errorf("%s (%s): status %q must be active, rotating or revoked", label, k.KeyID, k.Status)
			}
			if _, err := parseOptionalTime(k.ValidFrom); err != nil {
				return fmt.Errorf("%s (%s): validFrom: %w", label, k.KeyID, err)
			}
			if _, err := parseOptionalTime(k.ValidUntil); err != nil {
				return fmt.Errorf("%s (%s): validUntil: %w", label, k.KeyID, err)
			}
			if k.ValidFrom != "" && k.ValidUntil != "" {
				from, _ := parseOptionalTime(k.ValidFrom)
				until, _ := parseOptionalTime(k.ValidUntil)
				if !until.After(from) {
					return fmt.Errorf("%s (%s): validUntil must be after validFrom", label, k.KeyID)
				}
			}
			if len(k.Roles) > 0 {
				found := false
				for _, r := range k.Roles {
					if r == group.role {
						found = true
					}
				}
				if !found {
					return fmt.Errorf("%s (%s): roles %v do not include %q", label, k.KeyID, k.Roles, group.role)
				}
			}
		}
		if active == 0 {
			return fmt.Errorf("%s must contain at least one active or rotating key", group.name)
		}
	}
	return nil
}

// Fingerprint returns the canonical sha256 fingerprint of a raw ed25519 key.
func Fingerprint(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// PublicKeyBase64 returns the base64 raw encoding of a public key.
func PublicKeyBase64(pub ed25519.PublicKey) string {
	return base64.StdEncoding.EncodeToString(pub)
}

func parseOptionalTime(s string) (time.Time, error) {
	if strings.TrimSpace(s) == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("must be RFC3339: %w", err)
	}
	return t, nil
}

// Lookup resolves keyID in the role list ("artifact" or "tag"). It rejects
// unknown key IDs, revoked keys, keys whose validity window excludes now, and
// keys listed under the wrong role.
func (a *Anchor) Lookup(role, keyID string, now time.Time) (ed25519.PublicKey, error) {
	if keyID == "" {
		return nil, fmt.Errorf("signature is missing keyId")
	}
	var keys []Key
	switch role {
	case "artifact":
		keys = a.Signers.ArtifactSigning
	case "tag":
		keys = a.Signers.TagSigning
	default:
		return nil, fmt.Errorf("unknown key role %q", role)
	}
	for _, k := range keys {
		if k.KeyID != keyID {
			continue
		}
		if k.Status == "revoked" {
			return nil, fmt.Errorf("key %q is revoked", keyID)
		}
		from, err := parseOptionalTime(k.ValidFrom)
		if err != nil {
			return nil, err
		}
		until, err := parseOptionalTime(k.ValidUntil)
		if err != nil {
			return nil, err
		}
		if !now.IsZero() {
			if !from.IsZero() && now.Before(from) {
				return nil, fmt.Errorf("key %q is not valid before %s", keyID, k.ValidFrom)
			}
			if !until.IsZero() && now.After(until) {
				return nil, fmt.Errorf("key %q expired at %s", keyID, k.ValidUntil)
			}
		}
		raw, err := base64.StdEncoding.DecodeString(k.PublicKey)
		if err != nil || len(raw) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("key %q has an invalid public key", keyID)
		}
		return ed25519.PublicKey(raw), nil
	}
	// Distinguish a key present for another role to give an actionable error.
	other := a.Signers.TagSigning
	if role == "tag" {
		other = a.Signers.ArtifactSigning
	}
	for _, k := range other {
		if k.KeyID == keyID {
			return nil, fmt.Errorf("key %q is not trusted for %s signing", keyID, role)
		}
	}
	return nil, fmt.Errorf("unknown signing key %q (not in trust anchor)", keyID)
}
