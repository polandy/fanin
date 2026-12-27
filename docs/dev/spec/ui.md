# Web UI

Status: implemented in `internal/api/web` (static files) and `internal/api/web_routes.go` (embed and routes).
Direction: [concept](../concept.md), owner UI. Data: [api](api.md). Scenarios: UI-12 to UI-16, UI-R07, UI-R15 and UI-27 (pipeline, confirmation, waiting reasons, planned and stuck waits), ST-2 (board), UI-7 and UI-8 (board stages and failed list), ST-3 and UI-9 (hosts), UI-1 and UI-2 (render check).
The start splash is [web-splash](web-splash.md) (UI-R25); the terminal client is [tui](tui.md).

## Delivery

- `index.html`, `app.js` and `style.css` are embedded with `//go:embed web` and served under `/ui/`; `GET /`
  redirects there. Vanilla JS as ES modules (`<script type="module">`, explicit imports, [ADR 0009](../adr/0009-web-ui-without-a-build-step-es-modules.md)), no framework, no build step, no `node`: `go build` is enough. The folder holds no
  `.go` file, so it is no Go package and lies outside `GO_PKGS`.
- The page reads only the API: `GET /api/v1/snapshot` for the data and `GET /api/v1/events` for live updates.
  Page text is always set as text, never as HTML.
- Language: English.

## Views

