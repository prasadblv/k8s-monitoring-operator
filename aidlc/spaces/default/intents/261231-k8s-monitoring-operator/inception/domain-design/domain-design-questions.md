# Domain Design — Design Plan and Questions

## Sources
- [requirements] Requirements Analysis — requirements.md (FR1–FR16, NFR1–NFR12) and traceability.json
- [stories] User Stories — stories.md (62 stories US1.1–US11.3, epics 1–11)
- [team-practices] Practices Discovery — team-practices.md (trunk-based PRs to master, polyglot toolchain, 80% coverage, supply-chain gates, port/adapter boundary)
- [mockups] Refined Mockups — mockups.md, interaction-spec.md, design-system-mapping.md (shared API surface, WCAG 2.1 AA, Grafana separate AGPL service)

## Confirmed context from prior stages
- One operator per cluster; central dashboard aggregates via read-only versioned API (FR1.6)
- First-class Tenant CRD + namespace-as-tenant mapping (FR5.1–FR5.3)
- Fail-closed vulnerability gate with time-boxed waivers and explicit emergency bypass (FR8.5–FR8.9)
- Pluggable OTel pipeline, streaming adapters, batch backends (FR3.6, FR4.4–FR4.7)
- Shared versioned API surface for dashboard/CLI/CRDs (FR9.1–FR9.2)
- AGPL Grafana deployed separately, never linked into operator binary (FR16.1, project.md Forbidden)
- Port/adapter architecture: api/v1alpha1/, internal/controller/, adapters under internal/ (NFR8.4)
- Open Operator SDK (Go, controller-runtime); Kubernetes 1.27+; amd64+arm64 (C-09, NFR6.1, NFR6.3)
- eBPF agent: separate DaemonSet, kernel 5.4+ BTF, graceful degradation (FR7.6, NFR6.2)
- Air-gapped-first, offline mirrors for images/charts/vulnerability DBs (NFR6.6, FR16.2)

---

## Q1. Component decomposition approach — how should logical building blocks be grouped?

The system spans operator core, tenancy, monitoring stack, OTel pipeline, security framework, vulnerability gate, dashboard/CLI API, AI/RAG, eBPF profiling, FinOps, CNI/CSI adapters, compliance, and distribution. Each component is a bounded piece of code you write (not infrastructure you deploy).

- **A.** By bounded context / domain area: OperatorCore, TenancyManager, MonitoringStackManager, OTelPipeline, SecurityPolicyEngine, VulnerabilityGate, AggregationAPI, AiRagPipeline, EbpfProfiling, FinOpsAllocator, CniCsiAdapters, ComplianceMapper, DistributionPackager (13 components, aligned to story epics)
- **B.** By technical layer: API Gateway, Controller Layer, Admission Webhook Layer, Collector Layer, Scanner/Gate Layer, UI Layer (6 components, layered architecture)
- **C.** Hybrid: domain contexts for business logic with a single shared AggregationAPI component serving dashboard/CLI/CRDs, plus infrastructure-facing components as separate building blocks
- **X.** Other (please specify)

[Answer]: 1

## Q2. Should the shared Aggregation API (serving dashboard, CLI, and CRDs) be one component or split per entry point?

FR9.1 requires dashboard, CLI, and CRDs to share one versioned API surface with no private backdoor paths.

- **A.** One AggregationAPI component — single owner of the versioned API, tenant-aware, RBAC-enforced, paginated; dashboard and CLI are separate clients over this API
- **B.** Split into DashboardAPI and CLIAPI components sharing an internal contract — risks private backdoor paths (violates FR9.1)
- **C.** AggregationAPI as a thin facade over per-domain API controllers (one per component) — dashboard/CLI call the facade
- **X.** Other (please specify)

[Answer]: 1

## Q3. Entity ownership — confirm each domain entity has exactly one owning component

Entities include: Tenant, NamespaceMapping, SecurityPolicy, VulnerabilityGatePolicy, Waiver, MonitoringStack, OTelCollector, DataBackend, AuditRecord, RBACRole, ComplianceMapping, CostAllocation, ScanResult, ImageVulnerability, Profile, RAGDocument, ChatbotSession. Each entity must have exactly one owning component per the stage's well-formedness rules.

