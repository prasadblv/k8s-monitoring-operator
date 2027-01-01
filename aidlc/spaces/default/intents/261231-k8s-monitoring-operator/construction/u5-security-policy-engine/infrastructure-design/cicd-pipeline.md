# U5 SecurityPolicyEngine — CI/CD Pipeline Design

Hybrid CI/CD: CI for build/test/security gates; GitOps (ArgoCD/Flux) for deployment to environments.

**Consumes:** [[infrastructure-specification]], [[monitoring-design]], [[security-design]], [[reliability-design]], [[observability-design]], [[scalability-design]], [[performance-design]], [[logical-components]], [[components]], [[functional-spec]], [[contract-summary]]

---

## 1. Pipeline Overview

```
┌─────────────┐    ┌─────────────┐    ┌─────────────┐    ┌─────────────┐    ┌─────────────┐
│   COMMIT    │───▶│    BUILD    │───▶│    TEST     │───▶│ SECURITY    │───▶│   ARTIFACT  │
│   (PR/Push) │    │  (Go Build) │    │ (Unit/Int)  │    │   GATES     │    │   (Image +  │
└─────────────┘    └─────────────┘    └─────────────┘    └─────────────┘    │  SBOM +    │
                                                                             │  Sig +     │
                                                                             │  Helm +    │
                                                                             │  Manifests)│
                                                                             └──────┬──────┘
                                                                                  │
                                                                                  ▼
┌─────────────┐    ┌─────────────┐    ┌─────────────┐    ┌─────────────┐    ┌─────────────┐
│  PROMOTE    │◀───│   STAGING   │◀───│  INTEGRATION│◀───│   DEPLOY    │◀───│   SIGN &    │
│  TO PROD    │    │  DEPLOY     │    │   TESTS     │    │  STAGING    │    │  PUBLISH    │
└─────────────┘    └─────────────┘    └─────────────┘    └─────────────┘    └─────────────┘
```

---

## 2. CI Pipeline (GitHub Actions / GitLab CI)

### 2.1 Pipeline Stages

| Stage | Trigger | Steps | Gates | Timeout |
|-------|---------|-------|-------|---------|
| **Validate** | PR / Push | `go mod verify`, `gofmt -l`, `golangci-lint run` | Lint must pass | 10 min |
| **Unit Test** | PR / Push | `go test ./... -race -covermode=atomic -coverprofile=coverage.out` | Coverage ≥ 80% (excl. generated) | 15 min |
| **Integration Test** | PR / Push | `make test-integration` (envtest) | All tests pass; race detector clean | 20 min |
| **Security Scan** | PR / Push | `govulncheck ./...`, `trivy image`, `syft sbom`, `cosign verify` | No CRITICAL/HIGH vulns; SBOM valid | 15 min |
| **Contract Test** | PR / Push | `go test ./internal/contracts/... ./internal/rbac/...` | All contract tests pass | 5 min |
| **Architecture Test** | PR / Push | `go test ./internal/architecture/...` | No forbidden imports | 5 min |
| **Build Image** | Push to main | `go build -trimpath`, `docker build` (distroless) | Build succeeds; image size < 50MB | 10 min |
| **Sign & SBOM** | Push to main | `cosign sign`, `syft packages`, `cosign attest` | Signature valid; SBOM attached | 5 min |
| **Helm Package** | Push to main | `helm package`, `helm lint` | Chart passes lint; all values valid | 5 min |
| **Publish** | Push to main | Push image to registry; push chart to chart repo; upload SBOM/sig | All artifacts published | 5 min |

### 2.2 Security Gates (Blocking)

| Gate | Tool | Criteria | On Failure |
|------|------|----------|------------|
| **Lint** | golangci-lint v2 | Zero errors; warnings allowed | Block PR |
| **Unit Test** | `go test` | Coverage ≥ 80% (excl. generated); race clean | Block PR |
| **Integration Test** | envtest | All tests pass; race clean | Block PR |
| **Vulnerability Scan** | govulncheck | No CRITICAL/HIGH in direct deps | Block PR |
| **Image Scan** | Trivy | No CRITICAL/HIGH in image | Block Release |
| **License Check** | license-check | No AGPL in operator binary; allowlist for deps | Block PR |
| **SBOM** | Syft | SPDX/CycloneDX generated | Block Release |
| **Signing** | Cosign | Keyless + Rekor; signature verified | Block Release |
| **Contract Tests** | go test | All contract tests pass | Block PR |
| **Architecture** | go test | No forbidden imports (cloud SDKs, AGPL) | Block PR |

---

## 3. Artifact Management

| Artifact | Format | Storage | Signing | Retention |
|----------|--------|---------|---------|-----------|
| **Container Image** | OCI (distroless) | GHCR / Docker Hub / Private Registry | Cosign keyless + Rekor | 1 year (prod), 30 days (dev) |
| **Helm Chart** | `.tgz` | Chart Repo (GitHub Pages / Harbor) | Cosign sign chart | 1 year |
| **Plain Manifests** | YAML | GitHub Releases / OCI Artifact | Cosign sign manifest | 1 year |
| **SBOM** | SPDX JSON / CycloneDX JSON | OCI Artifact / GitHub Release | Cosign attest | 1 year |
| **Cosign Signature** | `.sig` | OCI Registry / alongside artifact | — | 1 year |
| **Provenance** | in-toto JSON | OCI Registry | Cosign attest | 1 year |

