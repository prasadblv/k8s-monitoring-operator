# MonitoringStackManager (U3) — Monitoring Stack, Provisioning and Contract 9 Status API

U3 MonitoringStackManager runs inside the shared OperatorCore manager process
(`platform/operator/internal/monitoring`) and owns:

- `MonitoringStack` validation and managed/attach lifecycle reconciliation;
- hardened managed-stack rendering: separate StatefulSets/Services/ServiceAccounts
  for Prometheus or Mimir (`spec.prometheus.backend`), Loki, Tempo, Grafana and
  Alertmanager, with PDBs, NetworkPolicies and `volumeClaimTemplates`;
- attach-mode validation of existing Grafana/Prometheus-or-Mimir/Loki/Tempo
  endpoints and `monitoring-stack-credentials` Secret references with bounded
  parallel HTTPS probes (no fallback managed deployment);
- TenantQueryProxy Deployment/Service `monitoring-stack-<stack>-tenant-proxy`
  (managed and attach modes) enforcing server-side tenant isolation for
  Grafana datasources and trusting `tenancy-manager` via the rendered tenancy
  CA ConfigMap;
- Grafana datasource/dashboard provisioning with declarative catalog drift
  detection (`Drifted`/`InSync`) via the Grafana HTTPS API;
- per-tenant alerting rules ConfigMap (`monitoring-stack-<stack>-rules`) and
  Alertmanager routing ConfigMap (`monitoring-stack-<stack>-alertmanager-config`);
- the Contract 9 read-only status API `GET /api/v1/monitoring/status` on pod
  port 8446 behind Service `monitoring-stack-manager:8443`.

Grafana is **AGPL** and is deployed only as a separate workload; no Grafana Go
package is imported by the operator binary.

## MonitoringStack CRD (Contract 2 + amendments C2-A1/C2-A2)

`monitoring.platform.io/v1alpha1` `MonitoringStack` (namespaced, shortName `ms`)
keeps all Contract 2 fields/markers and adds:

| Amendment | Field | Rules |
|---|---|---|
| C2-A2 | `spec.prometheus.backend` | enum `prometheus` (default) or `mimir`; Mimir requires operator ConfigMap `mimir.objectStore` (else terminal `MimirObjectStoreMissing`, no Mimir deployed) |
| C2-A1 | `spec.{grafana,prometheus,loki,tempo}.credentialSecretRef` | `{name,key}`; `name` fixed to `monitoring-stack-credentials`; `key` optional and, when set, must equal the component name (`grafana`, `prometheus`, `loki`, `tempo`); Secret lives in the MonitoringStack namespace |

Default component endpoints are required only in `mode: attach` and must be
`https://` URLs with a host, no embedded userinfo and valid optional ports
(1–65535). `prometheus.retentionDays` has minimum 1 (default 30).
`spec.alertingRules` entries are either `AlertingRule` sets (Prometheus
`groups`) or `AlertmanagerConfig` routing declarations.

### Managed mode

- Grafana, Prometheus-or-Mimir, Loki, Tempo and Alertmanager each render as a
  separate StatefulSet/Service/ServiceAccount named
  `monitoring-stack-<stack>-<component>` with its own `volumeClaimTemplates`
  (no standalone PVCs) mounted writable at `/data` (`/var/lib/grafana` for
  Grafana), TLS Secret mount (`monitoring-stack-<stack>-<component>-tls` at
  `/etc/tls`), resources per [`stack-capacity.md`](stack-capacity.md), PDB
  `minAvailable: 1`, pod anti-affinity and non-root/read-only-rootfs security
  contexts.
- Each component ships its own config ConfigMap mounted and referenced by the
  container args so probes, ports and TLS listeners agree: Prometheus
  `monitoring-stack-<stack>-prometheus-config` (`prometheus.yml` with
  `rule_files: /etc/prometheus/rules/*.yaml` + Alertmanager HTTPS target,
  `web-config.yml` TLS server config, `--web.config.file`,
  `--config.file`, `--web.listen-address=:8446`, `--web.enable-lifecycle`,
  probe `/-/ready`); Mimir runs the single-binary `--target=all` topology and
  its `mimir.yaml` renders HTTP 8446 TLS, `ruler.rule_files` and the object
  store configuration from the `mimir.objectStore*` operator settings, with
  the rules ConfigMap mounted at `/etc/mimir/rules`; Loki `loki.yaml` and
  Tempo `tempo.yaml` configure HTTP 8446 TLS with `/ready` probes;
  Alertmanager mounts `monitoring-stack-<stack>-alertmanager-config`
  (`alertmanager.yaml`) at `/etc/alertmanager/config`, its web TLS config at
  `/etc/alertmanager/web`, and every referenced `credentialSecretRef` Secret
  under `/etc/alertmanager/secrets/<name>` matching the receiver credential
  file paths, and runs with `--web.enable-lifecycle` for `/-/reload`.
