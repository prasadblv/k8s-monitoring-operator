# Functional Design — Business Rules (u1-operator-core)

## Sources
- [unit-of-work] Units Generation — unit-of-work.md (U1 OperatorCore)
- [requirements] Requirements Analysis — requirements.md (FR1, FR2, FR6.1, FR7.5, FR16, NFR2.4, NFR3.2, NFR6.4–NFR6.6, NFR7.4, NFR12)
- [stories] User Stories — stories.md (US1.1–US1.6, US4.6, US11.1–US11.2)
- [components] Domain Design — components.md (OperatorCore)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1–7, 16, 28, 29)

## Source of truth

```yaml
rules:
  - id: BR1.1
    statement: Air-gapped installation runs entirely from the offline OCI bundle with no outbound network calls.
    category: constraint
    applies_to: [ManagedCluster, AdmissionWebhookRegistration]
    trigger: "install or refresh via Helm 3, plain manifests, or OLM bundle in a cluster without internet access"
    logic: "IF installing from the offline OCI bundle THEN allow only locally mirrored images/charts, install with Helm/manifests/OLM, and emit Ready conditions only after all required components start without any external network request."
    violation: "Installation is blocked and a condition names the missing local mirror or unavailable component; no partial healthy claim."
    source: "AC1.1.1, FR1.2, NFR6.5, NFR6.6"
  - id: BR1.2
    statement: Install on a supported cluster and keep generated manifests drift-free with least-privilege RBAC.
    category: validation
    applies_to: [CRDVersion, AdmissionWebhookRegistration]
    trigger: "install or manifest generation on a supported cluster (Kubernetes 1.27+, amd64 or arm64)"
    logic: "IF cluster is supported AND installation is via Helm, plain manifests, or OLM THEN install CRDs, RBAC, and webhook configurations (no cluster-admin binding for normal operation) AND require generated manifests to match CI drift checks."
    violation: "Reject unsupported cluster architectures/versions; CI fails on manifest drift or RBAC widening beyond the documented matrix."
    source: "AC1.1.2, FR1.1, FR2.3, FR6.1"
  - id: BR1.3
    statement: Operator workloads use minimal images, non-root, read-only root filesystem, dropped capabilities, seccomp/AppArmor profiles, and no hardcoded secrets.
    category: constraint
    applies_to: [ManagedCluster, AdmissionWebhookRegistration]
    trigger: "pod specification inspection during install, upgrade, or manifest generation"
    logic: "IF a component pod spec omits distroless/minimal image, non-root, read-only root filesystem, dropped capabilities, seccomp/AppArmor, or contains hardcoded secrets THEN fail the manifest/pod validation check."
    violation: "Manifest validation fails and the offending component is not released or admitted; CI blocks the change."
    source: "AC1.1.3, FR7.5, NFR3.2, NFR6.7"
  - id: BR1.4
    statement: Installation manifests are GitOps-compatible and converge to the same healthy state under ArgoCD or Flux.
    category: constraint
    applies_to: [CRDVersion, AdmissionWebhookRegistration]
    trigger: "GitOps controller syncs or re-syncs the installation manifests"
    logic: "IF ArgoCD/Flux syncs the manifests THEN the resulting CRDs, RBAC, webhooks, and operator deployment converge to the same healthy state reported by a direct install."
    violation: "Out-of-sync drift is reported as a condition and GitOps sync does not produce a permanently unhealthy state."
    source: "AC1.1.4"
  - id: BR1.5
    statement: Operator and CLI declare Apache-2.0; dependency licenses pass an allowlist gate and AGPL-in-binary fails the build.
    category: policy
    applies_to: [BuildManifestRef]
    trigger: "dependency change or release build"
    logic: "IF a dependency is outside the permissive license allowlist OR AGPL code is linked into the operator binary THEN fail the build and emit a license-gate finding."
    violation: "Build/release is blocked; no artifact is published."
    source: "AC11.1.1, FR16.1, NFR10.1"
  - id: BR1.6
    statement: Grafana (AGPL) is deployed only as a separate service/deployment and is never linked into the operator binary.
    category: constraint
    applies_to: [BuildManifestRef, CRDVersion]
    trigger: "build, packaging, or manifest inspection"
    logic: "IF Grafana code or binaries would be linked into the operator binary THEN reject the build; Grafana is referenced only as an external separately deployed service."
    violation: "Build fails and architecture/license check reports the AGPL linkage."
    source: "AC11.1.2, project.md Forbidden, FR16.1"
  - id: BR1.7
    statement: A new dependency with a disallowed license fails CI unless an approved exception with justification, owner, and expiry exists.
    category: policy
    applies_to: [BuildManifestRef]
    trigger: "dependency scan in CI"
    logic: "IF new dependency license is disallowed AND no exception record has justification, owner, and future expiry THEN fail CI; exceptions auto-expire."
    violation: "CI blocks the PR; expired exceptions are treated as missing."
    source: "AC11.1.3, NFR10.1"
  - id: BR1.8
    statement: Releases produce reproducible OCI images, Helm charts, plain manifests, SBOM, and signatures/provenance.
    category: constraint
    applies_to: [BuildManifestRef]
    trigger: "release build"
    logic: "IF a release is published THEN require OCI image digest, Helm chart, plain manifests, SBOM, and signature/provenance metadata to be produced deterministically with no latest tags."
    violation: "Release job fails before publishing any incomplete artifact set."
    source: "AC11.2.1, FR16.2, NFR6.6"
  - id: BR1.9
    statement: The air-gapped OCI bundle contains images, charts, and vulnerability databases and is refreshable on the documented schedule.
    category: constraint
    applies_to: [BuildManifestRef]
    trigger: "bundle creation or offline refresh"
    logic: "IF building/importing an offline bundle THEN require images, charts, and vulnerability DBs present and refreshable; bundle import reports version/date of each mirrored item."
    violation: "Bundle validation fails if any required artifact/database is absent or stale beyond the documented schedule."
    source: "AC11.2.2, NFR6.6"
  - id: BR1.10
    statement: Offline refresh/import performs no external network fetch.
    category: constraint
    applies_to: [ManagedCluster, BuildManifestRef]
    trigger: "offline bundle refresh or disconnected install"
    logic: "IF the environment is air-gapped THEN every image, chart, and vulnerability DB resolves from the local bundle/registry, and any attempted external fetch is forbidden and surfaced as a blocked-network condition."
    violation: "Install/refresh reports a blocked fetch and does not silently fall back to the internet."
    source: "AC11.2.3, NFR6.6, NFR11.3"
  - id: BR2.1
    statement: Discovery exposes cluster resources with kind, namespace, and status within the discovery window plus a condition and event.
    category: calculation
    applies_to: [DiscoverySnapshot, DiscoveredResource]
    trigger: "operator reconciliation of a connected cluster"
    logic: "IF reconciliation discovers nodes, namespaces, workloads, services, CNI/CSI components, and storage classes THEN record them in DiscoverySnapshot with kind, namespace, and status within 30 seconds of the watch event or resync trigger (the discovery window) and emit a discovery condition and Event."
    violation: "Stale/missing discovery is reported through a condition and Event; discovery is retried until the 30-second discovery window is met or an error condition is recorded."
    source: "AC1.2.1, FR1.5"
  - id: BR2.2
    statement: Discovery updates automatically on watch events without manual resync or restart, with a periodic full resync.
    category: calculation
    applies_to: [DiscoverySnapshot]
    trigger: "watch event for a discovered resource or periodic full resync timer"
    logic: "IF a watched resource is added, changed, or removed THEN update DiscoverySnapshot without manual action; additionally perform a full resync every fullResyncIntervalSeconds (default 600 seconds = 10 minutes)."
    violation: "Watch failures are recorded as conditions and trigger controller requeue with backoff; stale discovery is flagged."
    source: "AC1.2.2"
  - id: BR2.3
    statement: Known CNI/CSI components are detected and reported; unknown components are reported unsupported without failing discovery.
    category: validation
    applies_to: [DiscoveredComponent, DiscoverySnapshot]
    trigger: "discovery observes CNI/CSI components"
    logic: "IF component matches a known signature (Calico, Cilium/Tetragon, Rook/Ceph) THEN mark detected and supported; ELSE mark detected unsupported in unknownComponents; never fail the overall discovery snapshot because a component is unknown."
    violation: "Unknown component is listed as unsupported/unknown and does not block the rest of discovery."
    source: "AC1.2.3, FR3.6"
  - id: BR3.1
    statement: On generation change, reconcile and update observedGeneration and PascalCase status.conditions, emitting events for notable transitions.
    category: calculation
    applies_to: [OperatorCondition, ManagedCluster]
    trigger: "managed object generation changes or notable state transition occurs"
    logic: "IF observedGeneration differs from metadata.generation THEN reconcile and update observedGeneration and status.conditions with PascalCase condition types and Event reasons, emitting an Event for each notable transition."
    violation: "Failed reconciliation records a condition and Event explaining the failure; never leaves stale observedGeneration silently."
    source: "AC1.3.1, FR1.3"
  - id: BR3.2
    statement: Transient API failures requeue with exponential backoff; terminal validation failures record a condition and Event and stop requeueing.
    category: constraint
    applies_to: [OperatorCondition, UpgradeRecord]
    trigger: "reconciliation or admission error"
    logic: "IF error is transient (conflict/unavailable) THEN requeue with exponential backoff capped at 5 minutes; IF error is terminal validation failure THEN record status.conditions and a Kubernetes Event and do not requeue indefinitely."
    violation: "Never panic; an unexpected error is wrapped and handled through the same classification."
    source: "AC1.3.2, FR1.3, NFR2.4"
  - id: BR3.3
    statement: Errors are wrapped with context, Kubernetes API errors are classified, and handlers never discard errors or panic.
    category: constraint
    applies_to: [OperatorCondition, AdmissionReview]
    trigger: "any reconciler or admission handler operation"
    logic: "IF an operation returns an error THEN wrap with context (%w), classify with NotFound/Conflict/AlreadyExists checks, surface or log it, and never panic or silently discard it."
    violation: "Unexpected panics are recovered as fail-closed handler errors; errors without context are rejected in review/lint."
    source: "AC1.3.3, FR1.3"
  - id: BR3.4
    statement: Error condition messages state what failed, why, and what to do next without leaking secrets.
    category: validation
    applies_to: [OperatorCondition, AdmissionReview]
    trigger: "recording a condition or returning an error message"
    logic: "IF recording an error condition THEN include what failed, why, and the next action; IF text contains tokens, credentials, or secrets THEN redact it and report a secret-leak finding."
    violation: "Unsafe or secret-bearing message is rejected/redacted before it reaches status, Events, logs, or API responses."
    source: "AC1.3.4, FR15.5, NFR7.4"
  - id: BR4.1
    statement: Upgrade from the previous minor version preserves objects, converts CRDs to the served version, and passes a documented smoke check.
    category: calculation
    applies_to: [UpgradeRecord, CRDVersion]
    trigger: "operator upgrade from previous minor version"
    logic: "IF upgrading THEN validate CRD compatibility, preserve existing tenants, policies, dashboards, and audit records, convert CRDs to the served version, and run the documented smoke check before reporting Completed."
    violation: "Upgrade records Failed with a condition and leaves previously healthy state intact where possible; smoke-check failure blocks Completed."
    source: "AC1.4.1, FR2.1, FR2.2, NFR12.1, NFR12.2"
  - id: BR4.2
    statement: Deprecated CRD versions remain served until the deprecation schedule ends, with conversion preserving data.
    category: constraint
    applies_to: [CRDVersion]
    trigger: "client request using an older CRD version"
    logic: "IF a requested CRD version is within its published deprecation window THEN serve it through the conversion webhook (or documented stored-version strategy) and preserve data; after deprecationEndsAt removal is allowed per schedule."
    violation: "Out-of-window versions are rejected with a clear version error; data is never silently dropped during conversion."
    source: "AC1.4.2, FR2.2, NFR12"
  - id: BR4.3
    statement: Admission decisions stay available through another replica during rollout, never fail open, and every allow or deny decision records an auditable reason.
    category: policy
    applies_to: [AdmissionWebhookRegistration, AdmissionReview, AuditDecisionRecord]
    trigger: "operator rollout, replica restart, or admission request"
    logic: "IF an admission replica restarts and at least one other replica is available THEN serve admission through the remaining replica; IF no evaluation can complete THEN deny (fail closed), never allow; FOR every allow and every deny decision, record an AuditDecisionRecord (ADMISSION_ALLOW or ADMISSION_DENY) with the decision reason before returning the decision. IF the audit record cannot be written for an allow THEN deny fail closed with a clear condition."
    violation: "Admission request is denied with a clear failure condition; audit-record write failure blocks allow; no security-gate decision is ever returned without a recorded auditable reason."
    source: "AC1.4.3, AC1.3.4, project.md Forbidden, project.md Mandated, FR7.4, NFR3.7"
  - id: BR4.4
    statement: CI runs an automated upgrade test from the previous minor version verifying preserved resources and post-upgrade health.
    category: constraint
    applies_to: [UpgradeRecord]
    trigger: "CI verification of operator upgrade path"
    logic: "IF the previous minor version fixture upgrades to the new version THEN verify preserved resources and post-upgrade health (readiness, smoke check) and fail CI on regression."
    violation: "CI blocks merge/release on failed upgrade preservation or unhealthy post-upgrade state."
    source: "AC1.4.4, NFR12.3"
  - id: BR5.1
    statement: Degraded mode pauses reconciliation while keeping CRDs, policies, dashboards, and tenant data intact and reporting a degraded condition.
    category: policy
    applies_to: [OperatorConfig, ManagedCluster]
    trigger: "OperatorConfig.mode set to degraded"
    logic: "IF mode is degraded THEN set reconciliationPaused=true, preserve CRDs/policies/dashboards/tenant data, and record a condition stating degraded mode."
    violation: "Refuse to delete or mutate retained data; degraded condition remains visible until mode returns to normal."
    source: "AC1.5.1, FR1.7"
  - id: BR5.2
    statement: Managed uninstall without explicit deletion retains tenant data and audit records and documents reclamation.
    category: policy
    applies_to: [OperatorConfig, AuditDecisionRecord]
    trigger: "managed uninstall with deletionRequested=false"
    logic: "IF uninstall runs without deletionRequested THEN retain tenant data and audit records and report documentation for how to reclaim them."
    violation: "Uninstall that would remove tenant data or audit records without explicit deletion request is blocked and recorded."
    source: "AC1.5.2, FR1.7"
  - id: BR5.3
    statement: Explicit deletion requires an auditable decision record created by the U1 lifecycle controller and documented consequences before proceeding.
    category: authorization
    applies_to: [AuditDecisionRecord, OperatorConfig]
    trigger: "uninstall with deletionRequested=true"
    logic: "IF explicit deletion is requested THEN require deletionReason and deletionConsequencesAcknowledged on OperatorConfig; the U1 lifecycle controller creates and persists an immutable AuditDecisionRecord (decisionType=UNINSTALL_DELETE, actor, reason, consequences, timestamp) in U1's append-only operator decision log and records its decisionId on OperatorConfig; only then proceed with deletion."
    violation: "Deletion is refused and a condition/Event names the missing reason/consequences or missing decision record; deletion never proceeds without the persisted record."
    source: "AC1.5.3, FR1.7, FR15.2, project.md Mandated"
  - id: BR6.1
    statement: One operator per cluster; U1 exposes cluster identity/status read-only via Contract 7 and never requires write access to another cluster.
    category: authorization
    applies_to: [ManagedCluster, OperatorStatus]
    trigger: "operator installation and read-only status exposure for fleet consumers"
    logic: "IF an operator is installed THEN run exactly one operator per cluster, expose clusterId, aggregationApiVersion, and read-only status via Contract 7, and never establish control-plane or write access to another cluster; central fleet aggregation/staleness/version-skew views are owned by U7/U8 (AC1.6.2–AC1.6.4 handed to u7-aggregation-api)."
    violation: "Any cross-cluster write attempt or mutation is denied; the operator only serves read-only status."
    source: "AC1.6.1, FR1.6, NFR6.4"
  - id: BR7.1
    statement: Operator ServiceAccounts use least-privilege RBAC bound only to resources each controller watches; no cluster-admin binding is required.
    category: authorization
    applies_to: [AdmissionWebhookRegistration, CRDVersion]
    trigger: "operator install or controller RBAC manifest generation"
    logic: "IF generating/installing operator RBAC THEN bind each controller ServiceAccount only to resources it watches and verbs it uses; never require cluster-admin for normal operation; CI RBAC test verifies it."
    violation: "RBAC generation/CI check fails on any broader binding; manifest not released."
    source: "AC4.6.1, FR6.1, US4.6 cross-cutting with U2"
  - id: BR7.2
    statement: A documented RBAC matrix (component × resource × verb) exists and is tested in CI; adding a resource/verb without updating the matrix fails CI.
    category: constraint
    applies_to: [CRDVersion, AdmissionWebhookRegistration]
    trigger: "controller RBAC change or CI pipeline run"
    logic: "IF a controller's watched resources or verbs change THEN require the documented component × resource × verb matrix to be updated in the same change; CI fails if matrix and generated RBAC differ."
    violation: "CI blocks the change until the matrix and RBAC are aligned."
    source: "AC4.6.2, FR6.4"
  - id: BR7.3
    statement: A controller action outside its RBAC fails explicitly, logs the authorization error, and does not retry indefinitely.
    category: constraint
    applies_to: [OperatorCondition, AdmissionReview]
    trigger: "controller attempts an API action forbidden by RBAC"
    logic: "IF Kubernetes API returns Forbidden/Unauthorized THEN wrap/classify the authorization error, log it with context, record an explicit condition/Event where applicable, and stop indefinite retry (treat as terminal until permissions change)."
    violation: "Never retry forbidden actions indefinitely; operator surfaces the authorization error without leaking secrets."
    source: "AC4.6.3, FR6.1, NFR7.4"
```

