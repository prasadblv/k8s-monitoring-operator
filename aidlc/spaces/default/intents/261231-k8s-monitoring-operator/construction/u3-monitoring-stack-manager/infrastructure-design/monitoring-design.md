# Infrastructure Design — Monitoring Design (u3-monitoring-stack-manager)

## Sources
- [performance-design] NFR Design — performance-design.md (PD-1..PD-5)
- [security-design] NFR Design — security-design.md (SD-1..SD-5)
- [scalability-design] NFR Design — scalability-design.md (SCD-1..SCD-5)
- [reliability-design] NFR Design — reliability-design.md (RD-1..RD-5)
- [observability-design] NFR Design — observability-design.md (OD-1..OD-4)
- [logical-components] NFR Design — logical-components.md
- [components] Domain Design — components.md (MonitoringStackManager)
- [functional-spec] Functional Design — functional-spec.md (WF-1..WF-5)
- [contract-summary] Contract Design — contract-summary.md (Contracts 2, 9, 22, 26)

## Metrics & KPIs

| Metric | Source | Threshold | Why it matters |
|---|---|---|---|
| `monitoring_stack_reconcile_duration_seconds` P95 | U3 controllers | >1s warning (target ≤1s) | Kubernetes-object reconcile SLO (external I/O excluded) |
| `monitoring_stack_reconcile_total{result}` error ratio | U3 controllers | >5% over 10m | Stack controller health |
| `monitoring_stack_phase_total{phase}` | U3 controller | Failed/Degraded >0 for >5m alert | Stack lifecycle health |
| `monitoring_component_ready{component}` | U3 controllers | not ready >0 for >5m alert | Per-component health (Grafana/Prometheus/Mimir/Loki/Tempo/Alertmanager) |
| `monitoring_grafana_provisioning_total{result}` | Grafana Provisioner | error ratio >5%/10m or >10 errors/5m; >0 failure in 5m | Dashboard/datasource provisioning health |
| `monitoring_catalog_drift{kind}` | Grafana Provisioner | unresolved >0 for >15m | Drift detection/reconciliation |
| `monitoring_alerting_rules_applied_total{result}` | Alerting Manager | validation failures >0/10m warning, >3/1h; apply error >0/5m | Tenant rule validation/apply |
| `monitoring_attach_validation_total{result}` | Attach Validator | failures >0/5m or 2 consecutive | Attach mode endpoint/credential validation |
| `monitoring_status_api_requests_total{code}` | Contract 9 API | error ratio >0.1%/5m; >=3 5xx/401/403 in 5m | Status API availability/auth health |
| `monitoring_status_api_request_duration_seconds` P95/P99 | Contract 9 API | P95 >200ms or P99 >500ms for 5m | Status API latency SLO |
| `monitoring_status_api_too_many_stacks_total` | Contract 9 API | increase >0 in 5m warning; any 503 in 1m critical | >200 stacks bound behaviour |
| `monitoring_status_api_availability_ratio` (30d) | Contract 9 API/SLI recording | burn below 99.9%/30d | NFR2.1 availability SLO |
| `monitoring_external_queue_depth{queue}`, `monitoring_external_queue_dropped_total{jobType}` | External I/O executor | queue depth near capacity; dropped >0/5m; 3 consecutive drops → ExternalQueueSaturated event | Queue saturation/fairness |
| `monitoring_workqueue_depth`, `monitoring_workqueue_retries_total` | controller-runtime | depth >100 for 5m; retries spike | Reconcile health/backpressure |
| `monitoring_starter_dashboard_provision_seconds` | Starter cache/provisioner | >60s after Ready+cache sync | Starter dashboard SLO |
| `monitoring_cache_size{kind}`, `monitoring_cache_sync_duration_seconds` | Informers/cache | sync >30s; size above baseline budget | Watch-cache bounding |
| `monitoring_tenant_proxy_requests_total{result}`, `monitoring_tenant_proxy_denied_total{reason}` | TenantQueryProxy | denied >0 sustained; error ratio >1%/5m | Tenant isolation/enforcement health |
| `monitoring_entity_tls_cert_expiry_seconds{kind,component}` | StackCertManager/status listener | <7d warning; expired critical | Certificate expiry (bounded labels only: kind=status|component|proxy, component=status-api|grafana|prometheus|loki|tempo|alertmanager|tenant-proxy; aggregate minimum expiry across stacks; per-stack detail in logs/conditions, no stack/secret-name labels) |

## Alerts

