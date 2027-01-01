# NFR Design — Scalability (u1-operator-core)

## Sources
- [performance-requirements] NFR Requirements — performance-requirements.md (NFR1.1–NFR1.4, NFR10.1–NFR10.2)
- [security-requirements] NFR Requirements — security-requirements.md (NFR3.1–NFR3.7)
- [scalability-requirements] NFR Requirements — scalability-requirements.md (NFR5.1, NFR1.5, NFR1.6)
- [reliability-requirements] NFR Requirements — reliability-requirements.md (NFR2.1–NFR2.4, NFR12.1–NFR12.2)
- [observability-requirements] NFR Requirements — observability-requirements.md (NFR4.1–NFR4.4, NFR2.5)
- [tech-stack-decisions] NFR Requirements — tech-stack-decisions.md (NFR6, NFR8, NFR7.3, NFR10.1)
- [functional-spec] Functional Design — functional-spec.md (WF-2, WF-4, WF-6, SM-3)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1–4, 6, 7, 28)

## Scaling architecture

### SCD-1 — Deployment topology and replicas
- **One operator per cluster:** one installation manages its own cluster only; no cross-cluster watch or control-plane access (BR6.1). Installation baseline 10 clusters/500 nodes/15,000 pods is modeled as 10 independent operators.
- **Controller managers:** ≥2 replicas with leader election; only the leader reconciles (stateless standby replicas, no local durable state). Additional replicas are for availability/failover only and do not add reconcile throughput; within the single active leader, work is sharded across controller workqueues and per-object keys. Throughput scaling is achieved by tuning the leader's worker concurrency, rate limits, cache and queue parameters and by vertical resource sizing; the single-active-leader throughput ceiling is documented (see SCD-2).
- **Admission webhook:** ≥2 replicas, all actively serving admission requests behind Kubernetes Service load balancing (no leader election on admission path); stateless except bounded per-replica LRU/TTL decision cache; scale horizontally by replica count/HPA. Rollout keeps at least one replica serving and `failurePolicy: Fail`.
- **Discovery:** shared informer caches per cluster; each controller watches only its own resources; 30-second discovery window and full resync every `fullResyncIntervalSeconds` (default 600s) using cached lists.

### SCD-2 — Capacity thresholds and auto-scaling rules
- Per-operator capacity fixtures: representative cluster share 50 nodes / 1,500 pods / 150 namespaces / 750 services; single-cluster upper bound 500 nodes / 15,000 pods. Scale test runs 10 independent operator fixtures totaling 500 nodes / 15,000 pods.
- Documented triggers and scaling response:
  - **Admission webhook (horizontal):** HPA on CPU >70% or admission request rate/latency SLO degradation, min 2 replicas, max configurable; all replicas actively serve so adding replicas increases capacity; scale up before P99 budget is breached.
  - **Controller managers (availability vs throughput):** keep replicas ≥2 for failover/availability only; do NOT use HPA on controller manager replicas for throughput (only the leader reconciles, so extra replicas add no throughput). When reconcile queue depth/P95 latency/CPU thresholds sustain above target, scale throughput by tuning the leader's worker concurrency (`MaxConcurrentReconciles`), rate limiter/token-bucket bounds, and informer/cache sizing or by vertical CPU/memory increase; document the single-active-leader throughput ceiling and measure it at the per-operator cluster fixtures.
  - Discovery/reconcile queue depth metrics drive alerts and leader tuning; per-object rate limit token bucket prevents overload.
- Resource budgets: operator replicas ≤250m CPU/≤512Mi idle; webhook ≤100m/≤256Mi per replica; scaling preserves per-replica overhead and documented overhead table (to be refined in Infrastructure Design for U15).

### SCD-3 — Stateless design, caching, and data partitioning
- No local persistent state; source of truth is Kubernetes API (CRDs/status, ConfigMaps/Secrets); replicas can restart/scale freely without data loss.
- Bounded in-memory caches: admission decision cache keyed by image digest/policy version/tenant scope with max entries and TTL, invalidated by DB/policy version change; no unbounded maps.
- Discovery snapshot data is derived from informer caches, partitioned by namespace/resource kind; status reads are served from cache/informer without extra API server list storms.
- Per-object workqueue deduplicates and serializes per key, allowing concurrency across independent objects while maintaining consistency per object.
- Upgrade/conversion operations page through CRs; no unbounded memory collection; dry-run/validation streaming where practical.

### SCD-4 — Load-balancing and isolation across tenants
- Tenant isolation is enforced at the admission/CRD/status boundary; per-tenant configurable limits (as relevant to operator) are enforced by CRD validation/RBAC; noisy-neighbor in telemetry (NFR5.2) and API (NFR5.3) belongs to U4/U7 and is consumed via read-only interfaces.
- API server calls use controller-runtime client with QPS/burst limits and shared transports; rate limiter/per-object backoff protect the API server and operator from cascade overload.
- Noisy-neighbor isolation for discovery/reconcile: per-resource-kind queues and bounded concurrency prevent one resource kind/namespace from starving others; WorkQueue with rate limiter caps per-object retries.

### SCD-5 — Scaling verification
- Multi-replica k3d test: 2 webhook + 2 controller replicas; kill leader/replica during admission/reconcile traffic, verify failover and availability.
- Scale fixtures: 10 independent operator instances totaling 500 nodes/15,000 pods; single-cluster upper bound fixture 500 nodes/15,000 pods; measure reconcile latency P95, admission P99, memory/CPU, queue depth, watch cache growth.
- Documented scaling behavior/runbook captured in repo docs and validated in performance validation stage later.
