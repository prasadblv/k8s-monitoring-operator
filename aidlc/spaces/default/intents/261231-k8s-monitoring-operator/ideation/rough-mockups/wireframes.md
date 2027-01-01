# Rough Mockups — Wireframes

## Sources
- [intent-statement] Intent statement from intent-capture stage
- [scope-document] Scope document from scope-definition stage
- [intent-backlog] Intent backlog from scope-definition stage
- [Q1] Entry points: dashboard, CLI, and Kubernetes CRDs/manifests sharing one API surface [Q1]
- [Q2] Core happy path: install operator → connect cluster → auto-discover workloads → view monitoring dashboard → investigate via CLI/chatbot [Q2]
- [Q3] Information hierarchy: cluster → namespace/tenant → workload/service → pod/container → telemetry [Q3]
- [Q4] Design system: greenfield — common Grafana/Kubernetes dashboard patterns [Q4]
- [Q5] Form factors: desktop web + CLI terminal; responsive to small laptop viewports [Q5]
- [Q6] Accessibility: WCAG 2.1 AA + keyboard-only navigation + screen reader support [Q6]
- [Q7] System interactions: operator ↔ Kubernetes API ↔ collectors → storage → Grafana → dashboard/CLI/chatbot [Q7]

## Design Principles
- **Three entry points, one API surface** [Q1]: the dashboard, CLI, and Kubernetes CRDs/manifests all reflect and mutate the same operator API objects. No screen introduces state the API does not own.
- **Greenfield, familiar patterns** [Q4]: low-fidelity layouts follow common Grafana/Kubernetes dashboard conventions — prominent left navigation, density-friendly data tables, dark-theme-friendly contrast — without committing to a brand or component library.
- **Hierarchy-first navigation** [Q3]: every view is addressable by cluster → namespace/tenant → workload/service → pod/container → telemetry, with breadcrumbs always present.
- **Accessibility built in** [Q6]: every screen has a documented heading level, landmark regions, keyboard entry point, and a data-table fallback for charts.
- **Developer experience and security are primary focus** [intent-statement]: investigation surfaces are one click from monitoring, and security gate decisions are visible with an auditable reason.

## Screen Inventory

| # | Screen | Phase | Purpose | Entry Point |
|---|--------|-------|---------|-------------|
| S-01 | Install & Onboarding | 1 | Install operator, connect cluster, detect capabilities | Dashboard / kubectl / Helm |
| S-02 | Cluster Overview | 1 | Health, capacity, alert summary for a connected cluster | Dashboard landing |
| S-03 | Tenant / Namespace Workspace | 1 | Tenant isolation view: workloads, quotas, telemetry scoped to tenant | Left nav hierarchy |
| S-04 | Workload & Pod Detail | 1 | Service health, metrics/logs/traces tabs, top-level link to investigation | Cluster → namespace → workload |
| S-05 | Monitoring Dashboards (Grafana embedded) | 1 | Grafana-based dashboards for metrics/logs/traces | Left nav / deep link |
| S-06 | Security Gate & Vulnerability Results | 1 | Image vulnerability findings, admission gate decisions and audit reason | Left nav → Secure |
| S-07 | Policy Editor (Extensible Security Framework) | 1 | View/edit security policies and extension points (CRD-backed) | Left nav → Secure |
| S-08 | Alerts & Incidents | 1 | Active alerts, routed notifications, incident drill-down | Left nav → Alerts |
| S-09 | Investigation Console | 2 | Query + LLM chatbot + RAG results for root-cause analysis | Workload detail / left nav |
| S-10 | Data Pipeline & Backends | 2 | Configure streaming/batch/storage backends and status | Left nav → Settings |
| S-11 | CNI/CSI Monitoring | 2 | Cluster tool health and posture (Cilium/Calico/Rook) | Left nav → Infrastructure |
| S-12 | FinOps Overview (basic) | 2 | Cost allocation by tenant/namespace; no advanced dashboards | Left nav → Optimize |
| S-13 | Profiles & AI Analysis | 3 | eBPF profiles and cross-language performance analysis | Workload detail |
| S-14 | Settings & Access | 1 | Users, roles, RBAC bindings, cluster registration | Left nav → Settings |

