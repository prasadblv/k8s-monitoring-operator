# User Stories — Kubernetes Monitoring Operator

## Sources
- [requirements] Requirements Analysis — requirements.md (FR1–FR16, NFR1–NFR12)
- [requirements-traceability] Requirements Analysis traceability.json (166 requirement IDs)
- [team-practices] Affirmed team practices — custom testing methodology (BDD scenarios before implementation for user-facing and security-gate behaviour), 80% coverage floor, supply-chain gates
- [intent-statement] Intent statement — personas, value streams, developer-experience and security focus
- [scope-document] Scope definition — phased v1 scope, value-first MVP
- [user-stories-questions] Q1–Q8 confirmed story plan answers

## How to read these stories
- **Story ID:** `US{epic}.{seq}` — grouped by capability epic.
- **Acceptance criteria ID:** `AC{epic}.{story-seq}.{criterion-seq}`.
- **Priority:** MoSCoW mapped to scope phases — Must Have = Phase 1 MVP, Should Have = Phase 2, Could Have = Phase 3 (Q5).
- **Format:** vertical slice "As a [persona], I want [goal], so that [benefit]"; acceptance criteria are Given/When/Then for user-facing and security-gate stories, checklist-style for remaining stories (Q4).
- **Traces to:** requirement IDs from Requirements Analysis; story→requirement coverage is recorded in `traceability.json`.

---

## Epic 1 — Operator Installation, Lifecycle & Upgrade

### US1.1 — Install the operator in an air-gapped cluster
**As a** platform/installation administrator (P8), **I want** to install the operator and its monitoring stack from Helm charts, plain manifests, or an OLM bundle using an offline OCI bundle, **so that** I can run the platform where internet access is unavailable.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR1.1, FR1.2, FR2.3, FR7.5, FR16.2, NFR3.2, NFR6.5, NFR6.6
- **Depends on:** none
- **Acceptance criteria:**
  - **AC1.1.1** — Given an air-gapped cluster with no internet access, when I install from the offline OCI bundle using Helm 3 (or plain manifests), then the operator and monitoring components start and report Ready without any outbound network call.
  - **AC1.1.2** — Given a supported cluster (Kubernetes 1.27+, amd64 or arm64), when I install via Helm, plain manifests, or the OLM bundle, then all CRDs, RBAC, and webhook configurations are installed, and generated manifests match CI drift checks.
  - **AC1.1.3** — Given the installed components, when I inspect their pod specifications, then they run distroless/minimal images as non-root with read-only root filesystems, dropped capabilities, seccomp/AppArmor profiles, and no hardcoded secrets.
  - **AC1.1.4** — Given ArgoCD or Flux manages the installation manifests, when the manifests are synced, then the installation converges to the same healthy state (GitOps-compatible).
- **INVEST notes:** Valuable to P8; small enough for a first milestone; independent of tenant workloads; testable via kind/k3d air-gapped install test.

### US1.2 — Auto-discover cluster resources
**As an** SRE / platform engineer (P1), **I want** the operator to automatically discover the cluster's nodes, namespaces, workloads, services, CNI/CSI components, and storage classes, **so that** I can see what is being monitored without manual inventory.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR1.5
- **Depends on:** US1.1
- **Acceptance criteria:**
  - **AC1.2.1** — Given a connected cluster, when the operator reconciles, then discovered resources appear with their kind, namespace, and status within the discovery window, with an up-to-date condition and event for discovery results.
  - **AC1.2.2** — Given resources added, changed, or removed, when the operator observes the change, then discovery updates without manual resync or restart.
  - **AC1.2.3** — Given a cluster containing Calico, Cilium, Rook/Ceph, or other CNI/CSI components, when discovery runs, then detected components are reported and unknown ones do not fail discovery.
- **INVEST notes:** Small, testable with envtest and kind; depends only on the operator core.

### US1.3 — See operator status, conditions, and events
**As an** SRE / platform engineer (P1), **I want** clear status conditions, Kubernetes Events, and safe retry semantics, **so that** I can tell whether the operator is healthy and what failed without reading logs.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR1.3, FR1.4, NFR2.4, NFR7.4
- **Depends on:** US1.1
- **Acceptance criteria:**
  - **AC1.3.1** — Given a managed object, when its generation changes, the controller reconciles and updates `observedGeneration` and `status.conditions` with PascalCase types and emits an Event for notable transitions.
  - **AC1.3.2** — Given a transient API failure (conflict/unavailable), when reconciliation fails, the controller requeues with backoff; given a terminal validation failure, it records a condition and Event and does not requeue indefinitely.
  - **AC1.3.3** — Given any reconciling or admitting request, when errors occur, the handler wraps them with context (`%w`), classifies Kubernetes API errors, never discards an error silently, and never panics.
  - **AC1.3.4** — Given an error condition, when I view it, the message states what failed, why, and what to do next, without leaking secrets.
- **INVEST notes:** Enables all other stories; testable with envtest negative paths.

### US1.4 — Upgrade the operator and CRDs safely
**As a** platform/installation administrator (P8), **I want** to upgrade the operator from the previous minor version with automatic CRD conversion and a post-upgrade smoke check, **so that** upgrades are seamless and preserve my tenants, policies, dashboards, and audit data.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR2.1, FR2.2, FR2.4, NFR12.1, NFR12.2, NFR12.3
- **Depends on:** US1.1, US1.3
- **Acceptance criteria:**
  - **AC1.4.1** — Given a cluster running the previous minor version with tenants, policies, dashboards, and audit records, when I upgrade to the new version, then all existing objects are preserved, CRDs convert to the served version, and a documented smoke check passes.
  - **AC1.4.2** — Given deprecated CRD versions, when a client uses an old version, then it is still served until the published deprecation schedule ends, and a conversion webhook (or documented stored-version strategy) preserves data.
  - **AC1.4.3** — Given running admission traffic during the controller rollout, when an operator replica restarts, then admission decisions remain available through another replica and never fail open.
  - **AC1.4.4** — Given an automated CI upgrade test from the previous minor version, when the test runs, then it verifies preserved resources and post-upgrade health (NFR12.3).
- **INVEST notes:** Testable via kind/k3d upgrade fixture; depends on CRD design.

### US1.5 — Degraded mode and safe uninstall
**As a** platform/installation administrator (P8), **I want** an explicit degraded or managed-uninstall mode that retains tenant data unless deletion is requested, **so that** removing or pausing the operator does not destroy tenant history.

- **Priority:** Should Have (Phase 2)
- **Traces to:** FR1.7
- **Depends on:** US1.1
- **Acceptance criteria:**
  - **AC1.5.1** — Given I put the operator in degraded mode, when reconciliation pauses, then existing CRDs, policies, dashboards, and tenant data remain intact and a condition states degraded mode.
  - **AC1.5.2** — Given I run managed uninstall without explicit deletion, when the operator is removed, then tenant data and audit records are retained and the documentation explains how to reclaim them.
  - **AC1.5.3** — Given explicit deletion is requested, when uninstall proceeds, then the deletion is preceded by an auditable decision record and documented consequences.
- **INVEST notes:** Small; testable in envtest/kind.

### US1.6 — Manage a multi-cluster fleet with one operator per cluster
**As an** SRE / platform engineer (P1), **I want** one operator per cluster and a central dashboard that aggregates clusters through a read-only versioned API, **so that** I can see the whole fleet without giving any cluster control over another.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR1.6, NFR6.4
- **Depends on:** US1.1, US1.2
- **Acceptance criteria:**
  - **AC1.6.1** — Given two or more clusters each running its own operator, when I open the central dashboard, then it aggregates them via each cluster's read-only, versioned aggregation API and never requires write access to another cluster.
  - **AC1.6.2** — Given a cluster becomes unreachable, when the central dashboard refreshes, then that cluster is shown as unreachable/stale with a timestamp and the remaining clusters stay usable.
  - **AC1.6.3** — Given a cluster runs an older aggregation API version, when the central dashboard queries it, then it detects the version skew, reports it clearly, and does not corrupt or silently drop the data.
  - **AC1.6.4** — Given a cluster recovers, when reachability returns, then its data refreshes and the stale indicator clears.
