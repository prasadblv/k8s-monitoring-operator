# Unit of Work — Kubernetes Monitoring Operator

## Sources
- [components] Domain Design — components.md (15 components, entity ownership, dependency graph)
- [decisions] Domain Design — decisions.md (ADR-001–ADR-007, all Accepted)
- [requirements] Requirements Analysis — requirements.md (FR1–FR16, NFR1–NFR12)
- [stories] User Stories — stories.md (62 stories US1.1–US11.3, epics 1–11)
- [mockups] Refined Mockups — mockups.md (14 screens S-01–S-14), interaction-spec.md
- [team-practices] Practices Discovery — trunk-based PRs to master, walking skeleton ON, 80% coverage floor, supply-chain gates

## Confirmed decomposition answers (Q1–Q7)

- **Unit boundary strategy (Q1):** By component (1:1 mapping) — 15 Units matching the 15 domain-design components.
- **Unit granularity (Q2):** Fine-grained — 15 Units, each focused and independently testable.
- **Walking skeleton (Q3):** Confirmed — first Units in topological order (U1 OperatorCore, U2 TenancyManager) form the smallest working integrated slice: install operator → tenant CR → monitoring stack ready → vulnerable image blocked with a recorded decision.
- **Dependency ordering (Q4):** Strict topological — edges reflect what code/tests need to build/pass; units with no edge between them may be built in parallel.
- **Integration points (Q5):** Via AggregationAPI — DashboardUI and CLI consume AggregationAPI; security and vulnerability units expose through AggregationAPI; contracts are the shared API + CRDs.
- **Deployment model (Q6):** Independent deploy — each Unit can be built and deployed independently.
- **Unit kind (Q7):** Assign kinds per Unit based on what it IS (service | spec | ui | packaging | library).

---

## Unit Definitions

| Unit ID | Directory | Kind | Component | Complexity | Repos (folders) |
|---------|-----------|------|-----------|------------|-----------------|
| U1 | `u1-operator-core` | service | OperatorCore | XL | `platform/operator/` |
| U2 | `u2-tenancy-manager` | service | TenancyManager | L | `platform/operator/internal/tenancy/` |
| U3 | `u3-monitoring-stack-manager` | service | MonitoringStackManager | M | `platform/operator/internal/monitoring/` |
| U4 | `u4-otel-pipeline` | service | OTelPipeline | M | `platform/operator/internal/otel/` |
| U5 | `u5-security-policy-engine` | service | SecurityPolicyEngine | M | `platform/operator/internal/security/` |
| U6 | `u6-vulnerability-gate` | service | VulnerabilityGate | L | `platform/operator/internal/gate/` |
| U7 | `u7-aggregation-api` | service | AggregationAPI | L | `platform/operator/internal/api/` |
| U8 | `u8-dashboard-ui` | ui | DashboardUI | L | `platform/dashboard/` |
| U9 | `u9-cli` | ui | CLI | M | `platform/cli/` |
| U10 | `u10-ai-rag-pipeline` | service | AiRagPipeline | M | `platform/operator/internal/ai/` |
| U11 | `u11-ebpf-profiling` | service | EbpfProfiling | M | `platform/operator/internal/ebpf/` |
| U12 | `u12-finops-allocator` | service | FinOpsAllocator | S | `platform/operator/internal/finops/` |
| U13 | `u13-cni-csi-adapters` | library | CniCsiAdapters | M | `platform/operator/internal/adapters/` |
| U14 | `u14-compliance-mapper` | service | ComplianceMapper | M | `platform/operator/internal/compliance/` |
| U15 | `u15-distribution-packager` | packaging | DistributionPackager | S | `platform/distribution/` |

### U1 — u1-operator-core (OperatorCore)

**Description:** Core Kubernetes operator built with Open Operator SDK/controller-runtime. Owns CRD lifecycle, reconciliation, status conditions, event emission, admission webhook registration, and the CRD framework used by all domain components. Provides the port/adapter boundary.

**Responsibilities:**
- CRD definition, versioning, conversion, deprecation policy
- Controller reconciliation loop and status management
- Admission webhook server and fail-closed admission path
- Operator health metrics, conditions, and Events
- Port/adapter interface definitions (adapters implement ports)

**Deployment model:** Independent deploy — operator binary + CRDs + RBAC + webhook manifests.

