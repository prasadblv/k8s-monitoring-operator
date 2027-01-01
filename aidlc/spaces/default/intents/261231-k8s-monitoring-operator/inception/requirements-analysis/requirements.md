# Requirements Analysis — Kubernetes Monitoring Operator

## Sources
- [intent-statement] Intent statement from intent-capture stage — problem statement, actors, value streams
- [scope-document] Scope definition document — v1 phased scope, MVP exit criteria, prioritization, out-of-scope list
- [team-practices] Affirmed team practices from practices-discovery — testing posture, code style, supply-chain gates, deployment model
- [constraint-register] Constraint register from feasibility stage — C-01 through C-16
- [Q1] Monitoring stack handling: full OSS stack managed by operator by default + optional attach to existing stack; AGPL Grafana separate
- [Q2] Cluster topology: single cluster per operator; multi-cluster via one operator per cluster + central dashboard aggregation
- [Q3] Tenant model: first-class Tenant CRD with tenant isolation plus namespace-as-tenant mapping
- [Q4] Admission security-gate policy: fail-closed, per-tenant/cluster configurable, auditable, time-boxed waivers, explicit emergency bypass
- [Q5] Scale and performance targets: 10 clusters / 500 nodes / 15,000 pods; 50,000 samples/sec; alerting < 1 min; dashboard P95 < 3 s
- [Q6] Reliability and observability targets: 99.9% monthly availability; alerts < 1 min; durable buffering; 90-day audit retention; MTTD/MTTR support
- [Q7] Compatibility baseline: Kubernetes 1.27+, Linux 5.4+ with BTF for eBPF (graceful degradation), amd64 + arm64, current stable OTel, Helm 3 + manifests, ArgoCD/Flux
- [Q8] AI and air-gapped requirements: pluggable local/remote LLM, graceful degradation, cluster-local vector store RAG, pluggable embeddings, no cloud dependency
- [Q9] Compliance requirements: inheritable control mappings (SOC 2/ISO 27001, PCI DSS, HIPAA, GDPR/CCPA, FedRAMP/CMMC), immutable audit trail, KMS/Vault encryption, retention/deletion, data residency, SBOM + signed images
- [Q10] Licensing and distribution: Apache-2.0 operator + CLI; AGPL components separate; permissive allowlist; OCI images + Helm charts + air-gapped OCI bundle

---

## Intent Analysis

The user wants a **production-ready, multi-tenant, secure, robust, observable, and seamlessly upgradable Kubernetes monitoring operator** built on the Open Operator SDK (`intent-statement`). The operator is the control plane for a complete observability and security platform that a platform/SRE team installs once and uses across every cluster and tenant.

**Goals (outcomes, not features):**
1. **Observe:** give SRE and platform teams tenant-isolated visibility across clusters, namespaces, workloads, pods, and telemetry (metrics, logs, traces) with a shorter mean time to detect (`intent-statement`, `scope-document`, `Q2`, `Q5`, `Q6`).
2. **Secure:** shrink the attack surface of Kubernetes operations through an extensible security framework, vulnerability analysis of container images, and an agentic gate that blocks vulnerable deployments with an auditable trail (`intent-statement`, `Q4`, `Q9`).
3. **Investigate:** let developers self-serve root-cause analysis through a unified dashboard, CLI, LLM chatbot, AI agents, and a RAG pipeline (`intent-statement`, `scope-document`, `Q8`).
4. **Optimize:** provide basic cost allocation for the Kubernetes cluster and analyze telemetry at large scale for high-volume, high-cardinality environments (`intent-statement`, `scope-document`, `Q5`).
5. **Operate in constrained environments:** run on-premises and in air-gapped clusters with no cloud dependency; degrade gracefully when optional capabilities (LLM, eBPF) are unavailable (`constraint-register` C-01, C-08, C-11; `Q8`).
6. **Prioritize Developer Experience and Security** as the two primary focus areas (`intent-statement`).

**Primary customer:** SRE teams maintaining Internal Developer Platforms across multiple clusters (`intent-statement`). Stakeholders: SRE, platform engineers, developers, FinOps, data engineering, and security. Decision-makers: Tech Lead, Product Manager, and Security Lead.

**Delivery context:** open-source community-driven project with a limited budget (`constraint-register` C-02); comprehensive v1 delivered in phases, value-first (`scope-document`); no hard deadlines. Team practices are fixed for testing methodology (`custom`: BDD scenarios before implementation for user-facing and security-gate behaviour, unit tests after implementation for each layer), an 80% line-coverage floor, a polyglot repo-root linter toolchain, and full supply-chain/security gates (`team-practices`).

**Scope of this document:** these requirements define the "what" for the full v1 (all phases). Phase tags follow the scope document: **P1** = Phase 1 MVP (value-first), **P2** = Phase 2, **P3** = Phase 3. Phase tags do not change the fact that each requirement is a v1 requirement.

---

## Requirements Organization

Each functional requirement has a stable ID `FR<n>` with sub-requirements `FR<n>.<m>`. Each non-functional requirement has a stable ID `NFR<n>` with sub-requirements `NFR<n>.<m>`. IDs are permanent traceability keys and are recorded in `traceability.json`.

---

## Functional Requirements

### Domain 1 — Operator Core and Lifecycle

