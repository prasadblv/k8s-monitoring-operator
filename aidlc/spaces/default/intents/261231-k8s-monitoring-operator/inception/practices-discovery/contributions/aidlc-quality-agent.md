**Collaborator:** aidlc-quality-agent

## Contribution

### Scope of review
I reviewed the lead draft (`team-practices.md`, `discovered-rules.md`, `evidence.md`, `practices-discovery-timestamp.md`) against `aidlc/spaces/default/memory/org.md`, the active `enterprise` scope (depth Comprehensive, Test Strategy Comprehensive, walking skeleton on), and the ideation scope/intent artifacts. My assessment covers testing posture, coverage tooling, CI quality gates, test/code patterns, and the gaps the interview must resolve. This is a greenfield project, so every quality tooling answer is currently an org.md default and none is evidenced from a repository.

### 1. Testing Posture — assessment and addenda for the interview

The draft's `## Testing Posture` faithfully carries the org.md default proposed values and keeps the two structured fields (`Methodology`, `Ordering`) in the required shape. Two things are missing for a Kubernetes operator whose two primary focus areas are security and developer experience:

- **The draft has no operator-specific test-type ladder.** The Comprehensive strategy (~10–15 tests per component, unit + integration + e2e + perf + security) must be made concrete for this stack, or Code Generation and Build and Test will interpret it inconsistently. The interview should settle, and `team-practices.md` should record, the ladder:
  - **Unit** — Go table-driven tests (`t.Run` subtests), fake/stub interfaces for the Kubernetes client, CRD conversion/defaulting helpers, RBAC helpers, version/upgrade comparisons, vulnerability-gate decision logic. Fast, mocked, run on every push.
  - **Integration (envtest)** — `controller-runtime` envtest against a real API server with controllers, admission webhooks, CRD schema validation and conversion webhooks running; verifies reconcile loops, finalizers, owner references, tenant isolation (cross-namespace access denied, `kubectl auth can-i`-style RBAC matrix), admission webhook negative paths and failure policy (failurePolicy/timeout behavior when the gate is unreachable), and upgrade/CRD storage-version migration. Runs on every PR.
  - **Contract** — CRD schema compatibility across API versions (v1alpha1→v1beta1 conversion round-trip), OLM bundle/CSV validation (`operator-sdk bundle validate`, scorecard), the shared dashboard/CLI API (OpenAPI/Pact consumer-driven), and OTel Collector config compatibility. Consumer-driven contract tests are essential here because the dashboard, CLI and operator are separately built components.
  - **E2E (Kind/k3d or a real cluster)** — the MVP exit criteria in the scope document are the natural e2e tests: (a) deploy the operator in an offline/air-gapped cluster profile and monitor a multi-tenant workload end-to-end; (b) a vulnerable container is blocked from deployment with a recorded, auditable decision; (c) OTel metrics/logs/traces flow into Grafana with tenant isolation; (d) operator upgrade from the previous minor CRD version. E2E runs nightly / on release, not blocking every PR, per the pyramid.
  - **Security tests (QA-owned tiers, co-authored with devsecops)** — RBAC least-privilege matrix, multi-tenancy isolation, admission-gate negative cases, offline/air-gapped install (no internet egress), and the gate's audit-trail assertions (every blocked deployment has a decision record).
  - **Performance / NFR validation** — operator reconcile latency, admission webhook P99 (a slow or failing webhook is a cluster-wide outage vector), OTel ingestion throughput, and a soak run. Go `testing.B` benchmarks for hot paths; load tooling (k6 or vegeta) for API/webhook paths. Target thresholds should trace to the intent's success metrics (99.9% SLA, MTTD, MTTR, OTel coverage, throughput/latency) and will be formally verified in the `performance-validation` stage.
