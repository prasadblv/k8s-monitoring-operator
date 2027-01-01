# U5 SecurityPolicyEngine — Infrastructure Specification

Derived from Infrastructure Design Questions and NFR Design artifacts.

**Consumes:** [[performance-design]], [[security-design]], [[scalability-design]], [[reliability-design]], [[observability-design]], [[logical-components]], [[components]], [[functional-spec]]

---

## 1. Deployment Architecture

| Facet | Choice | Rationale |
|-------|--------|-----------|
| **Compute Model** | Containerized (Kubernetes Deployments) | Portable, air-gap compatible, standard operator pattern |
| **Orchestration** | Kubernetes (any CNCF-certified: EKS, GKE, AKS, OpenShift, vanilla, k3s, k0s) | NFR6.1: K8s 1.27+; NFR6.6: air-gapped, cloud-agnostic |
| **Networking Topology** | Cluster-scoped operator with webhook Service; multi-AZ pod spread; K8s Service for load balancing | RL1.3: no SPOF; SCD1.2: HPA 2-10 replicas; topologySpreadConstraints |
| **Storage Strategy** | EmptyDir for audit buffer (shared volume); etcd via K8s API for AuditAnchor chain; ConfigMaps for trust roots; no persistent volumes required | RLD4.2: shared emptyDir for audit buffer; NFR6.6: no external storage deps |
| **Environments** | Dev / Staging / Production parity via Helm values + Kustomize overlays | NFR6.5: Helm 3 compatible; NFR12.1: seamless upgrades |
| **IaC Approach** | Helm 3 charts + Kustomize overlays for environment overrides; OLM bundle for OperatorHub | NFR6.5: Helm 3, ArgoCD/Flux compatible |
| **Resource Sizing (per replica)** | Controller: 250m CPU / 512Mi; Webhook: 100m CPU / 256Mi (idle), 500m CPU / 512Mi (load); AuditWriter: 50m CPU / 128Mi | NFR10.2; PR3.1-PR3.8; SCL6 |
| **Multi-AZ / Topology** | topologySpreadConstraints: maxSkew=1, topologyKey=topology.kubernetes.io/zone, whenUnsatisfiable=ScheduleAnyway | SCD1.3; LC6.1; NFR2.4 |
| **Air-Gap Support** | All images in OCI bundle (U15); ConfigMaps for trust roots; vulnerability DB mirrors; no external registry calls | NFR6.6; TSD11; TSD9 |

---

## 2. Infrastructure Services

| Service | Role | Configuration | Notes |
|---------|------|---------------|-------|
| **Kubernetes API Server** | Control plane | Standard K8s API; admission webhook registration via ValidatingWebhookConfiguration/MutatingWebhookConfiguration | Managed by cluster operator |
| **etcd** | Audit chain storage | AuditAnchor CRD via K8s API; TTL compaction via CronJob | RLD4.1: tamper-evident chain |
| **Kafka (Strimzi)** | Async messaging | PolicyDecision events (Contract 25); 3-broker cluster; replication factor 3; retention 7 days | Contract 25; SCD5.2 |
| **Prometheus** | Metrics collection | Prometheus Operator; ServiceMonitors for webhook/controller/adapter; retention 30d | OD1.1; NFR4.1 |
| **Grafana** | Dashboards | Dashboards provisioned via ConfigMap; datasources: Prometheus, Tempo, Loki | OD6.1; NFR7.1 |
| **Tempo** | Distributed tracing | OTLP receiver; S3/MinIO backend for traces; retention 7d | OD3.1; NFR4.1 |
| **Loki** | Log aggregation | Promtail DaemonSet; retention 30d; structured JSON logs | OD2.1; NFR7.4 |
| **OpenTelemetry Collector** | Telemetry pipeline | DaemonSet/Deployment per U4; receivers: otlp, prometheus; exporters: Prometheus, Tempo, Loki | U4 OTelPipeline |
| **Strimzi Operator** | Kafka management | KafkaCluster CR; 3 brokers; replication 3; JBOD storage | SCD5.2 |
| **Prometheus Operator** | Metrics stack | ServiceMonitor/PodMonitor CRDs; AlertmanagerConfig | OD5.1 |
| **cert-manager** | Certificate management | ClusterIssuer (self-signed root); Certificate CRs for webhook, SPI, Kafka | SD3.1 |
| **SealedSecrets Controller** | GitOps secrets | SealedSecret CRD; encrypted secrets in Git; decrypted at deploy | Q10 answer |

