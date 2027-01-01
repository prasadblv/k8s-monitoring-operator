# Contract Design — Contract Summary

## Sources
- [unit-of-work] Unit Generation — unit-of-work.md (15 Units U1–U15)
- [unit-of-work-dependency] Unit Generation — unit-of-work-dependency.md (dependency DAG, integration points)
- [components] Domain Design — components.md (components, entity ownership, dependency graph)
- [requirements] Requirements Analysis — requirements.md (FR1–FR16, NFR1–NFR12)

## Confirmed design answers (Q1–Q5)

- **Contract specs (Q1):** OpenAPI specs for the synchronous inter-unit and external boundaries (including the single AggregationAPI surface owned by U7); AsyncAPI 2.6 specs for asynchronous event flows (U4→U10/U11/U12/U13 telemetry, U14←U6/U5/U7 audit and compliance evidence); shared-schema specs for CRD framework contracts (U1→U2..U6) and the U1→U15 build manifest.
- **Integration mechanisms (Q2):** Sync REST/gRPC for admission-gate and query paths; async/event for observability pipelines, audit recording, RAG indexing — per ADR-004.
- **Contract ownership (Q3):** Provider unit owns each contract spec — U7 owns AggregationAPI specs; U4 owns OTel pipeline async specs; U5 owns SecurityPolicy SPI spec; U1 owns CRD framework specs and the build manifest; each owning provider is named in the Owner column and `x-owner`.
- **Versioning (Q4):** Semantic versioning on all API specs; breaking changes require a version bump and a deprecation period; additive changes are backward-compatible (consumers ignore unknown fields).
- **Error/timeout/retry (Q5):** Sync boundaries: circuit breaker + retry with exponential backoff + timeout (5s connect, 30s read, 60s total); async boundaries: dead-letter queue + idempotent processing + DLQ alerting.

---

## Contracts Table

| # | Provider Unit | Consumer | Mechanism | Owner | Contract Format |
|---|---------------|----------|-----------|-------|-----------------|
| 1 | U1 — OperatorCore | U2 — TenancyManager | Tenant CRD schema, RBAC bindings (sync) | U1 | Shared schema (CRD) |
| 2 | U1 — OperatorCore | U3 — MonitoringStackManager | MonitoringStack CRD schema (sync) | U1 | Shared schema (CRD) |
| 3 | U1 — OperatorCore | U4 — OTelPipeline | OTelCollector CRD schema (sync) | U1 | Shared schema (CRD) |
| 4 | U1 — OperatorCore | U5 — SecurityPolicyEngine | Admission webhook registration (sync) | U1 | OpenAPI |
| 5 | U5 — SecurityPolicyEngine | U6 — VulnerabilityGate | Gate policy references security policy (sync) | U5 | OpenAPI |
| 6 | U1 — OperatorCore | U6 — VulnerabilityGate | VulnerabilityGatePolicy CRD schema (sync) | U1 | Shared schema (CRD) |
| 7 | U1 — OperatorCore | U7 — AggregationAPI | Operator status and CRD objects (sync) | U1 | OpenAPI |
| 8 | U2 — TenancyManager | U7 — AggregationAPI | Tenant and namespace status metadata exposed for aggregation (sync) | U2 | OpenAPI |
| 9 | U3 — MonitoringStackManager | U7 — AggregationAPI | Monitoring stack status and endpoint metadata exposed for aggregation (sync) | U3 | OpenAPI |
| 10 | U4 — OTelPipeline | U7 — AggregationAPI | Pipeline status and ingestion metrics exposed for aggregation (sync) | U4 | OpenAPI |
| 11 | U5 — SecurityPolicyEngine | U7 — AggregationAPI | Security policy status and evaluation metadata exposed for aggregation (sync) | U5 | OpenAPI |
| 12 | U6 — VulnerabilityGate | U7 — AggregationAPI | Gate decision status and counters exposed for aggregation (sync) | U6 | OpenAPI |
| 13 | U11 — EbpfProfiling | U7 — AggregationAPI | eBPF profiling status and agent metadata exposed for aggregation (sync) | U11 | OpenAPI |
| 14 | U12 — FinOpsAllocator | U7 — AggregationAPI | FinOps allocation status and cost summary exposed for aggregation (sync) | U12 | OpenAPI |
| 15 | U13 — CniCsiAdapters | U7 — AggregationAPI | CNI/CSI adapter status and metrics metadata exposed for aggregation (sync) | U13 | OpenAPI |
| 16 | U7 — AggregationAPI | U8 — DashboardUI | All dashboard data (sync) | U7 | OpenAPI |
| 17 | U7 — AggregationAPI | U9 — CLI | All CLI command data (sync) | U7 | OpenAPI |
| 18 | U7 — AggregationAPI | U10 — AiRagPipeline | Aggregated telemetry and policy data (sync) | U7 | OpenAPI |
| 19 | U4 — OTelPipeline | U10 — AiRagPipeline | Telemetry summaries into vector store (async) | U4 | AsyncAPI |
| 20 | U11 — EbpfProfiling | U4 — OTelPipeline | eBPF profiles into OTel pipeline (async) | U11 | AsyncAPI |
| 21 | U4 — OTelPipeline | U12 — FinOpsAllocator | Usage metrics for cost allocation (async) | U4 | AsyncAPI |
| 22 | U2 — TenancyManager | U12 — FinOpsAllocator | Tenant/namespace ownership (sync) | U2 | OpenAPI |
| 23 | U13 — CniCsiAdapters | U4 — OTelPipeline | CNI/CSI metrics into pipeline (async) | U13 | AsyncAPI |
| 24 | U6 — VulnerabilityGate | U14 — ComplianceMapper | Gate decisions and waivers as audit evidence (async) | U6 | AsyncAPI |
| 25 | U5 — SecurityPolicyEngine | U14 — ComplianceMapper | Policy decisions as audit evidence (async) | U5 | AsyncAPI |
| 26 | U2 — TenancyManager | U14 — ComplianceMapper | Tenant scope for retention/deletion (sync) | U2 | OpenAPI |
| 27 | U7 — AggregationAPI | U14 — ComplianceMapper | Compliance evidence and control mappings (async push) | U7 | AsyncAPI |
| 28 | U1 — OperatorCore | U15 — DistributionPackager | Operator code, CRDs, RBAC, webhook manifests (async, build-time) | U1 | Shared schema (build manifest) |

### External API Boundaries

| # | Provider Unit | External Consumer | Mechanism | Owner | Contract Format |
|---|---------------|-------------------|-----------|-------|-----------------|
| 29 | U7 — AggregationAPI | External: dashboard users, CLI users, API consumers | Versioned aggregation/query API (sync) | U7 | OpenAPI |
| 30 | U9 — CLI | External: terminal users, CI scripts | CLI over AggregationAPI (sync) | U9 | Shared schema (CLI contract) |
| 31 | External: LLM provider (local OpenAI-compatible endpoint or optional remote provider API) | U10 — AiRagPipeline | Pluggable LLM/embedding provider interface consumed by U10 (sync) | U10 | OpenAPI |
| 32 | U11 — EbpfProfiling | External: kernel/BTF interface | eBPF CO-RE probes (kernel interface) | U11 | Shared schema (kernel interface) |

## Contract Ownership and Change Rules

- **Ownership:** each contract is owned by the provider unit named in the Owner column and in each spec's `x-owner`; the owning unit approves changes and the consumer unit is a required reviewer.
- **Breaking changes:** follow semantic versioning — a major version bump for GA 1.x APIs, or a pre-release version step (for example 0.1.0-alpha.1 to 0.2.0-alpha.1) for pre-1.0 alpha APIs — plus a deprecation period before the previous version is removed; consumers are notified through the versioned spec and release notes.
- **Version labels:** Kubernetes-style CRD versions map to semantic versions (v1alpha1 = 0.1.0-alpha.1, v1 = 1.0.0); spec `info.version` uses the semantic value while CRD `apiVersion` keeps the Kubernetes version label.
- **Additive changes:** new fields are optional and consumers ignore unknown fields, so additive changes are backward-compatible within the same major version.
- **Failure handling:** synchronous boundaries apply circuit breaker + retry with exponential backoff + timeout (5s connect, 30s read, 60s total); asynchronous boundaries apply a dead-letter queue, idempotent processing, and DLQ alerting (Q5).

## Open Questions

| Contract | Question | Blocks |
|----------|----------|--------|
| 16/17/18/29, 30 | CLI commands for install/connect, cluster discovery, status/health, vulnerability scan-result inspection, and the LLM chatbot have no dedicated AggregationAPI operation in this contract version; U7 and U9 must specify their request/response contracts in Functional Design before Code Generation. | U7, U9 |
| — | All remaining contract points were resolved in the confirmed design answers (Q1–Q5). | — |

---

## Per-Contract Specifications

### Contract 1: Tenant CRD Schema

```yaml
contract: Tenant CRD schema
format: shared-schema
version: 0.1.0-alpha.1
x-owner: U1 — OperatorCore
consumer: U2 — TenancyManager
apiVersion: monitoring.platform.io/v1alpha1
kind: Tenant
scope: Cluster
schema:
  spec:
    type: object
    required:
    - namespaces
    properties:
      namespaces:
        type: array
        minItems: 1
        uniqueItems: true
        items:
          type: string
      quotas:
        type: object
        properties:
          cpu:
            type: string
          memory:
            type: string
          pods:
            type: integer
            minimum: 0
          storage:
            type: string
      rateLimits:
        type: object
        properties:
          requestsPerMinute:
            type: integer
            minimum: 0
          ingestBytesPerDay:
            type: string
      rbacBindings:
        type: array
        items:
          type: object
          required:
          - role
          - subjects
          properties:
            role:
              type: string
              enum:
              - viewer
              - operator
              - admin
            subjects:
              type: array
              items:
                type: object
                required:
                - kind
                - name
                properties:
                  kind:
                    type: string
                    enum:
                    - User
                    - Group
                    - ServiceAccount
                  name:
                    type: string
      monitoringScope:
        type: string
        enum:
        - tenant
        - cluster
        default: tenant
  status:
    type: object
    properties:
      tenantId:
        type: string
      phase:
        type: string
        enum:
        - Active
        - Suspended
        - Deleting
        - Failed
      observedGeneration:
        type: integer
      namespaces:
        type: array
        items:
          type: string
      conditions:
        type: array
        items:
          type: object
          required:
          - type
          - status
          properties:
            type:
              type: string
            status:
              type: string
              enum:
              - 'True'
              - 'False'
              - Unknown
            reason:
              type: string
            message:
              type: string
            lastTransitionTime:
              type: string
              format: date-time
validation:
- metadata.name is the tenant identity (status.tenantId mirrors it)
- spec.namespaces must be non-empty and unique; a namespace owned by one Tenant is rejected for any other Tenant or NamespaceMapping
  (FR5.2/FR5.3)
- rbacBindings roles map to viewer/operator/admin Kubernetes RBAC bindings (FR6.2)
- quotas and rateLimits values must be non-negative; enforcement is recorded in status.conditions
```

### Contract 2: MonitoringStack CRD Schema

```yaml
contract: MonitoringStack CRD schema
format: shared-schema
version: 0.1.0-alpha.1
x-owner: U1 — OperatorCore
consumer: U3 — MonitoringStackManager
apiVersion: monitoring.platform.io/v1alpha1
kind: MonitoringStack
scope: Namespaced
schema:
  spec:
    type: object
    required:
    - mode
    properties:
      mode:
        type: string
        enum:
        - managed
        - attach
        description: managed deploys the OSS stack; attach validates and uses existing endpoints
      grafana:
        type: object
        properties:
          enabled:
            type: boolean
            default: true
          endpoint:
            type: string
            format: uri
          version:
            type: string
      prometheus:
        type: object
        properties:
          enabled:
            type: boolean
            default: true
          endpoint:
            type: string
            format: uri
          retentionDays:
            type: integer
            minimum: 1
      loki:
        type: object
        properties:
          enabled:
            type: boolean
            default: true
          endpoint:
            type: string
            format: uri
      tempo:
        type: object
        properties:
          enabled:
            type: boolean
            default: true
          endpoint:
            type: string
            format: uri
      tenantScope:
        type: string
      dashboards:
        type: array
        items:
          type: string
      alertingRules:
        type: array
        items:
          type: object
  status:
    type: object
    properties:
      phase:
        type: string
        enum:
        - Pending
        - Ready
        - Degraded
        - Failed
      observedGeneration:
        type: integer
      grafanaEndpoint:
        type: string
      prometheusEndpoint:
        type: string
      lokiEndpoint:
        type: string
      tempoEndpoint:
        type: string
      readyReplicas:
        type: integer
      conditions:
        type: array
        items:
          type: object
          required:
          - type
          - status
          properties:
            type:
              type: string
            status:
              type: string
              enum:
              - 'True'
              - 'False'
              - Unknown
            reason:
              type: string
            message:
              type: string
            lastTransitionTime:
              type: string
              format: date-time
validation:
- mode=attach requires grafana.endpoint, prometheus.endpoint, loki.endpoint, and tempo.endpoint to be present and reachable
- Grafana is deployed only as a separate service; the operator binary never links AGPL code (project.md Forbidden; FR16.1)
- alertingRules are namespaced per tenant and validated before apply (FR3.4)
```

### Contract 3: OTelCollector CRD Schema

