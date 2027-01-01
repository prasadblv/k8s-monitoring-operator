# ADR-0003 — Port/adapter boundary (no concrete adapters or cloud SDKs in core)

- Status: accepted
- Date: 2026-12-31

## Context
OperatorCore must not depend on concrete U5 SecurityPolicyEngine / U6
VulnerabilityGate implementations or cloud-provider SDKs (NFR8.4). No existing
contract defines a synchronous U1-to-U5/U6 evaluation call; that binding
contract is an open gap.

## Decision
- `internal/ports` defines U1-owned interfaces and value types:
  `DecisionEvaluator` (`Evaluate(ctx, EvaluationRequest) (EvaluationResult, error)`),
  `AuditStore`, `Clock`. `ports` imports only the standard library.
- Admission depends on `ports.DecisionEvaluator`; lifecycle depends on
  `ports.AuditStore` and a `DeletionExecutor` interface; success/upgrade hooks
  are interfaces (`Applier`, `PreservationChecker`, `SmokeChecker`).
- Until the evaluator binding is specified, `cmd/manager` wires
  `ports.DenyAllEvaluator` (fail-closed).
- An architecture test (`internal/architecture`) scans every production Go file
  and `go.mod` and fails on cloud SDKs, `github.com/grafana/`, concrete adapter
  packages (`/adapters/`), or a concrete `DecisionEvaluator` implementation in
  core.

## Consequences
- U5/U6 can be integrated later by providing an adapter without changing core
  packages or tests.
- Default admission denies all workloads until that adapter is wired; this is
  intentional and visible in metrics/audit records.

## Alternatives rejected
- Importing U5/U6 packages directly in admission: couples core to concrete
  adapters and blocks the architecture test.
- Allowing all when no evaluator is configured: violates fail-closed.
