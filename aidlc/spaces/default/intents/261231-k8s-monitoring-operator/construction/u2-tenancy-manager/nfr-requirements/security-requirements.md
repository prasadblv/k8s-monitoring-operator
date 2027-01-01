# NFR Requirements — Security (u2-tenancy-manager)

## Sources
- [functional-spec] Functional Design — functional-spec.md (u2-tenancy-manager workflows WF-1..WF-7, state machines SM-1..SM-3)
- [rules] Functional Design — rules.md (BR1.1–BR8.3)
- [requirements] Requirements Analysis — requirements.md (NFR1–NFR12)
- [contract-summary] Contract Design — contract-summary.md (Contracts 1, 8, 11, 12, 16, 22, 26)

## Requirements
| ID | Requirement | Target / rule | Verification | Source |
|---|---|---|---|---|
| NFR3.1 | Fail-closed tenant validation and isolation enforcement | Invalid Tenant, ambiguous namespace ownership/mapping, missing/invalid deletion decision ref: reject at admission validation with clear reason and no partial state; admission/quota validation fails closed | Negative admission/envtest tests; no partial objects created | NFR3.1, BR1.2, BR2.2, BR3.3 |
| NFR3.2 | Least-privilege RBAC and tenant role mapping | No cluster-admin binding; documented component×resource×verb matrix CI drift check; viewer read-only, operator operational writes, admin tenant/RBAC/policy/quota management; denied-by-default where supported; hardened controller images (via U1/U15) | RBAC matrix drift tests; viewer write denied test; role change next-request test; tenant isolation tests | NFR3.2, FR6.1–FR6.4, BR6.1–BR6.3, BR7.1–BR7.3 |
| NFR3.3 | TLS and secret handling | Tenant/RBAC/retention data never contains credentials; secret references via Kubernetes Secrets/Vault/KMS; no hardcoded credentials; controller API calls TLS in-cluster | Secret scan, schema/field review, TLS client tests | NFR3.3 |
| NFR3.7 | Auditable deletion/RBAC decisions | Explicit tenant-data deletion and RBAC/role changes recorded in immutable audit record with reason (via U1/U14 audit mechanisms); waiver/bypass visible | Audit record tests for explicit deletion and RBAC changes | NFR3.7, BR3.3, BR7.1 |
| NFR9.2 | Audit retention ≥90 days default, configurable, immutable/exportable | Retained by U14/U1 audit stores; U2 references immutable decision IDs; retention ≥90 days default | Retention config check; audit record reference test | NFR9.2 |
| NFR9.3 | Per-tenant retention and deletion | Tenant per-signal metrics/logs/traces retention configurable (min 1 day), deletion request/status/erasure handoff Contract 26; right-to-erasure scope handed to U14 | Retention/deletion workflow tests; Contract 26 response tests | NFR9.3, FR15.3, BR3.2/BR3.3 |
| NFR9.4 | Data minimisation | Store only tenant/RBAC/quota/retention metadata; redact sensitive values before status/conditions; no secrets in status/events | Schema review + secret-leak tests | NFR9.4 |
| NFR7.4 | Actionable secret-free errors | Conditions/events/API errors state what failed, why, next step; no secret contents | Error path tests + redaction checks | NFR7.4, BR6.3 |

## Threat considerations
- Multi-tenant isolation (BR5.1–BR5.3) tested across Grafana/API/CLI/chatbot; unscoped queries rejected (fail closed).
- Namespace mapping conflict cannot hijack another tenant's namespace; owned precedence authoritative.
- Suspend/delete cannot lead to silent data loss; explicit deletion requires immutable audited record.
- RBAC roles keep least privilege; viewer denied writes/admin; eBPF agent isolated from operator RBAC (US5.5 policy).
