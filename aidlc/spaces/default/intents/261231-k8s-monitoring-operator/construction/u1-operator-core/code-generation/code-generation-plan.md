# Code Generation Plan — u1-operator-core

## Summary
Implements the Walking-Skeleton foundation Unit **U1 OperatorCore** in Go using Open Operator SDK / controller-runtime, with CRD framework, reconciliation status/conditions/events, discovery, admission webhook server with fail-closed mandatory audit recording, operator config/degraded/uninstall lifecycle, upgrades/conversion readiness, RBAC/manifests, documentation, and comprehensive unit/envtest/e2e test coverage. No concrete adapter or cloud-provider SDK is imported by core (port/adapter boundary). Work stays inside `platform/operator/`, `config/`, `docs/`, and repository root tooling.

## Traceability to stories/rules
- US1.1 / AC1.1.1–AC1.1.4 / BR1.1–BR1.4, BR1.5–BR1.10: install/manifests/security context/offline-queue, GitOps compatibility, license metadata hooks.
- US1.2 / AC1.2.1–AC1.2.3 / BR2.1–BR2.3: watch-driven discovery, 30s freshness, 10-min configurable resync, unknown CNI/CSI handling.
- US1.3 / AC1.3.1–AC1.3.4 / BR3.1–BR3.4: status.conditions, observedGeneration, events, error classification/backoff, actionable secret-free errors.
- US1.4 / AC1.4.1–AC1.4.4 / BR4.1–BR4.4: upgrade validation/conversion readiness, multi-replica admission availability, failurePolicy Fail, mandatory audited allow/deny, CI upgrade fixture hooks.
- US1.5 / AC1.5.1–AC1.5.3 / BR5.1–BR5.3: OperatorConfig degraded/uninstall modes, retained data, explicit-deletion audit decision record.
- US1.6 / AC1.6.1 / BR6.1: one operator per cluster, clusterId/aggregationApiVersion/read-only Contract 7 status; AC1.6.2–1.6.4 handed to U7.
- US4.6 (cross-cutting) / BR7.1–BR7.3: least-privilege RBAC matrix + CI drift check, authorization-error no-indefinite-retry.
- US11.1/US11.2 (shared with U15) / BR1.5–BR1.10: license/AGPL boundary metadata, build manifest refs, reproducible artifacts hooks.

## Implementation steps (checkboxes)

### Foundation and API types
- [x] **Step 1 — Repository/toolchain scaffold:** create `platform/operator/go.mod`, `Makefile` targets (`manifests`, `generate`, `test`, `test-integration`, `lint`, `verify`), `.golangci.yml`, `cmd/manager/main.go`, package layout `api/v1alpha1/`, `internal/controller/`, `internal/admission/`, `internal/discovery/`, `internal/audit/`, `internal/lifecycle/`, `internal/ports/`, `internal/certs/`, `config/` (CRD/RBAC/webhook/kustomize). Toolchain: Go, controller-gen, envtest, golangci-lint/gosec/govulncheck configs.
- [x] **Step 2 — CRD API types (named entities):**
  - `api/v1alpha1/operatorconfig_types.go`: `OperatorConfig` spec fields `mode` (enum normal/degraded/uninstall), `deletionRequested` bool, `deletionReason` string, `deletionConsequencesAcknowledged` bool, `deletionDecisionId` string; status fields `observedGeneration`, `conditions []metav1.Condition`, `deletionDecisionId`.
  - `api/v1alpha1/managedcluster_types.go`: `ManagedCluster` spec/status fields `clusterId`, `name`, `kubernetesVersion`, `operatorVersion`, `aggregationApiVersion`, `status` enum (Pending/Ready/Degraded/Upgrading/Failed), `conditions`, `observedGeneration`, `labels`, `lastSeenAt`.
  - `api/v1alpha1/operatorcondition_types.go`: shared `OperatorCondition` shape (type, status, reason, message, lastTransitionTime — matching Contracts 1/2/3/6; no observedGeneration inside condition).
  - `api/v1alpha1/crdversion_types.go`: `CRDVersion` registry fields group/version/kind/served/storage/deprecated/deprecationEndsAt/schemaFingerprint.
  - `api/v1alpha1/discovery_types.go`: `DiscoverySnapshot`, `DiscoveredResource`, `DiscoveredComponent` fields as in entities.md (snapshotId, observedAt, fullResyncIntervalSeconds default 600, resources, components, unknownComponents, conditions).
  - `api/v1alpha1/admission_types.go`: `AdmissionWebhookRegistration` (failurePolicy Fail, timeoutSeconds 10 max 30, replicas ≥2, caBundleRef), `AdmissionReview` request/response shape (apiVersion, kind, requestUid, operation, name, namespace, object, oldObject, dryRun, userInfo, allowed, responseStatus, patch, patchType).
  - `api/v1alpha1/audit_types.go`: `AuditDecisionRecord` fields decisionId, decisionType enum (ADMISSION_ALLOW/ADMISSION_DENY/UNINSTALL_DELETE/DEGRADED_MODE/UPGRADE_ACTION), actor, reason, consequences, subject, policyId, requestedAt, outcome, immutable, replicaId, segmentSequence, previousDigest, digest; `AuditAnchor` fields anchorId, replicaId, segmentSequence, headDigest, signedBy, signedAt.
  - `api/v1alpha1/upgraderecord_types.go`: `UpgradeRecord` fields upgradeId, fromVersion, toVersion, phase, startedAt, completedAt, preservedObjectsVerified, smokeCheckResult, conditions.
  - `api/v1alpha1/operatorstatus_types.go`: `OperatorStatus` fields operatorVersion, operatorStatus, leader, observedGeneration, crdObjects typed collections, clusters, workloads typed items, conditions.
  - `api/v1alpha1/buildmanifest_types.go`: `BuildManifestRef` fields repository, digest, version, sbomRef, signatureRef, crdManifestsRef, rbacManifestsRef, webhookManifestsRef, olmBundleRef, license.
  - `api/v1alpha1/groupversion_info.go`, `zz_generated.deepcopy.go` generated via `make generate`; CRD/RBAC/webhook manifests generated via `make manifests`.
