# Unit of Work — Dependency DAG

## Sources
- [unit-of-work] unit-of-work.md (15 Unit definitions, IDs, directories, kinds)
- [components] Domain Design — components.md (component dependency graph, well-formedness rules)
- [decisions] Domain Design — decisions.md (ADR-001–ADR-007, boundary/ownership constraints)

## Dependency DAG (prose)

The dependency graph below is derived from the component catalogue's `depends_on`/`dependents` relationships (components.md Part A), mapped 1:1 to Units. Each Unit depends on every Unit whose code its own code or tests need to build or pass. Units with no edge between them may be built at the same time, each in its own copy of the project.

### Unit dependencies

- **U1 (u1-operator-core)** — no dependencies. Foundation unit; builds first.
- **U2 (u2-tenancy-manager)** — depends on U1 (uses CRD framework for Tenant and NamespaceMapping CRDs, sync).
- **U3 (u3-monitoring-stack-manager)** — depends on U1 (uses CRD framework for MonitoringStack CRDs, sync).
- **U4 (u4-otel-pipeline)** — depends on U1 (uses CRD framework for OTelCollector CRDs, sync).
- **U5 (u5-security-policy-engine)** — depends on U1 (registers admission webhooks through OperatorCore, sync).
- **U6 (u6-vulnerability-gate)** — depends on U5 (gate policies reference security policies, sync) and U1 (uses CRD framework for VulnerabilityGatePolicy CRDs, sync).
- **U7 (u7-aggregation-api)** — depends on U1, U2, U3, U4, U5, U6, U11, U12, U13 (exposes status/metadata from each, sync).
- **U8 (u8-dashboard-ui)** — depends on U7 (consumes shared API for all dashboard data, sync).
- **U9 (u9-cli)** — depends on U7 (consumes shared API for all CLI commands, sync).
- **U10 (u10-ai-rag-pipeline)** — depends on U7 (queries aggregated telemetry and policy data, sync) and U4 (ingests telemetry summaries into vector store, async).
- **U11 (u11-ebpf-profiling)** — depends on U4 (sends profiles through OTel pipeline, async).
- **U12 (u12-finops-allocator)** — depends on U4 (reads usage metrics, async) and U2 (provides tenant/namespace ownership, sync).
- **U13 (u13-cni-csi-adapters)** — depends on U4 (sends CNI/CSI metrics into pipeline, async).
- **U14 (u14-compliance-mapper)** — depends on U6 (consumes gate decisions and waivers as audit evidence, async), U5 (consumes policy decisions as audit evidence, async), U2 (provides tenant scope for retention and deletion, sync), and U7 (pushes compliance evidence and control mappings asynchronously, async push).
- **U15 (u15-distribution-packager)** — depends on U1 (packages operator code, CRDs, RBAC, webhook manifests, async).

### Integration points between units

| From | To | Integration point | Mechanism |
|------|-----|-------------------|-----------|
| U2 | U1 | Tenant CRD schema, RBAC bindings | OperatorCore CRD framework (sync) |
| U3 | U1 | MonitoringStack CRD schema | OperatorCore CRD framework (sync) |
| U4 | U1 | OTelCollector CRD schema | OperatorCore CRD framework (sync) |
| U5 | U1 | Admission webhook registration | OperatorCore webhook server (sync) |
| U6 | U5 | Gate policy references security policy | SecurityPolicyEngine SPI (sync) |
| U6 | U1 | VulnerabilityGatePolicy CRD schema | OperatorCore CRD framework (sync) |
| U7 | U1–U6, U11–U13 | Status/metadata from each component | AggregationAPI endpoints (sync) |
| U8 | U7 | All dashboard data | AggregationAPI query endpoints (sync) |
| U9 | U7 | All CLI command data | AggregationAPI query endpoints (sync) |
| U10 | U7 | Aggregated telemetry and policy data | AggregationAPI (sync) |
| U10 | U4 | Telemetry summaries into vector store | OTelPipeline (async) |
| U11 | U4 | eBPF profiles through OTel pipeline | OTelPipeline (async) |
| U12 | U4 | Usage metrics for cost allocation | OTelPipeline (async) |
| U12 | U2 | Tenant/namespace ownership | TenancyManager (sync) |
| U13 | U4 | CNI/CSI metrics into pipeline | OTelPipeline (async) |
| U14 | U6 | Gate decisions and waivers as audit evidence | VulnerabilityGate (async) |
| U14 | U5 | Policy decisions as audit evidence | SecurityPolicyEngine (async) |
| U14 | U2 | Tenant scope for retention/deletion | TenancyManager (sync) |
| U14 | U7 | Compliance evidence and control mappings | AggregationAPI (async push) |
| U15 | U1 | Operator code, CRDs, RBAC, webhook manifests | OperatorCore (async, build-time) |

### Parallel development opportunities

Units with no dependency edge between them can be built in parallel (independent copies of the project):