- **INVEST notes:** Depends on aggregation API design; testable with two kind clusters and a fault-injected network.

---

## Epic 2 — Monitoring Stack Management

### US2.1 — Deploy the full OSS monitoring stack by default
**As an** SRE / platform engineer (P1), **I want** the operator to deploy Grafana (separate deployment), Prometheus/Mimir, Loki, and Tempo by default, **so that** I get a complete monitoring stack without manual wiring.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR3.1, NFR6.7
- **Depends on:** US1.1
- **Acceptance criteria:**
  - **AC2.1.1** — Given a fresh installation, when I create a monitoring stack object, then the operator deploys Prometheus or Mimir, Loki, Tempo, and Grafana as separate deployments and reports each component's health.
  - **AC2.1.2** — Given Grafana is AGPL-licensed, when the stack is deployed, then Grafana runs as a separate service/deployment and is never linked into the operator binary.
  - **AC2.1.3** — Given the default stack is running, when I apply a pipeline configuration, then metrics, logs, and traces are stored and queryable end-to-end.
- **INVEST notes:** Vertical slice through operator controllers and stack manifests; testable in kind.

### US2.2 — Attach to an existing monitoring stack
**As an** SRE / platform engineer (P1), **I want** the operator to attach to an existing Grafana/Prometheus/Loki/Tempo stack instead of deploying a new one, **so that** I don't duplicate services.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR3.2
- **Depends on:** US1.1
- **Acceptance criteria:**
  - **AC2.2.1** — Given an existing stack with valid endpoints and credentials, when I configure attach mode, then the operator validates connectivity and marks the attachment Ready without deploying duplicate stack components.
  - **AC2.2.2** — Given invalid endpoints or rejected credentials, when I configure attach mode, then the resource reports a clear terminal condition with an actionable error and does not deploy a fallback stack.
  - **AC2.2.3** — Given attach mode is active, when tenant dashboards and rules are provisioned, then they target the attached stack's datasources and respect tenant isolation.
- **INVEST notes:** Testable against mocked endpoints and envtest.

### US2.3 — Provision datasources and dashboards as code
**As an** SRE / platform engineer (P1), **I want** datasources, starter dashboards, and a declarative dashboard catalog provisioned for the cluster → namespace/tenant → workload/service → pod/container hierarchy, **so that** teams get useful dashboards immediately and GitOps can manage them.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR3.3, FR3.5
- **Depends on:** US2.1, US1.2
- **Acceptance criteria:**
  - **AC2.3.1** — Given discovery has populated resources, when the stack is ready, then starter dashboards for nodes, namespaces, workloads, pods/containers, control-plane, and observability-pipeline health are provisioned and usable.
  - **AC2.3.2** — Given a declarative dashboard/datasource catalog managed in Git, when it changes, then the operator reconciles the change to Grafana and reports drift.
  - **AC2.3.3** — Given a tenant-scoped dashboard, when a tenant user opens it, then it shows only that tenant's data and supports the hierarchy drill-down.
- **INVEST notes:** Depends on Grafana provisioning; testable with a Grafana stub or live deployment.

### US2.4 — Manage alerting rules per tenant
**As an** SRE / platform engineer (P1), **I want** to manage Prometheus alerting rules and Alertmanager configuration with per-tenant namespacing and validation, **so that** alerting is reliable and does not leak across tenants.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR3.4
- **Depends on:** US2.1
- **Acceptance criteria:**
  - **AC2.4.1** — Given a valid rule set declared for a tenant, when I apply it, then the operator validates syntax and applies it namespaced to that tenant.
  - **AC2.4.2** — Given an invalid rule, when I apply it, then the operator rejects it with a terminal condition naming the error and does not modify the existing rules.
  - **AC2.4.3** — Given alerting rules are active, when a condition is met, then an alert fires and routes to the configured receiver within the alert-evaluation window.
- **INVEST notes:** Testable with rule unit tests and a mocked Alertmanager.

### US2.5 — Monitor CNI/CSI and cluster tools through adapters
**As an** SRE / platform engineer (P1), **I want** adapters for Cilium/Tetragon, Calico, and Rook/Ceph that collect CNI/CSI health and security signals, **so that** I can monitor and secure cluster networking and storage.

- **Priority:** Should Have (Phase 2)
- **Traces to:** FR3.6
- **Depends on:** US2.1, US3.1
- **Acceptance criteria:**
  - **AC2.5.1** — Given Cilium/Tetragon, Calico, or Rook/Ceph is present, when the corresponding adapter is enabled, then its health and security signals appear as metrics/logs/traces attributed to the cluster and namespace.
  - **AC2.5.2** — Given multiple adapters enabled, when one adapter is unavailable, then the others and core monitoring continue and the failed adapter reports status.
  - **AC2.5.3** — Given Portworx or another vendor CNI/CSI is present without an adapter, then it is reported as unsupported/unknown without erroring the stack.
- **INVEST notes:** Adapter-based; testable with mocked adapters and fixture CRDs.

### US2.6 — Basic FinOps cost allocation by tenant and namespace
**As a** FinOps analyst (P5), **I want** basic cost allocation per tenant and namespace computed from cluster usage metrics using a pluggable on-prem cost model, **so that** I can show teams their share of cluster cost without a commercial FinOps tool.

- **Priority:** Should Have (Phase 2)
- **Traces to:** FR3.7, NFR10.3
- **Depends on:** US2.3, US3.3
- **Acceptance criteria:**
  - **AC2.6.1** — Given usage metrics and a configured cost model, when allocation runs, then per-tenant and per-namespace cost figures are available in the dashboard and CLI.
  - **AC2.6.2** — Given a tenant with no usage data, when allocation runs, then the tenant is reported as zero/unknown with a clear reason, not a misleading value.
  - **AC2.6.3** — Given advanced FinOps dashboards are out of scope for v1, when I look at the FinOps surface, then only basic allocation views are present and no advanced FinOps dashboard suite is shipped.
- **INVEST notes:** Testable with a fixture cost model and sample metrics.

---

## Epic 3 — OpenTelemetry & Data Pipeline

### US3.1 — Manage OTel Collector, OTLP ingestion, sampling, and trace correlation
**As an** SRE / platform engineer (P1), **I want** the operator to manage OTel Collectors that receive OTLP metrics, logs, and traces with sampling and correlation, **so that** all telemetry flows into the platform consistently.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR4.1, FR4.7, NFR6.4
- **Depends on:** US1.1, US2.1
- **Acceptance criteria:**
  - **AC3.1.1** — Given a collector configuration, when the operator reconciles it, then OTel Collectors are deployed and accept OTLP over gRPC and HTTP, and are compatible with current stable OTel Collector/Operator conventions.
  - **AC3.1.2** — Given traces arrive, when sampling is configured (head or tail), then sampling is applied as declared and traces are correlated with metrics and logs by trace/resource identity.
  - **AC3.1.3** — Given the collector configuration is invalid, when I apply it, then the operator reports a terminal condition naming the error and leaves the previous healthy pipeline running.
- **INVEST notes:** Testable in kind with OTLP test clients.

### US3.2 — Auto-instrument Java, Python, Go, and Rust workloads
**As a** developer (P2), **I want** auto-instrumentation hooks applied declaratively to my workloads, **so that** I get traces and metrics without manually instrumenting every service.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR4.2
- **Depends on:** US3.1
- **Acceptance criteria:**
  - **AC3.2.1** — Given a workload in a tenant namespace with a supported language (Java, Python, Go, Rust), when I add the instrumentation declaration, then traces and metrics from that workload appear in the pipeline.
  - **AC3.2.2** — Given a workload without the instrumentation declaration, when it runs, then no instrumentation is injected and the workload is unaffected.
  - **AC3.2.3** — Given an unsupported language or image, when the declaration is applied, then the workload is not broken and a clear condition/event explains the unsupported instrumentation.