| Alert | Condition | Window | Severity | Routes to |
|---|---|---|---|---|
| MonitoringStackReconcileErrorHigh | reconcile error ratio >5% | 10m | Warning | Platform/monitoring team |
| MonitoringStackReconcileLatencyHigh | reconcile P95 >1s | 10m | Warning | Platform team |
| MonitoringStackFailedOrDegraded | phase Failed/Degraded >0 | 5m | Warning | Tenant admin + platform |
| MonitoringComponentNotReady | `monitoring_component_ready{component}=0` >0 | 5m | Warning | Platform + tenant admin |
| GrafanaProvisioningFailures | provisioning error ratio >5% or >10 errors | 10m / 5m | Warning | Platform team |
| CatalogDriftUnresolved | drift metric unresolved >0 | 15m | Warning | Platform + tenant admin |
| AlertRuleValidationFailures | validation failures >0 (warn) or >3 | 10m / 1h | Warning/Ticket | Tenant admin + platform |
| AttachValidationFailures | failures >0 or 2 consecutive | 5m | Warning | Platform |
| StatusAPIErrorRateHigh | error ratio >0.1% or >=3 5xx/401/403 | 5m | Warning | Platform + consumers |
| StatusAPILatencyHigh | P95 >200ms or P99 >500ms | 5m | Warning | Platform |
| StatusAPIAvailabilityBurn | availability below 99.9% multi-window burn | 30d SLO/5m-1h | Critical | Platform/SRE |
| StatusApiTooManyStacks | too-many-stacks metric >0 (warn) or 503 TooManyStacks observed | 5m / 1m | Warning/Critical | Platform |
| ExternalIOQueueSaturated | dropped metric >0 or queue depth >80% | 5m | Warning | Platform |
| TenantProxyDeniedSpike | denied requests increase above baseline >0 sustained | 5m | Warning/Security | Security Lead + platform |
| TenantIsolationViolation | cross-tenant query/dashboard/rule/route test or runtime violation | immediate | Critical | Security Lead |
| StackTLSExpiring/Expired | `monitoring_entity_tls_cert_expiry_seconds` <7d / expired | 15m | Warning/Critical | Platform |

## SLIs / SLOs

| SLI | SLO target | Measurement window |
|---|---|---|
| Kubernetes-object reconcile success rate | ≥99.5% success, P95 ≤1s (external I/O excluded) | 30-day rolling |
| Contract 9 status API availability | ≥99.9% successful requests; error ratio ≤0.1% | 30-day rolling |
| Contract 9 status API latency | P95 ≤200ms, P99 ≤500ms | 30-day rolling |
| Component readiness | ≥99% stack component-ready time; per-component health reported | 30-day rolling |
| Grafana provisioning success | ≥99% provisioning batches succeed; 0 unresolved drift >15m | 30-day rolling |
| Starter dashboards | provisioned ≤60s after stack Ready + cache sync at baseline ≤20 dashboards | Per stack |
| Tenant isolation | Zero cross-tenant dashboard/rule/route/query access; unscoped/forged proxy requests rejected 100% | Continuous + CI suite |
| Attach validation | valid attachments Ready ≤10s; invalid attachments terminal condition, no fallback deploy | Per attachment |
| Tenant alerting | 100% valid rules applied tenant-namespaced within ≤60s; invalid rejected preserving prior rules; alerts route within Prometheus evaluation window | Per rule/alert |
| Certificate availability | valid TLS certs present ≥99.99%; expiry >7d at all times | Continuous |

## Logs & Tracing
- Structured JSON logr fields: component=monitoring, controller, stack, namespace, mode, componentHealth, service, outcome, errorKind, durationMs; one line per reconcile outcome; no secrets/credentials/tokens.
- OpenTelemetry spans for MonitoringStack reconcile, attach validation, Grafana provisioning, rule validation/apply, TenantQueryProxy query, status API request; OTLP export to configured collector; no outbound in air-gapped unless local collector configured.
- Events PascalCase reasons: StackReady, StackDegraded, StackFailed, ComponentUnavailable, AttachmentValidated, AttachmentInvalid, AttachmentUnreachable, AuthenticationFailed, GrafanaProvisioningFailed, CatalogDrifted, CatalogReconciled, AlertRuleApplied, AlertRuleInvalid, AlertmanagerConfigApplied, AlertmanagerConfigFailed, ExternalQueueSaturated.
- Grafana provisioning status/drift and tenant isolation denial metrics surfaced on dashboard panels: stacks by phase, components ready, provisioning errors, catalog drift, alert rules valid/invalid/applied, attach failures, status API latency/errors, external queue depth/drops, tenant proxy denials, cert expiry.

## Dashboards & traces
- Starter stack observability dashboard provisioned per stack includes all components, reconcile health, status API, proxy denials, cert expiry; tenant-scoped dashboard drill-down stays tenant-scoped via TenantQueryProxy.
