# Functional Design — Functional Specification (u1-operator-core)

## Sources
- [unit-of-work] Units Generation — unit-of-work.md (U1 OperatorCore; walking-skeleton foundation)
- [unit-of-work-story-map] Units Generation — unit-of-work-story-map.md (US1.1–US1.6 primary; US1.1/US1.4/US1.6/US4.6 cross-cutting; US11.1/US11.2 shared)
- [stories] User Stories — stories.md (acceptance criteria AC1.1.1–AC1.6.4, AC4.6.1–AC4.6.3, AC11.1.1–AC11.2.3)
- [requirements] Requirements Analysis — requirements.md (FR1, FR2, FR5.1, FR6.1, FR7.5, FR16; NFR2.4, NFR3.2, NFR6.4–NFR6.6, NFR7.4, NFR12; project Forbidden/Mandated)
- [components] Domain Design — components.md (OperatorCore)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1–7, 16, 28, 29)

## Stories implemented by this Unit
- **US1.1** — Install the operator in an air-gapped cluster (AC1.1.1–AC1.1.4; shared with U15 on packaging)
- **US1.2** — Auto-discover cluster resources (AC1.2.1–AC1.2.3)
- **US1.3** — See operator status, conditions, and events (AC1.3.1–AC1.3.4)
- **US1.4** — Upgrade the operator and CRDs safely (AC1.4.1–AC1.4.4; shared with U15 on packaging)
- **US1.5** — Degraded mode and safe uninstall (AC1.5.1–AC1.5.3)
- **US1.6** — Manage a multi-cluster fleet with one operator per cluster (AC1.6.1–AC1.6.4; shared with U7/U8 consumers)
- **US4.6** (cross-cutting with U2) — Least-privilege RBAC for operator controllers
- **US11.1 / US11.2** (shared with U15) — License compliance, AGPL separation, distributable artifacts and air-gapped bundle interactions

## Derived entity-relationship diagram

```mermaid
erDiagram
    ManagedCluster ||--o{ OperatorCondition : has
    ManagedCluster ||--o{ DiscoverySnapshot : observes
    ManagedCluster ||--o{ UpgradeRecord : upgrades
    OperatorConfig ||--o| AuditDecisionRecord : backed_by
    DiscoverySnapshot ||--o{ DiscoveredResource : contains
    DiscoverySnapshot ||--o{ DiscoveredComponent : contains
    AdmissionWebhookRegistration ||--o{ AdmissionReview : handles
    UpgradeRecord }o--o{ CRDVersion : converts
    OperatorStatus ||--|| ManagedCluster : summarizes
    BuildManifestRef }o--o{ CRDVersion : packages
    BuildManifestRef ||--|| OperatorStatus : records
```

## Derived rules summary

| Rule group | Focus | Source ACs |
|---|---|---|
| BR1.1–BR1.10 | Air-gapped install, supported cluster, hardened pods, GitOps, license/AGPL, artifacts/bundle | AC1.1.1–AC1.1.4, AC11.1.1–AC11.2.3 |
| BR2.1–BR2.3 | Watch-driven discovery, resource visibility, CNI/CSI unknown handling | AC1.2.1–AC1.2.3 |
| BR3.1–BR3.4 | Status/conditions/events, backoff, error classification, safe messages | AC1.3.1–AC1.3.4 |
| BR4.1–BR4.4 | Upgrade preservation, deprecation/conversion, fail-closed admission availability with mandatory audited decisions, CI upgrade test | AC1.4.1–AC1.4.4 |
| BR5.1–BR5.3 | Degraded mode, retention on managed uninstall, explicit deletion audit record by U1 lifecycle controller | AC1.5.1–AC1.5.3 |
| BR6.1 | U1 cluster identity/read-only status exposure; one operator per cluster and no cross-cluster writes | AC1.6.1 |
| BR7.1–BR7.3 | Cross-cutting US4.6 least-privilege RBAC, documented matrix with CI drift check, authorization-error handling | US4.6 (cross-cutting with U2) |

## Workflows

### WF-1 — Air-gapped install and GitOps convergence (US1.1, US11.1, US11.2)