---

## 3. Shared Infrastructure

| Shared Resource | Owner Unit | Consumer Units | Access Boundary |
|-----------------|------------|----------------|-----------------|
| **Kubernetes API Server** | Cluster Operator | All units (U1-U15) | RBAC via ClusterRole/Role |
| **etcd** | Cluster Operator | U5 (AuditAnchor), U1 (CRDs), U3 (MonitoringStack) | K8s API server authz |
| **Kafka Cluster** | U4 (OTelPipeline) | U5 (PolicyDecision → Contract 25), U10 (AI RAG), U12 (FinOps) | SASL/SCRAM auth; tenant-scoped topics |
| **Prometheus** | U3 (MonitoringStack) | All units (metrics) | Multi-tenant via tenant labels |
| **Grafana** | U3 (MonitoringStack) | U8 (DashboardUI), U9 (CLI), U10 (AI RAG) | OAuth2/OIDC; tenant isolation |
| **Tempo** | U3 (MonitoringStack) | U4 (traces), U5 (audit traces), U10 (RAG) | Tenant-scoped via trace attributes |
| **Loki** | U3 (MonitoringStack) | All units (logs) | Tenant label enforced |
| **cert-manager** | Platform | U5 (webhook/SPI TLS), U4 (OTel TLS), U3 (stack TLS) | ClusterIssuer scope |
| **Kubernetes CA** | Cluster Operator | U5 (webhook CA), U1 (OperatorCore) | K8s PKI |
| **ConfigMaps (TrustedRootRefs)** | U5 | U5 (ImageProvenance evaluator) | Namespace-scoped ConfigMap |
| **ConfigMaps (OperatorConfig)** | U1 | U5 (config), U2, U3, U4, U6, U11, U12, U13, U14, U15 | Cluster-scoped; controller watches |
| **Vulnerability DB Mirrors** | U6 | U6 (VulnerabilityGate) | Namespace-scoped CronJob |

---

## 4. Security & Network Policies

### 4.1 Webhook Pod Network Policies

| Policy | Direction | From/To | Ports | Purpose |
|--------|-----------|---------|-------|---------|
| webhook-ingress | Ingress | Kubernetes API server (via kubernetes.default.svc) | TCP 8443 | Admission webhook calls |
| webhook-ingress-metrics | Ingress | monitoring-system namespace | TCP 8444 | Prometheus scrape / health |
| webhook-egress-apiserver | Egress | Kubernetes API server (kubernetes.default.svc:443) | TCP 443 | K8s API server via Service |
| webhook-egress-kafka | Egress | monitoring-platform.io/name=kafka | TCP 9092 | Async PolicyDecision events |
| webhook-egress-dns | Egress | kube-system namespace (CoreDNS) | UDP 53 | DNS resolution |
| webhook-egress-certmanager | Egress | cert-manager namespace | TCP 443 | cert-manager API (if not pre-mounted) |

### 4.2 SPI Adapter Network Policies

| Policy | Direction | From/To | Ports | Purpose |
|--------|-----------|---------|-------|---------|
| adapter-ingress | Ingress | webhook pods (security-policy-engine-webhook) | TCP 8443 | SPI evaluation calls |
| adapter-egress-k8s | Egress | Kubernetes API server (kubernetes.default.svc:443) | TCP 443 | K8s API (if adapter needs K8s access) |

### 4.3 cert-manager Network Policy

| Policy | Direction | From/To | Ports | Purpose |
|--------|-----------|---------|-------|---------|
| certmanager-ingress | Ingress | webhook pods | TCP 443 | Certificate requests (if not pre-mounted) |

---

## 5. External SPI Adapters

| Adapter | Deployment | Replicas | HPA | Port | Health | TLS |
|---------|------------|----------|-----|------|--------|-----|
| OPA Gatekeeper | Deployment | 2-10 (HPA) | CPU 70% | 8443 | /health | mTLS |
| Kyverno | Deployment | 2-10 (HPA) | CPU 70% | 8443 | /health | mTLS |
| Custom | Deployment | Configurable | Configurable | Configurable | /health | mTLS |

