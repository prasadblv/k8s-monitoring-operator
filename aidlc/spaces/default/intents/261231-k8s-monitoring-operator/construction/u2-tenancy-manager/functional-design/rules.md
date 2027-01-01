# Functional Design — Business Rules (u2-tenancy-manager)

## Sources
- [unit-of-work] Units Generation — unit-of-work.md (U2 TenancyManager)
- [unit-of-work-story-map] Units Generation — unit-of-work-story-map.md (US4.1–US4.7, US5.5)
- [stories] User Stories — stories.md (AC4.1.1–AC4.7.3, AC5.5.1–AC5.5.3)
- [requirements] Requirements Analysis — requirements.md (FR5, FR6, FR7.6, NFR3.2, NFR5.2, NFR9)
- [components] Domain Design — components.md
- [contract-summary] Contract Design — contract-summary.md (Contracts 1, 8, 11, 12, 16, 22, 26)

## Source of truth

```yaml
rules:
  - id: BR1.1
    statement: Creating a valid Tenant reconciles its namespace, RBAC, quotas, and data scoping and reports Ready.
    category: calculation
    applies_to: [Tenant, NamespaceMapping, RBACRoleBinding, Quota, RateLimitPolicy]
    trigger: "valid Tenant CR created or updated"
    logic: "IF Tenant CR is valid THEN create/link owned namespace(s), reconcile RBAC bindings, quotas, rate limits, retention/data scoping, update phase=Active and Ready=True condition, observedGeneration."
    violation: "Invalid or failed reconciliation records a terminal condition/Event and does not report Ready."
    source: "AC4.1.1, FR5.1"
  - id: BR1.2
    statement: Invalid Tenant CRs are rejected at admission with a clear reason and no partial state.
    category: validation
    applies_to: [Tenant]
    trigger: "Tenant create/update validation or admission"
    logic: "IF Tenant has duplicate name/owned namespace conflict, empty namespaces, or invalid/negative quota/rate limit THEN reject with clear reason and create no partial RBAC/namespace/quota state."
    violation: "Admission rejects; no child objects/resources are created for rejected Tenant."
    source: "AC4.1.2, FR5.1"
  - id: BR1.3
    statement: Separate tenants have independent quota and RBAC enforcement.
    category: authorization
    applies_to: [Tenant, Quota, RBACRoleBinding]
    trigger: "resources created/accessed under two tenants"
    logic: "IF resources belong to different tenants THEN apply each tenant's quotas and RBAC bindings independently; never apply one tenant's permissions/limits to another."
    violation: "Cross-tenant quota/RBAC application is rejected/flagged; tenant-isolation tests fail."
    source: "AC4.1.3, FR5.1, FR5.5"
  - id: BR2.1
    statement: Mapping an existing namespace scopes its telemetry to a tenant without recreating workloads.
    category: calculation
    applies_to: [Tenant, NamespaceMapping]
    trigger: "existing namespace mapped to tenant"
    logic: "IF NamespaceMapping mappingType=mapped, ownedByTenant=false THEN scope telemetry from that namespace to the tenant while leaving workloads running; update mapping status Active and Tenant status."
    violation: "Mapping failure leaves namespace unchanged and records condition; workloads are never restarted just to map tenancy."
    source: "AC4.2.1, FR5.2"
  - id: BR2.2
    statement: A namespace owned by one Tenant cannot be claimed by another Tenant or mapping; conflict is rejected and ownership unchanged.
    category: constraint
    applies_to: [NamespaceMapping, Tenant]
    trigger: "competing Tenant ownership or mapping request for a namespace"
    logic: "IF namespace is already owned by Tenant A and Tenant B/mapping tries to claim it THEN reject the request with clear validation error/condition and preserve Tenant A ownership."
    violation: "Rejected request creates no ownership/mapping; original ownership intact; event records conflict."
    source: "AC4.2.2, FR5.3"
  - id: BR2.3
    statement: Owned membership takes precedence over mapping; same-tenant owned+mapped uses owned; conflicts are reported.
    category: constraint
    applies_to: [NamespaceMapping, Tenant]
    trigger: "namespace is both owned and mapped or mapped twice"
    logic: "IF namespace is owned by a tenant and also mapped THEN owned takes precedence; IF two tenants map same namespace THEN first mapping wins and second rejected; report conflict via condition/Event."
    violation: "Conflicting mapping rejected/reported; no silent overwrite."
    source: "AC4.2.3, FR5.3"
  - id: BR3.1
    statement: Suspending a tenant stops access and ingestion while retaining data per policy and reporting suspended condition.
    category: policy
    applies_to: [Tenant, NamespaceMapping, RetentionPolicy]
    trigger: "Tenant phase set to Suspended"
    logic: "IF Tenant is suspended THEN stop tenant access and ingestion (deny/block tenant-scoped requests), preserve existing data per retention policy, set phase=Suspended with condition explaining state."
    violation: "Suspended tenant requests are denied; data is not deleted by suspend."
    source: "AC4.3.1, FR5.3"
  - id: BR3.2
    statement: Deleting a Tenant retains namespaces, workloads, and telemetry by default; explicit deletion is required to remove tenant data.
    category: policy
    applies_to: [Tenant, RetentionPolicy]
    trigger: "Tenant deletion requested"
    logic: "IF Tenant is deleted without Tenant.spec.deletionRequested=true THEN retain namespaces, workloads, and telemetry; remove only tenant management objects; document retention/reclaim behavior."
    violation: "Default delete never deletes telemetry/tenant data; explicit deletion path required."
    source: "AC4.3.2, FR5.3"
  - id: BR3.3
    statement: Explicit tenant-data deletion requires an immutable audited record and applies the per-tenant retention policy.
    category: authorization
    applies_to: [Tenant, RetentionPolicy]
    trigger: "explicit tenant data deletion requested"
    logic: "IF Tenant.spec.deletionRequested=true (input supplied via Contract 1 amendment CR-2 fields deletionRequested/deletionDecisionRef, retained in Tenant spec.retention/metricsDays/logsDays/tracesDays/dataClassification) THEN require pre-existing immutable auditable decision record id in deletionDecisionRef, apply per-tenant retention policy, hand erasure scope to U14 ComplianceMapper (Contract 26) and record decision; U2 deletes only Tenant-owned K8s objects."
    violation: "Deletion without record refused; record is immutable; erasure handoff documented."
    source: "AC4.3.3, FR5.3, FR15.2"
  - id: BR4.1
    statement: Exceeding tenant quota or rate limit throttles/rejects requests with a clear error and metric.
    category: constraint
    applies_to: [Quota, RateLimitPolicy]
    trigger: "ingestion/cardinality/query request exceeds tenant limits"
    logic: "IF tenant resource quota (Quota limits: cpu/memory/pods/storage) is exceeded THEN reject/throttle with Quota.enforcementStatus=Exceeded; IF RateLimitPolicy limits (requestsPerMinute/ingestBytesPerDay/cardinalityLimit/queryConcurrencyLimit) are exceeded THEN throttle/reject with RateLimitPolicy.enforcementStatus=Throttled; clear tenant error and metric; resource quota owns cpu/memory/pods/storage, RateLimitPolicy exclusively owns ingestion/cardinality/query concurrency."
    violation: "Excess request rejected/throttled; metric and condition/Event record the limit breach."
    source: "AC4.4.1, FR5.4, NFR5.2"
  - id: BR4.2
    statement: One tenant exceeding limits must not degrade other tenants' performance.
    category: calculation
    applies_to: [Quota, RateLimitPolicy]
    trigger: "one tenant exceeds quota/rate limits under load"
    logic: "IF tenant A exceeds limits THEN throttle/reject only tenant A workloads; tenant B queries/ingestion continue within their normal latency/throughput targets."
    violation: "Noisy-neighbour load test fails if tenant B performance degrades; isolate limits/caches."
    source: "AC4.4.2, FR5.4, NFR5.2"
  - id: BR4.3
    statement: Quota updates take effect and emit events recording the change.
    category: calculation
    applies_to: [Quota, RateLimitPolicy]
    trigger: "Tenant quota/rate-limit fields updated"
    logic: "IF Quota limits (cpu/memory/pods/storage) or Tenant.spec.rateLimits (requestsPerMinute/ingestBytesPerDay/cardinalityLimit/queryConcurrencyLimit) change THEN reconcile updated Quota/RateLimitPolicy enforcement objects/status and emit Event recording old/new limits; observedGeneration updated."
    violation: "Invalid/negative update rejected; failed reconciliation records condition/Event."
    source: "AC4.4.3, FR5.4"
  - id: BR5.1
    statement: Tenant A credentials only return tenant A data across Grafana, API, CLI, and chatbot; tenant B data denied or absent.
    category: authorization
    applies_to: [Tenant, RBACRoleBinding, NamespaceMapping]
    trigger: "tenant-scoped query across any query path"
    logic: "IF authenticated subject maps to tenant A THEN every query path (Grafana, AggregationAPI, CLI, chatbot) returns only tenant A data and denies/omits tenant B data."
    violation: "Cross-tenant data exposure is a critical failure; request denied."
    source: "AC4.5.1, FR5.5, NFR3.2"
  - id: BR5.2
    statement: Queries without tenant scoping are rejected rather than defaulting to all tenants.
    category: validation
    applies_to: [Tenant]
    trigger: "query reaches platform without tenant scope"
    logic: "IF query lacks tenant scope THEN reject with clear tenant-scope required error; never default to all tenants."
    violation: "Unscoped query denied; API must not return global tenant data."
    source: "AC4.5.2, FR5.5"
  - id: BR5.3
    statement: CI tenant-isolation security test suite exercises every query path and fails on any cross-tenant access.
    category: constraint
    applies_to: [IsolationTestResult, Tenant]
    trigger: "CI tenant-isolation suite run"
    logic: "IF suite runs THEN exercise Grafana, API, CLI, chatbot and every query path with two tenants; fail CI if any cross-tenant access succeeds."
    violation: "CI blocks merge on any cross-tenant access or missing query path coverage."
    source: "AC4.5.3, FR5.5, NFR3.2"
  - id: BR6.1
    statement: Operator ServiceAccounts use least-privilege RBAC bound only to watched resources; no cluster-admin binding is required.
    category: authorization
    applies_to: [RBACRoleBinding, Tenant]
    trigger: "operator TenantManager RBAC generation/install"
    logic: "IF generating/installing U2 roles THEN bind ServiceAccount only to resources it watches/verbs it uses; no cluster-admin binding for normal operation; CI RBAC test verifies."
    violation: "RBAC broadening or cluster-admin binding fails manifest check/CI."
    source: "AC4.6.1, FR6.1"
  - id: BR6.2
    statement: Documented component×resource×verb RBAC matrix is tested in CI; new resource/verb without matrix update fails CI.
    category: constraint
    applies_to: [RBACRoleBinding]
    trigger: "RBAC change or CI pipeline run"
    logic: "IF RBAC resource/verb changes THEN require matrix update in same change; CI compares generated RBAC and matrix and fails on drift."
    violation: "CI blocks PR until matrix and generated RBAC match."
    source: "AC4.6.2, FR6.4"
  - id: BR6.3
    statement: A controller action outside RBAC fails explicitly, logs authorization error, and does not retry indefinitely.
    category: constraint
    applies_to: [Tenant, RBACRoleBinding]
    trigger: "controller receives Forbidden/Unauthorized"
    logic: "IF API returns Forbidden/Unauthorized THEN wrap/classify authorization error, log with context, record condition/Event where applicable, stop indefinite retry until permissions change."
    violation: "No indefinite retry loop; explicit error surfaced without secrets."
    source: "AC4.6.3, FR6.1"
  - id: BR7.1
    statement: Every dashboard/CLI request is authorized against Kubernetes RBAC and audited using kubeconfig/OIDC identity.
    category: authorization
    applies_to: [RBACRoleBinding, Tenant]
    trigger: "dashboard or CLI API call with viewer/operator/admin role binding"
    logic: "IF request arrives from Kubernetes identity via kubeconfig/OIDC THEN resolve role binding and authorize every request against Kubernetes RBAC; record audit event/reason."
    violation: "Unauthorized request denied with clear error; authorization decision audited."
    source: "AC4.7.1, FR6.2, FR6.3"
  - id: BR7.2
    statement: Role permission sets are defined (viewer read-only; operator operational writes; admin tenant/RBAC management) and viewer cannot write or administer.
    category: authorization
    applies_to: [RBACRoleBinding, Tenant]
    trigger: "caller role checked against action in dashboard/CLI"
    logic: "IF role=viewer and action is write/administrative THEN deny with clear authorization error and audit denial; permission sets documented in docs/rbac-matrix.md: viewer=read-only GET/list/watch telemetry/gate decisions/waivers/dashboards/status, operator=viewer + operational writes (waivers, dashboards/alerts, AI action approvals), admin=operator + tenant RBAC/policy/quota/binding/tenant CR management; no cluster-admin."
    violation: "Viewer write/admin denied; no partial mutation; operator/admin actions authorized/audited per matrix."
    source: "AC4.7.2, FR6.2, FR6.3"
  - id: BR7.3
    statement: Role changes take effect on the next request.
    category: authorization
    applies_to: [RBACRoleBinding, Tenant]
    trigger: "RBAC role binding updated"
    logic: "IF role binding changes THEN subsequent request evaluates updated effective permissions immediately (no restart/session requirement)."
    violation: "Old permissions not cached past update; authorization error/denial reflects new role on next request."
    source: "AC4.7.3, FR6.2, FR6.3"
  - id: BR8.1
    statement: eBPF agent policy requires a separate DaemonSet with its own ServiceAccount, minimal capabilities, and isolation from operator RBAC (U2 validates/publishes policy expectation; U11 owns DaemonSet implementation).
    category: constraint
    applies_to: [EbpfAgentPolicy]
    trigger: "eBPF agent policy enabled/deployed"
    logic: "IF EbpfAgentPolicy.enabled=true THEN require dedicated ServiceAccount separate from operator RBAC, minimal privileges/capabilities, isolatedFromOperatorRBAC=true; U2 policy validation asserts no operator/cluster-admin reuse; U11 implements DaemonSet per its own design."
    violation: "Policy validation/deployment check fails if eBPF shares operator ServiceAccount/privileges or gains cluster-admin."
    source: "AC5.5.1, FR7.6, NFR3.2"
  - id: BR8.2
    statement: eBPF agent runs only where explicitly enabled; disabling leaves the rest of the platform unaffected.
    category: policy
    applies_to: [EbpfAgentPolicy]
    trigger: "eBPF enable/disable setting"
    logic: "IF EbpfAgentPolicy.enabled is false/unset THEN agent must not be deployed; IF disabled THEN removing/stopping agent must not impact operator/monitoring/admission."
    violation: "Absent/disable must not block platform; no unexpected privileged pods."
    source: "AC5.5.2, FR7.6"
  - id: BR8.3
    statement: eBPF agent privileges and image hardening are documented and validated by a security test.
    category: constraint
    applies_to: [EbpfAgentPolicy]
    trigger: "eBPF agent policy/build/security test"
    logic: "IF eBPF agent policy enabled THEN require documented privileges and imageHardeningValidated=true with securityTestRef and hardening assertions (non-root where possible, minimal caps, read-only rootfs, seccomp/AppArmor) validated by security test."
    violation: "Missing documentation or failing hardening/privilege security test blocks eBPF deployment/release."
    source: "AC5.5.3, FR7.6, NFR3.2"
```