**Image Tagging Strategy:**
```
# Semantic version tags (immutable)
v1.2.3
v1.2.3-rc.1

# Mutable tags
latest          → latest main branch build
main-<sha>      → specific commit
v1.2            → latest patch in minor
```

---

## 4. CD Pipeline (GitOps via ArgoCD / Flux)

### 3.1 Environment Promotion

```
┌─────────────┐     ┌─────────────┐     ┌─────────────┐
│   MAIN      │────▶│  STAGING    │────▶│  PRODUCTION │
│  (CI Pass)  │     │  (Auto)     │     │  (Manual)   │
└─────────────┘     └─────────────┘     └─────────────┘
       │                   │                   │
       ▼                   ▼                   ▼
┌─────────────┐     ┌─────────────┐     ┌─────────────┐
│  Dev Cluster│     │ Staging     │     │  Prod       │
│  (per PR)   │     │  Cluster    │     │  Cluster(s) │
└─────────────┘     └─────────────┘     └─────────────┘
```

### 3.2 ArgoCD Application Structure

```yaml
# argocd/applications/security-policy-engine.yaml
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: security-policy-engine
  namespace: argocd
spec:
  project: monitoring-platform
  source:
    repoURL: https://github.com/org/monitoring-platform
    targetRevision: main  # or tag v1.2.3 for prod
    path: deploy/helm/security-policy-engine
    helm:
      valueFiles:
        - values.yaml
        - values-staging.yaml  # overridden per environment
      parameters:
        - name: image.tag
          value: "v1.2.3"
  destination:
    server: https://kubernetes.default.svc
    namespace: monitoring-system
  syncPolicy:
    automated:
      prune: true
      selfHeal: true
      allowEmpty: false
    syncOptions:
      - CreateNamespace=true
    retry:
      limit: 5
      backoff:
        duration: 5s
        factor: 2
        maxDuration: 3m
```

### 3.2 Environment-Specific Values

| Environment | Values File | Replicas | Resources | Features |
|-------------|-------------|----------|-----------|----------|
| **Dev** | `values-dev.yaml` | 1-2 | Reduced (dev) | All enabled; debug logging |
| **Staging** | `values-staging.yaml` | 2-4 | Prod-like | All enabled; debug off |
| **Production** | `values-prod.yaml` | 3-10 (HPA) | Full (NFR10.2) | All enabled; optimized |

---

## 4. Deployment Strategies

### 4.1 Webhook Deployment (Rolling Update)

```yaml
strategy:
  type: RollingUpdate
  rollingUpdate:
    maxSurge: 1
    maxUnavailable: 0  # Never reduce available replicas
```

**Pre-flight Checks (preSync hook):**
- CRD conversion webhook healthy
- cert-manager certificates valid
- Kafka connectivity
- etcd write latency < 100ms

### 4.2 Controller Deployment (Leader Election)

```yaml
strategy:
  type: RollingUpdate
  rollingUpdate:
    maxSurge: 1
    maxUnavailable: 0
```

### 4.3 External SPI Adapters

```yaml
strategy:
  type: RollingUpdate
  rollingUpdate:
    maxSurge: 25%
    maxUnavailable: 25%
```

---

## 5. Rollback Procedures

### 5.1 Automated Rollback Triggers

| Condition | Action |
|-----------|--------|
| Admission latency P99 > 500ms for 5min | ArgoCD rollback to previous version |
| Audit write failure rate > 0.1% | Rollback webhook + controller |
| Critical alert firing > 5min | Manual approval required for rollback |
| Upgrade smoke test fails | Automatic rollback |

### 5.2 Manual Rollback Commands

```bash
# ArgoCD rollback
argocd app rollback security-policy-engine <revision>

# Or kubectl
kubectl rollout undo deployment/security-policy-engine-webhook -n monitoring-system
kubectl rollout undo deployment/security-policy-engine-controller -n monitoring-system

# Verify rollback
kubectl rollout status deployment/security-policy-engine-webhook -n monitoring-system
kubectl rollout status deployment/security-policy-engine-controller -n monitoring-system

# Verify admission works
kubectl run test-pod --image=nginx --dry-run=server -o yaml | kubectl apply -f -
```

---

## 5. Secrets Management

### 5.1 CI Secrets (GitHub/GitLab Secrets)

| Secret | Purpose | Rotation |
|--------|---------|----------|
| `COSIGN_PASSWORD` | Cosign keyless (optional) | 90 days |
| `REGISTRY_TOKEN` | Push to container registry | 90 days |
| `CHART_REPO_TOKEN` | Push Helm chart | 90 days |
| `SLACK_WEBHOOK` | CI notifications | 1 year |

### 5.2 Runtime Secrets (K8s Secrets / SealedSecrets)

