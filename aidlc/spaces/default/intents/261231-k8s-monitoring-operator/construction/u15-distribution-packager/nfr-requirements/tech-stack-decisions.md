# NFR Requirements — Technology Stack Decisions (u15-distribution-packager)

## Sources
- [requirements] Requirements Analysis — requirements.md (FR16, NFR6.5/NFR6.6, NFR10.1)
- [contract-summary] Contract Design — contract-summary.md (Contract 28 U1→U15 build manifest)
- Functional design context: OperatorCore built Go/Open Operator SDK; distribution artifacts are packaging-only.

## Packaging tooling decisions

| Area | Decision | Rationale | Alternatives rejected |
|---|---|---|---|
| Container build | Dockerfile multi-stage, distroless final stage, non-root, read-only rootfs | Meets hardened runtime defaults and NFR3.2 without extra runtime dependencies | VM/serverless packaging; heavier distro images |
| SBOM | CycloneDX per Contract 28 | Matches confirmed Contract 28; tooling widely available and CI-friendly | SPDX (rejected in confirmed answer) |
| Signing/provenance | cosign-compatible signature + SLSA-style provenance attestation | Open-source, air-gap friendly; no vendor lock-in | GPG-only; proprietary signing service |
| Helm/manifests/OLM | Helm 3 chart + plain manifests + OLM bundle prerequisites | Satisfies FR1.2 install paths and GitOps compatibility | Custom installer binary; Helm-only |
| Air-gapped bundle | OCI bundle with images/charts/manifests/OLM prerequisites/vulnerability DBs/docs | Single importable artifact for offline install; matches NFR6.6 | Separate tarballs; cloud-hosted registry only |
| Versioning | Semantic version tags; digest pinning; no `latest`; committed lockfiles | Reproducible builds and upgrade path; no mutable tags | Date/manual tags; floating `latest` |
| Dependency updates | Renovate weekly, security immediate | Predictable updates and fast security response | Manual only; ad-hoc updates |
| License policy | Permissive allowlist gate; AGPL never packaged in operator image | OSS-first and legal safety for operator bundle; Grafana stays separate | Default-deny-all (breaks ecosystem); no gate |

## Out of scope for U15 packaging decisions
- Runtime clustering/HA, autoscaling, control-plane performance budgets (owned by U1/U3/U4 runtime units).
- Dashboards/alerting runtime (owned by U3/U8).
- Vulnerability analysis itself (owned by U6); U15 only ships DBs U6 consumes.
