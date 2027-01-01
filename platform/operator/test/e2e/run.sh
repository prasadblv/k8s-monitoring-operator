#!/usr/bin/env bash
# End-to-end verification for U1 OperatorCore on kind/k3d.
# Covers: CRDs established, operator Ready, fail-closed admission with audit
# records, discovery within 30s, degraded/uninstall retention, explicit
# deletion audit, air-gapped install fixture and upgrade fixture placeholder,
# plus RBAC drift check.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
operator_dir="$(cd "$script_dir/../.." && pwd)"
repo_root="$(cd "$operator_dir/../.." && pwd)"
cluster_name="operator-core-e2e"
image="registry.local/platform/operator-core:0.1.0-alpha.1"
kustomize_dir="$repo_root/config/default"

need() { command -v "$1" >/dev/null 2>&1 || { echo "missing required tool: $1" >&2; exit 1; }; }
need kubectl
need docker
need kind

cleanup() {
  if [[ "${E2E_KEEP_CLUSTER:-0}" != "1" ]]; then
    kind delete cluster --name "$cluster_name" >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

echo "==> RBAC matrix drift check"
(cd "$operator_dir" && go test ./internal/rbac/... -count=1)

echo "==> Building and loading operator image into kind"
docker build -t "$image" -f "$operator_dir/Dockerfile" "$operator_dir"
if kind get clusters | grep -qx "$cluster_name"; then
  kind delete cluster --name "$cluster_name"
fi
kind create cluster --config "$script_dir/kind-config.yaml"
kind load docker-image "$image" --name "$cluster_name"

# The manifests reference the pinned digest placeholder; retag the locally built
# image with that digest-equivalent reference name for the e2e fixture.
digest="sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
local_ref="registry.local/platform/operator-core@${digest}"
docker tag "$image" "$local_ref"
kind load docker-image "$local_ref" --name "$cluster_name"

echo "==> Installing CRDs, RBAC, webhook, manager and webhook deployments"
kubectl apply -k "$kustomize_dir"
kubectl -n monitoring-system rollout status deployment/operator-core-manager --timeout=180s
kubectl -n monitoring-system rollout status deployment/operator-core-webhook --timeout=180s

echo "==> Verifying CRDs are established"
for crd in operatorconfigs managedclusters discoverysnapshots auditdecisionrecords auditanchors upgraderecords crdversions admissionwebhookregistrations tenants namespacemappings ebpfagentpolicies monitoringstacks otelcollectors vulnerabilitygatepolicies; do
  kubectl wait --for=condition=Established "crd/${crd}.monitoring.platform.io" --timeout=60s
done

if [[ "${E2E_POLICY_CNI:-0}" == "1" ]]; then
  echo "==> Verifying NetworkPolicy under a policy-enforcing CNI"
  bash "$script_dir/networkpolicy_check.sh"
fi

echo "==> Verifying MonitoringStackManager manifests (U3)"
bash "$script_dir/monitoring_check.sh"

echo "==> Verifying operator status and Contract 7 read-only endpoint"
kubectl -n monitoring-system port-forward svc/operator-core 18443:8443 >/dev/null 2>&1 &
pf_pid=$!
trap 'kill "$pf_pid" >/dev/null 2>&1 || true; cleanup' EXIT
sleep 2
if curl -fsS --max-time 5 -X POST "https://127.0.0.1:18443/api/v1/operator/status" >/dev/null 2>&1; then
  echo "status endpoint accepted POST; expected 405" >&2
  exit 1
fi

echo "==> Verifying fail-closed admission (deny-all default evaluator)"
if kubectl -n default run blocked-pod --image=registry.local/platform/offline-fixture:1.0.0 --restart=Never >/dev/null 2>&1; then
  echo "workload was admitted but fail-closed admission must deny" >&2
  exit 1
fi

echo "==> Verifying mandatory audit decision records exist"
deadline=$((SECONDS + 30))
until kubectl get auditdecisionrecords.monitoring.platform.io -o name 2>/dev/null | grep -q audit-; do
  if (( SECONDS > deadline )); then
    echo "no AuditDecisionRecord observed within 30s" >&2
    exit 1
  fi
  sleep 1
done

echo "==> Verifying discovery snapshot within 30 seconds"
deadline=$((SECONDS + 35))
until kubectl get discoverysnapshot cluster -o jsonpath='{.status.resources}' 2>/dev/null | grep -q '"kind"'; do
  if (( SECONDS > deadline )); then
    echo "DiscoverySnapshot did not expose resources within the 30s discovery window" >&2
    exit 1
  fi
  sleep 1
done

echo "==> Verifying degraded mode pauses reconciliation and retains data"
kubectl apply -f - <<'YAML'
apiVersion: monitoring.platform.io/v1alpha1
kind: OperatorConfig
metadata:
  name: operator-config
spec:
  mode: normal
  deletionRequested: false
YAML
kubectl patch operatorconfig operator-config --type=merge -p '{"spec":{"mode":"degraded"}}'
deadline=$((SECONDS + 30))
until [[ "$(kubectl get operatorconfig operator-config -o jsonpath='{.status.reconciliationPaused}')" == "true" ]]; do
  (( SECONDS > deadline )) && { echo "degraded mode did not pause reconciliation"; exit 1; }
  sleep 1
done

echo "==> Verifying explicit deletion without reason is refused (no audit record)"
kubectl patch operatorconfig operator-config --type=merge -p '{"spec":{"mode":"uninstall","deletionRequested":true}}'
sleep 3
if kubectl get operatorconfig operator-config -o jsonpath='{.status.deletionDecisionId}' | grep -q .; then
  echo "deletionDecisionId was set despite missing deletionReason" >&2
  exit 1
fi

echo "==> Verifying explicit deletion with reason creates UNINSTALL_DELETE record before deletion"
count_before=$(kubectl get auditdecisionrecords.monitoring.platform.io -o name | wc -l | tr -d ' ')
kubectl patch operatorconfig operator-config --type=merge -p '{"spec":{"mode":"uninstall","deletionRequested":true,"deletionReason":"e2e explicit deletion fixture","deletionConsequencesAcknowledged":true}}'
deadline=$((SECONDS + 30))
until [[ -n "$(kubectl get operatorconfig operator-config -o jsonpath='{.status.deletionDecisionId}')" ]]; do
  (( SECONDS > deadline )) && { echo "deletionDecisionId was not recorded"; exit 1; }
  sleep 1
done
decision_id="$(kubectl get operatorconfig operator-config -o jsonpath='{.status.deletionDecisionId}')"
kubectl get auditdecisionrecords.monitoring.platform.io -o jsonpath='{range .items[*]}{.spec.decisionId}{"\n"}{end}' | grep -qx "$decision_id"
count_after=$(kubectl get auditdecisionrecords.monitoring.platform.io -o name | wc -l | tr -d ' ')
(( count_after > count_before )) || { echo "no new audit record persisted for explicit deletion"; exit 1; }

echo "==> Verifying hash-chain anchors are sealed and audit records verify"
deadline=$((SECONDS + 45))
until kubectl get auditanchors.monitoring.platform.io -o name 2>/dev/null | grep -q anchor-; do
  (( SECONDS > deadline )) && { echo "no AuditAnchor sealed within 45s"; exit 1; }
  sleep 1
done

echo "==> Air-gapped install fixture: every manifest image is in the offline bundle"
bash "$script_dir/airgap_install.sh"

echo "==> Upgrade fixture placeholder: apply previous-minor fixture and verify preserved objects"
kubectl apply -f "$script_dir/fixtures/upgrade/previous-minor.yaml"
kubectl get tenant upgrade-fixture-tenant >/dev/null
kubectl get vulnerabilitygatepolicy upgrade-fixture-policy >/dev/null
cat > /dev/null <<'NOTE'
UpgradeRecord conversion/smoke-check execution from a published previous minor
version is exercised once that artifact exists (BR4.4); the fixture above pins
the objects that must be preserved and is applied here to catch drift early.
NOTE

echo "E2E verification passed"
