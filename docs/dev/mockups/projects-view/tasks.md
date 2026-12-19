# Projects view redesign: implementation tasks

Rules: [spec/ui.md](../../spec/ui.md#projects-view-redesign-specified-not-built). Design:
[index.html](index.html), approved 2026-12-13.

*Changed by the owner on 2026-12-20 ([ui.md](../../spec/ui.md#navigation-links-and-owner-decisions-of-2026-12-20-approved-not-built),
design concept D26 and D32): a project opens as its own page `#project/<name>` instead of in place, so task 7 builds
the open state as that page (page header and up bar instead of the sticky head band and the Collapse buttons), and
"being fixed" is warn text.*

## Order

- API pieces first: 1, 2, 3 one after the other (they share `internal/api/wire`, `docs/dev/spec/api.md` and the
  snapshot fixtures). 4 touches only intake and the store and may run beside them.
- View pieces after 1 to 4, one after the other: 5, 6, 7, 8, 9, 10, 11. They share `pipeline-phone.js`, `style.css`
  and `scripts/render/phone*.test.js`.

## For every task

- One PR, test first, with its scenario in `docs/dev/scenarios/UI-web-ui-render.md` (or the area of the API piece) and the test
  that cites it. The spec section and `docs/dev/spec/api.md` change in the same PR where the task changes a rule.
- A view task has a browser test in `scripts/render/` against the fixture daemon, run with `make ci-ui`, at
  **390x844 and 1180x820**, light and dark: no sideways scroll, every target at least 44 px, and the task's own
  checks below. The PR shows the shots of both widths.
- A view task uses only tokens of `docs/dev/design-concept.md` (no literal colour or font size). The task that
  builds a new component or changes a concept rule (spec, "Colour, type and targets") updates the concept and its
  reference page in the same PR.
- An API task has failure-path tests: an unreadable input is an error, never a verdict.

## Tasks

| # | Task | Model | Why this model |
|---|---|---|---|
| 1 | API: `project_info[].bottleneck` | opus | A new daemon rule with an order of causes and wording that three clients share |
| 2 | API: `waiting.root_state` | opus | Touches the waiting derivation in `internal/model`, easy to get subtly wrong |
| 3 | API: `project_info[].last_merged_at` | sonnet | One field from one store read, clear spec |
| 4 | Intake: clean stored titles | sonnet | Small and bounded, test first |
| 5 | Card head and project menu | sonnet | A view change on the existing `actionProjectMenu` |
| 6 | Collapsed card summary | sonnet | View code from a fixed mockup and a finished API |
| 7 | Open state and the list switch | opus | Sticky head, focus, scroll and live re-render have to hold together |
| 8 | Waiting list by cause | sonnet | Reuses `queuedWhy` and `waitCounts` |
| 9 | Chain rows | sonnet | Reuses `chainsOf` and `phoneChainOrder` |
| 10 | Desktop layout and nav link | sonnet | CSS and one route change |
| 11 | Whole-view render gate and cleanup | sonnet | Follows the pattern of `scripts/render/*.test.js` |

### 1. API: `project_info[].bottleneck` (opus)

Build the bottleneck of the spec's "Bottleneck sentence" in `internal/api/attention.go` and serve it in the snapshot;
`fanin overview` prints `head` and `text`.

Acceptance:
- One table test per kind (`error`, `paused`, `hold`, `merge_lock`, `pr_limit`, `workers`, `other`, `empty`, `none`)
  and for the order when two causes hold at once.
- The red-PR sentence, singular and plural, `held` equal to the count of the waiting cause.
- Failure paths: an unreadable project config, an unreadable PR state and a failed store read each give `error`
  with the cause, never `none` or `empty`.
- `docs/dev/spec/api.md` names the field; the render fixture carries it.

### 2. API: `waiting.root_state` (opus)

Add the head's state as a word beside `waiting.root`. Check first what `waiting.short` gives; add nothing it already
says.

Acceptance:
- A table test per value (`running`, `in_gate`, `being_fixed`, `asks_owner`, `paused`, `waiting`), for a chain of
  depth three and for a root that is done or canceled.
- Failure paths: a root that is not in the store is an error in the task's waiting reason, not an empty state.
- `docs/dev/spec/api.md` names the field.

### 3. API: `project_info[].last_merged_at` (sonnet)

The time of the project's newest merge; absent when it never merged.

Acceptance:
- Tests: no merge, one merge, several merges, a merge in another project.
- Failure path: a failed store read fails the snapshot read, it does not serve an absent field.

### 4. Intake: clean stored titles (sonnet)

A stored title is the first line of the task text without a "Title:" prefix. A migration repairs open tasks.

Acceptance:
- Table tests: prefix in any case, leading blank lines, a one-line task, a title that only contains the prefix.
- Failure paths: a task whose title would be empty is refused with a message that names the fix; a failed migration
  leaves the store unchanged.
- The migration test runs against a real SQLite file.

### 5. Card head and project menu (sonnet)

The "⋯" button moves into the card head; the `mproj-acts` row goes. The menu is a bottom sheet with the items of the
spec, "Verification · <word>" among them.

Acceptance at 390x844 and 1180x820:
- The menu opens and closes by button, Esc, Close and a tap outside; the focus returns to the button.
- The sheet never covers the row that opened it after closing, and no card has an empty action row.
- Each item runs the same action as before (`actions.test.js` stays green).

### 6. Collapsed card summary (sonnet)

Needs-you block with its button, the being-fixed line, the four count cells as one strip, the bottleneck with its
marks, the empty project card, the idle line; every card starts collapsed. Colours and the three text sizes of the
spec, as tokens. Design concept: add the type mapping of the Projects card (`--fs-sec`, `--fs-body`, `--fs-title`),
the components needs-you block and count cells, and the rule changes for Row and state colour.

Acceptance at 390x844 and 1180x820:
- Every card is collapsed after load; three fixture projects fit in two phone screens.
- A zero cell stays and the four cells have the same x positions on every card.
- The owner colour appears only inside the needs-you block. Text inside a card uses only `--fs-sec`, `--fs-body` and
  `--fs-title`: at most three distinct computed sizes at each width, each equal to its token's value there.
- `design-concept.md` and its reference page carry the type mapping and the two components.
- The bottleneck text is the daemon's, uncut; a project with `kind: error` shows it.
- The needs-you button runs its action; a project without an owner item has no block.
- A project the owner paused shows the neutral "Paused" block with Resume and no owner colour; an automatic pause
  shows the amber block.

### 7. Open state and the list switch (opus)

One project open at a time; accent frame, own surface, sticky head band; "Collapse" in the head and
"Collapse <project>" in the footer; the cells as a `tablist` that switches one list; the row anatomy for Running,
In gate, Done and Being fixed; needs-you grows in place; the footer line. Design concept: add the open project card
with its two surface tokens (light and dark) and the count cells as a `tablist`.

Acceptance at 390x844 and 1180x820:
- Only one card has the open class after opening a second one.
- The head band is visible after scrolling to the end of a long card (the large fixture).
- Both Collapse buttons close the card, and both chevrons have the same computed box and transform at both widths
  (the mockup's footer chevron is broken at desktop width).
- No task id appears twice in the open card.
- A live snapshot keeps the open project, the selected list, the scroll position and the focus.
- Arrow keys move between the tabs; `aria-selected` and the panel label follow.
- The open surface and the head band are tokens with a light and a dark value; text on both reaches 4.5:1.
- `design-concept.md` and its reference page carry the open project card.

### 8. Waiting list by cause (sonnet)

Cause rows with the count in front, unfolding in place; "Place n in line"; five tasks, then "Show all n" by 20.

Acceptance at 390x844 and 1180x820:
- The counts of the cause rows add up to the Waiting cell, and the bottleneck's `held` equals its cause row.
- The order of the PR queue rows is the order of `board[].queue[].position`; a Go test shows that this is the order in
  which `active_pr` waits end.
- A fold keeps its state across a live snapshot; a cause with 120 tasks (the large fixture) stays scrollable.

### 9. Chain rows (sonnet)

Chain rows under their cause: the name (shared milestone title, else "Starts with <head id>"), "n wait behind
“<head>”, which <state>" from `waiting.root_state`, numbered steps, "Show all n steps".

Acceptance at 390x844 and 1180x820:
- One test per head state and for both name sources.
- A chain of 51 steps shows its first steps and all 51 after "Show all 51 steps".
- A long head title wraps; no ellipsis and no sideways scroll.

### 10. Desktop layout and nav link (sonnet)

From 900 px of view width the summary is one row and the sticky head of the open card; rows put title and meta in
two columns; one list, never two side by side; the menu is anchored under its button. `#projects` renders from
1100 px and the nav gets "Projects" after Pipeline; the pipeline stays the start page.

Acceptance at 390x844, 820x1180 and 1180x820:
- At 1180 px the title and meta columns of all rows of a list start at the same x.
- The anchored menu stays inside the viewport for the last card.
- `#projects` no longer redirects on the desktop; the nav link is marked active; `#now` still does.
- The phone layout at 390 px is unchanged by this task (shots equal to task 9).

### 11. Whole-view render gate and cleanup (sonnet)

The invariants of the whole view in one test file, the old phone-card rules and tests removed, the spec section
marked implemented, the user docs updated.

Acceptance at 390x844, 320x568 and 1180x820, light and dark, on the large fixture:
- No sideways scroll, every target at least 44 px, axe-core without a violation, contrast of the meta text.
- One open card at most, the head visible after scrolling, no id twice, only the three size tokens of the spec.
- No literal colour or font size in the view's CSS; every component of the view is in `design-concept.md` section 4.
- `shoot.js` writes `projects-<viewport>.png` and the mockup beside it.
- No selector of the removed card (`mproj-acts`, `fold-why` on the phone) is left in `internal/api/web`.
