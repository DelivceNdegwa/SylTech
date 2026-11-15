---
name: Syltech Telecom
description: ISP management for MikroTik networks in Kenya; the public site is an estate gate opening onto your own streets.
colors:
  gate-green: "#0f4d3a"
  gate-green-frame: "#0b3d2e"
  cobalt: "#1f3fae"
  cobalt-frame: "#18338f"
  oxide: "#7a2318"
  oxide-frame: "#631b12"
  sun: "#f5b83d"
  sun-hover: "#f7c45c"
  limewash: "#f2eadc"
  stencil-white: "#fbf7ee"
  rail: "#17151f"
  ink-2: "#4a4560"
  muted: "#6e6884"
  limewash-rule: "#cfc3ad"
  coral: "#ef5b3a"
  signal: "#0e9f9a"
  violet: "#6b4cf0"
  map-ground: "#f1e8da"
  map-clay: "#fbf4ea"
  map-clay-top: "#fffdf8"
  map-road: "#ffffff"
  map-road-edge: "#d8c9b2"
  map-park: "#bfe2c3"
  map-water: "#8fcbe4"
typography:
  display:
    fontFamily: "Big Shoulders Stencil, Instrument Sans, sans-serif"
    fontSize: "clamp(2.9rem, 6.3vw, 6rem)"
    fontWeight: 800
    lineHeight: 0.88
    letterSpacing: "0.005em"
  headline:
    fontFamily: "Big Shoulders Stencil, Instrument Sans, sans-serif"
    fontSize: "clamp(2.8rem, 5.6vw, 5.4rem)"
    fontWeight: 800
    lineHeight: 0.88
    letterSpacing: "0.005em"
  title:
    fontFamily: "Big Shoulders Stencil, Instrument Sans, sans-serif"
    fontSize: "2rem"
    fontWeight: 800
    lineHeight: 0.88
    letterSpacing: "0.005em"
  body:
    fontFamily: "Instrument Sans, system-ui, sans-serif"
    fontSize: "0.9375rem"
    fontWeight: 400
    lineHeight: 1.55
  body-lead:
    fontFamily: "Instrument Sans, system-ui, sans-serif"
    fontSize: "1.125rem"
    fontWeight: 400
    lineHeight: 1.55
  label:
    fontFamily: "Big Shoulders Stencil, sans-serif"
    fontSize: "1.3rem"
    fontWeight: 800
    lineHeight: 1
    letterSpacing: "0.04em"
  nav:
    fontFamily: "Instrument Sans, system-ui, sans-serif"
    fontSize: "0.92rem"
    fontWeight: 500
    lineHeight: 1.55
  mono:
    fontFamily: "JetBrains Mono, ui-monospace, monospace"
    fontSize: "13.5px"
    fontWeight: 400
    lineHeight: 2
rounded:
  plate: "6px"
  board: "8px"
  terminal: "12px"
  sheet: "24px"
  capsule: "9999px"
spacing:
  gutter: "16px"
  gutter-wide: "32px"
  leaf-frame: "10px"
  section: "80px"
  section-wide: "112px"
  container: "1400px"
components:
  plate-sun:
    backgroundColor: "{colors.sun}"
    textColor: "{colors.rail}"
    typography: "{typography.label}"
    rounded: "{rounded.plate}"
    padding: "0 1.4rem"
    height: "3.25rem"
  plate-sun-hover:
    backgroundColor: "{colors.sun-hover}"
  plate-white:
    backgroundColor: "{colors.stencil-white}"
    textColor: "{colors.rail}"
    typography: "{typography.label}"
    rounded: "{rounded.plate}"
    padding: "0 1.4rem"
    height: "3.25rem"
  plate-ink:
    backgroundColor: "{colors.rail}"
    textColor: "{colors.stencil-white}"
    typography: "{typography.label}"
    rounded: "{rounded.plate}"
    padding: "0 1.4rem"
    height: "3.25rem"
  nav-capsule:
    backgroundColor: "{colors.stencil-white}"
    textColor: "{colors.rail}"
    typography: "{typography.nav}"
    rounded: "{rounded.capsule}"
    padding: "4px"
  nav-link-active:
    backgroundColor: "{colors.rail}"
    textColor: "{colors.stencil-white}"
    rounded: "{rounded.capsule}"
    padding: "8px 14px"
  nav-cta:
    backgroundColor: "{colors.rail}"
    textColor: "{colors.stencil-white}"
    rounded: "{rounded.capsule}"
    padding: "0 20px"
    height: "44px"
  search-go:
    backgroundColor: "{colors.sun}"
    textColor: "{colors.rail}"
    rounded: "{rounded.capsule}"
    size: "36px"
  input-area:
    backgroundColor: "{colors.stencil-white}"
    textColor: "{colors.rail}"
    rounded: "{rounded.plate}"
    height: "3.25rem"
  price-board:
    backgroundColor: "{colors.stencil-white}"
    textColor: "{colors.rail}"
    rounded: "{rounded.board}"
    padding: "36px"
  leaf-green:
    backgroundColor: "{colors.gate-green}"
    textColor: "{colors.stencil-white}"
  leaf-cobalt:
    backgroundColor: "{colors.cobalt}"
    textColor: "{colors.stencil-white}"
  leaf-oxide:
    backgroundColor: "{colors.oxide}"
    textColor: "{colors.stencil-white}"
