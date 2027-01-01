# Interaction Specification — Kubernetes Monitoring Operator

## Sources
- [mockups] Refined mockups — mockups.md (screens S-01–S-08, S-14 refined; S-09–S-13 wireframe-level deferred)
- [wireframes] Rough mockups — ideation/rough-mockups/wireframes.md
- [user-flow] Rough mockups — ideation/rough-mockups/user-flow.md
- [stories] User Stories — inception/user-stories/stories.md (US1.1–US11.3)
- [team-practices] Practices Discovery — inception/practices-discovery/team-practices.md

## Component Specifications

Each component below uses the component-spec-template.md format: states, props/inputs, responsive behaviour, accessibility, usage example. Components are grouped by screen.

---

## S-01 Install & Onboarding

### Stepper

| Field | Value |
|---|---|
| Component | Stepper |
| Description | Multi-step onboarding progress indicator showing install → connect → discover steps |
| Category | navigation |

### States

| State | Description | Trigger |
|---|---|---|
| default | All steps unchecked, step 1 active | page load |
| hover | Step card highlighted on cursor over | mouseover |
| focus | Step card has visible focus ring | Tab key / click |
| disabled | Completed or future steps not yet actionable | step not reachable |
| loading | Spinner inside active step card | async install in progress |
| error | Step card shows inline error text + retry button | install/connect failure |
| empty | No steps rendered (should not occur — stepper always has 3 steps) | N/A |

### Props / Inputs

| Prop | Type | Required | Default | Description |
|---|---|---|---|---|
| steps | object[] | yes | — | Array of {label, status, description} |
| activeStep | number | yes | 0 | Index of the currently active step |
| onNext | function | no | — | Callback when user clicks next |
| airGapped | boolean | no | false | Whether the cluster is air-gapped (shows offline bundle status) |

### Responsive Behaviour

| Breakpoint | Behaviour |
|---|---|
| mobile (<768px) | Stepper stacks vertically; each step takes full width |
| tablet (768–1024px) | Stepper shows 2 steps per row, wraps to 3 rows |
| desktop (>1024px) | Stepper shows all 3 steps side by side |

### Accessibility

| Requirement | Implementation |
|---|---|
| ARIA role | `tablist` with `tablist`/`tab`/`tabpanel` structure |
| Keyboard interaction | Arrow keys move between steps; Enter activates step |
| Label / aria-label | Visible step labels; `aria-label` on step buttons |
| Contrast ratio | WCAG AA (4.5:1 text, 3:1 UI components) |
| Screen reader | Step status announced (e.g., "Step 2 of 3, Connect cluster, completed") |
| Focus management | Focus moves to next incomplete step on completion |

### Usage Example

```
<Stepper
  steps={steps}
  activeStep={1}
  onNext={handleNext}
  airGapped={false}
/>
```

### CapabilityCard

| Field | Value |
|---|---|
| Component | CapabilityCard |
| Description | Displays a detected cluster capability (eBPF, CNI, CSI, Grafana) with status |
| Category | display |

### States

| State | Description | Trigger |
|---|---|---|
| default | Capability shown with status icon + text | page load |
| hover | Card subtly highlighted | mouseover |
| focus | Card has visible focus ring | Tab |
| disabled | Not applicable | — |
| loading | Spinner while capability is being detected | detection in progress |
| error | Capability detection failed; shows "not configured" text | detection failure |
| empty | No capability card rendered | no capabilities detected |

### Props / Inputs

| Prop | Type | Required | Default | Description |
|---|---|---|---|---|
| name | string | yes | — | Capability name (e.g., "eBPF profiling") |
| status | string | yes | — | Status text (e.g., "BTF detected", "not installed") |
| icon | string | yes | — | Status icon name (check, warning, info) |
| airGapped | boolean | no | false | Whether air-gapped mode affects this capability |

### Responsive Behaviour

| Breakpoint | Behaviour |
|---|---|
| mobile (<768px) | Cards stack vertically, full width |
| tablet (768–1024px) | Cards in 2-column grid |
| desktop (>1024px) | Cards in 3-column grid |

### Accessibility

