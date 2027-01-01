# U5 SecurityPolicyEngine — Infrastructure Design Questions

This document captures design questions for the Infrastructure Design stage. Answer each question by editing this file and replacing `[Answer]:` with your choice.

---

## Question 1: Deployment Target & Platform

**Context:** The SecurityPolicyEngine runs as a Kubernetes operator with admission webhook pods and an AuditWriter sidecar. It needs to run on customer Kubernetes clusters (on-prem, air-gapped, cloud).

**Options:**
- A. **Pure Kubernetes** — Deploy via Helm/OLM on any CNCF-certified K8s (EKS, GKE, AKS, OpenShift, vanilla, air-gapped). No cloud-specific managed services required.
- B. **Hybrid** — Kubernetes operator + optional AWS managed services (e.g., AWS WAF for admission, AWS Secrets Manager for keys) when running on EKS.
- C. **Multi-platform** — Primary: Kubernetes (Option A). Secondary: AWS-specific deployment variant using AWS Admission Controller + Lambda for evaluation.

**Default:** A (Pure Kubernetes — runs anywhere K8s runs, air-gap first, no cloud deps)

[Answer]: A

**Rationale:** The platform is designed as a portable Kubernetes operator. Cloud-specific services are optional integrations (U6/U11), not requirements.

---

## Question 2: Air-Gapped / Offline Deployment

**Context:** NFR6.6 requires air-gapped-first deployment with no mandatory cloud calls.

**Options:**
- A. **Fully self-contained** — All images in OCI bundle; all config in ConfigMaps/Secrets; vulnerability DB mirrors in-cluster; no external registry calls at runtime.
- B. **Mostly self-contained** — Images in bundle; but vulnerability DB refresh and cert-manager ACME may need internet unless pre-configured.
- C. **Online-first with offline mode** — Default online; air-gapped as special config.

**Default:** A (Fully self-contained — all components work offline; optional online features are opt-in)

[Answer]: A

**Rationale:** Aligns with NFR6.6 "on-premises and air-gapped-first, cloud-agnostic: no required cloud service."

---

## Question 3: Admission Webhook High Availability

**Context:** PR1.5 requires webhook timeout 10s; RL1.2 requires ≥ 99.95% availability.

**Options:**
- A. **K8s native HA** — 2+ replicas (HPA 2-10), multi-AZ topology spread, K8s Service load balancing, `failurePolicy: Fail`.
- B. **Active-passive with leader election** — Single active webhook; standby promotes on failure.
- C. **External load balancer** — AWS ALB/NLB in front of webhook pods.

**Default:** A (K8s native HA — simpler, no external deps, works on any K8s)

[Answer]: A

**Rationale:** K8s Service + multiple replicas + topology spread provides HA on any K8s platform without cloud-specific load balancers.

---

## Question 4: Audit Anchor Chain Storage

**Context:** SD5.1 defines AuditAnchor CRD stored in etcd via K8s API; RLD4.2.1 needs sequence coordination.

**Options:**
- A. **K8s API / etcd (native)** — AuditAnchor CRD in etcd via K8s API; leader election for sequence coordination via K8s Leases.
- B. **External database** — PostgreSQL/CockroachDB for audit chain; separate deployment.
- C. **Hybrid** — etcd for metadata; object storage (S3/MinIO) for large payloads.

**Default:** A (K8s native etcd — no external DB; sequence coordination via K8s Lease locks)

[Answer]: A

**Rationale:** Aligns with NFR6.6 (no external cloud service required); K8s Leases provide coordination without external deps.

---

## Question 5: External SPI Adapter Deployment

**Context:** SCD5.2/SCD5.3 show external adapters (OPA, Kyverno) deployed separately with HPA.

**Options:**
- A. **Sidecar in webhook pod** — Adapter runs as sidecar in each webhook pod; shared lifecycle.
- B. **Separate Deployment** — Adapter has its own Deployment with HPA; webhook calls via ClusterIP Service.
- C. **DaemonSet** — Adapter on every node for ultra-low latency.