---

# Design System: Syltech Telecom

Two worlds share one product: the public site ("Estate gate", with the "Clay streets" map inside it) and the
app ("Telemetry Black", recorded at the end and unchanged).

## Overview

**Creative North Star: "The Estate Gate"**

The public site is a painted steel estate gate: flat enamel leaves in gate green, cobalt and oxide red,
stencilled capitals, painted plates for buttons, all set into a limewash wall. Through the open gate you
see your own streets: the live clay-modelled map of the neighbourhood with providers' towers and their
reach. The gate is loud and poster-like; the map behind it stays soft, matte and daylit, and the two
never trade materials.

Density is low and the scale is big. One enamel owns each viewport, sections step from dusk enamel (green
hero, cobalt providers, oxide hotspot) to daylight limewash (pricing, near you, guides, questions) and back
to a closing green leaf. Display type is set at poster size; reading copy stays calm and plain.

Nothing is faked: no pressed ribs, rivets, rust or texture overlays. Material is carried by flat colour,
the welded frame bar inside each leaf, and stencil lettering. Proof is real things (the map, the tariff,
the hotspot page flow), never invented numbers.

**Key Characteristics:**
- Flat enamel fields with an inset welded frame, set on a limewash wall.
- Big Shoulders Stencil caps at poster scale; Instrument Sans for everything you read.
- Every colour has one job; the customer's action is always sun.
- A floating capsule nav over the map instead of a bar that boxes the page in.
- The clay MapLibre map is its own pinned sub-system, seen through the gate.

## Colors

Three deep enamels over a warm limewash, one sun-yellow for the customer, and a small map palette in which
each colour means one thing.

### Primary
- **Gate Green Enamel** (gate-green): the hero leaf, the near-you map frame and the closing leaf. The gate itself.
- **Gate Green Frame** (gate-green-frame): the welded frame bar inside a green leaf, never a field.

### Secondary
- **Cobalt Enamel** (cobalt) and its **Frame** (cobalt-frame): the providers section ("Plug in. Price it. Get paid.").

### Tertiary
- **Oxide Red Enamel** (oxide) and its **Frame** (oxide-frame): the hotspot page section, the price board's border and figure, guide category labels, notes and the place-pin icon on limewash.

### Accent
- **Sun Plate** (sun, lit to sun-hover): the customer's action only: "Find internet near me", "Use my location", "See packages", the nav search's go button. Also the connected home on the map and the selected package dot inside the hotspot mock, both of which are the customer's own state.

### Neutral
- **Limewash Wall** (limewash): the page ground for daylight sections and the nav backdrop on inner pages.
- **Stencil White** (stencil-white): lettering on enamel, the provider's plate, the nav capsules, the price board face.
- **Rail Ink** (rail): text on limewash, ink plates, the active nav pill, the footer, terminal and phone bodies, 3px section rules.
- **Weathered Ink** (ink-2) and **Faded Ink** (muted): secondary and tertiary copy on limewash.
- **Limewash Rule** (limewash-rule): 1px list dividers and the dashed rule between price rows.

### Map sub-system ("Clay streets", pinned)
The MapLibre map (`region-map.tsx`) and its drawn loader (`map-loader.tsx`) are user-pinned and keep their own
palette: **Clay Ground** (map-ground), **Clay Building** rising to **Clay Roof** (map-clay to map-clay-top) by
height, **Road White** with a **Road Kerb** edge (map-road, map-road-edge), **Park Green** (map-park), **Water
Blue** (map-water), labels in Weathered Ink. Over it: **Tower Coral** (coral) for a provider's tower, **Signal
Teal** (signal) for reach and signal, sun for homes online, **You-Are-Here Violet** (violet) for the visitor.

### Named Rules
**The Colour Law Rule.** Sun is the customer's action. A stencil-white plate is the provider's action ("I run an ISP", "Start as a provider"). An ink plate is an account or payment action ("Create your ISP account", "Pay KES 60 · M-Pesa"). Violet means only "you" on the map; coral only towers; teal only signal. No colour is borrowed for emphasis.

**The One Enamel Per Viewport Rule.** A viewport is owned by one enamel or by limewash, never two enamels side by side. Enamel sections carry stencil-white type; limewash sections carry rail type.

