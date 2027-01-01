# Infrastructure Design — Questions (u1-operator-core)

## Sources
- [performance-design] NFR Design — performance-design.md
- [security-design] NFR Design — security-design.md
- [scalability-design] NFR Design — scalability-design.md
- [reliability-design] NFR Design — reliability-design.md
- [observability-design] NFR Design — observability-design.md
- [logical-components] NFR Design — logical-components.md
- [components] Domain Design — components.md (OperatorCore)
- [functional-spec] Functional Design — functional-spec.md
- [contract-summary] Contract Design — contract-summary.md (Contracts 1–4, 6, 7, 28)

## Confirmed context
- Kubernetes-native Go operator (Open Operator SDK/controller-runtime), Kubernetes 1.27+, amd64/arm64, on-prem/air-gapped first.
- One operator per cluster; controller manager ≥2 replicas leader-elected (failover only), admission webhook ≥2 active replicas all serving; resource budgets operator ≤250m/≤512Mi idle, webhook ≤100m/≤256Mi.
- TLS everywhere with automated cert rotation; cert-manager optional or self-managed; secrets in Kubernetes Secrets/Vault/KMS; fail-closed admission with mandatory audited decision records (per-replica hash-chain segments + leader-signed anchors).
- Single environment: merging to master deploys; CI quality + supply-chain gates block merge/release; air-gapped OCI bundle (U15) includes images/charts/vuln DBs; no cloud-managed service required.

---

## Q1. Deployment architecture

- **A. Kubernetes-native Helm/manifests/OLM deployments:** operator manager as a Deployment (≥2 replicas, leader election), admission webhook as a separate Deployment (≥2 replicas, Service + PDB, all replicas active), CRDs and RBAC installed from generated manifests; cert-manager optional (self-managed certificate rotation fallback); one operator per cluster, single-cluster scope; install via Helm 3, plain manifests, or OLM bundle from offline OCI bundle. No cloud-managed services.
- **B. Single combined operator+webhook Deployment:** one Deployment hosts both manager and admission server in one process (simpler but admission shares failure domain and scaling).
- **C. Serverless/VM-based control plane:** run operator components on VMs or serverless functions outside Kubernetes.
- **X.** Other (please specify)

[Answer]: 1

## Q2. Data stores and stateful infrastructure services

- **A. Kubernetes API/etcd as the only durable store:** CRDs/status/ConfigMaps/Secrets in the cluster API server; no external database, cache, queue or search service for U1; any transient caches are in-memory bounded per replica; audit records persisted as Kubernetes objects (per-replica hash-chain segments + anchor objects); U15 produces the offline OCI bundle.
- **B. Add Redis for admission decision/cache and discovery:** external Redis StatefulSet with HA in cluster.
- **C. Add PostgreSQL for operator state/audit:** external database with backups and HA.
- **X.** Other (please specify)

[Answer]: 1

## Q3. Networking and exposure

- **A. Least-exposure Kubernetes networking:** admission webhook exposed only via cluster-internal Service reachable by the Kubernetes API server (TLS with caBundle, `failurePolicy: Fail`), restricted by NetworkPolicy; metrics/health endpoints cluster-internal (scraped via ServiceMonitor/Service annotations); no public ingress directly to operator admin endpoints; read-only Contract 7 status is consumed by U7 via cluster-internal Service or platform-managed ingress/route owned by the platform team; egress default-deny with allowlist for API server/DNS/OTel collector (none in air-gapped); no outbound network required for install/refresh.
- **B. Service mesh required (Istio/Linkerd):** all traffic goes through mesh mTLS/authorization policies.
- **C. Public ingress to operator endpoints:** expose metrics, status and admin endpoints through public ingress for convenience.
- **X.** Other (please specify)

[Answer]: 1

## Q4. CI/CD pipeline, deployment strategy, and secrets in CI

- **A. Provider-agnostic self-hostable CI + trunk-based GitOps CD:** pipeline runs on self-hostable runners (GitHub Actions/GitLab CI or equivalent) with stages: secret scan → lint/format (`golangci-lint`, `gosec`, `govulncheck`, YAML/Helm/Docker/action linters) → unit tests → envtest integration → contract tests → kind/k3d e2e (including air-gapped install/upgrade) → multi-arch build with SBOM/signing/provenance → license gate → manifest/kubeconform/kube-linter/helm lint/OLM validate; PR gate blocks merge; trunk-based PR squash-merge to master; merging to master deploys to the single environment via GitOps/Helm rolling update (admission maxUnavailable preserving ≥1 replica, `failurePolicy: Fail`), post-deploy smoke check; rollback by re-deploying previous signed digest/chart via GitOps; Renovate weekly/security-immediate; secrets via OIDC/short-lived tokens + Kubernetes Secrets/Vault/KMS, no long-lived static credentials; exceptions recorded with owner/expiry.
- **B. Self-hosted Jenkins pipeline with manual production deploy:** classic Jenkins with manual promotion and VM-based runners.
- **C. Minimal local scripts/manual deploy:** developer runs build/deploy commands by hand without CI gates.
- **X.** Other (please specify)

[Answer]: 1

---

## Consolidated Summary Confirmation
- Deployment: Kubernetes-native Helm/manifests/OLM deployments — operator manager Deployment (≥2 replicas leader election), separate admission webhook Deployment (≥2 replicas all active), generated CRD/RBAC manifests; cert-manager optional or self-managed rotation; one operator per cluster; offline OCI bundle; no cloud-managed services [Q1].
- Data stores: Kubernetes API/etcd is the only durable store; no external DB/cache/queue; bounded in-memory caches per replica; audit records as Kubernetes objects (per-replica hash-chain segments + anchors); U15 produces offline OCI bundle [Q2].
- Networking: least-exposure — webhook cluster-internal Service only (TLS caBundle, failurePolicy Fail, NetworkPolicy); metrics/health cluster-internal; no public ingress to admin endpoints; Contract 7 status via cluster-internal Service or platform-managed ingress owned by platform; default-deny egress with allowlists; no outbound in air-gapped mode [Q3].
- CI/CD: provider-agnostic self-hostable CI with full security/test/build stages; PR gate blocking; trunk-based squash-merge to master; master deploys via GitOps/Helm rolling update preserving admission availability, post-deploy smoke check; rollback via previous signed digest/chart; Renovate weekly/security immediate; OIDC short-lived tokens + Kubernetes Secrets/Vault/KMS; exceptions with owner/expiry [Q4].

- Looks correct
- Request changes

[Answer]: Looks correct
