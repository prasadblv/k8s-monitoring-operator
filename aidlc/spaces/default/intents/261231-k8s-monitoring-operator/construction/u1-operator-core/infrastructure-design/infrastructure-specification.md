# Infrastructure Design — Infrastructure Specification (u1-operator-core)

## Sources
- [performance-design] NFR Design — performance-design.md
- [security-design] NFR Design — security-design.md
- [scalability-design] NFR Design — scalability-design.md
- [reliability-design] NFR Design — reliability-design.md
- [observability-design] NFR Design — observability-design.md
- [logical-components] NFR Design — logical-components.md
- [components] Domain Design — components.md (OperatorCore, Deployment)
- [functional-spec] Functional Design — functional-spec.md
- [contract-summary] Contract Design — contract-summary.md (Contracts 1–4, 6, 7, 28)

## Deployment

| Facet | Choice | Rationale |
|---|---|---|
| Compute model | Kubernetes-native Deployments: operator manager Deployment (replicas ≥2, leader election, failover only) + separate admission webhook Deployment (replicas ≥2, all actively serving) + controllers/workers inside manager process; no serverless, no VMs | Matches Open Operator SDK/controller-runtime, HA/availability requirements, and blast-radius isolation between admission and reconciliation (RD-1/RD-3); single environment/on-prem/air-gapped |
| Networking topology | Cluster-internal Services only; because Contracts 4 and 7 both pin `https://operator-core.svc.cluster.local:8443`, the `operator-core` Service exposes port 8443 shared by two path-routed HTTPS handlers: `/api/v1/admission/validate` (admission webhook, TLS caBundle, `failurePolicy: Fail`) and `/api/v1/operator/status` (Contract 7 read-only GET status). NetworkPolicy default-deny with explicit ingress allows on 8443 from the Kubernetes API server and from approved status-consumer namespace(s)/platform-owned ingress controller; the admission handler rejects non-AdmissionReview payloads and the status handler is GET-only read-only; no public ingress to metrics/health/admin endpoints (cluster-internal scrape/probes only). Metrics/health on separate internal port 8444; egress allowlist API server/DNS/OTel collector (if configured); no outbound network in air-gapped mode | Aligns Service port 8443 with pinned Contracts 4/7 URLs while isolating read-only status consumers via NetworkPolicy and handler-level method validation (SD-1/SD-2); least exposure and air-gap compatibility |
| Storage strategy | Kubernetes API/etcd only durable store: CRDs/status, ConfigMaps/Secrets; audit records persisted as Kubernetes objects (per-replica hash-chain segment records + anchor objects); no external DB/cache/queue; local caches bounded in-memory LRU/TTL per replica | Stateless replicas, failover without local state, no new datastore HA/air-gap footprint (RD-1/SCD-3) |
| Environments | Single environment per team practices: merging to `master` deploys via GitOps/Helm; dev/test uses kind/k3d/envtest locally and in CI; production/on-prem cluster is the single deployment target; no separate staging/prod gate | Matches team-practices Deployment section and NFR6.5/6.6 |
| IaC approach | Generated Kubernetes manifests (Kustomize/Helm charts from controller-gen output) + Helm 3 chart/values; plain manifests; OLM bundle; no cloud-specific IaC/CDK/Terraform required; GitOps manifests versioned in repo and consumed by ArgoCD/Flux; air-gapped OCI bundle assembled by U15 | FR1.2/NFR6.5/NFR6.6, GitOps-compatible, no cloud lock-in (C-01/C-02); generated manifests never hand-edited |
| Resource sizing | Operator manager: requests ≤250m CPU / ≤512Mi memory idle per replica (baseline) with documented production sizing per cluster fixture; admission webhook: requests ≤100m CPU / ≤256Mi per replica, HPA min 2 replicas, max configurable; PodDisruptionBudget minAvailable 1 for webhook and controllers; anti-affinity preferred across nodes. **Pod security context (all U1 pods):** distroless/minimal image, non-root `runAsNonRoot: true` with fixed non-root UID, `readOnlyRootFilesystem: true`, `allowPrivilegeEscalation: false`, dropped `ALL` capabilities, `seccompProfile.type: RuntimeDefault`, `appArmorProfile.type: RuntimeDefault`, no privileged containers (eBPF privileged agent is outside U1, in U11) | NFR10.2, NFR2.1, NFR5.1, NFR3.2; budgets/hardened properties validated in CI benchmark and manifest policy checks, refined for U15 packaging |

