# Practices Discovery Evidence

## Project Type

Greenfield (`Project Type: Greenfield` in `aidlc-state.md`), active scope
`enterprise` (depth: Comprehensive, Test Strategy: Comprehensive, Walking
Skeleton: on).

## What Each Participant Inspected and Inferred

### Lead draft (aidlc-pipeline-deploy-agent)
- Inspected `aidlc/spaces/default/memory/org.md` (five matching sections as
  suggested defaults: Way of Working, Walking Skeleton, Testing Posture,
  Deployment, Code Style), `aidlc/spaces/default/memory/team.md` (empty
  template — no affirmed baseline), `aidlc-state.md`, `intent-statement.md`,
  `scope-document.md`, the enterprise scope definition (`skeleton: on`), and
  the practices-discovery stage definition.
- Inferred a first draft using the org.md defaults: trunk-based development
  with base/target `main` and squash-merge, walking skeleton on, test-after
  posture with 80% coverage floor, deploy-on-merge-to-staging with manual
  production approval, and defer-to-project-config code style; no hard
  constraints (`None.` in `discovered-rules.md`).

### aidlc-quality-agent (blind support review)
- Reviewed the lead draft against org.md, the enterprise scope, and the
  ideation artifacts.
- Objected that `## Testing Posture` omitted an operator-specific test-type
  ladder and coverage tooling details (coverage provider, per-module floor,
  generated-code exclusion, race detector, test framework, flake policy,
  audit-trail artifacts) and that the interview did not ask about mixed
  cadence (`custom`), test framework, e2e runner ownership, contract-test
  scope, security-test ownership, or NFR cadence. Proposed the test ladder and
  CI gates reflected in the final artifact.

### aidlc-developer-agent (blind support review)
- Reviewed the lead draft from a developer lens for a greenfield Go Kubernetes
  operator project.
- Objected that `## Code Style`'s "defer to project config" was circular with
  no config yet, that layer boundaries / Kubebuilder layout / generated-code
  policy were absent, that error handling had no convention (transient vs.
  terminal reconcile errors, no panics, admission-gate failure mode), and that
  the release/patch model for previous-minor CRD support and OSS contributor
  conventions were unasked.
- Noted `operator-prd.md` at the workspace root conflicts with the intent
  statement / scope document: its "Use OpenShift Operator SDK" and "Use ELK
  stack for logging and monitoring" lines are superseded by the scope
  document's open operator-sdk and Grafana/Prometheus/Loki/Tempo stack. Both
  agree the implementation language is Go. `operator-prd.md` is NOT
  authoritative; the scope document wins.

### aidlc-devsecops-agent (blind support review)
- Reviewed the lead draft from a DevSecOps lens; noted the intent commits to
  security as a primary focus and to constraint-register items C-01 (air-
  gapped/offline), C-02 (OSS-first, limited budget), C-04 (SBOM/signing/audit/
  RBAC/compliance), C-10 (AGPL separation), and C-12 (signed images, SBOM,
  minimal attack surface).
- Objected that no security controls were recorded anywhere and that the
  interview omitted security-tooling questions. Proposed the polyglot
  lint/static-analysis table (including `gosec`, `bandit`, `eslint-plugin-
  security`, `cargo-deny`, `kubeconform`, `kube-linter`, `hadolint`,
  `actionlint`), the supply-chain gate table (secret/SAST/dependency/IaC/
  image/license scanning, SBOM, signing/provenance, offline mirroring), and
  candidate `ALWAYS`/`NEVER` rules.

## Interview Decisions

- **Q1 — Way of Working**: trunk-based development with short-lived feature
  branches merged to the integration branch by pull request.
- **Q2 — Integration branch**: `master` (the repository's current local
  branch).
- **Q3 — Walking Skeleton**: yes — build a thin end-to-end slice first.
- **Q4 — Testing methodology**: `custom` — BDD scenarios before implementation
  for user-facing/security-gate behaviour, unit tests after implementation for
  each layer.
- **Q5 — Coverage/tooling/test levels**: enterprise default 80% line-coverage
  floor with CI execution before merge, plus the full operator test ladder
  (Go table-driven unit tests, envtest controller/webhook integration tests,
  CRD/API contract tests, kind/k3d end-to-end tests, tenant-isolation security
  tests, performance/NFR tests).
- **Q6 — Deployment**: single environment — merge deploys to the only
  environment.
- **Q7 — Supply-chain/security gates**: full gate set — secret scanning, SAST,
  dependency scanning, IaC/Kubernetes manifest scanning, container image
  scanning, SBOM generation, image signing/provenance, license gate (AGPL
  components kept separate) — Critical/High block with time-boxed waivers;
  offline DB/mirror support for air-gapped environments.
- **Q8 — Code style/conventions**: polyglot toolchain configured at repo root
  (Go `gofmt` + `golangci-lint` incl. `gosec`; TypeScript Prettier + ESLint;
  Python `ruff` + `bandit`; Rust `clippy` + `cargo-deny`; YAML/Helm
  `kubeconform` + `kube-linter`; `hadolint`; `actionlint`), linter failure
  blocks PR; Go/Kubebuilder layout (`api/v1alpha1`, controllers, adapter
  packages), generated code never hand-edited, boundary validation, `logr`
  logging, error wrapping, no panics, fail-closed admission gate.
- **Q9 — Hard constraints**: affirm both sets —
  ALWAYS record an auditable reason for every security-gate decision;
  NEVER admit a workload when a security-gate check cannot complete;
  ALWAYS keep AGPL-licensed components (e.g., Grafana) separately deployed;
  NEVER link AGPL code into the operator binary.

## Unresolved Uncertainty

- **Tooling specifics left at safe defaults**: exact `.golangci.yml` enabler
  set and whether `gofumpt` replaces `gofmt`; exact test framework choice
  (stdlib `testing` + testify vs. Ginkgo/Gomega for integration suites);
  per-module vs. repo-wide coverage floor wording (recorded as per-module);
  ADR directory path; SBOM format choice (SPDX vs. CycloneDX) and signing key
  custody (offline keys vs. self-hosted Sigstore) for air-gapped deployments.
  These were not settled in the interview and use the proposed defaults above
  until the team refines them in later stages.
- **Contributor/OSS conventions**: DCO vs. CLA, commit-message convention
  (e.g., Conventional Commits), required approval count — not asked; nothing
  recorded, defaults to the project's normal PR review practice until
  affirmed.
- **CRD previous-minor support/patch model**: the upgrade path is tested, but
  the long-term support window and patch-release model for prior minor CRD
  versions were not explicitly settled (trunk with release tags is the
  working default).
- **Auto-merge to the single environment**: Q6 says merge deploys to the only
  environment; whether the deploy is automatic on merge or manually triggered
  is not distinguished beyond "merge deploys".
- **`operator-prd.md` conflict**: the workspace-root PRD's "OpenShift Operator
  SDK" and "ELK stack" lines conflict with the scope document and are treated
  as superseded; if the team later disagrees, the scope document (intent
  statement) remains authoritative unless revised through its own stage.
- **No repository/CI/test configuration exists yet** (greenfield — the
  workspace holds only `.aidlc/`, `aidlc/`, and `operator-prd.md`), so every
  tooling entry above is a team-confirmed proposal, not a scan of existing
  configuration. The intent's success metrics (99.9% SLA, MTTD/MTTR, OTel
  coverage, throughput/latency) remain the NFR targets future test and
  performance-validation stages must verify.