| Requirement | Implementation |
|---|---|
| ARIA role | `region` with `aria-label` |
| Keyboard interaction | Tab to focus card; Enter for any action link |
| Label / aria-label | Visible name + status text (not color alone) |
| Contrast ratio | WCAG AA (4.5:1 text, 3:1 UI components) |
| Screen reader | Announces capability name and status |
| Focus management | Focus returns to stepper after card interaction |

### Usage Example

```
<CapabilityCard
  name="eBPF profiling"
  status="BTF detected"
  icon="check"
  airGapped={false}
/>
```

---

## S-02 Cluster Overview

### KPIGrid

| Field | Value |
|---|---|
| Component | KPIGrid |
| Description | Grid of key performance indicator cards (nodes, pods, alerts, risk) |
| Category | display |

### States

| State | Description | Trigger |
|---|---|---|
| default | KPI cards show values or "—" | page load |
| hover | Card subtly highlighted | mouseover |
| focus | Card has visible focus ring | Tab |
| disabled | Not applicable | — |
| loading | Skeleton placeholder in value area | data fetching |
| error | Card shows "unavailable" text + retry button | data fetch failure |
| empty | Card shows "0" with "No data yet" text | no data available |

### Props / Inputs

| Prop | Type | Required | Default | Description |
|---|---|---|---|---|
| label | string | yes | — | Human-readable label (e.g., "Nodes") |
| value | string \| number | yes | — | Current value |
| subtitle | string | no | — | Secondary detail (e.g., "11 ready") |
| status | string | no | — | Status text (e.g., "ok", "unavailable") |
| onRetry | function | no | — | Retry callback for error state |

### Responsive Behaviour

| Breakpoint | Behaviour |
|---|---|
| mobile (<768px) | KPI cards stack vertically, full width |
| tablet (768–1024px) | 2-column grid |
| desktop (>1024px) | 4-column grid |

### Accessibility

| Requirement | Implementation |
|---|---|
| ARIA role | `region` with `aria-label` |
| Keyboard interaction | Tab to focus card; Enter triggers retry |
| Label / aria-label | Visible label + value + status as text |
| Contrast ratio | WCAG AA (4.5:1 text, 3:1 UI components) |
| Screen reader | Announces label, value, and status |
| Focus management | Focus moves to next card on Tab |

### Usage Example

```
<KPIGrid
  label="Nodes"
  value="12"
  subtitle="11 ready"
  status="ok"
/>
```

### AlertTable

| Field | Value |
|---|---|
| Component | AlertTable |
| Description | Table of active alerts with severity, target, and ack controls |
| Category | display |

### States

| State | Description | Trigger |
|---|---|---|
| default | Table rows show alert data | page load |
| hover | Row subtly highlighted | mouseover |
| focus | Row has visible focus ring | Tab |
| disabled | Not applicable | — |
| loading | Skeleton rows | data fetching |
| error | Table shows error banner + retry | fetch failure |
| empty | "No active alerts" empty state | no alerts |

### Props / Inputs

| Prop | Type | Required | Default | Description |
|---|---|---|---|---|
| alerts | object[] | yes | — | Array of alert objects |
| onAck | function | yes | — | Ack callback for an alert |
| onView | function | yes | — | View incident callback |

### Responsive Behaviour

| Breakpoint | Behaviour |
|---|---|
| mobile (<768px) | Table collapses to card view; each alert is a card |
| tablet (768–1024px) | Full table with horizontal scroll if needed |
| desktop (>1024px) | Full table, all columns visible |

### Accessibility

| Requirement | Implementation |
|---|---|
| ARIA role | `table` with `aria-label` |
| Keyboard interaction | Arrow keys navigate rows; Enter on row opens detail |
| Label / aria-label | Column headers labelled; severity as text + icon |
| Contrast ratio | WCAG AA (4.5:1 text, 3:1 UI components) |
| Screen reader | Row context announced on focus |
| Focus management | Focus returns to table after detail view closes |

### Usage Example

```
<AlertTable
  alerts={alerts}
  onAck={handleAck}
  onView={handleViewIncident}
/>
```

---

## S-03 Tenant / Namespace Workspace

### Breadcrumb

| Field | Value |
|---|---|
| Component | Breadcrumb |
| Description | Hierarchical path navigation (cluster → tenant → namespace) |
| Category | navigation |

