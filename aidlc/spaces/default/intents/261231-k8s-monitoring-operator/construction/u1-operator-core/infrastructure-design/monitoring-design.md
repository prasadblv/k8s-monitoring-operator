# Infrastructure Design — Monitoring Design (u1-operator-core)

## Sources
- [performance-design] NFR Design — performance-design.md
- [security-design] NFR Design — security-design.md
- [scalability-design] NFR Design — scalability-design.md
- [reliability-design] NFR Design — reliability-design.md
- [observability-design] NFR Design — observability-design.md
- [logical-components] NFR Design — logical-components.md
- [components] Domain Design — components.md
- [functional-spec] Functional Design — functional-spec.md
- [contract-summary] Contract Design — contract-summary.md

## Metrics & KPIs

| Metric | Source | Threshold | Why it matters |
|---|---|---|---|
| `controller_reconcile_duration_seconds` P95 | U1 controller manager (Prometheus) | >1s warning (target ≤1s at both fixtures) | Reconcile latency SLO NFR1.1/1.5 |
| `controller_reconcile_total{result}` error ratio | U1 controller manager | >5% error sustained 10m | Control-plane health / error budget |
| `controller_workqueue_depth` | U1 workqueue metrics | >100 sustained 10m warning | Backlog/leader tuning signal (not replica HPA) |
| `admission_duration_seconds` P99 (cached) | U1 admission webhook | >500ms warning (target ≤500ms) | Admission latency SLO NFR1.4/NFR1.2 |
| `admission_requests_total{decision}` deny/error rate | U1 admission webhook | >2% over 5m pre-breach alert; SLO breach higher | Admission error/deny SLI and fail-closed health |
| `admission_deadline_remaining_ratio` / near-timeout count | U1 admission webhook | >80% of timeout for 5m | Detect handler deadline pressure before webhook timeout denies |
| `admission_cache_size` / hit ratio | U1 admission webhook | cache near max entries or hit ratio <50% warning | Bounded cache health and latency budget |
| `audit_decision_writes_total{result}` | U1 audit recorder | any failure >0 in 5m critical | Mandatory auditable reason rule; fail-closed allow blocking |
| `audit_tamper_detected_total` | U1 audit verifier | any increment instant critical | Tamper-evident integrity NFR3.7/4.3 |
| `audit_anchor_lag_seconds` / `audit_anchor_failures_total` | U1 anchor controller | lag >120s or failures >0 warning/critical | Cross-replica hash-chain anchor health |
| `discovery_sync_duration_seconds` / resources total | U1 discovery controller | stale >30s (discovery window) warning | AC1.2.1 discovery freshness |
| `discovery_unknown_components` | U1 discovery controller | >0 informational/warning | Unknown CNI/CSI visibility without failing discovery |
| `upgrade_operations_total{result}` / `upgrade_smoke_check_success` | U1 lifecycle/upgrade controller | failure >0 warning/critical | Upgrade seamlessness NFR12 |
| `webhook_tls_cert_expiry_seconds` / `cert_rotation_total` | U1 certificate manager | expiry <7d warning, <24h critical | TLS availability / rotation health |
| `operator_ready` / `leader_election_status` | U1 manager | operator_ready 0 for 5m critical | Availability SLI |
| `container_cpu` / `container_memory` vs budget | Kubernetes metrics | operator >250m/512Mi idle, webhook >100m/256Mi per replica sustained | Resource efficiency NFR10.2 |
| `observability_export_failures_total` | U1 OTel exporter | >0 for 10m warning | Trace export health without blocking control plane |

## Alerts

