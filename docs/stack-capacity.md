# Monitoring Stack Capacity and Component Overhead (U3)

U3 renders managed-stack components with the resource requests/limits and
StatefulSet `volumeClaimTemplates` below for the baseline of **500 nodes /
15,000 pods / 50,000 samples/s per cluster** (ten clusters = ten independent
per-cluster operator installations, each sized as below).

## Managed component sizing

| Component | Workload | Replicas | CPU request / limit | Memory request / limit | Storage per replica (`volumeClaimTemplates`) |
|---|---|---|---|---|---|
| Grafana (separate AGPL workload) | StatefulSet `monitoring-stack-<stack>-grafana` | 2 | 100m / 500m | 128Mi / 512Mi | 10Gi |
| Prometheus (default backend) | StatefulSet `monitoring-stack-<stack>-prometheus` | 2 | 500m / 2 | 1Gi / 4Gi | 250Gi at 30-day retention (proportional to `spec.prometheus.retentionDays`, minimum 1Gi) |
| Mimir (`prometheus.backend=mimir`) | StatefulSet `monitoring-stack-<stack>-prometheus` (slot keeps component name `prometheus`) | 3 | 500m / 2 | 1Gi / 4Gi | 200Gi per ingester replica + external S3-compatible object store prerequisite (`mimir.objectStore`) |
| Loki | StatefulSet `monitoring-stack-<stack>-loki` | 2 | 250m / 1 | 512Mi / 1Gi | 100Gi |
| Tempo | StatefulSet `monitoring-stack-<stack>-tempo` | 2 | 250m / 1 | 512Mi / 1Gi | 100Gi |
| Alertmanager | StatefulSet `monitoring-stack-<stack>-alertmanager` | 2 | 50m / 200m | 64Mi / 256Mi | 5Gi |
| TenantQueryProxy | Deployment `monitoring-stack-<stack>-tenant-proxy` | 2 | 50m / 200m | 64Mi / 256Mi | none |

Notes:

- All managed StatefulSets carry a PodDisruptionBudget `minAvailable: 1` and
  preferred pod anti-affinity across nodes. The TenantQueryProxy Deployment
  also has `minAvailable: 1` and anti-affinity.
- Every component runs non-root with a read-only root filesystem, dropped ALL
  capabilities, RuntimeDefault seccomp (and AppArmor where supported by the
  workload), digest-pinned images from the U15 offline bundle, and no
  `:latest` tags.
- Grafana runs with `automountServiceAccountToken: false` and receives no
  Kubernetes RBAC.
- Storage is created by the StatefulSet controller from `volumeClaimTemplates`
  using the cluster default StorageClass (or `stack.storageClassName`); U3 has
  no `persistentvolumeclaims` RBAC and creates no standalone PVCs.
- Prometheus storage scales linearly with retention:
  `ceil(250Gi * retentionDays / 30)`, minimum 1Gi per replica (30 days = 250Gi,
  7 days = 59Gi, 1 day = 9Gi).
- Mimir requires an external S3-compatible object store configured in operator
  ConfigMap `operator-stack-config`: `mimir.objectStore` enables the backend
  (optional `s3://<bucket>` shorthand), with `mimir.objectStore.endpoint`,
  `mimir.objectStore.bucket`, `mimir.objectStore.region`,
  `mimir.objectStore.insecure`, `mimir.objectStore.credentialsSecret`,
  `mimir.objectStore.accessKeyIdKey` and `mimir.objectStore.secretAccessKeyKey`
  rendered into `mimir.yaml` (`common.storage.backend: s3`). When missing the
  stack reports terminal condition `MimirObjectStoreMissing` and no Mimir
  workload is deployed. U3 does not provision a shared filesystem or object
  store. The Mimir workload runs the single-binary `--target=all` topology so
  query, rule evaluation (`ruler.rule_files`) and storage modules are active.

## Shared operator manager pod budget

U3 controllers run inside the shared U1 OperatorCore manager Deployment. The
budget applies to the whole manager pod per replica (U1 + U2 + U3 controllers):

| State | CPU | Memory |
|---|---|---|
| Idle (no reconcile, warm caches) | ≤ 100m | ≤ 192Mi |
| Steady state (500 nodes / 15k pods / 200 stacks / 2,000 dashboards / 100 rule sets) | ≤ 250m | ≤ 512Mi |
| Peak (pod churn 1,000 events/min for 5m) | ≤ 500m | ≤ 768Mi |

Manager Deployment requests are 250m / 512Mi and limits 500m / 768Mi (chart
values `manager.resources`; manifests `config/manager/manager.yaml`). The Pod
informer cache uses the metadata-only transform retaining only `ObjectMeta`,
`spec.nodeName` and `status.phase`; Nodes retain metadata plus the `NodeReady`
condition and Namespaces retain metadata plus `status.phase` (the fields U1
discovery reads); Deployments/StatefulSets/DaemonSets keep metadata + replica
counts. These transforms are registered on the manager cache through
`managerCacheOptions` in `cmd/manager/main.go`; Pod-to-node assignment and
phase for starter dashboards come from those retained fields while all
quantitative graphs query Prometheus. The U3 controller does not watch Secrets
because the manager RBAC grants no cluster-wide Secret list/watch.

## Attachment-mode overhead

Attach mode renders only:
- TenantQueryProxy Deployment (2 replicas × 50m/64Mi request, 200m/256Mi limit)
  and its Service/ServiceAccount/PDB/NetworkPolicies/RBAC;
- one token Secret (`monitoring-stack-<stack>-tenant-proxy-token`), the
  proxy config ConfigMap and the tenancy CA ConfigMap
  (`monitoring-stack-<stack>-tenancy-ca`).

It never deploys Grafana/Prometheus/Loki/Tempo/Alertmanager workloads and never
falls back to a managed stack when validation fails.

## Validation

The capacity table is enforced by unit tests over the rendered objects
(`platform/operator/internal/monitoring/render_test.go`,
`bdd_monitoring_test.go`): replicas, requests/limits, storage sizes,
retention-proportional Prometheus storage, Mimir 3-ingester sizing and PDB
`minAvailable: 1`.