1. Operator is installed from the offline OCI bundle via Helm 3, plain manifests, or the OLM bundle; all images, charts, CRDs, RBAC, and webhook configurations come from the local bundle (no external network fetch; BR1.1, BR1.10).
2. Installation validates the cluster is Kubernetes 1.27+ on amd64 or arm64, installs the CRD set for `monitoring.platform.io/v1alpha1`, least-privilege ServiceAccounts/RBAC, and webhook configurations, and verifies generated manifests against their drift fingerprints (BR1.2).
3. Pod specifications are validated for minimal/distroless images, non-root, read-only root filesystem, dropped capabilities, seccomp/AppArmor profiles, and absence of hardcoded secrets (BR1.3).
4. Operator components start with no outbound calls; once all required components report healthy, `ManagedCluster.status` transitions to `Ready` with `observedGeneration` updated and a `Ready=True` condition (BR3.1).
5. When ArgoCD or Flux syncs the same manifests, the sync converges to the same healthy state; drift is reported, not silently overwritten (BR1.4).
6. **Edge cases:** missing local mirror artifact → install blocked with a condition naming the artifact, no partial `Ready` claim (BR1.1). Unsupported architecture/kernel version → install validation fails with a clear message (BR1.2). Webhook manifests missing CA bundle → operator reports a terminal condition and admission remains fail-closed (BR4.3).

### WF-2 — Cluster auto-discovery (US1.2)

1. On startup and on watch events, the discovery controller lists/watches nodes, namespaces, workloads (Deployments, StatefulSets, DaemonSets, Pods), Services, StorageClasses, and known CNI/CSI component signatures, plus a 10-minute full resync timer (BR2.1, BR2.2).
2. Each observation produces a `DiscoverySnapshot` with `DiscoveredResource` entries (kind, namespace when applicable, name, status, statusMessage) and `DiscoveredComponent` entries (CNI/CSI detected/supported) (BR2.1).
3. Known components (Calico, Cilium/Tetragon, Rook/Ceph) are marked `detected=true, supported=true`; unknown components are recorded in `unknownComponents` with `supported=false` and do not fail discovery (BR2.3).
4. Discovery updates `status.conditions` (`Ready`/`Degraded`) and emits an Event; resources become visible within the discovery window (BR2.1).
5. **Edge cases:** watch channel closed or RBAC forbidden → error is wrapped/classified, condition and Event recorded, requeue with exponential backoff capped at 5 minutes (BR3.2, BR3.3); unknown CNI/CSI never blocks the snapshot (BR2.3).

### WF-3 — Reconciliation status, conditions, events, and error handling (US1.3)

1. Controller detects `metadata.generation` != `status.observedGeneration`; reconciles desired state via port/adapter interfaces (no concrete adapter/cloud SDK imported by core).
2. On success, controller updates `observedGeneration`, recomputes `status.conditions` with PascalCase types (`Ready`, `Available`, `Degraded`, etc.), and emits a Kubernetes Event for notable transitions (BR3.1).
3. On transient API error (`Conflict`, `Unavailable`, network timeout), controller wraps the error with context (`%w`), classifies it, and requeues with exponential backoff capped at 5 minutes (BR3.2, BR3.3).
4. On terminal validation error, controller records a condition and Event with what failed, why, and what to do next, stops requeueing for that failure, and never panics or discards the error (BR3.2, BR3.3, BR3.4).
5. Error text is redacted of tokens/credentials/secrets before appearing in logs, Events, conditions, or API responses (BR3.4).
6. **Admission path:** every admission request goes through the registered webhook; every allow and every deny decision writes an immutable `AuditDecisionRecord` (`ADMISSION_ALLOW` or `ADMISSION_DENY`) with the decision reason before the response is returned (project.md Mandated). If any dependency check cannot complete, the decision is deny (fail closed), with an explicit condition/reason and no secret leakage (BR4.3, project.md Forbidden). If an audit record cannot be written for an allow, admission fails closed with a deny and clear condition; no allow is returned without a recorded auditable reason.

### WF-4 — Safe upgrade and CRD conversion (US1.4)

