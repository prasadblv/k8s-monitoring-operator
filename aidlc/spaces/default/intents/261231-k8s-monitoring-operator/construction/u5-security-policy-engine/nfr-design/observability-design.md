# U5 SecurityPolicyEngine — Observability Design

Derived from NFR Requirements: OB1-OB8, NFR4.1-NFR4.3, NFR2.5, NFR7.4, NFR8.3.

**Consumes:** [[observability-requirements]], [[performance-requirements]], [[reliability-requirements]], [[security-requirements]], [[tech-stack-decisions]], [[functional-spec]], [[contract-summary]]

---

## OD1 — Metrics Architecture (OB1, NFR4.1)

### OD1.1 — Prometheus Metrics Collection

```go
// Metrics registered via prometheus/client_golang
var (
    // Admission metrics
    EvaluationsTotal = prometheus.NewCounterVec(
        prometheus.CounterOpts{
            Name: "security_policy_evaluations_total",
            Help: "Total admission evaluations",
        },
        []string{"policy_kind", "decision", "tenant_scope"},
    )
    
    EvaluationDuration = prometheus.NewHistogramVec(
        prometheus.HistogramOpts{
            Name:    "security_policy_evaluation_duration_seconds",
            Help:    "Evaluation latency",
            Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10},
        },
        []string{"policy_kind", "evaluator"},
    )
    
    WebhookRequestsTotal = prometheus.NewCounterVec(
        prometheus.CounterOpts{
            Name: "security_policy_webhook_requests_total",
            Help: "AdmissionReview requests",
        },
        []string{"operation", "result"},
    )
    
    WebhookLatency = prometheus.NewHistogramVec(
        prometheus.HistogramOpts{
            Name:    "security_policy_webhook_latency_seconds",
            Help:    "End-to-end webhook latency",
            Buckets: []float64{.01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10},
        },
        []string{"operation"},
    )
    
    // Cache metrics
    CacheHitsTotal = prometheus.NewCounter(
        prometheus.CounterOpts{
            Name: "security_policy_cache_hits_total",
            Help: "Cache hit count",
        },
    )
    
    CacheMissesTotal = prometheus.NewCounter(
        prometheus.CounterOpts{
            Name: "security_policy_cache_misses_total",
            Help: "Cache miss count",
        },
    )
    
    ActivePolicies = prometheus.NewGaugeVec(
        prometheus.GaugeOpts{
            Name: "security_policy_active_policies",
            Help: "Active policy count",
        },
        []string{"scope", "kind"},
    )
    
    // SPI metrics
    EvaluatorHealth = prometheus.NewGaugeVec(
        prometheus.GaugeOpts{
            Name: "security_policy_evaluator_health",
            Help: "Evaluator health (1=healthy, 0=unhealthy)",
        },
        []string{"evaluator_name"},
    )
    
    // Audit metrics
    AuditWriteDuration = prometheus.NewHistogram(
        prometheus.HistogramOpts{
            Name:    "security_policy_audit_write_duration_seconds",
            Help:    "AuditAnchor CREATE latency",
            Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1},
        },
    )
    
    AuditWriteFailures = prometheus.NewCounterVec(
        prometheus.CounterOpts{
            Name: "security_policy_audit_write_failures_total",
            Help: "Audit write failures",
        },
        []string{"error_type"},
    )
    
    AuditBufferSize = prometheus.NewGauge(
        prometheus.GaugeOpts{
            Name: "security_policy_audit_buffer_size",
            Help: "Local buffer entries",
        },
    )
    
    // SPI registration
    SPIRegistrationTotal = prometheus.NewCounterVec(
        prometheus.CounterOpts{
            Name: "security_policy_spi_registration_total",
            Help: "SPI registration events",
        },
        []string{"type", "result"},
    )
    
    // Mutating webhook
    MutatingAnnotationsTotal = prometheus.NewCounterVec(
        prometheus.CounterOpts{
            Name: "security_policy_mutating_webhook_annotations_total",
            Help: "Warn mode annotations added",
        },
        []string{"policy_kind"},
    )
)
```