## Rules summary

| Rule | Category | Statement | Source |
|---|---|---|---|
| BR1.1 | calculation | Valid Tenant reconciles namespace/RBAC/quotas/rate limits/scoping, reports Ready | AC4.1.1 |
| BR1.2 | validation | Invalid Tenant rejected with clear reason and no partial state | AC4.1.2 |
| BR1.3 | authorization | Tenants' quotas and RBAC independent | AC4.1.3 |
| BR2.1 | calculation | Map existing namespace scopes telemetry without workload recreation | AC4.2.1 |
| BR2.2 | constraint | Owned namespace claim by another tenant rejected | AC4.2.2 |
| BR2.3 | constraint | Owned > mapped precedence; conflicts reported | AC4.2.3 |
| BR3.1 | policy | Suspend stops access/ingestion, retains data, reports condition | AC4.3.1 |
| BR3.2 | policy | Delete retains workloads/telemetry by default | AC4.3.2 |
| BR3.3 | authorization | Explicit deletion audited immutable + per-tenant retention policy | AC4.3.3 |
| BR4.1 | constraint | Quota/rate limit breach throttles/rejects with error+metric | AC4.4.1 |
| BR4.2 | calculation | Noisy-neighbour isolation between tenants | AC4.4.2 |
| BR4.3 | calculation | Quota changes take effect with events | AC4.4.3 |
| BR5.1 | authorization | Tenant-scoped query returns only own data across all paths | AC4.5.1 |
| BR5.2 | validation | Unscoped query rejected, never all tenants | AC4.5.2 |
| BR5.3 | constraint | CI isolation suite covers every query path and fails cross-tenant access | AC4.5.3 |
| BR6.1 | authorization | Least-privilege ServiceAccounts, no cluster-admin | AC4.6.1 |
| BR6.2 | constraint | Documented RBAC matrix drift fails CI | AC4.6.2 |
| BR6.3 | constraint | Forbidden action fails explicitly, no indefinite retry | AC4.6.3 |
| BR7.1 | authorization | Kubernetes RBAC authorization and audit for dashboard/CLI requests | AC4.7.1 |
| BR7.2 | authorization | Viewer write/admin action denied clearly | AC4.7.2 |
| BR7.3 | authorization | Role changes effective on next request | AC4.7.3 |
| BR8.1 | constraint | eBPF separate DaemonSet/ServiceAccount/minimal privileges isolated | AC5.5.1 |
| BR8.2 | policy | eBPF runs only when explicitly enabled; disabling harmless | AC5.5.2 |
| BR8.3 | constraint | eBPF privileges/hardening documented and security-tested | AC5.5.3 |