- **INVEST notes:** Testable with sample Java/Python/Go/Rust apps in kind.

### US3.3 — Query tenant-attributed telemetry
**As a** developer (P2), **I want** metrics, logs, and traces attributed to my tenant, cluster, namespace, workload, and pod, **so that** I can reliably scope and investigate my own services.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR4.3
- **Depends on:** US3.1, US4.1
- **Acceptance criteria:**
  - **AC3.3.1** — Given telemetry ingested for a workload, when I query it, then each point carries cluster, namespace, tenant, workload, and pod identity attributes.
  - **AC3.3.2** — Given two tenants, when tenant A queries telemetry, then tenant A never sees tenant B's points (enforced by tenant-scoping and verified by isolation tests).
  - **AC3.3.3** — Given tenant identity is missing from incoming telemetry, when ingestion occurs, then the platform attributes it per documented rules and never exposes it cross-tenant.
- **INVEST notes:** Security-relevant; BDD criteria; testable with tenant-isolation tests.

### US3.4 — Stream telemetry through pluggable adapters
**As a** data engineer (P6), **I want** streaming ingestion with pluggable adapters (Kafka, Kinesis-compatible endpoints) plus an offline/on-prem default profile, **so that** telemetry scales to high-volume environments without locking me into a cloud.

- **Priority:** Should Have (Phase 2)
- **Traces to:** FR4.4
- **Depends on:** US3.1
- **Acceptance criteria:**
  - **AC3.4.1** — Streaming ingestion uses a pluggable adapter interface with at least a Kafka adapter and an offline/on-prem default profile selectable per installation.
  - **AC3.4.2** — A Kinesis-compatible adapter exists for compatible endpoints and performs no required cloud call in the default profile.
  - **AC3.4.3** — Switching adapters does not change the application-facing telemetry APIs (FR9.1).
  - **AC3.4.4** — Adapter failures surface as metrics/conditions and do not drop buffered data or break the collector pipeline.
- **INVEST notes:** Checklist style for pipeline infrastructure; testable with containerised Kafka.

### US3.5 — Run batch analytics on pluggable OSS data backends
**As a** data engineer (P6), **I want** batch processing and analytics integration through pluggable backends with a default OSS profile (e.g., Mimir/Prometheus, ClickHouse, S3-compatible MinIO), **so that** large-scale analysis runs on-prem without cloud-managed services.

- **Priority:** Should Have (Phase 2)
- **Traces to:** FR4.5, NFR5.3
- **Depends on:** US3.4
- **Acceptance criteria:**
  - **AC3.5.1** — A pluggable backend interface exists for analytics/storage with the default OSS profile usable in an air-gapped environment.
  - **AC3.5.2** — Batch jobs can read telemetry from the default profile and write derived results, with backpressure and retry behaviour documented.
  - **AC3.5.3** — Backends can be swapped through configuration without changing the shared API or application-facing interfaces.
- **INVEST notes:** Testable with docker-compose/kind fixtures.

### US3.6 — Control high-cardinality time series
**As an** SRE / platform engineer (P1), **I want** adaptive sampling, relabeling/drop rules, downsampling, retention tiers, and configurable per-tenant cardinality limits, **so that** high-cardinality telemetry stays affordable and one tenant cannot degrade another.

- **Priority:** Should Have (Phase 2)
- **Traces to:** FR4.6, NFR5.2
- **Depends on:** US3.1, US4.4
- **Acceptance criteria:**
  - **AC3.6.1** — Given a tenant exceeding its cardinality limit, when ingestion continues, then excess series are handled per the declared policy (sampled/dropped with metrics) and other tenants are unaffected.
  - **AC3.6.2** — Given relabeling, downsampling, and retention-tier configuration, when rules are applied, then data is stored and aged out according to the tiers and remains queryable in the active tier.
  - **AC3.6.3** — Given a high-cardinality load test at the baseline scale, when it runs, then query/ingest targets remain within NFR1 limits and limits are enforced for each tenant.
- **INVEST notes:** Performance/NFR test tier; testable with load generator.

---

## Epic 4 — Multi-tenancy & Access Control

### US4.1 — Create and manage a Tenant CR with isolation
**As a** tenant administrator (P3), **I want** a first-class Tenant CR that defines namespace(s), RBAC, quotas, and monitoring data scoping, **so that** each tenant is isolated from creation.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR5.1
- **Depends on:** US1.1, US2.1
- **Acceptance criteria:**
  - **AC4.1.1** — Given a valid Tenant CR, when I create it, then the operator creates/links the tenant's namespace, RBAC, quotas, and data scoping and reports Ready.
  - **AC4.1.2** — Given an invalid Tenant CR (duplicate name, invalid quota), when I apply it, then admission/validation rejects it with a clear reason and no partial state is created.
  - **AC4.1.3** — Given two tenants, when resources are created in each, then each tenant's quotas and RBAC apply independently.
- **INVEST notes:** Core multi-tenancy story; BDD + envtest.

### US4.2 — Map existing namespaces to tenants
**As a** tenant administrator (P3), **I want** to map existing namespaces to a tenant without the Tenant CR owning the namespace, **so that** existing workloads join tenancy without being recreated.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR5.2
- **Depends on:** US4.1
- **Acceptance criteria:**
  - **AC4.2.1** — Given an existing namespace, when I map it to a tenant, then telemetry from that namespace is scoped to the tenant and the namespace's workloads remain running.
  - **AC4.2.2** — Given a namespace already owned by one Tenant CR, when another Tenant CR or mapping tries to claim it, then the conflicting request is rejected with a clear validation error and ownership does not change.
  - **AC4.2.3** — Given a namespace is both owned and mapped, when ownership/mapping conflict, then a defined precedence applies and the conflict is reported (documented in the tenant design).
- **INVEST notes:** Security-critical corner; BDD criteria; testable with envtest.

### US4.3 — Suspend or delete a tenant with defined data behaviour
**As a** tenant administrator (P3), **I want** suspend and delete actions to have explicit, documented effects on namespaces, workloads, and telemetry, **so that** I avoid accidental data loss or leaks.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR5.3
- **Depends on:** US4.1, US4.2
- **Acceptance criteria:**
  - **AC4.3.1** — Given a Tenant CR, when I suspend it, then the tenant's access and ingestion stop while data is retained per policy, and a condition states the suspended state.
  - **AC4.3.2** — Given a Tenant CR is deleted, when deletion runs, then namespaces/workloads and telemetry are retained by default (documented), and explicit deletion is required to remove tenant data.
  - **AC4.3.3** — Given explicit tenant data deletion is requested, when it executes, then the deletion is audited with an immutable record and per-tenant retention policy applies.
- **INVEST notes:** Safety-critical; BDD criteria; testable with envtest.

### US4.4 — Enforce per-tenant quotas and rate limits
**As a** tenant administrator (P3), **I want** per-tenant quotas and rate limits on ingestion volume, cardinality, and query concurrency, **so that** tenants stay within capacity and noisy neighbours are contained.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR5.4
- **Depends on:** US4.1, US3.3
- **Acceptance criteria:**
  - **AC4.4.1** — Given a tenant quota for ingestion/cardinality/query concurrency, when limits are exceeded, then requests are throttled/rejected per the policy with a clear error and metric.
  - **AC4.4.2** — Given one tenant exceeds its limits, when other tenants query/ingest, then their performance is unaffected (noisy-neighbour test).
  - **AC4.4.3** — Given quota changes, when I update the Tenant CR, then the new limits take effect and events record the change.
- **INVEST notes:** Testable with load/fixture; depends on US3.6 for cardinality.