### States

| State | Description | Trigger |
|---|---|---|
| default | Breadcrumb shows path with clickable segments | page load |
| hover | Segment underlines on cursor over | mouseover |
| focus | Segment has visible focus ring | Tab |
| disabled | Current page segment not clickable | last segment |
| loading | Not applicable | — |
| error | Not applicable | — |
| empty | Shows root only ("Clusters") | at root level |

### Props / Inputs

| Prop | Type | Required | Default | Description |
|---|---|---|---|---|
| segments | object[] | yes | — | Array of {label, href, isCurrent} |
| ariaLabel | string | no | "Breadcrumb" | Accessible label for the nav region |

### Responsive Behaviour

| Breakpoint | Behaviour |
|---|---|
| mobile (<768px) | Breadcrumb truncates with ellipsis; shows last 2 segments |
| tablet (768–1024px) | Full breadcrumb, wraps if needed |
| desktop (>1024px) | Full breadcrumb on one line |

### Accessibility

| Requirement | Implementation |
|---|---|
| ARIA role | `navigation` with `aria-label="Breadcrumb"` |
| Keyboard interaction | Tab moves between segments; Enter navigates |
| Label / aria-label | Visible segment text; `aria-current="page"` on current |
| Contrast ratio | WCAG AA (4.5:1 text, 3:1 UI components) |
| Screen reader | Announces full path on first segment focus |
| Focus management | Focus stays within breadcrumb region |

### Usage Example

```
<Breadcrumb
  segments={[
    {label: "prod-1", href: "/clusters/prod-1"},
    {label: "acme", href: "/clusters/prod-1/tenants/acme", isCurrent: true}
  ]}
/>
```

### QuotaCard

| Field | Value |
|---|---|
| Component | QuotaCard |
| Description | Shows resource quota usage (CPU, memory) with limit and isolation status |
| Category | display |

### States

| State | Description | Trigger |
|---|---|---|
| default | Shows used/limit with progress bar | page load |
| hover | Card subtly highlighted | mouseover |
| focus | Card has visible focus ring | Tab |
| disabled | Not applicable | — |
| loading | Skeleton progress bar | data fetching |
| error | Shows "unavailable" text + retry | fetch failure |
| empty | Shows "0/—" with "not set" text | no quota configured |

### Props / Inputs

| Prop | Type | Required | Default | Description |
|---|---|---|---|---|
| resource | string | yes | — | Resource name (e.g., "CPU") |
| used | string | yes | — | Used amount (e.g., "40") |
| limit | string | yes | — | Limit amount (e.g., "64") |
| unit | string | no | — | Unit (e.g., "cores", "Gi") |
| isolation | string | no | — | Isolation status text (e.g., "enforced") |

### Responsive Behaviour

| Breakpoint | Behaviour |
|---|---|
| mobile (<768px) | Cards stack vertically |
| tablet (768–1024px) | 2-column grid |
| desktop (>1024px) | Cards side by side |

### Accessibility

| Requirement | Implementation |
|---|---|
| ARIA role | `region` with `aria-label` |
| Keyboard interaction | Tab to focus; Enter for any action |
| Label / aria-label | Visible resource, used, limit, isolation as text |
| Contrast ratio | WCAG AA (4.5:1 text, 3:1 UI components) |
| Screen reader | Announces resource, usage, limit, isolation |
| Focus management | Focus moves between cards on Tab |

### Usage Example

```
<QuotaCard
  resource="CPU"
  used="40"
  limit="64"
  unit="cores"
  isolation="enforced"
/>
```

---

## S-04 Workload & Pod Detail

### TelemetryTabs

| Field | Value |
|---|---|
| Component | TelemetryTabs |
| Description | Tabbed interface for Metrics, Logs, Traces, Profiles, Vulnerabilities |
| Category | navigation |

### States

| State | Description | Trigger |
|---|---|---|
| default | Active tab shows its content panel | page load |
| hover | Tab subtly highlighted | mouseover |
| focus | Tab has visible focus ring | Tab / arrow keys |
| disabled | Tab not available (e.g., no profiles) | feature unsupported |
| loading | Content panel shows skeleton | data fetching |
| error | Panel shows error banner + retry | fetch failure |
| empty | Panel shows empty-state illustration | no data for this telemetry type |

