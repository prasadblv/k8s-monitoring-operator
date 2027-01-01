# Accessibility Checklist — Kubernetes Monitoring Operator

## Sources
- [mockups] Refined mockups — mockups.md (all screens with accessibility notes)
- [interaction-spec] interaction-spec.md (component accessibility tables)
- [design-system-mapping] design-system-mapping.md (tokens, contrast, touch targets)
- [ux-guide] .aidlc/knowledge/aidlc-design-agent/ux-guide.md (WCAG 2.1 AA requirements)
- [accessibility-wcag] .aidlc/knowledge/aidlc-design-agent/accessibility-wcag.md (POUR principles, ARIA, testing)
- [wireframes] Rough mockups — ideation/rough-mockups/wireframes.md (per-screen accessibility notes [Q6])
- [confirmed answers] Q5: WCAG 2.1 AA + keyboard-only + screen reader; Q6: mobile-first breakpoints; Q7: screen-reader-friendly CLI

## Accessibility Target

**WCAG 2.1 Level AA** across all dashboard screens, with keyboard-only navigation and screen reader support. CLI is keyboard-first by nature and produces screen-reader-friendly output (no ANSI cursor repositioning, plain-text tables, `--output json|yaml`).

Grafana is embedded as a separately deployed AGPL service; the embed wrapper is responsible for preserving keyboard navigation and providing accessible names/titles, but Grafana's internal accessibility is owned by the Grafana deployment itself.

---

## Per-Screen Checklist

Each screen below lists the WCAG 2.1 AA checks that apply. All items are required for the refined Phase 1 screens (S-01–S-08, S-14). Phase 2/3 screens (S-09–S-13) inherit the same checklist when refined.

### S-01 Install & Onboarding

| # | Check | Criterion | Status |
|---|-------|-----------|--------|
| S-01.01 | Page title | One `h1` ("Get started with the operator") | Required |
| S-01.02 | Landmarks | `header`, `nav` (stepper), `main`, `footer` present | Required |
| S-01.03 | Skip-to-content | First focusable element on page | Required |
| S-01.04 | Form labels | Every form control has a programmatic label | Required |
| S-01.05 | Focus indicator | Visible focus ring on stepper cards and buttons | Required |
| S-01.06 | Keyboard order | Logical tab order through steps; Enter activates | Required |
| S-01.07 | No color-only status | Capability status uses text + icon (not color alone) | Required |
| S-01.08 | Contrast | All text meets 4.5:1 normal / 3:1 large / 3:1 UI | Required |
| S-01.09 | Screen reader | Step status announced (e.g., "Step 2 of 3, completed") | Required |
| S-01.10 | Error messages | Inline error text + retry button; no raw codes | Required |

### S-02 Cluster Overview

| # | Check | Criterion | Status |
|---|-------|-----------|--------|
| S-02.01 | Page title | One `h1` ("Cluster prod-1 — Overview") | Required |
| S-02.02 | Landmarks | `header`, `nav`, `main`, `footer` present | Required |
| S-02.03 | Skip-to-content | First focusable element | Required |
| S-02.04 | KPI cards | Semantic `<dl>`; label + value + status as text | Required |
| S-02.05 | Sparkline | Numbered data-table alternative below chart | Required |
| S-02.06 | Status | Conveyed by text + shape (not color alone) | Required |
| S-02.07 | Search | `Ctrl/Cmd+K` shortcut; labelled search input | Required |
| S-02.08 | Keyboard nav | Left nav reachable via Tab/arrow keys | Required |
| S-02.09 | Contrast | All text meets WCAG AA ratios | Required |
| S-02.10 | Screen reader | KPI values and alert status announced | Required |

### S-03 Tenant / Namespace Workspace

| # | Check | Criterion | Status |
|---|-------|-----------|--------|
| S-03.01 | Page title | One `h1` ("Tenant acme — payments namespace") | Required |
| S-02.02 | Breadcrumbs | `<nav aria-label="Breadcrumb">`; clickable segments | Required |
| S-03.03 | Tablist | ARIA tablist; arrow-key navigation; `aria-selected` | Required |
| S-03.04 | Quota bars | Text values accompany progress bars | Required |
| S-03.05 | Risk indicators | Text + icon (not color alone) | Required |
| S-03.06 | Keyboard order | Breadcrumb → tablist → table | Required |
| S-03.07 | Contrast | All text meets WCAG AA ratios | Required |
| S-03.08 | Screen reader | Tab context announced; quota values read | Required |