- **The draft has no coverage tooling specifics — and the interviewer must resolve them, because the 80% line floor alone is gameable on this stack:**
  - **Coverage provider**: Go's native `go test -covermode=atomic -coverprofile` + `go tool cover -func` (and `-coverpkg` across packages); no native branch coverage exists in Go tooling — so the team must state whether it measures line only or adds a branch/function-strategy, and must not silently assume branch parity.
  - **Generated-code exclusion**: kubebuilder/controller-gen produces `zz_generated.*` deepcopy/conversion/client files and CRD manifests; these must be excluded from the coverage denominator by a documented mechanism (build tags or a documented exclusion list). Never lower thresholds or broaden exclusions to make a gate pass.
  - **Per-module floor**: state whether the 80% floor applies per module/package (recommended for Go operators so a well-tested controllers package cannot mask an untested admission-gate package) or repo-wide.
  - **Coverage delta**: "coverage does not decrease" on PR, in addition to the floor.
  - **Race detector**: `go test -race` in CI for controller/concurrency code.
  - **Test framework**: operator-sdk/kubebuilder scaffolds Ginkgo/Gomega with envtest; the alternative is stdlib `testing` + `testify`. The team must choose, since generated test scaffolding and every downstream Code Generation stage depend on it. Recommend stdlib + testify for unit tests and envtest+Ginkgo for integration suites only if the team prefers the operator-sdk default (a judgment call for the human, not for the lead).
  - **Test data strategy**: CR-spec builders/factories, golden YAML manifests, fake clients, and an upgrade fixture set from the previous minor version; every test owns its data; no shared mutable cluster state; synthetic data for load tests.
  - **Flake and runtime policy**: track flaky tests, quarantine or fix within one sprint; target under-10-minute feedback with suite parallelisation.
  - **Enterprise audit trail**: retain JUnit XML / coverage reports as CI artifacts (the enterprise scope is regulated and needs an auditable test record).

### 2. CI quality gates (to be reflected in the interview and later CI stage)
Recommend recording the three gates in `team-practices.md` under Testing Posture (deployment/CI detail stays with the CI stage):
- **Gate 1 — Pull request (blocking)**: unit + envtest integration green; linter (golangci-lint / language-idiomatic) clean; `go test -race`; coverage floor met and not decreased; `govulncheck`; security scan no high/critical (devsecops leads scanner choice). Failures block merge.
- **Gate 2 — Post-merge to `main`**: integration + contract tests pass; performance baseline not regressed (>10% degradation = fail).
- **Gate 3 — Release readiness**: e2e on staging/Kind pass, including the four MVP exit-criteria scenarios and the upgrade-path test; no open P0/P1 defects; stakeholder acceptance signed off; air-gapped install verified.
- **Release/upgrade quality**: OLM bundle validation + scorecard, CRD conversion round-trip, and image/SBOM scan of every shipped image. The vulnerability gate must itself be tested (a vulnerable image blocked, a clean image admitted, a recorded decision for each).
- **Exit criteria for the interview**: who owns the CI runners (a Kind/k3d-capable runner is required for envtest/e2e, and the air-gapped-first constraint argues for self-hosted runners with no internet egress), and whether e2e is nightly-only or also required pre-release.

### 3. Code/test-pattern notes to add (QA-adjacent; developer/devsecops own the rest)
- Go test naming: `Test<Function>_<scenario>_<expected>`; table-driven subtests; no `assert True`-style vacuous tests; tests independent, repeatable, self-documenting.
- Every defect gets a reproducing test before the fix (regression tests); bugfix and security-patch scopes rely on this.
- No panics in controller reconcile loops — error handling returns/requeues and is asserted by tests (this is also a code-style/forbidden candidate).
- Test files ship in the same module; CI must not depend on a live external network for unit/integration tests.

### 4. Gaps the interview MUST resolve (add to `evidence.md` Unresolved Uncertainty)
The lead's uncertainty list mentions "confirm test-after vs TDD/BDD/ATDD" and "80% coverage floor … tooling" but leaves these quality-specific decisions unasked:
1. **Methodology**: is test-after the affirmed default, or does the team want a stricter/mixed cadence — e.g. spec-first (BDD/ATDD) for security-critical behaviour (vulnerability admission gate, tenant isolation) and test-after for scaffolding? A mixed cadence must be recorded as `Methodology: custom` with the ordering stated explicitly in one sentence.
2. **Coverage tooling and measurement**: provider (Go native), line vs branch stance, per-module vs repo-wide floor, generated-code exclusion mechanism, coverage-delta gate, race detector.
3. **Test framework**: Ginkgo/Gomega (operator-sdk default) vs stdlib testing + testify for unit; envtest vs mocked controllers for the integration tier.
4. **E2E environment and runner**: Kind/k3d vs managed cluster; on every PR, nightly, or pre-release; who owns CI runners; air-gapped CI constraints.
5. **Contract-test scope**: CRD version conversion, OLM bundle/CSV, dashboard/CLI shared API (OpenAPI/Pact), OTel collector compatibility — which are in the Comprehensive strategy for v1?
6. **Security-test matrix ownership**: which isolation/RBAC/offline-install/admission-negative tests are QA-owned vs devsecops-owned, and the blocking threshold.
7. **Performance/NFR test cadence**: which NFRs (webhook P99, reconcile latency, ingestion throughput, SLA 99.9%) are gated in CI vs validated in `performance-validation`; soak duration.
8. **Flake and audit policy**: quarantine window; retention of test/coverage artifacts for the enterprise audit trail.
9. **Walking-skeleton verification command**: the interview should confirm the Construction Verification Command exercises a real end-to-end slice (deploy operator → tenant CR → monitoring stack ready → vulnerable image blocked with recorded decision) rather than a unit-only check — this is the "real end-to-end result" the org.md Walking Skeleton rule requires.
10. **Hard constraints to record**: whether the team wants `ALWAYS`/`NEVER` rules such as "never merge with failing tests", "never weaken the coverage floor", "always ship a regression test for every defect", "never panic in controllers" — these would populate `discovered-rules.md` (currently `None.`), which is correct until the team states them.

