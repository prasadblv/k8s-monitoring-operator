# NFR Design — Logical Components (u1-operator-core)

## Sources
- [performance-requirements] NFR Requirements — performance-requirements.md
- [security-requirements] NFR Requirements — security-requirements.md
- [scalability-requirements] NFR Requirements — scalability-requirements.md
- [reliability-requirements] NFR Requirements — reliability-requirements.md
- [observability-requirements] NFR Requirements — observability-requirements.md
- [tech-stack-decisions] NFR Requirements — tech-stack-decisions.md
- [functional-spec] Functional Design — functional-spec.md (WF-1..WF-8, SM-1..SM-4)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1–4, 6, 7, 28)

## Logical component inventory

| Component | Responsibility | Interfaces / boundaries | Scaling / failure domain | Blast radius & isolation |
|---|---|---|---|---|
| Operator Manager (controller-runtime manager) | Hosts controllers, leader election, shared informer/workqueue, manager lifecycle | Kubernetes API (leader election lease, watches); metrics/health servers; no cross-cluster access | ≥2 replicas, leader-elected single active writer; failure domain = operator namespace; restart rebuilds caches | Failure pauses reconciliation and reports NotReady; admission and existing cluster state remain; no data loss |
| Admission Webhook Server | TLS webhook endpoint for AdmissionReview, deadline enforcement, mandatory AuditDecisionRecord before allow/deny | API server ↔ webhook HTTPS (`failurePolicy: Fail`); delegates policy/gate evaluation to U5/U6 via contracts; writes audit record | ≥2 replicas all actively serving; stateless + bounded LRU/TTL decision cache; failure domain = webhook deployment | Failure or timeout denies fail-closed; does not crash controllers; audit failure blocks allow; no tenant data leakage; process isolated from manager loop |
| Discovery Controller / Informer Cache | Watch-driven resource and CNI/CSI discovery, 30s freshness, periodic resync | Kubernetes API watches/lists; writes DiscoverySnapshot/status; read-only CNI/CSI detection | Shared informer caches per cluster; leader-elected controller; memory bounded by cluster resources | Failure marks discovery stale/condition + Event; reconciliation/upgrade/status remain usable; unknown components don't fail discovery |
| Lifecycle & Upgrade Controller | Reconciles OperatorConfig mode (normal/degraded/uninstall), manages UpgradeRecord lifecycle, CRD conversion/validation and smoke check | Kubernetes API CRDs/status; OperatorConfig; Conversion webhook; calls smoke-check routine | Leader-elected controller; stateless; failure domain same as operator manager | Failure pauses only affected lifecycle operations; degraded mode preserves data; explicit deletion requires persisted audit record |
| Audit Recorder / Operator Decision Log | Per-replica append-only hash-chain segments + leader-elected periodic signed anchors; query/export, tamper detection, retention | Called by admission webhook + lifecycle controller; local synchronous segment append; anchor controller seals segment heads; exposes status/export read-only; distinct from U14 AuditRecord | Part of operator process/HA-safe persistence to Kubernetes objects; failure domain = audit storage path; local append synchronous on critical admission/deletion path; anchor sealing asynchronous | Audit write failure fails closed for allow/deletion; tamper detected via segment/anchor hash checks metric/alert; no secrets in records; retention ≥90d |
| Certificate Manager | Issues/rotates webhook and internal TLS certificates via cert-manager if present or self-managed rotation | Kubernetes Secrets + API server; cert-manager optional; rotates before expiry | Runs alongside manager or as controller; failure domain = TLS cert lifecycle | Rotation failure marks NotReady and denies admission fail-closed rather than serving invalid certs; controllers keep running if possible |
| Health / Metrics Server | `/healthz`, `/readyz`, Prometheus `/metrics`; readiness reflects manager cache sync, webhook cert readiness, audit writer health | In-cluster scrape/probe endpoints; TLS/network policy restricted | Co-located per replica; failure domain = process endpoint; must not block main loops | Failure removes replica from readiness/Service; does not stop reconciliation or admission decision logic if endpoints fail |
| Discovery/Status Projection | Builds Contract 7 read-only OperatorStatus (clusters, workloads, crdObjects, conditions, observedGeneration) for U7 consumers | Read-only internal API/Contract 7; consumes informer caches/status only; no write access to other clusters | Stateless projection; served by operator status endpoint | Failure returns degraded/error response without affecting controllers; never exposes secrets; no cross-cluster write access |
| RBAC / Architecture Guardrail | Generated RBAC from documented matrix; import-boundary architecture test; no concrete adapters/cloud SDK in core | Build/CI check + generated manifests; port/adapter interfaces | Build-time verification; no runtime component | Violation fails CI/build; least-privilege ServiceAccounts per controller; no cluster-admin binding |

