# ADR-0005 — OperatorConfig, degraded mode and uninstall lifecycle

- Status: accepted
- Date: 2026-12-31

## Context
Operators need a safe degraded mode that pauses reconciliation without losing
data, a managed uninstall that retains tenant data and audit records, and an
explicit deletion path gated by an immutable audit record created before data
is removed (AC1.5.1–AC1.5.3).

## Decision
- A singleton cluster-scoped `OperatorConfig` CR carries `mode` (`normal`,
  `degraded`, `uninstall`) and explicit deletion fields (`deletionRequested`,
  `deletionReason`, `deletionConsequencesAcknowledged`,
  `deletionDecisionId`).
- CEL validation and controller validation both require `mode=uninstall`,
  `deletionReason` and `deletionConsequencesAcknowledged=true` for explicit
  deletion.
- Degraded/uninstall set `status.reconciliationPaused=true`; other controllers
  consult `lifecycle.PausedChecker` and stop reconciling desired state while
  retaining existing objects.
- Explicit deletion deterministically derives a decision id, persists an
  immutable `UNINSTALL_DELETE` `AuditDecisionRecord` synchronously and only
  then invokes a `DeletionExecutor` with a documented step order; the audit
  record is never deleted. Audit write failure blocks deletion with an explicit
  condition and Event.
- Conditions use PascalCase types/reasons with actionable, secret-free
  messages. Destructive failures stop at the failed step and retain the audit
  record.

## Consequences
- Deletion is auditable and idempotent (deterministic decision id; audit
  recorder de-duplicates identical entries).
- Unit data removal is pluggable behind `DeletionExecutor`; core does not
  invent ownership of other units' resources.
- Uninstall without explicit deletion never removes tenant data or audit
  records.

## Alternatives rejected
- Deleting data on `mode=uninstall` alone: violates BR5.2.
- Creating the audit record after deletion: violates BR5.3.
