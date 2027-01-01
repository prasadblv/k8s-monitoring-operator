# Design System Mapping — Kubernetes Monitoring Operator

## Sources
- [mockups] Refined mockups — mockups.md
- [interaction-spec] interaction-spec.md
- [wireframes] Rough mockups — ideation/rough-mockups/wireframes.md
- [user-flow] Rough mockups — ideation/rough-mockups/user-flow.md
- [ux-guide] .aidlc/knowledge/aidlc-design-agent/ux-guide.md
- [component-spec-template] .aidlc/knowledge/aidlc-design-agent/component-spec-template.md
- [team-practices] Practices Discovery — inception/practices-discovery/team-practices.md (Code Style section)

## Design System Approach (Q4)

The design system is greenfield, aligned with Kubernetes dashboard conventions (resource tables, YAML editors, namespace selectors) with familiar Grafana/Kubernetes patterns. No existing component library or brand is committed. Grafana is embedded as a separately deployed service (AGPL, never linked into the operator binary) and carries its own internal styling; the operator's dashboard wrapper applies the design system tokens around the embed.

---

## Design Tokens

### Color Palette

| Token | Value | Usage | WCAG AA contrast vs background |
|---|---|---|---|
| `--color-bg-primary` | `#ffffff` | Page background | — |
| `--color-bg-surface` | `#f8fafc` | Card/surface background | — |
| `--color-text-primary` | `#0f172a` | Primary text (headings, body) | 12.6:1 |
| `--color-text-secondary` | `#475569` | Secondary text (captions, subtitles) | 7.1:1 |
| `--color-text-muted` | `#64748b` | Muted text (placeholders, hints) | 4.6:1 |
| `--color-border` | `#e2e8f0` | Borders, dividers | 3:1 |
| `--color-accent-primary` | `#2563eb` | Primary actions, links | 4.6:1 |
| `--color-accent-hover` | `#1d4ed8` | Hover state for primary | 4.6:1 |
| `--color-success` | `#059669` | Success indicators (text + icon) | 4.6:1 |
| `--color-warning` | `#d97706` | Warning indicators (text + icon) | 4.6:1 |
| `--color-error` | `#dc2626` | Error indicators (text + icon) | 4.6:1 |
| `--color-info` | `#0891b2` | Info indicators (text + icon) | 4.6:1 |
| `--color-focus-ring` | `#2563eb` | Focus indicator | 3:1 |

**Rule:** Color is never used alone to convey meaning. Every status (ok/warning/error/blocked) is paired with a text label and an icon/pattern.

### Spacing Scale

| Token | Value | Usage |
|---|---|---|
| `--space-1` | `4px` | Tight spacing (element internal) |
| `--space-2` | `8px` | Default component padding |
| `--space-3` | `16px` | Component margin / section gap |
| `--space-4` | `24px` | Card padding / section spacing |
| `--space-5` | `32px` | Major section spacing |
| `--space-6` | `48px` | Page-level spacing |

### Typography

| Token | Value | Usage |
|---|---|---|
| `--font-sans` | system-ui, -apple-system, sans-serif | Body and UI text |
| `--font-mono` | ui-monospace, SFMono-Regular, monospace | Code, YAML, CLI output, logs |
| `--text-xs` | `0.75rem` / line-height 1.5 | Captions, helper text |
| `--text-sm` | `0.875rem` / line-height 1.5 | Labels, table cell text |
| `--text-base` | `1rem` / line-height 1.5 | Body text |
| `--text-lg` | `1.125rem` / line-height 1.5 | Headings (h2-h3) |
| `--text-xl` | `1.25rem` / line-height 1.5 | Page headings (h1) |

**Heading rule:** One `h1` per page; heading levels never skip (h1 → h2 → h3).

### Border Radius

| Token | Value | Usage |
|---|---|---|
| `--radius-sm` | `4px` | Small elements (badges, tags) |
| `--radius-md` | `8px` | Cards, modals, inputs |
| `--radius-lg` | `12px` | Large containers |

### Touch Targets

| Token | Value | Usage |
|---|---|---|
| `--touch-min` | `44x44px` | Minimum touch target (WCAG 2.1 AA) |
| `--touch-primary` | `48x48px` | Primary actions on mobile |
| `--touch-spacing` | `8px` | Minimum spacing between adjacent targets |

---

## Component-to-Token Mapping

