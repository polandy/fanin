# Add a task (`#new`): review and target

Status: approved by the owner as one whole on 2026-12-22, with the distances of UI-N16 added. Nothing is built. Mockup:
[`index.html`](index.html) (one self-contained file, invented data, no request). This file is the binding text for
the repository; the word list in section 6 is meant to be taken over literally by the code.

Scope: the page `#new` of the web UI as built (`internal/api/web/newtask.js`, rendered with the repository's render
harness), the same page in the approved UI target (`docs/dev/mockups/ui-target/index.html`, function `vNew`), and
the target proposed here. The frame, the tokens, the words and the navigation of the approved target are kept; the
four deviations are listed in section 9.

The reader of the page is someone who knows git and pull requests and has never seen fanin.

## 1. Verdict

1. The page as built can do everything and explains nothing. Its labels are the daemon's nouns (Shape, PR, Intake
   check, Allowed paths, Lane, `no_recommended_model`, `--allow`, `intake.min_text_chars`), no default is named,
   the Queue button is off without a reason, and the answer of the check pushes the form down while the person
   types.
2. The page in the approved target is friendly and cannot do the job. It has three fields. Files, waits, model,
   priority and lane are gone, the check runs only on the button, the refusal sits away from the text and moves the
   buttons, and after sending a toast says "Queued in the chosen project." without a task number.
3. The target here keeps every ability of the built page, shows three fields first, names every other setting with
   its current value in one fold, turns the check into a fixed list of five points with a repair button each, says
   in one sentence what will happen, and ends in a state that names the task and what comes next. No element moves
   when a label, a check, a count or a help bubble changes; an automated check proves it.

## 2. The page as built

Rendered from `origin/main` (6c387ec6) with `scripts/render/helpers.js` against the stub daemon, in the pinned
Playwright container without network, in 19 states at 360, 412, 744x1133, 1133x744 and 1280 px. axe finds no violation and nothing scrolls
sideways. What is wrong:

| # | Sev. | Finding | Evidence |
|---|---|---|---|
| B1 | high | Up to 1099 px every field is as narrow as its content. The task text box is 166 px wide on a 412 px phone and on a 744 px iPad. | `.nt-form` keeps `align-items: start` from the grid rule when the media query turns it into a column flex box (`style.css`). |
| B2 | high | The form jumps while it is used (table below). | The check panel sits between the text and the next field and grows with every finding; the path list is laid into the page; a refusal is added under its field. |
| B3 | high | Words of the daemon as labels: "Shape" with "PR", "Analyze", "Plan"; "Intake check"; "Allowed paths"; "Lane"; "Waits for (optional)" with the placeholder "task id"; findings as `no_allowed_paths`, `--allow`, `intake.min_text_chars`, "intake.strict". | - |
| B4 | high | Nothing says what a field is for, when to leave it alone, or what its default means. "Project default" does not name the model; an empty "Allowed paths" does not say "any file". | - |
| B5 | high | The Queue button is off in six of the nine states and never says why. | idle, pending, strict, refused, failed, and warn before the tick. The design concept asks for the reason in text beside a disabled button. |
| B6 | medium | A task with findings needs a tick and a press, and the tick appears only then, above the button. | "Queue it with these 5 warnings", then "Queue with 5 warnings". |
| B7 | medium | The page helps nobody to write a task a cheaper model can finish: no template, no example, "0 characters" without the 600 the project asks for. | `docs/dev/project-guidelines.md` section 4 has the template; the page does not know it. |
| B8 | medium | "Waits for" suggests bare task ids through a native datalist: no titles, no state, different on every browser. | - |
| B9 | medium | The placeholder of every project's path field is `internal/gate/`, a path of fanin's own repository. | `newtask.js`, `pathsField`. |
| B10 | medium | The entry is "New task" behind "⋯" on the phone: two taps, and the name differs from the target ("Add a task"). | - |
| B11 | low | With no project configured the form is shown whole and can never be sent; nothing says so. | - |
| B12 | low | A typed draft is lost on reload. | The form state lives in memory only. |
| B13 | low | The project is never preselected, not even when there is only one. | - |