### Props / Inputs

| Prop | Type | Required | Default | Description |
|---|---|---|---|---|
| tabs | object[] | yes | — | Array of {label, key, disabled} |
| activeTab | string | yes | — | Key of active tab |
| onTabChange | function | yes | — | Callback when tab changes |

### Responsive Behaviour

| Breakpoint | Behaviour |
|---|---|
| mobile (<768px) | Tabs scroll horizontally; active tab centered |
| tablet (768–1024px) | Tabs wrap to two rows if needed |
| desktop (>1024px) | All tabs visible on one line |

### Accessibility

| Requirement | Implementation |
|---|---|
| ARIA role | `tablist` with `tab`/`tabpanel` |
| Keyboard interaction | Arrow keys move between tabs; Enter/Space activates |
| Label / aria-label | Visible tab labels; `aria-selected` on active |
| Contrast ratio | WCAG AA (4.5:1 text, 3:1 UI components) |
| Screen reader | Announces tab name and selected state |
| Focus management | Focus moves to tabpanel content on activation |

### Usage Example

```
<TelemetryTabs
  tabs={[
    {label: "Metrics", key: "metrics"},
    {label: "Logs", key: "logs"},
    {label: "Traces", key: "traces"},
    {label: "Profiles", key: "profiles", disabled: true},
    {label: "Vulnerabilities", key: "vulnerabilities"}
  ]}
  activeTab="metrics"
  onTabChange={handleTabChange}
/>
```

### TimeSeriesChart

| Field | Value |
|---|---|
| Component | TimeSeriesChart |
| Description | Chart showing metrics over time, with data-table fallback |
| Category | display |

### States

| State | Description | Trigger |
|---|---|---|
| default | Chart renders with real data | page load |
| hover | Tooltip shows on data point hover | mouseover |
| focus | Chart is focusable; tooltip on focus | Tab / keyboard |
| disabled | Not applicable | — |
| loading | Skeleton chart placeholder | data fetching |
| error | Chart shows error banner + data-table fallback | fetch failure |
| empty | Chart shows "No data yet" empty state | no telemetry points |

### Props / Inputs

| Prop | Type | Required | Default | Description |
|---|---|---|---|---|
| metric | string | yes | — | Metric name (e.g., "CPU") |
| dataPoints | object[] | yes | — | Array of {time, value} |
| timeRange | string | no | "1h" | Selected time range |
| onTimeRangeChange | function | no | — | Time range change callback |

### Responsive Behaviour

| Breakpoint | Behaviour |
|---|---|
| mobile (<768px) | Chart full width; data-table fallback below |
| tablet (768–1024px) | Chart with data-table fallback |
| desktop (>1024px) | Chart with data-table side panel |

### Accessibility

| Requirement | Implementation |
|---|---|
| ARIA role | `region` with `aria-label` |
| Keyboard interaction | Tab to focus chart; arrow keys navigate data points |
| Label / aria-label | Visible metric name + data-table alternative |
| Contrast ratio | WCAG AA (4.5:1 text, 3:1 UI components) |
| Screen reader | Data-table alternative announced; chart has summary |
| Focus management | Focus moves between chart and data-table |

### Usage Example

```
<TimeSeriesChart
  metric="CPU"
  dataPoints={dataPoints}
  timeRange="1h"
/>
```

---

## S-05 Monitoring Dashboards (Grafana Embedded)

### GrafanaEmbed

| Field | Value |
|---|---|
| Component | GrafanaEmbed |
| Description | Embedded Grafana panel with accessible fallback |
| Category | display |

### States

| State | Description | Trigger |
|---|---|---|
| default | Grafana iframe renders charts | page load |
| hover | Panel subtly highlighted | mouseover |
| focus | Panel is focusable | Tab |
| disabled | Grafana unavailable; fallback shown | datasource unreachable |
| loading | Skeleton placeholder | dashboard loading |
| error | Error banner + fallback table view | Grafana unreachable |
| empty | "No dashboard configured" empty state | no dashboard |

### Props / Inputs