```yaml
contract: OTelCollector CRD schema
format: shared-schema
version: 0.1.0-alpha.1
x-owner: U1 — OperatorCore
consumer: U4 — OTelPipeline
apiVersion: monitoring.platform.io/v1alpha1
kind: OTelCollector
scope: Namespaced
schema:
  spec:
    type: object
    required:
    - mode
    properties:
      mode:
        type: string
        enum:
        - daemonset
        - deployment
        - sidecar
      receivers:
        type: array
        minItems: 1
        items:
          type: string
      exporters:
        type: array
        minItems: 1
        items:
          type: string
      processors:
        type: array
        items:
          type: string
      nodePlacement:
        type: object
      resourceLimits:
        type: object
        properties:
          cpu:
            type: string
          memory:
            type: string
      cardinalityLimits:
        type: object
        properties:
          maxSeriesPerTenant:
            type: integer
            minimum: 1
          maxLabelCardinality:
            type: integer
            minimum: 1
      traceSampling:
        type: object
        properties:
          strategy:
            type: string
            enum:
            - head
            - tail
            - always_on
            - always_off
          percentage:
            type: number
            minimum: 0
            maximum: 100
      streaming:
        type: object
        properties:
          backend:
            type: string
            enum:
            - kafka
            - kinesis
            - none
            default: none
          endpoint:
            type: string
      batch:
        type: object
        properties:
          enabled:
            type: boolean
            default: true
          timeoutMs:
            type: integer
            minimum: 1
          batchSize:
            type: integer
            minimum: 1
      tenancy:
        type: object
        properties:
          enrichTenantId:
            type: boolean
            default: true
  status:
    type: object
    properties:
      phase:
        type: string
        enum:
        - Pending
        - Ready
        - Degraded
        - Failed
      observedGeneration:
        type: integer
      collectorEndpoints:
        type: array
        items:
          type: string
      readyCollectors:
        type: integer
      conditions:
        type: array
        items:
          type: object
          required:
          - type
          - status
          properties:
            type:
              type: string
            status:
              type: string
              enum:
              - 'True'
              - 'False'
              - Unknown
            reason:
              type: string
            message:
              type: string
            lastTransitionTime:
              type: string
              format: date-time
validation:
- receivers and exporters must each declare at least one entry
- cardinalityLimits.maxSeriesPerTenant enforces per-tenant cardinality isolation (NFR5.2)
- tenancy.enrichTenantId defaults to true so all telemetry carries tenant attribution (FR4.3)
- streaming.backend=none is the offline/on-prem default profile (FR4.4)
```

### Contract 4: Admission Webhook Registration

```yaml
openapi: 3.0.3
info:
  title: OperatorCore Admission Webhook API
  version: 0.1.0-alpha.1
  x-owner: U1 — OperatorCore
servers:
- url: https://operator-core.svc.cluster.local:8443
security:
- bearerAuth: []
- oidcAuth: []
paths:
  /api/v1/admission/validate:
    post:
      summary: Admission webhook validation
      operationId: validateAdmission
      security:
      - bearerAuth: []
      - oidcAuth: []
      responses:
        '200':
          description: Admission decision
          content:
            application/kubernetes.admission.v1:
              schema:
                $ref: '#/components/schemas/AdmissionReview'
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Admission denied by policy
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      requestBody:
        required: true
        content:
          application/kubernetes.admission.v1:
            schema:
              $ref: '#/components/schemas/AdmissionReview'
components:
  schemas:
    AdmissionReview:
      type: object
      required:
      - kind
      - operation
      - request
      properties:
        kind:
          type: string
        operation:
          type: string
          enum:
          - CREATE
          - UPDATE
          - DELETE
          - CONNECT
        request:
          type: object
          properties:
            uid:
              type: string
            name:
              type: string
            namespace:
              type: string
            object:
              type: object
        object:
          type: object
        userInfo:
          type: object
        oldObject:
          type: object
        dryRun:
          type: boolean
        options:
          type: object
    Error:
      type: object
      required:
      - code
      - message
      - requestId
      properties:
        code:
          type: string
        message:
          type: string
        requestId:
          type: string
        details:
          type: object
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
      bearerFormat: JWT
    oidcAuth:
      type: openIdConnect
      openIdConnectUrl: https://auth.svc.cluster.local:8443/.well-known/openid-configuration
```

### Contract 5: SecurityPolicy SPI

```yaml
openapi: 3.0.3
info:
  title: SecurityPolicyEngine SPI
  version: 0.1.0-alpha.1
  x-owner: U5 — SecurityPolicyEngine
servers:
- url: https://security-policy.svc.cluster.local:8443
security:
- bearerAuth: []
- oidcAuth: []
paths:
  /api/v1/policies/{policyId}/evaluate:
    post:
      summary: Evaluate security policy at admission
      operationId: evaluatePolicy
      security:
      - bearerAuth: []
      - oidcAuth: []
      responses:
        '200':
          description: Policy evaluation result
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/PolicyEvaluationResult'
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Admission denied by policy
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      requestBody:
        required: true
        content:
          application/json:
            schema:
              $ref: '#/components/schemas/PolicyEvaluationRequest'
      parameters:
      - in: path
        name: policyId
        required: true
        schema:
          type: string
components:
  schemas:
    PolicyEvaluationRequest:
      type: object
      required:
      - workload
      - tenantScope
      properties:
        workload:
          type: object
        tenantScope:
          type: string
        image:
          type: string
        annotations:
          type: object
    PolicyEvaluationResult:
      type: object
      required:
      - decision
      - reason
      - policyId
      properties:
        decision:
          type: string
          enum:
          - ALLOW
          - DENY
          - WAIVED
        reason:
          type: string
        policyId:
          type: string
        severity:
          type: string
          enum:
          - CRITICAL
          - HIGH
          - MEDIUM
          - LOW
          - INFO
        affectedPackages:
          type: array
          items:
            type: object
    Error:
      type: object
      required:
      - code
      - message
      - requestId
      properties:
        code:
          type: string
        message:
          type: string
        requestId:
          type: string
        details:
          type: object
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
      bearerFormat: JWT
    oidcAuth:
      type: openIdConnect
      openIdConnectUrl: https://auth.svc.cluster.local:8443/.well-known/openid-configuration
```

### Contract 6: VulnerabilityGatePolicy CRD Schema

```yaml
contract: VulnerabilityGatePolicy CRD schema
format: shared-schema
version: 0.1.0-alpha.1
x-owner: U1 — OperatorCore
consumer: U6 — VulnerabilityGate
apiVersion: monitoring.platform.io/v1alpha1
kind: VulnerabilityGatePolicy
scope: Cluster
schema:
  spec:
    type: object
    required:
    - maxSeverity
    properties:
      maxSeverity:
        type: string
        enum:
        - CRITICAL
        - HIGH
        - MEDIUM
        - LOW
        - INFO
      blockUnsigned:
        type: boolean
        default: true
      allowlist:
        type: array
        items:
          type: string
      denylist:
        type: array
        items:
          type: string
      scope:
        type: string
        description: Tenant or namespace selector this policy applies to; empty means cluster-wide
      securityPolicyRef:
        type: string
        description: Reference to SecurityPolicy policyUid for gate policy linkage (Contract 5); validated at admission
      scanOnAdmission:
        type: boolean
        default: true
      cacheTtlSeconds:
        type: integer
        minimum: 0
      failClosed:
        type: boolean
        const: true
        default: true
        description: 'Always true: a workload is never admitted when a security-gate check cannot complete (project.md Forbidden)'
      emergencyBypass:
        type: object
        description: Explicit policy-only bypass; recorded and reviewable (FR8.8)
        properties:
          enabled:
            type: boolean
            default: false
          approvedBy:
            type: array
            items:
              type: string
          expiresAt:
            type: string
            format: date-time
          reason:
            type: string
  status:
    type: object
    properties:
      phase:
        type: string
        enum:
        - Active
        - Invalid
        - Failed
      observedGeneration:
        type: integer
      appliedPolicyHash:
        type: string
      conditions:
        type: array
        items:
          type: object
          required:
          - type
          - status
          properties:
            type:
              type: string
            status:
              type: string
              enum:
              - 'True'
              - 'False'
              - Unknown
            reason:
              type: string
            message:
              type: string
            lastTransitionTime:
              type: string
              format: date-time
validation:
- failClosed is const true; attempts to set false are rejected at admission
- emergencyBypass requires at least one approvedBy principal and a future expiresAt when enabled
- allowlist and denylist entries are image references and must not overlap
```

### Contract 7: Operator Status and CRD Objects

```yaml
openapi: 3.0.3
info:
  title: Operator Status and CRD Objects API
  version: 0.1.0-alpha.1
  x-owner: U1 — OperatorCore
servers:
- url: https://operator-core.svc.cluster.local:8443
security:
- bearerAuth: []
- oidcAuth: []
paths:
  /api/v1/operator/status:
    get:
      summary: Get operator status and CRD objects
      operationId: getOperatorStatus
      security:
      - bearerAuth: []
      - oidcAuth: []
      responses:
        '200':
          description: Operator status and CRD objects
          content:
            application/json:
              schema:
                type: object
                properties:
                  operatorStatus:
                    type: string
                  crdObjects:
                    type: object
                    properties:
                      tenants:
                        type: array
                        items:
                          type: object
                      monitoringStacks:
                        type: array
                        items:
                          type: object
                      otelCollectors:
                        type: array
                        items:
                          type: object
                      securityPolicies:
                        type: array
                        items:
                          type: object
                      vulnerabilityGatePolicies:
                        type: array
                        items:
                          type: object
                  clusters:
                    type: array
                    items:
                      type: object
                      properties:
                        clusterId:
                          type: string
                        name:
                          type: string
                        status:
                          type: string
                  workloads:
                    type: array
                    items:
                      type: object
                      properties:
                        clusterId:
                          type: string
                        tenantId:
                          type: string
                        namespace:
                          type: string
                        name:
                          type: string
                        pod:
                          type: string
                        replicas:
                          type: string
                        ready:
                          type: string
                        cpu:
                          type: string
                        mem:
                          type: string
                        risk:
                          type: string
                  conditions:
                    type: array
                    items:
                      type: object
                required:
                - operatorStatus
                - crdObjects
                - clusters
                - workloads
                - conditions
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authorization or tenant isolation violation
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
components:
  schemas:
    Error:
      type: object
      required:
      - code
      - message
      - requestId
      properties:
        code:
          type: string
        message:
          type: string
        requestId:
          type: string
        details:
          type: object
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
      bearerFormat: JWT
    oidcAuth:
      type: openIdConnect
      openIdConnectUrl: https://auth.svc.cluster.local:8443/.well-known/openid-configuration
```

### Contract 8: TenancyManager Status Metadata

```yaml
openapi: 3.0.3
info:
  title: TenancyManager Status Metadata API
  version: 0.1.0-alpha.1
  x-owner: U2 — TenancyManager
servers:
- url: https://tenancy-manager.svc.cluster.local:8443
security:
- bearerAuth: []
- oidcAuth: []
paths:
  /api/v1/tenancy/status:
    get:
      summary: Tenant and namespace status metadata
      operationId: getTenancyStatus
      security:
      - bearerAuth: []
      - oidcAuth: []
      responses:
        '200':
          description: Tenant and namespace status metadata
          content:
            application/json:
              schema:
                type: object
                properties:
                  tenantStatus:
                    type: string
                  tenants:
                    type: array
                    items:
                      type: object
                      properties:
                        name:
                          type: string
                        namespaces:
                          type: array
                          items:
                            type: string
                  namespaceMappings:
                    type: array
                    items:
                      type: object
                      properties:
                        namespace:
                          type: string
                        tenantId:
                          type: string
                  conditions:
                    type: array
                    items:
                      type: object
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authorization or tenant isolation violation
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
components:
  schemas:
    Error:
      type: object
      required:
      - code
      - message
      - requestId
      properties:
        code:
          type: string
        message:
          type: string
        requestId:
          type: string
        details:
          type: object
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
      bearerFormat: JWT
    oidcAuth:
      type: openIdConnect
      openIdConnectUrl: https://auth.svc.cluster.local:8443/.well-known/openid-configuration
```

### Contract 9: MonitoringStackManager Status Metadata

```yaml
openapi: 3.0.3
info:
  title: MonitoringStackManager Status Metadata API
  version: 0.1.0-alpha.1
  x-owner: U3 — MonitoringStackManager
servers:
- url: https://monitoring-stack-manager.svc.cluster.local:8443
security:
- bearerAuth: []
- oidcAuth: []
paths:
  /api/v1/monitoring/status:
    get:
      summary: Monitoring stack status and endpoints
      operationId: getMonitoringStatus
      security:
      - bearerAuth: []
      - oidcAuth: []
      responses:
        '200':
          description: Monitoring stack status and endpoints
          content:
            application/json:
              schema:
                type: object
                properties:
                  stackStatus:
                    type: string
                  stacks:
                    type: array
                    items:
                      type: object
                      properties:
                        name:
                          type: string
                        mode:
                          type: string
                        ready:
                          type: boolean
                        endpoints:
                          type: object
                  conditions:
                    type: array
                    items:
                      type: object
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authorization or tenant isolation violation
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
components:
  schemas:
    Error:
      type: object
      required:
      - code
      - message
      - requestId
      properties:
        code:
          type: string
        message:
          type: string
        requestId:
          type: string
        details:
          type: object
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
      bearerFormat: JWT
    oidcAuth:
      type: openIdConnect
      openIdConnectUrl: https://auth.svc.cluster.local:8443/.well-known/openid-configuration
```

### Contract 10: OTelPipeline Status Metadata

```yaml
openapi: 3.0.3
info:
  title: OTelPipeline Status Metadata API
  version: 0.1.0-alpha.1
  x-owner: U4 — OTelPipeline
servers:
- url: https://otel-pipeline.svc.cluster.local:8443
security:
- bearerAuth: []
- oidcAuth: []
paths:
  /api/v1/otel/status:
    get:
      summary: OTel pipeline status and ingestion metrics
      operationId: getOtelStatus
      security:
      - bearerAuth: []
      - oidcAuth: []
      responses:
        '200':
          description: OTel pipeline status and ingestion metrics
          content:
            application/json:
              schema:
                type: object
                properties:
                  pipelineStatus:
                    type: string
                  collectors:
                    type: array
                    items:
                      type: object
                      properties:
                        name:
                          type: string
                        mode:
                          type: string
                        ready:
                          type: boolean
                  ingestionMetrics:
                    type: object
                    properties:
                      eventsPerSecond:
                        type: number
                      bytesPerSecond:
                        type: number
                      droppedSpans:
                        type: number
                  conditions:
                    type: array
                    items:
                      type: object
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authorization or tenant isolation violation
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
components:
  schemas:
    Error:
      type: object
      required:
      - code
      - message
      - requestId
      properties:
        code:
          type: string
        message:
          type: string
        requestId:
          type: string
        details:
          type: object
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
      bearerFormat: JWT
    oidcAuth:
      type: openIdConnect
      openIdConnectUrl: https://auth.svc.cluster.local:8443/.well-known/openid-configuration
```