- [x] **Step 3 — Shared ports/interfaces:** `internal/ports/evaluator.go` with `DecisionEvaluator` interface (`Evaluate(ctx, EvaluationRequest) (EvaluationResult, error)`) and request/result structs; fail-closed semantics documented; no concrete U5/U6 adapter imported (open contract gap tracked in docs/ADR). `internal/ports/clock.go`, `audit_store.go` interfaces for testability.
- [x] **Step 4 — RBAC matrix and manifests:** `config/rbac/role.yaml` least-privilege per-controller ServiceAccounts/ClusterRoles; `docs/rbac-matrix.md` component×resource×verb table; `config/webhook/`, `config/crd/`, `config/default/`; `docs/adr/` ADRs (API group/conversion, admission fail-closed/audit, port/adapter boundary, discovery model, operator config/degraded lifecycle).

### Controllers and core logic
- [x] **Step 5 — Manager, health, metrics, cert/rotation, observability:** `cmd/manager/main.go` manager setup with leader election, metrics/health probes, TLS cert manager (`internal/certs` with self-managed rotation and optional cert-manager integration), OTel tracing setup (`internal/observability`), structured logr JSON with redaction; no secrets in logs.
- [x] **Step 6 — Audit recorder (`internal/audit`):** per-replica append-only hash-chain segment append (local synchronous, digest = sha256(previous digest + canonical entry fields), replicaId, segmentSequence); anchor controller seals segment heads into signed `AuditAnchor` records (leader-elected periodic anchor); tamper verification; write failure returns error causing admission/deletion fail-closed; retention config ≥90 days; export format JSON lines.
- [x] **Step 7 — Admission webhook (`internal/admission`):** HTTPS server at `/api/v1/admission/validate`, request validation; handler deadline derived from webhook `timeoutSeconds` (default 10s, max 30s) with margin; calls `DecisionEvaluator` port with ctx deadline; records mandatory `AuditDecisionRecord` for every allow and deny before response (audit write failure → deny fail-closed with AuditWriteFailed); rejects malformed AdmissionReview; returns AdmissionReview response with apiVersion/kind/response.uid/allowed/status; status handler `/api/v1/operator/status` GET-only read-only Contract 7 projection; webhook registration sets `failurePolicy: Fail`.
- [x] **Step 8 — Lifecycle controller (`internal/lifecycle`):** reconciles `OperatorConfig` modes (normal/degraded/uninstall), reconciliation pause with preserved data, managed uninstall retention, explicit deletion requires deletionReason + deletionConsequencesAcknowledged, creates immutable UNINSTALL_DELETE AuditDecisionRecord before deletion, sets deletionDecisionId/status conditions; reconciles `UpgradeRecord` phases Pending→Validating→Applying→SmokeCheck→Completed/Failed, CRD compatibility/deprecation checks, preserved-object verification + smoke check hook; degraded/uninstall behavior.
- [x] **Step 9 — Discovery controller (`internal/discovery`):** watch-driven discovery of nodes, namespaces, workloads, services, storage classes, CNI/CSI signatures; 30-second discovery window; `fullResyncIntervalSeconds` default 600; `DiscoverySnapshot` status/conditions/events; unknown components recorded unsupported without failing; conflict/terminal error classification.
- [x] **Step 10 — ManagedCluster/OperatorStatus controller (`internal/controller`):** reconciles generation/observedGeneration, conditions with PascalCase types, events for notable transitions, transient exponential backoff with jitter capped 5m, terminal validation condition+Event stop requeue, wrapper/classifier for K8s API errors, no panics; read-only status projection `/api/v1/operator/status` typed fields, Contract 7 exposure (shared Service port 8443 path-routed), no cross-cluster write access.
- [x] **Step 11 — Security/hardening:** pod security context in manifests (distroless/minimal, non-root, read-only rootfs, allowPrivilegeEscalation false, drop ALL capabilities, seccomp/AppArmor RuntimeDefault, no privileged), NetworkPolicy templates (default-deny, ingress on 8443 from API server + approved status consumers, metrics port 8444 internal), TLS everywhere, webhook service, RBAC least privilege; remove cluster-admin assumptions.
- [x] **Step 12 — Configuration/build/package hooks:** Dockerfile (multi-stage, distroless, non-root, read-only), Helm chart/manifest generation hooks, OLM bundle/CSV validation config hooks, SBOM/signature/license metadata hooks from Contract 28; Makefile targets; no cloud-provider SDK imports; architecture import-boundary test.

