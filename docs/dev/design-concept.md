# Design concept

Status: binding for every change to the web UI (`internal/api/web`) and to a UI mockup under `docs/dev/mockups`.
Owner decision 2026-12-03: each UI project has one binding UX design concept; this is fanin's.
Reference: [`design-concept/index.html`](design-concept/index.html), one self-contained page with every token, every
shared component in all its states and three key screens, with a theme and a device toggle. Where this text and
the page disagree, this text wins and the page is wrong.

This concept consolidates what exists; it does not redesign. It was written from the UI rendered at 390, 820 and
1440 px in light and dark (fixture daemon, every view), from `style.css`, `live.css` and `verify.css`, and from the
documents below. Those stay valid for what they specify (data, routes, behaviour of one view); for look, wording
and interaction rules this concept is the first source and they are secondary.

| Secondary source | Holds |
|---|---|
| [spec/ui.md](spec/ui.md), [spec/web-splash.md](spec/web-splash.md), [spec/agent-ui.md](spec/agent-ui.md) | views, routes, data, per-view behaviour, tests |
| [scenarios/UI-web-ui-render.md](scenarios/UI-web-ui-render.md) | acceptance scenarios (UI-*, UI-R*) |
| [mockups/](mockups/) (v3, pipeline, queue, verify, splash); [ui-target](mockups/ui-target/concept.md); [ui-target-additions](mockups/ui-target-additions/concept.md) | approved designs of single views; the target of the whole UI (D38 to D47); its additions (D48 to D51), which win where the two differ |
| [reviews/ui-review-2026-11-28.md](reviews/ui-review-2026-11-28.md) | the review the current UI grew from, with owner decisions |
| [adr/0009](adr/0009-web-ui-without-a-build-step-es-modules.md), [adr/0008](adr/0008-web-ui-exposure-and-authentication.md) | no build step, ES modules; exposure and sign-in |
| [spec/tui.md](spec/tui.md) | the terminal client: its own colours and layout; it shares section 7 (words) with this concept |

