# NFR Design — Security (u2-tenancy-manager)

## Sources
- [performance-requirements] NFR Requirements — performance-requirements.md
- [security-requirements] NFR Requirements — security-requirements.md
- [scalability-requirements] NFR Requirements — scalability-requirements.md
- [reliability-requirements] NFR Requirements — reliability-requirements.md
- [observability-requirements] NFR Requirements — observability-requirements.md
- [tech-stack-decisions] NFR Requirements — tech-stack-decisions.md
- [functional-spec] Functional Design — functional-spec.md (WF-1..WF-7, SM-1..SM-3)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1, 8, 11, 12, 16, 22, 26)

## Security architecture
### SD-1 — Tenant isolation architecture
- Tenant scope resolved from authenticated Kubernetes identity/role binding plus NamespaceMapping/Tenant mapping; every query path (Grafana, AggregationAPI, CLI, chatbot) must pass tenant scope filter; missing scope rejected (BR5.2) with no default-all fallback; deny-by-default for unmapped namespaces.
- Isolation enforced at data boundary via U7/U4 adapters/query scoping requested by U2; tenant A cannot read tenant B data (BR5.1); CI tenant-isolation suite covers every query path and fails on cross-tenant access (BR5.3).
### SD-2 — RBAC and authorization model
- Kubernetes RBAC-native roles per Tenant RoleBindings; permission sets in docs/rbac-matrix.md: viewer read-only (GET/list/watch telemetry/gate decisions/waivers/dashboards/status), operator viewer + operational writes (waivers, dashboards/alerts, AI action approvals), admin operator + tenant RBAC/policy/quota/binding/tenant CR management; no cluster-admin binding for normal operation (BR6.1-BR6.3, BR7.1-BR7.3).
- Authorization evaluated per request against Kubernetes RBAC (no stale cache beyond request); viewer write/admin denied with clear error; role updates effective next request; forbidden controller actions logged/classified, no indefinite retry.
- Tenant RBAC RoleBindings scoped to tenant namespaces; subject User/Group/ServiceAccount; admission validates binding targets existing tenant.
### SD-3 — Validation, failure and audit
- Admission validation rejects invalid Tenant/quotas/rateLimits/namespace conflict/deletion without audited record; fail closed when validation backend unavailable; no partial resources created.
- Explicit tenant data deletion requires immutable audited decision record (deletionDecisionRef); RBAC role changes/deletion decisions audited with reason via U1/U14 audit framework; audit records immutable/queryable/retained >=90 days (NFR3.7/NFR9.2).
- Namespace mapping conflict precedence owned > mapped, first-mapping wins; conflicts reported via condition/Event; no silent overwrite.
### SD-4 — Data protection, secrets and compliance
- Tenant/RBAC/retention metadata only; no credentials/secrets in Tenant specs/status/conditions/events/logs; secret references resolved from Kubernetes Secrets/Vault/KMS (NFR3.3); TLS for controller/API communication.
- Data minimisation/redaction config honored before storage via Contract 26 fields (dataClassification, per-signal retention); per-tenant retention/deletion handed to U14 ComplianceMapper; no direct telemetry/audit deletion by U2.
- eBPF agent policy (US5.5): separate DaemonSet/ServiceAccount minimal caps, isolated from operator RBAC, disabled by default, privileges/image hardening security-tested; U11 implements DaemonSet, U2 owns policy validation object (EbpfAgentPolicy) (BR8.1-BR8.3).
## Verification matrix
- Unit: RBAC matrix drift test, viewer write denied/role update next request, invalid Tenant rejection no partial state, namespace conflict precedence, deletion requires audited ref, secret redaction.
- envtest: Tenant lifecycle, NamespaceMapping conflicts, RBAC RoleBinding creation (no cluster-admin), quota/rate limit statuses, suspend/delete retention.
- CI tenant-isolation security suite across Grafana/API/CLI/chatbot; posture scan.
