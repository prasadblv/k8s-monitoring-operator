# Mob Composition Plan

## Sources
- [scope-document] Scope document from scope-definition stage
- [intent-backlog] Intent backlog from scope-definition stage
- [feasibility-assessment] Feasibility assessment from feasibility stage
- [Q1] Team: community contributors plus a small maintainer core [Q1]
- [Q2] Capacity: best-effort community time (variable) [Q2]
- [Q5] Topology: single mob covering all stages [Q5]
- [Q6] Time zones: single time zone [Q6]
- [Q8] Decision-makers: Tech Lead + Product Manager + Security Lead [Q8]

## Topology
A **single mob** owns the full lifecycle from design through implementation and verification [Q5]. Because the team is a small open-source maintainer core plus community contributors working on best-effort capacity [Q1][Q2], a single mob avoids coordination overhead and keeps architectural consistency. Within sessions, participants rotate through three roles:

- **Driver** — writes code/artifacts in the shared session; owns the current task until a checkpoint.
- **Navigator** — reviews direction, checks against the design and security constraints, catches defects early.
- **Researcher** — investigates unknowns (eBPF libraries, OSS integrations, OTel semantics) and brings findings back to the mob.

## Composition by Phase

### Phase 1 — MVP (U-01 to U-07)
Core maintainer core + community contributors with Go/Kubernetes/platform skills [Q3].

| Role | Skills Needed | Assignment |
|------|---------------|------------|
| Tech Lead | Go, Kubernetes Operator SDK, architecture | Accountable for technical decisions [Q8] |
| Product Manager | Scope, prioritization, acceptance criteria | Accountable for scope/priorities [Q8] |
| Security Lead | Security framework, vulnerability gating, RBAC | Accountable for security decisions [Q8] |
| Core maintainers | Go, operator controllers, integrations, testing | Build U-01–U-06 |
| Community contributors | Go, GitOps, documentation, testing | Contribute to U-01–U-07; UI help for basic dashboard (U-07) |

### Phase 2 — Scale, Security Depth, Developer Experience (U-08 to U-13)
Adds contributors for data backends, CNI/CSI adapters, compliance evidence, and the LLM chatbot.

| Role | Skills Needed | Assignment |
|------|---------------|------------|
| Core maintainers | Go, streaming/storage, CNI/CSI APIs | U-08, U-09, U-10, U-11, U-13 |
| Security Lead + community security reviewers | Admission policies, posture testing, compliance mappings | U-09, U-10, U-13 |
| Community frontend contributor | TypeScript UI | U-12 chatbot UI |
| Community AI/ML contributor | LLM integration, RAG basics | U-12 |

### Phase 3 — AI, Profiling, Full RAG (U-14 to U-17)
Adds AI/ML and eBPF specialists (recruited from the community; no external partners [Q7]).

| Role | Skills Needed | Assignment |
|------|---------------|------------|
| Community AI/ML contributors | Python, embeddings, agent frameworks, RAG, vector stores | U-14, U-16 |
| Community eBPF contributors | eBPF/CO-RE, profiling tools, OTel integration | U-15 |
| Core maintainers | Integration, architecture coherence | Integration across U-14–U-17 |
| Community CNI/CSI contributors | Portworx and additional adapters | U-17 |

## Working Agreements
- One mob, rotating driver/navigator/researcher roles; decisions documented in ADRs and PRs.
- Best-effort capacity [Q2] means mob sessions are scheduled as contributors are available; work is decomposed into small, independently reviewable increments.
- Security Lead review required for security-impacting changes (U-05, U-06, U-09, U-10, U-13).
- Decision escalation: Tech Lead + Product Manager + Security Lead [Q8].
- Onboarding and pairing for contributors with gaps in frontend, AI/ML, and eBPF; pair a researcher with a core maintainer for knowledge transfer.

## Role Assignments Summary

| Persona | Count | Phase Focus | Accountable For |
|---------|-------|-------------|-----------------|
| Tech Lead | 1 | All | Technical direction and architecture approval |
| Product Manager | 1 | All | Scope, priorities, acceptance decisions |
| Security Lead | 1 | All | Security posture, policy and gate review |
| Core Maintainers | small core (rotating) | All | Implementation, reviews, releases |
| Community Contributors | variable | Phase 1-3 | Features, tests, docs, UI, AI/eBPF contributions |

## Capacity Risks
- **Variable community capacity** [Q2]: mitigate with small Bolts and clear issue scoping; avoid long-running unreviewed branches.
- **Skill gaps in AI/ML, eBPF, frontend** [Q3]: open contributor recruitment early, use OSS components, and sequence those features in later phases (consistent with Scope Definition).