1. Operator upgrade starts an `UpgradeRecord` in `Pending`; pre-checks validate CRD schema compatibility, served/storage versions, and supported cluster version (BR4.1).
2. Old CRD versions within their `deprecationEndsAt` continue to be served; conversion webhook (controller-runtime hub/spoke) or documented stored-version strategy converts objects to the served version without data loss (BR4.2).
3. Existing tenants, policies, dashboards, and audit records are preserved; a documented post-upgrade smoke check runs. Only when preservation verification and smoke check pass does `UpgradeRecord.phase` become `Completed` (BR4.1).
4. At least two admission webhook replicas with leader election keep admission available during controller rollout; restarts route admission through surviving replicas and never fail open (BR4.3, BR1.2).
5. CI runs the kind/k3d upgrade fixture from the previous minor version and verifies preserved resources and post-upgrade health (BR4.4).
6. **Edge cases:** conversion failure → `UpgradeRecord.phase=Failed` with condition, no partial commit of incompatible objects; deprecated version past `deprecationEndsAt` → request rejected with clear version error (BR4.2).

### WF-5 — Degraded mode and safe uninstall (US1.5)

1. Operator reads `OperatorConfig.mode` (singleton, cluster-scoped).
2. `mode=degraded` sets `reconciliationPaused=true`; existing CRDs, policies, dashboards, and tenant data remain intact; a `Degraded=True` condition is set with reason (BR5.1).
3. `mode=uninstall` with `deletionRequested=false` performs managed uninstall; tenant data and audit records are retained and documentation for reclaiming them is surfaced in status/Events (BR5.2).
4. `mode=uninstall` with `deletionRequested=true` requires `deletionReason` and `deletionConsequencesAcknowledged=true` on `OperatorConfig`; the U1 lifecycle controller then creates and persists an immutable `AuditDecisionRecord` (`decisionType=UNINSTALL_DELETE`, actor, reason, consequences, timestamp) in U1's append-only operator decision log and records its `decisionId` on `OperatorConfig.status`. Without those fields or a persisted record, deletion is refused with a condition/Event (BR5.3).
5. With a valid persisted record, deletion proceeds in a documented order and the immutable `AuditDecisionRecord` remains as evidence; partial failure stops at the failed step with an explicit condition and no silent data loss (BR5.3). The record is U1's operator decision evidence and is distinct from U14 ComplianceMapper's `AuditRecord`; forwarding into U14's compliance trail is a cross-unit boundary not invented by U1 (see Cross-unit boundary notes).
6. **Edge cases:** toggling `degraded→normal` resumes reconciliation from current state without losing prior data; attempting to set `deletionRequested=true` without reason/consequences is rejected before any record is written; an audit store write failure blocks deletion with an explicit condition (BR5.1, BR5.3).

### WF-6 — U1 contribution to fleet visibility (US1.6)

