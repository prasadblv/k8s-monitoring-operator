# NFR Design — Reliability (u2-tenancy-manager)

## Sources
- [performance-requirements] NFR Requirements — performance-requirements.md
- [security-requirements] NFR Requirements — security-requirements.md
- [scalability-requirements] NFR Requirements — scalability-requirements.md
- [reliability-requirements] NFR Requirements — reliability-requirements.md
- [observability-requirements] NFR Requirements — observability-requirements.md
- [tech-stack-decisions] NFR Requirements — tech-stack-decisions.md
- [functional-spec] Functional Design — functional-spec.md (WF-1..WF-7, SM-1..SM-3)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1, 8, 11, 12, 16, 22, 26)

## Design decisions
### RD-1 — Availability and failover
- Tenancy controllers leverage U1 manager HA: >=2 replicas leader election, stateless failover, informer cache rebuild; U2 CRD state durable in Kubernetes API/etcd; readiness reflects controller sync.
- No single point of failure; liveness/readiness via U1 manager; U2 exposes health conditions; namespace mapping index rebuilt on startup/resync.
### RD-2 — Error handling and idempotency
- Workqueue rate limiter + exponential backoff with jitter cap 5m for transient API errors; terminal validation errors record condition/Event and stop retry; Forbidden/Unauthorized classified/logged no indefinite retry.
- Reconciles idempotent: Tenant/RBAC/quota/NamespaceMapping updates use resourceVersion/optimistic concurrency; repeated events safe; no partial state on validation failure.
### RD-3 — Graceful degradation, retention and recovery
- Suspend stops access/ingestion retains data; delete retains namespaces/workloads/telemetry by default; explicit deletion requires immutable audited decision ref; erasure handoff to U14 Contract 26; failure during deletion sets status Failed and preserves data.
- Quota/rate enforcement backend failure fails closed (rejects/throttles) with condition/event rather than unlimited admission; namespace conflict resolution never loses ownership.
- Upgrade compatibility per U1 CRD conversion policy; U2 CRDs/state preserved; CI upgrade fixture validates Tenant resources preserved.
### RD-4 — Backup/recovery
- Kubernetes/etcd backup responsibility of cluster operator; U2 documents tenant metadata/recovery and retention/reclaim behavior; audit records retained >=90 days by U14/U1 audit store.
