# Refined Mockups — Kubernetes Monitoring Operator

## Sources
- [wireframes] Rough mockups — aidlc/spaces/default/intents/261231-k8s-monitoring-operator/ideation/rough-mockups/wireframes.md (14 screens S-01–S-14)
- [user-flow] Rough mockups — aidlc/spaces/default/intents/261231-k8s-monitoring-operator/ideation/rough-mockups/user-flow.md
- [stories] User Stories — aidlc/spaces/default/intents/261231-k8s-monitoring-operator/inception/user-stories/stories.md (US1.1–US11.3)
- [requirements] Requirements Analysis — aidlc/spaces/default/intents/261231-k8s-monitoring-operator/inception/requirements-analysis/requirements.md (FR1–FR16, NFR1–NFR12)
- [team-practices] Practices Discovery — aidlc/spaces/default/intents/261231-k8s-monitoring-operator/inception/practices-discovery/team-practices.md

## Confirmed design answers (Q1–Q7)

- **Screens (Q1):** All Phase 1 MVP screens refined to mid-to-high fidelity — S-01 Install & Onboarding, S-02 Cluster Overview, S-03 Tenant/Namespace Workspace, S-04 Workload & Pod Detail, S-05 Monitoring Dashboards (Grafana), S-06 Security Gate & Vulnerability Results, S-07 Policy Editor, S-08 Alerts & Incidents, S-14 Settings & Access. Phase 2 screens (S-09 Investigation Console, S-10 Data Pipeline & Backends, S-11 CNI/CSI Monitoring, S-12 FinOps Overview) and Phase 3 screen (S-13 Profiles & AI Analysis) are listed at wireframe level only, deferred to later refinement.
- **Interaction patterns (Q2):** Stepper for onboarding; breadcrumbs + tabs for hierarchy navigation; modals for destructive actions; progressive disclosure for advanced settings; inline validation on forms; confirmation dialogs for deletes.
- **Screen states (Q3):** Every refined screen specifies all five states — empty, loading, success/populated, error, partial/edge — with concrete acceptance criteria.
- **Design system (Q4):** Aligned with Kubernetes dashboard conventions (resource tables, YAML editors, namespace selectors), greenfield with familiar Grafana/Kubernetes patterns.
- **Accessibility (Q5):** WCAG 2.1 AA + keyboard-only + screen reader across all dashboard screens; CLI keyboard-first by nature.
- **Responsive breakpoints (Q6):** Mobile-first — <768px mobile (single column), 768–1023px tablet (two columns, collapsible nav), >1024px desktop (full layout); touch targets 44x44px minimum.
- **CLI (Q7):** Plain-text tables default, `--output json|yaml`, shell completion (bash/zsh/fish), keyboard-first navigation, screen-reader-friendly output.

---

## Screen Index

| # | Screen | Phase | Fidelity | States Covered | Primary Stories |
|---|--------|-------|----------|----------------|-----------------|
| S-01 | Install & Onboarding | 1 | Mid-high | empty, loading, success, error, partial | US1.1, US1.2, US1.3, US1.6 |
| S-02 | Cluster Overview | 1 | Mid-high | empty, loading, success, error, partial | US1.3, US2.3, US7.2 |
| S-03 | Tenant / Namespace Workspace | 1 | Mid-high | empty, loading, success, error | US4.1, US4.2, US4.4, US7.3 |
| S-04 | Workload & Pod Detail | 1 | Mid-high | empty, loading, success, error | US3.3, US4.5, US7.3, US8.1 |
| S-05 | Monitoring Dashboards (Grafana) | 1 | Mid-high | empty, loading, success, error | US2.3, US3.3, US7.5 |
| S-06 | Security Gate & Vulnerability Results | 1 | Mid-high | empty, loading, success, error | US6.3, US6.4, US6.6, US7.4 |
| S-07 | Policy Editor | 1 | Mid-high | empty, loading, success, error | US5.1, US5.2, US6.7 |
| S-08 | Alerts & Incidents | 1 | Mid-high | empty, loading, success, error | US2.4, US7.4, US7.2 |
| S-09 | Investigation Console | 2 | Wireframe | empty, loading, success, error | US7.7, US9.2 |
| S-10 | Data Pipeline & Backends | 2 | Wireframe | empty, loading, success, error | US3.4, US3.5, US9.6 |
| S-11 | CNI/CSI Monitoring | 2 | Wireframe | empty, loading, success, error | US2.5 |
| S-12 | FinOps Overview (basic) | 2 | Wireframe | empty, loading, success, error | US2.6 |
| S-13 | Profiles & AI Analysis | 3 | Wireframe | empty, loading, success, error | US9.4, US9.5 |
| S-14 | Settings & Access | 1 | Mid-high | empty, loading, success, error | US4.6, US4.7, US8.3 |

