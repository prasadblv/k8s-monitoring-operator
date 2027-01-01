# U5 SecurityPolicyEngine — Functional Design Questions

This document captures open questions requiring human input before Functional Design can be completed. Answer each question by editing this file and replacing `[Answer]:` with your choice.

---

## Question 1: Default Policy Override Authority

**Context:** Secure-by-default policies (PodSecurity restricted, ImageProvenance require signatures, RegistryAllowlist empty) are created at install with `system: true` annotation. Should tenants be able to fully disable these defaults via `Suspended` status, or only relax them?

**Options:**
- A. **Full override** — Tenant/cluster admin can `Suspend` any default policy; requires cluster-admin RBAC for cluster-scoped defaults
- B. **Relax only** — Default policies cannot be suspended; tenant can only create higher-priority policies that override (e.g., PodSecurity baseline instead of restricted)
- C. **Relax with approval** — Suspension allowed but requires explicit approval workflow (e.g., second cluster-admin confirmation, audit alert)

**Default:** A (Full override with cluster-admin RBAC)

[Answer]: A

**Rationale:** Aligns with "configurable per tenant/cluster" (FR7.3) and tenant autonomy. Cluster-admin gate prevents accidental disable.

---

## Question 2: Custom Evaluator Sandboxing

**Context:** SPI custom evaluators currently run in-process with timeout enforcement. For stronger supply-chain isolation, should we mandate WASM sandboxing for external evaluators?

**Options:**
- A. **In-process (current)** — Timeout-enforced, panic-recovered; simpler, lower latency
- B. **WASM sandbox** — Evaluators compiled to WASM, run in `wasmtime`/`wazero` sandbox; stronger isolation, higher latency (~2-5ms overhead)
- C. **Pluggable** — Support both; configuration chooses `in-process` or `wasm` per evaluator

**Default:** A (In-process for MVP; WASM as Phase 2 enhancement)

[Answer]: A

**Rationale:** MVP priority; in-process with timeout/panic recovery meets fail-closed (NFR3.1). WASM adds complexity and latency; defer to U11/U14 when eBPF/feed scanners need it.

---

## Question 3: Policy Decision Retention Strategy

**Context:** PolicyDecision records are written to audit anchor chain (permanent, tamper-evident) and published async to ComplianceMapper (Contract 25). How long should they be retained in each store?

**Options:**
- A. **Audit chain: permanent; Async: per-tenant retention policy** — Audit chain never pruned; ComplianceMapper applies tenant `retention.logsDays` (default 30d)
- B. **Both: per-tenant retention** — Both stores pruned per tenant retention config
- C. **Audit chain: 7 years (compliance); Async: per-tenant** — Audit chain retains for regulatory max; async follows tenant policy

**Default:** A (Audit chain permanent for tamper-evidence; async follows tenant retention)

[Answer]: A

**Rationale:** Audit chain is immutable evidence (FR7.4, NFR3.7); pruning breaks chain integrity. ComplianceMapper (U14) handles regulatory retention mapping.

---

## Question 4: Priority Collision Handling

**Context:** Two policies in same scope/kind with same `priority` — tiebreak by `createdAt` (deterministic but may surprise users). Should we enforce uniqueness at webhook or allow with explicit tiebreak?

**Options:**
- A. **Webhook enforces uniqueness** — Reject CREATE/UPDATE if priority collision in same (scope, tenantRef, kind)
- B. **Allow with deterministic tiebreak** — `createdAt` wins; document clearly; add warning in status condition
- C. **Allow with explicit tiebreak field** — Add `tiebreakPriority` (int) to spec; if both equal, `createdAt` wins

**Default:** A (Webhook enforces uniqueness — already specified in R1.4)

[Answer]: A

**Rationale:** Prevents surprising behavior; explicit priority is clearer. Users can use 10-unit gaps (100, 110, 120) for insertion.

---

## Question 5: External Adapter Protocol

**Context:** OPA Gatekeeper/Kyverno adapters currently specified as HTTP/JSON (Contract 5). For lower latency and streaming, should we define gRPC as alternative?

**Options:**
- A. **HTTP/JSON only (MVP)** — Simple, broad compatibility, adequate for admission latency budget
- B. **gRPC + HTTP** — Support both; evaluator announces protocol in `SecurityPolicyEvaluator` CRD
- C. **gRPC only for external** — Require gRPC for OPA/Kyverno; HTTP only for simple custom evaluators

**Default:** A (HTTP/JSON for MVP)

[Answer]: A

**Rationale:** Admission latency budget (30s total, 5s per evaluator) accommodates HTTP overhead. gRPC adds protobuf dependency and complexity; defer to Phase 2 if profiling shows need.

---

## Question 6: Multi-Cluster Policy Sync

**Context:** SecurityPolicy is cluster-scoped or tenant-scoped within a cluster. Should U5 support policy federation across clusters (e.g., via ClusterRegistry or git-based sync)?

