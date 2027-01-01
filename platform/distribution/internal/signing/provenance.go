package signing

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"monitoring.platform.io/distribution/internal/digest"
)

const (
	// ProvenancePredicateType is the SLSA provenance v1 predicate URI.
	ProvenancePredicateType = "https://slsa.dev/provenance/v1"
	// InTotoStatementType is the in-toto v1 statement type.
	InTotoStatementType = "https://in-toto.io/Statement/v1"
	// BuildType identifies the multi-arch OCI build.
	BuildType = "https://monitoring.platform.io/build/multiarch-oci/v1"
	// BuilderID identifies the self-hosted release pipeline builder.
	BuilderID = "https://ci.monitoring.platform.io/self-hosted-release"
)

// Subject describes a built artifact digest.
type Subject struct {
	Name   string            `json:"name"`
	Digest map[string]string `json:"digest"`
}

// ResourceDescriptor is a resolved dependency per SLSA provenance v1.
type ResourceDescriptor struct {
	URI    string            `json:"uri"`
	Digest map[string]string `json:"digest,omitempty"`
}

// ExternalParameters captures the build inputs.
type ExternalParameters struct {
	Repository        string            `json:"repository"`
	Version           string            `json:"version"`
	Tag               string            `json:"tag"`
	Commit            string            `json:"commit"`
	Platforms         []string          `json:"platforms"`
	PlatformDigests   map[string]string `json:"platformDigests"`
	ReproducibleFlags []string          `json:"reproducibleFlags"`
}

// BuildDefinition is the SLSA buildDefinition section.
type BuildDefinition struct {
	BuildType            string               `json:"buildType"`
	ExternalParameters   ExternalParameters   `json:"externalParameters"`
	ResolvedDependencies []ResourceDescriptor `json:"resolvedDependencies"`
}

// Builder identifies the builder.
type Builder struct {
	ID string `json:"id"`
}

// RunMetadata records invocation details.
type RunMetadata struct {
	InvocationID string `json:"invocationId"`
	StartedOn    string `json:"startedOn"`
	FinishedOn   string `json:"finishedOn"`
}

// RunDetails is the SLSA runDetails section.
type RunDetails struct {
	Builder  Builder     `json:"builder"`
	Metadata RunMetadata `json:"metadata"`
}

// Predicate is the SLSA provenance v1 predicate.
type Predicate struct {
	BuildDefinition BuildDefinition `json:"buildDefinition"`
	RunDetails      RunDetails      `json:"runDetails"`
}

// Provenance is an in-toto statement carrying SLSA-style provenance.
type Provenance struct {
	Type          string    `json:"_type"`
	Subject       []Subject `json:"subject"`
	PredicateType string    `json:"predicateType"`
	Predicate     Predicate `json:"predicate"`
}

// ProvenanceInput is the input for BuildProvenance.
type ProvenanceInput struct {
	Repository        string
	IndexDigest       string
	Version           string
	Tag               string
	Commit            string
	Platforms         map[string]string
	U1InputsDigest    string
	SBOMDigest        string
	InvocationID      string
	Started           time.Time
	Finished          time.Time
	BuilderID         string
	ReproducibleFlags []string
}

