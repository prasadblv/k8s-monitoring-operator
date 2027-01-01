**Collaborator:** aidlc-quality-agent

## Contribution

### AC format conformance (Q4 — confirmed Answer A; custom testing methodology)
The draft applies the agreed format correctly:
- User-facing and security-gate stories use Given/When/Then throughout: US1.1 (AC1.1.1–AC1.1.4), US1.2, US1.3 (AC1.3.2 distinguishes transient vs terminal failure handling), US1.4–US1.6, US2.1–US2.6, US3.1–US3.3, US3.6, US4.1–US4.7, US5.1–US5.4, US6.1–US6.7, US7.1–US7.7, US8.1, US8.3, US9.1–US9.7, US10.1–US10.4.
- Pipeline/infrastructure/CI stories use checklist-style criteria where appropriate: US3.4 (streaming adapters), US3.5 (batch backends), US5.5 (eBPF agent), US5.6 (intel feeds), US8.2 (offline CLI), US11.1–US11.3 (license gate, air-gapped bundle, extension interfaces). US5.5 and US5.6 ACs happen to be GWT, which is acceptable (stricter than required).
- No vacuous "assert True"-style criteria found; every AC states an observable, automatable outcome (conditions, Events, RBAC denials, audit records, smoke checks, version-skew detection, fail-closed denials with reasons, tamper rejection, WCAG checks).
- One AC to tighten: US2.6.3 is a scope-exclusion statement ("advanced FinOps dashboards are out of scope...") rather than a testable behaviour. Recommend rewording as a concrete pass/fail criterion or moving it to out-of-scope documentation.

### Testability
- All ACs name a concrete pass/fail outcome. Strong examples: AC1.3.2 (requeue-with-backoff vs record-and-stop), AC4.6.2 (RBAC matrix CI gate — adding a resource/verb without updating the matrix fails CI), AC6.5.1 (fail-closed denial with auditable reason when a check cannot complete), AC10.2.2 (tamper attempt rejected and violation recorded), AC10.4.3 (secret-leak tests across logs/events/conditions/errors), AC11.1.2 (AGPL-in-binary check fails the build).
- INVEST test notes map to the team's affirmed test ladder: envtest controller/webhook tests, CRD/API contract tests, kind/k3d end-to-end tests (upgrade path from previous minor), tenant-isolation security tests, performance/NFR tests, Playwright usability/accessibility tests.
- Coverage floor (80% line coverage, `go test -race`, no decrease per PR) is a CI-gate concern owned by NFR8.1/build-and-test; it does not need per-story ACs but should not be weakened (NFR8.1 is not currently traced to any story — see traceability below).

### Security-gate BDD coverage
- US4.x isolation (US4.1, US4.2, US4.3, US4.5): all GWT. **US4.5 tenant-isolation test suite is present** via AC4.5.3 — the CI tenant-isolation security test suite exercises every query path and fails if any cross-tenant access succeeds.
- US5.x policies (US5.1–US5.4): all GWT — admission deny naming policy/reason (AC5.1.2), fail-closed plugin behaviour (AC5.2.3), secure-by-default deny (AC5.3.1), immutable audit records (AC5.4.1–AC5.4.2).
- US6.x fail-closed gate (US6.1, US6.4–US6.7): all GWT — deny-when-check-incomplete (AC6.5.1), waiver expiry (AC6.6.2), emergency bypass only via explicit policy (AC6.6.3). Consistent with project.md Forbidden rule "NEVER admit a workload when a security-gate check cannot complete", with the explicit-policy exception covered by AC6.5.2.
- US10.x compliance/audit (US10.1–US10.4): all GWT — immutable tamper-evident trail (AC10.2.1–AC10.2.2), ≥90-day retention enforcement (AC10.2.3), no secret leakage (AC10.4.3).

### Traceability
- Requirement coverage: every FR sub-requirement FR1.1–FR16.4 is traced to at least one story via the per-story "Traces to:" fields; no requirement lacks story coverage. NFRs are cited on stories where a story carries them (e.g., NFR3.1 on US6.4/US6.5; NFR3.2 on US1.1/US4.5/US4.6/US5.5; NFR7.1 on US7.5/US7.6; NFR12.1–NFR12.3 on US1.4).
- **Defect: `traceability.json` is not populated.** All 142 upstream IDs (FR1.1–FR16.4, NFR1.1–NFR12.3) appear with `"status": "GAP"` and no `target`. Per Q6 and the stage `traceability` sensor, each row must carry `OK` with one or more existing `USx.y` targets, or `Deferred` with a named downstream stage (e.g., `nfr-requirements`, `build-and-test`). The engine will refuse approval until this evidence is complete. Lead should run `aidlc engine sensor-traceability --stage user-stories --write-upstream` and verify every `OK` target exists in `stories.md`.
- NFRs with no story trace (NFR4.1, NFR4.2, NFR5.1, NFR5.3, NFR6.1–NFR6.4, NFR6.7, NFR7.3, NFR7.4, NFR8.1–NFR8.6, NFR9.4, NFR10.2, NFR11.2–NFR11.5) should be `Deferred` to named downstream stages rather than left as GAP.

