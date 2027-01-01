# Functional Design — Questions (u3-monitoring-stack-manager)

## Sources
- [unit-of-work] Units Generation — unit-of-work.md (U3 MonitoringStackManager)
- [unit-of-work-story-map] Units Generation — unit-of-work-story-map.md (US2.1–US2.4)
- [stories] User Stories — stories.md (AC2.1.1–AC2.4.3)
- [requirements] Requirements Analysis — requirements.md (FR3, FR16.1, NFR6.7)
- [components] Domain Design — components.md (MonitoringStackManager)
- [contract-summary] Contract Design — contract-summary.md (Contracts 2 and 9)

## Confirmed context
- US2.1–US2.4 map to U3; US2.5 CNI/CSI adapters are U13, US2.6 FinOps is U12.
- MonitoringStack CRD schema is Contract 2 (`monitoring.platform.io/v1alpha1`, namespaced, required spec.mode managed/attach); status fields phase Pending/Ready/Degraded/Failed, observedGeneration, endpoints, readyReplicas, conditions.
- Grafana is AGPL and always deployed as a separate service/deployment; never linked into operator binary (project.md Forbidden, FR16.1).
- Contract 9 exposes read-only status metadata API at `monitoring-stack-manager.svc.cluster.local:8443` for U7.
- U4 OTelPipeline owns collector/pipeline; U2 owns tenancy/scope; U3 provides stack/dashboard/alerting capability.

---

## Q1. Managed vs attach stack provisioning model

- **A. Managed mode deploys separate Kubernetes workloads for Grafana, Prometheus/Mimir, Loki, Tempo; attach mode validates endpoints/credentials and deploys none; no fallback stack on failed attach.**
- **B. Managed mode deploys components inside the operator Deployment; attach mode deploys local fallback if unreachable.**
- **C. Single combined monolithic monitoring Deployment for all components.**
- **X.** Other (please specify)

[Answer]: 1

## Q2. Grafana integration and AGPL boundary

- **A. Grafana deployed/attached only as a separate Deployment/Service with its own ServiceAccount; U3 provisions datasources/dashboards over Grafana HTTP API using Secret-referenced credentials; operator binary/dashboard build never imports or links Grafana/AGPL code.**
- **B. Embed Grafana as a Go library in the operator binary.**
- **C. Require users to configure Grafana manually with no API provisioning.**
- **X.** Other (please specify)

[Answer]: 1

## Q3. Dashboard/datasource catalog and drift model

- **A. Declarative Git-managed catalog reconciled idempotently to Grafana via API; drift detected/reported (Drifted→InSync) and corrected; starter dashboards auto-provisioned per discovery hierarchy with tenant-scoped filtering and drill-down.**
- **B. One-time dashboard provisioning only; no drift detection/reconciliation.**
- **C. Dashboard definitions stored only inside operator code, not Git-managed.**
- **X.** Other (please specify)

[Answer]: 1

## Q4. Alerting and tenant isolation model

- **A. Per-tenant AlertingRule sets validated (promtool/rule parser) before tenant-namespaced apply; invalid rules rejected terminal leaving active rules unchanged; Alertmanager routes/receivers isolated per tenant with Secret-referenced credentials; alerts fire/route within evaluation window.**
- **B. Global alerting rules shared by all tenants with no per-tenant validation.**
- **C. Use external hosted alerting service only; no Alertmanager config management.**
- **X.** Other (please specify)

[Answer]: 1