---

## S-01 — Install & Onboarding (Phase 1)

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ [Logo] Kubernetes Monitoring Operator          [Cluster: none ▼]  [ ? ] [ ]  │
├──────────────────────────────────────────────────────────────────────────────┤
│ main                                                                         │
│  h1: Get started with the operator                                           │
│                                                                              │
│  ┌──────────────────────────┐  ┌──────────────────────────┐                 │
│  │ 1. Install operator      │  │ 2. Connect cluster       │                 │
│  │ □ manifests applied      │  │ ○ detected cluster: prod-1│                │
│  │ □ CRDs installed         │  │ ○ add kubeconfig / in-cluster│              │
│  │ □ offline mirror checked │  │ [ connect ]              │                 │
│  └──────────────────────────┘  └──────────────────────────┘                 │
│  ┌──────────────────────────┐  ┌──────────────────────────┐                 │
│  │ 3. Capabilities detected │  │ 4. Auto-discovery        │                 │
│  │ eBPF: kernel 5.15 ✓ BTF ✓│  │ [x] discover workloads   │                 │
│  │ CNI: Cilium (detected)   │  │ [x] deploy OTel collector│                 │
│  │ CSI: Rook/Ceph (detected)│  │     as DaemonSet         │                 │
│  │ Grafana: not installed   │  │ [x] enable security gate │                 │
│  │ [install monitoring stack]│  │ [ next: overview ]       │                 │
│  └──────────────────────────┘  └──────────────────────────┘                 │
│  Alert region: air-gapped mode — offline bundles required (status)          │
├──────────────────────────────────────────────────────────────────────────────┤
│ footer: docs · CLI: kubectl k8smon get setup                                  │
└──────────────────────────────────────────────────────────────────────────────┘
```
- Heading levels: h1 page title, h2 per step card.
- Landmarks: header (cluster picker), nav (setup stepper), main (step cards), footer.
- Keyboard entry point: first incomplete step checkbox; full tab order through steps; Enter activates.
- Accessibility notes [Q6]: form controls have programmatic labels; capability status uses text + icon (not color alone); WCAG 2.1 AA contrast.

## S-02 — Cluster Overview (Phase 1)

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ [Logo]  Tenant: acme ▼   Cluster: prod-1 ▼         [search…] [chat 🤖] [user]│
├───────────────┬──────────────────────────────────────────────────────────────┤
│ nav           │ main                                                         │
│ ▸ Observe     │  h1: Cluster prod-1 — Overview                               │
│   Overview ◉  │  ┌────────────┬────────────┬────────────┬────────────┐       │
│   Dashboards  │  │ Nodes 12   │ Pods 184   │ Alerts 3   │ Risk 2     │       │
│   Alerts      │  │ 11 ready   │ 176 running│ 1 critical │ 2 blocked  │       │
│ ▸ Secure      │  └────────────┴────────────┴────────────┴────────────┘       │
│   Security Gate│  [Health timeline: 24h sparkline — data table fallback ↓]   │
│   Policies    │  h2: Active alerts                                           │
│ ▸ Investigate │  ┌───────────────────────────────────────────────────────┐   │
│   Console     │  │ ! HighCPU  ns/payments  …              [view incident]│   │
│ ▸ Optimize    │  └───────────────────────────────────────────────────────┘   │
│   FinOps      │  h2: Blocked deployments                                     │
│ ▸ Infra       │  ┌───────────────────────────────────────────────────────┐   │
│   CNI/CSI     │  │ ✕ image/api:v1.2.3  CVE-2025-XXXX high  reason…      │   │
│ ▸ Settings    │  └───────────────────────────────────────────────────────┘   │
│               │  h2: Workloads (top 10 by alert/risk)                        │
│               │  ┌───────────────────────────────────────────────────────┐   │
│               │  │ Name         Namespace  Status  CPU  Mem  Risk        │   │
│               │  └───────────────────────────────────────────────────────┘   │
├───────────────┴──────────────────────────────────────────────────────────────┤
│ footer: API /api/v1 · CLI: k8smon get cluster prod-1                         │
└──────────────────────────────────────────────────────────────────────────────┘
```
- Heading levels: h1 page, h2 panel sections.
- Landmarks: header (tenant/cluster pickers, search), nav (left navigation), main (KPI cards, timeline, tables), footer.
- Keyboard entry point: skip-link to main; search `Ctrl/Cmd+K`; left nav reachable via `Tab`/arrow keys.
- Accessibility notes [Q6]: KPI cards are semantic `<dl>`; sparkline has numbered data-table alternative; status conveyed by text + shape.

