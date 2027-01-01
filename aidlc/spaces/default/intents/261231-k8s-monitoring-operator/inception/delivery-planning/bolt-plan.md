# Delivery Planning — Bolt Plan

## Sources
- [requirements] Requirements Analysis — requirements.md (FR1–FR16, NFR1–NFR12)
- [stories] User Stories — stories.md (62 stories US1.1–US11.3, epics 1–11)
- [mockups] Refined Mockups — mockups.md (14 screens S-01–S-14), interaction-spec.md
- [components] Domain Design — components.md (13 components, entity ownership, dependency graph)
- [unit-of-work] Units Generation — unit-of-work.md (15 Units U1–U15, kinds, directories, walking skeleton)
- [unit-of-work-dependency] Units Generation — unit-of-work-dependency.md (28 dependency edges, parallel development batching)
- [unit-of-work-story-map] Units Generation — unit-of-work-story-map.md (62 stories mapped to 15 Units)
- [contract-summary] Contract Design — contract-summary.md (32 contracts: 28 inter-unit, 4 external)
- [team-practices] Practices Discovery — team-practices.md (trunk-based PRs to master, walking skeleton ON, 80% coverage floor, supply-chain gates)

## Definitions used in this plan
- **Bolt:** one build pass over a piece of the work, ending in something that runs. In this plan each Bolt delivers exactly one Unit of Work (U1–U15) with its own Definition of Done, confidence hypothesis, and expected demo, and is squash-merged to `master` as one commit named by the Bolt slug.
- **Unit of Work:** a cohesive, independently testable slice of the system defined in `unit-of-work.md` (15 Units, each with a directory under `platform/`).
- **Walking skeleton:** the smallest working end-to-end slice through the real integration points. Walking skeleton is ON per team practices. The first Units in resolved dependency order — U1 OperatorCore and U2 TenancyManager — form the foundation, and the full end-to-end slice is completed when U3 MonitoringStackManager, U5 SecurityPolicyEngine, and U6 VulnerabilityGate are online (deploy operator → create Tenant CR → monitoring stack ready → vulnerable image blocked with a recorded decision).
- **Definition of Done (DoD):** the conditions a Bolt must satisfy to count as complete (code, tests, coverage, security/lint gates, docs, merged PR).
- **Confidence hypothesis:** the observable behaviour that shipping the Bolt validates or falsifies before later Bolts commit to it.
- **Mob:** the single open-source team (core maintainers + community contributors, best-effort capacity) that plans and builds each Bolt, rotating driver/navigator/researcher roles (see `team-allocation.md`).
- **AggregationAPI:** the single versioned shared API surface owned by U7 that serves the dashboard, CLI, and AI consumers; no client has a private datapath (FR9.1, ADR-002).

## Sequencing summary

Sequencing answer: **value-first** (Phase 1 MVP value first, then Phase 2/3), with the **walking skeleton built first** as a fixed constraint and DAG dependencies respected strictly. No WSJF numeric score was selected. See `risk-and-sequencing-rationale.md` for the full rationale.