**Implementation notes and constraints:** Never imports concrete adapters or cloud-provider SDKs (NFR8.4 port/adapter boundary). Stateless/leader-elected where applicable (NFR2.4). Walking skeleton foundation with U2.

### U2 — u2-tenancy-manager (TenancyManager)

**Description:** First-class tenant management: Tenant CRD, namespace-as-tenant mapping, RBAC, quotas, rate limits, tenant lifecycle (create/update/suspend/delete), and tenant data scoping.

**Responsibilities:**
- Tenant CRD schema, validation, and lifecycle
- Namespace-as-tenant mapping with conflict detection and precedence
- Per-tenant RBAC role bindings (viewer/operator/admin)
- Per-tenant quotas and rate limits
- Tenant suspend/delete with defined data retention behaviour

**Deployment model:** Independent deploy — tenant CRD controller + RBAC + quota controllers.

**Implementation notes and constraints:** Walking skeleton foundation with U1. Defines tenant isolation boundaries enforced by every query path (FR5.5). No cluster-admin binding for normal operation (FR6.1).

### U3 — u3-monitoring-stack-manager (MonitoringStackManager)

**Description:** Deploys and manages the OSS monitoring stack (Grafana as a separate service, Prometheus or Mimir, Loki, Tempo) or attaches to an existing stack. Provisions Grafana datasources and dashboards as code.

**Responsibilities:**
- Grafana/Prometheus/Loki/Tempo deployment and lifecycle
- Attach-mode validation for existing stacks
- Grafana datasource and dashboard provisioning as code
- Alerting rule management with per-tenant namespacing
- Alertmanager configuration and notification routing

**Deployment model:** Independent deploy — monitoring stack controller + starter dashboards.

**Implementation notes and constraints:** Grafana deployed as separate service (AGPL, never linked into operator binary — FR16.1, project.md Forbidden). Depends on OTelPipeline for telemetry forwarding (async).

### U4 — u4-otel-pipeline (OTelPipeline)

**Description:** Manages OpenTelemetry Collector deployment and configuration (OTLP gRPC and HTTP receivers), streaming ingestion with pluggable adapters, batch processing backends, high-cardinality optimization, and trace sampling.

**Responsibilities:**
- OTel Collector deployment and configuration
- OTLP receiver management (gRPC and HTTP)
- Streaming ingestion adapter management (Kafka, Kinesis-compatible, offline/on-prem default)
- Batch processing backend integration
- High-cardinality time-series optimization and per-tenant cardinality limits
- Trace sampling (head/tail) and trace/metrics/log correlation

**Deployment model:** Independent deploy — OTel Collector DaemonSet/Deployment + pipeline controllers.

**Implementation notes and constraints:** Per-tenant cardinality limits prevent noisy neighbours (NFR5.2). Pluggable backends swap without changing application-facing APIs (NFR5.3).

### U5 — u5-security-policy-engine (SecurityPolicyEngine)

**Description:** Extensible security policy model enforced through admission webhooks and/or policy engines (OPA Gatekeeper/Kyverno adapters or native checks). Exposes extension points (SPI) for custom security checks.

**Responsibilities:**
- SecurityPolicy CRD schema and validation
- Admission webhook policy evaluation
- Extension point (SPI) registration for custom checks/evaluators
- Policy engine adapter management
- Secure-by-default admission controls configurable per tenant/cluster

**Deployment model:** Independent deploy — admission webhook server + policy engine adapters.

**Implementation notes and constraints:** Registers admission webhooks through OperatorCore (sync). Fail-closed defaults (FR7.3, NFR3.1).

### U6 — u6-vulnerability-gate (VulnerabilityGate)

**Description:** Agentic gated deployment: analyzes container images at admission using pluggable scanner adapters, produces/consumes SBOM data, caches results by image digest, fail-closed admission blocking Critical/High vulnerabilities.

**Responsibilities:**
- Container image vulnerability analysis via pluggable scanner adapters
- SBOM production and consumption
- Scan result caching by digest with TTL and DB-update invalidation
- Fail-closed gate: blocks Critical/High by default, configurable per tenant/cluster
- Time-boxed waivers with automatic expiry
- Emergency bypass via explicit policy only, auditable and reviewable

**Deployment model:** Independent deploy — admission gate controller + scanner adapters + cache.

**Implementation notes and constraints:** Fail-closed when scanner/database cannot complete unless explicit policy permits (FR8.6, NFR3.1). Project.md Forbidden: "NEVER admit a workload when a security-gate check cannot complete" — bypass only via explicit policy configuration, auditable and reviewable (FR8.8).