### US4.5 — Enforce tenant isolation in every query path
**As a** security engineer / security lead (P4), **I want** tenant isolation enforced in Grafana, the aggregation API, CLI, and chatbot, proven by tenant-isolation tests, **so that** no tenant can see another tenant's data.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR5.5, NFR3.2
- **Depends on:** US4.1, US4.2, US7.1
- **Acceptance criteria:**
  - **AC4.5.1** — Given tenant A's user credentials, when they query metrics, logs, traces, or profiles through Grafana, API, CLI, or chatbot, then only tenant A data is returned and tenant B data is denied or absent.
  - **AC4.5.2** — Given a query without tenant scoping, when it reaches the platform, then the platform rejects it rather than defaulting to all tenants.
  - **AC4.5.3** — Given the CI tenant-isolation security test suite, when it runs, then it exercises every query path and fails if any cross-tenant access succeeds.
- **INVEST notes:** Security-gate BDD criteria; highest priority.

### US4.6 — Operate with least-privilege RBAC
**As a** security engineer / security lead (P4), **I want** the operator and its controllers to use least-privilege RBAC scoped to watched resources, with a documented matrix tested in CI, **so that** the platform cannot be abused as cluster-admin.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR6.1, FR6.4, NFR3.2
- **Depends on:** US1.1
- **Acceptance criteria:**
  - **AC4.6.1** — Operator ServiceAccounts are bound only to the resources each controller watches; no cluster-admin binding is required for normal operation (verified by a CI RBAC test).
  - **AC4.6.2** — A documented RBAC matrix (component × resource × verb) exists and is tested in CI; adding a new resource/verb without updating the matrix fails CI.
  - **AC4.6.3** — Given a controller attempts an action outside its RBAC, when it runs, then it fails explicitly and logs the authorization error without retrying indefinitely.
- **INVEST notes:** Checklist + CI RBAC test; depends on controllers.

### US4.7 — Access data through Kubernetes RBAC-mapped roles
**As a** developer (P2), **I want** dashboard and CLI access mapped to viewer/operator/admin roles backed by Kubernetes RBAC and my kubeconfig/OIDC identity, **so that** I get the right level of access without separate accounts.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR6.2, FR6.3
- **Depends on:** US7.1, US4.1
- **Acceptance criteria:**
  - **AC4.7.1** — Given my Kubernetes identity and role binding (viewer/operator/admin), when I call the API via dashboard or CLI, then every request is authorized against Kubernetes RBAC and audited.
  - **AC4.7.2** — Given I have viewer access, when I attempt a write/administrative action via CLI or dashboard, then it is denied with a clear authorization error.
  - **AC4.7.3** — Given my role changes, when RBAC is updated, then my effective permissions reflect the change on the next request.
- **INVEST notes:** Testable with envtest/API integration tests.

---

## Epic 5 — Extensible Security Framework

### US5.1 — Define and enforce security policies declaratively
**As a** security engineer / security lead (P4), **I want** to define security policies as CRDs enforced through admission webhooks and/or policy engines (OPA Gatekeeper/Kyverno adapters or native checks), **so that** Kubernetes operations follow organisational policy.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR7.1
- **Depends on:** US1.1, US4.1
- **Acceptance criteria:**
  - **AC5.1.1** — Given a supported policy type (pod security, workload admission, registry allowlist, image provenance), when I create a policy object, then it is enforced at admission for the selected scope (tenant/cluster).
  - **AC5.1.2** — Given a workload violating an active policy, when admission evaluates it, then the request is denied with a message naming the policy and reason.
  - **AC5.1.3** — Given a policy engine adapter (OPA Gatekeeper/Kyverno/native), when configured, then policies are evaluated through that adapter and unsupported policy kinds are rejected at validation.
- **INVEST notes:** Security gate; BDD criteria; testable with envtest admission tests.

### US5.2 — Extend security checks through the SPI
**As a** security engineer / security lead (P4), **I want** documented extension points (SPI) for custom security checks, policy evaluators, scanners, and external security frameworks, **so that** we can integrate our own tooling without forking the operator.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR7.2, FR16.3
- **Depends on:** US5.1
- **Acceptance criteria:**
  - **AC5.2.1** — The SPI defines documented interfaces for security checks, policy evaluators, and scanner adapters, each with at least one reference implementation and contract tests.
  - **AC5.2.2** — A custom check/plugin can be configured and invoked at admission, with its result feeding the admission decision and audit record.
  - **AC5.2.3** — A failing or unavailable plugin cannot silently allow admission; the outcome follows the configured fail-closed policy.
- **INVEST notes:** Checklist + contract tests.

### US5.3 — Secure-by-default admission controls per tenant/cluster
**As a** security engineer / security lead (P4), **I want** secure-by-default admission controls (pod security mapping, image provenance/signature verification, allowlists/denylists) configurable per tenant/cluster, **so that** clusters are protected without manual hardening.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR7.3, NFR3.5
- **Depends on:** US5.1
- **Acceptance criteria:**
  - **AC5.3.1** — Given a fresh install, when a privileged or unsigned workload is submitted, then secure-by-default controls deny it with a clear reason unless the tenant/cluster policy explicitly permits it.
  - **AC5.3.2** — Given an allowlist/denylist configuration for a tenant, when a workload is admitted, then the list is enforced for that tenant only.
  - **AC5.3.3** — Given image signature/provenance verification is enabled, when an unsigned or untrusted image is submitted, then admission denies it and records the verification result.
- **INVEST notes:** BDD criteria; testable with envtest webhooks and signature fixtures.

### US5.4 — Audit every admission and policy decision
**As a** security engineer / security lead (P4), **I want** an immutable, auditable record for every admission and policy decision with the policy evaluated, inputs, outcome, and reason, **so that** decisions can be reviewed and attested.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR7.4, NFR3.7
- **Depends on:** US5.1
- **Acceptance criteria:**
  - **AC5.4.1** — Given any admission or policy decision (allow or deny), when it is made, then an append-only audit record is written containing policy ID, inputs, outcome, timestamp, and reason.
  - **AC5.4.2** — Given an audit record, when any user or operator tries to modify or delete it, then the platform rejects the change (immutable, tamper-evident).
  - **AC5.4.3** — Given an auditor queries decisions for a tenant/time range, when the query runs, then matching records are returned via the API/CLI/dashboard.
- **INVEST notes:** Security-gate BDD criteria; depends on audit storage design.

### US5.5 — Run the eBPF agent as an isolated, minimal component
**As a** platform/installation administrator (P8), **I want** the eBPF agent (when enabled) to run as a separately scoped, minimal, privileged DaemonSet isolated from the operator control plane, **so that** privileged access is limited to the smallest required surface.

- **Priority:** Should Have (Phase 2)
- **Traces to:** FR7.6, NFR3.2
- **Depends on:** US1.1, US3.1
- **Acceptance criteria:**
  - **AC5.5.1** — The eBPF agent is a separate DaemonSet with its own ServiceAccount, minimal capabilities/privileges, and isolation from the operator's RBAC.
  - **AC5.5.2** — The agent only runs where explicitly enabled; disabling it leaves the rest of the platform unaffected.
  - **AC5.5.3** — The agent's privileges and image hardening are documented and validated by a security test.
- **INVEST notes:** Checklist; depends on eBPF profiling design.

### US5.6 — Integrate cyber-security intelligence feeds and posture scans
**As a** security engineer / security lead (P4), **I want** offline-capable feeds (NVD, GitHub Advisory, MITRE ATT&CK) and posture/compliance scanners usable against the cluster, **so that** I can test and improve the cluster's security posture without internet access.

- **Priority:** Should Have (Phase 2)
- **Traces to:** FR7.7, NFR3.6, NFR6.6
- **Depends on:** US5.1, US6.2
- **Acceptance criteria:**
  - **AC5.6.1** — Given an offline mirror of the feeds, when the platform is configured, then feeds refresh on schedule and are available in air-gapped clusters.
  - **AC5.6.2** — Given a posture scan request, when it runs, then findings are reported in the dashboard/CLI and audit trail with severity and remediation guidance.
  - **AC5.6.3** — Given a feed is stale or unavailable, when scans run, then the staleness is surfaced clearly and the platform does not silently treat it as current.