### Contract 11: SecurityPolicyEngine Status Metadata

```yaml
openapi: 3.0.3
info:
  title: SecurityPolicyEngine Status Metadata API
  version: 0.1.0-alpha.1
  x-owner: U5 — SecurityPolicyEngine
servers:
- url: https://security-policy.svc.cluster.local:8443
security:
- bearerAuth: []
- oidcAuth: []
paths:
  /api/v1/security/policy-status:
    get:
      summary: Security policy status and evaluation metadata
      operationId: getSecurityPolicyStatus
      security:
      - bearerAuth: []
      - oidcAuth: []
      responses:
        '200':
          description: Security policy status and evaluation metadata
          content:
            application/json:
              schema:
                type: object
                properties:
                  policyStatus:
                    type: string
                  policies:
                    type: array
                    items:
                      type: object
                      properties:
                        name:
                          type: string
                        decisionMode:
                          type: string
                        verdictsToday:
                          type: integer
                  policyDecisions:
                    type: array
                    items:
                      type: object
                      properties:
                        tenantId:
                          type: string
                        clusterId:
                          type: string
                        namespace:
                          type: string
                        workload:
                          type: string
                        policyId:
                          type: string
                        decision:
                          type: string
                          enum:
                          - ALLOW
                          - DENY
                          - WAIVED
                        reason:
                          type: string
                        timestamp:
                          type: string
                          format: date-time
                  conditions:
                    type: array
                    items:
                      type: object
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authorization or tenant isolation violation
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
components:
  schemas:
    Error:
      type: object
      required:
      - code
      - message
      - requestId
      properties:
        code:
          type: string
        message:
          type: string
        requestId:
          type: string
        details:
          type: object
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
      bearerFormat: JWT
    oidcAuth:
      type: openIdConnect
      openIdConnectUrl: https://auth.svc.cluster.local:8443/.well-known/openid-configuration
```

### Contract 12: VulnerabilityGate Status Metadata

```yaml
openapi: 3.0.3
info:
  title: VulnerabilityGate Status Metadata API
  version: 0.1.0-alpha.1
  x-owner: U6 — VulnerabilityGate
servers:
- url: https://vulnerability-gate.svc.cluster.local:8443
security:
- bearerAuth: []
- oidcAuth: []
paths:
  /api/v1/gate/status:
    get:
      summary: Gate decision status and counters
      operationId: getGateStatus
      security:
      - bearerAuth: []
      - oidcAuth: []
      responses:
        '200':
          description: Gate decision status and counters
          content:
            application/json:
              schema:
                type: object
                properties:
                  gateStatus:
                    type: string
                  admissionCounters:
                    type: object
                    properties:
                      allowed:
                        type: integer
                      blocked:
                        type: integer
                      waived:
                        type: integer
                  recentDecisions:
                    type: array
                    items:
                      type: object
                      properties:
                        tenantId:
                          type: string
                        clusterId:
                          type: string
                        namespace:
                          type: string
                        severity:
                          type: string
                          enum:
                          - CRITICAL
                          - HIGH
                          - MEDIUM
                          - LOW
                          - INFO
                        time:
                          type: string
                          format: date-time
                        workload:
                          type: string
                        image:
                          type: string
                        decision:
                          type: string
                          enum:
                          - ALLOWED
                          - BLOCKED
                          - WAIVED
                        reason:
                          type: string
                  conditions:
                    type: array
                    items:
                      type: object
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authorization or tenant isolation violation
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
components:
  schemas:
    Error:
      type: object
      required:
      - code
      - message
      - requestId
      properties:
        code:
          type: string
        message:
          type: string
        requestId:
          type: string
        details:
          type: object
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
      bearerFormat: JWT
    oidcAuth:
      type: openIdConnect
      openIdConnectUrl: https://auth.svc.cluster.local:8443/.well-known/openid-configuration
```

### Contract 13: eBPF Profiling Status Metadata

```yaml
openapi: 3.0.3
info:
  title: eBPF Profiling Status Metadata API
  version: 0.1.0-alpha.1
  x-owner: U11 — EbpfProfiling
servers:
- url: https://ebpf-profiling.svc.cluster.local:8443
security:
- bearerAuth: []
- oidcAuth: []
paths:
  /api/v1/ebpf/status:
    get:
      summary: eBPF profiling status and agent metadata
      operationId: getEbpfStatus
      security:
      - bearerAuth: []
      - oidcAuth: []
      responses:
        '200':
          description: eBPF profiling status and agent metadata
          content:
            application/json:
              schema:
                type: object
                properties:
                  phase:
                    type: string
                    enum:
                    - Ready
                    - Degraded
                    - Unsupported
                  profilingStatus:
                    type: string
                  agents:
                    type: array
                    items:
                      type: object
                      properties:
                        node:
                          type: string
                        language:
                          type: string
                        ready:
                          type: boolean
                  profileCount:
                    type: integer
                  conditions:
                    type: array
                    items:
                      type: object
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authorization or tenant isolation violation
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
components:
  schemas:
    Error:
      type: object
      required:
      - code
      - message
      - requestId
      properties:
        code:
          type: string
        message:
          type: string
        requestId:
          type: string
        details:
          type: object
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
      bearerFormat: JWT
    oidcAuth:
      type: openIdConnect
      openIdConnectUrl: https://auth.svc.cluster.local:8443/.well-known/openid-configuration
```

### Contract 14: FinOps Allocator Status Metadata

```yaml
openapi: 3.0.3
info:
  title: FinOps Allocator Status Metadata API
  version: 0.1.0-alpha.1
  x-owner: U12 — FinOpsAllocator
servers:
- url: https://finops-allocator.svc.cluster.local:8443
security:
- bearerAuth: []
- oidcAuth: []
paths:
  /api/v1/finops/status:
    get:
      summary: FinOps allocation status and cost summary
      operationId: getFinOpsStatus
      security:
      - bearerAuth: []
      - oidcAuth: []
      responses:
        '200':
          description: FinOps allocation status and cost summary
          content:
            application/json:
              schema:
                type: object
                properties:
                  allocationStatus:
                    type: string
                  namespaces:
                    type: array
                    items:
                      type: object
                      properties:
                        namespace:
                          type: string
                        tenantId:
                          type: string
                        cpuHours:
                          type: number
                        memGbHours:
                          type: number
                        estimatedCost:
                          type: number
                  conditions:
                    type: array
                    items:
                      type: object
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authorization or tenant isolation violation
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
components:
  schemas:
    Error:
      type: object
      required:
      - code
      - message
      - requestId
      properties:
        code:
          type: string
        message:
          type: string
        requestId:
          type: string
        details:
          type: object
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
      bearerFormat: JWT
    oidcAuth:
      type: openIdConnect
      openIdConnectUrl: https://auth.svc.cluster.local:8443/.well-known/openid-configuration
```

### Contract 15: CNI/CSI Adapter Status Metadata

```yaml
openapi: 3.0.3
info:
  title: CNI/CSI Adapter Status Metadata API
  version: 0.1.0-alpha.1
  x-owner: U13 — CniCsiAdapters
servers:
- url: https://cni-csi-adapters.svc.cluster.local:8443
security:
- bearerAuth: []
- oidcAuth: []
paths:
  /api/v1/adapters/status:
    get:
      summary: CNI/CSI adapter status and metrics metadata
      operationId: getAdapterStatus
      security:
      - bearerAuth: []
      - oidcAuth: []
      responses:
        '200':
          description: CNI/CSI adapter status and metrics metadata
          content:
            application/json:
              schema:
                type: object
                properties:
                  adapterStatus:
                    type: string
                  adapters:
                    type: array
                    items:
                      type: object
                      properties:
                        name:
                          type: string
                        type:
                          type: string
                        ready:
                          type: boolean
                        metricsPath:
                          type: string
                  conditions:
                    type: array
                    items:
                      type: object
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authorization or tenant isolation violation
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
components:
  schemas:
    Error:
      type: object
      required:
      - code
      - message
      - requestId
      properties:
        code:
          type: string
        message:
          type: string
        requestId:
          type: string
        details:
          type: object
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
      bearerFormat: JWT
    oidcAuth:
      type: openIdConnect
      openIdConnectUrl: https://auth.svc.cluster.local:8443/.well-known/openid-configuration
```

### Contract 16: AggregationAPI — DashboardUI Contract

