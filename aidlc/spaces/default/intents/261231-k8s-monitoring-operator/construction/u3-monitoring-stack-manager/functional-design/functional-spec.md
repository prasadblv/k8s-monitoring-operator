# Functional Design — Functional Specification (u3-monitoring-stack-manager)

## Sources
- [unit-of-work] Units Generation — unit-of-work.md (U3 MonitoringStackManager)
- [unit-of-work-story-map] Units Generation — unit-of-work-story-map.md (US2.1–US2.4)
- [stories] User Stories — stories.md (US2.1–US2.4, AC2.1.1–AC2.4.3)
- [requirements] Requirements Analysis — requirements.md (FR3, FR5.5, FR16.1, NFR6.7)
- [components] Domain Design — components.md (MonitoringStackManager)
- [contract-summary] Contract Design — contract-summary.md (Contracts 2 and 9)

## Stories implemented by this Unit
- **US2.1** Deploy the full OSS monitoring stack by default (AC2.1.1–AC2.1.3)
- **US2.2** Attach to an existing monitoring stack (AC2.2.1–AC2.2.3)
- **US2.3** Provision datasources and dashboards as code (AC2.3.1–AC2.3.3)
- **US2.4** Manage alerting rules per tenant (AC2.4.1–AC2.4.3)

## Derived entity-relationship diagram

```mermaid
erDiagram
    MonitoringStack ||--|| GrafanaComponent : grafana
    MonitoringStack ||--|| PrometheusComponent : prometheus_or_mimir
    MonitoringStack ||--|| LogsComponent : loki
    MonitoringStack ||--|| TempoComponent : tempo
    MonitoringStack ||--o{ Datasource : provisions
    MonitoringStack ||--o{ Dashboard : provisions
    MonitoringStack ||--o{ AlertingRule : declares
    MonitoringStack ||--o{ AlertmanagerConfig : routes
    MonitoringStack ||--o| StackAttachment : attaches
    MonitoringStack ||--o{ ComponentHealth : reports
    MonitoringStack ||--o{ OperatorCondition : conditions
```

## Derived rules summary

| Rule group | Focus | Source ACs |
|---|---|---|
| BR1.1–BR1.3 | Managed default stack deployment, Grafana AGPL boundary, end-to-end pipeline | AC2.1.1–AC2.1.3 |
| BR2.1–BR2.3 | Attach validation, no fallback, attach provisioning/tenant isolation | AC2.2.1–AC2.2.3 |
| BR3.1–BR3.3 | Starter dashboards, catalog drift reconciliation, tenant-scoped drill-down | AC2.3.1–AC2.3.3 |
| BR4.1–BR4.3 | Valid/invalid tenant alert rules, alert firing/routing | AC2.4.1–AC2.4.3 |

## Workflows

### WF-1 — Managed stack deployment (US2.1)
1. User creates namespaced `MonitoringStack` with `spec.mode=managed`; admission/schema defaults grafana/prometheus/loki/tempo enabled=true (BR1.1, Contract 2).
2. Reconciler validates mode/spec, renders separate Kubernetes workloads for Grafana (separate Deployment/Service/ServiceAccount, AGPL), Prometheus or Mimir (selected by `prometheus.backend`, Contract 2 amendment C2-A2), Loki, Tempo, Alertmanager; no component linked into operator binary (BR1.1, BR1.2).
3. Reconciler waits for component readiness, updates `status.phase` Pending→Ready/Degraded/Failed, `status.observedGeneration`, `status.readyReplicas`, `status.endpoints` (grafanaEndpoint, prometheusEndpoint, lokiEndpoint, tempoEndpoint), per-component `componentHealth`, and PascalCase `conditions`; emits Events on transitions (BR1.1).
4. When OTel pipeline configuration is applied (U4), datasources connect to managed endpoints and smoke checks verify metrics, logs, traces stored/queryable end-to-end; condition PipelineConnected=True or Degraded with actionable error (BR1.3).
5. Edge cases: component deployment/image/pod failure → Degraded/Failed condition naming component, no false Ready; missing Grafana licence boundary check fails CI not runtime; data retention per Prometheus.retentionDays min 1.