### S-04 Workload & Pod Detail

| # | Check | Criterion | Status |
|---|-------|-----------|--------|
| S-04.01 | Page title | One `h1` ("Service api (payments)") | Required |
| S-04.02 | Tablist | ARIA tablist for Metrics/Logs/Traces/Profiles/Vulnerabilities | Required |
| S-04.03 | Charts | Data-table alternative for every chart | Required |
| S-04.04 | Log lines | Selectable text (not image) | Required |
| S-04.05 | Keyboard nav | Tablist + data-table keyboard accessible | Required |
| S-04.06 | Contrast | All text meets WCAG AA ratios | Required |
| S-04.07 | Screen reader | Chart summary + table alternative announced | Required |

### S-05 Monitoring Dashboards (Grafana Embedded)

| # | Check | Criterion | Status |
|---|-------|-----------|--------|
| S-05.01 | Page title | One `h1` ("Service Health Dashboards") | Required |
| S-05.02 | Embed accessible name | `title`/`aria-label` on Grafana iframe/panel | Required |
| S-05.03 | Fallback view | Table-based fallback offered from panel menu | Required |
| S-05.04 | Keyboard nav | Focus order preserved through embed | Required |
| S-05.05 | Time-range picker | Keyboard operable; labelled | Required |
| S-05.06 | Datasource health | Text status (ok/degraded) not color alone | Required |
| S-05.07 | Contrast | Wrapper text meets WCAG AA ratios | Required |
| S-05.08 | Screen reader | Iframe title announced; fallback table available | Required |

### S-06 Security Gate & Vulnerability Results

| # | Check | Criterion | Status |
|---|-------|-----------|--------|
| S-06.01 | Page title | One `h1` ("Security Gate — admission decisions") | Required |
| S-06.02 | Decision text | BLOCKED/ALLOWED as text (not color alone) | Required |
| S-06.03 | Severity labels | Text labels (HIGH/MED) not color alone | Required |
| S-06.04 | Filters | All filters labelled and keyboard operable | Required |
| S-06.05 | Table rows | Row selection via Enter; keyboard navigable | Required |
| S-06.06 | Audit note | Text audit reason visible with decision | Required |
| S-06.07 | Contrast | All text meets WCAG AA ratios | Required |
| S-06.08 | Screen reader | Decision + reason announced on row focus | Required |

### S-07 Policy Editor

| # | Check | Criterion | Status |
|---|-------|-----------|--------|
| S-07.01 | Page title | One `h1` ("Security Policies") | Required |
| S-07.02 | Editor label | YAML editor has visible label + `aria-label` | Required |
| S-07.03 | Keyboard editor | Fully keyboard operable; Tab exits | Required |
| S-07.04 | Error region | Live-region announcement of validation errors | Required |
| S-07.05 | Keyboard shortcuts | Documented (Ctrl+S save, etc.) | Required |
| S-07.06 | Contrast | Editor text meets WCAG AA ratios | Required |
| S-07.07 | Screen reader | Error summary announced via live region | Required |

### S-08 Alerts & Incidents

| # | Check | Criterion | Status |
|---|-------|-----------|--------|
| S-08.01 | Page title | One `h1` ("Alerts & Incidents") | Required |
| S-08.02 | Tablist | ARIA tablist for Active/Silenced/History | Required |
| S-08.03 | Severity | Text abbreviation + icon (not color alone) | Required |
| S-08.04 | Table actions | Keyboard-reachable ack/view buttons | Required |
| S-08.05 | Contrast | All text meets WCAG AA ratios | Required |
| S-08.06 | Screen reader | Alert context announced on row focus | Required |

### S-14 Settings & Access