## S-03 — Tenant / Namespace Workspace (Phase 1)

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ [Logo]  Tenant: acme ▼   Cluster: prod-1 ▼         [search…] [chat 🤖] [user]│
├───────────────┬──────────────────────────────────────────────────────────────┤
│ nav           │ main                                                         │
│               │  breadcrumb: prod-1 / acme (tenant) / payments (ns)           │
│               │  h1: Tenant acme — payments namespace                        │
│               │  tabs: [Workloads] [Telemetry] [Policies] [Cost]             │
│               │  h2: Workloads in payments                                   │
│               │  ┌───────────────────────────────────────────────────────┐   │
│               │  │ Name         Type  Replicas  Ready  CPU  Mem  Risk     │   │
│               │  │ api          Deploy 3        3/3    50%  1Gi  ✓        │   │
│               │  │ worker       Deploy 2        2/2    20%  2Gi  ! high   │   │
│               │  └───────────────────────────────────────────────────────┘   │
│               │  h2: Tenant isolation & quotas                               │
│               │  ┌──────────────────────┐ ┌──────────────────────┐          │
│               │  │ CPU quota 40/64      │ │ Mem quota 96/128Gi   │          │
│               │  │ isolation: enforced  │ │ RBAC: tenant-admin   │          │
│               │  └──────────────────────┘ └──────────────────────┘          │
│               │  [Export telemetry] [Deploy workload via manifest]           │
├───────────────┴──────────────────────────────────────────────────────────────┤
│ footer: API /api/v1/tenants/acme/namespaces/payments                         │
└──────────────────────────────────────────────────────────────────────────────┘
```
- Heading levels: h1 page, h2 sections; tabs are an ARIA tablist.
- Landmarks: header, nav, main, footer; breadcrumb is a `<nav aria-label="Breadcrumb">`.
- Keyboard entry point: breadcrumb → tabs arrow-key navigation → table.
- Accessibility notes [Q6]: tablist keyboard support; quota bars have text values; no color-only risk indicators.

## S-04 — Workload & Pod Detail (Phase 1)

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ [Logo]  Tenant: acme ▼   Cluster: prod-1 ▼         [search…] [chat 🤖] [user]│
├───────────────┬──────────────────────────────────────────────────────────────┤
│ nav           │ main                                                         │
│               │  breadcrumb: prod-1 / acme / payments / api                  │
│               │  h1: Service api (payments)                                  │
│               │  summary: 3/3 replicas · image api:v1.2.3 · risk: blocked    │
│               │  tabs: [Metrics] [Logs] [Traces] [Profiles] [Vulnerabilities]│
│               │  h2: Metrics — CPU / memory / latency                        │
│               │  [chart: time series — data-table alternative ↓]             │
│               │  h2: Recent logs                          [Open in Console]  │
│               │  ┌───────────────────────────────────────────────────────┐   │
│               │  │ 12:04:11 INFO started  pod/api-7f9c                   │   │
│               │  │ 12:04:13 ERROR timeout calling db (2)                 │   │
│               │  └───────────────────────────────────────────────────────┘   │
│               │  [Investigate with assistant] [View traces]                  │
├───────────────┴──────────────────────────────────────────────────────────────┤
│ footer: API /api/v1/clusters/prod-1/namespaces/payments/services/api        │
└──────────────────────────────────────────────────────────────────────────────┘
```
- Heading levels: h1 page, h2 panels; tabs ARIA.
- Landmarks: header, nav, main, footer.
- Keyboard entry point: tablist; chart has focusable summary + data table.
- Accessibility notes [Q6]: charts paired with data tables; log lines are selectable text; keyboard-only navigation through tabs and console link.