### OD1.2 — Derived Metrics (Recording Rules)

```yaml
# Prometheus recording rules (deployed via PrometheusRule CR)
groups:
- name: security-policy-engine.rules
  interval: 30s
  rules:
  # Admission rates
  - expr: |
      sum(rate(security_policy_evaluations_total[5m])) by (decision)
    record: security_policy_admission_rate_by_decision
  - expr: |
      sum(rate(security_policy_webhook_requests_total[5m])) by (result)
    record: security_policy_webhook_request_rate_by_result
  
  # Latency SLIs
  - expr: |
      histogram_quantile(0.99, sum(rate(security_policy_webhook_latency_seconds_bucket[5m])) by (le))
    record: security_policy_webhook_latency_p99
  - expr: |
      histogram_quantile(0.99, sum(rate(security_policy_evaluation_duration_seconds_bucket[5m])) by (le, evaluator))
    record: security_policy_evaluation_latency_p99_by_evaluator
  
  # Cache hit rate
  - expr: |
      sum(rate(security_policy_cache_hits_total[5m])) / 
      sum(rate(security_policy_cache_hits_total[5m]) + rate(security_policy_cache_misses_total[5m]))
    record: security_policy_cache_hit_rate
  
  # Audit buffer fill
  - expr: |
      security_policy_audit_buffer_size / 100000
    record: security_policy_audit_buffer_fill_ratio
  
  # SPI health
  - expr: |
      sum(security_policy_evaluator_health) / count(security_policy_evaluator_health)
    record: security_policy_evaluator_health_ratio
```

### OD1.3 — Metric Cardinality Control (Answer Q5)

**Two-Tier Approach:**

| Tier | Metrics | Labels | Retention |
|------|---------|--------|-----------|
| **Core** (per-tenant) | `evaluations_total`, `webhook_latency`, `cache_hit_rate` | `tenant_scope` (tenant/cluster) | 30 days |
| **Detailed** (on-demand) | `evaluation_duration` by evaluator, `decision` breakdown | `policy_kind`, `evaluator`, `decision` | Query via API (`/api/v1/security/policy-status`) |

**Implementation:** Core metrics always collected; detailed metrics only emitted when `detailed_metrics_enabled=true` in OperatorConfig (default: false).

---

## OD2 — Structured Logging (OB2, NFR7.4)

### OD2.1 — Log Format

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

### OD2.2 — Required Log Events

| Event | Level | Required Fields |
|-------|-------|-----------------|
| Admission evaluation start | debug | requestUid, tenantId, workload, policyCount |
| Policy evaluation result | info | policyUid, decision, durationMs, evaluator, cacheHit |
| Audit write success | debug | decisionUid, latencyMs, sequence |
| Audit write failure | error | decisionUid, error, bufferSize, retryAttempt |
| SPI health check failure | warn | evaluatorName, error, circuitBreakerState |
| Policy cache invalidation | info | reason (watch/event/resync), policiesAffected |
| Config reload | info | changedKeys, hotReload |
| Webhook registration change | info | webhookName, phase, replicas |
| Circuit breaker state change | warn | evaluatorName, oldState, newState |

### OD2.3 — Sanitization (NFR3.3, SR5.3)

```go
func sanitizeLogFields(fields map[string]interface{}) map[string]interface{} {
    sensitivePatterns := []string{
        "secret", "token", "password", "key", "credential",
        "authorization", "apikey", "accesskey", "private",
        "cert", "privatekey", "apikey",
    }
    
    sanitized := make(map[string]interface{})
    for k, v := range fields {
        lower := strings.ToLower(k)
        isSensitive := false
        for _, pattern := range sensitivePatterns {
            if strings.Contains(lower, pattern) {
                isSensitive = true
                break
            }
        }
        if isSensitive {
            sanitized[k] = "<redacted>"
        } else {
            sanitized[k] = v
        }
    }
    return sanitized
}
```

