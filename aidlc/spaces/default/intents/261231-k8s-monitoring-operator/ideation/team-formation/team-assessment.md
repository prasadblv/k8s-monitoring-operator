# Team Assessment

## Sources
- [scope-document] Scope document from scope-definition stage
- [intent-backlog] Intent backlog from scope-definition stage
- [feasibility-assessment] Feasibility assessment from feasibility stage
- [Q1] Team available: community contributors — open-source volunteers plus a small maintainer core [Q1]
- [Q2] Capacity: best-effort community time (variable) [Q2]
- [Q3] Skills: strong Go/Kubernetes/platform; gaps in ML/AI, eBPF, frontend [Q3]
- [Q4] Competing initiatives: none known [Q4]
- [Q5] Topology: single mob covering all stages [Q5]
- [Q6] Time zones: single time zone [Q6]
- [Q7] External partners: none — open-source community only [Q7]
- [Q8] Decision-makers: Tech Lead + Product Manager + Security Lead [Q8]

## Team Availability & Capacity

| Attribute | Current State | Implication |
|-----------|---------------|-------------|
| Team composition | Open-source community contributors plus a small maintainer core [Q1] | Contribution flow needs strong onboarding/docs and clear good-first-issues; core maintainers must protect architectural coherence |
| Capacity | Best-effort community time (variable) [Q2] | No calendar commitments [Q5 from scope-definition]; plan small, independently mergeable Bolts; avoid long-running branches |
| Competing initiatives | None known [Q4] | Focus can remain on this initiative; still monitor as community grows |
| Time zones | Single time zone [Q6] | Synchronous collaboration feasible; async documentation still required for community contributors |
| External partners | None — open-source community only [Q7] | All gaps must be closed by upskilling, community contribution, or scope phasing; no budget for contractors or commercial support |
| Topology | Single mob covering all stages [Q5] | One team owns the whole lifecycle; mob rotates driver/navigator/researcher roles |

**Capacity allocation agreement (planning assumption):**
- Core maintainer capacity is best-effort and variable [Q2]; treat throughput as a rolling average and plan increments that can be paused without breaking the main branch.
- Target allocation of available community effort: **Phase 1 (MVP) first** per the value-first sequencing from Scope Definition; Phase 2/3 work only starts once Phase 1 milestones are met or when contributors self-select into non-blocking items.
- Because capacity is best-effort, the plan avoids hard deadlines and uses milestone-based exit criteria instead.

---

## RACI Matrix

| Activity | Tech Lead | Product Manager | Security Lead | Core Maintainers | Community Contributors |
|----------|-----------|-----------------|---------------|------------------|------------------------|
| Scope and priority decisions | A | R | C | I | C |
| Architecture and design decisions | A | C | C | R | C |
| Security policy and threat model | C | I | A/R | C | C |
| Operator implementation | I | I | C | A/R | R |
| Grafana/OTel integration | I | I | C | A/R | R |
| Multi-tenancy and RBAC | C | I | A | R | C |
| Vulnerability gating and admission policies | C | I | A/R | R | C |
| Data backends / scale engineering | C | I | C | A/R | R |
| AI/RAG and eBPF features | C | C | C | A | R |
| Release and approval gates | A/R | R | C | C | I |

Legend: R = Responsible, A = Accountable, C = Consulted, I = Informed. Decision-makers for all phases are the Tech Lead + Product Manager + Security Lead [Q8].

---

## Skill Gap Analysis Summary

| Skill Area | Required Level | Available Level | Gap | Remediation |
|------------|----------------|-----------------|-----|-------------|
| Go + Kubernetes Operator SDK | High | High | None | Maintain via code review and operator best practices |
| Platform/SRE (Kubernetes, Helm, GitOps) | High | High | None | Maintain; document runbooks |
| Security engineering (admission, RBAC, supply chain) | High | Medium-High | Small | Security Lead owns reviews; adopt OSS scanners/policies to lower custom effort |
| OpenTelemetry / observability pipelines | Medium-High | Medium-High | Small | Contribute to/consume upstream OTel Operator docs and examples |
| Big data / streaming / storage | Medium | Medium | Moderate | Prefer proven OSS backends (Kafka, ClickHouse, Mimir) over custom builds |
| Frontend / TypeScript dashboard | Medium | Low | **Gap** | Recruit frontend community contributor; keep UI minimal and API-first in MVP [Q3] |
| ML/AI / RAG / LLM integration | Medium | Low | **Gap** | Recruit AI/ML contributors; use pluggable model providers and existing OSS frameworks; defer to Phase 2/3 [Q3] |
| eBPF / kernel profiling | Medium | Low | **Gap** | Recruit eBPF contributors or adopt existing projects (Tetragon, Parca, Beyla, Pyroscope) rather than building from scratch [Q3] |
| Compliance frameworks (SOC2, PCI, HIPAA, GDPR, FedRAMP) | Medium | Low-Medium | Moderate | Security Lead + community reviewers; publish control mappings and reuse OSS compliance tooling |

---

## Skill Gap Remediation Plan

| Gap | Priority | Approach | Owner | Phase |
|-----|----------|----------|-------|-------|
| Frontend/TypeScript | High | Recruit 1-2 frontend contributors; ship CLI + API first; minimal UI built on generated API clients | Core maintainers | Phase 1 (basic dashboard) |
| ML/AI / RAG | Medium | Recruit AI contributors; adopt OSS RAG tooling (vector store, embedding pipeline); pluggable local model backend | Core maintainers | Phase 2-3 |
| eBPF / kernel | Medium | Adopt upstream eBPF projects instead of custom agents; document kernel prerequisites; community contribution drive | Core maintainers | Phase 2-3 |
| Compliance / security depth | Medium | Security Lead reviews; publish control matrix; community security reviews; adopt OSS scanners | Security Lead | Phase 1-2 |
| Big data backends | Medium | Integrate proven OSS backends via pluggable interfaces; avoid bespoke storage | Core maintainers | Phase 2 |

No external partners or contractors are planned [Q7]; gaps are closed through community recruitment, OSS reuse, and phase sequencing.

---

## Onboarding Checklist (for new community contributors)
- Read `README`, architecture overview, and coding/local-dev guide.
- Sign CLA/DCO and agree to Code of Conduct.
- Run the operator locally against a kind/minikube cluster (documented quickstart).
- Pick a "good first issue" labelled area (docs, tests, UI, integrations).
- Confirm environment supports: Go toolchain, Kubernetes cluster (kind/k3s), optional OTel collector, optional eBPF-capable node for profiling work.
- Shadow one mob session (driver/navigator/researcher rotation) before taking a driver role.
- Review security guidelines and never commit secrets or weaken admission policies.

---

## Communication & Escalation Norms
- Single time zone means synchronous mob sessions are feasible [Q6]; still record decisions in artifacts and PR descriptions for asynchronous community review.
- Decision escalation: Tech Lead + Product Manager for scope/priority; Security Lead for security-impacting decisions [Q8].
- Security-impacting changes require Security Lead acknowledgement before merge.
- Use RFC/issue discussion for cross-cutting design changes; ADRs for architectural decisions.
