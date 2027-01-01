# Contract 7 — Read-Only Operator Status API

`GET /api/v1/operator/status` on `https://operator-core:8443`.

- **Read-only**: only `GET` is accepted. Other methods return
  `405 Method Not Allowed` with `Allow: GET` and never call the status
  provider. Responses set `Cache-Control: no-store` and `X-Request-Id`.
- **Path-routed on port 8443** alongside `POST /api/v1/admission/validate`
  (Contracts 4 and 7 share `https://operator-core.svc.cluster.local:8443`).
- **No secrets**: the projection includes CRD names/namespaces/phase, cluster
  identity/status, workload metadata and conditions; no Secret data, tokens,
  credentials or object bodies are exposed.
- **No cross-cluster writes**: `StatusProjector` only performs `List`/`Get`
  calls against the local cluster.

## Response shape

```json
{
  "operatorVersion": "0.1.0-alpha.1",
  "operatorStatus": "Ready",
  "leader": true,
  "observedGeneration": 1,
  "clusterId": "cluster-001",
  "aggregationApiVersion": "monitoring.platform.io/v1alpha1",
  "crdObjects": {
    "tenants": [{"name": "t1", "phase": "Active", "observedGeneration": 1}],
    "monitoringStacks": [],
    "otelCollectors": [],
    "securityPolicies": [],
    "vulnerabilityGatePolicies": [{"name": "gate", "phase": "Active", "severity": "HIGH"}]
  },
  "clusters": [{"clusterId": "cluster-001", "name": "cluster", "status": "Ready", "aggregationApiVersion": "monitoring.platform.io/v1alpha1"}],
  "workloads": [{
    "clusterId": "cluster-001", "tenantId": "tenant-1", "namespace": "tenant-a",
    "name": "web", "pod": "", "replicas": "2", "ready": "2/2 ready",
    "cpu": "250m", "mem": "256Mi", "risk": "low"
  }],
  "conditions": [{"type": "Ready", "status": "True", "reason": "Reconciled", "message": "..."}]
}
```

Required top-level fields (`operatorStatus`, `crdObjects`, `clusters`,
`workloads`, `conditions`) are always present as non-null values. `clusterId`
and `aggregationApiVersion` are additive read-only fields exposing the
one-operator-per-cluster identity and API version (BR6.1 / AC1.6.1).

## Implementation

- Projection: `platform/operator/internal/controller/projection.go`
  (`StatusProjector.GetOperatorStatus`, `DefaultCRDObjectLister`).
- HTTP handler: `platform/operator/internal/admission/status.go`.
- Wiring: `platform/operator/cmd/manager/main.go`.

## Error responses

| Status | Body code | Cause |
|---|---|---|
| 405 | `MethodNotAllowed` | Non-GET method |
| 503 | `ServiceUnavailable` | No status provider configured |
| 503 | `StatusUnavailable` | Projection failed (message redacted) |

## Tests

- `platform/operator/internal/admission/admission_test.go`:
  `TestStatusEndpointReadOnlyGET`, `TestStatusEndpointErrorPaths`.
- `platform/operator/internal/controller/controller_test.go`:
  `TestStatusProjectorReadOnlyProjection`, `TestStatusProjectorEmptyAndOptionalCRDs`,
  `TestStatusProjectorErrorPaths`, `TestStatusProjectorSelectsNamedClusterAndLatestSnapshot`.
- `platform/operator/internal/contracts/contracts_test.go`:
  `TestOperatorStatusContract7Shape`.
