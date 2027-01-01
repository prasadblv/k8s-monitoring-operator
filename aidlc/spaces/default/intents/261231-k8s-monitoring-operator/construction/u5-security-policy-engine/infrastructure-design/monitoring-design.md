# U5 SecurityPolicyEngine — Monitoring Design

Implements the Observability Design (OD1-OD10) from NFR Design for the SecurityPolicyEngine unit.

**Consumes:** [[observability-design]], [[infrastructure-specification]], [[security-design]], [[reliability-design]], [[performance-design]], [[scalability-design]], [[logical-components]], [[components]], [[functional-spec]], [[contract-summary]]

---

## 1. Metrics & KPIs

| Metric | Source | Type | Labels | Threshold | Why It Matters |
|--------|--------|------|--------|-----------|----------------|
| `security_policy_evaluations_total` | Webhook | Counter | `policy_kind`, `decision`, `tenant_scope` | — | Tracks admission volume and decision distribution |
| `security_policy_evaluation_duration_seconds` | Webhook | Histogram | `policy_kind`, `evaluator` | P99 ≤ 200ms (built-in), ≤ 500ms (external) | Measures evaluation latency per policy type |
| `security_policy_webhook_requests_total` | Webhook | Counter | `operation`, `result` | — | AdmissionReview request volume |
| `security_policy_webhook_latency_seconds` | Webhook | Histogram | `operation` | P99 ≤ 200ms | End-to-end webhook latency (SLO) |
| `security_policy_cache_hits_total` / `_misses_total` | Webhook | Counter | — | Hit rate ≥ 99.9% | Cache effectiveness |
| `security_policy_active_policies` | Controller | Gauge | `scope`, `kind` | — | Policy inventory monitoring |
| `security_policy_evaluator_health` | SPI Registry | Gauge | `evaluator_name` | 100% healthy = 1 | SPI availability |
| `security_policy_audit_write_duration_seconds` | AuditWriter | Histogram | — | P99 ≤ 50ms | Audit chain write latency |
| `security_policy_audit_write_failures_total` | AuditWriter | Counter | `error_type` | 0 | Audit durability |
| `security_policy_audit_buffer_size` | AuditWriter | Gauge | — | < 80% capacity (80k/100k) | Buffer pressure |
| `security_policy_audit_buffer_flushes_total` | AuditWriter | Counter | `result` | — | Flush reliability |
| `security_policy_spi_health_check_duration_seconds` | SPI Registry | Histogram | `evaluator_name` | P99 ≤ 5s | SPI health check latency |
| `security_policy_spi_registration_total` | SPI Registry | Counter | `type`, `result` | — | SPI registration events |
| `security_policy_mutating_webhook_annotations_total` | Mutating Webhook | Counter | `policy_kind` | — | Warn mode usage |
| `security_policy_admission_allow_rate` | Recording Rule | Gauge | `decision` | > 95% typical | Admission success rate |
| `security_policy_admission_deny_rate` | Recording Rule | Gauge | `decision` | < 5% typical | Denial rate monitoring |
| `security_policy_admission_waive_rate` | Recording Rule | Gauge | `decision` | — | Waiver usage |
| `security_policy_evaluator_error_rate` | Recording Rule | Gauge | `evaluator` | < 0.1% | SPI reliability |
| `security_policy_audit_buffer_fill_ratio` | Recording Rule | Gauge | — | < 80% | Buffer capacity planning |
| `security_policy_evaluator_health_ratio` | Recording Rule | Gauge | — | 1.0 (all healthy) | SPI fleet health |

---

## 2. Alerts

### 2.1 Critical Alerts (Page Immediately)