#### FR1: Operator core lifecycle
- **FR1.1** — The operator is built with the Open Operator SDK (Go, controller-runtime) and exposes a declarative cursor-driven API for the platform's domain objects: monitoring stack, tenant, security policy, and vulnerability gate policy. *(P1)*
- **FR1.2** — The operator supports installation and upgrade through Helm 3 charts and plain Kubernetes manifests, and provides an OLM bundle for OperatorHub-based installation. *(P1)*
- **FR1.3** — The operator performs reconciliation driven by object watches, records `observedGeneration` and `status.conditions` (with PascalCase condition types and event reasons), emits Kubernetes Events for notable state changes, and classifies API errors (`IsNotFound`, `IsConflict`, `IsAlreadyExists`). *(P1)*
- **FR1.4** — Transient failures are returned for requeue with backoff; terminal/validation failures are recorded in `status.conditions` with an Event and are not requeued indefinitely. Admission and reconcile handlers never panic. *(P1)*
- **FR1.5** — The operator auto-discovers cluster resources it manages or observes: nodes, namespaces, workloads, services, CNI and CSI components, and storage classes. *(P1)*
- **FR1.6** — The operator runs one installation per cluster; multi-cluster management is achieved by one operator per cluster with a central dashboard that aggregates clusters via a read-only, versioned aggregation API. The operator never requires direct control-plane access to other clusters. *(P1)*
- **FR1.7** — The operator supports an explicit degraded/managed-uninstall mode that leaves tenant data intact unless deletion is explicitly requested. *(P2)*

#### FR2: Upgrade-safe CRD and API lifecycle
- **FR2.1** — Every CRD is versioned with a conversion strategy (conversion webhook or stored-version strategy documented per kind), and old versions remain served while deprecated. *(P1)*
- **FR2.2** — The operator supports in-place upgrade from at least the previous minor CRD version without data loss, validated by automated upgrade tests. *(P1)*
- **FR2.3** — The OLM bundle and CSV are validated in CI, and generated manifests (CRDs, RBAC, webhook configs) are regenerated and drift-checked; generated code is never hand-edited. *(P1)*
- **FR2.4** — Upgrades are non-disruptive to running monitoring pipelines: admission decisions continue to be served by a highly available webhook path, and collectors/backends continue forwarding data during controller rollout. *(P1)*

### Domain 2 — Monitoring Stack Management

#### FR3: Grafana monitoring stack management
- **FR3.1** — By default the operator deploys and manages the OSS monitoring stack: Grafana (deployed as a separate service/deployment), Prometheus or Mimir for metrics, Loki for logs, and Tempo for traces. *(P1)*
- **FR3.2** — The operator can optionally attach to an existing externally managed stack (Grafana, Prometheus, Loki, Tempo) instead of deploying one, discovering and validating endpoints and credentials. *(P1)*
- **FR3.3** — The operator provisions Grafana datasources and dashboards as code from a declarative catalog (cluster → namespace/tenant → workload/service → pod/container → telemetry hierarchy), with GitOps-friendly manifests. *(P1)*
- **FR3.4** — The operator manages alerting rules and rule delivery (Prometheus rules and/or Grafana alerting, Alertmanager configuration), with per-tenant rule namespacing and validation before apply. *(P1)*
- **FR3.5** — The operator provisions a cluster and workload monitoring starter dashboard set (node, namespace, workload, pod/container, control-plane, observability-pipeline health) usable immediately after discovery. *(P1)*
- **FR3.6** — The operator manages CNI/CSI and cluster-tool monitoring through pluggable adapters: Cilium/Tetragon, Calico, and Rook/Ceph in Phase 2; Portworx and additional adapters later. *(P2/P3)*
- **FR3.7** — The operator provides basic FinOps cost allocation by tenant and namespace, computed from cluster and workload usage metrics through a pluggable on-prem cost model. Advanced FinOps dashboards are excluded from v1. *(P2)*

### Domain 3 — OpenTelemetry and Data Pipeline

#### FR4: OpenTelemetry collection and integration
- **FR4.1** — The operator manages OpenTelemetry Collector deployment/configuration (OTLP gRPC and HTTP receivers) and supports compatibility with the OTel Collector and OTel Operator conventions. *(P1)*
- **FR4.2** — The operator provides auto-instrumentation hooks for Java, Python, Go, and Rust workloads, applied declaratively per workload/namespace. *(P1/P2)*
- **FR4.3** — Metrics, logs, and traces are attributed to tenant, cluster, namespace, workload, and pod identity, and query paths enforce tenant isolation (see FR6). *(P1)*
- **FR4.4** — The operator supports streaming ingestion with pluggable adapters (e.g., Kafka, Kinesis-compatible endpoints) and an offline/on-prem default profile, selected per installation. *(P2)*
- **FR4.5** — The operator supports batch processing and analytics integration for large-scale analysis through pluggable data backends (default OSS profile, e.g., Mimir/Prometheus and ClickHouse, with S3-compatible object storage such as MinIO), without requiring any cloud-managed service. *(P2)*
- **FR4.6** — The pipeline optimizes high-cardinality time series: adaptive sampling, relabeling/drop rules, downsampling, retention tiers, and tiered storage, with configurable cardinality limits per tenant. *(P2)*
- **FR4.7** — Distributed trace ingestion supports tail-based and head-based sampling configured declaratively, with traces correlated to metrics and logs by trace/resource identity. *(P2)*

### Domain 4 — Multi-tenancy and Access Control

