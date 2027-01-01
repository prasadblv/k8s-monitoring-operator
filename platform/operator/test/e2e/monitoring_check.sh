#!/usr/bin/env bash
# U3 MonitoringStackManager e2e manifest checks on kind/k3d.
# Verifies the Contract 9 Service/port mapping, operator-stack-tls Secret shell,
# status API/NetworkPolicy, MonitoringStack CRD C2-A1/C2-A2 schema fields and
# the shared read-only monitoring-stack-tenant-proxy ClusterRole. It does not
# create a MonitoringStack because component images are pinned digests
# delivered by the U15 offline bundle.
set -euo pipefail

echo "==> Verifying Contract 9 monitoring-stack-manager Service"
port="$(kubectl -n monitoring-system get service monitoring-stack-manager -o jsonpath='{.spec.ports[0].port}')"
target="$(kubectl -n monitoring-system get service monitoring-stack-manager -o jsonpath='{.spec.ports[0].targetPort}')"
[[ "$port" == "8443" ]] || { echo "monitoring-stack-manager port = $port, want 8443" >&2; exit 1; }
[[ "$target" == "8446" ]] || { echo "monitoring-stack-manager targetPort = $target, want 8446" >&2; exit 1; }

echo "==> Verifying operator-stack-tls Secret shell"
kubectl -n monitoring-system get secret operator-stack-tls >/dev/null

echo "==> Verifying status API and manager egress NetworkPolicies"
kubectl -n monitoring-system get networkpolicy monitoring-stack-manager-allow-https-8446 >/dev/null
kubectl -n monitoring-system get networkpolicy operator-core-monitoring-egress >/dev/null

echo "==> Verifying MonitoringStack CRD C2-A1/C2-A2 schema"
kubectl get crd monitoringstacks.monitoring.platform.io -o jsonpath='{.spec.versions[0].schema.openAPIV3Schema.properties.spec.properties.prometheus.properties.backend.enum}' | grep -q mimir
kubectl get crd monitoringstacks.monitoring.platform.io -o jsonpath='{.spec.versions[0].schema.openAPIV3Schema.properties.spec.properties.grafana.properties.credentialSecretRef.properties.name.enum}' | grep -q monitoring-stack-credentials

echo "==> Verifying shared read-only TenantQueryProxy ClusterRole"
kubectl get clusterrole monitoring-stack-tenant-proxy >/dev/null
kubectl get clusterrole monitoring-stack-tenant-proxy -o jsonpath='{.rules[*].resources}' | grep -q tenants

echo "MonitoringStackManager e2e manifest checks passed"
