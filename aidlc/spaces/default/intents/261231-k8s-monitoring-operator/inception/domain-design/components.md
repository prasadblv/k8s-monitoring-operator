# Domain Design — Component Catalogue

## Sources
- [requirements] Requirements Analysis — requirements.md (FR1–FR16, NFR1–NFR12) and traceability.json
- [stories] User Stories — stories.md (62 stories US1.1–US11.3, epics 1–11)
- [team-practices] Practices Discovery — team-practices.md (port/adapter boundary, polyglot toolchain, 80% coverage, supply-chain gates)
- [mockups] Refined Mockups — mockups.md, interaction-spec.md, design-system-mapping.md (shared API surface, WCAG 2.1 AA, Grafana separate AGPL service)

## Confirmed design answers (Q1–Q7)

- **Component decomposition (Q1):** Bounded context / domain area — 13 components aligned to story epics: OperatorCore, TenancyManager, MonitoringStackManager, OTelPipeline, SecurityPolicyEngine, VulnerabilityGate, AggregationAPI, AiRagPipeline, EbpfProfiling, FinOpsAllocator, CniCsiAdapters, ComplianceMapper, DistributionPackager.
- **Aggregation API (Q2):** One AggregationAPI component — single owner of the versioned API, tenant-aware, RBAC-enforced, paginated; DashboardUI and CLI are separate clients over this API.
- **Entity ownership (Q3):** Every domain entity has exactly one owning component; no shared entity ownership (no design smells).
- **Interaction styles (Q4):** Sync REST/gRPC for admission-gate and query paths (fail-closed, must be available); async/event for observability pipelines, audit recording, RAG indexing, and non-critical notifications.
- **eBPF agent (Q5):** EbpfProfiling as its own component — separate DaemonSet, isolated RBAC, kernel/BTF external dependency, graceful degradation.
- **UI structure (Q6):** DashboardUI and CLI as separate UI components, both clients over AggregationAPI; DashboardUI owns WCAG 2.1 AA, responsive breakpoints, keyboard/screen-reader behavior; CLI component owns plain-text tables, json/yaml output, shell completion.
- **Pluggable adapters (Q7):** Adapter implementations live within their owner components; extension points are documented interfaces within those components (e.g., VulnerabilityGate owns Trivy/Grype adapter implementations as documented SPI interfaces).

---

## Part A — Machine-Readable Component Catalogue

