# Operator Core RBAC Matrix

This matrix is the source of truth for U1 OperatorCore least-privilege RBAC.
`platform/operator/internal/rbac` parses the table below and compares it with
`config/rbac/role.yaml`, the OLM CSV `clusterPermissions`, and the Helm RBAC
values; CI fails if anything drifts from the matrix (BR7.1, BR7.2, AC4.6.1,
AC4.6.2). No component binds `cluster-admin`, no rule grants wildcard resources
or verbs, and every Secret/ConfigMap/ValidatingWebhookConfiguration rule is
scoped with `resourceNames`.

Format: `| Component | apiGroup/resource | Verbs | Scope | Resource names |`.
`-` in the resource-names column means the rule is scoped by resource type
(not by object name).

| Component | apiGroup/resource | Verbs | Scope | Resource names |
|---|---|---|---|---|
| manager | monitoring.platform.io/operatorconfigs | get,list,watch | cluster | - |
| manager | monitoring.platform.io/operatorconfigs/status | get,update,patch | cluster | - |
| manager | monitoring.platform.io/managedclusters | get,list,watch | cluster | - |
| manager | monitoring.platform.io/managedclusters/status | get,update,patch | cluster | - |
| manager | monitoring.platform.io/discoverysnapshots | get,list,watch,create,update,patch | cluster | - |
| manager | monitoring.platform.io/discoverysnapshots/status | get,update,patch | cluster | - |
| manager | monitoring.platform.io/upgraderecords | get,list,watch | cluster | - |
| manager | monitoring.platform.io/upgraderecords/status | get,update,patch | cluster | - |
| manager | monitoring.platform.io/crdversions | get,list,watch | cluster | - |
| manager | monitoring.platform.io/admissionwebhookregistrations | get,list,watch,create,update,patch | cluster | - |
| manager | monitoring.platform.io/auditdecisionrecords | create,get,list,watch | cluster | - |
| manager | monitoring.platform.io/auditanchors | create,get,list,watch | cluster | - |
| manager | monitoring.platform.io/tenants | get,list,watch,update,patch | cluster | - |
| manager | monitoring.platform.io/tenants/status | get,update,patch | cluster | - |
| manager | monitoring.platform.io/namespacemappings | get,list,watch,create,update,patch,delete | cluster | - |
| manager | monitoring.platform.io/namespacemappings/status | get,update,patch | cluster | - |
| manager | monitoring.platform.io/ebpfagentpolicies | get,list,watch,create,update,patch | cluster | - |
| manager | monitoring.platform.io/ebpfagentpolicies/status | get,update,patch | cluster | - |
| manager | monitoring.platform.io/monitoringstacks | get,list,watch,update,patch | cluster | - |
| manager | monitoring.platform.io/monitoringstacks/status | get,update,patch | cluster | - |
| manager | monitoring.platform.io/otelcollectors | get,list,watch,update,patch | cluster | - |
| manager | monitoring.platform.io/otelcollectors/status | get,update,patch | cluster | - |
| manager | monitoring.platform.io/instrumentations | get,list,watch,create,update,patch,delete | cluster | - |
| manager | monitoring.platform.io/instrumentations/status | get,update,patch | cluster | - |
| manager | monitoring.platform.io/batchjobs | get,list,watch,create,update,patch,delete | cluster | - |
| manager | monitoring.platform.io/batchjobs/status | get,update,patch | cluster | - |
| manager | monitoring.platform.io/vulnerabilitygatepolicies | get,list,watch | cluster | - |
| manager | monitoring.platform.io/securitypolicies | get,list,watch,create | cluster | - |
| manager | monitoring.platform.io/securitypolicies/status | get,update,patch | cluster | - |
| manager | monitoring.platform.io/securitypolicyevaluators | get,list,watch | cluster | - |
| manager | monitoring.platform.io/securitypolicyevaluators/status | get,update,patch | cluster | - |
| manager | core/nodes | get,list,watch | cluster | - |
| manager | core/namespaces | get,list,watch | cluster | - |
| manager | core/pods | get,list,watch | cluster | - |
| manager | core/services | get,list,watch,create,update,patch,delete | cluster | - |
| manager | core/serviceaccounts | get,list,watch,create,update,patch,delete | cluster | - |
| manager | core/secrets | get,update | cluster | operator-webhook-tls,operator-audit-anchor-signing-key |
| manager | core/secrets | get,create,update | cluster | - |
| manager | core/configmaps | get,update | cluster | operator-audit-anchor-public-keys |
| manager | core/configmaps | get,list,watch,create,update,patch,delete | cluster | - |
| manager | admissionregistration.k8s.io/validatingwebhookconfigurations | get,update | cluster | operator-core-admission |
| manager | admissionregistration.k8s.io/mutatingwebhookconfigurations | get,update | cluster | operator-core-instrumentation |
| manager | core/events | create,patch | cluster | - |
| manager | core/resourcequotas | get,list,watch,create,update,patch,delete | cluster | - |
| manager | core/limitranges | get,list,watch,create,update,patch,delete | cluster | - |
| manager | rbac.authorization.k8s.io/rolebindings | get,list,watch,create,update,patch,delete | cluster | - |
| manager | rbac.authorization.k8s.io/clusterroles | bind | cluster | view,edit,admin |
| manager | rbac.authorization.k8s.io/clusterroles | bind | cluster | monitoring-stack-tenant-proxy |
| manager | rbac.authorization.k8s.io/roles | get,list,watch,create,update,patch,delete | cluster | - |
| manager | authentication.k8s.io/tokenreviews | create | cluster | - |
| manager | authorization.k8s.io/subjectaccessreviews | create | cluster | - |
| manager | apps/deployments | get,list,watch,create,update,patch,delete | cluster | - |
| manager | apps/statefulsets | get,list,watch,create,update,patch,delete | cluster | - |
| manager | apps/daemonsets | get,list,watch,create,update,patch,delete | cluster | - |
| manager | storage.k8s.io/storageclasses | get,list,watch | cluster | - |
| manager | coordination.k8s.io/leases | get,list,watch,create,update,patch | cluster | - |
| manager | cert-manager.io/certificates | get,list,watch | cluster | - |
| manager | policy/poddisruptionbudgets | get,list,watch,create,update,patch,delete | cluster | - |
| manager | networking.k8s.io/networkpolicies | get,list,watch,create,update,patch,delete | cluster | - |
| webhook | monitoring.platform.io/auditdecisionrecords | create,get,list,watch | cluster | - |
| webhook | monitoring.platform.io/managedclusters | get,list,watch | cluster | - |
| webhook | monitoring.platform.io/discoverysnapshots | get,list,watch | cluster | - |
| webhook | monitoring.platform.io/tenants | get,list,watch | cluster | - |
| webhook | monitoring.platform.io/namespacemappings | get,list,watch | cluster | - |
| webhook | monitoring.platform.io/ebpfagentpolicies | get,list,watch | cluster | - |
| webhook | monitoring.platform.io/monitoringstacks | get,list,watch | cluster | - |
| webhook | monitoring.platform.io/otelcollectors | get,list,watch | cluster | - |
| webhook | monitoring.platform.io/instrumentations | get,list,watch | cluster | - |
| webhook | monitoring.platform.io/batchjobs | get,list,watch | cluster | - |
| webhook | monitoring.platform.io/vulnerabilitygatepolicies | get,list,watch | cluster | - |
| webhook | monitoring.platform.io/securitypolicies | get,list,watch | cluster | - |
| webhook | core/secrets | get | cluster | operator-webhook-tls |
| webhook | admissionregistration.k8s.io/validatingwebhookconfigurations | get,update | cluster | operator-core-admission |
| webhook | admissionregistration.k8s.io/mutatingwebhookconfigurations | get,update | cluster | operator-core-instrumentation |
| tenant-proxy | monitoring.platform.io/monitoringstacks | get,list,watch | cluster | - |
| tenant-proxy | monitoring.platform.io/namespacemappings | get,list,watch | cluster | - |
| tenant-proxy | monitoring.platform.io/tenants | get,list,watch | cluster | - |

