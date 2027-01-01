# Admission: Fail-Closed with Mandatory Audited Decisions

## Contract

- Endpoint: `POST /api/v1/admission/validate` on `https://operator-core:8443`
  (Contract 4).
- Webhook registration (`config/webhook/webhook.yaml`) sets
  `failurePolicy: Fail`, `timeoutSeconds: 10` (max 30), and at least two
  replicas of the admission Deployment, with a PodDisruptionBudget
  `minAvailable: 1` and rolling updates `maxUnavailable: 0`.
- **No workload is ever admitted when a security-gate check cannot complete**
  (project `Forbidden` rule; AC1.4.3).
- Every allow and every deny writes an immutable `AuditDecisionRecord`
  (`ADMISSION_ALLOW` / `ADMISSION_DENY`) with a reason **before** the response
  is returned. This includes every malformed `AdmissionReview` deny (wire-level
  HTTP 400 and handler-level nil request / missing uid): those write an
  `ADMISSION_DENY` record with synthetic subject `malformed AdmissionReview`,
  actor `unknown`, policy id `MalformedAdmissionReview` and the redacted reason
  before the deny/400 is returned. If the audit record cannot be written, the
  handler decision is a deny with reason `AuditWriteFailed` (wire 400 paths
  still return 400 but mark the tracker unhealthy and log the failure).
  Protocol rejections for a wrong HTTP method (405) or unsupported content type
  (415) are not admission decisions and are not audited.

## Handler flow (`internal/admission/handler.go`)

1. Wire validation (`wire.go`): malformed JSON, wrong `apiVersion`/`kind`,
   missing `request`/`uid` and body read/empty failures write an
   `ADMISSION_DENY` audit record (synthetic subject `malformed AdmissionReview`)
   then return HTTP 400 with a redacted `ErrorResponse`; unsupported methods or
   content types return HTTP 405/415 without an admission decision record.
2. One request deadline is derived from `timeoutSeconds` with a safety margin
   (`budget = timeout - clamp(10%, 100ms..2s)`, max timeout 30s, strictly below
   `timeoutSeconds`). Evaluation gets `budget - auditReserve` (25% of budget
   reserved for audit) and its context deadline is enforced even if an
   evaluator ignores cancellation; the mandatory audit append runs with only
   the remaining time up to that same request deadline (never a fresh budget),
   so evaluation + audit append + response stay strictly inside
   `timeoutSeconds`.
3. A bounded LRU/TTL decision cache (default 30s, 1024 entries) may serve
   repeated identical requests; cached decisions are still audited. When the
   evaluator implements `ports.PolicyVersionProvider`, its policy version is
   part of the cache key so a policy or vulnerability-DB version change
   invalidates cached decisions immediately; otherwise the bounded 30s TTL is
   the accepted cache lifetime for policy changes.
4. The `ports.DecisionEvaluator` port is called. A nil evaluator, error,
   timeout or panic is a fail-closed deny (`EvaluationFailed` /
   `EvaluationTimeout`).
5. Before returning, the handler appends an `AuditDecisionRecord`:
   - `ADMISSION_ALLOW` / outcome `Approved` for allows
   - `ADMISSION_DENY` / outcome `Rejected` for denies
   - actor from `userInfo.username`, subject `operation resource/ns/name`,
     policyId from the evaluation result, reason redacted via
     `internal/observability.Redact`.
6. If the audit append fails, the response is rewritten to a deny with
   `Result.Reason=AuditWriteFailed`, `Result.Code=500`, the audit-health tracker
   is marked unhealthy (readiness `/readyz` reflects it), and a redacted
   `AuditWriteFailed` log/event is produced.

## Audit integrity (`internal/audit`)

- Each replica appends synchronously to its own hash-chain segment
  (`replicaId`, monotonically increasing `segmentSequence`).
- Digest: `sha256(previousDigest + "|" + canonicalJSON(entry fields))`;
  first entry links to `sha256("genesis|" + replicaId)`.
- The leader-elected anchor controller (every 30s) seals segment heads into
  Ed25519-signed `AuditAnchor` objects. Anchors are append-only and idempotent.
  The signing key is persisted in the `operator-audit-anchor-signing-key`
  Secret (reused across restarts and leader failover) and its public key is
  published in the `operator-audit-anchor-public-keys` ConfigMap keyed by the
  stable key id recorded in each anchor's `signedBy`.
- `VerifyChain`, `VerifyAnchors`, `VerifyStore` detect modified entries,
  reordered/missing entries, broken links, tampered signatures, anchors
  referencing missing entries and duplicate anchors. `Keyring.VerifyByID`
  verifies anchors signed by any published key id, including anchors sealed by
  a previous leader or before a restart. `audit_tamper_detected_total`
  increments on detection.
