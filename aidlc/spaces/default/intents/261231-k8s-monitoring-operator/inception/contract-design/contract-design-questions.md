# Contract Design — Contract Plan and Questions

## Sources
- [unit-of-work] Unit Generation — unit-of-work.md (15 Units U1–U15)
- [unit-of-work-dependency] Unit Generation — unit-of-work-dependency.md (dependency DAG, integration points)
- [components] Domain Design — components.md (15 components, entity ownership, dependency graph)
- [requirements] Requirements Analysis — requirements.md (FR1–FR16, NFR1–NFR12)

## Confirmed context from prior stages
- 15 Units (U1–U15) matching 15 domain-design components
- U7 AggregationAPI is the shared versioned API for dashboard, CLI, CRDs (FR9.1, ADR-002)
- U8 DashboardUI and U9 CLI are separate clients over AggregationAPI (ADR-006)
- U13 CniCsiAdapters is a library, imported by U4 OTelPipeline (ADR-007)
- Grafana is external AGPL dependency, never linked into operator binary (FR16.1, project.md Forbidden)
- Sync for admission-gate/query paths; async/event for pipelines, audit, RAG (ADR-004)
- Walking skeleton ON: U1+U2 form smallest working integrated slice

## Confirmed integration points (from unit-of-work-dependency.md)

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

---

## Q1. Which boundaries need formal contract specs?

The dependency DAG has 19 inter-unit edges. The core API contract is U7 AggregationAPI consumed by U8, U9, U10, U14. Other edges are CRD-framework (U1→U2..U6), SPI (U5→U6), and async event flows (U4→U10..U13, U7←U14).

- **A.** One comprehensive contract spec for U7 AggregationAPI (OpenAPI) covering all dashboard/CLI/query consumers, plus AsyncAPI specs for the async event flows (U4→U10..U13, U7←U14), plus shared-schema specs for CRD framework contracts (U1→U2..U6)
- **B.** Only the U7 AggregationAPI OpenAPI spec — CRD schemas and async flows are documented in unit specs, not formal contracts
- **C.** OpenAPI for U7 AggregationAPI + AsyncAPI for U4→U10/U11/U12/U13 telemetry flows + shared-schema for U1→U2..U6 CRD framework + separate spec for U6 admission gate SPI (U5→U6)
- **X.** Other (please specify)

[Answer]: 1

## Q2. Integration mechanism per boundary — confirm sync vs async?

- **A.** Confirm ADR-004: sync REST/gRPC for admission-gate and query paths (U7, U6 gate); async/event for observability pipelines, audit recording, RAG indexing (U4 pipeline flows, U14 audit push)
- **B.** All inter-unit communication synchronous — simpler debugging, stronger consistency
- **C.** All inter-unit communication async/event — loose coupling everywhere
- **X.** Other (please specify)

[Answer]: 1

## Q3. Contract ownership — which unit owns each spec?

- **A.** Provider unit owns each contract spec (producer drives the contract; consumers consume it). U7 owns AggregationAPI spec; U4 owns OTel pipeline specs; U5 owns SecurityPolicy SPI spec; U1 owns CRD framework specs.
- **B.** Consumer unit owns each contract spec (consumer drives; provider implements to spec). U8 owns dashboard API spec; U9 owns CLI API spec; U10 owns OTel pipeline specs.
- **C.** AggregationAPI unit (U7) owns all API specs including those it consumes from other units — central contract ownership.
- **X.** Other (please specify)

[Answer]: 1

## Q4. Versioning and breaking-change policy?

- **A.** Semantic versioning on all API specs; breaking changes require minor version bump and deprecation period; additive changes are backward-compatible (consumers ignore unknown fields)
- **B.** Version per unit release cycle; breaking changes allowed with coordinated release; no formal deprecation period
- **C.** No versioning on internal contracts; only external API (U7) is versioned with deprecation policy
- **X.** Other (please specify)

[Answer]: 1

## Q5. Error, timeout, and retry behaviour at each boundary?

- **A.** Synchronous boundaries: circuit breaker + retry with exponential backoff + timeout (5s connect, 30s read, 60s total); async boundaries: dead-letter queue + idempotent processing + DLQ alerting
- **B.** Synchronous boundaries: fail-fast with error response; async boundaries: best-effort delivery, no retry
- **C.** Synchronous boundaries: timeout + fallback to cached/degraded response; async boundaries: retry with backoff + DLQ
- **X.** Other (please specify)

[Answer]: 1

## Consolidated Summary Confirmation
- Contract specs (Q1): One comprehensive OpenAPI spec for U7 AggregationAPI covering all dashboard/CLI/query consumers; AsyncAPI specs for async event flows (U4→U10/U11/U12/U13 telemetry, U14←U7 audit push); shared-schema specs for CRD framework contracts (U1→U2..U6)
- Integration mechanisms (Q2): Sync REST/gRPC for admission-gate and query paths; async/event for observability pipelines, audit recording, RAG indexing — per ADR-004
- Contract ownership (Q3): Provider unit owns each contract spec — U7 owns AggregationAPI spec; U4 owns OTel pipeline specs; U5 owns SecurityPolicy SPI spec; U1 owns CRD framework specs
- Versioning (Q4): Semantic versioning on all API specs; breaking changes require minor version bump and deprecation period; additive changes backward-compatible (consumers ignore unknown fields)
- Error/timeout/retry (Q5): Sync boundaries: circuit breaker + retry with exponential backoff + timeout (5s connect, 30s read, 60s total); async boundaries: dead-letter queue + idempotent processing + DLQ alerting

- Looks correct
- Request changes

[Answer]: Looks correct