| Bolt | Unit(s) | Walking skeleton | One-line outcome |
|---|---|---|---|
| B01 | U1 — OperatorCore | Foundation (1/5) | Operator installs, CRD framework, reconciliation loop, admission webhook server |
| B02 | U2 — TenancyManager | Foundation (2/5) | Tenant CRD, namespace mapping, RBAC roles, quotas, tenant lifecycle |
| B03 | U3 — MonitoringStackManager | Slice (3/5) | OSS monitoring stack deployed or attached; Grafana datasources and dashboards provisioned |
| B04 | U5 — SecurityPolicyEngine | Slice (4/5) | Extensible security policy CRD and admission enforcement, fail-closed defaults |
| B05 | U6 — VulnerabilityGate | Complete (5/5) | Image vulnerability analysis at admission; Critical/High blocked fail-closed with recorded decision |
| B06 | U4 — OTelPipeline | — | OTel Collector deployment, OTLP receivers, streaming/batch pipeline, cardinality limits |
| B07 | U15 — DistributionPackager | — | OCI images, Helm charts, manifests, SBOM, signatures, air-gapped bundle, license gate |
| B08 | U11 — EbpfProfiling | — | Isolated eBPF DaemonSet, CO-RE profiling with OTel integration, graceful degradation |
| B09 | U12 — FinOpsAllocator | — | Basic per-tenant/per-namespace cost allocation through pluggable on-prem cost model |
| B10 | U13 — CniCsiAdapters | — | Pluggable Cilium/Tetragon, Calico, Rook/Ceph adapters with failure isolation |
| B11 | U7 — AggregationAPI | — | Versioned, tenant-aware, RBAC-enforced, paginated shared API surface |
| B12 | U9 — CLI | — | CLI over AggregationAPI: install/connect, discovery, status, investigation, waivers |
| B13 | U14 — ComplianceMapper | — | Control mappings for SOC 2/ISO 27001/PCI DSS/HIPAA/GDPR/FedRAMP and tamper-evident audit trail |
| B14 | U8 — DashboardUI | — | Accessible dashboard (WCAG 2.1 AA) consuming AggregationAPI only |
| B15 | U10 — AiRagPipeline | — | Pluggable LLM/embeddings, RAG pipeline, AI performance analysis, tenant-scoped retrieval, safety guards |

All 15 Bolts follow the topological constraints in `unit-of-work-dependency.md`; none deviates from the dependency DAG. U11, U12, and U13 precede U7 because the DAG declares U7 dependent on them.

---

## Per-Bolt plan

### Bolt B01 — U1 OperatorCore (u1-operator-core)
- **Unit(s) of Work:** U1 — OperatorCore (kind: service; directory `platform/operator/`).
- **Walking-skeleton marker:** Foundation (1/5). First resolved DAG Unit; has no dependencies.
- **Prerequisites:** None. Repository scaffold and Go toolchain/lint config are part of this Bolt's setup.
- **Definition of Done:**
  - CRD framework generates and validates CRD manifests; controller reconciliation loop reconciles a sample CR, records `observedGeneration`, `status.conditions`, and Kubernetes Events; API errors classified (`NotFound`, `Conflict`, `AlreadyExists`).
  - Admission webhook server registers and fails closed when it cannot evaluate; port/adapter interfaces are defined with no concrete adapter or cloud SDK imports in core (NFR8.4).
  - Unit tests (table-driven) and envtest controller/webhook tests pass; `go test -race` clean; coverage ≥ 80% line coverage excluding generated code; `golangci-lint`, `gosec`, `govulncheck` clean; no secrets in logs/events/conditions.
  - Makefile targets for `manifests`, `generate`, `test`, `lint`; generated files excluded from lint/coverage; PR merged to `master` with required checks.
- **Confidence hypothesis:** The operator can be installed from generated manifests, reconciles a custom resource, and exposes a fail-closed admission path with the contract shapes other Units will build on.
- **Expected demo:** `make manifests generate && make test`, then apply CRDs and install the operator on a local cluster; create a sample CR and show `status.conditions` and Events; send a sample admission review and show webhook response.
- **Planned mob:** Mob 1 (Core Maintainer + Community Mob); Security Lead reviews admission webhook path.

### Bolt B02 — U2 TenancyManager (u2-tenancy-manager)
- **Unit(s) of Work:** U2 — TenancyManager (kind: service; directory `platform/operator/internal/tenancy/`).
- **Walking-skeleton marker:** Foundation (2/5) — with U1 completes the U1+U2 smallest working integrated slice foundation.
- **Prerequisites:** B01 (U1).
- **Definition of Done:**
  - Tenant CRD schema (namespaces, quotas, rate limits, RBAC bindings, monitoring scope) implemented per Contract 1; namespaces validated non-empty/unique; conflicting ownership rejected.
  - Namespace mapping supports existing namespaces with conflict detection and defined precedence; RBAC bindings map viewer/operator/admin roles (FR6.2); quotas and rate limits enforced; suspend/delete lifecycle with retention behaviour.
  - Tenant isolation negative tests (cross-tenant access denied) and envtest lifecycle tests pass; coverage ≥ 80%; lint/security clean; contracts verified (Contracts 1, 8, 22, 26).
  - PR merged to `master`.