**Default:** B (Separate Deployment — independent scaling, mTLS between webhook and adapter, supports air-gap)

[Answer]: B

**Rationale:** Independent scaling (SCD5.3 HPA); mTLS for security (SD7.2); works in air-gapped clusters.

---

## Question 6: Certificate Management

**Context:** SD3.1 requires mTLS everywhere; NFR6.6 requires air-gapped cert rotation.

**Options:**
- A. **cert-manager + local CA** — cert-manager with self-signed root CA (stored in ConfigMap/Secret); no external ACME; rotation via cert-manager.
- B. **External PKI** — HashiCorp Vault / AWS Private CA / external cert-manager issuer.
- C. **Manual** — Pre-generated certs in offline bundle; manual rotation.

**Default:** A (cert-manager with local CA — self-contained, works air-gapped, automated rotation)

[Answer]: A

**Rationale:** cert-manager is CNCF graduated; local CA works fully offline; no external dependency.

---

## Question 6b: cert-manager Egress for Webhook

**Context:** Webhook pods need to communicate with cert-manager for certificate rotation.

**Options:**
- A. **Pre-mounted certs** — cert-manager runs in same cluster; certs are pre-mounted via volume projection; no webhook egress to cert-manager API.
- B. **Egress to cert-manager** — Webhook pods need egress to cert-manager namespace for certificate requests.
- C. **CSI driver** — Secrets Store CSI driver mounts certs from cert-manager.

