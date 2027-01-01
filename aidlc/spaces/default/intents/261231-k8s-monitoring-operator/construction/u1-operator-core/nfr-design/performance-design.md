# NFR Design — Performance (u1-operator-core)

## Sources
- [performance-requirements] NFR Requirements — performance-requirements.md (NFR1.1–NFR1.4, NFR10.1–NFR10.2)
- [security-requirements] NFR Requirements — security-requirements.md (NFR3.1–NFR3.7)
- [scalability-requirements] NFR Requirements — scalability-requirements.md (NFR5.1, NFR1.5, NFR1.6)
- [reliability-requirements] NFR Requirements — reliability-requirements.md (NFR2.1–NFR2.4, NFR12.1–NFR12.2)
- [observability-requirements] NFR Requirements — observability-requirements.md (NFR4.1–NFR4.4, NFR2.5)
- [tech-stack-decisions] NFR Requirements — tech-stack-decisions.md (NFR6, NFR8, NFR7.3, NFR10.1)
- [functional-spec] Functional Design — functional-spec.md (WF-1..WF-8, SM-1..SM-4)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1–4, 6, 7, 28; Q5 timeouts/retry)

## Design decisions

### PD-1 — Controller workqueue and informer cache performance
- Use controller-runtime shared informers per watched resource kind and a rate-limited workqueue per controller; deduplicate events per object key (latest wins) and process single-object changes in memory without full list/resync.
- Token-bucket rate limiter per controller (default 10 qps/burst 100, configurable) plus per-object exponential backoff (5ms → cap 5 min) with jitter; prevents hot loops while keeping steady-state reconcile P95 ≤ 1s at both the representative per-operator fixture (50 nodes/1,500 pods) and the single-cluster upper-bound fixture (500 nodes/15,000 pods).
- Informer caches are scoped per cluster (one operator per cluster); no cross-cluster cache or watch.
- Discovery updates from shared informer events within the 30-second discovery window; full resync every `fullResyncIntervalSeconds` (default 600s) using cached lists.

### PD-2 — Admission webhook latency budget
- Per-request handler budget is derived strictly below webhook `timeoutSeconds` (default 10s, max 30s): `handlerBudget = timeoutSeconds - 2s margin`; budget covers evaluation (through U1's evaluator port - the concrete U5/U6 wire contract is an open contract gap recorded in logical-components.md) + mandatory `AuditDecisionRecord` local segment append before response.
- Cached image/policy/deployment decisions served from a bounded in-memory LRU cache keyed by image digest/policy version + tenant scope, TTL-bounded, invalidated on DB/policy version change; target P99 ≤ 500 ms for cached lookups.
- Uncached evaluation runs with explicit per-call sub-deadline inside the remaining handler budget; Q5 5s/30s/60s sync budget applies only to non-admission sync clients or sub-calls bounded inside the handler budget. On deadline expiry the handler denies fail closed and writes the audit record if within margin; Kubernetes `failurePolicy: Fail` denies if the webhook does not answer.
- No blocking network I/O on the request path without a bounded timeout; no synchronous upstream scan on the request path if uncached — scan runs asynchronously/out-of-band or fails closed within the budget (NFR1.4).

### PD-3 — Resource budgets and pooling
- Operator replicas: ≤250m CPU / ≤512Mi memory idle per replica; admission webhook ≤100m CPU / ≤256Mi per replica; documented in requests/limits and validated in benchmark fixtures.
- HTTP clients for Kubernetes API/external calls reuse shared transports with connection pooling, keep-alive, bounded max idle connections; no per-request client allocation.
- Watch/informer clients use HTTP/2 multiplexing via controller-runtime manager; caches reused across controllers/reconciles.
- No unbounded in-memory maps: every cache has max entries + TTL + eviction; queue depth and cache size exposed as metrics.

### PD-4 — Upgrade/status/dynamic work
- Status updates use patch/optimistic concurrency and status subresource where supported to reduce write conflicts; only write when spec/status generation or meaningful fields change.
- Upgrade conversion/validation is streaming and idempotent; no full in-memory load of all CRs beyond paged lists.
- Dynamic client/CRD discovery is cached and refreshed on CRD watch events, not per reconcile.

## Benchmarks and verification
- Benchmark suite runs with `go test -bench`/envtest timing at per-operator fixture (50 nodes/1,500 pods/150 namespaces/750 services) and single-cluster upper bound (500 nodes/15,000 pods); both fixtures must meet reconcile P95 ≤ 1s; benchmark outputs and pprof profiles retained as CI artifacts.
- Admission load test measures P99 cached lookup ≤500ms and verifies deadline enforcement with slow evaluator/audit store; failure injection asserts response before timeout and fail-closed deny.
- Memory/reconcile metrics compared to baseline; regression beyond 10% blocks merge.