---

## S-01 — Install & Onboarding (Phase 1)

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ [Logo]  Kubernetes Monitoring Operator    [Cluster: none ▼] [?] [profile ▼]  │
├──────────────────────────────────────────────────────────────────────────────┤
│ skip-to-content                                                              │
│                                                                              │
│ main                                                                         │
│  h1: Get started with the operator                                           │
│  p: Install the monitoring operator and connect your first cluster.          │
│                                                                              │
│  ┌─ stepper ─────────────────────────────────────────────────────────────┐   │
│  │ 1 [✓] Install operator    2 [✓] Connect cluster    3 [○] Discover     │   │
│  │    [✓] manifests applied    [✓] kubeconfig added   [ ] workloads       │   │
│  │    [✓] CRDs installed                                            [next] │   │
│  │    [✓] offline mirror checked                                     │   │
│  └────────────────────────────────────────────────────────────────────────┘   │
│                                                                              │
│  h2: Step 3 — Auto-discover cluster capabilities                             │
│  ┌──────────────────────────┐ ┌──────────────────────────┐                  │
│  │ eBPF profiling            │ │ CNI / CSI detected       │                  │
│  │ kernel 5.15   [● BTF ✓]   │ │ Cilium (Tetragon ✓)      │                  │
│  │ air-gapped    [● offline] │ │ Rook/Ceph (healthy)      │                  │
│  │ Grafana stack [○ absent]  │ │ Portworx (not configured)│                  │
│  └──────────────────────────┘ └──────────────────────────┘                  │
│                                                                              │
│  [install monitoring stack]   [next: cluster overview →]                     │
│                                                                              │
│  alert-region: Air-gapped mode — offline bundle required (status: ok)       │
│                                                                              │
├──────────────────────────────────────────────────────────────────────────────┤
│ footer: API /api/v1 · CLI: k8smon get setup · docs · [chat 🤖]              │
└──────────────────────────────────────────────────────────────────────────────┘
```

- **Heading levels:** h1 page title, h2 per step card.
- **Landmarks:** header (cluster picker), nav (setup stepper), main (step cards), footer.
- **Keyboard entry point:** first incomplete step checkbox; full tab order through steps; Enter activates.
- **Accessibility:** form controls have programmatic labels; capability status uses text + icon (not color alone); WCAG 2.1 AA contrast; skip-to-content link is first focusable element.

### Five states
| State | Rendering |
|-------|-----------|
| empty | Initial onboarding view: no cluster connected, all step checkboxes unchecked, "Install operator" primary CTA visible. |
| loading | Stepper shows spinner on the active step; "Installing…" inline text; step buttons disabled until install completes. |
| success | All three steps checked; "next: cluster overview" button enabled; alert region shows "Install complete — cluster connected". |
| error | Failed step shows inline error text below the step (e.g., "Offline bundle not found — import the OCI bundle first"); retry button appears; no color-only indication. |
| partial | Some capabilities detected (e.g., BTF present, Grafana absent); undetected items shown as "not configured" text with "configure later" link; install can continue. |

---

## S-02 — Cluster Overview (Phase 1)

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ [Logo]  Tenant: acme ▼   Cluster: prod-1 ▼   [search Ctrl+K] [chat 🤖] [user]│
├───────────────┬──────────────────────────────────────────────────────────────┤
│ nav           │ main                                                         │
│ ▸ Observe     │  h1: Cluster prod-1 — Overview                               │
│   Overview ◉  │  ┌────────────┬────────────┬────────────┬────────────┐       │
│   Dashboards  │  │ Nodes 12   │ Pods 184   │ Alerts 3   │ Risk 2     │       │
│   Alerts      │  │ 11 ready   │ 176 running│ 1 critical │ 2 blocked  │       │
│ ▸ Secure      │  └────────────┴────────────┴────────────┴────────────┘       │
│   Security Gate│ [Health timeline: 24h sparkline — data-table fallback below]│
│   Policies    │  ┌───────────────────────────────────────────────────────┐   │
│ ▸ Investigate │  │   Time   |   CPU   |   Mem   |   Net   |   Pods    │   │
│   Console     │  │ 12:00    |  45%    |  62%    |  1.2G   |  184      │   │
│ ▸ Optimize    │  │ 12:05    |  48%    |  65%    |  1.4G   |  184      │   │
│   FinOps      │  └───────────────────────────────────────────────────────┘   │
│ ▸ Infra       │  h2: Active alerts                                           │
│   CNI/CSI     │  ┌───────────────────────────────────────────────────────┐   │
│ ▸ Settings    │  │ ! HighCPU  ns/payments/api  since 12:03  [ack] [view]│   │
│               │  └───────────────────────────────────────────────────────┘   │
│               │  h2: Blocked deployments                                     │
│               │  ┌───────────────────────────────────────────────────────┐   │
│               │  │ ✕ image/api:v1.2.3  CVE-2025-XXXX high  reason…    │   │
│               │  └───────────────────────────────────────────────────────┘   │
│               │  h2: Workloads (top 10 by alert/risk)                        │
│               │  ┌───────────────────────────────────────────────────────┐   │
│               │  │ Name         Namespace  Status  CPU  Mem  Risk        │   │
│               │  │ api          payments   Running 50%   1Gi  blocked   │   │
│               │  │ worker       payments   Running 20%   2Gi  high      │   │
│               │  └───────────────────────────────────────────────────────┘   │
├───────────────┴──────────────────────────────────────────────────────────────┤
│ footer: API /api/v1 · CLI: k8smon get cluster prod-1                        │
└──────────────────────────────────────────────────────────────────────────────┘
```

