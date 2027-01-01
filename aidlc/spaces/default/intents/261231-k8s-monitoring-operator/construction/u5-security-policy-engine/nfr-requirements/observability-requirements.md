# U5 SecurityPolicyEngine — Observability Requirements

Derived from inception NFRs: NFR4 (primary), NFR2, NFR3, NFR8, NFR10.

**Consumes:** [[functional-spec]], [[rules]], [[requirements]] (per NFR Requirements stage inputs)

---

## OB1 — Metrics (NFR4.1, NFR2.5)

### OB1.1 — Prometheus Metrics (Required)

| Metric | Type | Labels | Description | SLO |
|--------|------|--------|-------------|-----|
| `security_policy_evaluations_total` | Counter | `policy_kind`, `decision`, `tenant_scope` | Total admission evaluations | — |
| `security_policy_evaluation_duration_seconds` | Histogram | `policy_kind`, `evaluator` | Evaluation latency | P99 ≤ 200ms |
| `security_policy_webhook_requests_total` | Counter | `operation`, `result` | AdmissionReview requests | — |
| `security_policy_webhook_latency_seconds` | Histogram | `operation` | End-to-end webhook latency | P99 ≤ 200ms |
| `security_policy_cache_hits_total` | Counter | — | Cache hit count | Hit rate ≥ 99.9% |
| `security_policy_cache_misses_total` | Counter | — | Cache miss count | — |
| `security_policy_active_policies` | Gauge | `scope`, `kind` | Active policy count | — |
| `security_policy_evaluator_health` | Gauge | `evaluator_name` | 1=healthy, 0=unhealthy | 100% healthy |
| `security_policy_audit_write_duration_seconds` | Histogram | — | AuditAnchor CREATE latency | P99 ≤ 50ms |
| `security_policy_audit_write_failures_total` | Counter | `error_type` | Audit write failures | 0 |
| `security_policy_audit_buffer_size` | Gauge | — | Local buffer entries | < 10000 |
| `security_policy_audit_buffer_flushes_total` | Counter | `result` | Buffer flush attempts | — |
| `security_policy_spi_health_check_duration_seconds` | Histogram | `evaluator_name` | Health check latency | P99 ≤ 5s |
| `security_policy_spi_registration_total` | Counter | `type`, `result` | SPI registration events | — |
| `security_policy_mutating_webhook_annotations_total` | Counter | `policy_kind` | Warn mode annotations added | — |

### OB1.2 — Derived Metrics (Computed)

| Metric | Formula | Purpose |
|--------|---------|---------|
| `security_policy_admission_allow_rate` | `allowed / total` | Success rate |
| `security_policy_admission_deny_rate` | `denied / total` | Denial rate |
| `security_policy_admission_waive_rate` | `waived / total` | Waiver rate |
| `security_policy_evaluator_error_rate` | `errors / total` | SPI reliability |
| `security_policy_audit_buffer_fill_rate` | `buffer_size / buffer_capacity` | Capacity planning |

---

## OB2 — Structured Logging (NFR4.1, NFR7.4)

### OB2.1 — Log Format

```json
{
  "timestamp": "2027-01-01T12:00:00.123Z",
  "level": "info",
  "logger": "security-policy-engine",
  "traceId": "abc123",
  "spanId": "def456",
  "message": "Admission evaluation completed",
  "fields": {
    "requestUid": "req-789",
    "policyUid": "pol-abc",
    "decision": "DENY",
    "tenantId": "tenant-1",
    "namespace": "prod",
    "workload": "Deployment/myapp",
    "durationMs": 45,
    "evaluator": "pod-security",
    "cacheHit": true
  }
}
```

### OB2.2 — Required Log Events

| Event | Level | Required Fields |
|-------|-------|-----------------|
| Admission evaluation start | debug | requestUid, tenantId, workload |
| Policy evaluation result | info | policyUid, decision, durationMs, evaluator |
| Audit write success | debug | decisionUid, latencyMs |
| Audit write failure | error | decisionUid, error, bufferSize |
| SPI health check failure | warn | evaluatorName, error |
| Policy cache invalidation | info | reason, policiesAffected |
| Config reload | info | changedKeys |
| Webhook registration change | info | webhookName, phase |

### OB2.3 — Sanitization (NFR3.3, SR5.3)

- **Never log:** secrets, tokens, passwords, kubeconfigs, image pull secrets
- **Redact:** any field matching `*secret*`, `*token*`, `*password*`, `*key*`
- **Allow:** policyUid, tenantId, namespace, workload, decision, reason, duration

---

## OB3 — Distributed Tracing (NFR4.1, NFR4.2)

### OB3.1 — Trace Context Propagation

- **Incoming:** Extract `traceparent`/`tracestate` from AdmissionReview `request.object.metadata.annotations`
- **Outgoing:** Inject into SPI evaluation HTTP calls, AuditWriter gRPC, Kafka producer headers
- **Sampling:** 100% for errors (DENY, failures); 10% for ALLOW (configurable)

### OB3.2 — Required Spans

| Span Name | Parent | Attributes |
|-----------|--------|------------|
| `admission.evaluate` | root | requestUid, tenantId, workload, policyCount |
| `policy.evaluate` | admission.evaluate | policyUid, kind, evaluator, decision, duration |
| `spi.evaluate` | policy.evaluate | evaluatorName, endpoint, timeout |
| `audit.write` | admission.evaluate | decisionUid, tenantId, clusterId, latency |
| `audit.buffer.flush` | root | count, latency, result |

