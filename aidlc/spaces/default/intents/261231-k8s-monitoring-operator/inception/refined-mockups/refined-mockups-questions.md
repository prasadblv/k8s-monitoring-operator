# Refined Mockups — Design Questions

## Sources
- [wireframes] Rough mockups — aidlc/spaces/default/intents/261231-k8s-monitoring-operator/ideation/rough-mockups/wireframes.md (14 screens S-01–S-14)
- [user-flow] Rough mockups — aidlc/spaces/default/intents/261231-k8s-monitoring-operator/ideation/rough-mockups/user-flow.md
- [stories] User Stories — aidlc/spaces/default/intents/261231-k8s-monitoring-operator/inception/user-stories/stories.md (62 stories US1.1–US11.3)
- [requirements] Requirements Analysis — aidlc/spaces/default/intents/261231-k8s-monitoring-operator/inception/requirements-analysis/requirements.md (FR1–FR16, NFR1–NFR12)
- [team-practices] Practices Discovery — aidlc/spaces/default/intents/261231-k8s-monitoring-operator/inception/practices-discovery/team-practices.md

## Confirmed mockup answers (from checkpoint)
- Dashboard + CLI + CRDs share one API surface [Q1]
- Hierarchy: cluster → namespace/tenant → workload/service → pod/container → telemetry [Q3]
- Desktop web + CLI terminal, responsive to small laptop viewports [Q5]
- WCAG 2.1 AA + keyboard-only + screen reader support [Q6]

---

## Q1. Which screens should be refined to mid-to-high fidelity in Phase 1 MVP vs Phase 2/3?

The rough mockups define 14 screens across phases:
- Phase 1 (MVP): S-01 Install & Onboarding, S-02 Cluster Overview, S-03 Tenant/Namespace Workspace, S-04 Workload & Pod Detail, S-05 Monitoring Dashboards (Grafana), S-06 Security Gate & Vulnerability Results, S-07 Policy Editor, S-08 Alerts & Incidents, S-14 Settings & Access
- Phase 2: S-09 Investigation Console, S-10 Data Pipeline & Backends, S-11 CNI/CSI Monitoring, S-12 FinOps Overview (basic)
- Phase 3: S-13 Profiles & AI Analysis

- A. Refine all Phase 1 screens (S-01–S-08, S-14) as mid-to-high fidelity mockups; defer Phase 2/3 screens to later refinement
- B. Refine all 14 screens now, marking each with its phase
- C. Refine only the core happy-path screens (S-01, S-02, S-04, S-05) as mid-to-high fidelity; keep the rest as wireframe-level
- X. Other (please specify)

[Answer]: 1

## Q2. What interaction patterns are needed across the refined screens?

The design covers: install onboarding (stepper), hierarchy drill-down (breadcrumbs + tabs), security gate decisions (tables + detail panels), policy editing (YAML editor + dry-run), investigation (query editor + chatbot), cost allocation (tables), CNI/CSI status (adapters + findings), settings (tabs + forms).

- A. Stepper for onboarding; breadcrumbs + tabs for hierarchy navigation; modals for destructive actions; progressive disclosure for advanced settings; inline validation on forms; confirmation dialogs for deletes
- B. Only the patterns already shown in the rough wireframes (stepper, tabs, tables, editor, chat panel) — no new patterns
- C. Wizards for multi-step flows (onboarding, backend config); drawers for detail panels instead of full pages; inline edit for quotas and policies
- X. Other (please specify)

[Answer]: 1

## Q3. Confirm the five screen states for every refined screen?

The wireframing guide requires: empty, loading, success/populated, error, partial/edge states. The rough wireframes already annotate empty states (e.g., AC7.3.3 in user stories) and note data-table fallbacks for charts.

- A. Yes — every refined screen specifies all five states (empty, loading, success, error, partial) with concrete ACs
- B. Only happy path + error states; empty/partial states are out of scope for v1
- C. Empty and loading states only; error and partial states handled by the API layer, not the UI
- X. Other (please specify)

[Answer]: 1

## Q4. Design system — confirm greenfield approach?