- Grafana mounts `monitoring-stack-<stack>-grafana-admin` (`admin-user`,
  32-byte random `admin-password`; rotated every 90 days or when missing/short)
  via `GF_SECURITY_ADMIN_PASSWORD__FILE`, runs with
  `automountServiceAccountToken: false` and receives no Kubernetes RBAC.
- Status reports `status.phase` (`Pending`/`Ready`/`Degraded`/`Failed`),
  `observedGeneration`, component endpoints, `readyReplicas`, per-component
  `Component<Name>` conditions and `Ready` condition; Events use PascalCase
  reasons (`StackReady`, `StackDegraded`, `StackFailed`, `ComponentUnavailable`).
- Rendered managed NetworkPolicies include explicit paths for alert delivery
  and telemetry: Alertmanager allows ingress from the stack Prometheus pod and
  from the operator manager pod (`app.kubernetes.io/name=operator-core`,
  `app.kubernetes.io/component=manager` in the operator namespace) on 8446
  for `POST /-/reload`, egress DNS, and egress only to the configured receiver
  destinations (`stack.alertReceiverCIDRs` /
  `stack.alertReceiverNamespaces`); Prometheus egress allows TCP 8446 to the
  stack Alertmanager; managed backends allow ingress on 8446 from manager pods,
  stack Grafana, TenantQueryProxy and U4 OTel collector pods
  (`app.kubernetes.io/name=otel-collector` in any namespace). With receiver routes
  declared and no receiver allowlist configured, the condition
  `AlertReceiverEgressConfigured=False`
  (`AlertReceiverEgressUnconfigured`) records the fail-closed state and no
  non-DNS egress is opened.
- Mimir prerequisite failure (`mimir.objectStore` absent) is terminal phase
  `Failed` with reason `MimirObjectStoreMissing` and deploys no workload.

### Attach mode

- Validates endpoints and `monitoring-stack-credentials` keys
  (`grafana`, `prometheus`, `loki`, `tempo`, optional `ca.crt`) over HTTPS with
  certificate verification (system roots + `ca.crt`), 5s per-endpoint and 10s
  total bounds.
- Success → phase `Ready`, endpoints copied to status (`AttachmentValidated`);
  failure → phase `Failed` with terminal reason `SecretUnavailable`,
  `AuthenticationFailed`, `TLSValidationFailed`, `AttachmentUnreachable` or
  `AttachmentInvalid` and no managed fallback workloads (existing managed
  children are pruned when switching mode).
- Attach mode always renders TenantQueryProxy with attached backend endpoints
  and the attach CA. If no attach Grafana ingress source is configured
  (`stack.attachGrafanaCIDRs`, `stack.attachGrafanaNamespaces`, or
  `stack.attachGrafanaNamespaceLabel: "true"`), the proxy NetworkPolicy has no
  ingress rule and the stack reports `ProxyIngressConfigured=False`
  (`ProxyIngressUnconfigured`), phase `Degraded` fail-closed.

## TenantQueryProxy

Rendered in managed and attach modes as Deployment/Service/ServiceAccount
`monitoring-stack-<stack>-tenant-proxy` (operator-core image
`--mode=tenant-query-proxy`, Service port **443 → targetPort 8447**). The
container args are the defined flags `--mode=tenant-query-proxy`,
`--proxy-listen-address=:8447`, `--proxy-config=/etc/proxy/config.yaml` and
`--proxy-tenancy-ca-file=/etc/proxy/tenancy-ca/ca.crt`; the ConfigMap
`monitoring-stack-<stack>-tenant-proxy-config` carries a single `config.yaml`
key mounted at `/etc/proxy/config.yaml` (mode, stack, namespace, token/CA
Secret names, backend URLs) matching `parseProxyConfig`, and the ConfigMap
`monitoring-stack-<stack>-tenancy-ca` carries `ca.crt` (the operator
`operator-webhook-tls` CA bundle) mounted at `/etc/proxy/tenancy-ca` so scope
calls verify the tenancy-manager serving certificate: 

- validates the per-stack bearer token Secret
  `monitoring-stack-<stack>-tenant-proxy-token` (written only to Grafana
  datasource `secureJsonData`, never forwarded upstream);