### WF-2 — Attach to existing stack (US2.2)
1. User creates/updates `MonitoringStack` with `spec.mode=attach` and grafana/prometheus/loki/tempo endpoints + per-component `credentialSecretRef` (SecretReference: name/key in the MonitoringStack namespace) supplied via required Contract 2 amendment **C2-A1** from U1 (`credentialSecretRef` fields on grafana/prometheus/loki/tempo schemas). `prometheus.backend` selects Prometheus or Mimir via required Contract 2 amendment **C2-A2** (default prometheus).
2. Reconciler validates required endpoints/URIs and active components, then probes connectivity/credentials with bounded timeout (no external network assumption in air-gapped, uses cluster endpoints/Secrets). Success => `StackAttachment.connectivityStatus=Connected`, `phase=Ready`, endpoints copied to status; NO managed component Deployments/Services are created (BR2.1).
3. Failure => phase=Failed with actionable secret-free condition (`AttachmentInvalid`/`AttachmentUnreachable`/`AuthenticationFailed`), `StackAttachment.connectivityStatus=Failed`, no fallback managed stack deployment, terminal errors not retried indefinitely (BR2.2).
4. Once attached, dashboard/rule/datasource provisioning targets attached endpoints and enforces tenant isolation; managed cluster-internal endpoints are never substituted (BR2.3).
5. Edge cases: partial endpoint list rejected; changed endpoint re-validated and datasources updated with drift reported; credential Secret missing/rejected gives terminal condition; updates to attach spec must not orphan previously attached components.

### WF-3 — Datasource and dashboard provisioning (US2.3)
1. When stack Ready and U3's own read-only controller-runtime informers/cache observe cluster resources (Nodes, Namespaces, Deployments/StatefulSets/DaemonSets, Pods; U3 does not depend on a U1 discovery contract), provision starter dashboards for `node`, namespaces, workloads, pods/containers, control-plane and observability-pipeline health; mark `Dashboard.starter=true` and driftStatus InSync (BR3.1).
2. A Git-managed declarative catalog (dashboards/datasources) is reconciled idempotently to Grafana: desired vs actual diff sets driftStatus Drifted while applying then InSync, reports drift condition/Event, and creation/update/removal is API-only to Grafana (BR3.2).
3. Tenant-scoped dashboards bind tenant filter/templating variables and tenant-scoped datasource/identity so tenant users see only their data; template variables support drill-down cluster → namespace/tenant → workload/service → pod/container (BR3.3).
4. Edge cases: Grafana unreachable → transient retry with backoff and Degraded condition naming component; invalid catalog entry → terminal condition and previous dashboards unchanged; manual Grafana edit detected as drift and reconciled.

### WF-4 — Alerting rules and Alertmanager (US2.4)
1. Tenant declares `AlertingRule` set and `AlertmanagerConfig` routes/receivers; rules validated for PromQL/rule syntax before apply (BR4.1, BR4.2).
2. Valid rule set applied tenant-namespaced with `validationStatus=Valid`, `appliedRuleHash` updated, Alertmanager config rendered from Secret refs, route labels isolate tenants (BR4.1, BR4.3).
3. Invalid rule set rejected with terminal condition/Event naming error, `validationStatus=Invalid`, previous `appliedRuleHash`/rules unchanged, no endless retry (BR4.2).
4. When condition is met, Prometheus evaluates active rule, alert fires and Alertmanager routes to configured receiver within the evaluation window; routing failures reported in status/metrics without leaking secrets (BR4.3).
5. Edge cases: rule group with multiple rules partially invalid rejects whole group; receiver Secret missing yields terminal condition preserving previous config; alertmanager unreachable reports Degraded and retries transiently.

### WF-5 — Contract 9 status metadata API (shared with U7)
1. `GET /api/v1/monitoring/status` on `monitoring-stack-manager.svc.cluster.local:8443` authenticates bearer/OIDC and authorizes read (403 on failure) and returns `stackStatus`, `stacks` (name, mode, ready, endpoints), `conditions` from MonitoringStack status (BR1.1, Contract 9).
2. Response contains no credentials/secrets; 400/403/404 use shared error schema `{code,message,requestId,details}` (BR1.1, Contract 9).
3. Edge cases: no stacks → empty stacks Ready/Unknown status; multiple stacks status aggregate Degraded if any Failed; unauthorized/unauthenticated rejected fail closed.

## State machines

### SM-1 — MonitoringStack lifecycle
| Current | Event / guard | Next | Action |
|---|---|---|---|
| (none) | valid spec.mode=managed created | Pending | render/deploy separate components; set observedGeneration (BR1.1) |
| (none) | valid spec.mode=attach created | Pending | validate endpoints/credentials without deploying components (BR2.1) |
| Pending (managed) | all components ready | Ready | set endpoints/readyReplicas/health; Ready condition (BR1.1) |
| Pending (managed) | component failure/degraded | Degraded/Failed | report per-component health; Events; retry transient, terminal stops for config errors (BR1.1) |
| Pending (attach) | endpoints/credentials valid | Ready | StackAttachment Connected; no duplicate deployments (BR2.1) |
| Pending (attach) | invalid/unreachable/auth rejected | Failed | terminal actionable condition; no fallback deploy (BR2.2) |
| Ready | pipeline config applied | Ready | verify end-to-end storage/query; PipelineConnected condition (BR1.3) |
| Ready | component lost/drift | Degraded | report health/drift; reconcile idempotently (BR1.1, BR3.2) |
| Failed | spec corrected (valid attach or fixed managed spec) | Pending | clear terminal condition; reconcile anew (BR2.2) |
| Any | spec.mode changed | Pending | reconcile target mode; managed components cleaned only when leaving managed (documented), attach never deploys (BR2.1) |

