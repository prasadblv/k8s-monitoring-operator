## Review

**Verdict:** READY
**Reviewer:** aidlc-architecture-reviewer-agent
**Iteration:** 4
**Date:** 2027-01-01
**Verdict Dictated:** no

### Findings

| ID | Severity | Location | Finding | Required action | Status |
|---|---|---|---|---|---|
| R-01 | Minor | platform/operator/internal/audit/keys.go > KubeKeyStore.EnsureSigner / publishPublicKey | The manager Deployment runs 2 replicas and both call EnsureSigner during startup before leader election. On a fresh install the shipped bootstrap Secret and ConfigMap are pre-created empty, so both replicas read the empty object, generate a key (or add the public key) and issue an Update carrying the same resourceVersion; one wins and the other receives a 409 Conflict, which returns an error from run() and exits the process. It self-heals on restart once the key is persisted, but produces a transient CrashLoopBackOff for one manager replica at first install and whenever the public key ConfigMap lacks the key entry. | Retry on conflict inside EnsureSigner and publishPublicKey (re-read the Secret/ConfigMap on apierrors.IsConflict and re-evaluate, adopting the persisted key if one now exists), or initialize the signing key from the leader-elected path, so concurrent replicas converge without exiting. | Accepted risk |
| R-02 | Minor | docs/traceability.json > u15.criteria tests | The U15 additions to this U1 docs artifact enter 26 test references under `u15.criteria[].tests` that do not resolve to any Go test in the repository, for example `internal/license: TestAllowlistPermissivePassesAndDeniedBlocks` (actual tests are `TestSGPLAndDeniedLicensesBlocked`, `TestExceptionsSchemaExpiryAndMatching`, `TestGoModAndImageContentsAndDeclarations`), `internal/sbom: TestValidateRejectsMissingPlatformDigest` (actual `TestValidateRejectsMalformedBOMs`), `internal/cve: TestCriticalHighSevenDaysAndOthersThirtyDays` (actual `TestPatchResponseTargets`), `internal/manifest: TestComposeRejectsMissingU1InputAndDigestMismatch` (actual `TestComposeRejectsMissingAndMismatchedU1Inputs`), and `internal/bundle: TestBuildRejectsMissingVulnDB` (actual `TestBuildRejectsInvalidInputs`). Equivalent tests exist and pass under different names, so traceability points at tests that cannot be found. All U1-side criteria entries in the same file resolve, and every referenced file path exists. | Rename each `u15.criteria[].tests` entry to the actual existing Go test function name in `platform/distribution/internal` (or add the tests under the claimed names), and add a check that every test reference in docs/traceability.json resolves to a real test. | Resolved (reviewer) |
| R-03 | Critical | config/crd/kustomization.yaml > resources | Resolved: `bases/monitoring.platform.io_namespacemappings.yaml` and `bases/monitoring.platform.io_ebpfagentpolicies.yaml` are listed; `kubectl kustomize config/default` renders all 14 CRDs including tenants, namespacemappings and ebpfagentpolicies; the manifest test asserts every expected CRD base is installed and the e2e CRD wait list covers all 14. | None. | New |
| R-04 | Critical | config/rbac/role.yaml > ClusterRole operator-core-manager rules | Resolved: least-privilege `create` on `authentication.k8s.io/tokenreviews` and `authorization.k8s.io/subjectaccessreviews` is present in role.yaml, the OLM CSV clusterPermissions, the Helm RBAC values and docs/rbac-matrix.md, and is asserted by the RBAC matrix test; the scope API calls only TokenReview and SubjectAccessReview Create. | None. | New |
| R-05 | Major | config/rbac/role.yaml > ClusterRole operator-core-manager rules | Resolved: `bind` on `rbac.authorization.k8s.io/clusterroles` is scoped by resourceNames to `view`, `edit`, `admin` (matching tenancy.BuiltInClusterRole) in role.yaml, the OLM CSV, the Helm values and docs/rbac-matrix.md; the RBAC test enforces the exact name set and rejects `escalate`; no cluster-admin escalation is granted. | None. | New |
| R-06 | Major | config/webhook/webhook.yaml > webhooks[0].rules | Resolved: the ValidatingWebhookConfiguration adds a `monitoring.platform.io` `v1alpha1` rule for `tenants`, `namespacemappings` and `ebpfagentpolicies` with CREATE, UPDATE and DELETE and scope `*`, preserving failurePolicy Fail and timeoutSeconds 10; the manifest test asserts the tenancy kinds and all three operations; the webhook ClusterRole reads those kinds and auditdecisionrecords; DELETE is evaluated from oldObject. | None. | New |
| R-07 | Minor | docs/network-policy.md > Ingress | Resolved: the doc documents `tenancy-manager-allow-https-8445`, its source selectors (monitoring-system, observability, `monitoring.platform.io/tenancy-consumer: "true"` namespaces), the Service port mapping 8443 to 8445 matching config/tenancy/service.yaml, and per-install patching guidance. | None. | New |
| R-08 | Minor | platform/operator/internal/tenancy/admission.go > ResourceAdmissionEvaluator | Resolved: `ports.CacheBypassEvaluator` is defined; the admission Handler skips both cache read and cache write when BypassDecisionCache returns true; ResourceAdmissionEvaluator bypasses for tenancy kinds from object or oldObject; production wiring passes the evaluator directly to NewHandler; TestResourceAdmissionEvaluatorBypassesDecisionCacheOnStateChange drives the real Handler with a 1-minute TTL and proves a conflicting Tenant appearing after a cached allow denies the identical request and audits both decisions. | None. | New |
| R-09 | Major | config/helm/operator-core/templates/NOTES.txt > Helm chart template rendering | Resolved: the lowercase `notes.txt` was renamed to `NOTES.txt`, so Helm no longer parses the notes prose as a manifest template; `helm template operator-core config/helm/operator-core` exits 0 and renders all chart resources cleanly. | None. | New |
| R-10 | Minor | aidlc/spaces/default/intents/261231-k8s-monitoring-operator/construction/u1-operator-core/code-generation/code-summary.md > What was built / Verification status | The code summary predates the tenancy shared-tree additions and is factually stale: it reports 12 CRD kinds (actual: 14, missing EbpfAgentPolicy and NamespaceMapping), omits the `internal/tenancy` package, `config/tenancy` manifests, the tenancy API types and `docs/tenancy.md` from "What was built", does not record the tenancy addition as a deviation from the approved U1 plan, and quotes the older 83.29% coverage figure rather than the current 84.73%. | Update code-summary.md to list the tenancy package, API types, CRDs, config and docs, correct the CRD count to 14, record the tenancy shared-tree addition and refresh the verification figures. | New |