```yaml
openapi: 3.0.3
info:
  title: AggregationAPI — DashboardUI Contract
  version: 1.0.0
  x-owner: U7 — AggregationAPI
servers:
- url: https://aggregation-api.svc.cluster.local:8443
security:
- bearerAuth: []
- oidcAuth: []
paths:
  /api/v1/clusters/{clusterId}/tenants/{tenantId}/workloads:
    get:
      summary: List workloads for a tenant
      operationId: listWorkloads
      security:
      - bearerAuth: []
      - oidcAuth: []
      parameters:
      - in: path
        name: clusterId
        required: true
        schema:
          type: string
      - in: path
        name: tenantId
        required: true
        schema:
          type: string
      - in: query
        name: page
        schema:
          type: integer
          minimum: 1
          default: 1
      - in: query
        name: pageSize
        schema:
          type: integer
          minimum: 1
          maximum: 1000
          default: 100
      - in: query
        name: sortBy
        schema:
          type: string
          enum:
          - name
          - cpu
          - mem
          - risk
          default: name
      - in: query
        name: sortOrder
        schema:
          type: string
          enum:
          - asc
          - desc
          default: asc
      responses:
        '200':
          description: Workload list with pagination
          content:
            application/json:
              schema:
                type: object
                properties:
                  items:
                    type: array
                    items:
                      type: object
                      properties:
                        name:
                          type: string
                        namespace:
                          type: string
                        replicas:
                          type: string
                        ready:
                          type: string
                        cpu:
                          type: string
                        mem:
                          type: string
                        risk:
                          type: string
                  total:
                    type: integer
                  page:
                    type: integer
                  pageSize:
                    type: integer
                required:
                - items
                - total
                - page
                - pageSize
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authenticated caller lacks the required RBAC role (viewer, operator, admin) or tenant scope
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '429':
          description: Rate limited
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      description: Requires an authenticated principal mapped by U2 TenancyManager RBAC to the viewer, operator, admin role(s)
        (FR6.2/FR6.3); U7 enforces role and tenant scope on every call (FR9.2).
      x-required-roles:
      - viewer
      - operator
      - admin
      x-rbac-authority: U2 — TenancyManager role mapping (viewer/operator/admin, FR6.2/FR6.3)
  /api/v1/clusters/{clusterId}/tenants/{tenantId}/workloads/{workloadId}/telemetry:
    get:
      summary: Get telemetry for a workload
      operationId: getWorkloadTelemetry
      security:
      - bearerAuth: []
      - oidcAuth: []
      parameters:
      - in: path
        name: clusterId
        required: true
        schema:
          type: string
      - in: path
        name: tenantId
        required: true
        schema:
          type: string
      - in: path
        name: workloadId
        required: true
        schema:
          type: string
      - in: query
        name: type
        schema:
          type: string
          enum:
          - metrics
          - logs
          - traces
          - profiles
          - vulnerabilities
      - in: query
        name: startTime
        schema:
          type: string
          format: date-time
      - in: query
        name: endTime
        schema:
          type: string
          format: date-time
      - in: query
        name: step
        schema:
          type: string
          default: 15s
      - in: query
        name: page
        schema:
          type: integer
          minimum: 1
          default: 1
      - in: query
        name: pageSize
        schema:
          type: integer
          minimum: 1
          maximum: 1000
          default: 100
      responses:
        '200':
          description: Telemetry data with pagination
          content:
            application/json:
              schema:
                type: object
                properties:
                  items:
                    type: array
                    items:
                      type: object
                  total:
                    type: integer
                  page:
                    type: integer
                  pageSize:
                    type: integer
                  resultType:
                    type: string
                required:
                - items
                - total
                - page
                - pageSize
                - resultType
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authenticated caller lacks the required RBAC role (viewer, operator, admin) or tenant scope
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '429':
          description: Rate limited
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      description: Requires an authenticated principal mapped by U2 TenancyManager RBAC to the viewer, operator, admin role(s)
        (FR6.2/FR6.3); U7 enforces role and tenant scope on every call (FR9.2).
      x-required-roles:
      - viewer
      - operator
      - admin
      x-rbac-authority: U2 — TenancyManager role mapping (viewer/operator/admin, FR6.2/FR6.3)
  /api/v1/gate/decisions:
    get:
      summary: List vulnerability gate decisions
      operationId: listGateDecisions
      security:
      - bearerAuth: []
      - oidcAuth: []
      parameters:
      - in: query
        name: tenant
        schema:
          type: string
        required: true
        description: Tenant to list gate decisions for. Must match the caller's tenant scope; cross-tenant listing is permitted
          only when the caller has admin role with explicit cross-tenant scope, otherwise the call is rejected with 403 (FR5.5,
          FR9.2).
      - in: query
        name: severity
        schema:
          type: string
          enum:
          - CRITICAL
          - HIGH
          - MEDIUM
          - LOW
          - INFO
      - in: query
        name: decision
        schema:
          type: string
          enum:
          - ALLOWED
          - BLOCKED
          - WAIVED
      - in: query
        name: page
        schema:
          type: integer
          minimum: 1
          default: 1
      - in: query
        name: pageSize
        schema:
          type: integer
          minimum: 1
          maximum: 1000
          default: 100
      responses:
        '200':
          description: Gate decisions list with pagination
          content:
            application/json:
              schema:
                type: object
                properties:
                  items:
                    type: array
                    items:
                      type: object
                      properties:
                        time:
                          type: string
                          format: date-time
                        workload:
                          type: string
                        image:
                          type: string
                        decision:
                          type: string
                          enum:
                          - ALLOWED
                          - BLOCKED
                          - WAIVED
                        reason:
                          type: string
                  total:
                    type: integer
                  page:
                    type: integer
                  pageSize:
                    type: integer
                required:
                - items
                - total
                - page
                - pageSize
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authenticated caller lacks the required RBAC role (viewer, operator, admin) or tenant scope
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '429':
          description: Rate limited
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      description: Requires an authenticated principal mapped by U2 TenancyManager RBAC to the viewer, operator, admin role(s)
        (FR6.2/FR6.3); U7 enforces role and tenant scope on every call (FR9.2).
      x-required-roles:
      - viewer
      - operator
      - admin
      x-rbac-authority: U2 — TenancyManager role mapping (viewer/operator/admin, FR6.2/FR6.3)
  /api/v1/waivers:
    get:
      summary: List vulnerability waivers
      operationId: listWaivers
      security:
      - bearerAuth: []
      - oidcAuth: []
      parameters:
      - in: query
        name: tenant
        schema:
          type: string
        required: true
        description: Tenant to list waivers for. Must match the caller's tenant scope; cross-tenant listing is permitted only
          when the caller has admin role with explicit cross-tenant scope, otherwise the call is rejected with 403 (FR5.5,
          FR9.2).
      - in: query
        name: status
        schema:
          type: string
          enum:
          - ACTIVE
          - EXPIRED
          - REVOKED
      - in: query
        name: page
        schema:
          type: integer
          minimum: 1
          default: 1
      - in: query
        name: pageSize
        schema:
          type: integer
          minimum: 1
          maximum: 1000
          default: 100
      responses:
        '200':
          description: Waiver list with pagination
          content:
            application/json:
              schema:
                type: object
                properties:
                  items:
                    type: array
                    items:
                      type: object
                      properties:
                        waiverId:
                          type: string
                        tenantId:
                          type: string
                        policyId:
                          type: string
                        image:
                          type: string
                        imageDigest:
                          type: string
                        scope:
                          type: string
                        justification:
                          type: string
                        owner:
                          type: string
                        expiresAt:
                          type: string
                          format: date-time
                        status:
                          type: string
                          enum:
                          - ACTIVE
                          - EXPIRED
                          - REVOKED
                  total:
                    type: integer
                  page:
                    type: integer
                  pageSize:
                    type: integer
                required:
                - items
                - total
                - page
                - pageSize
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authenticated caller lacks the required RBAC role (viewer, operator, admin) or tenant scope
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '429':
          description: Rate limited
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      description: Requires an authenticated principal mapped by U2 TenancyManager RBAC to the viewer, operator, admin role(s)
        (FR6.2/FR6.3); U7 enforces role and tenant scope on every call (FR9.2).
      x-required-roles:
      - viewer
      - operator
      - admin
      x-rbac-authority: U2 — TenancyManager role mapping (viewer/operator/admin, FR6.2/FR6.3)
    post:
      summary: Create a time-boxed vulnerability waiver
      operationId: createWaiver
      security:
      - bearerAuth: []
      - oidcAuth: []
      responses:
        '201':
          description: Waiver created
          content:
            application/json:
              schema:
                type: object
                properties:
                  waiverId:
                    type: string
                  tenantId:
                    type: string
                  status:
                    type: string
                    enum:
                    - ACTIVE
                    - EXPIRED
                    - REVOKED
                  createdBy:
                    type: string
                  createdAt:
                    type: string
                    format: date-time
                  expiresAt:
                    type: string
                    format: date-time
                required:
                - waiverId
                - tenantId
                - status
                - createdBy
                - createdAt
                - expiresAt
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authenticated caller lacks the required RBAC role (operator, admin) or tenant scope
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              properties:
                tenantId:
                  type: string
                policyId:
                  type: string
                image:
                  type: string
                imageDigest:
                  type: string
                scope:
                  type: string
                  description: Tenant, namespace, or workload scope covered by the waiver
                justification:
                  type: string
                owner:
                  type: string
                expiresAt:
                  type: string
                  format: date-time
              required:
              - tenantId
              - policyId
              - image
              - scope
              - justification
              - owner
              - expiresAt
      description: Requires an authenticated principal mapped by U2 TenancyManager RBAC to the operator, admin role(s) (FR6.2/FR6.3);
        U7 enforces role and tenant scope on every call (FR9.2).
      x-required-roles:
      - operator
      - admin
      x-rbac-authority: U2 — TenancyManager role mapping (operator/admin may change waivers; FR6.2/FR6.3, FR8.7)
  /api/v1/waivers/{waiverId}:
    delete:
      summary: Revoke a vulnerability waiver
      operationId: revokeWaiver
      security:
      - bearerAuth: []
      - oidcAuth: []
      parameters:
      - in: path
        name: waiverId
        required: true
        schema:
          type: string
      responses:
        '200':
          description: Waiver revoked
          content:
            application/json:
              schema:
                type: object
                properties:
                  waiverId:
                    type: string
                  status:
                    type: string
                    enum:
                    - REVOKED
                  revokedBy:
                    type: string
                  revokedAt:
                    type: string
                    format: date-time
                required:
                - waiverId
                - status
                - revokedBy
                - revokedAt
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authenticated caller lacks the required RBAC role (operator, admin) or tenant scope
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      description: Requires an authenticated principal mapped by U2 TenancyManager RBAC to the operator, admin role(s) (FR6.2/FR6.3);
        U7 enforces role and tenant scope on every call (FR9.2).
      x-required-roles:
      - operator
      - admin
      x-rbac-authority: U2 — TenancyManager role mapping (operator/admin may change waivers; FR6.2/FR6.3, FR8.7)
components:
  schemas:
    Error:
      type: object
      required:
      - code
      - message
      - requestId
      properties:
        code:
          type: string
        message:
          type: string
        requestId:
          type: string
        details:
          type: object
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
      bearerFormat: JWT
    oidcAuth:
      type: openIdConnect
      openIdConnectUrl: https://auth.svc.cluster.local:8443/.well-known/openid-configuration
```

### Contract 17: AggregationAPI — CLI Contract

```yaml
openapi: 3.0.3
info:
  title: AggregationAPI — CLI Contract
  version: 1.0.0
  x-owner: U7 — AggregationAPI
servers:
- url: https://{externalHost}
  description: Externally reachable ingress/route listener fronting U7 AggregationAPI. The host is assigned per installation;
    TLS terminates at the ingress and the cluster-internal listener remains https://aggregation-api.svc.cluster.local:8443.
  variables:
    externalHost:
      default: monitoring.example.com
      description: Externally resolvable hostname for the organization's monitoring entry point
security:
- bearerAuth: []
- oidcAuth: []
paths:
  /api/v1/clusters/{clusterId}/tenants/{tenantId}/workloads:
    get:
      summary: List workloads for a tenant
      operationId: listWorkloads
      security:
      - bearerAuth: []
      - oidcAuth: []
      parameters:
      - in: path
        name: clusterId
        required: true
        schema:
          type: string
      - in: path
        name: tenantId
        required: true
        schema:
          type: string
      - in: query
        name: page
        schema:
          type: integer
          minimum: 1
          default: 1
      - in: query
        name: pageSize
        schema:
          type: integer
          minimum: 1
          maximum: 1000
          default: 100
      - in: query
        name: sortBy
        schema:
          type: string
          enum:
          - name
          - cpu
          - mem
          - risk
          default: name
      - in: query
        name: sortOrder
        schema:
          type: string
          enum:
          - asc
          - desc
          default: asc
      responses:
        '200':
          description: Workload list with pagination
          content:
            application/json:
              schema:
                type: object
                properties:
                  items:
                    type: array
                    items:
                      type: object
                      properties:
                        name:
                          type: string
                        namespace:
                          type: string
                        replicas:
                          type: string
                        ready:
                          type: string
                        cpu:
                          type: string
                        mem:
                          type: string
                        risk:
                          type: string
                  total:
                    type: integer
                  page:
                    type: integer
                  pageSize:
                    type: integer
                required:
                - items
                - total
                - page
                - pageSize
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authenticated caller lacks the required RBAC role (viewer, operator, admin) or tenant scope
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '429':
          description: Rate limited
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      description: Requires an authenticated principal mapped by U2 TenancyManager RBAC to the viewer, operator, admin role(s)
        (FR6.2/FR6.3); U7 enforces role and tenant scope on every call (FR9.2).
      x-required-roles:
      - viewer
      - operator
      - admin
      x-rbac-authority: U2 — TenancyManager role mapping (viewer/operator/admin, FR6.2/FR6.3)
  /api/v1/clusters/{clusterId}/tenants/{tenantId}/workloads/{workloadId}/telemetry:
    get:
      summary: Get telemetry for a workload
      operationId: getWorkloadTelemetry
      security:
      - bearerAuth: []
      - oidcAuth: []
      parameters:
      - in: path
        name: clusterId
        required: true
        schema:
          type: string
      - in: path
        name: tenantId
        required: true
        schema:
          type: string
      - in: path
        name: workloadId
        required: true
        schema:
          type: string
      - in: query
        name: type
        schema:
          type: string
          enum:
          - metrics
          - logs
          - traces
          - profiles
          - vulnerabilities
      - in: query
        name: startTime
        schema:
          type: string
          format: date-time
      - in: query
        name: endTime
        schema:
          type: string
          format: date-time
      - in: query
        name: step
        schema:
          type: string
          default: 15s
      - in: query
        name: page
        schema:
          type: integer
          minimum: 1
          default: 1
      - in: query
        name: pageSize
        schema:
          type: integer
          minimum: 1
          maximum: 1000
          default: 100
      responses:
        '200':
          description: Telemetry data with pagination
          content:
            application/json:
              schema:
                type: object
                properties:
                  items:
                    type: array
                    items:
                      type: object
                  total:
                    type: integer
                  page:
                    type: integer
                  pageSize:
                    type: integer
                  resultType:
                    type: string
                required:
                - items
                - total
                - page
                - pageSize
                - resultType
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authenticated caller lacks the required RBAC role (viewer, operator, admin) or tenant scope
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '429':
          description: Rate limited
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      description: Requires an authenticated principal mapped by U2 TenancyManager RBAC to the viewer, operator, admin role(s)
        (FR6.2/FR6.3); U7 enforces role and tenant scope on every call (FR9.2).
      x-required-roles:
      - viewer
      - operator
      - admin
      x-rbac-authority: U2 — TenancyManager role mapping (viewer/operator/admin, FR6.2/FR6.3)
  /api/v1/gate/decisions:
    get:
      summary: List vulnerability gate decisions
      operationId: listGateDecisions
      security:
      - bearerAuth: []
      - oidcAuth: []
      parameters:
      - in: query
        name: tenant
        schema:
          type: string
        required: true
        description: Tenant to list gate decisions for. Must match the caller's tenant scope; cross-tenant listing is permitted
          only when the caller has admin role with explicit cross-tenant scope, otherwise the call is rejected with 403 (FR5.5,
          FR9.2).
      - in: query
        name: severity
        schema:
          type: string
          enum:
          - CRITICAL
          - HIGH
          - MEDIUM
          - LOW
          - INFO
      - in: query
        name: decision
        schema:
          type: string
          enum:
          - ALLOWED
          - BLOCKED
          - WAIVED
      - in: query
        name: page
        schema:
          type: integer
          minimum: 1
          default: 1
      - in: query
        name: pageSize
        schema:
          type: integer
          minimum: 1
          maximum: 1000
          default: 100
      responses:
        '200':
          description: Gate decisions list with pagination
          content:
            application/json:
              schema:
                type: object
                properties:
                  items:
                    type: array
                    items:
                      type: object
                      properties:
                        time:
                          type: string
                          format: date-time
                        workload:
                          type: string
                        image:
                          type: string
                        decision:
                          type: string
                          enum:
                          - ALLOWED
                          - BLOCKED
                          - WAIVED
                        reason:
                          type: string
                  total:
                    type: integer
                  page:
                    type: integer
                  pageSize:
                    type: integer
                required:
                - items
                - total
                - page
                - pageSize
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authenticated caller lacks the required RBAC role (viewer, operator, admin) or tenant scope
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '429':
          description: Rate limited
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      description: Requires an authenticated principal mapped by U2 TenancyManager RBAC to the viewer, operator, admin role(s)
        (FR6.2/FR6.3); U7 enforces role and tenant scope on every call (FR9.2).
      x-required-roles:
      - viewer
      - operator
      - admin
      x-rbac-authority: U2 — TenancyManager role mapping (viewer/operator/admin, FR6.2/FR6.3)
  /api/v1/waivers:
    get:
      summary: List vulnerability waivers
      operationId: listWaivers
      security:
      - bearerAuth: []
      - oidcAuth: []
      parameters:
      - in: query
        name: tenant
        schema:
          type: string
        required: true
        description: Tenant to list waivers for. Must match the caller's tenant scope; cross-tenant listing is permitted only
          when the caller has admin role with explicit cross-tenant scope, otherwise the call is rejected with 403 (FR5.5,
          FR9.2).
      - in: query
        name: status
        schema:
          type: string
          enum:
          - ACTIVE
          - EXPIRED
          - REVOKED
      - in: query
        name: page
        schema:
          type: integer
          minimum: 1
          default: 1
      - in: query
        name: pageSize
        schema:
          type: integer
          minimum: 1
          maximum: 1000
          default: 100
      responses:
        '200':
          description: Waiver list with pagination
          content:
            application/json:
              schema:
                type: object
                properties:
                  items:
                    type: array
                    items:
                      type: object
                      properties:
                        waiverId:
                          type: string
                        tenantId:
                          type: string
                        policyId:
                          type: string
                        image:
                          type: string
                        imageDigest:
                          type: string
                        scope:
                          type: string
                        justification:
                          type: string
                        owner:
                          type: string
                        expiresAt:
                          type: string
                          format: date-time
                        status:
                          type: string
                          enum:
                          - ACTIVE
                          - EXPIRED
                          - REVOKED
                  total:
                    type: integer
                  page:
                    type: integer
                  pageSize:
                    type: integer
                required:
                - items
                - total
                - page
                - pageSize
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authenticated caller lacks the required RBAC role (viewer, operator, admin) or tenant scope
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '429':
          description: Rate limited
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      description: Requires an authenticated principal mapped by U2 TenancyManager RBAC to the viewer, operator, admin role(s)
        (FR6.2/FR6.3); U7 enforces role and tenant scope on every call (FR9.2).
      x-required-roles:
      - viewer
      - operator
      - admin
      x-rbac-authority: U2 — TenancyManager role mapping (viewer/operator/admin, FR6.2/FR6.3)
    post:
      summary: Create a time-boxed vulnerability waiver
      operationId: createWaiver
      security:
      - bearerAuth: []
      - oidcAuth: []
      responses:
        '201':
          description: Waiver created
          content:
            application/json:
              schema:
                type: object
                properties:
                  waiverId:
                    type: string
                  tenantId:
                    type: string
                  status:
                    type: string
                    enum:
                    - ACTIVE
                    - EXPIRED
                    - REVOKED
                  createdBy:
                    type: string
                  createdAt:
                    type: string
                    format: date-time
                  expiresAt:
                    type: string
                    format: date-time
                required:
                - waiverId
                - tenantId
                - status
                - createdBy
                - createdAt
                - expiresAt
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authenticated caller lacks the required RBAC role (operator, admin) or tenant scope
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              properties:
                tenantId:
                  type: string
                policyId:
                  type: string
                image:
                  type: string
                imageDigest:
                  type: string
                scope:
                  type: string
                  description: Tenant, namespace, or workload scope covered by the waiver
                justification:
                  type: string
                owner:
                  type: string
                expiresAt:
                  type: string
                  format: date-time
              required:
              - tenantId
              - policyId
              - image
              - scope
              - justification
              - owner
              - expiresAt
      description: Requires an authenticated principal mapped by U2 TenancyManager RBAC to the operator, admin role(s) (FR6.2/FR6.3);
        U7 enforces role and tenant scope on every call (FR9.2).
      x-required-roles:
      - operator
      - admin
      x-rbac-authority: U2 — TenancyManager role mapping (operator/admin may change waivers; FR6.2/FR6.3, FR8.7)
  /api/v1/waivers/{waiverId}:
    delete:
      summary: Revoke a vulnerability waiver
      operationId: revokeWaiver
      security:
      - bearerAuth: []
      - oidcAuth: []
      parameters:
      - in: path
        name: waiverId
        required: true
        schema:
          type: string
      responses:
        '200':
          description: Waiver revoked
          content:
            application/json:
              schema:
                type: object
                properties:
                  waiverId:
                    type: string
                  status:
                    type: string
                    enum:
                    - REVOKED
                  revokedBy:
                    type: string
                  revokedAt:
                    type: string
                    format: date-time
                required:
                - waiverId
                - status
                - revokedBy
                - revokedAt
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authenticated caller lacks the required RBAC role (operator, admin) or tenant scope
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      description: Requires an authenticated principal mapped by U2 TenancyManager RBAC to the operator, admin role(s) (FR6.2/FR6.3);
        U7 enforces role and tenant scope on every call (FR9.2).
      x-required-roles:
      - operator
      - admin
      x-rbac-authority: U2 — TenancyManager role mapping (operator/admin may change waivers; FR6.2/FR6.3, FR8.7)
components:
  schemas:
    Error:
      type: object
      required:
      - code
      - message
      - requestId
      properties:
        code:
          type: string
        message:
          type: string
        requestId:
          type: string
        details:
          type: object
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
      bearerFormat: JWT
    oidcAuth:
      type: openIdConnect
      openIdConnectUrl: https://auth.svc.cluster.local:8443/.well-known/openid-configuration
```

