# Professional Collaboration — Dark — Design Guidelines

## Aesthetic

Dark navy ground with the same two-level structural chrome as the light variant. Cool, precise, dense. Deep navy rail on the far left; a slightly lighter panel for contextual nav; dark content surfaces for the main area. A single blue (#6366F1) for active states. Controls are crisp and small. Media art fills its container and reads as the content — not decoration.

## Palette

| Token | Value | Use |
|---|---|---|
| Rail | `#0B0E15` | Icon rail (darkest layer) |
| Panel | `#111720` | Context nav panel |
| Surface | `#161D2B` | Main content area |
| Card | `#1C2538` | Cards, table rows (base) |
| Card Hover | `#212D42` | Hovered rows / cards |
| Border | `rgba(255,255,255,0.07)` | Hairline dividers |
| Foreground | `#E2E8F8` | Primary text |
| Muted | `rgba(226,232,248,0.45)` | Secondary text, labels |
| Faint | `rgba(226,232,248,0.10)` | Subtle fills, separators |
| Blue | `#6366F1` | Active nav, primary CTA, links |
| Blue Bg | `rgba(99,102,241,0.14)` | Active row fill |
| Success | `#34C97A` | Running, healthy, playing |
| Warn | `#E8A23A` | Stale, paused |
| Danger | `#E05252` | Failed, error |

## Typography

**Inter** — single family. Small and crisp; never warm or editorial.

- Section group labels: 10px, weight 600, muted, uppercase, letter-spacing 0.07em
- Nav items: 12px, weight 400 (500 when active)
- Table headers: 11px, weight 600, muted, uppercase
- Body / row text: 13px, weight 400
- Titles / headings: 14–16px, weight 600
- Counts / badges: 11px, weight 600, tabular-nums
- Captions: 11px, weight 400, muted

## Two-level Navigation

**Rail** (52px, `#0B0E15`): icon-only workspace switcher. Active icon: blue fill, blue background pill. Inactive: muted white.  
**Panel** (208px, `#111720`): grouped contextual items. 32px row height, 2px left blue border on active row, blue-bg fill on active row. Group labels are uppercase, 10px.

## Media Cards (visual grid)

Poster cards: 2:3 aspect ratio, `#1C2538` background, 4px radius. Hover shows a play overlay and lifts 2px. Title below, year + resolution badge inline. Progress bar overlaid at card bottom when in-progress. Wider backdrop cards for Continue Watching: 16:9 ratio with gradient overlay and inline progress + resume button.

## Shape

4px radius on cards, buttons, inputs, badges. 2px on inline chips. 0px on table row hovers.

## What to avoid

Warm neutrals, off-white, sage, serif, generous spacing, pill shapes, gradient fills on chrome, glow, neon.