| Prop | Type | Required | Default | Description |
|---|---|---|---|---|
| datasourceUid | string | yes | — | Grafana data source UID |
| panelId | string | no | — | Specific panel ID to embed |
| timeRange | string | no | "1h" | Time range |
| fallback | ReactNode | no | — | Fallback content when Grafana unavailable |

### Responsive Behaviour

| Breakpoint | Behaviour |
|---|---|
| mobile (<768px) | Embed full width; time-range picker above |
| tablet (768–1024px) | Embed with time-range controls |
| desktop (>1024px) | Embed full layout with all controls |

### Accessibility

| Requirement | Implementation |
|---|---|
| ARIA role | `region` with `aria-label` |
| Keyboard interaction | Tab to focus embed; iframe manages internal focus |
| Label / aria-label | Visible title + `aria-label` on iframe |
| Contrast ratio | WCAG AA (4.5:1 text, 3:1 UI components) — delegated to Grafana + wrapper |
| Screen reader | Iframe title announced; fallback table available |
| Focus management | Focus returns to wrapper after iframe interaction |

### Usage Example

```
<GrafanaEmbed
  datasourceUid="prometheus-uid"
  panelId="service-health"
  timeRange="1h"
/>
```

---

## S-06 Security Gate & Vulnerability Results

### DecisionTable

| Field | Value |
|---|---|
| Component | DecisionTable |
| Description | Table of admission gate decisions (BLOCKED/ALLOWED) with reasons |
| Category | display |

### States

| State | Description | Trigger |
|---|---|---|
| default | Table rows show decisions | page load |
| hover | Row subtly highlighted | mouseover |
| focus | Row has visible focus ring | Tab |
| disabled | Not applicable | — |
| loading | Skeleton rows | data fetching |
| error | Error banner + "scan unavailable" fail-closed notice | fetch failure |
| empty | "No gate decisions" empty state | no decisions |

### Props / Inputs

| Prop | Type | Required | Default | Description |
|---|---|---|---|---|
| decisions | object[] | yes | — | Array of gate decisions |
| onRowSelect | function | yes | — | Callback when row selected |
| filters | object | no | — | Current filter state (namespace, severity, decision, date) |

### Responsive Behaviour

| Breakpoint | Behaviour |
|---|---|
| mobile (<768px) | Table collapses to card view per decision |
| tablet (768–1024px) | Full table |
| desktop (>1024px) | Full table with all filter columns |

### Accessibility

| Requirement | Implementation |
|---|---|
| ARIA role | `table` with `aria-label` |
| Keyboard interaction | Arrow keys navigate rows; Enter selects row |
| Label / aria-label | Decision as text (BLOCKED/ALLOWED), not color alone |
| Contrast ratio | WCAG AA (4.5:1 text, 3:1 UI components) |
| Screen reader | Row context + decision announced on focus |
| Focus management | Focus returns to table after detail closes |

### Usage Example

```
<DecisionTable
  decisions={decisions}
  onRowSelect={handleSelect}
  filters={filters}
/>
```

### FindingsPanel

| Field | Value |
|---|---|
| Component | FindingsPanel |
| Description | Lists vulnerability findings for a selected image (CVE, severity, package, fix) |
| Category | display |

### States

| State | Description | Trigger |
|---|---|---|
| default | Findings list shown | page load |
| hover | Finding row subtly highlighted | mouseover |
| focus | Finding row has visible focus ring | Tab |
| disabled | Not applicable | — |
| loading | Skeleton rows | data fetching |
| error | Error banner "Findings unavailable" | fetch failure |
| empty | "No findings" text | no vulnerabilities |

### Props / Inputs

| Prop | Type | Required | Default | Description |
|---|---|---|---|---|
| image | string | yes | — | Selected image digest |
| findings | object[] | yes | — | Array of {cve, severity, package, fix} |
| onViewSBOM | function | no | — | View SBOM callback |

### Responsive Behaviour

| Breakpoint | Behaviour |
|---|---|
| mobile (<768px) | Findings stack vertically |
| tablet (768–1024px) | Findings in 2-column layout |
| desktop (>1024px) | Findings table with all columns |

### Accessibility

