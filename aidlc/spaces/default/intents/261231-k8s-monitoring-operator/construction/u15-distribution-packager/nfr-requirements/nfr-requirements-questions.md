# NFR Requirements — Questions (u15-distribution-packager)

## Sources
- [requirements] Requirements Analysis — requirements.md (FR16, NFR3.4/NFR3.5, NFR6.5/NFR6.6, NFR10.1)
- [contract-summary] Contract Design — contract-summary.md (Contract 28 U1→U15 build manifest)

## Confirmed context
- U15 DistributionPackager is packaging kind: produces OCI images, Helm charts, plain manifests, SBOM, signatures/provenance, OLM bundle, air-gapped OCI bundle, license compatibility gate.
- Contract 28 already pins CycloneDX SBOM, sha256 digests, no `latest`, provenance/sbomRef/signatureRef fields.

---

## Q1. Packaging artifacts and SBOM/signing standard
- **A.** CycloneDX SBOM per Contract 28; cosign-compatible signatures + SLSA-style provenance; SBOM/signature references recorded in build manifest
- **B.** SPDX SBOM instead of CycloneDX; same signing approach
- **C.** No SBOM/signature for v1 (defer to later)
- **X.** Other (please specify)

[Answer]: 1

## Q2. Air-gapped OCI bundle scope and refresh
- **A.** Bundle includes operator image(s), Helm chart, plain manifests, OLM prerequisites, vulnerability DBs (scanner DBs), and docs; refresh schedule weekly for security updates, monthly otherwise; offline import test in CI
- **B.** Bundle only images/charts/manifests; no vulnerability DBs
- **C.** Bundle is doc-only placeholder for v1
- **X.** Other (please specify)

[Answer]: 1

## Q3. Release/versioning and reproducible builds
- **A.** Semantic versioning tags; reproducible multi-arch (amd64/arm64) builds; image digests pinned, no `latest`; lockfiles committed; Renovate weekly security-immediate; license gate blocks disallowed/AGPL
- **B.** Date-based tags; no strict reproducibility
- **C.** Manual tags; no reproducibility target
- **X.** Other (please specify)

[Answer]: 1

---

## Consolidated Summary Confirmation
- Packaging artifacts/SBOM/signing: CycloneDX SBOM per Contract 28; cosign-compatible signatures + SLSA-style provenance; SBOM/signature references recorded in build manifest [Q1].
- Air-gapped bundle: includes operator image(s), Helm chart, plain manifests, OLM prerequisites, vulnerability DBs, docs; weekly security refresh / monthly otherwise; offline import test in CI [Q2].
- Release/versioning: semantic versioning tags; reproducible amd64/arm64 builds; digest pinning, no `latest`; committed lockfiles; Renovate weekly security-immediate; license gate blocks disallowed/AGPL [Q3].

- Looks correct
- Request changes

[Answer]: Looks correct
