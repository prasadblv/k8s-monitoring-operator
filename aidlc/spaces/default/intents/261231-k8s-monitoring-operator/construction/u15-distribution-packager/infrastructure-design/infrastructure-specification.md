# Infrastructure Design — Infrastructure Specification (u15-distribution-packager)

## Sources
- [security-design] NFR Design — security-design.md
- [components] Domain Design — components.md (DistributionPackager packaging unit; no runtime component)
- [contract-summary] Contract Design — contract-summary.md (Contract 28 U1→U15 build manifest)
- performance-design, scalability-design, reliability-design, observability-design, logical-components, functional-spec — not produced for this packaging Unit (kind `packaging`)

## Deployment

| Facet | Choice | Rationale |
|---|---|---|
| Compute model | Build-time packaging pipeline on self-hostable CI runners (containerized build jobs); no runtime service deployed by U15. Outputs are OCI images, Helm charts, manifests, OLM bundle, air-gapped OCI bundle | U15 produces build-time distribution artifacts consumed by clusters and U1/U6; matches packaging kind and offline-first constraints |
| Networking topology | CI runners egress only to internal registry/mirror/KMS/Vault or offline mirrors; no cloud-hosted dependency required; air-gapped bundle import uses local registry + offline OCI bundle with zero external fetch | NFR6.6 air-gapped support, self-hostable tooling |
| Storage strategy | Internal OCI registry for images/charts/bundles; object storage (S3-compatible/MinIO or local filesystem) for SBOMs/signatures/checksums/provenance; release policy `release-policy/trusted-signers.yaml` in git; vulnerability DB mirror directory/bundle `vuln-db/` | Durable artifact/index store, reproducible and verifiable; no database/cache service needed |
| Environments | Release channels by immutable semver tags (`vMAJOR.MINOR.PATCH`); single production release stream; staging/kind test cluster for install/upgrade/offline import verification; no cloud-managed environments | Team single-environment practice; semver/versioning per Q3 |
| IaC approach | Dockerfiles (multi-stage distroless), Helm chart templates, plain manifests, OLM bundle/CSV YAML, CI pipeline definitions as code, bundle assembly scripts; all versioned in git | GitOps-ready, reproducible; generated manifests not hand-edited |
| Resource sizing | Indicative: CI runner 4 vCPU / 8 GiB per build job, concurrency 2; artifact storage ~5 GiB per release, retention 10 releases (~50 GiB) plus 90-day CI artifact retention; initial pipeline effort ~2–3 contributor-weeks, ongoing ~0.2 FTE best-effort; no runtime U1/U15 pods; uses existing open-source CI/hardware (no cloud cost) | Packaging is build-time; sizing for build/scanner workloads only; retention defined so storage estimate is bounded |

## Infrastructure Services

| Service | Role | Configuration | Notes |
|---|---|---|---|
| Internal OCI registry | artifact registry (images/charts/bundles) | Self-hosted registry (e.g., Distribution/registry or air-gap mirror); digest-addressed storage, garbage collection policy, retention | No cloud registry dependency; pull/push only from CI/approved consumers |
| CI runners | build/test/scan compute | Self-hosted CI platform supporting air-gapped operation: e.g. self-managed GitLab CE runners or Gitea Actions runners (hosted GitHub service not used); pinned Go toolchain, controller-gen, cosign/trivy/grype/Helm/kubeconform/OLM tooling; ephemeral workspaces; offline mirror support; runner 4 vCPU/8 GiB, concurrency 2 | Deterministic reproducible builds; no long-lived static cloud creds; works offline |
| Artifact/object store | SBOM/signature/checksum/provenance storage | Local filesystem or S3-compatible OSS (e.g., MinIO); immutable versioned objects; checksum index | Retains release artifacts per retention policy; offline-mirrorable |
| Vulnerability DB mirror | scanner DB distribution | Store mirrors Trivy/Grype DB artifacts and metadata; `vuln-db/` bundle layout includes `index.json` + `trivy/` + `grype/`; scheduled CI refresh job (owned U15 Release) runs weekly security/monthly general: pulls mirrored DBs, validates checksums, rebuilds/republishes OCI bundle with new index/signatures; schedule in CI workflow config and monitoring; runbook `docs/air-gapped-refresh.md`; air-gapped sites import refreshed bundle offline | U15→U6 vulnerability-DB interface (`SCANNER_DB_DIR`, `index.json` schema, freshness/checksum rules, fail-closed behavior) is defined in security-design PSD-3 but **not yet pinned by any shared contract — open contract gap** to be added in Contract Design before implementation/integration; U6 consumes via configured path once contract exists |
| Signing key store | signing/provenance keys | CI secret / KMS/Vault or offline key store; keys never in repo; rotation with dual approval and trusted-signers update | Trust anchor pinned out-of-band in repo release policy |
| Trust anchor repository | signature trust root | `release-policy/trusted-signers.yaml` in git (separately reviewed PR), public key fingerprints/key IDs baked into verification tooling | Not shipped as sole key in bundle |
| Release metadata store | release notes/checksums/index | Git release notes + bundle index + SBOM/signature refs | Versioned with release tags |

## Shared Infrastructure

| Shared Resource | Owner Unit | Consumer Units | Access Boundary |
|---|---|---|---|
| Contract 28 build manifest/artifact refs | U15 DistributionPackager (single final release-manifest owner/builder); U1 OperatorCore supplies build input refs | U1, U15, CI | Two-phase handoff: U1 supplies source commit/operator version/generated CRD/RBAC/webhook manifest refs/digests (no independently built operator image); U15 builds operator image/artifacts, validates version/commit/manifest digests, then writes final Contract 28 release manifest with image index digest/version, `sbomRef`, `signatureRef`, CRD/RBAC/webhook refs, OLM bundle ref, license metadata |
| Offline OCI bundle (images, charts, manifests, OLM prerequisites, vuln-db, docs) | U15 DistributionPackager | All Units' install/upgrade, U6 vulnerability scanning | Read-only bundle; imported into air-gapped registry; checksum/signature verified; charts distributed as OCI artifacts in internal registry (no external Helm repo dependency) |
| Vulnerability DB mirror (`vuln-db/`) | U15 DistributionPackager | U6 VulnerabilityGate | Layout/index per security-design PSD-3; scheduled refresh job owned by U15 Release (weekly security/monthly general); U6 consumes via configured path; cross-unit contract gap to be added in Contract Design before integration |
| OCI registry | U15 DistributionPackager | All deployment units | Digest-pinned pulls; CI push restricted; charts stored/distributed as OCI artifacts |
| Signing trust root (`release-policy/trusted-signers.yaml`) | U15 DistributionPackager | CI verification, bundle verification | Out-of-band git trust root; dual-approval rotation; includes tag-signing and artifact-signing key IDs |
| CI pipeline/runners | U15 DistributionPackager | All Units' build/test/release gates | Self-hosted air-gap-capable CI (GitLab CE/Gitea Actions runners); least-privilege ephemeral credentials |