### Contract 18: AggregationAPI — AiRagPipeline Contract

```yaml
openapi: 3.0.3
info:
  title: AggregationAPI — AiRagPipeline Contract
  version: 1.0.0
  x-owner: U7 — AggregationAPI
servers:
- url: https://aggregation-api.svc.cluster.local:8443
security:
- bearerAuth: []
- oidcAuth: []
paths:
  /api/v1/clusters/{clusterId}/tenants/{tenantId}/workloads:
    get:
      summary: List workloads for a tenant
      operationId: listWorkloads
      security:
      - bearerAuth: []
      - oidcAuth: []
      parameters:
      - in: path
        name: clusterId
        required: true
        schema:
          type: string
      - in: path
        name: tenantId
        required: true
        schema:
          type: string
      - in: query
        name: page
        schema:
          type: integer
          minimum: 1
          default: 1
      - in: query
        name: pageSize
        schema:
          type: integer
          minimum: 1
          maximum: 1000
          default: 100
      - in: query
        name: sortBy
        schema:
          type: string
          enum:
          - name
          - cpu
          - mem
          - risk
          default: name
      - in: query
        name: sortOrder
        schema:
          type: string
          enum:
          - asc
          - desc
          default: asc
      responses:
        '200':
          description: Workload list with pagination
          content:
            application/json:
              schema:
                type: object
                properties:
                  items:
                    type: array
                    items:
                      type: object
                      properties:
                        name:
                          type: string
                        namespace:
                          type: string
                        replicas:
                          type: string
                        ready:
                          type: string
                        cpu:
                          type: string
                        mem:
                          type: string
                        risk:
                          type: string
                  total:
                    type: integer
                  page:
                    type: integer
                  pageSize:
                    type: integer
                required:
                - items
                - total
                - page
                - pageSize
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authenticated caller lacks the required RBAC role (viewer, operator, admin) or tenant scope
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '429':
          description: Rate limited
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      description: Requires an authenticated principal mapped by U2 TenancyManager RBAC to the viewer, operator, admin role(s)
        (FR6.2/FR6.3); U7 enforces role and tenant scope on every call (FR9.2).
      x-required-roles:
      - viewer
      - operator
      - admin
      x-rbac-authority: U2 — TenancyManager role mapping (viewer/operator/admin, FR6.2/FR6.3)
  /api/v1/clusters/{clusterId}/tenants/{tenantId}/workloads/{workloadId}/telemetry:
    get:
      summary: Get telemetry for a workload
      operationId: getWorkloadTelemetry
      security:
      - bearerAuth: []
      - oidcAuth: []
      parameters:
      - in: path
        name: clusterId
        required: true
        schema:
          type: string
      - in: path
        name: tenantId
        required: true
        schema:
          type: string
      - in: path
        name: workloadId
        required: true
        schema:
          type: string
      - in: query
        name: type
        schema:
          type: string
          enum:
          - metrics
          - logs
          - traces
          - profiles
          - vulnerabilities
      - in: query
        name: startTime
        schema:
          type: string
          format: date-time
      - in: query
        name: endTime
        schema:
          type: string
          format: date-time
      - in: query
        name: step
        schema:
          type: string
          default: 15s
      - in: query
        name: page
        schema:
          type: integer
          minimum: 1
          default: 1
      - in: query
        name: pageSize
        schema:
          type: integer
          minimum: 1
          maximum: 1000
          default: 100
      responses:
        '200':
          description: Telemetry data with pagination
          content:
            application/json:
              schema:
                type: object
                properties:
                  items:
                    type: array
                    items:
                      type: object
                  total:
                    type: integer
                  page:
                    type: integer
                  pageSize:
                    type: integer
                  resultType:
                    type: string
                required:
                - items
                - total
                - page
                - pageSize
                - resultType
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authenticated caller lacks the required RBAC role (viewer, operator, admin) or tenant scope
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '429':
          description: Rate limited
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      description: Requires an authenticated principal mapped by U2 TenancyManager RBAC to the viewer, operator, admin role(s)
        (FR6.2/FR6.3); U7 enforces role and tenant scope on every call (FR9.2).
      x-required-roles:
      - viewer
      - operator
      - admin
      x-rbac-authority: U2 — TenancyManager role mapping (viewer/operator/admin, FR6.2/FR6.3)
  /api/v1/gate/decisions:
    get:
      summary: List vulnerability gate decisions
      operationId: listGateDecisions
      security:
      - bearerAuth: []
      - oidcAuth: []
      parameters:
      - in: query
        name: tenant
        schema:
          type: string
        required: true
        description: Tenant to list gate decisions for. Must match the caller's tenant scope; cross-tenant listing is permitted
          only when the caller has admin role with explicit cross-tenant scope, otherwise the call is rejected with 403 (FR5.5,
          FR9.2).
      - in: query
        name: severity
        schema:
          type: string
          enum:
          - CRITICAL
          - HIGH
          - MEDIUM
          - LOW
          - INFO
      - in: query
        name: decision
        schema:
          type: string
          enum:
          - ALLOWED
          - BLOCKED
          - WAIVED
      - in: query
        name: page
        schema:
          type: integer
          minimum: 1
          default: 1
      - in: query
        name: pageSize
        schema:
          type: integer
          minimum: 1
          maximum: 1000
          default: 100
      responses:
        '200':
          description: Gate decisions list with pagination
          content:
            application/json:
              schema:
                type: object
                properties:
                  items:
                    type: array
                    items:
                      type: object
                      properties:
                        time:
                          type: string
                          format: date-time
                        workload:
                          type: string
                        image:
                          type: string
                        decision:
                          type: string
                          enum:
                          - ALLOWED
                          - BLOCKED
                          - WAIVED
                        reason:
                          type: string
                  total:
                    type: integer
                  page:
                    type: integer
                  pageSize:
                    type: integer
                required:
                - items
                - total
                - page
                - pageSize
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authenticated caller lacks the required RBAC role (viewer, operator, admin) or tenant scope
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '429':
          description: Rate limited
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      description: Requires an authenticated principal mapped by U2 TenancyManager RBAC to the viewer, operator, admin role(s)
        (FR6.2/FR6.3); U7 enforces role and tenant scope on every call (FR9.2).
      x-required-roles:
      - viewer
      - operator
      - admin
      x-rbac-authority: U2 — TenancyManager role mapping (viewer/operator/admin, FR6.2/FR6.3)
  /api/v1/waivers:
    get:
      summary: List vulnerability waivers
      operationId: listWaivers
      security:
      - bearerAuth: []
      - oidcAuth: []
      parameters:
      - in: query
        name: tenant
        schema:
          type: string
        required: true
        description: Tenant to list waivers for. Must match the caller's tenant scope; cross-tenant listing is permitted only
          when the caller has admin role with explicit cross-tenant scope, otherwise the call is rejected with 403 (FR5.5,
          FR9.2).
      - in: query
        name: status
        schema:
          type: string
          enum:
          - ACTIVE
          - EXPIRED
          - REVOKED
      - in: query
        name: page
        schema:
          type: integer
          minimum: 1
          default: 1
      - in: query
        name: pageSize
        schema:
          type: integer
          minimum: 1
          maximum: 1000
          default: 100
      responses:
        '200':
          description: Waiver list with pagination
          content:
            application/json:
              schema:
                type: object
                properties:
                  items:
                    type: array
                    items:
                      type: object
                      properties:
                        waiverId:
                          type: string
                        tenantId:
                          type: string
                        policyId:
                          type: string
                        image:
                          type: string
                        imageDigest:
                          type: string
                        scope:
                          type: string
                        justification:
                          type: string
                        owner:
                          type: string
                        expiresAt:
                          type: string
                          format: date-time
                        status:
                          type: string
                          enum:
                          - ACTIVE
                          - EXPIRED
                          - REVOKED
                  total:
                    type: integer
                  page:
                    type: integer
                  pageSize:
                    type: integer
                required:
                - items
                - total
                - page
                - pageSize
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authenticated caller lacks the required RBAC role (viewer, operator, admin) or tenant scope
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '429':
          description: Rate limited
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      description: Requires an authenticated principal mapped by U2 TenancyManager RBAC to the viewer, operator, admin role(s)
        (FR6.2/FR6.3); U7 enforces role and tenant scope on every call (FR9.2).
      x-required-roles:
      - viewer
      - operator
      - admin
      x-rbac-authority: U2 — TenancyManager role mapping (viewer/operator/admin, FR6.2/FR6.3)
    post:
      summary: Create a time-boxed vulnerability waiver
      operationId: createWaiver
      security:
      - bearerAuth: []
      - oidcAuth: []
      responses:
        '201':
          description: Waiver created
          content:
            application/json:
              schema:
                type: object
                properties:
                  waiverId:
                    type: string
                  tenantId:
                    type: string
                  status:
                    type: string
                    enum:
                    - ACTIVE
                    - EXPIRED
                    - REVOKED
                  createdBy:
                    type: string
                  createdAt:
                    type: string
                    format: date-time
                  expiresAt:
                    type: string
                    format: date-time
                required:
                - waiverId
                - tenantId
                - status
                - createdBy
                - createdAt
                - expiresAt
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authenticated caller lacks the required RBAC role (operator, admin) or tenant scope
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              properties:
                tenantId:
                  type: string
                policyId:
                  type: string
                image:
                  type: string
                imageDigest:
                  type: string
                scope:
                  type: string
                  description: Tenant, namespace, or workload scope covered by the waiver
                justification:
                  type: string
                owner:
                  type: string
                expiresAt:
                  type: string
                  format: date-time
              required:
              - tenantId
              - policyId
              - image
              - scope
              - justification
              - owner
              - expiresAt
      description: Requires an authenticated principal mapped by U2 TenancyManager RBAC to the operator, admin role(s) (FR6.2/FR6.3);
        U7 enforces role and tenant scope on every call (FR9.2).
      x-required-roles:
      - operator
      - admin
      x-rbac-authority: U2 — TenancyManager role mapping (operator/admin may change waivers; FR6.2/FR6.3, FR8.7)
  /api/v1/waivers/{waiverId}:
    delete:
      summary: Revoke a vulnerability waiver
      operationId: revokeWaiver
      security:
      - bearerAuth: []
      - oidcAuth: []
      parameters:
      - in: path
        name: waiverId
        required: true
        schema:
          type: string
      responses:
        '200':
          description: Waiver revoked
          content:
            application/json:
              schema:
                type: object
                properties:
                  waiverId:
                    type: string
                  status:
                    type: string
                    enum:
                    - REVOKED
                  revokedBy:
                    type: string
                  revokedAt:
                    type: string
                    format: date-time
                required:
                - waiverId
                - status
                - revokedBy
                - revokedAt
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authenticated caller lacks the required RBAC role (operator, admin) or tenant scope
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      description: Requires an authenticated principal mapped by U2 TenancyManager RBAC to the operator, admin role(s) (FR6.2/FR6.3);
        U7 enforces role and tenant scope on every call (FR9.2).
      x-required-roles:
      - operator
      - admin
      x-rbac-authority: U2 — TenancyManager role mapping (operator/admin may change waivers; FR6.2/FR6.3, FR8.7)
components:
  schemas:
    Error:
      type: object
      required:
      - code
      - message
      - requestId
      properties:
        code:
          type: string
        message:
          type: string
        requestId:
          type: string
        details:
          type: object
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
      bearerFormat: JWT
    oidcAuth:
      type: openIdConnect
      openIdConnectUrl: https://auth.svc.cluster.local:8443/.well-known/openid-configuration
```