#### FR5: Tenant management
- **FR5.1** — The operator provides a first-class `Tenant` CRD that defines tenant isolation: namespace(s), RBAC, resource quotas, and monitoring data scoping. *(P1)*
- **FR5.2** — The operator supports mapping existing namespaces to tenants (namespace-as-tenant) without requiring the Tenant CRD to own the namespace. *(P1)*
- **FR5.3** — Tenant lifecycle covers create, update, suspend, and delete, with defined behavior for deleting or retaining tenant telemetry data. *(P1)*
- **FR5.4** — Per-tenant resource quotas and rate limits govern ingestion volume, cardinality, and query concurrency. *(P1)*
- **FR5.5** — Tenant isolation is enforced in every query path (Grafana datasource layer, aggregation API, CLI, chatbot), and is validated by tenant-isolation security tests. *(P1)*

#### FR6: RBAC and least-privilege access
- **FR6.1** — Operator service accounts use least-privilege RBAC scoped to the resources each controller actually watches; no cluster-admin binding is required for normal operation. *(P1)*
- **FR6.2** — Tenant users access monitoring data through Kubernetes RBAC-mapped roles (viewer/operator/admin), using impersonation or token-based delegation to the aggregation API. *(P1)*
- **FR6.3** — The CLI and dashboard authenticate through Kubernetes identities (kubeconfig/OIDC) and honor authorization on every API call. *(P1)*
- **FR6.4** — A documented RBAC matrix (component × resource × verb) is maintained and tested in CI. *(P1)*

### Domain 5 — Extensible Security Framework

#### FR7: Security policy and admission framework
- **FR7.1** — The operator provides an extensible security policy model (CRD-based) enforced through admission webhooks and/or policy engines (e.g., OPA Gatekeeper/Kyverno adapters or native checks) that covers Kubernetes operations in scope. *(P1)*
- **FR7.2** — The security framework exposes extension points (SPI) for custom security checks, policy evaluators, vulnerability scanners, and external security frameworks; adapters are selected at configuration time. *(P1)*
- **FR7.3** — The platform implements secure-by-default admission controls (pod security standards mapping, image provenance/signature verification, allowlists/denylists), with each control individually configurable per tenant/cluster. *(P1)*
- **FR7.4** — Every admission and policy decision produces an immutable, auditable record with the policy evaluated, inputs, outcome, and reason. *(P1)*
- **FR7.5** — The operator's own components are hardened: minimal/distroless images, non-root, read-only root filesystem, dropped capabilities, seccomp/AppArmor profiles, and TLS everywhere with automated certificate rotation. *(P1)*
- **FR7.6** — The eBPF agent (where enabled) is a separately scoped, minimal, privileged DaemonSet isolated from the operator control plane, with the smallest required privilege set. *(P2)*
- **FR7.7** — The platform integrates cyber-security intelligence and cluster-testing capabilities: offline-capable feeds (e.g., NVD, GitHub Advisory, MITRE ATT&CK) and posture/compliance scanners usable against the cluster, with results surfaced in the dashboard and audit trail. *(P2)*

### Domain 6 — Vulnerability Analysis and Agentic Gated Deployment

#### FR8: Container image vulnerability analysis
- **FR8.1** — The operator analyzes container images for vulnerabilities before workloads are admitted, using pluggable scanner adapters (e.g., Trivy or Grype) and producing or consuming SBOM data. *(P1)*
- **FR8.2** — Image analysis results are cached by image digest with configurable TTL and invalidated when the vulnerability database updates; repeated admissions of the same digest avoid redundant scans. *(P1)*
- **FR8.3** — The vulnerability database/scanner feeds support offline mirroring and scheduled refresh for air-gapped clusters. *(P1)*
- **FR8.4** — Scan results are available in the unified dashboard and CLI, showing severity breakdown, affected packages, fix availability, and per-image history. *(P1)*

#### FR8 (continued): Vulnerability gating
- **FR8.5** — The agentic gated deployment workflow evaluates workloads at admission: by default it **fails closed**, blocking Critical and High vulnerabilities, and is configurable per tenant and cluster. *(P1)*
- **FR8.6** — When a security-gate check cannot complete (scanner unavailable, database stale/unavailable, timeout), the decision is to **deny** admission unless an explicit policy says otherwise; the denial carries an auditable reason. *(P1)*
- **FR8.7** — The gate supports time-boxed waivers with justification, owner, scope, and automatic expiry; expired waivers stop being honored. *(P1)*
- **FR8.8** — An emergency bypass exists only through explicit policy configuration (not a default), is logged as an auditable decision, and can be reviewed/reported. *(P1)*
- **FR8.9** — Gate decision policy is declarative (CRD-based, GitOps-compatible) and validated at admission; gate decisions, waivers, and policy changes are recorded in the audit trail. *(P1)*

### Domain 7 — Unified Dashboard and CLI

#### FR9: Shared API surface
- **FR9.1** — The dashboard, CLI, and CRDs share one versioned API surface (aggregation/query API plus Kubernetes CRDs); neither UI nor CLI has private backdoor paths to data. *(P1)*
- **FR9.2** — The shared API is tenant-aware, enforces RBAC, paginates and filters all list/query results, and returns consistent error shapes. *(P1)*

