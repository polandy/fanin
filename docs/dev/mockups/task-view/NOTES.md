# fanin Task view: mockup notes

Mockup: `index.html` in this folder (one file, inline CSS and JS, no external resources). The bar at the top switches
the **view** (Phone 390 px, Desktop page, Desktop drawer), the **state** (Needs you, Running, In gate, Done, Failed)
and, on the phone with an owner state, the one **alternative** (send button A in the card, B pinned).

Not checked in a browser (the task forbids it). The script was run in Node: every view, state, option, confirm and
sent combination renders without an undefined value. The layout itself is unverified.

## The five-second answer

The page reads top to bottom as three answers, then stops:

1. **What is it.** Project and id (13 px), then the short title (19 px, at most three lines).
2. **Which state.** One sentence: the state word, then since when and where ("Needs you · stopped 25 min ago, before
   the pull request"). Under it a five-step bar (Queued, Running, Gate, Merge, Done): passed steps are ticked, the
   current one is bold with a coloured bar (blue moving, amber waits for you, red failed).
3. **What it needs from you, and what each choice causes.** One amber card: a plain reason, the question, the
   options each with its effect in one sentence, one button that names what it sends. When nothing is needed, the
   same place holds a neutral "Now" card that says so.

Everything else is one list of collapsed sections below.

## Information hierarchy

| Level | Content |
|---|---|
| First (always visible) | Project, id, title, state sentence, step bar; the owner card (reason, question, options with effects, send button) or the Now card (latest worker report, gate checks, merge fact, PR link) |
| Collapsed (one tap) | "N tasks wait behind this", "Activity" (five newest events in plain words, then "Show n earlier"), "Checks and evidence", "Task text" (with "Edits (n)" inside), "Details" |
| Only in Details | Raw error text, question id and kind, revision, shape, model, branch, runs with their end state, context %, token count, number of reports, gate verdict string and head, build hash |
| Hidden | Sections without content (no "none yet" cards). The second and third copy of the needs-owner sentence. The verify step of the bar (verify is a row under the gate checks and in "Checks and evidence") |

## Key decisions and reasons

- **One owner card, nothing pinned over it.** The tab bar no longer covers content: the page reserves its height
  (plus the safe area), and the send button sits directly under the options inside the card. A button and the option
  it sends are therefore always on screen together.
- **The button names the effect.** "Send: Start a fresh run", "Resume: start run 3", "Cancel the task…". The
  recommended option is preselected and labelled; changing the choice changes the button.
- **Every option says what it causes** in one sentence under its label. This is the option's `description`; the
  layout gives it a fixed place so a question without descriptions looks visibly incomplete.
- **Destructive needs a second step.** A destructive option is outlined red when chosen, its button loses the filled
  style and ends with "…", and a confirm block replaces it: the consequence in words, "Keep the task" on the left,
  "Yes, cancel it" on the right. This differs from the armed button with a countdown (UI-R07): on a phone a double
  tap on the same spot confirms an armed button by accident, and four seconds are short for reading a consequence.
  Go, Lift and Resume can keep the armed button.
- **Select, then send, on every device.** Today a mouse click on an option sends at once. With a destructive option
  in the list, one pattern for touch, mouse and keyboard is safer and is one code path. Cost: one more click on the
  desktop.
- **Failed uses the same card.** Resume and Cancel are two options with effects, not a button plus a "More actions"
  menu. The optional "Reason for the log" field shows only for Resume.
- **Plain reason in the card, raw text in Details.** The reason says what happened and whether waiting helps. HTTP
  status, ids and "auto-refused …" stay available, one tap away.
- **The sentence appears once.** The stage warning line is gone (the state sentence and the amber step carry it),
  and Activity lists the event as five words ("Opening the pull request failed") without the full error.
- **Sections look like sections.** One bordered list, each row with a title, a one-line summary and a chevron, the
  row anatomy of the Projects mockup. An open row gets the band colour. The summary line makes most taps
  unnecessary ("Activity · Review: ready · 6 min ago").
- **Style** as in Projects round 2: one accent (blue), amber only for "needs you", red only for failed and
  destructive, three text sizes (13, 15, 19 px), 44 px targets (options 56 px, main button 52 px). Form fields are
  16 px so iOS does not zoom; that is the one exception to the three sizes.
- **Desktop page:** two columns. Left: head, step bar, card. Right (440 px): the sections, Activity open by default.
  The options sit in two columns with tighter rows there, so question, options and send button fit a 900 px high
  window without scrolling. The mockup's desktop frame grows with the page (no inner scroll).
- **Desktop drawer:** the same content in the phone layout at 400 px, with a close button and "Open as a page".
  One component for phone, tablet split, drawer and page.

## The alternative: where the send button lives (phone)

- **A, in the card (recommended).** The button follows the options. It can scroll out of view, but never without
  its options, and nothing floats over the page.
- **B, pinned above the tab bar.** Always reachable and shows "Your choice: …". But it stacks a second fixed bar on
  the tab bar (about 150 px of a phone screen gone, more with the confirm block) and it is again a button that can
  send an option that is not on screen, which is the fault reported today.

## New versus today

| Today | Mockup |
|---|---|
| Title: the whole prompt in bold | Short title, clamped to three lines; the prompt is in "Task text" |
| Stage bar: unstyled words, plus a warning line | Five-step bar with ticks and one marked step; no warning line |
| Needs-owner sentence three times | Once, in plain words |
| Tab bar covers options 3 and 4 | Reserved space; send button inside the card |
| "Send: cancel" while the option is hidden | Button under its options; destructive asks again |
| Raw forge error, ids, tokens, context %, build in the flow | One "Details" section |
| Empty Verification and Evidence cards | Section only when there is content |
| "Task text", "Edits (1)", "Earlier activity (36)" as plain text | Rows with summary and chevron; Edits inside Task text |
| Runs as its own list | Lines in Details |
| "More actions" menu for Cancel on a failed task | An option in the card; the menu stays for running and gating tasks |
| Running: "Running for 14 min · run 1" | The worker's latest report as the headline, three earlier ones under it |
| Gating: verdict string | Three rows: CI, Review, Verify, each with a state word |

## Data: what exists, what needs API

Exists today (`GET /api/v1/tasks/{id}`, snapshot): `title`, `project`, `state`, `stage`, `state_since`, `attention`
(kind, reason, owner), `pr`, `pr_url`, `gate_verdict` (state, ready, summary, head, at), runs (number, state,
context_pct, budget, result), questions (question, options with label and description, recommended, allow_text),
events (progress reports with their text), edits, the tasks waiting behind (from the snapshot), verify and evidence
reads, cycle time (created to merged event).

**Needs API** (or a daemon-side text change):

1. **Plain reason.** `attention.reason` carries the raw sentence today. Needed: a plain sentence per `attention.kind`
   and, for forge errors, per cause ("the branch has no new commits"), with the raw text in a new `attention.detail`.
2. **Destructive flag on an option** (`options[].destructive`), so the UI need not guess from the label "cancel".
3. **Effects on daemon-made questions.** Questions fanind raises itself must fill `options[].description` with the
   consequence, including the count of waiting tasks. Worker questions already may.
4. **Gate checks as a list** (`gate_verdict.checks[]`: name, state; "3 of 4 passed" is a count over it) and the
   review round. Today only `summary` exists. Until then the three rows can show `attention.kind` wording without
   counts.
5. **Run budget** for "run 2 of 3" (max runs per task in the task read). Without it the text is "starts run 2".
6. **Event wording.** Activity shows `event.detail` today. Plain event lines need a label per `event.type` in the
   UI (cheap, no API) and a short `detail` without the error body for failure events.
7. **Title.** Intake already takes the first line, at most 80 runes. The observed five-line title was either an
   explicit long title or 80 runes at the old size; the three-line clamp covers both. No API change, but an
   explicit title should get the same cap. Not verified which case the owner saw.

## Small implementation tasks

Model names are the fanin worker models: "Sonnet" for mechanical work with a clear spec, "Opus" where a rule or a
derivation is easy to get subtly wrong.

| # | Task | Model | Why |
|---|---|---|---|
| 1 | Task page bottom padding: tab bar height plus safe area; render test that the last control is not covered at 390 px | Sonnet | One CSS rule and one test; fixes the worst fault alone |
| 2 | Head: meta line, clamped title, state sentence; remove the chips row and the stage warning line | Sonnet | Markup and CSS from the mockup |
| 3 | Step bar: five steps, ticks, current step with tone; verify moves to the gate rows | Sonnet | `drawerStage` already gives the step |
| 4 | Answer card: radios on every device, effect line, recommended label, button text from the choice; update UI-R07 in `docs/dev/spec/ui.md` | Opus | Changes the one answer pattern used by the task page, drawer and review pass; drafts and live re-render must survive |
| 5 | Destructive confirm block (needs task 9); Cancel leaves the armed-button pattern | Opus | A wrong step here cancels a task; needs failure-path tests |
| 6 | Failed and paused tasks as options (Resume, Cancel) with the reason field | Sonnet | Maps two existing commands onto the card from task 4 |
| 7 | Sections list: rows with summary and chevron; Activity, Task text with Edits, Checks and evidence, Details; no empty sections | Sonnet | Rearranges existing blocks |
| 8 | Details: move raw error, question id, runs, context, tokens, reports, verdict, build there | Sonnet | Moves existing output |
| 9 | API: `attention.detail`, plain `attention.reason` per kind and forge cause, `options[].destructive`, descriptions on daemon questions | Opus | Wording rules in `internal/api/attention.go` and the question producers; fail closed on unknown causes |
| 10 | API: `gate_verdict.checks[]` and review round; gate rows in the Now card | Opus | Touches the gate and forge reads; an unreadable check must stay an error |
| 11 | Running card: latest progress report as headline, three earlier ones, live through the task stream | Sonnet | The stream and the events exist |
| 12 | Event labels per type for Activity | Sonnet | A table and its test |
| 13 | Desktop page in two columns; drawer uses the task view component | Opus | Removes the second implementation in `pipeline-drawer.js`; focus and scroll rules of UI-R14a must hold |
| 14 | Render and a11y tests: one copy of the reason, at most three font sizes, button text equals the chosen option, contrast, 44 px targets | Sonnet | Assertions over the fixtures |

Order: 1 first (ships alone), then 2, 3, 7, 8 (no API), then 9, 4, 5, 6, then 10 to 14.

## Open questions for the owner

- Send button A or B (recommended: A).
- Select-then-send on the desktop too (recommended: yes).
- The explicit confirm block for Cancel instead of the armed button (recommended: yes, for Cancel only).
