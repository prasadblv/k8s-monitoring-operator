# ADR-0001 — API group, versions and conversion readiness

- Status: accepted
- Date: 2026-12-31

## Context
U1 owns the CRD framework for Contracts 1, 2, 3 and 6 and its own entities.
Upgrades must preserve objects and serve deprecated versions until their
published deprecation window ends (BR4.2, AC1.4.1/AC1.4.2). Generated CRD
manifests must never be hand-edited and CI fails on drift.

## Decision
- Single API group `monitoring.platform.io`, initial version `v1alpha1`
  (semantic `0.1.0-alpha.1`).
- Go types under `platform/operator/api/v1alpha1` are the source of truth;
  `controller-gen` generates `zz_generated.deepcopy.go` and
  `config/crd/bases/*.yaml`.
- `CRDVersion` records `group/version/kind/served/storage/deprecated/
  deprecationEndsAt/schemaFingerprint`; registry validation enforces exactly one
  storage version per kind and that deprecated versions within their window
  remain served.
- `UpgradeRecord` drives `Pending -> Validating -> Applying -> SmokeCheck ->
  Completed|Failed`; validation rejects a `toVersion` older than `fromVersion`,
  incompatible registries and expired/unsatisfied deprecation windows before
  any destructive action. A documented stored-version strategy is used now; a
  conversion webhook can be added when a second served version is introduced
  without changing this contract.
- Generated manifests are verified drift-free (`make verify-manifests`).

## Consequences
- Adding a version requires adding a `CRDVersion` entry, published
  `deprecationEndsAt` when deprecating, and updating the generated CRDs.
- Conversion round-trips are currently identity (single version); upgrade
  validation guards future multi-version behaviour.

## Alternatives rejected
- Hand-maintained CRD YAML: drift-prone and violates team practices.
- A single flat versionless API: breaks semver/deprecation contract rules.
