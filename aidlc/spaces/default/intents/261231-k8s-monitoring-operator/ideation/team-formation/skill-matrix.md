# Skill Matrix

## Sources
- [scope-document] Scope document from scope-definition stage
- [intent-backlog] Intent backlog from scope-definition stage
- [feasibility-assessment] Feasibility assessment from feasibility stage
- [Q3] Skills: strong Go/Kubernetes/platform; gaps in ML/AI, eBPF, frontend [Q3]
- [Q1] Team: community contributors plus a small maintainer core [Q1]
- [Q7] External partners: none — open-source community only [Q7]

## Required Skills (from Scope Definition and Intent Backlog)

| Skill | Needed For | Required Level |
|-------|-----------|----------------|
| Go + Kubernetes Operator SDK / controller-runtime | U-01 operator core, CRDs, controllers | High |
| Kubernetes platform engineering (Helm, GitOps, RBAC, networking) | U-01, U-02, U-04, deployment | High |
| Security engineering (admission control, supply chain, scanning) | U-05, U-06, U-10, U-13 | High |
| OpenTelemetry / observability pipelines (OTLP, Collector) | U-03, U-15 | Medium-High |
| Grafana stack (Prometheus, Loki, Tempo, Mimir) | U-02, U-11 | Medium-High |
| CNI/CSI knowledge (Cilium, Calico, Rook/Ceph, Portworx) | U-09, U-17 | Medium |
| Big data / streaming / storage (Kafka, object storage, TSDB/columnar) | U-08, U-15, U-16 | Medium |
| AI/ML / RAG / LLM integration (Python, embeddings, vector DB, agent frameworks) | U-12, U-14, U-16 | Medium |
| eBPF / kernel profiling (CO-RE, BTF, perf) | U-15 | Medium |
| Frontend / TypeScript (React or similar) | U-07, U-12 | Medium |
| Compliance frameworks (SOC 2, PCI DSS, HIPAA, GDPR, FedRAMP) | U-13 | Medium |
| FinOps / cost modeling | U-11 | Medium |

## Available Skills

| Skill | Available Level | Evidence / Basis |
|-------|-----------------|------------------|
| Go + Kubernetes Operator SDK | High | Multidisciplinary team with Go/Kubernetes operator skills [feasibility-assessment] |
| Kubernetes platform/SRE | High | Platform/SRE background in team profile [feasibility-assessment] |
| Security engineering | Medium-High | Security capability present but no dedicated security specialist assumed [Q3][Q8] |
| OpenTelemetry / observability | Medium-High | Core observability domain focus of the team |
| Grafana/Prometheus stack | High | Core observability tooling in scope |
| CNI/CSI | Medium | Adapter integration approach reduces required depth |
| Big data / streaming / storage | Medium | Can integrate proven OSS backends |
| AI/ML / RAG / LLM | **Low** | Identified gap [Q3] |
| eBPF / kernel | **Low** | Identified gap [Q3] |
| Frontend / TypeScript | **Low** | Identified gap [Q3] |
| Compliance frameworks | Low-Medium | Compliance analyst perspective available for mapping; deep certification experience not assumed |
| FinOps | Medium | Basic cost allocation approach |

## Gap Matrix

| Skill | Required | Available | Gap | Severity | Action |
|-------|----------|-----------|-----|----------|--------|
| Go + Operator SDK | High | High | None | — | Maintain |
| Kubernetes platform/SRE | High | High | None | — | Maintain |
| Security engineering | High | Medium-High | Small | Low | Security Lead reviews; OSS policy tooling |
| OpenTelemetry | Medium-High | Medium-High | None/Small | Low | Consume upstream OTel components |
| Grafana stack | Medium-High | High | None | — | Maintain |
| CNI/CSI | Medium | Medium | None/Small | Low | Adapter pattern; start with major CNIs/CSIs |
| Big data | Medium | Medium | Moderate | Medium | Pluggable backends; reuse OSS |
| AI/ML / RAG | Medium | Low | Large | High | Recruit contributors; phase 2/3; pluggable local models; OSS RAG frameworks |
| eBPF / kernel | Medium | Low | Large | High | Adopt upstream eBPF projects; recruit contributors; phase 2/3 |
| Frontend / TypeScript | Medium | Low | Large | High | Recruit frontend contributors; CLI/API-first MVP; minimal UI |
| Compliance | Medium | Low-Medium | Moderate | Medium | Publish control mappings; Security Lead owns |
| FinOps | Medium | Medium | Small | Low | Basic cost allocation in Phase 2 |

## Summary
The team is strong in the core stack required for the Phase 1 MVP (Go/Kubernetes operator, platform, monitoring, security foundations). The three significant gaps — **ML/AI, eBPF, and frontend** — map directly to the **Phase 2/3 nice-to-have capabilities** from the Scope Definition (AI/RAG, eBPF profiling, LLM chatbot UI), which is consistent with the value-first sequencing. No external partners are used [Q7]; gaps are addressed through community recruitment and OSS reuse.
