**Collaborator:** aidlc-devsecops-agent

## Contribution

### Assessment of the lead draft

The lead draft covers the five `memory/team.md` sections with org.md defaults. From a DevSecOps perspective its gaps are not wrong statements — they are **omissions**:

1. **No security controls are recorded anywhere.** `## Code Style` stops at formatter + linter; `## Deployment` stops at staging-on-merge and manual production approval; `discovered-rules.md` is `None.` in both headings. There is no mention of SAST, secret scanning, dependency/SCA scanning, container image scanning, IaC/manifest scanning, DAST/fuzzing, SBOM generation, artifact signing/provenance, or license gating.
2. This is material for this intent specifically: Security is one of two primary focus areas (`intent-statement`), and the Constraint Register already commits the project to **C-04** (SBOM/signing, audit logging, RBAC, compliance controls), **C-10** (license compatibility gate in CI; Apache-2.0 operator vs. AGPLv3 Grafana kept in separate services), **C-12** (signed images, SBOM enforcement, minimal attack surface), **C-01** (air-gapped/offline: no cloud-only scanner/Sigstore assumptions), and **C-02** (OSS-first with limited budget: Trivy/Grype/Syft-class tooling).
3. `evidence.md` → "Unresolved Uncertainty (to put to the team interview)" has **no security-tooling questions** (thresholds, CI platform, air-gapped vulnerability feeds, signing scheme, license allowlist, waiver process). Those must be added.

The stage schema fixes the five sections, so the integrable home for these practices is:
- `## Code Style` → formatter/linter per language, **plus** security linters (static analysis as part of the lint gate) and pre-commit hooks;
- `## Deployment` → pipeline **security gates** (commit/PR/build/release/deploy), supply-chain controls, signing/provenance, patch/update cadence;
- `## Testing Posture` → one cross-ref bullet only (security tests: RBAC/least-privilege assertions, admission-webhook fuzzing, tenant-isolation tests) — detail belongs to quality-agent;
- `discovered-rules.md` → only what the human affirms at the interview as ALWAYS/NEVER (candidate lines below are **not** affirmed rules).

### Proposed lint / format / static-analysis rules (for `## Code Style`)

Per-language baseline (the project is polyglot per C-06: Go operator/CLI, TypeScript UI, Python ML/RAG, Rust eBPF tooling, plus K8s YAML/Helm/Kustomize):

| Surface | Formatter | Linter / static analysis (run in CI; failure blocks PR) |
|---|---|---|
| Go (operator, CLI) | `gofmt` + `goimports` (optionally `gofumpt`) | `golangci-lint` with `govet`, `staticcheck`, `errcheck`, `ineffassign`, `unused`, `revive`, `gocritic`, `misspell`, **`gosec`**, `bodyclose` |
| TypeScript (dashboard/UI) | Prettier | ESLint flat config + `@typescript-eslint` + `eslint-plugin-security`; `tsc --noEmit` strict |
| Python (ML/RAG) | `ruff format` (or Black) | `ruff` (E, F, I, B, UP, **S** bandit rules) + `bandit`; type check (mypy/pyright) |
| Rust (eBPF tooling, where warranted) | `rustfmt` | `clippy -D warnings`; `cargo-deny` (advisories, licenses, bans) |
| Kubernetes manifests / CRDs / Helm | — | `yamllint`, `helm lint`, `kubeconform` (schema), `kube-linter` or `trivy config` / `checkov`; OPA/Kyverno policy tests where policies ship in-repo |
| Dockerfiles | — | `hadolint` |
| CI workflows | — | `actionlint` (if GitHub Actions) / equivalent linter for chosen CI |

Rules that should accompany the table:
- **Local/CI parity**: the same linter version and config (`make lint` / pinned tool versions) runs in pre-commit and CI; CI is the source of truth.
- **Security findings are part of the lint gate**: Critical/High from `gosec`, `bandit`, `eslint-plugin-security`, and IaC scans block merge; Medium warns. Suppressions live in a checked-in file with justification + owner + expiry (no silent `// nolint` without reason; inline `// #nosec` requires a comment).
- **Pre-commit hooks mandatory on developer machines** (lefthook/pre-commit framework): secret scan first, then formatter, then fast linters. Provide a `make setup`/bootstrap command so onboarding is one step (developer-experience focus).
- **Generated code is excluded explicitly** (controller-gen deep-copy, CRD generated YAML) via linter exclude lists, not disabled rules.