- **A.** Confirm: every entity listed above (and any others discovered) is assigned to exactly one owning component in the component catalogue
- **B.** Allow shared entity ownership between two components where lifecycle is coupled (design smell — document the rationale)
- **X.** Other (please specify)

[Answer]: 1

## Q4. Interaction styles between components — sync vs async vs event for each dependency?

Components call each other through declared `depends_on` with an interaction style. Cross-component calls that must remain available during outages should use async/event styles; admission-gate-critical calls should be sync fail-closed.

- **A.** Default to sync REST/gRPC for admission-gate and query paths (must be available, fail-closed); async/event for observability pipelines, audit recording, RAG indexing, and non-critical notifications
- **B.** Default to async/event for all inter-component communication (loose coupling, eventual consistency everywhere)
- **C.** Default to sync for all calls (simplest, strongest consistency); accept availability coupling
- **X.** Other (please specify)

[Answer]: 1

## Q5. Should the eBPF profiling agent be its own component?

FR7.6: eBPF agent is a separately scoped, minimal, privileged DaemonSet isolated from the operator control plane. It requires kernel 5.4+ BTF with graceful degradation.

- **A.** Yes — EbpfAgent as its own component with external_dependencies on the kernel/BTF and OTel; isolated RBAC; no other component depends on it directly
- **B.** No — fold eBPF into OTelPipeline component as a sub-capability (simpler catalogue, weaker isolation boundary)
- **X.** Other (please specify)

[Answer]: 1

## Q6. UI component structure — dashboard and CLI as separate components over the Aggregation API?

FR10.4/NFR7.1 require a responsive dashboard and a terminal CLI, both over the shared API (FR9.1). The refined mockups specify WCAG 2.1 AA, keyboard-only, screen reader support, and small-laptop responsiveness.

- **A.** DashboardUI and CLI as separate UI components, both clients over AggregationAPI; DashboardUI component owns WCAG 2.1 AA, responsive breakpoints, keyboard/screen-reader behavior; CLI component owns plain-text tables, json/yaml output, shell completion
- **B.** One UI component owning both dashboard and CLI code (shared UI codebase)
- **X.** Other (please specify)

[Answer]: 1

## Q7. Pluggable adapter components — are scanners, streaming adapters, CNI/CSI adapters, and data backends separate components or adapter implementations within owner components?

FR16.3 requires documented extension interfaces with at least one reference implementation and contract tests per interface.

- **A.** Adapter implementations live within their owner components (e.g., VulnerabilityGate owns Trivy/Grype adapter implementations; OTelPipeline owns Kafka/Kinesis adapter implementations); extension points are documented interfaces within those components
- **B.** Each adapter family is its own component (ScannerAdapter, StreamingAdapter, CniCsiAdapter, DataBackendAdapter) with the owner component depending on it
- **X.** Other (please specify)

[Answer]: 1

## Consolidated Summary Confirmation
- Component decomposition: bounded context / domain area — 13 components (OperatorCore, TenancyManager, MonitoringStackManager, OTelPipeline, SecurityPolicyEngine, VulnerabilityGate, AggregationAPI, AiRagPipeline, EbpfProfiling, FinOpsAllocator, CniCsiAdapters, ComplianceMapper, DistributionPackager) aligned to story epics [Q1].
- Aggregation API: single AggregationAPI component owning the versioned API, tenant-aware, RBAC-enforced, paginated; DashboardUI and CLI are separate clients [Q2].
- Entity ownership: every domain entity has exactly one owning component; no shared ownership [Q3].
- Interaction styles: sync REST/gRPC for admission-gate and query paths; async/event for observability pipelines, audit recording, RAG indexing, and non-critical notifications [Q4].
- eBPF agent: EbpfProfiling as its own component with isolated RBAC, kernel/BTF external dependency, graceful degradation [Q5].
- UI structure: DashboardUI and CLI as separate components over AggregationAPI; DashboardUI owns WCAG 2.1 AA/responsive/keyboard/screen-reader; CLI owns plain-text/json-yaml/shell completion [Q6].
- Pluggable adapters: adapter implementations live within owner components; extension points documented as SPI interfaces with reference implementations and contract tests [Q7].

- Looks correct
- Request changes

[Answer]: Looks correct
