# Requirements Analysis Questions

## Sources
- [desc] Initial description: production-ready, multi-tenant, secure, robust, observable, seamlessly upgradable Kubernetes monitoring operator for Open Operator SDK; Grafana stack; OpenTelemetry; FinOps; big data; AI agents (Java/Python/Go/Rust); eBPF profiling; container image vulnerability analysis; agentic gated deployment; unified dashboard + CLI + LLM chatbot; RAG pipeline; extensible security framework; cyber-security intelligence testing; CNI/CSI monitoring and security; Developer Experience and Security primary focus.
- [scope] Workflow-selected scope: `enterprise`.
- [intent-statement] Intent statement from intent-capture stage.
- [scope-document] Scope document from scope-definition stage.
- [team-practices] Affirmed team practices from practices-discovery stage.
- [constraint-register] Constraint register from feasibility stage (C-01 air-gapped, C-04 compliance, C-08 kernel, C-10 AGPL, C-11 local LLM, C-12 minimal attack surface).

## Q1. [product manager] How should the operator handle the Grafana monitoring stack?
- A. Operator deploys and manages the full OSS stack (Grafana, Prometheus/Mimir, Loki, Tempo) by default, and can optionally attach to an existing stack; AGPL Grafana runs as a separate deployment
- B. Operator only deploys the full stack; attaching to an existing stack is out of scope
- C. Operator only attaches to an existing customer-managed Grafana stack
- D. Operator deploys Prometheus/OTel backends only; Grafana is managed separately by the customer
- X. Other (please specify)

[Answer]: A

## Q2. [product manager] What Kubernetes cluster topology must v1 support?
- A. Single cluster per operator installation, with multi-cluster management by deploying one operator per cluster and a central dashboard aggregating them
- B. A single operator instance directly managing multiple clusters (hub-and-spoke)
- C. Single cluster only; multi-cluster out of scope for v1
- D. Both single-cluster and hub-and-spoke multi-cluster management in Phase 1
- X. Other (please specify)

[Answer]: A

## Q3. [product manager] What is the tenant model for multi-tenancy?
- A. First-class Tenant CRD with dedicated tenant isolation (namespace, RBAC, quotas, monitoring data scoping) plus support for namespace-as-tenant mapping
- B. Namespace-based tenancy only (namespace = tenant), with per-namespace RBAC and data scoping
- C. Virtual control planes / dedicated cluster per tenant
- D. Tenant CRD with hard multi-tenancy (separate control plane and data plane per tenant)
- X. Other (please specify)

[Answer]: A

## Q4. [product manager] What should the default admission security-gate policy be?
- A. Fail-closed: block Critical/High vulnerabilities by default; configurable policy per tenant/cluster; auditable decision reason; time-boxed waiver mechanism; emergency bypass requires explicit policy configuration
- B. Fail-closed blocking Critical/High; no waiver or bypass path
- C. Advisory by default (log only); blocking must be explicitly enabled per cluster
- D. Block Critical only by default; High configurable
- X. Other (please specify)

[Answer]: A

## Q5. [architect] What scale and performance targets should v1 requirements specify?
- A. Up to 10 clusters, 500 nodes, 15,000 pods per installation; 50,000 samples/sec ingestion baseline; alerting evaluation under 1 minute; dashboard query P95 under 3 seconds
- B. Up to 5 clusters, 200 nodes, 5,000 pods; 10,000 samples/sec ingestion; alerting under 2 minutes; dashboard query P95 under 5 seconds
- C. Up to 50 clusters, 2,000 nodes, 100,000 pods; 200,000 samples/sec ingestion; alerting under 30 seconds; dashboard query P95 under 2 seconds
- D. Targets to be defined in NFR stages, not fixed here
- X. Other (please specify)

[Answer]: A

## Q6. [architect] What reliability and observability targets should be stated as requirements?
- A. 99.9% monthly availability for the monitoring control plane; alerts evaluated within 1 minute; telemetry data not lost during single-node failure (durable buffering); audit records retained 90 days minimum; MTTD reduced via alerting (measured per tenant), MTTR support via investigation tooling
- B. 99.9% monthly availability; alert evaluation under 2 minutes; audit retention 30 days; no durability guarantee for telemetry during node failure
- C. 99.95% monthly availability; alert evaluation under 30 seconds; audit retention 365 days; telemetry durability across node failure
- D. 99.5% monthly availability; best-effort telemetry; audit retention 30 days
- X. Other (please specify)

[Answer]: A

