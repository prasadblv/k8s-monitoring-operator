# Functional Design — Entities (u3-monitoring-stack-manager)

## Sources
- [unit-of-work] Units Generation — unit-of-work.md (U3 MonitoringStackManager)
- [unit-of-work-story-map] Units Generation — unit-of-work-story-map.md (US2.1–US2.4)
- [stories] User Stories — stories.md (AC2.1.1–AC2.4.3)
- [requirements] Requirements Analysis — requirements.md (FR3, FR16.1, NFR6.7)
- [components] Domain Design — components.md (MonitoringStackManager)
- [contract-summary] Contract Design — contract-summary.md (Contracts 2 and 9)

## Entity model (source of truth)

```yaml
entities:
  - name: MonitoringStack
    description: Namespaced declarative monitoring stack managed in managed mode or attached to existing Grafana/Prometheus-or-Mimir/Loki/Tempo in attach mode.
    attributes:
      - name: stackId
        type: string
        required: true
        constraints: "metadata.name (namespaced); unique within namespace"
      - name: namespace
        type: string
        required: true
      - name: mode
        type: enum[managed, attach]
        required: true
        constraints: "Contract 2 required spec.mode"
      - name: grafana
        type: GrafanaComponent
        required: true
        default: "{enabled: true}"
      - name: prometheus
        type: PrometheusComponent
        required: true
        default: "{enabled: true}"
      - name: loki
        type: LogsComponent
        required: true
        default: "{enabled: true}"
      - name: tempo
        type: TempoComponent
        required: true
        default: "{enabled: true}"
      - name: tenantScope
        type: string
        required: false
        constraints: "optional tenant scope for stack-level provisioning; tenant isolation enforced on dashboards/rules/datasources"
      - name: dashboards
        type: list[string]
        required: false
        constraints: "declarative dashboard catalog references; managed in Git and reconciled to Grafana"
      - name: alertingRules
        type: list[AlertingRule]
        required: false
        constraints: "tenant-namespaced Prometheus alerting rules validated before apply"
      - name: phase
        type: enum[Pending, Ready, Degraded, Failed]
        required: true
        constraints: "status.phase per Contract 2"
      - name: observedGeneration
        type: integer
        required: true
      - name: endpoints
        type: object
        required: true
        constraints: "status.grafanaEndpoint, prometheusEndpoint, lokiEndpoint, tempoEndpoint"
      - name: readyReplicas
        type: integer
        required: true
      - name: componentHealth
        type: list[ComponentHealth]
        required: true
        constraints: "per-component health reported in status/conditions"
      - name: conditions
        type: list[OperatorCondition]
        required: true
    constraints:
      - "managed mode deploys Grafana as a separate deployment/service and Prometheus or Mimir, Loki, Tempo without manual wiring (AC2.1.1, AC2.1.2)"
      - "attach mode validates all required endpoints and credentials; never deploys duplicate components or fallback stacks (AC2.2.1, AC2.2.2)"
      - "Grafana is AGPL and is never linked into the operator binary; it is only referenced/deployed as a separate service (project.md Forbidden, AC2.1.2, FR16.1)"
      - "attach requires grafana.endpoint, prometheus.endpoint, loki.endpoint and tempo.endpoint to be present and reachable (Contract 2)"
      - "dashboards/rules are reconciled declaratively with drift reporting and per-tenant namespacing (AC2.3.2, AC2.4.1)"

  - name: GrafanaComponent
    description: Grafana configuration and separate deployment boundary (AGPL separate service; datasources/dashboards provisioned via Grafana API only).
    attributes:
      - name: enabled
        type: boolean
        required: true
        default: true
      - name: endpoint
        type: string
        required: false
        constraints: "URI; required in attach mode"
      - name: version
        type: string
        required: false
      - name: separateDeployment
        type: boolean
        required: true
        derived: true
        constraints: "derived/internal invariant (not a user spec input): always true in managed mode; Grafana runs as a separate Kubernetes Deployment/Service with its own ServiceAccount"
      - name: credentialSecretRef
        type: SecretReference
        required: false
        constraints: "Secret ref only, never plaintext credentials; requires Contract 2 amendment C2-A1 adding credentialSecretRef to grafana schema (U1 owner) before implementation"
    constraints:
      - "No AGPL library/package imported by operator core binary or dashboard build; license/binary check in CI"
      - "Grafana credential secrets never emitted in status, events, logs, or audit records"

  - name: PrometheusComponent
    description: Prometheus or Mimir deployment/attachment configuration and endpoint.
    attributes:
      - name: enabled
        type: boolean
        required: true
        default: true
      - name: backend
        type: enum[prometheus, mimir]
        required: false
        default: prometheus
        constraints: "requires Contract 2 amendment C2-A2 adding prometheus.backend to MonitoringStack spec (U1 owner) before implementation; default prometheus"
      - name: endpoint
        type: string
        required: false
        constraints: "URI; required in attach mode; status.prometheusEndpoint reports effective endpoint"
      - name: retentionDays
        type: integer
        required: false
        minimum: 1
      - name: credentialSecretRef
        type: SecretReference
        required: false
        constraints: "Secret ref only; requires Contract 2 amendment C2-A1 adding credentialSecretRef to prometheus schema before implementation"
      - name: readyReplicas
        type: integer
        required: false
        derived: true
        constraints: "status only"

  - name: LogsComponent
    description: Loki deployment/attachment configuration and endpoint.
    attributes:
      - name: enabled
        type: boolean
        required: true
        default: true
      - name: endpoint
        type: string
        required: false
        constraints: "URI; required in attach mode"
      - name: credentialSecretRef
        type: SecretReference
        required: false
        constraints: "Secret ref only; requires Contract 2 amendment C2-A1 adding credentialSecretRef to loki schema before implementation"
    constraints:
      - "Loki is deployed as a separate workload in managed mode; attach mode does not duplicate it"

  - name: TempoComponent
    description: Tempo deployment/attachment configuration and endpoint.
    attributes:
      - name: enabled
        type: boolean
        required: true
        default: true
      - name: endpoint
        type: string
        required: false
        constraints: "URI; required in attach mode"
      - name: credentialSecretRef
        type: SecretReference
        required: false
        constraints: "Secret ref only; requires Contract 2 amendment C2-A1 adding credentialSecretRef to tempo schema before implementation"

  - name: Datasource
    description: Declarative Grafana datasource catalog entry pointing at Prometheus/Mimir, Loki, or Tempo.
    attributes:
      - name: datasourceId
        type: string
        required: true
        unique: true
      - name: type
        type: enum[prometheus, loki, tempo]
        required: true
      - name: endpoint
        type: string
        required: true
        constraints: "resolved from managed endpoints or attach endpoints"
      - name: tenantId
        type: string
        required: false
        constraints: "tenant-scoped datasource/routing where tenant isolation applies"
      - name: credentialSecretRef
        type: SecretReference
        required: false
      - name: driftStatus
        type: enum[InSync, Drifted, Pending, Failed]
        required: true
    constraints:
      - "catalog reconciles on change to Grafana and reports drift (AC2.3.2)"
      - "tenant-scoped dashboards target attached/managed datasources and never expose another tenant's data (AC2.2.3, AC2.3.3)"

  - name: Dashboard
    description: Declarative dashboard definition or catalog reference provisioned to Grafana for the cluster → namespace/tenant → workload/service → pod/container hierarchy.
    attributes:
      - name: dashboardId
        type: string
        required: true
        unique: true
      - name: title
        type: string
        required: true
      - name: hierarchyLevel
        type: enum[node, cluster, namespace, tenant, workload, service, pod, container, control-plane, pipeline-health]
        required: true
      - name: tenantId
        type: string
        required: false
        constraints: "required for tenant-scoped dashboards; queries filtered by tenant identity"
      - name: catalogRef
        type: string
        required: false
        constraints: "Git-managed declarative dashboard source reference"
      - name: driftStatus
        type: enum[InSync, Drifted, Pending, Failed]
        required: true
      - name: starter
        type: boolean
        required: true
        default: false
    constraints:
      - "starter dashboards for nodes, namespaces, workloads, pods/containers, control-plane, observability-pipeline health provisioned when stack ready and discovery populated (AC2.3.1)"
      - "tenant-scoped dashboard shows only tenant data and supports hierarchy drill-down (AC2.3.3)"
      - "drift between Git catalog and Grafana is detected and reported, then reconciled (AC2.3.2)"

  - name: AlertingRule
    description: Per-tenant Prometheus alerting rule set validated before apply and namespaced to its tenant.
    attributes:
      - name: ruleId
        type: string
        required: true
        unique: true
      - name: tenantId
        type: string
        required: true
      - name: namespace
        type: string
        required: true
        constraints: "tenant namespace/rule namespace for per-tenant isolation"
      - name: spec
        type: object
        required: true
        constraints: "Prometheus rule file/group with alert/record expressions, for, labels, annotations"
      - name: validationStatus
        type: enum[Pending, Valid, Invalid]
        required: true
      - name: validationError
        type: string
        required: false
        constraints: "terminal condition names the syntax/semantic error; no secret content"
      - name: appliedRuleHash
        type: string
        required: false
        constraints: "hash of last successfully applied rule set; unchanged on invalid apply"
    constraints:
      - "valid rules validated and applied namespaced to tenant (AC2.4.1)"
      - "invalid rules rejected with terminal condition naming error and existing rules unmodified (AC2.4.2)"
      - "active rules fire and route to configured Alertmanager receiver within evaluation window (AC2.4.3)"

  - name: AlertmanagerConfig
    description: Tenant-scoped Alertmanager configuration with notification routing and receivers.
    attributes:
      - name: receiverId
        type: string
        required: true
      - name: stackId
        type: string
        required: true
        references: MonitoringStack.stackId
      - name: tenantId
        type: string
        required: true
        references: Tenant.tenantId
        constraints: "tenant scope for this route/receiver; route matchers must include the tenant label and cannot leak across tenants"
      - name: receiverType
        type: string
        required: true
        constraints: "supported Alertmanager receiver type (webhook, email, slack, pagerduty, etc.); config via Secret refs"
      - name: route
        type: object
        required: true
        constraints: "route matchers isolate tenants; no cross-tenant route leakage"
      - name: credentialSecretRef
        type: SecretReference
        required: false
      - name: status
        type: enum[Applied, Failed, Pending]
        required: true
    constraints:
      - "renders valid Alertmanager config; invalid config rejected without modifying active config"
      - "receivers route alerts to configured destination within alert-evaluation window (AC2.4.3)"
      - "each AlertmanagerConfig route/receiver is explicitly tenant-scoped by tenantId and enforced matcher tenantId=$tenantId"

  - name: StackAttachment
    description: Validated connection to an existing external monitoring stack in attach mode.
    attributes:
      - name: attachmentId
        type: string
        required: true
        unique: true
      - name: stackId
        type: string
        required: true
        references: MonitoringStack.stackId
      - name: endpoints
        type: object
        required: true
        constraints: "grafana, prometheus, loki, tempo endpoints"
      - name: connectivityStatus
        type: enum[Pending, Connected, Failed]
        required: true
      - name: lastCheckedAt
        type: timestamp
        required: false
      - name: failureReason
        type: string
        required: false
        constraints: "actionable terminal condition; no secret material"
    constraints:
      - "connectivity and credential validation marks attachment Ready without deploying duplicate stack components (AC2.2.1)"
      - "invalid endpoints/credentials yield clear terminal condition and never trigger fallback deployment (AC2.2.2)"
      - "dashboards/rules target attached datasources and enforce tenant isolation (AC2.2.3)"

  - name: ComponentHealth
    description: Health status for each stack component (Grafana, Prometheus/Mimir, Loki, Tempo, Alertmanager, provisioning controller).
    attributes:
      - name: component
        type: enum[grafana, prometheus, loki, tempo, alertmanager, provisioning-controller]
        required: true
      - name: ready
        type: boolean
        required: true
      - name: readyReplicas
        type: integer
        required: true
        minimum: 0
      - name: message
        type: string
        required: false
        constraints: "actionable secret-free health detail"
      - name: lastTransitionTime
        type: timestamp
        required: true

  - name: SecretReference
    description: Reference to a Kubernetes Secret in the MonitoringStack namespace holding endpoint credentials (never plaintext secrets).
    attributes:
      - name: name
        type: string
        required: true
        constraints: "Secret metadata.name in the same namespace as the MonitoringStack"
      - name: key
        type: string
        required: false
        constraints: "optional data key within the Secret (default token/password key documented per component); no value stored in spec/status"
    constraints:
      - "resolved at runtime via Kubernetes API/RBAC; missing key/Secret yields terminal actionable condition; values never logged or put in status/events"
      - "Contract 2 currently has no credential reference fields; Contract 2 amendment C2-A1 (U1 owner) adds optional credentialSecretRef (SecretReference) to grafana, prometheus, loki and tempo objects in MonitoringStack spec before implementation"

  - name: OperatorCondition
    description: Shared operational condition shape used in MonitoringStack.status.conditions.
    attributes:
      - name: type
        type: string
        required: true
        constraints: "PascalCase condition type"
      - name: status
        type: enum[True, False, Unknown]
        required: true
      - name: reason
        type: string
        required: false
      - name: message
        type: string
        required: false
      - name: lastTransitionTime
        type: timestamp
        required: false
```

## Ownership summary

| Entity | Owner | Notes |
|---|---|---|
| MonitoringStack | U3 MonitoringStackManager | One stack per namespace; managed or attach mode |
| GrafanaComponent | U3 MonitoringStackManager | Separate AGPL service; never linked into operator binary |
| PrometheusComponent / LogsComponent / TempoComponent | U3 MonitoringStackManager | Separate deployments in managed mode, endpoints in attach mode |
| Datasource / Dashboard | U3 MonitoringStackManager | Declarative Git catalog reconciled to Grafana; drift reported |
| AlertingRule / AlertmanagerConfig | U3 MonitoringStackManager | Tenant-namespaced validation/apply and tenant-scoped receiver routing |
| StackAttachment | U3 MonitoringStackManager | Attachment validation state; no duplicate deployment in attach mode |
| SecretReference | U3 MonitoringStackManager (value stored in Kubernetes Secret) | Same-namespace Secret ref for attach credentials; requires Contract 2 amendment C2-A1 |
| ComponentHealth | U3 MonitoringStackManager | Per-component health in status/conditions |
| OperatorCondition | U1 OperatorCore (shared shape) | Used in status.conditions per Contract 2 |