```yaml
components:
  - name: OperatorCore
    summary: >
      Core Kubernetes operator built with Open Operator SDK/controller-runtime.
      Owns CRD lifecycle, reconciliation, status conditions, event emission,
      admission webhook registration, and the CRD framework used by all domain
      components. Provides the port/adapter boundary: operator core depends on
      interfaces it defines, never on concrete adapters or cloud-provider SDKs.
    behaviour: >
      Reconciles watched objects, records observedGeneration and status.conditions
      (PascalCase types), emits Kubernetes Events for state transitions, classifies
      API errors (IsNotFound/IsConflict/IsAlreadyExists), requeues transient failures
      with backoff, records terminal failures without requeue, never panics in
      reconcile or admission handlers.
    responsibilities:
      - CRD definition, versioning, conversion, deprecation policy
      - Controller reconciliation loop and status management
      - Admission webhook server and fail-closed admission path
      - Operator health metrics, conditions, and Events
      - Port/adapter interface definitions (adapters implement ports)
    depends_on: []
    dependents:
      - component: TenancyManager
        interaction: uses CRD framework for Tenant and NamespaceMapping CRDs
        style: sync
      - component: MonitoringStackManager
        interaction: uses CRD framework for MonitoringStack CRDs
        style: sync
      - component: OTelPipeline
        interaction: uses CRD framework for OTelCollector CRDs
        style: sync
      - component: SecurityPolicyEngine
        interaction: registers admission webhooks through OperatorCore
        style: sync
      - component: VulnerabilityGate
        interaction: uses CRD framework for VulnerabilityGatePolicy CRDs
        style: sync
      - component: AggregationAPI
        interaction: queries operator status and CRD objects
        style: sync
      - component: DistributionPackager
        interaction: packages operator code, CRDs, RBAC, webhook manifests
        style: async
    external_dependencies:
      - name: Kubernetes API
        kind: other
        purpose: cluster resource watch, CRD management, admission interception
      - name: cert-manager (optional)
        kind: other
        purpose: automated TLS certificate rotation for webhook serving certs
    entities:
      - name: ManagedCluster
        identifier: clusterUid
        attributes: [name, version, kubeConfigRef, capabilities, discoveredAt, status]
        references: []
      - name: OperatorCondition
        identifier: conditionUid
        attributes: [type, status, reason, message, lastTransitionTime]
        references: []

  - name: TenancyManager
    summary: >
      First-class tenant management: Tenant CRD, namespace-as-tenant mapping,
      RBAC, quotas, rate limits, tenant lifecycle (create/update/suspend/delete),
      and tenant data scoping. Defines tenant isolation boundaries enforced by
      every query path.
    behaviour: >
      Validates Tenant CRs (no duplicate names, no conflicting namespace claims),
      creates/links namespaces and RBAC, enforces per-tenant quotas for ingestion
      volume/cardinality/query concurrency, handles suspend (retains data, stops
      access) and delete (retains tenant data by default, explicit deletion removes
      it with an auditable record).
    responsibilities:
      - Tenant CRD schema, validation, and lifecycle
      - Namespace-as-tenant mapping with conflict detection and precedence
      - Per-tenant RBAC role bindings (viewer/operator/admin)
      - Per-tenant quotas and rate limits
      - Tenant suspend/delete with defined data retention behaviour
    depends_on:
      - component: OperatorCore
        interaction: uses CRD framework for Tenant and NamespaceMapping CRDs
        style: sync
    dependents:
      - component: AggregationAPI
        interaction: provides tenant-scoped data and RBAC context
        style: sync
      - component: FinOpsAllocator
        interaction: provides tenant/namespace ownership for cost allocation
        style: sync
      - component: ComplianceMapper
        interaction: provides tenant scope for retention and data residency
        style: sync
    external_dependencies:
      - name: Kubernetes RBAC
        kind: other
        purpose: tenant role bindings and least-privilege service accounts
    entities:
      - name: Tenant
        identifier: tenantUid
        attributes: [name, displayName, namespaces, quotas, status, createdAt, suspendedAt]
        references: []
      - name: NamespaceMapping
        identifier: mappingUid
        attributes: [namespaceName, tenantUid, mappingType, ownedByTenant]
        references:
          - entity: Tenant
            owned_by: TenancyManager
            relationship: each NamespaceMapping belongs to one Tenant
      - name: RBACRole
        identifier: roleUid
        attributes: [roleName, scope, rules, subjects]
        references:
          - entity: Tenant
            owned_by: TenancyManager
            relationship: each RBACRole is scoped to one Tenant or cluster-wide

  - name: MonitoringStackManager
    summary: >
      Deploys and manages the OSS monitoring stack (Grafana as a separate service,
      Prometheus or Mimir, Loki, Tempo) or attaches to an existing stack.
      Provisions Grafana datasources and dashboards as code from a declarative
      catalog, manages alerting rules and Alertmanager configuration per tenant.
    behaviour: >
      Deploys stack components as separate deployments (Grafana never linked into
      operator binary — AGPL separation), validates attach-mode endpoints and
      credentials, provisions starter dashboards for the cluster→tenant→workload
      hierarchy, validates alerting rules before apply, routes alerts through
      Alertmanager with per-tenant namespacing.
    responsibilities:
      - Grafana/Prometheus/Loki/Tempo deployment and lifecycle
      - Attach-mode validation for existing stacks
      - Grafana datasource and dashboard provisioning as code
      - Alerting rule management with per-tenant namespacing
      - Alertmanager configuration and notification routing
      - Starter dashboard catalog (node, namespace, workload, pod, control-plane,
        observability-pipeline health)
    depends_on:
      - component: OperatorCore
        interaction: uses CRD framework for MonitoringStack CRDs
        style: sync
      - component: OTelPipeline
        interaction: receives telemetry forwarded by OTel Collectors
        style: async
    dependents:
      - component: AggregationAPI
        interaction: exposes stack health, datasource status, and dashboard metadata
        style: sync
    external_dependencies:
      - name: Grafana
        kind: third-party-api
        purpose: dashboard rendering (separately deployed AGPL service)
      - name: Prometheus or Mimir
        kind: database
        purpose: metrics time-series storage
      - name: Loki
        kind: database
        purpose: log storage
      - name: Tempo
        kind: database
        purpose: distributed tracing storage
    entities:
      - name: MonitoringStack
        identifier: stackUid
        attributes: [mode, grafanaEndpoint, prometheusEndpoint, lokiEndpoint, tempoEndpoint, status]
        references: []
      - name: Dashboard
        identifier: dashboardUid
        attributes: [name, kind, tenantScope, grafanaUid, lastProvisioned]
        references:
          - entity: Tenant
            owned_by: TenancyManager
            relationship: each Dashboard is scoped to one Tenant or cluster-wide

  - name: OTelPipeline
    summary: >
      Manages OpenTelemetry Collector deployment and configuration (OTLP gRPC and
      HTTP receivers), streaming ingestion with pluggable adapters (Kafka,
      Kinesis-compatible, offline/on-prem default), batch processing backends,
      high-cardinality optimization (sampling, relabeling, downsampling, retention
      tiers, per-tenant cardinality limits), and trace sampling (head/tail).
    behaviour: >
      Deploys OTel Collectors as DaemonSets/Deployments, applies collector configs
      declaratively, routes telemetry to streaming or batch backends through
      pluggable adapters, enforces per-tenant cardinality limits with
      sample/drop policies, correlates traces with metrics/logs by
      trace/resource identity, supports head and tail-based sampling.
    responsibilities:
      - OTel Collector deployment and configuration
      - OTLP receiver management (gRPC and HTTP)
      - Streaming ingestion adapter management (Kafka, Kinesis-compatible,
        offline/on-prem default profile)
      - Batch processing backend integration (Mimir, ClickHouse, MinIO)
      - High-cardinality time-series optimization and per-tenant cardinality limits
      - Trace sampling (head/tail) and trace/metrics/log correlation
    depends_on:
      - component: OperatorCore
        interaction: uses CRD framework for OTelCollector CRDs
        style: sync
    dependents:
      - component: MonitoringStackManager
        interaction: receives telemetry from OTel Collectors
        style: async
      - component: AggregationAPI
        interaction: exposes pipeline health and collector status
        style: sync
      - component: EbpfProfiling
        interaction: sends eBPF profiles through OTel pipeline
        style: async
      - component: FinOpsAllocator
        interaction: provides usage metrics for cost allocation
        style: async
      - component: CniCsiAdapters
        interaction: receives CNI/CSI metrics for pipeline ingestion
        style: async
      - component: AiRagPipeline
        interaction: ingests telemetry summaries into vector store
        style: async
    external_dependencies:
      - name: Kafka / Redpanda
        kind: queue
        purpose: streaming ingestion (default OSS profile)
      - name: Kinesis-compatible endpoint
        kind: queue
        purpose: optional streaming adapter
      - name: ClickHouse / TimescaleDB
        kind: database
        purpose: batch analytics backend
      - name: MinIO / S3-compatible
        kind: object-store
        purpose: object storage for batch and tiered data
    entities:
      - name: OTelCollector
        identifier: collectorUid
        attributes: [mode, receivers, exporters, processors, status, nodePlacement]
        references: []
      - name: DataBackend
        identifier: backendUid
        attributes: [kind, endpoint, profile, retentionTier, status]
        references: []

  - name: SecurityPolicyEngine
    summary: >
      Extensible security policy model enforced through admission webhooks and/or
      policy engines (OPA Gatekeeper/Kyverno adapters or native checks). Exposes
      extension points (SPI) for custom security checks, policy evaluators,
      vulnerability scanners, and external security frameworks.
    behaviour: >
      Evaluates SecurityPolicy CRDs at admission, supports multiple policy types
      (pod security, workload admission, registry allowlist, image provenance),
      routes policy evaluation through configured adapters, denies workloads that
      violate active policies with a message naming the policy and reason,
      produces auditable records for every decision.
    responsibilities:
      - SecurityPolicy CRD schema and validation
      - Admission webhook policy evaluation
      - Extension point (SPI) registration for custom checks/evaluators
      - Policy engine adapter management (OPA Gatekeeper, Kyverno, native)
      - Secure-by-default admission controls (pod security, image provenance,
        allowlists/denylists) configurable per tenant/cluster
      - Immutable audit record for every admission and policy decision
    depends_on:
      - component: OperatorCore
        interaction: registers admission webhooks through OperatorCore
        style: sync
    dependents:
      - component: VulnerabilityGate
        interaction: gate policies reference security policies
        style: sync
      - component: AggregationAPI
        interaction: exposes policy decisions and audit history
        style: sync
      - component: ComplianceMapper
        interaction: provides policy decisions as compliance evidence
        style: async
    external_dependencies:
      - name: OPA Gatekeeper / Kyverno (optional)
        kind: third-party-api
        purpose: external policy engine adapter
    entities:
      - name: SecurityPolicy
        identifier: policyUid
        attributes: [kind, spec, scope, status, createdAt, updatedAt]
        references:
          - entity: Tenant
            owned_by: TenancyManager
            relationship: each SecurityPolicy is scoped to one Tenant or cluster-wide

  - name: VulnerabilityGate
    summary: >
      Agentic gated deployment: analyzes container images at admission using
      pluggable scanner adapters (Trivy or Grype), produces/consumes SBOM data,
      caches results by image digest with TTL, fail-closed admission blocking
      Critical/High vulnerabilities, time-boxed waivers with automatic expiry,
      explicit emergency bypass via policy only.
    behaviour: >
      Scans images at admission, feeds results into the gate decision,
      fail-closes when the scanner/database cannot complete unless explicit
      policy permits, caches by digest with TTL and invalidates on vulnerability
      DB update, enforces time-boxed waivers, records every decision with an
      auditable reason in the audit trail.
    responsibilities:
      - Container image vulnerability analysis via pluggable scanner adapters
      - SBOM production and consumption
      - Scan result caching by digest with TTL and DB-update invalidation
      - Offline vulnerability database mirroring and scheduled refresh
      - Fail-closed gate: blocks Critical/High by default, configurable per tenant/cluster
      - Time-boxed waivers (justification, owner, scope, automatic expiry)
      - Emergency bypass via explicit policy only, auditable and reviewable
      - Declarative gate policy (CRD, GitOps-compatible) with audit trail
    depends_on:
      - component: SecurityPolicyEngine
        interaction: gate policies reference security policies
        style: sync
      - component: OperatorCore
        interaction: uses CRD framework for VulnerabilityGatePolicy CRDs
        style: sync
    dependents:
      - component: AggregationAPI
        interaction: exposes scan results, gate decisions, and waivers
        style: sync
      - component: ComplianceMapper
        interaction: provides gate decisions and waivers as audit evidence
        style: async
    external_dependencies:
      - name: Trivy / Grype scanner
        kind: third-party-api
        purpose: container image vulnerability scanning
      - name: Vulnerability database (NVD, GitHub Advisory, MITRE ATT&CK)
        kind: other
        purpose: CVE feed with offline mirror path for air-gapped clusters
    entities:
      - name: VulnerabilityGatePolicy
        identifier: policyUid
        attributes: [maxSeverity, blockUnsigned, allowlist, denylist, scope]
        references:
          - entity: Tenant
            owned_by: TenancyManager
            relationship: each policy is scoped to one Tenant or cluster-wide
      - name: ScanResult
        identifier: scanUid
        attributes: [imageDigest, severityBreakdown, affectedPackages, fixAvailability, cachedAt]
        references: []
      - name: ImageVulnerability
        identifier: cveId
        attributes: [severity, package, fixVersion, status]
        references:
          - entity: ScanResult
            owned_by: VulnerabilityGate
            relationship: each ImageVulnerability belongs to one ScanResult
      - name: Waiver
        identifier: waiverUid
        attributes: [justification, owner, scope, expiry, status]
        references:
          - entity: Tenant
            owned_by: TenancyManager
            relationship: each Waiver is scoped to one Tenant or cluster-wide

  - name: AggregationAPI
    summary: >
      Shared versioned API surface serving the dashboard, CLI, and CRDs. No client
      has a private backdoor path to data. Tenant-aware, RBAC-enforced, paginated
      and filtered, with consistent error shapes. Every query path enforces tenant
      isolation.
    behaviour: >
      Exposes a single versioned API (aggregation/query API) that the dashboard,
      CLI, and CRDs all consume. Every list/query is tenant-aware and RBAC-
      enforced, supports pagination/filtering, returns consistent error shapes,
      enforces tenant isolation (no cross-tenant data exposure), handles API
      version deprecation with documented migration paths.
    responsibilities:
      - Versioned aggregation/query API for dashboard, CLI, CRDs
      - Tenant-aware query enforcement (no cross-tenant data leakage)
      - RBAC authorization on every API call (viewer/operator/admin)
      - Pagination and filtering for all list/query results
      - Consistent error shapes across all endpoints
      - API versioning and deprecation policy
      - No private data paths (contract tests verify)
    depends_on:
      - component: OperatorCore
        interaction: queries operator status and CRD objects
        style: sync
      - component: TenancyManager
        interaction: provides tenant scope and RBAC context
        style: sync
      - component: MonitoringStackManager
        interaction: exposes stack health and dashboard metadata
        style: sync
      - component: OTelPipeline
        interaction: exposes pipeline and collector status
        style: sync
      - component: VulnerabilityGate
        interaction: exposes scan results and gate decisions
        style: sync
      - component: SecurityPolicyEngine
        interaction: exposes policy decisions and audit history
        style: sync
      - component: EbpfProfiling
        interaction: exposes profiling status and profile metadata
        style: sync
      - component: FinOpsAllocator
        interaction: exposes cost allocation data
        style: sync
      - component: CniCsiAdapters
        interaction: exposes CNI/CSI health and posture
        style: sync
    dependents:
      - component: DashboardUI
        interaction: consumes the shared API for all dashboard data
        style: sync
      - component: CLI
        interaction: consumes the shared API for all CLI commands
        style: sync
      - component: AiRagPipeline
        interaction: queries aggregated telemetry and policy data
        style: sync
      - component: ComplianceMapper
        interaction: pushes compliance evidence and control mappings asynchronously
        style: async
    external_dependencies: []
    entities: []

  - name: DashboardUI
    summary: >
      Desktop web dashboard with WCAG 2.1 AA conformance, keyboard-only navigation,
      screen-reader support, and small-laptop responsiveness. Renders the cluster→
      namespace/tenant→workload/service→pod/container→telemetry hierarchy, guided
      happy path, security posture view, investigation console, and chatbot.
    behaviour: >
      Consumes the Aggregation API only (no private data path). Provides all
      dashboard screens (install/onboarding, cluster overview, tenant workspace,
      workload detail, Grafana-embedded dashboards, security gate, policy editor,
      alerts, settings). Every screen handles empty/loading/success/error/partial
      states. Accessible per WCAG 2.1 AA: visible focus, ARIA labels, live regions,
      data-table fallbacks for charts, no color-only status.
    responsibilities:
      - All dashboard screens and navigation hierarchy
      - Guided happy path (install → connect → discover → dashboard → investigate)
      - Security posture and gate-decision view
      - Investigation console with query editor and chatbot integration
      - WCAG 2.1 AA accessibility (keyboard-only, screen reader, focus, contrast)
      - Responsive layout down to small-laptop viewports
    depends_on:
      - component: AggregationAPI
        interaction: sole data source for all dashboard content
        style: sync
    dependents: []
    external_dependencies:
      - name: Grafana (embedded panels)
        kind: third-party-api
        purpose: dashboard panel rendering (separately deployed AGPL service)
    entities: []

  - name: CLI
    summary: >
      Terminal CLI operating over the shared Aggregation API. Supports
      install/connect, discovery, status/health, telemetry investigation,
      vulnerability and gate-decision inspection, waiver management, and chatbot.
      Plain-text tables by default, --output json|yaml, shell completion,
      keyboard-first, screen-reader-friendly (no ANSI cursor repositioning).
    behaviour: >
      Calls the Aggregation API for all data. Destructive or policy-changing
      commands require explicit confirmation and produce auditable decisions.
      Works offline against local kubeconfig and in air-gapped clusters. Output is
      never color-only (text labels accompany any color).
    responsibilities:
      - install/connect, discover, status, health commands
      - telemetry investigation commands
      - vulnerability and gate-decision inspection
      - waiver management
      - CLI chatbot (when AI enabled)
      - Explicit confirmation for destructive/policy-changing operations
      - JSON/YAML output and shell completion (bash/zsh/fish)
    depends_on:
      - component: AggregationAPI
        interaction: sole data source for all CLI commands
        style: sync
    dependents: []
    external_dependencies: []
    entities: []

  - name: AiRagPipeline
    summary: >
      AI platform foundations: pluggable LLM provider (local OpenAI-compatible
      endpoint or optional remote API), pluggable embeddings, cluster-local vector
      store, RAG pipeline for large-scale analysis, AI performance-analysis agents
      (Java/Python/Go/Rust), eBPF profiling integration, tenant-scoped retrieval,
      AI safety (prompt-injection defences, no outbound calls in local mode,
      human approval for cluster-changing actions).
    behaviour: >
      Runs AI features on a cluster-local vector store with incremental indexing.
      Treats telemetry and documents as untrusted data. No outbound network calls
      in local/air-gapped mode. AI-proposed actions require explicit human
      approval. Degrades gracefully when no model is available (features hidden
      with status, core monitoring/security unaffected). Tenant-scoped retrieval
      prevents cross-tenant data leaks.
    responsibilities:
      - Pluggable LLM provider abstraction and embedding management
      - Cluster-local vector store and RAG pipeline with incremental indexing
      - AI performance-analysis agents for Java/Python/Go/Rust
      - Tenant-scoped RAG retrieval
      - AI safety: prompt-injection defences, no secret exfiltration,
        human approval for actions
      - CI evaluation harness (groundedness, citation coverage, refusal rate)
      - Graceful degradation when no model is configured
    depends_on:
      - component: AggregationAPI
        interaction: queries aggregated telemetry and policy data
        style: sync
      - component: OTelPipeline
        interaction: ingests telemetry summaries into vector store
        style: async
    dependents: []
    external_dependencies:
      - name: Local LLM endpoint (vLLM/Ollama) or remote API
        kind: third-party-api
        purpose: pluggable model inference (configurable, documented)
      - name: Vector store (pgvector/Qdrant)
        kind: database
        purpose: cluster-local RAG vector storage
    entities:
      - name: RAGDocument
        identifier: docUid
        attributes: [content, embedding, tenantUid, source, indexedAt, updatedAt]
        references:
          - entity: Tenant
            owned_by: TenancyManager
            relationship: each RAGDocument is scoped to one Tenant
      - name: ChatbotSession
        identifier: sessionUid
        attributes: [tenantUid, status, createdAt, lastActivity]
        references:
          - entity: Tenant
            owned_by: TenancyManager
            relationship: each ChatbotSession is scoped to one Tenant

  - name: EbpfProfiling
    summary: >
      eBPF-based profiling integrated with OpenTelemetry. Requires Linux kernel
      5.4+ with BTF for CO-RE-based profiling; degrades gracefully to OTel SDK
      instrumentation when BTF/kernel support is absent. Runs as a separately
      scoped, minimal, privileged DaemonSet isolated from the operator control
      plane. Profiles correlated with traces/metrics/logs in the dashboard and CLI.
    behaviour: >
      Collects eBPF profiles (CO-RE) on supported nodes, links them to OTel
      traces/metrics/logs by identity, exposes profiling status and profile
      metadata through the Aggregation API. On unsupported nodes, reports
      "eBPF unavailable" status and falls back to OTel SDK instrumentation. Runs
      only where explicitly enabled; disabling it leaves the rest of the platform
      unaffected.
    responsibilities:
      - eBPF agent DaemonSet (separately scoped, minimal privileges)
      - CO-RE-based eBPF profiling on kernel 5.4+ with BTF
      - OTel integration: profiles linked to traces/metrics/logs
      - Graceful degradation when BTF/kernel < 5.4
      - Profiling status reporting and OTel SDK fallback
    depends_on:
      - component: OTelPipeline
        interaction: sends profiles through OTel pipeline for correlation
        style: async
    dependents:
      - component: AggregationAPI
        interaction: exposes profiling status and profile metadata
        style: sync
    external_dependencies:
      - name: Linux kernel 5.4+ with BTF
        kind: other
        purpose: eBPF CO-RE support (optional, graceful degradation without it)
    entities:
      - name: Profile
        identifier: profileUid
        attributes: [workloadUid, language, kind, collectedAt, profileDataRef]
        references:
          - entity: Tenant
            owned_by: TenancyManager
            relationship: each Profile is scoped to one Tenant

  - name: FinOpsAllocator
    summary: >
      Basic FinOps cost allocation by tenant and namespace, computed from cluster
      and workload usage metrics through a pluggable on-prem cost model. No
      advanced FinOps dashboards in v1 (explicitly out of scope).
    behaviour: >
      Reads usage metrics from the OTel pipeline, applies a configurable cost
      model, produces per-tenant and per-namespace cost figures, exposes them via
      the Aggregation API and CLI. Tenants with no usage data are reported as
      zero/unknown with a clear reason, never a misleading value.
    responsibilities:
      - Per-tenant and per-namespace cost allocation
      - Pluggable on-prem cost model configuration
      - Zero/unknown reporting for tenants without usage data
      - Cost data exposure via Aggregation API and CLI
    depends_on:
      - component: OTelPipeline
        interaction: reads usage metrics for cost computation
        style: async
      - component: TenancyManager
        interaction: provides tenant/namespace ownership
        style: sync
    dependents:
      - component: AggregationAPI
        interaction: exposes cost allocation data
        style: sync
    external_dependencies: []
    entities:
      - name: CostAllocation
        identifier: allocationUid
        attributes: [tenantUid, namespace, cpuHours, memGbHours, estimatedCost, computedAt]
        references:
          - entity: Tenant
            owned_by: TenancyManager
            relationship: each CostAllocation is scoped to one Tenant

  - name: CniCsiAdapters
    summary: >
      Pluggable adapters for CNI/CSI and cluster-tool monitoring: Cilium/Tetragon,
      Calico, and Rook/Ceph in Phase 2; Portworx and additional adapters later.
      Collects CNI/CSI health and security signals, reports them as metrics/logs/
      traces attributed to cluster and namespace. Unknown adapters are reported
      as unsupported without erroring the stack.
    behaviour: >
      Discovers CNI/CSI components during cluster discovery, enables corresponding
      adapters, collects health and security signals, surfaces them through the
      Aggregation API. If one adapter is unavailable, others and core monitoring
      continue; the failed adapter reports its own status.
    responsibilities:
      - Cilium/Tetragon adapter (network policy, Tetragon security events)
      - Calico adapter (network policy, endpoint health)
      - Rook/Ceph adapter (storage pools, health)
      - Portworx adapter (later phases)
      - Adapter status reporting and failure isolation
    depends_on:
      - component: OTelPipeline
        interaction: sends CNI/CSI metrics into the pipeline
        style: async
    dependents:
      - component: AggregationAPI
        interaction: exposes CNI/CSI health and posture
        style: sync
    external_dependencies:
      - name: Cilium / Tetragon
        kind: other
        purpose: CNI and security observability
      - name: Calico
        kind: other
        purpose: CNI and network policy observability
      - name: Rook / Ceph
        kind: other
        purpose: CSI storage observability
    entities: []

  - name: ComplianceMapper
    summary: >
      Inheritable control mappings for SOC 2 / ISO 27001, PCI DSS, HIPAA,
      GDPR/CCPA, and FedRAMP/CMMC with evidence generated from audit, policy,
      and configuration state. Immutable audit trail (≥ 90 days retention),
      per-tenant retention/deletion (right-to-erasure), data residency through
      region-pinned storage profiles, encryption at rest via pluggable KMS/Vault.
    behaviour: >
      Maps platform controls to compliance frameworks, generates evidence from
      audit/policy/configuration state, enforces retention and deletion policies,
      supports data residency controls, integrates with pluggable KMS/Vault for
      encryption at rest, never writes secrets to logs/events/conditions/errors.
    responsibilities:
      - Inheritable control mappings for SOC 2, ISO 27001, PCI DSS, HIPAA,
        GDPR/CCPA, FedRAMP/CMMC
      - Evidence generation from audit, policy, and configuration state
      - Immutable, tamper-evident audit trail (≥ 90 days retention)
      - Per-tenant retention and deletion (right-to-erasure)
      - Data residency through region-pinned storage profiles
      - Encryption at rest via pluggable KMS/Vault with key rotation
      - No secrets in logs/events/conditions/errors
    depends_on:
      - component: VulnerabilityGate
        interaction: consumes gate decisions and waivers as audit evidence
        style: async
      - component: SecurityPolicyEngine
        interaction: consumes policy decisions as audit evidence
        style: async
      - component: TenancyManager
        interaction: provides tenant scope for retention and deletion
        style: sync
      - component: AggregationAPI
        interaction: receives compliance evidence and control mappings via async push
        style: async
    dependents: []
    external_dependencies:
      - name: KMS / Vault
        kind: other
        purpose: encryption key management and rotation
      - name: Audit storage (append-only)
        kind: database
        purpose: immutable audit trail storage
    entities:
      - name: AuditRecord
        identifier: recordUid
        attributes: [actor, timestamp, action, target, outcome, reason, tenantUid]
        references:
          - entity: Tenant
            owned_by: TenancyManager
            relationship: each AuditRecord is optionally scoped to one Tenant
      - name: ComplianceMapping
        identifier: mappingUid
        attributes: [framework, controlId, evidenceRefs, status]
        references: []

  - name: DistributionPackager
    summary: >
      Produces distribution artifacts: OCI images, Helm charts, plain manifests,
      SBOM, signatures/provenance, and an air-gapped OCI bundle containing mirrored
      images, charts, and vulnerability databases. All artifacts reproducible and
      verified for license compliance (Apache-2.0 operator/CLI, AGPL components
      separate).
    behaviour: >
      Builds OCI images (distroless/minimal, non-root, read-only root filesystem),
      generates Helm charts and plain manifests with drift checks, produces SBOM
      and image signing/provenance, assembles air-gapped OCI bundles for offline
      install and refresh, validates OLM bundle/CSV in CI, fails the build on
      AGPL-in-binary or disallowed-license violations.
    responsibilities:
      - OCI image build (minimal/distroless, non-root, read-only rootfs)
      - Helm chart and plain manifest generation with drift checks
      - SBOM generation and image signing/provenance
      - Air-gapped OCI bundle assembly (images, charts, vulnerability DBs)
      - OLM bundle/CSV validation in CI
      - License compatibility gate (permissive allowlist, AGPL separation)
      - Offline mirror refresh for air-gapped environments
    depends_on:
      - component: OperatorCore
        interaction: packages operator code, CRDs, RBAC, webhook manifests
        style: async
    dependents: []
    external_dependencies:
      - name: OCI registry
        kind: other
        purpose: image storage and distribution
      - name: Helm repository
        kind: other
        purpose: chart storage and distribution
    entities: []
```

