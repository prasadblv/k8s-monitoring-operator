# Functional Design — Business Rules (u3-monitoring-stack-manager)

## Sources
- [unit-of-work] Units Generation — unit-of-work.md (U3 MonitoringStackManager)
- [unit-of-work-story-map] Units Generation — unit-of-work-story-map.md (US2.1–US2.4)
- [stories] User Stories — stories.md (AC2.1.1–AC2.4.3)
- [requirements] Requirements Analysis — requirements.md (FR3, FR16.1, NFR6.7)
- [components] Domain Design — components.md (MonitoringStackManager)
- [contract-summary] Contract Design — contract-summary.md (Contracts 2 and 9)

## Source of truth

```yaml
rules:
  - id: BR1.1
    statement: Creating a MonitoringStack in managed mode deploys Prometheus or Mimir, Loki, Tempo, and Grafana as separate deployments and reports each component's health.
    category: calculation
    applies_to: [MonitoringStack, GrafanaComponent, PrometheusComponent, LogsComponent, TempoComponent, ComponentHealth]
    trigger: "fresh install / MonitoringStack spec.mode=managed created or updated"
    logic: "IF MonitoringStack.mode=managed THEN reconcile separate Deployment/Service workloads for Grafana, Prometheus or Mimir (selected by prometheus.backend, requiring Contract 2 amendment C2-A2), Loki, Tempo; set status.endpoints and status.readyReplicas; update ComponentHealth entries and Ready condition; report phase=Pending until components ready then Ready or Degraded/Failed with per-component health."
    violation: "Missing component deployment, Grafana not separate, or unreported component health fails CONTRACT and e2e tests."
    source: "AC2.1.1, FR3.1, Contract 2"

  - id: BR1.2
    statement: Grafana is AGPL-licensed and always runs as a separate service/deployment; it is never linked into the operator binary.
    category: constraint
    applies_to: [MonitoringStack, GrafanaComponent]
    trigger: "managed stack render/deployment/build/CI"
    logic: "IF managed stack deploys Grafana THEN deploy as its own Deployment/Service with its own ServiceAccount and interact only over HTTP API; operator core binary, Go modules and dashboard build must not import or link any Grafana/AGPL package."
    violation: "Import/archive/binary/license scan detects AGPL code linked into operator binary or Grafana deployed in-process; CI blocks merge."
    source: "AC2.1.2, FR16.1, project.md Forbidden"

  - id: BR1.3
    statement: With the default stack running and a pipeline configuration applied, metrics, logs, and traces are stored and queryable end to end.
    category: calculation
    applies_to: [MonitoringStack, Datasource, Dashboard]
    trigger: "default managed stack Ready and pipeline configuration applied"
    logic: "IF stack phase=Ready AND OTelPipeline/U4 pipeline configuration is applied THEN Grafana datasources resolve to Prometheus/Mimir, Loki, Tempo endpoints; smoke/query checks confirm metrics, logs, traces are stored and queryable; report condition PipelineConnected=True; on failure report Degraded with actionable condition."
    violation: "End-to-end metric/log/trace query test fails or datasource endpoints missing; stack not reported Ready."
    source: "AC2.1.3, FR3.1, Contract 2"

  - id: BR2.1
    statement: Attach mode validates connectivity to existing Grafana/Prometheus/Loki/Tempo endpoints and marks attachment Ready without deploying duplicate stack components.
    category: calculation
    applies_to: [MonitoringStack, StackAttachment]
    trigger: "MonitoringStack spec.mode=attach created or updated"
    logic: "IF mode=attach AND grafana/prometheus/loki/tempo endpoints present THEN validate endpoint URI format, connectivity and referenced credentials (SecretReference credentialSecretRef per component via Contract 2 amendment C2-A1, resolved from same-namespace Kubernetes Secret) with bounded timeout; on success set StackAttachment.connectivityStatus=Connected, phase=Ready and deploy no duplicate stack Deployments/Services."
    violation: "Duplicate component deployment occurs in attach mode or attachment reported Ready without connectivity/credential validation."
    source: "AC2.2.1, FR3.2, Contract 2"

  - id: BR2.2
    statement: Invalid attach endpoints or rejected credentials produce a clear terminal condition with an actionable error and never deploy a fallback stack.
    category: validation
    applies_to: [MonitoringStack, StackAttachment]
    trigger: "attach validation fails (invalid URI, unreachable endpoint, rejected credentials, missing required endpoint)"
    logic: "IF any required attach endpoint is missing/invalid/unreachable or credential is rejected THEN set phase=Failed with PascalCase condition (e.g. AttachmentInvalid/AttachmentUnreachable/AuthenticationFailed) carrying actionable secret-free error; mark StackAttachment Failed; do not deploy any fallback managed components and do not retry indefinitely."
    violation: "Fallback stack is deployed, error is vague/contains secrets, or endless retry loop; tests fail."
    source: "AC2.2.2, FR3.2, Contract 2"

  - id: BR2.3
    statement: In attach mode, tenant dashboards and rules are provisioned against the attached stack's datasources and respect tenant isolation.
    category: constraint
    applies_to: [MonitoringStack, Datasource, Dashboard, AlertingRule, StackAttachment]
    trigger: "attach mode active and dashboard/rule provisioning runs"
    logic: "IF mode=attach and provisioning tenant dashboards/datasources/rules THEN target the attached endpoints/datasources only; reject/skip any template pointing at managed cluster-internal endpoints; enforce tenant scoping so tenant A queries/rules only reach tenant A data; report drift/errors with actionable conditions."
    violation: "Provisioned dashboard/rule points at wrong datasource or leaks cross-tenant data; tenant-isolation test fails."
    source: "AC2.2.3, FR3.2, FR5.5"

  - id: BR3.1
    statement: When U3 observes cluster resources and the stack is Ready, starter dashboards for nodes, namespaces, workloads, pods/containers, control-plane, and observability-pipeline health are provisioned and usable.
    category: calculation
    applies_to: [MonitoringStack, Dashboard]
    trigger: "MonitoringStack phase=Ready and U3-owned Kubernetes informer cache observes at least one Node plus cluster namespaces/workloads/pods"
    logic: "IF stack Ready AND U3's own controller-runtime informers/read-only Kubernetes client observe cluster resources (Nodes, Namespaces, Deployments/StatefulSets/DaemonSets, Pods; no U1-to-U3 discovery contract required) THEN provision starter dashboards for hierarchy levels node/cluster/namespace/workload/service/pod/container/control-plane/pipeline-health into Grafana via API; mark Dashboard.starter=true, driftStatus=InSync; surface provisioning errors in condition; retry transient idempotently."
    violation: "Starter dashboards missing/unusable for observed cluster resources or not reported in status; test fails."
    source: "AC2.3.1, FR3.3"

  - id: BR3.2
    statement: A declarative dashboard/datasource catalog managed in Git is reconciled to Grafana on change with drift reported.
    category: calculation
    applies_to: [MonitoringStack, Dashboard, Datasource]
    trigger: "declarative catalog change (Git/ConfigMap/spec) or periodic drift check"
    logic: "IF desired catalog differs from provisioned Grafana state THEN reconcile create/update/delete to match catalog, set driftStatus Drifted while diff exists then InSync after apply, and report condition/Event on drift/apply failure; catalog source remains declarative Git."
    violation: "Catalog change not reflected in Grafana, drift not reported, or manual Grafana edits not detected/corrected."
    source: "AC2.3.2, FR3.3, FR3.5"

  - id: BR3.3
    statement: A tenant-scoped dashboard shows only that tenant's data and supports the cluster → namespace/tenant → workload/service → pod/container hierarchy drill-down.
    category: constraint
    applies_to: [MonitoringStack, Dashboard, Datasource]
    trigger: "tenant user opens tenant-scoped dashboard or drills down"
    logic: "IF dashboard.tenantId is set THEN queries/templating variables are bound to tenant scope filter, Grafana datasource selection uses tenant-scoped datasource or proxy enforcing tenant identity, and UI exposes drill-down through cluster/namespace/workload/service/pod/container hierarchy; cross-tenant data/missing drill-down blocked."
    violation: "Tenant-scoped dashboard displays another tenant's series or lacks hierarchy drill-down; tenant-isolation dashboard test fails."
    source: "AC2.3.3, FR3.3, FR5.5"

  - id: BR4.1
    statement: A valid alerting rule set declared for a tenant is syntax-validated and applied namespaced to that tenant.
    category: calculation
    applies_to: [AlertingRule, MonitoringStack]
    trigger: "valid alerting rule set declared for a tenant"
    logic: "IF AlertingRule spec for tenant has valid PromQL/rule syntax (promtool/rule parser) THEN render per-tenant namespaced PrometheusRule/config targeting tenant scope and apply to stack; set validationStatus=Valid, appliedRuleHash and Ready condition; isolate from other tenants' rules."
    violation: "Invalid syntax applied, rules not tenant-namespaced, or valid rules not applied; test fails."
    source: "AC2.4.1, FR3.4, Contract 2"

  - id: BR4.2
    statement: An invalid alerting rule is rejected with a terminal condition naming the error, and existing rules remain unmodified.
    category: validation
    applies_to: [AlertingRule, MonitoringStack]
    trigger: "invalid alerting rule applied"
    logic: "IF rule validation fails THEN set validationStatus=Invalid with validationError naming the syntax/semantic error in condition/Event (no secret content), keep previously applied rule set untouched (appliedRuleHash unchanged), and do not requeue indefinitely for terminal validation errors."
    violation: "Invalid rules replace active rules, error unnamed/contains secrets, or endless retry; test fails."
    source: "AC2.4.2, FR3.4, BR4.1"

  - id: BR4.3
    statement: Active alerting rules fire when their condition is met and route to the configured receiver within the alert-evaluation window via Alertmanager.
    category: calculation
    applies_to: [AlertingRule, AlertmanagerConfig, MonitoringStack]
    trigger: "alert rule condition met while rule active"
    logic: "IF Prometheus evaluates active rule condition true THEN alert fires and Alertmanager routes notification through AlertmanagerConfig route/receivers to configured destination; route matching remains tenant-scoped and credentials come from Secret refs; successful routing reported in status/conditions/metrics."
    violation: "Alert does not fire/route within evaluation window or leaks across tenants; alerting test fails."
    source: "AC2.4.3, FR3.4"

```