**Image**: `monitoring-platform/<adapter-name>:v1.x` (in OCI bundle)
**Resources**: requests: 100m CPU/256Mi; limits: 500m CPU/512Mi
**Probes**: liveness/readiness on `/health` (port 8443)

---

## 5.1 SPI Adapter Contract Mapping (Contract 5)

| Adapter | Contract 5 Endpoint | Authentication | Request/Response Format | Timeout |
|---------|---------------------|----------------|------------------------|---------|
| OPA Gatekeeper | `POST /api/v1/policies/{policyId}/evaluate` | mTLS (mutual) | JSON (PolicyEvaluationRequest/Result) | 5s default, 30s max |
| Kyverno | `POST /api/v1/policies/{policyId}/evaluate` | mTLS (mutual) | JSON (PolicyEvaluationRequest/Result) | 5s default, 30s max |
| Custom | `POST /api/v1/policies/{policyId}/evaluate` | mTLS (mutual) | JSON (PolicyEvaluationRequest/Result) | Configurable (5-30s) |

**Contract 5 Compliance:**
- All adapters MUST implement `POST /api/v1/policies/{policyId}/evaluate`
- Request: `PolicyEvaluationRequest` (workload, tenantScope, image, annotations)
- Response: `PolicyEvaluationResult` (decision, reason, policyId, severity, affectedPackages)
- HTTP 403 for DENY, 200 for ALLOW/WAIVED, 503 for unhealthy, 504 for timeout
- mTLS required; CA managed by cert-manager (OperatorCore CA)

---

## 6. Resource Quotas & Limits

### 6.1 Namespace Resource Quota (monitoring-system)

| Resource | Hard Limit |
|----------|------------|
| cpu | 10 |
| memory | 20Gi |
| pods | 50 |
| services | 20 |
| secrets | 50 |
| configmaps | 50 |
| persistentvolumeclaims | 10 |

### 6.2 LimitRange (monitoring-system)

| Resource | Default Request | Default Limit | Max Limit |
|----------|-----------------|---------------|-----------|
| cpu | 100m | 500m | 2 |
| memory | 256Mi | 512Mi | 4Gi |

---

## 7. Backup & Disaster Recovery

| Asset | Method | Schedule | Retention | RPO | RTO | Notes |
|-------|--------|----------|-----------|-----|-----|-------|
| etcd (AuditAnchor) | Velero + etcdctl snapshot | 6 hours | 30 days | < 5 min | < 30 min | For self-managed etcd |
| etcd (AuditAnchor) | Managed K8s snapshot (AWS EKS/GKE/AKS) | Per provider schedule | Per provider | < 5 min | < 30 min | For managed K8s (EKS/GKE/AKS) |
| SecurityPolicy CRs | Velero | 6 hours | 30 days | < 5 min | < 30 min | |
| ConfigMaps/Secrets | Velero | 6 hours | 30 days | < 5 min | < 30 min | |
| Kafka topics | Strimzi Cruise Control / MirrorMaker2 | Continuous | 7 days | < 1 min | < 5 min | |

**Managed K8s Note:** On EKS/GKE/AKS, etcd is managed by the provider; use provider-native snapshot/restore instead of Velero+etcdctl. Velero still backs up Kubernetes resources (CRs, ConfigMaps, Secrets).

---

## 7.1 External Secrets Operator

| Component | Configuration | Purpose |
|-----------|---------------|---------|
| **ExternalSecrets** | Cluster-wide operator | Syncs secrets from external providers (AWS Secrets Manager, Vault, Azure Key Vault) to K8s Secrets |
| **SecretStore** | Cluster-scoped | Defines connection to external secret provider (AWS, Vault, Azure) |
| **ExternalSecret** | Namespace-scoped | Maps external secret to K8s Secret; used for Kafka SASL, adapter certs |

**Air-Gap:** For air-gapped clusters, secrets are pre-populated via SealedSecrets or ConfigMaps; ExternalSecrets operator runs but has no external provider configured.

---