---

## Part B — Human-Readable View

### Component Diagram

```mermaid
flowchart LR
    subgraph ControlPlane[Control Plane Components]
        OC[OperatorCore<br/>CRD framework,<br/>reconciliation,<br/>admission webhook]
        TM[TenancyManager<br/>Tenant CRD,<br/>namespace mapping,<br/>quotas]
        MSM[MonitoringStackManager<br/>Grafana/Prometheus/<br/>Loki/Tempo lifecycle]
        OTP[OTelPipeline<br/>Collectors,<br/>streaming/batch,<br/>cardinality limits]
        SPE[SecurityPolicyEngine<br/>Policy CRDs,<br/>admission webhooks,<br/>SPI extensions]
        VG[VulnerabilityGate<br/>Image scanning,<br/>fail-closed gate,<br/>waivers]
        AA[AggregationAPI<br/>shared versioned API,<br/>tenant-aware, RBAC]
    end

    subgraph UIComponents[UI Components — clients over AggregationAPI]
        DUI[DashboardUI<br/>WCAG 2.1 AA,<br/>responsive, hierarchy]
        CLI[CLI<br/>plain-text, json/yaml,<br/>shell completion]
    end

    subgraph AIAndInfra[AI, Profiling, and Infrastructure Components]
        ARP[AiRagPipeline<br/>LLM, RAG, vector store,<br/>AI agents]
        EP[EbpfProfiling<br/>eBPF agent,<br/>OTel integration]
        FA[FinOpsAllocator<br/>cost allocation,<br/>tenant/namespace]
        CA[CniCsiAdapters<br/>Cilium, Calico,<br/>Rook/Ceph]
        CM[ComplianceMapper<br/>control mappings,<br/>audit trail,<br/>retention]
        DP[DistributionPackager<br/>OCI images, Helm,<br/>air-gapped bundle]
    end

    OC --> TM
    OC --> MSM
    OC --> OTP
    OC --> SPE
    OC --> VG
    OC --> AA
    TM --> AA
    TM --> FA
    TM --> CM
    MSM --> OTP
    MSM --> AA
    OTP --> AA
    OTP --> EP
    OTP --> FA
    OTP --> CA
    OTP --> ARP
    SPE --> VG
    SPE --> AA
    SPE --> CM
    VG --> AA
    VG --> CM
    AA --> DUI
    AA --> CLI
    AA --> ARP
    EP --> AA
    FA --> AA
    CA --> AA
    CM --> AA
    DP -.-> OC
```

