# NFR Requirements — Observability (u2-tenancy-manager)

## Sources
- [functional-spec] Functional Design — functional-spec.md (u2-tenancy-manager workflows WF-1..WF-7, state machines SM-1..SM-3)
- [rules] Functional Design — rules.md (BR1.1–BR8.3)
- [requirements] Requirements Analysis — requirements.md (NFR1–NFR12)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1, 8, 11, 12, 16, 22, 26)

## Requirements
| ID | Requirement | Target / metric / alert | Verification | Source |
|---|---|---|---|---|
| NFR4.1 | Tenancy self-observability | Metrics: tenant reconcile count/duration by result, tenant count/phase, namespace mapping counts/conflicts, RBAC binding sync status, quota/rate-limit breaches (Throttled/Exceeded), deletion status counts; structured logr logs one line per reconcile outcome; OTel traces for tenant/RBAC mapping operations; Kubernetes Events for conflicts/quota breaches/deletion | Metrics/handler tests; event assertions; log redaction tests | NFR4.1 |
| NFR2.5 | Health/error metrics | Tenant controller health and error-rate metrics exposed; readiness excludes failed controller (shared with U1 manager) | Metric name/scrape tests; readiness envtest | NFR2.5 |
| NFR4.2 | Alerting/SLOs | SLIs: Tenant/RBAC reconcile success rate, P95 reconcile latency ≤1s, quota/rate-limit breach visibility, conflict events; alerts for reconcile errors >5%/10m, namespace conflict spikes, quota violations, deletion failures | PrometheusRule tests; evals | NFR4.2 |
| NFR4.3 | Audit queryability | Deletion/RBAC change audit records queryable/exportable via U1/U14 audit stores; status exposes decision references | Audit query/export tests | NFR4.3 |

## Logs/Tracing/Dashboards
- JSON logr fields: component, controller, tenant, namespace, mappingType, outcome, errorKind; no secrets/PII.
- OTel spans for tenant reconcile, namespace mapping/conflict check, RBAC binding sync, quota reconcile; OTLP to collector if configured.
- Dashboard panels: tenants by phase, conflicts, quota/rate breaches, RBAC sync failures, deletion requests/status, reconcile latency/errors.
