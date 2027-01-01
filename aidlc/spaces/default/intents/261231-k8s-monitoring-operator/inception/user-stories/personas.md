# Personas — Kubernetes Monitoring Operator

## Sources
- [requirements] Requirements Analysis — requirements.md (FR1–FR16, NFR1–NFR12) and traceability.json
- [intent-statement] Intent statement — customer profile, stakeholders, primary focus (Developer Experience and Security)
- [scope-document] Scope definition — value streams (Observe, Secure, Investigate, Optimize) and phased v1 scope
- [Q1]–[Q10] Confirmed requirements answers (monitoring stack, topology, tenancy, gate policy, scale, reliability, compatibility, AI/air-gapped, compliance, licensing)
- [user-stories-questions] Q1: full stakeholder persona set; Q8: full cards for primary personas + lighter profiles for supporting personas

## Overview

Primary customer: **SRE teams maintaining Internal Developer Platforms across multiple clusters**. Stakeholders named in the intent statement: SRE, platform engineers, developers, FinOps, data engineering, and security. Decision-makers: Tech Lead, Product Manager, and Security Lead.

Priorities for this persona set follow the confirmed Q1/Q8 answers: full persona cards for the two primary personas (SRE/platform engineer and developer) and lighter profiles for the supporting personas, with a priority ranking and relationships.

---

## Primary Personas

### P1 — Maya, SRE / Platform Engineer (Primary, Rank 1)

**Role:** Senior SRE / platform engineer maintaining an Internal Developer Platform across several Kubernetes clusters (on-premises, some air-gapped). She is the day-to-day operator of the monitoring platform and the first responder when something breaks.

**Context:**
- Manages a fleet of clusters for multiple internal teams (tenants) on a mix of connected and disconnected networks.
- Must justify security and cost decisions to the Security Lead, Tech Lead, and FinOps.
- Works through a browser dashboard most days and the CLI for automation and incident response; sometimes on a small laptop while on-call.
- Has strong Go/Kubernetes/platform skills; expects clear, actionable status and errors.

**Goals:**
- Install and upgrade the operator and monitoring stack quickly, including in air-gapped clusters.
- Get a working, tenant-isolated monitoring view (metrics, logs, traces) right after connecting a cluster.
- Detect incidents early with reliable alerts and trace an issue down to the workload or pod.
- Keep the platform secure by default: least-privilege RBAC, vulnerability gate blocking risky workloads, an audit trail for decisions.
- Keep resource cost and operational overhead predictable.

**Pain points:**
- Manual Grafana/Prometheus/OTel wiring drifts across clusters and is slow to reproduce in air-gapped environments.
- Poor upgrade stories break CRDs or dashboards.
- Alert noise and unwieldy multi-tenant data access erode trust.
- Security controls that require deep expertise or break developer flow.
- Air-gapped clusters make vulnerability data and AI assistance hard to use.

**Key scenarios:** install in an air-gapped cluster; connect and auto-discover resources; reach the monitoring dashboard; upgrade from the previous minor version; investigate an incident through hierarchy navigation and the CLI/chatbot; review gate decisions and waivers.

**Accessibility needs:** mostly desktop, occasionally small laptop; may use keyboard-only navigation during an incident; expects clear focus states and screen-reader labels in the dashboard; WCAG 2.1 AA conformance required for all dashboard views used.

---

### P2 — Dev, Developer on an Application Team (Primary, Rank 2)

**Role:** Backend/full-stack developer owning one or more services (Java, Python, Go, Rust) deployed into a tenant namespace. Uses the platform to understand their service's health and to get deployments through the security gate.

**Context:**
- Writes code, not platform YAML; wants self-service answers without opening a ticket with the platform team.
- Deploys via GitOps (ArgoCD/Flux) and expects admission feedback in the pipeline/PR.
- Cares about fast feedback on vulnerabilities and performance, and about not leaking data across tenants.

**Goals:**
- See the health and performance of their services (metrics, logs, traces, profiles) scoped to their tenant.
- Understand quickly why a deployment was blocked or waived, and what to fix.
- Use the CLI or dashboard chatbot to investigate issues and get evidence-backed suggestions.
- Ship compliant workloads without becoming a Kubernetes security expert.

**Pain points:**
- Opaque admission denials with no reason or fix guidance.
- Slow or noisy vulnerability scans that block deploys without remediation hints.
- Monitoring data shared across teams, or missing context (which pod/service/tenant).
- AI answers that are not grounded in the actual telemetry.

**Key scenarios:** push a deployment and receive a fail-closed admission decision with severity details; inspect scan results and request a time-boxed waiver; navigate from service to pod to logs/traces; ask the chatbot for a root-cause explanation with citations; use auto-instrumentation for Java/Python/Go/Rust.

**Accessibility needs:** works in browser and terminal; expects responsive layouts and keyboard-friendly investigation flows; may rely on screen-reader labels in the dashboard; WCAG 2.1 AA conformance required for all dashboard views used.

---

## Supporting Personas (Lighter Profiles)

### P3 — Tenant Administrator (Supporting, Rank 3)

**Role:** Platform engineer or team lead who administers one tenant's configuration (namespace mapping, RBAC roles, quotas, retention).

**Goals:** create and manage Tenant CRs and namespace mappings safely; control per-tenant quotas and retention; avoid conflicts between owned and mapped namespaces.