### Component Summary

| Component | Purpose | Depends On | Dependents | Entities Owned |
|---|---|---|---|---|
| OperatorCore | CRD framework, reconciliation, admission webhook | — | TenancyManager, MonitoringStackManager, OTelPipeline, SecurityPolicyEngine, VulnerabilityGate, AggregationAPI, DistributionPackager | ManagedCluster, OperatorCondition |
| TenancyManager | Tenant CRD, namespace mapping, quotas, RBAC | OperatorCore | AggregationAPI, FinOpsAllocator, ComplianceMapper | Tenant, NamespaceMapping, RBACRole |
| MonitoringStackManager | Grafana/Prometheus/Loki/Tempo lifecycle, dashboards, alerts | OperatorCore, OTelPipeline | AggregationAPI | MonitoringStack, Dashboard |
| OTelPipeline | OTel Collectors, streaming/batch, cardinality, trace sampling | OperatorCore | MonitoringStackManager, AggregationAPI, EbpfProfiling, FinOpsAllocator, CniCsiAdapters, AiRagPipeline | OTelCollector, DataBackend |
| SecurityPolicyEngine | Policy CRDs, admission webhooks, SPI extensions | OperatorCore | VulnerabilityGate, AggregationAPI, ComplianceMapper | SecurityPolicy |
| VulnerabilityGate | Image scanning, fail-closed gate, waivers | SecurityPolicyEngine, OperatorCore | AggregationAPI, ComplianceMapper | VulnerabilityGatePolicy, ScanResult, ImageVulnerability, Waiver |
| AggregationAPI | Shared versioned API (dashboard/CLI/CRDs) | OperatorCore, TenancyManager, MonitoringStackManager, OTelPipeline, VulnerabilityGate, SecurityPolicyEngine, EbpfProfiling, FinOpsAllocator, CniCsiAdapters | DashboardUI, CLI, AiRagPipeline, ComplianceMapper | — |
| DashboardUI | Dashboard UI, WCAG 2.1 AA, hierarchy | AggregationAPI | — | — |
| CLI | Terminal CLI, json/yaml, completion | AggregationAPI | — | — |
| AiRagPipeline | LLM, RAG, vector store, AI agents | AggregationAPI, OTelPipeline | — | RAGDocument, ChatbotSession |
| EbpfProfiling | eBPF agent, OTel profiling | OTelPipeline | AggregationAPI | Profile |
| FinOpsAllocator | Cost allocation by tenant/namespace | OTelPipeline, TenancyManager | AggregationAPI | CostAllocation |
| CniCsiAdapters | Cilium/Calico/Rook monitoring | OTelPipeline | AggregationAPI | — |
| ComplianceMapper | Control mappings, audit trail, retention | VulnerabilityGate, SecurityPolicyEngine, TenancyManager, AggregationAPI | — | AuditRecord, ComplianceMapping |
| DistributionPackager | OCI images, Helm, air-gapped bundle | OperatorCore | — | — |