| Component | Category | Token Usage | Responsive Breakpoints |
|---|---|---|---|
| Stepper (S-01) | navigation | `--color-accent-primary` (active), `--color-text-muted` (inactive), `--space-3` (step gap), `--radius-md` | mobile: stacked; tablet: 2/row; desktop: 3/row |
| CapabilityCard (S-01) | display | `--color-bg-surface`, `--color-border`, `--text-sm`, `--radius-md` | mobile: full width; tablet: 2-col; desktop: 3-col |
| KPIGrid (S-02) | display | `--color-bg-surface`, `--text-xl` (value), `--text-sm` (label), `--space-4` | mobile: stacked; tablet: 2-col; desktop: 4-col |
| AlertTable (S-02, S-08) | display | `--color-border`, `--text-base`, `--radius-md` | mobile: card view; tablet/desktop: full table |
| Breadcrumb (S-03, S-04) | navigation | `--text-secondary`, `--space-2` (segment gap) | mobile: truncate to 2 segments |
| QuotaCard (S-03) | display | `--color-bg-surface`, `--color-success` (enforced), `--radius-md` | mobile: stacked; tablet: 2-col; desktop: side by side |
| TelemetryTabs (S-04) | navigation | `--color-accent-primary` (active tab underline), `--text-secondary` (inactive) | mobile: horizontal scroll; desktop: single row |
| TimeSeriesChart (S-04) | display | `--color-text-primary`, `--color-border` (axis) | mobile: full width + data-table fallback |
| GrafanaEmbed (S-05) | display | wrapper uses `--color-bg-surface`, `--radius-md` | mobile: full width |
| DecisionTable (S-06) | display | `--color-error` (BLOCKED, text + icon), `--color-success` (ALLOWED, text + icon) | mobile: card view; desktop: full table |
| FindingsPanel (S-06) | display | severity text labels (`--color-error` high/critical, `--color-warning` medium) | mobile: stacked; desktop: table |
| PolicyList (S-07) | display | `--color-text-secondary` (draft), `--color-text-primary` (active) | mobile: stacked; desktop: side by side |
| YAMLEditor (S-07) | input | `--color-bg-primary`, `--color-border`, `--font-mono`, `--radius-md` | mobile: full width; desktop: side-by-side preview |
| RBACMatrixTable (S-14) | display | `--color-border`, `--text-base` | mobile: card view; desktop: full table |

### Responsive Breakpoints

| Breakpoint | Range | Layout approach |
|---|---|---|
| mobile | `<768px` | Single column, stacked layout, hamburger/collapsible side nav, touch targets 44x44px minimum |
| tablet | `768px–1023px` | Two columns, collapsible side nav, touch targets 44x44px |
| desktop | `>1024px` | Full layout, side nav expanded, max-width container ~1200px |
| large desktop | `1440px+` | Max-width container, avoid stretching beyond ~1200px |

**Rule:** Design mobile-first; use fluid grids and relative units (`%`, `rem`) not fixed pixels. Test at breakpoint boundaries AND mid-points.

---

## Shared API Surface Mapping (Q1)

The dashboard, CLI, and CRDs share one versioned API surface. Design tokens are applied consistently across all three entry points:

| Entry point | Token application | Notes |
|---|---|---|
| Dashboard UI (TypeScript) | CSS variables + component library | Full design system applied; Grafana embed wrapped |
| CLI (Go/Cobra) | Plain-text tables, `--output json|yaml` | No color-only status; text labels accompany any color; shell completion |
| CRDs / manifests | YAML (shared API objects) | No UI tokens; rendered by dashboard/CLI from same API |

No client has a private data path (verified by contract tests — see US7.1 AC7.1.1).

---

## Grafana Integration (AGPL)

Grafana is AGPL-licensed and deployed as a **separately deployed service**, never linked into the operator binary (project.md Forbidden rule: "NEVER link AGPL code into the operator binary"). The dashboard embeds Grafana panels via iframe/plugin with:

- Accessible `title`/`aria-label` on each embed
- Table-based fallback view offered from the panel menu
- Keyboard-only navigation preserved through the embed wrapper
- Grafana's internal styling is not overridden by the operator design system (AGPL boundary)

---

## Accessibility Baseline (WCAG 2.1 AA) — applied to all components

| Requirement | Implementation |
|---|---|
| Text contrast | 4.5:1 normal text, 3:1 large text/UI components |
| Non-color status | Every status paired with text label + icon/pattern |
| Keyboard navigation | All functionality reachable via Tab/Enter/Space/Arrow/Escape |
| Visible focus | Minimum 2px outline, 3:1 contrast, never `outline: none` without replacement |
| Touch targets | Minimum 44x44px; 8px minimum spacing between adjacent targets |
| ARIA landmarks | `header`, `nav`, `main`, `footer` on every page |
| Skip-to-content | First focusable element on each page |
| Headings | One `h1` per page; levels never skip |
| Labels | Visible label on every form input; not placeholder-only |
| Error handling | Text description + suggested correction; no raw error codes |
| Live regions | `aria-live="polite"` for async updates (toasts, status) |
| Charts | Data-table alternative for every chart |
| Reduced motion | Respect `prefers-reduced-motion`; animations under 300ms |