### Suggested story → requirement targets for traceability.json (from "Traces to:" fields)
US1.1: FR1.1, FR1.2, FR7.5, NFR3.2, NFR6.5, NFR6.6 · US1.2: FR1.5 · US1.3: FR1.3, FR1.4, NFR2.4, NFR7.4 · US1.4: FR2.1, FR2.2, FR2.4, NFR12.1, NFR12.2, NFR12.3 · US1.5: FR1.7 · US1.6: FR1.6, NFR6.4 · US2.1: FR3.1, NFR6.7 · US2.2: FR3.2 · US2.3: FR3.3, FR3.5 · US2.4: FR3.4 · US2.5: FR3.6 · US2.6: FR3.7, NFR10.3 · US3.1: FR4.1, FR4.7, NFR6.4 · US3.2: FR4.2 · US3.3: FR4.3 · US3.4: FR4.4 · US3.5: FR4.5 · US3.6: FR4.6, NFR5.2 · US4.1: FR5.1 · US4.2: FR5.2 · US4.3: FR5.3 · US4.4: FR5.4 · US4.5: FR5.5, NFR3.2 · US4.6: FR6.1, FR6.4, NFR3.2 · US4.7: FR6.2, FR6.3 · US5.1: FR7.1 · US5.2: FR7.2, FR16.3 · US5.3: FR7.3, NFR3.5 · US5.4: FR7.4, NFR3.7 · US5.5: FR7.6, NFR3.2 · US5.6: FR7.7, NFR3.6, NFR6.6 · US6.1: FR8.1 · US6.2: FR8.2, FR8.3 · US6.3: FR8.4 · US6.4: FR8.5, NFR3.1 · US6.5: FR8.6, NFR3.1 · US6.6: FR8.7, FR8.8, NFR3.7 · US6.7: FR8.9, NFR3.7 · US7.1: FR9.1, FR9.2 · US7.2: FR10.1, NFR7.2 · US7.3: FR10.2 · US7.4: FR10.3 · US7.5: FR10.4, NFR7.1 · US7.6: FR10.5, NFR7.1 · US7.7: FR10.6, FR12.3, NFR11.1 · US8.1: FR11.1 · US8.2: FR11.2 · US8.3: FR11.3 · US9.1: FR12.1, FR12.2, NFR2.3, NFR11.5 · US9.2: FR12.3, NFR11.1 · US9.3: FR12.4, FR12.5, NFR11.2, NFR11.3, NFR11.4 · US9.4: FR13.1, FR13.2 · US9.5: FR13.3, FR13.4, NFR6.2, NFR2.3 · US9.6: FR14.1, FR14.2, NFR5.1 · US9.7: FR14.3, NFR11.2 · US10.1: FR15.1, NFR9.1 · US10.2: FR15.2, NFR4.3, NFR9.2 · US10.3: FR15.3, NFR9.3, NFR9.4 · US10.4: FR15.4, FR15.5, NFR3.3, NFR3.4 · US11.1: FR16.1, NFR10.1 · US11.2: FR16.2, NFR6.6, NFR3.5 · US11.3: FR16.3, FR16.4

### Integration note
No story edits required from this contribution except the US2.6.3 rewording. All other findings are traceability-matrix corrections the lead can apply directly.

## Positions
- AGREE: AC format conforms to Q4 — Given/When/Then for user-facing and security-gate stories, checklist-style for pipeline/infra/CI stories; no vacuous criteria.
- AGREE: Every FR sub-requirement (FR1.1–FR16.4) is traced to at least one story; no requirement lacks coverage.
- AGREE: Security-gate stories (US4.x isolation, US5.x policies, US6.x fail-closed gate, US10.x audit/compliance) use BDD criteria; US4.5 tenant-isolation test suite present via AC4.5.3.
- OBJECT: traceability.json has all 142 upstream IDs as GAP with no target — must be populated with OK targets naming existing USx.y IDs or Deferred with named downstream stages before the gate opens.
- OBJECT: US2.6.3 is a scope-exclusion statement, not a testable acceptance criterion — reword as pass/fail or move to out-of-scope notes.