### Entity Ownership

| Entity | Owning Component | Identifier | Attributes | References |
|---|---|---|---|---|
| ManagedCluster | OperatorCore | clusterUid | name, version, kubeConfigRef, capabilities, discoveredAt, status | — |
| OperatorCondition | OperatorCore | conditionUid | type, status, reason, message, lastTransitionTime | — |
| Tenant | TenancyManager | tenantUid | name, displayName, namespaces, quotas, status, createdAt, suspendedAt | — |
| NamespaceMapping | TenancyManager | mappingUid | namespaceName, tenantUid, mappingType, ownedByTenant | Tenant |
| RBACRole | TenancyManager | roleUid | roleName, scope, rules, subjects | Tenant |
| MonitoringStack | MonitoringStackManager | stackUid | mode, grafanaEndpoint, prometheusEndpoint, lokiEndpoint, tempoEndpoint, status | — |
| Dashboard | MonitoringStackManager | dashboardUid | name, kind, tenantScope, grafanaUid, lastProvisioned | Tenant |
| OTelCollector | OTelPipeline | collectorUid | mode, receivers, exporters, processors, status, nodePlacement | — |
| DataBackend | OTelPipeline | backendUid | kind, endpoint, profile, retentionTier, status | — |
| SecurityPolicy | SecurityPolicyEngine | policyUid | kind, spec, scope, status, createdAt, updatedAt | Tenant |
| VulnerabilityGatePolicy | VulnerabilityGate | policyUid | maxSeverity, blockUnsigned, allowlist, denylist, scope | Tenant |
| ScanResult | VulnerabilityGate | scanUid | imageDigest, severityBreakdown, affectedPackages, fixAvailability, cachedAt | — |
| ImageVulnerability | VulnerabilityGate | cveId | severity, package, fixVersion, status | ScanResult |
| Waiver | VulnerabilityGate | waiverUid | justification, owner, scope, expiry, status | Tenant |
| RAGDocument | AiRagPipeline | docUid | content, embedding, tenantUid, source, indexedAt, updatedAt | Tenant |
| ChatbotSession | AiRagPipeline | sessionUid | tenantUid, status, createdAt, lastActivity | Tenant |
| Profile | EbpfProfiling | profileUid | workloadUid, language, kind, collectedAt, profileDataRef | Tenant |
| CostAllocation | FinOpsAllocator | allocationUid | tenantUid, namespace, cpuHours, memGbHours, estimatedCost, computedAt | Tenant |
| AuditRecord | ComplianceMapper | recordUid | actor, timestamp, action, target, outcome, reason, tenantUid | Tenant |
| ComplianceMapping | ComplianceMapper | mappingUid | framework, controlId, evidenceRefs, status | — |

