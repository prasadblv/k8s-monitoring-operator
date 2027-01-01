# Team-Level Rules

> This team's affirmed practices and corrections. Loaded after `org.md` as
> strict-additive guidance.
> Populated by the practices-discovery affirmation gate. Edit at the gate,
> not directly.

## Way of Working

We use trunk-based development with short-lived feature branches merged to `master` by pull request. Each Bolt branch is squash-merged into `master` as one commit named by the Bolt slug, and pull requests require the CI checks to pass before merge. Long-lived feature or release branches are not used; releases are marked by tags on the trunk.

- **Integration branch**: master
- **Changes reach main**: by pull request

## Walking Skeleton

Yes — we build a thin end-to-end slice first. For the active scope, the first Unit is the smallest working integrated slice: it runs through all applicable per-unit stages, including Code Generation, before later Units begin, and is verified with the intent's recorded, human-authorized Construction Verification Command demonstrating the project's real end-to-end result (deploy the operator → tenant CR → monitoring stack ready → vulnerable image blocked with a recorded decision). It then requires the human skeleton checkpoint approval.

## Testing Posture

We treat tests as a first-class deliverable in every Bolt.

- **Methodology**: custom
- **Methodology evidence**: confirmed at the team interview — behavioral (BDD) scenarios are authored before implementation for user-facing and security-gate behaviour, while unit tests are written after implementation for each layer.
- **Ordering**: Write BDD scenarios before implementing user-facing and security-gate behaviour, and write unit tests after implementing each testable layer.
- **Coverage floor**: 80% line-coverage floor with CI execution before merge; coverage must not decrease on a PR. Measured with Go native coverage (`go test -covermode=atomic -coverprofile`, applied per module); generated code (`zz_generated.*`, generated CRD/RBAC/webhook manifests) is excluded from the denominator and lint; `go test -race` runs in CI for controller/concurrency code.
- **Test strategy**: the active `Comprehensive` Test Strategy governs test volume and types; the 80% floor is additive and is never weakened to make a step pass.
- **Operator test ladder**: Go table-driven unit tests (`t.Run` subtests, mocked Kubernetes clients); envtest controller/webhook integration tests (reconcile loops, finalizers, CRD schema/conversion, RBAC matrix, tenant isolation, admission negative paths); CRD/API contract tests (version conversion round-trip, OLM bundle/CSV validation, dashboard/CLI shared API, OTel collector compatibility); kind/k3d end-to-end tests covering the MVP exit criteria and the upgrade path from the previous minor CRD version; tenant-isolation security tests; performance/NFR tests (reconcile latency, admission webhook P99, ingestion throughput, soak) traced to the intent's success metrics.
- **Test practice**: co-located `*_test.go` files, table-driven cases with names describing the behaviour asserted; CR-spec builders/factories and golden manifests plus upgrade fixtures from the previous minor version; each test owns its data; no vacuous tests; every defect gets a reproducing regression test before its fix; flaky tests are tracked and quarantined or fixed within one sprint; JUnit XML and coverage reports are retained as CI artifacts.
- **CI quality gates**: PR gate (blocking) — unit + envtest integration green, linter clean, `go test -race`, coverage floor met and not decreased, `govulncheck`, security scans no Critical/High. Post-merge to `master` — integration + contract tests pass, performance baseline not regressed beyond 10%. Release readiness — e2e on Kind/staging including the MVP exit criteria and upgrade-path test, OLM bundle validation + scorecard, no open P0/P1 defects, air-gapped install verified.

## Guard Policy

<!-- Affirmed by the team. Mode: strict, relaxed, or off. Strict here holds for every intent, whatever one person asks in chat; relaxed or off here applies to every intent whose policy came from its scope, unless project.md or the person sets another; changing this line changes it. A section under the retired Change Control heading, written by an earlier release, is still read. -->

## Deployment

We run a single environment: merging to `master` deploys to the only environment (no separate staging/production gate). Every deployment is preceded by the CI quality gates and the supply-chain security gates below, and is verified with a post-deploy smoke check.