**Pain points:** ambiguous ownership of namespaces between tenants; quota confusion; accidental data deletion on tenant teardown.

**Scenarios:** create a Tenant CR; map existing namespaces; suspend a tenant; set quotas; configure retention/deletion.

**Accessibility needs:** browser-based admin flows, keyboard accessible forms.

### P4 — Security Engineer / Security Lead (Supporting, Rank 3)

**Role:** Defines security policy, reviews vulnerability gate decisions, owns compliance/audit evidence, and is a decision-maker for security decisions.

**Goals:** fail-closed enforcement of Critical/High vulnerabilities; declarative policies; time-boxed waivers with owners; complete immutable audit trail; minimal attack surface; offline cyber-intel feeds.

**Pain points:** bypasses that leave no trace; scanners/databases unavailable in air-gapped environments; policies that are hard to configure per tenant/cluster; unclear evidence for compliance mappings.

**Scenarios:** define security policies; review blocked/allowed/waived gate decisions; configure waivers and emergency bypass; run posture scans with offline feeds; export audit evidence; verify operator hardening.

**Accessibility needs:** audit tables and evidence exports usable via keyboard and screen reader.

### P5 — FinOps Analyst (Supporting, Rank 4)

**Role:** Tracks cluster and workload spend across tenants/namespaces and reports cost allocation.

**Goals:** basic cost allocation by tenant/namespace from cluster metrics using a pluggable on-prem cost model; tenant-level visibility; no dependency on a commercial FinOps tool for basic allocation.

**Pain points:** cost data disconnected from tenant ownership; cloud-only cost tools unusable on-prem; noisy cost attribution.

**Scenarios:** view per-tenant/namespace cost allocation; verify allocation against usage; share reports with tenant owners. Advanced FinOps dashboards are out of scope for v1.

**Accessibility needs:** dashboard tables and exports with clear labels.

### P6 — Data Engineer (Supporting, Rank 4)

**Role:** Owns data pipelines, large-scale telemetry storage/analytics, and RAG indexing infrastructure.

**Goals:** pluggable streaming (Kafka/Kinesis-compatible) and batch analytics backends; predictable scaling; high-cardinality handling; cluster-local vector store for RAG; air-gapped operation.

**Pain points:** backend lock-in; scale bottlenecks at high sample rates; undocumented interfaces; data residency ambiguity.

**Scenarios:** configure streaming and batch pipelines; set cardinality/retention policies; scale indexing workers; verify tenant-scoped retrieval.

**Accessibility needs:** CLI/configuration-focused workflows.

### P7 — Compliance / Audit Stakeholder (Supporting, Rank 5)

**Role:** Internal auditor or compliance officer mapping platform controls to SOC 2 / ISO 27001, PCI DSS, HIPAA, GDPR/CCPA, and FedRAMP/CMMC expectations.

**Goals:** inheritable control mappings with evidence generated from audit and policy state; immutable audit logs; retention/deletion and residency evidence; exportable reports.

**Pain points:** manual evidence collection; logs that can be altered; unclear data-retention behaviour; no mapping to framework controls.

**Scenarios:** request audit evidence exports; verify retention and deletion; review control mappings and evidence. Project-level certification is out of scope.

**Accessibility needs:** readable reports and exports.

### P8 — Platform / Installation Administrator (Supporting, Rank 5)

**Role:** Cluster administrator who installs the operator and manages its lifecycle, air-gapped bundles, and upgrade path.

**Goals:** install via Helm/manifests/OLM in air-gapped clusters; validate offline bundles; upgrade from the previous minor version without data loss; see operator conditions/events and recover from failures.

**Pain points:** dependency on internet access; upgrade-breaking CRDs; unclear failure states; manual certificate rotation.

**Scenarios:** install and validate an air-gapped bundle; run upgrade; inspect operator health; trigger degraded/uninstall with data retention.

**Accessibility needs:** CLI-first; clear terminal output.

---

## Persona Relationships and Priority Ranking

| Rank | Persona | Relationship |
|------|---------|--------------|
| 1 | P1 — Maya, SRE / Platform Engineer | Primary buyer, platform operator, and escalation point; relies on the dashboard and CLI daily. |
| 2 | P2 — Dev, Developer | Primary beneficiary of self-service investigation and gate feedback; reports to an application team, uses a tenant namespace. |
| 3 | P3 — Tenant Administrator | Configures tenancy for P2's teams; may be P1 wearing an admin hat. |
| 3 | P4 — Security Engineer / Security Lead | Sets policies and reviews decisions made by P1 and P2; co-decides security requirements and approval with the Tech Lead and Product Manager. |
| 4 | P5 — FinOps Analyst | Consumes usage/cost allocation data produced by the platform; depends on P1 for deployment. |
| 4 | P6 — Data Engineer | Operates the data pipeline/RAG backends that P1 and P2 rely on; dependent on pluggable backend interfaces. |
| 5 | P7 — Compliance / Audit Stakeholder | Consumes audit/evidence generated by P4's policies and P1's operations; does not operate the platform day to day. |
| 5 | P8 — Platform / Installation Administrator | Installs and upgrades the platform for P1; may be P1 in a smaller organisation. |

**Relationships summary:** P8 installs and upgrades the platform → P1 operates it day to day and P3 administers tenants → P2 develops and deploys inside tenants → P4 defines and audits security policy → P5 and P7 consume cost and compliance evidence → P6 runs the underlying data and RAG infrastructure.