Sections: [1 Principles](#1-principles) · [2 Layout](#2-layout-grid-and-breakpoints) · [3 Tokens](#3-tokens) ·
[4 Components](#4-components-and-patterns) · [5 Interaction](#5-interaction) · [6 Accessibility](#6-accessibility) ·
[7 Copy and tone](#7-copy-and-tone) · [8 Checklist](#8-checking-a-ui-change) · [9 Decisions](#9-decisions-in-this-concept) ·
[10 Follow-up items](#10-follow-up-items)

## Who it is for

One person, the owner, who supervises workers across several projects. Three jobs, in this order:

1. See what needs me and settle it in seconds, mostly on a phone.
2. See what is moving, what is stuck, why, and what it holds up.
3. Trust the numbers (stats, hosts, verify) enough to change how the system is run.

## 1. Principles

| # | Principle | Do | Don't |
|---|---|---|---|
| P1 | **What needs the owner comes first.** | Put the owner counter in the header and the first tab; open the phone on Now with Needs you on top. *Target (D38): the Inbox is the start page on every device.* | Show an owner item as one row among equals, or only inside a project. |
| P2 | **The daemon decides, the page draws.** | Take stage, attention, reason and counts from the API and print them. | Derive a state, a stage or a "stuck" rule in the browser, or reword an API reason. |
| P3 | **A state is a word and a colour; a colour has one meaning.** | Amber + "asks you"; red + "failed"; the same token for the same state in every view. | Signal by colour alone, or reuse amber for something that does not wait for the owner. |
| P4 | **Nothing moves unless the owner moved it.** | Keep focus, scroll, drafts and folds across a live update; give a detail its own column or lay it over the page. | Reflow the board for a detail, change a column's width when it gets its first task, shift a row when a number changes, steal focus on a refresh. |
| P5 | **Lists show, details act, and every action answers.** | One button per row that navigates; the action in the Now box; a result line after each command. | A Go or Lift in a list row; a second primary button; a press with no visible effect. One exception, for one view: a ranked Bottlenecks row acts through its suggestion block (D37). *Target (2026-12-27): the opened Actions bar of a parked row holds Release and "Drop…", as the bar of a Queue row holds its commands.* |
| P6 | **An unreadable answer is an error, never an empty view.** | Say what failed, keep the last data marked stale, offer Retry. | Draw "none" for a failed read, or keep actions armed on stale data. |

## 2. Layout grid and breakpoints

Three layouts, switched by width alone. The constants are `PHONE_MAX_W` (1099) and `SPLIT_MIN_W` (700).

| Layout | Width | Navigation | Start view | Detail |
|---|---|---|---|---|
| Phone | up to 699 px (works from 320) | tab bar at the bottom (Now, Projects, Queue, Stats), "⋯" menu in the header for the other views, up bar | Now | task page, sheets |
| Tablet | 700 to 1099 px | tab bar and "⋯" menu as on the phone, up bar | Now at 360 px, task page beside it | right column, sheets |
| Desktop | from 1100 px | links in the header, breadcrumbs in the page header | Pipeline | inspector column at the right (360 px; 400 px from 1200) |

- **Only these breakpoints.** 700 and 1100 for width, 480 for height (a short screen gets a 44 px header and tab bar).
  A view that must adapt in between uses fluid grids (`auto-fit`, `minmax`), not a breakpoint of its own.
- **Base unit 4 px.** Every gap, padding and size is a step of the space scale (section 3).
- **Page.** Header (sticky, top), notice line, `main`, tab bar (fixed, phone and tablet). `main` has a 16 px gutter plus
  the safe-area insets and one of four content widths: reading 56 rem (task, decisions, hosts, verify), review
  45 rem, form 40 rem, data 80 rem (stats); the pipeline alone uses the full width.
- **Grids.** Card grids are `repeat(auto-fit, minmax(…, 1fr))` with a 12 px gap; lists are one column with an 8 px gap;
  label and value pairs are `auto minmax(0, 1fr)`. Every flex or grid child that holds text can shrink (`min-width: 0`).
- **The page never scrolls sideways.** Only a wide table and a terminal scroll inside their own box; a control row
  (segmented control, chips) wraps instead. Owner rule 2026-12-16, binding for every UI project fanin builds: no page
  scrolls sideways unless the design says so (a filmstrip, a wide table marked as such). The e2e suite proves it
  (`scripts/render/overflow.lib.test.js`): at 360x800, 390x844 and 1194x834 every route asserts `scrollWidth <= clientWidth`
  and that no element reaches past the viewport or scrolls sideways inside itself. An element designed to scroll
  carries `data-hscroll="<reason>"` (or a `{selector, reason}` entry of the test's allowlist); an entry without a
  reason fails. The failure names the element and its width. A UI PR without the check at the phone viewport is
  flagged by the reviewer.
- **Every view and every object has its own URL** (`#task/<id>`, `#project/<name>`, `#queue?project=<p>`,
  `#verify/<p>`, `#stats/<measure>`), so a link from a notification or a chat lands on the same page as a click, and
  browser back works. Every page starts with the page header of section 4 (D24).
- **The pipeline is never zoomed and never reflows.** It is a flow board of four columns: the Queued rail (184 px),
  Running and Gate & merge (one fraction each of the rest) and the Done rail (152 px). No column collapses to a stub; an
  empty centre column says so in one line. The owner tasks of a lane are a Needs-you band above its columns. The page
  scrolls down under a sticky column head.
- **The inspector is a column, not an overlay.** From 1100 px the page is a grid: the board, then the inspector (360 px,
  400 px from 1200 px), sticky under the header with its own scroll. It is always there: empty it lists Needs you, Moving
  now and Merged today; selecting a card swaps its content only. So the board keeps its column widths whether a task is
  selected or not (owner choice of variant B, 2026-12-15).

## 3. Tokens

A rule names a token, never a literal colour, size, radius, shadow or layer. Tokens live in `style.css` in one
`:root` block per kind; a view's stylesheet adds none of its own. Light is the base; the dark set stands twice
(`prefers-color-scheme: dark` unless `data-theme="light"`, and `data-theme="dark"`) and both copies change together.

### Colour

| Token | Light | Dark | Use |
|---|---|---|---|
| `--bg` | `#fafafa` | `#14161a` | page; the text colour on a filled accent or state ground |
| `--card` | `#fff` | `#1d2026` | cards, rows, nodes, the tab bar |
| `--overlay` | `#fff` | `#272c35` | drawer, sheet, dialog, menu |
| `--fg` | `#1a1a1a` | `#e8e8e8` | text |
| `--muted` | `#666` | `#9aa0a6` | secondary text (at least 4.5:1 on every surface) |
| `--line` | `#d8d8d8` | `#333842` | separators and the outline of cards (decoration) |
| `--line-strong` | `#868b94` | `#7a8294` | the outline of a control: buttons, fields, options (3:1) |
| `--accent` | `#2557d6` | `#7aa2ff` | links, focus ring, primary button, the current place, selection |
| `--accent-bg` | `#f4f6fd` | `#1a2440` | the band tone: the context bar, an open card's head, an open section's head |
| `--ok` `--warn` `--bad` | `#15803d` `#b45309` `#b91c1c` | `#6fcf97` `#f0a04b` `#f08080` | status of a number or a connection, as text or a dot |
| `--scrim` | `rgba(10, 12, 16, .4)` | same | behind a modal sheet or dialog |
| `--term-bg` `--term-fg` | `#111318` `#e3e6eb` | same | terminal output, dark in both themes |
| `--mark` `--brand-amber` | `#12141a` `#e8930c` | `#eceef2` `#ffb020` | the splash and the logo only |

**Charts.** `--chart-1` to `--chart-3` are the ramp for series in a chart (models in the Stats cost trend), most
expensive first; `--kind-input`, `--kind-cache-write`, `--kind-cache-read` and `--kind-output` the four token kinds.
`--hatch` is the stripe laid over a bar or tile that shows a hypothetical figure (the API list-price equivalent): a
hypothetical number is hatched and dashed and carries the word "hypothetical", a real one is solid with "real spend",
so colour never carries the meaning alone (P3). *Replaced by the additions of 2026-12-27:
the stripe also marks "held up" in the stand bar and "no reading" in a trend, always with that word beside it.* Light `#2557d6 #6b8fe6 #a9bdf0`, dark `#7aa2ff #4f73c4 #2f4778`; kinds
light `#6d3fd6 #0b7285 #9aa7b8 #b4232a`, dark `#c2a6ff #6fd6e6 #5d6675 #ff8a8f`.

**Load scale** (approved 2026-12-27, not built). How much of a host's measure is in use:

| Token | Light | Dark | Use |
|---|---|---|---|
| `--load-1` | `#5f8ae0` | `#5a7cc4` | in use, below 80 % of the limit |
| `--load-2` | `#2f55b5` | `#8fb0ff` | from 80 % of the limit |
| `--load-3` | `#1b2238` | `#f0f3fb` | at or past the limit |
| `--load-track` | `#e4e7ee` | `#333a47` | the part not in use |
| `--load-line` | `#1a1a1a` | `#ffffff` | the limit mark; inside a `--load-3` bar it is a gap in `--card` |

One hue, stronger = more. Never amber, red or violet: a full host is no question to the owner, no failure and no
check. The value always stands next to the bar as text. Contrast to the track: 2.7 / 5.5 / 12.7 light,
2.8 / 5.3 / 10.3 dark.

**Task state.** Each state has a text colour `--s-<state>` and a tinted ground `--s-<state>-bg`; a pill uses both, a
state word on a card uses the text colour. All pairs reach 4.5:1.

| State token | Light text / ground | Dark text / ground | Words it carries |
|---|---|---|---|
| `queued` | `#5b6472` / `#eceef2` | `#aab2c0` / `#252a33` | queued; neutral notices; "never verified" |
| `blocked` | `#6b5b45` / `#f1ece4` | `#d2b994` / `#2e2820` | blocked |
| `running` | `#1d5fd1` / `#e3ecfd` | `#8db4ff` / `#1a2a4a` | running; the current stage |
| `gating` | `#6d3fd6` / `#efe8fd` | `#c2a6ff` / `#2a2045` | gating, review open; a broken verify skill |
| `ready` | `#12733f` / `#def5e6` | `#6fdc9b` / `#143222` | ready for go; verify passed; success notice |
| `owner` | `#9a5a00` / `#fff1d6` | `#ffc565` / `#3a2a0c` | asks you, needs you; the owner counter; warning notice |
| `paused` | `#a8460c` / `#fde8dc` | `#ffab78` / `#3b2213` | paused, conflict |
| `failed` | `#b4232a` / `#fde3e3` | `#ff8a8f` / `#3d1a1d` | failed, CI red, gate red; holds; error notice; verify failed |
| `merging` | `#0b7285` / `#dcf3f6` | `#6fd6e6` / `#123238` | merging; the merge lock |
| `done` | `#4f6b5a` / `#e8efe9` | `#9fc0aa` / `#1d2a22` | done, canceled, backlog; passed stages |

Amber (`owner`) means "waits for you" and nothing else. A task that is stuck while a worker or the daemon handles it
("being fixed") uses `--warn` as a border or text, never the owner ground.
*Target (D44): "fanin is handling it" is neutral, `--auto` `#4a5568` on `--auto-bg` `#eceef2` (dark `#b4bcc9` on
`#262b34`); `--muted` becomes `#5f636b` (dark `#a3a9b1`); `--ok-fg` `#12733f` (dark `#6fdc9b`) is the text of a green pill.*

**Project palette.** `--pal-blue, -amber, -violet, -teal, -rose, -green, -orange, -cyan`, derived by hash with an
optional `color` override (owner decision 2026-11-28). It marks a project as a 4 px rule, a dot or a bar, always
beside the name, and is never a text colour or a state.

### Type

- **Family.** `system-ui, sans-serif` (`--font`); `ui-monospace, SFMono-Regular, Menlo, Consolas, monospace` (`--mono`)
  for task ids, SHAs, branches and logs only. No web font: the UI is embedded in the binary and needs no network.
- **Scale.** Desktop in px; at 1099 px and below in rem, so the system font size applies.

| Token | Desktop | Phone and tablet | Use |
|---|---|---|---|
| `--fs-meta` | 12 px | 0.8125 rem (13) | pills, chips, node text, captions, eyebrows |
| `--fs-sec` | 13 px | 0.875 rem (14) | secondary lines, table cells, button labels |
| `--fs-body` | 15 px | 1 rem (16) | body, section headings (700) |
| `--fs-title` | 18 px | 1.25 rem (20) | view and card titles |
| `--fs-display` | 24 px | 1.5 rem (24) | the page title (`h1`) of the target and the value of a KPI on the detail pages of Stats; the numbers on Inbox and Report use `--fs-title`. Not in the code yet: the first build task that draws a target page adds the token |

- **Weights** 400, 600 and 700. **Line height** 1.45; titles 1.3; display 1.15.
- **Eyebrow** (column heads, box labels such as "Now"): meta size, 700, upper case, 0.07 em tracking, muted.
- A form field is `max(16px, 1rem)` so iOS does not zoom. Numbers that change in place use `tabular-nums`.

### Space, radius, elevation, layers, motion, targets

| Kind | Tokens |
|---|---|
| Space | `--sp-1` 4, `--sp-2` 8, `--sp-3` 12, `--sp-4` 16, `--sp-5` 24, `--sp-6` 32 px |
| Radius | `--r-1` 6 px (controls, chips), `--r-2` 10 px (cards, rows, nodes, tiles), `--r-3` 12 px (overlays, the pipeline frame), `--r-pill` (pills, badges, meters) |
| Elevation | 0: border only (page, cards). 1: `--shadow-1` (a side panel that pushes content, the live view). 2: `--shadow-2` on `--overlay` (drawer, sheet, dialog, menu). A card never has a shadow. |
| Layers | `--z-sticky` 10, `--z-header` 30, `--z-tabbar` 35, `--z-overlay` 40, `--z-menu` 45, `--z-sheet` 50, `--z-skip` 60, `--z-splash` 70 |
| Motion | `--dur-1` 120 ms (colour, border), `--dur-2` 200 ms (position, chevron), `--ease`; nothing loops except a loading skeleton and the header mark while reconnecting (its wedges pulse in turn; under reduced motion they stand dimmed) |
| Targets | `--target` 44 px, `--target-main` 52 px, `--target-gap` 8 px, `--target-fine` 32 px (mouse); in the anchored accordion `--target-card` 64 px, `--target-sec` 48 px, `--target-row` 58 px |

### Platform variables

fanin lives in no host UI; it is its own page and an installable web app. What it takes from the platform:

- `prefers-color-scheme` (theme "system"), `prefers-reduced-motion`, `(pointer: coarse)` and `(hover: none)`;
- `env(safe-area-inset-*)` on the header, `main`, the tab bar and every sheet; `100dvh` for full-height areas;
- `<meta name="theme-color">` per scheme, equal to `--bg`;
- `color-scheme` on the root, so native controls and scrollbars follow the theme.

## 4. Components and patterns

A view is built from these. A new component needs a reason the existing ones cannot serve, and it is added here and
to the reference page in the same PR. Every interactive component has the states default, hover, focus-visible,
active and disabled; the table names what is specific.

| Component | What it is | States and rules |
|---|---|---|
| **Button** | default, `primary` (filled accent), `danger` (bad text), `quiet` (link-like), `icon` (44 px, with `aria-label`); `main` is the 52 px size | Hover: accent border. Active: page ground. Disabled: 50 %, with the reason in text beside it. Busy: `aria-busy`, label "Sending…", same width. One primary per surface. Labels are centred. |
| **Confirm button** | a button that sends on the second press | Armed: filled, "Confirm go · 3 s", counts down 4 s, then disarms. One armed at a time; a refresh never sends. For Go, Lift hold and Resume project only; Cancel task and every destructive answer use the confirm block (D23). *Target (D41): gone; the sheet takes its place.* |
| **Confirm block** | the second step of a destructive choice | Takes the place of the send button inside the card: the consequence in words ("The branch and the open pull request are closed; 3 tasks that wait for it stay queued without it."), the safe button first ("Keep the task"), the acting one last in `danger` ("Yes, cancel it"). Only that one sends; the safe button and Escape close the block and return focus to the option. Never a dialog, never armed by time. |
| **Answer options** | the answers to a question | Default, recommended (accent border and the word, preselected), picked (2 px ring), destructive picked (red outline), sending (all disabled), refused (message in place). Select, then send, on every device: the options are radios, a click, tap or digit only selects, and one send button under the options names the choice ("Send: <choice>", "Resume: start run 3 of 3"); Enter sends. A picked destructive option (`options[].destructive`) turns the button into "<action>…", unfilled, which opens the confirm block (D23). |
| **Pill** | a task state | Lower-case word on its tinted ground. Only for a state of the daemon's state table; never a button. |
| **Chip** | a neutral fact (host, kind, PR, slots) | Outlined. `warn`: a limit is reached. `bad`: hold, stale. `lock`: merge lock. A PR chip is a link and stays out of the row's click: "#n" opens the task of the PR in fanin, a separate "↗" chip the PR on the forge (D25). *Replaced by D49: "#n ↗" opens the pull request, the task link stands beside it.* |
| **Badge** | a count | Accent; `owner` for the Needs you counter. Absent at zero. Its text is in the accessible name of its link. |
| **State chart** | a TLA+ state graph (Formal run view) | Inline SVG in a bordered scroll box: a state is a `--card` box with `--line` stroke and its label, a step an arrow in `--muted` with its label; at most 40 states, a cut graph says "Truncated: showing the first 40 of N states" below. The staleness of a property is a chip (`stale` on the failed tint, else `current`), not a new badge; the `formal` chip on a lane head is a plain chip link. |
| **Card** | one thing with a border | Default, `warn`, `bad`, `sel`. No nested cards: a box inside a card is a Now box or a table. |
| **Row** | one item of a list | Project marker and title, then the state as a coloured word and the reason. At most one button, at the right, that navigates and says where (Answer, Review, Open). Hover (if it is a link), `sel`. Exception: a ranked row of the Bottlenecks view holds a suggestion block, which sends commands (D37). |
| **Pipeline node** | a task card on the board | Default, hover, focus, `sel` (accent outline), `owner` (amber ring), `failed` (red ring), `watch` (warn border). The title wraps to three lines, never cut; the pill is the state word (a gating card's is the gate phase word), the sub line the short reason. A count badge says how many tasks it blocks. No button on it. *Target (D38): gone; Work draws rows.* |
| **Rail card** | the Queued or Done counter of a lane | The count in title size, the next (Queued) or newest (Done) task title on up to four lines, the reason line, and one drill-down link ("Open in Queue →", "Merged →"). *Target (D38): gone with the pipeline.* |
| **Lane band** | the owner tasks of a lane | Amber border on the owner ground, the heading "Needs you" with the count, the owner cards side by side above the lane's columns, a PR that waits for the go included (D28). *Target (D39): gone; what waits for the owner is in the Inbox.* |
| **Header nav, tab bar** | where can I go | Current: `aria-current="page"` plus underline (nav) or accent and bar (tab). A tab is an icon (inline SVG) and a one-line label. Tabs today: Now, Projects, Queue, Hosts. *Target (D38): Inbox, Work, Report and, with the assistant, Ask, as tabs and as the desktop nav; the gear opens System; no "⋯" menu.* |
| **Page header** | where am I, what is this | One per view, the same everywhere: the title (`h1`, `--fs-title`; *target D44: `--fs-display`*), its state pill when it has one, the actions at the right, one meta line under it. From 1100 px breadcrumbs sit above the title, by structure and not by history (`Projects / quill / quill-cdn-1`): a `nav` with an `ol`, "/" separators in `--muted`, the last item `aria-current="page"`; a top-level view has none. At 1099 px and below the up bar replaces them. There is no "← Back" link (D24). *Target (D45): no breadcrumbs; one up link above the title on every viewport.* |
| **Up bar** | the parent on phone and tablet | Sticky under the app header, 44 px: "‹ <parent>" as a link to the structural parent, the current title cut to one line, the state pill. Until it is built, the context bar of the anchored accordion is the bar the task page's sections scroll under. A top-level view (a tab) has none. *Target (D45): not built; the up link takes its place.* |
| **Link** | a way to another page | Inside fanin a project name opens the project page, a task id the task page and "#n" of a PR the task that owns it, everywhere the name or id is drawn. A link that leaves fanin (repository, PR, branch, commit on the forge) carries "↗", opens a new tab (`rel="noopener"`) and its accessible name ends with "(GitHub, new tab)". One target per click (D25). *Replaced by D49: "#n ↗" opens the pull request, the task link stands beside it.* |
| **Link button** | open a typed link the daemon serves (mockup, result, pull request, file) | `<a class="btn">` "<label> ↗" that opens a new tab (`rel="noopener"`); its accessible name is "<label> (opens in a new tab)". The row wraps; 44 px high at 1099 px and below. On a question of kind mockup the first mockup is primary with "Look at it first." beside it until pressed once, then a normal button with "opened"; the options are never blocked. A list without links draws nothing (D46). |
| **Live indicator** | the state of the event stream | Dot and words: "live · updated 4 s ago", "reconnecting…", "offline · last data 10:42". |
| **Notice** | one line under the header | Tones info, ok, warn, bad on the tinted state grounds. Starts with a word (Loading, Sent, Stale, Not sent), then cause and next step, then at most one button. Success leaves after 4 s; warn and bad stay. |
| **Update notice** | the Notice of a page older than the daemon (ui.md "Update banner") | "**Update** A new version is available", then two buttons, the one exception to the Notice's one: **Reload**, then **Dismiss** (44 px, 8 px apart), since a page that never reloads by itself needs a way to put the notice aside. Never leaves by itself; Dismiss holds until the build changes again. Focus on a button of a notice that hides moves to `main`. The text wraps beside the buttons when narrow. |
| **Inspector** | detail beside the board (desktop) | A `<dialog>` that is a column of the page grid, always open on the pipeline; empty it lists Needs you, Moving now and Merged today, selected it shows the task (head: id, close, title, chips; stage bar; Now box). Selecting swaps its content only; it never covers or resizes the board. *Target (D38): gone; a task link opens the task page.* |
| **Sheet** | detail or confirmation on phone and tablet | Modal over `--scrim`, from the bottom, safe-area padding, actions in a row of 52 px buttons. *Target (D41): also the one confirmation of an irreversible act on every device, centred from 1100 px.* |
| **Dialog** | a bulk confirmation on the desktop (Cancel all) | Modal `<dialog>`, at most 28 rem wide, the safe choice first, the acting button last and primary. |
| **Menu** | "More actions", the project "⋯", the header "⋯" | One pattern: a button with `aria-expanded`, a list on `--overlay` with `--shadow-2`, 44 px items, the dangerous one last after a rule. |
| **Form field** | label above, control, hint below | Default, hover, focus, filled, disabled, invalid (`aria-invalid`, the message replaces the hint and is tied by `aria-describedby`). A refusal keeps every input. |
| **Segmented control** | a small set of exclusive filters | `aria-pressed`; the pressed one changes border and colour, not weight. Never scrolls sideways: it wraps to a further row so every option stays visible (D29), or, where wrapping would take more than two rows on a phone, it turns into a select or a fixed row of the most used options plus "More", which opens a sheet with all of them (the Stats range, D33). |
| **Multiselect button** | a set chosen from a list that can grow (the Stats projects) | One button on every device that names the choice ("All projects", the one name, "2 projects" with colour dots and a count badge), `aria-haspopup="dialog"` and `aria-expanded`; it opens a checklist (a popover from 700 px, a sheet below) of 44 px rows: All first, then each item with a checkbox and its figure. A tick applies at once and keeps the focus; the last ticked item cannot be cleared; All resets. Done and Escape close it and return focus to the button. It never grows with the number of items (D34). |
| **Date range picker** | a free range of whole days | The presets beside a two-month calendar (one month in the sheet below 700 px) and typed From and To fields; weeks start on Monday, days without data and after today are disabled, the chosen days are filled in the accent, the days between tinted; the primary button names the range ("Show 3 Nov – 20 Nov 2026"). Calendar ranges are days of the browser's zone, the end day inclusive. |
| **Meter, slots, progress** | a share of a whole | Always with its number or words beside it. Empty, partial, full, over (warn plus the word). *Target: the workers of a project or host are worker boxes, the load of a host is a load bar (below).* |
| **Stage bar** | where a task is in its life | Past (ticked), current, current waiting for you, failed, skipped, ahead. Six in a row; three per row where it is narrow. |
| **Gate conditions** | the four things a PR needs to merge (gate phase, [mockup](mockups/gate-phase.html)) | A four-step bar (a stage bar: past, current, failed, ahead) over a facts list whose value starts with its state as a word (`ok`, `run`, `bad`, `wait`); check names wrap (`overflow-wrap: anywhere`). The words come from the daemon; the page maps a phase to a colour only. Amber stays for undriven and the owner's go. |
| **Time split** | where a gating task's time went | One 14 px bar of buckets (worker fixes, CI and catching up, review, other waits) with the minutes in a legend beside it; inside a disclosure on the task page. |
| **Now box** | what the task's state means and what to do | Eyebrow "Now", the daemon's reason as a sentence, facts, then the actions. The one place for owner actions on a task. |
| **Disclosure** | a fold | Marker, label and count ("Reviewed (14)"). Its open state survives a live update. |
| **Anchored accordion** | cards or sections that open in place and can hold more than five rows or a screen (`disclosure.js`) | Phone and tablet (up to 1099 px): one open item per level, two levels at most (card, then section, then rows). Nothing is open at first; a closed item keeps its one summary line with the counts in fixed places. The head is a button inside an `h2` (card) or `h3` (section) with `aria-expanded` and `aria-controls`; the open card has the accent frame and its head the band tone (`--accent-bg`), the open card's head reads "Collapse" and the card ends with "Collapse <name>". Closed and "changed since you looked": the accent dot (`aria-hidden`) and the words ("Changed: 2 running · 6 queued"), cleared on open (never amber, P3). After Back, Collapse or Escape: the "you were here" ring (inset accent) on the head until the next tap. From 1100 px one open per level still holds, without the context bar. Section 5 has the rule. |
| **Context bar** | where am I inside an open item (phone and tablet) | Sticky under the app header (`--z-sticky`; top of its column in the tablet split), on the band tone: "‹ <parent>" (closes the item the way Back does), the item's name with its colour rule, the position line "<name> · <section>" as a polite live region, and from four sections the sections as chips (44 px, 8 px apart, wrapping, never a sideways scroller) with `aria-current="true"` on the current one. A `nav` labelled "Where you are". Only while an item is open. |
| **KPI card, stat line** | a number with its target | Value, target, status as a dot and a word (on target, target missed, worse than before, too little data); loading skeleton; read error with Retry. |
| **Table** | rows of numbers | Header in meta size, numbers right-aligned and tabular. Below 700 px it becomes a list: no header row, each cell labelled with its column name; only a table marked as wide by design scrolls inside its own box. |
| **Empty state** | nothing to show | One muted line in a section; a dashed box for a whole view. Cause and next step (section 7). |
| **Skeleton** | a first read is running | In the shape of what comes; `aria-busy`; no shimmer under reduced motion. Never used for a refresh: old data stays. |
| **Terminal** | captured output | `--term-bg` and `--term-fg` in both themes, mono, wraps by default. |
| **Time** | a moment or a span | `<time>` with relative text and the absolute time as title, and visible where it matters (section 7). |
| **Project marker** | which project | 4 px rule in the project colour, then the name in 700. |
| **Drag grip** | the handle that moves a row of an ordered list (the Queue view) | `⠿` in muted text, `cursor: grab`, `touch-action: none`, 44 px on a coarse pointer, `aria-hidden` (the keys and the row's action bar are the accessible way to move). Touch drags only from the grip, so the rest of the row scrolls; a mouse also from the row's plain parts. Rows that cannot move have none. |
| **Drag ghost and effect pill** | the dragged row under the pointer | A copy of the row on `--overlay` with `--shadow-2`, `pointer-events: none`, `aria-hidden`; the row's own place is left empty and the other rows slide apart to open a gap where it would land, their numbers updating live. A pill above the ghost (below it near the screen top) states the effect in words: "#6 → #2 · normal → high · passes 4". Refused: red border and pill with the reason ("✕ running and gated tasks stay on top"); the drop slides the ghost back and the row shows the reason as a result line. |
| **Lane bands** | the lanes of an ordered list while dragging | Each row of a lane gets a 3 px inner left edge in the lane colour (fix lane `--bad`, high `--warn`, normal `--line`); the first row of a lane carries the lane name as a small outlined label on its top border; the lane the drop would join is tinted. Shown only while a drag is live, only in the dragged list. |
| **Confirmation card** | a pending go or cancel that waits for the owner's approval (ui.md "Pending confirmations", UI-R42, UI-T1) | Card on the owner ground with the amber border: eyebrow "Approval" beside the countdown pill ("expires in m:ss", amber, red below 2 minutes, "expired"), the question as title ("Cancel c1 and the 4 tasks that wait for it?", "Merge p #12?"), a two-column list on `--card` with Action, Task, Effect and, when known, Asked by, then Approve and Deny. Approve is the filled primary button also for a cancel, as the approved [mockup](mockups/ui-target/index.html) draws it: the one exception to "a dangerous action is never the primary button" (section 5). 44 px, 52 px on a coarse pointer; keys 1 and 2 in the review. Expired: both disabled. Busy: both disabled, "Sending…". Refused (409, expired, answered): the API's message as a bad notice "Not done: …". Gone from the next snapshot once answered or expired. At the top of the task page and the drawer, and as a Needs-you review item; never its own list. In the Bottlenecks view also in the row whose suggestion asked for the go, in place of the suggestions (D37). |
| **Unlock dialog** | asks once for the confirm token when Approve or Deny gets a 401 (ADR-0024) | Modal `<dialog>` on `--overlay`, at most 28 rem wide, title "Unlock approvals", the note "Approve and Deny need the confirm token (…). fanind keeps an approval cookie in this browser for 8 hours; the page does not store the token.", a password field "Confirm token" (44 px), then Cancel and Unlock (the acting button last). Busy: Unlock disabled; the field is cleared when it sends. Refused: the API's message in place under the field (`role="alert"`), focus back in the field. Unlocked: the dialog closes and the approval is sent again. |
| **Inline confirm bar** | a confirmation that belongs to one row | Directly under the row, dashed top rule: one sentence that names count, scope and effect ("Move c1 and the 5 tasks chained to it (6 in all) to pick #4?"), the acting button that repeats the count ("Move 6 tasks"), then Cancel. Never a dialog over the list; Cancel returns focus to the row's Actions button. Used for a queue move of 6 or more tasks, for expedite (with its required reason) and for the queue commands (ui.md "Queue commands", UI-R58): the same bar with command toggle buttons (`aria-pressed`), a select per command, one sentence naming what changes and Apply; it sends nothing before Apply and has no Undo. |
| **Suggestion block** | what the owner can do about a ranked Bottlenecks row ([mockup](mockups/bottlenecks/README.md)); in no other list (D37) | One to three suggestions from the daemon, the first with the outlined word "Recommended", the rest behind "2 other suggestions". Each has a title, the pairs Change (old → new), Effect (with the number it comes from, or "Unknown" and why) and Risk, and one default button that ends with "…" and sends nothing. It opens the **preview** in place of the suggestions, never a dialog: the same three pairs, what happens right after, how to undo it, the `fanin` command that does the same, then the one filled button, named after the effect ("Set to 3"), and Cancel. A task shows its full text first, a question its answer options, a go the confirmation card. States: offer, preview, busy, applied and watching (with Undo where the API has one), undone, result ("It helped", "No clear change"), left as it is, refused (the API's message in place, nothing changed), not confirmed, changed meanwhile, no suggestion (with the reason). Focus moves to the title of what a press opened. Offline: every button that acts is disabled. |
| **Path picker** | a field that takes repo paths (ui.md "New task", UI-R60) | A text combobox with an **Add** button beside it; under it a listbox of the typed directory read from the daemon, folders first with "folder · n files", files "file", monospace paths that wrap, rows 44 px, the active row on `--accent-bg`. ↑↓ and Enter, a folder opens in the field, a file becomes a chip; Esc closes. The picked paths are removable chips under the field. No tree (a remote project): the field stays free text with the daemon's reason as its hint. |
| **Live check panel** | the daemon's verdict on a form while it is typed (ui.md "New task", UI-R60) | A bordered panel headed in small caps ("Intake check", "· checking…" while a newer check runs): ✓ in `--ok` with one sentence when accepted, each finding as ⚠ in `--warn` (✕ in `--bad` when it refuses) with its code and message, a refusal at the field it names. It sits under the field it checks on a phone and as a sticky column beside the form from 1100 px. The submit stays disabled until the panel accepts, or the owner ticks the one confirm checkbox that names the count of warnings; the button then repeats it ("Queue with 2 warnings"). The panel is rebuilt on each paint, so the settled verdict is spoken once through a polite status region outside the view. |

*Components of the target (D38 to D47, approved 2026-12-22, not built; drawn in the
[mockup](mockups/ui-target/index.html)):* the **Inbox item** (a card with a 4 px amber left edge, red when expired:
kind pill, countdown pill, project, cost line, title; open it shows the reason line "Why it is yours", the facts and
the actions); the **glance numbers** (four equal cells in one row down to 320 px, each a link); the **link button**
("<label> ↗", new tab); the **up link** ("‹ <parent>", 44 px, above the title); the **board row** of Work (a project
head and four cells; stacked below 1100 px); the **pill of the actor** ("waits for you" amber, "fanin handles it"
neutral, "worker is on it" in the running colour). The Pipeline node, Rail card, Lane band, Inspector, Confirm
button, Confirm block and Up bar are not part of the target. *The board row is replaced by the project card of the
[additions](spec/ui.md#additions-to-the-target-approved-2026-12-27-not-built).*

**Components of the additions** (D48 to D51, approved 2026-12-27, not built; drawn in their
[mockup](mockups/ui-target-additions/index.html)):

- **Host state mark.** Shape and word, colour third: green ring "Has room", filled ink square "Full: memory" (always
  with the measure), red cross "No answer", dotted ring "Only watched".
- **Load bar.** Processor, memory, disk. Full width = 100 % of the measure; the mark = the limit past which no new
  work starts.
- **Worker boxes.** Workers are countable boxes, one per place, never a bar. A bar reads as "how busy the machine is".
- **Stand bar.** Where the open tasks of a project stand: working, checking, waits for you, held up (hatched), each
  with its count, also at 0.
- **Day bars.** Merges per day; today is outlined because the day is not over.
- **Trend.** Processor, memory, workers over 12 hours, one time axis, limit line, gaps hatched and named "no
  reading", readable by touch, pointer and arrow keys, and as a table. Reading it moves nothing on the page.
- **Order that holds (D48).** A list sorted by state keeps its order while it is open. A row that changes says so in
  place and "Sort again" appears. Default order and filter are written above the list.

## 5. Interaction

- **Targets.** 44 px on a coarse pointer and at 1099 px and below; 52 px for the main action; 8 px between two
  targets. With a mouse a control is at least 32 px high and never under 24 px.
- **Keyboard.** Everything works without a mouse. Tab order is reading order (header, notice, content by lane and
  column, tab bar). "Skip to content" is the first stop. Single-key shortcuts exist only in the review pass (`j` `k`
  `1`-`9` `g` `l` `o` `Esc`) and are shown as `kbd` hints, hidden on touch. *Replaced by D51: "/" and Ctrl/⌘ K
  open the search on every page, "j" and "k" are next and previous.* Escape closes the top overlay.
- **Focus.** One ring for everything: `2px solid var(--accent)`, offset 2 px, on `:focus-visible` only. Opening an
  overlay or a routed page moves focus to its title; closing returns it to the control that opened it, or to `main`
  when that is gone. Focus never lands on something hidden.
- **Anchored accordion (phone and tablet).** Applies to every card, section or fold that opens in place and can hold
  more than five rows or a screen: Projects cards and the task page sections now; Now sections, Queue chains, Hosts
  cards and Stats groups follow. Nothing is open by default on Projects; the task page's owner card or Now card is
  never folded and its sections start closed; a link that names an item (a chip, a deep link
  `#projects?open=<p>&section=<s>` or `#task/<id>?section=<s>`) (*target, D50: `#task/<id>/checks` and its siblings*) opens that one, and one that names an unknown item
  opens nothing. One open per level: opening another closes the first; a card opens on its first list with entries
  (Running, else In gate, else Waiting). After open the head scrolls to the top under the context bar when it lies
  outside the top 40 % of the view, and focus stays on it. Back, Collapse and Escape (which closes the innermost
  item) give back the scroll saved when the first item opened and focus the head with the ring; a second tap on the
  head closes in place. Opening a level-1 item adds one history entry, any switch replaces it, so browser back closes
  the open item first and a second back leaves the view. Open item, section, scroll and focus live in the page session
  and survive every live re-render (P4); an open item that vanishes from the snapshot closes and focus goes to `main`.
  Under reduced motion the scroll jumps and the chevron turns without a transition. Targets: card heads 64 px
  (`--target-card`), section heads 48 px (`--target-sec`), rows 58 px (`--target-row`), chips 44 px, 8 px apart.
- **No hover-only action or information.** Hover may add emphasis. Whatever a `title` says is also reachable by touch
  and keyboard: visible text, or the detail one tap away. A `title` holds only the longer form of what is visible
  (the absolute time of "3 h", a full id).
- **No layout shift.** A live update changes text and numbers in place. Reserve the space of what may appear (a
  badge, a countdown label, a busy label); selection changes colour, not weight or size; an overlay lies over the
  page. The one render shell keeps focus, caret, scroll and drafts.
- **Confirm and undo.**

| Kind of action | Rule | Examples |
|---|---|---|
| Navigates or shows | no confirmation | Open, Review, Live, a filter |
| Reversible by one more press | no confirmation, a result line | Later, a fold, the theme |
| One item, cannot be taken back | Confirm button (armed for 4 s) with the effect in its label | Go, Lift hold, Resume project |
| One item, destructive, with a consequence to read | Confirm block in place of the send button (D23) | Cancel task, any answer option marked `destructive` |
| Many items at once | Dialog (desktop) or sheet (phone) that names count and scope | a batch over several tasks or projects |
| Could be undone by the API | prefer Undo in the result line over a confirmation | moving a task in the queue |
| Many items of one row, undoable | inline confirm bar on that row, then Undo | a queue move that takes a chain of 6 or more tasks along |
| One task, a deliberate queue change from the Queue… bar | inline confirm bar naming what changes, no Undo (the owner asked for a confirmation; a select is easy to set wrong) | priority, move or lane of one task |
| A suggestion in a ranked Bottlenecks row (D37) | the preview with change, effect and risk, then one confirm named after the effect; Undo as well where the API can undo | a project limit has preview, confirm and Undo; so have a priority and a lane move |

  A dangerous action is never the primary button, sits last or in its own block under a rule, and never in a list row. The one exception is Approve on the confirmation card (section 4). *Target
  (2026-12-27): "Drop…" stands in the opened Actions bar of a parked row and only opens its sheet.*
  The Bottlenecks rows offer no cancel and nothing that loosens a check; a go there still needs Approve (D37).
  *Target (D41): the Confirm button and the Confirm block go. One item that cannot be taken back gets one sheet that
  lists the consequences (merge, cancel, lift a hold, repair, pause a project); an act that one more press reverses
  happens at once with Undo in the result line (resume a project).*
- **Feedback for an action that takes time.** On press the button turns busy at once and its siblings are disabled.
  On success a notice says what was done, in the past tense, with the object ("Sent: answer 2 for quill-cdn-1").
  On refusal the API's message appears where the owner acted (at the field, in the Now box) or in the notice, the
  input is kept, and nothing is retried silently. A read that takes longer than a moment shows a skeleton (first
  read) or keeps the old data (refresh). A dropped connection shows the stale notice and turns the actions off, with
  the reason.
- **Drag.** Pointer events, one path for mouse, touch and pen. A drag starts after 4 px, so a press stays a click.
  While it lasts, repaints wait and the page scrolls near the top and bottom edge; Escape cancels. A target that is not
  allowed is shown before the drop (red ghost and reason), never discovered after it. Under reduced motion the rows
  jump and the ghost does not slide back. Every drag has a button or key equivalent.
- **Drafts survive.** Typed text is never lost to a live update, a dropped connection or a sign-in round trip.

### Navigation (binding)

Approved 2026-12-27, not built; until a build task ships a rule, the text it replaces describes the running code. What
each page shows is in [ui.md](spec/ui.md#additions-to-the-target-approved-2026-12-27-not-built).

1. **Every name is a link (D49, replaces D25).** The link goes to the thing it names. Inside fanin: accent,
   underlined, same tab. Outside: the same plus "↗", new tab, accessible name ending in "(GitHub, new tab)".
2. **Task and pull request are two links side by side.** The task name opens the task, "#n ↗" opens the pull request.
   *Change to D25, where "#n" opened the task.* Reason: a name leads to what it names, and the task link stands next
   to it.
3. **Exceptions.** No links in confirm sheets, inside buttons, or in the head of a card that folds. The opened card
   has them under "Connected".
4. **Rows.** The whole row opens its main object; links inside lie above it. Targets are 44 px on touch. Links inside
   a running sentence may be lower; use at most two there.
5. **Addresses (D50).** Every object, filter, order and search text is in the address, so reload, a shared link and a
   push open the same view.
6. **Back** restores scroll position, open card, filter and focus.
7. **Up link stays (D45), no path line.** Only when a page was opened from a list, "‹ list name, 2 of 13 ›" stands
   beside it: previous, next, back to the list. Previous and next do not fill the browser history.
8. **Jump to anything (D51).** Search button on every page, "/" or Ctrl/⌘ K. Finds tasks (also merged and parked),
   projects, hosts, milestones, pages and PR numbers. No match offers "Ask" and "Add a task". "j" and "k" are next
   and previous.
9. **Push** opens the item itself, unfolded and at the top. An item already decided says so and links to the log.
10. **Main navigation unchanged:** Inbox, Work, Report, Ask, System behind the gear. Work, Now has one line "Hosts"
    that opens System, Hosts.

| Object | Target | Address |
|---|---|---|
| Inbox item, question, approval | the item, unfolded | `#inbox/<item>` |
| Task | task page | `#task/<id>`, sections `/checks` `/activity` `/text` `/details` |
| Run, worker | run page (new) | `#task/<id>/run/<n>` |
| Project | project page | `#project/<name>` |
| Hold ("main is red") | hold page (new) | `#project/<name>/hold` |
| Milestone | milestone page (new) | `#project/<name>/milestone/<id>` |
| Concept | its parked tasks | `#work/parked/<concept>` |
| Host | Hosts with this host open | `#system/hosts/<host>` |
| List with filter | the filtered list | `#work/next?project=&q=`, `#work/parked?project=&kind=&q=`, `#report?range=`, `#report/log?by=`, `#system/hosts?state=&project=&sort=` |
| Pull request, commit, branch, CI run, review, spec file | GitHub ↗ | forge link |

## 6. Accessibility

- **Contrast.** Text 4.5:1 on its surface in both themes, large text (title, display) 3:1; the outline of a control
  and the focus ring 3:1; state is never colour alone. Text on a filled accent or state ground is `--bg`. The
  project palette is never text. Opacity is not used to mute text; `--muted` is.
- **Reduced motion.** With `prefers-reduced-motion: reduce` there is no transition, no shimmer and no splash animation;
  every state is reachable without motion.
- **Screen readers.** Landmarks `header`, `nav` (labelled), `main`, and a heading per view and per card.
  `aria-current="page"` on the current nav item. A node's name is its title, then state and id. Counts are in the
  name of their link ("Needs you, 2"). The error notice is `role="alert"`, the others `role="status"`. A busy
  region has `aria-busy`. Icons and decorative marks are `aria-hidden`; an icon-only button has an `aria-label`
  that says what it does. `document.title` is `(n) <View> · fanin`.
- **Text.** Page text is set as text, never as HTML. The page works at 200 % zoom and at 320 px without sideways scroll.
- **Gate.** axe-core runs on every fixture view at desktop and phone width with zero violations (`a11y.test.js`); a new
  view joins the fixture and that test.

## 7. Copy and tone

Plain, short, specific; written from the owner's side. The same rules hold for the CLI and the TUI words.

- **Language.** English. Sentence case everywhere: headings, buttons, labels ("Needs you", "Queue task"). State words
  in pills are lower case. No exclamation marks, no "please", no "successfully", no daemon jargon (`needs_owner`,
  `post_merge`, event type names).
- **Buttons** are a verb and its object, and say the effect when it matters: "Go · merge #112", "Lift hold · 18 tasks
  start". The result line repeats the verb in the past tense.
- **Errors** say what happened and what to do next, and name the thing: "The daemon refused the go: the gate verdict is
  older than the head. Open the task and check the gate." An API message is shown as it is.
- **Empty states** give the cause and the next step in one or two sentences ending with a full stop: "No decisions yet.
  A worker records one when it decides a question itself."
- **Numbers and times.** Relative: `just now`, `5 min`, `3 h`, `2 d`, with "ago" for a moment and without for a span;
  two units at most (`1 h 30 min`), days from 48 h. Absolute: `28 Nov 10:58`, 24-hour clock, the same in every view,
  never the browser's locale format. A missing time shows nothing, never an age. A space between number and unit
  and between thousands (`820 000 tokens`), `%` without a space in data (`61%`).
- **Glossary.** One word per thing, in every view, the CLI and the docs.

| Term | Means | Not |
|---|---|---|
| **owner** / **you** | the person the UI is for; the UI says "you" | user, admin |
| **Needs you** | everything that waits for the owner: questions, PRs ready for go, failed runs, dead waits, holds, paused projects | inbox, waiting on you, needs owner |
| **asks you** (pill), **Question** (item) | a worker asked the owner a question | needs owner |
| **ready for go** (pill), **go** | a green PR that merges when the owner says so; the owner's release | approve, your go as a state |
| **being fixed** | stuck, and a worker or the daemon is on it; nothing for the owner to do | stuck, watch |
| **decision** | a choice a worker made itself and wrote into the spec; confirmed on merge, overturned by the owner into a follow-up task (D31) | question |
| **task**, **run** | a unit of work; one attempt of a worker on it | job, story |
| **project**, **host**, **worker**, **slot** | a repository fanin works on; a machine; an agent session; one parallel place for a worker | lane (as a noun for capacity), agent (in the UI) |
| **queued**, **blocked**, **running**, **verify**, **gating**, **merging**, **done** | the stages, in this order and with these words | in review, post-merge |
| **hold**, **paused**, **lock** | merges of a project are stopped; a project starts nothing; one PR holds the merge turn | freeze, suspended |
| **gate phase**: **Nothing drives this**, **Waits for your go**, **Gate unreadable**, **Being fixed**, **Catching up with main**, **CI runs**, **Review runs**, **Held**, **Waits for merge turn**, **Merging** | what a gating PR waits on, one at a time by a fixed order; the daemon's `gate.word`, shown as it is | gating sub-state, status |
| **quick green** | a PR whose review and every check but the project's costly ones (`gate.full_checks`) are green; it does not merge yet | green, nearly green |
| **up to date with main**, **CI**, **review**, **merge turn** | the four conditions a gate phase is read from; review **adopted** is a ready review no run of this head posted | mergeable, checks |
| **gate**, **review open**, **CI red**, **gate red**, **conflict** | the checks before a merge and the four ways it is not green | failing, broken |
| **Pipeline**, **Now**, **Projects**, **Queue**, **Decisions**, **Stats**, **Hosts** | the views; a **project page** is the view of one project | board, dashboard, inbox |

*Target words (D43, approved 2026-12-22; built for the task page and the shared task components, UI-T12: the pill words "working", "in checks", "waits for you", the step bar Queued, Working, Checks, Merge, Done, and Checks and Pull request in the facts; the other views not yet):* the table of [ui.md](spec/ui.md#words-d43) replaces the terms
above as each view is built or reworded: **waits for you** for "Needs you" and "asks you", **fanin is handling it**
for "being fixed", **approval** for a confirmation, **Ready to merge** for "ready for go", **workers** for slots,
**checks** for the gate, **rescue** for an operator run. The places are **Inbox**, **Work**, **Report**, **Ask** and
**System**; "inbox" is no longer a banned word. **parked** (2026-12-27) means a task that waits to be released; a pull
request that waits is never called parked.

## 8. Checking a UI change

For a reviewer, in minutes. Open the render shots of the PR (or the page at 390 and 1280 px, light and dark) and the diff.

1. **Tokens.** No literal colour, font size, radius, shadow or z-index in the diff; spacing is a step of the scale; a new
   token is in section 3 and in both dark blocks.
2. **Reuse.** Every element is a component of section 4. A new one is justified, listed there and drawn on the reference page.
3. **States.** Each touched view has its loading, empty and error state, and each new control its hover, focus,
   disabled and busy state; an error is never drawn as empty.
4. **Layout.** Phone (390, also 320), tablet (820) and desktop (1280): no sideways scroll, nothing clipped, no breakpoint
   other than 700 and 1100. The sideways-scroll check (`scripts/render/overflow.test.js`) covers the route at 360, 390
   and 1194 px; a new route is added to it, a new `data-hscroll` names its reason.
5. **No shift.** A live update, a selection or a busy button moves nothing; an overlay lies over the page.
6. **Interaction.** Targets 44 px on touch, 8 px apart; everything reachable by keyboard in reading order; one focus ring;
   focus goes into an overlay and back; nothing only on hover.
7. **Actions.** One primary button; an action that cannot be taken back is confirmed by the rule of section 5; lists hold
   no command, except the ranked Bottlenecks rows, where each shows its preview and effect first (D37); each command has
   a result line and a visible refusal.
8. **Words.** Sentence case, glossary terms, verb-first buttons, cause and next step in errors and empty states, times
   in the one format.
9. **Accessibility.** Contrast holds in light and dark; state is word plus colour; names, roles and `aria-current` are set;
   reduced motion is respected; `a11y.test.js` covers the view.
10. **Principles.** The owner's item is first (P1), the browser adds no state rule (P2), amber still means only "waits for
    you" (P3).

## 9. Decisions in this concept

Today's UI answers these in more than one way; from here on there is one answer.

| # | Question | Decision | Why |
|---|---|---|---|
| D1 | Which breakpoints? Today 600, 700, 1099, 1100 px. | 700 and 1100 only (plus 480 px height). | Three layouts are specified; two extra cut-offs create states nobody designed or tests. |
| D2 | Font sizes outside the four steps (KPI 1.6 rem, literals 12 to 18 px). | A fifth step `--fs-display` for KPI values and, with D44, page titles ([type scale](#type)); everything else maps to a step. | The KPI value is a real role; the literals are drift. |
| D3 | Radius: 3, 4, 6, 9, 10, 12, 14, 16 px in use. | Three steps by role: 6 control, 10 container, 12 overlay; plus pill. | Radius should tell the kind of object, not the author. |
| D4 | Spacing in rem, px literals and tokens side by side. | The 4 px scale, extended by 32. | One rhythm; rem paddings drift with the phone type scale. |
| D5 | Shadows, scrims and z-indexes as literals. | Tokens with three elevation levels and eight named layers. | Overlays must stack predictably (drawer, menu, sheet, live view). |
| D6 | Two semantic colour sets (`--ok-bg` … in `verify.css`, `--s-*` in `style.css`) with equal values. | The state tokens are the one set; verdicts map to `ready`, `failed`, `gating`, `queued`. | Same meaning, same token (P3). |
| D7 | Control outlines at 1.4:1 (`--line`). | `--line-strong` (3:1) for controls; `--line` stays for separators and cards. | WCAG 1.4.11; a field must be findable. |
| D8 | Five pill-like components (`.pill`, `.vf-pill`, `.live-pill`, `.stats-pill`, `.ev-badge`). | Pill (state), chip (fact), badge (count). | Three roles exist; five looks do not help. |
| D9 | What marks a node that waits for the owner? Today a red ring like a failed one. | Amber ring; red only for failed. The blocks-count badge follows the ring. | A question is not a failure; red loses meaning when it also means "waits". |
| D10 | Colour of the Needs you counter: accent blue in nav and tab, amber in strip and tiles. | Amber (`badge.owner`) everywhere; other counts stay accent. | Amber is "waits for you" (P3). |
| D11 | Notice bars: filled warn or ok colour with page-colour text. | Tinted state ground, text in `--fg`, a leading word in the state colour. | Calmer, readable, and the lead word carries the kind without colour. |
| D12 | Primary action expressed four ways (`.send`, `.tp-live`, `.go` border, `.recommended` border). | One `primary` variant; "recommended" is an option state, not a button variant. | One primary per surface needs one look. |
| D13 | The base `button` is left-aligned and re-centred in a dozen places. | Buttons are centred; the answer option is its own left-aligned component. | Removes the overrides and the odd one that was missed. |
| D14 | Three menus and two drawers built differently. | One menu pattern, and `<dialog>` for every drawer, sheet and dialog. | Same keyboard and focus behaviour for free. |
| D15 | Tab icons as Unicode glyphs. | Inline SVG, 22 px, `currentColor`. | Glyphs differ per platform font and cannot be aligned with the badge. |
| D16 | Time formats ("14 d ago", "3h", "357 h 28 min", US locale strings). | The one format of section 7. | A time is read at a glance only when it always looks the same. |
| D17 | Words for the owner's queue ("Needs you", "waiting on you", "needs owner", "your go"). | The glossary of section 7. | One thing, one word. |
| D18 | Done nodes dimmed by opacity. | Muted title, full opacity. | Opacity lowers contrast below 4.5:1 and dims the pill too. |
| D19 | Terminal colours: three sets. | `--term-bg`, `--term-fg`. | One terminal look. |
| D20 | A web font or icon library? | No: system fonts, inline SVG. | No build step, no network, embedded in the binary (ADR 0009). |
| D22 | Where does the desktop detail sit, and how wide are the pipeline columns (iPad landscape)? | A permanent inspector column beside the board; four columns, two fixed rails and two fluid centre columns, no stubs; titles wrap to three lines. | An overlay hid half the board on a 1194 px iPad and stub columns made lanes jump sideways when a column got its first task (variant B, owner 2026-12-15). |
| D21 | How does a gating task show what it waits for (gate phase)? | The pill is the daemon's phase word in its colour; amber only for "nothing drives this" and the go; a missing gate object is "gate state unknown" in the gating colour with the warn border. | One phase at a time, from the daemon; a missing answer must not look green (P3). |
| D23 | Task view: answer and cancel as in section 4 and 5 here, or as in ui.md TV-7, TV-10 and TV-11? | ui.md: five steps (Verify is a gate condition, not a step), select then send on every device, the confirm block for Cancel and destructive answers; Go, Lift and Resume keep the armed button (owner 2026-12-20). *The armed button goes for Go, Lift and Resume too (D41).* | One pattern for mouse, keyboard and touch; a click that sends at once is a double-tap risk on a phone; a consequence needs reading time that 4 s do not give; Verify says whether a check is green, not where the task is. |
| D24 | How does the owner know where they are and get back? Today a "← Now" link whose target depends on the entry. | One page header on every view; breadcrumbs by structure from 1100 px, the up bar below; a URL for every view and object; browser back (owner 2026-12-20). *The breadcrumbs and the up bar are replaced by the one up link (D45).* | A hierarchy by structure is the same at every entry, also after a deep link from a notification; a loose back link looked like an afterthought. |
| D25 | Where do project names, task ids and PR numbers lead? | Inside fanin: project page, task page, the PR's task. Out: "↗" to the repository, the PR and the branch on the forge, in a new tab (owner 2026-12-20). *Replaced by D49: "#n ↗" opens the pull request, the task link stands beside it.* | One target per click, and it is visible beforehand whether a click leaves fanin. |
| D26 | Does a project open inline in the Projects list or as its own page? | Its own page (`#project/<name>`); the list keeps compact collapsed cards (owner 2026-12-20). *The Projects list is not built: Work, Now takes its place (D38, D45).* | Project links need a target; a page has a URL and a parent, and no open-card state has to survive live updates. |
| D27 | Which tabs on phone and tablet? | Now, Projects, Queue, Stats; Decisions, Hosts, Learning and Settings in the header "⋯" menu (owner 2026-12-20). The [assistant](mockups/assistant/concept.md) first got a fifth tab "Ask" (owner 2026-12-22). *Replaced by D38 (owner 2026-12-22): Inbox, Work, Report, Ask; the assistant is the fourth tab (D42).* | Decisions is read only and has no counter any more, Hosts is rarely needed; Stats was reachable on a phone only through a link on Now. |
| D28 | Where does a PR that waits for the go sit on the board? | In the lane's Needs-you band, with every other owner task (owner 2026-12-20). *Replaced by D39 (owner 2026-12-22).* | P1: everything that waits for the owner is in one place per lane; one amber card among the gate cards is missed. |
| D29 | Segmented controls on a narrow screen: scroll or wrap? | Wrap (owner 2026-12-20). | Hidden options are not found, and the page has no sideways scroll. |
| D30 | Insight strip: tone of "PR limit", and a Learning item? | "PR limit" in the warn tone; no Learning item (owner 2026-12-20). *The strip goes with the pipeline (D38).* | P3: amber only means "waits for you"; nothing in Learning needs action, it is reached from Stats. |
| D31 | Decisions: Confirm, Accept all and a count? | Read only plus Overturn (an inline form under the item with the correction; a fix task is queued); no Confirm, no Accept all, no count badge (fanin-1063, owner 2026-12-20). | The merge confirms a decision; only a wrong one needs the owner. |
| D32 | "Being fixed": neutral text (Projects mockup) or warn? | `--warn` text or border in every view (owner 2026-12-20). *Replaced by D44 (owner 2026-12-22).* | One meaning, one colour (P3); warn is not amber, so "nothing for you to do" stays clear. |
| D33 | The Stats range on a phone: nine chips wrapping into three rows, a select, or a fixed row? | One row of four equal buttons, 24h, 7d, 30d and More; More names the chosen preset and opens a sheet with every preset and the calendar (fanin-1052, Variant A approved 2026-12-17). | The quick filters stay one tap away and the row never wraps or scrolls. |
| D34 | Many projects: chips with "+N", chips on the desktop and a button on the phone, or one multiselect button? | One multiselect button on every device (fanin-1052). | It never grows with the number of projects, so it cannot overflow at 360 px, and it is one pattern. |
| D35 | The header's brand: the word "fanin" as text, or the logo? | The brand horizontal lockup in the h1 at a 28 px mark (mark and wordmark from 700 px, the mark alone below), tokens `--mark` and `--brand-amber`, an `sr-only` "fanin", no link; the first-load splash hands its logo over to it (variant C "Merge"); the wedges pulse while the stream is not live (owner 2026-12-16, [ui.md](spec/ui.md#header-logo-scenarios-ui-r50), [web-splash.md](spec/web-splash.md#handoff)). | The brand appears where the owner looks first, and the splash ends where the app begins instead of fading out; the header keeps its height, so nothing shifts. |
| D36 | Phone panels that open in place (Projects cards, task page sections): plain accordion, progressive disclosure, a bottom sheet with snap points, or an anchored accordion? | The anchored accordion with the context bar (owner 2026-12-17, variant D of the canvas "Mobile panels that keep orientation"): one open per level, the scroll saved at open given back on close, back closes first, the changed marker in the accent. | Measured on the render fixtures: one open fold took Projects from 1 257 to 6 157 px and two cards stayed open together; closing never returned to the row the owner came from. |
| D37 | May a list row send a command? P5 says no, and the approved Bottlenecks view does it. | Only in the ranked rows of the Bottlenecks view, through the suggestion block: preview, then one confirm, and Undo where the API has one, for a project limit too. For every other list P5 and the rules of section 5 stay as they are (owner 2026-12-22, [mockup](mockups/bottlenecks/README.md)). | Each action shows its preview and its effect before anything is sent, so no press in the list acts blind. The row holds the numbers that justify the action, and a project limit has no task page to act on. A limit has both a confirm and an Undo because it changes how a whole project runs and its effect shows only after days. |
| D38 | Sixteen views grew one concept at a time; the owner's list appears in seven places. Which structure? | Four places by intent: Inbox (decide), Work (watch and steer), Report (trust and tune), Ask; the gear opens System. The Inbox is the start page on every device; the pipeline becomes a board under Work (owner 2026-12-22, [target](mockups/ui-target/concept.md), [ui.md](spec/ui.md#target-inbox-work-report-ask-approved-2026-12-22-not-built)). Replaces D27. | The ranking of the owner's jobs is led by deciding and by not missing a deadline; both need one list that sorts by deadline and cost and names the actor. |
| D39 | What counts as "needs you"? Today a list built from task states that mixes kinds. | One actor per waiting thing: you, fanin, a worker, or nobody, and nobody is shown as yours. Only what is yours is an Inbox item and counts in the badge; each item says why it is yours and what it costs. A pull request ready to merge is an Inbox item, not a band card (owner 2026-12-22). Replaces D28. | "4 need you, which really?": a count that mixes repairs and decisions is not trusted. |
| D40 | A pending approval has no clock, no push and no object, and vanishes when it expires. | The card names action, task id and title, effect and who asked, with a countdown that ticks. A push at once and five minutes before the end; valid 15 minutes; an expired one stays 24 hours with "Ask again" (owner 2026-12-22). | Approvals expired unseen in real use; a longer validity would hide the cause instead of fixing it. |
| D41 | One merge needs three confirmations in a row (Go, Confirm go, Approve). | One confirmation per irreversible act, as one sheet that lists the consequences; a merge and a cancel from the web ask and approve in sequence. The approval code stays and is remembered 8 hours per device; a request made by anyone else stays an entry of its own with its clock. Reversible acts happen at once with Undo; no press-again button anywhere (owner 2026-12-22). Replaces the armed button of D23. | The two-token rule is a rule about credentials, not about taps; three presses for one decision train the owner to press without reading. |
| D42 | Is "Ask" a fifth tab? | The fourth tab, never a fifth, and never the only way to an answer or an action (owner 2026-12-22). A proposal is acted on in its thread; the Inbox shows one uncounted item per thread with open ones ([rule](spec/ui.md#proposals-of-the-assistant-in-the-inbox)). | Chat filled gaps the views should not have; five tabs leave no room at 320 px. |
| D43 | Labels use the code's nouns (slot, lane, gate, hold, chain, dead wait, overturn, p50). | The plain words of [ui.md](spec/ui.md#words-d43): workers, checks, "merges are stopped", "waits for <task>", "stuck: nothing moves it", "waits for you", "fanin is handling it", approval, "Ready to merge", rescue, "Change this…" (owner 2026-12-22). | One meaning per word, and none that needs the code to read. |
| D44 | Amber and the warn orange of "being fixed" cannot be told apart at a glance on a phone. | Amber means only "waits for you"; "fanin is handling it" is neutral (`--auto` on `--auto-bg`); red is failed, expired, offline and "longer than usual"; `--muted` is `#5f636b` (dark `#a3a9b1`); `--ok-fg` `#12733f` is the text of a green pill; a page title uses `--fs-display` ([type scale](#type), owner 2026-12-22). Replaces D32. | P3: one colour, one meaning; the old green pill was 4.37:1. |
| D45 | Breadcrumbs from 1100 px and an up bar below, drawn differently in five mockups. | One up link "‹ <parent>" above the title on every viewport, slash routes for every view and object, old hashes redirect; no breadcrumbs, no "⋯" menu (owner 2026-12-22). Replaces the breadcrumbs and the up bar of D24 and the Projects list of D26. | With four places the hierarchy is two levels deep; one pattern on every device is found without learning it. |
| D46 | The link to a mockup that needs approval is plain text inside a question. | Links are data: a mockup, a result and a pull request are typed links from the daemon, drawn as buttons on the item and on the task page (owner 2026-12-22). | The owner could not open what they were asked to approve. |
| D47 | Empty, error, stale and loading states differ per view or are missing. | The same four everywhere: skeletons on a first read, the offline banner with every action control off, the read-error card that shows nothing old, an empty state with cause and next step (owner 2026-12-22). | P6, made visible in the same way in every place. |
| D48 | A list sorted by state reorders itself while the owner reads it. | The order holds: a list sorted by state keeps its order while it is open; a row that changes says so in place and "Sort again" appears; default order and filter are written above the list (owner 2026-12-27, [additions](mockups/ui-target-additions/concept.md)). | P4: nothing moves unless the owner moved it, and the next tap hits the row that was aimed at. |
| D49 | "#n" of a pull request opens the task: a name that leads to something else than it names. | Every name is a link to the thing it names: the task name opens the task, "#n ↗" the pull request on the forge, side by side ([rules 1 to 4](#navigation-binding), owner 2026-12-27). Replaces D25. | A name leads to what it names, and the task link stands next to it. |
| D50 | Filters, orders and new objects (a run, a hold, a milestone, a host) have no address. | Every object, filter, order and search text is in the address ([table](#navigation-binding), owner 2026-12-27). | Reload, a shared link and a push open the same view. |
| D51 | A task, a host or a pull request number is found only by looking through lists. | "Jump to anything": a search button on every page, "/" or Ctrl/⌘ K; "j" and "k" are next and previous ([rule 8](#navigation-binding), owner 2026-12-27). | One way to every object, from every page, without knowing its list. |

Kept as it is, on purpose: the system font stack, the colour values of every existing token, the four-step type
scale and its rem switch, the 44/52 px targets, the two-press confirmation (for Go, Lift and Resume), the Now box, the tab bar, a detail
that never reflows the board (now as the permanent inspector column), theme by `data-theme`, and no service worker.
Changed by the target of 2026-12-22 (D38 to D47): the two-press confirmation, the tab bar's entries, the inspector
column, the colour of "being fixed" and `--muted`.
Changed by the additions of 2026-12-27 (D48 to D51): where "#n" leads, the keys outside the review pass and the
meaning of the hatch.

## 10. Follow-up items

Found in today's UI while writing this concept; not fixed in the PR that adds it. One line each, by file or screen.

- Reference page: does not draw the additions of 2026-12-27 (D48 to D51): the load scale, the seven components, the
  list strip and the search. Each build task that adds one draws it there.
- Reference page: does not draw the target of 2026-12-22 (D38 to D47): the four places, the Inbox item card, the one
  sheet, the glance numbers, the link button, the up link and the neutral "fanin is handling it". Each build task of
  the [target](mockups/ui-target/concept.md#11-build-order) that adds a component draws it there.
- Reference page (`design-concept/index.html`): draws six pipeline columns and an overlay drawer instead of four columns
  and the inspector, the "← Now" back link and the "fanin" text logo; it does not draw yet the page header, the up bar,
  the confirm block, the "↗" link, the wrapping segmented control and the ready-for-go card in the lane band (D23 to D32).
- Reference page: does not draw yet the multiselect button, the date range picker, the chart ramp and the hatch of a
  hypothetical figure (D33, D34; fanin-1052 built them in the Stats view first).
- Task page: the stage bar renders as a plain list (`.stages` is styled only under `.drawer`, `style.css:214`).
- Task page, review pass, nodes: a missing state time shows as an age ("In this state since 739962d", `times.js` `stateAge`).
- Task page: the line "⚠ needs owner: …" repeats the Now sentence and uses the state id (`pipeline-drawer.js:218`).
- `style.css:338`, `style.css:673`: `var(--text)` is not defined (chain fold, New task fields); use `--fg`.
- `style.css`: literal font sizes (`.ins`, `.idle-projects`, `.idle-line`, `.fold-why`, `.drawer .dh`), `live.css` (`.live-btn`, `.live-term`), `verify.css` (`.mono`, `.vf-detail`, `.vf-table`, `.vf-cell b`); KPI values in rem without a token (D2).
- `style.css`: weights 560, 650 and 800 (`.node .ti`, `.mrow .mt`, `.chain-h`, `.node .ring`); use 600 or 700.
- All three stylesheets: radius literals 3, 4, 9, 12, 14, 16 px; map to `--r-1..3` (D3).
- `style.css`: paddings and gaps in rem and off-scale px (`.card`, `button`, `.now`, `.dz`, `.tp-*`); `live.css:8` falls back to 14 px for `--sp-4` (D4).
- `style.css:199`, `:516`, `:630`, `live.css`: shadow, scrim and z-index literals; only `--z-splash` and `--z-live` are tokens (D5).
- `verify.css`: `--ok-bg`, `--bad-bg`, `--warn-bg`, `--skill`, `--never` duplicate state tokens; `style.css:217` reads `--warn-bg` from the other file (D6).
- `verify.css`: `--never` on `--never-bg` is 2.8:1 in light.
- Fields, buttons, options: outline in `--line` (1.4:1 light, 1.5:1 dark) (D7).
- `.vf-pill`, `.live-pill`, `.stats-pill`, `.ev-badge`: fold into pill, chip, badge (D8).
- Pipeline: a node that asks the owner has the red ring of a failed one (`.node.stuck`); dark theme: white count on `--s-failed` is 2.3:1 (`.node .ring`) (D9).
- Header nav, tab bar: the Needs you badge is accent blue; insight strip and tiles are amber (D10).
- `app.js`: the band, drain, action, load and done notices have no leading word (D11).
- `button.send`, `.tp-live`, `.live-jump`, `.now button.go`, `button.recommended`: four looks of a primary action (D12).
- `style.css:59`: base `button` is left-aligned; about a dozen rules re-centre it (D13).
- Header "⋯" (`.more-menu`), "More actions" and project "⋯" (`details.more`, on `--bg`, no shadow): three menus (D14).
- Stats drill-down: an `aside role="dialog"` with its own scrim instead of `<dialog>` (`stats.js:543`) (D14).
- Tab bar: Unicode glyph icons, the badge covers the Now icon (`index.html`, `.tab-icon`) (D15).
- Stats head and compare markers: `toLocaleString()` without a locale (`stats.js:427`, `:444`, `times.js:10`); Now box: "Running for 357 h 28 min"; lane head: "paused 739962 d 8 h" (D16).
- Hosts: "waiting on you"; Now tile "Needs you" against strip "need you"; node sub line "your go" (D17).
- Review pass: the item kind ("Question") is drawn as a state pill (`pipeline-review.js:215`); Now draws it as a coloured word.
- Review pass: the `kbd` hint of an option sits on its own line under the description.
- Pipeline: `.node.done` is dimmed by opacity .78 (D18).
- `live.css`, `verify.css` (`.vf-term`, `.tp-verify .ev-term`), `.ev-term`: three terminal colour sets (D19).
- Pipeline lane head at 1440 px: "0 of 1 slots" wraps to three lines beside the chips (Stella lane of the fixture).
- Hosts on a phone: the task link sits right of the status in one row and under the name in the others (`.host-worker`).
- Stats: the pressed range and project buttons turn 600 and shift their neighbours (`style.css:539`).
- Breakpoints: `max-width: 600px` (header wrap, `.dreview`, splash label), `verify.css` `max-width: 700px` overlapping the split at 700, targets at `max-width: 1100px` against layouts at 1099 (D1).
- Hover-only information: the over-capacity note of the slots, the merged-today titles, "PR limit reached…".
- `.now-more:focus-visible` and the touch radio set their own focus outline without the 2 px offset.
