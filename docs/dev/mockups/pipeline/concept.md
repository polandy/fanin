# Pipeline view: design concept

Placed by the [target of the whole web UI](../ui-target/concept.md) (approved 2026-12-22): the pipeline graph, the lane band, the inspector, the review pass and the insight strip are not part of it; the board of `#work` and the Inbox take their place. This concept describes the UI as built until those slices ship. Where this text names another place, tab, menu or word, the target wins.

Status: mockup; steps 5, 6, 7 and 9 of the implementation list are built (pipeline, detail drawer, phone layout, review mode), the rest is not. Revision 3 of `index.html` is the approved design (owner choice). Mockup: [`index.html`](index.html) (one self-contained file, no external requests).
Builds on [concept](../../concept.md), the [UI spec](../../spec/ui.md), the approved [v3 mockup](../fanin-ui-v3.html)
and the [UI review of 2026-11-28](../../reviews/ui-review-2026-11-28.md). Data: [api](../../spec/api.md),
`internal/api/wire`.

## What the view answers

The board answers "what is in which section"; the pipeline answers *what is moving, what is stuck, why, and what
that drags along*. Every element earns its place by one of these questions:

| Question | Element |
|---|---|
| What needs me right now? | Insight strip on top, ranked: questions, ready PRs, failed runs, red CI that blocks others, held merges, holds, paused projects, unreadable hosts. Each line has its action. "PR limit" is a warn item, not amber, and the strip has no Learning item (D30, owner 2026-12-20). |
| Where is a task in the pipeline? | Board columns **Queued rail · Running · Gate & merge · Done rail**, left to right, and a **Needs you** band per lane above them (see "Board columns" below). A moving or owner task is a card in exactly one place; queued and done tasks are counted in the rails. |
| What waits for what? | `after` edges between nodes, drawn from the waiting task to the task it waits for; the arrowhead sits on the dependency. Red edge: that task is stuck. Dashed: dead wait (it failed or was canceled). |
| What does a stuck task block? | Red badge with the count of open downstream tasks; downstream nodes get a red tint; the same number is in the insight line. |
| Is the project saturated, locked, held, paused? | Lane header: slot dots (`used/max`, a red extra dot for the CI fix slot on max+1), host, worker kind, merge lock chip with holder PR and lease end, hold chip with lift, paused chip with resume. |
| What is on the critical path? | Focus mode on one chain: the longest open path is drawn blue, the rest dims. |

## Variants considered

1. **Done on the left, Queued on the right (first revision).** Every dependency then points right, from the
   finished task to the one that waits, but the flow of work runs *against* reading direction: tasks move left
   as they progress, which the owner found backwards. Dropped after the first review.
2. **Pure DAG without stage columns** (force or layered layout). The dependency structure is visible but the
   stage is only a colour; "how far along is this chain" needs reading every pill. Also unstable: nodes jump on
   every snapshot.
3. **Vertical stages** (stages top to bottom, projects side by side). Works for one or two projects; five lanes
   side by side do not fit 1280 px and the mobile version is the same thing again.
4. **Chosen: stage columns Queued → Done, left to right, projects as horizontal lanes.** Work flows with the
   reading direction: a task enters at Queued and moves right until Done (the column header says so). An upstream
   task is always at least as far along as its dependents, so a dependency edge is drawn from the waiting task
   to the task it waits for and also points right; the legend reads it as "waits for the task the arrow points
   at". One rule for both: everything points towards Done. Rows inside a lane are packed per column in
   topological order, so a chain reads as one line and a sibling drops one row. Layout is deterministic from the
   snapshot, so a re-render after an event moves only the node that changed (CSS transition on `left/top`, one
   flash on the moved node, nothing else animates).

   "Needs you" is one column for `needs_owner`, `paused` and `failed`: all three stop until the owner acts, and a
   single column keeps the eye on one place. A gating task that is GREEN and waits for the go stays in Gating
   with a green `go` ring and in the insight strip; it is not stuck, the gate is done. *Changed (owner 2026-12-20,
   design concept D28): a PR that waits for the go is an owner card in the lane's Needs-you band, because everything
   that waits for the owner belongs in one place per lane.*

Filters dim non-matching nodes instead of removing them, so the layout and the edges stay stable while the eye
jumps between "needs you" and "moving". The project filter hides whole lanes. Focus mode is the one filter that
changes layout, and it says so in its bar (Esc exits).