- **Confidence hypothesis:** A Tenant CR can be created and isolated namespaces mapped without recreating workloads, and tenant scope/RBAC is enforceible by later API paths.
- **Expected demo:** create a Tenant CR with namespaces and RBAC bindings, map an existing namespace, attempt conflicting mapping and show rejection; show tenant quota/RBAC bindings.
- **Planned mob:** Mob 1 (Core Maintainer + Community Mob), Tech Lead + Security Lead review.

### Bolt B03 — U3 MonitoringStackManager (u3-monitoring-stack-manager)
- **Unit(s) of Work:** U3 — MonitoringStackManager (kind: service; directory `platform/operator/internal/monitoring/`).
- **Walking-skeleton marker:** Walking-skeleton slice (3/5) — delivers "monitoring stack ready".
- **Prerequisites:** B01 (U1).
- **Definition of Done:**
  - MonitoringStack CRD (managed/attach modes) per Contract 2; attach mode validates existing Grafana/Prometheus/Loki/Tempo endpoints; managed mode deploys OSS stack with Grafana as a separately deployed service (AGPL never linked, FR16.1).
  - Grafana datasources and dashboards provisioned as code; alerting rules namespaced per tenant and validated; starter dashboards installed.
  - envtest reconciliation and manifest/contract tests pass; coverage ≥ 80%; licence check confirms no AGPL binary linkage; lint/security clean; PR merged.
- **Confidence hypothesis:** The operator can make a monitoring stack ready (managed or attached) and provision usable dashboards from a declarative catalog.
- **Expected demo:** apply MonitoringStack in managed mode on a local cluster; show Grafana/Prometheus/Loki/Tempo endpoints ready, datasources populated, starter dashboard available; apply attach mode against existing endpoints.
- **Planned mob:** Mob 1; Security Lead reviews Grafana AGPL separation and endpoint credential handling.

### Bolt B04 — U5 SecurityPolicyEngine (u5-security-policy-engine)
- **Unit(s) of Work:** U5 — SecurityPolicyEngine (kind: service; directory `platform/operator/internal/security/`).
- **Walking-skeleton marker:** Walking-skeleton slice (4/5) — delivers extensible admission policy enforcement.
- **Prerequisites:** B01 (U1).
- **Definition of Done:**
  - SecurityPolicy CRD schema and validation; admission evaluation endpoint and SecurityPolicy SPI per Contracts 5 and 11; OPA Gatekeeper/Kyverno adapter path plus native checks; extension point registration for custom evaluators; secure-by-default controls configurable per tenant/cluster.
  - Fail-closed defaults: incomplete policy evaluation denies admission; policy decisions carry actor/policy/inputs fields per Contract 25.
  - Admission negative-path tests (deny/allow/waiver/evaluator failure), envtest tests, table-driven unit tests pass; coverage ≥ 80%; lint/security clean; PR merged.
- **Confidence hypothesis:** Security policy can be expressed declaratively and enforced fail-closed at admission, with an extension SPI ready for U6 and custom checks.
- **Expected demo:** create a SecurityPolicy, attempt a violating admission request and show deny with recorded reason; add a custom SPI evaluator and show decision recorded.
- **Planned mob:** Mob 1; Security Lead accountable.