## Rules summary

| Rule | Category | Statement | Source |
|---|---|---|---|
| BR1.1 | constraint | Air-gapped install from offline OCI bundle with zero outbound network | AC1.1.1 |
| BR1.2 | validation | Supported Kubernetes/arch install; CRDs/RBAC/webhooks drift-free; least privilege | AC1.1.2 |
| BR1.3 | constraint | Minimal/non-root/read-only/dropped caps/seccomp/AppArmor; no hardcoded secrets | AC1.1.3 |
| BR1.4 | constraint | GitOps-compatible manifests converge to healthy state | AC1.1.4 |
| BR1.5 | policy | Apache-2.0 + permissive allowlist gate; AGPL-in-binary fails build | AC11.1.1 |
| BR1.6 | constraint | Grafana AGPL only separate service, never linked | AC11.1.2 |
| BR1.7 | policy | Disallowed license fails CI unless approved exception with expiry | AC11.1.3 |
| BR1.8 | constraint | Reproducible OCI/Helm/manifests/SBOM/signatures on release | AC11.2.1 |
| BR1.9 | constraint | Air-gapped OCI bundle includes images/charts/vuln DBs, refreshable | AC11.2.2 |
| BR1.10 | constraint | Offline refresh makes no external network fetch | AC11.2.3 |
| BR2.1 | calculation | Discovery records resources within 30-second discovery window + condition/event | AC1.2.1 |
| BR2.2 | calculation | Watch-driven discovery updates automatically + full resync every fullResyncIntervalSeconds (default 600s) | AC1.2.2 |
| BR2.3 | validation | Known CNI/CSI detected; unknown reported unsupported without failing | AC1.2.3 |
| BR3.1 | calculation | Generation change reconciles, updates observedGeneration/conditions, emits Events | AC1.3.1 |
| BR3.2 | constraint | Transient errors backoff-requeue; terminal validation errors condition+Event, stop | AC1.3.2 |
| BR3.3 | constraint | Errors wrapped/classified, never discarded, never panic | AC1.3.3 |
| BR3.4 | validation | Error message says what/why/next, no secrets | AC1.3.4 |
| BR4.1 | calculation | Upgrade preserves objects, converts CRDs, smoke check passes | AC1.4.1 |
| BR4.2 | constraint | Deprecated CRD versions served until schedule ends; conversion preserves data | AC1.4.2 |
| BR4.3 | policy | Admission stays available via replica, never fails open, and records auditable reason for every allow/deny | AC1.4.3 |
| BR4.4 | constraint | CI upgrade test from previous minor verifies preservation and health | AC1.4.4 |
| BR5.1 | policy | Degraded mode pauses reconcile, preserves data, reports condition | AC1.5.1 |
| BR5.2 | policy | Managed uninstall without explicit deletion retains data/audit records | AC1.5.2 |
| BR5.3 | authorization | U1 lifecycle controller creates auditable decision record (reason/consequences) before explicit deletion | AC1.5.3 |
| BR6.1 | authorization | U1 exposes cluster identity/read-only status; one operator per cluster, no cross-cluster writes (central fleet views handed to U7) | AC1.6.1 |
| BR7.1 | authorization | Least-privilege ServiceAccounts; no cluster-admin; CI RBAC test | AC4.6.1 (US4.6 cross-cutting) |
| BR7.2 | constraint | Documented component × resource × verb RBAC matrix; CI fails on mismatch | AC4.6.2 (US4.6 cross-cutting) |
| BR7.3 | constraint | Forbidden API action fails explicitly, logs authorization error, no indefinite retry | AC4.6.3 (US4.6 cross-cutting) |
