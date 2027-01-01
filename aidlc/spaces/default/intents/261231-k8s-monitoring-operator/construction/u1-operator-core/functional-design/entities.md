# Functional Design — Entities (u1-operator-core)

## Sources
- [unit-of-work] Units Generation — unit-of-work.md (U1 OperatorCore)
- [requirements] Requirements Analysis — requirements.md (FR1, FR2, FR6.1, FR7.5, FR16)
- [stories] User Stories — stories.md (US1.1–US1.6, US4.6, US11.1–US11.2)
- [components] Domain Design — components.md (OperatorCore entity ownership)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1–7, 16, 28, 29)

## Source of truth

```yaml
entities:
  - name: ManagedCluster
    description: The single cluster managed by one operator installation; carries identity, versions, health, and status conditions used by the operator and read-only aggregation consumers.
    attributes:
      - name: clusterId
        type: string
        required: true
        unique: true
        constraints: "stable identifier generated or supplied at install; one operator per cluster"
      - name: name
        type: string
        required: true
      - name: kubernetesVersion
        type: string
        required: true
        constraints: "semantic version, minimum supported 1.27 (AC1.1.2)"
      - name: operatorVersion
        type: string
        required: true
        constraints: "semantic version of the installed operator"
      - name: aggregationApiVersion
        type: string
        required: true
        constraints: "versioned read-only AggregationAPI version exposed for fleet visibility (US1.6)"
      - name: status
        type: enum[Pending, Ready, Degraded, Upgrading, Failed]
        required: true
        default: Pending
      - name: conditions
        type: list[OperatorCondition]
        required: true
      - name: observedGeneration
        type: integer
        required: true
        min: 0
      - name: labels
        type: map[string,string]
        required: false
      - name: lastSeenAt
        type: datetime
        required: true
    constraints:
      - "one ManagedCluster per operator installation; the operator never requires write access to another cluster (AC1.6.1)"
      - "clusterId and aggregationApiVersion are exposed read-only for fleet consumers"
    relationships:
      - target: OperatorCondition
        cardinality: one-to-many
        direction: ManagedCluster has many OperatorCondition
      - target: DiscoverySnapshot
        cardinality: one-to-many
        direction: ManagedCluster has many DiscoverySnapshot
      - target: UpgradeRecord
        cardinality: one-to-many
        direction: ManagedCluster has many UpgradeRecord

  - name: OperatorConfig
    description: Cluster-scoped operator settings that control normal operating mode, degraded mode, and managed-uninstall retention/deletion behaviour.
    attributes:
      - name: mode
        type: enum[normal, degraded, uninstall]
        required: true
        default: normal
      - name: deletionRequested
        type: boolean
        required: true
        default: false
      - name: deletionDecisionId
        type: string
        required: false
        references: AuditDecisionRecord.decisionId
        constraints: "required when deletionRequested is true; references the U1-created immutable AuditDecisionRecord (AC1.5.3)"
      - name: deletionReason
        type: string
        required: false
        constraints: "required when deletionRequested is true; copied into the AuditDecisionRecord reason"
      - name: deletionConsequencesAcknowledged
        type: boolean
        required: false
        default: false
        constraints: "required true when deletionRequested is true; recorded in AuditDecisionRecord.consequences"
      - name: reconciliationPaused
        type: boolean
        required: true
        default: false
        constraints: "true when mode is degraded or uninstall"
    constraints:
      - "singleton per cluster; changing mode to uninstall alone never deletes data unless deletionRequested is explicitly true with deletionReason and deletionConsequencesAcknowledged, and U1 has created an AuditDecisionRecord (AC1.5.3)"
      - "default managed uninstall retains tenant data and audit records (AC1.5.2)"
      - "producer of AuditDecisionRecord on explicit deletion: U1 lifecycle controller; the record is created and persisted in U1's append-only operator decision log before deletion proceeds"
    relationships:
      - target: AuditDecisionRecord
        cardinality: one-to-zero-or-one
        direction: OperatorConfig explicit deletion references one AuditDecisionRecord

  - name: OperatorCondition
    description: Kubernetes-style status condition with PascalCase type and clear, secret-free human-readable message.
    attributes:
      - name: type
        type: string
        required: true
        constraints: "PascalCase condition type (for example Ready, Available, Degraded)"
      - name: status
        type: enum[True, False, Unknown]
        required: true
      - name: reason
        type: string
        required: false
      - name: message
        type: string
        required: false
        constraints: "states what failed, why, and what to do next; never contains secrets"
      - name: lastTransitionTime
        type: datetime
        required: false
    constraints:
      - "condition shape aligns with Contracts 1, 2, 3, and 6: required type and status; optional reason, message, lastTransitionTime (no observedGeneration inside a condition; observedGeneration lives on the owning resource status)"
      - "condition types are PascalCase; event reasons are PascalCase (team code style)"
      - "messages contain no credentials, tokens, or secrets (FR15.5/AC1.3.4)"
    relationships:
      - target: ManagedCluster
        cardinality: many-to-one
        direction: OperatorCondition belongs to ManagedCluster status (and other CRs' status.conditions)

  - name: CRDVersion
    description: Registry entry for a CustomResourceDefinition kind and served version, used for installation drift checks, upgrades, conversion, and deprecation serving.
    attributes:
      - name: group
        type: string
        required: true
        constraints: "monitoring.platform.io (confirmed Q1)"
      - name: version
        type: string
        required: true
        constraints: "v1alpha1 initially; served versions follow deprecation schedule"
      - name: kind
        type: string
        required: true
        constraints: "PascalCase CRD kind (Tenant, MonitoringStack, OTelCollector, VulnerabilityGatePolicy, OperatorConfig)"
      - name: served
        type: boolean
        required: true
      - name: storage
        type: boolean
        required: true
        constraints: "exactly one storage version per kind"
      - name: deprecated
        type: boolean
        required: true
        default: false
      - name: deprecationEndsAt
        type: datetime
        required: false
        constraints: "required when deprecated is true"
      - name: schemaFingerprint
        type: string
        required: true
        constraints: "sha256 of generated CRD schema; compared against CI drift check"
    constraints:
      - "generated CRDs/manifests are never hand-edited; CI fails on drift (team practices)"
      - "conversion webhook or documented stored-version strategy preserves data across versions (AC1.4.2)"
    relationships:
      - target: UpgradeRecord
        cardinality: many-to-many
        direction: UpgradeRecord converts served CRDVersion entries

  - name: DiscoverySnapshot
    description: A point-in-time result of watch-driven cluster auto-discovery with its condition and event summary.
    attributes:
      - name: snapshotId
        type: string
        required: true
        unique: true
      - name: observedAt
        type: datetime
        required: true
      - name: fullResyncIntervalSeconds
        type: integer
        required: true
        default: 600
        min: 1
      - name: resources
        type: list[DiscoveredResource]
        required: true
      - name: components
        type: list[DiscoveredComponent]
        required: true
      - name: unknownComponents
        type: list[DiscoveredComponent]
        required: true
      - name: conditions
        type: list[OperatorCondition]
        required: true
    constraints:
      - "discovered resources appear within the discovery window of 30 seconds of a watch event or resync trigger (AC1.2.1)"
      - "discovery updates on watch events without manual resync or restart; periodic full resync runs every fullResyncIntervalSeconds (default 600 = 10 minutes) (AC1.2.2)"
      - "unknown CNI/CSI components are reported as unsupported in unknownComponents and never fail discovery (AC1.2.3)"
    relationships:
      - target: ManagedCluster
        cardinality: many-to-one
        direction: DiscoverySnapshot belongs to a ManagedCluster
      - target: DiscoveredResource
        cardinality: one-to-many
        direction: DiscoverySnapshot contains many DiscoveredResource
      - target: DiscoveredComponent
        cardinality: one-to-many
        direction: DiscoverySnapshot contains many DiscoveredComponent

  - name: DiscoveredResource
    description: A cluster resource found by auto-discovery with its kind, namespace, and status.
    attributes:
      - name: kind
        type: enum[Node, Namespace, Deployment, StatefulSet, DaemonSet, Pod, Service, StorageClass, CNIComponent, CSIComponent]
        required: true
      - name: namespace
        type: string
        required: false
        constraints: "absent for cluster-scoped kinds such as Node, StorageClass, CNIComponent, CSIComponent"
      - name: name
        type: string
        required: true
      - name: status
        type: string
        required: true
      - name: statusMessage
        type: string
        required: false
      - name: labels
        type: map[string,string]
        required: false
    constraints:
      - "discovered resources become visible with kind, namespace, and status within the discovery window (AC1.2.1)"
    relationships:
      - target: DiscoverySnapshot
        cardinality: many-to-one
        direction: DiscoveredResource is listed in DiscoverySnapshot.resources

  - name: DiscoveredComponent
    description: A CNI or CSI component detected by known signatures during discovery, optionally reported unsupported/unknown.
    attributes:
      - name: name
        type: string
        required: true
        constraints: "for example cilium, calico, rook-ceph, or an unknown vendor name"
      - name: type
        type: enum[CNI, CSI]
        required: true
      - name: detected
        type: boolean
        required: true
      - name: supported
        type: boolean
        required: true
      - name: statusMessage
        type: string
        required: false
    constraints:
      - "known components Calico, Cilium/Tetragon, Rook/Ceph are detected and reported; unknown components are reported unsupported without failing discovery (AC1.2.3)"
    relationships:
      - target: DiscoverySnapshot
        cardinality: many-to-one
        direction: DiscoveredComponent is listed in DiscoverySnapshot.components or unknownComponents

  - name: AdmissionWebhookRegistration
    description: Registration metadata for the operator's admission webhook server; security-critical webhooks fail closed and stay available across rolling updates.
    attributes:
      - name: name
        type: string
        required: true
      - name: path
        type: string
        required: true
      - name: failurePolicy
        type: enum[Fail]
        required: true
        default: Fail
        constraints: "security-gate and policy webhooks always fail closed; never FailOpen"
      - name: timeoutSeconds
        type: integer
        required: true
        default: 10
        min: 1
        max: 30
      - name: replicas
        type: integer
        required: true
        min: 2
        default: 2
        constraints: "at least 2 replicas with leader election for admission availability during rollout (AC1.4.3)"
      - name: caBundleRef
        type: string
        required: true
      - name: conditions
        type: list[OperatorCondition]
        required: true
    constraints:
      - "an incomplete evaluation never admits a workload (project.md Forbidden; AC1.4.3)"
    relationships:
      - target: AdmissionReview
        cardinality: one-to-many
        direction: AdmissionWebhookRegistration handles many AdmissionReview requests

  - name: AdmissionReview
    description: Admission request/response exchanged with the Kubernetes API server on the operator webhook path (Contract 4).
    attributes:
      - name: apiVersion
        type: string
        required: true
        constraints: "admission.k8s.io/v1"
      - name: kind
        type: string
        required: true
        constraints: "AdmissionReview"
      - name: requestUid
        type: string
        required: true
      - name: operation
        type: enum[CREATE, UPDATE, DELETE, CONNECT]
        required: true
      - name: name
        type: string
        required: false
      - name: namespace
        type: string
        required: false
      - name: object
        type: map[string,any]
        required: false
      - name: oldObject
        type: map[string,any]
        required: false
      - name: dryRun
        type: boolean
        required: false
      - name: userInfo
        type: map[string,any]
        required: false
      - name: allowed
        type: boolean
        required: false
        constraints: "response decision; absent/false on evaluation failure (fail closed)"
      - name: responseStatus
        type: map[string,string]
        required: false
        constraints: "code/message explaining the decision without secrets"
      - name: patch
        type: string
        required: false
      - name: patchType
        type: enum[JSONPatch, MergePatch]
        required: false
    constraints:
      - "response must carry apiVersion, kind, and response.uid/allowed/status on the security-critical path"
      - "evaluation failure yields fail-closed deny, never allow (project.md Forbidden)"
    relationships:
      - target: AdmissionWebhookRegistration
        cardinality: many-to-one
        direction: AdmissionReview is handled by one AdmissionWebhookRegistration

  - name: OperatorStatus
    description: Operator status projection exposed through Contract 7 (/api/v1/operator/status) for status pages and aggregation consumers.
    attributes:
      - name: operatorVersion
        type: string
        required: true
      - name: operatorStatus
        type: string
        required: true
      - name: leader
        type: boolean
        required: true
      - name: observedGeneration
        type: integer
        required: true
        min: 0
      - name: crdObjects
        type: map[string,list[map[string,any]]]
        required: true
      - name: clusters
        type: list[map[string,any]]
        required: true
      - name: workloads
        type: list[map[string,any]]
        required: true
      - name: conditions
        type: list[OperatorCondition]
        required: true
    constraints:
      - "read-only status surface; never exposes secrets or cross-cluster write access (FR1.6/FR9.1)"
    relationships:
      - target: ManagedCluster
        cardinality: one-to-one
        direction: OperatorStatus summarizes the ManagedCluster and its CRD objects

  - name: UpgradeRecord
    description: Outcome of an operator/CRD upgrade including preserved-resource verification and smoke-check result.
    attributes:
      - name: upgradeId
        type: string
        required: true
        unique: true
      - name: fromVersion
        type: string
        required: true
      - name: toVersion
        type: string
        required: true
      - name: phase
        type: enum[Pending, Validating, Applying, SmokeCheck, Completed, Failed]
        required: true
      - name: startedAt
        type: datetime
        required: true
      - name: completedAt
        type: datetime
        required: false
      - name: preservedObjectsVerified
        type: boolean
        required: true
        default: false
      - name: smokeCheckResult
        type: enum[Passed, Failed, NotRun]
        required: true
        default: NotRun
      - name: conditions
        type: list[OperatorCondition]
        required: true
    constraints:
      - "no destructive validation failure action; failed upgrade records a clear condition and smoke-check result (AC1.4.1)"
    relationships:
      - target: CRDVersion
        cardinality: many-to-many
        direction: UpgradeRecord validates and converts CRDVersion entries
      - target: ManagedCluster
        cardinality: many-to-one
        direction: UpgradeRecord belongs to a ManagedCluster

  - name: AuditDecisionRecord
    description: Immutable, auditable record of a U1 operator decision that changes lifecycle or security state, including every admission allow/deny decision and explicit deletion.
    attributes:
      - name: decisionId
        type: string
        required: true
        unique: true
      - name: decisionType
        type: enum[ADMISSION_ALLOW, ADMISSION_DENY, UNINSTALL_DELETE, DEGRADED_MODE, UPGRADE_ACTION]
        required: true
      - name: actor
        type: string
        required: true
      - name: reason
        type: string
        required: true
      - name: consequences
        type: string
        required: true
      - name: subject
        type: string
        required: false
        constraints: "admission subject (workload/image/namespace) when decisionType is ADMISSION_ALLOW or ADMISSION_DENY"
      - name: policyId
        type: string
        required: false
        constraints: "policy or gate rule identifier when the decision is a security-gate decision"
      - name: requestedAt
        type: datetime
        required: true
      - name: outcome
        type: enum[Recorded, Approved, Rejected]
        required: true
      - name: immutable
        type: boolean
        required: true
        default: true
    constraints:
      - "producer: U1 controller/admission path; every admission allow and deny decision records one AuditDecisionRecord with a reason before the decision is returned (project.md Mandated; FR7.4; NFR3.7)"
      - "explicit deletion requires an AuditDecisionRecord created by the U1 lifecycle controller from OperatorConfig.deletionReason and deletionConsequencesAcknowledged before deletion proceeds (AC1.5.3)"
      - "persisted in U1's append-only, tamper-evident operator decision log; distinct from ComplianceMapper (U14)'s AuditRecord compliance entity, which U14 owns — U1's records are operator decision evidence and any forwarding to U14's compliance trail is a cross-unit boundary to be specified by U14's contract, not invented here"
      - "if an audit record cannot be written for an allow decision, admission fails closed with a condition and explicit reason; never allow without a recorded reason"
    relationships:
      - target: OperatorConfig
        cardinality: one-to-zero-or-one
        direction: AuditDecisionRecord backs one explicit OperatorConfig deletion request (and admission decisions are recorded independently per AdmissionReview)

  - name: BuildManifestRef
    description: Build-time handoff reference aligned with Contract 28 artifacts, distinguishing U1-provided operator artifacts from U15-produced distribution artifacts.
    attributes:
      - name: repository
        type: string
        required: true
        constraints: "operator image repository (U1-provided)"
      - name: digest
        type: string
        required: true
        constraints: "operator image sha256 digest, no latest tag (U1-provided)"
      - name: version
        type: string
        required: true
        constraints: "operator semantic version (U1-provided)"
      - name: sbomRef
        type: string
        required: true
        constraints: "SBOM reference produced by the build pipeline (U15-produced)"
      - name: signatureRef
        type: string
        required: true
        constraints: "signature/provenance reference produced by the build pipeline (U15-produced)"
      - name: crdManifestsRef
        type: string
        required: true
        constraints: "generated CRD manifests reference (U1-provided)"
      - name: rbacManifestsRef
        type: string
        required: true
        constraints: "generated RBAC manifests reference (U1-provided)"
      - name: webhookManifestsRef
        type: string
        required: true
        constraints: "generated webhook configuration manifests reference (U1-provided)"
      - name: olmBundleRef
        type: string
        required: false
        constraints: "OLM bundle/CSV reference produced by U15 (DistributionPackager); not required to be supplied by U1"
      - name: license
        type: string
        required: true
        constraints: "Apache-2.0 for operator and CLI; AGPL components excluded from binary (U1-provided license metadata)"
    constraints:
      - "operator binary never links AGPL code; license allowlist gate fails build on violation (AC11.1.1–AC11.1.3)"
      - "offline bundle refresh performs no external network fetch at install/refresh time (AC11.2.2/AC11.2.3)"
      - "U1 provides repository/digest/version, CRD/RBAC/webhook manifest refs, and license metadata; U15 supplies SBOM/signature/provenance and OLM bundle refs per Contract 28"
    relationships:
      - target: CRDVersion
        cardinality: many-to-many
        direction: BuildManifestRef packages CRDVersion manifests
      - target: OperatorStatus
        cardinality: one-to-one
        direction: BuildManifestRef records the version reported in OperatorStatus
```