### Contract 19: Telemetry Summaries — U4 to U10

```yaml
asyncapi: 2.6.0
info:
  title: Telemetry Summaries — U4 to U10
  version: 1.0.0
  x-owner: U4 — OTelPipeline
servers:
- url: kafka://kafka.svc.cluster.local:9092
  protocol: kafka
  description: Streaming ingestion pipeline
channels:
  telemetry.summaries:
    publish:
      x-owner: U4 — OTelPipeline
      operationId: publishTelemetrySummaries
      summary: Publish TelemetrySummaries from U4 — OTelPipeline
      message:
        name: TelemetrySummaries
        payload:
          type: object
          properties:
            tenantId:
              type: string
            clusterId:
              type: string
            namespace:
              type: string
            workloadId:
              type: string
            pod:
              type: string
            metrics:
              type: object
            logs:
              type: array
              items:
                type: object
            traces:
              type: array
              items:
                type: object
            timestamp:
              type: string
          required:
          - tenantId
          - clusterId
          - namespace
          - workloadId
          - pod
    subscribe:
      x-owner: U10 — AiRagPipeline
      operationId: consumeTelemetrySummaries
      summary: Consume TelemetrySummaries by U10 — AiRagPipeline
      message:
        name: TelemetrySummaries
        payload:
          type: object
          properties:
            tenantId:
              type: string
            clusterId:
              type: string
            namespace:
              type: string
            workloadId:
              type: string
            pod:
              type: string
            metrics:
              type: object
            logs:
              type: array
              items:
                type: object
            traces:
              type: array
              items:
                type: object
            timestamp:
              type: string
          required:
          - tenantId
          - clusterId
          - namespace
          - workloadId
          - pod
```

### Contract 20: eBPF Profiles — U11 to U4

```yaml
asyncapi: 2.6.0
info:
  title: eBPF Profiles — U11 to U4
  version: 1.0.0
  x-owner: U11 — EbpfProfiling
servers:
- url: kafka://kafka.svc.cluster.local:9092
  protocol: kafka
  description: Streaming ingestion pipeline
channels:
  ebpf.profiles:
    publish:
      x-owner: U11 — EbpfProfiling
      operationId: publishEbpfProfiles
      summary: Publish EbpfProfiles from U11 — EbpfProfiling
      message:
        name: EbpfProfiles
        payload:
          type: object
          properties:
            tenantId:
              type: string
            clusterId:
              type: string
            namespace:
              type: string
            workloadId:
              type: string
            language:
              type: string
            profileData:
              type: string
            collectedAt:
              type: string
          required:
          - tenantId
          - clusterId
          - namespace
          - workloadId
          - language
    subscribe:
      x-owner: U4 — OTelPipeline
      operationId: consumeEbpfProfiles
      summary: Consume EbpfProfiles by U4 — OTelPipeline
      message:
        name: EbpfProfiles
        payload:
          type: object
          properties:
            tenantId:
              type: string
            clusterId:
              type: string
            namespace:
              type: string
            workloadId:
              type: string
            language:
              type: string
            profileData:
              type: string
            collectedAt:
              type: string
          required:
          - tenantId
          - clusterId
          - namespace
          - workloadId
          - language
```

### Contract 21: Cost Metrics — U4 to U12

```yaml
asyncapi: 2.6.0
info:
  title: Cost Metrics — U4 to U12
  version: 1.0.0
  x-owner: U4 — OTelPipeline
servers:
- url: kafka://kafka.svc.cluster.local:9092
  protocol: kafka
  description: Streaming ingestion pipeline
channels:
  cost.metrics:
    publish:
      x-owner: U4 — OTelPipeline
      operationId: publishCostMetrics
      summary: Publish CostMetrics from U4 — OTelPipeline
      message:
        name: CostMetrics
        payload:
          type: object
          properties:
            tenantId:
              type: string
            clusterId:
              type: string
            namespace:
              type: string
            cpuHours:
              type: number
            memGbHours:
              type: number
            computedAt:
              type: string
          required:
          - tenantId
          - clusterId
          - namespace
    subscribe:
      x-owner: U12 — FinOpsAllocator
      operationId: consumeCostMetrics
      summary: Consume CostMetrics by U12 — FinOpsAllocator
      message:
        name: CostMetrics
        payload:
          type: object
          properties:
            tenantId:
              type: string
            clusterId:
              type: string
            namespace:
              type: string
            cpuHours:
              type: number
            memGbHours:
              type: number
            computedAt:
              type: string
          required:
          - tenantId
          - clusterId
          - namespace
```

### Contract 22: Namespace Ownership

```yaml
openapi: 3.0.3
info:
  title: TenancyManager Namespace Ownership API
  version: 0.1.0-alpha.1
  x-owner: U2 — TenancyManager
servers:
- url: https://tenancy-manager.svc.cluster.local:8443
security:
- bearerAuth: []
- oidcAuth: []
paths:
  /api/v1/tenancy/namespaces/{namespace}/ownership:
    get:
      summary: Get namespace ownership and tenant quota
      operationId: getNamespaceOwnership
      security:
      - bearerAuth: []
      - oidcAuth: []
      parameters:
      - in: path
        name: namespace
        required: true
        schema:
          type: string
      responses:
        '200':
          description: Namespace ownership
          content:
            application/json:
              schema:
                type: object
                properties:
                  namespace:
                    type: string
                  tenantId:
                    type: string
                  owned:
                    type: boolean
                  quotas:
                    type: object
                  labels:
                    type: object
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authorization or tenant isolation violation
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
components:
  schemas:
    Error:
      type: object
      required:
      - code
      - message
      - requestId
      properties:
        code:
          type: string
        message:
          type: string
        requestId:
          type: string
        details:
          type: object
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
      bearerFormat: JWT
    oidcAuth:
      type: openIdConnect
      openIdConnectUrl: https://auth.svc.cluster.local:8443/.well-known/openid-configuration
```

### Contract 23: CNI/CSI Metrics — U13 to U4

```yaml
asyncapi: 2.6.0
info:
  title: CNI/CSI Metrics — U13 to U4
  version: 1.0.0
  x-owner: U13 — CniCsiAdapters
servers:
- url: kafka://kafka.svc.cluster.local:9092
  protocol: kafka
  description: Streaming ingestion pipeline
channels:
  cni.csi.metrics:
    publish:
      x-owner: U13 — CniCsiAdapters
      operationId: publishCniCsiMetrics
      summary: Publish CniCsiMetrics from U13 — CniCsiAdapters
      message:
        name: CniCsiMetrics
        payload:
          type: object
          properties:
            tenantId:
              type: string
            clusterId:
              type: string
            namespace:
              type: string
            node:
              type: string
            adapterType:
              type: string
              enum:
              - cilium
              - calico
              - rook-ceph
            metrics:
              type: object
            timestamp:
              type: string
          required:
          - tenantId
          - clusterId
          - namespace
          - adapterType
          - metrics
    subscribe:
      x-owner: U4 — OTelPipeline
      operationId: consumeCniCsiMetrics
      summary: Consume CniCsiMetrics by U4 — OTelPipeline
      message:
        name: CniCsiMetrics
        payload:
          type: object
          properties:
            tenantId:
              type: string
            clusterId:
              type: string
            namespace:
              type: string
            node:
              type: string
            adapterType:
              type: string
              enum:
              - cilium
              - calico
              - rook-ceph
            metrics:
              type: object
            timestamp:
              type: string
          required:
          - tenantId
          - clusterId
          - namespace
          - adapterType
          - metrics
```

### Contract 24: Gate Decisions — U6 to U14

```yaml
asyncapi: 2.6.0
info:
  title: Gate Decisions — U6 to U14
  version: 1.0.0
  x-owner: U6 — VulnerabilityGate
servers:
- url: kafka://kafka.svc.cluster.local:9092
  protocol: kafka
  description: Streaming ingestion pipeline
channels:
  gate.decisions.async:
    publish:
      x-owner: U6 — VulnerabilityGate
      operationId: publishGateDecisions
      summary: Publish GateDecision from U6 — VulnerabilityGate
      message:
        name: GateDecision
        payload:
          type: object
          properties:
            eventType:
              type: string
              enum:
              - GATE_DECISION
              - WAIVER_CREATED
              - WAIVER_REVOKED
              - WAIVER_EXPIRED
            tenantId:
              type: string
            clusterId:
              type: string
            namespace:
              type: string
            workload:
              type: string
            pod:
              type: string
            image:
              type: string
            imageDigest:
              type: string
            actor:
              type: object
              required:
              - kind
              - name
              properties:
                kind:
                  type: string
                name:
                  type: string
            policyId:
              type: string
            decision:
              type: string
              enum:
              - ALLOWED
              - BLOCKED
              - WAIVED
            reason:
              type: string
            inputs:
              type: object
            waiver:
              type: object
              required:
              - waiverId
              - image
              - policyId
              - justification
              - owner
              - scope
              - expiresAt
              - status
              properties:
                waiverId:
                  type: string
                image:
                  type: string
                policyId:
                  type: string
                justification:
                  type: string
                owner:
                  type: string
                scope:
                  type: string
                expiresAt:
                  type: string
                status:
                  type: string
                  enum:
                  - ACTIVE
                  - EXPIRED
                  - REVOKED
            timestamp:
              type: string
          required:
          - eventType
          - tenantId
          - clusterId
          - namespace
          - workload
          - image
          - imageDigest
          - actor
          - policyId
          - decision
          - timestamp
    subscribe:
      x-owner: U14 — ComplianceMapper
      operationId: consumeGateDecisions
      summary: Consume GateDecision by U14 — ComplianceMapper
      message:
        name: GateDecision
        payload:
          type: object
          properties:
            eventType:
              type: string
              enum:
              - GATE_DECISION
              - WAIVER_CREATED
              - WAIVER_REVOKED
              - WAIVER_EXPIRED
            tenantId:
              type: string
            clusterId:
              type: string
            namespace:
              type: string
            workload:
              type: string
            pod:
              type: string
            image:
              type: string
            imageDigest:
              type: string
            actor:
              type: object
              required:
              - kind
              - name
              properties:
                kind:
                  type: string
                name:
                  type: string
            policyId:
              type: string
            decision:
              type: string
              enum:
              - ALLOWED
              - BLOCKED
              - WAIVED
            reason:
              type: string
            inputs:
              type: object
            waiver:
              type: object
              required:
              - waiverId
              - image
              - policyId
              - justification
              - owner
              - scope
              - expiresAt
              - status
              properties:
                waiverId:
                  type: string
                image:
                  type: string
                policyId:
                  type: string
                justification:
                  type: string
                owner:
                  type: string
                scope:
                  type: string
                expiresAt:
                  type: string
                status:
                  type: string
                  enum:
                  - ACTIVE
                  - EXPIRED
                  - REVOKED
            timestamp:
              type: string
          required:
          - eventType
          - tenantId
          - clusterId
          - namespace
          - workload
          - image
          - imageDigest
          - actor
          - policyId
          - decision
          - timestamp
```

### Contract 25: Policy Decisions — U5 to U14

