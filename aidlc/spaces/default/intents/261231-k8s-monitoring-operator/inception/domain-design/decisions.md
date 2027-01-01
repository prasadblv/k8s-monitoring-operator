# Architecture Decision Records — Domain Design

## Sources
- [components] Component catalogue — components.md (13 components, entity ownership, dependency graph)
- [requirements] Requirements Analysis — requirements.md (FR1–FR16, NFR1–NFR12)
- [stories] User Stories — stories.md (62 stories US1.1–US11.3)
- [team-practices] Practices Discovery — team-practices.md (port/adapter boundary, NFR8.4, polyglot toolchain)

## ADR Index

| ADR | Title | Status | Date |
|-----|-------|--------|------|
| ADR-001 | Component decomposition by bounded context / domain area | Accepted | 2026-12-31 |
| ADR-002 | Single shared AggregationAPI component for dashboard, CLI, and CRDs | Accepted | 2026-12-31 |
| ADR-003 | Single entity ownership — every domain entity has exactly one owning component | Accepted | 2026-12-31 |
| ADR-004 | Sync for admission-gate/query paths; async/event for pipelines, audit, RAG | Accepted | 2026-12-31 |
| ADR-005 | EbpfProfiling as a separate component with isolated RBAC | Accepted | 2026-12-31 |
| ADR-006 | DashboardUI and CLI as separate components over AggregationAPI | Accepted | 2026-12-31 |
| ADR-007 | Pluggable adapters implemented within owner components, not separate components | Accepted | 2026-12-31 |

---

## ADR-001: Component decomposition by bounded context / domain area

**Status:** Accepted

**Date:** 2026-12-31

**Context:**
The system spans operator core, tenancy, monitoring stack, OTel pipeline, security framework, vulnerability gate, dashboard/CLI API, AI/RAG, eBPF profiling, FinOps, CNI/CSI adapters, compliance, and distribution. Two decomposition approaches were viable:

- Option A: Bounded context / domain area — 13 components aligned to story epics (OperatorCore, TenancyManager, MonitoringStackManager, OTelPipeline, SecurityPolicyEngine, VulnerabilityGate, AggregationAPI, AiRagPipeline, EbpfProfiling, FinOpsAllocator, CniCsiAdapters, ComplianceMapper, DistributionPackager).
- Option B: Technical layer — 6 components (API Gateway, Controller Layer, Admission Webhook Layer, Collector Layer, Scanner/Gate Layer, UI Layer).

The domain-context approach aligns component boundaries with bounded contexts, gives each component distinct lifecycle and data ownership, supports the port/adapter architecture mandated by NFR8.4, and maps cleanly to the 62 user stories across 11 epics. The layered approach would group unrelated concerns together (e.g., admission webhook and vulnerability scanning in the same layer) and obscure data ownership boundaries needed for tenant isolation.

**Decision:**
Decompose the system into 13 domain-context components as listed in the component catalogue (components.md Part A). Each component owns a distinct set of entities and has a distinct lifecycle.

**Consequences:**

Positive:
- Clear data ownership: every entity has exactly one owning component, supporting tenant isolation (FR5.5).
- Independent testability: each component can be tested in isolation with stub/mock dependencies.
- Maps cleanly to story epics for delivery planning and unit decomposition.
- Supports port/adapter architecture: operator core depends on interfaces, never concrete adapters (NFR8.4).

Negative:
- More component boundaries to manage (13 vs 6), slightly higher integration surface.
- Cross-component queries route through AggregationAPI, adding one hop for dashboard/CLI data access.

Neutral:
- Unit decomposition (Units Generation) will group these components into deployable units; the domain design does not prescribe deployment topology.

**Alternatives Considered:**

Alternative 1: Technical layer decomposition (6 components).
- Pros: Fewer components, simpler dependency graph.
- Cons: Groups unrelated concerns together; obscures data ownership needed for tenant isolation; does not map cleanly to story epics; violates the port/adapter principle of NFR8.4 by mixing layers.

---

## ADR-002: Single shared AggregationAPI component

**Status:** Accepted

**Date:** 2026-12-31

**Context:**
FR9.1 requires the dashboard, CLI, and CRDs to share one versioned API surface with no private backdoor paths. Two approaches were viable:

- Option A: One AggregationAPI component — single owner of the versioned API, tenant-aware, RBAC-enforced, paginated; DashboardUI and CLI are separate clients over this API.
- Option B: Split into DashboardAPI and CLIAPI components sharing an internal contract — risks private backdoor paths (violates FR9.1).

**Decision:**
Use a single AggregationAPI component as the sole data source for DashboardUI and CLI. Neither UI has a private data path; both consume the same versioned, tenant-aware, RBAC-enforced API (verified by contract tests per US7.1 AC7.1.1).

**Consequences:**

