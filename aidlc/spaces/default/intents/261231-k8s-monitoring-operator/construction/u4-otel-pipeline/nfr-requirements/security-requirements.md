# NFR Requirements — Security (u4-otel-pipeline)

## Sources
- [functional-spec] Functional Design — functional-spec.md (u4-otel-pipeline workflows WF-1..WF-7a, WF-6a, WF-7, state machines SM-1..SM-4)
- [rules] Functional Design — rules.md (BR1.1–BR7.3)
- [requirements] Requirements Analysis — requirements.md (NFR1–NFR12, FR4)
- [contract-summary] Contract Design — contract-summary.md (Contracts 3, 10, 19, 20, 21, 23)

## Requirements
| ID | Requirement | Target / rule | Verification | Source |
|---|---|---|---|---|
| NFR3.1 | Fail-closed validation | Invalid OTelCollector/BatchJob/Instrumentation config rejected at admission/terminal condition; malformed telemetry/Contract 19/20/21/23 messages quarantined/DLQ, never crash pipeline; encryption/TLS config failures fail closed | Negative admission/controller tests; malformed message DLQ tests | NFR3.1 |
| NFR3.2 | Least-privilege RBAC and tenant isolation | No cluster-admin binding/wildcards; U4 manager rules least-privilege for otelcollectors/batchjobs/status, configmaps (rules/config), collector workloads (deployments/daemonsets/statefulsets), namespaces/pods/daemonsets/storageclasses read-only for discovery, events, tokenreviews/SAR for Contract 10 API; no Secret list/watch; Secrets get/create/update controller-guarded; OpenTelemetry collector workloads non-root/read-only-rootfs where possible; tenant isolation enforced by attribution (BR3.1/BR3.2/BR3.3), unscoped queries rejected, tenant A never sees tenant B data | RBAC matrix drift tests; tenant-isolation CI suite across metrics/logs/traces/profiles; no Secret list/watch test | NFR3.2, FR4.3, FR5.5 |
| NFR3.3 | TLS and secret handling | OTLP receivers/exports over TLS where configured; Contract 10 status API TLS-only listener (`operator-otel-tls` or shared U1 cert manager Secret with SANs for `otel-pipeline`; Service port 8443→pod listener 8447) with TokenReview bearer/OIDC + SubjectAccessReview fail-closed 401/403/503; collector→Kafka/backends TLS using per-stack/U2/U3 CA; streaming/backend/Collector credentials via Kubernetes Secret references (SecretReference) never in spec/status/logs/events; no hardcoded credentials | TLS handshake tests (status listener/collector/Kafka/backends), 401/403 tests, secret-leak/redaction tests | NFR3.3 |
| NFR3.7 | Auditable pipeline/config changes | OTelCollector/BatchJob/Instrumentation validation changes, adapter failures, configuration applies emitted as Kubernetes Events/conditions and audit hook references via U1/U14 immutable audit store; no secret content | Event/audit hook tests | NFR3.7 |
| NFR7.4 | Actionable secret-free errors | Invalid collector configs, unsupported instrumentation language/image, adapter/backend failures, malformed contract messages yield conditions/Events/ErrorResponse with cause + next action, never secret values or credentials | Error-path/redaction tests | NFR7.4, BR1.3/BR2.3/BR4.4/BR5.2 |
| NFR9.4 | Data minimisation/redaction | Pipeline stores/forwards telemetry per tenant scope; no raw secrets/personal data in TelemetrySummary/CostMetrics/logs/conditions; sensitive fields redacted per tenant dataClassification (U2/U14 scope); quarantine holds no tenant-visible data | Schema/redaction tests; tenant scope tests | NFR9.4 |
| NFR10.1 | OSS/license compliance and no cloud default | Default profile uses only OSS OTel Collector, in-cluster Kafka-compatible broker, OSS batch backends, no cloud SDK/cloud-managed dependency; all images pinned by digest in U15 offline bundle; no AGPL linking into core (Grafana separate owned U3) | License/import/binary scan; offline bundle/manifest test; no cloud SDK default integration test | NFR10.1, FR4.4 |

## Threat considerations
- Untrusted telemetry payloads/label values are bounded and validated; high-cardinality label bombs handled per policy not memory exhaustion; malformed/oversized messages quarantined without crashing collector.
- Spoofed tenantId/labels overridden by trusted namespace mapping (U2 Contract 22/26); missing/ambiguous identity goes to quarantine (never tenant-visible); tenant isolation tests exercise metrics/logs/traces/profiles query paths.
- Kafka/backend/streaming credentials from Secrets referenced by SecretReference; status/errors/logs redacted; no token/credential in Event message.
- Auto-instrumentation hooks only for allowlisted U15 pinned images and supported languages; unsupported declaration does not mutate workloads; selector matches only workload in namespace.
- Batch jobs execute constrained queries through backend adapters with bounded resources/backpressure; no arbitrary shell/code execution; output refs validated.
