# Unit of Work — Story Map

## Sources
- [stories] User Stories — stories.md (62 stories US1.1–US11.3, epics 1–11)
- [unit-of-work] unit-of-work.md (15 Unit definitions, IDs, directories, kinds)
- [unit-of-work-dependency] unit-of-work-dependency.md (dependency DAG)
- [mockups] Refined Mockups — mockups.md (14 screens S-01–S-14), interaction-spec.md

## Referenced Artifacts

This stage consumes and references the following upstream artifacts:
- `components.md` — Domain Design component catalogue
- `decisions.md` — Architecture Decision Records
- `requirements.md` — Requirements Analysis (FR1–FR16, NFR1–NFR12)
- `stories.md` — User Stories (US1.1–US11.3)
- `mockups.md` — Refined Mockups (screens S-01–S-14)
- `interaction-spec.md` — Interaction Specification

## Story-to-Unit Map

One row per upstream story (USx.y), keyed by story ID. Each row names the primary implementing Unit ID and directory. Stories spanning multiple units list the primary unit here; all units are listed in the cross-cutting concerns section below.

| Story | Unit | Directory |
|-------|------|-----------|
| US1.1 | U1 | u1-operator-core |
| US1.2 | U1 | u1-operator-core |
| US1.3 | U1 | u1-operator-core |
| US1.4 | U1 | u1-operator-core |
| US1.5 | U1 | u1-operator-core |
| US1.6 | U1; U7 | u1-operator-core; u7-aggregation-api |
| US2.1 | U3 | u3-monitoring-stack-manager |
| US2.2 | U3 | u3-monitoring-stack-manager |
| US2.3 | U3 | u3-monitoring-stack-manager |
| US2.4 | U3 | u3-monitoring-stack-manager |
| US2.5 | U4 | u4-otel-pipeline |
| US2.6 | U12 | u12-finops-allocator |
| US3.1 | U4 | u4-otel-pipeline |
| US3.2 | U4 | u4-otel-pipeline |
| US3.3 | U4 | u4-otel-pipeline |
| US3.4 | U4 | u4-otel-pipeline |
| US3.5 | U4 | u4-otel-pipeline |
| US3.6 | U4 | u4-otel-pipeline |
| US4.1 | U2 | u2-tenancy-manager |
| US4.2 | U2 | u2-tenancy-manager |
| US4.3 | U2 | u2-tenancy-manager |
| US4.4 | U2 | u2-tenancy-manager |
| US4.5 | U2 | u2-tenancy-manager |
| US4.6 | U2 | u2-tenancy-manager |
| US4.7 | U2 | u2-tenancy-manager |
| US5.1 | U5 | u5-security-policy-engine |
| US5.2 | U5 | u5-security-policy-engine |
| US5.3 | U5 | u5-security-policy-engine |
| US5.4 | U5 | u5-security-policy-engine |
| US5.5 | U2 | u2-tenancy-manager |
| US5.6 | U14 | u14-compliance-mapper |
| US6.1 | U6 | u6-vulnerability-gate |
| US6.2 | U6 | u6-vulnerability-gate |
| US6.3 | U6 | u6-vulnerability-gate |
| US6.4 | U6 | u6-vulnerability-gate |
| US6.5 | U6 | u6-vulnerability-gate |
| US6.6 | U6 | u6-vulnerability-gate |
| US6.7 | U6 | u6-vulnerability-gate |
| US7.1 | U7 | u7-aggregation-api |
| US7.2 | U7 | u7-aggregation-api |
| US7.3 | U8 | u8-dashboard-ui |
| US7.4 | U8 | u8-dashboard-ui |
| US7.5 | U8 | u8-dashboard-ui |
| US7.6 | U8 | u8-dashboard-ui |
| US7.7 | U10 | u10-ai-rag-pipeline |
| US8.1 | U9 | u9-cli |
| US8.2 | U9 | u9-cli |
| US8.3 | U9 | u9-cli |
| US9.1 | U10 | u10-ai-rag-pipeline |
| US9.2 | U10 | u10-ai-rag-pipeline |
| US9.3 | U10 | u10-ai-rag-pipeline |
| US9.4 | U10 | u10-ai-rag-pipeline |
| US9.5 | U11 | u11-ebpf-profiling |
| US9.6 | U10 | u10-ai-rag-pipeline |
| US9.7 | U10 | u10-ai-rag-pipeline |
| US10.1 | U14 | u14-compliance-mapper |
| US10.2 | U14 | u14-compliance-mapper |
| US10.3 | U14 | u14-compliance-mapper |
| US10.4 | U14 | u14-compliance-mapper |
| US11.1 | U15; U1 | u15-distribution-packager; u1-operator-core |
| US11.2 | U15; U1 | u15-distribution-packager; u1-operator-core |
| US11.3 | U5 | u5-security-policy-engine |

### Multi-unit stories (cross-cutting concerns)

The following stories span multiple units. The primary unit is listed in the table above; all units are shown here:

- US1.1: U1; U15 — OperatorCore + DistributionPackager
- US1.4: U1; U15 — OperatorCore + DistributionPackager
- US1.6: U1; U7 — OperatorCore + AggregationAPI
- US2.5: U4; U13 — OTelPipeline + CniCsiAdapters
- US3.3: U4; U7 — OTelPipeline + AggregationAPI
- US4.5: U2; U7 — TenancyManager + AggregationAPI
- US4.6: U2; U1 — TenancyManager + OperatorCore
- US4.7: U2; U7 — TenancyManager + AggregationAPI
- US5.4: U5; U14 — SecurityPolicyEngine + ComplianceMapper
- US5.5: U2; U7 — TenancyManager + AggregationAPI
- US5.6: U14; U5 — ComplianceMapper + SecurityPolicyEngine
- US6.3: U6; U7 — VulnerabilityGate + AggregationAPI
- US7.2: U7; U8; U1 — AggregationAPI + DashboardUI + OperatorCore
- US7.3: U8; U7 — DashboardUI + AggregationAPI
- US7.4: U8; U7; U6 — DashboardUI + AggregationAPI + VulnerabilityGate
- US7.5: U8; U9 — DashboardUI + CLI
- US7.7: U10; U8 — AiRagPipeline + DashboardUI
- US8.1: U9; U7 — CLI + AggregationAPI
- US9.5: U11; U4 — EbpfProfiling + OTelPipeline
- US9.6: U10; U4 — AiRagPipeline + OTelPipeline
- US10.3: U14; U2 — ComplianceMapper + TenancyManager
- US10.4: U14; U1 — ComplianceMapper + OperatorCore
- US11.3: U5; U4; U6 — SecurityPolicyEngine + OTelPipeline + VulnerabilityGate

### Reached through (access path per story)

Stories whose primary unit is `library`, `spec`, or `packaging` name the unit that builds their screen, command, or endpoint:

- US11.1: existing: CI license gate — DistributionPackager is packaging; license gate is existing CI infrastructure
- US11.2: existing: OCI bundle — DistributionPackager is packaging; OCI bundle is existing build output

### Every screen belongs to a Unit

- S-01 Install & Onboarding (US1.1, US1.2, US1.3, US1.6): U1; U7; U15
- S-02 Cluster Overview (US1.3, US2.3, US7.2): U1; U3; U7; U8
- S-03 Tenant/Namespace Workspace (US4.1, US4.2, US4.4, US7.3): U2; U7; U8
- S-04 Workload & Pod Detail (US3.3, US4.5, US7.3, US8.1): U4; U2; U7; U8; U9
- S-05 Monitoring Dashboards (US2.3, US3.3, US7.5): U3; U4; U7; U8; U9
- S-06 Security Gate & Vulnerability (US6.3, US6.4, US6.6, US7.4): U6; U7; U8
- S-07 Policy Editor (US5.1, US5.2, US6.7): U5; U6
- S-08 Alerts & Incidents (US2.4, US7.4, US7.2): U3; U7; U6; U8
- S-09 Investigation Console (US7.7, US9.2): U10; U8
- S-10 Data Pipeline & Backends (US3.4, US3.5, US9.6): U4; U10
- S-11 CNI/CSI Monitoring (US2.5): U13; U4
- S-12 FinOps Overview (basic) (US2.6): U12
- S-13 Profiles & AI Analysis (US9.4, US9.5): U10; U11
- S-14 Settings & Access (US4.6, US4.7, US8.3): U2; U7; U9

No screen is left without a Unit.

### Implementation order within each unit

Implementation order follows the topological DAG (unit-of-work-dependency.md). Within each unit:

- U1: CRD framework → reconciliation loop → admission webhook → status/conditions/events
- U2: Tenant CRD → namespace mapping → RBAC bindings → quotas → suspend/delete
- U3: Stack deployment → attach-mode validation → dashboards → alerting rules
- U4: Collector deployment → OTLP receivers → streaming adapters → batch backends → cardinality limits → trace sampling
- U5: SecurityPolicy CRD → admission webhook → SPI extensions → secure-by-default controls
- U6: Scanner adapters → result caching → fail-closed gate → waivers → emergency bypass
- U7: API framework → tenant scoping → RBAC enforcement → pagination → versioning
- U8: Shell/screens → navigation hierarchy → WCAG 2.1 AA → Grafana embed → chatbot
- U9: CLI framework → install/connect → investigate → vulnerability/gate → waivers → confirmation
- U10: Vector store → RAG indexing → LLM provider → grounded answers → safety → agents
- U11: eBPF DaemonSet → CO-RE profiling → OTel integration → graceful degradation
- U12: Cost model → allocation computation → API exposure → zero/unknown reporting
- U13: Adapter framework → Cilium/Tetragon → Calico → Rook/Ceph → status reporting
- U14: Audit storage → control mappings → evidence generation → retention/deletion → KMS/Vault
- U15: OCI images → Helm charts → manifests → SBOM/signing → air-gapped bundle → license gate

### Coverage verification

- Every enumerated story ID (US1.1–US11.3, 62 stories) is assigned to at least one Unit.
- Every Unit has at least one story row (all 15 Units are represented).
- Every screen from mockups (S-01–S-14) is assigned to at least one Unit.
- No story is left without a Unit; no Unit is left without stories.
- No story is marked `none` (all stories are built within Construction).
