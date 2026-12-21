# Guided tour ("Take a tour"): how it works and a prompt to reuse it

Syltech's dashboard has a guided tour with a mascot. It shows new users around section by section, in
the order they would set things up. This file describes it, so it can be rebuilt or improved in
another project.

## Prompt to reuse in another project

> Add a guided tour ("Take a tour") to this app's dashboard, like the one in Syltech
> (frontend/src/components/guide/*). Requirements:
>
> **Who sees what**
> - First visit: after about 1 s, a welcome card. The mascot says "Hi, I'm your system guide!", names the
>   workspace, and explains the order we'll go in. Buttons: "Show me around" and "Maybe later". Below
>   them: "you can call me back from Take a tour in the menu".
> - "Take a tour" item in the sidebar, with a small still mascot icon. It works with the sidebar
>   collapsed and in the mobile drawer. For returning users it opens "Glad to see you again, {first name}!"
>   with "Which section would you like to explore?". That screen shows a grid of numbered sections
>   (title + one-line blurb), a tick on finished ones, an "X of N done" bar, "Start from the beginning"
>   and "Not now".
> - Progress is saved per user on the server: `tour = {seen, done: [section ids], dismissed}`, through
>   `PUT /me/tour` and returned by `/me`. So the greeting follows the person across devices. If the page
>   reloads mid-section, the current step is kept in sessionStorage so the tour resumes.
>
> **Sections**
> - Sections go in the order a new customer sets the product up. First "find your way around" (menu,
>   alerts, theme, collapse sidebar, and a numbered "order that works" list). Then each main area in
>   dependency order. In Syltech: routers → speeds and packages → customers → payments → vouchers →
>   analytics → tickets → SMS → settings.
> - Each section has 2–5 short steps: a title, one or two plain sentences, and an optional **Tip**. Tips
>   share real practice, e.g. "reward loyal customers with a goodwill voucher".
> - End of a section: the mascot cheers with a small confetti burst, "Nice work! N of M done". Buttons:
>   "Next: {next unfinished section}", "Pick another section" and "I'm done for now". After the last
>   section: "You've seen it all!".
>
> **Steps point at the real screen**
> - Every step sets `route` (the tour navigates there) and `target`, a `data-tour="…"` attribute on
>   the real element. `target` can be a list; the first visible match wins, so desktop and phone can
>   point at different elements (e.g. ["nav", "menu"]). Each step highlights its own part of the
>   screen, not a generic page header. The header is only a fallback.
> - The target is searched for for up to 3 s, since pages render after navigation. It is scrolled into
>   view only when off-screen, and followed with requestAnimationFrame while the page scrolls or
>   resizes. Desktop-only steps (e.g. collapsing the sidebar) are skipped on phones.
> - Spotlight: a hole whose box-shadow dims the rest of the page, with a pulsing outline in the theme's
>   action colour.
>   - The overlay wrapper is `pointer-events: none`. Only the four dim blocks around the hole take
>     clicks, and so does a fifth block over the hole on read-only steps.
>   - The hole itself must be `pointer-events: none`, or it swallows clicks. This was a real bug.
> - **"Tap the button" steps** (`click: "Tap “Add a router”"`): the person presses the real control,
>   which opens a form or navigates, and that moves the tour on. Say "It only opens the form; nothing is
>   saved." Offer "Continue without tapping", not "Skip", which sounds like skipping the section.
> - The tour never submits or saves anything.
>
> **Card and mascot**
> - The mascot is an inline SVG cartoon of the product's subject (Syltech: a router with antennas, a
>   face, blinking status lights). Moods: wave, point, think, cheer. Animations: bob, blink, arm wave,
>   signal arcs. A `still` prop turns them off for small icons.
> - Step card: a segmented progress bar, then the mascot beside a speech bubble (section label, title,
>   text, optional numbered list), then a tip box, then Back plus a full-width "Continue" ("Finish
>   section" on the last step).
> - Placement on desktop: beside narrow targets, otherwise below or above, kept on screen. On phones a
>   sheet at the bottom, or the top when the target is low on the screen.
> - Keyboard: Enter/→ next, ← back, Esc close. The card is a `role=dialog`, its text is `aria-live`,
>   and focus moves to the main button.
> - All motion stops under `prefers-reduced-motion`.
>
> **Look: part of the product, not a different app**
> - Use the app's own design tokens (surface, ink, line, action colour, its button shapes): flat panels
>   with hairline borders, medium/semibold weights, and the app's radius.
> - Avoid heavy bold type, chunky 3D buttons and shaded cards. The playfulness comes from the mascot,
>   the speech bubble, the step bar and small motion, not from a separate visual style.
> - Check it in every theme (light, soft light, dark) and at phone width.
>
> **Create it on the way (goes with the tour)**
> - When a form needs something that doesn't exist yet, offer to make it and come back. For example a
>   package without a speed, a customer without a router or package, a voucher without a package, or a
>   broadcast before SMS is set up.
> - `DetourLink` saves what's typed so far (sessionStorage, keyed by the return path) and opens the
>   other form with `?then=<return path>&for=<label>`.
> - The other form, on save, returns to `then` with `made=<kind>:<id>`. The origin form restores the
>   draft and selects the new item.
> - A banner on the detour page says "You're making this for {label}" and offers "Go back without it".
>   `then` must be a same-site path (starts with "/", not "//"), so links can't redirect elsewhere.
>
> Before writing code, read the app's sidebar, page headers and main forms. Add `data-tour` attributes
> to the real elements, write the sections for this product's setup order, and test every step at
> desktop and phone width in each theme.

## Where it lives in Syltech

| Piece | File |
|---|---|
| Sections and steps (the content) | `frontend/src/components/guide/chapters.ts` |
| Engine: welcome, menu, step card, spotlight, finished screen | `frontend/src/components/guide/tour.tsx` |
| Mascot SVG and moods | `frontend/src/components/guide/mascot.tsx` |
| Styles (`.guide-*`, built on theme tokens) | `frontend/src/app/globals.css`, "System guide" block |
| Sidebar "Take a tour", provider wiring | `frontend/src/app/(app)/layout.tsx` |
| Saved progress | `User.tour` + `PUT /api/auth/me/tour` (`server/internal/api/accounts.go`) |
| Create-on-the-way | `frontend/src/lib/detour.ts`, `components/detour-banner.tsx` |

To add a step: put `data-tour="name"` on the element, then add `{ route, target: "name", title, body }`
to the section in `chapters.ts`.