**Default:** A (Pre-mounted certs — cert-manager runs in cluster; certs projected via CSI/secret volumes; webhook doesn't call cert-manager)

[Answer]: A

**Rationale:** cert-manager is typically deployed in-cluster; certs projected via `secret` volumes or CSI driver; webhook pods only need to read mounted certs, not call cert-manager API.

---

## Question 7: Monitoring & Observability Stack

**Context:** OD1-OB8 define metrics, logging, tracing, alerting; NFR4 requires self-observability.

**Options:**
- A. **Prometheus + Grafana + Tempo + Loki** — Full OSS stack; self-hosted; Prometheus Operator for metrics; OpenTelemetry Collector for traces/logs.
- B. **Managed services** — Amazon Managed Prometheus/Grafana, AWS X-Ray, CloudWatch.
- C. **Hybrid** — Self-hosted OSS as default; managed as optional integration.

**Default:** A (Full OSS stack — self-hosted, air-gap compatible, no vendor lock-in)

[Answer]: A

**Rationale:** NFR6.6 "no required cloud service"; OSS stack is default; managed services are optional integrations.

---

## Question 8: Kafka for Async Messaging

**Context:** Contract 25 uses Kafka for PolicyDecision async events; RLD5.1 mentions Kafka for async.

**Options:**
- A. **Strimzi Operator** — Kafka on Kubernetes via Strimzi; self-managed; air-gap compatible.
- B. **Managed Kafka** — Amazon MSK, Confluent Cloud, Aiven.
- C. **Alternative** — NATS, Pulsar, or in-memory for dev.

**Default:** A (Strimzi — self-managed Kafka on K8s; air-gap compatible; CNCF graduated)

[Answer]: A

**Rationale:** Strimzi is CNCF graduated; runs fully on K8s; air-gap compatible; no vendor lock-in.

---

## Question 9: CI/CD Pipeline Strategy

**Context:** NFR8.3 requires CI with golangci-lint, govulncheck, Trivy, Syft, Cosign; NFR12 requires upgrade tests.

**Options:**
- A. **GitHub Actions / GitLab CI / Jenkins** — Build → Test (unit/integration) → Security Gates → Build Image → Sign → SBOM → Push → Deploy to staging → Integration Tests → Promote to prod.
- B. **ArgoCD / Flux GitOps** — CI builds artifacts; ArgoCD/Flux handles deployment to environments via GitOps.
- C. **Hybrid** — CI for build/test/security; GitOps (ArgoCD/Flux) for deployment.

**Default:** C (Hybrid — CI for build/test/security gates; GitOps (ArgoCD/Flux) for deployment to environments)

[Answer]: C

**Rationale:** NFR6.5 "compatible with ArgoCD and Flux GitOps workflows"; CI for security gates; GitOps for deployment.

---

## Question 10: Secrets Management in CI/CD

**Context:** SD3.2 no hardcoded secrets; NFR3.3 secrets in K8s Secrets/Vault/KMS.

**Options:**
- A. **GitHub/GitLab Secrets + SealedSecrets** — CI secrets in platform secrets; SealedSecrets for K8s manifests; runtime secrets from K8s Secrets/Vault.
- B. **HashiCorp Vault** — All secrets in Vault; CI/CD injects via Vault Agent; K8s uses Vault CSI driver.
- C. **AWS Secrets Manager + External Secrets Operator** — AWS-only.

**Default:** A (Platform secrets + SealedSecrets — portable, works on any K8s, air-gap compatible)

[Answer]: A

**Rationale:** Portable across platforms; SealedSecrets encrypts secrets for GitOps; works air-gapped.

---

## Question 11: Upgrade & Rollback Strategy

**Context:** NFR12.1-12.3 require seamless upgrades, CRD conversion, rollback.

**Options:**
- A. **Rolling update + CRD conversion webhook** — Controller/webhook rolling update; CRD conversion webhook for v1alpha1→v1beta1; rollback via `kubectl rollout undo`.
- B. **Blue-green** — Deploy new version alongside old; switch traffic; rollback instant.
- C. **Canary** — Progressive rollout with metrics-based promotion.

**Default:** A (Rolling update + CRD conversion — standard K8s operator pattern; CRD conversion for API versioning)

[Answer]: A

**Rationale:** Standard operator pattern; CRD conversion webhook handles API versioning; rollback is instant via Deployment rollback.

---

## Question 12: Cost Optimization & FinOps

**Context:** NFR10.2 resource budgets; NFR10.3 basic FinOps.

**Options:**
- A. **Right-sizing + Spot for dev/staging** — Production: on-demand/graviton; Dev/Staging: spot instances; HPA for cost-aware scaling.
- B. **Reserved Instances / Savings Plans** — 1-3 year commitments for predictable production workloads.
- C. **All of the above** — Combine right-sizing, spot for non-prod, savings plans for prod.

**Default:** C (All of the above — comprehensive FinOps approach)

[Answer]: C

**Rationale:** NFR10.2 budgets require right-sizing; NFR10.3 basic FinOps; comprehensive approach for community project.

---

## Summary of Answers

| Question | Answer | Decision |
|----------|--------|----------|
| 1. Deployment Platform | A | Pure Kubernetes (portable, air-gap) |
| 2. Air-Gapped Deployment | A | Fully self-contained |
| 3. Webhook HA | A | K8s native HA (HPA + topology spread) |
| 4. Audit Storage | A | K8s native etcd + Lease coordination |
| 5. SPI Adapter Deploy | B | Separate Deployment with HPA |
| 6. Cert Management | A | cert-manager + local CA |
| 6b. cert-manager Egress | A | Pre-mounted certs (CSI/volume projection) |
| 7. Observability Stack | A | Full OSS (Prometheus, Grafana, Tempo, Loki) |
| 8. Kafka | A | Strimzi Operator |
| 9. CI/CD | C | Hybrid (CI + GitOps/ArgoCD/Flux) |
| 10. Secrets | A | Platform secrets + SealedSecrets |
| 11. Upgrade | A | Rolling update + CRD conversion |
| 12. Cost/FinOps | C | Comprehensive (right-sizing + spot + savings plans) |

---

**Next Steps:** After reviewing answers, proceed to generate Infrastructure Design artifacts.