- **Heading levels:** h1 page, h2 panel sections.
- **Landmarks:** header (tenant/cluster pickers, search), nav (left navigation), main (KPI cards, timeline, tables), footer.
- **Keyboard entry point:** skip-link to main; search `Ctrl/Cmd+K`; left nav reachable via Tab/arrow keys.
- **Accessibility:** KPI cards are semantic `<dl>`; sparkline has numbered data-table alternative; status conveyed by text + shape (not color alone); WCAG 2.1 AA.

### Five states
| State | Rendering |
|-------|-----------|
| empty | Fresh cluster with no workloads: KPI cards show "0" with "No data yet" text; timeline shows empty-state illustration with "Connect workloads to see telemetry"; workloads table shows "No workloads discovered. Run auto-discovery." |
| loading | Skeleton screens in place of KPI values and timeline; table rows show placeholder skeletons; "Loading cluster data…" live-region announcement. |
| success | All KPI cards populated with real values; timeline shows 24h sparkline; alerts table lists active alerts; workloads table lists running workloads. |
| error | Cluster unreachable: error banner at top of main ("Cannot reach cluster prod-1 — check connectivity"); KPI cards show "—" with "unavailable" text; retry button next to each card. |
| partial | Some nodes not reporting: KPI cards show available counts; timeline has gaps marked "no data"; workloads table shows a warning banner "3 of 12 nodes reporting". |