### Bolt B05 — U6 VulnerabilityGate (u6-vulnerability-gate)
- **Unit(s) of Work:** U6 — VulnerabilityGate (kind: service; directory `platform/operator/internal/gate/`).
- **Walking-skeleton marker:** Walking-skeleton completion (5/5) — completes the end-to-end slice: deploy operator → tenant CR → monitoring stack ready → vulnerable image blocked with a recorded decision.
- **Prerequisites:** B01 (U1), B04 (U5).
- **Definition of Done:**
  - VulnerabilityGatePolicy CRD per Contract 6 with `failClosed` const true; pluggable scanner adapters; SBOM production/consumption; digest-keyed scan cache with TTL and DB-update invalidation; Critical/High blocked by default configurable per tenant/cluster.
  - Time-boxed waivers with automatic expiry and audit events; emergency bypass only via explicit auditable policy; never admit when a security-gate check cannot complete (project.md Forbidden).
  - Admission integration tests including fail-closed scanner-unavailable case, waiver expiry, cache invalidation, and recorded gate decisions; coverage ≥ 80%; lint/security clean; PR merged.
- **Confidence hypothesis:** A vulnerable container image is blocked fail-closed at admission with a durable recorded decision, and the full walking-skeleton slice works end to end.
- **Expected demo:** deploy operator with U1/U2/U3/U5/U6; create Tenant CR; show MonitoringStack ready; attempt deploying a vulnerable image and show admission block with recorded decision; verify scanner-DB-offline fails closed.
- **Planned mob:** Mob 1; Security Lead accountable; Tech Lead reviews skeleton checkpoint evidence.

### Bolt B06 — U4 OTelPipeline (u4-otel-pipeline)
- **Unit(s) of Work:** U4 — OTelPipeline (kind: service; directory `platform/operator/internal/otel/`).
- **Walking-skeleton marker:** None (post-skeleton core pipeline).
- **Prerequisites:** B01 (U1).
- **Definition of Done:**
  - OTelCollector CRD per Contract 3; OTLP gRPC/HTTP receivers; pluggable streaming adapters (Kafka/Kinesis-compatible, offline/on-prem default); batch processing backends (Mimir/Prometheus, ClickHouse, S3-compatible object storage such as MinIO); per-tenant cardinality limits; head/tail trace sampling; telemetry enrichment with tenant/cluster/namespace/workload/pod attribution.
  - Pipeline tests and contract tests (Contracts 3, 10, 19, 20, 21, 23) pass; coverage ≥ 80%; lint/security clean; PR merged.
- **Confidence hypothesis:** Telemetry can flow through a pluggable OTel pipeline with tenant attribution and cardinality isolation without changing application-facing APIs.
- **Expected demo:** apply OTelCollector; send OTLP metrics/logs/traces; show ingestion metrics, tenant labels (tenantId/clusterId/namespace/workload/pod), and a per-tenant cardinality limit rejecting excess series.
- **Planned mob:** Mob 1; Core Maintainer + community contributor.

### Bolt B07 — U15 DistributionPackager (u15-distribution-packager)
- **Unit(s) of Work:** U15 — DistributionPackager (kind: packaging; directory `platform/distribution/`).
- **Walking-skeleton marker:** None.
- **Prerequisites:** B01 (U1).
- **Definition of Done:**
  - Minimal/distroless non-root images with read-only root filesystem; pinning by digest, no `latest`; Helm chart and plain manifest generation with drift check; SBOM (SPDX or CycloneDX), image signing and provenance attestation; air-gapped OCI bundle with offline mirrors for images, charts and vulnerability DBs; OLM bundle/CSV validation; license compatibility gate failing on AGPL-in-binary or disallowed licences.
  - Packaging CI checks pass (`helm lint`, `kubeconform`, `yamllint`, `hadolint`, `actionlint`); bundle validation tests pass; PR merged.
- **Confidence hypothesis:** Release artifacts can be produced reproducibly, verified for provenance/SBOM, and installed in air-gapped environments with a permissive-only license posture.
- **Expected demo:** build OCI image, Helm chart, manifests, SBOM and signature; run license gate and show AGPL binary attempt fails; show OCI bundle contents and install from bundle offline.
- **Planned mob:** Mob 1; Security Lead reviews supply-chain gates.