## S-05 — Monitoring Dashboards / Grafana Embedded (Phase 1)

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ [Logo]  Tenant: acme ▼   Cluster: prod-1 ▼         [search…] [chat 🤖] [user]│
├───────────────┬──────────────────────────────────────────────────────────────┤
│ nav ▸ Observe │ main                                                         │
│   Dashboards ◉│  breadcrumb: prod-1 / acme / dashboards / service-health     │
│               │  h1: Service Health Dashboards                               │
│               │  [Grafana panel embed: service health row]                   │
│               │  ┌───────────────────────────────────────────────────────┐   │
│               │  │  [ Time range ▼ ]  [ Refresh ]  [ Open in Grafana ↗ ] │   │
│               │  │  ── charts from Grafana (iframe/plugin) ──            │   │
│               │  └───────────────────────────────────────────────────────┘   │
│               │  h2: Linked data-source health                               │
│               │  Prometheus: ok  Loki: ok  Tempo: ok  Mimir: ok              │
├───────────────┴──────────────────────────────────────────────────────────────┤
│ footer: Grafana data source UID · API /api/v1/dashboards                     │
└──────────────────────────────────────────────────────────────────────────────┘
```
- Heading levels: h1 page, h2 section; embedded Grafana panel retains its own internal headings within its document boundary (iframe title provided).
- Landmarks: header, nav, main, footer; iframe/panel has accessible name.
- Keyboard entry point: time-range picker; iframe focus order follows embedded content.
- Accessibility notes [Q6]: embedded Grafana panels carry `title`/`aria-label`; a table-based fallback view is offered from the panel menu; keyboard-only navigation preserved.

## S-06 — Security Gate & Vulnerability Results (Phase 1)

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ [Logo]  Tenant: acme ▼   Cluster: prod-1 ▼         [search…] [chat 🤖] [user]│
├───────────────┬──────────────────────────────────────────────────────────────┤
│ nav ▸ Secure  │ main                                                         │
│   Security Gate◉│ breadcrumb: prod-1 / acme / security / gate               │
│   Policies    │  h1: Security Gate — admission decisions                     │
│               │  filters: [namespace ▼] [severity ▼] [decision ▼] [date ▼]   │
│               │  h2: Recent decisions                                       │
│               │  ┌───────────────────────────────────────────────────────┐   │
│               │  │ Time    Workload    Image        Decision  Reason     │   │
│               │  │ 12:01   deploy/api  api:v1.2.3   BLOCKED   3 high CVE │   │
│               │  │ 11:58   deploy/web  web:v2.0.1   ALLOWED   no veto    │   │
│               │  └───────────────────────────────────────────────────────┘   │
│               │  selected: api:v1.2.3                                        │
│               │  h2: Findings                                                │
│               │  ┌───────────────────────────────────────────────────────┐   │
│               │  │ CVE-2025-XXXX  HIGH  openssl  fix in 3.0.15           │   │
│               │  │ CVE-2025-YYYY  MED   libfoo   no fix                  │   │
│               │  └───────────────────────────────────────────────────────┘   │
│               │  audit note: "Blocked by policy p-sec-1; SBOM attached"      │
│               │  [View SBOM] [Export evidence] [Open policy]                 │
├───────────────┴──────────────────────────────────────────────────────────────┤
│ footer: audit trail immutable · CLI: k8smon get gate-decisions               │
└──────────────────────────────────────────────────────────────────────────────┘
```
- Heading levels: h1 page, h2 decision list/findings.
- Landmarks: header, nav, main, footer.
- Keyboard entry point: filter controls → decisions table (row selection via Enter) → findings.
- Accessibility notes [Q6]: decision/reason conveyed as text; color is redundant; filters labelled; WCAG 2.1 AA.