### SM-2 — Dashboard/Datasource provisioning
| Current | Event / guard | Next | Action |
|---|---|---|---|
| (none) | stack Ready + discovery/catalog available | Pending | render starter/catalog dashboards+datasources (BR3.1, BR3.2) |
| Pending | Grafana API apply succeeds | InSync | set endpoints/datasources, driftStatus InSync (BR3.1) |
| Pending | invalid catalog/item | Failed | terminal condition naming error; previous state unchanged (BR3.2) |
| InSync | Git catalog change or manual drift detected | Drifted | diff reported; apply update/delete (BR3.2) |
| Drifted | reconcile succeeds | InSync | confirm drift resolved; Event (BR3.2) |
| Any | Grafana unreachable | Degraded/Drifted | retry transient with backoff; report condition (BR3.2) |

### SM-3 — AlertingRule lifecycle
| Current | Event / guard | Next | Action |
|---|---|---|---|
| (none) | rule set declared for tenant | Pending | syntax/semantic validate (BR4.1) |
| Pending | validation passes | Valid | apply tenant-namespaced; update appliedRuleHash (BR4.1) |
| Pending | validation fails | Invalid | terminal condition/Event naming error; existing rules unchanged (BR4.2) |
| Valid | rule update valid | Valid | apply updated rule set; update hash; emit change Event (BR4.1) |
| Valid | rule update invalid | Invalid (previous applied) | reject terminal; appliedRuleHash unchanged (BR4.2) |
| Valid | alert condition met | Valid | Prometheus fires; Alertmanager routes to receiver within window (BR4.3) |
| Invalid | rule corrected | Pending | re-validate; apply on success (BR4.2) |

## Cross-unit boundaries
- U1 OperatorCore owns MonitoringStack CRD schema (Contract 2), admission/CRD framework, shared OperatorCondition shape and status API server patterns; U3 consumes Contract 2 and exposes Contract 9 read-only status via `monitoring-stack-manager` service. U3 does not consume a U1 discovery snapshot; it runs its own read-only Kubernetes informers/cache for Nodes/Namespaces/workloads/Pods to drive starter dashboard provisioning. Required Contract 2 amendments (U1 owner): **C2-A1** optional `credentialSecretRef` (SecretReference name/key) on grafana/prometheus/loki/tempo schemas; **C2-A2** optional `prometheus.backend` enum `prometheus|mimir` default `prometheus`. Both must be ratified in Contract Design change control before Code Generation.
- U4 OTelPipeline owns collectors and telemetry forwarding; U3 supplies datasource endpoints; end-to-end pipeline readiness integrates via U4 (asynchronous) and reports condition without owning OTel collector internals.
- U7 AggregationAPI consumes Contract 9 status/endpoint metadata; tenant isolation enforced by U3/U7/U2 scope; no cross-tenant data exposure.
- U2 TenancyManager owns Tenant/namespace scope and RBAC role semantics; U3 uses tenant scope identifiers for dashboards/rules and never provisions a dashboard or alert that bypasses tenant isolation.
- U11/U13 own eBPF/CNI/CSI adapters; U15 owns packaging/offline bundle (Helm/OLM) including Grafana separate deployment images; U14 retains audit records (U3 emits Events/conditions, not audit persistence).
- **AGPL boundary:** Grafana image/chart is deployed by U3 as a separate service/deployment only; operator core binary, Go modules and dashboard build never link/import Grafana/AGPL code (FR16.1, project.md Forbidden).

## Assumptions and open questions
- Registration of Grafana dashboards/datasources uses Grafana HTTP API with credentials from Kubernetes Secret refs; actual Grafana dashboard JSON for starters is delegated to U8 dashboard UI/design or generated as starter manifests by U3 per catalog — see Q4.
- Attach-mode connectivity probes support HTTP(S) endpoint validation + optional authenticated API ping; air-gapped clusters may point at in-cluster endpoints; no external internet assumed. Credentials are SecretReference values resolved from same-namespace Kubernetes Secrets via the Contract 2 amendment C2-A1 fields; Prometheus/Mimir backend selection via C2-A2.
- Alerting uses Prometheus rule files/PrometheusRule CRDs rendered into tenant namespaces and tenant-scoped AlertmanagerConfig routes; exact Alertmanager deployment in managed mode is owned by U3/U4 boundary per Contract 2/3.
- **Contract 9 service port is fixed:** the contracted Kubernetes Service `monitoring-stack-manager.svc.cluster.local:8443` is mandatory and must not change; the pod listener port mapping behind Service port 8443 is an NFR/Infrastructure Design implementation detail only (following U2's dedicated-listener precedent) and must preserve the Contract 9 hostname/port exactly.