// BuildProvenance creates a deterministic provenance statement.
func BuildProvenance(in ProvenanceInput) (Provenance, error) {
	if err := digest.ValidateFormat(in.IndexDigest); err != nil {
		return Provenance{}, fmt.Errorf("index digest: %w", err)
	}
	if in.Repository == "" || in.Version == "" || in.Tag == "" || in.Commit == "" {
		return Provenance{}, fmt.Errorf("repository, version, tag and commit are required for provenance")
	}
	if len(in.Platforms) < 2 {
		return Provenance{}, fmt.Errorf("provenance requires at least two platform digests")
	}
	platforms := make([]string, 0, len(in.Platforms))
	for p := range in.Platforms {
		platforms = append(platforms, p)
	}
	sort.Strings(platforms)
	platformDigests := map[string]string{}
	for _, p := range platforms {
		if err := digest.ValidateFormat(in.Platforms[p]); err != nil {
			return Provenance{}, fmt.Errorf("platform %s digest: %w", p, err)
		}
		platformDigests[p] = in.Platforms[p]
	}
	flags := in.ReproducibleFlags
	if len(flags) == 0 {
		flags = []string{"-trimpath", "pinned-base-digests", "committed-lockfiles"}
	}
	builderID := in.BuilderID
	if builderID == "" {
		builderID = BuilderID
	}
	invocation := in.InvocationID
	if invocation == "" {
		invocation = digest.HexBytes([]byte(in.Repository + "@" + in.IndexDigest + "#" + in.Commit))[:32]
	}
	deps := []ResourceDescriptor{
		{URI: "git+https://monitoring.platform.io/operator.git@" + in.Commit, Digest: map[string]string{"gitCommit": in.Commit}},
	}
	if in.U1InputsDigest != "" {
		if err := digest.ValidateFormat(in.U1InputsDigest); err != nil {
			return Provenance{}, fmt.Errorf("u1 inputs digest: %w", err)
		}
		deps = append(deps, ResourceDescriptor{URI: "contract28://u1-build-inputs", Digest: map[string]string{"sha256": digest.HexOf(in.U1InputsDigest)}})
	}
	if in.SBOMDigest != "" {
		if err := digest.ValidateFormat(in.SBOMDigest); err != nil {
			return Provenance{}, fmt.Errorf("sbom digest: %w", err)
		}
		deps = append(deps, ResourceDescriptor{URI: "cyclonedx://sbom", Digest: map[string]string{"sha256": digest.HexOf(in.SBOMDigest)}})
	}
	started := in.Started
	if started.IsZero() {
		started = time.Unix(0, 0).UTC()
	}
	finished := in.Finished
	if finished.IsZero() {
		finished = started
	}
	return Provenance{
		Type:          InTotoStatementType,
		Subject:       []Subject{{Name: in.Repository, Digest: map[string]string{"sha256": digest.HexOf(in.IndexDigest)}}},
		PredicateType: ProvenancePredicateType,
		Predicate: Predicate{
			BuildDefinition: BuildDefinition{
				BuildType: BuildType,
				ExternalParameters: ExternalParameters{
					Repository:        in.Repository,
					Version:           in.Version,
					Tag:               in.Tag,
					Commit:            in.Commit,
					Platforms:         platforms,
					PlatformDigests:   platformDigests,
					ReproducibleFlags: flags,
				},
				ResolvedDependencies: deps,
			},
			RunDetails: RunDetails{
				Builder: Builder{ID: builderID},
				Metadata: RunMetadata{
					InvocationID: invocation,
					StartedOn:    started.UTC().Format(time.RFC3339),
					FinishedOn:   finished.UTC().Format(time.RFC3339),
				},
			},
		},
	}, nil
}

// EncodeProvenance marshals provenance deterministically.
func EncodeProvenance(p Provenance) ([]byte, error) {
	out, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// ValidateProvenance checks provenance structure and binds it to expected
// repository, index digest, version, commit and platforms.
func ValidateProvenance(p Provenance, repository, indexDigest, version, commit string, platforms []string) error {
	if p.Type != InTotoStatementType {
		return fmt.Errorf("provenance _type %q unsupported", p.Type)
	}
	if p.PredicateType != ProvenancePredicateType {
		return fmt.Errorf("provenance predicateType %q unsupported", p.PredicateType)
	}
	if len(p.Subject) == 0 {
		return fmt.Errorf("provenance has no subject")
	}
	sub := p.Subject[0]
	if repository != "" && sub.Name != repository {
		return fmt.Errorf("provenance subject %q does not match repository %q", sub.Name, repository)
	}
	if indexDigest != "" && sub.Digest["sha256"] != digest.HexOf(indexDigest) {
		return fmt.Errorf("provenance subject digest does not match image digest")
	}
	ep := p.Predicate.BuildDefinition.ExternalParameters
	if ep.Repository == "" || ep.Version == "" || ep.Commit == "" || ep.Tag == "" {
		return fmt.Errorf("provenance externalParameters incomplete")
	}
	if repository != "" && ep.Repository != repository {
		return fmt.Errorf("provenance repository %q does not match %q", ep.Repository, repository)
	}
	if version != "" && ep.Version != version {
		return fmt.Errorf("provenance version %q does not match %q", ep.Version, version)
	}
	if commit != "" && ep.Commit != commit {
		return fmt.Errorf("provenance commit %q does not match %q", ep.Commit, commit)
	}
	if ep.Tag != "v"+ep.Version {
		return fmt.Errorf("provenance tag %q must equal v%s", ep.Tag, ep.Version)
	}
	platformSet := map[string]bool{}
	for _, p := range ep.Platforms {
		platformSet[p] = true
	}
	for _, want := range platforms {
		if !platformSet[want] {
			return fmt.Errorf("provenance missing platform %q", want)
		}
		if _, ok := ep.PlatformDigests[want]; !ok {
			return fmt.Errorf("provenance missing platform digest for %q", want)
		}
	}
	if p.Predicate.RunDetails.Builder.ID == "" {
		return fmt.Errorf("provenance builder id is required")
	}
	return nil
}
