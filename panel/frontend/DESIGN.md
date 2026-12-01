---
name: L4D2 Server Panel
description: Tactical Field Ledger dark-mode operations interface for Left 4 Dead 2 dedicated server management.
colors:
  signal-amber: "#e7b45a"
  signal-amber-light: "#ffd187"
  signal-amber-deep: "#d6a246"
  moss-sage: "#a9c487"
  terracotta-alert: "#f2a18a"
  olive-charcoal: "#141813"
  olive-slate: "#191e17"
  forest-well: "#10140f"
  warm-parchment: "#eeeddd"
  sage-ash: "#b0b4a0"
  moss-rule: "#383f30"
  olive-edge: "#5d6652"
  amber-ink: "#171a11"
typography:
  display:
    fontFamily: "Barlow, 'Franklin Gothic Medium', sans-serif"
    fontSize: "3rem"
    fontWeight: 700
    lineHeight: 0.95
    letterSpacing: "0em"
  headline:
    fontFamily: "Barlow, 'Franklin Gothic Medium', sans-serif"
    fontSize: "1.6rem"
    fontWeight: 700
    lineHeight: 1.05
    letterSpacing: "0em"
  title:
    fontFamily: "Barlow, 'Franklin Gothic Medium', sans-serif"
    fontSize: "1.25rem"
    fontWeight: 700
    lineHeight: 1.1
    letterSpacing: "0.01em"
  body:
    fontFamily: "Plex, 'Trebuchet MS', sans-serif"
    fontSize: "1rem"
    fontWeight: 400
    lineHeight: 1.45
    letterSpacing: "0em"
  label:
    fontFamily: "ui-monospace, 'DejaVu Sans Mono', monospace"
    fontSize: "0.73rem"
    fontWeight: 600
    lineHeight: 1.25
    letterSpacing: "0.05em"
rounded:
  none: "0px"
  dot: "50%"
spacing:
  xs: "0.35rem"
  sm: "0.5rem"
  md: "1rem"
  lg: "1.55rem"
  xl: "2.3rem"
components:
  button-primary:
    backgroundColor: "{colors.signal-amber}"
    textColor: "{colors.amber-ink}"
    rounded: "{rounded.none}"
    padding: "0.43rem 0.9rem"
    height: "2.5rem"
  button-primary-hover:
    backgroundColor: "{colors.signal-amber-light}"
  button-primary-active:
    backgroundColor: "{colors.signal-amber-deep}"
  button-secondary:
    backgroundColor: "{colors.olive-charcoal}"
    textColor: "{colors.warm-parchment}"
    rounded: "{rounded.none}"
    padding: "0.43rem 0.9rem"
    height: "2.5rem"
  input-field:
    backgroundColor: "{colors.forest-well}"
    textColor: "{colors.warm-parchment}"
    rounded: "{rounded.none}"
    padding: "0.45rem 0.65rem"
    height: "2.5rem"
  card-panel:
    backgroundColor: "{colors.olive-slate}"
    textColor: "{colors.warm-parchment}"
    rounded: "{rounded.none}"
    padding: "1.15rem"
---

# Design System: L4D2 Server Panel

## Overview

**Creative North Star: "The Tactical Field Ledger"**

The interface behaves like an industrial military-operations logbook and telemetry rack built for real-time Left 4 Dead 2 dedicated server administration. Dense tabular metrics, numbered section indexes, and crisp 1px structural rules give operators rapid scanability without ornamental chrome or soft card bloat.

Depth comes from stepped olive-charcoal surfaces and disciplined border contrast rather than drop shadows or glass effects. Signal Amber marks primary actions, active navigation, and pending changes; Moss Sage confirms live bridge or query health; Terracotta Alert flags offline processes, errors, and destructive removals.

**Key Characteristics:**
- Dark olive-charcoal canvas (`--paper`) paired with warm parchment ink and tabular monospace readouts.
- Zero-radius rectangular geometry across every button, input, panel, and badge (only 0.45rem–0.55rem status indicator dots are circular).
- Two-tier 1px line grammar: heavier `--edge` structural dividers between regions, hairline `--rule` dividers between rows.
- Condensed uppercase-ready display headings (`Barlow`) contrasted with `Plex` UI copy and `ui-monospace` telemetry.

## Colors

An olive-charcoal dark-mode palette anchored by Signal Amber accents and semantic Moss Sage / Terracotta status tokens.

### Primary
- **Signal Amber**: Primary action fills (`button.primary`), the 3px masthead top rule, active category/enum pills, focus accents, and progress bars.
- **Signal Amber Light**: Active tab text, current map hero title, hover highlights, waiting/pending states, and high-emphasis table points.
- **Signal Amber Deep**: Pressed state for primary buttons.