- accepts `/tenants/<tenantId>/<backend>/...` for `prometheus`, `loki`, `tempo`;
- resolves tenant scope through U2 Contract 26 (`tenancy-manager` HTTPS API)
  fail-closed; rendered proxy pods carry the pod label
  `app.kubernetes.io/name=monitoring-tenant-proxy`, which
  `config/tenancy/networkpolicy.yaml` admits across namespaces to
  `tenancy-manager` pod port 8445, so MonitoringStack namespaces need no
  `monitoring.platform.io/tenancy-consumer` label (custom policies must keep
  that pod-label peer or label the stack namespaces);
- rejects forged paths (encoded slashes, traversal, invalid tenant/backend),
  unknown tenants and cross-tenant/mismatched `tenantId` matchers;
- injects the canonical `tenantId="<tenantId>"` matcher into PromQL/LogQL and
  `.tenantId = "<tenantId>"` into TraceQL queries before forwarding over TLS
  (per-stack CA in managed mode, attach CA/system roots in attach mode);
- RBAC: own ServiceAccount bound to shared read-only ClusterRole
  `monitoring-stack-tenant-proxy` plus a namespaced Role with `get` on its token
  Secret; NetworkPolicy ingress from stack Grafana pods (managed) or configured
  attach Grafana sources.

## Grafana provisioning and drift

- Starter dashboards (≤9, plus tenant variant, ≤20 combined) are generated
  from U3's own read-only informer cache (Nodes, Namespaces, workloads, Pods,
  Services) gated on `WaitForCacheSync` and stack `Ready`; Pod informer objects
  use the metadata-only transform retaining `ObjectMeta`, `spec.nodeName` and
  `status.phase` only.
- Declarative catalog entries come from `spec.dashboards` (JSON documents or
  starter hierarchy level names). Tenant dashboards must live under folder
  `tenant-<tenantId>` and reference `tenant-<tenantId>-<backend>` datasources;
  cross-tenant references and unknown plugins/datasources are rejected.
- Per tenant/backend datasource `tenant-<tenantId>-<backend>` points at
  `https://monitoring-stack-<stack>-tenant-proxy.<namespace>.svc.cluster.local/tenants/<tenantId>/<backend>`
  with the per-stack bearer token and per-stack CA (`tlsAuthWithCACert`).
- Non-tenant default datasources `prometheus`, `loki` and `tempo` are
  provisioned for enabled backends (managed backend HTTPS endpoints with the
  per-stack CA, or attach endpoints with attach credentials/CA) so every
  starter dashboard datasource reference resolves in the desired catalog.
  Starter dashboards (and tenant starter dashboards) are Prometheus-dependent
  and are omitted when `spec.prometheus.enabled` is false, so a stack with
  Prometheus disabled stays catalog-valid with its enabled backend
  datasources. A dashboard referencing a datasource absent from the desired
  catalog is rejected with `GrafanaProvisioning=False` (`CatalogInvalid`) and
  previous dashboards are preserved.
- `CatalogReconciler` diffs desired vs live Grafana state (via Grafana HTTPS
  API), reports `Drifted` (Event `CatalogDrifted`) while applying and `InSync`
  (Event `CatalogReconciled`) after; manual edits are detected through content
  hashes (`managedHash` for datasources, dashboard payload hash for dashboards)
  and reconciled; managed extras are removed while unmanaged items are left
  alone. Grafana unreachable/5xx → condition `GrafanaProvisioning=False`
  (`GrafanaProvisioningFailed`), phase `Degraded`, retried with backoff.

## Alerting rules and Alertmanager routing

- `spec.alertingRules` is validated before apply: rule syntax (balanced
  delimiters, non-empty alert/expr, basic PromQL checks), `tenantId` required
  and valid, canonical `tenantId` label enforced (no cross-tenant label).
- Applied only as ConfigMap rule files: `monitoring-stack-<stack>-rules` with
  key `<tenantId>.yaml` containing Prometheus `groups`; every rule carries
  `tenantId: <tenantId>` and `managed_by: monitoring-platform-u3`.
- Alertmanager config is rendered into
  `monitoring-stack-<stack>-alertmanager-config` (`alertmanager.yaml`) with a
  per-tenant sub-route matcher `tenantId="<tenantId>"`, `continue: false`,
  receiver names prefixed `tenant-<tenantId>-`, and credentials referenced as
  mounted Secret files (`credentialSecretRef`), never inline secrets.
