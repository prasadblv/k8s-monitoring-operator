# RAID Log (Risks, Assumptions, Issues, Dependencies)

## Sources
- [intent-statement] Intent statement from intent-capture stage
- [competitive-analysis] Competitive analysis from market-research stage
- [market-trends] Market trends from market-research stage
- [build-vs-buy] Build-vs-buy analysis from market-research stage
- [Q1] Integrations: all of the above [Q1]
- [Q2] Compliance: SOC 2/ISO 27001, PCI DSS, HIPAA, GDPR/CCPA, FedRAMP/CMMC [Q2]
- [Q3] Team: multidisciplinary Go/Rust/TypeScript/Python, platform/SRE skills [Q3]
- [Q4] Budget: open-source community-driven with limited budget [Q4]
- [Q5] Organizational blockers: none known [Q5]
- [Q6] Environment: on-premises or air-gapped [Q6]
- [Q7] Data processing infrastructure: not yet defined [Q7]

## Risks

| ID | Risk | Likelihood | Impact | Mitigation | Owner |
|----|------|-----------|--------|------------|-------|
| R-01 | Air-gapped AI inference requires local models and GPUs; capability may underdeliver | High | High | Pluggable model provider; CPU-capable small models fallback; optional GPU pool; AI features degrade gracefully without a model [Q6] | Architect |
| R-02 | eBPF kernel/OS incompatibility across heterogeneous on-prem fleet | Medium | High | Kernel/BTF feature detection; CO-RE; supported-kernel matrix; fallback to OTel SDK instrumentation | Platform |
| R-03 | Privileged eBPF agent enlarges attack surface, conflicting with security focus | Medium | High | Minimal hardened agent, least privileges, read-only FS, seccomp/AppArmor, signed images | Security |
| R-04 | Limited community budget slows delivery; earlier 18-month/$5M plan is unaffordable | High | High | OSS-first reuse; phased MVP; community contribution model; re-baseline roadmap [Q4][build-vs-buy] | Delivery |
| R-05 | Compliance certification expectations (FedRAMP/CMMC, PCI) exceed v1 capacity | High | Medium | Deliver inheritable control mappings; document certification as organizational responsibility; later milestone [Q2] | Compliance |
| R-06 | AGPL/OSS licensing conflicts (e.g., Grafana) | Medium | Medium | Keep AGPL components as separate deployed services; Apache-2.0 operator; CI license gate | Architect |
| R-07 | Undefined data-processing infrastructure causes integration churn | Medium | Medium | Pluggable backend interfaces; default OSS stack; integration tests per backend [Q7] | Architect |
| R-08 | Multi-tenant isolation defect leaks data across tenants | Medium | High | Tenant-scoped CRDs, admission enforcement, per-tenant storage, isolation test suite | Security |
| R-09 | High-cardinality/high-volume telemetry overwhelms storage/query | Medium | High | Horizontal scaling, tiered storage, adaptive sampling, Kafka/columnar analytics, load testing [market-trends] | Platform |
| R-10 | Key-person dependency in small community team | Medium | Medium | Documentation-first, modular ownership, CI gates, good-first-issues | Delivery |
| R-11 | Established competitors add multi-tenancy or native AI features | High | High | OSS community moat, CNCF path, security+DX differentiation [competitive-analysis] | Product |
| R-12 | OpenTelemetry Operator and other dependencies evolve with breaking changes | Medium | Medium | Pin supported versions, adapter layer, upgrade tests, track upstream roadmaps [market-trends] | Architect |

## Assumptions

| ID | Assumption | Validated By | Impact if Invalid |
|----|-----------|--------------|-------------------|
| A-01 | Kubernetes baseline 1.27+ on Linux nodes | Architect / Platform | Compatibility matrix expansion; may require supporting older versions |
| A-02 | Operator components may run with cluster-admin at install, least privilege at runtime | Architect | Install complexity increases; may require split installers |
| A-03 | A local/self-hosted or remote-hosted LLM endpoint is available for air-gapped AI features (optional) | Product / Architect | AI features unavailable in strictly air-gapped clusters; degrade to deterministic analytics |
| A-04 | Project released under Apache-2.0 with CNCF-style governance | Product / Delivery | Licensing/community model rework |
| A-05 | Regulatory compliance is delivered as an inheritable control framework, not project-level certification in v1 | Compliance | Major certification program required; timeline/cost escalation |
| A-06 | Data infrastructure choices remain open and will be selected per deployment | Architect | If fixed later, pluggability layer may be simplified or narrowed |
| A-07 | No organizational blockers (change freeze, procurement, security review delays) | [Q5] | Delivery schedule risk materializes |

## Issues

| ID | Issue | Severity | Status | Resolution / Next Step |
|----|-------|----------|--------|------------------------|
| I-01 | Market research build-vs-buy cost plan (~$5M, 8 FTE, 12-18 months) conflicts with limited community budget | High | Open | Re-scope roadmap and cost model to OSS-first phased plan in Scope Definition / Delivery Planning |
| I-02 | Data processing infrastructure is undefined | Medium | Open | Provide pluggable backend abstraction and default OSS profile; revisit after Domain Design |
| I-03 | Air-gapped deployment requires offline mirrors for images, vulnerability DBs, and models | High | Open | Include offline bundle tooling as a core deliverable in Infrastructure Design / CI Pipeline |
| I-04 | CNI/CSI adapter scope (Calico, Cilium, Portworx, Rook) is large for limited budget | Medium | Open | Prioritize Cilium/Tetragon, Calico, Rook/Ceph for v1; Portworx later |
| I-05 | Compliance requirements span five frameworks | Medium | Open | Deliver control mapping matrix; scope certification separately |

## Dependencies

| ID | Dependency | Type | Needed For | Owner | Risk if Delayed |
|----|-----------|------|-----------|-------|------------------|
| D-01 | Kubernetes / Operator SDK (Go, controller-runtime) | Technology | Core operator | Architect | Core platform blocked |
| D-02 | OpenTelemetry Operator / Collector | Technology | Instrumentation & ingestion | Platform | OTel integration delayed |
| D-03 | Grafana stack (Grafana, Prometheus/Mimir, Loki, Tempo) | Technology | Monitoring stack & dashboards | Platform | Visualization delayed |
| D-04 | Kafka (or Kinesis adapter), S3-compatible object storage, analytics store (ClickHouse/TimescaleDB) | Technology / Infrastructure | Big data processing | Platform | Scale path blocked |
| D-05 | eBPF profiler libraries (Parca/Beyla/Pyroscope/Tetragon) | Technology | Profiling | Platform | Profiling feature delayed |
| D-06 | Vulnerability scanners (Trivy/Grype/Syft) + offline DB mirror | Technology | Image analysis & gated deployment | Security | Security gate blocked |
| D-07 | Local LLM runtime (vLLM/Ollama/Llama/Mistral) + vector store (pgvector/Qdrant/Weaviate) | Technology | RAG & chatbot (air-gapped) | AI/ML | AI features delayed or require cloud |
| D-08 | CNI/CSI providers' APIs/metrics (Cilium, Calico, Rook, Portworx) | Partner / Technology | CNI/CSI monitoring | Platform | Feature limited to supported adapters |
| D-09 | Community contributors & OSS governance | Organizational | Sustained delivery under limited budget [Q4] | Delivery | Delivery velocity risk |
| D-10 | Compliance control frameworks and audit evidence requirements | Regulatory | Compliance readiness [Q2] | Compliance | Control gaps; certification risk |