---

## S-03 — Tenant / Namespace Workspace (Phase 1)

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ [Logo]  Tenant: acme ▼   Cluster: prod-1 ▼   [search Ctrl+K] [chat 🤖] [user]│
├───────────────┬──────────────────────────────────────────────────────────────┤
│ nav           │ main                                                         │
│               │  nav-breadcrumb: prod-1 / acme (tenant) / payments (ns)      │
│               │  h1: Tenant acme — payments namespace                        │
│               │  tablist: [Workloads] [Telemetry] [Policies] [Cost]          │
│               │  h2: Workloads in payments                                   │
│               │  ┌───────────────────────────────────────────────────────┐   │
│               │  │ Name         Type   Replicas  Ready  CPU  Mem  Risk   │   │
│               │  │ api          Deploy 3        3/3    50%  1Gi  ✓ ok    │   │
│               │  │ worker       Deploy 2        2/2    20%  2Gi  ! high  │   │
│               │  └───────────────────────────────────────────────────────┘   │
│               │  h2: Tenant isolation & quotas                               │
│               │  ┌──────────────────────┐ ┌──────────────────────┐          │
│               │  │ CPU quota 40/64      │ │ Mem quota 96/128Gi   │          │
│               │  │ isolation: enforced  │ │ RBAC: tenant-admin   │          │
│               │  └──────────────────────┘ └──────────────────────┘          │
│               │  [Export telemetry] [Deploy workload via manifest]           │
├───────────────┴──────────────────────────────────────────────────────────────┤
│ footer: API /api/v1/tenants/acme/namespaces/payments                        │
└──────────────────────────────────────────────────────────────────────────────┘
```

- **Heading levels:** h1 page, h2 sections; tabs are an ARIA tablist.
- **Landmarks:** header, nav, main, footer; breadcrumb is `<nav aria-label="Breadcrumb">`.
- **Keyboard entry point:** breadcrumb → tablist arrow-key navigation → table.
- **Accessibility:** tablist keyboard support; quota bars have text values; no color-only risk indicators; WCAG 2.1 AA.

### Five states
| State | Rendering |
|-------|-----------|
| empty | New tenant with no workloads: "No workloads in this namespace" empty-state illustration + "Deploy workload via manifest" CTA; quota cards show "0/64" with "not set" text. |
| loading | Workloads table shows skeleton rows; quota cards show skeleton placeholders; "Loading tenant data…" live-region announcement. |
| success | Workloads table populated; quota cards show actual usage vs limits; isolation status "enforced" with text badge. |
| error | Tenant not found or access denied: error banner "Cannot access tenant acme — check your RBAC role"; back link to tenant list. |
| partial | Some workloads not ready: table shows workloads with mixed Ready status; warning text "2 of 5 workloads not ready" above table. |

---

## S-04 — Workload & Pod Detail (Phase 1)

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ [Logo]  Tenant: acme ▼   Cluster: prod-1 ▼   [search Ctrl+K] [chat 🤖] [user]│
├───────────────┬──────────────────────────────────────────────────────────────┤
│ nav           │ main                                                         │
│               │  breadcrumb: prod-1 / acme / payments / api                  │
│               │  h1: Service api (payments)                                  │
│               │  summary: 3/3 replicas · image api:v1.2.3 · risk: blocked    │
│               │  tablist: [Metrics] [Logs] [Traces] [Profiles] [Vulnerabilities]│
│               │  h2: Metrics — CPU / memory / latency                        │
│               │  [chart: time series — data-table alternative below]         │
│               │  ┌───────────────────────────────────────────────────────┐   │
│               │  │   Time   |   CPU   |   Mem   |   Latency P95        │   │
│               │  │ 12:00    |  45%    |  62%    |  120ms               │   │
│               │  │ 12:05    |  48%    |  65%    |  135ms               │   │
│               │  └───────────────────────────────────────────────────────┘   │
│               │  h2: Recent logs                          [Open in Console]  │
│               │  ┌───────────────────────────────────────────────────────┐   │
│               │  │ 12:04:11 INFO  started  pod/api-7f9c                │   │
│               │  │ 12:04:13 ERROR timeout calling db (2)               │   │
│               │  └───────────────────────────────────────────────────────┘   │
│               │  [Investigate with assistant] [View traces]                │
├───────────────┴──────────────────────────────────────────────────────────────┤
│ footer: API /api/v1/clusters/prod-1/namespaces/payments/services/api        │
└──────────────────────────────────────────────────────────────────────────────┘
```