- Invalid rule/config update is rejected terminally (`ValidationStatus=Invalid`,
  Event `AlertRuleInvalid`/`AlertmanagerConfigFailed`, condition
  `Alerting=False`) and preserves the previously applied ConfigMaps and
  `appliedRuleHash` annotations; no PrometheusRule CRDs are used.
- No synchronous external I/O in the production reconcile loop: `main.go`
  wires the single bounded external I/O executor (queue capacity 1024, 4
  workers, dedup key `<namespace>/<stack>/<jobType>`, per-key serialization,
  round-robin tenant fairness with at most 2 in-flight jobs per tenant,
  jittered exponential backoff capped at 5 minutes) for attach validation,
  Grafana provisioning (`grafana-provisioning`), managed component health
  (`component-health`) and alerting reloads (`alerting-reload-<component>`).
  Provisioning/health jobs are throttled per stack generation for the resync
  interval; attach validation is scheduled only for a new generation (or a
  stale/unsaturated queued attempt) and never flips a settled Ready/Degraded
  phase back to Pending. In attach mode the provisioning drift re-check is
  submitted ahead of the settled-validation early return so attached stacks
  also re-check Grafana drift on each bounded resync. A full queue drops non-blockingly, increments
  `monitoring_external_queue_dropped_total{jobType}` and after 3 consecutive
  drops sets `ExternalQueueSaturated` condition/Event. (Unit tests may omit
  the executor field to exercise the inline path deterministically; production
  wiring always sets it.)
- The controller watches its rendered child kinds (`Owns` StatefulSet,
  Deployment, Service, ConfigMap, PodDisruptionBudget, NetworkPolicy, Role,
  RoleBinding) and schedules a 5-minute bounded resync for readiness,
  credential rotation and drift checks. Secrets are intentionally not watched
  (the manager RBAC grants no cluster-wide Secret list/watch; Secret reads use
  the direct uncached client) and a test asserts every watched kind has RBAC
  get/list/watch with no Secret watch. Credential restart annotations are
  derived deterministically from the generated Secret's `rotated-at`
  timestamp, so a rotation causes exactly one rollout and subsequent
  reconciles leave the pod template unchanged.
- PromQL tenant matcher injection preserves grouping/vector-matching clauses
  (`by(...)`, `without(...)`, `on(...)`, `ignoring(...)`,
  `group_left(...)`, `group_right(...)`) and only injects into metric
  selectors.
- Alerting reloads use `POST /-/reload`; Prometheus and Alertmanager are
  rendered with `--web.enable-lifecycle` so the reload endpoint is accepted.
  Mimir has no HTTP lifecycle reload, so `main.go` treats its reload as a
  no-op and the controller stamps a deterministic `alerting-config-hash`
  rollout annotation on the Mimir StatefulSet when applied rules/Alertmanager
  config changes.

## Contract 9 status API

`GET /api/v1/monitoring/status` on `https://monitoring-stack-manager.svc.cluster.local:8443`
(Service port 8443 → pod listener 8446, TLS-only using Secret
`operator-stack-tls` in `monitoring-system`; see [`stack-tls.md`](stack-tls.md)):

- MonitoringStack CREATE/UPDATE is registered in the
  ValidatingWebhookConfiguration (`config/webhook/webhook.yaml`) alongside the
  U1 tenant CRDs so `AdmissionEvaluator` rejects invalid specs (mode, attach
  endpoint/TLS rules, C2-A1 SecretReference constraints, backend/retention) at
  admission; invalid specs never reach the controller directly.
- Every request requires `Authorization: Bearer <token>`; authentication uses
  Kubernetes `TokenReview` (validating service-account and OIDC JWTs through the
  API server authenticators) and authorization uses `SubjectAccessReview` for
  `list` on `monitoring.platform.io/monitoringstacks`. Missing/invalid token →
  HTTP 401; SAR denial → HTTP 403; TokenReview/SAR backend error → HTTP 503
  `AuthUnavailable` (fail closed); the default authorizer denies everything.
- Response: `{ "stackStatus": "Ready|Degraded|Pending|Unknown", "stacks": [ {
  "name", "mode", "ready", "endpoints": { "grafana", "prometheus", "loki",
  "tempo" } } ], "conditions": [...] }` — no credentials or Secret contents.
  Errors use `{ "code", "message", "requestId", "details" }` with
  `X-Request-Id`.
- Above 200 MonitoringStacks the endpoint does not truncate: HTTP 503
  `TooManyStacks` with message
  `monitoring status supports at most 200 stacks; use filtered endpoints/contact platform`
  and increments `monitoring_status_api_too_many_stacks_total`.
