# Distribution packaging (U15)

U15 DistributionPackager turns the U1 operator code, generated manifests and
OLM metadata into reproducible, signed, air-gapped distribution artifacts.

## Toolchain layout

| Path | Contents |
|---|---|
| `platform/distribution/cmd/distctl` | Go CLI implementing SBOM, signing, verification, tag, manifest composer, vuln-db, OLM, license, hardening, CVE/docs/gates and bundle commands |
| `platform/distribution/internal/` | Tested packages: `digest`, `trust`, `signing`, `sbom`, `tag`, `manifest`, `vulndb`, `olm`, `license`, `hardening`, `bundle`, `cve`, `docscheck`, `gates`, `yamlutil` |
| `platform/distribution/scripts/` | Entrypoint shell scripts used by Make targets and CI |
| `platform/distribution/test/` | Offline / integration shell tests |
| `platform/distribution/testdata/` | Fixtures |
| `release-policy/trusted-signers.yaml` | Pre-pinned trust root (artifact + tag signing keys) |
| `release-policy/license-allowlist.yaml` | Permissive allowlist, denied licenses, AGPL component list |
| `release-policy/dependency-licenses.yaml` | Declared SPDX identifiers for Go dependencies |
| `config/build/build-inputs.yaml` | Contract 28 phase-1 U1 handoff inputs |
| `config/build/bundle-images.yaml` | Release-scope image list (digest-pinned, internal registry) |
| `config/license-exceptions.yaml` | Checked-in exceptions (justification + owner + expiry) |
| `.gitea/workflows/`, `.gitlab-ci.yml` | Self-hosted CI workflow templates (PR, release, scheduled refresh) |

## Make targets

Root `Makefile` targets (delegating to the distribution package):

| Target | Purpose |
|---|---|
| `make package-test` | Go unit/script tests (`go test ./... -race -covermode=atomic -coverprofile=coverage.out`) with ≥80% line-coverage floor |
| `make package-verify` | Structural verification of the shipped packaging fixtures (SBOM, signatures, checksums/index completeness, no latest, hardening, OLM, license) |
| `make package-test-offline` | Network-blocked offline bundle import + refresh tests |
| `make package-lint` | `bash -n` on scripts, `gofmt`, `go vet`, YAML/workflow parse checks (`yamllint`/`actionlint` when installed) |
| `make package-sbom` | Generate a CycloneDX SBOM (defaults from `config/build/manifest-refs.yaml`) |
| `make package-sign` | Sign an artifact/image using CI-provided signing key env |
| `make package-release-manifest` | Compose the Contract 28 final release manifest (phase-2 write-back) |
| `make package-bundle` | Assemble the offline OCI bundle |
| `make package-refresh` | Run the scheduled security/general bundle refresh |
| `make package-build-dryrun` | Optional external-tool integration: multi-arch build dry-run, SBOM/signature fixtures, OLM validation, bundle import, plus the workflow dry-run; skips tools absent with explicit notice |
| `make package-workflow-dryrun` | Executes every `ci-release.sh` stage the release workflows invoke with fixture outputs and stub tools (trivy, operator-sdk, skopeo, helm, oras), catching flag/path drift without network access |
| `make package-gates MODE=pr\|release` | Runs the pipeline gates; in release mode missing SBOM/scan report/CVE findings/bundle are failed blocking gates (never skipped) |

## Contract 28 two-phase ownership

- **Phase 1 (U1):** `config/build/build-inputs.yaml` supplies version, commit,
  repository, license and CRD/RBAC/webhook manifest refs + digests. U1 does not
  build the operator image.
- **Phase 2 (U15 single final writer):** U15 builds/packages the multi-arch
  image, verifies U1 digests and image version/digest/tag/commit match, verifies
  the SBOM/image signature/OLM bundle, and writes the final release manifest
  fields: `repository`, `digest` (multi-arch image index), `version`, `sbomRef`,
  `signatureRef`, `crdManifestsRef`, `rbacManifestsRef`, `webhookManifestsRef`,
  `olmBundleRef`, `license`, `compatibility`.
  `config/build/manifest-refs.yaml` remains the U1-owned Contract 28 reference
  fixture; the release pipeline writes the composed manifest via
  `scripts/compose-release-manifest.sh`.

## Artifacts and reproducibility

- Multi-arch builds target explicitly `linux/amd64` and `linux/arm64` and
  publish one OCI image index; per-platform digests are recorded in the SBOM and
  provenance.
- SBOM: CycloneDX 1.5 JSON (`bomFormat: CycloneDX`) covering the operator image
  index and per-platform digests, Helm chart, manifest bundles and Go module
  dependencies (licenses from `release-policy/dependency-licenses.yaml`).
- Signing: ed25519 over a cosign-compatible simple-signing image payload bound
  to the index digest, artifact signatures over `checksums.txt` and bundle
  checksums, SLSA-style provenance attestation (in-toto v1 + slsa.dev/provenance/v1).
  In air-gapped environments where the cosign CLI is unavailable, `distctl`
  produces/verifies the same payload shape against the pinned trust anchor.