#### FR10: Unified dashboard
- **FR10.1** — The dashboard guides the happy path: install → connect cluster → auto-discover resources → view monitoring dashboard → investigate via CLI or chatbot. *(P1)*
- **FR10.2** — The dashboard presents the hierarchy cluster → namespace/tenant → workload/service → pod/container → telemetry (metrics, logs, traces, profile, vulnerabilities). *(P1)*
- **FR10.3** — The dashboard surfaces security posture: policy violations, vulnerability scan results, gate decisions (allowed/blocked/waived), and audit history, filterable by tenant and cluster. *(P1)*
- **FR10.4** — The dashboard is a desktop web application responsive down to small-laptop viewports, and the CLI is usable on terminal-only workflows. *(P1)*
- **FR10.5** — The dashboard meets WCAG 2.1 AA: keyboard-only operation, screen-reader labels and live regions, visible focus, sufficient contrast, and reduced-motion support. *(P1)*
- **FR10.6** — The dashboard and CLI include an LLM-based chatbot grounded in cluster telemetry, policies, and documentation, with citations to the underlying data. *(P2)*

#### FR11: CLI
- **FR11.1** — The CLI supports install/connect, cluster discovery, status and health inspection, telemetry investigation, vulnerability and gate-decision inspection, waiver management, and the chatbot — all over the shared API. *(P1; chatbot P2)*
- **FR11.2** — The CLI works offline against a local kubeconfig and in air-gapped clusters, supports JSON/YAML output for scripting, and has shell completion. *(P1)*
- **FR11.3** — Destructive or policy-changing CLI operations require explicit confirmation and produce auditable decisions. *(P1)*

### Domain 8 — AI Agents, eBPF Profiling, and RAG

#### FR12: AI platform foundations
- **FR12.1** — The AI layer uses a pluggable LLM provider abstraction: an OpenAI-compatible local endpoint (e.g., vLLM, Ollama) or an optional remote API; embeddings are pluggable and RAG runs on a cluster-local vector store. *(P2)*
- **FR12.2** — Every AI feature degrades gracefully when no model is available: features are hidden or disabled with a clear status, and non-AI monitoring/security functionality is unaffected. *(P1/P2)*
- **FR12.3** — AI responses are grounded in retrieved telemetry, policy, and audit data, include citations/references, and abstain or state uncertainty when evidence is insufficient. *(P2)*
- **FR12.4** — AI features treat telemetry and document content as untrusted data: prompt-injection defences, no secret exfiltration, and no outbound network calls when configured for air-gapped/local-only operation. *(P2)*
- **FR12.5** — AI safety and quality are evaluated with a recurring evaluation harness (groundedness, citation coverage, refusal on insufficient evidence) tracked in CI. *(P2)*

#### FR13: AI performance-analysis agents
- **FR13.1** — AI agents analyze application performance across Java, Python, Go, and Rust stacks, consuming metrics, traces, logs, and profiles to identify bottlenecks and regressions. *(P3)*
- **FR13.2** — Agents produce explainable findings (evidence, affected service/workload, suggested remediation) and never modify workloads automatically; actions are proposed for human approval. *(P3)*
- **FR13.3** — eBPF-based profiling integrates with OpenTelemetry: kernel 5.4+ with BTF required for full eBPF features, CO-RE-based, with graceful degradation to OTel SDK instrumentation when BTF/kernel support is absent. *(P2/P3)*
- **FR13.4** — Profiles are correlated with traces/metrics/logs in the unified dashboard and CLI. *(P3)*

#### FR14: RAG pipeline
- **FR14.1** — A RAG pipeline ingests telemetry summaries, gateway/dashboard documents, audit and policy records, and operational documentation into a cluster-local vector store with incremental indexing. *(P3)*
- **FR14.2** — The pipeline scales with available compute/storage (horizontal workers, batched embedding, configurable retention of indexed content) and supports air-gapped operation. *(P3)*
- **FR14.3** — Retrieval is tenant-scoped; a tenant's queries never retrieve another tenant's data. *(P3)*

### Domain 9 — Compliance and Data Governance

#### FR15: Compliance controls and data governance
- **FR15.1** — The platform provides inheritable control mappings for SOC 2 / ISO 27001, PCI DSS, HIPAA, GDPR/CCPA, and FedRAMP/CMMC, with evidence generated from audit, policy, and configuration state. *(P1 foundation / P2 evidence)*
- **FR15.2** — The audit trail is immutable and tamper-evident, covers operator actions, security-gate decisions, policy changes, waiver changes, and authentication/authorization decisions, is exportable, and is retained for at least 90 days by default. *(P1)*
- **FR15.3** — Per-tenant retention and deletion (right-to-erasure) is configurable and executed through a documented, auditable deletion API; data residency is controlled by storage configuration (region-pinned storage profiles). *(P1/P2)*
- **FR15.4** — Data is encrypted in transit (TLS) and at rest through pluggable KMS/Vault integrations, with key rotation support. *(P1)*
- **FR15.5** — Secrets are never written to logs, events, conditions, or error strings. *(P1)*

### Domain 10 — Distribution, Licensing, and Extensibility

#### FR16: Licensing, packaging, and extensibility
- **FR16.1** — The operator and CLI are licensed Apache-2.0; AGPL-licensed components (e.g., Grafana) are deployed as separate services and are never linked into the operator binary; other dependencies must pass the permissive/compatible license gate. *(P1)*
- **FR16.2** — Distribution artifacts are OCI images, Helm charts, plain manifests, and an air-gapped OCI bundle containing mirrored images, charts, and scanner/vulnerability databases for offline install and refresh. *(P1)*
- **FR16.3** — Extension points (pluggable data backends, AI providers, scanners, CNI/CSI adapters, policy evaluators) are documented interfaces with at least one reference implementation per interface and contract tests. *(P1/P2)*
- **FR16.4** — The dashboard and CLI are decoupled from the core operator through the shared API so that either can be extended independently (e.g., additional clients). *(P1)*