- `stackStatus` is `Degraded` if any stack is `Degraded`/`Failed`, `Ready` when
  all are `Ready`, `Pending` otherwise and `Unknown` with no stacks.
- NetworkPolicy allows pod port 8446 only from `monitoring-system`,
  `observability` and namespaces labelled
  `monitoring.platform.io/monitoring-stack-consumer: "true"`.

## Operator settings ConfigMap

Operator ConfigMap `operator-stack-config` (operator namespace, keys):

| Key | Purpose |
|---|---|
| `mimir.objectStore` | non-empty enables the Mimir backend prerequisite (optional `s3://<bucket>` shorthand) |
| `mimir.objectStore.endpoint` / `.bucket` / `.region` / `.insecure` / `.credentialsSecret` / `.accessKeyIdKey` / `.secretAccessKeyKey` | rendered into `mimir.yaml` `common.storage` S3 configuration (credentials Secret keys exposed as expand-env env vars) |
| `stack.storageClassName` | StorageClass for StatefulSet `volumeClaimTemplates` (default cluster default) |
| `stack.attachEndpointCIDRs` / `stack.attachEndpointNamespaces` | attach endpoint egress allowlist (comma-separated) |
| `stack.attachGrafanaCIDRs` / `stack.attachGrafanaNamespaces` / `stack.attachGrafanaNamespaceLabel` | attach Grafana → proxy ingress allowlist |
| `stack.alertReceiverCIDRs` / `stack.alertReceiverNamespaces` | Alertmanager receiver egress allowlist (fail-closed when receiver routes exist and neither is set) |
| `stack.serviceCIDRs` / `stack.controlPlaneCIDRs` | API server egress ipBlocks in rendered proxy NetworkPolicy |
| `stack.images.<component>` | digest-pinned image override (`grafana`, `prometheus`, `mimir`, `loki`, `tempo`, `alertmanager`, `operator-core`) |

Attach/egress settings are fail-closed: absent configuration produces empty
proxy ingress (`ProxyIngressUnconfigured`) or no attach endpoint egress.

## Observability

Metrics (OD-1, `internal/monitoring/metrics.go`, exposed on the internal
metrics port 8444): `monitoring_stack_reconcile_total{controller,result}`,
`monitoring_stack_reconcile_duration_seconds{controller}`,
`monitoring_stack_phase_total{phase}`, `monitoring_component_ready{component}`,
`monitoring_grafana_provisioning_total{result}`,
`monitoring_catalog_drift{kind}`, `monitoring_alerting_rules_applied_total{result}`,
`monitoring_attach_validation_total{result}`,
`monitoring_status_api_requests_total{code}`,
`monitoring_status_api_request_duration_seconds`,
`monitoring_status_api_too_many_stacks_total`,
`monitoring_worker_queue_depth{queue}`, `monitoring_external_queue_depth{queue}`,
`monitoring_external_queue_dropped_total{jobType}`,
`monitoring_starter_dashboard_provision_seconds`,
`monitoring_cache_size{kind}`, `monitoring_cache_sync_duration_seconds`,
`monitoring_tenant_proxy_requests_total{result}`,
`monitoring_tenant_proxy_denied_total{reason}`,
`monitoring_entity_tls_cert_expiry_seconds{kind,component}` (populated from
the Contract 9 status certificate and per-stack component/proxy leaf Secrets;
bounded labels only). The manager cache registers the metadata-only transforms
for Pods (ObjectMeta + `spec.nodeName` + `status.phase`), Nodes (metadata +
`NodeReady` condition), Namespaces (metadata + `status.phase`) and
Deployments/StatefulSets/DaemonSets (metadata + replica counts) via
`managerCacheOptions`; retaining the discovery fields keeps U1
DiscoverySnapshot node/namespace status intact.

Structured logs are secret-free (`observability.Redact`); every reconcile
emits one outcome line with component/controller/stack/namespace/durationMs.
Events: `StackReady`, `StackDegraded`, `StackFailed`, `ComponentUnavailable`,
`AttachmentValidated`, `AttachmentInvalid`, `AttachmentUnreachable`,
`AuthenticationFailed`, `GrafanaProvisioningFailed`, `CatalogDrifted`,
`CatalogReconciled`, `AlertRuleApplied`, `AlertRuleInvalid`,
`AlertmanagerConfigApplied`, `AlertmanagerConfigFailed`,
`ExternalQueueSaturated`.
