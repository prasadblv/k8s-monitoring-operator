# Scope Definition Document

## Sources
- [intent-statement] Intent statement from intent-capture stage
- [feasibility-assessment] Feasibility assessment from feasibility stage
- [constraint-register] Constraint register from feasibility stage
- [Q1] Minimum viable scope: comprehensive, all capabilities in a phased first release [Q1]
- [Q2] Must-have vs nice-to-have for v1 [Q2]
- [Q3] Dependency model: operator core -> monitoring -> security framework -> vulnerability gating -> AI/RAG [Q3]
- [Q4] Sequencing: value-first (monitoring + security gate MVP first) [Q4]
- [Q5] No hard deadlines; community-driven cadence [Q5]
- [Q6] Advanced FinOps dashboards excluded from v1; basic cost allocation only [Q6]

## Executive Summary
This document defines the scope boundary for the Kubernetes monitoring operator, a production-ready, multi-tenant, secure, observable, and seamlessly upgradable platform built with the Open Operator SDK [intent-statement]. **Developer Experience** and **Security** are the two primary focus areas [intent-statement].

Per the confirmed answers:
- The **v1 release is comprehensive** across all capabilities requested in the intent statement, delivered in **phases** [Q1].
- The **initial phase (MVP)** is **value-first**: it delivers the monitoring core plus the security gate [Q4]. Must-haves are the core operator, Grafana/Prometheus, OpenTelemetry, multi-tenancy, RBAC, the security framework, and vulnerability gating; AI/RAG, eBPF profiling, and CNI/CSI monitoring are **nice-to-have in v1**, delivered in later phases [Q2].
- The dependency chain runs **operator core → monitoring → security framework → vulnerability gating → AI/RAG** [Q3].
- There are **no hard deadlines**; the cadence is community-driven [Q5].
- Advanced FinOps dashboards are **out of scope for v1**; only basic cost allocation is in scope [Q6].

Feasibility constraints carry forward: on-premises/air-gapped-first and cloud-agnostic design, OSS-first with a limited community budget, pluggable data/AI backends, and compliance delivered as an inheritable control framework rather than certification [feasibility-assessment][constraint-register].

---

## Scope Boundary

### In Scope (v1, phased)

| Capability | Phase | Priority | Notes |
|------------|-------|----------|-------|
| Kubernetes operator core (Operator SDK, CRDs, upgrade-safe lifecycle) | Phase 1 | Must | Foundation for all other capabilities [Q3] |
| Grafana-based monitoring stack (Grafana, Prometheus, Loki, Tempo/Mimir) | Phase 1 | Must | Deployable/managed via operator; OSS components kept separate [constraint-register] |
| OpenTelemetry integration and collection pipeline | Phase 1 | Must | OTLP ingestion, OTel Collector/Operator compatibility, auto-instrumentation hooks [intent-statement] |
| Multi-tenancy and tenant isolation | Phase 1 | Must | Namespace/tenant-scoped CRDs, isolation tests [constraint-register] |
| RBAC and least-privilege access model | Phase 1 | Must | Applies to operator, tenants, and API/CLI [intent-statement] |
| Extensible security framework (admission policies, audit, extensibility SPI) | Phase 1 | Must | Minimal attack surface, security by design [intent-statement] |
| Vulnerability analysis and agentic gated deployment | Phase 1 | Must | Container image scanning (SBOM + scanner) and admission gating, with audit trail [intent-statement] |
| Unified dashboard and CLI (basic, no LLM chatbot yet) | Phase 1 | Must | Developer experience foundation; APIs shared by UI and CLI [Q2] |
| LLM chatbot on dashboard/CLI | Phase 2 | Should | Requires AI/RAG foundation; pluggable local model support [intent-statement] |
| CNI/CSI monitoring and security adapters (Cilium/Tetragon, Calico, Rook/Ceph; Portworx later) | Phase 2 | Should | Nice-to-have in v1 [Q2]; adapter-based [constraint-register] |
| Big data ingestion and scalable storage backends (streaming, batch, columnar/TSDB, tiering) | Phase 2 | Should | Pluggable backends; default OSS profile [intent-statement][constraint-register] |
| AI agents for cross-language performance analysis (Java, Python, Go, Rust) | Phase 2/3 | Should | Pluggable model provider (local LLM for air-gapped) [intent-statement] |
| eBPF-based profiling with OpenTelemetry integration | Phase 2/3 | Should | Kernel 5.4+/BTF detection, graceful degradation [constraint-register] |
| RAG-based pipeline for large-scale data analysis | Phase 2/3 | Should | Vector store + retrieval; scales with available compute/storage [intent-statement] |
| FinOps basic cost allocation by tenant/namespace | Phase 2 | Should | Pluggable on-prem cost model; no advanced dashboards in v1 [Q6] |
| Cyber-security intelligence integration and cluster testing | Phase 2 | Should | Offline-capable feeds (NVD, GitHub Advisory, MITRE ATT&CK) and posture scanners [intent-statement] |
| Compliance control mappings (SOC 2, ISO 27001, PCI DSS, HIPAA, GDPR/CCPA, FedRAMP/CMMC) | Phase 1 (foundation) / Phase 2 (evidence) | Should | Inheritable controls, not project certification [constraint-register] |

