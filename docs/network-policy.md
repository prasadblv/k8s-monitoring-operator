# NetworkPolicy for Operator Core

`config/networkpolicy/networkpolicy.yaml` ships deny-by-default ingress and
egress policies for pods labelled `app.kubernetes.io/name: operator-core` in
`monitoring-system`.

## Ingress

| Policy | Allowed source | Port |
|---|---|---|
| `operator-core-allow-https-8443` | control-plane/node API server source `ipBlock` (shipped default `172.31.0.0/16`, patch per install), `kube-system` pods (additive), namespaces labelled `monitoring.platform.io/status-consumer: "true"` | TCP 8443 (admission webhook + read-only Contract 7 status) |
| `operator-core-allow-internal-8444` | `observability` and `monitoring-system` namespaces | TCP 8444 (metrics/health) |
| `tenancy-manager-allow-https-8445` (`config/tenancy/networkpolicy.yaml`) | `monitoring-system`, `observability`, namespaces labelled `monitoring.platform.io/tenancy-consumer: "true"`, and pods labelled `app.kubernetes.io/name: monitoring-tenant-proxy` in any namespace (U3 TenantQueryProxy) | TCP 8445 (dedicated TenancyManager Contract 8/22/26 read API listener; Kubernetes Service `tenancy-manager` exposes contracted port 8443 → targetPort 8445) |

All other ingress is denied. The `tenancy-manager` Service and its 8445
NetworkPolicy are additive to the OperatorCore policies; U7, U12 and U14
consumers must carry the `monitoring.platform.io/tenancy-consumer: "true"`
namespace label (or be in `monitoring-system`/`observability`) and must still
present an authenticated bearer token authorized by Kubernetes
TokenReview/SubjectAccessReview. U3 TenantQueryProxy pods are rendered in the
MonitoringStack namespace with pod label `app.kubernetes.io/name:
monitoring-tenant-proxy`, which the same policy admits across namespaces on
8445; MonitoringStack namespaces therefore need **no** namespace label. If an
install replaces this policy, either retain the pod-label peer or label the
stack namespaces `monitoring.platform.io/tenancy-consumer: "true"`. For
GitOps/install-specific network layouts,
add explicit CIDR peers or patch the tenancy policy alongside the 8443/8444
policies, keeping consumers least-privilege and never opening 8445 publicly. The API server calls the webhook from the
control-plane/host-network node IP (or a managed control-plane ENI), which is
**not** a pod selected by `namespaceSelector: kubernetes.io/metadata.name=kube-system`;
under Calico/Cilium-style policy engines that selector alone blocks API server
to 8443 and, with `failurePolicy: Fail`, makes every workload CREATE/UPDATE
fail closed. The explicit ingress `ipBlock` is therefore required symmetrically
to the egress ipBlocks.

## Egress

The operator needs three things only:

1. **DNS** — TCP/UDP 53 to cluster DNS pods in `kube-system`.
2. **Kubernetes API server Service** — TCP 443 to the cluster Service CIDR.
   The shipped default is `10.96.0.0/12` (the Kubernetes default Service
   CIDR, which includes `kubernetes.default` at `10.96.0.1`).
3. **Kubernetes API server control plane** — TCP 443 and 6443 to the
   control-plane endpoint CIDR(s). The shipped default is `172.31.0.0/16`
   (the kubeadm/kind default). The API server is reached at the control-plane
   node IP (the `kubernetes` Service DNATs to `apiserver:6443`); it is **not** a
   pod selected by a `namespaceSelector`. A policy that allows only
   `namespaceSelector: kubernetes.io/metadata.name=kube-system` on port 443 is
   ineffective on Calico/Cilium-style policy engines and blocks the operator's
   own API traffic.

There is no general internet egress, no egress to arbitrary pods, and no
`0.0.0.0/0` allow.

## Patching CIDRs per install

Clusters with a different Service or control-plane CIDR must patch the egress
`ipBlock` rules and the 8443 ingress `ipBlock` peer before or during install.
Determine the values first:

```bash
kubectl get svc kubernetes -n default -o jsonpath='{.spec.clusterIP}'
kubectl get nodes -o jsonpath='{.items[0].status.addresses[?(@.type=="InternalIP")].address}'
```

Then patch the policies (example uses the observed API server Service IP /32
and control-plane node IP /32; for HA control planes patch the whole
control-plane node CIDR or add one peer per control-plane address, and for
managed control planes use the API server ENI/source CIDR):

```bash
kubectl -n monitoring-system patch networkpolicy operator-core-allow-dns-and-api --type=json -p='[
  {"op":"replace","path":"/spec/egress/1/to/0/ipBlock/cidr","value":"<SERVICE_IP>/32"},
  {"op":"replace","path":"/spec/egress/2/to/0/ipBlock/cidr","value":"<CONTROL_PLANE_IP>/32"}
]'
kubectl -n monitoring-system patch networkpolicy operator-core-allow-https-8443 --type=json -p='[
  {"op":"replace","path":"/spec/ingress/0/from/0/ipBlock/cidr","value":"<CONTROL_PLANE_IP>/32"}
]'
```

For GitOps installs, apply the same replacement with a Kustomize patch layer
for your cluster's CIDRs. Keep the CIDRs as narrow as the cluster's actual
Service range and control-plane addresses allow.

## Verification with a policy-enforcing CNI

The default kind CNI does not enforce NetworkPolicy, so the standard e2e run
does not exercise egress rules. To verify with enforcement:

```bash
# Provide a policy-enforcing CNI (for example an offline Calico manifest)
# and run the e2e suite with enforcement enabled.
E2E_POLICY_CNI=1 \
POLICY_CNI_MANIFEST=/path/to/calico.yaml \
bash platform/operator/test/e2e/run.sh
```

`test/e2e/networkpolicy_check.sh` (invoked by `run.sh` when `E2E_POLICY_CNI=1`)
installs the supplied CNI manifest, patches the egress policies and the 8443
ingress ipBlock to the live Service and control-plane `/32` addresses, waits
for the operator deployments to become Ready, verifies the operator reconciles
a `ManagedCluster` to `Ready` while egress is enforced, and verifies the API
server reaches the webhook on 8443 and the webhook writes a mandatory
`AuditDecisionRecord` for a workload create. If reconciliation fails (egress
blocked) or no audit record appears (API server-to-webhook ingress blocked on
8443), the check fails with the `kubectl run` output.