## Infrastructure Services

| Service | Role | Configuration | Notes |
|---|---|---|---|
| Kubernetes API server | Control plane / datastore | Managed by cluster (on-prem or cloud Kubernetes 1.27+, amd64/arm64) | Source of truth for CRDs/status/secrets/leases; no cloud-managed service required by U1 |
| etcd (cluster native) | Durable state storage | Provided by the Kubernetes cluster; backup/restore owned by cluster operator, including U1 CRDs/status and audit segment/anchor objects | Recovery objectives: RPO ≤5 minutes (etcd snapshot/WAL schedule), RTO ≤30 minutes for control-plane restore; documented recovery runbook references cluster backup procedure and periodic restore test; no separate database |
| Operator core Service (`operator-core:8443`) | Load balancer (cluster-internal) | ClusterIP Service port 8443 to operator-core pods (TLS); path routes: `/api/v1/admission/validate` (admission webhook, `failurePolicy: Fail`, timeoutSeconds default 10s max 30s) and `/api/v1/operator/status` (Contract 7 read-only GET). NetworkPolicy ingress includes Kubernetes API server and approved status consumers (U7 namespace/platform ingress) | Shared port matches Contracts 4 and 7; admission handler rejects non-AdmissionReview payloads; status GET only; ≥2 active endpoints; PDB minAvailable 1 |
| Metrics/health Service | Internal telemetry endpoint | ClusterIP Service on separate port 8444 exposing `/metrics`, `/healthz`, `/readyz` (TLS or cluster-internal scrape) | Prometheus ServiceMonitor/annotations; NetworkPolicy restricts to observability namespace; not exposed on 8443 |
| Certificate management | Secrets/cert lifecycle | cert-manager optional (Issuer/Certificate resources) or controller-runtime/self-managed rotation storing TLS Secrets; renew before expiry | No plaintext admission fallback; cert expiry alerts; works air-gapped with self-signed/private CA |
| Operator audit storage | Append-only audit records | Kubernetes objects: per-replica segment records + leader-signed anchors in Kubernetes API; retention ≥90 days configurable; exportable | No external DB; tamper-evident; write failure fails closed for allow/delete |
| Offline OCI bundle (owned by U15) | Artifact registry mirror | OCI images + Helm charts + plain manifests + vulnerability DBs mirrored in bundle; refreshed on documented schedule | U1 provides operator image digest/version/CRD/RBAC/webhook manifest refs (Contract 28); zero external fetch during install/refresh |
| Port/adapter interfaces (logical) | Plugin boundary | In-process Go interfaces for evaluator adapters (U5 policy / U6 vulnerability gate), defined by U1 core; concrete binding/wire contract is open gap before Code Generation | No concrete adapter/cloud SDK imported by core (NFR8.4); no new infrastructure service from U1 |

## Shared Infrastructure

| Shared Resource | Owner Unit | Consumer Units | Access Boundary |
|---|---|---|---|
| Kubernetes API/etcd cluster | Platform operator / cluster admin | All units | RBAC least privilege per controller; U1 watches only its cluster; read-only U7 status via Contract 7 |
| Admission webhook endpoint | U1 OperatorCore | Kubernetes API server, U5 SecurityPolicyEngine, U6 VulnerabilityGate | Cluster-internal Service TLS; evaluator port interface owned by U1 with concrete U5/U6 adapter/wire contract to be agreed before Code Generation (open gap) |
| CRD framework (group `monitoring.platform.io/v1alpha1`) | U1 OperatorCore | U2, U3, U4, U5, U6, U15 | Cluster-scoped/namespaced CRDs from Contracts 1, 2, 3, 6 + OperatorConfig; schema ownership U1 |
| TLS certificates / private CA | U1 Certificate Manager (or cert-manager) | Admission webhook, metrics/health endpoints | Mounted Kubernetes Secrets; automated rotation; no secret values exposed to other units |
| Operator decision audit log (hash segments + anchors) | U1 OperatorCore | Read/export for U14 compliance later (interface not defined; open boundary) | Append-only per-replica segments; U1-owned; distinct from U14 AuditRecord |
| Observability scrape endpoint | U1 OperatorCore | U3 MonitoringStackManager/Prometheus, U8 dashboards | Cluster-internal metrics/health endpoints; no public exposure |
| Offline OCI bundle / image registry mirror | U15 DistributionPackager | U1, all units | Read-only mirror; U1 consumes pinned digests; no outbound network in air-gapped install |
