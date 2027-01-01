## Review

**Verdict:** READY
**Reviewer:** aidlc-architecture-reviewer-agent
**Date:** 2027-01-01
**Iteration:** 1
**Verdict Dictated:** no

### Findings

| ID | Severity | Location | Finding | Required action | Status |
|---|---|---|---|---|---|
| R-01 | Critical | platform/operator/internal/certs/webhook_ca.go, config/rbac/role.yaml, config/helm/operator-core/templates/webhooks.yaml, config/olm/csv.yaml, config/webhook/webhook.yaml | Mutating webhook CA path verified fixed: WebhookCAPublisher.Publish and Check now update and validate both ValidatingWebhookConfiguration operator-core-admission and MutatingWebhookConfiguration operator-core-instrumentation on issue and rotation, keeping failurePolicy Ignore; RBAC grants get,update on mutatingwebhookconfigurations scoped to resourceNames operator-core-instrumentation in manager and webhook roles across role.yaml, CSV, Helm values and rbac-matrix.md with passing drift tests; Helm and CSV register both webhook configurations; certs tests cover populate, rotation overlap, stale detection and missing-config errors for both. | None | New |
| R-02 | Major | platform/operator/internal/otel/runtime.go, platform/operator/cmd/manager/main.go | Runtime wiring verified fixed: Runtime runnable built by buildOtelRuntime and added to the manager, registers live streaming and CNI/CSI AdapterStatus with the Contract 10 status collector, consumes Contract 20/23 topics through FramedBrokerConsumer into CNIIngestionBoundary, runs vendor detection, and aggregates/publishes Contract 19 TelemetrySummary and Contract 21 CostMetrics (explicit usageUnknown without a usage provider) through PayloadPublisher/BrokerPublisher with per-send client TLS resolution; timer loops use bounded backoff and cancel cleanly. Tests cover ingest, status, aggregation, idempotency, unknown usage, backoff/cancel and main wiring plus offline-broker flag mode. Residual status-reporting nuance recorded as R-09. | None | New |
| R-03 | Major | platform/operator/internal/otel/reconcilers.go | Forbidden/Unauthorized terminal handling verified fixed: shared isTerminalAuthError plus controller ClassifyError drives terminal Failed conditions with reason AuthorizationFailed and Warning Events with no requeue across Get, List, Update, Status and Create/cleanup paths in all three reconcilers; table-driven interceptor tests exercise Forbidden for each reconciler. One secondary List path in effectiveBackendRef still swallows the error, recorded as R-11. | None | New |
| R-04 | Major | platform/operator/internal/otel/offline_broker.go, platform/operator/internal/otel/streaming.go, config/otel/kafka.yaml, platform/operator/cmd/manager/main.go | Protocol-conformant transports verified fixed: OfflineBroker runs via --mode=offline-broker over mTLS framed-JSON produce/fetch with bounded topics and persistence; config/otel/kafka.yaml runs the operator-core image with broker flags and protocol annotations; TLSTransport and FramedBrokerConsumer use the documented protocol; Kinesis adapter performs AWS SigV4 signing with stdlib HMAC only and enforces https; tests run a real mTLS broker (produce/fetch, mTLS rejection, malformed frame, health) and an independent SigV4-verifying HTTPS server (accept valid, reject wrong secret). No cloud SDK or AGPL import (architecture tests pass). | None | New |
| R-05 | Major | platform/operator/internal/otel/batch.go, platform/operator/internal/otel/reconcilers.go | Batch backend profiles verified fixed: BatchBackendResolver and BatchBackendSettings load operator-otel-config keys (endpoint, credentialSecret, credentialKey, caConfigMap), resolve per-job endpoint/credentialSecretRef with ca.crt from Secret or CA ConfigMap, merge same-namespace OTelCollector batch.backendProfile deterministically in BatchJobReconciler, default in-cluster endpoints for all six profiles, verify TLS CA without insecure skip, and fail terminally with a clear error for unknown backends; tests cover all profiles, config-only swap, CA and missing-CA failure, settings, collector merge and unknown backend. Endpoint-validation edge weakness recorded as R-10. | None | New |
| R-06 | Minor | platform/operator/internal/otel/render.go, platform/operator/internal/otel/broker.go | Resource quantity panics verified fixed: resourceMustParse removed; parseResourceQuantity, containerResources and applyResourceLimitOverrides return errors propagated through DaemonSet, StatefulSet, broker and sidecar render paths (Unsupported result on sidecar error, no mutation); only package-level static constants are MustParse and are validated by tests; invalid quantities return errors without panic. | None | New |
| R-07 | Minor | platform/operator/internal/otel/reconcilers.go | Schedule error hot loop verified fixed: NextScheduledRun errors in both the completed-run scheduled branch and post-success scheduling set terminal Failed condition reason InvalidSchedule with observedGeneration and BatchJobFailed Event and return no requeue; tests cover unsupported valid cron on fresh and completed jobs and assert no requeue on repeat reconcile. | None | New |
| R-08 | Minor | aidlc/spaces/default/intents/261231-k8s-monitoring-operator/construction/u4-otel-pipeline/code-generation/traceability.json | Traceability upstream IDs verified fixed: NFR5.4 removed from upstream_ids and coverage; every remaining AC, BR, and NFR ID resolves in the inception requirements or stories, and every coverage target path exists. | None | New |
| R-09 | Minor | platform/operator/internal/otel/runtime.go > SyncAdapters and AdapterStatuses | Runtime builds a fresh AdapterManager per collector on every sync and reports its initial status Healthy; nothing in the runtime calls AdapterManager.Send, so an unreachable streaming broker/endpoint keeps showing Healthy in Contract 10 adapters[], and BrokerPublisher failures update only the metric, not the status entry. | Drive the managed streaming adapter status from actual send or probe outcomes (or route contract publishing through the same managed adapter/status) so failures surface as Degraded or Failed in adapters[] as well as metrics. | New |
| R-10 | Minor | platform/operator/internal/otel/batch.go > validateInClusterEndpoint and NewHTTPBatchBackend | In-cluster endpoint check accepts any host that merely contains .svc (for example a host ending in .svc.attacker.com) and NewHTTPBatchBackend accepts plain http while attaching the bearer token from the credential Secret, so a BatchJob can direct configured credentials at a non-in-cluster or plaintext endpoint. | Restrict accepted hosts to single-label service names or suffixes .svc, .svc.cluster.local and .svc.cluster.local. and require https when credentials are sent. | New |
| R-11 | Minor | platform/operator/internal/otel/reconcilers.go > effectiveBackendRef | A Forbidden or Unauthorized error from the same-namespace OTelCollector List during batch backend profile merge is swallowed and the job proceeds with default settings (and can succeed) instead of reaching the terminal AuthorizationFailed status and Event used on the other reconciler paths. | Return the List error from effectiveBackendRef and classify terminal authorization errors the same way as the other reconcile paths. | New |
| R-12 | Minor | platform/operator/internal/otel/streaming.go > NewKinesisAdapter and Send | The Kinesis-compatible adapter has no CA configuration path (it ignores ca.crt in the credential Secret and defaults to an http.Client using system roots), so an https compatible endpoint signed by a private cluster CA cannot be verified in an air-gapped install. | Add a CA source (ca.crt in the credential Secret or a CA ConfigMap) for the adapter's HTTP transport and fail closed when a configured CA is invalid. | New |

