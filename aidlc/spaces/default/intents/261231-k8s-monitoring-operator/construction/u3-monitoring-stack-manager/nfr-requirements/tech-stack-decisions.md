# NFR Requirements — Technology Stack Decisions (u3-monitoring-stack-manager)

## Sources
- [functional-spec] Functional Design — functional-spec.md (u3-monitoring-stack-manager workflows WF-1..WF-5, state machines SM-1..SM-3)
- [rules] Functional Design — rules.md (BR1.1–BR4.3)
- [requirements] Requirements Analysis — requirements.md (NFR1–NFR12)
- [contract-summary] Contract Design — contract-summary.md (Contracts 2, 9, 3/4/7/8/10/22/26 cross-unit boundaries)

## Decisions
| Area | Decision | Rationale | Alternatives rejected |
|---|---|---|---|
| Language/framework | Go + controller-runtime/Open Operator SDK; U3 controllers in internal/monitoring with CRD API types in api/v1alpha1 | Shared U1 framework, typed reconciliation, team strength | Rust/Java/Python controllers |
| Stack components | Managed mode deploys OSS Prometheus or Mimir (via Contract 2 amendment C2-A2 prometheus.backend), Loki, Tempo, Grafana, Alertmanager as separate Kubernetes workloads; attach mode validates existing endpoints/credentials | Contract 2 and FR3; Grafana AGPL boundary requires separate service | Embedded Grafana library; monolithic bundled monitoring process |
| Grafana integration | Separate Deployment/Service/ServiceAccount; provision datasources/dashboards over Grafana HTTP API with credentials from Kubernetes Secret refs; never linked/imported (AGPL boundary) | FR16.1/project Forbidden; latest Grafana features without AGPL contamination | Embed Grafana in operator binary; forked Grafana |
| Credentials | Kubernetes Secrets referenced by SecretReference (name/key) in MonitoringStack spec via Contract 2 amendment C2-A1; values never in CRD/status/logs | Secret-free CRDs, GitOps-safe, air-gap compatible | Inline credentials in CR spec |
| Catalog/drift | Declarative Git-managed dashboard/datasource catalog reconciled to Grafana API with drift detection/reporting (Drifted to InSync) | AC2.3.2/GitOps compatibility | Imperative one-time provisioning; manual Grafana edits only |
| Alerting | Prometheus rule files/rule groups validated (PromQL parser/promtool-compatible) and applied tenant-namespaced; Alertmanager config with tenant-scoped routes/receivers and Secret refs | AC2.4.1–2.4.3; tenant isolation | Unvalidated raw config inject; shared global receivers without tenant scope |
| Discovery trigger | U3's own read-only controller-runtime informers/cache over Nodes/Namespaces/Deployments/StatefulSets/DaemonSets/Pods; no U1-to-U3 discovery contract | Avoids new cross-unit contract; self-contained; reuses existing operator RBAC read permissions | Dependency on U1 discovery snapshot (no contract) |
| Persistence | Kubernetes API/etcd only; Grafana/Prometheus/Loki/Tempo/Alertmanager own their storage; no U3 external DB | Air-gap friendly, HA | External metadata database |
| Toolchain/testing | Go table-driven tests, envtest/kind, golangci-lint/gosec/govulncheck from U1; 80% coverage excluding generated code; Grafana/Alertmanager mocked via HTTP stubs | Team practices and shared toolchain | Manual-only testing |