## S-07 — Policy Editor (Phase 1)

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ [Logo]  Tenant: acme ▼   Cluster: prod-1 ▼         [search…] [chat 🤖] [user]│
├───────────────┬──────────────────────────────────────────────────────────────┤
│ nav ▸ Secure  │ main                                                         │
│   Policies ◉  │  h1: Security Policies                                       │
│               │  ┌───────────────────┐  ┌──────────────────────────────────┐ │
│               │  │ Policies list     │  │ p-sec-1 (CRD: SecurityPolicy)    │ │
│               │  │ ▸ p-sec-1 (active)│  │ kind: SecurityPolicy             │ │
│               │  │ ▸ p-sec-2 (draft) │  │ spec.maxSeverity: high           │ │
│               │  │ [ + new policy ]  │  │ spec.blockUnsigned: true         │ │
│               │  │ [ extension SPI ] │  │ spec.plugins: [trivy, kyverno]   │ │
│               │  │                   │  │ [edit via CRD] [validate] [save] │ │
│               │  └───────────────────┘  └──────────────────────────────────┘ │
│               │  h2: Effective policy preview (dry-run)                      │
│               │  [YAML editor with line numbers / syntax; error region]       │
│               │  [Run dry-run] [Show audit diff]                             │
├───────────────┴──────────────────────────────────────────────────────────────┤
│ footer: kubectl k8smon policy validate <file>                                │
└──────────────────────────────────────────────────────────────────────────────┘
```
- Heading levels: h1 page, h2 preview.
- Landmarks: header, nav, main, footer.
- Keyboard entry point: policy list → editor; YAML editor fully keyboard operable.
- Accessibility notes [Q6]: editor has accessible label and error summary announced via live region; keyboard shortcuts documented.

## S-08 — Alerts & Incidents (Phase 1)

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ [Logo]  Tenant: acme ▼   Cluster: prod-1 ▼         [search…] [chat 🤖] [user]│
├───────────────┬──────────────────────────────────────────────────────────────┤
│ nav ▸ Observe │ main                                                         │
│   Alerts ◉    │  h1: Alerts & Incidents                                      │
│               │  [Active] [Silenced] [History]        [Create silence]       │
│               │  h2: Active alerts                                           │
│               │  ┌───────────────────────────────────────────────────────┐   │
│               │  │ Sev  Alert         Target        Since     Ack         │   │
│               │  │ CRIT HighCPU       payments/api  12:03     [ack]       │   │
│               │  │ WARN  DiskFill     node-3        12:00     —           │   │
│               │  └───────────────────────────────────────────────────────┘   │
│               │  h2: Incident detail                                         │
│               │  timeline / affected workloads / related traces/logs         │
│               │  [Investigate in Console] [View runbook]                     │
├───────────────┴──────────────────────────────────────────────────────────────┤
│ footer: CLI: k8smon alerts --tenant acme                                      │
└──────────────────────────────────────────────────────────────────────────────┘
```
- Heading levels: h1, h2; tabs ARIA.
- Landmarks: header, nav, main, footer.
- Keyboard entry point: tabs → alert table rows → ternary action buttons.
- Accessibility notes [Q6]: severity as text abbreviation + icon; table row actions reachable by keyboard.

## S-09 — Investigation Console (Phase 2)

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ [Logo]  Tenant: acme ▼   Cluster: prod-1 ▼         [search…] [chat 🤖] [user]│
├───────────────┬──────────────────────────────────────────────────────────────┤
│ nav ▸ Investigate│ main                                                      │
│   Console ◉   │  h1: Investigation Console                                   │
│               │  ┌─────────────────────────────┬──────────────────────────┐ │
│               │  │ Query editor (PromQL/LogQL/ │ Chat assistant 🤖        │ │
│               │  │ OTLP filter)                │ [local model: llama3.1]  │ │
│               │  │ > topk(5, rate(...))        │ user: why is api slow?   │ │
│               │  │ [Run query]                 │ bot: root cause: db …    │ │
│               │  │ Results table               │ [sources: metrics, logs] │ │
│               │  └─────────────────────────────┴──────────────────────────┘ │
│               │  h2: RAG context & citations                                 │
│               │  [chunk 1: log snippet] [chunk 2: trace span]                │
│               │  [Save investigation] [Share link]                           │
├───────────────┴──────────────────────────────────────────────────────────────┤
│ footer: CLI: k8smon investigate --tenant acme --cluster prod-1               │
└──────────────────────────────────────────────────────────────────────────────┘
```
- Heading levels: h1 page, h2 context citations.
- Landmarks: header, nav, main, footer; chat log is a labelled region with `aria-live="polite"`.
- Keyboard entry point: query editor; chat input; send via Enter (Shift+Enter newline).
- Accessibility notes [Q6]: assistant streaming responses announced politely; citations link to data tables; model provider shown as text.

## S-10 — Data Pipeline & Backends (Phase 2)

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ [Logo]  Tenant: acme ▼   Cluster: prod-1 ▼         [search…] [chat 🤖] [user]│
├───────────────┬──────────────────────────────────────────────────────────────┤
│ nav ▸ Settings│ main                                                         │
│   Data Pipeline◉│ h1: Data Pipeline & Backends                               │
│               │  h2: Ingestion                                               │
│               │   streaming: [Kafka ▼] (optional Kinesis) status: ok         │
│               │   batch: [object storage: MinIO/S3 ▼] status: ok             │
│               │  h2: Storage                                                 │
│               │   TSDB: [Mimir ▼]  columnar: [ClickHouse ▼]                  │
│               │   retention: 30d → tier: 180d                                │
│               │  h2: Vector store (RAG)                                      │
│               │   [pgvector ▼] status: ok   re-index [Run]                   │
│               │  [Apply config] [Test connections]                            │
├───────────────┴──────────────────────────────────────────────────────────────┤
│ footer: CRD DataBackend · CLI: k8smon get backends                           │
└──────────────────────────────────────────────────────────────────────────────┘
```
- Heading levels: h1, h2; controls are labelled selects.
- Landmarks: header, nav, main, footer.
- Keyboard entry point: first backend select.
- Accessibility notes [Q6]: status as text+icon; connection test results in live region.