| Secret | Managed By | Consumers | Rotation |
|--------|------------|-----------|----------|
| Webhook TLS cert/key | cert-manager | Webhook pods | 90 days (auto) |
| SPI Adapter TLS cert/key | cert-manager | External adapters | 90 days (auto) |
| Kafka SASL credentials | External Secrets Operator | Webhook, AuditWriter | 90 days |
| Trusted root certs (fulcio/rekor) | ConfigMap (not Secret) | ImageProvenance evaluator | Manual |
| OperatorConfig sensitive keys | SealedSecret | Controller | Manual |

### 5.3 SealedSecrets Example

```yaml
apiVersion: bitnami.com/v1alpha1
kind: SealedSecret
metadata:
  name: security-policy-engine-secrets
  namespace: monitoring-system
spec:
  encryptedData:
    kafka-sasl-password: AgBy3iY...  # encrypted with cluster public key
    external-adapter-api-key: AgBy3iY...
  template:
    metadata:
      name: security-policy-engine-runtime-secrets
      namespace: monitoring-system
    type: Opaque
```

---

## 6. Upgrade & Rollback Automation

### 6.1 Pre-Upgrade Checks (preSync hook)

```bash
#!/bin/bash
# pre-upgrade-check.sh

# 1. Verify CRD conversion webhook healthy
kubectl get crd securitypolicies.monitoring.platform.io -o jsonpath='{.status.conditions[?(@.type=="Established")].status}'

# 2. Verify cert-manager certificates not expiring
kubectl get certificates -n monitoring-system -o jsonpath='{.items[*].status.notAfter}'

# 3. Verify Kafka connectivity
kubectl run kafka-test --image=confluentinc/cp-kafka:7.5 --rm -it -- \
  kafka-broker-api-versions --bootstrap-server kafka.monitoring-system:9092

# 4. Verify etcd write latency (measures actual write performance)
kubectl run etcd-test --image=bitnami/etcd:3.5 --rm -it -- \
  etcdctl --endpoints=https://etcd.monitoring-system:2379 --cacert=/etc/etcd/ca.crt --cert=/etc/etcd/client.crt --key=/etc/etcd/client.key \
  put test-key test-value && \
  etcdctl --endpoints=https://etcd.monitoring-system:2379 --cacert=/etc/etcd/ca.crt --cert=/etc/etcd/client.crt --key=/etc/etcd/client.key del test-key
```

### 5.2 Post-Upgrade Smoke Tests (postSync hook)

```bash
#!/bin/bash
# post-upgrade-smoke.sh

# 1. Verify admission webhook responds
kubectl run test-admission --image=nginx --dry-run=server -o yaml | kubectl apply -f -

# 2. Verify audit chain writes
kubectl get auditanchors -n monitoring-system --field-selector=metadata.name=latest -o jsonpath='{.items[0].sequence}'

# 3. Verify SPI evaluators healthy
curl -k https://security-policy.svc.cluster.local:8443/healthz

# 4. Verify metrics endpoint
curl -k https://security-policy.svc.cluster.local:8444/metrics | grep security_policy_evaluations_total
```

---

## 7. Compliance & Audit

### 7.1 Pipeline Audit Trail

| Event | Logged To | Retention |
|-------|-----------|-----------|
| Pipeline run | GitHub Actions / GitLab CI logs | 1 year |
| Image scan results | Trivy JSON in CI artifacts | 1 year |
| SBOM generation | Syft output in CI artifacts | 1 year |
| Cosign signatures | Rekor transparency log | Permanent |
| Deployment events | ArgoCD audit log | 1 year |
| Rollback events | ArgoCD audit log + k8s events | 1 year |

### 7.2 Compliance Gates

| Gate | Standard | Verification |
|------|----------|--------------|
| **License Compliance** | SPDX allowlist | `license-check ./...` in CI |
| **Vulnerability** | NVD/GHSA | `govulncheck` + Trivy in CI |
| **SBOM** | SPDX 2.3 / CycloneDX 1.5 | Syft generates; Cosign attests |
| **Provenance** | SLSA Level 3 | Cosign attest + Rekor |
| **Image Signing** | Sigstore | Cosign keyless + Rekor |

---

## 6. Traceability

| Infrastructure Design ID | CI/CD Implementation |
|-------------------------|---------------------|
| Q1 (Platform) | Pure K8s; Helm/ArgoCD/Flux |
| Q2 (Air-gap) | OCI bundle; no external deps in CI |
| Q3 (Webhook HA) | Rolling update; maxUnavailable=0 |
| Q4 (Audit Storage) | etcd via K8s API; Lease coordination |
| Q5 (SPI Adapter) | Separate Deployment + HPA |
| Q6 (Cert Mgmt) | cert-manager local CA; pre-mounted |
| Q7 (Observability) | Prometheus/Grafana/Tempo/Loki stack |
| Q8 (Kafka) | Strimzi Operator; KafkaCluster CR |
| Q9 (CI/CD) | Hybrid: CI + GitOps (ArgoCD/Flux) |
| Q10 (Secrets) | Platform secrets + SealedSecrets |
| Q11 (Upgrade) | Rolling + CRD conversion; rollout undo |
| Q12 (FinOps) | Right-sizing + Spot + Savings Plans |