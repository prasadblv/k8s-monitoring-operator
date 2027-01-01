# Infrastructure Design — Monitoring Design (u15-distribution-packager)

## Sources
- [security-design] NFR Design — security-design.md (PSD-1–PSD-7)
- [components] Domain Design — components.md
- [contract-summary] Contract Design — contract-summary.md (Contract 28)
- performance-design, scalability-design, reliability-design, observability-design, logical-components, functional-spec — not produced for this packaging Unit (kind `packaging`)

## Metrics & KPIs

| Metric | Source | Threshold | Why it matters |
|---|---|---|---|
| `packaging_build_success_ratio` | CI pipeline | <95% over 7 days warning | Build reliability / release readiness |
| `packaging_build_duration_seconds` | CI pipeline | >30% over baseline warning | Pipeline efficiency |
| `packaging_sbom_generation_total{result}` | SBOM generator | any failure critical | CycloneDX SBOM required per Contract 28 |
| `packaging_signature_verify_total{result}` | Signature verifier | any failure critical | Trust anchor verification must pass |
| `packaging_license_gate_findings_total{severity}` | License gate | Critical/High >0 blocking | License/AGPL compliance |
| `packaging_vuln_db_age_seconds` | Bundle/DB metadata | >7 days warning (weekly schedule) | Scanner DB freshness for U6 fail-closed |
| `packaging_bundle_import_total{result}` | Offline bundle import test | any failure critical | Air-gapped install readiness |
| `packaging_artifacts_published_total{type}` | Release publisher | 0 for expected artifacts = failure | Release completeness |
| `packaging_multiarch_platforms_total` | Build output | <2 (amd64/arm64) warning | Multi-arch requirement |
| `packaging_no_latest_tag_violations` | Manifest/image check | >0 blocking | No `latest` tags policy |
| `packaging_reproducible_build_match` | Repro check | mismatch warning/critical | Reproducibility target |

## Alerts

| Alert | Condition | Severity | Routes to |
|---|---|---|---|
| ReleaseGateFailed | any blocking gate (secret/SAST/SCA/image/manifest/license/SBOM/signature) fails | Critical | Release manager + Security Lead |
| BundleImportFailed | offline bundle import/refresh test fails | Critical | Release manager + Platform |
| VulnDbStale | vuln DB age >7 days or refresh failed | Warning | Security Lead + Platform |
| SignatureVerificationFailed | any artifact/signature verification fails | Critical | Security Lead |
| LicenseViolation | Critical/High license/AGPL finding | Critical | Security Lead |
| ReleaseArtifactMissing | expected SBOM/signature/chart/manifest/bundle missing | Critical | Release manager |
| SBOMGenerationFailed | SBOM generation/format failure | Critical | Release manager + Security Lead |

## SLIs / SLOs

| SLI | SLO target | Measurement window |
|---|---|---|
| Release pipeline success rate (valid release build passes all gates) | ≥95% first-attempt success for signed release tags | 30-day rolling |
| Blocking supply-chain gate integrity | 100% of releases have SBOM + signature + provenance + license gate + vulnerability DB snapshot | Per release |
| Air-gapped bundle import readiness | 100% of bundles pass network-blocked import & checksum/signature verification | Per release |
| Vulnerability DB freshness | ≤7 days old for security refresh; monthly otherwise | Continuous metadata check |
| Signature trust verification | 100% artifacts verified against pinned trusted-signers root | Per release |

## Logs & Tracing
- **Logging:** structured JSON logs for CI/packaging jobs (job id, release tag, artifact name/digest, step, outcome, duration); no secrets/signing private keys in logs; pipeline logs retained as CI artifacts per retention policy.
- **Tracing:** CI/pipeline traces optional via OpenTelemetry exporter to self-hosted collector when configured; build metadata (commit, tag, run id, artifact digest, SBOM/signature refs) recorded in release manifest as provenance; no outbound tracing in air-gapped CI (local collector or off).
- **Events/metadata:** release metadata records artifact digests, vulnerability DB snapshot date, SBOM/signature refs, license gate result, and bundle index.
- **Dashboards:** CI/release status dashboard showing pipeline gates, artifact list, SBOM/signature coverage, vulnerability DB age, bundle import result, license exceptions/expiry; exporter/metrics owned by CI system or lightweight job metrics file.
