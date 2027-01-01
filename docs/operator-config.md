# OperatorConfig

`OperatorConfig` (API group `monitoring.platform.io/v1alpha1`, cluster-scoped,
short name `opcfg`) is the singleton configuration resource for OperatorCore.

```yaml
apiVersion: monitoring.platform.io/v1alpha1
kind: OperatorConfig
metadata:
  name: operator-config
spec:
  mode: normal                # normal | degraded | uninstall
  deletionRequested: false    # explicit deletion request (only with mode=uninstall)
  # Required when deletionRequested is true:
  # deletionReason: "decommission cluster"
  # deletionConsequencesAcknowledged: true
```

## Spec fields

| Field | Type | Default | Notes |
|---|---|---|---|
| `mode` | enum `normal`, `degraded`, `uninstall` | `normal` | Controls reconciliation and retention |
| `deletionRequested` | boolean | `false` | Requires `mode=uninstall` |
| `deletionReason` | string | – | Required when `deletionRequested=true`; copied into the `UNINSTALL_DELETE` audit record |
| `deletionConsequencesAcknowledged` | boolean | `false` | Must be `true` when `deletionRequested=true`; recorded in the audit record consequences |
| `deletionDecisionId` | string | – | Optional caller-supplied id for the audit decision record; when omitted a deterministic id (`uninstall-<uid-or-name>-<generation>`) is used |

CRD CEL validations enforce the deletion cross-field rules in addition to the
controller checks.

## Status fields

| Field | Meaning |
|---|---|
| `observedGeneration` | Last reconciled `metadata.generation` |
| `conditions` | `Ready` (PascalCase) with reasons `Reconciled`, `DegradedMode`, `UninstallRetained`, `DeletionRejected`, `DeletionRecorded`, `AuditWriteFailed`, `DeletionFailed`, `DeletionCompleted`, `ValidationFailed`; plus `Degraded` when applicable |
| `deletionDecisionId` | The persisted `AuditDecisionRecord` id backing an explicit deletion |
| `reconciliationPaused` | `true` when `mode` is `degraded` or `uninstall` |

## Controller reconciliation

`internal/lifecycle/operatorconfig.go`:
- normal: clears pause, sets `Ready=True`, removes `Degraded`.
- degraded: pauses, sets `Degraded=True` and `Ready=False`, attempts one
  `DEGRADED_MODE` audit record (idempotent by deterministic decision id).
  An audit write failure is surfaced as a condition/Event but degraded mode
  still applies (it is the safe state).
- uninstall retain: pauses and retains all data/audit records.
- uninstall explicit deletion: see [`degraded-uninstall.md`](degraded-uninstall.md).

Other controllers read the mode through `lifecycle.PausedChecker`; when paused,
ManagedCluster reports `Degraded` with reason `ReconciliationPaused` and does
not mutate desired state.

## Tests

`platform/operator/internal/lifecycle/lifecycle_test.go` covers normal,
degraded, resume, uninstall retention, explicit deletion validation, audit
write failure, executor failure and idempotency. CRD schema/CEL validation is
checked by `internal/manifest` and `internal/contracts` tests and exercised in
envtest by `TestIntegrationCRDSchemaValidation`.
