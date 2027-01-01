#!/usr/bin/env bash
# Verify OperatorCore NetworkPolicies under a policy-enforcing CNI.
# Requires a cluster installed by test/e2e/run.sh. Provide an offline CNI
# manifest with POLICY_CNI_MANIFEST (for example Calico) unless a
# policy-enforcing CNI is already installed.
set -euo pipefail

need() { command -v "$1" >/dev/null 2>&1 || { echo "missing required tool: $1" >&2; exit 1; }; }
need kubectl

if [[ -n "${POLICY_CNI_MANIFEST:-}" ]]; then
  echo "==> Installing policy-enforcing CNI from $POLICY_CNI_MANIFEST"
  kubectl apply -f "$POLICY_CNI_MANIFEST"
fi

service_ip="$(kubectl get svc kubernetes -n default -o jsonpath='{.spec.clusterIP}')"
control_plane_ip="$(kubectl get nodes -o jsonpath='{.items[0].status.addresses[?(@.type=="InternalIP")].address}')"
if [[ -z "$service_ip" || -z "$control_plane_ip" ]]; then
  echo "could not determine API server service/control-plane IPs" >&2
  exit 1
fi

echo "==> Patching NetworkPolicy egress API server ipBlocks to $service_ip/32 and $control_plane_ip/32"
kubectl -n monitoring-system patch networkpolicy operator-core-allow-dns-and-api --type=json -p="[
  {\"op\":\"replace\",\"path\":\"/spec/egress/1/to/0/ipBlock/cidr\",\"value\":\"$service_ip/32\"},
  {\"op\":\"replace\",\"path\":\"/spec/egress/2/to/0/ipBlock/cidr\",\"value\":\"$control_plane_ip/32\"}
]"

echo "==> Patching NetworkPolicy ingress 8443 API server ipBlock to $control_plane_ip/32"
kubectl -n monitoring-system patch networkpolicy operator-core-allow-https-8443 --type=json -p="[
  {\"op\":\"replace\",\"path\":\"/spec/ingress/0/from/0/ipBlock/cidr\",\"value\":\"$control_plane_ip/32\"}
]"

echo "==> Waiting for operator deployments under enforced default-deny egress/ingress"
kubectl -n monitoring-system rollout status deployment/operator-core-manager --timeout=180s
kubectl -n monitoring-system rollout status deployment/operator-core-webhook --timeout=180s

echo "==> Verifying operator reconciliation reaches the API server"
cat <<'YAML' | kubectl apply -f -
apiVersion: monitoring.platform.io/v1alpha1
kind: ManagedCluster
metadata:
  name: e2e-policy-check
spec:
  clusterId: e2e-policy-check
  kubernetesVersion: "1.30.0"
  operatorVersion: "0.1.0-alpha.1"
  aggregationApiVersion: "monitoring.platform.io/v1alpha1"
YAML
deadline=$((SECONDS + 45))
until [[ "$(kubectl get managedcluster e2e-policy-check -o jsonpath='{.status.status}' 2>/dev/null)" == "Ready" ]]; do
  if (( SECONDS > deadline )); then
    echo "operator could not reconcile ManagedCluster under enforced egress (API server egress blocked?)" >&2
    exit 1
  fi
  sleep 1
done
kubectl delete managedcluster e2e-policy-check --ignore-not-found >/dev/null 2>&1 || true

echo "==> Verifying API server reaches the admission webhook on 8443 under enforced ingress policy"
before="$(kubectl get auditdecisionrecords.monitoring.platform.io -o name 2>/dev/null | wc -l | tr -d ' ')"
pod_name="policy-check-$RANDOM"
run_output="$(kubectl -n default run "$pod_name" --image=registry.local/platform/offline-fixture:1.0.0 --restart=Never 2>&1 || true)"
admission_reached=0
deadline=$((SECONDS + 30))
while true; do
  after="$(kubectl get auditdecisionrecords.monitoring.platform.io -o name 2>/dev/null | wc -l | tr -d ' ')"
  if (( after > before )); then
    admission_reached=1
    break
  fi
  if (( SECONDS > deadline )); then
    break
  fi
  sleep 1
done
if (( admission_reached == 0 )); then
  echo "API server could not reach the admission webhook on 8443 under the enforced ingress policy (no mandatory AuditDecisionRecord written; failurePolicy: Fail blocks all workload creates)" >&2
  echo "kubectl run output: $run_output" >&2
  exit 1
fi
kubectl -n default delete pod "$pod_name" --ignore-not-found >/dev/null 2>&1 || true

echo "==> NetworkPolicy enforcement verification passed (egress + 8443 ingress)"
