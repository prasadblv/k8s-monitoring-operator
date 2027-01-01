# Delivery Planning — Questions

## Sources
- [requirements] Requirements Analysis — requirements.md (FR1–FR16, NFR1–NFR12)
- [stories] User Stories — stories.md (62 stories US1.1–US11.3, epics 1–11)
- [mockups] Refined Mockups — mockups.md (14 screens S-01–S-14)
- [components] Domain Design — components.md (13 components, entity ownership, dependency graph)
- [unit-of-work] Units Generation — unit-of-work.md (15 Units U1–U15, kinds, directories)
- [unit-of-work-dependency] Units Generation — unit-of-work-dependency.md (28 dependency edges, walking skeleton)
- [unit-of-work-story-map] Units Generation — unit-of-work-story-map.md (62 stories mapped to 15 Units)
- [contract-summary] Contract Design — contract-summary.md (32 contracts: 28 inter-unit, 4 external)
- [team-practices] Practices Discovery — team-practices.md (trunk-based PRs to master, walking skeleton ON, 80% coverage floor, supply-chain gates)

## Confirmed context from prior stages
- **Walking skeleton:** ON — first DAG Units U1 OperatorCore + U2 TenancyManager form the smallest working integrated slice; full skeleton completes with U3, U5, U6 (install operator → tenant CR → monitoring stack ready → vulnerable image blocked with recorded decision)
- **Team:** single open-source mob (core maintainers + community contributors), best-effort variable capacity, no calendar commitments
- **Units:** 15 Units, U1–U15; walking skeleton foundation U1/U2; dependency DAG has 28 edges
- **Practices:** trunk-based branches, squash-merge to master by PR, 80% line coverage floor, CI security gates, master-only deployment with smoke check
- **Deployment:** single environment, merging to master deploys; air-gapped support required

---

## Q1. What should we build first?

- **A. Walking-skeleton-first:** first Bolt builds U1 OperatorCore + U2 TenancyManager to prove install + tenant; the next Bolts bring U3 MonitoringStackManager, U5 SecurityPolicyEngine, and U6 VulnerabilityGate online to complete the verified end-to-end slice (install → tenant CR → monitoring stack ready → vulnerable image blocked with recorded decision), then later Units follow value/risk order.
- **B. Risk-first:** start with the highest technical-risk Units (U4 OTelPipeline, U10 AiRagPipeline, U11 EbpfProfiling) before the core operator.
- **C. Value-first (all Phase 1 MVP units first):** build all Phase 1 Units U1–U7 in dependency order before any Phase 2/3 Unit.
- **D. Mix:** walking skeleton first, then the riskiest remaining Units before breadth.
- **X.** Other (please specify)

[Answer]: 1

## Q2. Should we use a formal scoring model to rank the work?

- **A. WSJF-style scoring with explicit weights:** score each Unit by (user-business value 40% + risk-reduction value 30% + time criticality 10%) ÷ job size 20%; highest score goes first, with the walking-skeleton slice fixed first regardless of score.
- **B. Risk-first ordering without a numeric score:** document the risk-first argument and walking-skeleton constraint; no weighted score.
- **C. Value-first ordering without a numeric score:** Phase 1 MVP value first, then Phase 2/3; no weighted score.
- **X.** Other (please specify)

[Answer]: 3

## Q3. How big should one Bolt be?

- **A. One Bolt per Unit (15 Bolts):** each Bolt delivers one Unit with its own Definition of Done, confidence hypothesis, and expected demo — small independent increments suitable for best-effort community capacity.
- **B. Bundled related Units (e.g. U1+U2 foundation, U5+U6 security gate):** fewer, larger Bolts that ship a coherent capability together.
- **C. Thin vertical slices across Units per user-story epic:** each Bolt cuts across multiple Units to ship one epic end to end.
- **X.** Other (please specify)

[Answer]: 1

## Q4. Can several Bolts be built at the same time, or one after another?

- **A. Serial single mob:** one Bolt at a time; assume serial execution because one open-source mob has best-effort variable capacity.
- **B. Parallel mobs:** plan concurrent Bolts for independent DAG Units (2–3 in flight) using multiple contributor squads.
- **C. Hybrid:** serial for the foundation Bolts (U1–U2 plus U3/U5/U6 skeleton completion), then allow parallel Bolts for independent Phase 2/3 Units once the foundation lands.
- **X.** Other (please specify)

[Answer]: 1

## Q5. Is anything outside this team going to hold us up?

- **A. Upstream open-source projects and releases:** Grafana/Prometheus/Loki/Tempo, OpenTelemetry Collector/Operator, scanner engines and vulnerability databases (e.g. Trivy/Grype DBs), CNI/CSI APIs (Cilium/Tetragon, Calico, Rook/Ceph), Linux kernel BTF 5.4+ — owned by upstream communities; mitigated with version pinning, pluggable adapters, offline mirrors, and graceful degradation.
- **B. Build/test infrastructure:** Docker/kind/k3d, envtest binaries, and offline mirrors needed for air-gapped builds and verification — owned by the project's CI/tooling setup.
- **C. Both A and B:** capture both upstream project dependencies and build/test infrastructure as external dependencies with owners, lead times, blocked Bolts, and fallback plans.
- **X.** Other (please specify)

[Answer]: 1

## Q6. What worries you most about this build?

- **A. Security gate correctness and multi-tenant isolation:** fail-closed admission, tenant isolation on every query path, auditable gate decisions — tackle first with strong tests in the skeleton.
- **B. AI/eBPF/frontend skill gaps and best-effort community capacity:** tackle with earlier contributor recruitment, OSS reuse, and phase placement.
- **C. Scale and performance of streaming/high-cardinality telemetry:** tackle early with load/performance tests and pluggable batch backends.
- **D. All of the above in this order:** security/isolation first (skeleton), then skills/capacity, then scale/performance.
- **X.** Other (please specify)

[Answer]: D

---

## Consolidated Summary Confirmation
- Build-first strategy: walking-skeleton-first — first Bolt builds U1 OperatorCore + U2 TenancyManager; next Bolts bring U3 MonitoringStackManager, U5 SecurityPolicyEngine, U6 VulnerabilityGate to complete the verified end-to-end slice; later Units follow value/risk order [Q1].
- Scoring model: value-first ordering without a numeric score — Phase 1 MVP value first, then Phase 2/3; no WSJF-weighted score [Q2].
- Bolt size: one Bolt per Unit (15 Bolts), each independently mergeable with its own Definition of Done and confidence hypothesis [Q3].
- Execution: serial single mob — one Bolt at a time [Q4].
- External dependencies: upstream open-source projects and releases (Grafana/Prometheus/Loki/Tempo, OpenTelemetry Collector/Operator, scanner engines and vulnerability databases, CNI/CSI APIs, Linux kernel BTF 5.4+) — captured with owner, blocked Bolt, lead time, and fallback [Q5].
- Top concerns: all of the above in order — security/isolation first (skeleton), then skills/capacity, then scale/performance [Q6].

- Looks correct
- Request changes

[Answer]: Looks correct