### OD2.4 — Log Sampling (Cost Control)

```yaml
# Logging config in OperatorConfig
logging:
  level: info
  format: json
  sampling:
    errorRate: 1.0      # 100% errors
    successRate: 0.1    # 10% successful evaluations
    decisionDenyRate: 1.0  # 100% DENY decisions
  redaction:
    enabled: true
    patterns: ["*secret*", "*token*", "*password*", "*key*"]
```

---

## OD3 — Distributed Tracing (OB3, NFR4.1, NFR4.2)

### OD3.1 — Trace Context Propagation

```go
func (w *WebhookHandler) Admit(ctx context.Context, req *admissionv1.AdmissionReview) *admissionv1.AdmissionReview {
    // 1. Extract trace context from AdmissionReview annotations
    traceParent := req.Request.ObjectMeta.Annotations["traceparent"]
    traceState := req.Request.ObjectMeta.Annotations["tracestate"]
    
    // 2. Create span for admission evaluation
    ctx, span := tracer.Start(ctx, "admission.evaluate",
        trace.WithAttributes(
            attribute.String("request.uid", string(req.Request.UID)),
            attribute.String("tenant.id", tenantScope),
            attribute.String("workload", fmt.Sprintf("%s/%s", req.Request.Kind.Kind, req.Request.Name)),
        ),
    )
    defer span.End()
    
    // 3. Inject into outgoing calls
    // SPI HTTP calls: inject via http.Headers carrier
    // AuditWriter: inject via context
    // Kafka producer: inject via message headers
    
    return w.evaluate(ctx, req)
}
```

### OD3.2 — Required Spans

| Span Name | Parent | Key Attributes |
|-----------|--------|----------------|
| `admission.evaluate` | root | requestUid, tenantId, workload, policyCount, decision |
| `policy.evaluate` | admission.evaluate | policyUid, kind, evaluator, decision, durationMs |
| `spi.evaluate` | policy.evaluate | evaluatorName, endpoint, timeout, circuitBreakerState |
| `cosign.verify` | policy.evaluate | image, trustedRoots, durationMs |
| `audit.write` | admission.evaluate | decisionUid, tenantId, clusterId, latencyMs, sequence |
| `audit.buffer.flush` | root | count, latencyMs, result |
| `kafka.publish` | admission.evaluate | topic, partition, decisionUid |

### OD3.3 — Sampling Strategy (Answer Q7)

```go
// Trace sampling configuration
traceConfig := trace.Config{
    DefaultSampler: trace.ParentBased(trace.TraceIDRatioBased(0.1)), // 10% success
    // Override for errors
    Sampler: trace.ParentBased(trace.AlwaysSample()), // 100% errors (handled via span processor)
}
```

**OTel Collector Config:**
```yaml
receivers:
  otlp:
    protocols:
      grpc:
      http:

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
      - name: low-throughput
        type: trace_id_ratio
        trace_id_ratio: 0.1

exporters:
  otlp:
    endpoint: "${OTEL_EXPORTER_OTLP_ENDPOINT:tempo:4317}"
    tls:
      insecure: false
      cert_file: "/etc/otel/tls/tls.crt"
      key_file: "/etc/otel/tls/tls.key"
      ca_file: "/etc/otel/tls/ca.crt"
    # In production: insecure: false with proper certs
    # In dev/test: insecure: true (set via env var OTEL_EXPORTER_OTLP_INSECURE=true)

service:
  pipelines:
    traces:
      receivers: [otlp]
      processors: [tail_sampling, batch]
      exporters: [otlp]
```

---

## OD4 — Health Endpoints (OB4, NFR2.5)

### OD4.1 — Endpoint Definitions

