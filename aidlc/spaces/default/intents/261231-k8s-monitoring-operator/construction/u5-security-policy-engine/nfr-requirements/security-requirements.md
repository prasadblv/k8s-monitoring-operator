# U5 SecurityPolicyEngine — Security Requirements

Derived from inception NFRs: NFR3 (primary), NFR2, NFR6, NFR9, NFR11, project.md Forbidden/Mandated.

**Consumes:** [[functional-spec]], [[rules]], [[requirements]] (per NFR Requirements stage inputs)

---

## SR1 — Fail-Closed Admission (NFR3.1, FR8.6, Project.md Forbidden)

| ID | Requirement | Verification |
|----|-------------|--------------|
| SR1.1 | **Default deny:** Any evaluation error, timeout, panic, or unavailable check → DENY | Unit test: inject failures at each boundary |
| SR1.2 | **No fail-open path:** No code path allows admission without completed evaluation | Code review: all error returns → DENY |
| SR1.3 | **allowIncompleteCheck opt-in:** Only policies with `allowIncompleteCheck=true` permit admission on incomplete check | Contract test: policy without flag → DENY on error |
| SR1.4 | **Audit write failure → DENY:** Anchor chain write failure blocks admission (BR9.2) | Chaos test: etcd unavailable → DENY |
| SR1.5 | **Explicit deny reason:** Every DENY includes auditable reason naming incomplete check | Audit log inspection: reason field populated |

---

## SR2 — Least Privilege & Hardening (NFR3.2, Project.md Mandated)

| ID | Requirement | Verification |
|----|-------------|--------------|
| SR2.1 | **RBAC:** No `secrets` list/watch/delete; no wildcard resources; no `cluster-admin` escalation | RBAC matrix test (existing U1 test) |
| SR2.2 | **Container hardening:** Non-root, read-only rootfs, dropped capabilities, seccomp profile | Container image scan + runtime verification |
| SR2.3 | **No AGPL in operator binary:** Grafana and other AGPL components deployed separately | License scan (FOSSology/license-check) |
| SR2.4 | **Network policies:** Deny-by-default for webhook pods; egress only to API server, etcd, Kafka | NetworkPolicy CRD + integration test |
| SR2.5 | **Image base:** Distroless/static minimal; no shell, no package manager | Container image scan |

---

## SR3 — TLS & Secrets (NFR3.3)

| ID | Requirement | Verification |
|----|-------------|--------------|
| SR3.1 | **mTLS everywhere:** Webhook, SPI endpoint, status endpoint, AuditWriter → etcd | Cert-manager integration test |
| SR3.2 | **CA management:** OperatorCore issues webhook CA; SPI/status use same CA bundle | Contract 4 test |
| SR3.3 | **Secret storage:** No hardcoded credentials; trust roots in ConfigMap (not Secret) | Code scan + secret scan |
| SR3.4 | **Cert rotation:** Automated via cert-manager; no restart required | Rotation test |

---

## SR4 — Supply Chain Security (NFR3.4, NFR3.5, NFR3.6)

| ID | Requirement | Verification |
|----|-------------|--------------|
| SR4.1 | **Dependency scanning:** `govulncheck` in CI; Critical/High block merge | CI pipeline |
| SR4.2 | **SAST:** `golangci-lint` with `gosec` in CI | CI pipeline |
| SR4.3 | **Image scanning:** Trivy/Grype in CI; Critical/High block release | CI pipeline |
| SR4.4 | **SBOM generation:** SPDX/CycloneDX attached to release image | Release pipeline |
| SR4.5 | **Image signing:** Cosign keyless or KMS; provenance attestation | Release pipeline |
| SR4.6 | **License compliance:** Allowlist check; AGPL blocked in operator binary | License scan in CI |
| SR4.7 | **Vulnerability response:** Critical/High patched ≤ 7 days; others ≤ 30 days | SECURITY.md + tracking |
| SR4.8 | **Posture scanning:** Platform testable with cyber-security tools (kube-bench, kubescape) | Integration test |

---

## SR5 — Audit & Immutability (NFR3.7, FR7.4, NFR4.3, NFR9.2)

