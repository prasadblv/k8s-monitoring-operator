# NFR Design — Reliability (u1-operator-core)

## Sources
- [performance-requirements] NFR Requirements — performance-requirements.md (NFR1.1–NFR1.4, NFR10.1–NFR10.2)
- [security-requirements] NFR Requirements — security-requirements.md (NFR3.1–NFR3.7, NFR9.2, NFR9.4, NFR7.4)
- [scalability-requirements] NFR Requirements — scalability-requirements.md (NFR5.1, NFR1.5, NFR1.6)
- [reliability-requirements] NFR Requirements — reliability-requirements.md (NFR2.1–NFR2.4, NFR12.1–NFR12.2)
- [observability-requirements] NFR Requirements — observability-requirements.md (NFR4.1–NFR4.4, NFR2.5)
- [tech-stack-decisions] NFR Requirements — tech-stack-decisions.md (NFR6, NFR8, NFR7.3, NFR10.1)
- [functional-spec] Functional Design — functional-spec.md (WF-1..WF-8, SM-1..SM-4)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1–4, 6, 7, 28; Q5 failure handling)

## Reliability design

### RD-1 — Control-plane availability and failover
- **Target:** ≥99.9% monthly availability for operator control plane and admission path.
- **Replication:** controller managers run ≥2 replicas with leader election (lease-based, leader-elect resource in operator namespace) ensuring single active writer and fast failover on leader loss; admission webhook runs ≥2 replicas all actively serving; Kubernetes Service load balances; PodDisruptionBudget (minAvailable 1 for admission; 1 for controllers) and anti-affinity where possible; rolling update maxUnavailable 0/1 tuned to preserve availability.
- **Health probes:** liveness `/healthz`, readiness `/readyz` reflect manager/controller cache sync, webhook TLS cert readiness and audit writer health; unready replicas are removed from Service endpoints.
- **Statelessness:** durable state in etcd/Kubernetes objects; restart loses only caches; informer resync restores state; no local disk state required.

### RD-2 — Retry, backoff, and error classification
- **Controller errors:** transient API errors (conflict, timeout, unavailable) handled by controller-runtime workqueue with rate limiter (token bucket) + per-object exponential backoff with jitter capped at 5 minutes; conflict conflicts re-read and retry; terminal validation/forbidden errors record `status.conditions` (PascalCase) + Event, stop indefinite requeue (Forbidden classified as authorization error, BR7.3); no panics (recovered as error).
- **Admission evaluation:** per-request deadline inside webhook `timeoutSeconds` (PD-2); evaluator calls bounded with explicit timeout; if unavailable/timeout/error → fail closed deny + audit record; `failurePolicy: Fail` ensures API server denial if webhook doesn't respond. No retry loops on admission request path; async scans may retry out-of-band with own backoff.
- **External sync calls (if any):** explicit connect/read/total timeouts per Contract Q5, retry with exponential backoff and jitter bounded, circuit-breaker-like fail-fast after consecutive errors where applicable; never block admission beyond deadline.
- **Idempotency:** reconciles and admission handlers idempotent; status updates use optimistic concurrency/resourceVersion; duplicate events safe; audit records deduplicated by decision id/request UID where retried.

### RD-3 — Graceful degradation and blast-radius isolation
- **Failure domains:** admission webhook failure does not crash controllers/discovery; audit writer failure blocks allow decisions fail-closed (critical path) while controllers can still report degraded condition; metrics/OTel exporter failure must not block reconcile/admission (async export + bounded buffers/drop); discovery failure degrades snapshot with condition, does not stop reconciliation/upgrade; certificate rotation failure warns and fails closed for admission rather than serving expired/invalid certs.
- **Degraded mode:** `OperatorConfig.mode=degraded` pauses reconciliation, preserves data, records condition; `mode=uninstall` retains data/audit unless explicit audited deletion; optional dependencies (AI/eBPF/CNI/CSI) are not required by operator core and their absence is reported without platform failure.
- **Leader failover:** lease duration/renew deadline tuned (e.g., 15s lease, 10s renew, 2s retry) so standby assumes leadership within bounded time; watchers/controllers rebuild caches on leader start; admission replicas unaffected by leader election.

### RD-4 — Upgrade, backup, and recovery
- **Upgrade path:** CRD conversion webhook/stored-version strategy with old served versions until `deprecationEndsAt`; upgrade validation + preserved-resource verification + documented post-upgrade smoke check; failure records condition and leaves previous healthy state intact where possible; CI kind upgrade fixture from previous minor version (NFR12.1/NFR12.2/NFR12.3).
- **Backup/recovery:** cluster etcd/Kubernetes backup is deployment responsibility; U1 documents recovery steps and preserves data on uninstall; audit records append-only/tamper-evident with retention ≥90 days; no manual migration required for minor upgrades.
- **Failure injection/chaos tests:** pod kill during admission, leader kill, API server conflict/unavailable, evaluator timeout, audit store write delay/failure, certificate rotation failure, degraded mode toggle, failed upgrade conversion; verify fail-closed, availability, and recovery.

### RD-5 — Audit durability and integrity
- `AuditDecisionRecord` persistence uses **per-replica append-only hash-chain segments**: each active admission/controller replica appends to its own segment identified by a stable `replicaId` with a monotonically increasing `segmentSequence`; each entry hashes the previous entry in that segment (canonical fields + previous digest). This avoids a contended global chain head across multiple active admission replicas and keeps writes local within the per-request handler budget (PD-2).
- A leader-elected **anchor controller** (part of the operator manager leader) periodically (for example every 30s or on rotation) seals each segment head into a signed anchor record referencing `(replicaId, segmentSequence, headDigest)`, forming an auditable global ordering across segments; anchors are also append-only. Verification validates each segment hash chain and cross-checks all anchors; tamper evidence covers missing/reordered anchors and broken segment links.
- **Contention and failure behaviour:** local segment append is synchronous before returning allow/delete decision; if the local audit write cannot complete within the handler budget, allow/deletion fails closed with a deny and an explicit `AuditWriteFailed` condition/Event (no allow without recorded auditable reason). Anchor sealing is asynchronous relative to admission requests: an anchor lag does not block admission, but `audit_anchor_lag_seconds` and `audit_anchor_failures_total` are exported and alerted; a stale anchor never permits an unaudited allow.
- Retention configurable ≥90 days; exportable with segment + anchor evidence; tamper-detection test covers segment fork/break and missing anchors.