### Bolt B08 — U11 EbpfProfiling (u11-ebpf-profiling)
- **Unit(s) of Work:** U11 — EbpfProfiling (kind: service; directory `platform/operator/internal/ebpf/`).
- **Walking-skeleton marker:** None.
- **Prerequisites:** B06 (U4).
- **Definition of Done:**
  - Separately scoped minimal-privilege DaemonSet isolated from operator control plane (FR7.6, ADR-005); CO-RE profiling on Linux ≥ 5.4 with BTF; probe types kprobe/uprobe/tracepoint/perf_event; profiles emitted on Contract 20 with required tenant/cluster/namespace/workload attribution; traces/metrics/logs correlation.

  - Graceful degradation to OTel SDK instrumentation when kernel/BTF unavailable; `phase` (Ready/Degraded/Unsupported) and conditions reported via Contract 13; no node crash or admission path impact.
  - Contract 32 kernel interface tests + graceful-degradation tests pass; coverage ≥ 80%; lint/security clean; PR merged.
- **Confidence hypothesis:** eBPF profiling can be enabled on supported kernels and degrades safely when unsupported, without compromising node or operator stability.
- **Expected demo:** run eBPF agent on supported Linux node; show profiles linked to traces/metrics/logs; run on unsupported kernel/BTF and show graceful degradation with Degraded/Unsupported phase and fallback instrumentation.
- **Planned mob:** Mob 1 with community eBPF contributor; Security Lead reviews privileged DaemonSet scope.

### Bolt B09 — U12 FinOpsAllocator (u12-finops-allocator)
- **Unit(s) of Work:** U12 — FinOpsAllocator (kind: service; directory `platform/operator/internal/finops/`).
- **Walking-skeleton marker:** None.
- **Prerequisites:** B02 (U2), B06 (U4).
- **Definition of Done:**
  - Basic per-tenant and per-namespace cost allocation from usage metrics (Contract 21 with clusterId, tenantId, namespace); pluggable on-prem cost model; zero/unknown reporting for tenants without usage data with clear reason; API exposure (Contract 14); advanced FinOps dashboards out of scope (FR3.7).
  - Allocation computation tests and contract tests pass; coverage ≥ 80%; lint/security clean; PR merged.
- **Confidence hypothesis:** Cluster cost can be allocated per tenant/namespace using on-prem cost inputs with predictable zero/unknown handling.
- **Expected demo:** feed usage metrics; show per-tenant/namespace allocation with estimated cost and a tenant with no usage reported as zero/unknown with reason.
- **Planned mob:** Mob 1; core maintainer + community contributor.

### Bolt B10 — U13 CniCsiAdapters (u13-cni-csi-adapters)
- **Unit(s) of Work:** U13 — CniCsiAdapters (kind: library; directory `platform/operator/internal/adapters/`).
- **Walking-skeleton marker:** None.
- **Prerequisites:** B06 (U4).
- **Definition of Done:**
  - Pluggable adapter framework with Cilium/Tetragon, Calico, and Rook/Ceph adapters; adapter metrics emitted on Contract 23 with required tenant/cluster/namespace attribution; failure isolation so one adapter failure does not break others; unknown adapters reported unsupported without erroring stack; adapter status via Contract 15.
  - Adapter contract tests for all three adapters plus failure/unknown-adapter tests pass; coverage ≥ 80%; lint/security clean; PR merged.
- **Confidence hypothesis:** CNI/CSI monitoring can be extended through pluggable adapters without destabilising the pipeline when one adapter or backend is unavailable.
- **Expected demo:** enable Cilium, Calico, and Rook/Ceph adapters; show CNI/CSI metrics in pipeline with tenant attribution; simulate one adapter failure and show other adapters continue and status reports isolation.
- **Planned mob:** Mob 1 with community CNI/CSI contributor; Security Lead reviews adapter surface.

