# NFR Requirements — Technology Stack Decisions (u4-otel-pipeline)

## Sources
- [functional-spec] Functional Design — functional-spec.md (u4-otel-pipeline workflows WF-1..WF-7a, WF-6a, WF-7, state machines SM-1..SM-4)
- [rules] Functional Design — rules.md (BR1.1–BR7.3)
- [requirements] Requirements Analysis — requirements.md (NFR1–NFR12, FR4)
- [contract-summary] Contract Design — contract-summary.md (Contracts 3, 10, 19, 20, 21, 23)

## Decisions
| Area | Decision | Rationale | Alternatives rejected |
|---|---|---|---|
| Language/framework | Go + controller-runtime/Open Operator SDK; U4 controllers in `internal/otel` (or `internal/pipeline`) with API types in `api/v1alpha1` | Shared U1 framework/typed reconciliation/team strength | Rust/Java/Python controllers |
| Collector runtime | OpenTelemetry Collector stable (contrib/core components pinned by digest in U15 offline bundle) deployed via OTelCollector mode daemonset/deployment/sidecar using stable Collector config YAML (otlp grpc/http receivers, batch/memory_limiter/tail_sampling processors, otlp/otlphttp/prometheus exporters) | Industry standard, compatible with OTel Collector/Operator conventions (NFR6.4) | Custom collector binary; vendor agents only |
| Controller CRDs | OTelCollector Contract 3 + amendments **C3-A1** Instrumentation CRD, **C3-A2** extra OTelCollector spec fields (relabelingRules, downsampling, retentionTiers, cardinalityLimits.overflowAction/tenantIsolation, traceSampling.correlationKeys, streaming.adapterId/credentialSecretRef, workloadSelector), **C3-A3** spec.batch.backendProfile, **C3-A4** BatchJob CRD; U1 owns CRD framework, U4 consumer | Required for US3.2/3.4/3.5/3.6 acceptance criteria; explicit amendments before implementation | Annotation-only/private fields; no auto-instrumentation surface |
| Contract 10 status API | U4-owned additive **C10-A1** optional `adapters[]` field exposing AdapterStatus for CNI/CSI/streaming failures/unsupported vendors; TLS-only dedicated listener pod port 8447 behind Service `otel-pipeline:8443→8447` (U1 8443/8444, U2 8445, U3 8446) | Satisfies AC2.5.2/2.5.3 reporting; preserves Contract 10 hostname/port; follows port allocation precedent | Separate new API service; exposing only Prometheus metrics |
| Streaming | Pluggable StreamingAdapter interface: offline default `in-cluster Kafka-compatible broker` (`monitoring-kafka` in monitoring-system, KRaft single-node persistent 50Gi PVC, pinned OSS image) handling Contracts 19/20/21/23 `kafka://kafka.svc.cluster.local:9092`; Kafka adapter and Kinesis-compatible adapter (HTTP SigV4-compatible endpoint, no AWS cloud dependency), credentials via SecretReference; OTLP receiver APIs stable across switches | Offline/air-gap default satisfies FR4.4/NFR5.3 and Contracts 19/20/21/23 transport without cloud lock-in | AWS Kinesis cloud SDK required; external managed Kafka; hardcoded broker |
| Batch/analytics | Pluggable BatchBackend interface with default `oss-default` profile (Mimir/Prometheus, ClickHouse, S3-compatible MinIO per U15 offline profile/operator config) air-gapped usable; BatchJob CRD with backpressurePolicy; retention-tier handoff open item C2-A3 to U3 storage | AC3.5.1–3.5.3 air-gap freedom, backend swap without API changes | Cloud-managed batch analytics; closed-source store |
| Auto-instrumentation | Instrumentation CRD C3-A1 hooking workloads via declarative init container/sidecar/OTel Operator instrumentation equivalent for Java/Python/Go/Rust only; supported images from U15 pinned bundle manifest `instrumentation.supportedImages`; unsupported language/image yields Unsupport condition without workload mutation | AC3.2.1–3.2.3; safe/declarative; no workload breakage | Automated mutation of every workload; manual-only instrumentation |
| Tenant attribution/isolation | Telemetry enriched with clusterId/namespace/tenantId/workload/pod via U2 Contract 22/26; node-scoped host metrics use explicit unknown/node sentinel; `tenancy.enrichTenantId=false` requires valid incoming tenantId matching namespace mapping else quarantine; missing/ambiguous goes to documented quarantine scope; U7 also enforces tenant scope | AC3.3.1–3.3.3 security; fail-closed attribution | Trusting client tenantId alone; global default scope |
| High-cardinality/retention | Per-tenant maxSeriesPerTenant/maxLabelCardinality with overflowAction sample/drop/aggregate; relabel/downsample/retention tiers via C3-A2; U4 owns pipeline relabeling/downsampling/tier routing; U3 owns managed storage aging, handoff via open C2-A3 (U1/U3) | AC3.6.1–3.6.3; noisy-neighbour protection | Global limits; no downsampling/relabeling; ignoring retention tiers |
| Persistence | Kubernetes API/etcd for CRs/status; collector persistent queues/broker PVC/batch backend OSS storage (PVC or external S3-compatible MinIO configured); no U4-owned DB | Air-gap friendly, HA | External cloud database |
| Toolchain/testing | Go table-driven tests, envtest/kind, OTLP test clients, stub Kafka/backends/adapters, deterministic fixtures; golangci-lint/gosec/govulncheck from U1; 80% coverage excluding generated code; race tests | Team practices and shared toolchain | Manual-only testing |