The intent statement says greenfield with common Grafana/Kubernetes dashboard patterns. No existing component library or brand is committed. Rough wireframes use grayscale ASCII with familiar dashboard conventions (left nav, KPI cards, data tables, dark-theme-friendly contrast).

- A. Greenfield design system — define design tokens (color, spacing, typography), component specs, and responsive breakpoints; no existing library to align with
- B. Align with Grafana's design system patterns (panels, time-pickers, data tables) since Grafana is embedded
- C. Align with Kubernetes dashboard conventions (resource tables, YAML editors, namespace selectors)
- X. Other (please specify)

[Answer]: 3

## Q5. Accessibility requirements — confirm WCAG 2.1 AA?

Confirmed from the mockup answers: WCAG 2.1 AA, keyboard-only navigation, screen reader support, small laptop responsiveness, no color-only status, charts with data-table fallbacks, labelled controls, live-region announcements.

- A. Confirm WCAG 2.1 AA + keyboard-only + screen reader across all dashboard screens; CLI is keyboard-first by nature
- B. WCAG 2.1 AA plus WCAG 2.1 AAA for critical security-gate and admission-decision screens
- C. WCAG 2.1 AA for dashboard; CLI accessibility is best-effort only
- X. Other (please specify)

[Answer]: 1

## Q6. Responsive breakpoints — confirm mobile-first?

The ux-guide recommends: 320px (mobile), 768px (tablet), 1024px (desktop), 1440px (large desktop). Design mobile-first, fluid grids, relative units. Touch targets minimum 44x44px.

- A. Mobile-first breakpoints: <768px mobile (single column, stacked), 768–1023px tablet (two columns, collapsible nav), >1024px desktop (full layout); touch targets 44x44px minimum
- B. Desktop-first with graceful degradation to mobile; only two breakpoints (<1024px, >=1024px)
- C. Fixed desktop layout only; responsive is deferred to a later phase
- X. Other (please specify)

[Answer]: 1

## Q7. CLI developer experience — what output formats and commands?

The CLI shares the same API surface as the dashboard and CRDs. Rough wireframes show: `k8smon get workloads --tenant acme --cluster prod-1` with plain-text tables, `--output json|yaml`, shell completion, keyboard-first, no ANSI cursor repositioning for screen reader compatibility.

- A. Plain-text tables (default), `--output json|yaml`, shell completion (bash/zsh/fish), keyboard-first navigation, screen-reader-friendly output
- B. Plain-text tables only; JSON/YAML and completions deferred to a later phase
- C. Rich terminal UI (TUI) with colors and interactive menus; JSON/YAML for scripting
- X. Other (please specify)

[Answer]: 1

## Consolidated Summary Confirmation
- Screens: all Phase 1 MVP screens (S-01 Install & Onboarding, S-02 Cluster Overview, S-03 Tenant/Namespace Workspace, S-04 Workload & Pod Detail, S-05 Monitoring Dashboards, S-06 Security Gate & Vulnerability Results, S-07 Policy Editor, S-08 Alerts & Incidents, S-14 Settings & Access) refined to mid-to-high fidelity; Phase 2/3 screens deferred [Q1].
- Interaction patterns: stepper for onboarding; breadcrumbs + tabs for hierarchy navigation; modals for destructive actions; progressive disclosure for advanced settings; inline validation on forms; confirmation dialogs for deletes [Q2].
- Screen states: every refined screen specifies all five states (empty, loading, success, error, partial) with concrete ACs [Q3].
- Design system: align with Kubernetes dashboard conventions (resource tables, YAML editors, namespace selectors), greenfield with familiar patterns [Q4].
- Accessibility: WCAG 2.1 AA + keyboard-only + screen reader across all dashboard screens; CLI is keyboard-first by nature [Q5].
- Responsive breakpoints: mobile-first — <768px mobile (single column), 768–1023px tablet (two columns, collapsible nav), >1024px desktop (full layout); touch targets 44x44px minimum [Q6].
- CLI: plain-text tables default, `--output json|yaml`, shell completion (bash/zsh/fish), keyboard-first navigation, screen-reader-friendly output [Q7].

- Looks correct
- Request changes

[Answer]: Looks correct