The desktop starts on `#pipeline`; its nav has Pipeline, Queue, Stats and Hosts (Hosts only when the snapshot has hosts), and "Needs you (n)" replaces the inbox. The phone starts on `#now` with up to four tabs (Now with the one owner counter, Projects, Queue, Hosts; Hosts only when the snapshot has hosts), each with an icon and 13 px text, at least 44 px high and 64 px wide, label on one line. There is no Decisions nav link, tab or badge anywhere (UI-R19): the decisions log is the item "Decisions log" of the header "⋯" menu (a link beside "New task" on the desktop, an item of the menu on a phone). `#inbox` and `#board` are removed: they redirect to the start page of the device, as do `#now` on the desktop and `#pipeline` on a phone (`#projects`). The views are chosen by the URL hash; the task page is the link target for a task. *Target ([D38](#target-inbox-work-report-ask-approved-2026-12-22-not-built)): the start page is `#inbox` on every device; the tabs and the header nav are Inbox, Work, Report, Ask; the gear opens System; there is no "⋯" menu.*

**One owner view (UI-R13).** `needsItems(snapshot)` (`pipeline-review.js`) is the one function for what needs the owner: it feeds the counter, the card order of Now and the review pass. The daemon decides per task (`task.stage`, `task.attention` with kind, reason and owner) and per project (`slots_used`, `slots_note`); rules live in `internal/api/attention.go` and the browser only draws. `actions.js` has one function per owner action (request, confirmation, message), used by every view. The drawer's stage bar (U7) derives the stage from the last run and shows pause or failure as its own warning marker.

**Evidence panel (VF-40).** The task page reads `GET /api/v1/tasks/{id}/evidence` and draws an Evidence section after the activity: per run, newest head first, a verdict badge (verify passed, verify failed, verify skill broken), the head, the reasons, "Features driven: …" and per feature the screenshots inline (lazy images linking to the file), terminal captures as text (read through the file route, cut at 64 KiB) and the side effects as a list. A run whose head is older than the task's current head says "This verify is older than the head". No evidence reads "No verify evidence yet."; a failed read shows its error. The stage bar has a `verify` stage between running and gating: it takes the newest run's verdict (ticked on pass, red on fail or a broken skill) and is dimmed once the task is past running with no run. `evidence.js` holds both; `scripts/render/evidence.test.js` checks it in a browser.

**Verify block (VU-25, VU-26).** The task page reads `GET /api/v1/tasks/{id}/verify` beside the evidence and draws a verify block before the evidence panel: verdict pill, touched and driven features, reasons, screenshots (lazy, with alt text), terminal captures in a `<pre>` and side-effect files as a table; states bootstrap-exempt, docs only, skill_broken and evidence swept. No verify record or an unconfigured project draws nothing. `verify.js` (project and history views, board chip), `verifytask.js` (task block) and `verify.css` hold it; `scripts/render/verify.test.js` checks it in a browser.

**Compact verify text view (VF-54, VF-55).** The repo has no TUI, so `fanin verify status [project]` and `fanin verify show <task>` print the verify views as text, from `GET /api/v1/projects/{p}/verify`, its per-feature `history?limit=6` and `GET /api/v1/tasks/{id}/verify` through `internal/api/client`. `internal/render` (`VerifyStatus`, `VerifyShow`, `Strip`, `Age`) formats them from the wire types alone, so the TUI will reuse this data and these functions. `--json` prints the wire types (`status` adds a `history` map keyed by feature).

**Insight strip (UI-R19).** Above the desktop pipeline (from 1100 px; not on the phone or tablet) a one-row strip summarises the day: "n need you" (opens the review), "n being fixed" and "n running" (each selects the first such task, opening its fold first), "n merged today" (the last five titles as its title) and "PR limit: <project> a/m" for each project at its `max_active_prs` (at most three, then "+N more"; scrolls to the lane). `insight.js` counts with `nowGroups` of `now.js`, the function behind the phone's Now tiles, so both show the same numbers. Tones are the state tokens (owner, running, done, warn) with a text label; a zero item stays, muted. *Target (D38): the strip goes with the pipeline; the Inbox shows four glance numbers.* On a narrow desktop the labels of zero items go first, then the PR limit items fold into "PR limit: n projects". The strip sits outside the canvas, is in the tab order before the nodes, and keeps keyboard focus across a live re-render.

| Hash | View |
|---|---|
| `#needs` | The review pass (UI-R13b), a page like Hosts: the shared header with the nav link "Needs you" (count badge) active, the "n of m" counter with prev/next, a progress bar and one `.card` per item, in the main container width. Desktop actions follow the card; on the phone (tab "Now" stays active) a sticky action bar sits above the tab bar. Esc or leaving by any link ends the pass. Empty: one muted line. *Target (D38): gone; `#needs` redirects to `#inbox`.* |
| `#now` (phone and tablet default) | The phone start page, ordered by state, not by project (UI-R13): tiles at the top that jump to their section, then **Needs you** (the review queue: questions, ready for go, pending go and cancel confirmations ([UI-R42](#pending-confirmations-scenarios-ui-r42)), failed runs, dead waits, holds, projects with an automatic pause or a passed `resume_at` (an owner pause shows as paused only); each a row that opens the detail, a "Review all" link opens the review pass), **Running** (stage running; project, state, duration), **Gate & merge** (stages gating and merging without an attention; the pill word of the gate phase, duration), **Being fixed** (hold, paused, failed, waiting without progress: every task whose `attention` is not the owner's), **Today** (UI-R20, above Projects: the merged-today count of `nowGroups` with the label "merged today", the median cycle time and the tokens with their USD equivalent from `GET /api/v1/stats/summary?range=today`, and the link "All stats" to `#stats`), **Queued** (the counter of UI-R41: the next task to start, the oldest queued one without a wait, as a row with "n more queued", then the link "Open the Queue (n)" to `#queue`), **Done** (`snapshot.merged_today`, folded to the newest `NOW_MERGED_SHOWN` = 5 by `merged_at`; more than five add a `now-more` button "Show all N" / "Show newest 5" with `aria-expanded`, 44 px high and full width in the phone layout (1099 px and below); the choice lives in a module variable for the page session, so a live re-render keeps it; the tile keeps the full count) and **Projects** (a link to `#projects`). The tiles count Needs you, Running, Gate & merge, Being fixed, Queued and Done, three per row. An empty section shows one line ("Nothing needs you"). State is colour plus word: amber waits for you, blue running, violet gate, amber being fixed (a worker or the daemon handles it), green done, grey waiting; the project colour is a narrow bar beside the name (derived colours are distinct while the palette suffices: configured ones first, then projects in name order take their hashed colour or the next free one, so adding a project may recolour projects that sort after it). From 700 to 1099 px (`SPLIT_MIN_W` to `PHONE_MAX_W`, UI-R18) Now is the left column at 360 px and the task page the right one: the selected task, else the first Needs-you item with a task, else the line "Nothing needs you. Pick a task on the left."; a Needs-you row with a task selects it there instead of opening the review, and the tab bar stays with Now active (Projects and Hosts fill both columns). From 1100 px the pipeline is the default. *Target (D38): gone; the Inbox is the start page on every device and the split layout is not built.* |
| `#projects` | The phone project cards of `#pipeline`, an [anchored accordion](#anchored-accordion-scenarios-ui-r51-to-ui-r53) (UI-R51): every card starts closed; an open card shows its banners, actions and the rows that need the owner or are being fixed, then the lists Running, In gate, Waiting and Done as level-2 sections. `#projects?open=<project>&section=<running|gate|waiting|done>` opens that card and list. *Target (D38): gone; `#projects` redirects to `#work`.* |
| `#decisions` | The read-only **Decisions log** (UI-R17, [Worker decisions](#worker-decisions-get-apiv1decisions-and-the-task-read)): the title "Decisions log" without a count, the line "What workers decided, as written into the specs. Read-only: to overturn one, open its task.", the filter groups Project (All and each project) and State (All, confirmed, pending, void, overturned) as wrapping `aria-pressed` buttons, a Search field (question, choice, task id), a `role="status"` line "n of N decisions · newest first", then one row per decision and "Show more". `#decisions?project=<name>` opens it filtered to a project. *Target (D38): the log is `#report/log`.* |
| `#pipeline` | A flow board (UI-R41): the columns Queued rail (184 px, `QUEUED_RAIL_W`), Running and Gate & merge (one fraction each of the rest) and Done rail (152 px, `DONE_RAIL_W`), the column head sticky under the page header with each column's count; one lane per project (UI-12, UI-13) with its head, a Needs-you band (amber, "Needs you n", the owner-stage cards side by side) when a task waits for the owner, then one row of the four columns; the Queued rail card holds the count, the next task (a link that selects it), the `queuedWhy` reason line, the backlog count and "Open in Queue →" to the project's Queue view (UI-R23); the Done rail card the count, the newest done title, the last merge time and "Merged →" to `#stats/merged?range=24h&project=<p>`; a centre column without a task in a lane says "Nothing running." or "Nothing at the gate."; cards stack in chain order (upstream first) and wrap their title to three lines (rail titles four), never cut. The page scrolls; nothing scrolls sideways. Lane head: slot use (`slots_used` of `max_parallel`, minus the running fix-lane tasks, which follow as "· n fix" (UI-28); over capacity it is drawn in the warning colour with the `slots_note` as tooltip, D9), the PR capacity chip `PRs <active_prs>/<max_active_prs>` (plus `· N parked`; warn border and text with the title "PR limit reached: queued tasks wait until a PR merges" when full; absent when `max_active_prs` is 0; UI-R15), host, worker kind, merge lock, holds and pause as chips; a card per running, gating, merging or owner-stage task that shows it in the inspector (UI-14); a gating card's pill is the daemon's gate phase word and its sub line the short reason (`gateBrief`), a gating task without a gate object reads "checks unknown" (design concept D21); cards carry no action button (UI-R22), the owner answers a question in the inspector's Now box with the confirmation flow (UI-R07, TV-10/11); chains ordered by stage with `after` edges drawn from the waiting task to its dependency (red: the dependency is stuck, dashed: it failed or was canceled) and a count of the open tasks a stuck task blocks (red ring and count badge only for a task in the owner stage; a task whose attention is not the owner's, such as a red gate in a fix round, is a watch item: warn border, no ring, "blocks n" in the sub line, and on a phone the counter and chain marker read "n being fixed" / "being fixed" in the warn colour); finished tasks counted in the Done rail. From 1100 px the inspector is a permanent column of the page grid beside the board (360 px, 400 px from 1200 px; `html.inspector` makes `.workspace`, which holds `main` and the dialog, a grid `minmax(0, 1fr) var(--insp-w)`, and the dialog sticks under the header with its own scroll). Without a selection it lists Needs you (a row selects the task, or opens the review item without one), Moving now (running, gating and merging tasks) and Merged today (links to the task page); selecting swaps its content only, so the board keeps its column widths; selecting scrolls an off-screen card into view, closing (button or Esc) empties it and restores the page scroll. Its Now box explains the state and sends the owner actions: answer (with `question_id` and `revision`), go, hold lift and cancel (each through the one confirmation; go and cancel answer the pending card of UI-R42) and task resume. "Needs you (n)" in the header nav opens the review mode (UI-15, UI-R13b): a routed page (`#needs`) that walks the triage queue (questions, ready for go, pending confirmations, failed runs, dead waits, holds, paused projects) one item at a time with the drawer's Now box, auto-advance after an action, Later, progress as text and dots (no buttons), an end state and the keys `j` `k` `1`-`9` `g` `l` `o` `Esc` (swipe on touch, not from the screen edge). The header is sticky and the drawer sits below it. The age in the state (UI-R27): a relative time (`3h`) with the absolute time as `title`, after ` · ` in a node's sub line in the detail of a Running, Gate & merge and Being fixed row on Now, and as `In this state since` in the Now box; past `project_info[].state_budgets[state]` it reads `over 3h` in the warn colour and the node gets no red and no ring. Chain, runs, task facts and focus follow the [mockup](../mockups/pipeline/concept.md). Done tasks come from `board.done.newest`, so they carry no edges. The column of a task is the daemon's `task.stage`; the browser applies no state rule. Rule: `attention.owner` (except `go`) decides the owner stage, whatever the task's state, so a queued task with an open question sits in Needs you with the pill "waits for you" and its question as the sub line, and a PR waiting for the go stays in Gate & merge (*target, D28: it joins the lane's Needs-you band*). A gating task with a red verdict names its cause (UI-R13): the daemon sorts the verdict summary into `attention.kind` `review_open` ("review: not ready", "no review for head", "review has no verdict"; pill "review open", gating colour), `conflict` ("CONFLICTING"; pill "conflict", warn colour) `ci_red` (summary has "failed: "; pill "CI red", failed colour) or `gate_red` (any other red; pill "gate red", failed colour), all stuck without an owner action; the pill states are `reviewing`, `conflict`, `fixing` and `gatered`, the one label table is `Pipeline.RED_KINDS`, and the pill never carries a commit hash. The drawer's and task page's Now sentence is `attention.reason`. On a phone a queued task with an owner attention is listed above the lists of its open card. At 1099 px and below (UI-16) the graph is replaced by one collapsible card per project (most urgent first, all closed at first, UI-R51) with summary counts, rows grouped as chain rails and singles (a row is no button; its one button on the right opens the detail), the task page (`#task/<id>`, UI-R10) in place of the drawer, and a fixed tab bar (Now, Projects, Queue, Decisions, Hosts) in place of the header nav; touch targets are at least 44 px; an open card lists the owner-bound and being-fixed tasks and the lists Running, In gate, Waiting (queued and backlog: each chain as one row, the first five single tasks, then "n more · Open in Queue →") and Done, one list open at a time. Task links work as `#task/<id>` and `#/task/<id>` (UI-17). Density (UI-R12): the queued tasks of a lane are the Queued rail's count; its reason line (`fold-why`, `queuedWhy` in `pipeline.js`, also the phone's fold line) counts the hidden tasks by `waiting.kind` (`active_pr` "wait on PR limit", `predecessor` "in chains", other kinds with spaces, no waiting "ready"), largest first, at most three groups with the smallest summed as "other", then, when a wait has a `waiting.wait_kind` (BR-9), the two counts after a bar: "| 3 planned · 2 stuck" (UI-27: `planned` ends by itself, `stuck` has nothing that drives it; `waitCounts`); the phone card and the Now page project row show the same "PRs n/m" after the slots label; a lane of a project without open work collapses into one compact row (name, last merge, show); a project with nothing at all (no open task, no done count, no merge) has no lane: `layout()` returns its name in `idle` (snapshot order) and the desktop graph draws one row `.idle-projects` (`COMPACT_H` = 32 px, 12 px, muted) after the last lane, "Idle:" and a chip per project with its colour dot and the title "0 of N slots" when `max_parallel` is set, the Projects tab on a phone one 13 px line "Idle: a, b, c" after the cards; no row when every project has a lane, and a project that gets work leaves the row on that render (`scripts/render/idle.test.js`); the expanded compact lanes are remembered in `localStorage`. The board is not zoomed (UI-R14b) and fits the page width, and node text is 12 px. On a phone a chain folds into one row "Chain · n tasks · next: <title>" (a tap lists its members, remembered per project), the summary counts running and in gate apart, slots read "n of m slots" or "slots full" (running fix-lane tasks are counted apart: "1 of 1 slots · 1 fix", UI-28), and a row shows the waiting reason (UI-R15). *Target (D38): gone; the board of `#work` takes its place, without drawn dependency edges and without the inspector.* |
| `#stats`, `#stats/<measure>` | The Stats view (UI-R20) and the drill-down of one measure (UI-R21), see "Stats" below. A top-level nav entry on the desktop; on the phone and tablet there is no tab: the Today section of Now links to it and the page carries a "← Now" back link. *Target (D38): a detail page of Report (`#report/numbers` links to it), with the up link "‹ Report" and no nav entry.* |
| `#verify/<project>` | The verify view of a project (VU-23, VU-24): KPIs, the feature tree from `GET /api/v1/projects/{p}/verify` (folds remembered per page session), the coverage gaps and a skill_broken banner; an unconfigured project shows its empty state, an unknown one the API's message. Read-only: no command buttons. Reached from the verify chip on the board's project lane (VU-22, `snap.board[].verify`). It reads again when `snapshot.last_seq` changes (VU-29). |
| `#verify/<project>/<feature>` | The history of one feature (VU-27, VU-28): a strip of runs (oldest left, regression outlined) and a run table, newest first, linking to `#task/<id>`. |
| `#formal/<project>` | The Formal panel of a project (FV-14): one card per property from `GET /api/v1/projects/{p}/formal` with its statement, harm, tool and version, bounds, covered files and functions, sync commit, the latest outcome as a pill linking to its run, and a badge `stale` (the model no longer matches the code) or `current`; a property no run has checked says "never checked". Reached from the `formal` chip on the desktop lane head. Read-only. |
| `#formal-run/<run>` | One run's formal results from `GET /api/v1/runs/{id}/formal` (FV-15, FV-16): per area the outcome, tool, bounds, sync and head, the counterexample as a numbered step list and, when a state graph is stored, a state chart as inline SVG (`formalgraph.js` lays it out in columns by distance from the first state, no library). A graph above `FORMAL_NODE_CAP` = 40 states is cut to the first 40 and the edges between them, with the note "Truncated: showing the first 40 of N states". Every text is set as text. `formal.js`, `formalgraph.js` and `formal.css` hold it; `scripts/render/formal.test.js` checks it in a browser. |
| `#queue`, `#queue?project=&state=&priority=` | The Queue view (UI-R30), see "Queue view" below: per project what runs and what fanind picks next, in its order. A nav entry after Pipeline on the desktop, a tab on the phone and tablet. *Target (D38): the view is `#work/next`.* |
| `#hosts` | One card per host (ST-3), see below. *Target (D38): `#system/hosts`.* |
| `#deploy` | The read-only [Deploy status](#deploy-status-scenario-ui-r59) view; a link "Deploy status" in the ⋯ menu, no nav entry and no tab. *Target (D38): `#system/deploy`.* |
| `#task/<id>` | Target layout: [Task view](#task-view-task-page-and-drawer-approved-2026-12-13) (TV-1 to TV-18). Today: one task, read through `GET /api/v1/tasks/{id}` (UI-R10), so a done task shows its PR, runs and history and an unknown id says "unknown task id". Head (state pill, project, id, PR chip and PR state, whole title, shape, model, branch, PR link, head SHA; a fix task of a red base adds `fixes red main after #<n>`, UI-30), stage bar (Queued, Working, verify, Checks, Merge, Done; UI-T12), Now box (run time, context, tokens, last sign of life, "Waiting behind this", the actions, an open question answered in place), then the sections as one [anchored accordion](#anchored-accordion-scenarios-ui-r51-to-ui-r53) (UI-R52), all closed at first and one open at a time, each head with its summary line: **Activity** (last five events, 24 h clock, relative time with the absolute as tooltip; reports folded into one line), **Checks and evidence** (verify block and evidence panel), **Task text** (the prompt and "Edits (n)"), **Details** (id, revision, shape, model, branch, runs; "Decisions: none" without decisions); with decisions the section **Decisions (n)** comes first (UI-R54). `#task/<id>?section=<decisions|activity|checks|text|details>` opens that section; an unknown one opens nothing. Forge links (UI-29, `forgelinks.js`): with the task read's `forge_links` the branch, the PR and `head <short sha>` of the latest verdict are links in a new tab, as are a SHA of `known_shas` (short or full) and the task's own `PR #n` inside an event detail; the text stays as it is, other hex-like words stay plain, and without `forge_links` everything stays plain text. It reads the task once, then follows `GET /api/v1/events?task=<id>&after=<last seq>`: events are appended, and a run, question or state event reads the task again (UI-R08). On a phone a row opens it and back returns to the list at its scroll position. From 700 to 1099 px it is the right column beside Now (UI-R18): selecting a row there updates the column and the route, focus moves to its heading, back returns to the previous selection. |

The agents list (`#agents`) and the agent page (`#agent/<run>`) with screen, prompt box, dialogs and takeover are
specified, not built: [agent-ui](agent-ui.md).

Specified, not built, and placed by the [target](#target-inbox-work-report-ask-approved-2026-12-22-not-built): the Settings view is `#system/settings` and the reason of a
waiting item is the Inbox line "Why it is yours" ([autopilot](autopilot.md), views in its
[concept](../mockups/autopilot/concept.md)); the daily digest is the block "What happened without you" of `#report`;
a rescue (operator run) is an entry of `#report/log` and of its task, its settings a card of `#system/settings`
([operator-run](operator-run.md), approved 2026-12-21); the bottleneck ranking is "What would make it faster" on
`#report` and `#report/causes` ([mockup and rules](../mockups/bottlenecks/README.md), approved 2026-12-22).

### Worker decisions (`GET /api/v1/decisions` and the task read)

Worker decisions are read-only in the web UI (owner decision 2026-12-17, fanin-1063/fanin-1064): a worker decides by its recommendation, writes the decision into the spec in the same PR, and the merge of that PR confirms it ([owner](owner.md#worker-decisions), OA-96..OA-99). The browser derives nothing: the snapshot carries no decisions; the log reads `GET /api/v1/decisions` and a task page reads `decisions[]` and `decisions_summary` of `GET /api/v1/tasks/{id}`. There is no Open list, no Confirm, no Accept all, no count, and no Decisions nav link, tab or badge (UI-R19).

**State words and colours (UI-R54).** No amber: amber means a task waits for you. A state shows as a dot and a word, never colour alone:

| State | Word | Colour |
|---|---|---|
| `confirmed` | "confirmed on merge" ("confirmed by you" when `resolved_by` is `owner`, a legacy confirm) | `--s-done` |
| `pending` (and legacy `open`) | "goes in with PR #n · confirmed when it merges" ("its PR" without a number) | `--s-queued` |
| `void` | "void · the task ended without a merge" | `--s-queued` |
| `overturned` | "overturned · follow-up <id>" ("the worker was told" without a follow-up) | `--s-paused` |
| `pending` and `spec_missing` | "Not in the spec yet: the review blocks PR #n until it is" | `--warn` |

**The log (UI-R17).** `#decisions` fetches 50 rows per page (`limit`, `before` = `next_before`), newest first, with the filters `project`, `state` and `q` (case-insensitive over the question, the chosen option and the task id). Filters and search change the rows in place without a page repaint, so focus and caret stay; "Show more" appends the next page and keeps focus in the list. A row: the project marker and task id (a link), the time, the question (600), "→ <choice>", the state mark and one "Open" button to `#task/<id>?section=decisions`. The status line reads "n of N decisions · newest first" (n rows loaded, N matching). An empty filter result says "No decisions match <filters>." with "Clear filters"; no decision at all says "No decisions yet." An unreadable read shows the error with "Retry" and keeps the last rows, marked stale (P6), never "No decisions". The log forgets its rows when the owner leaves the view, so the next visit reads a fresh first page. Filters, controls and rows are at least 44 px high under a coarse pointer and at 1099 px and below; nothing scrolls sideways at 320, 390, 1194 and 1440 px.

**The task's section (UI-R54).** A task with decisions has the level-1 section "Decisions (n)" first in the [anchored accordion](#anchored-accordion-scenarios-ui-r51-to-ui-r53), closed at first, its summary line the API's `decisions_summary` (e.g. "2 decided · in the spec · confirmed on merge #812"); `?section=decisions` opens it. A task without decisions, or a task read without `decisions[]`, has no section and its Details section says "Decisions: none". Each decision: the question (600), "Decided: <choice>", "Why: <why>", a meta line with the state mark, "In spec: <path> · <section>" and the time, "Your correction: …" and "Follow-up: <id>" on an overturned one. The spec link goes to the file on the default branch for a confirmed decision and on the task's branch for a pending one (`forge_links.branch`; the daemon knows no merge commit); without a recorded path it says "In spec · PR #n", linking the PR's files. The section ends with "All decisions in <project> →", a link to `#decisions?project=<project>`. `decisions[].spec_path` and `spec_anchor` are recorded per decision when known; nothing fills them yet, so the PR fallback is what shows today.

A gating task the review holds for a decision missing from the spec shows the daemon's attention (`review_open`) and its reason in the Now box and the gate conditions; it is a watch item (warn border), never in Needs you.

**Overturn (UI-R55), on the task only.** A confirmed or pending decision has a quiet "Overturn…" button; void and overturned ones have none. Step 1 is a form: "What should it be instead?" (a textarea whose draft lives in the drafts map under `decision-<id>` and survives live updates and a reload), the effect as a hint ("Queues a follow-up task in <project> that changes this decision." for a confirmed one, "Tells the worker to change it on PR #n before it merges." for a pending one), Cancel, and "Next: check the effect", disabled while the text is empty, with "Write the correction first." shown beside it. Step 2 is a confirm card: the eyebrow "Confirm", the effect as a question, a preview of the follow-up task or of the message to the worker, Back, and "Overturn and queue task" or "Overturn and tell the worker" (52 px). It sends `POST /api/v1/decisions/{id}/overturn` with `{"text": ...}`. A 401 opens the Unlock dialog ([ADR-0024](../adr/0024-web-ui-confirm-session-cookie.md)) and sends again after the unlock. A refusal (409 when it was overturned meanwhile) shows as "Not done: <API message>" in the card and keeps the text; a network error keeps the draft and turns the button back on. Success shows "Overturned: follow-up <id> queued in <project>." or "Overturned: the correction went to the worker on PR #n.", the page reads the task again, and the decision shows "Your correction: …" and the follow-up link. Cancel and Back return focus to the Overturn button. `fanin overview` prints no decisions (OA-99).

### Board sections (`snapshot.board`)

One `wire.BoardProject` per project in `snapshot.projects`:

| Field | Section | Content |
|---|---|---|
| `done` | Done | `count` of tasks done in the project's current batch and the newest four (`newest`, newest first). The batch starts when the project's oldest open task was created: a task counts when it was last updated at or after that time. A project without an open task has an empty batch. |
| `next` | Next | queued tasks, oldest first; `blocked` is set when a dependency is still open, or with a `reason` (`waits (active PR #<n> of <task>)`) when the project's active PR limit holds it (SCENARIOS CH-8); `reason_class` (`self` or `owner`) says who clears that reason (WD-14). Decision tasks are listed under `decisions`. |
| `waiting` | Waiting on you | tasks in `needs_owner`, `paused` or `failed`; `question_id` names the open question |
| `ready` | Ready for go | gating tasks whose latest `gate_verdict` ([gate](gate.md#verdict-record-scenarios-ui-11)) is ready for the owner's go; `pr` and `verdict` are its PR number and summary, `gate_verdict` the structured verdict and `pr_url` the PR link (UI-11). A gating task whose latest verdict is `unparsed` is not ready: it is listed under `waiting` with the reason `gate verdict unparsed: <error>` |
| `holds` | CI and merge holds | the project's active holds, each with a Lift button (`POST /api/v1/holds/{id}/lift`) and its fix task |
| `decisions` | Decisions | open tasks of shape `decision` that are not already waiting |
| `running` | Running | tasks in `running` that are not decisions, oldest first, each with its latest run: `run_id`, `slot`, `host`, `started_at`; the run fields are empty while no run exists yet, and `pr` is set only when the task continues a PR |
| `gating` | Gating and merging | tasks in `gating` or `post_merge`, oldest first, decisions only when ready, with `pr` and the gate `stage`: `checking` (no verdict, or one that neither waits on the go nor merges), `ready` (latest verdict is `ready`; also listed under `ready`), `merging` (latest verdict is `green` and merges on its own, the owner's go came after a ready verdict, or the task is in `post_merge`). `pr` comes from the latest verdict, else the task, else its latest run's result; `verdict` is the verdict's line (`GateVerdict.Line()`, the stored detail when it does not parse), `gate_verdict` the structured verdict and `pr_url` the PR link (UI-11) |
| `failed` | Failed | `count` of the project's failed tasks and the newest four (`newest`, last updated first), each with its `reason` (latest state detail). Failed tasks stay under `waiting` too |

**Stages (SCENARIOS UI-7).** Every open task is in exactly one of `next`, `waiting`, `decisions`, `running` and
`gating`; `ready` is a subset of `gating` and `failed` of `waiting`. The pipeline view maps them to its columns:
queued (`next`), needs you (`waiting`, `decisions`), running, gating (`stage` `checking` or `ready`), merging
(`stage` `merging`) and done (`done`); the failed list reads `failed`.

### Stats (`GET /api/v1/stats`, UI-R20, UI-R21)

The stats view (`stats.js`), built on [stats](stats.md).

- **URL.** `#stats?range=<r>&project=<a>&project=<b>` or `#stats?from=YYYY-MM-DD&to=YYYY-MM-DD&project=…`
  (`statsrange.js`, UI-R46, UI-R47). The range is a chip (today, 24h, 7d, 30d, month, lastmonth, 90d, all) or one of
  the older 1h, 12h and 2d, which keep working without a chip; from/to are whole days of the browser's zone, `to`
  inclusive, put in order and cut at today. `project` repeats and is a set of `snapshot.projects`, in config order;
  an unknown name is dropped and every project ticked is the same as none (all). Anything else is the default, 24h of
  all projects. A filter change replaces the history entry (`location.replace`) and paints at once.
- **Reads.** One `GET /api/v1/stats/view` per filter ([stats](stats.md) "Stats API", SF-44): the summary, the health,
  the breakdowns `merged`, `ci_red_ratio` and the arbiter measures by project, `slot_utilisation` by host, `tokens` by
  model, `tokens_per_merge`, `first_review_ready_ratio` and `runs_per_merge` by model and by size, `token_cost`, `cost` and `data_from`, kept for 60 s per filter and shown while a newer read runs. A rolling
  range sends `range`; This month, Last month, All and Custom send `from` (local midnight as an RFC 3339 instant with
  the browser's offset) and `to` unless it lies in the future (then the window ends now); `tz` is the browser's IANA
  zone, left out when it is UTC; then each `project`. All starts at the view's `data_from` once one answer named it,
  400 days back before that. A failed read clears the numbers and shows the cause with Retry (fail closed); a 401 asks
  for sign-in. The compare, learn and lessons cards read their own route with the set's one project, or all for a
  larger set; learn and lessons then keep the set's projects only.
- **Layout.** A head ("Stats", the window's from and to, the projects), the toolbar and a clip notice, then the cards.
- **Range control (UI-R46).** A segmented control (`aria-pressed`) that wraps: Today, 24h, 7d, 30d, This month, Last
  month, 90d, All and Custom. Custom (`aria-haspopup="dialog"`, `aria-expanded`) opens from 700 px a popover with the
  presets beside two months and the typed fields From and To (inclusive), below 700 px a bottom sheet with the presets
  as a grid of four and one month. Weeks start on Monday; a day before `data_from` and after today is disabled
  ("…, no data"); the first click picks a day, the second the other end; Show applies ("Show 20 Nov – 2 Dec 2026"),
  Cancel, Escape and the scrim close it, and focus returns to the button that opened it. Below 700 px the chips are
  one row of four equal buttons: 24h, 7d, 30d and More, which names the chosen preset or the days when one is chosen
  and opens the sheet. A window that starts before `data_from` gets the notice "No tokens were recorded before <day>.
  The range counts from there." instead of zeros; All never does.
- **Projects (UI-R47).** One Projects button on every device: "All projects", the one name, or "N projects" with
  their colour dots and a count badge. It opens a checklist (a popover from 700 px, a bottom sheet below): All
  projects, then each project with its tokens in the range (`cost.every_project`), 44 px rows with checkboxes. A tick
  applies at once and keeps the focus on it; from All a tick picks that project alone; the last ticked project cannot
  be cleared; All resets. Done (the sheet: "Show 2 projects") and Escape close it and return focus to the button.
- **Tables (UI-R49).** Below 700 px every table of the view and its drill-down is a list (`.stats-stack`): no header
  row, each cell carries its column name. Nothing on the page scrolls sideways at 1440, 1194, 390 and 360 px, also
  with a panel open; the view has no `data-hscroll` element.
- **Cards.** Then six headline cards in this order: Merged PRs, Cycle time p50 (sub line
  p85), First review ready, Zero-touch merges, Tokens per merged PR (with the USD equivalent), Slot utilisation. Each
  card shows the value, the target ("Target ≤ 45 min", "Target ≥ 60%", "Target 35–80%"; absent without a target) and
  the status as `data-status` plus a dot and a word (on target, target missed, worse than before, too little data).
  The **Throughput** card has the total and one row per project with its colour, a bar and the count, sorted by count,
  zero-merge projects last; a project set keeps only its rows. The **Flow** card has lead time p50, cycle time
  p50 and p85 and the service level expectation of the summary's `sle`.
- **Cards (UI-R21).** Below throughput and flow, five cards that show only what the stats API serves (the mockup's
  nudge, blocker, phase, comparison and heatmap cards need data the API does not have yet). Each number is a line with
  label, value, target and status. **Utilisation**: slot utilisation and one row per host (busy share, bar on a 0–100%
  scale). **Quality**: first review ready, red CI on PRs and red CI by project (a project above the target has a red
  bar). **Tokens**: tokens and tokens per merged PR with the USD equivalent at list price, and tokens by model with USD, then "Per merged PR": a table of PRs, median and p90 tokens per PR for all, each project and each model, and the merged opus tasks "likely solvable by sonnet" (SF-50); it reads `token_cost` of the same view answer.
  **Routing** (SF-62): a table by worker model and one by task size class (S, M, L first), each with first review
  ready, runs and tokens per merged PR; a missing figure is "–". Below 700 px each row is a list of labelled cells
  without a header row.
  **Autonomy**: zero-touch merges, real owner questions, runs per merged PR. **Health** (`health`, not drillable):
  "Up to date" or "Catching up", a facts-version mismatch, one line per gap (`events_behind`, `unpriced_tokens`,
  `stale_facts`, `legacy_facts`, `no_capacity`, each with its count; `no_prices` and `busy_unknown` as a sentence
  without one, SF-72) or "Nothing limits these numbers", and the 30-day
  coverage of each measure below 100%. Breakdown rows sort by value, largest first.
  A figure without a target reads "not judged", with no status dot and no coloured top border (SF-72).
- **Cost section (UI-R48).** After the cards, from the view's `cost` ([stats](stats.md) "Cost"): three tiles, Paid
  (solid, the green tag "real spend", "$200 / month, prorated", for a set "their share of …"), API equivalent (dashed
  outline over the hatch, tag "hypothetical", "at list prices, not charged") and Value ("×4.0", "$450 not paid"); they
  are never summed. Without a fee Paid and Value are "–" with "no subscription in this range" and "no fee in this
  range", never $0. A line with merged PRs, ledger rows, tokens and per merged PR paid and API. Then the trend (hatched
  bars of the API equivalent stacked by model in the chart ramp, the paid fee as a green line; each bar is a button,
  Enter or a click fills the readout with its numbers and a link to the tokens drill-down, again clears it), the
  subscription limits now (a meter per window of each worker kind; an unknown reading says so and shows no meter; the
  note that no history exists), by project and by model (API, paid, per PR; a model's bar is its cost split by token
  kind), tokens by kind against their cost, the 10 most expensive tasks (task link, project, runs, tokens, API, paid,
  outcome or "not finished"), the prices used with their checked day and the subscription line, and a footnote:
  counted since `data_from`, the unpriced rows left out, cache writes priced at the 5-minute rate, the whole fee
  counted as fanin's. `statscost.js` and `stats.css` hold it.
- **Compare card (UI-R24).** Card before the lessons memory: marker select (newest first), window select (default 7d), the pills "N h before"
  and "N h after", and a grid Metric | Before | After | Change from `GET /api/v1/stats/compare` with `n=` per side,
  USD for tokens, "within noise" under 5% (`COMPARE_NOISE`) and "too few runs" on `too_little_data`; a change in the
  better direction is green, the worse red. It has its own cache and failure: an unreadable answer shows its cause in the card only.
- **Lessons memory card (RC-14).** Last card: per project from `GET /api/v1/stats/lessons` (narrowed by the project
  filter, not by the range) a subhead "<project> · <n> chars", the outcome counts (added, strengthened, malformed,
  rejected, evicted) and one row per entry, most-hit first: cause pill, rule, hits, PR, task and id, then the fields
  it has (why, trigger, bad and good as preformatted text, check). It is read-only; the hint names
  `fanin lessons rm <project> <id>`. Own cache and failure like the compare card; no memory says "No lesson stored yet."
- **Drill-down (UI-R21).** Every number of a measure (headline cards, throughput total, flow values, card lines) is a
  link to `#stats/<measure>?<filter>`. It reads `tasks?metric=<m>` with the filter's parameters (kept
  60 s) and lists the tasks behind the number, worst first: task (a link to `#task/<id>`; a ledger row without a task
  reads "No task"), project, value (USD beside tokens), samples, and a sum line ("3 tasks, 9 samples"). Slot
  utilisation has no task list: its drill-down lists the hosts (`breakdown?by=host`: busy share, slot hours). From
  1100 px the drill-down is a drawer (`role="dialog"`, labelled by its title "Cycle time p50: 40 min") over the view,
  with a scrim; the title takes focus, Escape, the scrim and the close button leave it, and focus returns to the link
  that opened it. Leaving goes back in history when a link of the page opened it, else replaces the URL with
  `#stats?…`. At 1099 px and below it is a page of its own with "← Stats" and the same content (*target D45: the up link "‹ Stats"*). States: loading
  (`aria-busy`), "No task contributed to this number in the range", the read error with Retry. An unknown measure
  (`#stats/bogus`) is replaced by `#stats?…`.
- **States.** While the first read runs: skeleton cards (`.stats-loading`, `aria-busy="true"`, no shimmer with reduced
  motion). Nothing finished in the range (every measure but slot utilisation without samples): "No finished work in
  this range" with "Show 30 days, all projects". Six cards in a row on a wide screen, fewer as it narrows (no breakpoint of its own), 2 on the phone; no sideways
  scroll at 390 px. All styles go through classes and the CSSOM (CSP: no inline style).

### Deploy status (scenario UI-R59)

Mockup: [deploy-status](../mockups/deploy-status/index.html). The view `#deploy` (`deploy.js`) is read-only: it has no button, because a deploy stays with the owner and the self-deploy command. One `.card.deploy-view` lists rows (`.deploy-row[data-row]`):

- **Running fanind** and **Deployed**: the running build commit and `snapshot.deploy.deployed`, 12 characters.
- **Main head**: `head` and `title` of `GET /api/v1/deploy/main` ([api](api.md)) with a chip: *up to date* (`data-state=current`) or *n merges behind* (`behind`, n = `snapshot.deploy.pending`).
- **CI of main**: the chip `green`, `red`, `running` (pending) or `unknown`; a red head names its failing checks. An unreadable forge (502) shows `unknown` with the API's message, never a verdict.
- **Last deploy**: `snapshot.deploy.deployed_at` as local time and "n h ago"; "not recorded" before the first deploy that stamped it.
- **Self-deploy**: from `snapshot.drain`: *Not draining*; *Draining* with "waiting on n in flight" (the verifying runs and the activity leases) and the drain's `until`; *Ready* when it drains and nothing is in flight, the state `fanin deploy ready` answers ready for.

A second card, **Merged, not deployed**, lists `snapshot.deploy.pending`: the task (link `#task/<id>`), its title (`pending[].title`: also of an archived task; a task the store does not know has none and the row shows nothing in its place), its merge commit and its live runs; a long title wraps; empty it says "Nothing waits for a deploy.". Without `self_deploy` (404) the view says self-deploy is off and how to set it: setting `self_deploy` needs a restart of fanind. The main read is repeated at most every 30 seconds while the view is open. No element scrolls sideways at 360, 390 and 1194 px (UI-R45).

### Hosts (`snapshot.hosts`)

- The daemon reads the hosts through `api.Config.Fleet` (`Hosts(ctx)`). Without a fleet the list is empty: the Hosts
  tab and nav link stay hidden, and `#hosts` shows "No hosts reported" with the cause (no fleet view) and the next
  step (add a host to the fleet config and reload it), never "No host data" (UI-23). fanind always wires the fleet, so `local` is listed at least; the local host shows its
  hostname and "this host", an observe-only host "observe only" (UI-24 to UI-26).
- A host the fleet could not read has `warning` set and no workers: the view shows one warning line for it, and
  the other hosts are listed as usual. A fleet that fails as a whole fails the snapshot (500); an unreadable answer
  is never an empty list.
- Workers are ordered waiting-on-owner first, then managed before owner sessions, then by agent name. The view
  groups them as *Managed workers* and *Owner sessions*, and inside each by project (`hosts.js`): a row names the agent,
  its kind and the task's model (from `snapshot.tasks`) and links to the task route (`#task/<id>`, UI-R10). A
  reachable host without workers says "No workers running on this host."
- Each card shows the load: `used` of `capacity` slots with a bar, and the projects on the host (UI-9, fields in
  [api](api.md#host)). A host without projects shows "no slots" and an empty bar; `used` above `capacity` fills
  the bar and marks it. An unreachable host keeps its load and project lines, is marked *stale* and says when it
  was last seen ("never" without `last_seen`) and shows its warning; the other cards are unaffected. The load reads
  "n of m slots" (UI-23); the card uses the type scale and tokens of UI-R14 and sits under the tab bar of UI-R13.

#### A host's load (UI-38 to UI-41)

With `placement.load` observe or enforce each card also shows the keeper's `load` block ([api](api.md#host-load)); with `off`
the card is as above. `hostload.js` maps it, the views only print:

- A chip next to the name: *Has room*, *Full*, *Settling* (room with starts still charged), *No reading* or *Unreachable*
  (the host is not reachable or its health `state` is not `up`). A `state` the view does not know is *No reading*.
- The keeper's `sentence`, then Load, Memory (bytes and percent), Disk and Workers, each next to its limit; a number the
  reading lacks is not shown.
- "Holds 4 tasks since 14:02" with each task linked to its route; with `mode` observe "Would hold 4 tasks since 14:02". The time
  is the browser's local time.
- The age of the reading ("Reading 12 s old"), or "No reading yet".
- The Queue view shows the chip "host A full" on a task whose id is in a host's `held_tasks`, in enforce mode only; in
  observe mode no task is held and none has a chip. The Projects header and the phone and tablet project card show "top" for a top-ranked project and nothing for
  a normal one. The queue chip is "host A full" or "host A no reading" and never appears for a host with room.
- No element scrolls sideways at 360, 390 and 1194 px.

#### An idle host (UI-42 to UI-44)

While `hosts[].idle` is set ([api](api.md#host-idle)), the card shows one line directly under the slots and their bar,
above the load block, in every `placement.load` mode. `hostload.js` renders it:

- The line is the daemon's `sentence` as it is, in the attention tone (`--warn`); the view builds no text of its own and
  computes nothing from the other fields.
- With `task` set, the first place the ID stands as a whole word in the sentence links to that task's route, also a task
  of another project. The link has a 44 px high touch area that adds no height to the line. A sentence that does not
  name the ID stays plain.
- Without `idle` the card has no element and no space for it. The line takes its space inside the card and wraps there;
  nothing scrolls sideways at 360, 412, 744, 768 and 1280 px.
- A `host_idle` event is a snapshot refresh type like `host_load`, so the line changes without a reload.

### Gate object (`tasks[].gate`)

Every task in `gating` carries `gate`, built by the daemon from the stored gate reading and the snapshot's own facts
([gate](gate.md#gate-phase-scenarios-gh-84-to-gh-90)); a task in any other state has none (SCENARIOS GH-84). The task
state stays `gating`; a view shows `gate.word` and `gate.sentence` as they are and never derives a phase itself.

| Field | Meaning |
|---|---|
| `phase` | `undriven`, `waits_go`, `unreadable`, `being_fixed`, `catching_up`, `ci_runs`, `review_runs`, `held`, `merge_turn` or `merging`, the first that holds in this order (GH-85) |
| `word` | the phase in plain words: "Nothing drives this", "Waits for your go", "Gate unreadable", "Being fixed", "Catching up with main", "CI runs", "Review runs", "Held", "Waits for merge turn", "Merging" |
| `sentence` | what the task waits for, with numbers, the head (7 characters) and the cause: "CI runs on abc123d: 9 of 12 green, test and e2e still running. Usually green after 13 min, about 6 min left." |
| `waits_on` | `owner`, `worker`, `fanin`, `forge`, `ci`, `review`, `hold` or `merge_turn` |
| `since` | when the phase began |
| `head` | the PR head the last gate read saw; empty before it |
| `base` | `state` (`up_to_date`, `behind`, `conflict`, `unknown`) and `behind` (the commit count when known) |
| `ci` | `state` (`running`, `green`, `red`, `none`, `unknown`), `green` and `total` checks, `open` and `failed` names, `usual_minutes` (only with history) |
| `review` | `state`: `runs`, `ready`, `adopted`, `not_ready`, `none` or `unknown` |
| `turn` | `state` (`none`, `queued`, `next`, `merging`), `position` and `ahead` (the task before) when queued |
| `eta` | when CI is usually green; only in `ci_runs` with the project's CI history (GH-90) |

Rules: an unreadable gate is `unreadable` with the cause in the sentence, never a green-looking phase (GH-88); a
review whose state the gate cannot read is `unknown` (GH-89); the sentence carries the "min left" of the snapshot's
time, so it is rebuilt with each snapshot.

### Gate phase views (SCENARIOS UI-32 to UI-36)

The owner approved the mockup [gate-phase](../mockups/gate-phase.html) on 2026-12-14; it is binding (its check
counts, ETA and PRs are illustrative). The views draw `tasks[].gate` and nothing else: the page maps the phase to a
style (`GATE_STYLES` in `pipeline.js`: pill colour, warn border, time-split bucket) and never derives a phase.

- **Pipeline node (UI-32).** The pill says the daemon's `gate.word` in the phase's colour; the sub line is made of
  `gate` too: while CI, the review or the merge turn is what it waits on (`waits_on` `ci`, `review`, `merge_turn`) the
  numbers ("9/12 · about 6 min · review ready", "in line behind #605"), otherwise the daemon's sentence. A gate with
  an `unknown` CI or review shows the sentence, never numbers. Amber (the `stuck` ring) is only `undriven` and the
  owner's go; `being_fixed`, `unreadable` and `held` carry the warn border; every other phase is calm.
- **Gate state unknown (UI-33).** A gating task without `gate` shows the pill and the sub line "gate state unknown"
  in the gating colour with the warn border, and its Now box says so. It never shows "waiting for the gate" and never
  a ready or green look.
- **Task page and drawer (UI-34).** The Now box shows the sentence in bold, the four-step condition bar (up to date,
  CI, review, merge turn; a step is past, current, failed or ahead by its state), the condition rows with the open and
  failed check names and the usual CI minutes, the phase's age and the head, and on the task page "Where the time
  went": a bar and legend of the span of each `gate_phase` event up to the next one (the last up to now), summed
  into worker fixes, CI and catching up, review, other waits; hidden with fewer than two phase changes. A
  `gate_phase` event in the activity list shows its phase word (the start of its detail) as the pill in the phase's
  colour, not "gate phase".
- **Phone (UI-35).** Now lists a gating task under Running with the phase word as its state word and its colour; the
  phone row of the pipeline shows the same word as its pill and the gate line under it. Check names and sentences
  wrap inside their box (`overflow-wrap: anywhere`); at 700 px nothing scrolls sideways.
- **Nothing drives this (UI-36).** A task with `attention.kind` `undriven` is an owner item: pill "nothing drives
  this" (amber), listed under Needs you and in the review pass. Its Now box says what the daemon saw last
  (`undriven.detail`), how long it was quiet (`undriven.since`) and how many open tasks it holds up, and carries one
  confirm button for the repair `attention.repair` names (`take_report` "Take the report · check the pull request", `retry_gate`
  "Check the reported pull request again", `resume` "Start a new run"), which posts `POST /api/v1/tasks/{id}/repair`; the daemon
  runs exactly that repair, so no second button is drawn. A refused repair (HTTP 409) shows its message in the notice
  line and leaves the box as it was.

## Anchored accordion (SCENARIOS UI-R51 to UI-R53)

The rule of [design concept section 5](../design-concept.md#5-interaction), built in `disclosure.js` (owner
2026-12-17, variant D of the canvas "Mobile panels that keep orientation", D36). It serves the Projects cards
(`pipeline-phone.js`) and the task page sections (`taskpage.js`); Now sections, Queue chains and Details, Hosts cards
and Stats groups follow, one task each.

- **State.** Per scope (`projects`, `task/<id>`) the module keeps the open level-1 key, the open level-2 key, the scroll
  saved when the first item opened, the head that was closed last (its ring) and per item the summary it last showed
  open. A view calls `discSync` with its items before it draws them, then `discHead`, `discBody`, `discBar`,
  `discMark` and `discCollapse`. Every repaint goes through the render shell, which gives the head its focus back by
  id; nothing is reset by a live snapshot.
- **Projects.** All cards closed at first. A card opens on Running, else In gate, else Waiting (the first with
  entries); Done never opens by itself. The four lists are level 2 with "<label> · n" and, closed, one line: the first
  title, for Waiting the queued reason line (`queuedWhy`). An empty list says so in one line ("Nothing runs.", "No PR
  is in the gate.", "Nothing waits.", "Nothing is done yet."; "Nothing runs while the project is paused."). The rows
  that need the owner or are being fixed stand above the lists, never folded. Waiting folds each chain into one row
  (a tap lists its members, remembered per project) and lists the first five single tasks, then
  "n more · Open in Queue →". The context bar reads "‹ Projects", the project in its colour, "<project> · <list>" and
  the chips "Running n", "In gate n", "Waiting n", "Done n". A closed card whose counts changed shows "Changed: <the
  counts>". Until the project page of D26 is built, the card opens in place here; the project page then replaces
  the in-place open and this module stays for the task page and the other views.
- **Task page.** The owner card or Now box stays open above the four sections; the bar reads "‹ Sections", the task id
  in its project's colour, "<id> · <section>" and the four section chips. From 1100 px the same one-open rule, no bar.
- **History.** The first level-1 open pushes one entry (same URL, `history.state.disc`), a switch of item or list
  replaces it, a close takes it back with `history.back()`. A `popstate` on the scope's view whose state does not name
  the open item closes it like Back.
- **Failure paths.** A snapshot that cannot be read keeps the last data with the stale band, the open item stays and
  its `data-act` buttons are disabled (P6). An open item gone from the snapshot closes and focus goes to `main`. A
  deep link that names an unknown card or section opens nothing and shows no error.
- **Tests.** `scripts/render/disclosure.test.js` (UI-R51 to UI-R53), `a11y.test.js` (axe with a card and a section
  open, heads and bar named), the render shots `projects-*` and `task-*` of `shoot.js` at 390x844, 360x780 and
  1194x834 in light and dark, and `projects-large-waiting` within the phone height budget.

## Projects view redesign (replaced by the target)

The owner approved the mockup [projects-view](../mockups/projects-view/README.md) on 2026-12-13. It was not built,
and the [target of 2026-12-22](#target-inbox-work-report-ask-approved-2026-12-22-not-built) replaces it: the collapsed cards are the project cards of [Work](#work), the
open card is the [project page](#work), and the bottleneck sentence is the [blocker sentence](#blocker-sentence).
Three of its API needs stay and are added by the build task that first draws them: `waiting.root_state` (`running`,
`in_gate`, `being_fixed`, `asks_owner`, `paused`, `waiting`) beside `waiting.root`, `project_info[].last_merged_at`, and
a stored title without a "Title:" prefix.

## Queue view (SCENARIOS UI-R30, UI-R31, UI-R32, UI-R33, UI-R34, UI-R35, UI-R36)

`queueview.js` (styles in `queue.css`; drag in `queuedrag.js`, its pure drop planning in `queueplan.js`); the
[concept](../mockups/queue/concept.md) has the approved design. It reads `GET /api/v1/queue` (CH-47) once per snapshot: a new snapshot reads again,
an unchanged one reuses the answer. A failed read shows "The queue could not be read: <cause>" with Retry, never an
empty list.

- Order per project, never global: the running, gating and merging tasks of the snapshot first (pill with the state),
  then the ready entries (`position` > 0) in the order the API gives, numbered `#<position>`. Each row: place, id,
  title (a link to `#task/<id>`), `high`, `fix lane`, `lane <name>` (the entry's `lane`, or the running task's, in a
  `serial_parallel: lanes` project, CH-68) and `overlap` chips, and why it waits (`wait.short`, the `text` as
  title; an `owner` class in the warn colour; no wait reads "starts when a worker slot is free").
- Waiting entries (`position` 0) fold under the row of `wait.blocked_by` (else the first `after`): a button "n waiting
  behind" with `aria-expanded`; open, the rows follow indented, 12 px more per link inside the chain (up to 3). A
  dependency that is no row of the view gets a head row "behind <id>" with its title and state when the snapshot
  has it (failed, needs you), else "not in the queue" (done elsewhere, another project). Open all and Fold all set every fold of the projects shown; folds live for the page session.
- Filters: project, state (running, ready, waiting) and priority (normal, high: `low` is not offered) are the URL
  query (`#queue?project=p&state=ready&priority=high`), so the entry links carry them. Search over id and title is
  kept per page session. With a filter or a search on, a row shows when it matches or when a waiting row under it
  matches; such a context row is dimmed (`.ctx`) and its fold opens on the matching rows. `/` focuses the search.
- Projects without a row are left out; the project head shows `slots of max_parallel slots` and `paused`.
- Phone and tablet (1099 px and below): a "← Now" link (*target D38: none, the view is Work, Next*), search full width, the filters behind a "Filters" disclosure,
  Open all and Fold all side by side; rows wrap to two lines (place, title, marks; reason, fold) and every target is at
  least 44 px; no sideways scroll.
- Entry points: the Pipeline's open queue block ends with "Open in Queue →" (top right of the block, last in Tab
  order), the phone card's open queued list too; both go to `#queue?project=<p>`. A queued task's page shows
  "pick #n" first in its meta line, linking the same.

### Row actions, details and Undo (SCENARIOS UI-R31)

Every row but a "behind" head has an **Actions** button (`aria-expanded`); it selects the row (`aria-current`) and opens
one action bar under it, a second press closes it. A ready row's bar has Top, Up, Down, a priority toggle (High or
Normal, never `low`), "Move before…" (the other ready tasks of the same project, so another project is never
offered) and Details; a running, gated or waiting row has Details only. Every command is a queue batch,
`POST /projects/{p}/queue/batch` ([api](api.md), SCENARIOS OA-61), of one op: a move (`top`; `before` the ready task
above for Up; `after` the one below for Down; both are the nearest ready task on the same side of the fix lane edge
("Chains travel along" below), stepping past a task of the other side; `before` the chosen one) or a priority. A move takes the task's chain
along (see "Chains travel along" below), as further ops of the same batch.

- **Preview.** Each button names the pick position it leads to ("Top → #2", "Down · stays #3"; a button with no
  neighbour is disabled), computed from the queue data alone: a task moves inside the ready order but never past the
  lanes before its own (fix lane, then high, then the rest), a priority change lands behind the lanes before the new
  one and by rank inside it. After the command the queue is read again; the effect line states the real position.
- **Effect line and Undo.** Under the row: "q3 moved to pick #2 (was #3)", "q1 keeps pick #2", "q3 is now high: pick
  #2 (was #3)" (`role=status`). A toast (`#qv-toast`, bottom right; above the tab bar on a phone) repeats it with Undo
  and Dismiss; it stays until used, dismissed or replaced. Undo sends back the inverse batch the API answered (old
  priorities, each moved task `after` its old predecessor), guarded by the queue revision the change left; the view
  computes no inverse itself. When anything else changed the project's queue meanwhile (a task started, was added or
  moved), the API answers 409 `stale` and the row shows "Not undone: the queue changed since this move (a task
  started, was added or moved). Check the new order and move again."; nothing moves. An undo has no Undo.
- **Refusal.** A refused command (409 other project, not queued, ...) shows "<id> was not changed: <reason>" under the
  row, which stays where it was; no toast.
- **Slide.** The moved row slides from its old place to its new one (FLIP, 200 ms, Web Animations, `data-flip` while it
  runs); under `prefers-reduced-motion: reduce` it jumps.
- **Details sheet.** Details opens a non-modal `<aside class="qv-sheet">` for the selected row (project, state, pick,
  priority, rank, why it waits, what it waits for, marks, link to the task page) and Close shuts it; the list stays
  usable and selecting another row updates it. From 1100 px it is a sticky right panel (22 rem) beside the list; at
  1099 px and below it sits below the list in the page flow, at most half the viewport high.
- **Keys** (not in a field): `j`/`k` select the next or previous row, `Alt+↑`/`Alt+↓` move the selected ready row up
  or down, `t` top, `p` priority toggle, `Enter` details, `z` undo the last change, `/` search, `→`/`←` open or
  fold the chain of the selected row (`←` on a waiting row folds its head and selects it; no command is sent), `?` shows
  or hides the shortcut help. With Ctrl or Meta, in a field or on another view the keys do nothing, so they never
  clash with the review pass (its own keys apply only while it is open) or the global Escape.
- **Shortcut help** (SCENARIOS UI-R33). `#qv-keys`, a `<details>` under the filters ("Keyboard shortcuts (?)"), lists every
  key above; its summary is 44 px on the phone.
- Phone: Actions, bar buttons, the move select and the toast buttons are at least 44 px; the bar wraps, nothing
  scrolls sideways.

### Chains travel along (SCENARIOS UI-R36)

The toolbar has a checkbox **Chains travel along** (`#qv-travel`, on by default, kept for the page session). While it is
on, every move of a ready task (Top, Up, Down, Move before, `Alt+↑/↓`, `t`, a drop) takes the waiting tasks folded under
it along: the batch holds the task's op, then one op per chained task, `after` the previous one in fold order, so the
chain stays right behind its head by rank. A chained task on the other side of the fix lane's edge from its head is left
out and keeps its place; no move crosses that edge, so Up, Down, Move before, the Queue… confirm's task list and a drop
inside a chain offer only tasks on the same side. A drop into another lane gives the chained tasks the new priority too; the
priority toggle (High/Normal, `p`) changes the task alone. The effect line ends "with its n chained task(s)"; Undo
sends back the inverse batch the API answered, which puts every moved task back. Off, a move sends the task's op alone.

A move of 6 or more tasks (the task and its chain, `CHAIN_CONFIRM_MIN`) is not sent at once: the row gets an inline
confirm bar (`.qv-chain-confirm`, never a dialog) "Move <id> and the n tasks chained to it (m in all) to pick #k?" with
"Move m tasks" and Cancel; Cancel sends nothing and returns focus to the row's Actions button. Selecting another row
closes it. On a phone the bar wraps and its buttons are at least 44 px.

### Drag and drop (SCENARIOS UI-R35)

Pointer events, so one code path for mouse, touch and pen. Every ready row outside the fix lane and every waiting row
has a grip (`.qv-grip`, `⠿`, `aria-hidden`: the keys and the action bar are the accessible way to move). A mouse drags
from the grip or from the row's plain parts (not its link or buttons); touch and pen only from the grip, which has
`touch-action: none`, so a swipe anywhere else on the row scrolls the page. A drag starts after 4 px of movement; a
press without movement stays a click.

- **Ghost and pill.** The row leaves its place (`.qv-lifted`) and a copy of it (`.qv-ghost`, fixed, `aria-hidden`)
  follows the pointer. Its pill names the effect: `#6 → #2 · normal → high · passes 4` (`lets n pass` downwards,
  `+n chained` when the chain travels along; a waiting row: `#3 → #1 in the chain of n1`); it sits above the ghost and
  below it when the ghost is near the top of the screen.
- **Gap and live numbers.** The other rows of the list slide apart (translate, 150 ms) so a gap opens where the task
  would land; their `#n` show the pick positions the drop would leave. The drop position is the gap between the rows
  whose middles are above and below the pointer, measured once at the start, so the auto-scroll does not shift it.
- **Lanes.** While dragging, the ready rows carry their lane (`data-band` fix, high, normal) as a coloured edge and the
  first row of each lane a label; the lane the drop would join is tinted. A gap next to a row of the task's own lane
  keeps the lane; a gap between two other lanes joins the less urgent of them. Joining high or normal changes the
  priority (op `priority` plus a place `before` the next task of that lane, else `after` the last one); dropping above
  the fix lane opens the fix lane confirm (UI-R34, UI-R44) on the row and sends nothing until it is confirmed.
- **Auto-scroll.** Within 56 px of the top or the bottom of the viewport (on a phone: of the tab bar) the page
  scrolls, faster the closer the pointer is, as long as the drag lasts.
- **Refused targets.** Another project ("the order is per project and o is another one"), a running or gated row or the
  space above it ("running and gated tasks stay on top"), for a waiting row anything outside its chain ("it waits in
  the chain of n1 and stays there"), a place before a task it waits for ("it waits for w1, so it cannot go before it")
  or behind one that waits for it ("w2 waits for it, so it cannot go behind w2"). Over a refused target the ghost turns
  red (`.no`), the pill shows the reason and the gap closes; dropped there, the ghost slides back to the row's place
  (200 ms, `data-snap` while it runs) and the row shows "<id> stays where it was: <reason>." Nothing is sent.
  `Escape` or a cancelled pointer ends the drag the same way without a message; a drop on the old place sends nothing.
- **Drop.** A valid drop sends one queue batch (as the row actions do, so the 6+ confirm, the effect line, the Undo
  toast and the FLIP from where the ghost was apply). A waiting row's drop is one op `before` the next task of its chain
  (else `after` the last); its effect line names its new place in the chain.
- **Repaints.** From the press on a row (before the drag lifts, UI-R35) until the drop or the release, repaints wait (`holdRender` in `app.js`), so a live update cannot replace the pressed row; the last one asked for runs at the end.
- **Reduced motion.** Under `prefers-reduced-motion: reduce` the rows jump instead of sliding and the ghost is removed
  at once instead of sliding back; the ghost still follows the pointer.

### Fix lane (SCENARIOS UI-R34, UI-R44)

One action, `fixlane.js`, on every task the owner may take into the fix lane: the Now box's action row of the task
page (`#task/<id>`, also the phone pipeline's detail, since a phone row opens the task page), the desktop pipeline
inspector (`pipeNow` in `pipeline-drawer.js`) and the action bar of a ready or waiting Queue view row. The review
walk (Needs you) does not offer it; its cards keep one row of owner actions.

- **When.** `fixLaneMode(task)`: a `queued` task (a blocked one, waiting on `after`, and a parked one, waiting on the
  PR limit, are queued too) or a `paused` task outside the fix lane shows **Fix lane…**; one already in the lane that
  waits (`fix_lane`, no `start_now`) shows only **Start now…**; a lane task with `start_now`, and every running,
  gating, merging, owner-bound, done, failed or canceled task shows nothing. The Queue view reads `fix_lane` from the
  queue entry or the snapshot task and `start_now` from the snapshot. The button's accessible name is "Take <id> into
  the fix lane…" or "Start <id> now…".
- **Confirm.** The button opens an inline confirm bar right under the action row (never a sheet or dialog): "Take <id>
  into the fix lane? It goes ahead of high and normal tasks. This cannot be undone." (Start now: "Start <id> now? It
  starts at the next pass, past the serial limit and a full fix lane. This cannot be undone."), a reason field
  (required: the go button stays disabled until it holds a non-blank text; Enter in the field confirms), the checkbox
  **Start now (past the serial limit and a full fix lane)**, checked by default (absent in the Start now mode, which
  always sends it), the go button **Into the fix lane** or **Start now**, and Cancel, which sends nothing. One confirm
  is open at a time. There is no Undo.
- **Send.** `POST /tasks/{id}/expedite` with `{reason}` plus `now: true` when start now is on. While it is in flight
  the field, the checkbox and the buttons are disabled, so a double press or a second Enter sends one request.
- **Refusals** stay in the open bar as an alert line "<id> was not changed: <cause>" with the API's message: 409 (not
  expeditable), 400 (no reason) or an unreachable daemon ("The daemon is unreachable: …"); the owner can send again.
  A 200 whose `detail` starts `duplicate of fix task` (an open lane task fixes the same cause, CH-39) shows "<id> was
  not expedited: <detail>" in the bar and the button **Fix lane anyway**, which sends the same request with
  `force: true`, as the CLI's `--force` does.
- **Done.** On the task page and in the inspector the bar becomes the status line "<id> is in the fix lane and starts
  at the next pass. This cannot be undone." (without start now: "… waits in lane order."); the next snapshot shows the
  new state, so the action changes to Start now… or goes. In the Queue view the queue is read again, the row carries the `fix lane` mark,
  slides to its place in the fix lane band (FLIP as for a move) and the effect line says "<id> expedited into the fix
  lane: pick #n (was #m), starts at the next pass. This cannot be undone."; Cancel and a finished send return focus
  to the row's Actions button, and selecting another row closes the confirm.
- **Size.** In the Now box the action button, the bar's buttons, field and checkbox label are at least 44 px at every
  width; in the Queue view they are on a phone. The bar wraps; nothing scrolls sideways at 1440, 1194 and 390 px.

### Queue commands (SCENARIOS UI-R58)

The CLI owner commands `task priority`, `task move` and `task lane` ([api](api.md)) in the web UI, one task at a time,
`queuecmd.js` (the fix lane of the section above keeps its own confirm). Mockup:
[queue-commands](../mockups/queue-commands/index.html).

- **Where.** A task in state `queued` (a blocked or parked one is queued too) shows **Queue…** after **Fix lane…** in the Now box of the task page
  and the pipeline inspector, and in the action bar of a ready or waiting Queue view row; a running, gated, paused or
  finished task shows none (the API refuses those with 409). The review walk does not offer it. The one-click Top, Up,
  Down and High/Normal of the Queue view stay; they have their Undo.
- **The one confirmation.** The button opens an inline bar under the action row (never a sheet or dialog) with the command
  buttons Priority, Move and Lane (`aria-pressed`; Lane only when `project_info[].lanes` is not empty), the command's
  field, one sentence naming what changes and **Apply** and Cancel. Priority: a select of high, normal and low, "Set q1
  from normal to low? It is picked after every high and normal task of p."; Move: Place (Top, Bottom, Before…, After…) and,
  for the last two, the other ready tasks of the project from `GET /api/v1/queue` as "id · #pick", "Move q1 after q3 of its
  priority lane in p? It never passes a higher priority." (for a fix-lane task: "Move f2 before f1 of the fix
  lane in p? Tasks outside the fix lane keep their place."); Lane: a select of the project's lanes, "Move q3
  to lane api (now web)? One task per lane runs at a time." Apply is disabled while the choice changes nothing (the
  current priority or lane, no task to place by). Before… and After… list only tasks on the same side of the fix lane
  edge. While there is none, a status line (`role=status`) stands in place of the task select and the move sentence:
  "Reading the queue…" until the queue is read, then "No other ready task of p in the fix lane to place it by." for a
  fix-lane task and "No other ready task of p outside the fix lane to place it by." for any other. After a failed read
  neither line shows; the bar says "<id> cannot be placed: the queue could not be read (<cause>). Cancel and retry.",
  again after switching back to Move. Nothing is sent before Apply; Cancel sends nothing.
- **Send.** `POST /tasks/{id}/priority` with `{priority}`, `/move` with `{place, ref?}` or `/lane` with `{lane}`. While
  it is in flight the bar is disabled. A refusal (409 not queued, 400 invalid lane or place, 403 owner only, an unreachable
  daemon) stays in the bar as "<id> was not changed: <API message>" and Apply can be pressed again; a 401 opens the
  sign-in as for every owner action.
- **Done.** The page reads the snapshot again. The task page and inspector show the status line "<id> changed: <ack>.";
  the Queue view reads the queue again, shows it in the effect line and returns focus to the row's Actions button. There
  is no Undo for these commands: the owner asked for a confirmation, and a reorder through a select is easy to get wrong
  (the Queue view's one-click moves keep their Undo).
- **Size.** Buttons, selects and the Queue… button are at least 44 px at every width; the bar wraps and nothing scrolls
  sideways at 1400, 1194 and 390 px.

## Type scale and target sizes (SCENARIOS UI-R14b)

- **Scale.** `style.css` defines the scale as custom properties next to the color tokens: `--fs-meta/-sec/-body/-title`
  (desktop 12/13/15/18 px; at 1099 px and below 13/14/16/20 px in rem, so the system font size applies), `--sp-1..5`
  (4/8/12/16/24), `--r-1/-2` (6/10 px) and the target sizes `--target` 44, `--target-main` 52, `--target-gap` 8. No view
  sets a font size outside the scale; form fields keep `max(16px, 1rem)` so iOS does not zoom on focus.
- **No canvas zoom.** The pipeline keeps its 12 px text and fits the page width (UI-R41): the page scrolls down, never
  sideways, and the column head sticks under the page header.
- **Column widths.** Queued rail 184 px (`QUEUED_RAIL_W`), Running and Gate & merge one fraction each of the rest,
  Done rail 152 px (`DONE_RAIL_W`); `style.css` repeats the rails as `--rail-q` and `--rail-d` in the one grid template
  of `.colhead` and `.cells`. No column collapses: an empty centre column of a lane says so in one line, so a column
  never changes width when it gets its first task or when the inspector shows a task (UI-R41). At 1194 px with the
  360 px inspector the centre columns are 232 px each.
- **Card titles.** A card title wraps and is clamped to three lines (`-webkit-line-clamp: 3`), a rail card's to four,
  the Now and inspector row titles to three; the render check finds no title cut at 1194, 1180, 1440, 834 and 390 px.
- **Targets.** `@media (pointer: coarse), (max-width: 1100px)` gives buttons, summaries, fields, list links and the
  radio inputs of question options 44 px; on a coarse pointer every link, button and summary of the board and the
  inspector is at least 44 x 44 px, the PR chip of a card included (UI-R41); the main action is 52 px; two targets are 8 px apart. Radio inputs are drawn
  at 44 px there.
- **Hints and short screens.** `kbd` hints are hidden under `(hover: none), (pointer: coarse)`. Below 480 px height the
  header and tab bar are 44 px and the review footer is a single row.
- **No overflow at 320 px.** Flex and grid children of the phone layout may shrink (`min-width: 0`, `minmax(0, 1fr)`),
  tab labels stay on one line.

## Wording, times, theme and install (SCENARIOS UI-R14c)

- **Wording.** Empty states give the cause and the next step; the text constants live next to their view (`NO_PROJECTS`
  in `times.js`). No daemon jargon: a queued task without a `waiting` reason reads "starts when a worker slot is free".
  `attention.kind` `gate_red` (a red gate that is neither a conflict, an open review nor failed checks) has the pill
  "checks red"; "CI red" is only `ci_red`.
- **Times.** `timeEl` (`times.js`) is a `<time>` with `Pipeline.agoLabel` as text and the local absolute time as title.
- **Unknown route.** `render` shows the hint in the notice line and replaces the hash with the start view; retired
  views redirect without a hint.
- **Theme.** The theme button ships its default label "Theme: system" in `index.html`, so the header does not move
  when `app.js` paints the stored choice. `theme.js` cycles system, dark, light. The choice is `data-theme` on the root and `fanin.theme` in
  `localStorage`; `theme-init.js` is the one classic script and applies it before the first paint. `style.css` holds each
  dark token set twice (`prefers-color-scheme: dark` unless `data-theme="light"`, and `data-theme="dark"`). `--overlay`
  is the surface of the drawer, the sheet and the ⋯ menu: the card colour in light, a lighter step than the card in dark.
- **Install.** The manifest link carries `crossorigin="use-credentials"`: a browser fetches a manifest without cookies by default, so behind a reverse proxy that asks for a login the request would land on the login page and the page would have no manifest; with the attribute the fetch sends the session cookie. There is still no unauthenticated route. Plain http on a private address is not installable (the browser's rule). `manifest.webmanifest` (served as `application/manifest+json`), `icon-192.png`, `icon-512.png`,
  `apple-touch-icon.png`, `favicon.svg` and `favicon.ico` (`rel=icon`) are copies of `docs/brand/icon`, the one source
  (`make sync-icons`; a Go test fails on drift; the manifest has no maskable icon, the brand set has none with safe
  padding); `/favicon.ico` redirects to `/ui/favicon.ico`. `viewport-fit=cover` and `env(safe-area-inset-*)` paddings on the header, main and tab bar.
  No service worker: the UI needs the daemon, so offline has nothing to show (decision E-M6).

## Update banner (SCENARIOS UI-R61 to UI-R64)

An open tab or installed app keeps the old script after a deploy; with no service worker (E-M6), `update.js` notices it.

- **Build.** The `version` and `commit` of `GET /api/v1/health`. When that public answer has no `commit`, they come from
  the owner route `GET /api/v1/health/detail`, read with the page's session; where there is no such route (404), the
  public `version` stands alone. The first readable one is the page's,
  and the footer shows it, the version alone when it has no `commit`. A build with a missing or empty `commit` or
  `unknown` is not a build to compare; a `dev` version with a real commit is.
- **When.** At load, then at most once a minute while the tab is visible, asked on each reconnect of the event stream
  and on the page's one-second tick (no own timer). A hidden tab reads nothing.
- **Banner.** A build that differs from the page's shows "**Update** A new version is available" in the notice
  line in the info tone (queued tint ground, normal text, lead word in the queued colour), with
  **Reload** (`location.reload()`) and **Dismiss** (44 px; design concept, Update notice). Dismiss holds for
  that build in this page; another build shows the banner again. Focus on a button of the hidden banner moves to `main`. The page never reloads by itself, so an open dialog or a half-written answer stays.
- **Failures.** A failed or unreadable read shows nothing; the next one tries again. The footer keeps the page's build.

## Focus, dialogs and names (SCENARIOS UI-R14a)

- **Drawer.** The task drawer is a `<dialog>` labelled by its title. On the desktop it is the permanent inspector of
  the pipeline (UI-R41): open while `#pipeline` shows, set `open` without the dialog focusing steps so a render never
  moves focus or scroll, empty (heading "Overview" and the three lists) until a task is selected; the phone sheet opens modal (`showModal()`) over a backdrop, and a tap on the backdrop
  closes it. Selecting a task, or picking another node, moves focus to the title; Esc and the close button
  empty it (close the sheet) and give focus back to the node (or the phone row's button), and to `main` when that node is gone. It carries
  `aria-modal="false"` on the desktop (`"true"` as a sheet). A live re-render keeps the focused control (same place in
  the drawer) and the drawer's scroll position. The head is a grid `minmax(0, 1fr) 44px`: row 1 the task id (13 px,
  muted, one line with ellipsis, full id as tooltip) and the 44 x 44 close button "Close task details" at the top right,
  row 2 the title (h2, 15 px, 600, wraps), row 3 the chips in one wrapping row (state pill, project, PR link, shape,
  model, branch, task page). Width 400 px from 1200 px, 360 px from 1100 to 1199 px (below that the tablet and phone
  layouts replace the drawer); it is a column of its own, so it covers no card, and selecting scrolls the page only when
  the card lies outside the band between the column head and the viewport bottom (16 px margin).
- **Focus ring and tab order.** One rule, `:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }`,
  covers every focusable element in the pipeline, the drawer and the nav; a mouse click shows no ring. `--accent` has at
  least 3:1 against the page in both schemes (asserted). A `.node.stuck` keeps its red ring while focused: its
  outline sits at 4px offset, outside the ring. The pipeline appends each lane's nodes by column, then row, so Tab
  follows the lane and column order the eye reads; `a11y.test.js` walks it at 1440 x 900.
- **Review pass.** `#needs` stays a routed page (UI-R13b), not a dialog. Entering it moves focus to the item heading,
  and every repaint that takes focus from inside it does the same; Esc or the phone's close button gives focus back to
  the control that opened it ("Needs you", "Review all"), or `main` when that control is gone. Focus never lands on a
  hidden button.
- **Names.** A pipeline node's accessible name comes from its content: the visible title first, then state and id (and
  "blocks n") from visually hidden text; the pill and the ring only repeat that and are hidden from assistive tech.
  The phone tab reads "Now 3 need you". Nodes are inserted in reading order: each lane head, then its nodes by column,
  top to bottom.
- **Skip link and titles.** "Skip to content" is the first tab stop and moves focus to `main` without a route change.
  Every view sets `document.title` to `(n) <View> · fanin` with the owner counter (no prefix at zero); the task page
  uses the task title.
- **Gate.** `scripts/render/a11y.test.js` runs axe-core (exact version in `package.json`) on every view of the render
  fixture at 1280 px and on the phone views at 390 px, the drawer open included, and fails on any violation.

## Owner actions on the task page and the lane head (SCENARIOS UI-R22)

The task page and the drawer show at most one primary action button (resume of a failed or paused task, release of a dead
wait, Edit of a task that never started); every other valid action (cancel, further releases) sits behind one "More actions" menu (`actionMenu` in
`actions.js`). Resume and release carry the optional field "Reason (logged)"; an empty field sends no reason. Project pause
and resume sit behind the "⋯" button at the end of the lane head (`actionProjectMenu`; on the phone at the top of the
card's expanded part). A refused command shows the API's message in the notice. Pipeline nodes and Now rows carry no buttons. *For a failed
or paused task the [Task view](#task-view-task-page-and-drawer-approved-2026-12-13) replaces the Resume button and the
menu's Cancel by two options in the owner card (TV-12); the menu stays for running and gating tasks.*

## Confirmation and answers (SCENARIOS UI-R07)

`confirm.js` holds the one confirmation and the one answer pattern; every view uses them.

*Target ([D41](#target-inbox-work-report-ask-approved-2026-12-22-not-built)): no button sends on a second press. A merge and a cancel use the one sheet; hold Lift, Repair
and project Pause open a sheet with their consequence; project Resume acts at once with Undo. `confirmButton` goes.*

- **Confirmation.** `confirmButton(key, label, armedLabel, send)` is a button that sends on the second click only. The
  first click arms it (class `armed`, text "Confirm go · 4s", counting down each second); after `CONFIRM_MS` (4 s) it
  disarms. One button is armed at a time: arming another, opening a task, leaving review or a re-render by a refresh
  keeps or clears the state, never sends. Used by Go, Cancel task, hold Lift (drawer, task page, review) and project
  Resume. Lift and project Resume put the effect in the label ("Lift hold · 18 tasks start", "Resume project · 2 tasks
  start"): the project's queued tasks that wait for no open task. Cancel task is in its own block under the Now box,
  never in the action row or the Now box. *Replaced for Cancel task and every destructive answer by the confirm block
  of the [Task view](#task-view-task-page-and-drawer-approved-2026-12-13) (TV-11); Go, Lift, Resume and project
  Resume keep this button.*
- **Answers.** `answerUI` builds the options of a question. Mouse: an option is one click. Keyboard (review): a digit
  marks the option (`picked`), Enter sends it. Touch (`pointer: coarse`): the options are radios, the recommended one is
  preselected and labelled, and a button "Send: <choice>" sends; it sits in the Now box of the task page, the review footer or under
  the review card. A tap on an option sends nothing. After an answer the task page stays on its task; review advances as before. An
  option that takes text (`free_text`, e.g. a gated question's `Send it back`, MG-51) sends nothing when picked: it opens
  its own text field (`optionText`, `form.opt-text`) with a submit button named after the option (on touch "Send: <choice>"
  waits for the text), and sends the option number with the trimmed text (`answer` plus `text`); an empty or blank text
  cannot be sent. Its draft lives under `<question id>:<n>`: a changed snapshot and a reload keep it, and it goes with
  its question (`pruneDrafts` matches the part before `:`). An option with such a draft stays picked after a reload, so on
  touch "Send: <choice>" sends that option with its text and never another one. An opened field stays open through a repaint, empty or not,
  and the render shell gives it focus and caret back by question and option (`OPT_FIELD`) in the drawer, on the task
  page and in review. *Replaced by select then
  send on every device in the [Task view](#task-view-task-page-and-drawer-approved-2026-12-13) (TV-10): a click or a
  digit only selects, the send button or Enter sends.*
- **Lists and banners never act.** A phone row and a card banner hold one real button (44 px, right) that navigates and
  says where: Answer, Review or Open. Lift and Resume are in the Now box of the detail. The hold detail links the fix task with its
  state and age ("Fix task: fix · running · 5d old").
- **Review footer.** One flex row inside the card, directly under the options: the item's main action, Later, and the link "Show in the pipeline". Previous and Next are buttons
  in the header beside "3 of 8"; the dots under it are not buttons. A swipe that starts within 30 px of the screen edge
  pages nothing.

## Target: Inbox, Work, Report, Ask (approved 2026-12-22, not built)

The owner approved one target for the whole web UI on 2026-12-22, with six decisions:
[concept](../mockups/ui-target/concept.md), mockup [`index.html`](../mockups/ui-target/index.html). It replaces the
navigation of 2026-12-20 below where the two differ and changes rules of [design-concept](../design-concept.md)
(D38 to D47). Until a build task ships a part, the text it replaces describes the running code; each build task
updates the replaced text to the code as built. The build order is in the
[concept](../mockups/ui-target/concept.md#11-build-order).
The [additions of 2026-12-27](#additions-to-the-target-approved-2026-12-27-not-built) extend the target and win where the two differ.

Requirement IDs: `UT-<n>` is a daemon requirement and moves into `docs/dev/scenarios/UT-ui-target.md` (area `UT`, one
line in [scenarios.md](../scenarios.md)) with the PR that builds it and the Go test that cites it. `UI-T<n>` is a
render requirement and moves into `docs/dev/scenarios/UI-web-ui-render.md` under the heading "Target" with its
`scripts/render` test; like `UI-R<n>` it is not read by `make scenario-check`. Both lists are at the
[end of this section](#requirements-of-the-target).

### Places and routes (D38, D45)

| Place | Routes | Answers | Replaces |
|---|---|---|---|
| **Inbox**, the start page on every device | `#inbox`, `#inbox/<item>` (the target of a push) | what waits for me, by when, at what cost | Now, Needs you, the review pass, the pending-confirmation cards in lists, the insight strip, the lane band |
| **Work** | `#work` (Now), `#work/stuck`, `#work/next`, `#project/<name>`, `#task/<id>`; *added 2026-12-27, not built:* `#work/parked`, `#work/parked/<concept>`, `#project/<name>/hold`, `#project/<name>/milestone/<id>`, `#task/<id>/run/<n>`, `#task/<id>/checks` (`/activity`, `/text`, `/details`) and the filters `#work/next?project=&q=`, `#work/parked?project=&kind=&q=` | what is moving, what is not and who acts, what comes next | Pipeline, Projects, Queue |
| **Report** | `#report`, `#report/causes`, `#report/numbers`, `#report/log`; *added 2026-12-27, not built:* `#report?range=`, `#report/log?by=` | what happened without me, what would make it faster, did the changes help, the numbers | Digest, Decisions, the operator-run list, Learning, Bottlenecks, Stats as a nav entry |
| **Ask** | `#ask` (the threads), `#ask/<thread id>` (one thread), `#ask/about/<id>` (a new thread with that object as its context) | anything else, in the owner's words; a proposal is acted on in its thread ([below](#proposals-of-the-assistant-in-the-inbox)) | the "Ask" tab of the [assistant](assistant.md), as the fourth tab (D42); its `#assistant` routes are not built |
| **System**, behind the gear | `#system`, `#system/settings`, `#system/hosts`, `#system/deploy`, `#system/jobs`; *added 2026-12-27, not built:* `#system/hosts/<host>`, `#system/hosts?state=&project=&sort=`, `#system/settings/parked`, `#system/new` | settings, hosts, deploy, scheduled jobs, the build | the "⋯" menu, Settings, Hosts, Deploy and Jobs as entries of their own |

- Phone and tablet: four tabs, Inbox (with the badge), Work, Report, Ask. From 1100 px the same four are the header
  nav. The header also holds the connection word, the "Away" pill, "+" (`#new`, "Add a task") and the gear. *Added 2026-12-27, not
  built: the search button "Jump to anything".* There is no
  "⋯" menu. Until the assistant is built the bar has three tabs.
- One up link on every viewport, "‹ <parent>", above the title: a task's parent is its project, a project's is Work,
  `#report/*` is Report, `#system/*` is System. No breadcrumbs. A top-level place has none.
- Old hashes redirect and replace the history entry: `#now` and `#needs` to `#inbox`; `#pipeline` and `#projects` to
  `#work`; `#queue` to `#work/next` (query kept); `#decisions` to `#report/log` (query kept); `#hosts` and `#deploy` to
  `#system/hosts` and `#system/deploy`. `#stats` and `#stats/<measure>` stay as the detail pages of Report (up link
  "‹ Report", no nav entry). `#verify/…`, `#formal/…` and `#formal-run/…` stay, with the project as parent.
- The desktop has no inspector, drawer or split layout: a task link opens `#task/<id>`. *Replaced by the
  [additions](#additions-to-the-target-approved-2026-12-27-not-built) for Hosts: from 1100 px the open host stands beside the list.*
- The document title is "(n) fanin" with the Inbox count, "fanin" at zero. *Replaced by the [additions](#additions-to-the-target-approved-2026-12-27-not-built): "(<n>)
  <page title> · fanin".*

### Rules of the target

1. **One actor per waiting thing** (D39): you, fanin, a worker, or nobody. "Nobody" is a defect and is shown as
   yours. Only what is yours is an Inbox item, and it is listed nowhere else. The badge counts the items that wait;
   an expired approval and a thread with open proposals are shown and not counted.
2. **Every Inbox item says four things**: what, why it is yours (one sentence from the daemon), what it costs (tasks
   it blocks, time waiting, money where known), and until when.
3. **An approval names its object** (D40): action, task id and title, effect, who asked and when, and a countdown
   that ticks. An expired one stays readable for 24 hours with "Ask again".
4. **One confirmation per irreversible act** (D41), as one sheet that lists the consequences. A reversible act
   happens at once with Undo. No press-again button.
5. **Links are data** (D46): a mockup, a result and a pull request are typed links with a button, on the item and on
   the task page.
6. **Plain words** (D43), the table below.
7. **Fail closed, visibly** (D47). Offline: the last state under a banner, every action button off. Read error:
   nothing rather than something old. Assistant off: the views answer the same questions.
8. **A problem states its cost and the way out**, or says that nothing needs doing.

Safety is unchanged: a merge and a cancel need the approval tier ([owner](owner.md#confirmation-of-go-and-cancel),
ADR-0023, ADR-0024); no agent can approve; mockups and plans are never approved automatically.

### Inbox data: `snapshot.inbox`

Built by the daemon (`internal/api/inbox.go`) from the attention rules; the page only draws (P2).

| Field | Content |
|---|---|
| `count` | the number of `items` whose kind is neither `expired` nor `proposals`: the badge |
| `items[]` | `{id, kind, actor, project?, task?, title, detail?, why, blocks, since, usd?, expires_at?, confirmation?, question?, hold?, thread?, links[]}`; `project` is empty only for `proposals` |
| `handled[]` | what does not move and is not the owner's: `{id, actor, project, task?, text, blocks, since}`, `actor` `fanin` or `worker` |
| `pulse` | `{moving, handled, next, merged_today}`: tasks in the stages running, gating or merging without an attention; `len(handled)`; queued tasks; `snapshot.merged_today` |

`actor` is `you` or `nobody` for an item. `blocks` counts the open tasks that wait for the item, through `after` and
transitively; for a project item the project's queued tasks. *Added 2026-12-27, not built:
a concept or mockup item counts its parked tasks too.* `since` is the moment the wait began. The page writes
the cost line from the numbers ("blocks 2 tasks · waits 25 min", "3 tasks wait · 21 h", "38 USD so far").

| `kind` | `id` | From | `title` | `why` |
|---|---|---|---|---|
| `approval` | `cf-<n>` | a pending confirmation | the confirmation's `title` | cancel: "A cancel always needs your approval. No assistant and no worker can give it." go: "A merge needs your approval. No assistant and no worker can give it." |
| `expired` | `cf-<n>` | a confirmation shown after its expiry | "Expired: <title without the question mark> was not approved in time" | "Nothing happened. Ask again if you still want it." |
| `mockup` | `q-<question id>` | an open question of kind `mockup` | the question | "A mockup is never approved automatically." *Added 2026-12-27, not built: a concept has its own pill and sentence ([Inbox](#inbox-not-built)).* |
| `question` | `q-<question id>` | every other open question | the question | by question kind, below |
| `go` | `go-<task>` | attention `go` | `Merge "<task title>"?` | "This project is set to ask you before every merge." |
| `failed` | `task-<task>` | attention `failed` without an armed automatic resume | "<task title> failed" | "It failed and fanin has no further try left." |
| `stuck` | `task-<task>` | attention `undriven` or `asks` | "<task title>: nothing moves it" | "No worker, no check and no timer is on it. That is a defect, so it is yours." |
| `dead_wait` | `task-<task>` | attention `dead_wait` with a cancelled dependency | "<task title> waits for a cancelled task" | "It waits for <dependency>, which was cancelled. Only you can release it." |
| `paused_task` | `task-<task>` | attention `paused` | "<task title> is paused" | "It is paused and nothing resumes it by itself." |
| `hold` | `hold-<id>` | a hold whose `fix_task` is empty or not open | "<project>: merges are stopped" | "Merges are stopped and no fix is running." *Added 2026-12-27, not built: for a red main the title is "<project>: main is red and fanin could not fix it".* |
| `paused` | `pause-<project>` | a paused project without a `resume_at` in the future | "<project> is paused. <n> tasks wait." ("1 task waits.") | "You paused it, so only you resume it." |
| `longrun` | `q-<question id>` | an open question of kind `long` ([long runs](#long-runs)) | the question | "fanin used up its own tries, so the next call is yours." |
| `rescue` | `q-<question id>` | the open question of a rescue that handed over, failed or relapsed ([operator-run](operator-run.md), added by its build) | "<project>: <what stands still>" | the run's reason for handing over; its proposals are buttons "Do it…" (the one sheet), then "None of these" and "What fanin tried" |
| `result` | `q-<question id>` | an open question of kind `analysis_result` ([assistant](assistant.md), added by its build) | the question | "An analysis you asked for is finished; its result waits for your decisions." It opens the result page |
| `proposals` | `thread-<thread id>` | a thread with open proposals ([below](#proposals-of-the-assistant-in-the-inbox), added by the assistant's build) | "<n> proposals in “<thread title>”" ("1 proposal in …") | "The assistant proposed this. Nothing happens until you tap it." It opens `#ask/<thread id>` |

`why` of a `question` by its kind: `plan` "A plan is never approved automatically."; `gated` "This pull request
touches a guarded path, so the merge is yours." (*replaced by the [additions](#additions-to-the-target-approved-2026-12-27-not-built): no question; the one merge item says "It changes protected files. In every project such a merge is yours."*); `scope` "The task wants to change files outside its allowed
paths."; `permission` "A worker wants a permission it does not have."; `milestone` "A milestone ends only with your
word."; `budget` "The task used up a limit, so the next call is yours."; `learn` "A change to how fanin works waits
for your word."; every other and every unknown kind "A worker asked, and fanin does not answer this kind of
question." When the stop cause and class of the [autopilot](autopilot.md#classes) exist, their sentence replaces
this table.

Three attention kinds are named here because they give no item of their own, and never the kind `stuck`:

- `confirm`: the pending confirmation is the `approval` item.
- `question`: the open question is the item, by its own kind.
- `held`: a hold, a pause or the limit of open pull requests keeps the task; the task waits as planned. The `hold` or
  `paused` item of the project covers it when the owner has to act, else nothing does.

An attention kind or question kind that neither the table nor this list knows is an item of kind `stuck` or `question` with the generic
sentence: never dropped (fail closed). An unreadable store fails the snapshot; it never yields an empty inbox.

`handled[]` holds: a task whose attention is `conflict`, `review_open`, `ci_red` or `gate_red` (`text` is
`gate.sentence`, else `attention.reason`; actor `fanin`); a failed task with an armed automatic resume (the timer of AW-50: "The worker could not be
reached. fanin tries again at <time>."); a hold with an open `fix_task` ("Merges of <project> are stopped: <reason>. A fix is
working; merges continue after it." *for a red main replaced by the [additions](#additions-to-the-target-approved-2026-12-27-not-built): "main is red on <project> since <time>. An urgent fix is working."*); a project paused until a time ("<project> is paused until <time> and resumes
by itself."); a dead wait on a failed dependency ("Waits for <dependency>, which failed.").

Order of `items`: approvals by `expires_at` ascending; then expired ones, newest first; then every other item by
`blocks` descending, then `since` ascending, then `id`; `proposals` last, newest first.

`GET /api/v1/owner/acts?limit=&before=` (read tier, built, [UT-14](../scenarios/UT-ui-target.md)) lists what the owner
decided, newest first: `{acts: [{at, text, task?, project?}], next_before?}`, `limit` 1 to 100 (default 20), `before`
an event sequence of 0 or above (0 or absent starts at the newest). A `limit` or `before` outside its range is a 400,
never clamped. `next_before` is the sequence of the last act served and is there only when older acts exist. An act is
an event of an owner actor (not empty, not the queue token, not fanin itself; the confirm credential and a proxy user
are owner actors) of one of these types, with this sentence. `task` and `project` are the event's own, so a lifted
merge stop names the hold's fix task when it has one:

| Owner acts: event | Sentence |
|---|---|
| `owner_go` | "You approved the merge of <project> #<n>." (the task's pull request; without one: "You approved the merge of <task>.") |
| `task_cancelled` | "You cancelled <task>." |
| `confirmation_closed`, status `denied` and reason `denied` (a close because the task changed is no act) | "You denied the merge of <task>." or "You denied the cancel of <task>." |
| `question_answered`, answered by the owner | "You answered "<first 60 characters>" for <task>." |
| `project_paused`, `project_resumed` | "You paused <project>.", "You resumed <project>." |
| `hold_lifted` | "You lifted the merge stop of <project>." |
| `task_resumed`, `task_released` | "You resumed <task>.", "You released <task>." (the `task_resumed` of a repair is no act, with or without "resumed by the owner: " before its repair detail) |
| `driven` by a repair | "You repaired <task>." |
| `task_moved`, `task_prioritized`, `task_expedited` | "You changed the order: <task>." (a `task_expedited` a replacement inherited is no act) |
| `owner_stopped`, `owner_note_sent` (not built: [long runs](#long-runs), with their build) | "You stopped <task>." or "You stopped <task> and restarted it.", "You sent <task> a note." |

A cancel the owner approved gives one act, the `task_cancelled` event; the approval itself gives none. A listed event
that cannot be read (a close without its status or of an unknown confirmation, an answer without its lead) fails the
request with a 500, never a shorter list. The list feeds "Decided recently" and the "You" filter of `#report/log`
(not built).

### Proposals of the assistant in the Inbox

This is the one place for the rule; the other documents refer to it.

- A proposal is acted on **in its thread, on its card**, exactly as [assistant](assistant.md#proposals) says. The
  Inbox never draws a proposal's buttons.
- The Inbox shows **one item per thread** that has open proposals (kind `proposals`), whatever their number; it opens
  that thread. Open means a proposal of source `assistant_turn` in the state `open`, `stale` or `partly_applied`. The
  item goes when none is left or the thread closes.
- **Only go and cancel create an approval request**, because only they have one. The tap on such a card opens the
  [one sheet](#approvals-d40-d41) (`origin: "web"`, `approves_now: true`); its verb approves. While the request is
  pending the proposal is `pending` and the `approval` item stands for it, so the thread's item does not count it.
- Decision (2026-12-22, with the review of this target): the thread's item is **shown and not counted**. It has
  `blocks` 0, no push and the last place, and "Nothing waits for you" stays the headline when it is alone. Reason: a
  proposal is a draft that nothing waits for, and a badge that counts drafts is not trusted (D39).
- The proposals of an analysis are part of its `result` item, those of a rescue of its `rescue` item; neither gives a
  thread item.

### Inbox view

- Headline: "<n> things wait for you", "1 thing waits for you" or "Nothing waits for you". Under it one line: with
  a pending approval "One approval expires in <m:ss>. The rest can wait." (the earliest one, ticking); with other
  items "Most costly first. Everything else is handled without you."; with none "Everything else is moving by
  itself." Then the four glance numbers of `pulse` in one row down to 320 px: "moving" (`#work`), "fanin fixes"
  (`#work/stuck`), "next" (`#work/next`), "merged" (`#report`).
- One list of cards. A closed card: the kind pill ("Approval", "Expired", "Mockup to approve", "Question", "Ready to
  merge", "Failed", "Stuck", "Waits for a cancelled task", "Paused task", "Merges stopped", "Paused by you", "Taking
  too long", "Result", "Proposals"), for an approval "expires in <m:ss>" (red below 2 minutes), the project, the cost line, the title and,
  for an approval, "<task id> · <task title> · <effect>". The first card is open; `#inbox/<item>` opens that one; a
  card that is acted on closes and the next opens. An unknown or settled item id opens the list with the notice
  "This item is no longer waiting. It was decided or it expired." *Added 2026-12-27, not built: "Everything decided says how."*
- An open card: `detail`, the line "Why it is yours: <why>", the kind's facts and actions, then "Open the task" and,
  with the assistant, "Ask about this". *Replaced by the [additions](#additions-to-the-target-approved-2026-12-27-not-built): "Connected" takes the place of
  "Open the task", and a merge has "Send it back…".* Questions and mockups: select, then "Send: <choice>", and "Later" (moves the
  card to the end of the list for this page session). Ready to merge: the facts of the gate, "Merge…" (the one
  sheet), "Later", "See the changes". Approval: the four rows, "Approve…" (the one sheet) and "Deny". Expired: "Ask
  again and approve…" and "Dismiss". Paused by you: "Resume <project>" at once with Undo, also on the closed card.
- Empty: a card "When a worker has a question, a pull request waits for your go, or an approval is asked for, it
  shows up here and you get a push." with "See what is moving" and "Add a task".
- Side column from 1100 px, below the list otherwise: "fanin is handling it (<n>)", closed, with "not counted above"
  (rows of `handled`; empty "Nothing is being repaired right now."), and "Decided recently" (five acts) with
  "Everything decided" to `#report/log`.

### Approvals (D40, D41)

- Built (UT-4, UT-16): `confirmations[]` carries `requested_at`, `requested_by` (`web`, `cli`, `mcp`, `api`),
  `status` (`pending`, `expired`), `project`, `task_title`, `pr`, `title`, `effects[]`, `dependents[]`
  (`{id, title, project}`), `verb` and `danger` ([owner](owner.md#confirmation-of-go-and-cancel)). The snapshot lists
  the pending ones and, for 24 hours after `expires_at` (`model.ConfirmationShown`), each expired one that was not
  dismissed and has no newer confirmation of the same action and task; an expired one gives no attention and no card.
  Not built: `POST /api/v1/confirmations/{id}/dismiss` (owner tier) hides an expired one.
- Built (UT-3): the requests `POST /tasks/{id}/go` and `/cancel` accept `origin` and `approves_now`. The 202 answer
  carries `created`: `true` when this request stored the row, `false` when an identical pending one was returned. `fanin go`, `fanin task cancel` and the owner MCP send
  their origin (UT-6). "Asked by" reads "you, in the web UI", "you, on the command line", "an assistant (owner MCP)"
  or "the API"; the web UI sends no origin yet, so its requests read "the API".
- **Card.** Rows Action ("Merge", "Cancel"), Task (id as a link, title), Effect, Asked by ("Asked <time> ago by
  <who>."). Effect of a cancel: "Cancelled together with the <n> tasks that wait for it" with the list and
  "Replaced by: no task"; "Cancelled and replaced" with the replacement and "Nothing waits for it, so no other task
  is cancelled" or "<n> tasks wait for <replacement> instead"; "Cancelled alone. The <n> tasks that wait for it stay
  in the queue."; "Cancelled. Nothing waits for it." Effect of a merge: "Pull request <project> #<n> merges" and "No
  task is cancelled or replaced". The page still words these itself. Not built: it draws the daemon's `effects`
  (UT-16), the first as the sentence and the others as a list. The countdown is "expires in <m:ss>", repainted every second from `expires_at` on
  the page clock, and never below 0:00.
- **Push.** A request without `approves_now` sends one high-priority note at once, and every request sends a reminder
  five minutes before it expires (`model.ConfirmReminderLead`) while it is still pending. The texts are in
  [notify](notify.md#target-approvals-and-inbox-links-approved-2026-12-22-not-built) and nowhere else. The link is
  `<ui_url>/#inbox/cf-<n>`. Decision (2026-12-22): both are sent while the owner is away too, because an approval
  expires after 15 minutes and is lost if it waits for the daily summary.
- **One sheet.** "Merge…" and "Cancel…" from the web ask and approve in sequence: the page asks (`origin: "web"`,
  `approves_now: true`), shows the sheet with the confirmation's `title` and `effects`, "This is the one
  confirmation. It cannot be undone here.", "Keep as it is" and the `verb` (red when `danger`); the verb approves.
  Closing the sheet ("Keep as it is", Escape, the scrim) denies **only a request this very sheet created**: one its
  own ask answered with `created: true`. On someone else's request, and on one that already existed, closing sends
  nothing: the request stays pending with its countdown, and the page says "Nothing was changed. The approval still
  waits in the Inbox." Only the button "Deny" on the card denies such a request. *Replaced by the [additions](#additions-to-the-target-approved-2026-12-27-not-built): closing
  the sheet denies nothing, also not a request this sheet created; the request waits. The sheets themselves are drawn
  in `docs/dev/mockups/passkey/`.* Without the 8-hour approval cookie
  (`GET /api/v1/confirmations/session` says `unlocked: false`) "Unlock approvals" comes first: "Merging and
  cancelling need your approval code. It is checked by the server, never stored in this browser and never shown to
  an assistant or worker.", the field "Approval code", "Stays unlocked on this device for 8 hours.", "Not now" and
  "Unlock for 8 hours". A request that is refused shows the API's message and no sheet; an approve that fails leaves
  the approval in the Inbox with its countdown and says "Not approved: <message>". An approval asked by anyone else
  is an Inbox item; "Approve…" there opens the same sheet, and closing it leaves the request pending.
- Every other armed button goes: hold "Lift…", "Repair…" and "Pause…" open a sheet with their consequence
  (*2026-12-27: for a red main "Lift…" is replaced by "Let merges go on…"*); project
  Resume acts at once with Undo.

### Typed links (D46)

`questions[].links` (snapshot, `GET /api/v1/questions` and task read) and `task.links` (task read) are lists of
`{kind, label, url}` with `kind` `pull_request` ("Pull request #<n>", the forge URL), `result` ("Result"), `mockup`
("Mockup: <file name>") or `file` ("File: <file name>"), in that order on the task ([UT-9](../scenarios/UT-ui-target.md)).
An open `mockup` question carries one `mockup` link per attachment of its task and then the task's pull request, every
other open question the pull request alone; an attachment is `mockup` on the task while such a question is open, `file`
otherwise. `<n>` is the number the URL ends in; a URL without one is labelled "Pull request". A question's pull request
is the one the snapshot shows for its task (a task that is over is read the same way), so a gate verdict of an older head does not name it, on any of the three
reads. The page
draws each as a button "<label> ↗" that opens a new tab, with "(opens in a new tab)" in its accessible name; a link
with an empty URL is not drawn, and a list without links draws no row (built, UI-T3, `links.js`). On a question of kind
`mockup` the first `mockup` link is primary until it was pressed once in the page session ("Look at it first."), then it
is a normal button and "opened" stands beside it; the options are never blocked. The row sits above the options in every
place that draws a question (`answerUI`) and, as "Links", directly under the task page header for `task.links`; the task
page draws no second result or attachment link for a URL the row holds. The row wraps and its buttons are 44 px high at
1099 px and below ([scenario UI-T3](../scenarios/UI-web-ui-render.md)).

### Work

- **Now** (`#work`): the title "Work", the switch Now, Stuck, Next with counts, then one card per project with open
  work: name (link to the project page), "<n> of <m> workers busy", the blocker sentence
  ([below](#blocker-sentence)), and the cells **Working**, **Checking and merging**, **Next** (two titles, then "and
  <n> more" or "Change the order", to `#work/next`) and **Merged today** (two titles). A row is the task title (link),
  its time in the state and one flag: "waits for you" (amber), "fanin handles it" (neutral) or "longer than usual"
  (red). From 1100 px the card is a board row (200 px head and four equal columns); below, the cells stack and an
  empty cell and Merged today are not drawn. Empty cells say "Nothing is being worked on.", "Nothing is in checks.",
  "Nothing is waiting.", "Nothing yet." Projects without open work are one line: "No open work: a, b". *Replaced by the [additions](#additions-to-the-target-approved-2026-12-27-not-built): the
  switch has Parked, the card has four numbers above its cells, and "Merged today" is "Last merged", drawn on the phone too.*
- **Stuck** (`#work/stuck`): "What is not moving, why, and who acts. fanin handles these; nothing here needs you.",
  a pointer card "<n> more wait for you. They are in the Inbox." when the Inbox is not empty, then the rows of
  `inbox.handled`. Empty: "Nothing is stuck. Every task has a worker or a place in the order." *Added 2026-12-27, not built: the
  fold "What is stopped" on the row of a red main.*
- **Next** (`#work/next`): the [Queue view](#queue-view-scenarios-ui-r30-ui-r31-ui-r32-ui-r33-ui-r34-ui-r35-ui-r36)
  under the Work title and switch, with its filters folded behind "Filters" and the target words. Its commands,
  drag, keys and Undo are unchanged. The stop line sits here.
- **Project page** (`#project/<name>`): "‹ Work", the name, "Pause…" or "Resume", "Add a task", the line "<n> of <m>
  workers busy" with the policy sentence when the daemon sends one, the blocker sentence, the lists Working,
  Checking and merging, Next and Merged today with counts, and the links "Change the order" and "Numbers for
  <project>". A project with exploration runs ([explore](explore.md)) has the section "Exploration": the last run
  with its state and time, the findings with severity and state, their files as link buttons, and "Confirm" and
  "Ignore" on a new finding. A finding is no Inbox item: nothing waits for it. *Replaced by the [additions](#additions-to-the-target-approved-2026-12-27-not-built): "Merged today" is
  "Last merged", and numbers, hosts, milestone and parked tasks come with the [project page](#project-page-not-built).*
- **Task page**: the [Task view](#task-view-task-page-and-drawer-approved-2026-12-13) with these changes: the steps
  read Queued, Working, Checks, Merge, Done; an Inbox item of the task is drawn as the open card under "Your
  decision"; the link buttons follow; a working task has "Send the worker a note…", "Watch it work" and "Stop…". *Replaced by
  the [additions](#additions-to-the-target-approved-2026-12-27-not-built): the links stand under "Connected".*

### Blocker sentence

`project_info[].bottleneck` is built by the daemon (`internal/api/attention.go`), because the browser only draws;
`fanin overview` and the TUI print the same text.

| Field | Meaning |
|---|---|
| `kind` | `error`, `paused`, `hold`, `merge_lock`, `pr_limit`, `workers`, `other`, `empty` or `none` |
| `head` | The headline, two to five words |
| `text` | One or two sentences |
| `held` | The number of open tasks this cause holds back |
| `used`, `limit` | Only for `pr_limit` and `workers`: the numbers of "n of m" |

Rules:

1. **One cause per project**: the first in this order that holds at least one task: `error` (the project config is
   unreadable), `paused`, `hold` (a project hold), `merge_lock`, `pr_limit`, `workers` (every worker is busy), `other`
   (the `why_nothing` line). With no open task the kind is `empty`; with open tasks and nothing held it is `none`.
2. **The sentence names three things**: the cause with its numbers, how many tasks it holds back, and what ends the
   wait. "5 of 5 pull requests are open, so 90 tasks wait for a free place. The next one starts when one merges."
3. **Plain words**, as in the word table. No task id, no state name of the daemon, no relative time (the text would
   age between snapshots).
4. **Red pull requests change the sentence.** "4 of 4 pull requests are open and 2 of them are red, so nothing
   merges yet. 11 tasks wait for a free place."
5. **Paused**: "Nothing starts while paused" and "6 tasks wait. Resuming starts 4 of them right away; 2 follow."
6. **Empty**: "Nothing queued" and "Add a task with “+” or fanin task add."
7. **None**: "Nothing waits" and one sentence that counts what is worked on and what is in checks.
8. **Numbers agree.** `held` equals the count of the tasks whose waiting reason is that cause. Singular and plural
   are correct ("1 task waits").
9. **Fail closed.** A cause the daemon cannot read is `error` with the cause as text, never `none` or `empty`.

The Work card and the project page print `text` for every kind but `none` and `empty`; for `paused` they add
"Resume in Inbox" (`#inbox/pause-<project>`). *Added 2026-12-27, not built: for a stop that waits for you
"Decide in the Inbox" (`#inbox/hold-<id>`).*

### Long runs

- **Usual time.** `usual_seconds` of a task is the median working time (the wall time of its runs, summed) of the
  last 30 merged tasks with the same project, shape and size; with fewer than 5 of those, the same project and
  shape; with fewer than 5 of those, no usual time and no rule.
- **Flag.** A running task is long when its working time passes the larger of three times the usual time and the
  usual time plus 30 minutes. The snapshot carries `tasks[].long = {working_seconds, usual_seconds, since}`; Work
  and the task page say "longer than usual", and the task page "Working for <time>. Tasks like this usually take
  <time>."
- **Question.** When a long task starts the last run its limits allow (`budgets.max_runs_per_task`), or its working
  time passes six times the usual time, fanind asks once, kind `long`: "<task id> has been working for <time>. How
  should it end?", detail "Usual for a task like this: <time>." (the Inbox item's `detail`), options "Stop and restart with a note" (free text;
  recommended), "Let it run one more hour" and "Stop it and keep the branch". The worker keeps working while the
  question is open. Answers: the first hands the task over to a fresh run with the note; the second closes the
  question and asks again after 60 minutes if the task still runs; the third ends the run and pauses the task.
- **Commands.** `POST /api/v1/tasks/{id}/stop` (owner tier, body `{restart, note}`) does the first or third answer
  for any running task; `POST /api/v1/tasks/{id}/note` (owner tier, body `{text}`, 1 to 500 characters) hands a
  sentence to the running worker at its next step. Both are refused (409) for a task that is not running. The
  work is saved to the branch before anything ends; when that fails, nothing is stopped. A restart the owner asks for
  works also when `budgets.max_runs_per_task` is used up: it gives one more run, as a resume does.

### Report

- `#report`: the title, the range Today, 7 days, 30 days (the stats ranges `today`, `7d`, `30d`), "<range in words> ·
  all projects" (`#report?date=<yyyy-mm-dd>`, the link of the daily summary, shows that day's window instead), then **What happened without you** (four numbers Merged, Decided for you, fanin was stuck, Cost,
  and "<n> worth a look" with the most important decision; from the daily digest of the
  [autopilot](autopilot.md#digest)), **What would make it faster** (the two top suggestions of the ranking, each
  with its preview sheet, "Not now" and the applied state with Undo; "All <n> causes" to `#report/causes`; rules in
  the [bottlenecks mockup](../mockups/bottlenecks/README.md)), **Changes, and whether they helped** (one list for
  the owner's changes and fanin's: the change, who and when, "helped", "measuring" with its progress or "taken
  back", and the sentence of the result), **Numbers** (six: Merged, Usual time to merge, Merged without you, Review
  passed first try, Cost per merge, Workers busy; each with "on target" or "target <t> · missed"; "All numbers") and
  the link "Everything fanin and the workers decided". From 1100 px two columns.
- `#report/causes` "Where the time went": the ranking, one row per cause with its project, who acts ("you can
  change it", "you paused it", "waits for you", "fanin handles it"), a bar and the time.
- `#report/numbers` "Numbers": one list from `GET /api/v1/stats/summary` in this order, a row only for a measure the
  answer holds: `merged` "Merged pull requests", `cycle_time_p50` "Usual time from start to merge", `cycle_time_p85`
  "Slowest 15 % took longer than", `zero_touch_ratio` "Merged without you", `first_review_ready_ratio` "Review passed
  at the first try", `tokens_per_merge` "Cost per merged pull request" (its `usd_eq`, in USD), `slot_utilisation`
  "Workers busy", `auto_answers` "Questions fanin answered for you", `operator_runs` "Times fanin had to rescue
  itself". A row with a target says "target: <t>" and "on target" or "missed". Last: "Detailed statistics" to
  `#stats`.
- `#report/log` "Everything decided": "By fanin, by workers and by you. Nothing here waits for you.", the filter
  All, fanin, Workers, You, then the [decisions log](#worker-decisions-get-apiv1decisions-and-the-task-read) and the
  owner's acts in one list by time. A decision of fanin or a worker has "Change this…": a sheet with one field
  ("Say what should apply instead. If the work is already merged, fanin queues a follow-up task.") that sends the
  overturn. A rescue is an entry of this log and of its task's activity; the entry opens `#report/log/<run id>`, the
  page of that rescue (up link "‹ Everything decided"); there is no run list of its own.

### System

`#system` is a list of rows, each with one line of state: Settings ("Autopilot, away, rescue, daily summary,
look"), Hosts ("<n> of <m> reachable"), Deploy ("main is green · <n> merges not running yet"), Scheduled jobs
("next <time> · <n> failed last night"); a row is drawn when its data exists. The last line is the build. Each row
opens its page with "‹ System": the [Settings view](autopilot.md#settings) with the cards "Are you here?", "How
much fanin does by itself", "What always waits for you", "When fanin is stuck", "Daily summary" and "Look"; the
Hosts cards; the Deploy status; the [scheduled jobs](../concepts/recurring-jobs.md). Until the Settings view
exists, System holds the row "Look" with System, Light and Dark. *Replaced by the [additions](#additions-to-the-target-approved-2026-12-27-not-built): the Hosts row
reads "<n> have room · <n> full · <n> does not answer", the Hosts cards become the [Hosts page](#hosts-not-built), and
Settings gets the card of the [parked tasks](#settings-not-built).*

### States (D47)

- **Connection word** in the header: "Live", "Loading…", "Offline since <HH:MM>", "Not readable".
- **Offline or stale**: a red banner under the header, "No connection since <HH:MM>. You see the last known state.
  Buttons are off until it is back, so nothing is sent twice or on old facts." with "Try again"; every action
  control (`data-act`) is disabled and says so to assistive technology.
- **Read error**: the place shows one card, "This page could not be read", "The server answered with an error
  (<status>). fanin shows nothing rather than something old or wrong. Your tasks keep running." and "Try again".
- **Loading**: skeleton blocks with `aria-busy`; no spinner, no layout jump when the data arrives.
- **Unknown route**: "This page does not exist", "The link may be old, or the task was removed.", "Go to the Inbox".
- **Assistant off**: Ask says until when and why and links to the Inbox; no other place changes.

### Words (D43)

| Today | Target |
|---|---|
| slots, "1 of 2 slots", slot full | workers, "1 of 2 workers busy" |
| lane (the project row), lane chip | project |
| fix lane, expedite | "Start now as an urgent fix" |
| gate, gating, Gate & merge | checks, "Checking and merging" |
| hold, merge hold | "merges are stopped: <reason>" |
| lock #91 | "merging #91 now" |
| chain, "2 in chains" | "waits for <task>", "<n> tasks wait for this one" |
| dead wait, nothing drives this, undriven | "stuck: nothing moves it" |
| needs_owner, asks you, Asks you, Needs you | "waits for you"; the policy is "Ask me first" |
| being fixed | "fanin is handling it" |
| confirmation, Confirm | approval |
| ready for go, go | "Ready to merge", merge |
| operator run, intervention | rescue; "fanin was stuck" |
| overturn | "Change this…" |
| zero-touch merges | "Merged without you" |
| cycle time p50 / p85 | "Usual time from start to merge" / "Slowest 15 % took longer than" |
| PR, PR limit a/m, parked | pull request, "open pull requests at once", "waits for a free place" (*2026-12-27: "parked" is a word of the UI again, only for a task that waits to be released*) |
| revision, question id, head | Details only |

Built for the task page and the shared task components (UI-T12): the step bar reads Queued, Working, Checks, Merge,
Done (`verify` keeps its word); the pill words are "working", "in checks" and "waits for you" (`stateLabel`, so every
view that draws a pill shares them); the facts list says Checks and Pull request, the undriven facts say Blocks, the
drawer says "Working.", "Starts when a worker is free.", "Waits for you", "Nothing waits for you." and "Nothing is being
worked on or in checks."; the gate bar is named "What the merge needs" and its time split "Time in checks, by step"; the
repairs read "Take the report · check the pull request" and "Check the reported pull request again". Client words that named the gate follow: the pills "checks unknown" and "checks red" (`asks` reads "waits for you"), "Check state unknown." and "The checks are done; the pull request waits for you."; no client string of the task page says gate or slot. Sentences the daemon
writes (`waiting.text`, `gate.sentence`, `attention.reason`) are shown as they come. The queue, statistics, hosts and
deploy views keep the old words until their own tasks.

The words of the serial-parallel lanes of one project ("Lane", "lane frontend") stay: they name a setting, not the
project row.

### Tokens (D44)

Amber is `--s-owner` with its ground and means only "waits for you". "fanin is handling it" is neutral:
`--auto` `#4a5568` on `--auto-bg` `#eceef2` (dark `#b4bcc9` on `#262b34`); it has no warn colour. Red stays for
failed, expired, offline and "longer than usual". `--muted` is `#5f636b` (dark `#a3a9b1`). A green pill uses the text
colour `--ok-fg` `#12733f` (dark `#6fdc9b`) on its ground, which reaches 4.5:1. A page title uses `--fs-display`; its size is defined once, in the
[type scale](../design-concept.md#type).

### Requirements of the target

| ID | Requirement | Slice |
|---|---|---|
| UT-5 | Dismiss hides an expired row; a pending or answered row is 409, an unknown id 404; the queue and confirm tokens are 401 | N2c |
| UT-6 | `fanin go`, `fanin task cancel` and the owner MCP send their origin; `--confirm` sends `approves_now` | N2d |
| UT-7 | A request without `approves_now` sends one high note at once; a failed send is `notify_failed` and the row stays; away does not hold it | N2e |
| UT-8 | One reminder five minutes before expiry while the row is pending; none for an answered row; none twice after a restart; a request with less than five minutes left sends none | N2e |
| UT-10 | `inbox.items`: one table row per attention kind and question kind; an unknown kind is yours with the generic sentence; `confirm`, `question` and `held` give no item of kind `stuck`; `blocks` counts transitively | N4a |
| UT-11 | The order of `items`, and `count` without expired ones | N4a |
| UT-12 | Project and hold items, `handled` and `pulse`; a hold with an open fix task is handled, without one it is yours | N4b |
| UT-13 | An unreadable store fails the snapshot; it never serves an empty inbox | N4a |
| UT-15 | A note can carry a path; approval notes link to `#inbox/cf-<n>`, question notes to `#inbox/q-<id>`; the router accepts both | N5h |
| UT-16 | `confirmations[]` carries `title`, `effects`, `dependents`, `verb`, `danger`, `project`, `task_title`, `pr`; a line only for an effect the command applies | N6a |
| UT-17 | `GET /api/v1/confirmations/session`: `unlocked` and `until` from the cookie; an invalid cookie is `unlocked: false`, never an error that looks unlocked | N6a |
| UT-18 | The daemon's gate words and waiting sentences use the target words | N7c |
| UT-20 | `project_info[].bottleneck` by the nine rules; an unreadable cause is `error` | N8a |
| UT-21 | The usual time by project, shape and size with its two fallbacks; fewer than 5 samples give none | N9a |
| UT-22 | `tasks[].long` at, below and above the threshold; no usual time, no flag | N9b |
| UT-23 | The `long` question once per task and trigger; its three answers; asking again after 60 minutes; a failed handover leaves the question open | N9c |
| UT-24 | `POST /tasks/{id}/stop` with and without `restart`; 409 when not running | N9d |
| UT-25 | `POST /tasks/{id}/note`; an empty or too long text is 400; 409 when not running; a failed delivery is an error and records nothing | N9e |

| ID | Requirement | Slice |
|---|---|---|
| UI-T2 | An expired approval stays with "Ask again and approve…" and "Dismiss" | N2f |
| UI-T3 | Link buttons on the question card and the task page | N3b |
| UI-T4 | Inbox: headline, list, open card, empty state, "fanin is handling it" | N5a |
| UI-T5 | Inbox: the actions of every kind, "Later", the next card opens | N5b |
| UI-T6 | "Decided recently" | N5d |
| UI-T7 | The Inbox is the start page on every device; tab, nav, badge and title | N5e |
| UI-T8 | Now and the review pass are gone; their hashes redirect | N5f, N5g |
| UI-T9 | The one sheet for a merge, with the unlock first; closing it denies only a request it created (*replaced by the additions: closing it denies nothing*) | N6b |
| UI-T10 | The one sheet for a cancel and for "Approve…"; closing it on someone else's or an existing request leaves it pending | N6c |
| UI-T11 | No armed button is left | N6d |
| UI-T12 | The target words in the task page and the shared task components (built); the queue, the detail statistics, hosts and deploy follow | N7a, N7b |
| UI-T13 | Work, Now | N8b |
| UI-T14 | Work, Stuck | N8c |
| UI-T15 | Work, Next | N8d |
| UI-T16 | Project page | N8e |
| UI-T17 | Work is in the nav; Pipeline, Projects and Queue redirect; no inspector | N8f |
| UI-T18 | The four glance numbers on the Inbox | N8g |
| UI-T19 | "longer than usual" and the Inbox item of a long run | N9f |
| UI-T20 | Task page: note, watch, stop | N9g |
| UI-T21 | Report with its range and the six numbers | N10a |
| UI-T22 | `#report/numbers` | N10b |
| UI-T23 | `#report/log` with "Change this…" | N10c |
| UI-T24 | "Changes, and whether they helped" | N10d |
| UI-T25 | Report is in the nav; Stats and Decisions leave it | N10e |
| UI-T26 | System and the gear; no "⋯" menu | N11 |
| UI-T27 | Scheduled jobs under System | with the build of the [scheduled jobs](../concepts/recurring-jobs.md) |
| UI-T28 | Ask as the fourth tab, `#ask/<thread id>`, `#ask/about/<id>`, "Ask about this"; one uncounted Inbox item per thread with open proposals | the assistant's UI slices 13 and 14 |
| UI-T29 | Offline banner, action controls off, the connection word | N13a |
| UI-T30 | Read error card, skeletons, the unknown-route page | N13b |
| UI-T31 | Every target route is in the overflow, axe and shot lists | N13c |
| UI-T33 | "What happened without you" | changed task |
| UI-T34 | "What would make it faster" and `#report/causes` | changed task |
| UI-T35 | Settings under System, the Away pill, the policy sentence | changed task |
| UI-T36 | "Why it is yours" from the class, the limit item, fanin's decisions in the log | changed task |
| UI-T37 | The stop line in Work, Next | changed task |
| UI-T38 | The agent in a task's Details and in a Work row | changed task |
| UI-T39 | "Time in checks, by step" on `#report/causes` | changed task |
| UI-T40 | Explore findings on the project page | changed task |

### Additions to the target (approved 2026-12-27, not built)

The owner approved additions to the target on 2026-12-27: [concept](../mockups/ui-target-additions/concept.md), mockup
[`index.html`](../mockups/ui-target-additions/index.html), D48 to D51 of the [design concept](../design-concept.md).
Where they and the target differ, the additions win; the sentence of the target they replace says so in place. Each
build task brings its own requirement IDs and updates this section to the code as built.

Four decisions of the owner hold for all of it:

1. **Approving a concept puts its parked tasks into the order at once.** There is no further release.
2. **A merge is one Inbox item**, never a question and a go.
3. **Closing the approval sheet leaves the request waiting.** Only "Deny" denies it.
4. **"Parked" means a task that waits to be released.** A pull request that waits is not called parked in the UI.

#### Navigation (not built)

The binding rules, the address of every object and what is a link are in the [design
concept](../design-concept.md#navigation-binding) (D49 to D51). For the pages that means:

- **Names.** A task, project, host, milestone, run or "main is red" named in a sentence of the daemon is a link too.
  The daemon sends these names as typed references; the page never takes a sentence apart.
- **Addresses.** A filter, an order, a search text and the open host replace the history entry. Beside the filters of
  the table, `#work?tasks=hide` hides the task cells and `#system/hosts?watched=1` shows the watched hosts. An address
  that names nothing known shows "This page does not exist".
- **Back** restores scroll, the open card, the filter and the focus; the link that was pressed is marked for a moment.
- **List strip.** "‹", "<list>, <n> of <m>" (back to the list) and "›" beside the up link, only after a tap in a list
  of two or more objects. The strip is off at its two ends ("‹" on the first, "›" on the last). The up link of a run is
  its task, that of a stop and of a milestone their project.
- **Jump search.** A button in the header, "/" or Ctrl/⌘ K; the field says "Task, project, host, #pull request, page".
  Empty it lists "Where you were" (at most 6) and "Waits for you" (at most 4). Every typed word has to match; the exact
  name comes first, then names that begin with the text, then the rest. Results stand in groups ("Waits for you",
  "Projects", "Hosts", "Pages", "Milestones", "Tasks") of at most 5, with "(5 of <n>)" when there are more, and "<n>
  matches" below. Arrow keys choose, Enter opens, Escape closes. No match: "Nothing is called "<text>"." with "Ask the
  assistant" and "Add it as a task".
- **Push.** A push opens `#inbox/<item>`, unfolded and at the top. A settled item says "This item is no longer waiting.
  It was decided or it expired. Everything decided says how.", with the link to `#report/log`.
- **Title.** The document title is "(<n>) <page title> · fanin", without the number at zero.

#### Work (not built)

- **Switch**: Now, Stuck, Next, Parked, each with its count.
- **The order holds (D48).** Now says "Projects that stand still come first. The order stays while you read." The order
  is: a project whose blocker sentence waits for you, one with any other blocker sentence, one with an Inbox item, the
  rest.
- **Hosts line** above the cards: "Hosts: <n> have room · <n> full · <n> does not answer", a link to `#system/hosts`.
  The last part is absent at zero.
- **Card.** The project name, then four numbers: "<n> of <m> workers busy" with the worker boxes; "Where its <n> open
  tasks stand" with the stand bar (working, checking, waits for you, held up); "<n> merged in 7 days" with the day
  bars; "Hosts it may use", one link with the state mark per host. Under them the blocker sentence, when there is one.
- **Its tasks.** The cells Working, Checking and merging, Next (two titles) and **Last merged** (the two newest, also
  of an earlier day). From 1100 px they are open and "Hide the tasks" / "Show the tasks" switches them for all cards;
  below they are the fold "Its tasks" with "<n> open · <n> next", and an empty cell is not drawn. A task that a red
  main stops has the flag "stopped: main is red".
- **Blocker sentence.** A project that waits for a host names the label it needs, what holds each host that has it, how
  many tasks wait and what starts the next one. A stop that waits for you ends with "Decide in the Inbox".
- **Stuck.** A red main is one row with the fold "What is stopped (<n>)": the pull requests ("green, waits to merge")
  and the tasks ("stopped while working"). They go on by themselves when main is green. There is no row of its own for
  a green pull request that waits behind it.
- **Next** says "The order in which fanin starts tasks, per project. Each line says what it waits for." It shows the
  first 5 tasks of each project, "<n> of <m> shown" and "Show 20 more". Filters: Project and Search. No match: "No task
  matches these filters."

#### Parked (not built)

`#work/parked` lists every task that waits to be released: "These tasks do not start until they are released. They
count nowhere else."

- **Rule per project**, a card at the top: "What fanin may start by itself", the projects under "fanin picks", "Fixes"
  and "Nothing", and "Change" to `#system/settings/parked`.
- **Filters**: Project; Kind (All, Waits for approval, Fixes, "Features, docs, tests"); Search over title and id.
- **"Released when you approve (<n>)"**: one fold per concept or mockup with its project, its number of tasks and its
  state; 5 tasks first, then "Show 20 more". `#work/parked/<concept>` opens that fold.

  | State | Sentence |
  |---|---|
  | "waits for you" | "Approve the concept and these tasks start in their order." and "Decide in the Inbox" |
  | "being written" | "A worker writes the concept. It comes to your Inbox when it is ready." |
  | "not started" | "Nobody has written the concept yet. These tasks wait until someone does, or until you release them one by one." |

- **"Other parked tasks (<n>)"**: 10 first, then "Show 20 more". Each row has its project, kind and reason: "only you
  release it", "fanin starts it when a worker is free", "fanin may pick it when a worker is free", or why fanin left it
  ("fanin looked at it and left it: <reason>"). The reason comes from the daemon.
- **Release** (in the row's Actions, and on the task page) acts at once: the task goes last in the order of its
  project, "Released. "<title>" is last in the order of <project>." with Undo, which parks it again.
- **Drop…** asks in a sheet: "Drop "<title>"?", "<id> is closed. It never started, so no work is lost.", "It does not
  come back by itself. Its text stays readable under Report, Everything decided.", "Keep it parked" and "Drop it". No
  Undo.
- **Empty**: "Nothing is parked. Every task has a place in the order."; with a filter "No parked task matches these
  filters."
- The task page of a parked task has the pill "parked", "Parked: <reason>.", "Release", "Drop…" and "All parked tasks".

#### Project page (not built)

- Head: the name, "Pause…" or "Resume", "Add a task"; the line "fanin merges when everything is green" or "fanin asks
  you before every merge", and " · its tasks need a host with the label <label>" where that holds; then the blocker
  sentence.
- First the numbers: the worker boxes with "This is the limit of <project>, not how busy a machine is."; the stand bar;
  "<n> merged in the last 7 days" with "<n> in the 7 days before. One bar is a day." and 14 day bars with their
  numbers; "Its hosts", each with its state mark and "<n> workers of <project> there"; the milestone with its bar and
  "<n> of <m> tasks merged".
- Then the lists with their counts: Working; Checking and merging; Next (5, then "and <n> more"); "Parked (<n>)" with
  the rule of the project, "Change" and "Show them"; Last merged (empty: "Nothing merged yet."). Last "Change the
  order" and "Numbers for <project>". From 1100 px numbers and lists stand side by side.

#### Hosts (not built)

**The keeper judges, the page prints, also the limits.** State, measure, sentence, every number and every limit come
from the daemon ([host load](api.md#host-load), [placement](placement.md#the-keeper)); the page computes none of them,
although the mockup does.

- **States**: "Has room", "Full: <measure>", "No answer", "Only watched". The measures read places (`workers`), disk,
  memory (`memory` and `swap`) and processor (`load`). A host that is unreachable or `unknown` is "No answer", never
  "Has room"; one with starts still charged keeps the state the keeper gives it. The sentence names the cause.
- **List.** The counts as a sentence; the switch All, Has room, Full, No answer with counts; the fold "Filter and
  order" with "Usable by" (a project) and "Order": what needs a look first (default), most room first, by name.
- **Default order**: "No answer first, then full, then has room."; among full hosts the one most tasks wait for comes
  first, then by name. It holds while the page is open: "<host> is full now. It keeps its place." and "Sort again".
- Watched hosts are left out and named: "1 host is only watched and takes no work." with "Show it". No match: "No host
  matches." with "Show all hosts".
- **Row**: name, state mark, "<n> tasks wait", "<n> places free" or "since <time>", then Processor and Memory as load
  bars and Workers as "<n> of <m>" with the worker boxes (a bar above 12 places). Without an answer the values are "–".
- **Detail** (`#system/hosts/<host>`). One host is open at a time: below 1100 px it unfolds in place, from 1100 px it
  stands beside the list, the first host at first. Top to bottom:
  1. The state in one sentence with value, limit and "Full since <time>."
  2. What waits: "<n> tasks of <project> wait for room here. Next: <task>" or "No task waits for this host right now.";
     for a host with free places and waiting work, why they do not start here.
  3. Processor, Memory, Workers and Disk, each with its value, its bar and its limit in words. Workers says "Places for
     tasks. It says nothing about how busy the machine is."
  4. "The last 12 hours": the trend, "Full for <time> of 12 h" or "Never full in 12 h", and "As a table" with one row
     per hour.
  5. "Works there now (<n>)" with task, project and run; the labels; "Usable by" with the projects.
  6. The previous and next host of the list; "j" and "k" do the same.
- **No answer**: "No answer since <time>.", what happened to its tasks, "Last reading, <time>" with "These numbers are
  old.", and "Unknown while it does not answer." for its work.
- **New from the daemon**: the readings of 12 hours in steps of 10 minutes with their gaps (today only the last one is
  kept), memory and disk totals, the labels and the need of a project, "full since", the waiting tasks per project and
  the next of them.

#### Run page (not built)

`#task/<id>/run/<n>`: the up link to the task, "Run <n> of <m>", "One worker on <task> in <project>", a switch over the
runs when there are several. The card holds the state (an ended run: "ended", why, and "fanin started run <n+1>."),
Host ("no worker now" without one), Started, Branch, Last commit and Pull request. Below: "What it did" (`/activity`)
and "Its checks" (`/checks`).

#### Hold page (not built)

`#project/<name>/hold`: "Merges of <project> are stopped", who acts and since when, the cause ("main is red: …") with
"An urgent fix is working." or, when it is yours, "Decide in the Inbox". Facts, each a link: Fix, Red run, First red
commit, Pull request that waits. Then "What is stopped (<n>)". Without a stop: "Merges of <project> are not stopped"
and "Everything green merges in its turn."

#### Milestone page (not built)

`#project/<name>/milestone/<id>`: the title, "Milestone of <project>", its goal, the bar with "<n> of <m> tasks
merged", "Still open (<n>)" with the line of each task, and "Its parked tasks" when it has some.

#### Inbox (not built)

- **"Connected"** takes the place of "Open the task" on an open item and heads the links of the task page: one button
  per neighbour that exists, in this order: Task, Stop, Project (an item without a task, or a rescue), Runs on, Worker,
  Pull request ↗, Checks ↗, Milestone. The task page has Branch ↗, the concept or mockup ↗ and "Ask about this" too.
- **Concept item**: the pill "Concept to approve", "Approve the concept "<title>"?", "A concept is never approved
  automatically.", "<n> parked tasks wait for it", "Open the concept ↗" with "Look at it first." and "See its <n>
  parked tasks".

  | Choice | Effect |
  |---|---|
  | Approve | "Its <n> parked tasks are released and start in their order." Then: "Approved. <n> parked tasks are released." |
  | Request changes | "You write what to change; the worker revises the concept. Its tasks stay parked." |
  | Reject | "The concept is closed. Its tasks stay parked until you release or drop them." |

  A mockup that has parked tasks says so and releases them the same way. In the order of the list an item counts its
  parked tasks with those it blocks.
- **One item per merge**, with Checks and Review as links. A merge that changes protected files is the same item: "It
  changes protected files. In every project such a merge is yours.", and the row "Protected files" names them. When you
  close the sheet of a merge, its request stands in place of the item until it is decided or expires.
- **"Send it back…"** stands beside "Merge…": "Send <pull request> back?", "The worker gets your note and changes the
  pull request. This version never merges. When the new one is green, you are asked again.", the field "What should
  change? (needed)", "Keep as it is" and "Send it back", which is off without a note.
- **Red main that fanin could not fix**: "<project>: main is red and fanin could not fix it", with the fold "<n>
  stopped", then
  - **"Try another fix…"**: "fanin queues one more urgent fix with your note. Merges stay stopped until main is
    green.", the field "What should it look at? (needed)" and "Start the fix";
  - "Let merges go on…", a sheet that names the pull requests that can merge into the red main, the tasks that go on
    and "If main is still red after the next merge, fanin stops merges again.";
  - "Later". While fanin still repairs it, it is no Inbox item: it is handled.

#### Settings (not built)

- The card **"What fanin may start from the parked tasks"** (`#system/settings/parked`): "Per project, when a worker is
  free and nothing else can start.", then one switch per project; a change acts at once with Undo.

  | Choice | Meaning |
  |---|---|
  | Nothing | "Only you release tasks." |
  | Fixes | "fanin starts parked fixes, in their order." |
  | fanin picks | "An agent of fanin picks parked fixes and tasks of concepts you approved, and says why." |

  Below: "Features without an approved concept always wait for you. fanin starts nothing from here while a project is
  paused or the model budget is low."
- System gets the row "What is new" (`#system/new`); the list behind it has its own approved mockup.

## Navigation, links and owner decisions of 2026-12-20 (approved, not built)

The owner approved ten changes on 2026-12-20 after a UX review of the whole web UI against a clickable target
picture (D23 to D32 of [design-concept](../design-concept.md)). The [target of 2026-12-22](#target-inbox-work-report-ask-approved-2026-12-22-not-built) replaced D27,
D28, D30 and D32 and parts of D24 and D26; this section says what holds. Until a build task ships a change, the
text it replaces describes the running code. Each build task updates the replaced text to the code as built and
adds its scenario IDs to `docs/dev/scenarios/UI-web-ui-render.md`.

- **Task view (D23).** The [Task view](#task-view-task-page-and-drawer-approved-2026-12-13) below is the target, and
  TV-7 and TV-10 win over the older design-concept rules: five steps, select then send on every device. The armed
  button goes everywhere and the confirm block of TV-11 is the one sheet (D41).
- **Page header (D24).** Every view starts with the same page header: title, state pill, actions at the right, one
  meta line. The breadcrumbs and the sticky up bar are replaced by the one up link of D45. Every "← Now" and
  "← Stats" link goes; browser back returns to the previous page, the up link to the parent.
- **Deep links (D24).** Every view and object has a URL, as listed under
  [Places and routes](#places-and-routes-d38-d45). A route change pushes a history entry; only the normalisation of
  an old or partial hash replaces it. *Replaced by the [additions](#additions-to-the-target-approved-2026-12-27-not-built): a filter, an order, a
  search text, the open host and previous or next in a list replace it too.*
- **Links inside and out (D25).** A project name opens `#project/<name>` wherever it is drawn; a task id opens
  `#task/<id>`; "#n" of a pull request opens the task that owns it. *Replaced by D49: "#n ↗" opens the pull request, the task
  link stands beside it.* Out of fanin: "Repository ↗" on the project page
  (`project_info[].repo_url`), "↗" beside a pull request number (`pr_url`) and the branch on the task page (UI-29
  `forge_links`), each in a new tab with "(GitHub, new tab)" in its accessible name. Without the URL the "↗" is not
  drawn. `repo_url` is not in `project_info` yet and is added with the first build task that draws it.
- **Project page (D26).** `#project/<name>` is the page of one project, as described under [Work](#work). The
  `#projects` list of collapsed cards is not built: Work, Now takes its place (D38).
- **Tabs (D27).** Replaced by D38: Inbox, Work, Report, Ask; the gear opens System. The fifth tab for the
  [assistant](assistant.md) that the owner had first chosen on 2026-12-22 is this fourth tab, `#ask`. It comes with the
  assistant's view (AS-52), whose slice adds it; until then the bar has three tabs. A tab is at least 64 px wide and
  its label never wraps.
- **Ready for go (D28).** Replaced by D39: a pull request that waits for the owner is an Inbox item; in Work its
  row carries "waits for you".
- **Wrapping controls (D29).** Every segmented control wraps to a further row; nothing scrolls sideways.
- **Insight strip (D30).** The strip goes with the pipeline (D38); the four glance numbers of the Inbox take its
  place.
- **Decisions (D31, fanin-1063, built by fanin-1064).** `#decisions` is the read-only log and the task page holds the
  Decisions section; see [Worker decisions](#worker-decisions-get-apiv1decisions-and-the-task-read). The Overturn form
  moved from the log row to the task, as a two-step form and confirm card. *Target (D38,
  D43): the log is `#report/log` "Everything decided", and a row offers "Change this…".*
- **Being fixed (D32).** Replaced by D44: "fanin is handling it" is neutral, without a warn colour.

## Task view (task page and drawer, approved 2026-12-13)

Target design of `#task/<id>` and the pipeline drawer, approved by the owner on 2026-12-13
([mockup and notes](../mockups/task-view/README.md)). It is built by the tasks TV-1 to TV-18 below; until a task ships,
the text above for that part (the `#task/<id>` row, UI-R07, UI-R22, UI-R14a) describes the running code. Each task
updates this section to the code as built and adds its scenario IDs (`docs/dev/scenarios/UI-web-ui-render.md`).

*Changed by the [target of 2026-12-22](#target-inbox-work-report-ask-approved-2026-12-22-not-built): the page is reached from Work and the Inbox and has the up link
"‹ <project>" (D45); the five steps read Queued, Working, Checks, Merge, Done (D43); the owner card is the Inbox
item of the task, under "Your decision"; the confirm block of TV-11 and every armed button are replaced by the one
sheet (D41); the desktop has no drawer, so "Drawer" below and TV-17 are not built.*

**Order of the page.** Top to bottom, the same on the phone, the desktop page and the drawer:

1. **Head.** Meta line: project and task id (`--fs-meta`). The short title (`--fs-title`, at most three lines with
   ellipsis, full title as tooltip); never the prompt, which lives in "Task text".
2. **State.** One sentence: the state word, since when, where ("Needs you · stopped 25 min ago, before the pull
   request"). Under it a five-step bar: Queued, Running, Gate, Merge, Done. Passed steps carry a tick, the current one
   is bold with a coloured bar (accent while moving, amber when it waits for the owner, red when failed). Every step
   reserves the width of its bold label, so marking a step never shifts the layout. Verify is no step: it is a row
   under the gate checks and in "Checks and evidence".
3. **Owner card** in the place of today's Now box, when `attention.owner` is set: the plain reason
   (`attention.reason`), the question, every option with its effect in one sentence (`options[].description`) under
   its label, the recommended option preselected and labelled "Recommended", and one send button inside the card,
   directly under the options, whose text names what it sends ("Send: Start a fresh run", "Resume: start run 3").
   Changing the choice changes the button. A question without descriptions shows the label alone; the empty effect
   line keeps its place so the gap is visible. When nothing needs the owner, the same place holds a neutral **Now
   card**: the worker's latest progress report as the headline and three earlier ones under it (running), the gate
   checks with their state (gating), the merge fact and PR link (merging, done).
4. **Sections.** One bordered list of collapsed rows, each with a title, a one-line summary and a chevron (the row
   anatomy of the Projects view); an open row takes the band colour. In this order: "N tasks wait behind this",
   "Activity" (the five newest events in plain words, one label per event type, then "Show n earlier", and "Older
   events pruned (n)" when the retention pass pruned the task's older events, OB-39), "Checks and
   evidence" (verify block and evidence panel, VU-25, VU-26, VF-40), "Task text" (with "Edits (n)" inside), "Details".
   A section without content is not drawn: no "none yet" cards.
5. **Details** holds what the owner rarely reads: the raw error text (`attention.detail`), question id and kind,
   revision, shape, model, branch, runs with their end state, context %, token count, number of reports, gate verdict
   string and head, build hash. None of these appear elsewhere on the page.

**The needs-owner sentence appears once.** The stage warning line goes; the state sentence and the amber step carry
the state, the card carries the reason, and Activity names the event in a few words ("Opening the pull request
failed") without the error body, which is in Details.

**Select, then send, on every device.** The options are radios for mouse, keyboard and touch alike; a click or tap
on an option only selects it. This replaces the mouse one-click answer of UI-R07 for the task page, the drawer and
the review pass (one code path in `answerUI`). Drafts of a free-text answer and the selection survive a live
re-render.

**Destructive options ask again.** An option with `options[].destructive` (Cancel the task, and any other option
whose effect cannot be undone) is outlined red when chosen; the send button loses its filled style and ends with "…".
Pressing it opens a confirm block in the card in place of the button: the consequence in words ("The branch and the
open pull request are closed; 3 tasks that wait for it stay queued without it."), "Keep the task" on the left, "Yes,
cancel it" (red) on the right. Only "Yes" sends. **This replaces the armed button of UI-R07 for Cancel task and every
destructive answer**: on a phone a double tap on the same spot confirms an armed button by accident, and four seconds
are short for reading a consequence. Go, hold Lift, Resume and project Resume keep the armed button. The UI never
guesses destructiveness from a label: without the flag an option is not destructive.

**Design concept.** Select then send and the confirm block change binding rules of
[`design-concept.md`](../design-concept.md): section 4 (the Confirm button and Answer options components, plus a new
Confirm block component) and section 5 (the confirm rule, where Cancel task leaves the armed button for the confirm
block), and the [reference page](../design-concept/index.html) draws them. Since the owner's decision of 2026-12-20
(D23) the design concept carries these rules; TV-10 and TV-11 update the reference page in their own PR.

**Failed and paused tasks use the same card.** Resume and Cancel are two options with effects ("Resume: start run 3
of 5", "Cancel the task…"), not a button plus the "More actions" menu of UI-R22; the optional "Reason (logged)" field
shows only while Resume is chosen. The menu stays for running and gating tasks.

**Layout.**

- **Phone (up to 1099 px).** One column. The page reserves the tab bar's height plus
  `env(safe-area-inset-bottom)` at its end, so the tab bar never covers content: the last option and the send button
  of the card can always scroll fully above it. Nothing is pinned over the page (send button variant A of the mockup).
- **Desktop page.** Two columns: left the head, the state and the card; right (440 px) the sections with Activity
  open. The options sit in two columns with tighter rows, so question, options and send button fit a 1440 x 900
  window without scrolling.
- **Drawer.** The same component in the phone layout at the drawer width (UI-R14a), with the close button and "Open as
  a page"; the drawer's second implementation in `pipeline-drawer.js` goes. Focus, scroll and live re-render rules of
  UI-R14a hold unchanged.
- **Style.** As the approved Projects view: one accent, amber only for needs-you, red only for failed and destructive,
  three text sizes from the existing scale (`--fs-meta`, `--fs-body`, `--fs-title`; form fields keep
  `max(16px, 1rem)`), 44 px targets (options 56 px, the send button `--target-main` 52 px).

**API needs.** The task read (`GET /api/v1/tasks/{id}`) and the snapshot gain, each additive (no field changes
meaning for an old client except `attention.reason`, which becomes plainer):

| Field | Content | Task |
|---|---|---|
| `title` | At most 80 runes for every task: an explicit title (edit) gets the cap intake gives the first line; a stored longer title is cut on read | TV-1 |
| `runs_max` | `max_runs_per_task` of the project, for "run 2 of 3" | TV-1 |
| `attention.reason` | One plain sentence per `attention.kind` and, for forge errors, per cause: what happened and whether waiting helps. An unknown cause gets the generic sentence of its kind, never a guess | TV-2 |
| `attention.detail` | The raw text that `reason` carries today (HTTP status, ids, "auto-refused …"); empty when it equals the reason | TV-2 |
| `options[].destructive` | true for an option whose effect cannot be undone; absent means false | TV-3 |
| `options[].description` on daemon questions | Every question fanind raises itself fills the effect of each option, with the count of tasks waiting behind where it matters | TV-3 |
| `gate_verdict.checks[]` | `{name, state}` per gate check ("3 of 4 passed" is a count over it) and `gate_verdict.review_round`; an unreadable check is state `error`, never `passed` | TV-4 |

Event labels need no API: the UI keeps one plain label per `event.type` (TV-14) and shows failure events by label
only; the event detail stays in Details.

**Implementation tasks.** Serial in this order (each touches files the next one reads); the API tasks come first.
Every task's acceptance holds a real-render browser check (`scripts/render`, Chromium) of `#task/<id>` at 390 x 844
and at 1440 x 900 with fixtures for needs-you, running and failed, asserting that the owner card, its last option and
its send button are fully visible above the tab bar (bounding boxes, after scrolling the card into view). The API
tasks carry failure-path tests (unreadable store, forge or gate answer is an error, unknown cause or kind fails
closed).

| # | Task | Model | Why this model |
|---|---|---|---|
| TV-1 | API: title cap on edit and read, `runs_max` | Sonnet | Two additive fields with a clear rule |
| TV-2 | API: plain `attention.reason` per kind and forge cause, `attention.detail` | Opus | Wording rules in `internal/api/attention.go`; an unknown cause must fail closed, not read as harmless |
| TV-3 | API: `options[].destructive`, descriptions on daemon questions | Opus | Touches every question producer (`internal/owner`, `milestone`, `permission`, `ask`); a missing flag on Cancel defeats TV-11 |
| TV-4 | API: `gate_verdict.checks[]` and review round | Opus | Gate and forge reads; an unreadable check must stay an error |
| TV-5 | UI: page end reserves tab bar plus safe area | Sonnet | One CSS rule and its render test |
| TV-6 | UI: head (meta line, clamped title, state sentence); chips row and warning line go | Sonnet | Markup and CSS from the mockup |
| TV-7 | UI: five-step bar without layout shift; verify leaves the bar (until then the page's bar has six steps, each a label over a 4 px line: past green with a tick, current blue, amber while it waits for the owner, red with ✗ when failed, also while the task waits for the owner; UI-T32) | Sonnet | `drawerStage` already gives the step |
| TV-8 | UI: sections list with summaries and chevrons; empty sections hidden | Sonnet | Rearranges existing blocks |
| TV-9 | UI: Details section; raw error, ids, runs, context, tokens, verdict, build move there | Sonnet | Moves existing output |
| TV-10 | UI: owner card, select then send everywhere, effect lines, button names the choice; UI-R07 answers updated | Opus | Changes the one answer pattern of task page, drawer and review; drafts and live re-render must survive |
| TV-11 | UI: destructive confirm block; Cancel leaves the armed button | Opus | A wrong step cancels a task |
| TV-12 | UI: failed and paused as Resume and Cancel options with the reason field; UI-R22 updated | Sonnet | Maps two existing commands onto the TV-10 card |
| TV-13 | UI: gate rows in the Now card from `checks[]` | Sonnet | Draws the TV-4 list |
| TV-14 | UI: plain event labels per type in Activity | Sonnet | A table and its test |
| TV-15 | UI: running Now card with the latest report as headline, live through the task stream | Sonnet | Stream and events exist |
| TV-16 | UI: desktop page in two columns | Sonnet | Grid and the two-column options |
| TV-17 | UI: drawer renders the task view component; second implementation in `pipeline-drawer.js` goes | Opus | Focus and scroll rules of UI-R14a must hold across the swap |
| TV-18 | UI: render and a11y assertions over the whole view | Sonnet | Assertions over the fixtures |

The full task texts, ready to queue, are in [`tasks.md`](../mockups/task-view/tasks.md).

## Pending confirmations (SCENARIOS UI-R42)

Go and Cancel task only ask ([owner](owner.md#confirmation-of-go-and-cancel), ADR-0023): the 202 answer is a pending
confirmation, the notice says "Go asked: approve it" or "Cancel asked: approve it", and the next snapshot carries it
in `snapshot.confirmations` with the task's attention `confirm` (UI-37). `confirmcard.js` owns it. The snapshot also
keeps expired rows (`status: expired`, UT-4); the page draws and counts none of them. It orders the pending ones by
`expires_at` itself, newest first, so a task with several shows the newest one's card.

- **An owner item like a question.** `needsItems` lists each pending confirmation (those whose `expires_at` has not
  passed on the page's clock and whose `status` is not `expired`), oldest first, as kind `confirm` after the
  questions and go PRs and before failed runs,
  dead waits and holds. So it counts in the header "Needs you" number, the phone "Needs you" tile and the insight
  strip, and the review walks it with the kind label "Approval". There is no separate list, view or nav entry.
- **The card (UI-T1).** A head line with the eyebrow "Approval" and the countdown pill, the heading (`confirmTitle`), a
  definition list, then Approve and Deny. Heading: "Merge <project> #<pr>?" for a go ("Merge <task id>?" without a pull
  request); for a cancel "Cancel <task id>?", with cascade and n open dependents (`openDownstream`) "Cancel <task id>
  and the <n> tasks that wait for it?", else with a replacement "Cancel <task id> and replace it with <r>?". The rows
  are **Action** ("Merge" or "Cancel", bold), **Task** (the id in mono linking to `#task/<id>`, then its title; a task
  not in the snapshot shows the id alone), **Effect** and **Asked by**, which is drawn only when the confirmation has
  `requested_by`: "Asked <age of requested_at> ago by <who>." (web "you, in the web UI", cli "you, on the command
  line", mcp "an assistant (owner MCP)", api "the API"; an origin the page does not know shows as it is).
  - Effect of a cancel with cascade and dependents: "Cancelled together with the <n> tasks that wait for it", the
    dependents (id, title; at most 5, then "and <k> more") and the line "Replaced by: no task". With a replacement:
    "Cancelled and replaced", the replacement and "Nothing waits for it, so no other task is cancelled" or "<n> tasks
    wait for <r> instead". Else "Cancelled alone. The <n> tasks that wait for it stay in the queue." or "Cancelled.
    Nothing waits for it." A reason follows on its own line, as written.
  - Effect of a go: "Pull request <project> #<pr> merges" ("It merges" without one) and "No task is cancelled or
    replaced". One task reads in the singular ("the 1 task that waits for it").
  - The countdown reads "expires in <m:ss>", amber, red below 2 minutes, outlined so it shows on the card's owner ground, and one timer of a second rewrites every
    countdown on the page (it stops when none is left). At 0:00 it reads "expired", Approve and Deny are off and send
    nothing; the next snapshot removes the card.
  - `confirmSentence` is the one-line form "<task id> · <title> · <first effect sentence>" (no title for a task not in
    the snapshot; only the first letter of the sentence is lower-cased, so a project name keeps its case). The review
    uses it as the item's title when the task is gone.
  - Approve is filled as the primary button, Deny is not.
  - In the review the buttons move to the footer and get the keys 1 and 2; on touch they are 52 px high
    (`--target-main`). The task page and the drawer show the same card at the top (the drawer's body, the task page right
    under the head); the task's pill is "waits for you" (`pillState`) and it sits in the Needs-you band.
- **Answering.** Approve and Deny post `/api/v1/confirmations/{id}/approve|deny` with an empty body and no
  Authorization header, through `post` with `noSignIn`, so a 401 never starts the OIDC sign-in and the request is never
  kept in `sessionStorage`. A refusal other than 401 (409 for one that expired or was answered elsewhere) shows the
  API's message in the notice, never a silent no-op. An answered or expired confirmation disappears with the next
  snapshot (the answer refreshes it; an expiry shows within the snapshot cache's 10 s).
- **How the UI holds the confirm credential** ([ADR-0024](../adr/0024-web-ui-confirm-session-cookie.md)). The page
  holds no token, as for sign-in. A 401 on approve or deny opens the modal "Unlock approvals" with one password input.
  Its value goes once, as `{"token": ...}`, to `POST /api/v1/confirmations/session` by a plain `fetch` (not `post`, so
  nothing is replayed or stored), and the input is cleared before the request. fanind sets the HttpOnly, SameSite=Strict
  cookie `fanin_confirm` (path `/api/v1/confirmations`, 8 hours, signed with a key derived from the confirm token);
  then the approval is sent once more. A wrong token keeps the dialog open with the API's message; Cancel sends
  nothing. The token never reaches a static asset, the snapshot, `localStorage`, `sessionStorage`, the URL or a
  variable that outlives the request (`TestOA80NoAssetOrSnapshotCarriesTheConfirmToken`).
- **Go and Cancel buttons (UI-R43).** Go stays the primary action of a PR ready for go (drawer, task page, review);
  Cancel task sits in "More actions" of the drawer and the task page for every task the daemon can cancel (backlog,
  queued, running, gating, needs_owner, paused, failed) while no confirmation of it is pending; the review card keeps
  it for a failed task only, so the other items keep one row of actions. Both keep the arm and
  confirm click of UI-R07; their answer is the pending card.
- *Target ([D40, D41](#target-inbox-work-report-ask-approved-2026-12-22-not-built)): an expired confirmation stays for
  24 hours with "Ask again and approve…"; Go and Cancel task ask and approve through the one sheet instead of the arm and
  confirm click; the list item is an Inbox item of kind `approval`.*

## Sign-in and commands (SCENARIOS UI-R06)

The page holds no token (the confirm cookie of [Pending confirmations](#pending-confirmations-scenarios-ui-r42) is set
by fanind, not kept by the page). Reads and commands send the session cookie fanind set after the OIDC sign-in
([api](api.md#web-sign-in-scenarios-ui-r06)); `EventSource` sends it too. On load the page asks `GET /api/v1/whoami`
and shows the user and a "Sign out" button in the header (sign-out posts `/auth/logout` and reloads).

A 401 on a read or a command means the session ended. When `whoami` says `oidc`, the page goes to
`/auth/login?return=<path, query and hash>`, so sign-in lands on the exact route (a `#task/<id>` deep link). A command
that got the 401 is kept in `sessionStorage` (the request, no secret) and replayed once after the return, at most ten
minutes later. A sign-in that returns within 30 seconds still unauthenticated is not repeated: the notice says the
daemon still refuses. Without `oidc` the notice says no sign-in is configured; behind the trusted proxy the proxy's
header is the login (PA-5). A refused or failed command shows the API's error message in the notice bar.

## New task (SCENARIOS UI-R23, UI-R60)

`#new` (`newtask.js`) is a form that queues a task through `POST /api/v1/tasks`: project, model, priority, shape
(`pr` sends `task`; `analyze`; `plan`), text, allowed paths, lane and optional after-ids (suggestions from the
snapshot's task ids, Enter or a comma makes a chip). The entry is the "New task" link in the header, behind "⋯" on the
phone. It sends the session cookie like every command and holds no token: the queue route takes anything the owner
route takes. Mockup: [new-task](../mockups/new-task/index.html) (approved by the owner 2026-12-21).

- **Fields.** Model lists `project_info.models` (the models of the project's worker kind) after "Project default",
  which sends no model. Lane is shown only for a project with `lanes` in `project_info`: "From the paths (<lane>)"
  sends none and names the lane the last check derived, or one of the lanes. Priority is `normal` or `high`. A
  project change drops a model or lane the new project does not have. Empty optional fields are left out of the body.
- **Allowed paths.** A combobox over the project's repo tree: about 150 ms after the last keystroke (and on focus) it
  reads `GET /api/v1/projects/{p}/paths?prefix=<typed>` ([api](api.md), IN-25) and lists the answer, folders (ending
  in `/`, with their file count) first. ↑↓ move the active option (`aria-activedescendant`), Enter or a tap on a
  folder opens it in the field, on a file makes a chip; Enter with no active option, a comma or **Add** makes a chip
  of the typed text, so globs (`*`, `**`) work; Esc closes the list. A project on another host (409) shows the API's
  message under the field and the field takes typed paths. A newer read drops an older answer.
- **Intake check.** About 400 ms after the last change of any field, the form sends the same body as the add to
  `POST /api/v1/tasks/check`, intake's own dry run ([intake](intake.md#dry-run-and-repo-tree-scenarios-in-24-in-25)), so
  the browser never re-implements a rule. The panel "Intake check" (under the text on the phone, a sticky column right
  of the form from 1100 px) shows the answer: "Intake accepts this task." (`ok`); each finding with its code and
  message (`warn`); under `intake.strict` the findings as refusals and "refuses thin tasks" (`strict`; for a weak worker
  kind, `weak_kind`, the panel names the kind instead, IN-31); when the add `queues` the task despite findings (a
  rerouted task with no thin-task finding, IN-32), they are listed under the accept line with nothing to confirm; a 400 or 404
  at the field it names (`fieldOf`: 404 the project, an intake message by its first word: `after`, `no task text`,
  `priority`, `allowed_paths`, `model`, `lane`; else in the panel) (`refused`); a 5xx, a 401 or no answer as "The
  intake check failed" (`failed`); a 2xx that is no JSON counts as failed. A `default_allowed_paths` or `paths_unchecked` notice is a note
  under the panel, never a finding. A newer check drops an older answer; without a project or a text no check is sent
  (`idle`). Each change paints the pending state at once (`data-pending`, "· checking…" in the head, Queue disabled);
  the settled answer is spoken once through the polite status region `#nt-live` outside the repainted view ("Intake
  accepts this task.", "Intake check: 2 warnings."); the view adds the region empty when it opens, so the first
  answer is heard too. A project change stops a pending tree read.
- **Queue.** The button is enabled only when the check of the current input answered `ok`, or `warn` and the owner
  ticked "Queue it with these N warnings" (it then reads "Queue with N warnings"). Pending, `strict`, `refused` and
  `failed` keep it disabled. A confirmed add sends
  `accept_warnings`, without which intake refuses a task with findings (IN-26). Any change that alters the list of
  finding codes clears the tick. A path typed in the paths field but not added is not dropped: Queue chips it and
  checks again, and the next press queues. A success shows "Task <id> queued" and opens `#task/<id>`; a refusal of the add keeps
  every input and shows the API's message at its field, any other above the button.
- **Layout.** One column up to 1099 px (project, model and priority stacked), the button full width;
  targets 44 px; nothing scrolls sideways at 360, 390 and 1194 px with long paths, chips and warnings. The form state
  outlives a live repaint, and the render shell gives focus and caret back to its text fields (`#newtask textarea`,
  `#newtask input[type=text]`) and focus to the shape radio by its id (`nt-shape-<shape>`), so typing and arrow keys
  continue through a check. The task textarea is one node for the view's life: a repaint while the form is shown
  (a keystroke, a settled check, a live snapshot) rebuilds the form around it (`graft` in `newtask.js`) and never
  detaches it, so undo, a hand resize (its inline style), its scroll and an IME composition survive.

## Edit a queued task (SCENARIOS IN-13)

A task with `editable` (queued or backlog, no run yet) shows an "Edit" button in the Now box of its page and in the
pipeline drawer; it is the primary action there, else it sits behind "More actions". In the drawer it opens the task
page with the editor (`taskedit.js` `editOpen`). The editor holds the text, title, model, priority and the waits
(task ids, separated by spaces or commas). "Preview" shows each changed field before and after, the text as a line
diff (`+`, `-`); "Save" sends `PATCH /api/v1/tasks/{id}` with only the changed fields, "Back to edit" and "Close"
send nothing. A refusal (a started task: 409 naming `--replacement`; an intake rule: 400) keeps every input and
shows the API's message in the editor. After a save the page reloads the task and shows the intake warnings above
the Now box until the next edit. A task that started meanwhile shows the replacement path instead of the editor. The
editor state outlives a live repaint. "Edits (n)" under the task text lists the edits newest first with time, actor,
the changed fields and, folded, the values before the edit. Phone and desktop share the layout; the editor never
scrolls the page sideways.

## Live view (SCENARIOS UI-R29)

The owner looks in on a running worker from the task page, also on a phone, without a shell. The data is
`GET /api/v1/tasks/{id}/live` ([api](api.md#live-view-scenarios-ac-20ac-23)); `live.js` draws the view, `livetext.js`
holds its pure parts (stream parser, line tint, elapsed time), `live.css` its style. The owner approved mockup
variant A (fanin-782); these are its UX decisions:

- **Entry.** A running task whose newest run still works has a `Live` button first in the Now box's action row of the
  task page (next to Hold lift and the other actions), with a green dot while the run is live. It opens a view and
  sends nothing; the UI-R22 rule of one primary command is about commands, so Live does not count against it.
- **Phone and tablet (up to 1099 px):** a bottom sheet over the task page at half the screen height (50 dvh), so the
  task header (title, state) stays visible behind it. A grab handle on top (44 px target, `aria-expanded`) toggles it
  tall (90 dvh). **Desktop (1100 px and up):** a 480 px side panel on the right; the page's `main` moves left of it,
  so the task page (plan, timeline) stays usable.
- **Header:** "Live", the task id and "read-only"; a connection pill (Connecting, Live, Paused, Ended, Full, Error);
  buttons for wrap, full screen and close, each a 44 px target with an `aria-label`.
- **Under the header:** the run state, the elapsed time of the run (ticks every second while open) and the number of
  viewers; then the newest progress note of the task as "NOTE …" from the page's own read. A note sends no stream
  event (OB-15), so while the newest run has not ended the page reads the task again every `TP_NOTE_POLL_MS` (20 s;
  skipped while the tab is hidden) and the note follows.
- **Terminal:** dark in both themes, monospace, the last screen of the pane as text (the daemon strips ANSI). Lines
  wrap by default; the wrap toggle (`aria-pressed`) switches to one line per row with sideways scroll. A light tint
  marks tool calls (`⏺`/`●`), diff lines (`+`/`-` after a line number, or at column 0 not followed by another sign or
  a space) and thinking (`✻`, `∴`, `Thinking`); a list item `- x` and `---`/`+++` headers stay plain. It follows the
  bottom; scrolled up, it stays put and a pill "Jump to latest (n new)" counts the frames since, a tap jumps back.
- **Footer:** "Read-only · nothing stored · refreshes at most once a second, only on change".
- **States**, each with a banner (`role="alert"`): Paused (the tab is hidden: `visibilitychange` aborts the stream,
  coming back reconnects), Ended ("Run ended", the last screen stays; a 409 on open reads "The run is not working
  now"), Full (503 from the viewer cap, "Try again"), Error (a failed read, a dropped stream or a network error,
  "Retry now").
- **Full screen:** the ⤢ button lays the view over the whole screen for long watching on a phone; it again or Escape
  leaves it.
- **Lifecycle:** the stream is a `fetch` with an `AbortController` (an `EventSource` cannot tell a 503 from a drop);
  close, a hidden tab, and leaving the task page (`tpSettle` after each render) abort it, which ends the daemon's
  reads. One view is open at a time; opening another task's view closes the first.
- **Theme:** the panel uses the page's palette (`--overlay`, `--line`, `--fg`) and follows light and dark; only the
  terminal keeps its own dark colours.

## Header logo (SCENARIOS UI-R50)

The header's `h1.brand` holds the brand mark and wordmark of `docs/brand` (owner request 2026-12-16, design concept
D35), not a link:

- **Markup.** An inline svg `.bm` (viewBox 64 × 64 in a 28 × 28 px box): the cut-out mask `#brand-cut` (the one mask
  id of the header, distinct from the splash's `#mkcut` and the flyers' `#fly-cut-*`), three wedge paths `.w1`
  `.w2` `.w3`, each masked, and the amber dot `.d`; then the outlined wordmark `.bw` (viewBox `80 10 142 48`,
  44.4 × 15 px, the horizontal lockup's proportions: 0.5 px after the mark box, its top 6.6 px below the mark's) and an
  `sr-only` "fanin", so the heading's name stays "fanin". Both svgs are `aria-hidden`.
- **Size.** `.brand` is a flex row one line of the title type high (`1.45em`), the mark centred in it, so the header
  keeps the height it had with the text "fanin" at 1440, 1194, 700, 699, 390 and 360 px; at 320 px the text wrapped the
  header to a second row and the narrower mark keeps it on one (never taller).
- **Phone.** Below 700 px (the D1 breakpoint) the wordmark is `display: none`: the mark alone.
- **Colours.** Tokens only: `--mark` for the wedges and the wordmark, `--brand-amber` for the dot, light and dark.
- **Reconnect pulse.** While the header word is not `live` (`offline`, `reconnecting`), `paintFresh` sets
  `.brand.reconnect` and the three wedges pulse in turn (`brand-pulse`: opacity 1 to 0.35 and back, 1.2 s, infinite,
  delays 0, 150 and 300 ms); the dot stays still. Under `prefers-reduced-motion: reduce` nothing loops: the wedges
  stand at 0.45. On `live` the class goes.
- **Splash handoff.** On the first load the splash flies its end frame into this logo
  ([web-splash](web-splash.md#handoff)); the logo is hidden (`.brand.handoff`, opacity 0, never `display: none`) only
  while the flight runs.

## Live updates

After the first snapshot the page opens `GET /api/v1/events?after=<last_seq>` and re-reads the snapshot (debounced)
on every event. The browser reconnects by itself and resumes with `Last-Event-ID`. The nav shows `live` or
`reconnecting`; on a failed snapshot read the notice bar says so and the last data stays visible.

## Event flow and render shell (SCENARIOS UI-R08)

- `progress` and `token_usage` change nothing the snapshot shows: the main stream does not refresh on them. The
  main stream listens only to the snapshot's `stream.refresh_types` and `stream.heartbeat_event` (`livestream.js`);
  app.js keeps no list of event types. Each heartbeat or refresh event re-arms a watchdog of two `heartbeat_ms`; when
  it runs out the header shows "reconnecting" and the stream is reopened (UI-R28). The task page's stream listens to
  every `stream.event_types`.
- The snapshot read sends `If-None-Match` with the last `ETag`. A 304 repaints nothing and counts as fresh data for the
  freshness header (UI-R16).
- The task page opens one stream per task after its read, with the page's last event seq as cursor; the browser's own
  reconnect sends `Last-Event-ID`. An error shows "reconnecting" in the same header word as the main stream.
- `shell.js` `renderShell(routeKey, paint)` is the one render shell: it captures the focused control (a free-text
  answer by question, an insight item by `data-key`, else by id) with its caret and the scroll of the page and of
  the tablet task column, runs the paint, and restores them. A typed-in field always gets focus back; scroll is
  restored only for the same route key. It replaces the three separate rescues.

## Keyed rendering

A refresh does not rebuild the desktop pipeline (SCENARIOS UI-R39, UI-R40). `renderPipeline` still builds the whole
graph with `el()` and text nodes (never `innerHTML`), then `keyed.js` lays that fresh build over the live `#pipe`:

- Containers (`#pipe`, the scaler, the canvas, a queue block) carry `data-keyed`: the live one takes the fresh one's
  attributes and its children are reconciled.
- Every child carries `data-key`: `t:<task id>` for a node or a queue row, `lane:<project>`, `fold:<id>`,
  `queue:<project>`, `colhead`, `edges`, `idle` for the rest. A child equal to the fresh one (`isEqualNode`) stays, a
  changed one is replaced, a new one is added and a gone one removed; a kept child moves only when out of order.
- So a task that changes project or queue group is drawn once, at its new place, and the nodes of unchanged tasks keep
  their identity (focus, scroll and hover stay). The edges are drawn again on each render.
- `render()` in `app.js` places the view's nodes in `#main` (`place`), so the kept `#pipe` stays where it is. The phone
  cards and the other views are rebuilt as before.

## Render check

CI renders every view from fixture data, so the review sees pictures of the page the PR builds
(SCENARIOS UI-1, UI-2; the artifact contract is [review](review.md) "The render check").

- **Fixture fanind.** `internal/api/renderfixture` serves the real `api.Server` and the embedded web UI on
  `127.0.0.1` from an in-memory source seeded from `internal/api/testdata/render/fixture.json`: five projects,
  open questions, ready PRs, holds, runs, a month of stats rows (`stats`: tasks, tokens, CI runs and slot hours, read by the stats routes for their window), `project_info` (host, forge and slots per project, `Stella` paused,
  `JIT-Pack` with the override colour `orange`), and two hosts of which one is unreachable. Its clock is fixed, it has no
  workers, no network and no store file. A fixture that does not parse, names an unknown field or has a task
  without a project is an error at start. Start it with
  `go run -tags render ./internal/api/renderfixture/serve -addr 127.0.0.1:7421`; it prints its URL and the fixture token.
- **Shooter.** `scripts/render/shoot.js` (Playwright, version pinned in `package.json` with a lockfile) opens each
  view with the fixture token and writes `render/<view>-<viewport>.png` for 1280, 390, 360, 320 px and landscape
  844x390 (a phone layout; `#pipeline` only at 1280): `now` (phone), `decisions`,
  `task` (`#task/fanin-cutover-2`), `hosts` and `stats` (`#stats`; no mockup, but a dark shot), `stats-drill` (`#stats/cycle_time_p50`, light and dark), `task-edit` (`#task/fanin-cutover-3` with its edit history, IN-13), `queue` (`#queue`; the fixture serves `GET /api/v1/queue` from its tasks with `model.WaitingOf`; no mockup, but a dark shot, UI-R30), `new` (`#new`, the New task form at 390x844, 360x780 and 1194x834 in the light and the dark scheme; the fixture has no intake, so the form shows its idle check, UI-R60). A view listed in `scripts/render/compare.txt` also gets
  `<view>-dark-<viewport>.png` (dark colour scheme) and `mock-<view>-<viewport>.png` (1280 and 390 only), the approved mockup
  ([fanin-ui-v3.html](../mockups/fanin-ui-v3.html)) at the same hash. The list holds at most three views, so the
  artifact stays within the 20 files of the review's default.
- **Large fixture (UI-R12).** `internal/api/testdata/render/large.json` has eight projects, one with about 120 open
  tasks (chains, a long queue), four idle. `scripts/ci-ui.sh` serves it on `127.0.0.1:7422`; `pipeline-large` shoots it at
  1440x900 and fails unless all eight lane heads are visible without vertical scrolling, `pipeline-phone-large` at 390 px
  fails above a page height of 2400 px. The 1440 viewport is used by that view only.
  A vertical-scroll failure also lists the overflow (`scrollHeight - innerHeight`) and the `offsetHeight` of
  `body > header`, `main` and each direct child of `main`, so the element that makes the page too tall is named.
- **Hundreds fixture (UI-R38).** `renderfixture.GenerateJSON(GeneratedSeed)` builds 400 tasks across six projects in
  every task state (chains inside a project, a run per running task) from a fixed seed, so the same seed gives the same
  bytes; `scripts/ci-ui.sh` serves it with `serve -generate` on `127.0.0.1:7423`. `pipeline-hundreds` shoots it at
  1440x900 and fails unless it draws a lane per project, the unfolded queues show their rows, the page still does not
  scroll sideways and the edges meet their nodes; `pipeline-phone-hundreds` at 390 px wants a card per project.
- **Failing the render.** A page error, a request that answers 4xx or 5xx or fails, or a page or its body wider than its
  viewport (`scrollWidth > innerWidth`; the body never scrolls sideways) fails the run with the view, width and cause. The event stream
  (`/api/v1/events`) stays open by design and is the one request whose abort is not a failure.
- **Never a command.** The script presses no answer, go, cancel or hold button and uses the fixture token only.
- **Error switch.** The fixture server answers a client's next `POST /api/v1/...` with an error once after
  `POST /_fixture/next-answer?answer=stale|409|503&client=<id>` (a stale revision, a conflict, a busy daemon); an unknown
  answer or no client is a 400. The client is the request's `X-Fixture-Client` header, which every page of the browser
  tests sends with its own id: the test files run at the same time against one fixture server, and a command of
  another page never takes the answer. `GET /_fixture/event-types` lists `model.AllEventTypes`. Browser tests use it for the error paths; an
  in-browser interception (`context.route`) is for network errors only.
- **Unit and browser tests.** `make ci` runs the pure Node tests (`make ui-unit`: `pipeline.test.js`,
  `viewports.test.js`), which need Node and no browser. `make ci-ui` (`scripts/ci-ui.sh`) builds and starts the
  fixture, runs the browser tests (`npm run test:ui`) and the shooter in the pinned container. A PR that touches
  `internal/api/web` needs a green `ci-ui`; the `render` CI job runs the same script on every PR and loads the pinned image from the Actions cache (`scripts/ci-ui.sh load`; a miss pulls once and saves it) instead of pulling it on every run. The browser test files run one after another (`--test-concurrency=1`): the fixture's next-answer switch is global.
- **Fixture start.** `scripts/ci-ui.sh` starts each fixture through `scripts/start-ready.sh`, which waits for the
  server's own `listening on` line (printed after it bound the port), never a fixed wait. A fixture that exits first
  fails the job at once with its exit status and log; one that prints nothing within 50 s fails with its log. On any
  red the script prints both fixture logs. `scripts/test-checks.sh` proves both failure paths.
- **CI.** The `render` job in `.github/workflows/ci.yml` runs `scripts/ci-ui.sh`: the fixture, then the tests and the
  shooter in `mcr.microsoft.com/playwright:v1.65.1-noble` with `--network host`, and uploads `render/` as the artifact
  `fanin-render`. A project turns the check on with `review_checks: [{kind: render, artifact: fanin-render,
  widths: [1280, 390]}]`.

## Tests

`internal/api/board_test.go`: one golden file per board section from one fixture (`testdata/board.*.golden.json`,
`go test ./internal/api -update`, `ready`, `running`, `gating` and `failed` included); a task that moves
through the stages between snapshots and a running or gating task without a PR (UI-7, UI-8); the hosts view with an unreachable host and a failing fleet.
`internal/api/hosts_test.go`: the host load (`testdata/hosts.golden.json` with two hosts, a host without projects,
an unreachable host that keeps its load and last read, a moved project).
`web_routes_test.go`: the files are served, the tree has no `.go` file, and the request `app.js` sends for an answer
logs the same event as the CLI client. What the page sends is checked in a browser (`app-requests.test.js`), never
by searching the source.
`scripts/render/stats.test.js` (UI-R20): the nav, the route and title, range and project in the URL, the headline, throughput and flow, loading, empty and error states, the phone Today section at 390x844 and 820x1180, contrast in light and dark.
`scripts/render/stats-drill.test.js` (UI-R21): the five cards and their breakdowns, the health lines, every number a drill link, the drawer (rows, sum, focus, Escape, close), host and empty, loading and error states, an unknown measure, the drill page at 390x844 and 820x1180, contrast in light and dark.
`scripts/render/hosts.test.js` (UI-23): two hosts, an unreachable one, capacity 0, no workers, no hosts (tab hidden, empty state).
`scripts/render/splash-controller.test.js` (UI-R25, UI-R50, `make ui-unit`): the fast paths, the handoff and `handoffScene` (start on the end frame, landing on the header boxes, one-way motion, the stagger); the splash state machine and its frames with a manual clock; the P2 scene's end frame against the brand mark, the wait loop, the outro under the cap.
`scripts/render/brand.test.js` (UI-R50): the header logo at 1440, 1194, 700, 699, 390, 360 and 320 px (the header height against the text "fanin", the 28 px mark, the wordmark from 700 px at the lockup spacing, the heading named "fanin", no link, no sideways scroll), the reconnect pulse on a dropped stream and its end on `live`, with and without reduced motion.
`scripts/render/splash.test.js` (UI-R25, UI-R50): the handoff at three viewports in light and dark (CLS 0 from load, the header in place, the landed frame equal to the header logo pixel for pixel), the 120 to 400 ms cross-fade, a key in the handoff; the wait frame, the end frame equal to the static logo pixel for pixel in light and dark, the phone, reduced motion, the outro under 1200 ms, held and failed snapshot, skip, CLS 0, the real CSP, the fuse.
`scripts/render/helpers.js`: the shared snapshot builders, stub daemon and fixture helpers of the browser tests.
`scripts/render/app-errors.test.js`: a refused command (stale, 409, 503 through the fixture switch; a network error),
a first load that fails, a notice, a read error and a draft that survive a refresh, and a dropped event stream (UI-R05).
`scripts/render/auth.test.js`: the header user and sign-out, no prompt and no stored token, the return to the exact route,
the repeated action, a refused sign-in without a loop, an unconfigured sign-in (UI-R06).
`scripts/render/eventflow.test.js`: quiet events cause no snapshot read, a 304 repaints nothing and is fresh, the task stream appends without a re-read and reconnects from its cursor, the shell keeps scroll (UI-R08).
`scripts/render/freshness.test.js`: the first-load backoff and empty state, action and load messages apart, the error body shapes, the freshness header, the stale band with disabled actions, resync on visible and online, Retry of a failed send; all on the injected clock (UI-R16).
`scripts/render/drafts.test.js`: a free-text draft and its focus survive an event, a draft stays with its question when the selection changes, a draft survives a dropped connection and a reload, free text is a 16 px textarea, an unchanged snapshot repaints nothing (UI-R03).
`scripts/render/app-requests.test.js`: the answer request without any Authorization header, the board stream's
listeners for exactly the refresh types and the heartbeat, the task stream's for every event type, the page loading as
one module script (UI-R05, UI-R11, UI-R28).
`scripts/render/live.test.js` (UI-R29): the live view at 390x844 (half-height sheet under the task header, no
sideways page scroll, 44 px buttons, tint, handle, full screen), wrap and jump to latest, paused on a hidden tab and
resumed, ended, close and leaving the page end the stream, Full and Error with their retry, and the 480 px side panel
at 1440x900 beside a usable task page in light and dark. `scripts/render/livetext.test.js` (`make ui-unit`): the
stream parser, the line tint and the elapsed time.
`scripts/render/livestream.test.js` (`make ui-unit`): a heartbeat fetches nothing, a refresh type does, missed
heartbeats mark the stream stale, on a manual clock (UI-R28). `scripts/render/eventflow.test.js` also shows the
indicator turn "reconnecting" when the heartbeats stop (UI-R28).
`scripts/render/pipeline.test.js`: the board layout (four columns, lanes, Needs-you band, rail counts and next task, chain order, edges; UI-12, UI-R12, UI-R41).
`scripts/render/queue.test.js`: the queued rail of the large fixture at 1440x900 (one rail card instead of 120 nodes, no edge into it, under 2400 px, the reason line, the next task selects into the inspector, the drill-down to the Queue) and no rail overflow at 1100x768 (UI-R23).
`scripts/render/ipadboard.test.js`: the board in WebKit with a touch screen at 1194x834, 1180x820, 1440x900, 834x1194 and 390x844, light and dark: no card title cut, no sideways scroll, column widths identical with the inspector empty, selected and Gate & merge filled, every running card inside the board with 50% of the viewport left to it, 44 px targets on a coarse pointer (UI-R41). The shooter
also renders `#pipeline` at 1280 px and fails when a column, lane, rail card, edge or the Done drill-down is missing (UI-13).
`scripts/render/confirmflow.test.js` (UI-R42, UI-R43): one pending cancel at 1440x900 and 390x844: the Needs you count
and tile, the review order (question, go, Confirm, hold), the sentence, Approve and Deny on keys 1 and 2 and 52 px on
touch, the "waits for you" pill in the band, the card first in the drawer and on the task page, Approve without an
Authorization header, the unlock dialog after a 401 (token once to the session route, nothing stored), a 409 in the
notice, and Go and Cancel task answering with the card.
`scripts/render/queuecmd.test.js` (UI-R58, also 360x800): Priority (high, normal, low), Move (top, bottom, before, after) and Lane from the task page and the Queue view behind one confirm, the refused cases (owner only, invalid lane, not queued), no request before Apply, 44 px targets and no sideways scroll at 1400, 1194 and 390 px.
`scripts/render/confirm.test.js`: arm, countdown, disarm after 4 s on the injected clock, confirm, a digit alone sends nothing, a touch tap sends nothing until Send, one-button rows and the review footer, per view (UI-R07).
`scripts/render/drawer.test.js`: the inspector in a real browser against a stub daemon: scroll into view and exact restore on close, the empty state after Escape, the request of each action, the confirm click for go and lift (UI-14); the head layout, focus to the title and back on Escape, focus and scroll across a live re-render, width and node clearance (UI-R04b).
`scripts/render/queueview.test.js`: the Queue view at 1400 px and on a 390 px phone: nav and tab, order, positions and reasons, folds, open and fold all, URL filters, search with dimmed context, the entry links from the Pipeline, the phone card and the task page, 44 px targets, no sideways scroll, the read error with Retry (UI-R30).
`scripts/render/queued-why.test.js` and `scripts/render/pr-capacity.test.js`: `queuedWhy` grouping, order and cap; the full PR chip, the queued rail's reason line, no chip without a limit, no overflow of the lane head at 1024 px, the phone card and the Now row (UI-R15).

`scripts/render/tablet.test.js`: at 768x1024, 820x1180 and 1024x768, light and dark, both columns show with the left 360 px wide and no sideways scroll; selection, route, focus and back; Projects fills both columns; 1100x800 shows the pipeline (UI-R18).
`scripts/render/waitclass.test.js` and `TestUI27_FixtureShowsPlannedAndStuckWaits`: the planned and stuck counts, the group `waitKind` and the fixture with both (UI-27).

`scripts/render/waiting.test.js`: the queued rail names the oldest task without a reason as next, a queued task shows `waiting.text` in the detail, the lane head shows `why_nothing`, and "Starts when a worker slot is free" appears only for a task without a reason (UI-R15).
`scripts/render/modules.test.js`: the state table against the Go state constants, the exported state lists, the CSS
breakpoints and lane head against the named constants, the snapshot index and the single module script (UI-R11). The
tests import the modules directly; the browser tests call them with `import()` in the page, as the CSP forbids eval.
A task that vanished between snapshots advances the review; `window.onerror` and unhandled rejections show in the
message line (UI-R11).

`scripts/render/typescale.test.js`: the font sizes of every fixture view on the scale (desktop and phone, in rem), the pipeline without zoom, 44/52 px targets with 8 px between them on a phone and at 1024 px without a coarse pointer, the named targets, hints gone and a compact header on a short phone screen (UI-R14b).
`scripts/render/a11y.test.js`: axe-core over every fixture view (desktop and phone) with zero violations; the drawer as a dialog (focus to its title, Esc, focus back to the node), focus into and out of the review pass, the tab counter text, node names, DOM order, the skip link and the per-view titles (UI-R14a).
`scripts/render/review.test.js`: review mode in a real browser against a stub daemon: queue order and count, auto-advance after an action, later and the end state, items resolved elsewhere and appended, keys, swipe, exact view restore (UI-15).
`internal/api/renderfixture`: the fixture loads and serves the snapshot, a malformed fixture is an error.
`scripts/render/selfcheck.test.js` (run by the `render` job): the shooter's check fails on a page error, a 4xx or 5xx
request and horizontal scroll, and passes a clean page.

## Task identity (SCENARIOS UI-30)

Wherever a task's id shows, its PR shows next to it as `#<n>` (`prchip.js`): pipeline nodes, queue rows, phone rows,
the task page head and decision items. The chip links to the `pr_url` of the task (snapshot and task read) in a new tab,
stays out of the row's own click and tab order, and does not wrap. A task without a PR shows nothing in its place. The
task page head adds the PR state: `open`, `merged` (state `post_merge` or `done`) or `closed` (`canceled`).
