# Web splash

Status: implemented (UI-R25) in `internal/api/web` (`splash.js`, `index.html`, `style.css`, wiring in `app.js`). Owner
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

Then only the wordmark fades in. The last frame is exactly the static logo, the brand's geometry unchanged.
The splash is decorative: it shows no real queue, slot or hold data, so it never waits for data.

## Rules

| Rule | How it holds |
|---|---|
| Never delays the UI | The splash is a `position: fixed` overlay. The app renders below it into its final layout as soon as the snapshot is there; in settle the overlay is `pointer-events: none`, so a click already reaches the app. |
| Only until the first snapshot | Fast path: a snapshot within `SPLASH_SHOW_MS` (120 ms) shows no splash at all, so nothing flashes on a fast link. The outro after the data takes at most `SPLASH_OUTRO_MAX_MS` (1200 ms; P2 needs 800 ms plus the 220 ms fade); the controller ends it then even without `animationend`. |
| Never longer than needed | A hanging snapshot hands over after `SPLASH_WAIT_MAX_MS` (3000 ms) to a plain loading state, new with the splash: the controller sets `main[aria-busy]` and `main` shows "Loading the snapshot…" until the data or an error replaces it. A snapshot error ends the splash at once so the notice and `offline` are visible; an error is never hidden behind the brand. |
| Skippable | Any click, tap or key ends the splash in the same event tick (`data-phase="done"`). |
| Reduced motion | Under `prefers-reduced-motion: reduce` the splash is the static logo (the markup as served, which is also the end frame) with the dot and the caption: no frame is drawn, no animation, no outro; it disappears on the snapshot. |
| Light and dark | Tokens only: `--bg` as the overlay surface (the same as the app, so no colour jump), `--muted` for labels, rings and caption, `--mark` (Ink `#12141A` light, Mist `#ECEEF2` dark) and `--brand-amber` (`#E8930C` light, `#FFB020` dark). |
| No layout shift | The overlay is out of flow. Header, tab bar and `main` stand in place from the start; the app only fills `main`. CLS = 0. |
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
</div>
```

```js
// app.js
const splash = createSplash({ root, main, clock: realClock, reducedMotion: matchMedia(REDUCE), paint: createPainter(root) });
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
- Controller constants: `SPLASH_SHOW_MS = 120`, `SPLASH_OUTRO_MAX_MS = 1200`, `SPLASH_WAIT_MAX_MS = 3000`; P2 adds
  `SPLASH_LOOP_MS = 2600`, `SPLASH_MORPH_MS = 700`, `SPLASH_OUTRO_MS = 800` and `SPLASH_FADE_MS = 220`.

## Controller

A state machine with an injected clock `{ now(), after(ms, fn), frame(fn) }` (`frame` is `requestAnimationFrame` on
the page) and a painter `paint(waitMs, outroMs)`:

```text
createSplash({ root, main, clock, reducedMotion, paint })
  .start()                           → "wait", paint(0, null) at once, then paint(now - start, null) every frame
  .snapshot()                        → "done" if now - start < SPLASH_SHOW_MS or reducedMotion, else "settle":
                                       paint(waited, now - snapshot) every frame up to SPLASH_OUTRO_MS, then no frame
  .error()                           → "done" at once
  .skip()                            → "done" in the same tick (click, tap, key)
  after(SPLASH_OUTRO_MAX_MS) or animationend in "settle" → "done"
  after(SPLASH_WAIT_MAX_MS) in "wait"                     → "done", main[aria-busy] with the loading text
every phase: root.dataset.phase and a CustomEvent "fanin:splash" { phase }
```

The morph starts on the snapshot, wherever the wait loop stands; it is not a fixed timeline. Under reduced motion
no frame is painted. `done` is `display: none` and cancels the frames. A second call that would leave `done` does
nothing. `splashScene(waitMs, outroMs)` is the pure frame function behind the painter; `createPainter(root)` builds the
wait-only shapes on its first frame and writes each frame into the stage.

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

Phase `settle` (from the snapshot, `u` = ease-in-out-cubic over 0.7 s):

| t after the snapshot | What moves |
|---|---|
| 0-0.7 s | each slot bar widens into its wedge: the bar's 4 points move onto the wedge's corners (the apex twice); the bars go from 0.65 to full opacity |
| 0-0.5 s | the cut-out around the apex opens to its radius (11.5 mark units) |
| 0-0.3 s | labels, rings and gate fade out; the caption fades (0.2 s) |
| 0-0.4 s | workers still on their way fly into the apex and pop |
| 0.2-0.7 s | the main dot springs (back easing) to the merge dot's radius (7.5 mark units) |
| 0.4-0.8 s | the wordmark fades in and rises 5 units into place |
| 0.8 s | the end frame: exactly the static logo; no further frame |
| 0.8-1.02 s | the whole overlay fades out (`spFade .22s ease .8s`), then `done` |