## Q7. [architect] What compatibility baseline should requirements mandate?
- A. Kubernetes 1.27+ (supported upstream versions at release time), Linux kernel 5.4+ with BTF for eBPF features (graceful degradation without BTF), amd64 + arm64, OTel Collector/Operator current stable, Helm 3 and plain manifests, ArgoCD/Flux GitOps-compatible
- B. Kubernetes 1.25+; kernel 4.19+; eBPF only on kernel 5.4+; amd64 only
- C. Kubernetes 1.30+ only; kernel 6.x; amd64 + arm64
- D. Kubernetes 1.27+; eBPF required with no fallback
- X. Other (please specify)

[Answer]: A

## Q8. [architect] What AI and air-gapped requirements should be stated?
- A. Pluggable LLM provider (local OpenAI-compatible endpoint e.g. vLLM/Ollama, or optional remote API); all AI features degrade gracefully when no model is available; RAG indexing runs on cluster-local vector store; embedding model also pluggable; no cloud dependency; full functionality usable in air-gapped mode except optional remote providers
- B. Local model only, bundled with the operator
- C. Remote API providers only (no local inference requirement)
- D. AI features optional in v1; requirements can leave provider unspecified
- X. Other (please specify)

[Answer]: A

## Q9. [compliance specialist] What compliance and data-governance requirements should be included?
- A. Inheritable control mappings for SOC 2/ISO 27001, PCI DSS, HIPAA, GDPR/CCPA, FedRAMP/CMMC; immutable audit trail for all operator actions, gate decisions, and policy changes; encryption in transit and at rest via pluggable KMS/Vault; configurable per-tenant retention and deletion; data residency by storage configuration; SBOM and signed images
- B. Audit trail and encryption in transit only; compliance mappings deferred
- C. Full list as in A, plus project-level SOC 2 certification as a v1 requirement
- D. Same as A but no Federal (FedRAMP/CMMC) controls expected
- X. Other (please specify)

[Answer]: A

## Q10. [product manager] What is the licensing and distribution requirement?
- A. Operator and CLI licensed Apache-2.0; AGPL components (Grafana) deployed as separate services and never linked; other components only under permissive or compatible licenses; distribution via OCI images and Helm charts with air-gapped OCI bundle
- B. MIT for operator and CLI
- C. License to be decided later
- D. Any open-source license acceptable per component
- X. Other (please specify)

[Answer]: A

## Consolidated Summary Confirmation
- Monitoring stack: operator deploys and manages the full OSS stack (Grafana, Prometheus/Mimir, Loki, Tempo) by default and can optionally attach to an existing stack; AGPL Grafana runs as a separate deployment [Q1].
- Topology: single cluster per operator installation; multi-cluster via one operator per cluster with a central dashboard aggregating them [Q2].
- Tenancy: first-class Tenant CRD with dedicated tenant isolation (namespace, RBAC, quotas, monitoring data scoping) plus namespace-as-tenant mapping [Q3].
- Admission gate: fail-closed by default (block Critical/High), per-tenant/cluster policy, auditable decision reason, time-boxed waivers, emergency bypass only via explicit policy [Q4].
- Scale targets: up to 10 clusters, 500 nodes, 15,000 pods per installation; 50,000 samples/sec ingestion; alerting under 1 minute; dashboard query P95 under 3 seconds [Q5].
- Reliability targets: 99.9% monthly availability for the monitoring control plane; alerts within 1 minute; telemetry durable across single-node failure; audit retention 90 days minimum; MTTD/MTTR support via alerting and investigation tooling [Q6].
- Compatibility: Kubernetes 1.27+ (supported upstream versions), Linux 5.4+ with BTF for eBPF (graceful degradation without BTF), amd64 + arm64, current stable OTel Collector/Operator, Helm 3 + plain manifests, ArgoCD/Flux GitOps [Q7].
- AI / air-gapped: pluggable LLM provider (local OpenAI-compatible endpoint or optional remote API), graceful degradation when no model is available, cluster-local vector store for RAG, pluggable embedding model, no cloud dependency, full air-gapped support except optional remote providers [Q8].
- Compliance: inheritable control mappings for SOC 2/ISO 27001, PCI DSS, HIPAA, GDPR/CCPA, FedRAMP/CMMC; immutable audit trail for operator actions, gate decisions, and policy changes; encryption in transit and at rest via pluggable KMS/Vault; per-tenant retention and deletion; data residency by storage configuration; SBOM and signed images [Q9].
- Licensing: Apache-2.0 for operator and CLI; AGPL components (Grafana) deployed as separate services and never linked; permissive/compatible licenses only for other components; distribution via OCI images and Helm charts with an air-gapped OCI bundle [Q10].

- Looks correct
- Request changes

[Answer]: Looks correct
