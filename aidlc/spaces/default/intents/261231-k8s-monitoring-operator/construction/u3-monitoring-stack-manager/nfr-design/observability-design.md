# NFR Design — Observability (u3-monitoring-stack-manager)

## Sources
- [functional-spec] Functional Design — functional-spec.md (WF-1..WF-5, SM-1..SM-3)
- [rules] Functional Design — rules.md (BR1.1–BR4.3)
- [performance-requirements] NFR Requirements — performance-requirements.md
- [security-requirements] NFR Requirements — security-requirements.md
- [scalability-requirements] NFR Requirements — scalability-requirements.md
- [reliability-requirements] NFR Requirements — reliability-requirements.md
- [observability-requirements] NFR Requirements — observability-requirements.md
- [tech-stack-decisions] NFR Requirements — tech-stack-decisions.md
- [contract-summary] Contract Design — contract-summary.md (Contracts 2, 9, cross-unit)

## Design decisions
### OD-1 — Metrics
- Prometheus metrics: `monitoring_stack_reconcile_total{controller,result}`, `monitoring_stack_reconcile_duration_seconds{controller}`, `monitoring_stack_phase_total{phase}`, `monitoring_component_ready{component}`, `monitoring_grafana_provisioning_total{result}`, `monitoring_catalog_drift{kind}`, `monitoring_alerting_rules_applied_total{result}`, `monitoring_attach_validation_total{result}`, `monitoring_status_api_requests_total{code}`, `monitoring_status_api_request_duration_seconds`, `monitoring_status_api_too_many_stacks_total`, `monitoring_worker_queue_depth{queue}`, `monitoring_external_queue_dropped_total{jobType}`, `monitoring_external_queue_depth{queue}`; bounded labels (no stack/tenant IDs high-cardinality except bounded per-component labels).
### OD-2 — Logging/tracing/events
- Structured JSON logr fields component=monitoring, controller, stack, namespace, mode, componentHealth, outcome, errorKind, durationMs; one line per reconcile outcome; no secrets/credentials.
- OTel spans for MonitoringStack reconcile, attach validation, Grafana provisioning, rule validation/apply, status API request; OTLP export if configured; trace context propagated to stub HTTP clients where possible.
- Events PascalCase reasons: StackReady, StackDegraded, StackFailed, ComponentUnavailable, AttachmentValidated, AttachmentInvalid, AttachmentUnreachable, AuthenticationFailed, GrafanaProvisioningFailed, CatalogDrifted, CatalogReconciled, AlertRuleApplied, AlertRuleInvalid, AlertmanagerConfigApplied, AlertmanagerConfigFailed, ExternalQueueSaturated.
### OD-3 — Alerts/SLIs/SLOs
- SLIs: reconcile success rate, reconcile P95 <=1s, component ready ratio, provisioning success rate, rule validation/apply success, status API availability >=99.9%, status API error ratio <=0.1%, status API P95 <=200ms/P99 <=500ms, starter dashboard provisioning time.
- Alerts with explicit thresholds/windows from NFR4.2: stack reconcile error ratio >5%/10m; stack Failed/Degraded >5m; component not ready >5m; Grafana provisioning error ratio >5%/10m or >10 errors/5m; catalog drift unresolved >15m; rule validation failures >0/10m (warn) or >3/1h; attach validation failures >0/5m or 2 consecutive; status API error ratio >0.1%/5m or >=3 5xx/401/403 in 5m; status API P95 >200ms or P99 >500ms for 5m; status API availability burn below 99.9%/30d; StatusApiTooManyStacks `monitoring_status_api_too_many_stacks_total` increase >0 in 5m (Warning, page platform) or any 503 TooManyStacks response in 1m (Critical).
- Dashboard panels: stacks by phase, components ready, provisioning/drift, alerting rule status, attach failures, status API latency/errors, reconcile latency/errors, cache sizes.
### OD-4 — Audit queryability
- Stack/rules/drift/attach changes emit Events/conditions and audit hook references to U1/U14 immutable stores; status exposes observedGeneration/conditions; no secret content.
## Verification
- Metric registration/label tests; log redaction tests; event assertions; PrometheusRule unit tests; status API benchmark/latency tests.