- **INVEST notes:** Testable with fixture feed mirrors.

---

## Epic 6 — Vulnerability Analysis & Agentic Gated Deployment

### US6.1 — Scan container images at admission with SBOM support
**As a** security engineer / security lead (P4), **I want** the operator to analyze container images at admission using a pluggable scanner adapter and produce/consume SBOM data, **so that** vulnerabilities are caught before workloads are admitted.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR8.1
- **Depends on:** US5.1
- **Acceptance criteria:**
  - **AC6.1.1** — Given a workload with a container image, when admission evaluates it, then the configured scanner adapter (e.g., Trivy or Grype) produces a vulnerability result and an SBOM, and the result feeds the gate decision.
  - **AC6.1.2** — Given the scanner adapter is swapped via configuration, when admission runs, then the gate uses the new adapter without code changes.
  - **AC6.1.3** — Given a scanner error or timeout, when admission evaluates, then the outcome follows the fail-closed policy and the failure is recorded.
- **INVEST notes:** Security gate; BDD criteria; testable with fixture images.

### US6.2 — Cache scan results and refresh the vulnerability database offline
**As an** SRE / platform engineer (P1), **I want** scan results cached by image digest with a TTL and invalidated when the vulnerability database updates, and the database refreshable from an offline mirror, **so that** admission is fast and air-gapped clusters stay current.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR8.2, FR8.3, NFR6.6
- **Depends on:** US6.1
- **Acceptance criteria:**
  - **AC6.2.1** — Given the same image digest is admitted again within the TTL, when the gate runs, then the cached result is used without re-scanning and is recorded as cached.
  - **AC6.2.2** — Given the vulnerability database updates, when the update is applied, then cached results affected by the update are invalidated and the next admission re-scans.
  - **AC6.2.3** — Given an air-gapped cluster with an offline database mirror, when the scheduled refresh runs, then the database updates and its version/freshness is reported; a stale database is visibly flagged.
- **INVEST notes:** Testable with fixture DB snapshots.

### US6.3 — View vulnerability results in dashboard and CLI
**As a** developer (P2), **I want** to see vulnerability scan results with severity breakdown, affected packages, fix availability, and per-image history, **so that** I know what to fix and why a deployment was blocked.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR8.4
- **Depends on:** US6.1, US7.1, US8.1
- **Acceptance criteria:**
  - **AC6.3.1** — Given a scanned image, when I open its results in the dashboard or CLI, then I see severity breakdown, affected packages, fix availability, and scan history by digest.
  - **AC6.3.2** — Given a blocked deployment, when I inspect the decision, then I see the specific vulnerabilities that caused the block and the policy applied.
  - **AC6.3.3** — Given a waiver, when I view results, then waived findings are clearly distinguished from unwaived ones and show the waiver expiry.
- **INVEST notes:** BDD for user flows; testable against fixture scan data.

### US6.4 — Fail-closed gate blocks Critical/High vulnerabilities by default
**As a** security engineer / security lead (P4), **I want** the admission gate to fail closed and block workloads with Critical/High vulnerabilities by default, configurable per tenant and cluster, **so that** vulnerable containers do not reach the cluster unless policy allows.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR8.5, NFR3.1
- **Depends on:** US6.1, US4.1
- **Acceptance criteria:**
  - **AC6.4.1** — Given default policy, when a workload with a Critical or High vulnerability is submitted to a tenant, then admission denies it with the severity, affected packages, and policy reason.
  - **AC6.4.2** — Given a tenant/cluster policy that permits High (not Critical), when a workload with only High findings is submitted, then it is admitted and the exception is recorded.
  - **AC6.4.3** — Given a clean image, when submitted, then admission allows it and records the decision.
- **INVEST notes:** Security gate BDD; testable via envtest webhook.

### US6.5 — Deny admission with an auditable reason when a check cannot complete
**As a** developer (P2), **I want** a denial that clearly states the gate could not complete and why, **so that** I know it is an infrastructure issue rather than a vulnerability in my image.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR8.6, NFR3.1
- **Depends on:** US6.1, US6.4
- **Acceptance criteria:**
  - **AC6.5.1** — Given the scanner, database, or policy evaluation is unavailable or times out, when admission evaluates, then the request is denied (fail-closed) with an auditable reason stating the incomplete check, unless explicit policy says otherwise.
  - **AC6.5.2** — Given an explicit policy that allows admission on incomplete check (configured), when the check cannot complete, then admission is allowed and the exception is prominently recorded in the audit trail.
  - **AC6.5.3** — Given repeated incomplete checks, when the gate recovers, then admission resumes normally and the incident is visible in gate metrics/events.
- **INVEST notes:** Security gate BDD; highest priority; testable with fault-injected scanner.

### US6.6 — Time-boxed waivers and explicit emergency bypass
**As a** security engineer / security lead (P4), **I want** time-boxed waivers with justification, owner, scope, and automatic expiry, plus an explicit emergency bypass only via policy, **so that** exceptions are controlled and auditable.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR8.7, FR8.8, NFR3.7
- **Depends on:** US6.4
- **Acceptance criteria:**
  - **AC6.6.1** — Given a waiver with justification, owner, scope, and expiry, when a matching workload is admitted before expiry, then admission is allowed and the waiver is referenced in the decision.
  - **AC6.6.2** — Given a waiver has expired, when a matching workload is submitted, then the gate denies it and the expired waiver is not honored.
  - **AC6.6.3** — Given the default policy, when an emergency bypass is attempted, then it is denied unless the bypass is explicitly enabled by policy configuration; when enabled and used, it is recorded as an auditable decision and reviewable in reports.
- **INVEST notes:** Security gate BDD; testable with time-travel/fixture expiry.

### US6.7 — Manage gate policy declaratively with audited changes
**As a** security engineer / security lead (P4), **I want** gate policies expressed as CRDs managed through GitOps with validation and an audit trail for every change, **so that** policies are reviewable and cannot drift.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR8.9, NFR3.7
- **Depends on:** US6.4
- **Acceptance criteria:**
  - **AC6.7.1** — Given a gate policy CRD in Git, when it is applied, then it is validated, activated, and the policy change is recorded in the audit trail with actor and diff summary.
  - **AC6.7.2** — Given an invalid policy CRD, when applied, then admission of the policy is rejected with a clear error and the previous policy remains active.
  - **AC6.7.3** — Given a policy change, when I view the audit history, then I can see previous and current policy for a tenant/cluster.
- **INVEST notes:** Security gate BDD; testable with envtest.

---

## Epic 7 — Unified Dashboard

### US7.1 — One shared, versioned, tenant-aware API
**As a** developer (P2), **I want** the dashboard, CLI, and CRDs to share one versioned API surface with RBAC and pagination, **so that** every client sees the same data consistently and no private backdoors exist.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR9.1, FR9.2
- **Depends on:** US1.1, US4.1
- **Acceptance criteria:**
  - **AC7.1.1** — The dashboard, CLI, and CRDs all call the same versioned API; no client has a private data path (verified by contract tests).
  - **AC7.1.2** — Every API list/query is tenant-aware and RBAC-enforced, supports pagination/filtering, and returns consistent error shapes.
  - **AC7.1.3** — Given an API version is deprecated, when a client calls it, then it is served per the deprecation policy with a documented migration path.
- **INVEST notes:** Checklist + contract tests.

### US7.2 — Follow a guided happy path from install to investigation
**As an** SRE / platform engineer (P1), **I want** a guided flow: install → connect cluster → auto-discover → monitoring dashboard → investigate, **so that** I reach value quickly.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR10.1, NFR7.2
- **Depends on:** US7.1, US1.2, US2.3
- **Acceptance criteria:**
  - **AC7.2.1** — Given a connected cluster, when I open the dashboard for the first time, then I am guided through connect, discovery progress, and the first monitoring dashboard with clear next steps.
  - **AC7.2.2** — Given setup steps are incomplete, when I view the dashboard, then remaining steps are shown with actionable errors and links to fix them.
  - **AC7.2.3** — Given a supported air-gapped environment and documented prerequisites, when a new user follows the quickstart, then they reach a working monitoring dashboard within 15 minutes (usability test).
