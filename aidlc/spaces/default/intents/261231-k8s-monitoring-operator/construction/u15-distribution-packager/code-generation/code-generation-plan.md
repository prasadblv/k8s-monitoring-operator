# Code Generation Plan — u15-distribution-packager

## Summary
Implements the distribution packaging Unit **U15 DistributionPackager**: reproducible multi-arch build scripts, CycloneDX SBOM + signature/provenance + checksum generation, Contract 28 release manifest composition (U15 final writer), OLM bundle/CSV validation & scorecard hooks, air-gapped OCI bundle assembler/include-list (images, charts, manifests, OLM prerequisites, vulnerability DBs, docs), scheduled refresh script, license/allowlist gate, trusted-signers trust-anchor verification, CI workflow templates, hardened manifest checks, and executable packaging tests. Work stays under `platform/distribution/`, `config/build/`, `config/olm/`, `config/helm/`, `docs/`, and root packaging scripts/Makefile targets.

## Traceability
- US11.1 / AC11.1.1–AC11.1.3: license allowlist gate, Apache-2.0/AGPL separation (no AGPL in operator image), CI exceptions with owner+expiry.
- US11.2 / AC11.2.1–AC11.2.3: reproducible release artifacts (OCI images, Helm chart, manifests, SBOM, signatures/provenance), air-gapped OCI bundle with offline mirrors & zero outbound fetch, refresh schedule.
- US1.1 / AC1.1.1–AC1.1.4: air-gapped install artifacts (offline OCI bundle, Helm/manifests/OLM), GitOps-compatible packaging, digest pinning/no `latest`.
- US1.4 / AC1.4.1–AC1.4.4: upgrade fixtures/bundles & previous-version packaging prerequisites.
- Contract 28: operator-image refs (repository, digest, version, sbomRef, signatureRef), CRDs, RBAC, webhook-manifests, OLM bundle, license, compatibility; U15 builds image & writes final release manifest from U1 inputs.
- NFR3.4/NFR3.5/NFR10.1/NFR6.6/NFR3.2/NFR3.1/NFR6.3: SBOM CycloneDX, signatures/provenance, CI supply-chain gates, CVE/SECURITY.md checks, OSS-first/license gate, offline bundle, vuln-db handoff layout (pending shared contract), hardened artifacts, multi-arch amd64/arm64.

## Implementation steps (checkboxes)

### Tooling and scripts
- [x] **Step 1 — Packaging toolchain scaffold:** create `platform/distribution/` workspace (Go or shell tooling as appropriate), root `Makefile` targets (`package`, `package-sbom`, `package-sign`, `package-bundle`, `package-verify`, `package-test`, `package-refresh`, `package-release-manifest`), pinned tool versions file, `release-policy/trusted-signers.yaml` trust-anchor file (tag-signing + artifact-signing key IDs/fingerprints), `docs/air-gapped-refresh.md`, `docs/release-runbook.md`, `SECURITY.md` link/reference (root `SECURITY.md` if absent) including disclosure channel and Critical/High ≤7d, others ≤30d targets.
- [x] **Step 2 — SBOM generation (CycloneDX):** `scripts/sbom.sh`/Go command generates CycloneDX SBOM for operator images/charts/manifests; attaches to release image; writes `sbomRef`; verifies CycloneDX format and schema. Includes per-platform digests and operator image index digest.
- [x] **Step 3 — Signing, provenance, checksums, trust anchor:** `scripts/sign.sh` produces cosign-compatible signature/attestation bound to OCI image index digest and sha256 checksums; `scripts/verify-signature.sh` verifies using pre-pinned `release-policy/trusted-signers.yaml` key IDs only (never bundle-supplied keys); key rotation dual-approval path documented; `scripts/tag-verify.sh` enforces signed annotated semver tag (`vMAJOR.MINOR.PATCH`) accepted by trusted tag-signer key, protected tag rule/CI enforcement, rejects unsigned/mismatched tags.
- [x] **Step 4 — Release manifest composer (Contract 28):** `scripts/compose-release-manifest.sh` implements two-phase handoff: validates U1 build-inputs (`version`, `commit`, CRD/RBAC/webhook manifest digests), verifies built image version/digest/tag match, writes final manifest fields (repository, image index digest, version, sbomRef, signatureRef, crdManifestsRef, rbacManifestsRef, webhookManifestsRef, olmBundleRef, license, compatibility) — U15 single final writer.
- [x] **Step 5 — Offline OCI bundle assembler:** `scripts/bundle.sh` builds single OCI bundle layout `images/` (digest-pinned release-scope platform images incl. operator/CLI/stack/scanner), `charts/` (Helm chart OCI artifacts), `manifests/` (CRDs/RBAC/webhook/operator), `olm/` (prerequisites/CSV/bundle), `vuln-db/` (`index.json` + `trivy/` + `grype/` metadata per security-design PSD-3), `docs/` (runbooks, release notes, SBOM/signatures/checksums); `scripts/bundle-import.sh`/test verifies offline import with network blocked and zero external fetch.
- [x] **Step 6 — Vulnerability DB handling and refresh:** `scripts/fetch-vuln-db.sh` pulls pinned scanner DB artifacts from configured mirror, validates checksums/index schema (`schemaVersion`, scanner, dbType, dbVersion, publishedAt, files[] path/sha256/sizeBytes/formatVersion), emits/updates `vuln-db/index.json`; `scripts/refresh-bundle.sh` implements scheduled weekly security/monthly general refresh: fetch DBs, validate, rebuild bundle, re-sign, update bundle index; refuses missing/invalid DB; note open U15→U6 contract gap (SCANNER_DB_DIR default `/var/lib/monitoring-operator/vuln-db`) until Contract Design addendum.
- [x] **Step 7 — OLM bundle/CSV validation & scorecard pre-publish:** `scripts/olm-validate.sh` validates CSV/CRD/bundle structure and runs OLM scorecard (`operator-sdk scorecard` when available) before artifact publish; fails on errors; integrates into release gate stage list and PR checks.
- [x] **Step 8 — License compliance gate:** `scripts/license-gate.sh` scans dependency licenses/image contents/SBOM against permissive allowlist; blocks AGPL/disallowed in operator image/binary; enforces exception file (`config/license-exceptions.yaml`) justification+owner+expiry with expiry check.
- [x] **Step 9 — Hardening and manifest assertions:** ensure generated manifests/Helm chart values include securityContext defaults (runAsNonRoot, readOnlyRootFilesystem, allowPrivilegeEscalation false, drop ALL, seccomp/AppArmor RuntimeDefault), no privileged containers, no `latest` tags, images digest-pinned; `scripts/check-hardening.sh` + tests assert; `scripts/check-no-latest.sh`.
- [x] **Step 10 — CI workflows / automation templates:** add self-hosted CI workflow definitions/scripts (self-managed GitLab CI or Gitea Actions compatible) for PR validation stages (secret scan, lint, SAST/SCA, unit/contract, license, image scan, OLM validation, SBOM/sign, air-gap/offline validation, docs/SECURITY.md check, CVE patch-response check) and release pipeline on signed semver tags (tag verify → build multi-arch amd64/arm64 → SBOM/sign/provenance → gates → publish artifacts/charts as OCI → bundle assembly → post-release verification). Include scheduled refresh workflow (weekly security/monthly general) with owner U15 Release; release readiness/rollback scripts.