| Requirement | Implementation |
|---|---|
| ARIA role | `region` with `aria-label` |
| Keyboard interaction | Tab to focus findings; Enter for actions |
| Label / aria-label | Severity as text label (not color alone) |
| Contrast ratio | WCAG AA (4.5:1 text, 3:1 UI components) |
| Screen reader | Finding details announced on focus |
| Focus management | Focus moves between findings |

### Usage Example

```
<FindingsPanel
  image="api:v1.2.3"
  findings={findings}
  onViewSBOM={viewSBOM}
/>
```

---

## S-07 Policy Editor

### PolicyList

| Field | Value |
|---|---|
| Component | PolicyList |
| Description | List of security policies with draft/active status |
| Category | display |

### States

| State | Description | Trigger |
|---|---|---|
| default | Policy list rendered | page load |
| hover | Policy row subtly highlighted | mouseover |
| focus | Policy row has visible focus ring | Tab |
| disabled | Not applicable | — |
| loading | Skeleton rows | data fetching |
| error | Error banner + retry | fetch failure |
| empty | "No security policies" empty state + create CTA | no policies |

### Props / Inputs

| Prop | Type | Required | Default | Description |
|---|---|---|---|---|
| policies | object[] | yes | — | Array of {id, name, status} |
| onSelect | function | yes | — | Policy selection callback |
| onCreate | function | no | — | Create new policy callback |

### Responsive Behaviour

| Breakpoint | Behaviour |
|---|---|
| mobile (<768px) | List stacks vertically |
| tablet (768–1024px) | List with create button |
| desktop (>1024px) | List side by side with editor |

### Accessibility

| Requirement | Implementation |
|---|---|
| ARIA role | `listbox` with `option` items |
| Keyboard interaction | Arrow keys navigate; Enter selects |
| Label / aria-label | Visible policy name + status |
| Contrast ratio | WCAG AA (4.5:1 text, 3:1 UI components) |
| Screen reader | Policy name and status announced |
| Focus management | Focus moves to editor on selection |

### Usage Example

```
<PolicyList
  policies={policies}
  onSelect={handleSelect}
  onCreate={handleCreate}
/>
```

### YAMLEditor

| Field | Value |
|---|---|
| Component | YAMLEditor |
| Description | YAML policy editor with line numbers, syntax highlighting, error region |
| Category | input |

### States

| State | Description | Trigger |
|---|---|---|
| default | Editor shows policy YAML | page load |
| hover | Editor subtly highlighted | mouseover |
| focus | Editor has visible focus ring | Tab / click |
| disabled | Editor read-only | policy is active/locked |
| loading | "Loading policy…" placeholder | data fetching |
| error | Error region below editor with specific message | validation failure |
| empty | Editor shows template/placeholder YAML | new policy |

### Props / Inputs

| Prop | Type | Required | Default | Description |
|---|---|---|---|---|
| value | string | yes | — | YAML content |
| onChange | function | yes | — | Change callback |
| onValidate | function | no | — | Validate callback |
| readOnly | boolean | no | false | Whether editor is read-only |

### Responsive Behaviour

| Breakpoint | Behaviour |
|---|---|
| mobile (<768px) | Editor full width; line numbers visible |
| tablet (768–1024px) | Editor with side-by-side preview |
| desktop (>1024px) | Editor full layout with preview panel |

### Accessibility

| Requirement | Implementation |
|---|---|
| ARIA role | `textbox` with `aria-label` |
| Keyboard interaction | Full keyboard navigation; Tab exits editor |
| Label / aria-label | Visible label ("Policy YAML") + `aria-label` |
| Contrast ratio | WCAG AA (4.5:1 text, 3:1 UI components) |
| Screen reader | Error summary announced via live region |
| Focus management | Focus moves to error region on validation failure |

### Usage Example

```
<YAMLEditor
  value={yaml}
  onChange={handleChange}
  onValidate={handleValidate}
/>
```

---

## S-08 Alerts & Incidents

### AlertTable (reused)

See S-02 AlertTable specification above.

### IncidentTimeline

| Field | Value |
|---|---|
| Component | IncidentTimeline |
| Description | Timeline of incident events with related traces/logs |
| Category | display |

### States

