package v1alpha1

import "fmt"

// BuildManifestRef is the U1 -> U15 build manifest contract (Contract 28).
// It distinguishes U1-provided artifacts (operator image identity, CRD/RBAC/
// webhook manifest refs, license metadata) from U15-produced artifacts (SBOM,
// signature/provenance, OLM bundle).
// +kubebuilder:object:generate=false
type BuildManifestRef struct {
	Repository          string `json:"repository"`
	Digest              string `json:"digest"`
	Version             string `json:"version"`
	SbomRef             string `json:"sbomRef"`
	SignatureRef        string `json:"signatureRef"`
	CrdManifestsRef     string `json:"crdManifestsRef"`
	RbacManifestsRef    string `json:"rbacManifestsRef"`
	WebhookManifestsRef string `json:"webhookManifestsRef"`
	OlmBundleRef        string `json:"olmBundleRef,omitempty"`
	License             string `json:"license"`
}

// Validate checks Contract 28 invariants: pinned digest (no latest tag),
// Apache-2.0 license metadata and required artifact references.
func (b BuildManifestRef) Validate() error {
	if b.Repository == "" {
		return fmt.Errorf("repository is required")
	}
	if b.Digest == "" {
		return fmt.Errorf("digest is required (images must be pinned by digest)")
	}
	if len(b.Digest) < 7 || b.Digest[:7] != "sha256:" {
		return fmt.Errorf("digest %q must be a sha256 digest", b.Digest)
	}
	if b.Version == "" || b.Version == "latest" {
		return fmt.Errorf("version must be a semantic version, never latest")
	}
	if b.License != "Apache-2.0" {
		return fmt.Errorf("license %q must be Apache-2.0", b.License)
	}
	if b.CrdManifestsRef == "" || b.RbacManifestsRef == "" || b.WebhookManifestsRef == "" {
		return fmt.Errorf("crdManifestsRef, rbacManifestsRef and webhookManifestsRef are required")
	}
	return nil
}
