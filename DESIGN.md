# Design

Two worlds share one product.

## Public site (landing, guides, find, hotspot portal): "Clay streets"

A daylight, clay-modelled version of the visitor's real neighbourhood: real streets and buildings
(OpenStreetMap via MapLibre) rendered as soft, matte models, with the network drawn over them in a few
lively colours that each mean one thing. Inspired by the user's reference "San Francisco in 3D: a
terrain-based city tour" (real city, glowing route, floating labels), made friendly and light.

### Colour (each colour has a job)

| Token | Value | Means |
|---|---|---|
| `--paper` | #FBF6EE | ground, page background |
| `--clay` | #F3ECE2 | buildings, raised surfaces |
| `--ink` | #1E1A2B | text, primary buttons |
| `--ink-2` | #4A4560 | secondary text (≥4.5:1 on paper) |
| `--line` | #E6DED1 | hairlines, borders |
| `--coral` | #EF5B3A | towers / ISP sites, the "provider" side |
| `--teal` | #0E9F9A | signal: reach, coverage, data flowing |
| `--sun` | #F5B83D | homes that are connected / paid |
| `--violet` | #6B4CF0 | the visitor: "you are here", customer actions |
| `--park` | #CFE8D2 | parks |
| `--water` | #A9D7E8 | water |

Colour is never the only signal: every coloured thing has a label or legend.

### Type

Instrument Sans (already self-hosted via next/font): display 600 with -0.03em tracking, body 400.
JetBrains Mono only for code and real measurements (prices in tables, coordinates), never as costume.

### Shape and depth

Radii 12–16px on panels, pills only for small controls. Elevation by soft offset shadow
(`0 12px 32px -12px rgb(30 26 43 / 0.18)`), never border + shadow together. No eyebrow labels, no stat
rows, no icon-card grids, no glow blobs, no gradient text.

### Motion

One authored moment: the map. Towers pulse their reach, signal runs along streets to homes, homes
light up. Everything else is still or reacts to input. Respect prefers-reduced-motion (static map, no
pulsing). Pause all map animation when it is off-screen or the tab is hidden.

## App (ISP dashboard, platform console): "Telemetry Black"

Unchanged: the dark instrument look in frontend/src/app/globals.css (`--surface`, `--line`, LED colours).

## Light and dark (added Nov 2026)

One switch covers the public site and the dashboard: `<html data-theme="light|dark">`, set before first paint by `THEME_SCRIPT` (`components/site-theme.ts`), following the device until the visitor picks with `ThemeToggle`. The choice is saved per browser.

- **Public site, dark:** the clay town at night. Warm violet-black ground (`#15131c`), cream ink, and the same meanings for colour (coral towers, teal signal, sun homes, violet you). The map switches palettes by repainting layers in place (`themed()` in `region-map.tsx`), and the loader reads `--ml-*` variables.
- **Dashboard, light:** Telemetry Black printed on paper. Still greyscale, with black as the action colour and LEDs as the only colour. The 3D scenes stay dark screens in both modes (`.dark-island`).
- Never hard-code `white`/`black` in UI: use `ink`/`page`/`surface`, and `danger-ink`/`warn-ink` for status text.

## Public nav

Three floating capsules after the reference shots: links (the section on screen gets a solid ink pill), the name in the centre, and account (theme switch, a "Sign in" chooser for customer or provider, "Start free"). It floats over the map on the landing page and sits at the top elsewhere. On phones it becomes name, theme, and a "Menu" pill that opens a rounded sheet.