### U7 — u7-aggregation-api (AggregationAPI)

**Description:** Shared versioned API surface serving the dashboard, CLI, and CRDs. No client has a private backdoor path to data. Tenant-aware, RBAC-enforced, paginated and filtered.

**Responsibilities:**
- Versioned aggregation/query API for dashboard, CLI, CRDs
- Tenant-aware query enforcement (no cross-tenant data leakage)
- RBAC authorization on every API call (viewer/operator/admin)
- Pagination and filtering for all list/query results
- Consistent error shapes across all endpoints
- API versioning and deprecation policy

**Deployment model:** Independent deploy — API server + tenant-scoping middleware.

**Implementation notes and constraints:** Single owner of versioned API (FR9.1, ADR-002). DashboardUI and CLI are separate clients (ADR-006). Contract tests verify no private data paths (US7.1 AC7.1.1).

### U8 — u8-dashboard-ui (DashboardUI)

**Description:** Desktop web dashboard with WCAG 2.1 AA conformance, keyboard-only navigation, screen-reader support, and small-laptop responsiveness.

**Responsibilities:**
- All dashboard screens and navigation hierarchy
- Guided happy path (install → connect → discover → dashboard → investigate)
- Security posture and gate-decision view
- Investigation console with query editor and chatbot integration
- WCAG 2.1 AA accessibility (keyboard-only, screen reader, focus, contrast)

**Deployment model:** Independent deploy — TypeScript frontend, served as static assets or embedded.

**Implementation notes and constraints:** Consumes AggregationAPI only (no private data path — FR9.1). WCAG 2.1 AA conformance (FR10.5, NFR7.1). Small-laptop responsive (FR10.4). Grafana embedded as separate AGPL service.

### U9 — u9-cli (CLI)

**Description:** Terminal CLI operating over the shared Aggregation API. Supports install/connect, discovery, status/health, telemetry investigation, vulnerability and gate-decision inspection, waiver management, and chatbot.

**Responsibilities:**
- install/connect, discover, status, health commands
- telemetry investigation commands
- vulnerability and gate-decision inspection
- waiver management
- CLI chatbot (when AI enabled)
- Explicit confirmation for destructive/policy-changing operations

**Deployment model:** Independent deploy — Go CLI binary, distributed via OCI images/Helm/manifests.

**Implementation notes and constraints:** Plain-text tables by default, `--output json|yaml`, shell completion (bash/zsh/fish). Keyboard-first, screen-reader-friendly (no ANSI cursor repositioning). Destructive commands require explicit confirmation (FR11.3).

### U10 — u10-ai-rag-pipeline (AiRagPipeline)

**Description:** AI platform foundations: pluggable LLM provider, pluggable embeddings, cluster-local vector store, RAG pipeline for large-scale analysis, AI performance-analysis agents, tenant-scoped retrieval, AI safety.

**Responsibilities:**
- Pluggable LLM provider abstraction and embedding management
- Cluster-local vector store and RAG pipeline with incremental indexing
- AI performance-analysis agents for Java/Python/Go/Rust
- Tenant-scoped RAG retrieval
- AI safety: prompt-injection defences, human approval for cluster-changing actions

**Deployment model:** Independent deploy — AI pipeline workers + vector store.

**Implementation notes and constraints:** Graceful degradation when no model available (FR12.2, NFR2.3). No outbound network calls in local/air-gapped mode (FR12.4, NFR11.3). AI-proposed actions require human approval (NFR11.2).

### U11 — u11-ebpf-profiling (EbpfProfiling)

**Description:** eBPF-based profiling integrated with OpenTelemetry. Requires Linux kernel 5.4+ with BTF for CO-RE-based profiling; degrades gracefully to OTel SDK instrumentation when BTF/kernel support is absent.

**Responsibilities:**
- eBPF agent DaemonSet (separately scoped, minimal privileges)
- CO-RE-based eBPF profiling on kernel 5.4+ with BTF
- OTel integration: profiles linked to traces/metrics/logs
- Graceful degradation when BTF/kernel < 5.4

**Deployment model:** Independent deploy — eBPF DaemonSet with isolated RBAC.

**Implementation notes and constraints:** Separately scoped DaemonSet isolated from operator control plane (FR7.6, ADR-005). Kernel/BTF is an external dependency (graceful degradation — NFR6.2). Sends profiles through OTelPipeline (async).

