# Practices Discovery Questions

## Sources
- [memory:M1] org.md default Way of Working — trunk-based development, integration branch main, changes reach main by pull request
- [memory:M2] org.md default Walking Skeleton — enabled when the active scope declares skeleton: on
- [memory:M3] org.md default Testing Posture — test-after, 80% line-coverage floor, CI before merge
- [memory:M4] org.md default Deployment — deploy on merge to staging, production manual approval
- [memory:M5] org.md default Code Style — defer to project-level formatter/linter config
- [constraint-register] C-01 air-gapped, C-02 limited budget, C-04 compliance controls, C-10 AGPL separation, C-12 minimal attack surface
- [scope-document] Phase 1 MVP scope and must-have capabilities
- [intent-statement] Intent statement — Developer Experience and Security as primary focus

## Q1. [pipeline-deploy lead] How will changes land in the repository?
- A. Trunk-based development with short-lived feature branches merged to `main` by pull request (org default)
- B. Trunk-based development with direct push for small changes and pull requests for larger changes
- C. GitHub Flow-style feature branches merged by pull request
- D. GitFlow-style long-lived release branches
- X. Other (please specify)

[Answer]: A

## Q2. [pipeline-deploy lead] Which branch is the team's integration branch (where changes and AI-DLC records land)?
- A. `main` (org default; rename/create if the repository currently uses another name)
- B. `master` (the repository's current local branch)
- C. `develop`
- X. Other (please specify)

[Answer]: master

## Q3. [pipeline-deploy lead] Build a thin end-to-end slice first? A walking skeleton is a minimal version that runs the whole way through, built first to prove the pieces connect before the real features go in.
- A. Yes — build a thin end-to-end slice first (recommended for the enterprise scope)
- B. No — go straight to feature slices
- X. Other (please specify)

[Answer]: A

## Q4. [quality lead] What testing methodology should the team use?
- A. test-after (org default): implement each applicable layer, then write and run that layer's tests
- B. TDD: write failing tests before implementation
- C. BDD: write behavioral scenarios before implementation
- D. custom: mixed cadence (e.g., BDD scenarios before, unit tests after)
- X. Other (please specify)

[Answer]: D

## Q5. [quality lead] What testing coverage, tooling, and test levels should the team commit to?
- A. Enterprise default 80% line-coverage floor with CI execution before merge, plus an operator test ladder: Go table-driven unit tests, envtest controller/webhook integration tests, CRD/API contract tests, kind/k3d end-to-end tests, tenant-isolation security tests, and performance/NFR tests
- B. 80% floor + CI before merge; unit + envtest integration only in Phase 1, defer contract/e2e/security/perf tiers
- C. Lower floor (e.g., 70%) with the full test ladder
- D. Use the enterprise default only (80% floor, CI before merge, no extra test ladder)
- X. Other (please specify)

[Answer]: A

## Q6. [pipeline-deploy lead] What is the deployment approach for environments?
- A. Org default: deploy on merge to staging; production gated on separate manual approval; no continuous deployment
- B. Single environment: merge deploys to the only environment
- C. Trunk-based with automatic deployment to staging AND production on merge
- D. Org default plus an air-gapped offline release bundle (mirrored images, charts, vulnerability DBs) for disconnected clusters
- X. Other (please specify)

[Answer]: B

## Q7. [devsecops lead] Which supply-chain and security gates should block merges and releases?
- A. Full proposed gate set: secret scanning, SAST, dependency scanning, IaC/Kubernetes manifest scanning, container image scanning, SBOM generation, image signing/provenance, and license gate (AGPL components kept separate) — Critical/High block with time-boxed waivers; offline DB/mirror support for air-gapped environments
- B. Core gates only: secret scanning, dependency scanning, image scanning, SBOM
- C. Full gate set but Critical/High advisory only (non-blocking)
- D. No security gates in CI yet
- X. Other (please specify)

[Answer]: A

## Q8. [developer lead] What code-style and repository conventions should the team adopt?
- A. Polyglot toolchain configured at repo root: Go `gofmt` + `golangci-lint` (incl. `gosec`); TypeScript Prettier + ESLint; Python `ruff` + `bandit`; Rust `clippy` + `cargo-deny`; YAML/Helm `kubeconform` + `kube-linter`; `hadolint`; `actionlint` — linter failure blocks PR; Go/Kubebuilder layout (`api/v1alpha1`, controllers, adapter packages), generated code never hand-edited, boundary validation, `logr` logging, error wrapping, no panics, fail-closed admission gate
- B. Minimal Phase 1: Go `gofmt` + `golangci-lint` only; add polyglot tooling as those languages arrive
- C. Defer to per-project config files created during code generation
- X. Other (please specify)

[Answer]: A

## Q9. [devsecops lead] Are there any hard constraints the team wants recorded as ALWAYS/NEVER rules now?
- A. None yet — leave the rules list empty and capture rules as they are learned
- B. Affirm: ALWAYS record an auditable reason for every security-gate decision; NEVER admit a workload when a security-gate check cannot complete
- C. Affirm: ALWAYS keep AGPL-licensed components (e.g., Grafana) separately deployed; NEVER link AGPL code into the operator binary
- D. Affirm both B and C
- X. Other (please specify)

[Answer]: D

## Consolidated Summary Confirmation
- Changes land by trunk-based development with short-lived feature branches merged by pull request [Q1].
- Integration branch is `master` [Q2].
- A walking skeleton is built first — thin end-to-end slice to prove the pieces connect [Q3].
- Testing methodology is `custom`: BDD scenarios before implementation for user-facing/security-gate behaviour, and unit tests after implementation for each layer [Q4].
- Testing commitment: 80% line-coverage floor and CI execution before merge, plus the full operator test ladder (Go table-driven unit tests, envtest integration tests, CRD/API contract tests, kind/k3d e2e tests, tenant-isolation security tests, performance/NFR tests) [Q5].
- Deployment: single environment — merge deploys to the only environment [Q6].
- Supply-chain/security gates: full proposed gate set blocking Critical/High with time-boxed waivers and offline DB/mirror support for air-gapped environments; license gate keeps AGPL components separate [Q7].
- Code style: polyglot toolchain at repo root (Go gofmt+golangci-lint incl. gosec; TS Prettier+ESLint; Python ruff+bandit; Rust clippy+cargo-deny; YAML/Helm kubeconform+kube-linter; hadolint; actionlint), linter failure blocks PR; Kubebuilder layout, no hand-editing generated code, boundary validation, logr logging, error wrapping, no panics, fail-closed admission gate [Q8].
- Hard constraints recorded as ALWAYS/NEVER rules: ALWAYS record an auditable reason for every security-gate decision; NEVER admit a workload when a security-gate check cannot complete; ALWAYS keep AGPL-licensed components separately deployed; NEVER link AGPL code into the operator binary [Q9].

- Looks correct
- Request changes

[Answer]: Looks correct

Does this all look correct before I generate the artifact?
