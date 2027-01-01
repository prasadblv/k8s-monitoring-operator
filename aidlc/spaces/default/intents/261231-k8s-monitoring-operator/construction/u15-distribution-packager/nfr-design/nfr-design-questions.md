# NFR Design — Questions (u15-distribution-packager)

## Sources
- [security-requirements] NFR Requirements — security-requirements.md
- [tech-stack-decisions] NFR Requirements — tech-stack-decisions.md
- [contract-summary] Contract Design — contract-summary.md (Contract 28 U1→U15 build manifest)

## Confirmed context
- U15 is a packaging Unit (kind `packaging`): produces OCI images, Helm charts, plain manifests, CycloneDX SBOM, cosign-compatible signatures + SLSA provenance, OLM bundle prerequisites, air-gapped OCI bundle, license compatibility gate.
- Contract 28 already pins: CycloneDX SBOM, sha256 digests, no `latest`, provenance/sbomRef/signatureRef fields.
- U15 has no runtime component; produces build-time artifacts consumed by U1 and U15 itself.

---

## Q1. Security architecture for packaging pipeline

- **A.** Defense in depth: all packaging tooling self-hostable/open-source; CI supply-chain gates (secret scan, SAST, SCA, manifest/container scan, SBOM generation, image signing, provenance attestation, license gate) blocking Critical/High; SLSA-style provenance; license allowlist gate (permissive allowlist; AGPL never in operator image/binary); no cloud-managed service dependency.
- **B.** Require external signing service (e.g., cloud KMS/HSM) for signatures.
- **C.** Minimal gates: only basic SBOM and checksums.
- **X.** Other (please specify)

[Answer]: 1

## Q2. Air-gapped OCI bundle design

- **A.** Single OCI bundle containing: operator image(s), Helm chart, plain manifests, OLM bundle prerequisites, vulnerability DBs (scanner DBs for U6), docs; offline import test in CI; weekly security refresh / monthly otherwise; zero outbound network fetch during install/refresh.
- **B.** Separate bundles for images, charts, DBs; manual assembly required.
- **C.** No offline bundle for v1; online install only.
- **X.** Other (please specify)

[Answer]: 1

## Q3. Reproducible builds and versioning

- **A.** Semantic versioning tags; reproducible amd64/arm64 multi-arch builds; images pinned by digest, no `latest`; committed lockfiles; Renovate weekly security-immediate; base images pinned by digest; no `latest` tags in any artifact.
- **B.** Date-based tags; reproducible builds optional.
- **C.** Manual tags; no reproducibility target.
- **X.** Other (please specify)

[Answer]: 1

## Q4. Security hardening for artifacts

- **A.** Base images distroless/minimal, non-root, read-only root filesystem, dropped capabilities, seccomp/AppArmor; no privileged containers; generated manifests include securityContext defaults; SBOM/signing as in Contract 28.
- **B.** Base images only; no securityContext defaults.
- **C.** No hardening for v1.
- **X.** Other (please specify)

[Answer]: 1

## Q5. License compliance

- **A.** Permissive allowlist gate; AGPL components (e.g. Grafana) never in operator image; operator/CLI Apache-2.0; license scan + allowlist gate in CI; AGPL components kept separately deployed.
- **B.** No license gate for v1.
- **C.** Custom license gate with different allowlist.
- **X.** Other (please specify)

[Answer]: 1

---

## Consolidated Summary Confirmation
- Security architecture: defense in depth, self-hostable tooling, CI supply-chain gates blocking Critical/High, SLSA provenance, license allowlist, no cloud-managed services [Q1].
- Air-gapped OCI bundle: single bundle with operator images, Helm chart, manifests, OLM prerequisites, vulnerability DBs, docs; weekly security/monthly refresh; zero outbound fetch [Q2].
- Reproducible builds: semver tags, reproducible amd64/arm64, digest pinning, lockfiles, Renovate weekly/security-immediate [Q3].
- Security hardening: distroless/minimal, non-root, read-only rootfs, dropped caps, seccomp/AppArmor, securityContext defaults [Q4].
- License compliance: permissive allowlist, AGPL never in operator image, license scan + allowlist gate in CI [Q5].

- Looks correct
- Request changes

[Answer]: Looks correct