### Out of Scope (v1)

| Item | Rationale |
|------|-----------|
| Advanced FinOps dashboards | Explicitly excluded from v1 [Q6] |
| Project-level compliance certification (e.g., FedRAMP authorization, SOC 2 report for the project) | Delivered as inheritable control framework; certification is organizational responsibility [constraint-register] |
| Cloud-managed-only capabilities (e.g., requiring AWS Managed Prometheus/Grafana or Kinesis) | Deployment target is on-prem/air-gapped; cloud services are optional adapters [constraint-register] |
| Cloud marketplace distribution and commercial partner agreements | Deferred to later phases under the community-driven budget [Q5] |
| Multi-cloud federation and global query federation | Not in the confirmed v1 must-have scope; revisit after core phases |
| Non-Kubernetes workload monitoring | Outside the operator's Kubernetes focus [intent-statement] |
| LLM model training or fine-tuning | The project builds orchestration/RAG and integrates pluggable models; it does not train foundation models |
| Dedicated vendor-specific CNI/CSI adapters beyond Cilium, Calico, Rook/Ceph in initial phases | Portworx and others phased in later [constraint-register] |

---

## Minimum Viable Scope (Phase 1 / MVP)

The Phase 1 MVP delivers the **value-first** increment [Q4]:

1. **Operator core** — CRDs, controllers, install/upgrade lifecycle for the monitoring operator.
2. **Grafana/Prometheus monitoring** — deploy and manage the Grafana stack (Prometheus, Grafana, Loki, Tempo/Mimir) with dashboards and alerting.
3. **OpenTelemetry integration** — OTLP ingestion, collector/operator compatibility, auto-instrumentation support.
4. **Multi-tenancy and RBAC** — tenant isolation and least-privilege access from day one.
5. **Security framework and vulnerability gate** — extensible security policies, image vulnerability scanning, and agentic admission gating that blocks vulnerable deployments with an auditable decision trail.
6. **Basic unified dashboard + CLI** — shared API, developer-facing visibility and operations; LLM chatbot deferred to Phase 2.

**MVP exit criteria (high level):**
- A tenant can deploy the operator in an air-gapped cluster and monitor a multi-tenant Kubernetes workload end-to-end.
- A vulnerable container is automatically blocked from deployment with a recorded decision.
- OTel metrics/logs/traces flow into Grafana with tenant isolation.
- Operator upgrade path is tested (upgrade from previous minor CRD version).

---

## Value Stream Map

| Value Stream | Capabilities Involved | Customer Outcome |
|--------------|-----------------------|------------------|
| **Observe** | Operator core → Grafana/Prometheus → OpenTelemetry → multi-tenancy/RBAC | SRE/platform teams get tenant-isolated visibility into clusters and workloads with lower MTTD |
| **Secure** | Security framework → vulnerability analysis → agentic gated deployment → CNI/CSI monitoring → cyber intel | Security teams reduce attack surface and prevent vulnerable workloads reaching the cluster |
| **Investigate** | Dashboard + CLI → LLM chatbot → AI agents → RAG pipeline | Developers get fast, self-service root-cause analysis without platform-team bottleneck |
| **Optimize** | Big data pipeline → RAG → eBPF profiling → FinOps basic cost allocation | Data/FinOps teams analyze telemetry at scale and allocate cluster costs by tenant/namespace |

---

## Prioritization Summary (MoSCoW)

- **Must have (Phase 1):** operator core, Grafana stack, OpenTelemetry, multi-tenancy, RBAC, security framework, vulnerability analysis + agentic gated deployment, basic dashboard/CLI [Q2].
- **Should have (Phase 2):** LLM chatbot, CNI/CSI monitoring, big data backends, basic FinOps cost allocation, cyber-intel integration, compliance evidence mapping [Q2].
- **Could have (Phase 3):** AI agent cross-language performance analysis, eBPF profiling, RAG large-scale analysis, additional CNI/CSI adapters (Portworx) [Q2].
- **Won't have (v1):** advanced FinOps dashboards [Q6], certification, cloud-only dependencies [constraint-register].

---

## Key Constraints Carried Forward
- On-premises/air-gapped-first, cloud-agnostic architecture [constraint-register].
- OSS-first, limited community budget; no assumed funded partner spend [constraint-register].
- Pluggable data-processing and AI model backends [constraint-register].
- Compliance as control mappings; security and developer experience as primary focus [intent-statement].

## Assumptions
- Phase boundaries are indicative and can be adjusted without changing the v1 scope boundary.
- "Comprehensive v1" [Q1] means all requested capabilities are delivered within v1 phases; must-have items are not dropped, only sequenced later.
- No hard deadlines means prioritization is driven by value and dependency, not calendar commitments [Q5].