### Tests (Comprehensive strategy — unit + integration + E2E)
- [x] **Step 13 — Unit tests (table-driven, per component ≥10–15 tests each where feasible):**
  - `api/v1alpha1/*_types_test.go`: validation/defaults, CRD schema condition shape alignment, enum constraints, failClosed const true.
  - `internal/admission/*_test.go`: cached hit/miss latency budget, deadline enforcement, malformed AdmissionReview reject, evaluator deny/error/timeout fail-closed, mandatory AuditDecisionRecord written for allow/deny, audit write failure denies, no secrets in messages/audit.
  - `internal/audit/*_test.go`: hash-chain segment append/verify, concurrent replica segments, anchor sealing/verification, tamper detection, retention config, export.
  - `internal/discovery/*_test.go`: watch add/change/delete updates, 30s window, resync interval config, unknown CNI/CSI unsupported without failure, condition/event emission.
  - `internal/lifecycle/*_test.go`: OperatorConfig mode transitions normal/degraded/uninstall, retained data, explicit deletion requires reason/consequences + audit record before delete, UpgradeRecord state machine transitions/failures, smoke check gate.
  - `internal/controller/*_test.go`: generation/observedGeneration, PascalCase conditions, events, transient backoff/recipient retry classification, terminal no-requeue, API error classification, panic-free handlers.
  - `internal/ports/*_test.go` / architecture test: interfaces, evaluator fail-closed contract, import boundary (no concrete adapter/cloud SDK import).
  - `internal/certs/*_test.go`: rotation/cert expiry/self-managed fallback; `internal/observability/*_test.go`: log redaction, metrics names, correlation IDs, trace export failure non-blocking.
- [x] **Step 14 — Integration tests (envtest):** `internal/controller/suite_test.go` envtest manager with CRDs installed; reconcile CRs, status conditions/events, generation updates; webhook admission happy/deny/timeout/audit-failure paths; RBAC forbidden access tests; upgrade conversion round-trip / stored version strategy; operator config degraded/uninstall/uninstall-with-deletion; 2-replica admission availability semantics tested as far as envtest allows plus unit simulation; manifests generated in test tempdir verify CRD schema/conditions; ProductCore kill/restart state recovery integration.
- [x] **Step 15 — E2E tests (kind/k3d, scripts under `test/e2e/`):** `Makefile test-e2e` creates kind cluster, builds/loads image, installs Helm/manifests, verifies CRDs established, operator Ready, webhook fail-closed admission, discovery resources visible within 30s, audit allow/deny records queryable, degraded/uninstall retention; air-gapped install test with network blocked/no external fetch from offline bundle fixture; upgrade fixture from previous minor version placeholder (until previous version exists) validates preserved resources + smoke check; RBAC matrix/CI drift check.
- [x] **Step 16 — Test fixtures/builders:** `internal/testutil/` CR builders/factories, golden manifests, fake clock, fixture discovery resources/components, mock DecisionEvaluator, tamper/audit fixtures; no secrets in fixtures.
- [x] **Step 17 — Docs and traceability:** `docs/rbac-matrix.md`, `docs/admission-fail-closed.md`, `docs/degraded-uninstall.md`, `docs/operator-config.md`, `docs/api/operator-status.md`, `docs/adr/0001..0004`, README quickstart; `traceability.json` with AC1.1.1–AC6.4/AC11.1/AC11.2 mapped to files/tests; `code-summary.md`.

## Verification
- Unit/integration/e2e commands in `unit-test-instructions.md`; coverage floor ≥80% excluding generated code; lint/security clean; go test -race on controller/concurrency packages; manifests generated and drift-free.

## Assumptions
- **Assumption — decisionId on OperatorConfig:** Step 2/8 adds `deletionDecisionId` and `deletionReason`/`deletionConsequencesAcknowledged` fields on OperatorConfig to satisfy AC1.5.3 explicit-deletion audit requirement; owned by U1 per functional design entity definition.
- **Assumption — OperatorStatus/cluster/workloads typed CRDs:** Step 2 adds Go types/status projection for Contract 7 read-only fields (clusterId, aggregationApiVersion, clusters/workloads) required by functional design BR6.1 and Contract 7; no new CRD kind beyond OperatorConfig/ManagedCluster/AuditDecisionRecord/AuditAnchor/DiscoverySnapshot/Discovery etc. are added without function scope.
- **Assumption — evaluator port binding:** Step 3 adds U1-owned `DecisionEvaluator` interface with no concrete U5/U6 import; concrete binding/wire contract is an open contract gap from NFR Design to resolve before integration with U5/U6, not invented here.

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
