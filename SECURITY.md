# Security Policy

The Monitoring Platform operator, CLI, and distribution artifacts are licensed
Apache-2.0. We welcome reports of vulnerabilities in the operator, packaging
tooling, CI pipeline, and release artifacts.

## Supported versions

Security fixes are provided for the latest released minor version on the
current release line. Pre-release (`-alpha`) versions receive fixes on a
best-effort basis until the first GA release.

## Private disclosure channel

Please report vulnerabilities **privately** and do not open a public issue:

- Email: `security@monitoring.platform.io` (PGP-encrypted mail welcome; request
  the release security key through the same address or the private advisory
  channel).
- Or open a **private security advisory** in the project's self-hosted issue
  tracker.

Include a description of the issue, affected version/tag, reproduction steps
or proof of concept, and any suggested mitigation. Please do not include
production credentials or customer data.

## Acknowledgement and triage

- We acknowledge receipt within **2 business days**.
- We triage severity within **5 business days** and share a remediation plan
  for confirmed issues.
- We coordinate disclosure with the reporter; public disclosure is agreed
  before publishing an advisory.

## Patch-response targets

| Severity | Patch target |
|---|---|
| Critical / High | within **7 days** of confirmation |
| Medium / Low / Other | within **30 days** of confirmation |

Scanner vulnerability databases shipped in the air-gapped bundle are refreshed
weekly for security updates (monthly for general refresh) by the U15 Release
owned scheduled workflow; see `docs/air-gapped-refresh.md`.

## Exception process

Any deviation from the patch targets requires a documented exception with
justification, an accountable owner, and an expiry date. Exceptions are
recorded in the release readiness evidence, reviewed by the Security Lead, and
automatically expire; expired exceptions fail the release gate. Critical/High
findings in shipped artifacts block release unless an explicit, unexpired,
owner-approved exception is recorded. AGPL components such as Grafana are
deployed only as separate services and are never linked into the operator
binary or operator image.

## Packaging and supply-chain verification

Release artifacts include CycloneDX SBOMs, cosign-compatible signatures,
SLSA-style provenance and sha256 checksums verified against the pre-pinned
trust anchor in `release-policy/trusted-signers.yaml`. Signing keys are never
stored in the repository; rotation requires dual approval as documented in
`docs/trust-anchor-key-rotation.md`.
