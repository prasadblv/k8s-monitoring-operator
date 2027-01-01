# NFR Requirements — Security (u3-monitoring-stack-manager)

## Sources
- [functional-spec] Functional Design — functional-spec.md (u3-monitoring-stack-manager workflows WF-1..WF-5, state machines SM-1..SM-3)
- [rules] Functional Design — rules.md (BR1.1–BR4.3)
- [requirements] Requirements Analysis — requirements.md (NFR1–NFR12)
- [contract-summary] Contract Design — contract-summary.md (Contracts 2, 9, 3/4/7/8/10/22/26 cross-unit boundaries)

## Requirements
| ID | Requirement | Target / rule | Verification | Source |
|---|---|---|---|---|
| NFR3.1 | Fail-closed validation and attach auth | Invalid MonitoringStack/mode/endpoints/credential refs rejected at admission/terminal condition; invalid attach credentials/secret refs fail closed with clear condition and no fallback stack; Grafana/API auth failures never bypass tenant scoping | Negative admission/envtest tests; no fallback component creation test | NFR3.1, BR2.2 |
| NFR3.2 | Least-privilege RBAC, status API authorization, and tenant isolation | No cluster-admin binding; U3 RBAC least privilege for monitoringstacks, provisioned resources, Grafana API secrets (resourceNames), Nodes/Namespaces/workloads/Pods read-only informers; Grafana deployment separate ServiceAccount; Contract 9 status API requires bearer/OIDC authentication, read authorization via Kubernetes RBAC/SubjectAccessReview, returns HTTP 401 unauthenticated and 403 fail-closed on authorization failure, and responses/errors contain no secrets; tenant dashboards/rules/AlertmanagerConfig enforce scope (AlertmanagerConfig MUST include required `tenantId=$tenantId` route matcher and reject cross-tenant routes); dashboards/rules/routes never leak cross-tenant data | RBAC matrix drift tests; status API 401/403 fail-closed tests; tenant-isolation dashboard/rule/AlertmanagerConfig route tests; AGPL/import boundary test | NFR3.2, FR5.5, FR16.1 |
| NFR3.3 | TLS and secret handling | TLS-only status API listener mapped to `monitoring-stack-manager` Service port 8443 with TLS certificate SANs for `monitoring-stack-manager.<namespace>.svc[.cluster.local]`, issued/rotated by U1 shared cert manager (`internal/certs` shared Secret or cert-manager when detected; U3 reloads rotated cert); operator→Grafana HTTP API and operator→attach Grafana/Prometheus/Loki/Tempo endpoints MUST use HTTPS with certificate verification (documented condition if a managed in-cluster component uses non-TLS with explicit spec flag); managed Prometheus/Mimir/Loki/Tempo inter-component/query endpoints TLS enabled by default via chart-generated certs; attach credentials resolved from Kubernetes Secrets via SecretReference (Contract 2 amendment C2-A1) and never stored in spec/status/logs/events; no hardcoded credentials | TLS handshake tests (status listener + Grafana/attach stubs), cert rotation reload test, 401/403 negative tests, secret-leak tests, schema/field review | NFR3.3 |
| NFR3.7 | Auditability of configuration changes | Stack changes/alerting rule changes/drift remediation recorded in Kubernetes Events/conditions and immutable audit hook via U1/U14 where configured; no secret material in audit details | Event/audit hook tests | NFR3.7 |
| NFR9.4 | Data minimisation/redaction | Only stack metadata/endpoints/health/status stored; credentials redacted from errors/logs/events; no telemetry payload retained by U3 | Schema review + redaction tests | NFR9.4 |
| NFR7.4 | Actionable secret-free errors | Invalid attach endpoints/credentials, invalid rules/dashboard catalog, Grafana errors produce clear condition/Event naming cause and next action; never secret values | Error-path tests + redaction checks | NFR7.4, BR2.2, BR4.2 |
| NFR10.1 | OSS license compliance/AGPL boundary | Grafana (AGPL) deployed only as separate service/deployment; never linked/imported into operator binary or dashboard build; permissive allowlist enforced at CI/release | License/import/binary scan; manifest test | NFR10.1, FR16.1, project.md Forbidden |

## Threat considerations
- Grafana API credentials, Alertmanager receiver credentials and attach endpoint credentials come from Kubernetes Secrets referenced by SecretReference; no plaintext in CRDs/status/events/logs.
- Tenant-scoped dashboards/rules/AlertmanagerConfig routes must include tenant filter/matcher; cross-tenant provisioning or query paths fail close (BR2.3, BR3.3).
- Attach mode must never silently deploy a fallback stack when endpoints/credentials are invalid; failure is terminal and visible.
- U3 does not load or execute arbitrary dashboard JSON/plugins from untrusted sources without validating schema; Grafana provisioning is API-only over TLS.
- Grafana admin API and the Contract 9 status API exposed only via in-cluster Services with NetworkPolicy restricting ingress to approved consumers (U7/API/metrics consumers); no public ingress; operator never embeds Grafana binary or AGPL libraries.
- Status API and managed component endpoints are protected by TLS, authenticated/authorized per request, and emit secret-free errors only.