> R-01 Reviewer note: Reviewer supplied prior ID R-01

> R-02 Reviewer note: Reviewer supplied prior ID R-02

> R-03 Reviewer note: Reviewer supplied prior ID R-03

> R-04 Reviewer note: Reviewer supplied prior ID R-04

> R-05 Reviewer note: Reviewer supplied prior ID R-05

> R-06 Reviewer note: Reviewer supplied prior ID R-06

> R-07 Reviewer note: Reviewer supplied prior ID R-07

> R-08 Reviewer note: Reviewer supplied prior ID R-08

### Validation Tool Results

| Tool | Result | Interpretation |
|---|---|---|
| make -C platform/operator test test-architecture test-contracts verify-manifests coverage-check | PASS: all packages green with -race; internal/otel 82.3% statements; test-architecture 5 PASS; test-contracts 11 contract + 5 RBAC drift tests PASS; verify-manifests up to date; coverage-check 83.53% (11701/14008) floor 80% | Confirms remediation is race-clean, boundary invariants (no cloud SDK, no AGPL, port/adapter) hold, RBAC matrix/CSV/Helm stay in sync, and the coverage floor is met. Summary records 83.57% (11706/14008), a 5-statement drift from this run with no impact on the floor. |
| helm template operator-core config/helm/operator-core | PASS | Rendered chart includes both webhook configurations and mutated RBAC. |
| helm lint config/helm/operator-core | PASS (0 failed; pre-existing Chart.yaml unknown field license warning) | Chart metadata warning only; no template or values errors. |
| kubectl kustomize config/default | PASS | Overlay renders cleanly including U4 CRDs, RBAC, webhook and otel manifests. |
| Inspected source and tests (R-01..R-08 spot checks) | Confirmed fixes | Both webhook configurations published and checked; runtime runnable wired in main; terminal auth classification present across reconcilers; real mTLS offline broker and SigV4 verifier in tests; batch resolver settings/per-job/collector merge with CA; no request-time panicking quantity parse; InvalidSchedule terminal path; traceability IDs all resolve; no TODOs or stubs; RBAC has no wildcard, deletecollection, escalate or Secret list/watch. |

### Summary

All eight prior findings are resolved with tests and passing verification, and no blocking defects remain. Four non-blocking residuals are recorded (streaming adapter status not driven by real send/probe outcomes, batch endpoint host validation and plaintext-http weakness, a swallowed collector List error in the batch backend merge, and missing Kinesis-compatible private CA configuration).
