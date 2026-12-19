# Task view: implementation tasks

The tasks that build the approved [Task view](../../spec/ui.md#task-view-task-page-and-drawer-approved-2026-12-13)
([mockup](index.html), [notes](NOTES.md)). Queue them serially in this order, each with `after` the one before: the
UI tasks share `taskpage.js`, `style.css` and `confirm.js`, the API tasks share `internal/api/wire` and
`internal/api/attention.go`. Each text below is the task text to queue.

**Common acceptance (every task).** Read the spec section and the mockup first. `make ci` green. A real-render
browser check in `scripts/render` (Chromium, the existing harness) of `#task/<id>` at 390 x 844 and at 1440 x 900, with
fixtures for a needs-you task with four options, a running task and a failed task: the owner card, its last option
and its send button are fully visible above the tab bar after scrolling the card into view (compare bounding boxes,
not pixels), in light and dark. The task adds its scenario IDs to `docs/dev/scenarios/UI-web-ui-render.md` (API tasks: `API.md` or
the owning area), each with a test, and updates the spec section to the code as built.

**API tasks (failure paths required).** An unreadable store, forge or gate answer is an error, never a verdict. A
kind or cause the code does not know fails closed: the generic sentence of its kind, never a guessed one.

## TV-1 API: short title and run budget in the task read

Model: Sonnet (two additive fields with a clear rule).

- An explicit title from an edit (`internal/intake/edit.go`) gets the cap the first-line title has (`cutTitle`, 80
  runes). The snapshot and the task read cut a stored longer title the same way on read; the prompt is unchanged.
- The task read and the snapshot task carry `runs_max` (`max_runs_per_task` of the project; 0 when the project is
  unknown to the config, and the UI then says "starts run n").
- Tests: edit with a 200-rune title stores 80 runes; a stored legacy title is cut on read; unknown project gives 0;
  OpenAPI and `check-api-breaking` updated (additive).

## TV-2 API: plain attention reason and raw detail

Model: Opus (wording rules per kind and forge cause; an unknown cause must fail closed, not read as harmless).

- `attention.reason` becomes one plain sentence per `attention.kind` (`internal/api/attention.go`): what happened and
  whether waiting helps. Forge errors map per cause (for example "The branch has no new commits, so no pull request
  can open."). The raw text that `reason` carries today moves to the new `attention.detail` (empty when equal).
- Causes and sentences are constants in the owning package, one table; no string matching on error text where a
  sentinel exists (`errors.Is`/`errors.As`).
- Tests: a table over every kind; each known forge cause; an unknown cause gives the generic forge sentence and the raw
  text in `detail`; a failed run without a result; the Now counter and `needsItems` still count the same tasks.

## TV-3 API: destructive options and effects on daemon questions

Model: Opus (touches every question producer; a missing flag on Cancel defeats TV-11).

- `wire.Option` gains `destructive` (omitted when false). Questions fanind raises itself (`internal/owner`,
  `internal/milestone`, `internal/permission`, `internal/ask`) fill `description` with the
  effect of each option, and the count of tasks waiting behind where it matters; Cancel and any other option that
  cannot be undone set `destructive`. Worker questions (MCP `fanin_ask`) may set `destructive` too; the MCP schema
  gains the field.
- Tests: every daemon question producer has every option described; Cancel options are destructive; a worker question
  without the field reads false; the waiting count comes from the store, and an unreadable store fails the question
  instead of writing "0 tasks".

## TV-4 API: gate checks as a list and the review round

Model: Opus (gate and forge reads; an unreadable check must stay an error).

- `gate_verdict.checks[]` (`name`, `state`: `passed`, `failed`, `pending`, `error`) and `gate_verdict.review_round`
  in the snapshot and the task read, from the data the gate already evaluates.
- Tests: all green, one red, one pending, an unreadable check (state `error`, verdict not ready), no review yet
  (round 0).

## TV-5 UI: the tab bar never covers the page

Model: Sonnet (one CSS rule and its render test).

- The task page (and every phone view with the tab bar) reserves the tab bar's height plus
  `env(safe-area-inset-bottom)` at its end. Render test: the last control of the page is fully visible above the tab
  bar at 390 x 844 after scrolling to the end.

## TV-6 UI: head and state sentence

Model: Sonnet (markup and CSS from the mockup).

- Meta line (project · id), the title clamped to three lines with the full title as tooltip, the state sentence
  ("Needs you · stopped 25 min ago, before the pull request"). The chips row and the stage warning line go; the PR
  chip moves into the state sentence's line or the Now card as in the mockup.

## TV-7 UI: five-step bar

Model: Sonnet (`drawerStage` already gives the step).

- Queued, Running, Gate, Merge, Done: ticks on passed steps, the current one bold with a bar in accent, amber (needs
  you) or red (failed). Each step reserves the width of its bold label: render test that no step moves between the
  five states. Verify is no longer a step.

## TV-8 UI: sections list

Model: Sonnet (rearranges existing blocks).

- One bordered list of collapsed rows with title, one-line summary and chevron: tasks waiting behind, Activity,
  Checks and evidence, Task text (Edits inside), Details. A section without content is not drawn. An open row takes
  the band colour; the open state survives a live re-render.

## TV-9 UI: Details section

Model: Sonnet (moves existing output).

- Raw error (`attention.detail`, after TV-2), question id and kind, revision, shape, model, branch, runs with their
  end state, context %, tokens, number of reports, verdict string and head, build hash move into Details and appear
  nowhere else. Render test: none of them in the page text with Details closed.

## TV-10 UI: owner card, select then send

Model: Opus (changes the one answer pattern of the task page, drawer and review; drafts and live re-render must
survive).

- `answerUI` draws radios on every device; the recommended option is preselected and labelled; each option shows its
  effect line (`description`) with a fixed place; one send button directly under the options names the choice
  ("Send: <label>"). A click or digit selects, the button or Enter sends. The plain reason (TV-2) heads the card;
  the needs-owner sentence appears once on the page. Update UI-R07's answer rule in `docs/dev/spec/ui.md` and its
  tests, and in the same PR `docs/dev/design-concept.md` section 4 (Answer options: a click or digit selects, the
  send button or Enter sends, on every device) and the reference page `docs/dev/design-concept/index.html`.
- Tests: button text equals the chosen option after every change; a click on an option sends nothing; a free-text
  draft and the selection survive a live re-render; review pass still advances after an answer.

## TV-11 UI: confirm block for destructive options

Model: Opus (a wrong step cancels a task).

- With `options[].destructive` (TV-3): the option outlined red when chosen, the button outlined with "…"; pressing it
  replaces the button by a confirm block with the consequence in words, "Keep the task" left and "Yes, cancel it"
  right. Only "Yes" sends. Cancel task leaves the armed button of UI-R07; Go, Lift and Resume keep it. Update UI-R07,
  and in the same PR `docs/dev/design-concept.md` section 4 (a new Confirm block component; the Confirm button no
  longer serves Cancel) and section 5 (the confirm table: Cancel task and destructive answers use the confirm block),
  with the confirm block drawn on the reference page `docs/dev/design-concept/index.html`.
- Tests: one press never sends; "Keep" restores the button and sends nothing; a live re-render with the block open
  keeps it open and sends nothing; changing the option closes the block; a refused command shows the API message.

## TV-12 UI: failed and paused tasks in the card

Model: Sonnet (maps two existing commands onto the TV-10 card).

- Resume ("Resume: start run n of m", with `runs_max` from TV-1) and Cancel (destructive, TV-11) as options; the
  "Reason (logged)" field shows only while Resume is chosen. The "More actions" menu stays for running and gating
  tasks only. Update UI-R22.

## TV-13 UI: gate rows in the Now card

Model: Sonnet (draws the TV-4 list).

- While gating: one row per check with its state and "3 of 4 passed", the review round, verify as a row. A check in
  state `error` reads as an error, never as passed.

## TV-14 UI: plain event labels in Activity

Model: Sonnet (a table and its test).

- One label per `event.type` in a table; failure events show the label only ("Opening the pull request failed"),
  their detail is in Details. Test: every type the daemon emits (`stream-types.json`) has a label; an unknown type
  shows the type name.

## TV-15 UI: running Now card

Model: Sonnet (stream and events exist).

- The latest progress report as the headline, three earlier ones under it, updated live through the task stream; no
  report yet reads "Started n min ago, no report yet".

## TV-16 UI: desktop page in two columns

Model: Sonnet (grid and the two-column options).

- From 1100 px: left head, state, card; right 440 px the sections with Activity open; options in two columns with
  tighter rows. Render test: question, options and send button inside a 1440 x 900 viewport without scrolling.

## TV-17 UI: drawer renders the task view component

Model: Opus (focus and scroll rules of UI-R14a must hold across the swap).

- The pipeline drawer draws the same component in the phone layout at its width, with the close button and "Open as a
  page"; the second implementation in `pipeline-drawer.js` goes. Tests of UI-R14a (focus return, scroll keep, live
  re-render) stay green unchanged.

## TV-18 UI: render and a11y assertions over the view

Model: Sonnet (assertions over the fixtures).

- For every fixture at 390 and 1440 px: one copy of the reason, at most three font sizes outside form fields, the
  button text equals the chosen option, contrast AA in light and dark, every target at least 44 px.