## Rules summary

| Rule | Category | Statement | Source |
|---|---|---|---|
| BR1.1 | calculation | Managed mode deploys Prometheus/Mimir, Loki, Tempo, Grafana as separate deployments with health reported | AC2.1.1 |
| BR1.2 | constraint | Grafana separate AGPL service; never linked into operator binary | AC2.1.2 |
| BR1.3 | calculation | Default stack + pipeline config stores/query metrics, logs, traces end to end | AC2.1.3 |
| BR2.1 | calculation | Attach mode validates endpoints/credentials and reaches Ready without duplicate stack deployments | AC2.2.1 |
| BR2.2 | validation | Invalid attach config -> clear terminal condition, no fallback stack | AC2.2.2 |
| BR2.3 | constraint | Attach provisions tenant dashboards/rules targeting attached datasources with tenant isolation | AC2.2.3 |
| BR3.1 | calculation | Starter dashboards provisioned for discovered resource hierarchy/pipeline health | AC2.3.1 |
| BR3.2 | calculation | Git-managed dashboard/datasource catalog reconciled to Grafana with drift reporting | AC2.3.2 |
| BR3.3 | constraint | Tenant-scoped dashboard shows only tenant data with hierarchy drill-down | AC2.3.3 |
| BR4.1 | calculation | Valid per-tenant alerting rules validated and applied tenant-namespaced | AC2.4.1 |
| BR4.2 | validation | Invalid alerting rule rejected terminal, error named, existing rules unchanged | AC2.4.2 |
| BR4.3 | calculation | Active rules fire and route to configured receiver within evaluation window | AC2.4.3 |
