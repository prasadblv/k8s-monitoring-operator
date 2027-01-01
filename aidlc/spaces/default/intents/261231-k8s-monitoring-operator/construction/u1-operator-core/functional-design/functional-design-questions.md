# Functional Design — Questions (u1-operator-core)

## Sources
- [unit-of-work] Units Generation — unit-of-work.md (U1 OperatorCore definition, kind service, directory `platform/operator/`)
- [unit-of-work-story-map] Units Generation — unit-of-work-story-map.md (US1.1–US1.6, cross-cutting US1.1/US1.4/US1.6/US4.6)
- [stories] User Stories — stories.md (acceptance criteria AC1.1.1–AC1.6.4, AC4.6.1–AC4.6.3)
- [requirements] Requirements Analysis — requirements.md (FR1, FR2, FR5.1, FR7.5, FR16.2, NFR2.4, NFR3.2, NFR6.4/NFR6.5/NFR6.6, NFR7.4, NFR12)
- [components] Domain Design — components.md (OperatorCore: CRD framework, reconciliation loop, admission webhook server, status/conditions/events, port/adapter boundary)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1–7 CRD schemas/status, Contracts 16/29 AggregationAPI, Contract 28 build manifest, Contract 32 kernel interface)

## Confirmed context from prior stages
- Operator built with Open Operator SDK / controller-runtime (Go). CRDs in `api/v1alpha1/`, controllers in `internal/controller/`, no concrete adapter or cloud-provider SDK imported by core (port/adapter boundary, NFR8.4).
- CRD API group chosen in Contract Design: `monitoring.platform.io/v1alpha1` for Tenant, MonitoringStack, OTelCollector, VulnerabilityGatePolicy.
- Walking skeleton ON; U1 is the first Bolt (B01) and foundation Unit.
- Admission fail-closed: never admit when a security-gate check cannot complete (project.md Forbidden); always record an auditable reason for every security-gate decision (project.md Mandated); never link AGPL code into the operator binary.
- Supporting Kubernetes 1.27+, amd64/arm64; air-gapped install from offline OCI bundle; Helm 3, plain manifests, OLM bundle; GitOps compatible (AC1.1.2/AC1.1.4).
- Team test posture: Go table-driven unit tests + envtest controller/webhook integration tests; 80% line coverage floor; `go test -race`; golangci-lint/gosec/govulncheck.

---

## Q1. CRD API group, versioning, and conversion strategy

- **A. Single group `monitoring.platform.io/v1alpha1` with conversion webhook:** all CRDs use the single API group already declared in Contract Design; controller-runtime hub/spoke conversion supports future versions; old served versions remain until the published deprecation schedule ends, with a documented stored-version strategy.
- **B. Per-component API groups:** e.g. `tenancy.platform.io`, `monitoring.platform.io`, `security.platform.io`, `gate.platform.io` each with v1alpha1 and conversion webhook.
- **C. Single group without conversion webhook yet:** serve only `v1alpha1` and rely on stored-version strategy until a later version is introduced.
- **X.** Other (please specify)

[Answer]: 1

## Q2. Upgrade and post-upgrade smoke-check behaviour

- **A. Rolling upgrade with admission availability and CI upgrade fixture:** validate CRD compatibility before applying; run at least 2 admission webhook replicas with leader election so admission stays available during rollout and never fails open; documented automated post-upgrade smoke check verifies preserved objects and healthy API; CI has a kind upgrade test from the previous minor version (AC1.4.1–AC1.4.4).
- **B. Single-replica rolling upgrade with manual smoke check:** simpler rollout; admission availability during restart is best-effort; smoke check documented for manual execution.
- **C. Blue/green operator deployment with scripted smoke check:** deploy new version alongside old, switch traffic, run scripted health verification.
- **X.** Other (please specify)

[Answer]: 1

## Q3. Auto-discovery scope and refresh model