| Alert | Condition | Severity | For | Routes To | Runbook |
|-------|-----------|----------|-----|-----------|---------|
| `SecurityPolicyWebhookDown` | `up{job="security-policy-engine"} == 0` for 1m | Critical | 0m | oncall-pager | [Runbook: Webhook Down](https://runbooks.example.com/security-policy-webhook-down) |
| `SecurityPolicyAuditWriteFailing` | `rate(security_policy_audit_write_failures_total[5m]) > 0` | Critical | 0m | oncall-pager | [Runbook: Audit Write Failing](https://runbooks.example.com/audit-write-failing) |
| `SecurityPolicyAdmissionLatencyHigh` | `histogram_quantile(0.99, sum(rate(security_policy_webhook_latency_seconds_bucket[5m])) by (le)) > 0.5` | Critical | 5m | oncall-pager | [Runbook: Admission Latency High](https://runbooks.example.com/admission-latency-high) |
| `SecurityPolicyAllEvaluatorsUnhealthy` | `sum(security_policy_evaluator_health) == 0` | Critical | 0m | oncall-pager | [Runbook: All Evaluators Unhealthy](https://runbooks.example.com/all-evaluators-unhealthy) |
| `SecurityPolicyAuditBufferCritical` | `security_policy_audit_buffer_size / 100000 > 0.95` | Critical | 1m | oncall-pager | [Runbook: Audit Buffer Critical](https://runbooks.example.com/audit-buffer-critical) |
| `SecurityPolicySequenceGapDetected` | `increase(security_policy_audit_chain_gaps_detected_total[5m]) > 0` | Critical | 0m | oncall-pager | [Runbook: Audit Chain Gap](https://runbooks.example.com/audit-chain-gap) |

### 2.2 Warning Alerts (Create Ticket)

| Alert | Condition | Severity | For | Routes To | Runbook |
|-------|-----------|----------|-----|-----------|---------|
| `SecurityPolicyEvaluatorUnhealthy` | `security_policy_evaluator_health{evaluator=~".+"} == 0` for 5m | Warning | 5m | oncall-ticket | [Runbook: Evaluator Unhealthy](https://runbooks.example.com/evaluator-unhealthy) |
| `SecurityPolicyAuditBufferHigh` | `security_policy_audit_buffer_size / 100000 > 0.8` | Warning | 5m | oncall-ticket | [Runbook: Audit Buffer High](https://runbooks.example.com/audit-buffer-high) |
| `SecurityPolicyCacheHitRateLow` | `sum(rate(security_policy_cache_hits_total[5m])) / sum(rate(security_policy_cache_hits_total[5m]) + rate(security_policy_cache_misses_total[5m])) < 0.99` | Warning | 5m | oncall-ticket | [Runbook: Cache Hit Rate Low](https://runbooks.example.com/cache-hit-rate-low) |
| `SecurityPolicyConfigReloadFailed` | `increase(security_policy_config_reload_failures_total[10m]) > 0` | Warning | 0m | oncall-ticket | [Runbook: Config Reload Failed](https://runbooks.example.com/config-reload-failed) |
| `SecurityPolicyDenyRateHigh` | `sum(rate(security_policy_evaluations_total{decision="DENY"}[5m])) / sum(rate(security_policy_evaluations_total[5m])) > 0.5` | Warning | 5m | oncall-ticket | [Runbook: High Deny Rate](https://runbooks.example.com/high-deny-rate) |
| `SecurityPolicyTenantRateLimitNearLimit` | `sum by (tenant) (security_policy_tenant_rate_limit_usage) / 500 > 0.8` | Warning | 5m | oncall-ticket | [Runbook: Tenant Rate Limit](https://runbooks.example.com/tenant-rate-limit) |
| `SecurityPolicyWebhookReplicasLow` | `kube_deployment_status_replicas_available{deployment="security-policy-engine-webhook"} < 2` | Warning | 5m | oncall-ticket | [Runbook: Low Replicas](https://runbooks.example.com/low-replicas) |
| `SecurityPolicyCertExpiringSoon` | `security_policy_cert_expiration_days < 30` | Warning | 1h | oncall-ticket | [Runbook: Cert Expiring](https://runbooks.example.com/cert-expiring) |

---

## 3. SLIs / SLOs

| SLI | SLO Target | Measurement Window | Error Budget | Measurement |
|-----|------------|-------------------|--------------|-------------|
| **Admission Webhook Availability** | 99.95% | 30 days | 21.6 min/month | `up{job="security-policy-engine"} == 1` |
| **Admission Latency P99 (built-in)** | ≤ 200ms | 5 min | — | `histogram_quantile(0.99, security_policy_webhook_latency_seconds{kind=~"built-in"})` |
| **Admission Latency P99 (external SPI)** | ≤ 500ms | 5 min | — | `histogram_quantile(0.99, security_policy_webhook_latency_seconds{kind=~"external"})` |
| **Audit Write Success Rate** | 99.99% | 1 hour | 3.6 sec/hour | `1 - rate(audit_write_failures[1h]) / rate(audit_write_total[1h])` |
| **Policy Cache Hit Rate** | 99.9% | 5 min | — | `cache_hits / (cache_hits + cache_misses)` |
| **SPI Evaluator Health** | 100% healthy evaluators | Continuous | 0 | `sum(evaluator_health) / count(evaluator_health) == 1` |
| **Audit Chain Integrity** | 100% (no gaps) | Continuous | 0 | `audit_chain_gaps_detected == 0` |
| **Audit Write Latency P99** | ≤ 50ms | 5 min | — | `histogram_quantile(0.99, audit_write_duration_seconds)` |
| **Audit Buffer Fill Ratio** | < 80% | 5 min | — | `audit_buffer_size / 100000` |
| **Tenant Rate Limit Utilization** | < 80% | 5 min | — | `sum by (tenant) (rate_limit_usage) / 500` |

---

## 4. Logs & Tracing

### 4.1 Log Aggregation

| Component | Log Format | Sampling | Retention | Destination |
|-----------|------------|----------|-----------|-------------|
| Webhook | Structured JSON | 100% errors, 10% success, 100% DENY | 30 days | Loki (via Promtail) |
| Controller | Structured JSON | 100% errors, 10% info | 30 days | Loki |
| AuditWriter | Structured JSON | 100% errors, 10% success | 30 days | Loki |
| SPI Adapters | Structured JSON | 100% errors, 10% success | 30 days | Loki |
| cert-manager | Structured JSON | 100% | 30 days | Loki |

**Log Format (JSON):**
```json
{
  "timestamp": "2027-01-01T12:00:00.123Z",
  "level": "info",
  "logger": "security-policy-engine",
  "traceId": "abc123def456",
  "spanId": "span789",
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
    "cacheHit": true,
    "circuitBreakerState": "closed"
  }
}
```

### 4.2 Distributed Tracing

| Span | Parent | Key Attributes | Sampling |
|------|--------|----------------|----------|
| `admission.evaluate` | root | requestUid, tenantId, workload, policyCount, decision | 100% errors, 10% success |
| `policy.evaluate` | admission.evaluate | policyUid, kind, evaluator, decision, durationMs | 100% errors, 10% success |
| `spi.evaluate` | policy.evaluate | evaluatorName, endpoint, timeout, circuitBreakerState | 100% errors, 10% success |
| `cosign.verify` | policy.evaluate | image, trustedRoots, durationMs | 100% errors, 10% success |
| `audit.write` | admission.evaluate | decisionUid, tenantId, clusterId, latencyMs, sequence | 100% errors, 10% success |
| `audit.buffer.flush` | root | count, latencyMs, result | 100% errors, 10% success |
| `kafka.publish` | admission.evaluate | topic, partition, decisionUid | 100% errors, 10% success |

**Trace Export:**
- **Protocol**: OTLP/gRPC to OpenTelemetry Collector
- **Sampling**: Tail-based for errors (100%), head-based 10% for success
- **Export**: OTLP/gRPC to Tempo (production); stdout (dev)
- **Correlation**: `traceId`/`spanId` propagated via `traceparent`/`tracestate` headers

### 4.3 Tracing Infrastructure

| Component | Configuration |
|-----------|---------------|
| **OpenTelemetry Collector** | DaemonSet/Deployment per U4; receivers: otlp (grpc/http); processors: tail_sampling (errors 100%, success 10%), batch; exporters: otlp (Tempo), prometheus (metrics) |
| **Tempo** | S3/MinIO backend; retention 7d; compaction; search via TraceQL |
| **Sampling** | Tail-based: 100% errors (span.status=ERROR), 10% success (trace_id_ratio 0.1) |
| **Export** | OTLP/gRPC to Tempo; insecure=false in prod (certs via cert-manager) |

### 4.4 Tail Sampling Policy (YAML)

```yaml
# OpenTelemetry Collector tail_sampling processor configuration
processors:
  tail_sampling:
    decision_wait: 30s
    num_traces: 50000
    expected_new_traces_per_sec: 1000
    policies:
      - name: errors
        type: string_attribute
        string_attribute:
          key: "span.status"
          values: ["ERROR"]
      - name: high-latency
        type: latency
        latency:
          threshold_ms: 500
      - name: security-deny
        type: string_attribute
        string_attribute:
          key: "admission.decision"
          values: ["DENY"]
      - name: low-throughput
        type: trace_id_ratio
        trace_id_ratio: 0.1
```

### 4.5 Health Aggregation Logic

```go
// HealthAggregator aggregates health checks from all components
type HealthAggregator struct {
    checks []HealthCheck
}

type HealthCheck struct {
    Name     string
    Check    func(ctx context.Context) error
    Critical bool // if true, failure = overall unhealthy
}

func (ha *HealthAggregator) Aggregate(ctx context.Context) HealthStatus {
    results := make(map[string]error)
    var criticalFailed bool
    
    for _, check := range ha.checks {
        err := check.Check(ctx)
        results[check.Name] = err
        if err != nil && check.Critical {
            criticalFailed = true
        }
    }
    
    if criticalFailed {
        return HealthStatus{Status: "Unhealthy", Checks: results}
    }
    if len(results) == 0 {
        return HealthStatus{Status: "Healthy", Checks: results}
    }
    return HealthStatus{Status: "Degraded", Checks: results}
}

// Readiness endpoint uses HealthAggregator:
func (h *HealthHandler) Readiness(w http.ResponseWriter, r *http.Request) {
    checks := []HealthCheck{
        {Name: "webhook_registered", Check: h.webhookRegistered, Critical: true},
        {Name: "cache_warm", Check: h.cacheWarm, Critical: true},
        {Name: "spi_healthy", Check: h.spiHealthy, Critical: true},
        {Name: "audit_writer", Check: h.auditWriterReachable, Critical: true},
    }
    
    agg := HealthAggregator{checks: checks}
    status := agg.Aggregate(r.Context())
    
    if status.Status == "Healthy" {
        w.WriteHeader(http.StatusOK)
    } else {
        w.WriteHeader(http.StatusServiceUnavailable)
    }
    json.NewEncoder(w).Encode(status)
}
```

---

## 5. Dashboards

| Dashboard | Key Panels | Templating Variables |
|-----------|------------|----------------------|
| **Security Policy Engine Overview** | Admission rate (req/s), latency P50/P95/P99, decision breakdown (ALLOW/DENY/WAIVED), evaluator health status | `$tenant`, `$cluster`, `$namespace`, `$evaluator` |
| **Audit Chain** | Write latency P50/P99, buffer size/fill ratio, failure rate, chain integrity (gap count), sequence lag | `$tenant`, `$cluster` |
| **SPI Evaluators** | Per-evaluator latency P50/P99, error rate, circuit breaker state, health status, registration status | `$evaluator`, `$tenant` |
| **Multi-Tenant** | Per-tenant admission rate, denial rate, policy count, rate limit utilization, quota usage | `$tenant`, `$cluster`, `$namespace` |
| **Capacity** | Policy count (total/per tenant), cache hit rate, memory/CPU per replica, audit buffer fill, replica count | `$cluster`, `$az` |

**Grafana Integration:**
- **Datasource**: Prometheus (via MonitoringStack U3)
- **Import**: Via ConfigMap `grafana-dashboards-security-policy` (label `grafana_dashboard: "1"`)
- **Templating**: `$tenant`, `$cluster`, `$namespace`, `$evaluator`, `$az`

---

## 6. Health Endpoints

| Endpoint | Purpose | Response |
|----------|---------|----------|
| `GET /healthz` | Liveness | `200 OK` if process alive |
| `GET /readyz` | Readiness | `200 OK` if: webhook registered, cache warm, SPI healthy, AuditWriter reachable; `503` otherwise |
| `GET /metrics` | Prometheus scrape | Prometheus text format |
| `GET /api/v1/security/policy-status` | Contract 11 | JSON per Contract 11 spec |

**Readiness Checks:**
1. `webhook_registered` — ValidatingWebhookConfiguration exists
2. `cache_warm` — Policy cache populated (or building with progress > 0)
3. `spi_healthy` — All built-in evaluators healthy
4. `audit_writer` — AuditWriter sidecar responds to in-pod health check

---

## 6. Traceability

| Observability Design ID | Monitoring Implementation |
|------------------------|--------------------------|
| OB1.1 | 20+ Prometheus metrics; recording rules for SLIs; two-tier cardinality |
| OB1.2 | Derived metrics for admission rates, cache hit rate, buffer fill |
| OB2.1 | Structured JSON logging; required events; sanitization; sampling |
| OB3.1 | OTel spans for admission/evaluation/audit/SPI/kafka; tail sampling |
| OB3.2 | Required spans table; OTLP export to Tempo |
| OB4 | `/healthz` (liveness), `/readyz` (4 checks), `/metrics` |
| OB5.1 | 6 critical alerts (page); runbook links |
| OB5.2 | 8 warning alerts (ticket); runbook links |
| OB6.1 | 5 dashboards via ConfigMap; templating |
| OB7.1 | Contract 11 sync, Contract 25 async, CLI query/verify |
| OB7.2 | Retention metric; tamper alert |
| OB7.3 | Validating webhook on AuditAnchor; tamper detection |
| OB8 | JSON format; sampling; redaction; correlation IDs |
| NFR4.1 | Metrics, logs, traces, health, alerting, dashboards |
| NFR4.2 | Alerting for MTTD/MTTR; investigation tooling |
| NFR4.3 | Immutable audit chain; tamper detection; queryable |
| NFR7.4 | Actionable error messages in logs/events/conditions |
| NFR8.3 | golangci-lint, gosec, zerolog structured logging |