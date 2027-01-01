# NFR Requirements — Observability (u1-operator-core)

## Sources
- [functional-spec] Functional Design — functional-spec.md (WF-2, WF-3, WF-4, WF-5, WF-8; SM-1..SM-4)
- [rules] Functional Design — rules.md (BR2.1–BR2.3, BR3.1–BR3.4, BR4.1–BR4.4, BR5.1–BR5.3, BR7.1–BR7.3)
- [requirements] Requirements Analysis — requirements.md (NFR4, NFR2.5, NFR3.7, NFR7.4)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1–4, 6, 7, 28; Q5 failure handling)

## Confirmed baseline (Q4 = A)
Full baseline: Prometheus metrics endpoint, `/healthz` and `/readyz`, structured `logr` logs (one line per reconcile outcome), OpenTelemetry traces to the configured collector/Tempo, Kubernetes Events for notable transitions, SLIs/SLOs for reconcile latency, admission latency, error rate and readiness, and alerting on SLO threats.

## Requirements

| ID | Requirement | Target / metric / alert | Verification | Source |
|---|---|---|---|---|
| NFR4.1 | Platform self-observability for OperatorCore | Metrics endpoint exposing `controller_reconcile_total{controller,result}`, `controller_reconcile_duration_seconds` histogram, `admission_requests_total{decision}`, `admission_duration_seconds` histogram, `operator_ready`, `leader_election_status`, `discovery_sync_duration_seconds`; `/healthz` and `/readyz` probes; structured `logr` JSON logs with one line per reconcile outcome and request IDs; OpenTelemetry traces for reconcile/admission spans exported to configured collector/Tempo; Kubernetes Events for notable transitions | Metrics scrape test; health probe test; log schema check; trace span test; envtest event assertions | NFR4.1, NFR2.5, FR1.3 |
| NFR4.2 | Alerting, SLOs, and detection/repair support | SLIs: reconcile success rate, reconcile P95 latency, admission P99 latency, admission error/deny rate, readiness. Provisional SLOs: availability ≥99.9% monthly; reconcile P95 ≤1s; admission P99 ≤500ms cached; error budget policy documented. Alerts fire before SLO breach (e.g., readiness down 5m, admission error rate >2% for 5m, reconcile P95 >1s for 10m). Dashboard and events expose enough context for operators to diagnose without log spelunking | Prometheus rule unit tests; alert firing simulation; dashboard JSON validation; runbook links | NFR4.2, NFR3.7, NFR7.4 |
| NFR4.3 | Audit observability, immutability, and queryability | Every admission allow/deny and lifecycle decision (degraded/uninstall/upgrade) records an immutable `AuditDecisionRecord` with actor, timestamp, action/target, outcome, reason; queryable via Kubernetes API/status and exportable; tamper-evident; retention ≥90 days default | Audit record schema tests; tamper detection test; query/export test; retention configuration test | NFR4.3, NFR3.7, NFR9.2, BR4.3, BR5.3 |
| NFR2.5 | Every U1 component health and error-rate metrics | Operator, admission webhook, discovery controller, upgrade controller each expose at least one health metric and one error-rate metric; self-monitoring dashboards/alerts cover them | Metrics naming/label tests; scrape assertions in k3d; alert rule presence test | NFR2.5 |
| NFR4.4 | Actionable, secret-free errors in observability surfaces | Condition messages, Events, logs, and API errors state what failed, why, and what to do next; no tokens/credentials/passwords in any surface | Log/condition/Event redaction tests; secret-scan CI check | NFR7.4, BR3.4, FR15.5 |

## Observability standards
- **Structured logging (`logr`):** JSON format; stable fields `component`, `controller`, `requestId`, `reconcileId`, `namespace`, `name`, `outcome`, `errorKind`; never include secret values or full object specs/annotations containing credentials.
- **Metrics:** Prometheus exposition; namespaced `operator_`/`controller_` prefixes; labels bounded (no unbounded tenant/name labels on high-cardinality metrics; use counters + exemplars/traces for request-level inspection).
- **Tracing:** OpenTelemetry spans for reconcile, admission evaluation, upgrade conversion, discovery sync; trace context propagated; sampling follows configured OTel export; if collector/Tempo unavailable, telemetry buffers/drops per OTel policy without impacting admission correctness.
- **Events:** Kubernetes Events with PascalCase reasons for notable transitions (`Ready`, `Degraded`, `UpgradeStarted`, `UpgradeCompleted`, `UpgradeFailed`, `DeletionRecorded`, `DiscoveryFailed`) and human-readable secret-free messages.
- **Alerts:** shipped as PrometheusRule/Grafana alerting artifacts once stack is present (U3 integration); U1 exposes metrics and documented rule templates.
- **Dashboards:** starter operator health dashboard templates following the same metrics; U3/U8 provision dashboards; U1 provides panel JSON/metric contract.
