**Collaborator:** aidlc-developer-agent

## Contribution

Developer-lens review of the lead draft (`team-practices.md`, `discovered-rules.md`, `evidence.md`, `practices-discovery-timestamp.md`) for a greenfield Go Kubernetes operator project (scope `enterprise`, Developer Experience and Security as the two stated focus areas).

### What holds up

- The `## Code Style` addendum ("When the framework makes a code-style suggestion, agents read the project's linter config first; the suggestion only fires if the linter does not already cover it") is correct in principle and should be carried into the final section unchanged.
- `discovered-rules.md` carrying `None.` under both `## Mandated` and `## Forbidden` is right for a greenfield project with no human-stated hard constraints yet; do not invent rules the team has not stated.
- The `evidence.md` unresolved list already names three developer-relevant gaps (mono- vs multi-repo, Go error wrapping / no panics in controllers, module layout). The contribution below supplies concrete proposals so those become interview questions with a default to accept or reject rather than open-ended asks.

### Gaps a developer convention must close before Code Generation

1. **`## Code Style` is circular for a greenfield workspace.** It says "we defer to project-level configuration, configured at the repo root" — but no repo-root formatter/linter config exists yet (the workspace holds only `.aidlc/`, `aidlc/`, and `operator-prd.md`; no `go.mod`, no `.golangci.yml`, no `.prettierrc`). Deferring to a config nobody has written means the first Code Generation turn picks tooling ad hoc. The section needs concrete bootstrap defaults for the primary language (Go, Open Operator SDK) plus a rule that non-Go components fix their language and formatter/linter when their stack is chosen.
2. **Layer boundaries and file organization are absent from all four artifacts.** The scope (`scope-document.md`) requires pluggable data/AI backends, an extensible security framework SPI, adapter-based CNI/CSI integrations, OSS components kept separate from the operator, and an on-prem/air-gapped-first, cloud-agnostic posture. That is a port/adapter architecture — the operator core depends on interfaces, and concrete backends adapters live in their own packages and are never imported by the core. The draft names none of this, and `## Code Style` is the only place it can live without breaking the five-section `memory/team.md` shape (do not add a sixth heading; the promotion tool replaces only the five matching sections).
3. **Error handling has no convention.** It appears only as a trailing question in `evidence.md`. For a Kubernetes operator the error semantics are project-defining: transient error → return it so controller-runtime requeues with backoff; terminal/validation error → record `status.conditions` + Kubernetes Event and stop requeuing; `panic` never exits a reconciler; and the vulnerability admission gate's failure mode (fail-closed vs fail-open when the scanner or its storage is unreachable) is a security-relevant judgment the human must make explicitly (the devsecops collaborator is likely to raise the same boundary; two independent raises mean it is a genuine question).
4. **`Way of Working`'s "long-lived release branches are not used" is unexamined against the CRD upgrade requirement.** `scope-document.md` requires "Operator upgrade path is tested (upgrade from previous minor CRD version)" and "seamlessly upgradable". Trunk-based with release tags can work, but the interview should settle whether a previous-minor CRD version must be kept supportable/patchable, and if so whether a release branch per minor is cut or patches land on `main` and are tagged.
5. **OSS contributor conventions are unasked.** The scope is `OSS-first, limited community budget, community-driven cadence`, so external fork-and-PR contributors are expected. Commit/PR hygiene (Conventional Commits or similar for changelog/release automation, DCO sign-off vs CLA, required review count) belongs in the Way of Working question set. None of it appears in the draft.
6. **Evidence source list omits `operator-prd.md` at the workspace root.** That file is the human-authored source of the project description and states "Use OpenShift Operator SDK for deployment" and "Use ELK stack for logging and monitoring", which conflict with the intent statement / scope document ("open operator-sdk", "Grafana, Prometheus, Loki, Tempo/Mimir"). Both agree the implementation language is Go, so Code Style is unaffected, but `evidence.md` should record the file as inspected and mark those two lines superseded by the scope document so a later stage does not resurrect ELK or OpenShift-only SDK.

