# NFR Design — Security (u1-operator-core)

## Sources
- [performance-requirements] NFR Requirements — performance-requirements.md (NFR1, NFR10)
- [security-requirements] NFR Requirements — security-requirements.md (NFR3.1–NFR3.7, NFR9.2, NFR9.4, NFR7.4)
- [scalability-requirements] NFR Requirements — scalability-requirements.md (NFR5.1, NFR1.5, NFR1.6)
- [reliability-requirements] NFR Requirements — reliability-requirements.md (NFR2.1–NFR2.4, NFR12.1–NFR12.2)
- [observability-requirements] NFR Requirements — observability-requirements.md (NFR4.1–NFR4.4, NFR2.5)
- [tech-stack-decisions] NFR Requirements — tech-stack-decisions.md (NFR6, NFR8, NFR7.3, NFR10.1)
- [functional-spec] Functional Design — functional-spec.md (WF-1, WF-3, WF-5, WF-8, SM-4)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1–4, 6, 7, 28; project.md Forbidden/Mandated)

## Security architecture

### SD-1 — Trust boundaries and transport security
- **Boundaries:** (1) Kubernetes API server ↔ operator controllers (in-cluster TLS/ServiceAccount identity), (2) API server ↔ admission webhook server (TLS with CA bundle and `failurePolicy: Fail`), (3) operator components ↔ internal metrics/health endpoints (bound to localhost/cluster-internal with TLS where exposed beyond loopback), (4) operators/CLI/dashboard consumers ↔ U7 AggregationAPI external ingress (TLS at ingress; U1 only supplies read-only status Contract 7), (5) operator ↔ secrets/KMS/Vault.
- **TLS everywhere:** all inter-component and external endpoints use TLS; admission webhook serves HTTPS only with certificate rotation. Certificate issuance/rotation uses cert-manager when present, or controller-runtime/self-managed cert rotation (generated CA + leaf certs stored in Kubernetes Secrets and auto-renewed before expiry). No plaintext fallback listener for admission.
- **Secrets:** credentials/tokens/certificate keys stored in Kubernetes Secrets/Vault/KMS; never hardcoded in code/manifests; secret rotation supported; secrets never appear in logs, Events, conditions, error messages, or API responses (redaction middleware). Use immutable/least-privilege Secret access and avoid mounting unnecessary secrets.

### SD-2 — Authentication and authorization
- Controllers authenticate with dedicated least-privilege ServiceAccounts; no cluster-admin binding for normal operation. Each controller's `Role`/`ClusterRole` is generated from the documented component × resource × verb RBAC matrix; CI fails if generated RBAC and matrix differ (BR7.1–BR7.2).
- Admission request authentication is enforced by the Kubernetes API server; the webhook authenticates the API server caller by TLS server-certificate validation against the configured `caBundle` (Kubernetes admission webhook client config supplies no client certificate for mTLS) and relies on NetworkPolicy/Service identity confinement for caller reachability; it rejects malformed AdmissionReview payloads. Kubernetes ServiceAccount tokens with audience/CA verification apply to any service-to-service call; user/tenant identities via kubeconfig/OIDC are handled at U7/U2 boundaries (U1 does not authorize end users directly).
- Port/adapter import boundary enforced by architecture test: core imports no concrete adapter or cloud-provider SDK (NFR8.4); plugins/adapters are referenced only through interfaces.
- Validation at boundaries: kubebuilder validation markers on CRDs + validating webhooks for cross-field/immutability rules; controller code trusts validated values; all external input (webhook payloads, CRD specs, labels/annotations) validated/sanitized; no panic on malformed input.
- Network policy: ship deny-by-default NetworkPolicy templates where CNI supports it, allowing only required ports/paths (API server to webhook, metrics scrape, DNS/API egress).

### SD-3 — Fail-closed admission and mandatory audit
- Admission evaluation enforces `failurePolicy: Fail`; incomplete/unavailable/timeout evaluation → deny; handler deadline strictly below `timeoutSeconds` (performance design PD-2) so the deny and audit record are returned before the webhook deadline where possible; if API server times out, `failurePolicy: Fail` denies.
- Every allow and every deny writes an immutable `AuditDecisionRecord` (ADMISSION_ALLOW / ADMISSION_DENY) with actor, subject, policyId if any, reason, timestamp, outcome; audit write failure blocks allow (deny fail-closed) and emits a condition. Records live in U1's append-only operator decision log as per-replica hash-chain segments (`replicaId`, `segmentSequence`, previous digest) with periodic leader-elected signed anchors for tamper-evidence across active replicas (RD-5); retention default ≥90 days, configurable and exportable (NFR3.7/NFR9.2); no secret values in audit fields.
- Explicit deletion requires `deletionReason` + `deletionConsequencesAcknowledged` on `OperatorConfig`; U1 lifecycle controller persists an immutable `AuditDecisionRecord` before deletion proceeds (BR5.3).

### SD-4 — Supply chain and CI security gates
- CI gates block merge/release on Critical/High: secret scanning (including pre-commit), SAST (`gosec` / static analysis), SCA dependency scanning (`govulncheck` + lockfile audit), IaC/Kubernetes manifest scanning (`kubeconform`, `kube-linter`, custom policy checks), container image scanning, SBOM generation (SPDX/CycloneDX) attached to release image, image signing + provenance attestation, license compatibility gate (permissive allowlist; AGPL never in operator binary; Grafana separate service only).
- Exceptions require checked-in justification + owner + expiry; expired exceptions fail CI. `SECURITY.md` documents private disclosure channel and CVE patch targets (Critical/High ≤7 days, others ≤30 days) with exception process.
- Images pinned by digest, no `latest`; base images minimal/distroless, non-root user, read-only root filesystem, dropped capabilities, seccomp/AppArmor; no hardcoded secrets; multi-stage builds; build provenance recorded (Contract 28).

### SD-5 — Audit, compliance, and data minimisation
- `AuditDecisionRecord` is U1 operator decision evidence; U14 ComplianceMapper's `AuditRecord` is the compliance trail entity; U1 does not invent a U14 contract; records are immutable, hash-chained, queried/exported via Kubernetes API/export endpoint, retained ≥90 days default.
- Data minimisation: collect/store only CRD metadata, cluster identity, workload metadata, decision reasons/inputs needed for audit/status; redact sensitive data before storage; never copy secrets/credentials into audit/status.
- Compliance mapping inputs (SOC 2/ISO 27001/PCI DSS/HIPAA/GDPR/CCPA/FedRAMP/CMMC) are supplied to U14; platform supplies evidence, customer certifies (NFR9.1).
- Posture-scanning friendliness: standard TLS endpoints, authenticated metrics, no undocumented privileged access, minimal attack surface; scan findings tracked/remediated (NFR3.6).
- Error/condition messages actionable and secret-free (NFR7.4): what failed, why, next action; structured redaction filter and tests.

## Verification matrix
- Unit tests: RBAC matrix drift, input validation, error classification, secret redaction, hash-chain tamper detection, audit write failure fail-closed.
- envtest/webhook tests: TLS handshake, `failurePolicy: Fail`, malformed AdmissionReview denial, audit record written for allow/deny, deadline enforcement.
- Manifest/CI tests: generated vs matrix RBAC, `kubeconform`/`kube-linter`, `hadolint`, `actionlint`, secret scan, SBOM/signature presence, license gate, distroless/non-root/read-only assertions.
- Air-gapped k3d test: no external network calls during install/refresh; TLS cert rotation without internet.
