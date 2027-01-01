# Infrastructure Design — CI/CD Pipeline (u1-operator-core)

## Sources
- [performance-design] NFR Design — performance-design.md
- [security-design] NFR Design — security-design.md
- [scalability-design] NFR Design — scalability-design.md
- [reliability-design] NFR Design — reliability-design.md
- [observability-design] NFR Design — observability-design.md
- [logical-components] NFR Design — logical-components.md
- [components] Domain Design — components.md
- [functional-spec] Functional Design — functional-spec.md
- [contract-summary] Contract Design — contract-summary.md (Contract 28 build manifest; Q5 failure handling)

## Pipeline overview
Provider-agnostic, self-hostable CI (GitHub Actions or GitLab CI/equivalent runner on project-controlled infrastructure; all actions/plugins self-hostable for air-gapped environments). Every PR runs the full blocking PR gate; merging to `master` runs the release/deploy path described below. CI is the source of truth; pre-commit hooks mirror lint/secret checks for developer speed.

## Build and test stages (PR gate — blocking)

| Stage | Checks / tools | Gate / failure behaviour |
|---|---|---|
| 0. Preflight | Repository checkout; generated-code drift check (`controller-gen` outputs match committed CRD/RBAC/webhook manifests; fail on drift); Go module/lockfile check; dependency pinning/no `latest` tags | Fail PR on drift or unpinned dependency |
| 1. Secret scan | Secret scanning (gitleaks/TruffleHog-equivalent, self-hostable) + pre-commit parity | Any Critical/High secret finding blocks; Medium warns with owner exception |
| 2. Lint & format | `gofmt`+`goimports` diff check; `golangci-lint` (gosec, govet, staticcheck, errcheck, ineffassign, unused, revive, gocritic, misspell, bodyclose); `yamllint`, `helm lint`, `kubeconform`, `kube-linter`, `hadolint`, `actionlint`; generated code excluded from lint/coverage. **Blocking hardened-workload policy checks:** every Pod/manifest must be distroless/minimal base, non-root (`runAsNonRoot: true`), `readOnlyRootFilesystem: true`, `allowPrivilegeEscalation: false`, dropped `ALL` capabilities, `seccompProfile: RuntimeDefault`, `appArmorProfile: RuntimeDefault`, no privileged containers in U1; violation fails PR | Lint failure or hardened-workload policy violation blocks PR |
| 3. SAST/SCA | `gosec` (via golangci-lint), `govulncheck`, dependency/SCA scan; license compatibility gate (permissive allowlist; AGPL-in-binary fails); exception file with justification+owner+expiry (expired fails) | Critical/High findings block; exceptions auto-expire |
| 4. Unit tests | Go table-driven unit tests with `go test -race -covermode=atomic -coverprofile` per module; coverage floor ≥80% excluding generated code; coverage decrease vs base branch fails; JUnit XML + coverage artifacts retained | Failing test, race, coverage shortfall, or decrease blocks PR |
| 5. envtest integration | controller-runtime envtest: CRD reconciliation, status/conditions/events, finalizers, webhook negative paths, RBAC forbidden-action tests, upgrade conversion round-trip, tenant-isolation basics, audit hash-chain tamper tests, deadline/fail-closed tests | Any failure blocks PR |
| 6. Contract tests | Generated API/schema compatibility tests (CRD schema vs Contract 1–4/6, RBAC matrix drift, OpenAPI/AsyncAPI if present), manifest golden tests; architecture import-boundary test (no concrete adapter/cloud SDK in core) | Failure/drift blocks PR |
| 7. Build & package validation | Build multi-arch images (amd64/arm64) via reproducible build; generate Helm chart/manifests; `helm template` + `kubeconform`; OLM bundle/CSV validation + OLM scorecard validation; SBOM generated in **CycloneDX** format per Contract 28; image signature/provenance attestation; SBOM and signature attached to the release image and recorded on the build manifest (`sbomRef`/`signatureRef`, Contract 28); container image scanning; blocking image/manifest inspection for distroless/non-root/read-only rootfs/dropped capabilities/seccomp/AppArmor | Critical/High image/manifest findings or hardened-workload property violation block; missing/mismatched SBOM (must CycloneDX) or signature blocks |
| 8. kind/k3d e2e | Deploy from Helm/manifests in kind/k3d; air-gapped test with network blocked/offline bundle; CRD install/upgrade fixture from previous minor; walking-skeleton smoke path where applicable; failure injection (webhook timeout/audit failure → deny fail-closed) | Any e2e failure blocks PR |
| 9. Performance baseline | Benchmark reconcile P95 ≤1s at representative and upper-bound fixtures; admission P99 cached ≤500ms; resource budgets; compare to recorded baseline; >10% regression blocks PR | Regression beyond 10% blocks merge; benchmark artifacts retained |