### Secondary
- **Moss Sage**: Confirmed live state ("Online" signal, active map row, SourceMod bridge Ready, positive action feedback).

### Tertiary
- **Terracotta Alert**: Process crashes, connection drops, query failures, form validation warnings, and destructive remove-hover states.

### Neutral
- **Olive Charcoal**: Root page canvas (`--paper`).
- **Olive Slate**: Elevated panel and table-header surface (`--panel`) for executor panes, Workshop status when active, and secondary badges.
- **Forest Well**: Recessed input, console output, and code well (`--inset`).
- **Warm Parchment**: Primary readable ink (`--text`).
- **Sage Ash**: Secondary labels, descriptions, table headers, and metadata (`--muted`).
- **Moss Rule**: Hairline row dividers and resting control borders (`--rule`).
- **Olive Edge**: Structural section boundaries, active input borders, and button outlines (`--edge`).
- **Amber Ink**: High-contrast dark text set on Signal Amber fills.

### Named Rules
**The Signal Discipline Rule.** Signal Amber is reserved for primary actions, active navigation, and live focus/progress indicators—never used as a generic decorative background wash across resting containers.

**The Three-Tone Status Rule.** Operational states map strictly to Moss Sage (`live`), Signal Amber Light (`wait`), and Terracotta Alert (`error`).

## Typography

**Display Font:** `Barlow` (`barlow-condensed.woff2`, weight 700, fallback `'Franklin Gothic Medium', sans-serif`)
**Body Font:** `Plex` (`plex-sans.woff2`, weights 400–600, fallback `'Trebuchet MS', sans-serif`)
**Label/Mono Font:** `ui-monospace` (fallback `'DejaVu Sans Mono', monospace`)

**Character:** Compact, authoritative condensed headings (`Barlow`) cut visual height in dense operational headers, while `Plex` handles multi-line settings descriptions and `ui-monospace` with `font-variant-numeric: tabular-nums` locks numeric telemetry, SteamIDs, and rankings columns into strict vertical alignment.

### Hierarchy
- **Display** (700, `3rem` / `3.5rem` map hero, `0.95` / `0.92` line-height): View headings (`h1`) and current map title.
- **Headline** (700, `1.6rem`, `1.05` line-height): Pane and section headings (`Engine telemetry`, `Runtime setup`, `Online players`, `Workshop`).
- **Title** (700, `1.25rem` / `1.45rem`, `1.1` line-height): Sub-section headers and selected command title (`ui-monospace` in command executor).
- **Body** (400–600, `1rem` base, `1.45` line-height, `60ch–68ch` max prose measure): Field labels, descriptions, status notices, and ledger row titles.
- **Label** (600, `0.73rem`–`0.8rem`, `0.05em` letter-spacing, uppercase on telemetry/signal tags): Navigation numerals (`01`–`07`), connection signals, column group headers, and badges.

### Named Rules
**The Tabular Telemetry Rule.** Every numeric readout, byte counter, ping, timestamp, and leaderboard cell uses `font-variant-numeric: tabular-nums` and `--data` monospace so live polling updates never jitter horizontally.

## Layout

A centered max-width frame (`88rem`, horizontal gutter `clamp(1rem, 4vw, 3.75rem)`) splits below the masthead into a fixed `10.75rem` left index rail (`8.5rem` below `68rem`) and a flexible `minmax(0, 1fr)` main workspace (`padding: 2.3rem 0 3.25rem 2.5rem`).

- **Masthead:** Three-column header (`brand`, `Workshop download status`, `server signal`) capped by a `3px` Signal Amber top rule and `1px` Olive Edge bottom rule; wraps Workshop status onto a full-width second row below `52rem`.
- **Navigation Collapse:** Below `50rem`, the left rail collapses into a 4-column horizontal grid across the top of the workspace.
- **Split Workspaces:** Server overview (`1.01fr / 1fr`) and Commands (`minmax(18rem, 1fr) / minmax(20rem, 1.25fr)`) pair left inspection/catalog columns with right telemetry/executor columns separated by `1px` rules, stacking to single column below `37rem`–`48rem`.

## Elevation & Depth

Surfaces are flat by default and rely on **tonal layering** and **border weight** rather than drop shadows.

- **Layer 0 (`--inset` `#10140f`):** Recessed wells for text inputs, selects, console output boxes, and command previews.
- **Layer 1 (`--paper` `#141813`):** Root application canvas and resting ledger rows.
- **Layer 2 (`--panel` `#191e17`):** Distinct operational panels, sticky/grouped headers, table headers, and active Workshop status strips.

### Shadow Vocabulary
- **Popover Float** (`box-shadow: 0 12px 28px rgba(0, 0, 0, .55)`): Used exclusively on the floating `.download-details` popover so it separates cleanly above scrolled workspace content.

