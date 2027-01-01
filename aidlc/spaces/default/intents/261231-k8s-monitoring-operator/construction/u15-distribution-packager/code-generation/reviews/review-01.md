## Review

**Verdict:** NOT-READY
**Reviewer:** aidlc-architecture-reviewer-agent
**Date:** 2027-01-01
**Iteration:** 1
**Verdict Dictated:** no

### Findings

| ID | Severity | Location | Finding | Required action | Status |
|---|---|---|---|---|---|
| R-01 | Major | .gitea/workflows/scheduled-refresh.yml > jobs security-refresh and general-refresh run steps | Both refresh jobs call `refresh-bundle.sh --bundle "${BUNDLE_DIR}"`, but `BUNDLE_DIR` is never defined in the workflow, never read from repository variables (unlike release.yml, which uses `${{ vars.VULN_DB_MIRROR }}`), has no default, and is not documented anywhere. On a Gitea runner the variable expands to empty and the command fails with `error: --bundle, --mirror, --schedule, --key-file and --key-id are required` (reproduced with the built binary), so the weekly security and monthly general refresh pipelines fail on every scheduled run and the documented refresh schedule never executes. | Bind the bundle directory (and the mirror) from repository variables or a workflow `env:` block with a documented default, mirroring the `vars.*` pattern in release.yml, and prove the scheduled workflow resolves its inputs in the dry-run test. | New |
| R-02 | Major | platform/distribution/internal/gates/gates.go > RunImageScanReport (used by `distctl image-scan --report` and `distctl gates run --scan-report`) | The image-scan gate only checks that the input parses as JSON; any JSON object without a `findings` array is treated as a clean report. Reproduced: a raw trivy report containing a CRITICAL finding (`{"SchemaVersion":2,"Results":[...CRITICAL...]}`) and an empty `{}` both print `image scan report clean` and exit 0, so Critical/High findings are silently ignored and the blocking release gate passes. | Reject documents that are not normalised scan reports (require the `findings` key plus the report metadata and reject raw trivy/grype shapes), and add a test that a wrong-schema report fails the gate instead of passing clean. | New |
| R-03 | Major | platform/distribution/scripts/collect-defects.sh > tracker API query | Defects are fetched with a single request to `/issues?state=all&type=issues&limit=100` and no pagination. Gitea caps a page (default 50 items) and `state=all` includes closed issues, so once the tracker holds more than one page of issues an older open P0/P1 is not returned and `release-readiness.sh` reports `no open P0/P1 defects` while the defect is still open. | Page through all results until an empty page (or query only open issues per priority label) and add a test proving a truncated page does not produce a passing readiness result. | New |
| R-04 | Minor | docs/release-runbook.md > Preconditions | The runbook calls trivy/grype optional, but the release pipeline fails without trivy or grype (the scan stage runs `image-scan.sh --require-scanner`); publish requires skopeo, helm and oras plus credentials for the internal registry (no workflow step, secret wiring or runbook instruction supplies registry auth), and the release gates require a cluster/kubeconfig for `operator-sdk scorecard` on the runner. | List the mandatory release-runner tools, the registry authentication mechanism, and the cluster/kubeconfig requirement as explicit preconditions, and correct the "optional" wording. | New |

### Validation Tool Results

| Tool | Result | Interpretation |
|---|---|---|
| make package-test | PASS: all packages green; `coverage 81.7% (floor 80%)` | Unit suite and coverage floor met |
| make package-verify | PASS: trust anchor, hardening, no-latest, license, OLM, SBOM, signature accept/reject, Contract 28 compose/validate, vuln-db fetch, bundle build/validate/tamper rejection, offline import, idempotent refresh | Packaging fixture flow intact |
| make package-test-offline | PASS: offline import with network blocked, `--offline` enforced, tamper rejection preserves target, missing/invalid/stale DB fails closed, offline refresh idempotent/updated | Offline and fail-closed behaviour verified |
| make package-lint | PASS: `bash -n`, `gofmt`/`go vet`, YAML/workflow parse (yamllint and actionlint not installed, explicit SKIPPED notices) | No syntax or workflow parse drift |
| make package-workflow-dryrun | PASS: all ten ci-release stages with stubbed trivy/operator-sdk/skopeo/helm/oras; 9 image pushes, 1 chart push, 5 oras pushes, no latest; Critical finding fails scan, overdue CVE fails patch gate, missing mandatory artifacts fail release gates without skipped rows, open P1 blocks readiness, publish fails when tools missing | CI templates and scripts agree on flags and paths |
| make package-gates MODE=pr | PASS: passed true with image-scan/cve/sbom/bundle reported skipped | PR-mode optional skips behave as intended |
| `distctl image-scan --report <trivy.json with CRITICAL finding>` and `--report <{}>` | FAIL (gate passes incorrectly): both print `image scan report clean`, exit 0 | Confirms the Major finding on image-scan report validation |
| `distctl bundle refresh --bundle "" --mirror /nonexistent --schedule security` (empty BUNDLE_DIR expansion) | FAILS with `--bundle, --mirror, --schedule, --key-file and --key-id are required` | Confirms the Major finding on the scheduled-refresh workflow |

### Summary

The prior-round concerns are genuinely addressed: release gates fail closed on missing mandatory artifacts, publish performs real digest-verified pushes with hard failures on missing tools, image scan/defect normalisation and the CI workflows are wired to real artifacts and stage scripts, and all shipped validation targets pass. Three genuine fail-open/fail-to-run gaps remain in the outer pipeline: the Gitea scheduled refresh workflow cannot resolve `BUNDLE_DIR`, the image-scan gate treats a wrong-schema report (including a raw trivy report holding a CRITICAL finding) as clean, and defect collection reads only the first tracker page, so release readiness can pass with open P0/P1 defects.