```yaml
asyncapi: 2.6.0
info:
  title: Policy Decisions — U5 to U14
  version: 1.0.0
  x-owner: U5 — SecurityPolicyEngine
servers:
- url: kafka://kafka.svc.cluster.local:9092
  protocol: kafka
  description: Streaming ingestion pipeline
channels:
  policy.decisions.async:
    publish:
      x-owner: U5 — SecurityPolicyEngine
      operationId: publishPolicyDecisions
      summary: Publish PolicyDecision from U5 — SecurityPolicyEngine
      message:
        name: PolicyDecision
        payload:
          type: object
          properties:
            tenantId:
              type: string
            clusterId:
              type: string
            namespace:
              type: string
            workload:
              type: string
            pod:
              type: string
            actor:
              type: object
              required:
              - kind
              - name
              properties:
                kind:
                  type: string
                name:
                  type: string
            policyId:
              type: string
            policyVersion:
              type: string
            action:
              type: string
            decision:
              type: string
            reason:
              type: string
            inputs:
              type: object
            timestamp:
              type: string
          required:
          - tenantId
          - clusterId
          - namespace
          - workload
          - actor
          - policyId
          - decision
          - timestamp
    subscribe:
      x-owner: U14 — ComplianceMapper
      operationId: consumePolicyDecisions
      summary: Consume PolicyDecision by U14 — ComplianceMapper
      message:
        name: PolicyDecision
        payload:
          type: object
          properties:
            tenantId:
              type: string
            clusterId:
              type: string
            namespace:
              type: string
            workload:
              type: string
            pod:
              type: string
            actor:
              type: object
              required:
              - kind
              - name
              properties:
                kind:
                  type: string
                name:
                  type: string
            policyId:
              type: string
            policyVersion:
              type: string
            action:
              type: string
            decision:
              type: string
            reason:
              type: string
            inputs:
              type: object
            timestamp:
              type: string
          required:
          - tenantId
          - clusterId
          - namespace
          - workload
          - actor
          - policyId
          - decision
          - timestamp
```

### Contract 26: Tenant Scope for Retention and Deletion

```yaml
openapi: 3.0.3
info:
  title: TenancyManager Tenant Scope API
  version: 0.1.0-alpha.1
  x-owner: U2 — TenancyManager
servers:
- url: https://tenancy-manager.svc.cluster.local:8443
security:
- bearerAuth: []
- oidcAuth: []
paths:
  /api/v1/tenancy/tenants/{tenantId}/scope:
    get:
      summary: Get tenant data scope for retention and deletion
      operationId: getTenantScope
      security:
      - bearerAuth: []
      - oidcAuth: []
      parameters:
      - in: path
        name: tenantId
        required: true
        schema:
          type: string
      responses:
        '200':
          description: Tenant scope
          content:
            application/json:
              schema:
                type: object
                properties:
                  tenantId:
                    type: string
                  namespaces:
                    type: array
                    items:
                      type: string
                  retention:
                    type: object
                    properties:
                      metricsDays:
                        type: integer
                      logsDays:
                        type: integer
                      tracesDays:
                        type: integer
                  deletion:
                    type: object
                    properties:
                      requested:
                        type: boolean
                      status:
                        type: string
                  dataClassification:
                    type: array
                    items:
                      type: string
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authorization or tenant isolation violation
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
components:
  schemas:
    Error:
      type: object
      required:
      - code
      - message
      - requestId
      properties:
        code:
          type: string
        message:
          type: string
        requestId:
          type: string
        details:
          type: object
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
      bearerFormat: JWT
    oidcAuth:
      type: openIdConnect
      openIdConnectUrl: https://auth.svc.cluster.local:8443/.well-known/openid-configuration
```

### Contract 27: Compliance Evidence Push — U7 to U14

```yaml
asyncapi: 2.6.0
info:
  title: Compliance Evidence Push — U7 to U14
  version: 1.0.0
  x-owner: U7 — AggregationAPI
servers:
- url: kafka://kafka.svc.cluster.local:9092
  protocol: kafka
  description: Streaming ingestion pipeline
channels:
  compliance.evidence.push:
    publish:
      x-owner: U7 — AggregationAPI
      operationId: publishComplianceEvidence
      summary: Publish ComplianceEvidence from U7 — AggregationAPI
      message:
        name: ComplianceEvidence
        payload:
          type: object
          properties:
            tenantId:
              type: string
            controlId:
              type: string
            evidenceRefs:
              type: array
              items:
                type: string
            status:
              type: string
            timestamp:
              type: string
          required:
          - tenantId
          - controlId
          - status
    subscribe:
      x-owner: U14 — ComplianceMapper
      operationId: consumeComplianceEvidence
      summary: Consume ComplianceEvidence by U14 — ComplianceMapper
      message:
        name: ComplianceEvidence
        payload:
          type: object
          properties:
            tenantId:
              type: string
            controlId:
              type: string
            evidenceRefs:
              type: array
              items:
                type: string
            status:
              type: string
            timestamp:
              type: string
          required:
          - tenantId
          - controlId
          - status
```

### Contract 28: Build Manifest (Shared Schema)

```yaml
contract: U1 -> U15 build manifest
format: shared-schema
version: 0.1.0-alpha.1
x-owner: U1 — OperatorCore
consumer: U15 — DistributionPackager
delivery: async, build-time CI artifact handoff
artifacts:
- name: operator-image
  kind: container-image
  fields:
  - repository
  - digest
  - version
  - sbomRef
  - signatureRef
- name: crds
  kind: kubernetes-manifests
  fields:
  - group
  - version
  - kinds
- name: rbac
  kind: kubernetes-manifests
  fields:
  - manifestPath
  - rules
- name: webhook-manifests
  kind: kubernetes-manifests
  fields:
  - webhookName
  - failurePolicy
  - timeoutSeconds
- name: olm-bundle
  kind: olm-bundle
  fields:
  - csv
  - crdPaths
  - channels
  - packageName
signing:
  digestAlgorithm: sha256
  provenance: slsa
  sbomFormat: cyclonedx
compatibility:
  versioning: semver
  versionLabels: GA APIs use 1.0.0 / Kubernetes v1; pre-1.0 APIs use 0.1.0-alpha.1 / Kubernetes v1alpha1
  additiveChanges: new fields are optional; consumers ignore unknown fields
  breakingChanges: major version bump (semver) for GA 1.x APIs; pre-1.0 alpha APIs advance the pre-release version (for example
    0.1.0-alpha.1 to 0.2.0-alpha.1) with a deprecation period before removal
```

### Contract 29: AggregationAPI — External API Boundary

```yaml
openapi: 3.0.3
info:
  title: AggregationAPI — External API Boundary
  version: 1.0.0
  x-owner: U7 — AggregationAPI
servers:
- url: https://{externalHost}
  description: Externally reachable ingress/route listener fronting U7 AggregationAPI. The host is assigned per installation;
    TLS terminates at the ingress and the cluster-internal listener remains https://aggregation-api.svc.cluster.local:8443.
  variables:
    externalHost:
      default: monitoring.example.com
      description: Externally resolvable hostname for the organization's monitoring entry point
security:
- bearerAuth: []
- oidcAuth: []
paths:
  /api/v1/clusters/{clusterId}/tenants/{tenantId}/workloads:
    get:
      summary: List workloads for a tenant
      operationId: listWorkloads
      security:
      - bearerAuth: []
      - oidcAuth: []
      parameters:
      - in: path
        name: clusterId
        required: true
        schema:
          type: string
      - in: path
        name: tenantId
        required: true
        schema:
          type: string
      - in: query
        name: page
        schema:
          type: integer
          minimum: 1
          default: 1
      - in: query
        name: pageSize
        schema:
          type: integer
          minimum: 1
          maximum: 1000
          default: 100
      - in: query
        name: sortBy
        schema:
          type: string
          enum:
          - name
          - cpu
          - mem
          - risk
          default: name
      - in: query
        name: sortOrder
        schema:
          type: string
          enum:
          - asc
          - desc
          default: asc
      responses:
        '200':
          description: Workload list with pagination
          content:
            application/json:
              schema:
                type: object
                properties:
                  items:
                    type: array
                    items:
                      type: object
                      properties:
                        name:
                          type: string
                        namespace:
                          type: string
                        replicas:
                          type: string
                        ready:
                          type: string
                        cpu:
                          type: string
                        mem:
                          type: string
                        risk:
                          type: string
                  total:
                    type: integer
                  page:
                    type: integer
                  pageSize:
                    type: integer
                required:
                - items
                - total
                - page
                - pageSize
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authenticated caller lacks the required RBAC role (viewer, operator, admin) or tenant scope
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '429':
          description: Rate limited
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      description: Requires an authenticated principal mapped by U2 TenancyManager RBAC to the viewer, operator, admin role(s)
        (FR6.2/FR6.3); U7 enforces role and tenant scope on every call (FR9.2).
      x-required-roles:
      - viewer
      - operator
      - admin
      x-rbac-authority: U2 — TenancyManager role mapping (viewer/operator/admin, FR6.2/FR6.3)
  /api/v1/clusters/{clusterId}/tenants/{tenantId}/workloads/{workloadId}/telemetry:
    get:
      summary: Get telemetry for a workload
      operationId: getWorkloadTelemetry
      security:
      - bearerAuth: []
      - oidcAuth: []
      parameters:
      - in: path
        name: clusterId
        required: true
        schema:
          type: string
      - in: path
        name: tenantId
        required: true
        schema:
          type: string
      - in: path
        name: workloadId
        required: true
        schema:
          type: string
      - in: query
        name: type
        schema:
          type: string
          enum:
          - metrics
          - logs
          - traces
          - profiles
          - vulnerabilities
      - in: query
        name: startTime
        schema:
          type: string
          format: date-time
      - in: query
        name: endTime
        schema:
          type: string
          format: date-time
      - in: query
        name: step
        schema:
          type: string
          default: 15s
      - in: query
        name: page
        schema:
          type: integer
          minimum: 1
          default: 1
      - in: query
        name: pageSize
        schema:
          type: integer
          minimum: 1
          maximum: 1000
          default: 100
      responses:
        '200':
          description: Telemetry data with pagination
          content:
            application/json:
              schema:
                type: object
                properties:
                  items:
                    type: array
                    items:
                      type: object
                  total:
                    type: integer
                  page:
                    type: integer
                  pageSize:
                    type: integer
                  resultType:
                    type: string
                required:
                - items
                - total
                - page
                - pageSize
                - resultType
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authenticated caller lacks the required RBAC role (viewer, operator, admin) or tenant scope
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '429':
          description: Rate limited
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      description: Requires an authenticated principal mapped by U2 TenancyManager RBAC to the viewer, operator, admin role(s)
        (FR6.2/FR6.3); U7 enforces role and tenant scope on every call (FR9.2).
      x-required-roles:
      - viewer
      - operator
      - admin
      x-rbac-authority: U2 — TenancyManager role mapping (viewer/operator/admin, FR6.2/FR6.3)
  /api/v1/gate/decisions:
    get:
      summary: List vulnerability gate decisions
      operationId: listGateDecisions
      security:
      - bearerAuth: []
      - oidcAuth: []
      parameters:
      - in: query
        name: tenant
        schema:
          type: string
        required: true
        description: Tenant to list gate decisions for. Must match the caller's tenant scope; cross-tenant listing is permitted
          only when the caller has admin role with explicit cross-tenant scope, otherwise the call is rejected with 403 (FR5.5,
          FR9.2).
      - in: query
        name: severity
        schema:
          type: string
          enum:
          - CRITICAL
          - HIGH
          - MEDIUM
          - LOW
          - INFO
      - in: query
        name: decision
        schema:
          type: string
          enum:
          - ALLOWED
          - BLOCKED
          - WAIVED
      - in: query
        name: page
        schema:
          type: integer
          minimum: 1
          default: 1
      - in: query
        name: pageSize
        schema:
          type: integer
          minimum: 1
          maximum: 1000
          default: 100
      responses:
        '200':
          description: Gate decisions list with pagination
          content:
            application/json:
              schema:
                type: object
                properties:
                  items:
                    type: array
                    items:
                      type: object
                      properties:
                        time:
                          type: string
                          format: date-time
                        workload:
                          type: string
                        image:
                          type: string
                        decision:
                          type: string
                          enum:
                          - ALLOWED
                          - BLOCKED
                          - WAIVED
                        reason:
                          type: string
                  total:
                    type: integer
                  page:
                    type: integer
                  pageSize:
                    type: integer
                required:
                - items
                - total
                - page
                - pageSize
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authenticated caller lacks the required RBAC role (viewer, operator, admin) or tenant scope
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '429':
          description: Rate limited
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      description: Requires an authenticated principal mapped by U2 TenancyManager RBAC to the viewer, operator, admin role(s)
        (FR6.2/FR6.3); U7 enforces role and tenant scope on every call (FR9.2).
      x-required-roles:
      - viewer
      - operator
      - admin
      x-rbac-authority: U2 — TenancyManager role mapping (viewer/operator/admin, FR6.2/FR6.3)
  /api/v1/waivers:
    get:
      summary: List vulnerability waivers
      operationId: listWaivers
      security:
      - bearerAuth: []
      - oidcAuth: []
      parameters:
      - in: query
        name: tenant
        schema:
          type: string
        required: true
        description: Tenant to list waivers for. Must match the caller's tenant scope; cross-tenant listing is permitted only
          when the caller has admin role with explicit cross-tenant scope, otherwise the call is rejected with 403 (FR5.5,
          FR9.2).
      - in: query
        name: status
        schema:
          type: string
          enum:
          - ACTIVE
          - EXPIRED
          - REVOKED
      - in: query
        name: page
        schema:
          type: integer
          minimum: 1
          default: 1
      - in: query
        name: pageSize
        schema:
          type: integer
          minimum: 1
          maximum: 1000
          default: 100
      responses:
        '200':
          description: Waiver list with pagination
          content:
            application/json:
              schema:
                type: object
                properties:
                  items:
                    type: array
                    items:
                      type: object
                      properties:
                        waiverId:
                          type: string
                        tenantId:
                          type: string
                        policyId:
                          type: string
                        image:
                          type: string
                        imageDigest:
                          type: string
                        scope:
                          type: string
                        justification:
                          type: string
                        owner:
                          type: string
                        expiresAt:
                          type: string
                          format: date-time
                        status:
                          type: string
                          enum:
                          - ACTIVE
                          - EXPIRED
                          - REVOKED
                  total:
                    type: integer
                  page:
                    type: integer
                  pageSize:
                    type: integer
                required:
                - items
                - total
                - page
                - pageSize
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authenticated caller lacks the required RBAC role (viewer, operator, admin) or tenant scope
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '429':
          description: Rate limited
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      description: Requires an authenticated principal mapped by U2 TenancyManager RBAC to the viewer, operator, admin role(s)
        (FR6.2/FR6.3); U7 enforces role and tenant scope on every call (FR9.2).
      x-required-roles:
      - viewer
      - operator
      - admin
      x-rbac-authority: U2 — TenancyManager role mapping (viewer/operator/admin, FR6.2/FR6.3)
    post:
      summary: Create a time-boxed vulnerability waiver
      operationId: createWaiver
      security:
      - bearerAuth: []
      - oidcAuth: []
      responses:
        '201':
          description: Waiver created
          content:
            application/json:
              schema:
                type: object
                properties:
                  waiverId:
                    type: string
                  tenantId:
                    type: string
                  status:
                    type: string
                    enum:
                    - ACTIVE
                    - EXPIRED
                    - REVOKED
                  createdBy:
                    type: string
                  createdAt:
                    type: string
                    format: date-time
                  expiresAt:
                    type: string
                    format: date-time
                required:
                - waiverId
                - tenantId
                - status
                - createdBy
                - createdAt
                - expiresAt
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authenticated caller lacks the required RBAC role (operator, admin) or tenant scope
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              properties:
                tenantId:
                  type: string
                policyId:
                  type: string
                image:
                  type: string
                imageDigest:
                  type: string
                scope:
                  type: string
                  description: Tenant, namespace, or workload scope covered by the waiver
                justification:
                  type: string
                owner:
                  type: string
                expiresAt:
                  type: string
                  format: date-time
              required:
              - tenantId
              - policyId
              - image
              - scope
              - justification
              - owner
              - expiresAt
      description: Requires an authenticated principal mapped by U2 TenancyManager RBAC to the operator, admin role(s) (FR6.2/FR6.3);
        U7 enforces role and tenant scope on every call (FR9.2).
      x-required-roles:
      - operator
      - admin
      x-rbac-authority: U2 — TenancyManager role mapping (operator/admin may change waivers; FR6.2/FR6.3, FR8.7)
  /api/v1/waivers/{waiverId}:
    delete:
      summary: Revoke a vulnerability waiver
      operationId: revokeWaiver
      security:
      - bearerAuth: []
      - oidcAuth: []
      parameters:
      - in: path
        name: waiverId
        required: true
        schema:
          type: string
      responses:
        '200':
          description: Waiver revoked
          content:
            application/json:
              schema:
                type: object
                properties:
                  waiverId:
                    type: string
                  status:
                    type: string
                    enum:
                    - REVOKED
                  revokedBy:
                    type: string
                  revokedAt:
                    type: string
                    format: date-time
                required:
                - waiverId
                - status
                - revokedBy
                - revokedAt
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authenticated caller lacks the required RBAC role (operator, admin) or tenant scope
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      description: Requires an authenticated principal mapped by U2 TenancyManager RBAC to the operator, admin role(s) (FR6.2/FR6.3);
        U7 enforces role and tenant scope on every call (FR9.2).
      x-required-roles:
      - operator
      - admin
      x-rbac-authority: U2 — TenancyManager role mapping (operator/admin may change waivers; FR6.2/FR6.3, FR8.7)
components:
  schemas:
    Error:
      type: object
      required:
      - code
      - message
      - requestId
      properties:
        code:
          type: string
        message:
          type: string
        requestId:
          type: string
        details:
          type: object
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
      bearerFormat: JWT
    oidcAuth:
      type: openIdConnect
      openIdConnectUrl: https://auth.svc.cluster.local:8443/.well-known/openid-configuration
```