What is good and is kept: the live check through the daemon's own dry run, the path picker over the repository
tree, the refusal at the field it names, the one textarea that survives every repaint, the task page after sending
(it says "Queued. Starts when a worker slot is free.").

How far the built page jumps (px, measured):

| Trigger | What moves | 360 | 412 | 744 | 1133 / 1280 |
|---|---|---|---|---|---|
| The check answers with 5 findings | the "Allowed paths" field | 275 | 235 | 134 | 0 |
| The path list opens | the "Waits for" field | 190 | 190 | 190 | 190 |
| A refusal appears under "Waits for" | the Queue button | not measured | 95 | 74 | 92 |

## 3. The page in the approved target

`vNew` of `docs/dev/mockups/ui-target/index.html`, rendered in the same container. Good and kept: the title "Add a task", the line "One task, one result.
fanin checks the text before it queues it.", the placeholder "What should be done, and how will you know it is
done?", "What you want back" with "A change", "An analysis", "A plan", "+" in the header on every page, "Discard"
and "Add to the queue".

What it does not show or leaves open:

| # | Sev. | Gap |
|---|---|---|
| P1 | high | Five abilities of the built page are missing: the files a task may change, the tasks it waits for, the model, the priority and the lane. The spec (`ui.md`, "New task") still lists them; the target mockup has no place for them. |
| P2 | high | No live check. The only rule is "under 20 characters" on the button; the five findings of intake, the project that takes only complete tasks and a refused field are not drawn. |
| P3 | high | The refusal appears above the buttons, away from the text, and pushes the buttons down by 31 px (1133 and 1280), 50 px (744) or 69 px (412 and 360). |
| P4 | high | After sending: the Work page and a toast "Queued in the chosen project." No task number, no link, the new task is not marked in the list. |
| P5 | medium | The first project of the list is preselected ("quill"). A task lands in the wrong project with one tap. |
| P6 | medium | Offline: the banner is laid above the page and pushes the whole form down by 78 px; the text field stays on, the button goes off, and nothing says whether the text is kept. |
| P7 | medium | No state for "no project", for a project that takes only complete tasks, for a check that failed, for a refused add. |
| P8 | medium | No help, no example, no template; nothing says what "a plan" starts. |
| P9 | low | "Discard" always leaves to Work, Next and loses the text without a way back. |
| P10 | low | The Ask tab is marked as the current place on `#new`. The planned slice N11 already says that no entry is current there. |
| P11 | open in the plan | Where a draft from Ask lands, and where a wait on a task of another project is chosen. Section 8 names the places. |

## 4. A newcomer walks through both

(a) queue a small fix with one sentence in mind; (b) queue a task that waits for another; (c) understand a refusal
and repair it; (d) find out where the task went.

| Task | As built | Approved target | Target here |
|---|---|---|---|
| (a) | Finds "New task" behind "⋯". Does not know "Shape", leaves "PR". Types the sentence in a 166 px box. Five lines with code names appear and push the page down; the button is brown and off. Finds the tick by reading. Queued after about a minute, with five warnings read as errors. | Types the sentence, presses "Add to the queue": queued in "quill", which was preselected. No number to look for. | Picks the project (asked for once), types, reads "5 points are open … or add the task as it is", presses "Add to the queue", confirms once. Or presses "Show example" and takes it over. |
| (b) | "Waits for (optional)", placeholder "task id". Has to know the id by heart or leave the page; the datalist shows ids without titles. | Not possible. | Opens "More settings" (its line says "waits for nothing"); "Waits for" lists the open tasks of the project with title and state. |
| (c) | `intake: invalid task request: after "harbor-99" is no task; list the tasks with 'fanin task list'` under the field, the button moves 95 px. The repair (the small "×" of the chip) is not named. | One refusal exists; it does not say where. | The chip is red, the sentence sits in the field's fixed slot with the button "Remove"; with the fold closed the fold says "1 to fix" and "What happens" has "Show it". |
| (d) | Lands on the task page: good, but the step bar is unstyled and nothing says what happens next. | A toast. Dead end. | The page says "Added", the number and title, what happens now and then, what the owner has to do (nothing), with "Open the task", "See the queue", "Add another task". |

Element by element on the built page:

| Element | A newcomer thinks | It is | What goes wrong |
|---|---|---|---|
| "Shape": PR, Analyze, Plan | a format of the text | what comes back: a pull request, a written answer, a list of tasks | picks "Plan" for "I plan to fix"; a plan starts nothing until approved |
| "Model": Project default | a data model | the AI model that does the work | cannot tell which model the default is, or what a stronger one costs |
| "Priority": normal, high | urgency for the owner | the order inside the project's queue | expects "high" to interrupt running work; it does not |
| "Task", "0 characters" | a title | the whole instruction; the first line becomes the title | writes a title only; does not know 600 characters are asked for |
| "Intake check" | an upload | the daemon's dry run of the request | reads warnings as errors, or the idle text as a result |
| `no_recommended_model` … | an error code | a point a cheaper model needs | cannot repair it without knowing the template |
| "Allowed paths", `internal/gate/` | paths that must exist | the only files the worker may change | leaves it empty without knowing that this means "any file"; copies the placeholder |
| "Add" | adds the task | adds the typed path as a chip | presses it to send the form |
| "Lane", "From the paths (backend)" | a column of a board | an area of the project that runs one task at a time | changes it without need and blocks an area |
| "Waits for (optional)", "task id" | waits for a person | tasks that must be merged first | does not know any id |
| "Queue it with these 5 warnings" | a setting | the confirmation of a thin task | overlooks it; the button stays off |
| "Queue task" (off) | broken | waits for the check, or refuses | no reason given |

## 5. The target

### Structure

One column up to 1099 px; from 1100 px the form at the left and a side column of 380 px at the right that stays in
view (`.cols` of the approved target). Order in the document, which is also the tab order:

1. Title "Add a task" and the line "One task, one result. fanin checks the text before it queues it."
2. **Project** (select). Preselected: the project of `#new?project=<name>`, else the only project, else the one
   used last on this device, else "Choose a project".
3. **What you want back**: three options side by side, "A change", "An analysis", "A plan"; under them one line that
   says what the chosen one gives.