**The Labelled Colour Rule.** Colour is never the only signal: the map has a key ("Provider's tower", "Its reach and signal", "Homes online") and every plate has words.

## Typography

**Display Font:** Big Shoulders Stencil 800 (next/font, `--font-stencil`, with Instrument Sans fallback)
**Body Font:** Instrument Sans 400 to 600 (`--font-instrument`, with system-ui)
**Label/Mono Font:** JetBrains Mono, only inside the terminal mock (real commands and log lines)

**Character:** Condensed stencil capitals painted on steel, paired with a plain, friendly grotesque. The stencil shouts the one idea; the sans explains it in a sentence.

### Hierarchy
- **Display** (800, clamp 2.9 to 6rem, 0.88, uppercase): the hero line and the closing line only.
- **Headline** (800, clamp 2.8 to 5.4rem, uppercase): section heads; "Internet near you." goes to 6rem, the quiet wall (guides, questions) drops to clamp 2.4 to 4rem. The three provider step words are headline-scale buttons (clamp 3.6 to 6rem), dimmed to 55% until chosen.
- **Title** (800, 2rem, uppercase): provider names in results, empty-state lines (2.25rem), the price board name (1.875rem), footer column heads (1.125rem).
- **Body** (400, 0.9375rem, 1.55): running copy. Leads under headlines run at 1.125rem, max about 28rem (max-w-md) to 36rem.
- **Label** (stencil 800, 1.3rem, 0.04em, uppercase): plate text; compact plates drop to 1.05 to 1.1rem.
- **Nav** (Instrument Sans 500, 0.92rem): capsule links and the nav search; the CTA is 600.

### Named Rules
**The Stencil Speaks, Sans Explains Rule.** Stencil is for headlines, plates, provider names and figures on the price board; never for a paragraph, a form label or a nav link. One stencil statement per block, followed by at most one or two sentences of sans.

**The Tabular Money Rule.** Prices, counts and distances use tabular numerals; the big monthly figure on the price board is stencil in oxide.

## Layout

Full-bleed sections, content in a centred container (1400px max) with a 16px gutter on phones and 32px from
640px. Section padding is 80px vertical, 112px from 640px; the quiet wall (guides, questions) is tighter.

The hero is the map, full-bleed and full viewport height (min 680px) from 1024px, with the green leaf hinged on
the left at 42% width and its content bottom-aligned. Below 1024px the map takes the top (36svh, min 250px) and
the leaf sits beneath it as a bottom leaf. The map's camera is padded by the same inset so the focus point stays
in the visible opening.

Content sections pair a statement column with a working object (terminal, phone, price board, map plus results)
in a two-column grid from 1024px, single column below. Daylight sections are separated by 3px rail rules rather
than cards. Breakpoints: 640px, 1024px (desktop gate, capsule nav), 1280px (nav search appears).

## Elevation & Depth

Flat enamel, lifted only where something physically stands off the wall. Depth comes from the welded frame
(an inset bar inside each leaf) and from soft, downward-cast shadows on objects that sit in front: the open hero
leaf casts onto the map, the nav capsules float over it, the terminal, phone and price board stand off their
fields, and plates lift on hover. Shadows are always soft and negative-spread, never hard offsets, and never
paired with a visible border on the same element (the frame is inset, not a stroke).

### Shadow Vocabulary
- **Welded frame** (`box-shadow: inset 0 0 0 10px var(--frame), inset 0 0 0 11px rgb(255 255 255 / 0.08)`): every enamel leaf that reads as a gate panel (hero, near-you map frame, closing).
- **Open leaf** (`box-shadow: 28px 0 44px -24px rgb(0 0 0 / 0.45)`): the hero leaf onto the map, desktop only.
- **Floating capsule** (`box-shadow: 0 10px 30px -14px rgb(23 21 31 / 0.45)`): nav capsules over the map.
- **Plate lift** (`box-shadow: 0 10px 18px -10px rgb(23 21 31 / 0.55)` with `translateY(-2px)`): plate hover; pressing returns it flat.
- **Standing object** (`0 24px 44px -28px` to `0 40px 70px -30px`, rail or black at 0.55 to 0.75): price board, terminal, phone.

### Named Rules
**The Flat Enamel Rule.** Panels are flat paint. No ribs, rivets, grain, gradients or glow; the frame bar and the stencil carry the material.

## Shapes

Steel is cut square-ish: plates and inputs at a 6px radius, the price board and map frame at 8px, the terminal at
12px. Leaves themselves are full-bleed and square. The phone mock is the one strongly rounded object (2.6rem
outer, 2.1rem screen). Everything that floats in the nav is a full capsule (rounded-full): link capsule, name
capsule, search pill, round icon button, CTA. Rules are thick and straight: 3px rail under headings and around
result lists, 7px oxide border on the price board.

