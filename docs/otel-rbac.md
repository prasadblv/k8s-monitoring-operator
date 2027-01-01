# OTel Pipeline RBAC (U4)

The shared operator manager ClusterRole (`operator-core-manager`) carries the
exact U4 least-privilege additions listed in `docs/rbac-matrix.md`. The role is
drift-checked against `config/rbac/role.yaml`, the OLM CSV clusterPermissions
and Helm values (`platform/operator/internal/rbac`).

## U4 manager permissions

| apiGroup/resource | Verbs | Guard |
|---|---|---|
| `monitoring.platform.io/otelcollectors` | get,list,watch,update,patch | OTelCollector controllers |
| `monitoring.platform.io/otelcollectors/status` | get,update,patch | status subresource |
| `monitoring.platform.io/instrumentations` (+ `/status`) | get,list,watch,create,update,patch,delete | Instrumentation controller |
| `monitoring.platform.io/batchjobs` (+ `/status`) | get,list,watch,create,update,patch,delete | BatchJob controller |
| `monitoring.platform.io/tenants` | get,list | read-only authorization for U2 Contract 22/26 attribution |
| `apps/deployments`, `apps/daemonsets`, `apps/statefulsets` | get,list,watch,create,update,patch,delete | owned U4 collector workloads only (owner/label guard `app.kubernetes.io/managed-by=operator-core-u4`) |
| `core/services`, `core/configmaps` | get,list,watch,create,update,patch,delete | owned/consumer CA ConfigMaps guard |
| `networking.k8s.io/networkpolicies` | get,list,watch,create,update,patch,delete | owned per-collector policies guard |
| `core/secrets` | get,create,update only | narrow controller-guarded exception: no list/watch/delete, owner-label + namespace allowlist guard |
| `core/pods`, `core/nodes`, `core/namespaces`, `core/serviceaccounts`, `storage.k8s.io/storageclasses` | get,list,watch | read-only discovery |
| `core/events` | create,patch | events |
| `authentication.k8s.io/tokenreviews`, `authorization.k8s.io/subjectaccessreviews` | create | Contract 10 status authN/authZ |
| `cert-manager.io/certificates` | get,list,watch | read-only cert-manager detection |

The manager and webhook roles also get/update the two U1-owned webhook
configurations with resourceNames scoping: `validatingwebhookconfigurations`
`operator-core-admission` and `mutatingwebhookconfigurations`
`operator-core-instrumentation` (gets the serving certificate CA bundle
published on issue/rotation by U1 `internal/certs` for both).
`discovery.k8s.io/endpointslices` and `coordination.k8s.io/leases` (held by U1
manager only) are explicitly omitted. No wildcards, `deletecollection`,
`cluster-admin` or `escalate`.

## Certificates

`operator-otel-tls` (status API) and `monitoring-kafka-tls` (broker server) are
issued/rotated by U1 `internal/certs` StackCertManager; empty Secret shells are
pre-created by `config/otel/secret.yaml` (kustomize default), Helm bootstrap
and `config/olm/prerequisites.yaml`. Broker client certificates
`monitoring-kafka-client-tls` are namespace-local with Kafka ACLs per principal
(U4 manager all topics; U11 produce `ebpf.profiles`; U13 produce
`cni.csi.metrics`; U10 consume `telemetry.summaries`; U12 consume `cost.metrics`).
The broker CA is distributed as ConfigMap `monitoring-kafka-ca` in consumer
namespaces; private keys never cross namespaces and never appear in logs,
status or events.