## Notes

- `secrets` access is scoped with `resourceNames`: the manager gets/updates only
  `operator-webhook-tls` (self-managed certificate rotation, leader-elected) and
  `operator-audit-anchor-signing-key` (persistent anchor signing key); the
  webhook role only gets `operator-webhook-tls` for serving TLS and never writes
  Secrets. `configmaps` access is scoped to
  `operator-audit-anchor-public-keys`. `validatingwebhookconfigurations`
  get/update is scoped to `operator-core-admission` (CA bundle publication).
- `create` is not granted on `secrets`, `configmaps` or
  `validatingwebhookconfigurations` because Kubernetes RBAC cannot combine
  `resourceNames` with `create` (and list/watch cannot be resource-name
  scoped). The three named objects are pre-created by the install manifests:
  `config/manager/bootstrap.yaml` (kustomize), the Helm chart's
  `templates/bootstrap.yaml` (which preserves data on upgrade via `lookup`), and
  `config/olm/prerequisites.yaml` (applied by the OLM installer before the CSV
  starts). The operator only updates those existing objects in place; if an
  object is missing the operator fails closed with an actionable authorization
  error instead of creating a cluster-wide object.
- Audit records (`auditdecisionrecords`, `auditanchors`) are create/read only:
  the operator never updates or deletes them.