### Bolt B11 — U7 AggregationAPI (u7-aggregation-api)
- **Unit(s) of Work:** U7 — AggregationAPI (kind: service; directory `platform/operator/internal/api/`).
- **Walking-skeleton marker:** None.
- **Prerequisites:** B01–B06, B08, B09, B10 (DAG: U1–U6, U11–U13).
- **Definition of Done:**
  - Versioned OpenAPI surface per Contracts 16, 17, 18, 29: listWorkloads, getWorkloadTelemetry, listGateDecisions, waiver list/create/revoke; consistent `{items,total,page,pageSize}` pagination and cursor-free list endpoints; tenant-scoping middleware; RBAC enforcement on every call with `x-required-roles` roles viewer/operator/admin (operator/admin for waiver writes); consistent error shapes; API versioning/deprecation.
  - Contract tests verify no private data path for DashboardUI/CLI/AiRagPipeline and tenant-isolation negative tests pass; waiver changes flow to Contract 24 audit events; coverage ≥ 80%; lint/security clean; PR merged.
- **Confidence hypothesis:** All client consumers can use one versioned, tenant-scoped, RBAC-enforced API surface with uniform pagination and no private backdoor.
- **Expected demo:** call listWorkloads/telemetry/gate decisions/waivers as viewer/operator/admin across two tenants; show pagination, 403 on cross-tenant access, and waiver create/revoke.
- **Planned mob:** Mob 1; Tech Lead + Security Lead review tenant/RBAC middleware.

### Bolt B12 — U9 CLI (u9-cli)
- **Unit(s) of Work:** U9 — CLI (kind: ui; directory `platform/cli/`).
- **Walking-skeleton marker:** None.
- **Prerequisites:** B11 (U7).
- **Definition of Done:**
  - CLI binary over AggregationAPI (Contract 30): install/connect, discovery, status/health, telemetry investigation, vulnerability/gate decision inspection, waiver list/create/revoke, explicit confirmation for destructive/policy-changing actions; `--output json|yaml` matching API envelopes; plain-text tables; shell completion bash/zsh/fish; keyboard-first/screen-reader-friendly with no ANSI cursor repositioning; kubeconfig/OIDC auth honored.
  - Command tests + contract tests pass; coverage ≥ 80%; lint/security clean; PR merged. Open Questions from Contract Design (uncontracted CLI surfaces) resolved before implementing those surfaces.
- **Confidence hypothesis:** Operators can perform the guided happy path and investigation from a terminal using only the shared AggregationAPI, with accessible output and safe destructive confirmations.
- **Expected demo:** install CLI; run `workloads list --output json` and `gate decisions list --tenant ...`; create/revoke a waiver; show confirmation prompt and non-zero exit code on 403.
- **Planned mob:** Mob 1; core maintainer + community contributor.

### Bolt B13 — U14 ComplianceMapper (u14-compliance-mapper)
- **Unit(s) of Work:** U14 — ComplianceMapper (kind: service; directory `platform/operator/internal/compliance/`).
- **Walking-skeleton marker:** None.
- **Prerequisites:** B02 (U2), B04 (U5), B05 (U6), B11 (U7).
- **Definition of Done:**
  - Inheritable control mappings for SOC 2, ISO 27001, PCI DSS, HIPAA, GDPR/CCPA, FedRAMP/CMMC; evidence generation from Contract 24/25/27 events; immutable tamper-evident audit trail with ≥ 90 days retention; per-tenant retention and deletion (right to erasure); per-region storage profiles for data residency; encryption at rest via pluggable KMS/Vault; no secrets in logs/events/conditions/errors.
  - Audit immutability/tamper-evidence tests, retention/deletion tests, mapping tests pass; coverage ≥ 80%; lint/security clean; PR merged.
- **Confidence hypothesis:** Gate decisions, policy decisions, waivers and configuration state can be mapped to compliance controls and retained immutably with tenant-scoped deletion.
- **Expected demo:** emit gate/policy/waiver events; show generated evidence mapped to SOC 2/ISO controls; attempt tampering audit record and show detection; run tenant deletion and show retention behaviour.
- **Planned mob:** Mob 1; Security Lead + compliance community reviewer.