## Release and deployment stages (master)

1. **Merge:** squash-merge PR to `master` with all required checks green; Bolt slug names the commit (team practices). Required branch protection enforces PR + checks.
2. **Artifact release:** build immutable multi-arch images pinned by digest (no `latest`), CycloneDX SBOM, signatures/provenance, Helm chart, plain manifests, OLM bundle, air-gapped OCI bundle (with vulnerability DBs/images/charts) produced by U15 packaging pipeline using U1 Contract 28 build manifest; SBOM/signature attached to release image and recorded on build manifest; run OLM bundle/CSV validation and OLM scorecard, docs lint/link checks, and release readiness gate (no open P0/P1 defects, stage including MVP exit criteria/upgrade test/air-gapped install verified); publish to internal registry and OCI bundle.
3. **Deploy single environment:** GitOps controller (ArgoCD/Flux) or Helm applies signed chart/manifests to the cluster (single environment per team practices) with rolling update: controller manager maxUnavailable 1/maxSurge 1 maintaining leader election; admission webhook maxUnavailable 0/maxSurge 1 keeping ≥2 available or ≥1 during rollout; PDBs honored; webhook `failurePolicy: Fail` means rollout pauses/fails closed safely if new pod fails readiness.
4. **Post-deploy smoke check:** run documented smoke check: CRDs established/healthy, operator ready condition, leader elected, admission webhook responds healthy, audit writer writable, sample admission decision audit record, no Critical/High failures; record UpgradeRecord/smoke result; alert on failure.
5. **Rollback:** documented rollback re-applies previous signed image digest/chart version via GitOps/Helm; CRD downgrade follows compatibility policy (stored version preserved, no destructive migration); rollback rehearsed in CI upgrade fixture; smoke check after rollback.
6. **Dependency and security response:** Renovate (self-hostable) weekly updates; security updates immediate; Critical/High patched within 7 days, others within 30 days; `SECURITY.md` private disclosure channel; exceptions tracked with owner/expiry.

## Secrets management in CI/CD
- No long-lived static cloud credentials; OIDC federation/short-lived tokens for CI to registry/cluster; Kubernetes Secrets/Vault/KMS for runtime secrets; least-privilege CI service accounts; secrets masked in logs; SBOM/signing keys stored in KMS/Vault with rotation; air-gapped runners pull mirrored images/actions from offline mirror.
- Exceptions for security findings live in code with justification, owner, and expiry; expired exceptions fail CI.

## Deployment strategy and environment promotion
- Team practices: single environment, deploy on merge to `master` after PR gates; no separate staging/production approval gate; post-deploy smoke check verifies success.
- Rolling deployment with availability guardrails; blue/green or canary optional future enhancement when U15/platform supports; rollback by previous digest/chart.
- PR gate is blocking; exceptions require explicit recorded owner+expiry; all pipeline run artifacts (JUnit, coverage, SBOM, signatures, scan reports) retained.

## Pipeline verification
- Pipeline configuration tested with `actionlint` (or equivalent) and dry-run; seeded secret/vulnerability/license/drift failures prove gates block; gate bypass requires recorded exception; CI artifacts (JUnit/coverage/SBOM/scan reports) retained per team practices.