- **Heading levels:** h1 page, h2 panels; tabs ARIA tablist.
- **Landmarks:** header, nav, main, footer.
- **Keyboard entry point:** tablist; chart has focusable summary + data table.
- **Accessibility:** charts paired with data tables; log lines are selectable text; keyboard-only navigation through tabs and console link; WCAG 2.1 AA.

### Five states
| State | Rendering |
|-------|-----------|
| empty | Workload discovered but no telemetry yet: "No metrics available — data collection starting" empty state; log panel shows "No logs yet"; traces tab shows "No traces captured". |
| loading | Chart shows skeleton time-series; log panel shows "Loading logs…" spinner; tabs remain navigable. |
| success | Charts show real time-series data; logs panel lists recent log lines; vulnerabilities tab lists findings with severity text labels. |
| error | Telemetry backend unreachable: error banner "Cannot load telemetry for service api — collector offline"; each panel shows its own error with retry. |
| partial | Some telemetry types missing (e.g., profiles not available because eBPF not supported on this node): tab shows "Profiles not available — eBPF requires kernel 5.4+ BTF" with "learn more" link. |

---

## S-05 — Monitoring Dashboards (Grafana Embedded) (Phase 1)

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ [Logo]  Tenant: acme ▼   Cluster: prod-1 ▼   [search Ctrl+K] [chat 🤖] [user]│
├───────────────┬──────────────────────────────────────────────────────────────┤
│ nav ▸ Observe │ main                                                         │
│   Dashboards ◉│  breadcrumb: prod-1 / acme / dashboards / service-health     │
│               │  h1: Service Health Dashboards                               │
│               │  [Grafana panel embed: service health row]                   │
│               │  ┌───────────────────────────────────────────────────────┐   │
│               │  │  [ Time range ▼ ]  [ Refresh ]  [ Open in Grafana ↗ ]│   │
│               │  │  ── charts from Grafana (iframe/plugin) ──           │   │
│               │  └───────────────────────────────────────────────────────┘   │
│               │  h2: Linked data-source health                               │
│               │  Prometheus: ok   Loki: ok   Tempo: ok   Mimir: ok          │   │
│               │  ┌───────────────────────────────────────────────────────┐   │
│               │  │  Source  | Status | Last scrape |  Error rate        │   │
│               │  │ Prometheus| ok    | 12s ago     | 0.1%              │   │
│               │  │ Loki     | ok    | 15s ago     | 0.0%              │   │
│               │  └───────────────────────────────────────────────────────┘   │
├───────────────┴──────────────────────────────────────────────────────────────┤
│ footer: Grafana data source UID · API /api/v1/dashboards                     │
└──────────────────────────────────────────────────────────────────────────────┘
```

- **Heading levels:** h1 page, h2 section; embedded Grafana panel carries `title`/`aria-label`.
- **Landmarks:** header, nav, main, footer; iframe/panel has accessible name.
- **Keyboard entry point:** time-range picker; iframe focus order follows embedded content.
- **Accessibility:** embedded Grafana panels carry `title`/`aria-label`; a table-based fallback view is offered from the panel menu; keyboard-only navigation preserved; WCAG 2.1 AA.

### Five states
| State | Rendering |
|-------|-----------|
| empty | No dashboards configured yet: "No dashboards available" empty state + "Create dashboard" or "Import from catalog" CTA; datasource health table shows "—" until stack is ready. |
| loading | Grafana embed shows skeleton placeholder; "Loading dashboard…" live-region announcement; datasource health table shows skeletons. |
| success | Grafana panels render real charts; datasource health table shows all sources "ok" with last-scrape timestamps. |
| error | Grafana unreachable: error banner "Grafana datasource unavailable — check stack health"; fallback table view offered; "Open in Grafana" link disabled with tooltip. |
| partial | Some datasources degraded (e.g., Tempo slow): health table shows "degraded" text badge for that source; charts from healthy sources continue to render. |

---

## S-06 — Security Gate & Vulnerability Results (Phase 1)

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ [Logo]  Tenant: acme ▼   Cluster: prod-1 ▼   [search Ctrl+K] [chat 🤖] [user]│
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
│               │  │ CVE-2025-XXXX  HIGH  openssl  fix in 3.0.15         │   │
│               │  │ CVE-2025-YYYY  MED   libfoo   no fix                │   │
│               │  └───────────────────────────────────────────────────────┘   │
│               │  audit note: "Blocked by policy p-sec-1; SBOM attached"      │
│               │  [View SBOM] [Export evidence] [Open policy]                 │
├───────────────┴──────────────────────────────────────────────────────────────┤
│ footer: audit trail immutable · CLI: k8smon get gate-decisions              │
└──────────────────────────────────────────────────────────────────────────────┘
```

