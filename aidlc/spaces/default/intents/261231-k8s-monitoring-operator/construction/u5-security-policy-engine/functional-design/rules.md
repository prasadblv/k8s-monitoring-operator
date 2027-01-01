# Functional Design — Business Rules (u5-security-policy-engine)

## Sources
- [unit-of-work] Units Generation — unit-of-work.md (U5 SecurityPolicyEngine)
- [unit-of-work-story-map] Units Generation — unit-of-work-story-map.md (US5.1–US5.6)
- [stories] User Stories — stories.md (AC5.1.1–AC5.6.3)
- [requirements] Requirements Analysis — requirements.md (FR7, FR8, NFR3, NFR10)
- [components] Domain Design — components.md (SecurityPolicyEngine)
- [contract-summary] Contract Design — contract-summary.md (Contracts 4, 5, 6, 11, 25)
- [project] Project Rules — project.md (Forbidden/Mandated)

## Source of truth

```yaml
rules:
  - id: BR1.1
    statement: SecurityPolicy CRD enforces unique name within scope (tenant or cluster) and validates spec against declared kind.
    category: validation
    applies_to: [SecurityPolicy]
    trigger: "SecurityPolicy CREATE/UPDATE"
    logic: "IF SecurityPolicy name already exists in same (scope, tenantRef) OR spec structure does not match kind THEN reject with validation error; name uniqueness and kind-spec matching enforced by webhook."
    violation: "Duplicate policy name in scope or spec/kind mismatch accepted; test fails."
    source: "AC5.1.1, FR7.1"

  - id: BR1.2
    statement: SecurityPolicy priority must be unique within same (scope, tenantRef, kind) for deterministic evaluation order.
    category: validation
    applies_to: [SecurityPolicy]
    trigger: "SecurityPolicy CREATE/UPDATE"
    logic: "IF another Active policy exists with same scope, tenantRef, kind, and priority THEN reject; priority ordering determines evaluation sequence."
    violation: "Priority collision causes non-deterministic evaluation; test fails."
    source: "AC5.1.1, FR7.1"

  - id: BR1.3
    statement: Active SecurityPolicy registers admission webhook via OperatorCore; suspended policies unregister when last in scope.
    category: calculation
    applies_to: [SecurityPolicy, AdmissionWebhookRegistration]
    trigger: "SecurityPolicy phase changes to/from Active"
    logic: "IF SecurityPolicy.phase becomes Active AND no webhook registered for scope THEN create/update AdmissionWebhookRegistration via OperatorCore; IF last Active policy in scope removed THEN unregister webhook."
    violation: "Webhook not registered for active policies or not unregistered when scope empty; Contract 4 test fails."
    source: "AC5.1.1, FR7.1, Contract 4"

  - id: BR1.4
    statement: SecurityPolicy version increments on every spec/status update for optimistic locking.
    category: calculation
    applies_to: [SecurityPolicy]
    trigger: "SecurityPolicy spec or status update"
    logic: "IF SecurityPolicy spec or status fields change THEN increment version (semantic); controller uses version for concurrency control."
    violation: "Concurrent updates lost or version not incremented; test fails."
    source: "FR7.1"

  - id: BR2.1
    statement: Admission evaluation follows fail-closed: any evaluation error or unavailable check results in DENY unless explicit policy permits.
    category: validation
    applies_to: [EvaluationPipeline, PolicyEvaluationResult]
    trigger: "AdmissionReview request received"
    logic: "IF evaluator timeout, panic, health check failure, or audit write failure THEN result = DENY with reason 'Evaluation incomplete: <cause>' unless policy allowIncompleteCheck=true; never fail-open."
    violation: "Fail-open on error or missing allowIncompleteCheck handling; test fails."
    source: "AC5.1.2, AC5.2.3, FR8.6, NFR3.1, ProjectForbiddenAdmitOnIncompleteCheck"

  - id: BR2.2
    statement: Policies evaluated in priority order (ascending); first DENY with decisionMode=Enforce short-circuits chain.
    category: calculation
    applies_to: [EvaluationPipeline]
    trigger: "AdmissionReview with matching policies"
    logic: "FOR each policy in priority order: evaluate; IF result=DENY AND decisionMode=Enforce THEN stop and return DENY; IF result=WAIVED THEN record waiver and continue; IF result=ALLOW OR decisionMode=Audit/Warn THEN continue."
    violation: "Wrong policy wins, short-circuit not honored, or WAIVED not recorded; test fails."
    source: "AC5.1.2, FR7.1"

  - id: BR2.3
    statement: Audit mode policies never deny; violations logged as audit records with decision=ALLOW.
    category: calculation
    applies_to: [EvaluationPipeline, PolicyDecision]
    trigger: "Policy with decisionMode=Audit evaluated"
    logic: "IF policy.decisionMode=Audit AND evaluation finds violation THEN record PolicyDecision with decision=ALLOW and reason='Audit: <violation detail>'; admission allowed."
    violation: "Audit mode denies admission or fails to record violation; test fails."
    source: "FR7.4, AC5.4.1"

  - id: BR2.4
    statement: Warn mode policies annotate workload with warning but allow admission.
    category: calculation
    applies_to: [EvaluationPipeline, MutatingWebhook]
    trigger: "Policy with decisionMode=Warn evaluated"
    logic: "IF policy.decisionMode=Warn AND evaluation finds violation THEN add admission warning annotation to workload and record PolicyDecision with decision=ALLOW; admission allowed."
    violation: "Warn mode denies or fails to annotate; test fails."
    source: "FR7.1"

  - id: BR2.5
    statement: Evaluation timeout per policy enforced (default 5s, max 30s) for ALL policy kinds; timeout triggers fail-closed.
    category: validation
    applies_to: [EvaluationPipeline, SPI]
    trigger: "Policy evaluation starts"
    logic: "IF evaluation exceeds timeout (CustomSpec.TimeoutSeconds for Custom kind; configured default for built-in kinds; max 30s for all) THEN cancel evaluation, apply BR2.1 fail-closed."
    violation: "Timeout not enforced or not fail-closed; test fails."
    source: "NFR3.1, FR8.6"

  - id: BR2.6
    statement: SPI evaluator health checked before evaluation; unhealthy evaluator triggers fail-closed per policy config.
    category: validation
    applies_to: [SPIRegistry, EvaluationPipeline]
    trigger: "Policy routed to SPI evaluator"
    logic: "IF evaluator.HealthCheck() fails THEN apply BR2.1; health checks run every 30s background."
    violation: "Unhealthy evaluator used without health check or fail-closed; test fails."
    source: "AC5.2.3, NFR3.1"

  - id: BR3.1
    statement: Fresh install creates secure-by-default policies: PodSecurity restricted, ImageProvenance require signatures, RegistryAllowlist empty.
    category: calculation
    applies_to: [SecurityPolicy, OperatorConfig]
    trigger: "Operator install/upgrade with defaultPolicies.enabled=true"
    logic: "IF no SecurityPolicy exists THEN create cluster-scoped default policies with system:true annotation, phase=Active; PodSecurity level=restricted, ImageProvenance requireSignatures=true/allowUnsigned=false, RegistryAllowlist allowlist=[]; cannot be deleted, only suspended by cluster-admin."
    violation: "Defaults not created, wrong level, deletable by non-admin; install test fails."
    source: "AC5.3.1, AC5.3.2, AC5.3.3, FR7.3, NFR3.5"

  - id: BR3.2
    statement: Default PodSecurity policy enforces restricted level for all namespaces unless overridden by tenant/cluster policy.
    category: constraint
    applies_to: [SecurityPolicy, EvaluationPipeline]
    trigger: "Workload admitted with no matching tenant policy"
    logic: "IF cluster-scoped default PodSecurity policy Active THEN evaluate all workloads against restricted PSS checks; tenant-scoped policy with higher priority overrides."
    violation: "Privileged workload admitted without explicit policy; test fails."
    source: "AC5.3.1, FR7.3, NFR3.5"

  - id: BR3.3
    statement: Default ImageProvenance policy requires cosign signatures and rejects unsigned images unless explicitly allowed.
    category: constraint
    applies_to: [SecurityPolicy, EvaluationPipeline]
    trigger: "Workload with container image admitted"
    logic: "IF cluster-scoped default ImageProvenance policy Active THEN verify cosign signature for each image using TrustedRootRefs; unsigned images denied unless allowUnsigned=true."
    violation: "Unsigned image admitted without allowUnsigned; test fails."
    source: "AC5.3.3, FR7.3, NFR3.5"

  - id: BR3.4
    statement: Tenant/cluster RegistryAllowlist overrides default registry policy; denylist takes precedence.
    category: calculation
    applies_to: [SecurityPolicy, EvaluationPipeline]
    trigger: "Workload with container image admitted"
    logic: "IF tenant-scoped RegistryAllowlist Active THEN image registry must be in allowlist (wildcard supported) AND not in denylist; IF cluster-scoped Active AND no tenant policy THEN cluster allowlist applies; IF neither THEN default deny-all applies."
    violation: "Wrong registry policy applied or denylist ignored; test fails."
    source: "AC5.3.2, FR7.3"

  - id: BR4.1
    statement: All SPI evaluators implement SecurityPolicyEvaluator interface and register at startup.
    category: validation
    applies_to: [SPIRegistry, SecurityPolicyEvaluator]
    trigger: "Controller startup or evaluator registration"
    logic: "IF evaluator implements Name(), Kind(), Evaluate(), ValidateConfig(), HealthCheck() THEN register in SPIRegistry; duplicate Name() fails startup."
    violation: "Missing interface method, duplicate name, or unregistered evaluator used; test fails."
    source: "AC5.2.1, FR7.2"

  - id: BR4.2
    statement: Built-in evaluators (pod-security, workload-admission, registry-allowlist, image-provenance) compiled into binary; external adapters (OPA/Kyverno) loaded dynamically when configured.
    category: calculation
    applies_to: [SPIRegistry]
    trigger: "Controller startup or SecurityPolicyEvaluator CRD created"
    logic: "Built-in evaluators always available; external adapters instantiated only when SecurityPolicyEvaluator CRD type=External with valid endpoint/config."
    violation: "Built-in missing or external loaded without config; test fails."
    source: "AC5.2.1, FR7.2"

  - id: BR4.3
    statement: Custom evaluator ValidateConfig called at SecurityPolicy CREATE/UPDATE for Custom kind.
    category: validation
    applies_to: [SPIRegistry, SecurityPolicy]
    trigger: "SecurityPolicy kind=Custom CREATE/UPDATE"
    logic: "IF SecurityPolicy kind=Custom THEN lookup evaluator by Spec.EvaluatorRef and call ValidateConfig(Spec.Config); reject policy if validation fails."
    violation: "Invalid config accepted or evaluator not found; test fails."
    source: "AC5.2.1, FR7.2"

  - id: BR4.4
    statement: SPI evaluator HealthCheck runs every 30s (configurable); unhealthy evaluator excluded from evaluation (fail-closed per BR2.6). Staleness window up to 30s accepted.
    category: calculation
    applies_to: [SPIRegistry]
    trigger: "Background health check interval"
    logic: "FOR each registered evaluator: call HealthCheck(); update status in SPIRegistry; unhealthy evaluators skipped in routing with fail-closed. Evaluator may be unhealthy for up to healthCheckIntervalSeconds before detection; workloads evaluated during this window fail-closed per BR2.6 if evaluator returns error."
    violation: "Health check not run or unhealthy evaluator still used; test fails."
    source: "AC5.2.3, NFR3.1"

  - id: BR4.5
    statement: Custom evaluator panic recovered and converted to fail-closed DENY.
    category: validation
    applies_to: [SPIWrapper, EvaluationPipeline]
    trigger: "Custom evaluator Evaluate() panics"
    logic: "IF evaluator.Evaluate() panics THEN recover, log error, apply BR2.1 fail-closed."
    violation: "Panic crashes webhook or silently allows; test fails."
    source: "NFR3.1, FR8.6"

  - id: BR5.1
    statement: Every admission evaluation produces immutable PolicyDecision record with policyUid, sanitized inputs, outcome, timestamp, reason, actor.
    category: calculation
    applies_to: [PolicyDecision, AuditWriter]
    trigger: "Admission evaluation completes"
    logic: "FOR each evaluation: create PolicyDecision with decisionUid (UUIDv7), tenantId, clusterId, namespace, workload, pod, actor, policyId, policyVersion, action, decision, reason, sanitized inputs, timestamp; write to audit anchor chain."
    violation: "Missing fields, unsanitized secrets in inputs, or audit write skipped; test fails."
    source: "AC5.4.1, AC5.4.3, FR7.4, NFR3.7"

  - id: BR5.2
    statement: PolicyDecision inputs sanitized: no secrets, tokens, passwords, kubeconfigs.
    category: validation
    applies_to: [PolicyDecision, SanitizationFilter]
    trigger: "PolicyDecision created"
    logic: "FOR each key in inputs: IF key matches secret/token/password/kubeconfig pattern THEN redact value to '<redacted>' before writing to audit chain and async publish."
    violation: "Secret value appears in audit or async message; test fails."
    source: "FR7.4, NFR3.3, AC5.4.1"

  - id: BR5.3
    statement: PolicyDecision written to tamper-evident audit anchor chain (append-only, SHA-256 linked); UPDATE/DELETE rejected.
    category: constraint
    applies_to: [AuditAnchorChain, PolicyDecision]
    trigger: "PolicyDecision write or audit API UPDATE/DELETE"
    logic: "IF PolicyDecision written THEN append to anchor chain with prevHash linkage; IF audit API UPDATE/DELETE requested THEN reject with 403."
    violation: "Audit record mutable or chain broken; test fails."
    source: "AC5.4.2, FR7.4, NFR3.7"

  - id: BR5.4
    statement: PolicyDecision decisionUid globally unique (UUIDv7); timestamp monotonic per (tenantId, clusterId).
    category: validation
    applies_to: [PolicyDecision]
    trigger: "PolicyDecision created"
    logic: "generate UUIDv7 for decisionUid; validate timestamp >= last timestamp for same tenantId/clusterId."
    violation: "Duplicate decisionUid or non-monotonic timestamp; test fails."
    source: "FR7.4, NFR3.7"

  - id: BR5.5
    statement: PolicyDecision queryable via AggregationAPI (Contract 11 sync) and published async to ComplianceMapper (Contract 25).
    category: calculation
    applies_to: [StatusServer, AsyncPublisher]
    trigger: "PolicyDecision created or AggregationAPI query"
    logic: "StatusServer GET /api/v1/security/policy-status returns filtered decisions; AsyncPublisher sends to Kafka topic policy.decisions.async with Contract 25 schema; failures buffered with retry/DLQ."
    violation: "Sync query missing fields or async publish schema mismatch; Contract 11/25 tests fail."
    source: "AC5.4.3, Contract 11, Contract 25"

  - id: BR6.1
    statement: Tenant-scoped SecurityPolicy only evaluates workloads in that tenant's namespaces; cluster-scoped evaluates all.
    category: authorization
    applies_to: [EvaluationPipeline, TenancyManager]
    trigger: "AdmissionReview for workload in tenant namespace"
    logic: "IF policy.scope=Tenant AND policy.tenantRef != workloadTenant THEN skip; IF policy.scope=Cluster THEN evaluate all workloads."
    violation: "Tenant policy evaluates cross-tenant workload or cluster policy skipped; test fails."
    source: "FR7.1, NFR3.2, AC5.1"

  - id: BR6.2
    statement: RBAC enforces tenant operator can manage tenant-scoped policies; cluster-admin manages both.
    category: authorization
    applies_to: [SecurityPolicy, RBAC]
    trigger: "SecurityPolicy CREATE/UPDATE/DELETE request"
    logic: "IF requester has tenant-operator role AND policy.scope=Tenant AND policy.tenantRef=requesterTenant THEN allow; IF requester has cluster-admin THEN allow all; ELSE deny."
    violation: "Tenant operator modifies cluster policy or cross-tenant policy; RBAC test fails."
    source: "NFR3.2, ProjectForbiddenAGPLInOperator"

  - id: BR6.3
    statement: Cross-tenant policy reference forbidden (tenant A cannot reference tenant B's policy).
    category: validation
    applies_to: [SecurityPolicy]
    trigger: "SecurityPolicy CREATE/UPDATE with tenantRef"
    logic: "IF policy.scope=Tenant AND policy.tenantRef != requesterTenant THEN reject; cluster-admin exempt."
    violation: "Cross-tenant reference accepted; test fails."
    source: "NFR3.2"

  - id: BR7.1
    statement: Contract 4: SecurityPolicyEngine registers admission webhooks via OperatorCore (sync).
    category: calculation
    applies_to: [SecurityPolicyController, OperatorCore]
    trigger: "Active SecurityPolicy in scope"
    logic: "IF Active policy exists in scope THEN create/update AdmissionWebhookRegistration with path=/api/v1/admission/security-policy, failurePolicy=Fail, timeout=10s, replicas=2, caBundleRef=operator-core-webhook-ca."
    violation: "Webhook not registered or config mismatch; Contract 4 test fails."
    source: "Contract 4"

  - id: BR7.2
    statement: Contract 5: SPI evaluation endpoint exposed for VulnerabilityGate at /api/v1/policies/{policyId}/evaluate.
    category: calculation
    applies_to: [SPIRouter, HTTPServer]
    trigger: "VulnerabilityGate calls evaluation endpoint"
    logic: "POST /api/v1/policies/{policyId}/evaluate with PolicyEvaluationRequest returns PolicyEvaluationResult; 403 on DENY, 404 on not found, 503 on unhealthy, 504 on timeout."
    violation: "Endpoint missing, wrong response codes, or schema mismatch; Contract 5 test fails."
    source: "Contract 5"

  - id: BR7.3
    statement: Contract 11: Status endpoint exposes policy decisions for AggregationAPI at /api/v1/security/policy-status.
    category: calculation
    applies_to: [StatusServer]
    trigger: "AggregationAPI queries policy status"
    logic: "GET /api/v1/security/policy-status with tenantId/clusterId/since/limit returns policyStatus, policies[], policyDecisions[], conditions[] per Contract 11 schema."
    violation: "Endpoint missing, wrong schema, or missing pagination; Contract 11 test fails."
    source: "Contract 11"

  - id: BR7.4
    statement: Contract 25: PolicyDecision events published to Kafka policy.decisions.async for ComplianceMapper.
    category: calculation
    applies_to: [AsyncPublisher]
    trigger: "PolicyDecision created"
    logic: "Publish PolicyDecision message to Kafka topic policy.decisions.async with AsyncAPI 2.6.0 schema; buffer with retry (max 3, backoff 100ms) and DLQ on exhaustion; never blocks admission."
    violation: "Message schema mismatch, publish blocks admission, or no DLQ; Contract 25 test fails."
    source: "Contract 25"

  - id: BR7.5
    statement: Contract 6: VulnerabilityGatePolicy references SecurityPolicy by policyUid; validated at admission.
    category: validation
    applies_to: [VulnerabilityGatePolicy, SecurityPolicy]
    trigger: "VulnerabilityGatePolicy CREATE/UPDATE"
    logic: "IF VulnerabilityGatePolicy.spec.securityPolicyRef set THEN verify referenced SecurityPolicy exists and is Active; reject if not found or Suspended."
    violation: "Invalid reference accepted or valid reference rejected; Contract 6 test fails."
    source: "Contract 6"

  - id: BR8.1
    statement: Admission webhook P99 latency ≤ 100ms (excluding SPI evaluator time); replicas ≥ 2 for HA.
    category: calculation
    applies_to: [AdmissionWebhook, Deployment]
    trigger: "Load test or production traffic"
    logic: "Webhook deployment replicas=2+; leader election for cache invalidation; P99 measured in CI load test."
    violation: "P99 > 100ms or single replica; performance test fails."
    source: "NFR10.2, NFR2.4"

  - id: BR8.2
    statement: SPI evaluator timeout budget 5s default, 30s max; total admission ≤ 30s.
    category: constraint
    applies_to: [EvaluationPipeline, SPIWrapper]
    trigger: "Admission evaluation starts"
    logic: "Enforce per-evaluator timeout (configurable 5-30s); total pipeline timeout 30s hard limit."
    violation: "Timeout exceeded without fail-closed; test fails."
    source: "NFR3.1, NFR10.2"

  - id: BR8.3
    statement: Policy cache TTL 10s max staleness; invalidated on SecurityPolicy CRUD and evaluator status change.
    category: calculation
    applies_to: [PolicyCache]
    trigger: "SecurityPolicy/Evaluator CRUD or periodic TTL"
    logic: "In-memory LRU cache with policyUid key; broadcast invalidation on CRUD events; periodic sweep every 10s."
    violation: "Stale policy evaluated or cache not invalidated; test fails."
    source: "NFR2.x"

  - id: BR9.1
    statement: Webhook unavailable (all replicas down) → OperatorCore fails closed (no admission path).
    category: validation
    applies_to: [OperatorCore, AdmissionWebhook]
    trigger: "All webhook replicas down"
    logic: "OperatorCore webhook config failurePolicy=Fail ensures no admission path when webhook unreachable."
    violation: "Fail-open when webhook down; test fails."
    source: "NFR2.4, NFR3.1"

  - id: BR9.2
    statement: Audit chain write failure → admission DENIED (never lose audit record).
    category: validation
    applies_to: [AuditWriter, EvaluationPipeline]
    trigger: "PolicyDecision audit write fails"
    logic: "IF anchor chain append fails THEN return DENY with reason 'Audit unavailable'; never allow without audit."
    violation: "Admission allowed without audit record; test fails."
    source: "FR7.4, NFR3.7"

  - id: BR9.3
    statement: Kafka publish failure (Contract 25) → local buffer + retry + DLQ; never blocks admission.
    category: reliability
    applies_to: [AsyncPublisher]
    trigger: "Kafka produce fails"
    logic: "Buffer message in memory (bounded), retry with backoff, move to DLQ after max attempts; admission path continues unaffected."
    violation: "Admission blocked by async publish or message lost; test fails."
    source: "NFR2.x, Contract 25"

  - id: BR10.1
    statement: Configuration defaults: evaluation timeout 5s, max 30s; health check 30s; cache TTL 10s; PodSecurity restricted; ImageProvenance requireSignatures=true/allowUnsigned=false; RegistryAllowlist empty; webhook replicas 2, timeout 10s.
    category: calculation
    applies_to: [OperatorConfig]
    trigger: "OperatorConfig defaulting"
    logic: "Apply defaults when securityPolicyEngine section absent; user values override."
    violation: "Default not applied or user override ignored; test fails."
    source: "R10.1-R10.10"
```