**Options:**
- A. **Not in U5** — Each cluster manages its own policies; federation is U11/U12/U14 concern
- B. **Annotation-based** — Add `federationSource` annotation; controller syncs from source cluster/git
- C. **CRD-based federation** — New `SecurityPolicyFederation` CRD defines sync rules

**Default:** A (Not in U5 scope)

[Answer]: A

**Rationale:** U5 is single-cluster admission engine. Multi-cluster policy distribution is a separate concern (U11 eBPF profiling, U14 compliance mapping). Keep U5 focused.

---

## Question 7: Waiver Integration with VulnerabilityGate

**Context:** Contract 5 defines `WAIVED` decision. Contract 6 (VulnerabilityGatePolicy) has waiver fields. How should SecurityPolicyEngine waivers interact with VulnerabilityGate waivers?

**Options:**
- A. **Separate domains** — SecurityPolicy waivers (policy-specific) independent of VulnerabilityGate waivers (CVE-specific)
- B. **Unified waiver** — Single Waiver CRD referenced by both; shared expiry, owner, scope
- C. **Hierarchical** — VulnerabilityGate waiver can reference SecurityPolicy waiver as parent; both must be valid

**Default:** A (Separate domains for MVP)

[Answer]: A

**Rationale:** Different semantics: SecurityPolicy waiver = "this policy violation is acceptable"; VulnerabilityGate waiver = "this CVE is acceptable". Combining adds coupling. U14 ComplianceMapper can correlate.

---

## Question 8: Metrics Cardinality for Policy Decisions

**Context:** Prometheus metrics include `security_policy_evaluations_total` with labels `policy_kind`, `decision`, `tenant_scope`. Should we add `policy_id` label for per-policy observability?

**Options:**
- A. **No policy_id label** — Cardinality bounded (5 kinds × 3 decisions × 2 scopes = 30 series)
- B. **Add policy_id label** — High cardinality (one series per policy); use only for debugging, not alerting
- C. **Add policy_name (not UID)** — Medium cardinality; human-readable but changes on rename

**Default:** A (No policy_id label)

[Answer]: A

**Rationale:** Cardinality explosion risk with per-policy labels. Per-policy observability via status endpoint (Contract 11) and audit query (AggregationAPI). Metrics for system health, not per-policy debugging.

---

## Question 9: Admission Webhook Namespace Selector

**Context:** Should the admission webhook use `namespaceSelector` to limit which namespaces it intercepts, or evaluate all and filter in-code?

**Options:**
- A. **No namespaceSelector** — Webhook receives all workload CREATE/UPDATE; filter by tenant mapping in evaluation pipeline
- B. **namespaceSelector matchExpressions** — Select only namespaces with tenant mapping label (e.g., `monitoring.platform.io/tenant`)
- C. **Dynamic namespaceSelector** — Controller updates webhook `namespaceSelector` when tenant namespaces change

**Default:** A (No namespaceSelector)

[Answer]: A

**Rationale:** Simpler; avoids webhook reconfiguration churn when tenant namespaces change. In-code filter is fast (cache lookup). `namespaceSelector` adds complexity for marginal benefit.

---

## Question 10: ImageProvenance Trust Root Management

**Context:** ImageProvenanceSpec references `TrustedRootRefs` for cosign verification. How are trust roots stored and rotated?

**Options:**
- A. **ConfigMap per cluster** — Trust roots in ConfigMap; SecurityPolicy references by name; rotation = ConfigMap update
- B. **Secret per cluster** — Trust roots in Secret (for private keys); references by name
- C. **CRD-managed** — New `TrustRoot` CRD; SecurityPolicy references TrustRoot UID; controller manages rotation

**Default:** A (ConfigMap for MVP)

[Answer]: A

**Rationale:** Simpler; trust roots are public certificates (fulcio/rekor roots), not private keys. ConfigMap update triggers cache invalidation. CRD adds overhead for MVP.

---

## Summary of Answers

| Question | Answer | Decision |
|----------|--------|----------|
| 1. Default Policy Override | A | Full override with cluster-admin RBAC |
| 2. Custom Evaluator Sandboxing | A | In-process for MVP |
| 3. Policy Decision Retention | A | Audit chain permanent; async per-tenant |
| 4. Priority Collision | A | Webhook enforces uniqueness |
| 5. External Adapter Protocol | A | HTTP/JSON only for MVP |
| 6. Multi-Cluster Policy Sync | A | Not in U5 scope |
| 7. Waiver Integration | A | Separate domains |
| 8. Metrics Cardinality | A | No policy_id label |
| 9. Namespace Selector | A | No namespaceSelector |
| 10. Trust Root Management | A | ConfigMap per cluster |

---

**Next Steps:** After reviewing answers, run `aidlc engine orchestrate next` to proceed to NFR Requirements stage for U5.