# NFR Requirements — Performance (u1-operator-core)

## Sources
- [functional-spec] Functional Design — functional-spec.md (u1-operator-core workflows WF-1..WF-8, state machines SM-1..SM-4)
- [rules] Functional Design — rules.md (BR1.1–BR7.3)
- [requirements] Requirements Analysis — requirements.md (NFR1, NFR10, NFR8)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1–4, 6, 7, 28; Q5 timeouts/retry)

## Requirements

| ID | Requirement | Target | Verification | Source |
|---|---|---|---|---|
| NFR1.1 | Steady-state controller reconcile latency for single-object changes at per-operator cluster scale | P95 ≤ 1 second at representative per-cluster fixture (50 nodes, 1,500 pods, 150 namespaces, 750 services) and single-cluster upper-bound fixture (500 nodes, 15,000 pods) | Controller benchmark + envtest timing in CI performance suite; pprof/profile evidence retained | NFR1.5 |
| NFR1.2 | Admission webhook latency for cached image/policy decision lookups | P99 ≤ 500 ms | Load test against webhook with cached fixtures; histogram metric `admission_duration_seconds` | NFR1.4 |
| NFR1.3 | Admission handler deadline and fail-closed audited denial | Webhook registration sets `timeoutSeconds` (default 10s, max 30s) and `failurePolicy: Fail`; the handler enforces a per-request deadline strictly below `timeoutSeconds` (for example `timeoutSeconds − 2s` margin) covering evaluation AND the mandatory `AuditDecisionRecord` write, and returns allow/deny before that deadline. The Q5 5s connect / 30s read / 60s total sync budget applies only to non-admission sync clients or to admission sub-calls bounded inside the remaining handler budget (never 60s on the admission request path). If the deadline expires, Kubernetes failurePolicy Fail denies the request; the handler attempts a fail-closed deny and audit record within the remaining margin; no allow is returned without an audit record | Timeout/failure injection tests: slow evaluator, deadline expiry, audit write delay, assert response arrives before `timeoutSeconds`, denies fail closed, and webhook manifest has `failurePolicy: Fail` | NFR1.4, Contract Q5, BR4.3, project.md Forbidden/Mandated |
| NFR1.4 | Watch-driven discovery freshness | Discovered resources visible within 30 seconds of watch event/resync trigger; full resync default 600 seconds (configurable `fullResyncIntervalSeconds`) | Discovery timing tests + envtest watch event injection; metric `discovery_sync_duration_seconds` | functional BR2.1/BR2.2 |
| NFR10.1 | OSS-first with no mandatory commercial license or cloud-managed service | No required commercial or cloud-managed dependency; all optional integrations add-on only | Architecture/dependency review; license gate in CI; air-gapped install test with no external network | NFR10.1, C-02, C-10 |
| NFR10.2 | Operator control-plane resource budget (idle, per replica) | Operator replicas ≤ 250m CPU / ≤ 512Mi memory idle; admission gate webhook ≤ 100m CPU / ≤ 256Mi per replica; documented overhead per component | Resource measurement in kind/k3d benchmark; container resource requests/limits + `kubectl top`/metrics evidence | NFR10.2 |

## Budget notes
- Admission handler must never perform blocking network I/O on the request path without a bounded timeout; cached lookups are in-memory/local; uncached evaluations run with explicit timeout and fail closed.
- Reconcile loop uses work queues and informer caches; steady-state single-object reconciliation avoids full resyncs and respects watch event coalescing.
- Benchmarks run at baseline scale (NFR1.1) and results are retained as CI artifacts; a regression beyond 10% against the recorded baseline blocks merge per team practices.

## Out of scope for U1 performance
- Telemetry ingestion throughput (50,000 samples/s) and query latency P95 3 s are owned by U4/U7; U1 provides read-only status via Contract 7 (not consuming other units' contracts directly).
- Alerting evaluation ≤ 1 minute is owned by U3/U4 (MonitoringStack/Pipeline).