## Compatibility and toolchain requirements
| ID | Requirement | Target | Verification | Source |
|---|---|---|---|---|
| NFR6.1 | Kubernetes support | Kubernetes 1.27+; standard workloads/Services/CRDs/NetworkPolicy | envtest/kind version matrix | NFR6.1 |
| NFR6.2 | eBPF kernel/BTF requirement | N/A — owned by U11 eBPF Profiling | Cross-unit check | NFR6.2 |
| NFR6.3 | Architecture support | Required multi-arch (linux/amd64 + linux/arm64) images: operator-core (U3 controller), Grafana, Prometheus or Mimir, Loki, Tempo, Alertmanager; CI verifies multi-arch manifest/index for each image | Multi-arch image/build manifest verification test | NFR6.3 |
| NFR6.4 | OTel Collector compatibility | N/A — owned by U4 OTelPipeline; U3 creates datasources targeting OTLP pipeline outputs | Cross-unit check | NFR6.4 |
| NFR6.5 | Installation and GitOps compatibility | U3 CRDs/RBAC/controller packaged in operator Helm/manifests/OLM via U15; Grafana/Prometheus/Loki/Tempo/Alertmanager images deployable from offline bundle; rendered manifests compatible with ArgoCD and Flux GitOps (deterministic output, no cluster-mutating hooks required, declarative CRDs/values, documented sync/health checks) | Helm template/kubeconform tests; ArgoCD/Flux manifest validation fixture; bundle fixture | NFR6.5 |
| NFR6.6 | Air-gapped operation | No external network access required; component images/Helm charts from offline OCI bundle; attach probes target in-cluster endpoints | Air-gapped kind test | NFR6.6 |
| NFR6.7 | Grafana/OTel/CI integration | Grafana separate deployment integrated over HTTP API; OTLP pipeline endpoints from U4; CI validates stack/dashboards/rules | Kind e2e + Grafana stub + pipeline fixture | NFR6.7 |
| NFR7.1 | Dashboard accessibility/CLI (U8/U9 owned) | N/A — owned by U8 DashboardUI/U9 CLI; U3 supplies data endpoints | Cross-unit check | NFR7.1 |
| NFR7.2 | Time-to-first-value (U8/U9/U15 owned) | N/A — onboarding UX owned by U8/U9/U15; U3 starter dashboards aid readiness | Cross-unit check | NFR7.2 |
| NFR7.3 | API/CRD documentation | MonitoringStack CRD/API docs with examples versioned with releases; docs lint/link check | Docs check in CI | NFR7.3 |
| NFR7.4 | Actionable errors | Secret-free actionable errors/conditions/events for invalid attach/rules/catalog/provisioning | Error-path tests | NFR7.4 |
| NFR8.1 | Coverage floor | 80% line coverage per module excluding generated code | CI coverage gate | NFR8.1 |
| NFR8.2 | Test ladder | BDD for stack/security behaviours + unit/envtest/kind e2e + tenant-isolation dashboard/rule tests; go test -race for controllers | CI test matrix | NFR8.2 |
| NFR8.3 | Toolchain/linters | gofmt/goimports, golangci-lint/gosec/govulncheck, YAML/Helm kubeconform/kube-linter/hadolint/actionlint; Critical/High block | CI lint job | NFR8.3 |
| NFR8.4 | Port/adapter boundary | Stack core uses defined interfaces (Grafana/prometheus client ports); no concrete adapter/cloud SDK imports | Architecture import test | NFR8.4 |
| NFR8.5 | Regression/flake discipline | Reproducing regression per defect; flake tracking; JUnit/coverage artifacts | CI artifact retention; review checklist | NFR8.5 |
| NFR8.6 | API/CRD compatibility | Versioning/deprecation/upgrade tests from previous minor for MonitoringStack | Upgrade fixture CI | NFR8.6 |
| NFR9.1 | Compliance mappings | N/A — owned by U14 ComplianceMapper | Cross-unit check | NFR9.1 |
| NFR9.2 | Audit retention >=90 days | N/A — audit stores U1/U14; U3 emits events/conditions and references immutable audit records | Audit reference test | NFR9.2 |
| NFR9.3 | Per-tenant retention/deletion | Stack/rule/datasource tenant scoping; telemetry retention/deletion execution owned by U14/U4 per tenant scope Contract 26; U3 honors retention config | Tenant scope/retention config test | NFR9.3 |
| NFR9.4 | Data minimisation | U3 stores only stack/health/endpoint/rule metadata; no telemetry bodies/credentials | Schema review + secret-leak tests | NFR9.4 |
| NFR10.1 | OSS/license compliance | AGPL Grafana separate deployment never linked; permissive allowlist and SBOM/license gates via U15 | License/import/binary scan; manifest test | NFR10.1 |
| NFR10.2 | Resource budget and documented component overhead | Controller budget under conditions in performance-requirements NFR10.2 (idle <=100m/<=192Mi; steady-state baseline <=250m/<=512Mi; peak churn <=500m/<=768Mi); each shipped managed component (Grafana, Prometheus/Mimir, Loki, Tempo, Alertmanager) MUST have documented CPU/memory overhead plus explicit requests/limits values (e.g., Grafana 100m/128Mi req, 500m/512Mi limit; Prometheus/Mimir 500m/1Gi req, 2/4Gi limit; Loki 250m/512Mi req, 1/1Gi limit; Tempo 250m/512Mi req, 1/1Gi limit; Alertmanager 50m/64Mi req, 200m/256Mi limit; documented in docs/stack-capacity.md and Helm values) | Resource fixtures/Helm values test + docs check | NFR10.2 |
| NFR10.3 | FinOps cost allocation | N/A — owned by U12 FinOpsAllocator | Cross-unit check | NFR10.3 |
| NFR11.1 | AI agent/RAG features | N/A — owned by U10 AI/RAG Pipeline | Cross-unit check | NFR11.1 |
| NFR11.2 | Unified dashboard/chatbot | N/A — owned by U8/U9/U10 | Cross-unit check | NFR11.2 |
| NFR11.3 | RAG pipeline scaling | N/A — owned by U10 AI/RAG Pipeline | Cross-unit check | NFR11.3 |
| NFR11.4 | AI guardrails/security | N/A — owned by U10/AI governance; U3 exposes read-only status endpoints | Cross-unit check | NFR11.4 |
| NFR11.5 | AI action approvals/audit | N/A — owned by U10/U14 | Cross-unit check | NFR11.5 |
| NFR12.1 | Upgrade preserves state | Kubernetes state/CRDs/status preserved; no manual migration | Upgrade fixture test | NFR12.1 |
| NFR12.2 | CRD versioning/conversion | MonitoringStack conversion/deprecation via U1 CRD framework | Conversion round-trip test | NFR12.2 |
| NFR12.3 | Previous-minor upgrade test | N/A — e2e upgrade harness U1/U15; U3 supplies fixture | Cross-unit check | NFR12.3 |

## Candidate contract amendments
- **C2-A1 (Contract 2, U1 owner):** add optional `credentialSecretRef {name, key}` to grafana/prometheus/loki/tempo schema for attach-mode credentials.
- **C2-A2 (Contract 2, U1 owner):** add optional `prometheus.backend` enum `prometheus|mimir` default `prometheus`.
Both must be ratified in Contract Design change control before Code Generation.
