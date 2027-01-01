# Units Generation — Decomposition Plan and Questions

## Sources
- [components] Domain Design — components.md (13 components: OperatorCore, TenancyManager, MonitoringStackManager, OTelPipeline, SecurityPolicyEngine, VulnerabilityGate, AggregationAPI, AiRagPipeline, EbpfProfiling, FinOpsAllocator, CniCsiAdapters, ComplianceMapper, DistributionPackager)
- [decisions] Domain Design — decisions.md (ADR-001–ADR-007, all Accepted)
- [requirements] Requirements Analysis — requirements.md (FR1–FR16, NFR1–NFR12)
- [stories] User Stories — stories.md (62 stories US1.1–US11.3, epics 1–11)
- [mockups] Refined Mockups — mockups.md (14 screens S-01–S-14), interaction-spec.md
- [team-practices] Practices Discovery — trunk-based PRs to master, walking skeleton ON, 80% coverage floor, supply-chain gates

## Confirmed context from prior stages
- **Walking skeleton:** ON — first Unit in resolved DAG order is the smallest working integrated slice
- **Component decomposition:** domain-context / bounded context (ADR-001)
- **Aggregation API:** single AggregationAPI component, DashboardUI and CLI separate clients (ADR-002, ADR-006)
- **Entity ownership:** every entity has exactly one owning component (ADR-003)
- **Interaction styles:** sync for admission-gate/query, async/event for pipelines (ADR-004)
- **eBPF:** separate component, graceful degradation (ADR-005)
- **Adapters:** within owner components (ADR-007)
- **AGPL:** Grafana is external dependency, not linked into operator binary

## Decomposition constraints (from ADRs and stage rules)
- The fenced yaml edge block is REQUIRED — must be present, well-formed, cycle-free
- Units may not depend on themselves; every depends_on name must be a declared unit; graph must be acyclic
- This stage describes topology only — MUST NOT recommend implementation order or critical path (that is Delivery Planning's job)
- When skeleton-on applies, the first Unit in resolved DAG order must be the smallest working integrated slice
- Unit kind: service | spec | ui | packaging | library

---

## Q1. Unit boundary strategy — how should the 13 components be grouped into Units of Work?

- **A. By component (1:1 mapping):** Each domain-design component becomes its own Unit (13 Units). Boundaries match components exactly; each Unit owns its component's entities and code.
- **B. By story epic (aligned to user-stories epics):** Group components by the 11 story epics (Operator Installation & Lifecycle, Monitoring Stack, OTel & Data Pipeline, Multi-tenancy & RBAC, Security Framework, Vulnerability Gate, Dashboard, CLI, AI Agents/eBPF/RAG, Compliance, Distribution). Fewer Units, each may span multiple components.
- **C. Hybrid — foundation core + capability units:** OperatorCore + TenancyManager as the foundation Unit; remaining components grouped by domain into capability Units. Matches the walking-skeleton requirement (foundation first).
- **X.** Other (please specify)

[Answer]: 1

## Q2. Unit granularity preference — how fine-grained should Units be?

- **A. Fine-grained:** ~12–16 Units, each focused and independently testable. Matches the Comprehensive depth and team's test isolation principle.
- **B. Medium-grained:** ~6–10 Units, each spanning a cohesive capability area. Balances independence with manageable overhead.
- **C. Coarse-grained:** ~3–5 Units, each large and cross-cutting. Fewer dependency edges but less independent testability.
- **X.** Other (please specify)

[Answer]: 1

## Q3. Walking skeleton — confirm the first Unit is the smallest integrated slice?

Walking skeleton is ON. The first Unit in the resolved DAG order must be the smallest working integrated slice that runs end to end (install operator → tenant CR → monitoring stack ready → vulnerable image blocked with a recorded decision), before later Units begin.

- **A. Confirm:** first Unit = OperatorCore + TenancyManager foundation (install + tenant + admission gate), later Units add monitoring, OTel, security, AI, etc.
- **B. First Unit = OperatorCore only:** install and CRD framework, with tenant/gate as a separate second Unit
- **C. First Unit = full Phase 1 MVP:** all Phase 1 Must-Have stories in one initial Unit
- **X.** Other (please specify)

[Answer]: 1

## Q4. Dependency ordering — how should the DAG edges reflect build/test order?

- **A. Strict topological:** edges reflect what code/tests need to build/pass; units with no edge between them may be built in parallel (independent copies). No implied sequence beyond dependencies.
- **B. Allow parallelism between independent units:** explicitly mark independent unit sets that can be developed simultaneously (topological sort allows multiple valid orderings).
- **X.** Other (please specify)

[Answer]: 1

## Q5. Integration points and contracts between units — how are they expressed?

- **A. Via AggregationAPI:** dashboard/CLI units consume AggregationAPI; security and vulnerability units expose through AggregationAPI; contracts are the shared API + CRDs.
- **B. Direct unit-to-unit APIs:** each pair of dependent units defines its own contract interface.
- **C. Hybrid:** AggregationAPI for UI-facing data; direct contracts for internal unit-to-unit communication (e.g., OTelPipeline → MonitoringStackManager).
- **X.** Other (please specify)

[Answer]: 1

## Q6. Deployment model — how are Units deployed?

- **A. Independent deploy:** each Unit can be built and deployed independently (matches polyglot, port/adapter architecture).
- **B. Monolithic deploy:** all Units deploy together as one operator binary + charts.
- **C. Hybrid:** core (OperatorCore + TenancyManager + AggregationAPI) deploys together; capability Units (AiRagPipeline, EbpfProfiling, etc.) deploy independently as optional add-ons.
- **X.** Other (please specify)

[Answer]: 1

## Q7. Unit kind assignment — what kind does each Unit carry?

- **A. Assign kinds per Unit based on what it IS:** service (deployed executable), spec (contract/schema), ui (frontend), packaging (build/distribution), library (reusable code). Units without a clear fit get the full design-artifact matrix.
- **B. All Units are `service` kind:** every Unit produces deployable code; kinds not used.
- **X.** Other (please specify)

[Answer]: 1

## Consolidated Summary Confirmation
- Unit boundary strategy: by component (1:1 mapping) — 13 Units matching the 13 domain-design components (OperatorCore, TenancyManager, MonitoringStackManager, OTelPipeline, SecurityPolicyEngine, VulnerabilityGate, AggregationAPI, AiRagPipeline, EbpfProfiling, FinOpsAllocator, CniCsiAdapters, ComplianceMapper, DistributionPackager) [Q1].
- Unit granularity: fine-grained — ~12–16 Units, each focused and independently testable [Q2].
- Walking skeleton: confirmed — first Unit = OperatorCore + TenancyManager foundation (install + tenant + admission gate), later Units add monitoring, OTel, security, AI, etc. [Q3].
- Dependency ordering: strict topological — edges reflect what code/tests need to build/pass; units with no edge between them may be built in parallel [Q4].
- Integration points: via AggregationAPI — dashboard/CLI units consume AggregationAPI; security and vulnerability units expose through AggregationAPI; contracts are the shared API + CRDs [Q5].
- Deployment model: independent deploy — each Unit can be built and deployed independently [Q6].
- Unit kind assignment: assign kinds per Unit based on what it IS (service | spec | ui | packaging | library); Units without a clear fit get the full design-artifact matrix [Q7].

- Looks correct
- Request changes

[Answer]: Looks correct