| ID | Requirement | Verification |
|----|-------------|--------------|
| SR5.1 | **Immutable audit chain:** `AuditAnchor` CRD with `prevHash` linkage; UPDATE/DELETE rejected | Validating webhook on AuditAnchor |
| SR5.2 | **Tamper evidence:** Any modification breaks `prevHash` chain; detected on read | Verification tool |
| SR5.3 | **Sanitized inputs:** No secrets, tokens, passwords in `PolicyDecision.inputs` | Sanitization filter test |
| SR5.4 | **Retention:** Audit records ≥ 90 days default; configurable per tenant | Retention policy test |
| SR5.5 | **Right to erasure:** Tenant deletion API purges audit records (with decision record) | GDPR/CCPA compliance test |

---

## SR6 — Multi-Tenancy Isolation (NFR3.2, NFR5.2)

| ID | Requirement | Verification |
|----|-------------|--------------|
| SR6.1 | **Tenant-scoped policies:** Tenant A policies never evaluate Tenant B workloads | Tenant isolation test (2 tenants) |
| SR6.2 | **Cluster-scoped policies:** Evaluate all workloads; cluster-admin only | RBAC test |
| SR6.3 | **Cross-tenant reference forbidden:** Tenant A cannot reference Tenant B policy | Webhook validation |
| SR6.4 | **Audit query isolation:** AggregationAPI filters by tenantId | Contract 11 test |

---

## SR7 — SPI Security (NFR3.2, FR7.2)

| ID | Requirement | Verification |
|----|-------------|--------------|
| SR7.1 | **Evaluator registration:** Only trusted code/CRD can register evaluators | Controller RBAC |
| SR7.2 | **External adapter auth:** mTLS for SPI evaluation endpoint | Contract 5 test |
| SR7.3 | **Evaluator isolation:** External adapters run in separate container/pod (optional WASM) | Deployment spec |
| SR7.4 | **Config validation:** `ValidateConfig` rejects malicious config | Fuzz test |

---

## SR8 — Compliance Support (NFR9.1-NFR9.4)

| ID | Requirement | Framework |
|----|-------------|-----------|
| SR8.1 | **Inheritable controls:** SOC 2 / ISO 27001, PCI DSS, HIPAA, GDPR/CCPA, FedRAMP/CMMC mappings | ComplianceMapper (U14) |
| SR8.2 | **Audit evidence:** PolicyDecision records exportable for audits | Contract 25 |
| SR8.3 | **Data minimization:** Only telemetry/metadata needed; sensitive data filterable | Pipeline config |
| SR8.4 | **Retention config:** Per-tenant retention/deletion; right-to-erasure API | Contract 26 |

---

## SR9 — AI Safety (NFR11.5)

| ID | Requirement | Verification |
|----|-------------|--------------|
| SR9.1 | **AI features disable-able:** Per-tenant/cluster policy to disable AI agents | PolicyKind=Custom for AI policy |
| SR9.2 | **No AI cluster actions:** AI proposes, human approves | UI/CLI flow test |

---

## SR10 — Upgrade Security (NFR12)

| ID | Requirement | Verification |
|----|-------------|--------------|
| SR10.1 | **CRD conversion:** v1alpha1 → v1beta1 preserves all security fields | Conversion test |
| SR10.2 | **Policy preservation:** Upgrades preserve SecurityPolicy resources and audit chain | Upgrade test |
| SR10.3 | **Rollback safety:** Failed upgrade rolls back without data loss | Rollback test |

---

## Threat Model Summary (STRIDE)

| Threat | Mitigation |
|--------|------------|
| **Spoofing** | mTLS + OIDC for all endpoints; webhook validates client cert |
| **Tampering** | AuditAnchor chain (SHA-256 linked); validating webhook rejects UPDATE/DELETE |
| **Repudiation** | Immutable audit chain; every decision has actor, timestamp, reason |
| **Information Disclosure** | Sanitization filter; tenant isolation; least-privilege RBAC |
| **Denial of Service** | Fail-closed with buffer; per-policy timeout; resource limits; HPA |
| **Elevation of Privilege** | No secret access; no cluster-admin; port/adapter boundary |

---

## Configuration Knobs (OperatorConfig)

```yaml
securityPolicyEngine:
  security:
    failClosed: true                    # SR1.1 (immutable)
    allowIncompleteCheckDefault: false  # SR1.3
    sanitizeAuditInputs: true           # SR5.3
    auditRetentionDays: 90              # SR5.4
    networkPolicy:
      enabled: true                     # SR2.4
      egress:
        - apiServer
        - etcd
        - kafka
  tls:
    certManager:
      enabled: true
      rotationDays: 90
  spi:
    externalAdapterTLS: true            # SR7.2
    wasmSandbox:
      enabled: false                    # Future: true
```