# Operator Core (U1) — Quickstart and Documentation

Operator Core is the walking-skeleton foundation of the Monitoring Platform: it
owns the `monitoring.platform.io/v1alpha1` CRD framework, watch-driven cluster
discovery, the fail-closed admission webhook with a tamper-evident operator
decision log, the OperatorConfig / degraded / uninstall lifecycle, safe
upgrades, least-privilege RBAC, and the read-only Contract 7 status endpoint.

License: **Apache-2.0**. Grafana (AGPL) is deployed only as a separate service
and is never linked into the operator binary.

## Layout

| Path | Contents |
|---|---|
| `platform/operator/` | Go module: API types (`api/v1alpha1`), controllers (`internal/`), manager binary (`cmd/manager`), Makefile, Dockerfile, unit/integration/e2e tests |
| `config/` | Generated CRDs (`config/crd/bases`), least-privilege RBAC (`config/rbac`), webhook registration (`config/webhook`), hardened deployments/PDB/HPA/Service (`config/manager`), NetworkPolicies, samples, Helm chart, OLM CSV, Contract 28 build refs |
| `docs/` | RBAC matrix, admission fail-closed design, degraded/uninstall behaviour, operator config, Contract 7 API, ADRs, traceability |

## Quickstart

```bash
# From repository root
make setup                 # controller-gen + setup-envtest (optional tooling)
make generate manifests    # regenerate deepcopy and CRD manifests (never hand-edit)
make test                  # unit tests: go test ./... -race -covermode=atomic -coverprofile=coverage.out
make coverage-check        # verifies >= 80% line coverage excluding generated code
make test-architecture     # port/adapter + no-cloud-SDK import boundary
make test-contracts        # CRD schema vs Contracts 1-4/6 + RBAC matrix drift
make lint                  # golangci-lint + go vet + gofmt
make security              # govulncheck + secret scan + manifest policy checks
make test-integration      # envtest controller/webhook integration tests
make test-e2e              # kind end-to-end scenarios (requires docker + kind + kubectl)
```

Install into a cluster (GitOps-compatible plain manifests via Kustomize):

```bash
kubectl apply -k config/default
```

The shipped ValidatingWebhookConfiguration has no static `caBundle`; the
operator publishes the serving certificate CA into it on startup and on every
rotation (and reports a terminal `WebhookCABundle=False` condition if the
registration is missing or stale). Admission stays fail-closed throughout.

Helm values are provided in `config/helm/operator-core`; the offline OCI bundle
is assembled by U15 from the Contract 28 references in
`config/build/manifest-refs.yaml`.

## Key behaviours

- **Admission is fail-closed**: every allow and every deny writes an immutable
  `AuditDecisionRecord` before the response is returned. If evaluation cannot
  complete or the audit write fails, the workload is denied. See
  [`admission-fail-closed.md`](admission-fail-closed.md).
- **Discovery** is watch-driven with a 30-second freshness window and a
  configurable periodic full resync (default 600 seconds). Unknown CNI/CSI
  components are reported unsupported in `unknownComponents` without failing
  discovery.
- **Degraded mode and uninstall** preserve tenant data and audit records by
  default. Explicit deletion requires `deletionReason` plus
  `deletionConsequencesAcknowledged=true` and creates a persisted
  `UNINSTALL_DELETE` audit record before deletion proceeds. See
  [`degraded-uninstall.md`](degraded-uninstall.md).
- **Least-privilege RBAC** is generated from and checked against
  [`rbac-matrix.md`](rbac-matrix.md); no component binds `cluster-admin`.
- **NetworkPolicy** denies all ingress/egress by default and allows egress only
  to cluster DNS and the Kubernetes API server via explicit installed Service
  and control-plane CIDRs. See [`network-policy.md`](network-policy.md).
- **Webhook CA bundle** is published into the ValidatingWebhookConfiguration on
  certificate issue and rotation; a missing or stale CA is reported as a
  terminal `WebhookCABundle=False` condition while admission remains
  fail-closed.
- **Read-only Contract 7 status** is served on `GET /api/v1/operator/status`
  from the same port 8443 as the admission webhook. See
  [`api/operator-status.md`](api/operator-status.md).

## Architecture decisions

- [ADR-0001 — API group, versions and conversion](adr/0001-api-group-and-conversion.md)
- [ADR-0002 — Fail-closed admission and mandatory audit](adr/0002-admission-fail-closed-and-audit.md)
- [ADR-0003 — Port/adapter boundary](adr/0003-port-adapter-boundary.md)
- [ADR-0004 — Discovery model](adr/0004-discovery-model.md)
- [ADR-0005 — OperatorConfig, degraded mode and uninstall lifecycle](adr/0005-operator-config-degraded-lifecycle.md)

## Distribution packaging (U15)

Distribution packaging tooling lives in `platform/distribution/` and exposes
`make package-*` targets. Release artifacts (multi-arch operator image index,
Helm chart, OLM bundle, plain manifests), CycloneDX SBOMs, cosign-compatible
signatures/SLSA-style provenance, checksums and the air-gapped offline OCI
bundle are built reproducibly and verified against the pre-pinned trust anchor
`release-policy/trusted-signers.yaml`.

- [Distribution packaging overview](distribution-packaging.md)
- [Release runbook](release-runbook.md)
- [Air-gapped bundle and refresh runbook](air-gapped-refresh.md)
- [Trust anchor and key rotation](trust-anchor-key-rotation.md)
- [Security policy and vulnerability disclosure](../SECURITY.md)
