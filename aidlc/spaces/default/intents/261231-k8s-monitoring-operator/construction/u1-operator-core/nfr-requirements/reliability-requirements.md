# NFR Requirements — Reliability (u1-operator-core)

## Sources
- [functional-spec] Functional Design — functional-spec.md (WF-1..WF-8, SM-1..SM-4)
- [rules] Functional Design — rules.md (BR1.1–BR7.3; BR3.1–BR3.4, BR4.1–BR4.4, BR5.1–BR5.3)
- [requirements] Requirements Analysis — requirements.md (NFR2, NFR12)
- [contract-summary] Contract Design — contract-summary.md (Q5 sync retry/circuit breaker/timeout; Contracts 1–4, 6, 7, 28)

## Requirements

| ID | Requirement | Target / behaviour | Verification | Source |
|---|---|---|---|---|
| NFR2.1 | Control-plane monthly availability | ≥ 99.9% monthly availability for U1 operator control plane (reconcile API + admission webhook path) with ≥2 replicas and leader election | Multi-replica kind/k3d test with pod kill during admission traffic; uptime calculation from metrics; no single point of failure | NFR2.1, NFR2.4, Q1 target |
| NFR2.2 | Admission availability during rollout and fail-closed behaviour | At least 2 admission webhook replicas with all replicas actively serving admission requests (no single-active leader election on the admission path); leader election applies only to controller managers; replica restart/rolling upgrade keeps admission available through surviving replicas; webhook registration sets `failurePolicy: Fail`; if no evaluator can complete within the handler deadline, deny (fail closed), never fail open | Rollout/restart chaos test with concurrent admission requests; fault injection for evaluator unavailable/timeout; assert webhook `failurePolicy: Fail`; assert zero allow on failure | NFR2.4, AC1.4.3, project.md Forbidden, BR4.3 |
| NFR2.3 | Retry, backoff, and terminal error handling | Transient API errors (conflict/unavailable) requeue with exponential backoff capped at 5 minutes; terminal validation errors record condition + Event and stop indefinite requeue; errors wrapped with context (`%w`), Kubernetes API errors classified (`NotFound`/`Conflict`/`AlreadyExists`); handlers never panic | Unit tests for error classification/backoff; envtest negative paths; fuzz/race tests `go test -race`; panic recovery tests | AC1.3.2, AC1.3.3, BR3.2, BR3.3 |
| NFR2.4 | Graceful degradation and data-preserving lifecycle | Degraded mode pauses reconciliation while preserving CRDs, policies, dashboards, tenant data; managed uninstall without explicit deletion retains data/audit records; optional capabilities degrade predictably (operator core has no hard dependency on AI/eBPF/CNI adapters); failure of non-core components never blocks operator reconcile except fail-closed admission | Degraded-mode and uninstall tests; dependency-unavailable tests; envtest lifecycle tests | NFR2.3, FR1.7, BR5.1, BR5.2 |
| NFR12.1 | Seamless minor upgrade with preserved resources | Upgrade from previous minor version preserves existing objects, tenant data, policies, dashboards, and audit data without manual migration; documented smoke check passes | kind/k3d upgrade fixture from previous minor version (AC1.4.4); preserved-resource verification; smoke check gate | NFR12.1, NFR12.3, AC1.4.1, BR4.1 |
| NFR12.2 | CRD versioning, conversion, deprecation | CRDs follow documented versioning/conversion/deprecation policy: previous minor served via conversion webhook or documented stored-version strategy; deprecated versions remain served until `deprecationEndsAt`; data never silently dropped | Conversion round-trip tests; served-version schedule tests; upgrade fixture checks; envtest with old-version clients | NFR12.2, FR2.1, FR2.2, BR4.2 |

## Recovery and durability
- **Operator state:** all durable state lives in Kubernetes API objects (CRDs, status, events); operator replicas are stateless except caches, so restart/failover loses no durable state. Leader election ensures single writer for reconciliation.
- **Audit durability:** `AuditDecisionRecord` records are append-only/tamper-evident and retained under operator decision log; write failure on an allow decision causes fail-closed deny (project.md Mandated).
- **Backup/recovery:** etcd/Kubernetes backup is the cluster operator's responsibility; U1 documents recovery steps and preserves data on uninstall unless explicit audited deletion is requested. Upgrade failures stop with a clear condition and retain previous healthy state where possible.
- **Chaos/failure injection:** tests cover pod kill during admission, API server conflict/unavailable, evaluator timeout, audit store write failure, degraded mode toggle, and failed upgrade conversion.
