# Queue view: design concept

Status: concept approved by the owner (mockup v2, 2026-12-09); steps 1 to 6 of the implementation list are built.
Builds on the [Pipeline concept](../pipeline/concept.md). Data: [api](../../spec/api.md) `GET /api/v1/queue`.

## What the view answers

Which task starts next in each project, and why does each other one wait. Order is per project, never global.

- Per project: running and gating tasks first, then "next up" in the exact order fanind picks (fix lane, high, then
  rank), numbered with the pick position.
- A task with `after` waits is "waiting", folded under the dependency it waits for ("7 waiting behind").
- Every row says why it waits: blocked by X, slot full, project paused, needs your go (an open owner question).
- Nav entry "Queue" next to Pipeline (a tab on the phone). The Pipeline's "+n queued - show" folds link here; the
  task page shows "pick #n".
- Filters: project, state (running / ready / waiting), priority; search over id and title (auto-expands chains, dims
  context); fold / open all chains. Phone 390 px: targets at least 44 px, filters behind a disclosure.
- Only `normal` and `high` are offered (no `low`); the API still accepts `low`.

## Moving

Row buttons, keyboard and drag (a grip; on the phone only the grip starts a drag). The moved row slides in place (FLIP 200 ms, none under
`prefers-reduced-motion`); after a move an inline effect line and an Undo toast, never a sheet over the list. The
details sheet is non-modal (right panel on the desktop, half-height in-flow sheet on the phone).

- "+ chain" tasks travel as one block (global toggle "Chains travel along", default on). Chains of 6 or more tasks and
  expedite need an inline confirm bar on the dropped row; expedite needs a reason and cannot be undone.
- Refused targets: another project, above running or gated tasks, a chain kid before its prerequisite or outside its
  chain; the row snaps back with a short reason.
- Keys: j/k select, Alt+up/down move, t top, p priority, left/right chain, Enter details, z undo, / search.

Backend: `POST /projects/{p}/queue/batch` (priority changes and moves of one project in one transaction; answers the
queue revision and the inverse batch for Undo, refused as `stale` once the queue changed), `POST /tasks/{id}/priority`,
`/move` (top, bottom, before, after), `/expedite` (reason required), `Task.Rank` (sparse, gap 1024).

## Data (built in step 1)

Decision: a new read-tier route, `GET /api/v1/queue`, not a snapshot field. The snapshot is cached by event sequence
and the queue depends on the scheduler's overlap cache, which changes without an event.

The scheduler publishes each project's queue after every dispatch pass (`internal/sched/queue_view.go`). Positions
come from `sortPickOrder`, the function `nextTask` sorts with, over the ready tasks and the overlap map it reads
itself; waits come from `model.WaitingOf`, the verdict it already records as `queue_waiting`. The view therefore
cannot disagree with the picker. Position counts the ready tasks; a task that cannot start yet (slot full, held,
paused) keeps its place in that order and carries its `wait`.

## Implementation, small PRs

1. `feat(api)`: `GET /api/v1/queue`.
2. `feat(ui)`: the read-only view (nav entry and tab, rows and chains, filters and search, fold and open all, phone
   layout, entry links from the Pipeline and the task page) with its real-render test at 1400 and 390 px; spec in
   [ui.md "Queue view"](../../spec/ui.md#queue-view-scenarios-ui-r30-ui-r31).
3. `feat(ui)`: row actions (top, up, down, priority, move before), the non-modal details sheet, the local position
   preview, the inline effect line and the Undo toast; spec in
   [ui.md "Queue view"](../../spec/ui.md#queue-view-scenarios-ui-r30-ui-r31).
4. `feat(ui)`: expedite from the action bar with an inline confirm (reason required, cannot be undone, no Undo); spec in
   [ui.md "Expedite"](../../spec/ui.md#expedite-scenarios-ui-r34).
5. `feat(queue)`: the batch queue operation (API, CLI `fanin task batch`, owner MCP `fanin_queue_batch`): priority
   changes and moves of one project in one store transaction, all or none, so a chain moves as one block; a queue
   revision kept by store triggers; Undo is the inverse batch the API answers, refused when the revision changed (a
   task started, was added or moved). The view's moves and Undo go through it. No dry-run: the local preview names the
   position and the effect line the real one after the read, so a server preview adds nothing yet (revisit if the
   preview proves often wrong). Spec: [api](../../spec/api.md), [owner](../../spec/owner.md),
   [store](../../spec/store.md), SCENARIOS OA-61, OA-62.
6. `feat(ui)`: drag and drop with a grip (pointer events; on a phone only the grip starts a drag), auto-scroll, ghost
   with the effect pill, opening gap, lane bands, live numbers, refused targets with snap back; chains travel along as
   further ops of one batch (toggle "Chains travel along"), 6 or more tasks wait for an inline confirm; a drop above the
   fix lane opens the expedite confirm. Spec in [ui.md "Drag and drop"](../../spec/ui.md#drag-and-drop-scenarios-ui-r35)
   and ["Chains travel along"](../../spec/ui.md#chains-travel-along-scenarios-ui-r36). The keys incl. left/right and
   the shortcut help are done (UI-R32).