## Shared resources and isolation rules
- **Shared Kubernetes API/etcd:** all components read/write only their scoped resource verbs; client QPS/burst limits and per-object rate limiting protect shared API server.
- **Shared operator process/namespace:** logical components deployed in same namespace but separated by deployment/container boundaries where practical (admission webhook and manager can run as separate deployments/replicas; audit recorder library/process boundary enforced by interfaces).
- **Shared network:** deny-by-default NetworkPolicy templates where supported; only API server→webhook, metrics scrape, DNS/API egress allowed; TLS everywhere.
- **No shared mutable in-memory state across replicas:** caches per replica; leader election serializes controller work; audit persistence in durable Kubernetes storage.
- **Failure-domain mapping:**
  - Admission webhook failure → fail-closed denial only; cluster workloads unaffected (denied admission is explicit, not data corruption); controllers continue.
  - Controller leader failure → failover to standby replica; existing resources unchanged; events/conditions show NotReady briefly.
  - Audit path failure → blocks admission allow and explicit deletion (fail closed), controllers continue reconcile (read-only/status); critical alert fired.
  - Certificate rotation failure → admission unavailable fail-closed; cert expiry alert; no plaintext fallback.
  - Discovery failure → stale discovery condition/Event; status/reconcile continue.
  - Observability/export failure → bounded buffer/drop; never blocks core control plane.

## Boundary with other units (Contracts)
- **Provided by U1:** Contracts 1–4, 6 (CRD framework schemas + admission webhook registration), Contract 7 (operator status read-only), Contract 28 partial (operator image/CRD/RBAC/webhook manifest refs + license metadata) to U15.
- **Contract correction:** Contract 5 is U5→U6 (SecurityPolicy SPI), not a U1 evaluation call; Contracts 4 and 6 are U1-provided registration/schema contracts. No existing contract in `contract-summary.md` defines a synchronous U1 admission webhook → U5/U6 policy/gate evaluation call.
- **Open contract gap (must resolve before Code Generation):** the admission webhook needs an evaluator call; U1 defines an in-process port interface it owns and the concrete U5/U6 binding/wire contract (owner, endpoint or adapter implementation, auth, payload, error/timeout semantics) must be added by a follow-up contract update before Code Generation. Until then, the evaluator is an explicit open gap, not a claimed existing contract.
- **U1 evaluator port shape (interface-level, owned by U1 port/adapter boundary):**
  - `Evaluate(ctx context.Context, req EvaluationRequest) (EvaluationResult, error)` with `EvaluationRequest{ReviewUid, Operation, Namespace, Name, Object, OldObject, UserInfo, ClusterId, TenantId?}` and `EvaluationResult{Allowed bool, Reason string, PolicyId string, Inputs map[string]string}`.
  - Semantics: implementation must honour `ctx` deadline (bounded inside webhook handler budget below `timeoutSeconds`); any error/timeout/unavailable returns fail-closed deny; caller U1 writes `AuditDecisionRecord` with reason and never returns allow without it. Policy evaluation implementation may be provided by U5; vulnerability gate decision by U6; if any evaluator is remote, its network call uses bounded timeouts/retries within the remaining handler budget.
- **Explicitly out of U1:** U7 central aggregation API (Contracts 16/17/18/29), U8 dashboard, U14 compliance audit record entity; fleet staleness/version skew AC1.6.2–AC1.6.4 handed to `u7-aggregation-api` in traceability.