4. **Task** (textarea, 176 px, resizable by hand, never growing by itself), the character count at the right of
   its label ("39 of 600 characters" while under the project's minimum, else "740 characters"), and the buttons
   "Insert template" and "Show example".
5. **More settings**, one fold, closed at first. Its head names the current values: "any file · waits for nothing ·
   default model · normal priority" (and "area by files" for a project with areas), and "1 to fix" when one of its
   fields holds a refusal or a finding. Inside: "Files it may change", "Waits for", "Model", "Priority", "Work area".
6. **Can a worker finish it?**: five fixed rows (UI-N4).
7. **What happens**: one sentence (UI-N7).
8. "Discard" and "Add to the queue".

Side column from 1100 px: 6, 7 and 8.

### Rules (requirement IDs)

- **UI-N1 Names and order.** As listed above and in the word list. The values sent to the daemon do not change.
- **UI-N2 A field is label, control, message slot.** The slot has a fixed height (40 px; 58 px for the two fields
  with chips) and always holds text: the hint, or the refusal or finding in its place, clamped to the slot. A
  refusal sets `aria-invalid` and is tied by `aria-describedby`.
- **UI-N3 Help.** A "?" button (44 px) at the right of a label opens one bubble that explains what the thing is
  and when to leave it alone. It never holds what is needed to act: the hint under the field does. One bubble at a
  time. It opens by tap, click, Enter or Space, closes with Esc (focus returns to its button), with a tap outside,
  with its own button or by opening another. It is `role="status"`, so a screen reader speaks it; the button has
  `aria-expanded` and `aria-controls`. It lies over the page (absolute), above its field, or below the field when
  it would reach under the header; it never covers its own field and never changes the layout or the scroll
  position. Nothing opens on hover.
- **UI-N4 The checklist.** Always five rows in this order: Enough detail, Says how it is tested, Says which docs
  change, Recommends a model, Limits the files. Each row has a mark ("·" not checked yet, "✓" done, "!" open, "–" not
  needed), its name, one line that says how to meet it, and a button that is shown only while the row is open and
  keeps its space otherwise. The count slot at the right of the heading has a fixed width: "Checking…", "3 of 5",
  "not checked" (an analysis or a plan), or empty. The rows are the daemon's findings by code; the page holds no
  rule. A settled check is spoken once through the polite live region.
- **UI-N5 A refusal or finding of a field sits at the field**, in its slot, with "Remove" when it names one of the
  field's chips (the chip turns red). `after_done` and `path_missing` are shown this way and count as open points.
- **UI-N6 Nothing moves.** A changed label, hint, refusal, count, check or an open bubble or list changes no
  position and no size of any other element. The lists of the two pickers lie over the page. Checked at 360x800,
  412x915, 744x1133, 1133x744 and 1280x800, and the check must fail on a copy without the reserved heights.
- **UI-N7 "What happens"** is one sentence built from the form (table below). Its box has a fixed minimum height
  (168 px under 400 px, 148 px from there). The send button is described by it (`aria-describedby`).
- **UI-N8 Sending.** The button always reads "Add to the queue" ("Adding…" while it sends, same width). It is off
  while the check runs, while offline, when a field is refused, and in a project that takes only complete tasks
  while a point is open; "What happens" says which. With open points in any other project the press opens one
  sheet, "Add it with 3 open points?", that lists them, with "Keep editing" first and "Add as it is"; only then
  the request carries `accept_warnings`. Ctrl+Enter or Cmd+Enter in the text does the same as the button.
- **UI-N9 Template and example.** "Insert template" puts the task template of the project guidelines into an empty
  text, or appends the labelled lines the text does not have yet. "Show example" opens a sheet with one example for
  the chosen kind and "Use this example" (or "Replace my text with it"). Both can be undone from the notice.
- **UI-N10 The draft is kept on the device** (all fields) until the task is added or discarded. "Discard" empties
  the form at once and offers Undo.
- **UI-N11 After adding** the page shows "Added", the task number and title, "What happens next" in three lines
  (now, then, you), "Open the task", "See the queue" and "Add another task" (keeps the project). Focus moves to the
  heading. The page does not leave by itself.
- **UI-N12 Pickers.** "Files it may change" and "Waits for" are text fields with a list over the page: ↑ ↓ move,
  Enter picks, Esc closes, a tap picks; a typed value with Enter, a comma or "Add" becomes a chip. "Waits for"
  lists the open tasks of the chosen project with number, title and state and filters by both.
- **UI-N13 No project.** With no project configured the page shows one card, "No project is set up yet", what to
  do, "Open System" and "See what is moving", and no form.
- **UI-N14 Offline.** The header word says "Offline since 14:02". The form stays editable. "What happens" says "No
  connection since 14:02. Your text is kept on this device. Adding is off until the connection is back." with "Try
  again". No banner is laid above the form.
- **UI-N15 Data.** `project_info` carries `default_model`, `default_allowed_paths` and `intake`
  (`min_text_chars`, `strict`), so the page can name the defaults.
- **UI-N16 Distances around buttons.** A row of buttons under a field, a chip list or a hint starts 12 px (`--sp-3`)
  below it. Neighbouring buttons are 8 px (`--target-gap`) apart, side by side and when a row wraps; a field and the
  button that belongs to it (the "Add" of a picker) are 8 px apart; a button beside a hint is 8 px from it. A chip
  that can be removed and an option of a segmented control count as buttons. The "?" of a label counts by its drawn
  circle, a fold head and a list row are not buttons here. The distances are the same in every state.

### Sentences of "What happens"

| State | Sentence |
|---|---|
| no project | Choose a project and write the task. Nothing is sent until you press “Add to the queue”. |
| no text | Write the task. Nothing is sent until you press “Add to the queue”. |
| accepted, a change | fanin adds this to harbor as a change. A worker (sonnet, the project default) starts it when one is free. It may change any file. You get a pull request; fanin checks it. Whatever needs you shows up in your Inbox. |
| its parts | ", ahead of the normal tasks" after the kind for high priority; "after harbor-41 is merged" or "after a and b are merged" instead of "when one is free"; "only src/export/", "only 2 named paths" or "the project’s usual files" instead of "any file"; the chosen model, or "the project’s model" when the project names no default |
| accepted, an analysis | … It reads the code and writes an answer; no file is changed. Whatever needs you shows up in your Inbox. |
| accepted, a plan | … It writes a list of tasks; nothing starts until you approve the list. Whatever needs you shows up in your Inbox. |
| open points | 3 points are open, so the worker will have to guess. Close them, or add the task as it is: fanin asks you once more. |
| complete tasks only | harbor takes only complete tasks. 3 points are open; close them to add the task. |
| refused | Cannot be added yet: <the daemon's sentence>. With the fold closed and the field inside it: the button "Show it". |
| check failed | fanin could not check the task: <the daemon's sentence>. Adding is off until the check answers. Button "Check again". |
| offline | No connection since 14:02. Your text is kept on this device. Adding is off until the connection is back. Button "Try again". |
| add refused | fanin did not add it: <the daemon's sentence>. Nothing was queued; your input is kept. |

Singular forms: "1 point is open … Close it", "Add it with 1 open point?".

### The sheet for open points

Title "Add it with 3 open points?"; one line per open point; then "The worker decides these by itself. You can edit
the task until a worker starts it."; buttons "Keep editing" and "Add as it is".

| Code | Line |
|---|---|
| short_text | The text is short: the worker has to guess goal, files or behaviour. |
| no_tests | No line says how it is tested. |
| no_docs | No line says which docs change. |
| no_recommended_model | No model is recommended. |
| no_allowed_paths | The files are not limited: the worker may change any file. |
| after_done | It waits for a task that is already merged. |
| path_missing | A named path matches no file. |

### After adding

"✓ Added"; "harbor-43 · <title>"; "What happens next": "Now: it is in the queue of harbor; it starts as soon as a
worker of harbor is free." (or "… it waits for harbor-41."); "Then: a worker opens a pull request and fanin checks
it." (analysis: "Then: a worker writes the answer; you find it on the task’s page."; plan: "Then: a worker writes
the list of tasks."); "You: nothing to do. If it needs a decision, it shows up in your Inbox and you get a push."
(plan: "You: approve the list in your Inbox. Nothing starts before."); "Not right? You can edit the task on its
page until a worker starts it."

### The template and the example

The template is the one of `docs/dev/project-guidelines.md` section 4, with its labels in the same order (a test
compares the labels):

```text
<type>(<area>): <what changes, as the pull request title>

Goal: <one sentence, the result you can observe>
Files: <paths the change may touch; tests and docs included>
Reference: <a file to copy the pattern from, and its test>
Design (fixed): <every decision already taken; names, messages>
Acceptance:
- <test file>: <case name>
- failure path: <case name>
- <the CI command> is green
Docs: <file and section to update, or "none: <reason>">
Out of scope: <what not to touch>
Recommended model: <haiku | sonnet | opus>: <reason>
```

The example for a change is in the mockup (`EXAMPLE.pr`): an invented fix of a CSV export with every line of the
template filled. The examples for an analysis and a plan are two sentences each.

Pictures of the target: [first visit](shots/target-first-p412.png), [open points](shots/target-points-p412.png),
["More settings" open](shots/target-filled-more-open-p412.png), [a refusal at 360 px](shots/target-refusal-p360.png),
[after adding](shots/target-sent-p412.png), [offline, tablet](shots/target-offline-t744.png),
[desktop](shots/target-filled-d1280.png), [help open](shots/target-help-open-p412.png),
[the sheet for open points](shots/target-sheet-open-points-p412.png), [the example](shots/target-sheet-example-p412.png),
[the file list](shots/target-picker-open-p412.png), [the task list](shots/target-waits-picker-open-p412.png),
[no project](shots/target-noproject-p412.png).

## 6. Word list

Term is the daemon's word; key is the entry of the word list in the code (`WORDS` in the mockup); "shown" is the
label; "hint" is the text in the field's slot, always visible; "help" is the text of the bubble.

| Term | Key | Shown | Hint | Help |
|---|---|---|---|---|
| project | project | Project | The repository the work happens in. | A project is one repository that fanin works on. The task, its pull request and its place in the queue belong to this project. You cannot move a task to another project later. |
| shape | kind | What you want back | (the hint of the chosen option) | A change ends in a pull request. An analysis ends in a written answer and changes no file. A plan ends in a list of tasks that you approve before any of them starts. When unsure, take a change. |
| shape `pr` (body key `task`) | kind_pr | A change | A pull request with the change. fanin checks it and merges it when everything is green. |  |
| shape `analyze` | kind_analyze | An analysis | A written answer to your question. No file is changed. |  |
| shape `plan` | kind_plan | A plan | A list of tasks for a larger goal. Nothing starts until you approve the list. |  |
| task text | text | Task | placeholder: What should be done, and how will you know it is done? | This text is everything the worker knows. Its first line becomes the title. One sentence is enough to add a task; the list “Can a worker finish it?” shows what the worker would have to guess. |
| intake check, warnings | checklist | Can a worker finish it? | count slot: "Checking…", "3 of 5", "not checked" | fanin checks the task while you type. Every open point is something the worker has to guess, and guessing costs extra rounds. Open points do not stop you, unless the project takes only complete tasks. |
| finding `short_text` | short_text | Enough detail | goal, files and behaviour | button: Template |
| finding `no_tests` | no_tests | Says how it is tested | a line with “Tests:” | button: Add line |
| finding `no_docs` | no_docs | Says which docs change | a line with “Docs:” | button: Add line |
| finding `no_recommended_model` | no_recommended_model | Recommends a model | a line with “Recommended model:” | button: Add line |
| finding `no_allowed_paths`; notice `default_allowed_paths` | no_allowed_paths | Limits the files | under More settings / with the notice: uses the project’s usual files | button: Choose |
| (the fold) | more | More settings | the current values, e.g. "any file · waits for nothing · default model · normal priority" |  |
| allowed_paths, scope | paths | Files it may change | Paths or patterns, for example src/export/ or docs/**. At most 20. / no tree: fanin cannot list the files of this project from here. Type the paths. | The worker may change only these files; for a file outside them it stops and asks you. Leave it empty when you do not know the files: then the project’s usual files apply, or any file. |
| after | after | Waits for | The task starts only when these tasks are merged. | Name a task that must be merged first, for example because this one builds on its code. Leave it empty when the task stands alone: it then starts as soon as a worker is free. |
| model | model | Model | The AI model that does the work. | Stronger models solve harder tasks and cost more. Leave “Project default” unless the task is unusually hard or very simple. |
| priority | priority | Priority | Normal: In line with the other tasks of the project. / High: Ahead of the normal tasks of this project. Running work is not interrupted. | High moves the task ahead of the normal tasks of its project. It does not interrupt a task that is being worked on. Leave it on Normal unless other tasks should wait for this one. |
| lane (serial_parallel: lanes) | lane | Work area | fanin works on one task per area at a time. / no lanes: This project has no work areas | Some projects are split into areas, such as ui and backend. fanin works on one task per area at a time, so two tasks never change the same files. fanin picks the area from the files; choose one only when it picks wrong. |

Other fixed texts: the chips row without a value: "None named: the worker may change any file." / "None named: the
project’s usual files apply (site/**, docs/**)." / "Nothing: it starts as soon as a worker is free."; the model
option "Project default (sonnet)" or "Project default"; the area option "Chosen from the files (backend)"; the
picker placeholders "src/export/" and "task number or title"; the notices "Template inserted.", "Missing lines
added at the end.", "Example taken over." and "Draft discarded.", each with "Undo".

Texts for screen readers only: a repair button adds ": " and what it repairs, "insert the missing lines" (Template),
"“Tests:”", "“Docs:”", "“Recommended model:”" (Add line) or "the files it may change" (Choose); a settled check says
"The task can be added.", "3 points are open. The task can still be added.", "3 points are open. This project takes
only complete tasks." or "The task cannot be added yet: " with the refusal (one: "1 point is open."); a sent task says
"Added: " with its id.

Words that are not on this page, and where they live:

| Word | Where |
|---|---|
| fix for, fix lane | Work, Next: "start now as an urgent fix" (approved target) |
| branch and pull request to continue; replaces; milestone and size; backlog; labels and upgrade; worker kind; id | command line and API only, as today |
| queue | kept: "Add to the queue", "See the queue" |
| warnings | "open points" |
| intake, intake check | "fanin checks the task"; the list "Can a worker finish it?" |
| strict (`intake.strict`) | "takes only complete tasks" |

## 7. Kept, changed, removed

Everything the built page sends, it still sends: project, the text under its kind, priority, model, allowed paths
(tree picker, typed globs, at most 20), lane, after (ids, also typed with `@verified`), `accept_warnings` after a
confirmation; the live dry run after 400 ms; the tree read; refusals at their field; the textarea that survives a
repaint; a typed, not yet added path or task is added first when the form is sent.

Changed: names and order; findings as a fixed list instead of a growing one; the path list and the task list lie
over the page; the task list has titles.

Removed, each with its reason:

| Removed | Reason |
|---|---|
| The tick "Queue it with these N warnings" and the label "Queue with N warnings" | A control that appears and a label that changes move the page and are easy to miss. One sheet asks instead; the request still carries `accept_warnings` only after the owner confirmed. |
| The jump to `#task/<id>` after sending and the notice "Task <id> queued" | The page now says what was added and what happens next; the task page is one tap away. |
| The finding code and the daemon's sentence of a finding in the list | The row name, its one line and its button say the same in plain words. Refusals still show the daemon's sentence. |
| The line "Type to browse the repo tree; ↑↓ and Enter pick, a folder ends in /. Globs (*, **) work. At most 20." | Replaced by the hint "Paths or patterns, for example src/export/ or docs/**. At most 20."; the keys are those of every list. |
| The words "strict" and "intake.strict" on the page | Config keys; "takes only complete tasks". |

## 8. Places for what is designed elsewhere

- **A wait on a task of another project** (designed separately): the field "Waits for" inside "More
  settings". Its list holds the open tasks of the chosen project today; a project switch and a level belong into
  that list and onto the chip. The sentence of "What happens" already has the slot "after <task> is merged". Until
  then a task of another project is refused by the daemon and shown like any refusal.
- **A draft handed over by Ask** (assistant spec, `proposal=<id>`): the form opens prefilled, and one strip at the
  top of the form card says where the draft comes from, with a link back to the thread (mockup state "Draft from
  Ask"). The strip is there when the page opens, so it moves nothing. The form's request carries the proposal id as
  the assistant spec says. "Edit first" of the bottlenecks view (fanin-1141) uses the same prefill.

## 9. Deviations from the approved target

| Deviation | Why |
|---|---|
| The form has more than the target's three fields. | The target dropped abilities the spec and the owner's work need (P1). The three fields stay first; the rest is one fold. |
| "What you want back" is three options with a line, not a select. | A newcomer sees all three and what each gives without opening anything; the words are the target's. |
| No tab is current on `#new`; "+" is. | As the planned slice N11 already says; the mockup marked Ask. |
| No offline banner above the form on `#new`. | The banner pushes the form down by 78 px while the person types (P6). The header word and "What happens" say it, with "Try again". |

Pages of the approved target that break UI-N16 (listed, not changed): the four filter buttons of Report, Log are 6 px
apart; the two buttons of the Ask composer start 8 px under the text field. Checked on the first view of every place
at 412, 744 and 1280 px; sheets and opened items were not opened.

## 10. Effect on queued and planned tasks

| Task | Effect |
|---|---|
| fanin-1255 (N5e, Inbox as start page) | Its bullet for `newtask.js` (the fallback hash after adding goes to `#inbox`) and its test "UI-T7 Cancel on the New task form goes to the Inbox" lose their object once slice 09 is merged: the page no longer leaves by itself. If N5e merges first, slice 09 removes the line and the test. No change of its text is needed before. |
| fanin-1261 (N6d, sheets) | Slice 07 follows it and gives `plainSheet` one optional label for the first button ("Keep editing"). |
| fanin-1267 (N8b, Work) | Its empty state "No project is set up yet." links "Add a task". Change the link to "Open System" (`#system`): without a project nothing can be added. `#new` shows the same card (UI-N13). |
| fanin-1251 (N5a, Inbox) | Unchanged: its link "Add a task" opens `#new`. |
| N11 (System, "+"; not queued yet) | Add: "+" carries `aria-current="page"` on `#new`. The rest fits. |
| N8e (project page; not queued yet) | Unchanged: its link `#new?project=<name>` is read by slice 11. |
| N13a (offline banner; not queued yet) | Add one line: no banner on `#new`; the page says it in "What happens" (UI-N14). |
| fanin-1165 (anchor of the "New task" section) | Unchanged: the heading "New task (SCENARIOS UI-R23, UI-R60)" keeps its text; the target is a subsection of it. |
| fanin-1141 (bottlenecks, "Edit first") | Unchanged; it uses the prefill of section 8. |
| Assistant slices that open the form | Unchanged; the strip of section 8 is their place. |

## 11. Proof

[`check.js`](check.js) runs in the pinned Playwright container without network. For each of the five viewports it loads
the mockup in every state with the fold closed and with the fold open, walks the live flow on one page (choose a
project, type, wait for the check, repair a point, change the kind, open both pickers, change to a project without
areas) and opens every help bubble by tap and by keyboard. It compares position and size of every marked element
(`data-pos`) with the first state, checks each bubble (one at a time, announced, inside the viewport, not over its
own field, not under the header, no scroll, Esc and outside tap), sideways scroll, targets under 44 px, axe (WCAG 2
A and AA, 2.1, 2.2, best practice; light and dark at 412 and 1280 px) and outside requests.

| File | Samples | Bubbles opened | axe runs | Moves | Bubble faults | Verdict |
|---|---|---|---|---|---|---|
| `index.html`, light and dark | 265 | 65 | 63 | 0 | 0 | PASS |
| a broken copy (the same file with the reserved heights removed and bubbles and lists laid into the page) | 265 | 65 | 63 | 1974 | 75 | FAIL, as it must |

Also 0 sideways scroll, 0 targets under 44 px, 0 axe violations and 0 requests in both.

The distances of UI-N16 are checked in the same run, in 85 page states per look: every drawn button against every
field, chip list, hint and other button, and the marked rows (`data-gap`) for the exact 12 and 8 px. The mockup has 0
faults; the mockup as it was before the rule has 496 (2 px under the text field, 6 px between buttons, 3 px between a
field and its chips).

## 12. Known limits

- The daemon's check counts a bare word: an empty "Tests:" line, or the unfilled template, closes a point. The page
  cannot know better without holding a rule. A later intake task should treat an empty labelled line and a template
  placeholder left in the text as open. Not part of this set.
- A refusal shows the daemon's sentence, which is written for the command line ("list the tasks with 'fanin task
  list'"). The page adds the plain lead "Cannot be added yet:" and the button; the sentence itself is the daemon's.
- "What happens" keeps empty space so that it never grows. The page is about 1480 px long on a 412 px phone; the
  built page is 1285 px empty and 1572 px with findings.
- With very long project names or at 200 % zoom the sentence can pass its reserved height; it then grows once,
  when a value changes, not while typing.
- The mockup's check is a stand-in written in the page; the real page asks the daemon.

## 13. Build order

Twelve slices in one chain, because all but two edit `newtask.js`; the task texts are written and are queued from outside the repository.

| # | Slice | Model | Waits for |
|---|---|---|---|
| 01 | The built fields fill the width up to 1099 px (B1) | haiku | - |
| 02 | The target, the mockup and the word list in the repository | sonnet, in the owner's session | - |
| 03 | `project_info`: default model, usual files, intake limits | sonnet | - |
| 04 | Help bubbles | sonnet | 01, 02 |
| 05 | Names, order, the fold, the distances of UI-N16 | sonnet | 04 |
| 06 | The checklist and messages at the field; nothing moves | sonnet | 05, 03 |
| 07 | "What happens" and the sheet for open points | sonnet | 06, fanin-1261 |
| 08 | Template, example, draft, Ctrl+Enter | sonnet | 07 |
| 09 | The state after adding; Discard with Undo | sonnet | 08 |
| 10 | Pickers over the page; "Waits for" with titles | sonnet | 09 |
| 11 | Entry with a project, no project, offline | sonnet | 10 |
| 12 | Old styles and spec text removed | haiku | 11 |
