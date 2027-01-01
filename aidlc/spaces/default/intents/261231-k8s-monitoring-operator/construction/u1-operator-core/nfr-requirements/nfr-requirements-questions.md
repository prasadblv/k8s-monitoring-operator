# NFR Requirements — Questions (u1-operator-core)

## Sources
- [functional-spec] Functional Design — functional-spec.md (u1-operator-core workflows and state machines)
- [rules] Functional Design — rules.md (BR1.1–BR7.3, including fail-closed admission and audit rule BR4.3/BR5.3)
- [requirements] Requirements Analysis — requirements.md (NFR1–NFR12, constraints C-09/C-10/C-12)
- [contract-summary] Contract Design — contract-summary.md (timeouts/retry Q5, Contracts 4–7, 28)

## Confirmed context
- Operator is Go on Open Operator SDK/controller-runtime; Kubernetes 1.27+ on amd64/arm64; air-gapped install via Helm/manifests/OLM.
- Admission is fail-closed and every allow/deny decision records an auditable reason (project.md Mandated, BR4.3).
- NFR1.4 admission webhook P99 ≤ 500 ms for cached decision lookups; NFR1.5 controller steady-state reconcile P95 ≤ 1 s; NFR2.1 control-plane monthly availability ≥ 99.9%; NFR10.2 operator replicas ≤ 250m CPU / ≤ 512Mi memory idle.
- U1 owns operator core, CRD framework, reconciliation, admission webhook server, discovery, status/conditions/events, upgrade/uninstall lifecycle, and read-only operator status (Contract 7).

---

## Q1. Operator availability and replica strategy

- **A. 99.9% monthly availability with ≥2 replicas and leader election:** run the operator control plane with multiple replicas (leader-elected controllers) so admission and reconciliation survive single-replica restarts and upgrades without failing open (NFR2.1, NFR2.4, NFR5.1, AC1.4.3).
- **B. Single active replica with fast restart:** one leader replica with restart/backoff; availability target 99.5% monthly; simpler but admission gaps during restart must fail closed/deny.
- **C. Three-replica active-active:** all replicas serve admission while controllers are leader-elected; higher resource cost; target 99.95%.
- **X.** Other (please specify)

[Answer]: 1

## Q2. Performance and resource budget targets for U1

- **A. Adopt inception targets as written:** admission webhook P99 ≤ 500 ms for cached lookups and fail closed within the documented timeout for uncached checks; steady-state reconcile P95 ≤ 1 s for single-object changes; operator replicas ≤ 250m CPU / ≤ 512Mi memory idle (NFR1.4, NFR1.5, NFR10.2).
- **B. Tighter targets:** admission P99 ≤ 250 ms, reconcile P95 ≤ 500 ms, operator budget ≤ 200m CPU / ≤ 384Mi memory idle.
- **C. Relaxed targets:** admission P99 ≤ 1 s, reconcile P95 ≤ 2 s, operator budget ≤ 500m CPU / ≤ 1Gi memory idle.
- **X.** Other (please specify)

[Answer]: 1

## Q3. Security baseline and certificate/TLS management for U1

- **A. Kubernetes-native TLS with automated rotation:** webhook and internal endpoints use TLS everywhere; certificates issued and rotated automatically with cert-manager (optional dependency) or controller-runtime/self-managed cert rotation; secrets stored in Kubernetes Secrets/Vault/KMS; least-privilege RBAC with no cluster-admin; denylist default network policies where supported; secrets never logged (NFR3.1–NFR3.7, NFR2.4).
- **B. cert-manager required dependency:** require cert-manager in-cluster for all webhook/internal TLS certificates and rotation.
- **C. Static pre-provisioned certificates:** operator consumes operator-managed static TLS secrets without automated rotation.
- **X.** Other (please specify)

[Answer]: 1

## Q4. Observability baseline for U1

- **A. Full baseline:** Prometheus metrics endpoint with reconcile/admission/error metrics, `/healthz` and `/readyz` health endpoints, structured `logr` logs with one line per reconcile outcome, OpenTelemetry traces exported to the configured collector/Tempo, Kubernetes Events for notable transitions; SLIs/SLOs for reconcile latency, admission latency, error rate, and readiness; alerting on SLO threats (NFR2.5, NFR4.1, NFR3.7).
- **B. Metrics, health, and logs only:** no OpenTelemetry trace emission from U1.
- **C. Minimal:** health endpoints and basic logs only; metrics added later.
- **X.** Other (please specify)

[Answer]: 1

## Q5. Technology stack confirmation for U1

- **A. Confirm Go + Open Operator SDK/controller-runtime + Kubebuilder markers:** Go (latest stable supported), controller-runtime/Open Operator SDK, controller-gen for CRD/RBAC/webhook manifests, envtest and table-driven tests, `golangci-lint`/`gosec`/`govulncheck`, Helm/manifests/OLM packaging artifacts; no concrete adapter or cloud-provider SDK imported by operator core (port/adapter boundary, NFR8.4).
- **B. Use a different Go Kubernetes operator framework** (for example client-go directly or kubebuilder without Open Operator SDK).
- **C. Introduce another control-plane language** (for example Rust or Java) for core controllers.
- **X.** Other (please specify)

[Answer]: 1

---

## Consolidated Summary Confirmation
- Availability/replicas: 99.9% monthly control-plane availability with ≥2 replicas and leader election; admission survives restarts/upgrades and fails closed (NFR2.1, NFR2.4, NFR5.1) [Q1].
- Performance/resources: adopt inception targets — admission P99 ≤ 500 ms for cached lookups, steady-state reconcile P95 ≤ 1 s, operator replicas ≤ 250m CPU / ≤ 512Mi memory idle (NFR1.4, NFR1.5, NFR10.2) [Q2].
- Security/TLS: TLS everywhere with automated rotation via cert-manager (optional) or controller-runtime/self-managed cert rotation; secrets in Kubernetes Secrets/Vault/KMS; least-privilege RBAC with no cluster-admin; network policies where supported; no secrets logged (NFR3.1–NFR3.7, NFR2.4) [Q3].
- Observability: full baseline — Prometheus metrics, `/healthz`/`/readyz`, structured `logr` logs, OpenTelemetry traces to collector/Tempo, Kubernetes Events, SLIs/SLOs and alerting (NFR2.5, NFR4.1, NFR3.7) [Q4].
- Tech stack: Go + Open Operator SDK/controller-runtime + Kubebuilder markers, controller-gen, envtest, golangci-lint/gosec/govulncheck, Helm/manifests/OLM; core never imports concrete adapters or cloud SDKs (NFR8.4) [Q5].

- Looks correct
- Request changes

[Answer]: Looks correct