### 5. Suggested wording additions for `team-practices.md` (additive bullets — do not replace `Methodology` / `Ordering`)
Add under `## Testing Posture` after affirmation, if the team agrees:
- `- **Coverage tooling**: Go native coverage (coverprofile) with the 80% line floor applied per module; generated code excluded; coverage must not decrease on a PR.`
- `- **Test types**: unit (Go table tests), envtest integration (controllers, webhooks, CRD conversion, RBAC/tenant isolation), contract (CRD compatibility, OLM bundle, dashboard/CLI API), e2e on Kind/k3d (MVP exit criteria, upgrade path), security (RBAC, isolation, admission-negative, air-gapped), performance (reconcile latency, webhook P99, ingestion throughput, soak).`
- `- **CI gates**: PR gate (unit+integration, linter, race detector, coverage, vuln scan) blocking merge; post-merge (integration+contract, perf baseline no >10% regression); release (e2e on staging, upgrade path, no P0/P1).`
- `- **Flake policy**: flaky tests are tracked and quarantined or fixed within one sprint.`
- `- **Test data**: CR-spec builders/factories, golden manifests, upgrade fixtures from the previous minor version; each test owns its data.`

### 6. Evidence refinement
`evidence.md` §"Sources Inspected" should note that no repository/CI/test configuration exists yet (greenfield), so all testing tooling entries are proposals sourced from org.md rather than scanned facts; the sources list already covers org.md, team.md, aidlc-state and the scope document, and should explicitly name the intent statement's success metrics (SLA, MTTD/MTTR, OTel coverage, throughput) as the NFR targets future test stages must validate.

## Positions
- AGREE: `test-after` as the proposed starting Methodology, explicitly open to revision at the interview — matches the org.md default and is the right baseline for a greenfield workspace with no tooling chosen yet.
- AGREE: `Ordering` as authored ("implement each applicable testable layer, then write and run that layer's tests") and the `Methodology evidence` bullet — correct structured-field shape the stage requires.
- AGREE: the 80% line-coverage floor, CI execution before merge, and the "additive, never weakened to pass" rule — aligns with the `enterprise` scope and org.md Testing Posture.
- AGREE: `Comprehensive` Test Strategy governing test volume and types — matches aidlc-state.md Test Strategy and the stage's volume table.
- AGREE: Walking Skeleton on per the `enterprise` scope with the real Construction Verification Command and human checkpoint — consistent with org.md and the scope's `skeleton: on`.
- AGREE: `discovered-rules.md` carries `None.` — no human-stated hard constraints exist yet under the stage's rule that only human-stated constraints are recorded.
- OBJECT: `## Testing Posture` omits the operator-specific test-type ladder (unit/table tests, envtest integration, contract, Kind e2e, security-isolation, NFR/perf) and coverage tooling details — without them the Comprehensive strategy is unmeasurable for the Go/Kubernetes stack and downstream Code Generation/Build-and-Test will diverge.
- OBJECT: the 80% line floor is stated without coverage provider, per-module vs repo-wide scope, generated-code exclusion, or a branch-coverage stance — critical because controller-gen generates large amounts of code that would otherwise inflate or distort the denominator.
- OBJECT: `evidence.md` §"Unresolved Uncertainty" leaves the testing-tooling questions under-specified — it should name coverage provider/exclusions, test framework (Ginkgo vs stdlib/testify), e2e environment and runner ownership, contract-test scope, security-test ownership/thresholds, NFR test cadence, flake policy, and audit-artifact retention.
- OBJECT: the `Methodology evidence` bullet lists TDD/BDD/ATDD as alternatives but not `custom` — a mixed cadence (spec-first for the security gate and tenant isolation, test-after for scaffolding) is a legitimate interview answer that the stage requires be recorded as `custom`.
- OBJECT: `evidence.md` does not tie the intent's success metrics (99.9% SLA, MTTD/MTTR, OTel coverage, throughput/latency) or the scope document's MVP exit criteria to test/e2e coverage — these are the natural acceptance tests and a strong candidate for the Construction Verification Command.