- **INVEST notes:** BDD for user flows; testable with Playwright/usability test.

### US7.3 — Navigate the telemetry hierarchy
**As a** developer (P2), **I want** to drill from cluster → namespace/tenant → workload/service → pod/container → telemetry (metrics, logs, traces, profiles, vulnerabilities), **so that** I can locate the source of an issue quickly.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR10.2
- **Depends on:** US7.2, US3.3
- **Acceptance criteria:**
  - **AC7.3.1** — Given discovered resources, when I select a cluster, namespace/tenant, workload/service, or pod/container, then the view shows its associated metrics, logs, traces, profiles (when available), and vulnerabilities.
  - **AC7.3.2** — Given a tenant-scoped user, when they navigate the hierarchy, then only their tenant's resources are shown.
  - **AC7.3.3** — Given no telemetry exists for a selected resource, when I open the view, then an explicit empty state explains why and what to check.
  - **AC7.3.4** — Given telemetry is being fetched for a selected resource, when the view loads, then a loading indicator is shown and is replaced by data or an empty state on completion.
- **INVEST notes:** BDD for navigation flows; testable with Playwright.

### US7.4 — See security posture and gate decisions in the dashboard
**As a** security engineer / security lead (P4), **I want** the dashboard to surface policy violations, vulnerability scan results, gate decisions (allowed/blocked/waived), and audit history, filterable by tenant and cluster, **so that** I can monitor security posture continuously.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR10.3
- **Depends on:** US6.4, US7.1
- **Acceptance criteria:**
  - **AC7.4.1** — Given scan results, gate decisions, and policy violations exist, when I open the security view, then I can filter by tenant, cluster, outcome, and time range.
  - **AC7.4.2** — Given a blocked decision, when I select it, then I see the policy, findings, and audit record details.
  - **AC7.4.3** — Given a waived or bypassed decision, when I filter for exceptions, then they are clearly shown with waiver owner and expiry.
- **INVEST notes:** BDD for security view; testable with fixture data.

### US7.5 — Use the dashboard on a small laptop and the CLI on a terminal
**As a** developer (P2) and SRE/platform engineer (P1), **I want** the dashboard responsive down to small-laptop viewports and the CLI fully usable in terminal-only workflows, **so that** I can work in any environment.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR10.4, NFR7.1
- **Depends on:** US7.2, US8.1
- **Acceptance criteria:**
  - **AC7.5.1** — Given a 13-inch laptop viewport, when I use the dashboard, then all primary workflows remain usable without horizontal scrolling or hidden controls.
  - **AC7.5.2** — Given a terminal-only environment, when I use the CLI, then I can perform monitoring, investigation, and gate-inspection workflows without the dashboard.
  - **AC7.5.3** — Given a screen reader and keyboard-only input, when I operate the dashboard, then all interactive elements have accessible names, focus order, and announcements (WCAG 2.1 AA, paired with US7.6).
- **INVEST notes:** Accessibility/usability testable; pairs with US7.6.

### US7.6 — Accessible dashboard (WCAG 2.1 AA)
**As a** developer (P2) and SRE/platform engineer (P1), **I want** a dashboard that conforms to WCAG 2.1 AA with keyboard-only operation and screen-reader support, **so that** I can use it regardless of ability.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR10.5, NFR7.1
- **Depends on:** US7.2
- **Acceptance criteria:**
  - **AC7.6.1** — Given keyboard-only input, when I navigate any dashboard workflow, then focus is visible, logical, and never trapped; all actions are reachable.
  - **AC7.6.2** — Given a screen reader, when I open a view, then labels, landmarks, live regions, and table headers are announced correctly.
  - **AC7.6.3** — Given color/contrast and reduced-motion preferences, when I view the dashboard, then contrast meets WCAG 2.1 AA and animations respect reduced motion.
- **INVEST notes:** BDD/accessibility tests (axe/Playwright + manual audit).

### US7.7 — Ask the LLM chatbot in the dashboard with citations
**As a** developer (P2), **I want** an LLM chatbot in the dashboard that answers questions from cluster telemetry, policies, and docs with citations, **so that** I can investigate without knowing every query language.

- **Priority:** Should Have (Phase 2)
- **Traces to:** FR10.6, FR12.3, NFR11.1
- **Depends on:** US7.1, US9.1, US9.2
- **Acceptance criteria:**
  - **AC7.7.1** — Given the AI model is configured, when I ask a question about my tenant's telemetry or a gate decision, then the answer cites the metrics/logs/traces/policy records used.
  - **AC7.7.2** — Given no model is configured or available, when I open the chatbot, then it is clearly disabled with a status and the rest of the dashboard is unaffected.
  - **AC7.7.3** — Given I ask about insufficient data, when the chatbot answers, then it states uncertainty or abstains rather than fabricating.
- **INVEST notes:** BDD for chatbot; depends on AI platform stories.

---

## Epic 8 — CLI

### US8.1 — Operate and investigate through the CLI
**As an** SRE / platform engineer (P1), **I want** a CLI covering install/connect, discovery, status/health, telemetry investigation, vulnerabilities and gate decisions, waivers, and the chatbot, all over the shared API, **so that** I can work from a terminal and script automation.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR11.1
- **Depends on:** US7.1
- **Acceptance criteria:**
  - **AC8.1.1** — Given a connected cluster, when I run the CLI commands for connect, discover, status, and health, then I get the same data as the dashboard over the shared API.
  - **AC8.1.2** — Given a tenant-scoped identity, when I run investigate/vulnerability/gate/waiver commands, then results are scoped and authorized exactly as in the dashboard.
  - **AC8.1.3** — Given the chatbot is enabled in the API, when I run the CLI chatbot command, then I get the same grounded responses with citations.
  - **AC8.1.4** — Given CLI output conveys status (ok/warning/error), when it is printed, then status is never indicated by color alone; a text label or symbol accompanies color.
- **INVEST notes:** CLI BDD; testable against a running API stub/envtest.

### US8.2 — Use the CLI offline and in scripts
**As an** SRE / platform engineer (P1), **I want** the CLI to work offline against a local kubeconfig and in air-gapped clusters, with JSON/YAML output and shell completion, **so that** it fits automation and disconnected environments.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR11.2
- **Depends on:** US8.1
- **Acceptance criteria:**
  - **AC8.2.1** — Given a kubeconfig with no internet access, when I run the CLI, then commands work against the local cluster.
  - **AC8.2.2** — Given `-o json` or `-o yaml`, when I run a command, then output is stable, machine-readable, and documented.
  - **AC8.2.3** — Given a shell, when I install completions, then completion works for bash/zsh (and fish where supported).
- **INVEST notes:** Checklist + CLI integration tests.

### US8.3 — Confirm destructive or policy-changing CLI actions
**As a** security engineer / security lead (P4), **I want** destructive or policy-changing CLI operations to require explicit confirmation and produce an auditable decision, **so that** accidental or unauthorized changes are prevented.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR11.3
- **Depends on:** US8.1
- **Acceptance criteria:**
  - **AC8.3.1** — Given a destructive or policy-changing command (e.g., waiver creation, policy change, bypass config), when I run it without confirmation, then it is refused or prompts for explicit confirmation (and honors non-interactive flags with explicit consent).
  - **AC8.3.2** — Given I confirm the action, when it executes, then the decision is recorded in the audit trail with actor, action, and reason.
  - **AC8.3.3** — Given I lack the required RBAC role, when I attempt the action, then it is denied before any change occurs.
- **INVEST notes:** Security-gate BDD; testable with CLI integration tests.

---

## Epic 9 — AI Agents, eBPF Profiling & RAG

