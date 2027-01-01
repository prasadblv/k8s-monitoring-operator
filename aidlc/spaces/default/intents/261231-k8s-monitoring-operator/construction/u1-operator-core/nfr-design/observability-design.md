# NFR Design — Observability (u1-operator-core)

## Sources
- [performance-requirements] NFR Requirements — performance-requirements.md (NFR1.1–NFR1.4, NFR10.1–NFR10.2)
- [security-requirements] NFR Requirements — security-requirements.md (NFR3.1–NFR3.7, NFR9.2, NFR9.4, NFR7.4)
- [scalability-requirements] NFR Requirements — scalability-requirements.md (NFR5.1, NFR1.5, NFR1.6)
- [reliability-requirements] NFR Requirements — reliability-requirements.md (NFR2.1–NFR2.4, NFR12.1–NFR12.2)
- [observability-requirements] NFR Requirements — observability-requirements.md (NFR4.1–NFR4.4, NFR2.5)
- [tech-stack-decisions] NFR Requirements — tech-stack-decisions.md (NFR6, NFR8, NFR7.3, NFR10.1)
- [functional-spec] Functional Design — functional-spec.md (WF-2, WF-3, WF-4, WF-5, WF-8; SM-1..SM-4)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1–4, 6, 7, 28)

## Observability architecture

### OD-1 — Metrics design
- **Endpoint:** Prometheus exposition on operator manager and admission webhook; mTLS/TLS-protected or cluster-internal scrape with Service annotations; no secrets in labels.
- **Metric catalogue (U1):**
  - `controller_reconcile_total{controller,result}` counter; `controller_reconcile_duration_seconds` histogram (buckets tuned around 1s P95).
  - `controller_workqueue_depth`, `controller_workqueue_retries_total`, `controller_workqueue_unfinished_work_seconds`.
  - `admission_requests_total{decision,surface}` counter; `admission_duration_seconds` histogram (buckets around 500ms P99); `admission_cache_hits_total/misses_total`, `admission_cache_size`.
  - `audit_decision_writes_total{result}`, `audit_write_duration_seconds`, `audit_tamper_detected_total`.
  - `discovery_sync_duration_seconds`, `discovery_resources_total{kind}`, `discovery_unknown_components`.
  - `upgrade_operations_total{result}`, `upgrade_smoke_check_success`.
  - `operator_ready` gauge, `leader_election_status`, `webhook_tls_cert_expiry_seconds`, `cert_rotation_total`.
  - `http_request_duration_seconds` for any internal HTTP endpoints.
- **Rules:** bounded label cardinality (controller/resource kind/result), no unbounded tenant/namespace/pod labels on metrics; use exemplars/traces for request detail. Each component (manager, webhook, discovery, upgrade, audit) exposes health metric and error-rate metric (NFR2.5).

### OD-2 — Structured logging
- Go `logr` JSON logger to stdout; stable fields: `ts`, `level`, `msg`, `component`, `controller`, `requestId`, `reconcileId`, `namespace`, `name`, `outcome`, `errorKind`, `durationMs`; one line per reconcile outcome and per admission decision (without secrets or raw object bodies).
- Log levels: info for decisions/reconcile outcomes, debug for input diagnostics (off by default), error for failures with wrapped context; no secrets/PII; redaction filter applied before emit.
- Correlation: `requestId` per incoming admission/webhook request and `reconcileId` per reconcile key propagated into logs, Events, audit record IDs, and spans.

### OD-3 — Distributed tracing
- OpenTelemetry Go SDK instrumented at controller-runtime reconcile boundary, admission handler, discovery sync, upgrade operations, and audit append; spans include attributes: clusterId, namespace, resource kind, operation, result, duration; trace context propagated via HTTP headers (W3C tracecontext) where calls leave process; OTLP exporter to configured collector/Tempo.
- Sampling: configurable parent-based/ratio sampler; export failures drop/buffer bounded and never block reconcile/admission; resource attributes service.name=operator-core, service.version, clusterId, deployment.environment labels.
- No spans exported in local/air-gapped mode unless configured local collector endpoint is set.

### OD-4 — Events, conditions, dashboards, alerts, SLIs/SLOs
- **Kubernetes Events:** PascalCase reasons: `Ready`, `Degraded`, `DiscoverySucceeded`, `DiscoveryFailed`, `UpgradeStarted`, `UpgradeCompleted`, `UpgradeFailed`, `DeletionRecorded`, `AuditWriteFailed`, `CertificateRotated`, `CertificateRotationFailed`; messages actionable, secret-free (NFR7.4).
- **Conditions:** `[]metav1.Condition` PascalCase types with observedGeneration on owning resource status; standard Reason codes; reason/message follow what/why/next.
- **SLIs/SLOs:**
  - Availability SLI: webhook success responses + healthy manager sample ratio; SLO ≥99.9% over 30-day rolling window.
  - Latency SLI: reconcile P95 ≤1s; admission P99 ≤500ms cached; SLO tracking via Prometheus rules.
  - Error SLI: admission error/deny ratio, controller reconcile failure ratio; error budget policy documented.
- **Alerts (PrometheusRule templates shipped for U3 integration):**
  - `OperatorDown`/`OperatorNotReady` (readiness 0 for 5m) page.
  - `AdmissionP99LatencyHigh` (P99 >500ms 10m) ticket/page; `AdmissionDeadlineNear` (>80% timeout 5m); `AdmissionErrorOrDenyRateHigh` (>2% over 5m pre-SLO-breach ticket/page, below the SLO breach threshold).
  - `ReconcileP95LatencyHigh` (>1s 10m); `ReconcileErrorRateHigh` (>5% 10m).
  - `AuditWriteFailures` (>0 in 5m) page/critical; `AuditTamperDetected` instant critical.
  - `TLS certificate expiring <7d` warning; `LeaderElectionFlicker` warning; `DiscoveryStale`/`DiscoveryFailed` warning.
- **Dashboards:** U1 provides starter dashboard JSON (Grafana) with panels for controller health, reconcile latency/error rate, admission latency/decisions/cache, discovery freshness, audit writes/tamper, upgrade status, certificate expiry, resource usage vs budget; U3/U8 provision with stack.

### OD-5 — Audit queryability
- `AuditDecisionRecord` includes decisionId, decisionType, actor, timestamp, subject/target, outcome, reason, previousDigest/hash for tamper evidence; queryable via Kubernetes API/status and U1 read-only status projection as applicable; exportable in JSON lines; retention ≥90 days default configurable; tamper-detection metric/alert; U14 can consume/forward separately without U1 inventing a cross-unit contract.

### OD-6 — Failure handling for observability
- Metrics/export failures: drop/buffer bounded; never block reconcile/admission; local health remains; metric `observability_export_failures_total`.
- OTel collector unavailable: trace exporter queues bounded then drops with metric; no backpressure onto admission path.
- Logs: stdout only; log pipeline outage does not block operation; log rate limited for errors where needed.
