# NFR Requirements — Reliability (u3-monitoring-stack-manager)

## Sources
- [functional-spec] Functional Design — functional-spec.md (u3-monitoring-stack-manager workflows WF-1..WF-5, state machines SM-1..SM-3)
- [rules] Functional Design — rules.md (BR1.1–BR4.3)
- [requirements] Requirements Analysis — requirements.md (NFR1–NFR12)
- [contract-summary] Contract Design — contract-summary.md (Contracts 2, 9, 3/4/7/8/10/22/26 cross-unit boundaries)

## Requirements
| ID | Requirement | Target / behaviour | Verification | Source |
|---|---|---|---|---|
| NFR2.1 | Stack management availability | >=99.9% monthly availability for stack controller/status API as part of operator control plane (U1 manager HA replicas/leader election; PDBs); managed component availability reported via health/conditions | Multi-replica failover test; readiness checks | NFR2.1 |
| NFR2.3 | Graceful degradation and data preservation | Component failure yields Degraded/Failed with per-component health while healthy components continue; invalid attach/rule/catalog changes never destroy existing healthy stack/rules/dashboards; transient errors requeue with backoff jitter cap 5m | Chaos/restart tests; invalid apply preserves existing rules/dashboards; suspend/attach failure tests | NFR2.3, BR1.1, BR2.2, BR4.2 |
| NFR2.4 | Leader election/stateless controllers | U3 controllers run under operator manager leader election; no single point of failure; admission/status API fails closed when unavailable | Leader failover tests; webhook/API negative tests | NFR2.4 |
| NFR2.5 | Health and error metrics | U3 controller health/error-rate metrics exposed; readiness excludes failed controller sync; stack component health/readyReplicas in status | Metric/readiness envtest | NFR2.5 |
| NFR12.1 | Upgrade preserves stack state | Operator upgrade preserves MonitoringStack CRs, dashboards/rules/status, attach endpoints and existing component deployments with no manual migration | Upgrade fixture from previous minor; preserved objects check | NFR12.1 |
| NFR12.2 | CRD versioning/conversion | MonitoringStack CRD versioning/conversion/deprecation follows U1 contract policy; old versions served until deprecation schedule | Conversion round-trip tests; served-version tests | NFR12.2 |
| NFR12.3 | Previous-minor upgrade test | N/A — end-to-end upgrade fixture execution owned by U1/U15; U3 provides fixture compatibility and manifest preservation checks | Upgrade fixture integration | NFR12.3 |
| NFR2.2 | Telemetry durable buffering | N/A — durable telemetry buffering owned by U4 OTelPipeline | Cross-unit check | NFR2.2 |

## Recovery
- Durable state in Kubernetes API/etcd; stateless controllers rebuild informer caches on failover; attach validation and component endpoint state re-derived from spec/status; documented rollback preserves user monitoring data.