1. One operator runs per cluster; each operator generates/persists a stable `clusterId`, its `aggregationApiVersion`, and exposes read-only cluster identity/status through Contract 7 (`/api/v1/operator/status` with clusters, workloads, operatorStatus, crdObjects, conditions) (BR6.1).
2. The operator never establishes write access or control-plane access to another cluster and rejects any cross-cluster mutation attempt (BR6.1).
3. U1 does not implement the central aggregation API or central dashboard: U7 AggregationAPI owns the versioned read-only federation API (Contracts 16, 17, 18, 29) and U8 DashboardUI owns the central dashboard display.
4. **Boundary handoff:** AC1.6.2 (unreachable/stale with timestamp while other clusters stay usable), AC1.6.3 (older API version skew detected/reported without corruption or silent drop), and AC1.6.4 (recovery refreshes data and clears stale) are handed to `u7-aggregation-api` in `traceability.json` (U7 is on US1.6's assigned-unit row). U1 supplies only the per-cluster identity/version/status fields those behaviours consume.
5. **Edge cases:** missing/invalid clusterId generation fails install validation with a clear condition; absent U7 federation is outside U1's failure domain and never blocks local operator health or admission.

### WF-7 — License compliance and release artifact verification (US11.1, US11.2; shared with U15)

1. Repository license metadata declares Apache-2.0 for operator and CLI; dependency scan checks licenses against the permissive allowlist and fails on AGPL-in-binary (BR1.5, BR1.6).
2. Any disallowed new dependency requires an approved exception with justification, owner, and expiry; expired or missing exception fails CI (BR1.7).
3. Release pipeline produces reproducible OCI image digest, Helm chart, plain manifests, SBOM, and signature/provenance attestation; no `latest` tags (BR1.8).
4. Air-gapped OCI bundle contains images, charts, and vulnerability DBs; import/refresh validates presence and schedule, with zero external network fetches (BR1.9, BR1.10).
5. **Edge cases:** AGPL-in-binary detection or license violation blocks release; missing bundle artifact or stale vulnerability DB fails bundle validation and surfaces the missing item (BR1.5, BR1.8, BR1.9).

## State machines

### SM-1 — OperatorConfig lifecycle

| Current state | Event / guard | Next state | Action |
|---|---|---|---|
| normal | mode set to degraded | degraded | reconciliationPaused=true; set Degraded condition; preserve data (BR5.1) |
| degraded | mode set to normal | normal | reconciliationPaused=false; reconcile current state; clear Degraded condition (BR5.1) |
| normal / degraded | mode set to uninstall, deletionRequested=false | uninstall (retain) | stop reconcile; retain tenant data/audit records; document reclaim (BR5.2) |
| uninstall (retain) | deletionRequested=true without deletionReason/deletionConsequencesAcknowledged | uninstall (retain), rejected transition | refuse deletion; record condition/Event; no record created (BR5.3) |
| uninstall (retain) | deletionRequested=true with reason + consequences acknowledged | uninstall (record created) | U1 controller writes immutable AuditDecisionRecord and sets OperatorConfig.status.deletionDecisionId (BR5.3) |
| uninstall (record created) | audit store write fails | uninstall (retain), rejected transition | refuse deletion; record condition/Event (BR5.3) |
| uninstall (record created) | AuditDecisionRecord persisted | uninstall (delete) | execute audited deletion order; preserve AuditDecisionRecord (BR5.3) |
| uninstall (delete) | re-install/new operator installed | normal | start fresh normal mode; old data only as explicitly deleted/preserved per records |

### SM-2 — UpgradeRecord lifecycle

| Current state | Event / guard | Next state | Action |
|---|---|---|---|
| Pending | start upgrade | Validating | validate CRD compatibility/deprecation windows (BR4.1, BR4.2) |
| Validating | validation fails | Failed | record condition; no destructive changes; attempt rollback if partial (BR4.1) |
| Validating | validation passes | Applying | apply CRDs/operator manifests; keep old versions served during window (BR4.1, BR4.2) |
| Applying | apply fails | Failed | record condition/Event; leave previous healthy state intact where possible (BR3.2, BR4.1) |
| Applying | apply completes | SmokeCheck | run documented smoke check; preserve-object verification (BR4.1) |
| SmokeCheck | checks pass | Completed | record preservedObjectsVerified=true, smokeCheckResult=Passed, completedAt (BR4.1) |
| SmokeCheck | checks fail | Failed | record smokeCheckResult=Failed and condition; block Completed (BR4.1) |

### SM-3 — ManagedCluster health status

| Current state | Event / guard | Next state | Action |
|---|---|---|---|
| Pending | reconciliation healthy & components ready | Ready | observedGeneration updated; Ready=True condition; event emitted (BR3.1) |
| Ready | transient/recoverable failure | Degraded | condition+event; backoff requeue (BR3.1, BR3.2) |
| Degraded | reconciliation succeeds | Ready | condition Ready=True; clear Degraded; event emitted (BR3.1) |
| any | terminal validation failure | Failed | condition+event; stop requeue for that failure (BR3.2) |
| Failed | spec corrected / generation changes | Ready/Degraded after reconcile | re-reconcile; update observedGeneration/conditions (BR3.1, BR3.2) |
| Ready/Degraded | mode degraded | Degraded (paused) | reconciliationPaused=true; preserve data (BR5.1) |
| Ready/Degraded | upgrade in progress | Upgrading | UpgradeRecord drives transitions; status exposes upgrading (BR4.1) |
| Upgrading | upgrade Completed | Ready | smoke check passed; conditions updated (BR4.1) |
| Upgrading | upgrade Failed | Failed | condition with failure; previous healthy state retained where possible (BR4.1) |

### SM-4 — Admission evaluation outcome (fail-closed)

| Current state | Event / guard | Next state | Action |
|---|---|---|---|
| request received | authenticated to webhook and evaluator reachable | evaluating | call policy/gate evaluation with request context |
| evaluating | evaluator returns allow | allow | write mandatory AuditDecisionRecord (ADMISSION_ALLOW) with reason; then response.allowed=true with uid/status (BR4.3, project.md Mandated) |
| evaluating | evaluator returns deny | deny | write mandatory AuditDecisionRecord (ADMISSION_DENY) with reason; then response.allowed=false with reason message and Event (BR4.3, project.md Mandated) |
| evaluating | evaluator unavailable/error/timeout | deny (fail closed) | write mandatory AuditDecisionRecord (ADMISSION_DENY) with failure reason; response.allowed=false; condition/Event; never allow; no retry from admission blocking path (project.md Forbidden; BR4.3) |
| allow/deny | AuditDecisionRecord write fails | deny (fail closed) | if audit write fails for allow, deny with clear audit-failure condition; never return allow without recorded auditable reason (BR4.3, project.md Mandated) |

## WF-8 — Least-privilege RBAC compliance (US4.6 cross-cutting with U2)

1. Each controller has a dedicated ServiceAccount bound only to resources it watches and verbs it uses; no cluster-admin binding is required for normal operation (BR7.1).
2. A documented RBAC matrix (component × resource × verb) is kept in the repository and tested in CI; adding a resource or verb without updating the matrix fails CI (BR7.2).
3. If a controller attempts an action outside its RBAC, the API returns Forbidden/Unauthorized; the controller wraps and classifies the authorization error, logs it with context, records an explicit condition/Event where applicable, and does not retry indefinitely (BR7.3).
4. **Edge cases:** RBAC drift between matrix and generated manifests fails CI; a permission removal makes the affected reconcile fail explicitly rather than panic or loop; authorization errors never include secret values (BR3.4, BR7.3).

## Cross-unit boundary notes
- U1 owns CRD framework, reconciliation, status/conditions, admission webhook server, discovery, operator config/degraded/uninstall, upgrades, operator decision audit record (`AuditDecisionRecord`), and the read-only operator status surface (Contract 7).
- U2 consumes Tenant/NamespaceMapping CRD framework via Contract 1; U3/U4/U5/U6 consume CRD schema and webhook registration via Contracts 2–6; U7 consumes U1 status/CRD objects via Contract 7; U15 packages U1's artifacts via Contract 28.
- Admission evaluation itself delegates to U5/U6 through their contracts; U1 always enforces fail-closed handling and records the mandatory auditable decision reason for every allow/deny on the webhook server path; U6/U5 own their respective policy/gate decisions and their audit events on Contracts 24/25 to U14.
- `AuditDecisionRecord` is U1's operator decision evidence (lifecycle/admission/security decisions persisted in U1's append-only operator decision log); it is distinct from U14 ComplianceMapper's `AuditRecord` compliance entity. Any forwarding of U1 records into U14's compliance audit trail is a cross-unit interface not defined in the current contract set and must not be invented here (recorded boundary note for later contract extension if needed).
- Fleet visibility: U1 exposes cluster identity/version/read-only status via Contract 7 only; U7 owns the central aggregation API (Contracts 16/17/18/29) and U8 the central dashboard; AC1.6.2–AC1.6.4 are handed to `u7-aggregation-api` in traceability.
- BuildManifestRef is shared with U15 (Contract 28); U1 contributes operator image repository/digest/version, CRD/RBAC/webhook manifest references, and license metadata; U15 owns Helm/manifests/OLM/SBOM/signature/bundle generation.

## Validation and non-functional alignment
- All conditions/events follow PascalCase naming and structured logging via `logr`, one line per reconcile outcome; no secrets in logs/events/conditions/error strings (FR15.5, NFR7.4). OperatorCondition shape matches Contracts 1/2/3/6 (required type/status; optional reason/message/lastTransitionTime; no observedGeneration inside condition).
- Controller-runtime envtest tests cover CRD reconciliation, generation/observedGeneration handling, ownership/conflict classification; unit tests cover error classification/backoff; kind/k3d e2e covers air-gapped install, upgrade fixture, and discovery within the 30-second discovery window; RBAC matrix/CI drift tests and authorization-error no-retry tests cover US4.6.
- RBAC matrix for each controller's ServiceAccount is least-privilege; no cluster-admin binding for normal operation; CI RBAC test enforces it (BR7.1–BR7.3).
