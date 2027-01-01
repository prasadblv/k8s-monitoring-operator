# NFR Design — Security Design (u15-distribution-packager)

## Sources
- [security-requirements] NFR Requirements — security-requirements.md (NFR3.4-P1/P2, NFR3.5-P1, NFR6.6-P1, NFR10.1-P1, NFR3.2-P1, NFR3.1-P1)
- [tech-stack-decisions] NFR Requirements — tech-stack-decisions.md
- [contract-summary] Contract Design — contract-summary.md (Contract 28 U1→U15 build manifest)
- performance-requirements, scalability-requirements, reliability-requirements, observability-requirements — not produced for this packaging Unit (kind `packaging`); runtime NFR documents are owned by runtime Units
- functional-spec — not produced for this packaging Unit (kind `packaging`); runtime functional rules are owned by runtime Units
- rules — not produced for this packaging Unit; packaging security design derives from `security-requirements` + `contract-summary`

## Packaging security architecture

### PSD-1 — Defense in depth with self-hostable, OSS-first tooling
- All packaging/signing/scanner tooling is open-source and self-hostable for air-gapped CI runners; no cloud-managed service or proprietary signing service dependency (Q1). Tooling is pinned by digest/version; Renovate weekly (security updates immediate).
- **Pipeline gates (blocking on Critical/High):**
  1. Secret scan (pre-commit + CI) over repo, manifests, generated files; any secret finding blocks.
  2. SAST + SCA (`gosec`, `govulncheck`, dependency manifest audit); build tooling dependencies scanned too.
  3. Kubernetes manifest / Helm / OLM validation (`yamllint`, `helm lint`, `kubeconform`, `kube-linter`, `actionlint`, `hadolint`, OLM CSV/bundle validation).
  4. Container image scan (working tree artifacts + base images) with Critical/High blocking.
  5. SBOM generation (CycloneDX per Contract 28), image signing (cosign-compatible), provenance attestation (SLSA-style) and checksums; missing/invalid SBOM/signature blocks release.
  6. License compatibility gate: permissive allowlist; AGPL components such as Grafana never in operator image/binary; exceptions require justification + owner + expiry and auto-expire.
- Exception records live in repo (e.g., `config/license-exceptions.yaml`); expired exceptions fail CI.
- **Vulnerability disclosure and CVE response design:** repository-root `SECURITY.md` owned by Security Lead defines the private disclosure channel (email/security advisory contact, no public issue requirement) with acknowledgement and triage expectations; Critical/High findings are patched within **7 days**, Medium/Low/other within **30 days** (NFR3.5, team practices), tracked in the security issue tracker/release readiness checklist, with documented exception approval. CI/release process enforces patch-response tracking for open Critical/High findings before release and surfaces overdue items; Renovate runs weekly with security updates immediate.

### PSD-2 — SBOM, signing, provenance, and build manifest (Contract 28)
- Every release produces CycloneDX SBOM (`sbom.json`), image signature (`*.sig`/attestation) keyed to the **multi-arch OCI image index digest**, provenance attestation (builder identity, source commit, inputs, reproducible build flags), and sha256 checksums for all artifacts.
- **Multi-arch digest binding:** Contract 28 `digest` is the OCI image index (multi-arch manifest list) digest for `linux/amd64` + `linux/arm64`; `version` is the semver tag without leading `v` (e.g., tag `v1.2.3` → version `1.2.3`); `sbomRef`, `signatureRef`, signature attestations, and `repository:tag@digest` references bind to that index digest; per-platform image digests are recorded inside the SBOM and provenance attestation. Verification validates the index digest, its per-platform entries, and that signatures cover the index digest.
- Build manifest (`config/build/manifest-refs.yaml` pattern from U1 Contract 28) records: operator image repository, index digest, version, `sbomRef`, `signatureRef`, generated CRD/RBAC/webhook manifest refs, OLM bundle ref, license metadata. U1 supplies operator image refs and manifests; U15 supplies SBOM/signature/OLM/bundle refs (Contract 28 distinction).
- **Signing key handling and trust anchor:** signing private key stays in CI secret/KMS/HSM or offline key store, never in repo; verification uses a **pre-pinned trust root** independent of the artifact bundle — key IDs/fingerprints are committed to the repo release policy (`release-policy/trusted-signers.yaml`) in a separately reviewed PR and baked into verification tooling; the bundle carries signatures/attestations/SBOM but never the sole verification key. Key rotation requires dual approval: new key record added to trusted-signers plus rotation signed by the previously trusted key (or both keys listed during overlap); unknown key IDs fail verification. No `latest` tags; images pinned by digest.