### Proposed SAST / secret / dependency / container / IaC scanning and supply-chain controls (for `## Deployment` security gates)

Use OSS-first, air-gap-capable tooling (C-01, C-02); prefer tools the product itself builds on (Trivy/Grype/Syft, cosign) so the project dogfoods its own vulnerability-gating stack.

| Pipeline point | Control | Tool (OSS default) | Gate |
|---|---|---|---|
| Commit (pre-commit) | Secret detection | `gitleaks` pre-commit hook | Block commit locally |
| PR | Secret scan (backup), SAST, lint/static analysis | `gitleaks` in CI, `gosec` + `semgrep` (Go/TS/Python/Rust rulesets) | Block merge on Critical/High; warn Medium |
| PR | Dependency vulnerability scan (SCA) | `govulncheck`, `pip-audit`/`osv-scanner`, `npm audit`/`pnpm audit`, `cargo audit` | Block on Critical/High with known exploit; time-boxed waiver otherwise |
| PR / build | IaC & manifest scan | `trivy config` or `checkov`, `kube-linter`, `conftest` policy tests | Fail on High |
| PR / release | License compatibility gate (C-10) | `go-licenses`, `trivy fs --scanners license` / `reuse`-style check | Allowlist (Apache-2.0, MIT, BSD, ISC, MPL-2.0 …); deny AGPL/GPL inside operator binaries; AGPL only as separately deployed services |
| Build (image push) | Container image scan | `trivy image` or `grype` on every built image | Block release on Critical; rebuild weekly for newly disclosed CVEs |
| Build / release | SBOM generation (C-04/C-12) | `syft` / `trivy sbom` in **SPDX or CycloneDX** attached as OCI attestation and release asset | Required for every release image |
| Release | Image signing + provenance (C-12) | `cosign sign` (key-based offline or self-hosted Sigstore for air-gapped; KMS-backed key), SLSA provenance attestation where CI supports it; images pinned **by digest** | Unsigned images never released; admission verification in clusters |
| Staging deploy | DAST on user-facing surface | OWASP ZAP baseline against the dashboard/API in staging | Block promotion on High; note: a K8s operator has little classic web surface — the equivalent dynamic checks are **fuzz tests for admission webhooks and CRD parsers** (`go test -fuzz`, envtest e2e), which belong in the testing posture |
| Post-deploy / ongoing | Continuous image + dependency rescan, offline vulnerability feed refresh for air-gapped deployments | Trivy/Grype DB mirror or offline OCI bundle, refreshed on a schedule and imported across the air gap | Alert + auto-issue on new Critical |

