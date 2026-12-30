# Web splash

Status: implemented (UI-R25; the handoff to the header logo UI-R50) in `internal/api/web` (`splash.js`, `index.html`, `style.css`, wiring in `app.js`). Owner
choice 2026-12-07: proposal P2 "Pipeline", which replaces P1 "Trichter" (owner choice 2026-12-03, history:
[`mockups/web-splash/p1.html`](../mockups/web-splash/p1.html)). A splash for the web UI that fills the time until the
first snapshot, shows what fanin does and gets out of the way. Reference animation:
[`mockups/web-splash/p2-pipeline.html`](../mockups/web-splash/p2-pipeline.html), a standalone demo with a Replay
button (its caption does not fade; production fades it). Brand: [`docs/brand`](../../brand/README.md). Scenario:
UI-R25 (see [Tests](#tests)). The TUI counterpart is the start animation in [tui.md](tui.md#start-animation).

## Idea

The motion becomes the mark, with no cut or cross-fade between animation and logo. While the snapshot loads, five
queue rings on the left feed worker dots through three slot bars to the gate; the dots stop at the gate ring, turn
amber when they pass into main, and the main dot grows with each merge. When the data is there, the parts of the
pipeline become the parts of the mark:

| Pipeline | Mark |
|---|---|
| the three slot bars | the three wedges |
| the gate ring | the cut-out around the apex |
| the merged workers, main | the amber merge dot |

Then only the wordmark fades in. The last frame is exactly the static logo, the brand's geometry unchanged. Then the
logo hands itself over to the header (owner request 2026-12-16, approved mockup "fanin logo in the header", variant C
"Merge"): each part of the mark flies to its place in the header logo with a short stagger, the wordmark follows and the
amber merge dot lands last with a small pop, like workers merging into main ([Handoff](#handoff)).
The splash is decorative: it shows no real queue, slot or hold data, so it never waits for data.

## Rules

| Rule | How it holds |
|---|---|
| Never delays the UI | The splash is a `position: fixed` overlay. The app renders below it into its final layout as soon as the snapshot is there; in settle the overlay is `pointer-events: none`, so a click already reaches the app. |
| Only until the first snapshot | Fast paths by the time the snapshot took: under `SPLASH_SHOW_MS` (120 ms) no splash at all, so nothing flashes on a fast link; from 120 ms to under `SPLASH_FLIGHT_FROM_MS` (400 ms) no morph and no flight, the overlay cross-fades out in `SPLASH_XFADE_MS` (200 ms, the `--dur-2` token) over the header logo; from 400 ms the settle (500 ms) and the handoff (600 ms). The outro after the data takes at most `SPLASH_OUTRO_MAX_MS` (1200 ms); the controller ends it then even when frames stall. |
| Never longer than needed | A hanging snapshot hands over after `SPLASH_WAIT_MAX_MS` (3000 ms) to a plain loading state, new with the splash: the controller sets `main[aria-busy]` and `main` shows "Loading the snapshot…" until the data or an error replaces it. A snapshot error ends the splash at once so the notice and `offline` are visible; an error is never hidden behind the brand. |
| Skippable | Any click, tap or key ends the splash in the same event tick (`data-phase="done"`), also during the handoff and the cross-fade; the header logo shows at once. |
| Reduced motion | Under `prefers-reduced-motion: reduce` the splash is the static logo (the markup as served, which is also the end frame) with the dot and the caption: no frame is drawn, no pipeline, no morph, no flight; on the snapshot the overlay only cross-fades out (200 ms). |
| Light and dark | Tokens only: `--bg` as the overlay surface (the same as the app, so no colour jump), `--muted` for labels, rings and caption, `--mark` (Ink `#12141A` light, Mist `#ECEEF2` dark) and `--brand-amber` (`#E8930C` light, `#FFB020` dark). |
| No layout shift | The overlay is out of flow. Header, tab bar and `main` stand in place from the start; the app only fills `main`. The flyers are fixed-position, the header logo is hidden by opacity (never `display: none`) and the theme button ships its default label "Theme: system" in the markup, so nothing in the header moves when `app.js` starts. CLS = 0 from load to done. |
| No external requests | Mark and wordmark are inline SVG in the markup, the font is the system UI font. The splash makes no request of its own; it listens to `refresh()` and the event stream. |
| Missing or broken JS | A CSS fuse hides `#splash` after 4 s (`animation: splash-fuse 0s 4s forwards`). Until `splash.js` draws its first frame the stage is hidden (with motion), so neither the logo nor the pipeline flashes; without a running `app.js` the overlay stays empty until the fuse, then the empty app with its static `offline` badge shows. |
| First load only | Later `refresh()` calls (event waves) never show a splash; it exists once per page load. |

## Markup and wiring

The CSP forbids inline script and style, so markup goes in `index.html`, rules in `style.css` and the controller
in its own `splash.js`. Phases change only through `data-phase`; the frames are SVG attributes set from `splash.js`.

```html
<!-- index.html, first child of body; aria-hidden because main[aria-busy] carries the loading state for assistive tech -->
<div id="splash" class="splash" data-phase="wait" aria-hidden="true">
  <svg class="art" viewBox="48 40 544 220"><g class="stage">
    <mask id="mkcut"> … the cut-out circle .hole … </mask>
    <g class="pipe"></g>                      <!-- labels, queue rings, gate: built by splash.js on the first frame -->
    <g mask="url(#mkcut)"> … three wedges .w1 .w2 .w3 … </g>
    <g class="workers"></g>                   <!-- worker dots: built by splash.js -->
    <circle class="dot"/> <svg class="wm"> … wordmark as one path … </svg>
  </g></svg>
  <p class="cap">Loading the snapshot…</p>
  <div class="bg"></div>                      <!-- the overlay ground during the handoff, faded by splash.js -->
  <div class="flyers"></div>                  <!-- the flyers of the handoff: built by splash.js -->
</div>
```

```js
// app.js
const brand = document.querySelector('header .brand');   // the header logo (ui.md "Header logo")
root.addEventListener(SPLASH_EVENT, (e) => brand.classList.toggle('handoff', e.detail.phase === 'handoff'));
const splash = createSplash({ root, main, clock: realClock, reducedMotion: matchMedia(REDUCE), paint: createPainter(root, brand) });
splash.start();
refresh().then(() => { snap ? splash.snapshot() : splash.error(); });
```

- The markup is the static logo: the end frame and the reduced-motion picture. Its wedges, cut-out, dot and wordmark
  are the brand mark of `docs/brand` at P(u, v) = (152 + 2u, 86 + 2v) in the 640 × 360 stage; the wordmark is always
  the outlined path, never set in a font.
- CSS tokens: `--mark` and `--brand-amber` (light and dark), `--z-splash: 70` above the reviewing notice
  (`z-index: 60`).
- Loading state: `main[aria-busy="true"]` with the text "Loading the snapshot…", set by the controller on hand-over
  and cleared by `refresh()` when it renders data or the error notice; a CSS rule shows the text.
- Controller constants: `SPLASH_SHOW_MS = 120`, `SPLASH_FLIGHT_FROM_MS = 400`, `SPLASH_XFADE_MS = 200`,
  `SPLASH_OUTRO_MAX_MS = 1200`, `SPLASH_WAIT_MAX_MS = 3000`; P2 adds `SPLASH_LOOP_MS = 2600`, `SPLASH_MORPH_MS = 450`
  and `SPLASH_OUTRO_MS = 500`; the handoff `SPLASH_HANDOFF_MS = 600`, `SPLASH_FLIGHT_MS = 420`,
  `SPLASH_BG_FADE_MS = 280`, `SPLASH_POP_MS = 100` and `SPLASH_POP_SCALE = 1.3`.
- The header logo hides (`.brand.handoff`, opacity 0) only while the phase is `handoff`; `app.js` toggles it on the
  `fanin:splash` event, so done (also by a skip or the cap) shows it in the same tick.

## Controller

A state machine with an injected clock `{ now(), after(ms, fn), frame(fn) }` (`frame` is `requestAnimationFrame` on
the page) and a painter `paint(waitMs, outroMs)`:

```text
createSplash({ root, main, clock, reducedMotion, paint })
  .start()                           → "wait", paint(0, null) at once, then paint(now - start, null) every frame
  .snapshot()                        → "done" if now - start < SPLASH_SHOW_MS;
                                       "fade" if reducedMotion or now - start < SPLASH_FLIGHT_FROM_MS: no frame,
                                         the CSS cross-fade, "done" after SPLASH_XFADE_MS;
                                       else "settle": paint(waited, now - snapshot) every frame up to SPLASH_OUTRO_MS;
                                         the end frame stands one frame, then "handoff":
                                         paint(waited, SPLASH_OUTRO_MS, now - handoff) every frame up to
                                         SPLASH_HANDOFF_MS; the landed frame stands one frame, then "done"
  .error()                           → "done" at once
  .skip()                            → "done" in the same tick (click, tap, key)
  after(SPLASH_OUTRO_MAX_MS) in "settle" or "handoff"   → "done"
  after(SPLASH_WAIT_MAX_MS) in "wait"                     → "done", main[aria-busy] with the loading text
every phase: root.dataset.phase and a CustomEvent "fanin:splash" { phase }
```

The morph starts on the snapshot, wherever the wait loop stands; it is not a fixed timeline. Under reduced motion
no frame is painted. `done` is `display: none` and cancels the frames. A second call that would leave `done` does
nothing. `splashScene(waitMs, outroMs)` is the pure frame function behind the painter; `createPainter(root, brand)` builds the
wait-only shapes on its first frame and writes each frame into the stage; with a handoff time it draws
`handoffScene` ([Handoff](#handoff)). A snapshot error and the 3000 ms hand-over start no flight.

## Frames

Phase `wait` (until the snapshot; loops every 2.6 s):

| t (in the loop) | What moves |
|---|---|
| 0-0.12 s | nothing: the stage is transparent, so a fast snapshot shows no splash |
| 0.12-0.32 s | the stage fades in: labels QUEUE / SLOTS / GATE / MAIN in `--muted`, five queue rings, three slot bars (`--mark` at 0.65), the gate ring; the caption rises in |
| 0.1 / 0.25 / 0.4 / 1.0 / 1.2 s | a worker leaves its queue ring (the ring fades), runs to its slot bar (0.45 s), along it (0.35 s) and into main (0.3 s); it turns amber as it passes the gate |
| 1.35-1.9 s | the third worker holds at the gate ring, which glows amber |
| each arrival | the amber main dot grows by 1.8 units |
| 2.35-2.6 s | main empties and the queue rings come back for the next loop |

Phase `settle` (from the snapshot, `u` = ease-in-out-cubic over `SPLASH_MORPH_MS` 0.45 s):

| t after the snapshot | What moves |
|---|---|
| 0-0.45 s | each slot bar widens into its wedge: the bar's 4 points move onto the wedge's corners (the apex twice); the bars go from 0.65 to full opacity |
| 0-0.3 s | the cut-out around the apex opens to its radius (11.5 mark units) |
| 0-0.12 s | the stage comes to full opacity |
| 0-0.18 s | labels, rings and gate fade out; the caption fades (0.2 s) |
| 0-0.25 s | workers still on their way fly into the apex and pop |
| 0.13-0.45 s | the main dot springs (back easing) to the merge dot's radius (7.5 mark units) |
| 0.25-0.5 s | the wordmark fades in and rises 5 units into place |
| 0.5 s | the end frame: exactly the static logo; it stands one frame, then the handoff |

## Handoff

Phase `handoff` (variant C "Merge", `SPLASH_HANDOFF_MS` 600 ms, every flight `SPLASH_FLIGHT_MS` 420 ms on
`cubic-bezier(.2, 0, 0, 1)`):

| t in the handoff | What moves |
|---|---|
| 0-0.28 s | the overlay ground (`.bg`, the app's `--bg`) fades out; the stage and caption are hidden, the header shows through |
| 0 / 0.04 / 0.08 s | the wedges leave one by one, the top one on an arc 14 px up, the bottom one 14 px down, the middle one straight |
| 0.06 s | the wordmark leaves; on the phone, where the header shows no wordmark, it aims at the lockup place beside the mark and fades out over the first 60 % of its flight |
| 0.12 s | the merge dot leaves, the last part to land (0.54 s) |
| 0.5-0.6 s | the dot pops: its box scales to 1.3 and back about the dot's centre |
| 0.6 s | landed: the parts give way to whole clones of the header mark and wordmark; one frame later `done` shows the header logo |

`handoffScene(t, from, to)` is pure. `from` are the end frame boxes (`endFrameBoxes(artRect)`: the mark square
P(0, 0) to P(64, 64) and the wordmark's svg, in viewport pixels from the art's rect), `to` the header boxes
(`headerBoxes(markRect, wordRect)`: the header's `.bm` and `.bw` rects, or the lockup place beside the mark when the
wordmark has no box). It returns per part (`w1`, `w2`, `w3`, `dot`, `word`) the viewport box, the opacity and the CSS
transform, plus `bg`, the ground's opacity. At t = 0 every part's box is its end frame box, at `SPLASH_HANDOFF_MS`
exactly its header box with the transform `translate(0px, 0px) scale(1)`. A box keeps the target's aspect (the
wordmark's two boxes differ by 0.2 %), so x, y and width start on the end frame and all four land exactly.

The flyers are clones of the header's own svgs, one per part (each wedge with its own copy of the cut-out mask, its id
unique on the page), absolutely placed in the fixed overlay on their landing box (`transform-origin: 0 0`); each frame
writes only `transform` and `opacity` through the CSSOM (`element.style`, allowed by the CSP), and the transform maps the
landing box back onto the part's current box. The landed frame hides the parts and shows whole clones of the mark and,
where the header shows it, the wordmark, with the page ground (`--bg`) as their background: the overlay is its own
compositing layer, and an anti-aliased edge blended against transparency there differs by one colour step from the same
edge drawn on the header; on the opaque ground the landed frame equals the static header logo pixel for pixel. The
overlay ground no longer fades by CSS (the 220 ms end fade of P2 is gone); settle, the standing frames and the handoff
together take about 1140 ms on a 60 Hz display, under the 1200 ms cap, which still ends everything.

The geometry and easing are ported from the reference mockup. Labels sit in the stage and grow on a narrow screen
(`max-width: 600px`); the stage is `min(92vw, 560px)` wide, so on a phone the lockup stays horizontal. Under reduced
motion a `@media (prefers-reduced-motion: reduce)` rule drops every animation inside `#splash` (the fuse and the
cross-fade on `#splash` itself stay) and the controller paints no frame and skips settle and the handoff.

## As built

- Units are `vmin` for the caption; the stage scales with its width.
- `createSplash` also takes `main`, the element that gets `aria-busy` on the hand-over; `app.js` clears it in
  `refresh()` (data) and on a failed read.
- No shift needs three rules the app lacked: `nav a` has a transparent bottom border (the active link added 2 px to the
  header), `.live` has a `min-width` (its text changes width), and `main` has a `min-height` so the footer stays put
  while the first snapshot fills it.
- A snapshot error shows the first-load notice; the event stream still connects, so the header word is not `offline`.
- The frames are shot by `splash.test.js` into `render/splash-wait-{light,dark}.png`,
  `render/splash-end-{light,dark,phone}.png` and `render/splash-reduce-{light,dark}.png`; the handoff at 1440x900
  (`desktop`), 1194x834 (`ipad`) and 390x844 (`phone`), light and dark, into
  `render/splash-handoff-<view>-<scheme>-{end,0,150,300,450,600,rest}.png` and the header slot landed and at rest into
  `…-slot-landed.png` and `…-slot-rest.png`.

## Tests

No pixel baseline, no `waitForTimeout`, no wall clock. The splash is a state machine with a pure frame function;
the tests check states, frames and the end image.

1. **Controller unit test** (`node:test` beside the render tests in `scripts/render`, no browser; the served files
   still need no build): `createSplash` with a manual clock whose `frame` fires every 16 ms, one case per transition.
   `advance(119)` versus `advance(121)` bounds the fast path; `advance(SPLASH_OUTRO_MAX_MS)` with stalled frames
   proves the outro cap; `advance(SPLASH_WAIT_MAX_MS)` in wait hands over to `main[aria-busy]`; error and skip end
   in the same tick; every transition fires `fanin:splash`. The frames: wait paints at once and per frame, the
   snapshot starts the morph from the wait time it found, the end frame is at `SPLASH_OUTRO_MS`, reduced motion and
   `done` paint nothing. The scene: the end frame equals the brand mark of `docs/brand` (wedges, cut-out, dot,
   wordmark) after any wait time, the static markup in `index.html` is that same mark, and the wait loop repeats.
2. **Browser test** (`scripts/render/splash.test.js`, Playwright, like `phone.test.js`):
   - **Gated, not timed:** the stub daemon holds `/api/v1/snapshot` on a promise the test resolves itself. The test
     checks `#splash[data-phase=wait]`, resolves, then awaits `fanin:splash` with `phase: "done"` through
     `page.evaluate`: a signal, no polling.
   - **Clock:** `page.clock.pauseAt` before the page loads holds the controller timers and its frames
     (`requestAnimationFrame` is faked too); only the test's steps move them. The CSS timeline is held too (CDP
     `Animation.setPlaybackRate 0`), and each step sets every CSS animation to the page clock and renders a frame while
     one is in motion, so the fuse, the fades and any layout shift an animation causes follow the test's clock. On that
     clock a fast snapshot lands at `SPLASH_SHOW_MS` − 1 (no splash) and + 1 (fade), and the flyers start opaque.
   - **Asserts, not pixel baselines:** the end frame's mark attributes equal the static logo's, and the lockup in the
     end frame equals the reduced-motion static logo pixel for pixel, in light and dark; `done` comes within 1200 ms
     of settle; the wait frame at 1.5 s shows the labels, a worker
     under way, thin slot bars, no cut-out and no wordmark. CLS = 0 through `PerformanceObserver('layout-shift')`
     between snapshot and done; `main.getBoundingClientRect()` is the same before and after; under
     `reducedMotion: 'reduce'` no splash animation runs, no pipeline is drawn and the snapshot only cross-fades; a key in wait gives done in the same
     tick; a 502 stub gives done with the notice; every request goes to the stub origin; no
     `securitypolicyviolation` under the real CSP from `api.go`.
   - **Missing JS:** block `app.js`, take the fuse animation from `getAnimations()`, set `currentTime = 4000`, and
     `#splash` must be hidden.
   - **Images:** the wait and end frames in light, dark and the phone viewport for the reviewer's render check
     (`shoot.js`, `compare.txt`).
3. **Handoff (UI-R50).** The controller test adds the fast-path bounds (119/121 ms, 399/401 ms), the standing end
   frame and landed frame, the cap over a stalled handoff, skip and error in the handoff and the cross-fade, and
   settle plus handoff plus two frames each under `SPLASH_OUTRO_MAX_MS`; `handoffScene` at t = 0 equals the end frame
   boxes and at `SPLASH_HANDOFF_MS` the header boxes for the desktop and the phone geometry, every part's x and size
   moves one way, the ground and the phone wordmark fade one way, the wedges land 40 ms apart and the dot last with its
   pop. The browser test, at 1440x900, 1194x834 and 390x844 in light and dark on `#decisions` (its content fits
   `main`'s reserved height, so the footer stays put): CLS = 0 from load to done, the header's rect equal before and
   after, five part flyers while the whole clones wait, the header logo at opacity 0 (not `display: none`) during the
   flight, the landed frame equal to the static header logo pixel for pixel (a screenshot of the header slot), no
   policy violation; a snapshot at 250 ms cross-fades (one 200 ms `spFade`, no morph, no flyer, the header logo
   visible); reduced motion cross-fades only; a key during the handoff gives done with the header logo shown in the
   same tick. The fake clock moves in 4 ms steps until a one-frame state (end frame, landed frame) is reached, so the
   frame grid never decides the outcome.
4. **Scenario:** UI-R25 and UI-R50, a paragraph in [ui.md](ui.md); the test names cite the IDs.