### U12 — u12-finops-allocator (FinOpsAllocator)

**Description:** Basic FinOps cost allocation by tenant and namespace, computed from cluster and workload usage metrics through a pluggable on-prem cost model.

**Responsibilities:**
- Per-tenant and per-namespace cost allocation
- Pluggable on-prem cost model configuration
- Zero/unknown reporting for tenants without usage data

**Deployment model:** Independent deploy — cost allocation worker + API exposure.

**Implementation notes and constraints:** Basic cost allocation only — advanced FinOps dashboards out of scope for v1 (FR3.7, C-14). Tenants with no usage data reported as zero/unknown with clear reason (US2.6 AC2.6.2).

### U13 — u13-cni-csi-adapters (CniCsiAdapters)

**Description:** Pluggable adapters for CNI/CSI and cluster-tool monitoring: Cilium/Tetragon, Calico, and Rook/Ceph in Phase 2; Portworx and additional adapters later.

**Responsibilities:**
- Cilium/Tetragon adapter (network policy, Tetragon security events)
- Calico adapter (network policy, endpoint health)
- Rook/Ceph adapter (storage pools, health)
- Adapter status reporting and failure isolation

**Deployment model:** Library — adapter implementations imported by OTelPipeline; no standalone runtime.

**Implementation notes and constraints:** Adapter implementations live within owner component (ADR-007). Unknown adapters reported as unsupported without erroring the stack. One adapter failure doesn't break others (failure isolation).

### U14 — u14-compliance-mapper (ComplianceMapper)

**Description:** Inheritable control mappings for SOC 2 / ISO 27001, PCI DSS, HIPAA, GDPR/CCPA, and FedRAMP/CMMC with evidence generated from audit, policy, and configuration state.

**Responsibilities:**
- Inheritable control mappings for SOC 2, ISO 27001, PCI DSS, HIPAA, GDPR/CCPA, FedRAMP/CMMC
- Evidence generation from audit, policy, and configuration state
- Immutable, tamper-evident audit trail (≥ 90 days retention)
- Per-tenant retention and deletion (right-to-erasure)
- Data residency through region-pinned storage profiles
- Encryption at rest via pluggable KMS/Vault

**Deployment model:** Independent deploy — compliance mapper + audit storage.

**Implementation notes and constraints:** Project-level certification out of scope (platform supplies mappings/evidence only — NFR9). Audit records immutable and tamper-evident (FR15.2). No secrets in logs/events/conditions/errors (FR15.5).

### U15 — u15-distribution-packager (DistributionPackager)

**Description:** Produces distribution artifacts: OCI images, Helm charts, plain manifests, SBOM, signatures/provenance, and an air-gapped OCI bundle.

**Responsibilities:**
- OCI image build (minimal/distroless, non-root, read-only root filesystem)
- Helm chart and plain manifest generation with drift checks
- SBOM generation and image signing/provenance
- Air-gapped OCI bundle assembly (images, charts, vulnerability DBs)
- OLM bundle/CSV validation in CI
- License compatibility gate (permissive allowlist, AGPL separation)

**Deployment model:** Packaging — build-time concern, no standalone runtime.

**Implementation notes and constraints:** Fails build on AGPL-in-binary or disallowed-license violations (project.md Forbidden). Offline mirror refresh for air-gapped environments (NFR6.6). Images pinned by digest, no `latest` tags.

---

## Walking Skeleton

Walking skeleton is ON (team practices, confirmed at Practices Discovery). The first Units in resolved DAG order — U1 (OperatorCore) and U2 (TenancyManager) — form the smallest working integrated slice:

1. **U1 (OperatorCore)** installs the operator, CRDs, controllers, and admission webhook.
2. **U2 (TenancyManager)** adds the Tenant CRD, namespace mapping, and RBAC.
3. Together they enable: deploy the operator → create a Tenant CR → monitoring stack ready (U3) → vulnerable image blocked with a recorded decision (U5 + U6).

U1 has no dependencies (builds first). U2 depends on U1. The full walking skeleton (including vulnerability gating) is achieved once U5 (SecurityPolicyEngine) and U6 (VulnerabilityGate) are also built, all within the early topological order.

---

## Repos

This work records a single repo: `operator-cicd`. Each Unit changes folders inside it, as listed in the Repos column above. What a Unit changes is whatever its build writes under its folder; the list is a guide for whoever builds the Unit and is easy to change.