- **Heading levels:** h1 page, h2 decision list/findings.
- **Landmarks:** header, nav, main, footer.
- **Keyboard entry point:** filter controls → decisions table (row selection via Enter) → findings.
- **Accessibility:** decision/reason conveyed as text; color is redundant; filters labelled; WCAG 2.1 AA.

### Five states
| State | Rendering |
|-------|-----------|
| empty | No admission decisions yet: "No gate decisions" empty state + "Deploy a workload to see decisions" CTA; findings panel shows "No findings". |
| loading | Decisions table shows skeleton rows; "Loading gate decisions…" live-region announcement. |
| success | Decisions table populated with BLOCKED/ALLOWED entries; findings panel lists CVEs with severity text labels; audit note visible. |
| error | Scanner unavailable: error banner "Vulnerability scan unavailable — admission decisions may be incomplete"; fail-closed banner explains workloads are blocked until scan completes. |
| partial | Some images scanned, others pending: table shows "scan pending" status for unscanned images; completed images show findings. |

---

## S-07 — Policy Editor (Phase 1)

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ [Logo]  Tenant: acme ▼   Cluster: prod-1 ▼   [search Ctrl+K] [chat 🤖] [user]│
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

- **Heading levels:** h1 page, h2 preview.
- **Landmarks:** header, nav, main, footer.
- **Keyboard entry point:** policy list → editor; YAML editor fully keyboard operable.
- **Accessibility:** editor has accessible label and error summary announced via live region; keyboard shortcuts documented; WCAG 2.1 AA.

### Five states
| State | Rendering |
|-------|-----------|
| empty | No policies defined: "No security policies" empty state + "Create policy" CTA; extension SPI link visible; preview panel empty with "Select a policy to preview". |
| loading | Policy list shows skeletons; YAML editor shows "Loading policy…"; preview shows skeleton. |
| success | Policy list populated; YAML editor shows policy content; dry-run preview shows evaluation results. |
| error | Invalid YAML: error region below editor ("Invalid policy: spec.maxSeverity must be one of [critical, high, medium, low]"); save button disabled; previous valid policy retained. |
| partial | Policy references an unregistered plugin: warning banner "Plugin 'kyverno' not registered — policy will degrade to native checks"; policy can still be saved with warning. |

---

