# Delivery Planning — Team Allocation

## Sources
- [components] Domain Design — components.md (components and ownership boundaries)
- [unit-of-work] Units Generation — unit-of-work.md (15 Units U1–U15 and kinds)
- [unit-of-work-dependency] Units Generation — unit-of-work-dependency.md (dependency DAG and walking skeleton)
- [team-practices] Practices Discovery — team-practices.md (trunk-based PRs, walking skeleton ON, 80% coverage floor, security gates)
- Team Formation — `ideation/team-formation/team-assessment.md`, `mob-composition.md`, `skill-matrix.md`

## Definitions used in this file
- **Bolt:** one build pass over a piece of the work, ending in something that runs. In this plan each Bolt delivers one Unit of Work (U1–U15) with its own Definition of Done, confidence hypothesis, and expected demo.
- **Mob:** the single open-source team composed of a small maintainer core plus community contributors (best-effort variable capacity, single time zone). Within sessions, the mob rotates three roles: **Driver** writes code/artifacts, **Navigator** checks direction against design/security constraints, **Researcher** investigates unknowns.
- **Program Board:** a board showing the planned Bolt-to-mob assignment across the delivery sequence. Because this team has one mob, the Program Board is a single-mob schedule rather than a multi-team board.
- **Walking skeleton:** the smallest working end-to-end slice through real integration points (deploy operator → create Tenant CR → monitoring stack ready → vulnerable image blocked with a recorded decision).

## Team structure (from Team Formation, 1.5)
- **Topology:** single mob covering all stages [Team Formation Q5].
- **Members:** Tech Lead (technical direction), Product Manager (scope/priorities), Security Lead (security posture, policy and gate review), Core Maintainers (implementation, reviews, releases), Community Contributors (variable capacity; UI, AI/ML, eBPF, Go contributions) [Team Formation Q1/Q2/Q3/Q7/Q8].
- **Decision-makers:** Tech Lead + Product Manager + Security Lead [Team Formation Q8].
- **Capacity:** best-effort community time; variable throughput; no calendar commitments; small independently mergeable Bolts are preferred [Team Formation Q2].
- **External partners:** none — open-source community only [Team Formation Q7].
- **Skill gaps to manage:** AI/ML/RAG, eBPF/kernel, frontend TypeScript are Low availability; gaps are mitigated by community recruitment, OSS reuse, and later sequencing (see `team-allocation.md` assignment notes and `risk-and-sequencing-rationale.md`).

## Program Board — Bolt-to-mob assignment

| Bolt | Unit | Mob | Accountable roles | Required reviewer(s) | Notes |
|---|---|---|---|---|---|
| B01 | U1 — OperatorCore | Mob 1 | Tech Lead (A), Core Maintainer (R) | Security Lead (admission webhook/fail-closed path) | Foundation walking-skeleton Bolt |
| B02 | U2 — TenancyManager | Mob 1 | Core Maintainer (A/R), Security Lead (C) | Security Lead (RBAC/tenant isolation) | Foundation walking-skeleton Bolt |
| B03 | U3 — MonitoringStackManager | Mob 1 | Core Maintainer (A/R) | Security Lead (AGPL separation, endpoint credentials) | Walking-skeleton slice |
| B04 | U5 — SecurityPolicyEngine | Mob 1 | Security Lead (A), Core Maintainer (R) | Tech Lead (SPI/admission) | Walking-skeleton slice |
| B05 | U6 — VulnerabilityGate | Mob 1 | Security Lead (A), Core Maintainer (R) | Tech Lead (fail-closed gate and recorded decision) | Walking-skeleton completion |
| B06 | U4 — OTelPipeline | Mob 1 | Core Maintainer (A/R) | Tech Lead (cardinality/tenant attribution) | Community contributor supports OTel |
| B07 | U15 — DistributionPackager | Mob 1 | Core Maintainer (A/R) | Security Lead (supply-chain, SBOM, signatures, license gate) | Packaging Bolt |
| B08 | U11 — EbpfProfiling | Mob 1 | Core Maintainer (A), Community eBPF Contributor (R) | Security Lead (privileged DaemonSet scope) | Recruit eBPF contributor before this Bolt |
| B09 | U12 — FinOpsAllocator | Mob 1 | Core Maintainer (A/R) | Product Manager (basic-only scope) | Community contributor supports cost model |
| B10 | U13 — CniCsiAdapters | Mob 1 | Core Maintainer (A/R), Community CNI/CSI Contributor (R) | Security Lead (adapter surface) | Recruit CNI/CSI contributor before this Bolt |
| B11 | U7 — AggregationAPI | Mob 1 | Tech Lead (A), Core Maintainer (R) | Security Lead (tenant/RBAC middleware) | Shared API surface for all clients |
| B12 | U9 — CLI | Mob 1 | Core Maintainer (A/R) | Tech Lead (contract alignment) | Community contributor supports commands/docs |
| B13 | U14 — ComplianceMapper | Mob 1 | Security Lead (A), Core Maintainer (R) | Compliance community reviewer, Tech Lead | Recruit compliance-aware reviewer before this Bolt |
| B14 | U8 — DashboardUI | Mob 1 | Core Maintainer (A), Community Frontend Contributor (R) | Tech Lead (accessibility), Product Manager (screens) | Recruit frontend contributor before this Bolt; CLI/API-first fallback documented in Team Formation |
| B15 | U10 — AiRagPipeline | Mob 1 | Core Maintainer (A), Community AI/ML Contributor (R) | Security Lead (prompt injection/data egress) | Recruit AI/ML contributors before this Bolt; air-gapped constraints reviewed |

Key: A = accountable, R = responsible, C = consulted.

## Role allocation summary
- **Tech Lead:** accountable for B01 technical foundation and B11 shared API; reviews admission/policy/skeleton tech decisions.
- **Product Manager:** accountable for scope and priorities; confirms Phase 1 value-first ordering and that advanced FinOps/dashboard scope stays excluded per FR3.7.
- **Security Lead:** accountable for security-impacting Bolts B04, B05, B13 and reviewer for B01, B02, B03, B07, B08, B10, B11, B15; owns Security Lead review gate for all security-impacting changes.
- **Core Maintainers:** build and review every Bolt; maintain architectural coherence and release discipline.
- **Community Contributors:** variable contributions across all Bolts, with named recruitment focus for eBPF (B08), CNI/CSI (B10), compliance (B13), frontend (B14), and AI/ML (B15).

## Capacity, sequencing, and onboarding notes
- **Serial execution:** one Bolt at a time under Mob 1; no parallel Bolt assignments are planned (Q4 = serial single mob). Independent Units not blocked by the DAG can be picked in a later order, but the planned order remains sequential.
- **Best-effort capacity:** each Bolt is sized to be pausable without breaking `master`; PRs squash-merge per trunk-based practice and require passing CI (unit/envtest, lint, `go test -race`, coverage floor ≥ 80%, security scans, license gate).
- **Skill-gap staffing:** B08 (eBPF), B10 (CNI/CSI), B13 (compliance), B14 (frontend), and B15 (AI/ML) have explicit recruitment preconditions and OSS-reuse mitigations; schedule recruitment during earlier Bolts so gaps are closed before those Bolts start.
- **Cross-Bolt consistency:** Mob 1 rotates Driver/Navigator/Researcher roles each session; decisions are recorded as ADRs and PR rationale; Security Lead review is mandatory for security-impacting changes.
- **Escalation:** unresolved disagreements go to Tech Lead + Product Manager + Security Lead [Team Formation Q8].