```go
// GET /healthz - Liveness
func (h *HealthHandler) Liveness(w http.ResponseWriter, r *http.Request) {
    w.WriteHeader(http.StatusOK)
    w.Write([]byte("OK"))
}

// GET /readyz - Readiness
func (h *HealthHandler) Readiness(w http.ResponseWriter, r *http.Request) {
    checks := []HealthCheck{
        {Name: "webhook_registered", Check: h.webhookRegistered},
        {Name: "cache_warm", Check: h.cacheWarm},
        {Name: "spi_healthy", Check: h.spiHealthy},
        {Name: "audit_writer", Check: h.auditWriterReachable},
    }
    
    allHealthy := true
    results := make(map[string]string)
    for _, check := range checks {
        if err := check.Check(); err != nil {
            allHealthy = false
            results[check.Name] = "unhealthy: " + err.Error()
        } else {
            results[check.Name] = "healthy"
        }
    }
    
    if allHealthy {
        w.WriteHeader(http.StatusOK)
    } else {
        w.WriteHeader(http.StatusServiceUnavailable)
    }
    json.NewEncoder(w).Encode(map[string]interface{}{
        "status":  map[bool]string{true: "ready", false: "not ready"}[allHealthy],
        "checks":  results,
        "version": version.Get(),
    })
}
```

### OD4.2 — Readiness Checks

| Check | Description | Failure Action |
|-------|-------------|----------------|
| `webhook_registered` | ValidatingWebhookConfiguration exists and references this service | 503 |
| `cache_warm` | Policy cache populated (or building with progress > 0) | 503 |
| `spi_healthy` | All built-in evaluators healthy; external evaluators not required | 503 if built-in unhealthy |
| `audit_writer` | AuditWriter sidecar responds to in-pod health check | 503 |

---

## OD5 — Alerting (OB5, NFR4.2)

### OD5.1 — Critical Alerts (Page)

```yaml
# PrometheusRule: security-policy-engine-critical
groups:
- name: security-policy-engine.critical
  rules:
  - alert: SecurityPolicyWebhookDown
    expr: up{job="security-policy-engine"} == 0
    for: 1m
    labels:
      severity: critical
    annotations:
      summary: "Security Policy Engine webhook down"
      description: "No webhook pods reporting for 1 minute"
      runbook_url: "https://runbooks.example.com/security-policy-webhook-down"

  - alert: SecurityPolicyAuditWriteFailing
    expr: rate(security_policy_audit_write_failures_total[5m]) > 0
    for: 0m
    labels:
      severity: critical
    annotations:
      summary: "Audit write failing"
      description: "AuditAnchor writes failing; check etcd and buffer"
      runbook_url: "https://runbooks.example.com/audit-write-failing"

  - alert: SecurityPolicyAdmissionLatencyHigh
    expr: histogram_quantile(0.99, sum(rate(security_policy_webhook_latency_seconds_bucket[5m])) by (le)) > 0.5
    for: 5m
    labels:
      severity: critical
    annotations:
      summary: "Admission latency P99 > 500ms"
      description: "Webhook latency P99 exceeds 500ms for 5 minutes"
      runbook_url: "https://runbooks.example.com/admission-latency-high"

  - alert: SecurityPolicyAllEvaluatorsUnhealthy
    expr: sum(security_policy_evaluator_health) == 0
    for: 0m
    labels:
      severity: critical
    annotations:
      summary: "All SPI evaluators unhealthy"
      description: "All evaluators reporting unhealthy; admission will fail-closed"
      runbook_url: "https://runbooks.example.com/all-evaluators-unhealthy"
```

### OD5.2 — Warning Alerts (Ticket)

