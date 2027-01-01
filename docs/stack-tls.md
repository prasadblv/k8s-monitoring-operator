# Stack TLS Certificates and Rotation (U3)

All monitoring stack endpoints are TLS-only. U3 consumes certificate
references through the `StackCertManager` port, mounts the resulting Secrets,
and provides the production `LocalStackCertManager` implementation
(`internal/monitoring/stack_certs.go`, wired in `cmd/manager/main.go`) that
issues and rotates per-stack self-signed CA and ECDSA P-256 leaf Secrets.
Certificate material is never written into MonitoringStack status, Events,
logs or error strings.

## Contract 9 status API certificate

| Property | Value |
|---|---|
| Secret | `operator-stack-tls` in `monitoring-system` (`tls.crt`, `tls.key`, `ca.crt`) |
| Service | `monitoring-stack-manager.monitoring-system:8443` → pod `8446` |
| SANs | `monitoring-stack-manager`, `monitoring-stack-manager.monitoring-system`, `monitoring-stack-manager.monitoring-system.svc`, `monitoring-stack-manager.monitoring-system.svc.cluster.local` |
| Manager | U1 `internal/certs` (`certs.Manager`, leader-elected rotation, optional cert-manager Secret) |
| Reload | every replica reloads the Secret every 10s (`serve.DefaultReloadPeriod`) |
| Failure mode | missing/expired/unparseable certificate ⇒ listener refuses connections (no plaintext fallback); readiness fails until a valid certificate is present |

Bootstrap: `config/manager/bootstrap.yaml`, Helm
`templates/bootstrap.yaml` (lookup-preserved) and OLM
`config/olm/prerequisites.yaml` pre-create an empty `operator-stack-tls`
Secret shell so named updates work on install and upgrade.

The manager wires the listener on the dedicated pod port **8446**
(`--monitoring-api-bind-address=:8446`, default) via
`monitoring.NewStatusCertManager(...)`, keeping the contracted Service port
8443 unchanged.

## Managed-stack certificates (StackCertManager / LocalStackCertManager)

Per stack in the MonitoringStack namespace:

| Secret | Keys | SANs |
|---|---|---|
| `monitoring-stack-<stack>-ca` | `ca.crt` | per-stack CA (10-year), reused for all component leaves, Grafana datasource CA (`tlsAuthWithCACert`) and U4 exporter configs |
| `monitoring-stack-<stack>-<component>-tls` (component ∈ `prometheus`, `loki`, `tempo`, `grafana`, `alertmanager`) | `tls.crt`, `tls.key`, `ca.crt` | `<name>`, `<name>.<namespace>`, `<name>.<namespace>.svc`, `<name>.<namespace>.svc.cluster.local` where `<name> = monitoring-stack-<stack>-<component>` |
| `monitoring-stack-<stack>-tenant-proxy-tls` | `tls.crt`, `tls.key`, `ca.crt` | `monitoring-stack-<stack>-tenant-proxy`, `.<namespace>`, `.<namespace>.svc`, `.<namespace>.svc.cluster.local` (proxy SANs appear only in this leaf) |

- The Prometheus/Mimir slot always uses component name `prometheus` (DNS/SAN
  `monitoring-stack-<stack>-prometheus.<namespace>.svc.cluster.local`) whether
  the backend is Prometheus or Mimir.
- The per-stack CA is a 10-year ECDSA P-256 CA Secret
  (`ca.crt` + `ca.key`); component/proxy leaves are 90-day ECDSA P-256
  certificates signed by that CA with SANs matching `ComponentDNSNames`.
- `LocalStackCertManager.EnsureStackCertificates` runs on every reconcile
  (including the bounded 5-minute resync), verifies the stored CA/leaf
  material against the clock and required SANs, and rotates any leaf entering
  the 30-day renewal window (or all leaves when the CA rotated). Secrets are
  written through the manager's direct client with U3 ownership labels and the
  MonitoringStack owner reference; the existing Secret is left unchanged while
  valid. Certificate key material is never logged or written to status.
- Deployment/Service/ServiceAccount names are
  `monitoring-stack-<stack>-<component>`; endpoint URLs and Grafana datasources
  use `monitoring-stack-<stack>-<component>.<namespace>.svc.cluster.local`.
- U3 mounts the Secrets and records condition `Certificates=True`
  (`CertificatesReferenced`) once the references are established.
  `StackCertManager` failures surface as reconcile errors (retried); the
  ReferenceOnly fallback remains for inline renderer unit tests. Because the
  manager RBAC grants no cluster-wide Secret `list`/`watch`, the controller
  does not watch Secrets; rotation is observed through the bounded resync and
  direct (uncached) Secret reads.

## Attach mode and TenantQueryProxy

- Attach endpoints must be `https://` and are verified against system roots
  plus the optional `ca.crt` key in `monitoring-stack-credentials`; plain
  `http://` is rejected at admission/validation (`TLSRequired`).
- The attach-mode TenantQueryProxy mounts `ca.crt` from
  `monitoring-stack-credentials` (optional Secret volume) to verify attached
  backend certificates; managed mode mounts the per-stack CA Secret and its
  own proxy leaf.
- The proxy accepts TLS on port 8447 using
  `monitoring-stack-<stack>-tenant-proxy-tls`; Grafana datasources verify the
  proxy hostname against the per-stack CA (`tlsAuthWithCACert`).
- The proxy trusts the internal tenancy-manager serving certificate through the
  per-stack ConfigMap `monitoring-stack-<stack>-tenancy-ca` (`ca.crt`, copied
  from the operator `operator-webhook-tls` CA bundle), mounted at
  `/etc/proxy/tenancy-ca` and passed as
  `--proxy-tenancy-ca-file=/etc/proxy/tenancy-ca/ca.crt`. The proxy's scope
  TLS client verifies `tenancy-manager:8443` against that CA instead of relying
  on system roots.

## Verification

Covered by `platform/operator/internal/monitoring/status_api_test.go`
(SAN set, Secret keys, TLS handshake with CA verification and SNI, refusal
before certificate issue, CA reload), `secrets_test.go` (certificate reference
names/SANs, rotation cadence and no-leak), `stack_certs_test.go` (production
CA/leaf issuance, SANs, 90d/10y lifetimes, renewal-window leaf rotation and
foreign-secret guard), `cmd/manager/main_test.go` (production wiring creates
mounted Secrets; tenancy CA ConfigMap/flag reaches the proxy), `render_test.go`
(mounted TLS Secrets per component/proxy) and `attach_test.go` (HTTPS-only, CA
trust, wrong-CA rejection).