Positive:
- Guarantees FR9.1: no private backdoor paths; dashboard, CLI, and CRDs share one API surface.
- Tenant isolation enforced at one point (the API), simplifying security-gate verification (FR5.5).
- Consistent error shapes and pagination across all clients (FR9.2).

Negative:
- All dashboard/CLI data access routes through one component; it becomes a central integration point requiring careful availability design (NFR2.4).

Neutral:
- DashboardUI and CLI remain separate components (ADR-006) with independent UI concerns, but share the same data layer.

**Alternatives Considered:**

Alternative 1: Split DashboardAPI and CLIAPI.
- Pros: Independent evolution of API shapes per client.
- Cons: Violates FR9.1 (private backdoor paths); tenant isolation must be enforced in two places; inconsistent error shapes possible.

---

## ADR-003: Single entity ownership

**Status:** Accepted

**Date:** 2026-12-31

**Context:**
The domain model includes entities such as Tenant, NamespaceMapping, SecurityPolicy, VulnerabilityGatePolicy, Waiver, MonitoringStack, OTelCollector, DataBackend, AuditRecord, RBACRole, ComplianceMapping, CostAllocation, ScanResult, ImageVulnerability, Profile, RAGDocument, and ChatbotSession. Two approaches were viable:

- Option A: Every entity has exactly one owning component; cross-component references are by entity ID only (DDD aggregate root pattern).
- Option B: Allow shared entity ownership between two components where lifecycle is coupled (a design smell that must be documented).

**Decision:**
Every domain entity has exactly one owning component. Cross-component references use entity IDs and are declared in the component catalogue. This enforces tenant isolation — the platform's core security claim — by preventing ambiguous data ownership that could lead to cross-tenant data leaks.

**Consequences:**

Positive:
- Strong tenant isolation guarantee (FR5.5): one component is accountable for each entity's data and access control.
- Clear responsibility for data mutations, retention, and deletion (FR5.3, FR15.3).
- Simpler consistency model: no distributed transactions across component-owned entities.

Negative:
- Cross-component reads require API calls through AggregationAPI rather than direct data access; slightly higher latency for aggregate views.

Neutral:
- If future requirements genuinely need shared ownership, the decision can be revisited via a new ADR; it is not easily reversible once code is written.

**Alternatives Considered:**

Alternative 1: Shared entity ownership where lifecycle is coupled.
- Pros: Simpler for tightly coupled entities (e.g., Tenant and NamespaceMapping could be co-owned).
- Cons: Ambiguous ownership is a design smell; risks cross-tenant data leaks; violates the principle that tenant isolation is the core security claim.

---

## ADR-004: Sync for admission-gate/query paths; async/event for pipelines, audit, RAG

**Status:** Accepted

**Date:** 2026-12-31

**Context:**
Inter-component interaction styles must balance availability, consistency, and failure isolation. Admission-gate decisions must be synchronous and fail-closed (FR8.5, FR8.6, NFR3.1); query paths must return consistent results (FR9.2). Observability pipelines, audit recording, RAG indexing, and non-critical notifications can tolerate eventual consistency.

- Option A: Sync REST/gRPC for admission-gate and query paths; async/event for observability pipelines, audit recording, RAG indexing, and non-critical notifications.
- Option B: Async/event for all inter-component communication.
- Option C: Sync for all calls.

**Decision:**
Default to sync REST/gRPC for admission-gate and query paths (must be available, fail-closed); use async/event for observability pipelines, audit recording, RAG indexing, and non-critical notifications.

**Consequences:**

Positive:
- Admission gate remains available and fail-closed (FR8.5, FR8.6, NFR3.1, NFR2.4).
- Query paths return consistent, paginated, tenant-aware results (FR9.2).
- Pipeline and audit failures don't block admission decisions; graceful degradation (NFR2.3).

Negative:
- Two interaction styles to manage and test; sync paths require timeout/circuit-breaker configuration (NFR design).

Neutral:
- Circuit breakers and bulkheads (per NFR design patterns) protect sync paths from cascading failures.

**Alternatives Considered:**

Alternative 1: Async/event for all communication.
- Pros: Loose coupling, eventual consistency everywhere.
- Cons: Admission decisions cannot be made synchronously; violates FR8.5/FAIL-closed requirement; NFR1.4 (webhook P99 ≤ 500ms) unachievable.

Alternative 2: Sync for all calls.
- Pros: Strongest consistency, simplest model.
- Cons: Availability coupling — a downstream failure blocks admission; violates graceful degradation (NFR2.3).

---

## ADR-005: EbpfProfiling as a separate component

**Status:** Accepted

**Date:** 2026-12-31

**Context:**
FR7.6 requires the eBPF agent to be a separately scoped, minimal, privileged DaemonSet isolated from the operator control plane, with kernel 5.4+ BTF and graceful degradation. Two approaches were viable:

- Option A: EbpfProfiling as its own component with external_dependencies on kernel/BTF and OTel; isolated RBAC; no other component depends on it directly.
- Option B: Fold eBPF into OTelPipeline as a sub-capability.

**Decision:**
EbpfProfiling is its own component. It sends profiles through the OTel pipeline (async), exposes profiling status through AggregationAPI, and runs only where explicitly enabled. Disabling it leaves the rest of the platform unaffected (NFR2.3).

**Consequences:**

Positive:
- Isolated privilege: eBPF DaemonSet has its own ServiceAccount and minimal capabilities; not part of the operator control plane (FR7.6, NFR3.2).
- Graceful degradation: unsupported kernels report "eBPF unavailable" and fall back to OTel SDK instrumentation (NFR2.3, NFR6.2).
- Independent failure: eBPF agent issues don't affect core monitoring or admission gating.

Negative:
- Additional component to package and distribute (air-gapped bundle must include eBPF agent image separately).

Neutral:
- Profiling data flows through OTelPipeline for correlation with traces/metrics/logs (FR13.4).

**Alternatives Considered:**

Alternative 1: Fold eBPF into OTelPipeline.
- Pros: Fewer components, simpler catalogue.
- Cons: Weakens isolation boundary (FR7.6 requires separate scope); couples kernel/BTF dependency to core telemetry pipeline; no graceful degradation boundary.

---

## ADR-006: DashboardUI and CLI as separate components over AggregationAPI

**Status:** Accepted

**Date:** 2026-12-31

**Context:**
FR10.4/NFR7.1 require a responsive dashboard and a terminal CLI, both over the shared API (FR9.1). The refined mockups specify WCAG 2.1 AA, keyboard-only navigation, screen-reader support, and small-laptop responsiveness for the dashboard. Two approaches were viable:

- Option A: DashboardUI and CLI as separate UI components, both clients over AggregationAPI.
- Option B: One UI component owning both dashboard and CLI code.

**Decision:**
DashboardUI and CLI are separate components, both clients over AggregationAPI. DashboardUI owns WCAG 2.1 AA, responsive breakpoints, keyboard/screen-reader behavior, and Grafana embed. CLI owns plain-text tables, --output json|yaml, shell completion, and keyboard-first terminal interaction.

**Consequences:**

Positive:
- DashboardUI can focus on WCAG 2.1 AA and responsive design without CLI concerns (NFR7.1).
- CLI remains keyboard-first and screen-reader-friendly (no ANSI cursor repositioning) without web UI concerns (FR10.4).
- Independent deployment and versioning of UI clients.

Negative:
- Two UI components to maintain; shared design tokens must be kept consistent (design-system-mapping.md).

Neutral:
- Both components consume AggregationAPI only; neither has a private data path (FR9.1).

**Alternatives Considered:**

Alternative 1: One UI component owning both dashboard and CLI.
- Pros: Single UI codebase, shared code between dashboard and CLI.
- Cons: Mixes web accessibility concerns (WCAG 2.1 AA, ARIA, focus management) with terminal concerns (plain-text, json/yaml, shell completion); harder to test accessibility in isolation.

---

## ADR-007: Pluggable adapters within owner components

**Status:** Accepted

**Date:** 2026-12-31

**Context:**
FR16.3 requires documented extension interfaces with at least one reference implementation and contract tests per interface (scanners, streaming adapters, CNI/CSI adapters, data backends, policy evaluators). Two approaches were viable:

- Option A: Adapter implementations live within their owner components; extension points are documented interfaces within those components (e.g., VulnerabilityGate owns Trivy/Grype adapter implementations).
- Option B: Each adapter family is its own component (ScannerAdapter, StreamingAdapter, CniCsiAdapter, DataBackendAdapter).

**Decision:**
Adapter implementations live within their owner components. Extension points (SPI) are documented interfaces within each owner component, with at least one reference implementation and contract tests per interface. Adapters are not independent components because they don't have their own lifecycles or data ownership — they are configuration variations of their owner components.

**Consequences:**

Positive:
- Adapter lifecycle is coupled to its owner component (e.g., scanner adapter releases with VulnerabilityGate).
- Documented SPI interfaces within owner components satisfy FR16.3 (reference implementation + contract tests).
- No artificial component boundaries for configuration variations.

Negative:
- Owner components are slightly larger (contain adapter interface + implementations).

Neutral:
- If an adapter family grows to warrant independent lifecycle/deployment, the decision can be revisited via a new ADR.

**Alternatives Considered:**

Alternative 1: Each adapter family as its own component.
- Pros: Independent adapter evolution and deployment.
- Cons: Adapters have no independent lifecycle or data ownership; would create components with no entities and trivial dependencies, violating the component definition (bounded piece of software with its own business logic, entities, and lifecycle).