## Board columns (variant B, owner-approved 2026-12-15)

Measured on an iPad in landscape (1194x834, 1180x820), the six stage columns with 56 px stubs used 35 % of the
viewport, clipped the bottom row, cut every title to one line, moved lanes sideways when a column got its first task
and lay a half-empty 360 px drawer over the board. The board is therefore a flow board of four columns:

| Column | Width | Holds |
|---|---|---|
| Queued rail | 184 px | one card per lane: the queued count, the next task (the daemon's `board.next`, else the oldest without a wait), the reason line, the backlog count, "Open in Queue →" |
| Running | 1 fr | the running cards, chain order (upstream first) |
| Gate & merge | 1 fr | the gating and merging cards; the pill is the gate phase word, the sub line its short reason |
| Done rail | 152 px | one card per lane: the done count, the newest done title, the last merge, "Merged →" (Stats merged drill-down) |

The owner stage (needs you, paused, failed, a question, and since 2026-12-20 a PR that waits for the go, D28) is a
band above the lane's columns. No column collapses: a
centre column without a task says "Nothing running." or "Nothing at the gate." Card titles wrap to three lines (rail
titles four). The page scrolls; the column head sticks under the page header; nothing scrolls sideways.

## Detail panel

From 1100 px the detail is the inspector, a permanent column of the page grid beside the board (360 px, 400 px from
1200 px; phone: a bottom sheet). It is not an overlay and the board never reflows for it: the inspector is always
there, so selecting a card swaps its content only and the board keeps its column widths. Empty, it lists Needs you,
Moving now and Merged today, each row a way to select the task. Selecting scrolls the page only when the card is off
screen; closing (button or Esc) empties the inspector and restores the page scroll from before the first selection.
Owner questions are answered in its Now box with the confirmation flow; the board carries no action button.
Sections, in the order the owner needs them:

1. Header: project monogram, id, title, state pill, revision, chips for shape, model, agent and host, PR, branch.
2. Stage strip: queued · running · gating · merging · done with the passed stages ticked.
3. **Now**: the one box that differs by state. Question: text, numbered options, recommended first, free text if
   allowed, the answer carries `question_id` and `revision` (409 stale refreshes). Gating: the structured verdict
   (CI checks, review, scope, head, next poll) and the go button (second click confirms, as in v3). Red CI: fix
   round n of m and what waits. Failed: run state, result text and resume / release / cancel. Blocked: what it
   waits for; dead wait offers `release --drop-after`. Merging: lock holder and lease; held merge offers lift.
4. Chain: upstream and downstream tasks with their state, and the Focus button.
5. Runs: timeline per run with agent, slot, state, result, tokens, fix rounds, stalls, context use.
6. Task facts: project, forge, merge policy, created, allowed paths, prompt.

Owner actions are the same POSTs the inbox and board use (`answer`, `go`, `cancel`, `resume`, `release`, `lift`,
project `resume`); the mockup toasts the call it would make.

## Mobile (390 px)

A zoomable canvas is useless on a phone, so the phone gets a different layout from the same data, not a scaled
one, and it discloses progressively: the first screen is what needs the owner, the rest opens on demand.

1. **Insight strip first**: three lines plus "n more"; each line opens the task's sheet. The event ticker and the
   project chips are desktop-only; the state segments stay.
2. **One collapsed card per project**, most urgent project first (questions, then stuck, then moving). The header
   is one tap target: project, markers for hold, lock, pause and host warning, slots used, chevron; below it a
   summary line counting needs-you, stuck, moving, queued and done. Only the first card is open on first visit.
3. **An open card** shows the banners with their actions (lift, resume), then each chain as a vertical rail in
   the same order as the columns, top to bottom: earliest stage first, the task that waits above the task it
   waits for, so the rail reads like the graph reads left to right. Finished tasks fold into one "n done · show"
   line at the bottom of the rail. Single tasks follow, sorted by stage, with their done ones folded the same way.
4. **A row** is title and state pill, the PR number when there is one; a reason line and the "blocks n" count
   appear only when the task waits for the owner or is stuck, and the primary action (Answer, Review & go,
   Resume) is inline only on those rows. Task ids, agents and timings live in the sheet.
5. **A state filter** other than All hides the rows that do not match and opens every card that has a match.

Tap a row for the bottom sheet; its primary action is a full-width button pinned at the bottom of the sheet,
thumb-reachable; the sheet scrolls under it. The tab bar from v3 stays. Tablet (700 to 1099 px, owner-approved
2026-12-05, UI-R18): two columns, Now at 360 px on the left and the selected task page on the right, with the same tab
bar; Projects fills both columns. The left column is the stage list (Needs you, Running, Gate & merge, Being fixed,
Queued with its counter, Done), the same list the phone's Now shows. The desktop board with the inspector starts at
1100 px.

## Review mode: "Needs you" as a triage flow

The graph shows where things stand; it is a poor way to work through everything that waits for the owner, because
each item sits in a different lane and the eye has to find the next one. Review mode is the inbox turned into a
focused, one-at-a-time flow over the same data.

**Entry point.** "Needs you (n)" is visible from everywhere: a button in the desktop page header next to the
ticker, the first entry of the sidebar, and the first tab on the phone. The count is the length of the triage
queue below, not only the open questions. At zero the button goes quiet but stays, so the owner can always check.

**Queue.** The queue is derived in the client from the snapshot, in a fixed order that puts the cheapest and most
blocking decisions first: open questions (oldest first) → PRs that are ready for the owner's go → failed runs →
dead waits (unless the upstream is already in the queue as a failed run) → active holds → paused projects. Red CI
in a fix round and host warnings are not in the queue: nothing the owner does there helps yet, so they stay in the
insight strip as watch items. Each item has a stable key (`q:<id>`, `go:<task>`, `failed:<task>`, `dead:<task>`,
`hold:<id>`, `paused:<project>`), which is what makes the place survive a refresh.

**One item at a time.** The card is the task's header plus the same "Now" box the drawer shows (question with
options, gate verdict with the go button, failed run with resume / release / cancel, hold with its fix task and the
held PRs, paused project with resume), followed by a context row: what the item blocks and a "Show in the
pipeline" link that leaves the mode with that node selected. The actions are the same POSTs as everywhere else.