### Proposed replacement body for the `Code Style` section (sub-bullets of the existing section; ready to fold in)

```markdown
We commit our formatter and linter configuration in the repository rather than leaving it implicit, and these defaults bootstrap it:

- **Formatter**: Go — `gofmt` with `goimports` import grouping, invoked via `make fmt`; committed at the Go module root. Non-Go components (dashboard, CLI, AI/RAG) adopt the language-default formatter of their chosen stack (e.g. `prettier` for TypeScript, `ruff format` for Python) when that stack is fixed.
- **Linter**: Go — `golangci-lint` with a committed `.golangci.yml`, plus `go vet`, run in CI before merge; failures block the merge.
- **Go naming**: standard Go conventions (MixedCaps, initialisms `HTTP`, `API`, `URL`, `ID`); exported error variables prefixed `Err`; package names one lowercase word; no stuttering (`monitoring.Stack`, not `monitoring.MonitoringStack`).
- **Kubernetes API naming**: CRD kinds in PascalCase, spec/status fields camelCase with matching JSON tags; the CRD API group under a domain the project controls; label and annotation keys domain-prefixed; finalizers named `<group>/finalizer`; status conditions as `[]metav1.Condition` with PascalCase types (`Ready`, `Available`) and PascalCase Event reasons.
- **Operator repository layout**: kubebuilder-style Go module — API types in `api/<version>/` (e.g. `api/v1alpha1`) containing only types, markers, and conversion logic; controllers in `internal/controller/`; OSS backend integrations, pluggable data/AI backends, the security-framework SPI, and CNI/CSI adapters in their own packages under `internal/`. The operator core depends on interfaces defined by the core and never imports a concrete adapter or a cloud-provider SDK.
- **Generated code**: controller-gen output (`zz_generated.*`, CRD YAML under `config/crd/bases`, generated RBAC and webhook manifests) is never hand-edited, is excluded from lint and coverage, and is regenerated with `make manifests generate`; CI fails on drift.
- **Tests**: Go `*_test.go` files co-located beside the code they test; controller tests use envtest; table-driven cases; test names describe the behaviour asserted.
- **Error handling**: Go errors are wrapped with context using `%w` (`fmt.Errorf("reconcile %s: %w", req.NamespacedName, err)`) and matched with `errors.Is` / `errors.As`; errors are never discarded silently, and a reconciler or admission handler never panics. Transient failures are returned so the controller requeues with backoff; terminal or validation failures are recorded in `status.conditions` with a Kubernetes Event and are not requeued. API errors are classified with `apierrors.IsNotFound` / `IsConflict` / `IsAlreadyExists` before being treated as failures.
- **Boundary validation**: CRD inputs are validated at admission (`+kubebuilder:validation` markers and validating webhooks); controller code trusts the validated values and does not re-validate.
- **Logging**: controller-runtime `logr` structured logging; one log line per reconcile outcome; secrets, tokens, and credentials never appear in logs, events, conditions, or returned error strings.
- **Project docs**: architecture decision records live in `docs/adr/NNNN-<title>.md`; the project README and per-component READMEs stay current with the layout above.
```

Items deliberately left as proposals for the human to accept, alter, or reject: the exact linter-enabler set in `.golangci.yml`, the ADR directory path, and whether `gofumpt` replaces `gofmt`.

### Interview questions the lead should ask (plain language, before wording them in the person's words)

