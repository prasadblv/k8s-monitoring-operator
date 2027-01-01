# NFR Design — Questions (u1-operator-core)

## Sources
- [performance-requirements] NFR Requirements — performance-requirements.md (NFR1.1–NFR1.4, NFR10.1–NFR10.2)
- [security-requirements] NFR Requirements — security-requirements.md (NFR3.1–NFR3.7, NFR9.2, NFR9.4, NFR7.4)
- [scalability-requirements] NFR Requirements — scalability-requirements.md (NFR5.1, NFR1.5, NFR1.6)
- [reliability-requirements] NFR Requirements — reliability-requirements.md (NFR2.1–NFR2.4, NFR12.1–NFR12.2)
- [observability-requirements] NFR Requirements — observability-requirements.md (NFR4.1–NFR4.4, NFR2.5)
- [tech-stack-decisions] NFR Requirements — tech-stack-decisions.md (NFR6, NFR8, NFR7.3, NFR10.1)
- [functional-spec] Functional Design — functional-spec.md (WF-1..WF-8, SM-1..SM-4)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1–4, 6, 7, 28; Q5 failure handling)

## Confirmed context
- Go + controller-runtime; admission fail-closed with per-request deadline below `timeoutSeconds` (max 30s) and mandatory `AuditDecisionRecord` for every allow/deny.
- ≥2 admission webhook replicas all actively serving; controller managers leader-elected; ≥99.9% monthly availability; per-operator cluster scale 50 nodes/1,500 pods representative, upper bound 500 nodes/15,000 pods; 10 independent operators fleet baseline.
- TLS everywhere with automated rotation (cert-manager optional or self-managed); secrets in Kubernetes Secrets/Vault/KMS; least-privilege RBAC with documented matrix; full observability baseline (Prometheus metrics, logr JSON logs, OTel traces, Events, SLIs/SLOs).

---

## Q1. Resilience and error-handling patterns

- **A. Controller-runtime workqueue with token bucket + exponential backoff (cap 5 min) and terminal/transient classification:** transient API errors retry with exponential backoff and jitter capped at 5 minutes; terminal validation errors record condition + Event and stop requeue; per-object rate limiting prevents hot-loop storms; no circuit breaker needed for local Kubernetes API calls; external/non-Kubernetes sync calls (if any) use explicit timeout + bounded retries and fail closed.
- **B. Add an explicit circuit breaker for all Kubernetes API calls:** open the breaker after N consecutive errors per resource type, stop all requests for a cooldown window, then half-open probe.
- **C. Fixed-interval retry with no classification:** requeue every 30 seconds for all errors; no distinction between transient and terminal errors.
- **X.** Other (please specify)

[Answer]: 1

## Q2. Security architecture patterns

- **A. Defense in depth with Kubernetes-native primitives:** TLS/metadata-protected in-cluster communication and TLS at ingress; cert rotation via cert-manager when present or controller-runtime/self-managed cert rotation; RBAC least privilege with matrix CI test; validating webhook + CRD schema validation + port/adapter import boundary; append-only hash-chained `AuditDecisionRecord`; secrets from Kubernetes Secrets/Vault/KMS with rotation; no secrets in logs/conditions/events; fail-closed on any incomplete evaluation.
- **B. Service mesh dependency:** require Istio/Linkerd mTLS for all in-cluster communication and authorization policies.
- **C. Application-level encryption everywhere:** encrypt every CRD field with a custom key stored in operator Secret; external KMS optional.
- **X.** Other (please specify)

[Answer]: 1

## Q3. Scalability and performance patterns

- **A. Stateless replicas + informer caches + bounded local caches:** controller managers leader-elected with informer/workqueue caches; admission webhook stateless across all replicas with a bounded in-memory digest/policy decision cache (LRU + TTL) and no blocking I/O on request path; discovery uses shared informers with event-driven updates and 10-minute resync; per-object rate limiting; horizontal scaling via replicas/HPA triggers documented; per-cluster watch scope (no cross-cluster caches).
- **B. External distributed cache (Redis) for admission decisions and discovery:** adds Redis dependency in-cluster with its own HA/air-gap footprint.
- **C. Single-replica controller with vertical scaling only:** no leader election/multi-replica; lower complexity but fails NFR2.1/NFR5.1.
- **X.** Other (please specify)

[Answer]: 1

## Q4. Observability and logical component design

- **A. OpenTelemetry-native observability and clear logical components:** logical components = operator manager (leader-elected controller set), admission webhook server (all replicas active), discovery controller/informer cache, upgrade/lifecycle controller, audit recorder (`AuditDecisionRecord` hash-chained store), health/metrics server, certificate manager; each exposes metrics (`/metrics`), probes (`/healthz`, `/readyz`), structured `logr` JSON logs, OTel traces exported via OTLP to collector/Tempo, Kubernetes Events; correlation IDs (`requestId`/`reconcileId`) propagated in logs and spans; SLIs/SLOs and alerts as in observability requirements; failure domains mapped per logical component with blast-radius isolation (admission failure never breaks reconcile; audit failure fails closed for admission allow).
- **B. Prometheus metrics and logs only:** no OTel trace instrumentation in U1; simpler but conflicts confirmed observability answer Q4.
- **C. Single monolithic operator component with no internal logical boundaries:** fewer artifacts but poor blast-radius isolation.
- **X.** Other (please specify)

[Answer]: 1

---

## Consolidated Summary Confirmation
- Resilience: controller-runtime workqueue with token-bucket rate limiting + exponential backoff with jitter capped at 5 minutes; transient vs terminal classification; terminal validation errors record condition + Event and stop requeue; no circuit breaker for local Kubernetes API calls; external sync calls bounded timeouts and fail closed [Q1].
- Security: defense-in-depth Kubernetes-native patterns — TLS everywhere with automated cert rotation (cert-manager optional or self-managed), least-privilege RBAC with CI matrix drift test, validating webhook + CRD schema + port/adapter import boundary, append-only hash-chained `AuditDecisionRecord`, secrets from Kubernetes Secrets/Vault/KMS, no secrets in logs/conditions/events, fail-closed [Q2].
- Scalability/performance: stateless replicas + informer caches + bounded local LRU/TTL cache; all admission webhook replicas active; discovery shared informers with 10-minute resync; per-object rate limiting; per-cluster watch scope; documented HPA/replica triggers [Q3].
- Observability/logical components: OTel-native — operator manager, admission webhook server, discovery controller, upgrade/lifecycle controller, audit recorder, health/metrics server, certificate manager; metrics/probes/logr JSON/OTel traces/Events; correlation IDs; SLIs/SLOs/alerts; explicit failure domains and blast-radius isolation [Q4].

- Looks correct
- Request changes

[Answer]: Looks correct