Every entity is owned by exactly one component; no entity has shared ownership.

### External Dependencies

| Component | Dependency | Kind | Purpose |
|---|---|---|---|
| OperatorCore | Kubernetes API | other | cluster resource watch, CRD management, admission interception |
| OperatorCore | cert-manager (optional) | other | automated TLS certificate rotation |
| MonitoringStackManager | Grafana | third-party-api | dashboard rendering (separately deployed AGPL service) |
| MonitoringStackManager | Prometheus or Mimir | database | metrics time-series storage |
| MonitoringStackManager | Loki | database | log storage |
| MonitoringStackManager | Tempo | database | distributed tracing storage |
| SecurityPolicyEngine | OPA Gatekeeper / Kyverno (optional) | third-party-api | external policy engine adapter |
| VulnerabilityGate | Trivy / Grype scanner | third-party-api | container image vulnerability scanning |
| VulnerabilityGate | Vulnerability database | other | CVE feed with offline mirror path |
| DashboardUI | Grafana (embedded panels) | third-party-api | dashboard panel rendering (separately deployed AGPL service) |
| AiRagPipeline | Local LLM endpoint / remote API | third-party-api | pluggable model inference |
| AiRagPipeline | Vector store (pgvector/Qdrant) | database | cluster-local RAG vector storage |
| EbpfProfiling | Linux kernel 5.4+ with BTF | other | eBPF CO-RE support (optional) |
| CniCsiAdapters | Cilium / Tetragon | other | CNI and security observability |
| CniCsiAdapters | Calico | other | CNI and network policy observability |
| CniCsiAdapters | Rook / Ceph | other | CSI storage observability |
| ComplianceMapper | KMS / Vault | other | encryption key management and rotation |
| ComplianceMapper | Audit storage | database | immutable audit trail storage |
| DistributionPackager | OCI registry | other | image storage and distribution |
| DistributionPackager | Helm repository | other | chart storage and distribution |