- Records and anchors are persisted as Kubernetes objects
  (`AuditDecisionRecord`, `AuditAnchor`) with create/read-only RBAC; attempts to
  overwrite with different content fail with `ErrImmutableRecord`.
- Retention defaults to 90 days (minimum enforced); export is JSON lines.
- `AuditDecisionRecord` is U1's operator decision evidence and is distinct from
  U14 ComplianceMapper's `AuditRecord`; no cross-unit forwarding contract is
  invented here.

## Webhook TLS and CA bundle

- The self-managed CA + leaf (or cert-manager Secret) is stored in the
  pre-created `operator-webhook-tls` Secret. Only the leader-elected replica
  may issue or rotate it (the webhook-only role never rotates); every serving
  replica reloads the shared Secret on a short reconcile loop (default 10s)
  instead of waiting for an hourly tick.
- On rotation the new bundle retains the previous CA in its `ca.crt` while the
  previous leaf is still valid, and `WebhookCAPublisher` publishes the union of
  the supplied CA set and any still-registered CAs into the
  `operator-core-admission` ValidatingWebhookConfiguration's
  `clientConfig.caBundle`. During the overlap window the registered caBundle
  verifies both old leaves (replicas not yet reloaded) and the new leaf, and a
  stale replica or syncer can never remove the new CA. `config/webhook/webhook.yaml`
  ships no placeholder `caBundle`.
- A periodic syncer reloads the shared certificate state (never pinning only its
  own process CA), checks the registered CA against the serving certificate CA,
  and publishes additively when stale. It reports `WebhookCABundle` on
  `OperatorConfig`: `True/Synced` when the registered caBundle includes the
  serving CA set, or `False` with reason `WebhookCABundleMissing` /
  `WebhookCABundleStale` / `WebhookCABundleSyncFailed` plus a Warning Event when
  the webhook registration is missing or the CA cannot be published. Admission
  stays fail-closed (`failurePolicy: Fail`) throughout (WF-1, BR4.3).

## Failure modes

| Situation | Result |
|---|---|
| Evaluator returns deny | deny 403, `ADMISSION_DENY` audited |
| Evaluator error / unavailable / panic | deny 500 `EvaluationFailed`, audited |
| Evaluator exceeds handler budget | deny 504 `EvaluationTimeout`, audited |
| Audit store write fails for an allow or deny | deny 500 `AuditWriteFailed`; readiness unready |
| Malformed AdmissionReview (wire, HTTP 400) | HTTP 400 `ErrorResponse`, `ADMISSION_DENY` audited with synthetic subject `malformed AdmissionReview` |
| Wrong method (405) / unsupported content type (415) | protocol error, not an admission decision, not audited |
| Malformed AdmissionReview (semantic, e.g. bad operation or nil/empty uid) | deny 400 `Malformed`, audited |
| API server cannot reach any replica | `failurePolicy: Fail` denies |
| Webhook registration missing / caBundle missing or stale | `WebhookCABundle=False` terminal condition + Warning Event; admission fails closed until CA is published |
| One replica restarts during rollout | remaining replica(s) keep serving (`replicas >= 2`, PDB, `maxUnavailable: 0`) |
| Leader rotates certificate | leader writes new CA+leaf (retaining previous CA while old leaf is valid); all replicas reload within the reload period; caBundle accepts previous and new CA during the overlap |

## Tests

- Unit: `platform/operator/internal/admission/admission_test.go`
  (allow/deny audited, evaluator error/timeout/panic/nil fail-closed, audit
  failure denies, secret redaction, cache hit/miss/TTL, policy-version cache
  invalidation, worst-case evaluation+audit deadline, deadline derivation,
  malformed wire requests audited as `ADMISSION_DENY` with synthetic subject
  (and protocol 405/415 not audited), malformed-deny audit-failure handling,
  read-only status endpoint, two-replica availability).
- Unit: `platform/operator/internal/audit/audit_test.go` (hash chain, tamper
  detection, timestamp-tolerant idempotent replay, anchors, persistent signing
  key across restart/failover, keyring verification by key id, KubeStore
  immutability, retention, JSONL export).
- Unit: `platform/operator/internal/certs/certs_test.go` (CA bundle injection on
  issue and rotation, installed caBundle verifies the served leaf, two
  Managers sharing one Store across rotation where both leaves verify against
  the registered caBundle after the switch, stale syncer/publish cannot drop
  the new CA or flip back to the old CA, missing / stale / update-failure
  conditions and events).
- Integration (envtest): `platform/operator/internal/controller/integration_test.go`
  (`TestIntegrationWebhookAdmissionMandatoryAuditAndFailClosed`).
- E2E: `platform/operator/test/e2e/run.sh` (fail-closed admission, audit
  records present, anchor sealed).