## Compatibility and toolchain requirements
| ID | Requirement | Target | Verification | Source |
|---|---|---|---|---|
| NFR6.1 | Kubernetes support | Kubernetes 1.27+ standard APIs/CRDs/workloads | envtest/kind matrix | NFR6.1 |
| NFR6.2 | eBPF kernel/BTF requirement | N/A — owned by U11 eBPF Profiling; U4 ingests Contract 20 profiles | Cross-unit check | NFR6.2 |
| NFR6.3 | Architecture support | Required multi-arch images linux/amd64+arm64: operator-core, otel-collector, monitoring-kafka broker, batch backend components (Mimir/Prometheus, ClickHouse, MinIO where shipped) pinned digest U15 | Multi-arch image manifest check | NFR6.3 |
| NFR6.4 | OTel Collector compatibility | Compatible with stable OTel Collector/Operator conventions; OTLP grpc/http receivers; config schema tested; pinned image version | OTel config schema + kind OTLP client e2e | NFR6.4 |
| NFR6.5 | Installation | U4 CRDs/RBAC/controller/collector images/broker/batch profile packaged in operator Helm/manifests/OLM via U15; ArgoCD/Flux GitOps compatible; offline bundle images by digest | Helm template/kubeconform/render tests; bundle fixture | NFR6.5 |
| NFR6.6 | Air-gapped operation | No external network access; default offline broker/backends/collectors from offline bundle; no cloud calls in default profile | Air-gapped kind e2e network blocked | NFR6.6 |
| NFR6.7 | Grafana/OTel/CI integration | OTLP collectors feed U3-managed backends; OTel semantic conventions/resource attrs; CI validates collector config/sampling/correlation | Kind e2e + OTLP fixture | NFR6.7 |
| NFR7.1 | Dashboard accessibility/CLI (U8/U9 owned) | N/A — owned by U8/U9; U4 supplies telemetry/status APIs | Cross-unit check | NFR7.1 |
| NFR7.2 | Time-to-first-value onboarding | N/A — owned by U8/U9/U15; U4 defaults (daemonset/gateway, offline broker) reduce steps; documented quickstart | Cross-unit check | NFR7.2 |
| NFR7.3 | API/CRD documentation | OTelCollector/Instrumentation/BatchJob CRD docs + examples versioned; docs lint/link check | Docs check CI | NFR7.3 |
| NFR7.4 | Actionable errors | Secret-free actionable conditions/events/errors for config/instrumentation/adapter/batch failures | Error-path tests | NFR7.4 |
| NFR8.1 | Coverage floor | 80% line coverage excluding generated code | CI coverage gate | NFR8.1 |
| NFR8.2 | Test ladder | BDD stack/security behaviours + unit/envtest/kind + tenant isolation + race tests | CI test matrix | NFR8.2 |
| NFR8.3 | Toolchain/linters | gofmt/goimports, golangci-lint/gosec/govulncheck, YAML/Helm kubeconform/kube-linter/hadolint/actionlint; Critical/High block | CI lint job | NFR8.3 |
| NFR8.4 | Port/adapter boundary | StreamingAdapter/BatchBackend/collector renderer behind interfaces; no concrete adapter/cloud SDK imports in core | Architecture import test | NFR8.4 |
| NFR8.5 | Regression/flake discipline | Reproducing regression per defect; flake tracking; JUnit/coverage artifacts | CI artifacts/review checklist | NFR8.5 |
| NFR8.6 | API/CRD compatibility | Versioning/deprecation/upgrade tests previous minor for U4 CRDs | Upgrade fixture CI | NFR8.6 |
| NFR9.1 | Compliance mappings | N/A — owned by U14 ComplianceMapper | Cross-unit check | NFR9.1 |
| NFR9.2 | Audit retention >=90 days | N/A — audit store U1/U14; U4 emits events/conditions/references | Cross-unit check | NFR9.2 |
| NFR9.3 | Per-tenant retention/deletion | U4 honors U2/U14 retention/deletion scope and retention tiers; telemetry erasure execution owned U14/U3 storage; pipeline quarantine no tenant-visible data | Tenant scope/retention config tests | NFR9.3 |
| NFR9.4 | Data minimisation | No raw secrets/PII in summaries/logs/conditions; redaction; store only needed telemetry/identity attributes | Schema/redaction tests | NFR9.4 |
| NFR10.1 | OSS/license compliance | OSS-only default stack; no cloud dependency; AGPL Grafana not linked; pinned images/digests | License/import/binary scan + manifest test | NFR10.1 |
| NFR10.2 | Resource budget | Per-shared operator manager pod budget and per-component requests/limits/overhead table in docs/otel-capacity.md | Resource fixture/Helm values test | NFR10.2 |
| NFR10.3 | FinOps cost allocation | N/A — owned by U12 FinOpsAllocator; U4 publishes CostMetrics Contract 21 (cpuHours/memGbHours) | Contract 21 payload test | NFR10.3 |
| NFR11.1 | AI agent/RAG features | N/A — owned by U10; U4 publishes TelemetrySummary Contract 19 | Contract 19 payload test | NFR11.1 |
| NFR11.2 | Unified dashboard/chatbot | N/A — owned U8/U9/U10 | Cross-unit check | NFR11.2 |
| NFR11.3 | RAG pipeline scaling | N/A — owned U10 | Cross-unit check | NFR11.3 |
| NFR11.4 | AI guardrails/security | N/A — owned U10; U4 summary payload bounded/redacted | Cross-unit check | NFR11.4 |
| NFR11.5 | AI action approvals/audit | N/A — owned U10/U14 | Cross-unit check | NFR11.5 |
| NFR12.1 | Upgrade preserves state | CRs/status/broker PVC/collector config/state preserved; no manual migration | Upgrade fixture test | NFR12.1 |
| NFR12.2 | CRD versioning/conversion | Conversion/deprecation via U1 CRD framework | Conversion round-trip test | NFR12.2 |
| NFR12.3 | Previous-minor upgrade test | N/A — e2e upgrade harness U1/U15; U4 supplies fixture | Cross-unit check | NFR12.3 |

## Candidate contract amendments
- **C3-A1** Instrumentation CRD; **C3-A2** OTelCollector optional fields relabelingRules/downsampling/retentionTiers/cardinalityLimits.overflowAction/cardinalityLimits.tenantIsolation/traceSampling.correlationKeys/streaming.adapterId/streaming.credentialSecretRef/workloadSelector; **C3-A3** spec.batch.backendProfile; **C3-A4** BatchJob CRD — owner U1 (CRD framework), consumer U4.
- **C10-A1** optional `adapters[]` on Contract 10 status — owner U4.
- **C2-A3** open retention-tier handoff to U3 — owner U1/U3.
All should be ratified/confirmed in Contract Design change control before Code Generation.