- **Language and repo shape**: "The operator itself is Go. What language and stack will the dashboard, the CLI, and the AI/RAG components use? One repository for all of them, or a repository per component?" — the draft's mono- vs multi-repo question is right; adding the stack question is needed because formatter/linter choices are per-language and cannot be affirmed while the stack is unknown.
- **Go conventions baseline**: "For the Go operator we propose: `gofmt` + `golangci-lint` with a committed config and `go vet` blocking merge; kubebuilder layout with CRD types in `api/v1alpha1`, controllers in `internal/controller/`, pluggable backends and the security SPI behind interfaces in their own `internal/` packages; generated files never hand-edited; Go error wrapping with `%w`; no panics in controllers; conditions + Events for terminal failures. Accept, or change any item?" — present this as a single accept-or-adjust block so the team is not answering ten separate craft questions.
- **Security gate failure mode**: "When the vulnerability gate cannot obtain an answer — the scanner is unreachable, the vulnerability store is down — should the admission webhook block the deployment (fail closed) or allow it and flag it (fail open)?" This is a judgment call, not a developer convention; it should be the human's explicit ruling and, if affirmed, recorded as a `NEVER`/`ALWAYS` rule.
- **CRD release and support model**: "When you cut a new minor version of the operator's CRDs, how long must the previous minor still be supported and patchable — and does that need a release branch per minor, or do patches land on `main` and get tagged?"
- **Contributor rules for an OSS project**: "Do we require commit sign-off (DCO) or a CLA? Do we require a commit-message convention that drives the changelog and versioning (e.g. Conventional Commits)? How many approvals before merge?"
- **Hard constraints**: "Does the team want any of the following written down as a rule agents must never break — errors always wrapped, no panics in controllers or admission handlers, generated files never hand-edited, no cloud-provider SDK imported by the operator core, vulnerability gate fails closed?" Record only what the human affirms in `discovered-rules.md`.

### Candidate hard constraints (only if the human affirms them — do not pre-fill `discovered-rules.md`)

If the human answers yes to the hard-constraints question, these are the propositions to capture, in `ALWAYS ...` / `NEVER ...` form:

- `ALWAYS wrap returned errors with context using %w and match them with errors.Is / errors.As`
- `NEVER panic inside a reconciler or admission handler`
- `NEVER hand-edit controller-gen generated files (zz_generated.*, CRD YAML, generated RBAC)`
- `NEVER import a concrete backend adapter or cloud-provider SDK from the operator core`
- `ALWAYS fail closed in the vulnerability admission gate when a decision cannot be obtained` (contingent on the fail-closed ruling)

### Timestamp artifact

`practices-discovery-timestamp.md` already carries the required `Discovered: <ISO-8601> at commit <hash>` line; no developer-side change needed.

## Positions

- AGREE: Trunk-based development with `main` as integration branch and pull requests is a sound baseline for a small community OSS team and faithfully uses the `org.md` default — a greenfield project has no history that argues for anything heavier.
- AGREE: `discovered-rules.md` holding `None.` under both `## Mandated` and `## Forbidden` is the correct greenfield state; rules must come from the human, not from the agent's defaults.
- AGREE: The `## Code Style` closing note that agents read the project linter config before any framework style suggestion is right and should survive integration verbatim.
- OBJECT: `## Code Style`'s "defer to project-level configurations at the repo root" is circular in a greenfield workspace with no such config — it needs concrete Go bootstrap defaults committed at the module root plus a rule for the non-Go components' tooling once their stack is chosen.
- OBJECT: No layer boundaries, repository layout, or generated-code policy appear anywhere in the draft, though the scope's pluggable backends, security SPI, and adapter-based CNI/CSI integrations require an explicit port/adapter boundary and a no-hand-edit rule for controller-gen output.
- OBJECT: Error handling has no convention in the draft (only a trailing question in `evidence.md`) — the transient-vs-terminal reconcile error split, no-panic rule, and the admission gate's fail-closed decision must be explicit interview items.
- OBJECT: `Way of Working`'s blanket "long-lived release branches are not used" is unexamined against the scope's "upgrade from previous minor CRD version" requirement — the interview must settle the previous-minor support and patch-release model.
- OBJECT: `evidence.md`'s "Sources Inspected" omits `operator-prd.md` in the workspace root, whose "OpenShift Operator SDK" and "ELK stack" lines conflict with the scope document and should be recorded as superseded.