---

## Non-Functional Requirements

### Performance and Scale

- **NFR1** — The platform meets the agreed scale and responsiveness targets.
  - **NFR1.1** — Scale baseline: up to 10 clusters, 500 nodes, and 15,000 pods per installation; sustained ingestion baseline of 50,000 samples/second with the default OSS profile.
  - **NFR1.2** — Alerting evaluation completes within 1 minute from metric ingestion to alert state.
  - **NFR1.3** — Dashboard and API queries return within P95 3 seconds for standard views at the baseline scale.
  - **NFR1.4** — Admission webhook latency P99 is ≤ 500 ms for cached image-decision lookups; uncached scans run asynchronously/out-of-band of the request path or fail closed within a documented timeout.
  - **NFR1.5** — Controller steady-state reconcile latency P95 is ≤ 1 second for single-object changes at baseline scale, verified by performance tests.
  - **NFR1.6** — Large-scale analysis (RAG indexing, batch analytics) sustains throughput proportional to horizontally added workers, with documented linear-scaling target (≥ 70% efficiency at 4 workers) verified by benchmark.

### Reliability and Availability

- **NFR2** — The platform is dependable and degrades predictably.
  - **NFR2.1** — Monitoring control-plane monthly availability is ≥ 99.9%.
  - **NFR2.2** — Telemetry already accepted by collectors is not lost during a single-node failure (durable buffering/persistent queues), verified by chaos/failure-injection tests.
  - **NFR2.3** — Optional capabilities degrade gracefully: no LLM model → AI features disabled with status; no BTF/kernel < 5.4 → eBPF profiling unavailable with fallback to OTel SDK instrumentation; no external stack → operator-managed stack or explicit attach validation error.
  - **NFR2.4** — Control-plane components are stateless/leader-elected where applicable with no single point of failure; admission path fails closed, never open.
  - **NFR2.5** — Every new component exposes at least one health metric and one error-rate metric, and self-monitoring dashboards/alerts cover the platform itself.

### Security

- **NFR3** — Security is enforced by design across the platform.
  - **NFR3.1** — The vulnerability gate is fail-closed: when a required check cannot complete, admission is denied (FR8.6).
  - **NFR3.2** — Least-privilege RBAC, denied-by-default network policies where supported, minimal/distroless images, non-root, read-only root filesystem, and no unnecessary capabilities across all shipped components.
  - **NFR3.3** — All inter-component and external communication uses TLS; secrets are stored in Kubernetes Secrets/Vault/KMS with rotation support; no hardcoded credentials anywhere in code or manifests.
  - **NFR3.4** — CI enforces the team's full security gate set: secret scanning, SAST, dependency scanning, IaC/Kubernetes manifest scanning, container image scanning, SBOM generation, image signing and provenance attestation, and license compatibility. Critical/High findings block merge and release; exceptions are justification + owner + expiry and auto-expire (`team-practices`).
  - **NFR3.5** — A vulnerability disclosure process (`SECURITY.md`) and CVE patch-response targets exist (Critical/High patched within 7 days; others within 30 days) with a documented exception process.
  - **NFR3.6** — The platform's own services are testable with cyber-security intelligence and posture-scanning tools, and scan findings are tracked and remediated.
  - **NFR3.7** — Admission decisions and policy evaluations are always auditable with a recorded reason; waiver/bypass paths are visible in audit reporting.

### Observability

- **NFR4** — The platform is observable by its operators and tenants.
  - **NFR4.1** — Platform self-observability: metrics, logs, traces, health endpoints, and alerting for the operator, collectors, gate, dashboard, and storage components.
  - **NFR4.2** — Mean time to detect (MTTD) is reduced through alerting and measured per tenant; mean time to repair (MTTR) is supported by investigation tooling (dashboard, CLI, chatbot, AI agents) with usage measured.
  - **NFR4.3** — Audit records are complete, immutable, and queryable (FR15.2).

### Scalability and Elasticity

- **NFR5** — The platform scales horizontally.
  - **NFR5.1** — Operator, collectors, gate evaluators, ingestion/analytics workers, and UI components can run with multiple replicas and scale horizontally with documented scaling behavior.
  - **NFR5.2** — High-cardinality workloads are controlled through per-tenant cardinality limits, adaptive sampling, and tiered storage so that one tenant cannot degrade another tenant's experience (noisy-neighbor isolation).
  - **NFR5.3** — Streaming and batch backends are pluggable and can be swapped without changing application-facing APIs.

### Compatibility and Portability

- **NFR6** — The platform runs where the customer runs.
  - **NFR6.1** — Supported Kubernetes versions: 1.27+ (current upstream-supported versions at release time).
  - **NFR6.2** — eBPF profiling requires Linux kernel 5.4+ with BTF; without it, the platform degrades gracefully (no hard dependency).
  - **NFR6.3** — Architecture support: amd64 and arm64.
  - **NFR6.4** — Compatible with current stable OpenTelemetry Collector/Operator and OTLP; compatible with Kubernetes-native monitoring APIs.
  - **NFR6.5** — Installable via Helm 3 and plain manifests; compatible with ArgoCD and Flux GitOps workflows.
  - **NFR6.6** — On-premises and air-gapped-first, cloud-agnostic: no required cloud service; all external feeds (vulnerability DBs, registries, charts) have an offline mirror path.
  - **NFR6.7** — Integrates with the Grafana stack, OpenTelemetry collectors, and CI/CD/GitOps tooling per the feasibility integration scope.

