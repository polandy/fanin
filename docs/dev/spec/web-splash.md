# Web splash

Status: implemented (UI-R25) in `internal/api/web` (`splash.js`, `index.html`, `style.css`, wiring in `app.js`). Owner choice 2026-12-03: proposal P1 "Trichter". A splash for the web UI that fills
the time until the first snapshot, shows the brand and gets out of the way. Reference animation:
[`mockups/web-splash/p1.html`](../mockups/web-splash/p1.html). Brand: [`docs/brand`](../../brand/README.md).
Scenario: UI-R25 (see [Tests](#tests)). The TUI counterpart is the start
animation in [tui.md](tui.md#start-animation).

## Idea

The three wedges of the mark fly in and breathe gently while the snapshot loads ("fan out"). When the data is
there they close, the amber merge dot pops in ("fan in") and the overlay fades out. The missing dot is itself the
sign "not merged yet". It uses the unchanged geometry of the mark, no data-dependent graphics and no layout
measurement, so it is cheap to test and robust on slow links, errors and reduced motion.

## Rules

| Rule | How it holds |
|---|---|
| Never delays the UI | The splash is a `position: fixed` overlay. The app renders below it into its final layout as soon as the snapshot is there; in settle the overlay is `pointer-events: none`, so a click already reaches the app. |
| Only until the first snapshot | Fast path: a snapshot within `SPLASH_SHOW_MS` (120 ms) shows no splash at all, so nothing flashes on a fast link. The outro after the data takes at most `SPLASH_OUTRO_MAX_MS` (1200 ms; P1 needs 620 ms); the controller ends it then even without `animationend`. |
| Never longer than needed | A hanging snapshot hands over after `SPLASH_WAIT_MAX_MS` (3000 ms) to a plain loading state, new with the splash: the controller sets `main[aria-busy]` and `main` shows "Loading the snapshot…" until the data or an error replaces it. A snapshot error ends the splash at once so the notice and `offline` are visible; an error is never hidden behind the brand. |
| Skippable | Any click, tap or key ends the splash in the same event tick (`data-phase="done"`). |
| Reduced motion | Under `prefers-reduced-motion: reduce` the splash is a static logo with the dot and the caption: no animation, no outro; it disappears on the snapshot. |
| Light and dark | Tokens only: `--bg` as the overlay surface (the same as the app, so no colour jump), `--mark` (Ink `#12141A` light, Mist `#ECEEF2` dark) and `--brand-amber` (`#E8930C` light, `#FFB020` dark). |
| No layout shift | The overlay is out of flow. Header, tab bar and `main` stand in place from the start; the app only fills `main`. CLS = 0. |
| No external requests | Mark and wordmark are inline SVG in the markup, the font is the system UI font. The splash makes no request of its own; it listens to `refresh()` and the event stream. |
| Missing or broken JS | A CSS fuse hides `#splash` after 4 s (`animation: splash-fuse 0s 4s forwards`). Without a running `app.js` the empty app with its static `offline` badge shows. |
| First load only | Later `refresh()` calls (event waves) never show a splash; it exists once per page load. |

## Markup and wiring

The CSP forbids inline script and style, so markup goes in `index.html`, rules in `style.css` and the controller
in its own `splash.js`. States change only through `data-phase`.

```html
<!-- index.html, first child of body; aria-hidden because main[aria-busy] carries the loading state for assistive tech -->
<div id="splash" class="splash" data-phase="wait" aria-hidden="true">
  <svg class="mk" viewBox="0 0 64 64"> … three wedges, mask, merge dot … </svg>
  <svg class="wm" viewBox="80 10 142 48"> … wordmark as one path … </svg>
  <p class="cap">Loading the snapshot…</p>
</div>
```

```js
// app.js
const splash = createSplash({ root: document.getElementById('splash'), clock: realClock, reducedMotion: matchMedia(REDUCE) });
splash.start();
refresh().then(() => { snap ? splash.snapshot() : splash.error(); if (snap) connect(snap.last_seq); });
```

- The SVG of mark and wordmark is the one in the reference mockup and `docs/brand`; the wordmark is always the
  outlined path, never set in a font.
- New CSS tokens: `--mark` and `--brand-amber` (light and dark), `--ease: cubic-bezier(.2,.7,.2,1)`, and
  `--z-splash: 70` above the reviewing notice (`z-index: 60`).
- New loading state: `main[aria-busy="true"]` with the text "Loading the snapshot…", set by the controller on
  hand-over and cleared by `refresh()` when it renders data or the error notice; a CSS rule shows the text.
- New controller constants: `SPLASH_SHOW_MS = 120`, `SPLASH_OUTRO_MAX_MS = 1200`, `SPLASH_WAIT_MAX_MS = 3000`.
- Recommended with it: the mark (18 px) next to the wordmark in the header, so splash and header show the same
  brand.
- About 60 lines of CSS, 50 of JS and 1 KB of SVG.

## Controller

A state machine with an injected clock `{ now(), after(ms, fn) }`:

```text
createSplash({ root, clock, reducedMotion })
  .start()                           → "wait"
  .snapshot()                        → "done" if now - start < SPLASH_SHOW_MS or reducedMotion, else "settle"
  .error()                           → "done" at once
  .skip()                            → "done" in the same tick (click, tap, key)
  after(SPLASH_OUTRO_MAX_MS) or animationend in "settle" → "done"
  after(SPLASH_WAIT_MAX_MS) in "wait"                     → "done", main[aria-busy] with the loading text
every phase: root.dataset.phase and a CustomEvent "fanin:splash" { phase }
```

`done` is `display: none`. A second call that would leave `done` does nothing.

## Frames

Phase `wait` (until the snapshot; loops):

| t | What moves |
|---|---|
| 0 | overlay in `--bg`; wedges, wordmark and caption invisible; the dot at scale 0 |
| 0.12 / 0.19 / 0.26 s | the top, middle and bottom wedge fly in from the left (0.52 s each, the outer ones rotated ±20° at the start) |
| 0.4 s | the wordmark rises 4 px into place (0.4 s) |
| 0.7 s | the caption "Loading the snapshot…" in `--muted` rises in (0.3 s) |
| from 0.9 s | the wedges breathe: outer ones ±5°, the middle one 2 px, 1.3 s, alternating, until the snapshot |

Phase `settle` (after the snapshot; 620 ms):

| t after the snapshot | What moves |
|---|---|
| 0-180 ms | the outer wedges close from ±4° to 0; the caption fades (120 ms) |
| 120-400 ms | the amber dot pops: scale 0 → 1.22 → 1 (280 ms) |
| 400-620 ms | the whole overlay fades out (220 ms), then `done` |

```css
.splash[data-phase="wait"] .w1 { animation: p1in1 .52s var(--ease) .12s both, p1br1 1.3s ease-in-out .9s infinite alternate; }
.splash[data-phase="wait"] .w2 { animation: p1in2 .52s var(--ease) .19s both, p1br2 1.3s ease-in-out .9s infinite alternate; }
.splash[data-phase="wait"] .w3 { animation: p1in3 .52s var(--ease) .26s both, p1br3 1.3s ease-in-out .9s infinite alternate; }
.splash[data-phase="wait"] .dot { transform: scale(0); }
.splash[data-phase="wait"] .wm { animation: spRise .4s var(--ease) .4s both; }
.splash[data-phase="wait"] .cap { animation: spRise .3s ease .7s both; }
.splash[data-phase="settle"] { pointer-events: none; animation: spFade .22s ease .40s forwards; }
.splash[data-phase="settle"] .w1 { animation: p1cl1 .18s var(--ease) both; }
.splash[data-phase="settle"] .w3 { animation: p1cl3 .18s var(--ease) both; }
.splash[data-phase="settle"] .dot { animation: p1pop .28s var(--ease) .12s both; }
.splash[data-phase="settle"] .cap { animation: spFade .12s ease both; }
.splash[data-phase="done"] { display: none; }
@keyframes p1in1 { from { opacity: 0; transform: translate(-9px, -3px) rotate(-20deg); } }
@keyframes p1in2 { from { opacity: 0; transform: translateX(-14px); } }
@keyframes p1in3 { from { opacity: 0; transform: translate(-9px, 3px) rotate(20deg); } }
@keyframes p1br1 { to { transform: rotate(-5deg); } }
@keyframes p1br2 { to { transform: translateX(-2px); } }
@keyframes p1br3 { to { transform: rotate(5deg); } }
@keyframes p1cl1 { from { transform: rotate(-4deg); } }
@keyframes p1cl3 { from { transform: rotate(4deg); } }
@keyframes p1pop { 0% { transform: scale(0); } 65% { transform: scale(1.22); } 100% { transform: scale(1); } }
```

Wedges and dot turn around the merge point (`transform-box: view-box; transform-origin: 46px 32px`). Under
reduced motion a `@media (prefers-reduced-motion: reduce)` rule drops every `#splash` animation (the fuse stays)
and shows the dot at scale 1; the controller skips settle. On a phone the mark stands above the wordmark instead of beside it.

## As built

- Units are `vmin`, not the mockup's container units; the narrow layout switches at `max-width: 600px` (`NARROW_MAX_W`).
- `createSplash` also takes `main`, the element that gets `aria-busy` on the hand-over; `app.js` clears it in
  `refresh()` (data) and on a failed read.
- No shift needs three rules the app lacked: `nav a` has a transparent bottom border (the active link added 2 px to the
  header), `.live` has a `min-width` (its text changes width), and `main` has a `min-height` so the footer stays put
  while the first snapshot fills it.
- A snapshot error shows the first-load notice; the event stream still connects, so the header word is not `offline`.
- The end frame is shot by `splash.test.js` into `render/splash-end-{light,dark,phone}.png` and
  `render/splash-reduce-{light,dark}.png`.

## Tests

No pixel baseline, no `waitForTimeout`, no wall clock. The splash is a state machine; the tests check states and
the end image, not the way there.

1. **Controller unit test** (`node:test` beside the render tests in `scripts/render`, no browser; the served files
   still need no build): `createSplash` with a manual clock, one case per transition.
   `advance(119)` versus `advance(121)` bounds the fast path; `advance(SPLASH_OUTRO_MAX_MS)` proves the outro cap
   without `animationend`; `advance(SPLASH_WAIT_MAX_MS)` in wait hands over to `main[aria-busy]`; error and skip end
   in the same tick; every transition fires `fanin:splash`.
2. **Browser test** (`scripts/render/splash.test.js`, Playwright, like `phone.test.js`):
   - **Gated, not timed:** the stub daemon holds `/api/v1/snapshot` on a promise the test resolves itself. The test
     checks `#splash[data-phase=wait]`, resolves, then awaits `fanin:splash` with `phase: "done"` through
     `page.evaluate`: a signal, no polling.
   - **Clock:** `page.clock.install()` drives the controller timers; `document.getAnimations().forEach(a => a.finish())`
     puts CSS animations at their end before the end image.
   - **Asserts, not pixels:** CLS = 0 through `PerformanceObserver('layout-shift')` between snapshot and done;
     `main.getBoundingClientRect()` is the same before and after; under `reducedMotion: 'reduce'`
     `getAnimations().length === 0` in wait; a key in wait gives done in the same tick; a 502 stub gives done with
     the notice and `offline`; every request goes to the stub origin; no `securitypolicyviolation` under the real
     CSP from `api.go`.
   - **Missing JS:** block `app.js`, take the fuse animation from `getAnimations()`, set `currentTime = 4000`, and
     `#splash` must be hidden.
   - **End image:** screenshots of the end frame in light, dark and the phone viewport for the reviewer's render
     check (`shoot.js`, `compare.txt`); the wait frame under reduce (the static logo) is pixel-stable.
3. **Scenario:** a new `UI-` ID (fast path, outro cap, skip, error, reduce, CLS 0) and a paragraph in [ui.md](ui.md),
   both with the implementation PR; the test names cite the ID.