> R-01 Reviewer note: Still present and unchanged: both manager replicas initialize the signing key and public-key ConfigMap without a 409 Conflict retry, so the losing replica can exit once on a fresh install and self-heal after restart. Non-blocking, previously accepted.; Required action: Retry on apierrors.IsConflict inside EnsureSigner and publishPublicKey, or initialize from the leader-elected path.

> R-02 Reviewer note: Resolved: the stale U15 test references were renamed to real Go test functions and the resolution check finds no unresolved test name or missing file path.; Required action: None.

> R-02 Earlier decision: Accepted risk

> R-03 Reviewer note: Reviewer supplied prior ID R-03

> R-04 Reviewer note: Reviewer supplied prior ID R-04

> R-05 Reviewer note: Reviewer supplied prior ID R-05

> R-06 Reviewer note: Reviewer supplied prior ID R-06

> R-07 Reviewer note: Reviewer supplied prior ID R-07

> R-08 Reviewer note: Reviewer supplied prior ID R-08

> R-09 Reviewer note: Reviewer supplied prior ID R-09

### Validation Tool Results

| Tool | Result | Interpretation |
|---|---|---|
| `make -C platform/operator test` | PASS — race-enabled `go test ./...` all packages ok (admission 89.7%, tenancy 87.4%, audit 85.5%, certs 87.6%, controller 86.2%, discovery 87.0%, lifecycle 81.7%, observability 91.6%, ports 100.0%, serve 78.9%, testutil 100.0%) | Unit suite green with race detection, including the tenancy package; no U1 package regressed. |
| `make -C platform/operator test-architecture test-contracts verify-manifests` | PASS — architecture 5/5, contracts 8/8, rbac 5/5; "Generated manifests and deepcopy are up to date" | Import boundary, contract shapes, RBAC drift checks and generated CRD/deepcopy drift are intact. |
| `go run ./hack/coveragecheck -profile coverage.out -min 80` | PASS — statement coverage excluding generated code 84.73% (4554/5375), floor 80.00% | Coverage floor met and above the 80% obligation. |
| `helm template operator-core config/helm/operator-core` | PASS — exit 0; renders 2 Deployments, 2 ClusterRoles, 2 ClusterRoleBindings, 3 Services, 2 Secrets, 2 ServiceAccounts, 1 ConfigMap; NOTES.txt is not parsed as a manifest | Confirms R-09: the lowercase notes.txt render failure is fixed. |
| `helm lint config/helm/operator-core` | PASS — 1 chart linted, 0 failed; 2 metadata-only warnings (Chart.yaml `license` field, icon recommended) | Chart metadata warnings are non-blocking. |
| `kubectl kustomize config/default` | PASS — exit 0, 14 CustomResourceDefinitions including ebpfagentpolicies, namespacemappings and tenants; rendered output contains the tokenreviews/subjectaccessreviews create rules, the clusterroles bind rule and the tenancy-manager-allow-https-8445 NetworkPolicy | Confirms R-03 and that the shared RBAC/webhook/tenancy fixes flow through the default install path. |
| `go vet ./...`; `go vet -tags=integration ./...`; `gofmt -l .` | PASS — no vet findings for either build tag; gofmt output empty | Build hygiene clean. |
| Source inspection (role.yaml, csv.yaml, Helm values, rbac-matrix.md, webhook.yaml, config/tenancy manifests, admission handler, ports evaluator, tenancy admission) | PASS — tokenreviews/subjectaccessreviews create and scoped clusterroles bind present across all shipped sources; no wildcards, no deletecollection, no cluster-admin, no escalate; webhook rule covers tenancy kinds; admission cache bypass wired on the production evaluator; fail-closed mandatory audit and least-privilege invariants intact | Confirms R-04, R-05, R-06, R-07 and R-08 and that U1 invariants were not relaxed. |

### Summary

All prior findings R-02 through R-09 are verified fixed, with the lowercase Helm notes template now renamed to NOTES.txt so `helm template` renders cleanly; race-enabled tests, the 14-CRD kustomize render, RBAC/manifest/contract drift checks and 84.73% coverage all pass while the U1 fail-closed admission/audit, least-privilege RBAC, import-boundary and generated-manifest invariants remain intact. R-01 remains the previously accepted Minor item and one new non-blocking Minor exists in the stale code summary, so the unit is READY.