## S-08 — Alerts & Incidents (Phase 1)

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ [Logo]  Tenant: acme ▼   Cluster: prod-1 ▼   [search Ctrl+K] [chat 🤖] [user]│
├───────────────┬──────────────────────────────────────────────────────────────┤
│ nav ▸ Observe │ main                                                         │
│   Alerts ◉    │  h1: Alerts & Incidents                                      │
│               │  tablist: [Active] [Silenced] [History]  [Create silence]    │
│               │  h2: Active alerts                                           │
│               │  ┌───────────────────────────────────────────────────────┐   │
│               │  │ Sev  Alert         Target        Since     Ack        │   │
│               │  │ CRIT HighCPU       payments/api  12:03     [ack]     │   │
│               │  │ WARN  DiskFill     node-3        12:00     —         │   │
│               │  └───────────────────────────────────────────────────────┘   │
│               │  h2: Incident detail                                         │
│               │  timeline / affected workloads / related traces/logs         │
│               │  [Investigate in Console] [View runbook]                     │
├───────────────┴──────────────────────────────────────────────────────────────┤
│ footer: CLI: k8smon alerts --tenant acme                                     │
└──────────────────────────────────────────────────────────────────────────────┘
```

- **Heading levels:** h1, h2; tabs ARIA tablist.
- **Landmarks:** header, nav, main, footer.
- **Keyboard entry point:** tabs → alert table rows → action buttons.
- **Accessibility:** severity as text abbreviation + icon; table row actions reachable by keyboard; WCAG 2.1 AA.

### Five states
| State | Rendering |
|-------|-----------|
| empty | No active alerts: "No active alerts" empty state + "View alert history" link; incident detail panel shows "Select an alert to see details". |
| loading | Alert table shows skeleton rows; "Loading alerts…" live-region announcement. |
| success | Alert table populated with severity, alert name, target, since, ack status; incident detail shows timeline and related traces/logs. |
| error | Alertmanager unreachable: error banner "Cannot load alerts — Alertmanager offline"; last-known alerts shown as stale with timestamp. |
| partial | Some alerts silenced: table shows active count vs silenced count; "2 active, 5 silenced" text banner above table. |

---

## S-14 — Settings & Access (Phase 1)

```
┌──────────────────────────────────────────────────────────────────────────────┐
│ [Logo]  Tenant: acme ▼   Cluster: prod-1 ▼   [search Ctrl+K] [chat 🤖] [user]│
├───────────────┬──────────────────────────────────────────────────────────────┤
│ nav ▸ Settings│ main                                                         │
│   Access ◉    │  h1: Settings & Access                                       │
│               │  tablist: [Clusters] [Tenants] [Roles & RBAC] [Integrations]│
│               │  h2: Roles & RBAC (mirrors Kubernetes RBAC)                  │
│               │  ┌───────────────────────────────────────────────────────┐   │
│               │  │ Role            Scope          Subjects              │   │
│               │  │ tenant-admin    tenant acme    group:acme-ops        │   │
│               │  │ viewer          cluster        group:sre-readonly    │   │
│               │  └───────────────────────────────────────────────────────┘   │
│               │  h2: Integrations                                            │
│               │  CI/CD: ArgoCD sync ✓ · Flux ✓ · GitHub Actions webhook ✓    │   │
│               │  OTel collectors: 14 healthy                                 │   │
│               │  [Add cluster] [Sync RBAC from cluster]                      │
├───────────────┴──────────────────────────────────────────────────────────────┤
│ footer: API /api/v1/settings · CLI: k8smon get roles                         │
└──────────────────────────────────────────────────────────────────────────────┘
```

- **Heading levels:** h1, h2; tabs ARIA tablist.
- **Landmarks:** header, nav, main, footer.
- **Keyboard entry point:** tabs; table actions.
- **Accessibility:** RBAC table headers labelled; destructive actions confirm via keyboard-accessible dialog; WCAG 2.1 AA.

### Five states
| State | Rendering |
|-------|-----------|
| empty | No clusters registered: "No clusters" empty state + "Add cluster" CTA; RBAC table empty with "No roles defined"; integrations show "not configured". |
| loading | Tables show skeleton rows; "Loading settings…" live-region announcement. |
| success | Clusters, tenants, roles, and integrations tables populated; sync status shown with checkmarks. |
| error | Cluster sync failed: error banner "Failed to sync RBAC from cluster — check cluster connectivity"; retry button visible. |
| partial | Some integrations healthy, others not: table shows per-integration status text (e.g., "ArgoCD: synced", "GitHub Actions: not configured"). |

---

## CLI Entry Points (parallel to dashboard) [Q1][Q7]

```
$ k8smon get workloads --tenant acme --cluster prod-1
NAME     NAMESPACE  READY  CPU   MEM  RISK
api      payments   3/3    50%   1Gi  blocked (security gate)
worker   payments   2/2    20%   2Gi  high

