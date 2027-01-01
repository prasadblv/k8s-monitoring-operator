# NFR Requirements — Security (u15-distribution-packager)

## Sources
- [requirements] Requirements Analysis — requirements.md (FR16, NFR3.4, NFR3.5, NFR10.1)
- [contract-summary] Contract Design — contract-summary.md (Contract 28 U1→U15 build manifest)
- functional-spec — not produced for this packaging Unit (kind `packaging` has no runtime functional-design artifacts); packaging security requirements derive from `requirements` and `contract-summary`
- rules — not produced for this packaging Unit (runtime business rules are owned by runtime Units); packaging security requirements derive from `requirements` and `contract-summary`

## Packaging security requirements

| ID | Requirement | Target / behaviour | Verification | Source |
|---|---|---|---|---|
| NFR3.4-P1 | Supply-chain artifacts for released operator bundle | Release produces CycloneDX SBOM, cosign-compatible signature, provenance attestation, checksums, and OCI bundle; SBOM/signature references recorded in build manifest (Contract 28 `sbomRef`/`signatureRef`) | Release job checks artifact presence/validity; signature verifies against public key; manifest refs resolve | NFR3.4, NFR10.1 |
| NFR3.4-P2 | CI security gates for packaging pipeline | Secret scanning, SCA scan of build tooling, image scan, manifest/OLM validation, SBOM/license/signature checks; Critical/High block release; exceptions justification + owner + expiry | CI gate tests with seeded findings; release blocked without required gates | NFR3.4 |
| NFR3.5-P1 | Vulnerability response for packaged artifacts | `SECURITY.md` with private disclosure; Critical/High patched ≤7 days, others ≤30 days; scanner DBs refreshed weekly | Release notes and scanner DB refresh test; exception process documented | NFR3.5 |
| NFR6.6-P1 | Air-gapped/offline packaging | OCI bundle includes operator image(s), Helm chart, plain manifests, OLM prerequisites, vulnerability DBs, docs; no outbound fetch during offline install; weekly security/monthly refresh schedule; offline import test in CI | Bundle content check; network-blocked install test; refresh test | NFR6.6, FR16.2 |
| NFR10.1-P1 | OSS-first packaging, no commercial/cloud dependency | All packaging tooling self-hostable/open source; license allowlist gate; AGPL components (e.g. Grafana) never packaged into operator image/binary | License scan + allowlist gate in CI; dependency audit | NFR10.1, C-10 |
| NFR3.2-P1 | Hardened runtime defaults for packaged workloads | Base images minimal/distroless, non-root, read-only root filesystem, dropped capabilities, no privileged exec; generated manifests include securityContext defaults | Image/container config test; manifest policy check | NFR3.2 |
| NFR3.1-P1 | Fail-closed supply-chain compatibility with U1 gate | Bundle carries scanner DBs U6 needs; if scanner DB missing/unavailable, U1/U6 fail closed; packaging artifacts must not weaken fail-closed behavior | Bundle contains DB; U6 integration checks (deferred to U6/U15 integration) | NFR3.1, FR8.x |