| State | Description | Trigger |
|---|---|---|
| default | Timeline shows events chronologically | page load |
| hover | Event card subtly highlighted | mouseover |
| focus | Event has visible focus ring | Tab |
| disabled | Not applicable | — |
| loading | Skeleton events | data fetching |
| error | Error banner + retry | fetch failure |
| empty | "No incident data" empty state | no incident selected |

### Props / Inputs

| Prop | Type | Required | Default | Description |
|---|---|---|---|---|
| incidentId | string | yes | — | Selected incident ID |
| events | object[] | yes | — | Array of {time, type, description} |
| onInvestigate | function | no | — | Investigate callback |

### Responsive Behaviour

| Breakpoint | Behaviour |
|---|---|
| mobile (<768px) | Timeline stacks vertically |
| tablet (768–1024px) | Timeline with events side by side |
| desktop (>1024px) | Full timeline with traces/logs panel |

### Accessibility

| Requirement | Implementation |
|---|---|
| ARIA role | `region` with `aria-label` |
| Keyboard interaction | Tab navigates events; Enter investigates |
| Label / aria-label | Visible event time + type + description |
| Contrast ratio | WCAG AA (4.5:1 text, 3:1 UI components) |
| Screen reader | Event details announced on focus |
| Focus management | Focus moves to investigation surface |

### Usage Example

```
<IncidentTimeline
  incidentId="inc-42"
  events={events}
  onInvestigate={investigate}
/>
```

---

## S-14 Settings & Access

### RBACMatrixTable

| Field | Value |
|---|---|
| Component | RBACMatrixTable |
| Description | Table of roles, scopes, and subjects mirroring Kubernetes RBAC |
| Category | display |

### States

| State | Description | Trigger |
|---|---|---|
| default | RBAC table rendered | page load |
| hover | Row subtly highlighted | mouseover |
| focus | Row has visible focus ring | Tab |
| disabled | Not applicable | — |
| loading | Skeleton rows | data fetching |
| error | Error banner + retry | fetch failure |
| empty | "No roles defined" empty state | no roles |

### Props / Inputs

| Prop | Type | Required | Default | Description |
|---|---|---|---|---|
| roles | object[] | yes | — | Array of {role, scope, subjects} |
| onAdd | function | no | — | Add role callback |
| onSync | function | no | — | Sync RBAC from cluster callback |

### Responsive Behaviour

| Breakpoint | Behaviour |
|---|---|
| mobile (<768px) | Table collapses to card view per role |
| tablet (768–1024px) | Full table |
| desktop (>1024px) | Full table with all columns |

### Accessibility

| Requirement | Implementation |
|---|---|
| ARIA role | `table` with `aria-label` |
| Keyboard interaction | Arrow keys navigate rows; Enter for actions |
| Label / aria-label | Column headers labelled; role/scope/subjects as text |
| Contrast ratio | WCAG AA (4.5:1 text, 3:1 UI components) |
| Screen reader | Row context announced on focus |
| Focus management | Focus returns to table after action |

### Usage Example

```
<RBACMatrixTable
  roles={roles}
  onAdd={handleAdd}
  onSync={handleSync}
/>
```

---

## Shared Interaction Patterns

| Pattern | Usage | Specification |
|---|---|---|
| Stepper | Install & onboarding (S-01) | 3 steps with prev/next; keyboard arrow navigation |
| Breadcrumbs | Hierarchy navigation (S-03, S-04) | Clickable segments; `aria-current="page"` on current |
| Tabs | Telemetry (S-04), settings (S-14), alerts (S-08) | ARIA tablist; arrow keys move between tabs |
| Modal | Destructive confirmations, policy edits | Focus trapped; Escape closes; returns focus to trigger |
| Data table | Workloads, alerts, decisions, RBAC | Sortable columns; keyboard row navigation; empty state |
| Data-table fallback | Charts (S-04, S-05) | Numbered table alternative for every chart |
| Progress indicator | Loading states (all screens) | Skeleton screens preferred over spinners |
| Error region | Forms and editors (S-07) | Inline near cause; text + icon (not color alone); live-region announcement |
| Confirmation dialog | Destructive actions | Explicit confirmation; auditable decision recorded |