## 8. Air-Gap Test Images (U15)

| Image | Source | Purpose |
|-------|--------|---------|
| `opa-gatekeeper-adapter-test` | OCI bundle (U15) | Integration tests for OPA adapter |
| `kyverno-adapter-test` | OCI bundle (U15) | Integration tests for Kyverno adapter |
| `cosign-test` | OCI bundle (U15) | Image verification tests |
| `trivy-db-test` | OCI bundle (U15) | Vulnerability scanner tests with offline DB |
| `instrumentation-images` | OCI bundle (U15) | Java/Python/Go/Rust auto-instrumentation images |

All test images are included in the U15 OCI bundle; no external registry pulls during test execution.

---

## 9. Cost Estimation (Monthly, Production, 3 AZs)

| Component | Qty | Instance Type | Est. Cost/Month |
|-----------|-----|---------------|-----------------|
| Webhook pods | 6 (2/AZ) | c6g.xlarge (4 vCPU, 8GB) | ~$600 |
| Controller | 1 | c6g.large (2 vCPU, 4GB) | ~$70 |
| AuditWriter sidecars | 6 | (sidecar) | Included above |
| Kafka (3 brokers) | 3 | r6g.xlarge (4 vCPU, 32GB) + 500GB gp3 | ~$900 |
| Prometheus | 2 (HA) | r6g.xlarge | ~$300 |
| Grafana | 2 | t3.medium | ~$60 |
| Tempo | 2 | r6g.large | ~$150 |
| Loki | 2 | r6g.large | ~$150 |
| OTEL Collector | 6 | c6g.large | ~$200 |
| cert-manager | 1 | t3.small | ~$15 |
| Strimzi Operator | 1 | t3.small | ~$15 |
| **Total (est.)** | | | **~$2,530/month** |

*Note: Costs are estimates for AWS on-demand; Savings Plans/RI can reduce by 30-50%. Dev/Staging use spot instances (~70% savings).*

---

## 8. Traceability

| NFR Design ID | Infrastructure Decision |
|---------------|------------------------|
| PD1.1-PD1.6 | Webhook timeout 10s; HPA 2-10; context deadline |
| PD3.1-PD3.2 | Semaphore limits per evaluator; HTTP connection pooling |
| SD1.1-SD1.4 | failurePolicy: Fail; validating + mutating webhooks |
| SD2.1-SD2.4 | distroless; NetworkPolicies; RBAC; no AGPL |
| SD3.1-SD3.4 | cert-manager; mTLS; local CA; rotation |
| SD5.1-SD5.3 | AuditAnchor CRD; SHA-256 chain; sanitization |
| SD7.1-SD7.4 | SPI registration; mTLS; health checks; override protection |
| SCD1.1-SCD1.5 | HPA 2-10; controller leader election; AuditWriter sidecar |
| SCD4.1 | Token bucket (per-pod/Redis/K8s Priority) |
| SCD5.1-SCD5.3 | CRD hot-swap; separate adapter Deployment + HPA |
| SCD6 | Multi-AZ spread; local buffers; circuit breakers |
| RLD1.1-RLD1.4 | 99.95% webhook availability; multi-AZ; 2+ replicas |
| RLD2.1 | Circuit breaker (5 failures, 30s timeout) |
| RLD4.1-RLD4.3 | AuditAnchor chain; shared volume buffer; retention |
| RLD5.1-RLD5.2 | Velero backups; rolling upgrade; CRD conversion |
| OD1.1-OD1.3 | 20+ metrics; recording rules; two-tier cardinality |
| OD3.1-OD3.3 | OTel spans; tail sampling; OTLP export |
| OD5.1-OD5.2 | 4 critical + 4 warning alerts; runbooks |
| NFR2.4 | Multi-AZ; fail-closed; no SPOF |
| NFR3.1 | Fail-closed at every boundary |
| NFR3.2 | Least privilege; network policies; hardening |
| NFR3.3 | mTLS everywhere; cert-manager; no hardcoded secrets |
| NFR6.6 | Air-gap: OCI bundle; ConfigMaps; local CA |
| NFR10.2 | Resource budgets per component |
| NFR12.1 | Rolling update; CRD conversion; rollback |