## Rules summary

| Rule | Category | Statement | Source |
|---|---|---|---|
| BR1.1 | validation | Unique name per scope, spec validates against kind | AC5.1.1, FR7.1 |
| BR1.2 | validation | Priority unique per (scope, tenantRef, kind) | AC5.1.1, FR7.1 |
| BR1.3 | calculation | Active policy registers webhook; last removed unregisters | AC5.1.1, FR7.1, Contract 4 |
| BR1.4 | calculation | Version increments on every update for optimistic locking | FR7.1 |
| BR2.1 | validation | Fail-closed on any evaluation error unless policy permits | AC5.1.2, AC5.2.3, FR8.6, NFR3.1, ProjectForbiddenAdmitOnIncompleteCheck |
| BR2.2 | calculation | Priority order evaluation; first Enforce DENY short-circuits | AC5.1.2, FR7.1 |
| BR2.3 | calculation | Audit mode logs violation but allows admission | FR7.4, AC5.4.1 |
| BR2.4 | calculation | Warn mode annotates workload but allows admission | FR7.1 |
| BR2.5 | validation | Per-policy timeout (5s default, 30s max) enforced | NFR3.1, FR8.6 |
| BR2.6 | validation | Unhealthy SPI evaluator triggers fail-closed | AC5.2.3, NFR3.1 |
| BR3.1 | calculation | Secure-by-default policies created at install (system-owned) | AC5.3.1-3, FR7.3, NFR3.5 |
| BR3.2 | constraint | Default PodSecurity restricted enforced unless overridden | AC5.3.1, FR7.3, NFR3.5 |
| BR3.3 | constraint | Default ImageProvenance requires signatures, rejects unsigned | AC5.3.3, FR7.3, NFR3.5 |
| BR3.4 | calculation | RegistryAllowlist tenant > cluster > default; denylist precedence | AC5.3.2, FR7.3 |
| BR4.1 | validation | SPI evaluators implement interface, register at startup | AC5.2.1, FR7.2 |
| BR4.2 | calculation | Built-in evaluators compiled in; external loaded dynamically | AC5.2.1, FR7.2 |
| BR4.3 | validation | Custom evaluator ValidateConfig at policy CREATE/UPDATE | AC5.2.1, FR7.2 |
| BR4.4 | calculation | SPI health check every 30s; unhealthy excluded fail-closed | AC5.2.3, NFR3.1 |
| BR4.5 | validation | Custom evaluator panic recovered → fail-closed | NFR3.1, FR8.6 |
| BR5.1 | calculation | Immutable PolicyDecision per evaluation with all fields | AC5.4.1, AC5.4.3, FR7.4, NFR3.7 |
| BR5.2 | validation | PolicyDecision inputs sanitized (no secrets) | FR7.4, NFR3.3, AC5.4.1 |
| BR5.3 | constraint | Audit anchor chain append-only; UPDATE/DELETE rejected | AC5.4.2, FR7.4, NFR3.7 |
| BR5.4 | validation | decisionUid unique (UUIDv7); timestamp monotonic per tenant/cluster | FR7.4, NFR3.7 |
| BR5.5 | calculation | PolicyDecision queryable via Contract 11 sync, Contract 25 async | AC5.4.3, Contract 11, Contract 25 |
| BR6.1 | authorization | Tenant-scoped policy evaluates only tenant workloads | FR7.1, NFR3.2, AC5.1 |
| BR6.2 | authorization | RBAC: tenant operator manages tenant policies; cluster-admin both | NFR3.2, ProjectForbiddenAGPLInOperator |
| BR6.3 | validation | Cross-tenant policy reference forbidden | NFR3.2 |
| BR7.1 | calculation | Contract 4: Webhook registration via OperatorCore sync | Contract 4 |
| BR7.2 | calculation | Contract 5: SPI evaluation endpoint for VulnerabilityGate | Contract 5 |
| BR7.3 | calculation | Contract 11: Status endpoint for AggregationAPI | Contract 11 |
| BR7.4 | calculation | Contract 25: PolicyDecision async to ComplianceMapper | Contract 25 |
| BR7.5 | validation | Contract 6: VulnerabilityGatePolicy references SecurityPolicy | Contract 6 |
| BR8.1 | calculation | Webhook P99 ≤100ms, replicas ≥2 HA | NFR10.2, NFR2.4 |
| BR8.2 | constraint | SPI timeout 5s/30s; total admission ≤30s | NFR3.1, NFR10.2 |
| BR8.3 | calculation | Cache TTL 10s; invalidated on CRUD | NFR2.x |
| BR9.1 | validation | Webhook down → OperatorCore fails closed | NFR2.4, NFR3.1 |
| BR9.2 | validation | Audit write failure → admission DENIED | FR7.4, NFR3.7 |
| BR9.3 | reliability | Kafka failure → buffer/retry/DLQ; never blocks admission | NFR2.x, Contract 25 |
| BR10.1 | calculation | Configuration defaults as specified | R10.1-R10.10 |