### Accessibility, Usability, and Developer Experience

- **NFR7** — Accessibility and developer experience meet the stated bar.
  - **NFR7.1** — Dashboard conforms to WCAG 2.1 AA, supports keyboard-only navigation and screen readers, and is responsive to small-laptop viewports; CLI is fully usable in terminal-only environments.
  - **NFR7.2** — Time-to-first-value: a new user can install the operator in an air-gapped cluster, connect a cluster, auto-discover resources, and reach a working monitoring dashboard in ≤ 15 minutes with documented prerequisites (measured via onboarding usability test).
  - **NFR7.3** — Every public API, CRD, CLI command, and configuration option is documented with examples; quickstart and runbooks are versioned with releases.
  - **NFR7.4** — Error messages are actionable (what failed, why, and what to do next) and surface in the dashboard, CLI, conditions, and events.

### Maintainability and Testability

- **NFR8** — The codebase is maintainable and tested per the team's affirmed practices.
  - **NFR8.1** — 80% line-coverage floor measured per module with Go native coverage (`go test -covermode=atomic -coverprofile`), CI execution before merge, no coverage decrease per PR; generated code (`zz_generated.*`, CRD/RBAC/webhook manifests) excluded from the denominator.
  - **NFR8.2** — Testing methodology `custom`: BDD scenarios are authored before implementation for user-facing and security-gate behaviour; unit tests are written after implementation for each testable layer. The test ladder includes Go table-driven unit tests, envtest controller/webhook integration tests, CRD/API contract tests, kind/k3d end-to-end tests (including the MVP exit criteria and previous-minor upgrade path), tenant-isolation security tests, and performance/NFR tests. `go test -race` runs in CI for controller/concurrency code.
  - **NFR8.3** — Root-level polyglot toolchain runs in pre-commit and CI (CI is source of truth); linter failure blocks PRs: Go (`gofmt` + `golangci-lint` incl. `gosec`), TypeScript (Prettier + ESLint), Python (`ruff` + `bandit`), Rust (`clippy` + `cargo-deny`), YAML/Helm (`kubeconform` + `kube-linter`), `hadolint`, `actionlint`.
  - **NFR8.4** — Modular port/adapter architecture: API types in `api/v1alpha1/`, controllers in `internal/controller/`, adapters (data backends, security SPI, CNI/CSI) in their own packages under `internal/`; the operator core depends on interfaces it defines and never imports a concrete adapter or cloud-provider SDK.
  - **NFR8.5** — Every defect gets a reproducing regression test before its fix; flaky tests are tracked and quarantined or fixed within one sprint; JUnit XML and coverage reports are retained as CI artifacts.
  - **NFR8.6** — Public API and CRD changes follow a documented compatibility/deprecation policy with upgrade tests from the previous minor version.

### Compliance and Data Governance

- **NFR9** — The platform supports the customer's compliance obligations without itself claiming certification.
  - **NFR9.1** — Inheritable control mappings exist for SOC 2 / ISO 27001, PCI DSS, HIPAA, GDPR/CCPA, and FedRAMP/CMMC; the platform supplies evidence, the customer's organisation certifies. (Project-level certification is out of scope.)
  - **NFR9.2** — Audit log retention is ≥ 90 days by default and configurable per tenant/cluster; audit records are immutable and exportable.
  - **NFR9.3** — Per-tenant retention and deletion are configurable; right-to-erasure and data-residency requirements are supported through documented configuration and deletion APIs.
  - **NFR9.4** — Data minimisation: only telemetry and metadata needed for the stated purposes are collected; sensitive data can be filtered/redacted before storage.

### Cost and Resource Efficiency

- **NFR10** — The platform is economical for a community-driven open-source project and its users.
  - **NFR10.1** — OSS-first: no mandatory commercial license or cloud-managed service; optional integrations are add-ons only.
  - **NFR10.2** — Control-plane resource budget (baseline target validated in NFR Design): operator replicas ≤ 250m CPU / ≤ 512Mi memory idle; admission gate webhook ≤ 100m CPU / ≤ 256Mi memory per replica; documented overhead for each shipped component.
  - **NFR10.3** — Basic FinOps cost allocation (FR3.7) allows tenants to see their share of cluster cost without requiring a commercial FinOps tool.

### AI Safety and Quality

- **NFR11** — AI features are safe, grounded, and optional.
  - **NFR11.1** — AI answers cite the telemetry/policy/document sources they use and abstain or state uncertainty when evidence is insufficient.
  - **NFR11.2** — Prompt-injection defenses treat telemetry, logs, and documents as untrusted data; AI features cannot execute cluster-changing actions or reveal secrets; actions are proposed for human approval.
  - **NFR11.3** — In local/air-gapped mode, AI processing makes no outbound network calls; model and embedding endpoints are configurable and documented.
  - **NFR11.4** — AI feature evaluations (groundedness, citation coverage, refusal rate) are tracked and gated in CI; regressions are reported.
  - **NFR11.5** — Every AI feature can be disabled by policy per tenant/cluster, and its enabled/disabled status is visible in the dashboard and CLI.

### Upgradeability

