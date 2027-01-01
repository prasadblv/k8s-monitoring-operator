# ADR-0002 — Fail-closed admission with mandatory audited decisions

- Status: accepted
- Date: 2026-12-31

## Context
The project forbids admitting a workload when a security-gate check cannot
complete and mandates an auditable reason for every decision (AC1.4.3,
project.md Forbidden/Mandated, FR7.4, NFR3.7). Multiple admission replicas
serve concurrently, so a single contended global audit chain would add latency
inside the admission deadline.

## Decision
- `failurePolicy: Fail`, `timeoutSeconds: 10` (max 30), `replicas >= 2`, PDB
  `minAvailable: 1`, `maxUnavailable: 0`.
- One request deadline is strictly below `timeoutSeconds` (10% margin clamped
  to 100ms–2s); evaluation runs with `budget - auditReserve` and the mandatory
  audit append uses only the remaining time within the same deadline, so
  evaluation + audit + response never exceed the webhook timeout even for an
  unresponsive evaluator and slow audit store.
- Every allow and deny writes an immutable `AuditDecisionRecord` before the
  response; an audit write failure converts the decision to a deny with reason
  `AuditWriteFailed` and marks the replica unready.
- Audit persistence uses per-replica append-only hash-chain segments
  (`AuditDecisionRecord` CRs) plus leader-elected Ed25519-signed `AuditAnchor`
  objects sealing segment heads every 30s. The signing key is persisted in a
  Secret and its public key is published in a ConfigMap keyed by stable key id,
  so anchors remain verifiable across restarts and leader failover. Retention
  >= 90 days; JSON lines export.
- The serving certificate CA is published into the webhook registration's
  `clientConfig.caBundle` on issue and rotation; a missing or stale registration
  is reported as a terminal `WebhookCABundle=False` condition with a Warning
  Event while admission stays fail-closed.
- Evaluation is behind U1's `ports.DecisionEvaluator` port; the default wired
  evaluator denies everything (`DenyAllEvaluator`) until a concrete U5/U6
  adapter contract exists (see ADR-0003).

## Consequences
- Concurrent replicas need no global lock; verification reconstructs global
  ordering from anchors.
- A failed audit backend denies admission by design (availability traded for
  the fail-closed guarantee).
- The evaluator adapter remains an explicit open contract gap; admission is
  safe (deny-all) meanwhile.

## Alternatives rejected
- Fail-open webhook: forbidden by project rules.
- Global single hash-chain: contended across replicas and too slow for the
  P99 latency budget.
- Audit after responding: would allow unaudited decisions on crash.