### Contract 30: CLI Interface

```yaml
contract: CLI Interface
format: shared-schema
version: 0.1.0-alpha.1
x-owner: U9 — CLI
consumer: 'External: terminal users, CI scripts'
runtime:
  kind: local-binary
  description: The CLI is a local executable, not a network listener. Every command calls the U7 AggregationAPI external endpoint
    (Contract 29) using kubeconfig or OIDC credentials (FR6.3/FR11).
upstreamAPI: Contract 29 — AggregationAPI External API Boundary
commands:
- name: workloads list
  invocation: monitoring-ctl workloads list --cluster <clusterId> --tenant <tenantId> [--page N] [--page-size N] [--output
    table|json|yaml]
  mapsTo: GET /api/v1/clusters/{clusterId}/tenants/{tenantId}/workloads
  requiredRoles:
  - viewer
  - operator
  - admin
  output:
    json:
      type: object
      required:
      - items
      - total
      - page
      - pageSize
      properties:
        items:
          type: array
          items:
            type: object
            properties:
              name:
                type: string
              namespace:
                type: string
              replicas:
                type: string
              ready:
                type: string
              cpu:
                type: string
              mem:
                type: string
              risk:
                type: string
        total:
          type: integer
        page:
          type: integer
        pageSize:
          type: integer
- name: telemetry get
  invocation: monitoring-ctl telemetry get --cluster <clusterId> --tenant <tenantId> --workload <workloadId> [--type metrics|logs|traces|profiles|vulnerabilities]
    [--output table|json|yaml]
  mapsTo: GET /api/v1/clusters/{clusterId}/tenants/{tenantId}/workloads/{workloadId}/telemetry
  requiredRoles:
  - viewer
  - operator
  - admin
- name: gate decisions list
  invocation: monitoring-ctl gate decisions list --tenant <tenantId> [--severity <severity>] [--decision ALLOWED|BLOCKED|WAIVED]
    [--output table|json|yaml]
  mapsTo: GET /api/v1/gate/decisions
  requiredRoles:
  - viewer
  - operator
  - admin
- name: waivers list
  invocation: monitoring-ctl waivers list --tenant <tenantId> [--status ACTIVE|EXPIRED|REVOKED] [--output table|json|yaml]
  mapsTo: GET /api/v1/waivers
  requiredRoles:
  - viewer
  - operator
  - admin
- name: waivers create
  invocation: monitoring-ctl waivers create --tenant <tenantId> --owner <owner> --policy <policyId> --image <imageRef> --scope
    <scope> --expires <RFC3339> --justification <text>
  mapsTo: POST /api/v1/waivers on AggregationAPI (Contract 29); U7 routes the write to U6 VulnerabilityGate
  requiredRoles:
  - operator
  - admin
  requiresExplicitConfirmation: true
  auditTrail: U6 emits WAIVER_CREATED / WAIVER_REVOKED / WAIVER_EXPIRED events on Contract 24 (gate.decisions.async) to U14
    ComplianceMapper for the immutable audit trail
- name: waivers revoke
  invocation: monitoring-ctl waivers revoke --waiver <waiverId>
  mapsTo: DELETE /api/v1/waivers/{waiverId}
  requiredRoles:
  - operator
  - admin
  requiresExplicitConfirmation: true
  auditTrail: U6 emits WAIVER_REVOKED on Contract 24 (gate.decisions.async) to U14 ComplianceMapper
outputFormats:
- table
- json
- yaml
exitCodes:
  '0': success
  '1': invalid usage or validation error (maps AggregationAPI 400)
  '2': forbidden or tenant isolation violation (maps AggregationAPI 403)
  '3': rate limited (maps AggregationAPI 429)
  '4': server or connection error
accessibility:
  keyboardFirst: true
  ansiCursorRepositioning: false
  screenReaderFriendly: true
  shellCompletion:
  - bash
  - zsh
  - fish
destructiveOperations:
  requireExplicitConfirmation: true
```

### Contract 31: External LLM Providers

```yaml
openapi: 3.0.3
info:
  title: External LLM Provider Interface (consumed by U10)
  version: 0.1.0-alpha.1
  x-owner: U10 — AiRagPipeline
  description: 'Contract direction: U10 — AiRagPipeline is the CONSUMER; the external LLM/embedding provider is the PROVIDER.
    U10 discovers the local OpenAI-compatible endpoint or the optional remote provider endpoint through its pluggable provider
    settings (FR12.1). Air-gapped mode disables the remote server and uses only the local endpoint (FR12.4, NFR11.3).'
servers:
- url: https://{localProviderHost}/v1
  description: 'Local OpenAI-compatible LLM/embedding endpoint (in-cluster or air-gapped mirror; FR12.2/FR12.4/NFR11.3). Auth:
    static bearer token or mTLS client certificate from a Kubernetes Secret configured on U10.'
  variables:
    localProviderHost:
      default: llm-provider.svc.cluster.local:8443
      description: Local OpenAI-compatible endpoint host and port
- url: https://{remoteProviderHost}/v1
  description: 'Optional remotely hosted LLM/embedding provider API (disabled by default in local/air-gapped mode; FR12.1/FR12.4).
    Auth: provider API key from a Kubernetes Secret.'
  variables:
    remoteProviderHost:
      default: api.llm-provider.example.com
      description: Hostname of the optional remote provider
security:
- providerApiKey: []
paths:
  /chat/completions:
    post:
      summary: Request a chat completion from the configured LLM provider
      operationId: requestChatCompletion
      security:
      - providerApiKey: []
      responses:
        '200':
          description: Chat completion response
          content:
            application/json:
              schema:
                type: object
                properties:
                  model:
                    type: string
                  choices:
                    type: array
                    items:
                      type: object
                      properties:
                        index:
                          type: integer
                        message:
                          type: object
                        finishReason:
                          type: string
                  usage:
                    type: object
                    properties:
                      promptTokens:
                        type: integer
                      completionTokens:
                        type: integer
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authorization or tenant isolation violation
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              properties:
                model:
                  type: string
                messages:
                  type: array
                  items:
                    type: object
                    properties:
                      role:
                        type: string
                        enum:
                        - system
                        - user
                        - assistant
                      content:
                        type: string
                maxTokens:
                  type: integer
                temperature:
                  type: number
              required:
              - model
              - messages
      x-provider-direction: U10 — AiRagPipeline consumes the external LLM/embedding provider
      x-credential-mechanisms:
        local: static bearer token or mTLS client certificate from Kubernetes Secret; local OpenAI-compatible endpoint
        remote: provider API key from Kubernetes Secret; optional remote endpoint disabled in air-gapped mode
  /embeddings:
    post:
      summary: Request embeddings from the configured embedding provider
      operationId: requestEmbeddings
      security:
      - providerApiKey: []
      responses:
        '200':
          description: Embedding response
          content:
            application/json:
              schema:
                type: object
                properties:
                  model:
                    type: string
                  data:
                    type: array
                    items:
                      type: object
                      properties:
                        index:
                          type: integer
                        embedding:
                          type: array
                          items:
                            type: number
                  usage:
                    type: object
                    properties:
                      promptTokens:
                        type: integer
        '400':
          description: Bad request — invalid input or filter parameters
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '403':
          description: Forbidden — authorization or tenant isolation violation
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
        '404':
          description: Not found
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Error'
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              properties:
                model:
                  type: string
                input:
                  type: array
                  items:
                    type: string
              required:
              - model
              - input
      x-provider-direction: U10 — AiRagPipeline consumes the external LLM/embedding provider
      x-credential-mechanisms:
        local: static bearer token or mTLS client certificate from Kubernetes Secret; local OpenAI-compatible endpoint
        remote: provider API key from Kubernetes Secret; optional remote endpoint disabled in air-gapped mode
components:
  schemas:
    Error:
      type: object
      required:
      - code
      - message
      - requestId
      properties:
        code:
          type: string
        message:
          type: string
        requestId:
          type: string
        details:
          type: object
  securitySchemes:
    providerApiKey:
      type: apiKey
      in: header
      name: Authorization
      description: 'Provider API key/bearer token from a Kubernetes Secret. Remote provider: required provider API key. Local
        OpenAI-compatible endpoint: static bearer token or mTLS client certificate configured in U10 provider settings.'
```

### Contract 32: eBPF Kernel Interface

```yaml
contract: eBPF kernel/BTF interface
format: shared-schema
version: 0.1.0-alpha.1
x-owner: U11 — EbpfProfiling
consumer: 'External: kernel/BTF interface'
interfaceKind: kernel-feature-requirement
description: External contract between U11 and the Linux kernel/BTF subsystem; not an HTTP service. Profiles captured here
  are emitted to U4 on Contract 20 (ebpf.profiles AsyncAPI channel).
kernelRequirements:
  linuxKernelMinimum: '5.4'
  btfRequired: true
  btfSource: /sys/kernel/btf/vmlinux (or vmlinux BTF file)
  architectures:
  - x86_64
  - arm64
  requiredCapabilities:
  - bpf
  - perf_event_open
  - BPF_MAP_TYPE_PERF_EVENT_ARRAY
  - BPF_PROG_TYPE_KPROBE
  - BPF_PROG_TYPE_TRACEPOINT
  - BTF_CO-RE relocation
  probeTypes:
  - kprobe
  - uprobe
  - tracepoint
  - perf_event
  languagesSupported:
  - java
  - python
  - go
  - rust
privileges:
  deployment: Separately scoped DaemonSet with minimal privileges (CAP_BPF, CAP_PERFMON or equivalent), isolated from the
    operator control plane (FR7.6, ADR-005)
  hostAccess:
  - /sys/kernel/btf/vmlinux read-only
  - procfs/perf events
  runtimePolicy:
  - minimal base image
  - non-root
  - read-only root filesystem
  - privileged only for this separately scoped DaemonSet
gracefulDegradation:
  triggerWhen:
  - kernel < 5.4
  - BTF unavailable
  - CO-RE relocation unsupported
  - required capability absent
  fallback: Switch to OTel SDK instrumentation and report reduced/unsupported profiling capability
  signalling: U11 reports degraded profiling status through Contract 13 status metadata (conditions/phase) and Operator Events
  mustNotFail: Must not crash nodes, block the monitoring stack, or block workload admission (NFR6.2, FR13.3)
isolation:
  failureIsolation: eBPF agent failure affects only profiling; operator core, monitoring, and admission paths remain unaffected
  securityBoundary: Agent never holds cluster-admin; eBPF programs are CO-RE verified and loaded with minimal scope
```
