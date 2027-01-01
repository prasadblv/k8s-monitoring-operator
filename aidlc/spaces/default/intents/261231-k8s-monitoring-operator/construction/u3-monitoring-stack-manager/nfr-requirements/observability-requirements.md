# NFR Requirements — Observability (u3-monitoring-stack-manager)

## Sources
- [functional-spec] Functional Design — functional-spec.md (u3-monitoring-stack-manager workflows WF-1..WF-5, state machines SM-1..SM-3)
- [rules] Functional Design — rules.md (BR1.1–BR4.3)
- [requirements] Requirements Analysis — requirements.md (NFR1–NFR12)
- [contract-summary] Contract Design — contract-summary.md (Contracts 2, 9, 3/4/7/8/10/22/26 cross-unit boundaries)

## Requirements
| ID | Requirement | Target / metric / alert | Verification | Source |
|---|---|---|---|---|
| NFR4.1 | Stack self-observability | Metrics: monitoring_stack_reconcile_total{result}, monitoring_stack_reconcile_duration_seconds, monitoring_stack_phase_total{phase}, monitoring_component_ready{component}, monitoring_grafana_provisioning_total{result}, monitoring_catalog_drift{kind}, monitoring_alerting_rules_applied_total{result}, monitoring_attach_validation_total{result}, monitoring_status_api_requests_total{code}, monitoring_status_api_request_duration_seconds; structured logr logs one line per reconcile outcome with stack/namespace/component/outcome; OTel spans for stack reconcile, attach validation, dashboard provisioning, rule apply, status API; Kubernetes Events for transitions/errors | Metrics/event/log tests | NFR4.1 |
| NFR4.2 | Alerting/SLOs | SLIs: stack reconcile success rate, reconcile P95 <=1s, component ready ratio, Grafana provisioning success rate, rule validation/apply success, status API availability >=99.9% (30-day rolling) and error ratio <=0.1%, status API P95 <=200ms / P99 <=500ms; alerts with explicit thresholds/windows: stack reconcile error ratio >5% for 10m; stack phase Failed/Degraded for >5m; component not ready for >5m; Grafana provisioning error ratio >5% over 10m or >10 errors in 5m; catalog drift unresolved >15m; alerting rule validation failures >0 in 10m (warning) or >3 in 1h; attach validation failures >0 in 5m or 2 consecutive failures; status API error ratio >0.1% over 5m or >=3 5xx/401/403 errors in 5m; status API P95 >200ms or P99 >500ms for 5m; status API availability burn below 99.9% 30-day window | PrometheusRule tests; alert rule evaluation tests; status API timing/availability test | NFR4.2, NFR2.1 |
| NFR4.3 | Audit queryability | Stack/alerting rule/drift events and conditions queryable in Kubernetes API/events; U1/U14 audit records reference configuration changes where configured; no secret contents | Event/audit query tests | NFR4.3 |
| NFR2.5 | Health/error metrics | Controller health and error-rate metrics exposed and readiness-aware | Metric/readiness tests | NFR2.5 |

## Logs/Tracing/Dashboards
- JSON logr fields: component, controller, stack, namespace, mode, componentHealth, outcome, errorKind; no secrets/credentials.
- OTel spans for MonitoringStack reconcile, attach validation, Grafana datasource/dashboard provisioning, alerting rule validation/apply; OTLP export if configured.
- Dashboard panels: stacks by phase, components ready, Grafana provisioning/errors, catalog drift, alerting rules valid/invalid/applied, attach failures, reconcile latency/error rate.