```yaml
- name: security-policy-engine.warning
  rules:
  - alert: SecurityPolicyEvaluatorUnhealthy
    expr: security_policy_evaluator_health{evaluator=~".+"} == 0
    for: 5m
    labels:
      severity: warning
    annotations:
      summary: "SPI evaluator {{ $labels.evaluator }} unhealthy"
      description: "Evaluator unhealthy for 5 minutes; admissions using it will fail-closed"

  - alert: SecurityPolicyAuditBufferHigh
    expr: security_policy_audit_buffer_size / 100000 > 0.8
    for: 5m
    labels:
      severity: warning
    annotations:
      summary: "Audit buffer > 80% full"
      description: "Buffer at {{ $value | humanizePercentage }}; check etcd latency"

  - alert: SecurityPolicyCacheHitRateLow
    expr: sum(rate(security_policy_cache_hits_total[5m])) / sum(rate(security_policy_cache_hits_total[5m]) + rate(security_policy_cache_misses_total[5m])) < 0.99
    for: 5m
    labels:
      severity: warning
    annotations:
      summary: "Cache hit rate < 99%"
      description: "Cache hit rate dropped; check invalidation"

  - alert: SecurityPolicyConfigReloadFailed
    expr: increase(security_policy_config_reload_failures_total[10m]) > 0
    for: 0m
    labels:
      severity: warning
    annotations:
      summary: "Config reload failed"
      description: "OperatorConfig reload failed; using last known good"
```

### OD5.3 — Runbook Links

| Alert | Runbook |
|-------|---------|
| WebhookDown | Check pod logs; verify OperatorCore webhook registration; check HPA |
| AuditWriteFailing | Check etcd health; check AuditWriter sidecar logs; check buffer size |
| AdmissionLatencyHigh | Scale replicas; check SPI evaluator latency; check cache hit rate |
| AllEvaluatorsUnhealthy | Restart webhook pods; check ConfigMaps for TrustedRootRefs; check external adapters |

---

## OD6 — Dashboards (OB6, NFR4.1, NFR7.3)

### OD6.1 — Required Dashboards

| Dashboard | Key Panels |
|-----------|------------|
| **Security Policy Engine Overview** | Admission rate (req/s), latency P50/P95/P99, decision breakdown (ALLOW/DENY/WAIVED), evaluator health |
| **Audit Chain** | Write latency P50/P99, buffer size/fill ratio, failure rate, chain integrity (gap count) |
| **SPI Evaluators** | Per-evaluator latency P50/P99, error rate, circuit breaker state, health status |
| **Multi-Tenant** | Per-tenant admission rate, denial rate, policy count, rate limit utilization |
| **Capacity** | Policy count (total/per tenant), cache hit rate, memory/CPU per replica, audit buffer fill |

### OD6.2 — Grafana Integration

```yaml
# ConfigMap for dashboard provisioning
apiVersion: v1
kind: ConfigMap
metadata:
  name: grafana-dashboards-security-policy
  labels:
    grafana_dashboard: "1"
data:
  security-policy-overview.json: |
    { ... dashboard JSON ... }
  security-policy-audit.json: |
    { ... dashboard JSON ... }
  security-policy-spi.json: |
    { ... dashboard JSON ... }
  security-policy-multitenant.json: |
    { ... dashboard JSON ... }
  security-policy-capacity.json: |
    { ... dashboard JSON ... }
```

**Templating Variables:**
- `$tenant` — Tenant ID (from label `tenant_id`)
- `$cluster` — Cluster ID (from label `cluster_id`)
- `$namespace` — Kubernetes namespace
- `$evaluator` — SPI evaluator name

---

## OD7 — Audit & Compliance Observability (OB7, NFR3.7, NFR4.3, NFR9.2)

### OD7.1 — Query Interfaces

| Interface | Purpose | Filters |
|-----------|---------|---------|
| Contract 11: `/api/v1/security/policy-status` | Sync query for dashboard/CLI | `tenantId`, `clusterId`, `since`, `limit` |
| Contract 25: Kafka `policy.decisions.async` | Async stream for ComplianceMapper | Partitioned by `tenantId` |
| CLI: `distctl audit query` | Ad-hoc investigation | `--tenant`, `--since`, `--decision`, `--policy` |
| CLI: `distctl audit verify` | Chain integrity check | `--tenant`, `--full` |