### Tests
- [x] **Step 11 — Unit tests:** tests for SBOM format/fields (CycloneDX, per-platform digests, index binding), signature verification accept/reject wrong key/tampered bundle, tag verification signed/unsigned/mismatch, release manifest composition happy/missing U1 input/wrong digest/missing sbomRef, bundle layout/checksum completeness, vuln-db index validation/freshness/fail-closed missing DB, refresh script idempotency/atomic update, OLM validation fail paths, license allowlist/AGPL-in-image/expired exception, hardening assertions/no-latest, resource/retention assumptions documented. Use Go tests or shell tests with fixtures; no vacuous tests; cover happy + ≥2 error/edge per component.
- [x] **Step 12 — Integration/E2E packaging tests:** network-blocked bundle import test (kind/air-gapped fixture), offline refresh path, missing/invalid vuln-db rejection, signature/checksum verification failure rejection, multi-arch amd64/arm64 manifest assertions (or build dry-run when cross-build unavailable), release pipeline dry-run with seeded gate failures (license/secret/image/OLM/SBOM) proving release blocks; previous-minor upgrade bundle fixture support.
- [x] **Step 13 — Docs and traceability:** update `docs/` with release/refresh/air-gap/trust-anchor/key-rotation runbooks, Contract 28 handoff/two-phase ownership note, U15→U6 contract gap note; `docs/traceability.json` mapping AC11.1.x/AC11.2.x/AC1.1.x/AC1.4.x/NFR IDs to files/tests; `code-summary.md` in stage record.

## Verification
- Packaging tests/lint/script syntax checks runnable locally; bundle integrity/offline tests documented; CI pipeline templates validated with `actionlint`/YAML lint where applicable; no network access required for offline tests.

## Testing Contract

