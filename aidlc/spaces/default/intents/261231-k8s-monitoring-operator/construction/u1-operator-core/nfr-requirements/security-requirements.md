# NFR Requirements — Security (u1-operator-core)

## Sources
- [functional-spec] Functional Design — functional-spec.md (WF-1, WF-3, WF-5, WF-8, SM-4)
- [rules] Functional Design — rules.md (BR1.1–BR1.10, BR3.4, BR4.3, BR5.3, BR7.1–BR7.3)
- [requirements] Requirements Analysis — requirements.md (NFR3, NFR7.4, NFR9.2, NFR9.4; FR6.1, FR7.4, FR7.5, FR15.5, FR16.1)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1–4, 6, 7, 28; project.md Forbidden/Mandated)

## Requirements

| ID | Requirement | Target / rule | Verification | Source |
|---|---|---|---|---|
| NFR3.1 | Fail-closed admission and mandatory auditable decision reason | If any security-gate check cannot complete, deny (never allow/open); every allow and deny records an `AuditDecisionRecord` (ADMISSION_ALLOW/ADMISSION_DENY) with reason before response; audit-write failure blocks allow | Negative tests: evaluator unavailable/timeout/error → deny + audit record; project.md Forbidden/Mandated conformance tests | NFR3.1, NFR3.7, FR7.3, FR7.4, BR4.3, SM-4 |
| NFR3.2 | Least-privilege RBAC and hardened workloads | No cluster-admin binding for normal operation; each controller ServiceAccount bound only to watched resources/verbs; documented component×resource×verb matrix with CI drift failure; minimal/distroless images, non-root, read-only root filesystem, dropped capabilities, seccomp/AppArmor; denied-by-default network policies where supported | CI RBAC test + matrix drift check; manifest scan/pod spec assertions; `hadolint`/`kube-linter`/`kubeconform`; envtest forbidden-action tests | NFR3.2, FR6.1, FR7.5, BR1.2, BR1.3, BR7.1–BR7.3 |
| NFR3.3 | TLS everywhere and secret management | All inter-component and external communication uses TLS; webhook/internal certs issued and rotated automatically (cert-manager optional or controller-runtime/self-managed cert rotation); secrets stored in Kubernetes Secrets/Vault/KMS with rotation support; no hardcoded credentials; no secrets in logs/events/conditions/errors | TLS handshake tests; cert rotation test; secret-leak scan on repo and test captures; manifest secret review | NFR3.3, FR7.5, BR1.3, BR3.4 |
| NFR3.4 | Full CI supply-chain security gate set | Secret scanning, SAST, dependency/SCA scanning, IaC/Kubernetes manifest scanning, container image scanning, SBOM generation (SPDX/CycloneDX), image signing and provenance attestation, license compatibility gate; Critical/High findings block merge/release; exceptions carry justification + owner + expiry and auto-expire | CI policy checks; pipeline gate test with seeded findings; SBOM/signature verification; license-gate test; no `latest` tags | NFR3.4, NFR10.1, C-10, BR1.5–BR1.8 |
| NFR3.5 | Vulnerability disclosure and CVE response targets | `SECURITY.md` with private disclosure channel; Critical/High patched within 7 days; others within 30 days; documented exception process | Repository artifact check; dependency-update automation (Renovate weekly; security immediate); patch SLA dashboard/issue tracking | NFR3.5, team-practices |
| NFR3.6 | Testable with cyber-security intelligence / posture-scanning tools | Operator components expose standard endpoints/metrics and can be scanned by posture tools; findings tracked and remediated; no undocumented privileged access; eBPF agent separately scoped if present (not in U1 core) | Posture scan in CI/staging; scan report retained; no Critical/High unresolved | NFR3.6, FR7.6, team-practices |
| NFR3.7 | Audit completeness and immutability of security decisions | Security-gate and policy decisions always auditable with recorded reason; operator `AuditDecisionRecord` immutable/tamper-evident, retained ≥90 days and exportable; waiver/bypass visible in audit reporting | Audit record schema/tamper-evidence test; retention config check; audit export test; audit-write failure fail-closed test | NFR3.7, NFR4.3, NFR9.2, FR15.2, BR4.3, BR5.3 |
| NFR9.2 | Audit retention ≥ 90 days default, configurable per tenant/cluster, immutable and exportable | Operator decision audit log retained ≥90 days default; configurable; exportable in machine-readable format; tamper-evident | Retention configuration test; export round-trip test; tamper detection test | NFR9.2, FR15.2 |
| NFR9.4 | Data minimisation | Collect/store only telemetry and metadata needed for stated purposes; no secrets in operator audit/status; sensitive fields redacted before storage | Schema/field review; log/condition/Event secret-scan tests | NFR9.4, FR15.5 |
| NFR7.4 | Actionable error messages without secrets | Conditions/Events/API errors state what failed, why, and what to do next; never leak vault/KMS tokens/credentials | Error-path tests + redaction checks; review checklist | NFR7.4, BR3.4 |

## Threat considerations (STRIDE summary)
- **Spoofing:** webhook/API callers authenticated by Kubernetes API server/mTLS/OIDC; ServiceAccount tokens short-lived and rotated; no anonymous admin endpoints.
- **Tampering:** admission and lifecycle decisions write immutable audit records; generated manifests checked against fingerprints; CRD schema validation prevents unvalidated fields.
- **Repudiation:** every allow/deny and explicit deletion carries an actor-bearing auditable record with reason (NFR3.7, NFR9.2).
- **Information disclosure:** no secrets in logs/events/conditions/errors; least-privilege RBAC limits read scope; TLS everywhere; eBPF privilege isolated to a separately scoped agent (not U1 core).
- **Denial of service:** bounded admission timeout fails closed; rate limits/backoff on transient errors; leader election prevents split-brain controllers; multi-replica admission availability.
- **Elevation of privilege:** no cluster-admin binding for normal operation; RBAC matrix drift fails CI; controllers never execute arbitrary user commands; validation at admission boundaries (`+kubebuilder:validation` markers).

## Compliance alignment for U1
- OperatorCore supplies tamper-evident audit/evidence inputs for SOC 2 / ISO 27001 / PCI DSS / HIPAA / GDPR/CCPA / FedRAMP/CMMC mappings owned by U14; certification remains the customer's responsibility (NFR9.1).
- `AuditDecisionRecord` is U1 operator decision evidence; U14 `AuditRecord` is the compliance trail entity owned by ComplianceMapper.
- All source code and dependencies follow Apache-2.0 + permissive allowlist; AGPL components such as Grafana remain separately deployed and never linked into the operator binary (project.md Forbidden).