### US9.1 — Configure pluggable LLM provider with graceful degradation
**As an** SRE / platform engineer (P1), **I want** a pluggable LLM/embedding provider (local OpenAI-compatible endpoint or optional remote API) with clear status when unavailable, **so that** AI features fit air-gapped clusters and never break core monitoring.

- **Priority:** Should Have (Phase 2)
- **Traces to:** FR12.1, FR12.2, NFR2.3, NFR11.5
- **Depends on:** US1.1, US5.1
- **Acceptance criteria:**
  - **AC9.1.1** — Given a local OpenAI-compatible endpoint (e.g., vLLM/Ollama) or optional remote API configuration, when I apply it, then the AI layer connects and reports readiness without requiring cloud access.
  - **AC9.1.2** — Given no model is configured or the endpoint is unreachable, when I use the platform, then AI features are hidden/disabled with a clear status, and monitoring, security, and gating are unaffected.
  - **AC9.1.3** — Given an AI feature is disabled by policy for a tenant/cluster, when a user looks for it, then its disabled status is visible in the dashboard and CLI.
- **INVEST notes:** BDD for degradation; testable with a local model stub.

### US9.2 — Grounded AI answers with citations and uncertainty
**As a** developer (P2), **I want** AI answers to cite the telemetry, policy, and document sources they use and to state uncertainty when evidence is insufficient, **so that** I can trust and verify the guidance.

- **Priority:** Should Have (Phase 2)
- **Traces to:** FR12.3, NFR11.1
- **Depends on:** US9.1, US3.3
- **Acceptance criteria:**
  - **AC9.2.1** — Given a question answerable from retrieved data, when the AI responds, then it includes references to the metrics/logs/traces/policy/document sources used.
  - **AC9.2.2** — Given insufficient or absent evidence, when the AI answers, then it abstains or explicitly states low confidence rather than fabricating specifics.
  - **AC9.2.3** — Given a cited source, when I follow the citation, then the underlying data is accessible to me under my tenant/RBAC permissions.
- **INVEST notes:** BDD; evaluated by AI evaluation harness (US9.3).

### US9.3 — AI safety, prompt-injection defences, air-gapped isolation, and evaluation harness
**As a** security engineer / security lead (P4), **I want** AI features to treat telemetry and documents as untrusted data, make no outbound calls in local mode, require human approval for actions, and be evaluated in CI, **so that** AI cannot be turned into an attack path.

- **Priority:** Should Have (Phase 2)
- **Traces to:** FR12.4, FR12.5, NFR11.2, NFR11.3, NFR11.4
- **Depends on:** US9.1
- **Acceptance criteria:**
  - **AC9.3.1** — Given a prompt-injection attempt embedded in a log line or document, when the AI processes it, then it is treated as data: no secret exfiltration, no cluster-changing action executed, and the attempt is handled safely.
  - **AC9.3.2** — Given local/air-gapped mode, when AI features run, then no outbound network call is made and model/embedding endpoints are configurable and documented.
  - **AC9.3.3** — Given an AI-proposed action, when it would change the cluster, then it is presented for explicit human approval and never auto-executed.
  - **AC9.3.4** — Given the AI evaluation suite (groundedness, citation coverage, refusal rate), when CI runs, then regressions are reported and gated against a baseline.
- **INVEST notes:** Security-gate BDD for AI; the highest-priority safety requirements.

### US9.4 — Cross-language performance-analysis agents
**As a** developer (P2), **I want** AI agents that analyze Java, Python, Go, and Rust application performance from metrics, traces, logs, and profiles, **so that** I get explainable bottleneck and regression findings.

- **Priority:** Could Have (Phase 3)
- **Traces to:** FR13.1, FR13.2
- **Depends on:** US9.2, US3.1, US9.5
- **Acceptance criteria:**
  - **AC9.4.1** — Given telemetry for a Java, Python, Go, or Rust service, when the analysis agent runs, then it identifies performance bottlenecks or regressions with evidence (service/workload, metric/trace references).
  - **AC9.4.2** — Given a finding, when I review it, then it includes affected service, evidence, and a suggested remediation, and no workload is modified automatically.
  - **AC9.4.3** — Given insufficient telemetry, when the agent runs, then it reports that it cannot conclude rather than fabricating a finding.
- **INVEST notes:** BDD with fixture telemetry; tournament/eval harness.

### US9.5 — eBPF profiling integrated with OpenTelemetry, with graceful fallback
**As an** SRE / platform engineer (P1), **I want** eBPF-based profiling integrated with OTel that requires kernel 5.4+ with BTF and degrades gracefully otherwise, with profiles correlated to traces, metrics, and logs, **so that** deep performance insight is available where the kernel supports it and nothing breaks where it does not.

- **Priority:** Should Have (Phase 2)
- **Traces to:** FR13.3, FR13.4, NFR6.2, NFR2.3
- **Depends on:** US5.5, US3.1
- **Acceptance criteria:**
  - **AC9.5.1** — Given a node with Linux kernel 5.4+ and BTF, when eBPF profiling is enabled, then profiles are collected (CO-RE) and linked to OTel traces/metrics/logs by identity.
  - **AC9.5.2** — Given a node without BTF or with kernel < 5.4, when the platform runs, then eBPF profiling is disabled with a clear status and OTel SDK instrumentation remains the fallback.
  - **AC9.5.3** — Given profiles are collected, when I view them in the dashboard or CLI, then they are correlated with the corresponding traces/metrics/logs.
- **INVEST notes:** Testable in a kind cluster with BTF-enabled kernel and a non-BTF fixture.

### US9.6 — RAG pipeline for large-scale analysis
**As a** data engineer (P6), **I want** a RAG pipeline that incrementally indexes telemetry summaries, policy/audit records, and documentation into a cluster-local vector store, scales horizontally, and works air-gapped, **so that** large-scale analysis is possible without cloud dependencies.

- **Priority:** Could Have (Phase 3)
- **Traces to:** FR14.1, FR14.2, NFR5.1
- **Depends on:** US3.5, US9.1
- **Acceptance criteria:**
  - **AC9.6.1** — Given documents and telemetry summaries, when indexing runs incrementally, then new/updated content is embedded into the cluster-local vector store and stale content is updated or removed.
  - **AC9.6.2** — Given available compute/storage, when worker replicas are added, then indexing throughput scales per the documented target (≥ 70% efficiency at 4 workers in the benchmark).
  - **AC9.6.3** — Given an air-gapped cluster, when RAG runs, then it uses local embedding endpoints and the local vector store with no external network calls.
- **INVEST notes:** Benchmark-testable; depends on backend choices.

### US9.7 — Tenant-scoped RAG retrieval
**As a** security engineer / security lead (P4), **I want** RAG retrieval scoped to the requesting tenant, **so that** a tenant's queries never retrieve another tenant's data.

- **Priority:** Could Have (Phase 3)
- **Traces to:** FR14.3, NFR11.2
- **Depends on:** US9.6, US4.5
- **Acceptance criteria:**
  - **AC9.7.1** — Given indexed content for two tenants, when tenant A asks a question, then retrieval returns only tenant A content and tenant B content is excluded.
  - **AC9.7.2** — Given a retrieval without tenant context, when it is invoked, then it is rejected rather than searching across tenants.
  - **AC9.7.3** — Given the tenant-isolation test suite, when it runs, then RAG retrieval is covered and fails on any cross-tenant leak.
- **INVEST notes:** Security-gate BDD; testable with fixture index.

---

## Epic 10 — Compliance & Data Governance