$ k8smon get gate-decisions --tenant acme --output json
[
  {"time":"12:01","workload":"deploy/api","image":"api:v1.2.3","decision":"BLOCKED","reason":"3 high CVE"},
  {"time":"11:58","workload":"deploy/web","image":"web:v2.0.1","decision":"ALLOWED","reason":"no veto"}
]
```

- Keyboard-first CLI with plain-text tables and `--output json|yaml`; screen-reader-friendly (no cursor positioning) [Q6][Q7].
- CRDs (`Workload`, `Tenant`, `SecurityPolicy`, `DataBackend`) are the shared API source of truth; dashboard and CLI render the same objects [Q1].
- Shell completion for bash/zsh/fish; destructive/policy-changing commands require explicit confirmation [Q2].

---

## Phase 2/3 Screens (Wireframe Level — Deferred)

| Screen | Phase | Wireframe notes |
|--------|-------|-----------------|
| S-09 Investigation Console | 2 | Query editor + chatbot panel; RAG citations; drill-down to traces/logs. Deferred — chatbot is Phase 2 per scope. |
| S-10 Data Pipeline & Backends | 2 | Streaming (Kafka/Kinesis), object storage, TSDB, vector store configuration. |
| S-11 CNI/CSI Monitoring | 2 | Detected adapters (Cilium/Tetragon, Calico, Rook/Ceph, Portworx) + posture findings. |
| S-12 FinOps Overview | 2 | Basic cost allocation table by tenant/namespace; advanced dashboards out of scope. |
| S-13 Profiles & AI Analysis | 3 | Flamegraph + AI performance findings; eBPF requires kernel 5.4+ BTF. |

---

## Traceability to Requirements

| Screen | Stories | FR traces | NFR traces |
|--------|---------|-----------|------------|
| S-01 | US1.1, US1.2, US1.3, US1.6 | FR1.1–FR1.7, FR2.3, FR7.5 | NFR3.2, NFR6.5, NFR6.6 |
| S-02 | US1.3, US2.3, US7.2 | FR1.3, FR1.4, FR3.3, FR10.1 | NFR2.4, NFR7.1, NFR7.2 |
| S-03 | US4.1, US4.2, US4.4, US7.3 | FR5.1–FR5.5, FR10.2 | NFR3.2 |
| S-04 | US3.3, US4.5, US7.3, US8.1 | FR4.3, FR5.5, FR10.2, FR11.1 | NFR3.2 |
| S-05 | US2.3, US3.3, US7.5 | FR3.3, FR3.5, FR10.4 | NFR7.1 |
| S-06 | US6.3, US6.4, US6.6, US7.4 | FR8.4–FR8.8, FR10.3 | NFR3.1, NFR3.7 |
| S-07 | US5.1, US5.2, US6.7 | FR7.1, FR7.2, FR8.9 | NFR3.5, NFR3.7 |
| S-08 | US2.4, US7.4, US7.2 | FR3.4, FR10.1, FR10.3 | NFR7.2 |
| S-14 | US4.6, US4.7, US8.3 | FR6.1–FR6.4, FR11.3 | NFR3.2 |