### Named Rules
**The Flat-By-Default Rule.** Resting cards, tables, and controls carry zero box-shadow; depth comes from stepping between Forest Well, Olive Charcoal, and Olive Slate bounded by 1px rules.

## Shapes

Strict **zero-radius architectural geometry (`0px`)** defines every interactive and structural element—buttons, inputs, selects, panels, badges, table containers, and progress tracks. Only live status indicator dots (`0.45rem`–`0.55rem`) use `50%` circular geometry to distinguish live state beacons from rectangular controls.

The `.map-sheet` hero banner introduces subtle tactical texture via a `135deg` diagonal Signal Amber hatch (`#e7b45a0c`) and radial glow (`#252b1d`) behind the active map name.

## Components

Controls share a consistent `2.5rem` (`40px`) minimum hit height, `1px` border framing, `0.16s ease` color transitions, and `2px` Signal Amber Light focus outlines (`outline-offset: 4px`).

### Buttons
- **Shape:** Sharp rectangular corners (`0px` radius), minimum height `2.5rem`, `0.43rem 0.9rem` padding, `600` weight.
- **Primary:** Signal Amber background (`#e7b45a`) with Amber Ink text (`#171a11`); shifts to Signal Amber Light on hover and Signal Amber Deep on active press.
- **Secondary / Default:** Transparent background with `1px solid` Olive Edge border and Warm Parchment text; warms to `#272819` fill and Signal Amber border on hover.
- **Disabled:** Moss Rule border and muted `#8c927e` text (`cursor: not-allowed`).
- **Destructive Hover (`.admins-remove`):** Shifts border and text to Terracotta Alert on `#261816` fill on hover.

### Chips & Filter Pills
- **Style:** Compact rectangular controls (`min-height: 1.9rem`–`2rem`, `0.25rem 0.65rem` padding), `ui-monospace` `0.76rem`–`0.8rem`, Olive Slate or Forest Well fill with `1px` Moss Rule border.
- **State:** Selected category/enum pills invert to Signal Amber fill with `#171a11` text.

### Cards / Panels & Ledger Rows
- **Corner Style:** Sharp `0px` corners.
- **Background:** Olive Slate (`--panel`) for bounded executor/role panels (`1px solid` Olive Edge/Moss Rule, `0.85rem`–`1.15rem` padding); transparent rows separated by `1px solid` Moss Rule borders (`min-height: 3.5rem`) in ledger lists.
- **Shadow Strategy:** None at rest; popover shadow reserved for `.download-details`.

### Inputs / Fields
- **Style:** Forest Well background (`#10140f`), `1px solid` Olive Edge border, `0px` radius, `min-height: 2.4rem`–`2.6rem`, Signal Amber caret.
- **Focus:** `2px solid` Signal Amber Light outline (`4px` offset globally; `2px` in dense settings forms).
- **Disabled:** `0.65` opacity with `not-allowed` cursor.

### Navigation
- **Index Rail:** Numbered links (`01`–`07`) in `ui-monospace` prefixes + `Plex` labels, `min-height: 3rem`, separated by `1px` Moss Rule top/bottom borders.
- **Active / Hover:** Hover uses Olive Slate (`--panel`) fill; active (`aria-current="page"`) sets `#28271b` fill, Signal Amber Light text, and a `1px` Signal Amber top border.

### Signature Component: Workshop Status Strip & Popover
- **Header strip:** Compact status pill with circular beacon dot, uppercase `WORKSHOP` label, truncated job status, inline byte/percentage readout, inline `3px` progress track, and expandable chevron toggle (`1.85rem` square) opening an anchored `26rem` details popover.

## Do's and Don'ts

### Do:
- **Do** use sharp `0px` corners on all panels, buttons, inputs, and badges so the UI preserves its tactical ledger silhouette.
- **Do** separate adjacent rows and sections with `1px` `--rule` or `--edge` borders instead of rounded floating cards or drop shadows.
- **Do** use `ui-monospace` with `font-variant-numeric: tabular-nums` for telemetry, SteamIDs, queue sizes, and table metrics.
- **Do** maintain `min-height: 2.5rem` (and `2.75rem` on narrow mobile header controls) for reliable keyboard and touch targets.

### Don't:
- **Don't** introduce border-radius onto buttons, cards, or inputs (circular `50%` radius is strictly for tiny status dots).
- **Don't** use Signal Amber as a large surface background or decorative card fill; keep it for primary buttons, active tabs/pills, progress bars, and focus rings.
- **Don't** add box-shadows to static cards, ledger rows, or buttons.
- **Don't** hardcode a static dashboard title that ignores the dynamic L4D2 server name commitment recorded in `PRODUCT.md`.