### US10.1 — Inheritable compliance control mappings with evidence
**As a** compliance / audit stakeholder (P7), **I want** inheritable control mappings for SOC 2 / ISO 27001, PCI DSS, HIPAA, GDPR/CCPA, and FedRAMP/CMMC with evidence generated from audit, policy, and configuration state, **so that** I can demonstrate controls without manual collection.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR15.1, NFR9.1
- **Depends on:** US5.4, US10.2
- **Acceptance criteria:**
  - **AC10.1.1** — Given the platform's control mappings, when I export evidence for a framework, then each mapped control references generated audit/policy/configuration evidence.
  - **AC10.1.2** — Given a control with no evidence available, when I view the mapping, then it is shown as unmapped/missing rather than passing silently.
  - **AC10.1.3** — Given the project does not claim certification, when I view the mapping, then it states that certification remains the customer's organisational responsibility.
- **INVEST notes:** BDD/checklist; depends on audit evidence.

### US10.2 — Immutable, tamper-evident audit trail
**As a** compliance / audit stakeholder (P7), **I want** an immutable, tamper-evident audit trail covering operator actions, gate decisions, policy/waiver changes, and auth decisions, retained ≥ 90 days by default and exportable, **so that** I can investigate and attest activity.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR15.2, NFR4.3, NFR9.2
- **Depends on:** US5.4
- **Acceptance criteria:**
  - **AC10.2.1** — Given any covered action (operator action, admission decision, policy change, waiver change, authz decision), when it occurs, then an append-only audit record is written with actor, timestamp, action, target, outcome, and reason.
  - **AC10.2.2** — Given an attempt to alter or delete an audit record, when it is made, then it is rejected and an audit-integrity violation is recorded.
  - **AC10.2.3** — Given an audit query or export, when I request a tenant/time range, then records are returned/exported, and retention is enforced at ≥ 90 days by default with configurable extension.
- **INVEST notes:** Security-gate BDD; testable with fixture clock and tamper attempt.

### US10.3 — Per-tenant retention, deletion, and data residency
**As a** compliance / audit stakeholder (P7), **I want** configurable per-tenant retention and deletion (right-to-erasure) and data residency controlled by storage configuration, **so that** GDPR/CCPA and related obligations are met.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR15.3, NFR9.3, NFR9.4
- **Depends on:** US4.3, US3.3
- **Acceptance criteria:**
  - **AC10.3.1** — Given a per-tenant retention policy, when data ages out, then telemetry and derived data are purged per policy and the purge is recorded in the audit trail.
  - **AC10.3.2** — Given a valid deletion request, when executed, then all specified tenant telemetry is deleted (or cryptographically erased) within the documented window and an auditable deletion record is produced.
  - **AC10.3.3** — Given a region-pinned storage profile, when configured, then telemetry is written only to storage in that profile and the configuration is documented.
  - **AC10.3.4** — Given data minimisation requirements, when sensitive fields are configured for redaction/filtering, then redaction occurs before storage and is verified by tests.
- **INVEST notes:** Compliance BDD; testable with retention fixtures and storage inspection.

### US10.4 — Encryption in transit/at rest and no secret leakage
**As a** security engineer / security lead (P4), **I want** all inter-component traffic encrypted, data encrypted at rest via pluggable KMS/Vault with key rotation, and secrets never appearing in logs/events/conditions/errors, **so that** data is protected throughout.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR15.4, FR15.5, NFR3.3, NFR3.4
- **Depends on:** US1.1, US10.2
- **Acceptance criteria:**
  - **AC10.4.1** — Given all platform components, when they communicate, then traffic uses TLS and certificate rotation is automated and documented.
  - **AC10.4.2** — Given data at rest, when a pluggable KMS/Vault provider is configured, then data is encrypted with keys from that provider and key rotation is supported.
  - **AC10.4.3** — Given a log, event, condition, or error message, when secrets are present in inputs, then they never appear in output (verified by secret-leak tests).
- **INVEST notes:** Security-gate BDD; testable with secret-leak scanner/tests.

---

## Epic 11 — Distribution, Licensing & Extensibility

### US11.1 — License compliance and AGPL separation
**As a** product manager / security lead (P4), **I want** the operator and CLI licensed Apache-2.0, AGPL components deployed separately and never linked, and all dependencies passing a permissive-license gate in CI, **so that** distribution is legally safe.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR16.1, NFR10.1
- **Depends on:** US1.1
- **Acceptance criteria:**
  - **AC11.1.1** — The repository declares Apache-2.0 for operator and CLI; third-party dependencies pass a license allowlist check in CI and an AGPL-in-binary check fails the build if violated.
  - **AC11.1.2** — Grafana (AGPL) is deployed only as a separate service/deployment and no AGPL code is linked into the operator binary (verified by SBOM/license scan).
  - **AC11.1.3** — CI fails on any new dependency with a disallowed license unless an approved exception with justification, owner, and expiry exists.
- **INVEST notes:** Checklist + CI license gate.

### US11.2 — Distribution artifacts and air-gapped OCI bundle
**As a** platform/installation administrator (P8), **I want** OCI images, Helm charts, plain manifests, and an air-gapped OCI bundle with offline mirrors for images, charts, and vulnerability databases, **so that** installation and refresh work disconnected.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR16.2, NFR6.6, NFR3.5
- **Depends on:** US1.1, US6.2
- **Acceptance criteria:**
  - **AC11.2.1** — Given a release, when artifacts are published, then OCI images, Helm charts, plain manifests, SBOM, signatures/provenance are produced and reproducible.
  - **AC11.2.2** — Given the air-gapped OCI bundle, when imported into a disconnected environment, then images, charts, and vulnerability databases are available and refreshable on the documented schedule.
  - **AC11.2.3** — Given an offline refresh, when the bundle is updated and imported, then no component attempts an external network fetch.
- **INVEST notes:** Checklist + bundle import test.

### US11.3 — Documented extension interfaces and decoupled clients
**As a** developer (P2), **I want** documented interfaces for data backends, AI providers, scanners, CNI/CSI adapters, and policy evaluators, with at least one reference implementation and contract tests, and a dashboard/CLI decoupled via the shared API, **so that** third parties can extend the platform without forking it.

- **Priority:** Must Have (Phase 1 MVP)
- **Traces to:** FR16.3, FR16.4
- **Depends on:** US7.1
- **Acceptance criteria:**
  - **AC11.3.1** — Each extension point (data backend, AI provider, scanner, CNI/CSI adapter, policy evaluator) has documented interfaces, at least one reference implementation, and contract tests.
  - **AC11.3.2** — A third-party client can use the shared API without changing the operator or accessing private interfaces; the dashboard and CLI are separate clients over that API.
  - **AC11.3.3** — Adding an adapter does not require modifying the operator core (port/adapter boundary verified by test/architecture check).
- **INVEST notes:** Checklist + contract tests.

---

## Coverage Summary

| Epic | Stories | Must | Should | Could |
|------|---------|------|--------|-------|
| 1 — Operator Installation, Lifecycle & Upgrade | US1.1–US1.6 | 5 | 1 | 0 |
| 2 — Monitoring Stack | US2.1–US2.6 | 4 | 2 | 0 |
| 3 — OpenTelemetry & Data Pipeline | US3.1–US3.6 | 3 | 3 | 0 |
| 4 — Multi-tenancy & RBAC | US4.1–US4.7 | 7 | 0 | 0 |
| 5 — Security Framework | US5.1–US5.6 | 4 | 2 | 0 |
| 6 — Vulnerability Analysis & Gate | US6.1–US6.7 | 7 | 0 | 0 |
| 7 — Unified Dashboard | US7.1–US7.7 | 6 | 1 | 0 |
| 8 — CLI | US8.1–US8.3 | 3 | 0 | 0 |
| 9 — AI Agents, eBPF & RAG | US9.1–US9.7 | 0 | 4 | 3 |
| 10 — Compliance & Data Governance | US10.1–US10.4 | 4 | 0 | 0 |
| 11 — Distribution & Extensibility | US11.1–US11.3 | 3 | 0 | 0 |
| **Total** | **62** | **46** | **13** | **3** |

*Priority mapping (Q5): Must Have = Phase 1 MVP; Should Have = Phase 2; Could Have = Phase 3. Story-to-requirement mapping is recorded in `traceability.json`.*