| # | Check | Criterion | Status |
|---|-------|-----------|--------|
| S-14.01 | Page title | One `h1` ("Settings & Access") | Required |
| S-14.02 | Tablist | ARIA tablist for Clusters/Tenants/Roles/Integrations | Required |
| S-14.03 | RBAC table | Headers labelled; keyboard navigable | Required |
| S-14.04 | Destructive actions | Keyboard-accessible confirmation dialog | Required |
| S-14.05 | Contrast | All text meets WCAG AA ratios | Required |
| S-14.06 | Screen reader | Role/scope/subjects announced on row focus | Required |

---

## CLI Accessibility Checklist

| # | Check | Criterion | Status |
|---|-------|-----------|--------|
| CLI.01 | Keyboard-first | All commands operable without mouse | Required |
| CLI.02 | No ANSI cursor repositioning | Screen-reader-compatible output | Required |
| CLI.03 | Plain-text tables | Default output is machine/human readable | Required |
| CLI.04 | JSON/YAML output | `--output json|yaml` for scripting | Required |
| CLI.05 | Shell completion | bash/zsh/fish completion available | Required |
| CLI.06 | Status text | Status conveyed as text (not color alone) | Required |
| CLI.07 | Confirmation prompts | Destructive/policy-changing commands require explicit confirmation | Required |
| CLI.08 | Error messages | Text description + correction guidance; no raw codes | Required |

---

## Cross-Cutting WCAG 2.1 AA Requirements

| # | Requirement | Implementation | Applies to |
|---|-------------|---------------|------------|
| CC.01 | Text contrast ratio | 4.5:1 normal text, 3:1 large text, 3:1 UI components | All screens |
| CC.02 | Non-text alternatives | Alt text, ARIA labels on all non-decorative images/icons | All screens |
| CC.03 | No color-only meaning | Icons, patterns, or text accompany color | All screens |
| CC.04 | Keyboard operability | Tab, Enter, Space, Arrow, Escape for all interactions | All screens |
| CC.05 | Focus order | Logical reading sequence (left-to-right, top-to-bottom) | All screens |
| CC.06 | Focus indicator | Visible (2px outline, 3:1 contrast); never removed without replacement | All screens |
| CC.07 | No flashing | Content does not flash >3 times/second | All screens |
| CC.08 | Touch targets | Minimum 44x44px; 8px spacing between adjacent targets | All screens (mobile/tablet) |
| CC.09 | Language declared | `lang` attribute on HTML page | All screens |
| CC.10 | Visible labels | Form inputs have visible labels (not placeholder-only) | All screens |
| CC.11 | Error identification | Specific error text with correction guidance | All screens |
| CC.12 | Consistent navigation | Same navigation across pages | All screens |
| CC.13 | Valid HTML semantics | Headings in order; lists for lists; tables for tabular data | All screens |
| CC.14 | ARIA correctness | Native HTML preferred; ARIA only when needed | All screens |
| CC.15 | Live regions | `aria-live="polite"` for dynamic content (toasts, status) | All screens |
| CC.16 | Reduced motion | Respects `prefers-reduced-motion`; animations <300ms | All screens |

---

## Testing Approach

| Method | Tool | Coverage | Frequency |
|---|------|----------|-----------|
| Automated scan | axe DevTools, Lighthouse accessibility audit | Catches ~30% of issues | CI on every PR |
| Keyboard testing | Unplug mouse; navigate entire application | 100% of screens | Manual QA per release |
| Screen reader | VoiceOver (macOS), NVDA (Windows), TalkBack (Android) | All primary user flows | Manual QA per release |
| Zoom testing | Verify layout at 200% and 400% browser zoom | All screens | Manual QA per release |
| Color testing | Simulated color blindness (protanopia, deuteranopia, tritanopia) | All status indicators | Manual QA per release |

---

## Traceability to Requirements

| Checklist item | Story trace | NFR trace |
|---|-------------|-----------|
| WCAG 2.1 AA dashboard | US7.5, US7.6 | NFR7.1 |
| Keyboard-only navigation | US7.5, US7.6 | NFR7.1 |
| Screen reader support | US7.5, US7.6 | NFR7.1 |
| CLI screen-reader-friendly | US8.1, US8.2 | NFR7.1 |
| Charts with data-table fallbacks | US3.3, US7.3 | NFR7.1 |
| No color-only status | US6.3, US6.4, US7.4 | NFR3.1, NFR7.1 |