## S-11 — CNI/CSI Monitoring (Phase 2)

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ [Logo]  Tenant: acme ▼   Cluster: prod-1 ▼         [search…] [chat 🤖] [user]│
├───────────────┬──────────────────────────────────────────────────────────────┤
│ nav ▸ Infra   │ main                                                         │
│   CNI/CSI ◉   │  h1: CNI / CSI Monitoring                                    │
│               │  h2: Detected adapters                                       │
│               │  ┌───────────────────────────────────────────────────────┐   │
│               │  │ CNI: Cilium (Tetragon ✓)   Policy coverage: 82%       │   │
│               │  │ CNI: Calico (not installed)                           │   │
│               │  │ CSI: Rook/Ceph (healthy)   Pools: 2/2                 │   │
│               │  │ CSI: Portworx (not configured)                        │   │
│               │  └───────────────────────────────────────────────────────┘   │
│               │  h2: Posture findings                                        │
│               │  [weak network policy in ns default] [encryption disabled]   │
├───────────────┴──────────────────────────────────────────────────────────────┤
│ footer: CLI: k8smon get infra --cluster prod-1                               │
└──────────────────────────────────────────────────────────────────────────────┘
```
- Heading levels: h1, h2.
- Landmarks: header, nav, main, footer.
- Keyboard entry point: adapter list → findings.
- Accessibility notes [Q6]: text statuses; no color-only health.

## S-12 — FinOps Overview (basic, Phase 2)

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ [Logo]  Tenant: acme ▼   Cluster: prod-1 ▼         [search…] [chat 🤖] [user]│
├───────────────┬──────────────────────────────────────────────────────────────┤
│ nav ▸ Optimize│ main                                                         │
│   FinOps ◉    │  h1: Cost Allocation (basic)                                 │
│               │  h2: By tenant / namespace                                   │
│               │  ┌───────────────────────────────────────────────────────┐   │
│               │  │ Tenant   Namespace  CPU-hrs  Mem-GB-hrs  Est. cost    │   │
│               │  │ acme     payments   120      400          $98         │   │
│               │  │ acme     frontend   60       120          $31         │   │
│               │  └───────────────────────────────────────────────────────┘   │
│               │  cost model: [on-prem rates ▼] (pluggable)                   │
│               │  note: advanced FinOps dashboards are out of scope for v1    │
├───────────────┴──────────────────────────────────────────────────────────────┤
│ footer: CLI: k8smon get finops --tenant acme                                 │
└──────────────────────────────────────────────────────────────────────────────┘
```
- Heading levels: h1, h2.
- Landmarks: header, nav, main, footer.
- Keyboard entry point: cost-model selector → table sort headers.
- Accessibility notes [Q6]: sortable headers exposed with `aria-sort`; numbers aligned and labelled.

