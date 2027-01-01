# Degraded Mode and Safe Uninstall

`OperatorConfig` is a cluster-scoped singleton (recommended name
`operator-config`) that controls normal operation, degraded mode and uninstall
behaviour. The lifecycle controller lives in `internal/lifecycle`.

## State machine

| Current | Guard / input | Next | Actions |
|---|---|---|---|
| normal | `mode=degraded` | degraded | `status.reconciliationPaused=true`; `Ready=False reason=DegradedMode`; `Degraded=True`; `DEGRADED_MODE` audit record attempted; CRDs, policies, dashboards and tenant data untouched |
| degraded | `mode=normal` | normal | `status.reconciliationPaused=false`; `Ready=True reason=Reconciled`; `Degraded` condition removed |
| normal/degraded | `mode=uninstall`, `deletionRequested=false` | uninstall (retain) | reconciliation paused; tenant data and audit records retained; `Ready=False reason=UninstallRetained`; documentation surfaced in condition/Event |
| uninstall | `deletionRequested=true` without `deletionReason` or `deletionConsequencesAcknowledged=true` | unchanged | refused: `Ready=False reason=DeletionRejected`, warning Event; **no** audit record written, no deletion |
| uninstall | `deletionRequested=true` with reason + acknowledgement | uninstall (audited delete) | controller persists immutable `AuditDecisionRecord` (`UNINSTALL_DELETE`, actor, reason, consequences) **before** deletion; sets `status.deletionDecisionId`; emits `DeletionRecorded` |
| uninstall | audit record persisted | delete | `DeletionExecutor` runs the documented step order; audit record is retained as evidence; step failure stops with `Ready=False reason=DeletionFailed` |

## Explicit deletion order

1. Validate `deletionReason` + `deletionConsequencesAcknowledged=true`.
2. Append the immutable `UNINSTALL_DELETE` `AuditDecisionRecord` through the
   synchronous hash-chained audit recorder. A write failure blocks deletion
   (`Ready=False reason=AuditWriteFailed`, warning Event, deletion not called).
3. Record `status.deletionDecisionId` referencing the persisted record.
4. Execute `DeletionExecutor` in order:
   - `record-deletion-start`
   - any registered unit data removers (in order)
   - `preserve-audit-records`
5. On success `Ready=False reason=DeletionCompleted` and `Degraded=True`. On a
   failed step the controller stops at that step, sets
   `Ready=False reason=DeletionFailed`, emits an event, and keeps the audit
   record intact.

The audit record is decoupled from U14's compliance trail; forwarding is not
invented here.

## Reclaiming retained data

When uninstall runs with `deletionRequested=false`, tenant data (Tenant,
MonitoringStack, OTelCollector, VulnerabilityGatePolicy objects and namespaces)
and audit records remain. To reclaim:

1. Back up the `monitoring.platform.io` CRs and `AuditDecisionRecord` /
   `AuditAnchor` objects you need as evidence.
2. Delete the tenant-owned resources you choose to remove (for example the
   `Tenant` objects and their namespaces), then the platform CRDs if no longer
   needed.
3. Audit records are immutable; retain or export them (JSON lines export via
   `audit.ExportJSONL`) according to your retention policy (minimum 90 days).

## Edge cases

- Switching `degraded -> normal` resumes reconciliation from current state
  without data loss.
- Setting `deletionRequested=true` with a missing reason/consequences is
  rejected by CRD CEL validation and by the controller; no record is written.
- An audit store outage leaves the request retryable (`DeletionFailed` /
  `AuditWriteFailed`) and never deletes data silently.
- Partial deletion failure keeps `deletionDecisionId` and the audit record so
  the operation can be audited and retried safely; the retry reuses the stored
  record id instead of appending a second `UNINSTALL_DELETE` entry.
- Repeated reconciles (watches, status updates, restarts) are idempotent:
  `DEGRADED_MODE` is recorded once per `OperatorConfig` generation and a
  completed explicit deletion is a no-op on later reconciles (no re-append, no
  re-execution of deletion steps, no false `AuditWriteFailed`). The audit
  recorder also treats a same-id append with identical content as an
  idempotent replay even when the request timestamp advanced.

## Tests

- `platform/operator/internal/lifecycle/lifecycle_test.go`
- `platform/operator/internal/lifecycle/upgrade_test.go` (adjacent lifecycle)
- `platform/operator/internal/controller/integration_test.go`
  (`TestIntegrationOperatorConfigDegradedAndUninstallRetention`,
  `TestIntegrationExplicitDeletionWritesAuditRecordToKubernetes`)
- `platform/operator/test/e2e/run.sh`