- **Supply-chain and security gates**: secret scanning, SAST, dependency (SCA) scanning, IaC/Kubernetes manifest scanning, container image scanning, SBOM generation (SPDX or CycloneDX, attached to the release image), image signing and provenance attestation, and a license compatibility gate (permissive allowlist; AGPL components such as Grafana kept separately deployed, never inside the operator binary). Critical/High findings block merge and release; exceptions live in code with justification, owner, and expiry date and auto-expire.
- **Air-gapped / offline support**: all scanner databases and feeds (vulnerability DBs, image registries, charts) support an offline mirror/OCI bundle that is refreshed on a schedule and imported across the air gap; image and dependency pinning supports hermetic builds (committed lockfiles, vendored/offline module proxy, no `latest` tags, images pinned by digest).
- **Image and runtime policy**: minimal/distroless base images, non-root, read-only root filesystem; privileged containers only in the separately scoped eBPF agent.
- **Dependency updates and response**: automated dependency updates (Renovate, self-hostable) on a weekly cadence with security updates immediate; `SECURITY.md` with a private disclosure channel and CVE patching targets; commits to `master` through pull requests so required checks (including security gates) can be enforced.

## Code Style

We commit our formatter and linter configuration at the repository root rather than leaving it implicit, and a linter failure blocks the PR. Polyglot toolchain, one toolchain per language surface:

- **Go (operator, CLI)**: `gofmt` + `goimports`; `golangci-lint` (including `gosec`, `govet`, `staticcheck`, `errcheck`, `ineffassign`, `unused`, `revive`, `gocritic`, `misspell`, `bodyclose`) with a committed config.
- **TypeScript (dashboard/UI)**: Prettier + ESLint (flat config, `@typescript-eslint`, `eslint-plugin-security`), `tsc --noEmit` strict.
- **Python (ML/RAG)**: `ruff format` + `ruff` (including bandit `S` rules) and `bandit`; type check with mypy/pyright.
- **Rust (eBPF tooling, where warranted)**: `rustfmt`, `clippy -D warnings`, `cargo-deny` (advisories, licenses, bans).
- **Kubernetes manifests / CRDs / Helm**: `yamllint`, `helm lint`, `kubeconform`, `kube-linter`.
- **Dockerfiles**: `hadolint`. **CI workflows**: `actionlint`. The same linter version and config runs in pre-commit (secret scan first, then formatter, then fast linters; `make setup` bootstraps onboarding) and in CI; CI is the source of truth. Security findings are part of the lint gate: Critical/High block merge, Medium warns; suppressions live in a checked-in file with justification and owner (no silent `// nolint`).
- **Repository layout (Go/Kubebuilder)**: API types in `api/v1alpha1/` (types, markers, conversion logic only); controllers in `internal/controller/`; OSS backend integrations, pluggable data/AI backends, the security-framework SPI, and CNI/CSI adapters in their own packages under `internal/`. The operator core depends on interfaces it defines and never imports a concrete adapter or cloud-provider SDK (port/adapter boundary).
- **Generated code**: controller-gen output (`zz_generated.*`, CRD YAML under `config/crd/bases`, generated RBAC and webhook manifests) is never hand-edited, is excluded from lint and coverage, and is regenerated with `make manifests generate`; CI fails on drift.
- **Go naming and API conventions**: standard Go conventions (MixedCaps, initialisms `HTTP`/`API`/`URL`/`ID`), exported error variables prefixed `Err`, package names one lowercase word, no stuttering; CRD kinds PascalCase, spec/status fields camelCase with matching JSON tags, domain-prefixed label/annotation keys, finalizers `<group>/finalizer`, `[]metav1.Condition` with PascalCase types and Event reasons; docs/ADRs under `docs/adr/NNNN-<title>.md`.
- **Error handling**: wrap returned errors with context using `%w` and match with `errors.Is` / `errors.As`; never discard an error silently; a reconciler or admission handler never panics. Transient failures are returned so the controller requeues with backoff; terminal/validation failures are recorded in `status.conditions` with a Kubernetes Event and not requeued; API errors are classified with `apierrors.IsNotFound` / `IsConflict` / `IsAlreadyExists`. The vulnerability admission gate fails closed when a check cannot complete.
- **Boundary validation and logging**: CRD inputs are validated at admission (`+kubebuilder:validation` markers and validating webhooks); controller code trusts validated values. Structured logging through `logr`, one log line per reconcile outcome; secrets, tokens, and credentials never appear in logs, events, conditions, or error strings.
- **Tests**: Go `*_test.go` files co-located beside the code they test; controller tests use envtest; table-driven cases; test names describe the behaviour asserted.

When the framework makes a code-style suggestion, agents read the project's linter config first; the suggestion only fires if the linter does not already cover it.
## Forbidden

<!-- Team-specific forbidden patterns -->

## Mandated

<!-- Team-specific mandates -->

## Corrections

<!-- Self-learning loop appends here. -->