- **NFR12** — Upgrades are seamless and verified.
  - **NFR12.1** — Operator and CRD upgrades preserve existing resources, tenant data, policies, and dashboards; no manual data migration is required for minor upgrades.
  - **NFR12.2** — CRDs follow a documented versioning/conversion/deprecation policy (previous minor supported with conversion, older versions deprecated on a published schedule).
  - **NFR12.3** — Each release includes an automated upgrade test from the previous minor version and a post-upgrade smoke check in CI.

---

## Constraints

| ID | Constraint | Source |
|----|-----------|--------|
| C-01 | Must run on-premises and in air-gapped environments; no reliance on cloud-managed services | `constraint-register` |
| C-02 | Open-source community-driven with limited budget; OSS-first reuse, phased roadmap | `constraint-register` |
| C-03 | Data-processing infrastructure not yet defined; backend abstraction with default OSS profile | `constraint-register` |
| C-04 | Must support SOC 2 / ISO 27001, PCI DSS, HIPAA, GDPR/CCPA, FedRAMP/CMMC control requirements | `constraint-register` |
| C-05 | Must integrate Kubernetes (EKS/GKE/AKS/on-prem), Grafana stack, OpenTelemetry, CI/CD & GitOps | `constraint-register` |
| C-06 | Multidisciplinary team; Go operator/CLI, TypeScript UI, Python ML/RAG, Rust where warranted | `constraint-register` |
| C-08 | eBPF profiling requires Linux kernel 5.4+ with BTF and privileged DaemonSet; graceful degradation required | `constraint-register` |
| C-09 | Operator built in Go with Open Operator SDK/controller-runtime; Kubernetes 1.27+ baseline | `constraint-register` |
| C-10 | Grafana is AGPLv3; operator code Apache-2.0; license compatibility gate in CI | `constraint-register` |
| C-11 | Air-gapped LLM inference requires pluggable local models; CPU-capable fallback; graceful degradation | `constraint-register` |
| C-12 | Minimal attack surface for all Kubernetes operations; extensible security framework | `constraint-register` |
| C-13 | Monitor and secure CNI/CSI and other cluster tools (Calico, Cilium, Portworx, Rook) via adapters | `constraint-register` |
| C-14 | v1 excludes advanced FinOps dashboards; basic cost allocation only | `constraint-register` |
| C-15 | Big data / high-processing environments: streaming, batch, horizontal scale, high-cardinality time series | `constraint-register` |
| C-16 | GDPR/CCPA data residency and right-to-deletion for telemetry in multi-tenant deployments | `constraint-register` |
| C-17 | Team practices: trunk-based PRs to `master`; single environment merge-to-deploy; polyglot linters block PR; 80% coverage; supply-chain gates; immutable audit and AGPL separation as Mandated/Forbidden rules | `team-practices` |
| C-18 | v1 is comprehensive and delivered in phases, value-first: operator core → monitoring → security framework → vulnerability gating → AI/RAG | `scope-document` |
| C-19 | No hard deadlines; community-driven cadence | `scope-document` |

---

## Assumptions

| ID | Assumption | Rationale |
|----|-----------|-----------|
| A-01 | Customers run Kubernetes 1.27+ and can provide container runtime and CNI/CSI compatible with the operator's documented support matrix. | Confirmed compatibility baseline (`Q7`). |
| A-02 | Air-gapped customers can mirror OCI images, Helm charts, and vulnerability databases via an offline bundle process on a defined refresh cadence. | Constraint C-01 and air-gapped requirement (`Q8`); offline mirror path is a core requirement (FR16.2). |
| A-03 | A local OpenAI-compatible inference endpoint (e.g., vLLM/Ollama) can be provided by the customer for AI features; otherwise AI features are disabled with no impact on core monitoring/security. | `Q8`, C-11. |
| A-04 | Grafana and other AGPL components are deployed as separate services, not linked into the operator binary; permissive components may be embedded or linked. | `Q10`, C-10, `team-practices` Forbidden rule. |
| A-05 | Kubernetes RBAC/OIDC provides the identity source for dashboard and CLI users; the customer configures an identity provider for their cluster. | FR6.2/FR6.3; standard Kubernetes integration pattern (C-05). |
| A-06 | Data-processing infrastructure (streaming, storage, analytics, vector store) is selected by the customer from the supported pluggable profiles; the default OSS profile is sufficient for the baseline scale targets. | C-03, `Q5`; deferral of infra specifics to architecture/NFR stages. |
| A-07 | eBPF profiling is optional per cluster and only attempted where kernel 5.4+ with BTF is available; otherwise OTel SDK instrumentation is the fallback. | C-08, `Q7`. |
| A-08 | The central multi-cluster dashboard aggregation is read-only across clusters and relies on each cluster's operator-exposed API; no cross-cluster write access is required. | `Q2`. |
| A-09 | Compliance certification remains the customer's organisational responsibility; the platform supplies inheritable control mappings and evidence. | `Q9`, C-04, scope-document. |
| A-10 | Performance and reliability targets are validated and refined in the NFR Requirements/Design stages, but the baseline values in `Q5`/`Q6` are binding unless changed through the change process. | Requirements baseline from `Q5`/`Q6`; engineering detail later. |
| A-11 | Scanner, collector, and backend choices (e.g., Trivy/Grype, Kafka, ClickHouse, MinIO) are adapter selections; requirements do not mandate a single vendor product beyond the default OSS profile. | C-02, C-03, FR16.3. |
| A-12 | Team capacity is community contributors plus a small maintainer core on a best-effort basis; delivery sequencing follows the dependency chain rather than fixed dates. | Team formation and scope-document; C-02, C-19. |

---

## Out of Scope (v1)