- U2 TenancyManager additions (BR6.1, BR6.3): the manager reconciles
  `tenants`, `namespacemappings`, `ebpfagentpolicies` and their status
  subresources, tenant namespace-scoped `rolebindings`, `resourcequotas` and
  `limitranges`. `delete` is granted only on the U2-owned child kinds
  (`namespacemappings`, `rolebindings`, `resourcequotas`, `limitranges`) for
  cleanup and explicit audited deletion; it is never granted on namespaces,
  workloads, tenant data, audit records or other user resources. The webhook
  role only reads `namespacemappings`/`ebpfagentpolicies`/`tenants` for
  admission validation. `clusterroles` `bind` is scoped by `resourceNames` to
  `view`, `edit`, `admin` only (no `escalate`, no privileged administrator
  binding). The scope API authenticates and authorizes via
  `tokenreviews`/`subjectaccessreviews` `create` only. No rule grants
  `cluster-admin`, wildcards or `deletecollection`.
- The manager reads other units' CRDs only for the read-only Contract 7 status
  projection; it never writes them. A `Forbidden` list error is surfaced, never
  silently treated as an empty optional collection.
- The webhook component only serves admission decisions (writing mandatory
  audit records) and the read-only status endpoint.
- `Forbidden`/`Unauthorized` API errors are recorded as terminal conditions and
  Events with no indefinite retry (BR7.3).

## U3 MonitoringStackManager rules

- U3 adds the manager rules above for MonitoringStack reconciliation (status
  subresource, child workloads/services/configmaps/serviceaccounts, PDBs,
  NetworkPolicies, roles/rolebindings, and `bind` on the pre-created shared
  read-only ClusterRole `monitoring-stack-tenant-proxy`). `delete` is limited
  to U3-owned child kinds (`deployments`, `statefulsets`, `services`,
  `configmaps`, `serviceaccounts`, `poddisruptionbudgets`, `networkpolicies`,
  `roles`, `rolebindings`), all gated at runtime by the controller's owner/label
  guard (`app.kubernetes.io/managed-by=operator-core-u3`,
  `monitoring.platform.io/stack=<stack>`); the guard refuses to update or
  delete any object missing both markers. `delete` is never granted on
  Secrets, namespaces, tenant data or audit records.
- `secrets` exception: the manager's `get,create,update` rule without
  `resourceNames` is a narrow documented exception for controller-generated
  per-stack Secrets (`monitoring-stack-<stack>-grafana-admin`,
  `monitoring-stack-<stack>-tenant-proxy-token`, the per-stack CA
  `monitoring-stack-<stack>-ca` and component/proxy TLS leaves
  `monitoring-stack-<stack>-<component>-tls`) whose names cannot be
  enumerated; it grants no `list`, `watch` or `delete` and every write goes
  through the controller's namespace/label/owner guard. The scoped
  `resourceNames` Secrets rule stays in place for the U1/U2 named Secrets.
  Because there is no cluster-wide Secret `list`/`watch`, the MonitoringStack
  controller does not register an `Owns` Secret watch; Secret reads use the
  direct uncached client and rotation is detected on the bounded resync. A
  test asserts every watched child kind is covered by RBAC verbs and that
  Secrets are never watched.
- `configmaps` full access is required for U3-owned per-stack ConfigMaps
  (`monitoring-stack-<stack>-rules`, `monitoring-stack-<stack>-alertmanager-config`,
  `monitoring-stack-<stack>-tenant-proxy-config`,
  `monitoring-stack-<stack>-tenancy-ca`, component config ConfigMaps) and is
  controller label/owner guarded; no access is granted to unrelated ConfigMaps
  by the controller guard.
- The shared ClusterRole `monitoring-stack-tenant-proxy` is read-only (tenants,
  namespacemappings, monitoringstacks get/list/watch). Each stack's
  TenantQueryProxy ServiceAccount is bound to it by a controller-rendered
  RoleBinding, and receives its per-stack token Secret read through a
  controller-rendered namespaced Role with `resourceNames`
  `monitoring-stack-<stack>-tenant-proxy-token`.