```json
{
  "version": 1,
  "methodology": "custom",
  "source": "team",
  "ordering": "Write BDD scenarios before implementing user-facing and security-gate behaviour, and write unit tests after implementing each testable layer.",
  "scope": "enterprise",
  "test_strategy": "comprehensive",
  "project_type": "greenfield",
  "applicable_notes": [
    {
      "layer": "org",
      "text": "We treat tests as a first-class deliverable in every Bolt. The specific\nmethodology (TDD, BDD, ATDD, or classic test-after) is affirmed at\npractices-discovery and recorded in `team.md` under this heading with explicit\n`Methodology` and `Ordering` fields; Code Generation resolves those fields\nindependently from coverage, tooling, and scope notes.\n\nWhen no posture has been affirmed, our default per scope is:\n- **Methodology**: test-after\n- **Ordering**: implement each applicable testable layer, then write and run\n  that layer's tests.\n- `mvp`, `enterprise`, `feature`, `infra` add an 80% line-coverage\n  floor and CI execution before merge.\n- `bugfix`, `security-patch` add a targeted regression for the specific\n  bug/vulnerability and require the existing suite to remain green.\n- `express` uses the Minimal strategy: requirement-driven unit tests (one per\n  requirement, with a happy-path floor per component); existing tests remain\n  green.\n- `poc`, `refactor`, `workshop`, `classic` add no extra new-test floor and require the\n  existing suite to remain green.\n\nThe active `Test Strategy` still applies in every scope and determines test\nvolume/types. Scope floors are additive; they never reduce or replace the\nselected strategy.\n\nBuild and Test verifies defined coverage floors and affirmed quality targets;\nthey may not be weakened to make a step pass.\n\nAffirm a stricter posture in `team.md` if the team commits to one."
    },
    {
      "layer": "team",
      "text": "We treat tests as a first-class deliverable in every Bolt.\n\n- **Methodology**: custom\n- **Methodology evidence**: confirmed at the team interview — behavioral (BDD) scenarios are authored before implementation for user-facing and security-gate behaviour, while unit tests are written after implementation for each layer.\n- **Ordering**: Write BDD scenarios before implementing user-facing and security-gate behaviour, and write unit tests after implementing each testable layer.\n- **Coverage floor**: 80% line-coverage floor with CI execution before merge; coverage must not decrease on a PR. Measured with Go native coverage (`go test -covermode=atomic -coverprofile`, applied per module); generated code (`zz_generated.*`, generated CRD/RBAC/webhook manifests) is excluded from the denominator and lint; `go test -race` runs in CI for controller/concurrency code.\n- **Test strategy**: the active `Comprehensive` Test Strategy governs test volume and types; the 80% floor is additive and is never weakened to make a step pass.\n- **Operator test ladder**: Go table-driven unit tests (`t.Run` subtests, mocked Kubernetes clients); envtest controller/webhook integration tests (reconcile loops, finalizers, CRD schema/conversion, RBAC matrix, tenant isolation, admission negative paths); CRD/API contract tests (version conversion round-trip, OLM bundle/CSV validation, dashboard/CLI shared API, OTel collector compatibility); kind/k3d end-to-end tests covering the MVP exit criteria and the upgrade path from the previous minor CRD version; tenant-isolation security tests; performance/NFR tests (reconcile latency, admission webhook P99, ingestion throughput, soak) traced to the intent's success metrics.\n- **Test practice**: co-located `*_test.go` files, table-driven cases with names describing the behaviour asserted; CR-spec builders/factories and golden manifests plus upgrade fixtures from the previous minor version; each test owns its data; no vacuous tests; every defect gets a reproducing regression test before its fix; flaky tests are tracked and quarantined or fixed within one sprint; JUnit XML and coverage reports are retained as CI artifacts.\n- **CI quality gates**: PR gate (blocking) — unit + envtest integration green, linter clean, `go test -race`, coverage floor met and not decreased, `govulncheck`, security scans no Critical/High. Post-merge to `master` — integration + contract tests pass, performance baseline not regressed beyond 10%. Release readiness — e2e on Kind/staging including the MVP exit criteria and upgrade-path test, OLM bundle validation + scorecard, no open P0/P1 defects, air-gapped install verified."
    }
  ],
  "obligations": {
    "strategy": "comprehensive",
    "strategy_volume": [
      "Ten to fifteen tests per component.",
      "Unit, integration, and E2E tests.",
      "Add performance and security tests when NFRs demand them."
    ],
    "scope_floor": [
      "Meet an 80% line-coverage floor.",
      "Run the selected tests in CI before merge."
    ],
    "combination_rule": "Apply every selected-strategy obligation and every scope-floor obligation; neither replaces the other, and a targeted scope regression may add the narrowest necessary test type beyond the strategy default."
  },
  "plan_profile": {
    "methodology": "custom",
    "runner_step": "Bootstrap the minimal test runner/configuration and record the exact unit-scoped command.",
    "runner_ready_before_first_test": true,
    "testable_layers": [
      "Data model / database behavior",
      "Repository / data access",
      "Business logic",
      "API / endpoint",
      "Frontend behavior"
    ],
    "steps": [
      "Project structure and production configuration skeleton.",
      "Bootstrap the minimal test runner/configuration and record the exact unit-scoped command.",
      "Custom ordering - Write BDD scenarios before implementing user-facing and security-gate behaviour, and write unit tests after implementing each testable layer.",
      "Implementation and tests - preserve that exact ordering; do not convert it to layer-local TDD.",
      "Environment/build configuration.",
      "Documentation and traceability."
    ]
  },
  "input_sha256": "sha256:36f2cc41e14fc0fc4842d87f8e23201433db969a511e9bae3791da5deafbbb48",
  "contract_sha256": "sha256:a26171a2022da1168af6edda983c0593408dcd73a1068460cd2f613c21c4c62a"
}
```