**Acting and moving.** After an action the card turns into a short "Resolved: <action>" card and the mode advances
to the next pending item after half a second (immediately under reduced motion); a done item stays in its place
and in the progress bar, so going back shows what was decided. Items can be put off with Later: they are skipped
by the auto-advance and counted at the end. Previous and Next move freely over every item, resolved ones
included. New items that arrive on a refresh append at the end; an item that disappears on its own (someone else
answered) is shown as resolved rather than vanishing. The position is never lost by an action, a refresh or an
event.

**Progress and end.** The header shows "3 of 7" and a segmented bar, one segment per item: done, later (striped),
current, pending; clicking a segment jumps there. The end state depends on what is left: "All done · n handled",
"Done for now · n handled · m left for later" with a button that reopens the later items, or "Nothing needs you"
when the queue is empty. The "Back to the pipeline" button and Enter leave.

**Keyboard (desktop).** `j` / `→` / `↓` / `n` next, `k` / `←` / `↑` / `p` previous, `1`–`9` choose the option or
action with that badge, `g` go (second press confirms, like the button), `l` later, `o` show in the pipeline,
`Esc` leave. Every button on the card carries its key as a badge; danger actions (cancel) have no key.

**Phone.** Three big buttons (Previous, Later, Next) sit above the tab bar, thumb-reachable; a horizontal swipe on
the card moves too. The header shrinks to the position and the progress bar; the card scrolls under the buttons.

**Leaving.** The mode is an overlay above the current view, which keeps rendering underneath, so Esc or the close
button returns to the exact previous view: same page scroll, same canvas scroll and zoom, same selection and
filter. A view changed by "Show in the pipeline" is the one exception, by design.

## Visual decision

Two looks were compared on the same mockup, data and behaviour: the quiet, product-like one (`index.html`: white
panels, hairline borders, soft shadows, system font, state colour as the only accent) and a neo-brutalist one
(cream dotted canvas, ink borders, hard offset shadows, orange accent). The owner chose the plain look: revision 3
of `index.html` is the approved design. The neo-brutalist variant is not kept.

## Colour, contrast, motion

