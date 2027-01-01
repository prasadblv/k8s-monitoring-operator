# ADR-0004 — Discovery model

- Status: accepted
- Date: 2026-12-31

## Context
Cluster resources must become visible within 30 seconds of a watch event or
resync trigger, update automatically without manual action, resync fully every
`fullResyncIntervalSeconds` (default 600), and report unknown CNI/CSI
components as unsupported without failing discovery (AC1.2.1–AC1.2.3).

## Decision
- A controller-runtime informer-based controller watches Nodes, Namespaces,
  Deployments, StatefulSets, DaemonSets, Pods, Services and StorageClasses,
  mapping every event to a single `DiscoverySnapshot` reconcile (`cluster`).
- Reconciles list the current cluster state from the cache, build
  deterministic `DiscoveredResource` entries, and classify components:
  - known signatures: Calico, Cilium/Tetragon, Rook/Ceph (from workload names,
    labels and StorageClass provisioners);
  - anything else that looks like a CNI/CSI component is put in
    `unknownComponents` with `supported=false` and a clear status message.
- Snapshot conditions: `Ready=True reason=DiscoverySucceeded` and
  `Discovery=True` describe counts and the 30s window; unknown components never
  flip discovery to failed.
- Periodic full resync is implemented via `RequeueAfter` using
  `spec.fullResyncIntervalSeconds` (validated >= 1, default 600). Invalid
  negative values are terminal; transient list failures return an error for
  rate-limited backoff; Forbidden is terminal (condition + Event).
- Stale snapshots (> 30s without success) raise `Discovery=False
  reason=DiscoveryStale`.

## Consequences
- Discovery freshness is bounded by watch propagation plus reconcile time,
  comfortably inside 30 seconds.
- Memory is bounded by the watched resource set per cluster.
- New component signatures are added to `KnownSignatures` without schema
  changes.

## Alternatives rejected
- Periodic polling only: cannot meet the 30s watch-event freshness guarantee
  cheaply.
- Failing snapshots on unknown CNI/CSI: violates AC1.2.3.