## S-13 — Profiles & AI Analysis (Phase 3)

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ [Logo]  Tenant: acme ▼   Cluster: prod-1 ▼         [search…] [chat 🤖] [user]│
├───────────────┬──────────────────────────────────────────────────────────────┤
│ nav ▸ Investigate│ main                                                      │
│   Profiles ◉  │  breadcrumb: prod-1 / acme / payments / api / profiles       │
│               │  h1: Profiles & Performance Analysis — api                   │
│               │  notice: eBPF requires kernel 5.4+ BTF (detected ✓)          │
│               │  h2: Flamegraph (Java / Python / Go / Rust)                  │
│               │  [flamegraph — data table alternative ↓]                     │
│               │  h2: AI performance findings                                 │
│               │  · hot path: JSON serialization (Java) — 38% CPU             │
│               │  [evidence: profile sample]                                  │
│               │  [Ask assistant about this profile]                          │
├───────────────┴──────────────────────────────────────────────────────────────┤
│ footer: OTLP profiles endpoint · CLI: k8smon get profiles <workload>         │
└──────────────────────────────────────────────────────────────────────────────┘
```
- Heading levels: h1, h2.
- Landmarks: header, nav, main, footer.
- Keyboard entry point: flamegraph focusable with textual summary; findings list.
- Accessibility notes [Q6]: flamegraph has a table view of top frames; AI findings cite evidence and are labelled as model-generated.

## S-14 — Settings & Access (Phase 1)

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ [Logo]  Tenant: acme ▼   Cluster: prod-1 ▼         [search…] [chat 🤖] [user]│
├───────────────┬──────────────────────────────────────────────────────────────┤
│ nav ▸ Settings│ main                                                         │
│   Access ◉    │  h1: Settings & Access                                       │
│               │  tabs: [Clusters] [Tenants] [Roles & RBAC] [Integrations]    │
│               │  h2: Roles & RBAC (mirrors Kubernetes RBAC)                  │
│               │  ┌───────────────────────────────────────────────────────┐   │
│               │  │ Role            Scope          Subjects              │   │
│               │  │ tenant-admin    tenant acme    group:acme-ops        │   │
│               │  │ viewer          cluster        group:sre-readonly    │   │
│               │  └───────────────────────────────────────────────────────┘   │
│               │  h2: Integrations                                            │
│               │  CI/CD: ArgoCD sync ✓ · Flux ✓ · GitHub Actions webhook ✓    │
│               │  OTel collectors: 14 healthy                                 │
│               │  [Add cluster] [Sync RBAC from cluster]                      │
├───────────────┴──────────────────────────────────────────────────────────────┤
│ footer: API /api/v1/settings · CLI: k8smon get roles                         │
└──────────────────────────────────────────────────────────────────────────────┘
```
- Heading levels: h1, h2; tabs ARIA.
- Landmarks: header, nav, main, footer.
- Keyboard entry point: tabs; table actions.
- Accessibility notes [Q6]: RBAC table headers labelled; destructive actions confirm via keyboard-accessible dialog.

---

## CLI & Manifest Entry Points (parallel to the dashboard) [Q1]

```
$ k8smon get workloads --tenant acme --cluster prod-1
NAME     NAMESPACE  READY  CPU   MEM  RISK
api      payments   3/3    50%   1Gi  blocked (security gate)
worker   payments   2/2    20%   2Gi  high
```
- Keyboard-first CLI with plain-text tables and `--output json|yaml`; screen-reader-friendly (no cursor positioning) [Q6].
- CRDs (`Workload`, `Tenant`, `SecurityPolicy`, `DataBackend`) are the shared API source of truth; dashboard and CLI render the same objects [Q1].

## Accessibility Summary [Q6]
- Target: **WCAG 2.1 AA**, keyboard-only navigation, screen reader support across all screens.
- Every screen: one `h1`, landmark regions (`header`, `nav`, `main`, `footer`), skip-to-content link, visible focus, no color-only status, charts with data-table fallbacks, labelled controls, live-region announcements for async actions.
- CLI is keyboard-first by nature and avoids ANSI cursor repositioning for screen reader compatibility.