- No `latest` tags; images are digest-pinned; tags are immutable signed
  annotated semver `vMAJOR.MINOR.PATCH` (pre-release suffix allowed).

## License and hardening

- License gate scans declared license metadata, Go module dependency licenses
  and SBOM components; unknown licenses fail closed; AGPL/GPL/SSPL and
  `grafana*` components in operator-scope artifacts are non-exceptionable
  violations (Grafana is shipped only as a separate stack image). Other
  disallowed licenses require a checked-in exception with justification, owner
  and future expiry. The release pipeline passes the built image's generated
  CycloneDX SBOM to the gate (`--license-sbom`), and the PR pipeline generates
  the SBOM first and passes it via `LICENSE_SBOM`; the AGPL boundary therefore
  relies on both the module license map (`release-policy/dependency-licenses.yaml`)
  and the generated SBOM components.
- Hardening assertions require non-root, read-only root filesystem, dropped ALL
  capabilities, `allowPrivilegeEscalation: false`, seccomp + AppArmor
  RuntimeDefault, no privileged containers and digest-pinned images in
  generated manifests, Helm chart templates/values and the OLM CSV.

## CI workflow templates

Self-hosted GitLab CE / Gitea Actions compatible templates live at the repo
root (`.gitea/workflows/pr-validation.yml`, `release.yml`,
`scheduled-refresh.yml`, and `.gitlab-ci.yml`). The release workflow jobs invoke
`platform/distribution/scripts/ci-release.sh` stages that share the exact
flags/paths and pass artifacts between jobs (build → SBOM/sign/provenance →
image scan + CVE findings → vuln-db fetch → bundle → Contract 28 manifest +
checksums → gates → publish → post-release verification). `make
package-workflow-dryrun` (run as part of `make package-build-dryrun`) exercises
every stage with fixture outputs and stub tools so flag/path drift fails in CI.

- PR jobs cover secret scan (all text files by content, not an extension
  allowlist), lint, unit/contract tests, license (generated SBOM passed in),
  OLM validation, image scan over the built operator image producing a
  normalised report and CVE findings, CVE patch-response check on those real
  findings (the committed fixture is used only by unit tests), SBOM/sign
  dry-run (including the workflow dry-run), air-gap/offline validation and
  docs/SECURITY.md checks. The image-scan job requires `trivy` or `grype` on
  the self-hosted runner and fails rather than reporting a skip as success.
- Release jobs run on signed `v*` tags. Release-mode gates fail closed: a
  missing SBOM, image scan report, CVE findings file, vulnerability DB or
  offline bundle is a failed blocking gate, and a release result can never be
  `passed` while a blocking gate is skipped.
- Publishing is real: `scripts/publish.sh` pushes the operator image index and
  digest-pinned release-scope images with `skopeo` (verifying the pushed
  manifest digest), the Helm chart with `helm push`, and manifests, OLM, SBOM,
  signatures/provenance and checksums as OCI artifacts with `oras` using semver
  tags only (no `latest`). Required tools are skopeo, helm and oras; missing
  tools fail the publish step rather than skipping it. The `@sha256:<digest>`
  in `sbomRef`/`signatureRef`/`olmBundleRef` is the content digest of the
  corresponding artifact file, which is also the layer pushed into the OCI
  artifact and verified in the offline bundle.
- The scheduled workflow runs weekly security and monthly general refresh owned
  by U15 Release via `scripts/scheduled-refresh.sh`, which binds `BUNDLE_DIR`
  and `VULN_DB_MIRROR` from repository/CI variables with documented defaults
  (`/srv/offline-mirrors/bundle` and `/srv/offline-mirrors/vuln-db`).
- Image-scan reports are validated fail-closed: only the normalised report
  schema (`image`, `source`, `scannedAt`, `findings[]`) is accepted; raw
  trivy/grype output or an empty object is rejected rather than treated as a
  clean scan.
- Defect collection pages through every tracker page until an empty page and
  fails closed if pagination cannot complete, so an older open P0/P1 on a later
  page blocks release readiness.

## Assumptions, retention and open gaps

- CI runner 4 vCPU / 8 GiB per job, concurrency 2; artifact storage ~5 GiB per
  release, retention 10 releases (~50 GiB) plus 90-day CI artifact retention.
- **Open U15 → U6 contract gap:** vulnerability DB handoff layout
  (`vuln-db/index.json` + `trivy/` + `grype/`) and `SCANNER_DB_DIR` default
  `/var/lib/monitoring-operator/vuln-db` are defined in security-design PSD-3
  but not yet pinned by a shared contract; a Contract Design addendum is
  required before integration. Packaging fails closed if the DB is missing,
  invalid, or stale.
- Tool availability: Docker/buildx, cosign, syft, trivy, grype, yamllint,
  actionlint and operator-sdk may be absent locally. Tests/fixtures exercise
  the logic without them; optional external-tool steps report an explicit
  skip and are never recorded as passed.