Infrastructure, databases, caches, queues, and third-party services are external dependencies — never components.

### Rationale

| Component | Why a separate building block |
|---|---|
| OperatorCore | Distinct lifecycle (operator SDK controller-runtime), owns CRD framework and admission webhook, highest change rate for core reconciliation logic |
| TenancyManager | Distinct concern (multi-tenancy), owns Tenant CRD and namespace mapping, data ownership of tenant isolation boundaries |
| MonitoringStackManager | Distinct concern (monitoring stack lifecycle), owns Grafana/Prometheus/Loki/Tempo deployment, AGPL-separated dependency boundary |
| OTelPipeline | Distinct concern (telemetry collection), owns OTel Collectors and pipeline config, high throughput scaling needs independent of other components |
| SecurityPolicyEngine | Distinct concern (security policy), owns SecurityPolicy CRD and SPI, security-critical with fail-closed requirements |
| VulnerabilityGate | Distinct concern (vulnerability gating), owns fail-closed admission decision, distinct failure mode (scanner unavailable) |
| AggregationAPI | Distinct concern (shared API surface), single owner required by FR9.1 to prevent private backdoor paths, tenant-aware query enforcement |
| DashboardUI | Distinct concern (web UI), owns WCAG 2.1 AA and responsive behaviour, separate deployment cadence from CLI |
| CLI | Distinct concern (terminal UI), owns plain-text/json-yaml output, keyboard-first, separate from dashboard |
| AiRagPipeline | Distinct concern (AI/RAG), optional capability with graceful degradation, distinct failure mode (model unavailable) |
| EbpfProfiling | Distinct concern (eBPF profiling), separate DaemonSet with isolated RBAC, kernel/BTF dependency, graceful degradation |
| FinOpsAllocator | Distinct concern (cost allocation), basic-only in v1, reads metrics without writing to core pipeline |
| CniCsiAdapters | Distinct concern (CNI/CSI monitoring), pluggable per adapter, failure isolation (one adapter down doesn't break others) |
| ComplianceMapper | Distinct concern (compliance/audit), immutable audit trail, cross-cutting evidence collection, distinct retention requirements |
| DistributionPackager | Distinct concern (distribution/licensing), build-time concern not runtime, license gate and air-gapped bundle production |

**Alternatives rejected:** A layered architecture (Q2 option B) was rejected because splitting DashboardAPI and CLIAPI risks private backdoor paths, violating FR9.1. Shared entity ownership (Q3 option B) was rejected because ambiguous ownership is a design smell that would compromise tenant isolation — the core security claim. Async-only communication (Q4 option B) was rejected because admission-gate paths must be synchronous and fail-closed. Folding eBPF into OTelPipeline (Q5 option B) was rejected because it weakens the isolation boundary required by FR7.6. A single UI component (Q6 option B) was rejected because dashboard and CLI have distinct accessibility, output format, and deployment concerns. Separate adapter components (Q7 option B) were rejected because adapter implementations are configuration variations within owner components, not independent building blocks with their own lifecycles.

The dependency graph is acyclic. No deliberate cycles exist.

### Component-boundary decision (Q1)

The domain-context decomposition (13 components) was chosen over the layered alternative because it aligns component boundaries with bounded contexts and story epics, gives each component a distinct lifecycle and data ownership, and supports the port/adapter architecture mandated by NFR8.4. The single AggregationAPI component (Q2 option A) guarantees the shared API surface required by FR9.1. All boundary decisions satisfy the well-formedness rules: unique names, symmetric depends_on/dependents, no self-dependency, acyclic graph, single entity ownership.
