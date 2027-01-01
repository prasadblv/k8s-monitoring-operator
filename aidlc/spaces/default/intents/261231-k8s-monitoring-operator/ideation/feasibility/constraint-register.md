# Constraint Register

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

## Constraint Summary

| ID | Category | Constraint | Source | Impact | Design / Delivery Response |
|----|----------|-----------|--------|--------|----------------------------|
| C-01 | Technical / Deployment | Must run on-premises and in air-gapped environments; no reliance on cloud-managed services | [Q6] | High | Cloud-agnostic core; offline container registry/mirrors; optional AWS/GCP/Azure adapters only as add-ons; single-bundle install |
| C-02 | Financial / Organizational | Open-source community-driven with limited budget | [Q4] | High | OSS-first reuse (Prometheus Operator, OTel Operator, Grafana, Trivy/Grype, Tetragon); phased community roadmap; no funded partner dependency assumed |
| C-03 | Technical / Data | Data processing infrastructure not yet defined | [Q7] | Medium | Backend abstraction (ingest, storage, analytics, vector store); default OSS profile (Kafka, S3-compatible MinIO, Prometheus/Mimir, ClickHouse optional) |
| C-04 | Regulatory | Must support SOC 2 / ISO 27001, PCI DSS, HIPAA, GDPR/CCPA, FedRAMP/CMMC controls | [Q2] | High | Audit logging, RBAC, encryption/KMS integration, data residency/retention, SBOM/signing, control mappings; project-level certification deferred beyond v1 |
| C-05 | Integration | Must integrate Kubernetes (EKS/GKE/AKS/on-prem), Grafana stack, OpenTelemetry collectors, CI/CD & GitOps | [Q1] | High | Standard Kubernetes APIs; OTLP native; Grafana datasource compatibility; GitOps-friendly manifests; admission webhook compatible with ArgoCD/Flux pipelines |
| C-06 | Team / Skills | Multidisciplinary team: Go operators, Go/Python ML, full-stack Go/Rust/TypeScript/Python, platform/SRE | [Q3] | Medium | Use Go for operator/CLI, TypeScript for UI, Python for ML/RAG, Rust only where performance/eBPF tooling warrants; modular ownership |
| C-07 | Organizational | No known organizational blockers (change freezes, competing priorities, security review, procurement) | [Q5] | Low | Standard release/security review process assumed; monitor as project grows |
| C-08 | Technical / Kernel | eBPF profiling requires Linux kernel 5.4+ with BTF, privileged DaemonSet on nodes | [intent-statement] | Medium | Kernel/BTF detection at install; CO-RE; graceful degradation to OTel SDK instrumentation; documented supported-kernel matrix |
| C-09 | Technical / Platform | Operator requires Go + Operator SDK/controller-runtime; Kubernetes 1.27+ baseline | [intent-statement] | Low | Pin supported Kubernetes versions; use envtest + e2e (kind/k3s) testing; keep CRDs versioned and upgrade-safe |
| C-10 | Legal / Licensing | Grafana is AGPLv3; other OSS components have varying licenses | [competitive-analysis] | Medium | Deploy AGPL components as separate services; keep operator code permissively licensed (Apache-2.0); license compatibility gate in CI |
| C-11 | Technical / AI | LLM inference in air-gapped/on-prem environments requires local models and possibly GPUs | [Q6] | High | Pluggable model provider abstraction (local vLLM/Ollama/Llama/Mistral; optional API providers); CPU-capable fallback models; degrade gracefully without LLM |
| C-12 | Security | Minimal attack surface for all Kubernetes operations; extensible security framework | [intent-statement] | High | Least-privilege RBAC, read-only root filesystem, seccomp/AppArmor, admission policies (OPA/Kyverno or native), signed images, SBOM enforcement |
| C-13 | Technical / CNI-CSI | Must monitor and secure CNI/CSI and other cluster tools (Calico, Cilium, Portworx, Rook) | [intent-statement] | Medium | Adapter-based integrations; start with Cilium/Tetragon, Calico, Rook/Ceph; Portworx adapter in a later phase |
| C-14 | Scope | v1 excludes advanced FinOps dashboards; all other requested capabilities are in scope | [intent-statement] | Medium | Cost allocation by tenant/namespace using metrics plus pluggable on-prem cost model; advanced FinOps dashboard deferred |
| C-15 | Technical / Scale | Big data and high-processing environments; high-cardinality time series, streaming and batch | [intent-statement][market-trends] | High | Horizontal scalability, Kafka streaming, columnar analytics, tiered storage, adaptive sampling; load/scale test targets before GA |
| C-16 | Regulatory / Data Residency | GDPR/CCPA data residency and right-to-deletion for telemetry in multi-tenant deployments | [Q2] | Medium | Per-tenant data isolation, configurable retention, deletion APIs, region-pinned storage profiles |

## Categories

### Technical Constraints
- C-01, C-03, C-08, C-09, C-11, C-12, C-13, C-15.

### Organizational Constraints
- C-02, C-06, C-07.

### Regulatory Constraints
- C-04, C-16.

### Financial Constraints
- C-02 (limited budget).

### Legal / Licensing Constraints
- C-10.

## Constraint Interactions
- **C-01 (air-gapped) amplifies C-11 (AI) and C-03 (data):** every external dependency (models, registries, vulnerability DBs, vector store) needs an offline-capable path.
- **C-02 (limited budget) conflicts with the earlier ~$5M / 8 FTE plan [build-vs-buy]:** phasing and OSS reuse are the primary levers; partnership and marketplace ambitions shift to later phases.
- **C-12 (minimal attack surface) is in tension with C-08 (eBPF privileged DaemonSet):** isolate the eBPF agent as a minimal, separately scoped, hardened component.
- **C-04 (compliance) depends on C-12 (controls) and C-16 (data residency):** compliance evidence should be generated automatically from the audit and policy subsystems.