- **A. Watch-driven discovery with periodic full resync:** watch nodes, namespaces, workloads (Deployments, StatefulSets, DaemonSets, Pods, Services), storage classes, and CNI/CSI components detected by known signatures; update on watch events plus a full resync every 10 minutes; report discovered components and report unknown CNI/CSI as unsupported without failing discovery (AC1.2.1–AC1.2.3).
- **B. Startup-only discovery with manual resync:** discover once at operator start and when a resync is requested; no continuous watch updates.
- **C. Label-gated discovery:** discover only resources carrying an opt-in label; unknown CNI/CSI silently ignored.
- **X.** Other (please specify)

[Answer]: 1

## Q4. How should degraded mode and managed uninstall be controlled?

- **A. Declarative operator configuration:** a cluster-scoped `OperatorConfig` (or equivalent operator settings field) with `mode: normal | degraded | uninstall`; default managed uninstall retains tenant data and audit records; explicit deletion requires an explicit deletion field plus an auditable decision record and documented consequences (AC1.5.1–AC1.5.3).
- **B. Annotation/CLI toggle:** an annotation (e.g. `monitoring.platform.io/degraded=true`) or CLI command toggles degraded mode; uninstall handled by Helm hook with retention flag.
- **C. Deployment environment flag:** operator container env var `OPERATOR_MODE` toggled by restart; uninstall retention documented.
- **X.** Other (please specify)

[Answer]: 1

## Q5. What should U1 contribute to multi-cluster fleet visibility (US1.6)?

- **A. Cluster identity and read-only status surface only:** U1 exposes cluster identity/status via Contract 7 (operator status and CRD objects), ensures one operator per cluster and that no cluster needs write access to another; U7 owns the central aggregation API and U8 owns the central dashboard that queries it (FR1.6, ADR-001/ADR-002/ADR-006).
- **B. U1 owns a central cluster registry:** U1 stores cluster registrations and performs cross-cluster federation itself.
- **C. Defer fleet visibility entirely:** U1 exposes no fields for US1.6; U7/U8 define everything later.
- **X.** Other (please specify)

[Answer]: 1

## Q6. Error handling, status, and requeue conventions

- **A. Classified error handling with bounded backoff:** transient API errors (conflict/unavailable) requeue with exponential backoff capped at 5 minutes; terminal validation failures record a condition and Kubernetes Event and stop requeuing; errors wrap context (`%w`) and classify Kubernetes API errors; handlers never panic; admission fails closed on incomplete evaluation; messages state what failed, why, and what to do next without secrets (AC1.3.1–AC1.3.4).
- **B. Fixed-rate requeue for all errors:** requeue every 30 seconds for both transient and terminal errors; simpler but retries terminal errors indefinitely.
- **C. Default controller-runtime behaviour only:** no custom error classification or backoff tuning.
- **X.** Other (please specify)

[Answer]: 1

---

## Consolidated Summary Confirmation
- CRD API group/versioning: single group `monitoring.platform.io/v1alpha1` with controller-runtime conversion webhook; old served versions remain until the deprecation schedule ends, with a documented stored-version strategy [Q1].
- Upgrade/smoke check: rolling upgrade with at least 2 admission webhook replicas, leader election, never fail open; documented automated post-upgrade smoke check; CI kind upgrade test from the previous minor version [Q2].
- Discovery: watch-driven discovery of nodes, namespaces, workloads, services, storage classes, and CNI/CSI components by known signatures, with 10-minute full resync; unknown CNI/CSI reported unsupported without failing discovery [Q3].
- Degraded mode/uninstall: cluster-scoped `OperatorConfig` with `mode: normal|degraded|uninstall`; managed uninstall retains tenant data and audit records; explicit deletion requires an explicit deletion field plus an auditable decision record and documented consequences [Q4].
- Fleet visibility: U1 exposes cluster identity and read-only status via Contract 7; U7 owns the central aggregation API and U8 the central dashboard; one operator per cluster never needs write access to another cluster [Q5].
- Error handling: transient API errors requeue with exponential backoff capped at 5 minutes; terminal validation failures record a condition and Event and stop requeuing; errors wrap context and classify Kubernetes API errors; handlers never panic; admission fails closed; clear error messages without secrets [Q6].

- Looks correct
- Request changes

[Answer]: Looks correct