State colours are the v3 tokens (`--s-<state>` / `--s-<state>-bg`), light and dark via the same two selectors as
the existing UI; every state also has a pill text and an icon, so colour is never the only signal. Project colours
come from the v3 palette (`fnv1a(name) % 8`, overridable in config) and only mark lanes, monograms and the node's
left border. Edges: grey for a normal wait, red for a stuck upstream, dashed for a dead wait, blue for the critical
path. The legend (button and `l`) lists all of it. Motion: node moves and one flash per changed node, a ping on
the running dot; all off under `prefers-reduced-motion`.

## API gaps

The mockup is built from `wire.Snapshot` plus the fields below. Everything else (blocked, downstream counts, chain,
critical path, slot use, stage) is computed in the client from `tasks`, `runs`, `questions`, `holds`, `locks`.

| Need | Today | Proposal |
|---|---|---|
| Done tasks as nodes with their `after`, `pr`, `merged_at` | the snapshot holds open tasks only; `board.done.newest` has id, title, state | `snapshot.tasks` includes tasks done in the current batch (same rule as `board.done`), with `pr` and `updated_at` |
| State of an `after` target that is not in the snapshot (canceled, old) | unknown; `board.next[].blocked` is a bool only | `wire.Task.after_states` (`map[id]state`) or `wire.Task.dead_after []string`; the dead-wait edge and `release --drop-after` need it |
| Run agent, host, model, context use, last progress | `wire.Run` has id, number, slot, branch, state, budget, result | `agent`, `host`, `model`, `context_pct`, `last_progress` (text, at) on `wire.Run` |
| Structured gate verdict | `board.ready[].verdict` is one text line; the `gate_verdict` event carries the rest as `detail` | `wire.Gate` per gating task: `verdict`, `cause`, `head`, `checks[] {name, state, summary, url}`, `review`, `scope`, `at`, `next_poll_at`, `fix_round`, `fix_max`, `ready`, `held`, `merge_in_flight` (MG-11) |
| PR URL | task has `pr` number only | `pr_url` on `wire.Task` (the daemon knows the forge) |
| Project facts | `snapshot.projects` is a list of names | `snapshot.project_info[]`: `host`, `worker_kind`, `max_parallel`, `forge`, `merge_policy`, `paused` (at, by, reason), `color`, `repo_url` |
| Project paused flag | only visible through paused tasks and `project_paused` events | part of `project_info` above |
| Merge in flight | `locks[]` names the holder; `post_merge` state | `merge_in_flight` in `wire.Gate`, or an `in_flight` bool on `wire.Lock` |
| Question history on a task | open questions only | optional: answered questions on `GET /tasks/{id}`; the runs timeline shows them |
| Triage queue for review mode | derived in the client from `questions`, `board.ready`, `tasks` (failed, dead waits), `holds`, project pause | none needed now; `GET /api/v1/needs-you` could return the same ordered list later so the CLI and notifications agree with the UI |

None of these change a command; the view stays a reader of the snapshot and the event stream.

## Implementation, small PRs

1. `feat(api)`: `project_info` in the snapshot (config facts, paused state) and `pr_url` on tasks. Schema, spec, tests.
2. `feat(api)`: `agent`, `host`, `model`, `context_pct`, `last_progress` on `wire.Run` from the run record and the
   latest `progress` event.
3. `feat(api)`: structured `wire.Gate` from the stored verdict; `board.ready` keeps its line. Spec in `gate.md`.
4. `feat(api)`: done tasks of the current batch in `snapshot.tasks`, `after_states` on tasks.
5. `feat(ui)` (done, #155; no zoom, pan, filters, insight strip or legend yet): pipeline view, desktop, read-only: columns, lanes, nodes, edges, insight strip, filters, legend,
   zoom and pan. Fixture data for the render check at 1280 px, light and dark.
6. `feat(ui)`: detail panel with the per-state "Now" box and the owner actions, reusing the inbox and board POSTs.
7. `feat(ui)` (done; no insight strip or state filter on the phone yet, they follow with the desktop ones): phone layout: project cards, bottom sheet, pinned action, tab bar with Needs you, render check at 390 px.
8. `feat(ui)`: focus mode with critical path and column stubs; keyboard shortcuts; reduced motion.
9. `feat(ui)` (done; no sidebar entry, the header button and the phone tab bar are the entries, and the failed card offers resume and cancel, no release): review mode: triage queue, one-item card reusing the "Now" box, auto-advance, later, progress,
   keys and swipe, exact view restore; render check walking every item at 1280 and 390 px.
10. `docs`: user manual section for the view; `ui.md` gets the view table row and the render fixtures.