## Entity summary

| Entity | Ownership | Purpose |
|---|---|---|
| ManagedCluster | OperatorCore (U1) | One cluster per operator; identity, versions, health, conditions |
| OperatorConfig | OperatorCore (U1) | Cluster-scoped normal/degraded/uninstall mode and explicit deletion flag |
| OperatorCondition | OperatorCore (U1) | PascalCase Kubernetes status condition with secret-free message |
| CRDVersion | OperatorCore (U1) | Served/storage/deprecated CRD version registry and schema drift pin |
| DiscoverySnapshot | OperatorCore (U1) | Point-in-time discovery result with 10-minute full resync |
| DiscoveredResource | OperatorCore (U1) | Discovered node/namespace/workload/service/storage/CNI/CSI resource |
| DiscoveredComponent | OperatorCore (U1) | Detected CNI/CSI component, including unsupported unknown ones |
| AdmissionWebhookRegistration | OperatorCore (U1) | Fail-closed webhook registration with ≥2 replicas |
| AdmissionReview | OperatorCore (U1) | Admission request/response shape on the webhook path |
| OperatorStatus | OperatorCore (U1) | Read-only status projection for Contract 7 |
| UpgradeRecord | OperatorCore (U1) | Upgrade validation, conversion, and smoke-check outcome |
| AuditDecisionRecord | OperatorCore (U1) | Immutable auditable operator decision record (every admission allow/deny; explicit deletion) |
| BuildManifestRef | OperatorCore (U1, shared with U15) | Contract 28 build reference distinguishing U1-provided and U15-produced artifacts |