| Alert | Condition | Severity | Routes to |
|---|---|---|---|
| OperatorNotReady | `operator_ready == 0` for 5m | Critical/page | On-call SRE / platform team |
| LeaderElectionFlicker | leader changes >3 in 10m | Warning | Platform team |
| ReconcileP95LatencyHigh | reconcile P95 >1s for 10m | Warning/ticket | Platform team |
| ReconcileErrorRateHigh | reconcile error ratio >5% for 10m | Warning | Platform team |
| AdmissionP99LatencyHigh | admission P99 >500ms cached for 10m | Warning/ticket | Platform + Security Lead |
| AdmissionDeadlineNear | admission requests >80% of handler timeout for 5m | Warning | Platform team |
| AdmissionErrorOrDenyRateHigh | admission error/deny rate >2% for 5m (pre-SLO-breach) | Warning/ticket | Platform + Security Lead |
| AuditWriteFailures | `audit_decision_writes_total{result="failure"}` >0 for 5m | Critical/page | Security Lead + platform on-call |
| AuditTamperDetected | tamper detected increment | Critical/page | Security Lead + platform on-call |
| AuditAnchorLagHigh | anchor lag >120s or failures >0 | Warning/critical | Platform + Security Lead |
| DiscoveryStale | discovery sync stale >30s or failed | Warning | Platform team |
| UpgradeFailed | upgrade operations failure >0 | Warning/critical | Platform team |
| WebhookCertExpiring | cert expiry <7d warning; <24h critical | Warning/Critical | Platform team |
| ObservabilityExportFailures | trace exporter failures >0 for 10m | Warning | Platform team |

## SLIs / SLOs

| SLI | SLO target | Measurement window |
|---|---|---|
| Operator control-plane availability (webhook successful responses + manager readiness) | ≥99.9% | 30-day rolling |
| Admission latency for cached decisions (P99) | ≤500ms | 30-day rolling / 5m burn alerts |
| Admission error/deny rate | SLO target: admission error/deny rate ≤5% over 30-day rolling window (5% error budget). Pre-breach alert at >2% over 5m (burn-rate warning below SLO breach); error-budget policy: non-urgent change freeze when budget exhausted | 30-day rolling SLO window; 5m pre-breach alert window |
| Controller reconcile latency (P95) | ≤1s at representative and upper-bound fixtures | 30-day rolling; benchmark CI baseline |
| Discovery freshness | resources visible within 30s of watch event; resync every 600s default | Continuous / per-event |
| Audit record availability for decisions | 100% of allow/deny decisions audited; audit write failure blocks allow | Continuous |
| Resource efficiency | operator ≤250m/≤512Mi idle; webhook ≤100m/≤256Mi per replica | Continuous over 24h baseline |

## Logs & Tracing
- **Logging:** structured `logr` JSON to stdout; fields `ts`, `level`, `msg`, `component`, `controller`, `requestId`, `reconcileId`, `namespace`, `name`, `outcome`, `errorKind`, `durationMs`; one line per reconcile outcome/admission decision; no secrets/PII; log pipeline outage does not block control plane. Cluster log aggregation (Loki or equivalent) owned by U3/U4 stack; U1 only emits standard streams.
- **Tracing:** OpenTelemetry Go SDK spans for reconcile, admission evaluation/audit write, discovery sync, upgrade/conversion, cert rotation; W3C tracecontext propagation; OTLP exporter to configured collector/Tempo; bounded async queue/drop on export failure; disabled outbound in air-gapped mode unless local collector configured. Correlation via `requestId`/`reconcileId` echoed in logs/events/audit IDs.
- **Events:** Kubernetes Events with PascalCase reasons (`Ready`, `Degraded`, `DiscoverySucceeded`, `DiscoveryFailed`, `UpgradeStarted`, `UpgradeCompleted`, `UpgradeFailed`, `DeletionRecorded`, `AuditWriteFailed`, `CertificateRotated`, `CertificateRotationFailed`) and actionable secret-free messages.
- **Dashboards:** U1 provides Grafana dashboard JSON with panels for availability/readiness, reconcile latency/error rate/queue depth, admission latency/decisions/cache/deadline margin, discovery freshness/unknown components, audit writes/anchor lag/tamper, upgrade status, TLS expiry, CPU/memory vs budgets, OTel export failures. U3/U8 provision dashboards with stack; templates in repo.
- **Self-monitoring coverage:** manager, admission webhook, discovery, upgrade/lifecycle, audit recorder, cert manager each expose health + error-rate metrics; alerts cover platform itself (NFR2.5).