### Bolt B14 — U8 DashboardUI (u8-dashboard-ui)
- **Unit(s) of Work:** U8 — DashboardUI (kind: ui; directory `platform/dashboard/`).
- **Walking-skeleton marker:** None.
- **Prerequisites:** B11 (U7).
- **Definition of Done:**
  - TypeScript dashboard implementing screens S-01–S-14 over AggregationAPI only (no private data path); guided happy path install → connect → discover → dashboard → investigate; security posture and gate-decision views; investigation console with query editor and chatbot integration; Grafana embedded as separate AGPL service; WCAG 2.1 AA (keyboard-only, screen reader, focus, contrast) and small-laptop responsiveness; `tsc --noEmit` strict, ESLint/Prettier clean, tests coverage ≥ 80%.
  - Accessibility and screen tests pass; contract tests against AggregationAPI pass; PR merged.
- **Confidence hypothesis:** Users can complete the guided happy path and investigate incidents/security posture accessibly from the dashboard, consuming only the shared API.
- **Expected demo:** walk through S-01 install/connect, S-03 tenant workspace, S-06 security gate, S-09 investigation console; run keyboard-only navigation and screen-reader smoke check; show small-laptop layout.
- **Planned mob:** Mob 1 with community frontend contributor; Tech Lead reviews accessibility evidence.

### Bolt B15 — U10 AiRagPipeline (u10-ai-rag-pipeline)
- **Unit(s) of Work:** U10 — AiRagPipeline (kind: service; directory `platform/operator/internal/ai/`).
- **Walking-skeleton marker:** None (last in value-first sequence; highest skill-gap area, staffed with recruited AI/ML contributors).
- **Prerequisites:** B06 (U4), B11 (U7).
- **Definition of Done:**
  - Pluggable LLM provider abstraction and embeddings; local OpenAI-compatible endpoint plus optional remote provider (disabled in air-gapped mode, FR12.4/NFR11.3); cluster-local vector store and RAG pipeline with incremental indexing from Contract 19 telemetry summaries; tenant-scoped retrieval; AI performance-analysis agents for Java/Python/Go/Rust; AI safety: prompt-injection defences, human approval for cluster-changing actions; graceful degradation when no model available.
  - RAG/retrieval/tenant-isolation/LLM-fallback tests pass; coverage ≥ 80%; lint/security clean; PR merged.
- **Confidence hypothesis:** The AI assistant can answer grounded performance questions from tenant-scoped telemetry with no outbound requirement in air-gapped mode and safe fallbacks when no model is present.
- **Expected demo:** index telemetry summaries; ask a performance question about a Java/Python/Go/Rust workload; show grounded answer with citations and tenant scoping; disable model and show graceful degradation; verify air-gapped mode makes no outbound calls.
- **Planned mob:** Mob 1 with community AI/ML contributors; Security Lead reviews prompt-injection and data-egress controls.

---

## Bolt-to-DAG compliance
- Every Unit appears in exactly one Bolt (15 Units, 15 Bolts).
- Every dependency edge is respected: U2–U6 after U1; U6 after U5; U11, U12, U13 after U4 (U12 also after U2); U7 after U1–U6, U11, U12, U13; U8, U9 after U7; U14 after U2, U5, U6, U7; U10 after U4, U7; U15 after U1.
- No independent Units are scheduled in parallel: execution is serial single-mob per Q4.
- Walking-skeleton sequence B01→B05 respects the DAG and delivers the full end-to-end slice before post-skeleton Units.

## Construction execution assumptions
- **Construction Checkpoints:** enabled.
- **Construction Iteration:** unit-major (current recorded setting).
- **Construction Execution:** serial (current recorded setting; single mob).
- **Construction verification command:** unset — this is a greenfield repository with no runnable project check yet. Verification command selection is deferred; the first Unit/batch checkpoint will ask for the command before verification, as permitted for greenfield work.