## Components

### Buttons (painted plates)
- **Shape:** gently squared steel plate (6px), 3.25rem tall, 1.4rem side padding, icon plus words.
- **Sun plate:** sun field, rail stencil caps; the customer's action only.
- **White plate:** stencil-white field, rail caps; the provider's action, on enamel.
- **Ink plate:** rail field, stencil-white caps; account and payment actions, on limewash or in the phone.
- **Hover / Focus:** lifts 2px with the plate-lift shadow over 0.25s on cubic-bezier(0.16, 1, 0.3, 1); sun brightens to sun-hover; active presses flat; disabled at 60%, no lift.
- **Outline plate:** for toggles (FAQ audience tabs): transparent with a 2px inset rail line; the selected tab becomes an ink plate.

### Navigation (floating capsules)
- **Style:** a fixed row of separate floating pieces over the hero map, not a bar. Left: a translucent stencil-white capsule (88%, backdrop blur, 1px rail/10 ring) of five links in Instrument Sans 500 at 0.92rem, rail at 75%. Centre: the wordmark (signal bars with a sun top bar, name in stencil) in its own capsule. Right: an area search pill with a round sun go button, a round ISP-login icon button, and a solid ink "Start as an ISP" pill.
- **Active:** the section on screen gets a solid rail pill with stencil-white text (tracked by scroll position); hover is a faint rail tint.
- **Inner pages:** the same pieces ride sticky at the top on a limewash/80 blurred band.
- **Mobile:** wordmark capsule left, round menu button right; the menu opens a stencil-white sheet (24px radius) with the area search first, the links as large rows, then ISP login and Start as an ISP side by side.

### Inputs / Fields
- **Area field:** stencil-white, 2px rail border at 80%, 6px radius, 3.25rem tall to sit beside a plate, search icon inset left. Focus: full rail border plus a 4px sun ring at 50%. Suggestions drop in a stencil-white list with a 2px rail border, each with an oxide pin.
- **Nav search:** borderless input inside the capsule, placeholder rail at 50%, submit is the round sun go button.

### Cards / Containers
- **Gate leaf:** a full-width enamel section or panel with the welded frame; on the hero it carries the stencil headline, one line of copy and two plates.
- **Price board:** stencil-white face, 7px oxide border, 8px radius, standing-object shadow; rows separated by dashed limewash rules with range sliders in rail; the total in oxide stencil above a 3px rail rule; ink plate to sign up.
- **Working objects:** the terminal (rail, 12px, JetBrains Mono, lines typing in with fade-up) and the phone (rail bezel, limewash screen) demonstrate the real product; they are never decorative.

### Map Key
A small stencil-white label strip (92%, 6px radius) listing coral tower, teal reach and sun homes, each a dot with
a white ring and words. Bottom right on desktop, top left over the map on phones.

### Footer
Rail field, wordmark, one plain sentence, two link columns headed in stencil ("Customers", "Internet providers"),
links stencil-white at 75%, fine print at 50%.

### Map (pinned sub-system)
A pitched (58°) 3D MapLibre map of the visitor's real streets in the clay palette, with coral towers pulsing teal
reach and sun homes lighting along the signal. Its SVG loader draws the same scene at the same pitch, bearing
and focus point, then fades out when the real map is ready. Animation pauses off-screen; reduced motion shows the
static map. Only one live map mounts at a time.

## Do's and Don'ts

### Do:
- **Do** follow the Colour Law: sun for the customer's action, a white plate for the provider's, an ink plate for account and payment actions.
- **Do** give each viewport one enamel (gate-green, cobalt or oxide) or limewash, with the matching frame shade as an inset 10px frame.
- **Do** set headlines, plates and provider names in Big Shoulders Stencil 800 caps, and everything read in Instrument Sans.
- **Do** separate daylight content with 3px rail rules and 1px limewash rules instead of cards.
- **Do** show a real, working object (map, terminal, phone, price board) beside each statement.
- **Do** keep the map key and words on every coloured thing.

### Don't:
- **Don't** put sun on a headline, a decoration or a provider's action; it belongs to the customer.
- **Don't** use violet anywhere but "you" on the map.
- **Don't** reintroduce pressed-sheet ribs, rivets, rust or texture; the enamel stays flat.
- **Don't** turn the nav back into a full-width bar or a logo-left link row; it floats as capsules.
- **Don't** restyle the clay map or its loader to match the gate; they are pinned.
- **Don't** use eyebrow labels, pill badges, stat rows, icon-card grids, glow blobs or gradient text.
- **Don't** pair a visible border with a shadow on the same element, or use hard offset shadows.

## App: Telemetry Black

Unchanged: the dark instrument look in frontend/src/app/globals.css (`--surface`, `--line`, LED colours).