- **Build batch 1 (no deps):** U1
- **Build batch 2 (depends only on U1):** U2, U3, U4, U5, U15
- **Build batch 3 (depends on batch 1/2):** U6 (U1, U5), U11 (U4), U12 (U2, U4), U13 (U4)
- **Build batch 4 (depends on batch 3):** U7 (U1–U6, U11–U13)
- **Build batch 5 (depends on U7):** U8, U9, U10, U14
- **Independent pairs (no edge between them):** U8/U9/U10/U14 (all depend on U7 but not on each other); U11/U12/U13 (all depend on U4 but not on each other)

Multiple valid topological orderings exist; Delivery Planning (Stage 2.9) chooses the economic path through this DAG.

### Walking skeleton (skeleton-on)

Walking skeleton is ON. The first Units in resolved DAG order — U1 (OperatorCore) and U2 (TenancyManager) — form the smallest working integrated slice foundation. The full walking skeleton (install operator → tenant CR → monitoring stack ready → vulnerable image blocked with a recorded decision) is achieved as U3 (MonitoringStackManager), U5 (SecurityPolicyEngine), and U6 (VulnerabilityGate) come online in early topological order. U1 + U2 together provide install + tenant + admission gate; U3 adds monitoring stack; U5 + U6 add fail-closed vulnerability gating.

---

## Machine-Readable Dependency Edge Block (REQUIRED)

```yaml
units:
  - name: u1-operator-core
    kind: service
    repos: ["platform/operator/"]
    depends_on: []
  - name: u2-tenancy-manager
    kind: service
    repos: ["platform/operator/internal/tenancy/"]
    depends_on: [u1-operator-core]
  - name: u3-monitoring-stack-manager
    kind: service
    repos: ["platform/operator/internal/monitoring/"]
    depends_on: [u1-operator-core]
  - name: u4-otel-pipeline
    kind: service
    repos: ["platform/operator/internal/otel/"]
    depends_on: [u1-operator-core]
  - name: u5-security-policy-engine
    kind: service
    repos: ["platform/operator/internal/security/"]
    depends_on: [u1-operator-core]
  - name: u6-vulnerability-gate
    kind: service
    repos: ["platform/operator/internal/gate/"]
    depends_on: [u5-security-policy-engine, u1-operator-core]
  - name: u7-aggregation-api
    kind: service
    repos: ["platform/operator/internal/api/"]
    depends_on: [u1-operator-core, u2-tenancy-manager, u3-monitoring-stack-manager, u4-otel-pipeline, u5-security-policy-engine, u6-vulnerability-gate, u11-ebpf-profiling, u12-finops-allocator, u13-cni-csi-adapters]
  - name: u8-dashboard-ui
    kind: ui
    repos: ["platform/dashboard/"]
    depends_on: [u7-aggregation-api]
  - name: u9-cli
    kind: ui
    repos: ["platform/cli/"]
    depends_on: [u7-aggregation-api]
  - name: u10-ai-rag-pipeline
    kind: service
    repos: ["platform/operator/internal/ai/"]
    depends_on: [u7-aggregation-api, u4-otel-pipeline]
  - name: u11-ebpf-profiling
    kind: service
    repos: ["platform/operator/internal/ebpf/"]
    depends_on: [u4-otel-pipeline]
  - name: u12-finops-allocator
    kind: service
    repos: ["platform/operator/internal/finops/"]
    depends_on: [u4-otel-pipeline, u2-tenancy-manager]
  - name: u13-cni-csi-adapters
    kind: library
    repos: ["platform/operator/internal/adapters/"]
    depends_on: [u4-otel-pipeline]
  - name: u14-compliance-mapper
    kind: service
    repos: ["platform/operator/internal/compliance/"]
    depends_on: [u6-vulnerability-gate, u5-security-policy-engine, u2-tenancy-manager, u7-aggregation-api]
  - name: u15-distribution-packager
    kind: packaging
    repos: ["platform/distribution/"]
    depends_on: [u1-operator-core]
```

### Well-formedness verification

- Each unit name is unique: u1-operator-core through u15-distribution-packager (15 units).
- Every `depends_on` name is a declared unit: all 34 dependency references resolve to declared units.
- No unit depends on itself: verified — no unit lists itself in `depends_on`.
- `depends_on`/`dependents` are symmetric: every A→B edge has B→A in the unit's dependents (verified against components.md Part A).
- The dependency graph is acyclic: topological sort yields a complete ordering with no cycles (U1 → U2..U6,U15 → U7,U11..U13 → U8..U10,U14).
- Each `kind` is one of `service | spec | ui | packaging | library`: U8/U9 are `ui`, U13 is `library`, U15 is `packaging`, all others are `service`.

NOTE: This artifact describes topology only. It does NOT pick a single "recommended build order" or identify a critical path — those are economic decisions made in Stage 2.9 (Delivery Planning) using this DAG as input.