- Advanced FinOps dashboards (only basic cost allocation is in scope) (`scope-document`, C-14).
- Project-level compliance certification (e.g., FedRAMP authorization, SOC 2 report for the project) — delivered as inheritable control mappings and evidence only.
- Cloud-managed-only capabilities that require a specific cloud service (e.g., AWS Managed Prometheus/Grafana, Kinesis as a mandatory dependency); cloud services are optional adapters only.
- Cloud marketplace distribution and commercial partner agreements.
- Multi-cloud federation and global query federation.
- Non-Kubernetes workload monitoring.
- LLM model training or fine-tuning (the project orchestrates and retrieves; models are pluggable).
- Dedicated vendor-specific CNI/CSI adapters beyond Cilium/Tetragon, Calico, and Rook/Ceph in initial phases (Portworx and others later).
- Dedicated high-availability control planes per tenant (hard multi-tenancy) — tenant isolation is namespace/RBAC/quota/data-scoping based.

---

## User Scenarios and Corner-Case Coverage

Swept against the corner checklist for each component the request names (operator, monitoring stack, OTel pipeline, security framework, gate, dashboard, CLI, AI/RAG, CNI/CSI, storage):

| Scenario / Corner | Expected behaviour | Covered by |
|-------------------|-------------------|------------|
| Fresh install in air-gapped cluster with no internet | Install from offline OCI bundle; no cloud calls; dashboards usable | FR16.2, NFR6.6 |
| Cluster with existing Grafana/Prometheus stack | Attach mode validates endpoints/credentials; does not deploy duplicate stack | FR3.2 |
| Two tenants, one sends excessive cardinality | Tenant quotas/limits isolate noisy neighbour; other tenant unaffected | FR5.4, NFR5.2 |
| Tenant user queries another tenant's metrics/logs | Authorization denies; isolation tests prove no data leakage | FR5.5, FR6.2, FR14.3 |
| Vulnerable image (Critical/High) submitted | Admission denied with auditable reason and severity details | FR8.5 |
| Scanner/database unavailable at admission | Fail-closed deny unless explicit policy says otherwise; reason recorded | FR8.6, NFR3.1 |
| Time-boxed waiver expired | Gate denies; waiver not honored after expiry | FR8.7 |
| Emergency bypass configured explicitly | Allowed per policy, recorded as auditable decision and reviewable | FR8.8 |
| No LLM model configured / endpoint unreachable | AI features disabled with clear status; monitoring/security unaffected | FR12.2, NFR2.3, NFR11.5 |
| Kernel without BTF or < 5.4 | eBPF profiling disabled with status; OTel SDK instrumentation fallback works | FR13.3, NFR2.3 |
| Single node fails during telemetry ingestion | Buffered telemetry not lost; resumes after node recovery | NFR2.2 |
| Upgrade from previous minor version | CRDs convert; policies, tenants, dashboards, audit preserved; smoke check passes | FR2.2, NFR12.1, NFR12.3 |
| Prompt-injection content in a log line or document | Treated as untrusted data; no secret exfiltration or action execution | FR12.4, NFR11.2 |
| Admission API latency regression | Webhook stays within P99 500 ms for cached decisions; fails closed on timeout | NFR1.4, NFR2.4 |
| User relies on keyboard/screen reader | All dashboard workflows operable, labelled, focused, and responsive | FR10.5, NFR7.1 |
| CNI/CSI adapter absent | Other adapters and core monitoring unaffected; adapter status reported | FR3.6, FR16.3 |
| Compliance auditor requests audit evidence | Immutable audit log export and control-mapping evidence available | FR15.1, FR15.2 |
| Deletion request for a tenant | Documented deletion API removes tenant data per retention policy, audited | FR5.3, FR15.3 |
| Operator replica restarts during admission traffic | Webhook remains available through another replica; no fail-open | FR2.4, NFR2.4 |

---

## Open Questions

1. **Data-processing infrastructure profile** — the default OSS profile (e.g., Kafka/Redpanda, Mimir, ClickHouse, MinIO, pgvector) is assumed; final component selections and resource sizing are deferred to Domain Design / NFR Design (C-03, A-06, A-11).
2. **LLM model baseline** — which local model sizes and optional remote providers are supported defaults; how RAG evaluation benchmarks are maintained (deferred to AI/NFR design; A-03).
3. **CNI/CSI adapter priority** — Cilium/Tetragon, Calico, Rook/Ceph are Phase 2; Portworx timing and any additional adapter list to be confirmed in architecture design (`scope-document`, C-13).
4. **Scanner adapter default** — Trivy or Grype as the default scanner implementation and offline database refresh cadence (deferred to architecture; FR8.1, FR8.3, A-11).
5. **Exact time-boxed waiver defaults** — maximum waiver duration and approval authority; requirements fix the mechanism (time-boxed, expiring, audited) but not the default duration (FR8.7; could be set in policy design).
6. **OLM vs Helm-first distribution** — both are required (FR1.2, FR2.3); whether OperatorHub publication is Phase 1 or later depends on community capacity (`scope-document`).
7. **Identity provider baseline** — OIDC provider assumptions for dashboard/CLI login beyond kubeconfig/impersonation (A-05; architecture detail).
8. **Legacy `operator-prd.md`** — an older draft PRD at repo root conflicts with the confirmed scope (OpenShift Operator SDK and ELK vs Open Operator SDK and Grafana/Loki/Tempo); it is not authoritative and these requirements supersede it.