### OB3.3 — Trace Export

- **Protocol:** OTLP/gRPC to collector (configured via OTelCollector CR)
- **Sampling:** Tail-based for errors; head-based 10% for success
- **Retention:** Per collector config (NFR6.4)

---

## OB4 — Health Endpoints (NFR2.5, NFR4.1)

| Endpoint | Purpose | Response |
|----------|---------|----------|
| `GET /healthz` | Liveness | `200 OK` if process alive |
| `GET /readyz` | Readiness | `200 OK` if webhook registered, cache warm, SPI healthy; `503` otherwise |
| `GET /metrics` | Prometheus scrape | Prometheus text format |
| `GET /api/v1/security/policy-status` | Contract 11 | JSON per Contract 11 spec |

**Readiness Checks:**
1. Webhook registered with OperatorCore
2. Policy cache populated (or building)
3. All built-in SPI evaluators healthy
4. AuditWriter sidecar reachable (in-pod health)

---

## OB5 — Alerting (NFR4.2, NFR2.5)

### OB5.1 — Critical Alerts (Page)

| Alert | Condition | Severity | Runbook |
|-------|-----------|----------|---------|
| `SecurityPolicyWebhookDown` | `up{job="security-policy-engine"} == 0` for 1min | Critical | Restart pod; check OperatorCore |
| `SecurityPolicyAuditWriteFailing` | `rate(security_policy_audit_write_failures_total[5m]) > 0` | Critical | Check etcd; buffer status |
| `SecurityPolicyAdmissionLatencyHigh` | `histogram_quantile(0.99, security_policy_webhook_latency_seconds) > 500ms` | Critical | Scale replicas; check SPI |
| `SecurityPolicyAllEvaluatorsUnhealthy` | `sum(security_policy_evaluator_health) == 0` | Critical | Restart pod; check ConfigMaps |

### OB5.2 — Warning Alerts (Ticket)

| Alert | Condition | Severity | Runbook |
|-------|-----------|----------|---------|
| `SecurityPolicyEvaluatorUnhealthy` | `security_policy_evaluator_health{evaluator=~".+"} == 0` for 5min | Warning | Check evaluator logs |
| `SecurityPolicyAuditBufferHigh` | `security_policy_audit_buffer_size / 10000 > 0.8` | Warning | Check etcd latency |
| `SecurityPolicyCacheHitRateLow` | `rate(cache_hits[5m]) / rate(cache_hits+cache_misses[5m]) < 0.99` | Warning | Check invalidation |
| `SecurityPolicyConfigReloadFailed` | `increase(security_policy_config_reload_failures_total[10m]) > 0` | Warning | Check OperatorConfig |

---

## OB6 — Dashboards (NFR4.1, NFR7.3)

### OB6.1 — Required Dashboards

| Dashboard | Panels |
|-----------|--------|
| **Security Policy Engine Overview** | Admission rate, latency P50/P99, decision breakdown, evaluator health |
| **Audit Chain** | Write latency, buffer size, failure rate, chain integrity |
| **SPI Evaluators** | Per-evaluator latency, error rate, health status |
| **Multi-Tenant** | Per-tenant admission rate, denial rate, policy count |
| **Capacity** | Policy count, cache hit rate, memory/CPU per replica |

### OB6.2 — Grafana Integration

- **Datasource:** Prometheus (via MonitoringStack)
- **Import:** Via ConfigMap `grafana-dashboards-security-policy`
- **Templating:** Tenant, cluster, namespace variables

---

## OB7 — Audit & Compliance Observability (NFR3.7, NFR4.3, NFR9.2)

| Requirement | Implementation |
|-------------|----------------|
| Immutable audit query | Contract 11: `/api/v1/security/policy-status` with filters |
| Async audit stream | Contract 25: Kafka `policy.decisions.async` for ComplianceMapper |
| Audit chain verification | CLI command: `distctl audit verify --tenant <id>` |
| Retention monitoring | Metric: `security_policy_audit_retention_days_remaining` |
| Tamper detection | Validating webhook on AuditAnchor; alert on rejection |

---

## OB8 — Logging Standards (NFR8.3)

| Standard | Specification |
|----------|---------------|
| Format | JSON (structured) |
| Level | `info` default; `debug` for evaluation details |
| Sampling | 100% errors; 10% success (configurable) |
| Correlation | `traceId`/`spanId` from admission request |
| Redaction | Automatic for secret-like fields |
| Output | stdout (collected by fluent-bit/OTel collector) |

---

## Configuration Knobs (OperatorConfig)

```yaml
securityPolicyEngine:
  observability:
    metrics:
      enabled: true
      port: 8444
      path: /metrics
    logging:
      level: info
      format: json
      sampling:
        errorRate: 1.0
        successRate: 0.1
      redaction:
        enabled: true
        patterns:
          - "*secret*"
          - "*token*"
          - "*password*"
          - "*key*"
    tracing:
      enabled: true
      sampling:
        errorRate: 1.0
        successRate: 0.1
      exporter:
        otlp:
          endpoint: "otel-collector:4317"
    health:
      port: 8444
      path: /healthz
      readinessPath: /readyz
    alerting:
      rulesConfigMap: security-policy-alerts
    dashboards:
      configMap: grafana-dashboards-security-policy
```