### PSD-3 — Air-gapped OCI bundle
- Single OCI bundle layout (per Q2):
  - `images/` — operator image(s) pinned by digest, plus platform stack images needed by the release (Grafana/Prometheus/Loki/Tempo, OTel Collector, scanner image, CLI, etc. as release scope defines; FR16.2 full platform set).
  - `charts/` — Helm chart(s) with pinned dependency versions.
  - `manifests/` — plain Kubernetes manifests (CRDs/RBAC/webhook/operator deployment) and OLM prerequisites/CSV.
  - `vuln-db/` — scanner vulnerability databases for U6 (fail-closed admission depends on them). **U15→U6 handoff design (no existing contract pins this; open contract gap to be added to Contract Design before cross-unit integration):**
    - Layout: `vuln-db/index.json` plus per-scanner subdirectories `vuln-db/trivy/` (`trivy.db`, `metadata.json`) and `vuln-db/grype/` (`vulnerability.db`, `metadata.json`) for the pluggable scanner adapters U6 supports.
    - `index.json` fields: `schemaVersion`, `scanner` (`trivy|grype`), `dbType`, `dbVersion`, `publishedAt` (RFC3339), `files[]` with `path`, `sha256`, `sizeBytes`, `formatVersion`; signed by release signature and covered by bundle checksums.
    - Consumption path: U6 reads the mounted bundle/volume at configurable `SCANNER_DB_DIR` (default `/var/lib/monitoring-operator/vuln-db`) or its configured offline mirror path; U6 validates `index.json` schema, file checksums, and freshness, selects newest compatible `dbVersion`/`schemaVersion`, and fails closed (deny admission) if the DB is missing, checksum-invalid, incompatible, or stale beyond policy. Refresh replaces versioned DB files + index atomically; U6 revalidates on refresh and reports condition/metrics. No admission decision proceeds on unvalidated DB state (BR4.3/FR8.6).
  - `docs/` — install/upgrade/air-gap runbooks, RBAC matrix, release notes, SBOM/signatures/checksums.
- Refresh schedule: weekly for security/DB updates; monthly otherwise. Bundle assembly and import are offline: zero outbound network fetches during install/refresh (CI test with network blocked). Bundle index records artifact digests, SBOM/signature refs, vulnerability DB snapshot date/version.
- Bundle refresh validation verifies checksums/signatures and refuses missing artifacts; no silent fallback to internet.

### PSD-4 — Reproducible, hardened build artifacts
- Multi-stage Dockerfiles with distroless/minimal final image, non-root fixed UID, read-only root filesystem (filesystem writes not required at runtime), dropped capabilities, seccomp/AppArmor RuntimeDefault, no privileged containers, no `latest` base image tags (base pinned by digest).
- **Architecture targets and version tags:** multi-arch builds explicitly target `linux/amd64` and `linux/arm64`, published as one OCI image index; semver tags are `vMAJOR.MINOR.PATCH` (immutable signed tags), and Contract 28 `version` derives as the semver string without leading `v` (`v1.2.3` → `1.2.3`), matching Contract 28 `version` field and upgrade policy.
- Generated manifests carry `securityContext` defaults (runAsNonRoot, readOnlyRootFilesystem, allowPrivilegeEscalation false, capabilities.drop ALL, seccompProfile/AppArmor RuntimeDefault) and non-root ServiceAccounts; manifest policy tests assert these fields.
- Reproducible builds: `-trimpath`, pinned toolchain per go.mod, committed lockfiles, source provenance attestation; build inputs locked and reproducible on CI.

### PSD-5 — License compliance and AGPL separation
- Repository license: operator/CLI Apache-2.0; third-party dependencies must pass permissive allowlist.
- AGPL boundary: Grafana (AGPLv3) is deployed only as a separate service/deployment; packaging never copies AGPL code/binaries into operator/CLI images. License gate checks image contents/SBOM for AGPL/disallowed licenses and fails build; CI license scan + allowlist gate (Q5).
- Exceptions require checked-in justification, owner, expiry; audit trail in CI artifacts.
- License/supply-chain metadata included in SBOM, build manifest, and release notes.

### PSD-6 — Threat considerations (packaging pipeline)
- **Tampering:** artifacts signed and digest-pinned; reproducible builds; checksums verified on bundle import; provenance attestation ties artifact to committed source/CI run; verification trusts only out-of-band pinned signer key IDs/fingerprints (`release-policy/trusted-signers.yaml`), never a key shipped inside the same bundle being verified.
- **Supply-chain compromise:** pinned tools/base images/dependencies; lockfiles; SCA/govulncheck; secret scanning; OSS self-hostable tooling; no external signing service.
- **Information disclosure:** signing keys in KMS/Vault/CI secret store; no credentials in repo/SBOM/logs; public keys only in release artifacts.
- **Denial of service/availability:** offline bundle self-contained; refresh schedule/retry documented; no external dependency at deploy time.
- **Elevation of privilege:** image hardening (non-root/read-only/drop caps/seccomp/AppArmor); no privileged containers in packaged manifests (eBPF privileged workload owned by U11 if separately scoped).
- **Fail-closed compatibility:** bundle always includes scanner DBs U6 needs; bundle validation fails if DB missing so admission fail-closed posture is not weakened (NFR3.1-P1).

### PSD-7 — Logical components and verification
- Logical components (packaging pipeline, not runtime): Artifact Builder (multi-arch images, charts, manifests, OLM bundle), SBOM Generator (CycloneDX), Signer/Provenance Attestor, Bundle Assembler/Packager (offline OCI bundle + vuln DB mirror), License Gate, Release Publisher/Index.
- Verification matrix:
  - Unit/tool tests for SBOM presence/format (CycloneDX), signature verification, checksum, license gate allow/deny, manifest securityContext assertions, bundle index completeness.
  - CI integration tests for offline bundle import with network blocked, refresh path, and missing-vuln-DB rejection.
  - Release gate checks Critical/High findings zero; SBOM/signature/manifest-ref consistency with Contract 28; no `latest` tags; reproducible build check where tooling supports.