### OD7.2 — Retention Monitoring

```go
// Metric: security_policy_audit_retention_days_remaining
// Gauge per tenant showing days until oldest anchor expires
```

### OD7.3 — Tamper Detection

- Validating webhook on `AuditAnchor` rejects UPDATE/DELETE
- Any rejection → `SecurityPolicyAuditTamperAttempt` alert
- Periodic verification job: `distctl audit verify --tenant <id> --full`

---

## OD8 — Logging Standards (OB8, NFR8.3)

```yaml
# OperatorConfig logging section
logging:
  level: info
  format: json
  output: stdout
  sampling:
    errorRate: 1.0
    successRate: 0.1
    decisionDenyRate: 1.0
  redaction:
    enabled: true
    patterns:
      - "*secret*"
      - "*token*"
      - "*password*"
      - "*key*"
      - "*credential*"
      - "*authorization*"
      - "*apikey*"
  correlation:
    traceIdHeader: "traceparent"
    spanIdHeader: "tracestate"
```

---

## OD9 — Configuration Knobs (OperatorConfig)

```yaml
securityPolicyEngine:
  observability:
    metrics:
      enabled: true
      port: 8444
      path: /metrics
      detailedMetricsEnabled: false  # Two-tier: core always, detailed opt-in
    logging:
      level: info
      format: json
      sampling:
        errorRate: 1.0
        successRate: 0.1
        decisionDenyRate: 1.0
      redaction:
        enabled: true
        patterns:
          - "*secret*"
          - "*token*"
          - "*password*"
          - "*key*"
          - "*credential*"
          - "*authorization*"
          - "*apikey*"
    tracing:
      enabled: true
      sampling:
        errorRate: 1.0
        successRate: 0.1
      exporter:
        otlp:
          endpoint: "${OTEL_EXPORTER_OTLP_ENDPOINT:otel-collector:4317}"
          tls:
            insecure: true
    health:
      port: 8444
      path: /healthz
      readinessPath: /readyz
    alerting:
      rulesConfigMap: security-policy-alerts
    dashboards:
      configMap: grafana-dashboards-security-policy
    asyncPublishing:
      kafka:
        topic: policy.decisions.async
        acks: "all"              # Wait for all in-sync replicas (durability)
        retries: 3
        retryBackoffMs: 100
        enableIdempotence: true  # Exactly-once semantics
        compressionType: "snappy"
        lingerMs: 5              # Batch small sends
        bufferMemory: 67108864   # 64MB
        maxInFlightRequests: 5
      dlq:
        topic: policy.decisions.dlq
        maxRetries: 3
```

---

## OD10 — Traceability

| Requirement | Design Solution |
|-------------|-----------------|
| OB1.1-OB1.3 | 20+ Prometheus metrics; recording rules for SLIs; two-tier cardinality |
| OB2.1-OB2.4 | Structured JSON logging; required events; sanitization; sampling |
| OB3.1-OB3.3 | OTel spans for admission/evaluation/audit/SPI/kafka; tail sampling |
| OB4 | `/healthz` (liveness), `/readyz` (readiness with 4 checks), `/metrics` |
| OB5.1-OB5.2 | 4 critical alerts (page); 4 warning alerts (ticket); runbook links |
| OB6.1-OB6.2 | 5 dashboards via ConfigMap; templating for tenant/cluster |
| OB7.1-OB7.3 | Contract 11 sync, Contract 25 async, CLI query/verify; retention metric; tamper alert |
| OB8 | JSON format; sampling; redaction; correlation IDs |
| NFR4.1 | Metrics, logs, traces, health, alerting for all components |
| NFR4.2 | Alerting for MTTD/MTTR; dashboards for investigation |
| NFR4.3 | Immutable audit chain; tamper detection; queryable |
| NFR7.4 | Actionable error messages in logs/events/conditions |
| NFR8.3 | golangci-lint, gosec, zerolog structured logging |