Additional supply-chain controls to record:
- **Pinning and lockfiles**: commit `go.sum` + vendor or offline Go module proxy for hermetic air-gapped builds (C-01); commit `package-lock.json`/`pnpm-lock.yaml`, `uv.lock`/`requirements.txt` with hashes, `Cargo.lock`. No `latest` tags; base images pinned by digest; base image policy = minimal/distroless, non-root, read-only root filesystem (C-12).
- **Automated dependency updates**: Renovate (self-hostable, air-gap-friendly) or Dependabot — weekly cadence; grouped minor/patch PRs; security updates immediate. Pin GitHub Actions/CI by commit SHA (or use self-hosted runners for air-gapped CI).
- **Hermetic, least-privilege CI**: builds perform no unverified network fetches; CI uses short-lived/OIDC credentials (no long-lived tokens stored); scan jobs run with read-only permissions.
- **Secrets management**: never hardcode secrets; Kubernetes Secrets with encryption at rest + an external-secrets mechanism (SOPS/SealedSecrets/Vault/KMS integration — C-04) usable air-gapped; if a secret is committed: revoke, rotate, then purge history.
- **Waiver/exception process**: exceptions live in code (config files), carry justification + owner + expiry date, need security-owner approval, and auto-expire. Scans/floors are **never weakened to make a check pass**.
- **Vulnerability response**: `SECURITY.md` with private disclosure channel; patching target (e.g., Critical/exploitable within days, High within 30 days); reuse the `security-patch` scope for CVE response.
- **Threat modelling cadence**: STRIDE per component at architecture design and whenever a new external integration, admission policy, or auth/RBAC surface is added (aligns with the security framework's own design and the eBPF privileged DaemonSet tension in C-08/C-12).

### Candidate rules for the interview (only human-affirmed lines go to `discovered-rules.md`)

Suggest these to the team as `ALWAYS`/`NEVER` candidates — do not promote without human affirmation at the interview:
- `- ALWAYS sign release container images and verify signatures at admission`
- `- ALWAYS generate an SBOM for every release image (SPDX or CycloneDX)`
- `- ALWAYS run container images as non-root with a read-only root filesystem; privileged containers only in the separately scoped eBPF agent`
- `- NEVER commit secrets or credentials to source control`
- `- NEVER use mutable (e.g. latest) image tags; pin by digest`
- `- NEVER accept AGPL/GPL-licensed code into operator binaries; keep AGPL components as separately deployed services`
- `- ALWAYS run secret scanning, SAST, dependency, image, and IaC scans in CI with blocking thresholds on Critical/High`

### Gaps the interview must resolve (questions to add to `practices-discovery-questions.md`)

1. **CI platform & runner topology**: GitHub Actions (hosted vs. self-hosted runners), GitLab CI, or other? Air-gapped CI will need self-hosted runners and offline vulnerability databases/registries — which is the target?
2. **Gating thresholds and waiver owner**: block on Critical/High by default? Who approves time-boxed waivers, and what is the expiry?
3. **SAST/secret tool choices**: `gitleaks` vs. `truffleHog` for secrets; `gosec` + `semgrep` vs. other for SAST — acceptable defaults?
4. **Dependency update automation and cadence**: Renovate (self-hostable) vs. Dependabot; weekly vs. monthly; are lockfiles + vendored deps (for air-gapped builds) required?
5. **License policy**: permitted-license allowlist; confirm AGPL (Grafana) stays a separately deployed service and that a license gate blocks PRs (C-10).
6. **SBOM and signing specifics**: SPDX vs. CycloneDX; `cosign` with offline keys vs. self-hosted Sigstore for air-gapped clusters; key custody (KMS/Vault) — the public Sigstore service cannot be assumed (C-01).
7. **Image policy**: distroless vs. minimal base; digest pinning; whether the project's own vulnerability-gating admission controller must be exercised in CI dogfooding.
8. **DAST/fuzzing expectations**: ZAP baseline on the dashboard/API in staging, plus fuzz tests for admission webhooks and CRD parsers — or is DAST out of scope for Phase 1?
9. **Secrets management mechanism** for air-gapped installs (SOPS/SealedSecrets/Vault/KMS-backed) — what do the team's clusters actually allow?
10. **Security ownership and response SLA**: named security owner/reviewer for exceptions; `SECURITY.md` disclosure channel; CVE patching target times; threat-modelling trigger points.
11. **Hard constraints (`ALWAYS`/`NEVER`)**: which of the candidate rules above (if any) does the team want recorded as `project.md` Mandated/Forbidden?

## Positions

- AGREE: `## Code Style`'s defer-to-project-config formatter/linter baseline is sound — security static analysis should sit inside that same lint gate rather than as a parallel system.
- AGREE: On-merge-to-staging with manual production approval leaves clean insertion points for commit/PR, build, and release security gates — no conflict with the draft.
- AGREE: `- **Changes reach main**: by pull request` is the right default here; PR-enforced security gates depend on it (confirm branch protection at the interview).
- AGREE: `discovered-rules.md` carrying `None.` is correct until the human interview affirms constraints; the ALWAYS/NEVER lines above are candidates only and must not be promoted otherwise.
- OBJECT: The draft treats Code Style as formatter + linter and Deployment as staging→production promotion with no security scanning, secret/dependency/image/IaC scanning, SBOM, signing, or license gate — a material gap given Security is a primary focus area and C-04/C-10/C-12 already bind the intent.
- OBJECT: `evidence.md`'s interview uncertainty list omits all security-tooling questions (CI platform, thresholds, air-gapped feeds, signing scheme, license allowlist, waiver owner, hard constraints), so the interview must add the gaps listed above.
