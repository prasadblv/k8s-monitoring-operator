# Delivery Planning — Risk and Sequencing Rationale

## Sources
- [requirements] Requirements Analysis — requirements.md (FR1–FR16, NFR1–NFR12)
- [stories] User Stories — stories.md (62 stories, epics 1–11)
- [components] Domain Design — components.md (component dependency graph, ADRs)
- [unit-of-work] Units Generation — unit-of-work.md (15 Units, complexity, walking skeleton)
- [unit-of-work-dependency] Units Generation — unit-of-work-dependency.md (28 dependency edges, build batches)
- [contract-summary] Contract Design — contract-summary.md (32 contracts, contract ownership)
- [team-practices] Practices Discovery — team-practices.md (walking skeleton ON, 80% coverage floor, supply-chain gates, single-environment deployment)

## Definitions used in this file
- **Bolt:** one build pass over a piece of the work, ending in something that runs. Here one Bolt delivers one Unit of Work (U1–U15).
- **Walking skeleton:** the smallest working end-to-end slice through the real integration points (deploy operator → create Tenant CR → monitoring stack ready → vulnerable image blocked with a recorded decision). It is built first and verified before later Units.
- **WSJF (Weighted Shortest Job First):** a scoring model (Reinertsen's CD3 / SAFe WSJF) where sequence score = (user-business value + time criticality + risk-reduction value) ÷ job size; higher score ships first.
- **Confidence hypothesis:** the observable behaviour that shipping a Bolt validates or falsifies.
- **Value-first heuristic:** sequence work so the highest-value Phase 1 MVP capability is built first, constrained by the dependency DAG.

## Chosen sequencing heuristic

**Heuristic used: walking-skeleton-first + value-first (Phase 1 MVP value first, then Phase 2/3), constrained by the Unit dependency DAG.** No formal WSJF scoring model was selected (Q2 = value-first without numeric score). The walking skeleton is fixed as the first five Bolts because team practices affirm it is ON and because it proves the security-critical, multi-tenant core end to end.

### Why not WSJF scoring?
A WSJF-style score was offered (value 40% + risk-reduction 30% + urgency 10% over job size 20%) and considered against Reinertsen's CD3 and SAFe WSJF guidance. It was not chosen because:
- The team is an open-source community mob with best-effort variable capacity; precise job-size estimates would be guesses and would create false precision.
- The walking-skeleton stance already fixes the first slice; and the value ordering for the remaining Bolts follows the requirements' Phase 1 / Phase 2 / Phase 3 priorities and the DAG prerequisites (for example U11/U12/U13 must precede U7 because U7 depends on them).
- A qualitative value-first argument is auditable against FR/NFR priorities and easier for community contributors to understand.

Cohn's value-first / walking-skeleton guidance and the safe dependency-respecting approach are reflected in the ordering: ship the thinnest working slice first, then the highest-value core pipeline and packaging, then shared API/clients, then compliance/AI depth.

## Why walking skeleton (B01–B05) comes first
- **Team practices mandate it:** team-practices.md affirms walking skeleton ON, with U1+U2 foundation.
- **Highest risk is security + multi-tenancy + admission:** the fail-closed vulnerability gate sits on the contract path (project.md Forbidden: never admit when a security-gate check cannot complete). Proving install → tenant CR → monitoring stack ready → vulnerable image blocked early de-risks the architecture before UI/AI/compliance work builds on it.
- **Integration proof:** B01 (U1) + B02 (U2) establish CRD framework, reconciliation, admission webhook, Tenant CRD, RBAC; B03 (U3) proves managed/attached Grafana/Prometheus/Loki/Tempo provisioning (with AGPL separation); B04 (U5) proves policy admission; B05 (U6) completes the blocking gate with a recorded decision.
- **Skeleton completion defined:** Bolt B05 is the walking-skeleton completion checkpoint; it requires the full end-to-end slice and the human skeleton checkpoint approval before later Units proceed (Construction Checkpoints enabled).

## Value-first order after the skeleton

| Bolt | Unit | Why this position |
|---|---|---|
| B01 | U1 OperatorCore | No dependencies; foundation for all Units; required for walking skeleton. |
| B02 | U2 TenancyManager | Depends on U1; completes foundation with U1; establishes tenant isolation/RBAC. |
| B03 | U3 MonitoringStackManager | Depends on U1; delivers "monitoring stack ready" in the skeleton; core observability value. |
| B04 | U5 SecurityPolicyEngine | Depends on U1; delivers admission policy enforcement; prerequisite for U6. |
| B05 | U6 VulnerabilityGate | Depends on U1, U5; completes walking skeleton with fail-closed gate and recorded decision. |
| B06 | U4 OTelPipeline | Depends on U1; core telemetry pipeline for all telemetry; prerequisite for U7/U10/U11/U12/U13. |
| B07 | U15 DistributionPackager | Depends on U1; Phase 1 packaging (Helm/manifests/OLM/SBOM/air-gapped bundle) enables installation/release and is independent of later Units; brings supply-chain gates online early. |
| B08 | U11 EbpfProfiling | Depends on U4; DAG prerequisite for U7; eBPF is a skill-gap area best started once pipeline exists, with recruitment during earlier Bolts. |
| B09 | U12 FinOpsAllocator | Depends on U2, U4; DAG prerequisite for U7; delivers basic cost allocation (advanced dashboards excluded per FR3.7). |
| B10 | U13 CniCsiAdapters | Depends on U4; DAG prerequisite for U7; CNI/CSI monitoring depth. |
| B11 | U7 AggregationAPI | Depends on U1–U6, U11–U13; once all providers exist, delivers the single shared versioned API (FR9.1) required by all clients. |
| B12 | U9 CLI | Depends on U7; developer experience priority; CLI/API-first fallback for frontend capacity gap. |
| B13 | U14 ComplianceMapper | Depends on U2, U5, U6, U7; compliance evidence consumes gate/policy events and audit; important Phase 2/3 security/compliance value. |
| B14 | U8 DashboardUI | Depends on U7; dashboard is Phase 1 value but needs AggregationAPI; sequenced after CLI to de-risk frontend contributor availability and prove API first. |
| B15 | U10 AiRagPipeline | Depends on U4, U7; highest skill-gap and highest air-gapped constraint; last so community AI/ML recruitment and foundational telemetry/API exist. |

## Dependency validation (no deviation from topological order)
The planned sequence is a linear extension of the Unit DAG in `unit-of-work-dependency.md`:
- U1 precedes all Units.
- U2–U6 follow U1; U6 also follows U5.
- U4 precedes U11, U12, U13, U10; U2 precedes U12.
- U11, U12, U13 precede U7; U7 follows U1–U6 as well.
- U8, U9 follow U7; U14 follows U2, U5, U6, U7; U10 follows U4 and U7; U15 follows U1.
No dependency edge is reversed or omitted. Parallel batching from `unit-of-work-dependency.md` (parallel opportunities U2/U3/U4/U5/U15 after U1; U11/U12/U13 after U4; U8/U9/U10/U14 after U7) is preserved as potential future parallelism, but Q4 selects serial single-mob execution, so no parallel Bolts are planned.

## Top concerns and how the sequence addresses them (Q6 = D)
1. **Security gate correctness and multi-tenant isolation (addressed first):** B01–B05 build admission fail-closed path, tenant RBAC/isolation, and vulnerability gate in the skeleton; security Lead review on every security-impacting Bolt; B11 later enforces tenant/RBAC on every API path; B13 makes audit trail tamper-evident.
2. **AI/eBPF/frontend skill gaps and community capacity (addressed next):** eBPF (B08), CNI/CSI (B10), compliance (B13), frontend (B14), AI/ML (B15) are placed after recruitment periods and OSS reuse; CLI/API-first order reduces frontend dependency; best-effort capacity is handled by one-Bolt-per-PR increments that can pause without breaking `master`.
3. **Streaming scale and performance (addressed before clients):** B06 OTelPipeline implements pluggable streaming/batch backends and per-tenant cardinality limits before U7/U10 consume telemetry; performance/load tests are part of B06 DoD and later checkpoints.

## Contract alignment
The Bolt sequence respects contract ownership (`contract-summary.md`): U1 owns CRD framework contracts; U4 owns OTel/AsyncAPI pipeline contracts; U5 owns SecurityPolicy SPI; U7 owns AggregationAPI contracts; U2 owns tenant scoping; U6 owns gate decisions; U14 consumes event flows. Contract-dependent tasks are scheduled after their provider Unit (for example U7 after U11/U12/U13; U8/U9/U10/U14 after U7; U14 after U2/U5/U6/U7).
