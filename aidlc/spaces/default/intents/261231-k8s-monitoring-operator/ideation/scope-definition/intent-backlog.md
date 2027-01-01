# Intent Backlog (Proto-Units)

## Sources
- [intent-statement] Intent statement from intent-capture stage
- [feasibility-assessment] Feasibility assessment from feasibility stage
- [constraint-register] Constraint register from feasibility stage
- [Q1] Comprehensive v1 scope delivered in phases [Q1]
- [Q2] Must-have: core operator, Grafana/Prometheus, OpenTelemetry, multi-tenancy, RBAC, security framework, vulnerability gating; nice-to-have: AI/RAG, eBPF, CNI/CSI [Q2]
- [Q3] Dependency model: operator core -> monitoring -> security framework -> vulnerability gating -> AI/RAG [Q3]
- [Q4] Value-first sequencing: monitoring + security gate MVP first [Q4]
- [Q5] No hard deadlines; community-driven cadence [Q5]
- [Q6] Advanced FinOps dashboards excluded from v1; basic cost allocation only [Q6]

## Prioritization Approach
Priorities combine **MoSCoW** (Must / Should / Could / Won't) with **WSJF** (Cost of Delay ÷ Job Size). WSJF values are relative estimates (Fibonacci) to guide sequencing, not calendar commitments [Q5].

- **Cost of Delay** = user/business value + time criticality + risk reduction/opportunity enablement.
- **Job Size** = relative implementation complexity/effort.
- **WSJF** = Cost of Delay ÷ Job Size.

## Proto-Units

| ID | Proto-Unit | Capability Area | MoSCoW | CoD | Size | WSJF | Phase | Dependencies |
|----|-----------|-----------------|--------|-----|------|------|-------|--------------|
| U-01 | Operator core foundation (Operator SDK scaffolding, CRDs, install/upgrade lifecycle) | Core platform | Must | 13 | 5 | 2.60 | 1 | — |
| U-02 | Grafana stack management (Prometheus, Grafana, Loki, Tempo/Mimir) | Monitoring | Must | 13 | 5 | 2.60 | 1 | U-01 |
| U-03 | OpenTelemetry integration (OTLP ingestion, collector/operator compatibility) | Observability pipeline | Must | 13 | 5 | 2.60 | 1 | U-01, U-02 |
| U-04 | Multi-tenancy and RBAC/tenant isolation | Security & tenancy | Must | 13 | 8 | 1.63 | 1 | U-01 |
| U-05 | Extensible security framework (admission policies, audit, extension SPI) | Security | Must | 13 | 8 | 1.63 | 1 | U-01, U-04 |
| U-06 | Vulnerability analysis and agentic gated deployment (SBOM, scanner, admission gate) | Security | Must | 13 | 8 | 1.63 | 1 | U-05 |
| U-07 | Basic unified dashboard + CLI (shared API) | Developer experience | Must | 8 | 5 | 1.60 | 1 | U-01, U-02, U-03 |
| U-08 | Big data ingestion and storage backends (Kafka/Kinesis adapter, object storage, TSDB/columnar, tiering) | Data platform | Should | 13 | 13 | 1.00 | 2 | U-03 |
| U-09 | CNI/CSI monitoring and security adapters (Cilium/Tetragon, Calico, Rook/Ceph) | Security & infrastructure | Should | 8 | 8 | 1.00 | 2 | U-05 |
| U-10 | Cyber-security intelligence integration and cluster posture testing (offline feeds) | Security | Should | 8 | 8 | 1.00 | 2 | U-05, U-09 |
| U-11 | Basic FinOps cost allocation by tenant/namespace (pluggable cost model) | FinOps | Should | 8 | 5 | 1.60 | 2 | U-02, U-03, U-04 |
| U-12 | LLM chatbot on dashboard/CLI (pluggable local model provider) | Developer experience | Should | 8 | 8 | 1.00 | 2 | U-07 |
| U-13 | Compliance evidence and control mapping (audit export, SBOM/signing, offline bundle) | Compliance | Should | 8 | 5 | 1.60 | 2 | U-05, U-06 |
| U-14 | AI agents for cross-language performance analysis (Java, Python, Go, Rust) | AI agents | Could | 13 | 13 | 1.00 | 3 | U-08, U-12 |
| U-15 | eBPF-based profiling with OpenTelemetry integration | Observability / profiling | Could | 13 | 13 | 1.00 | 3 | U-03, U-08 |
| U-16 | RAG-based pipeline for large-scale telemetry analysis | AI / data | Could | 13 | 13 | 1.00 | 3 | U-08, U-12 |
| U-17 | Portworx CSI adapter and additional CNI/CSI coverage | Security & infrastructure | Could | 5 | 5 | 1.00 | 3 | U-09 |

## WSJF Scoring Detail

| Proto-Unit | User/Business Value | Time Criticality | Risk Reduction / Enabler | CoD Total | Job Size | WSJF |
|-----------|---------------------|------------------|--------------------------|-----------|----------|------|
| U-01 Operator core | 5 | 3 | 5 | 13 | 5 | 2.60 |
| U-02 Grafana stack | 5 | 3 | 5 | 13 | 5 | 2.60 |
| U-03 OpenTelemetry | 5 | 3 | 5 | 13 | 5 | 2.60 |
| U-04 Multi-tenancy/RBAC | 5 | 3 | 5 | 13 | 8 | 1.63 |
| U-05 Security framework | 5 | 3 | 5 | 13 | 8 | 1.63 |
| U-06 Vulnerability gate | 5 | 3 | 5 | 13 | 8 | 1.63 |
| U-07 Dashboard + CLI (basic) | 3 | 2 | 3 | 8 | 5 | 1.60 |
| U-08 Data backends | 5 | 3 | 5 | 13 | 13 | 1.00 |
| U-09 CNI/CSI monitoring | 3 | 2 | 3 | 8 | 8 | 1.00 |
| U-10 Cyber intel & posture | 3 | 2 | 3 | 8 | 8 | 1.00 |
| U-11 Basic FinOps | 3 | 2 | 3 | 8 | 5 | 1.60 |
| U-12 LLM chatbot | 3 | 2 | 3 | 8 | 8 | 1.00 |
| U-13 Compliance evidence | 3 | 2 | 3 | 8 | 5 | 1.60 |
| U-14 Cross-language AI agents | 5 | 3 | 5 | 13 | 13 | 1.00 |
| U-15 eBPF profiling | 5 | 3 | 5 | 13 | 13 | 1.00 |
| U-16 RAG pipeline | 5 | 3 | 5 | 13 | 13 | 1.00 |
| U-17 Portworx/additional adapters | 2 | 1 | 2 | 5 | 5 | 1.00 |

## Dependency DAG

```mermaid
graph TD
  U01[U-01 Operator core] --> U02[U-02 Grafana stack]
  U01 --> U03[U-03 OpenTelemetry]
  U01 --> U04[U-04 Multi-tenancy and RBAC]
  U04 --> U05[U-05 Security framework]
  U05 --> U06[U-06 Vulnerability gating]
  U01 --> U07[U-07 Dashboard and CLI]
  U02 --> U07
  U03 --> U07
  U03 --> U08[U-08 Data backends]
  U05 --> U09[U-09 CNI/CSI monitoring]
  U05 --> U10[U-10 Cyber intel and posture]
  U09 --> U10
  U02 --> U11[U-11 Basic FinOps]
  U03 --> U11
  U04 --> U11
  U07 --> U12[U-12 LLM chatbot]
  U05 --> U13[U-13 Compliance evidence]
  U06 --> U13
  U08 --> U14[U-14 AI agents]
  U12 --> U14
  U03 --> U15[U-15 eBPF profiling]
  U08 --> U15
  U08 --> U16[U-16 RAG pipeline]
  U12 --> U16
  U09 --> U17[U-17 Portworx and adapters]
```

Text fallback: U-01 precedes U-02, U-03, U-04, U-07. U-04 precedes U-05, which precedes U-06 and U-09. U-06 precedes U-13. U-03 precedes U-08, U-11, U-15. U-08 precedes U-14, U-15, U-16. U-12 depends on U-07 and precedes U-14, U-16. U-09 precedes U-10 and U-17.

## Release Phases

### Phase 1 — MVP (value-first monitoring + security gate) [Q4]
Units: **U-01, U-02, U-03, U-04, U-05, U-06, U-07**.
Outcome: tenant-isolated monitoring with OpenTelemetry ingestion, extensible security policy framework, vulnerability-based agentic deployment gate, and a basic dashboard/CLI.

### Phase 2 — Scale, Security Depth, and Developer Experience [Q2]
Units: **U-08, U-09, U-10, U-11, U-12, U-13**.
Outcome: big-data ingestion/storage backends, CNI/CSI monitoring, cyber-intel and posture testing, basic FinOps allocation, LLM chatbot, compliance evidence export.

### Phase 3 — AI, Profiling, and Full RAG [Q2]
Units: **U-14, U-15, U-16, U-17**.
Outcome: cross-language AI performance agents, eBPF profiling integrated with OpenTelemetry, RAG pipeline for large-scale analysis, additional CNI/CSI adapters.

## Out of Scope for Backlog
- Advanced FinOps dashboards [Q6]
- Project-level compliance certification [constraint-register]
- Cloud-only dependencies / marketplace distribution (v1) [constraint-register]

## Traceability: Intent Capability → Proto-Units

| Intent Capability | Proto-Units |
|-------------------|-------------|
| Production-ready operator for Open Operator SDK | U-01 |
| Grafana-based monitoring stack | U-02 |
| OpenTelemetry with larger data collection | U-03, U-08 |
| FinOps for Kubernetes cluster | U-11 |
| Big data / high-processing environments | U-08, U-15, U-16 |
| AI agents (cross-language performance analysis) | U-14, U-16 |
| eBPF-based profiling with OTel integration | U-15 |
| Container image vulnerability analysis | U-06 |
| Agentic gated deployment workflow | U-06 |
| Unified dashboard + CLI + LLM chatbot | U-07, U-12 |
| RAG-based pipeline for large-scale analysis | U-16 |
| Extensible security framework | U-05 |
| Cyber-security intelligence tooling | U-10 |
| CNI/CSI and cluster tool monitoring/security | U-09, U-17 |
| Developer experience and security as primary focus | U-07, U-12, U-05, U-06, U-09 |
| Multi-tenant | U-04 |
| Compliance readiness | U-13 |