The geometry and easing are ported from the reference mockup. Labels sit in the stage and grow on a narrow screen
(`max-width: 600px`); the stage is `min(92vw, 560px)` wide, so on a phone the lockup stays horizontal. Under reduced
motion a `@media (prefers-reduced-motion: reduce)` rule drops every `#splash` animation (the fuse stays) and the
controller paints no frame and skips settle.

## As built

- Units are `vmin` for the caption; the stage scales with its width.
- `createSplash` also takes `main`, the element that gets `aria-busy` on the hand-over; `app.js` clears it in
  `refresh()` (data) and on a failed read.
- No shift needs three rules the app lacked: `nav a` has a transparent bottom border (the active link added 2 px to the
  header), `.live` has a `min-width` (its text changes width), and `main` has a `min-height` so the footer stays put
  while the first snapshot fills it.
- A snapshot error shows the first-load notice; the event stream still connects, so the header word is not `offline`.
- The frames are shot by `splash.test.js` into `render/splash-wait-{light,dark}.png`,
  `render/splash-end-{light,dark,phone}.png` and `render/splash-reduce-{light,dark}.png`.

## Tests

No pixel baseline, no `waitForTimeout`, no wall clock. The splash is a state machine with a pure frame function;
the tests check states, frames and the end image.

1. **Controller unit test** (`node:test` beside the render tests in `scripts/render`, no browser; the served files
   still need no build): `createSplash` with a manual clock whose `frame` fires every 16 ms, one case per transition.
   `advance(119)` versus `advance(121)` bounds the fast path; `advance(SPLASH_OUTRO_MAX_MS)` proves the outro cap
   without `animationend`; `advance(SPLASH_WAIT_MAX_MS)` in wait hands over to `main[aria-busy]`; error and skip end
   in the same tick; every transition fires `fanin:splash`. The frames: wait paints at once and per frame, the
   snapshot starts the morph from the wait time it found, the last frame is at `SPLASH_OUTRO_MS`, reduced motion and
   `done` paint nothing. The scene: the end frame equals the brand mark of `docs/brand` (wedges, cut-out, dot,
   wordmark) after any wait time, the static markup in `index.html` is that same mark, the wait loop repeats, and
   `SPLASH_OUTRO_MS + SPLASH_FADE_MS` stays under `SPLASH_OUTRO_MAX_MS` with the CSS fade delay equal to the outro.
2. **Browser test** (`scripts/render/splash.test.js`, Playwright, like `phone.test.js`):
   - **Gated, not timed:** the stub daemon holds `/api/v1/snapshot` on a promise the test resolves itself. The test
     checks `#splash[data-phase=wait]`, resolves, then awaits `fanin:splash` with `phase: "done"` through
     `page.evaluate`: a signal, no polling.
   - **Clock:** `page.clock.install()` and `pauseAt` drive the controller timers and its frames (`requestAnimationFrame`
     is faked too); the overlay fade, which runs on the real timeline, is paused when settle begins, so only the
     test's clock moves the outro. `document.getAnimations().forEach(a => a.finish())` ends the caption animations.
   - **Asserts, not pixel baselines:** the end frame's mark attributes equal the static logo's, and the lockup in the
     end frame equals the reduced-motion static logo pixel for pixel, in light and dark; the overlay fade starts at
     800 ms and ends at 1020 ms, and `done` comes by 1200 ms; the wait frame at 1.5 s shows the labels, a worker
     under way, thin slot bars, no cut-out and no wordmark. CLS = 0 through `PerformanceObserver('layout-shift')`
     between snapshot and done; `main.getBoundingClientRect()` is the same before and after; under
     `reducedMotion: 'reduce'` no splash animation runs and no pipeline is drawn; a key in wait gives done in the same
     tick; a 502 stub gives done with the notice; every request goes to the stub origin; no
     `securitypolicyviolation` under the real CSP from `api.go`.
   - **Missing JS:** block `app.js`, take the fuse animation from `getAnimations()`, set `currentTime = 4000`, and
     `#splash` must be hidden.
   - **Images:** the wait and end frames in light, dark and the phone viewport for the reviewer's render check
     (`shoot.js`, `compare.txt`).
3. **Scenario:** UI-R25 and a paragraph in [ui.md](ui.md); the test names cite the ID.
