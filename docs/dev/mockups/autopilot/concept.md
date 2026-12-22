# Autopilot: fanin acts by itself by default

Placed by the [target of the whole web UI](../ui-target/concept.md) (approved 2026-12-22): Settings is `#system/settings`, the digest is the block "What happened without you" of `#report`, the reason chip is the Inbox line "Why it is yours", and fanin's decisions are entries of `#report/log`. Where this text names another place, tab, menu or word, the target wins.

Status: concept, spec and mockup, nothing built. The owner approves the mockup before a task of the list below starts.
Spec of record: [autopilot](../../spec/autopilot.md) (classes, limits, away, digest, settings, AU-1 to AU-40).
Mockup: [`index.html`](index.html) (one self-contained file, no external requests; desktop and phone, light and dark).
Builds on [ADR-0018](../../adr/0018-automatic-owner-answers-and-workers-never-ask.md), the
[owner channel](../../spec/owner.md), the [worker contract](../../spec/worker-contract.md), [notify](../../spec/notify.md),
the [UI spec](../../spec/ui.md) and the Autonomy section of the [Stats v2 concept](../stats-v2/concept.md).

Owner decision of 2026-12-14: fanin should need the owner as little as possible. Today many routine stops (worker
questions, stuck and paused tasks, a gate to unstick, a worker to replace) wait for a human. Handling them is the
default, not a mode to switch on.

## The idea in one paragraph

Every task that waits for someone has an open question, and every question has a **class**. A closed table in code
says which classes fanin answers itself, with the question's own recommendation, and which always wait for the
owner. What fanin answers is recorded as a decision the owner can review and overturn later, in the Decisions view
that exists. Self-help is **bounded**: a few answers per task, a number of new tasks and merges per unattended run,
and a limit that is hit becomes one question, never a retry. Being **away** only silences the pushes. Once a day a
**digest** says what needs the owner, what was decided without them, what fanin did to keep work moving and what
merged, with one link.

## What exists and what this adds

| Exists | Role | This concept adds |
|---|---|---|
| `fanin_decide`, the Decisions view, Confirm, Overturn, Accept all (OA-40 to OA-57) | the record and its review | fanin's own answers become decisions too (`DecidedBy: fanind`, as SC-4 does today) |
| `fanin_ask` with five owner-only classes (ADR-0018) | the worker's side of the table | the classes `guard` and `rework` |
| `AutoAnswer`: `resume` or `retry gate` on a transient cause, 2 per task, `auto_answer`, `auto_answer_grace` | the engine | a cause on every stop, the class table in place of `Retryable`, configurable limits |
| `auto_resumed` after an unreachable or stalled worker (AW-50, AW-60), the restart re-queue (BR-7), scope self-widening (SC-4), red-test fix tasks (BR-6) | self-help that is already bounded | they count toward the same per-task limits and show in the same place |
| Mockup, plan, milestone, permission, blocker questions; the go of release and guard-loosening PRs (ADR-0014) | owner gates | named as owner-only classes that no policy can open |
| `max_runs_per_task`, `fix_rounds_per_run`, `quality.auto_task_limit` | budgets inside a run or task | limits across an unattended run: new tasks and merges |
| `notify` (log, signal, webhook, ntfy), the relay | pushes | away (quiet) and the daily digest |
| `fanin config effective`, no settings page | config as files | owner settings in the store, a Settings view |
| `owner_interventions` (OA-52), Stats v2 Autonomy | measures | answers and refusals by class and limit |

## What the owner should feel

1. **Silence is the normal state.** A push means "only you can do this": an owner-only class or a limit. Nothing
   else pushes under autopilot; it is in the digest.
2. **Every item that waits says why it is yours**, in words: "release", "loosens a guard", "resumed 2 times, the next
   one is yours". The owner never wonders whether fanin could have done it.
3. **Nothing is hidden.** What fanin did is one tap from the digest, with the option it took and Overturn next to it.
4. **The switch is small and safe.** Two policies, per project. Turning autopilot on never opens an owner-only class;
   turning it off loses no work.

## The views

All follow the UI rules: tokens and type scale of `style.css`, 44 px targets on touch, no sideways scroll at 390 px,
no state by colour alone, relative times with the absolute time as title, one confirmation for a command.

### Settings (`#settings`)

Desktop: a gear in the header, right of "Needs you". Phone: a gear in the Now header; the page has "← Now".

- **Away.** One switch at the top with the sentence "Away silences pushes. fanin decides the same things either
  way." and an optional "until" time. While away, the header shows an "Away" pill on every view; a tap opens Settings.
- **Default policy.** Two radio cards, each with what it means in one line:
  **Autopilot** "fanin handles routine stops itself and records them. You get releases, deploys, deletions, secrets,
  guards, rework, projects and approvals." and **Ask me** "fanin answers nothing itself. Workers still decide routine
  choices and record them."
- **Projects.** One row per project: colour dot, name, the effective policy as a two-button group, and the source in
  muted text ("default", "from config", "set here" with "Reset"). A change goes through the one confirmation, which
  names what changes: "stella: fanin will answer routine stops itself. Owner-only classes still wait."
- **Limits.** Four number fields with their unit and a line each ("fanin resumes a task at most 2 times, then asks
  you"), global with a per-project override behind "Different for this project". No field takes 0 or blank.
- **Digest.** Time of day, "send when nothing happened" (off), and "Open today's digest".
- **What always waits for you.** The owner-only table of the spec, read-only, as a reminder that no setting changes
  it. Collapsed by default.
- States: loading skeleton; a read error shows no value and "Could not read the settings. fanin answers nothing
  itself until it can." with Retry (fail closed).

### Where the policy shows

- **Lane head and project card**: a chip "Autopilot" (running colour, with ⟳) or "Asks you" (owner colour); its title
  names the source; a click opens Settings at that project.
- **Needs you** (`#needs`, Now, the drawer's Now box): each item gets a reason chip before its question: the class
  ("release", "approval: mockup", "guard") or the limit ("limit: resumed 2×"). A `limit` question of a project lists
  what waits and has the buttons Continue and Pause project.
- **Task page**: the activity shows fanin's answers as "fanin: resume (worker, 1 of 1)" with a link to the decision.
- **Decisions** (`#decisions`): fanin's decisions carry a "fanin" pill and the class in place of "important"; a
  filter row All · Workers · fanin. Accept all covers what is shown.

### Digest (`#digest`, `#digest/<date>`)

Opened from the note's link, from Settings and from a "Digest" row on Now (phone) or the insight strip (desktop).

- **Head**: "Digest · Mon 14 Dec, since yesterday 07:00", prev/next day.
- **Four counters** in the Stats headline-card style; each jumps to its section: Need you, Decided, Interventions,
  Merged.
- **Needs you**: the items with their reason chip and a "Review all" button into the review pass. Empty: "Nothing
  needs you."
- **Decided by itself**: important first; two groups, "Workers" and "fanin", each row question → option taken, with
  Confirm and Overturn in place and "Accept all (n)".
- **Interventions**: a timeline grouped by task: "02:14 resumed after the worker stalled (1 of 2)", "02:40 retried
  the gate", and the limits that were hit, in the warn colour with the word "limit".
- **Ran and merged**: per project the merged PRs (title, PR link), finished, failed and still running counts.
- States: loading; "Nothing happened since the last digest."; a read error with Retry.

The note: `fanin digest: 2 need you · 14 decided (1 important) · 5 interventions · 9 merged` and the link.

## Variants considered

1. **Three levels (off, routine, everything except hard limits).** More knobs, and the middle one is today's
   behaviour nobody chose on purpose. Dropped: two policies; the fine tuning is the limits.
2. **Let a model classify the stop.** It would cover dialogs and free text, which the table cannot. Dropped for the
   reason ADR-0018 gives: a boundary in a prompt can be talked across. fanin never picks an option of a question
   whose class it cannot read; it sends the worker back to the tools that carry a class.
3. **Away as a stricter or looser policy** ("decide more while I am gone" or "freeze merges"). Dropped by the owner's
   rule: away changes notifications only. Freezing is `fanin pause`.
4. **Limits per day instead of per unattended run.** Simpler to explain, but a day boundary resets a runaway loop at
   midnight without anyone looking. A run ends only when the owner acts.
5. **A separate "fanin actions" log** beside the Decisions view. Dropped: one record, one review, one Accept all.
6. **Policy only in the config file.** No new table, but the owner asked to change it in the UI, and the config
   reload refuses live projects for some keys. Owner settings are store rows over the file, with the source shown.
7. **Digest as a long message** with every title. Dropped: private text in a push, and a wall of text on a phone. The
   note is counts and one link.

## Implementation tasks

Each is one PR, in this order, and starts with its spec change (the requirement moves from the spec table into
`docs/dev/scenarios/AU.md` with its test, the touched spec gets its section). Sonnet takes a task whose shape is
fixed by the spec and an existing pattern; opus takes one that changes the scheduler's or the merge path's
behaviour; haiku takes a mechanical one pinned by a schema or golden file. "Failure paths" names the tests the PR
must hold; all are deterministic (manual clock, real SQLite, signalled completion).

| # | Task | Model | Why that model | Failure paths (AU) |
|---|---|---|---|---|
| 1 | `feat(model)`: `StopCause` on every stop: constants, the `cause` column on `owner_questions` (replaces `retryable`), every `toOwner`, `askOwner`, `askOwnerErr` and `AskStuck` site passes one | sonnet | about fifty call sites, each a mechanical choice from a fixed list; a lint test finds a missed one | a question without a cause is refused; an unknown stored cause is an error (1) |
| 2 | `feat(owner)`: `owner.Classify` and the class table as a pure function; `autoRefusal` reads it; ADR "autopilot is the default" (extends ADR-0018) | sonnet | a pure table with an exhaustive table test taken row by row from the spec | every owner-only class and detector is refused with all limits unused; another recommended option is refused; `other` is refused (2, 4, 29, 31 to 33) |
| 3 | `feat(config)`: `autonomy` (policy, limits) under `defaults` and per project, schema, examples, reload class live, the `auto_answer` alias | haiku | schema, struct, defaults and one validate rule, the pattern of `budgets` | unknown policy, limit below 1, unknown key, contradicting alias (21, 22) |
| 4 | `feat(owner)`: limits per task from events (`answers_per_task`, `resumes_per_task`, per class, `same_cause`); the refusal names the limit in the question, `auto_refused` with `limit`, the high-priority note | sonnet | counting events in the transaction that exists; the rules are a table | each limit hit: question open, no command, no run; counts survive a restart (7 to 10) |
| 5 | `feat(owner)`: every auto answer stores a `fanind` decision in its transaction; policy `ask` refuses all | sonnet | one more write beside `auto_answered`, the pattern of `AutoWidenTx` | a failed command stores no decision; `ask` answers nothing (3, 5) |
| 6 | `feat(sched)`: the scheduler offers every routine class (budget, worker, undecided, env, own_red, gate, blocker, parked, failed), with the handover text for `undecided`; `auto_resumed` counts toward the limits | opus | touches the stuck, blocked, breaker and parked paths and their timers; a wrong offer resumes the wrong task | an offer on a held or fix-parked task (OA-50) is skipped; a refused question is not offered again, also after a restart (3, 8, 9, 26 to 28) |
| 7 | `feat(mcp)`: `fanin_ask` classes `guard` and `rework`; prompt part, tool descriptions, refusal text | haiku | one list, golden files | unknown class 400; a routine question still opens nothing (6) |
| 8 | `feat(sched)`: `pane`: one `nudge-decide` per run for a transcript question or a dialog with a free-text option | sonnet | reuses the dialog delivery (OA-21) and the nudge templates | a second dialog waits; no free-text option waits; no option is ever pressed; a failed delivery records nothing (30) |
| 9 | `feat(sched)`: limits per unattended run: `new_tasks_per_run`, `merges_per_run`, the `limit` question, the waiting reason `merge limit`, `continue` and `pause project` | opus | sits in the merge path and in every site that queues a task by itself; must hold under the project lock and across a restart | at each limit nothing is created or merged; one question per project and limit; fanin never answers it; an owner event resets (11 to 14) |
| 10 | `feat(owner)`: owner settings: the `owner_settings` table, `SetAutonomy`, `ResetAutonomy`, the effective value and its source, routes, `fanin autonomy`, the worker deny list | sonnet | a small table and routes in the pattern of pause and priority | queue token and worker are refused; invalid value changes nothing; an unreadable setting answers nothing (23 to 25) |
| 11 | `feat(notify)`: away: `SetAway`, `fanin away`, notes held while away | sonnet | one check in front of the notifier | the same events with away on and off give the same answers, refusals and merges (15, 16) |
| 12 | `feat(digest)`: the pure builder (package `internal/daily`, since `internal/digest` is the CI-log digest), `GET /api/v1/digest`, `fanin digest` | sonnet | a pure function over events with golden answers | empty window; a pruned window says so; note, CLI and API agree (17) |
| 13 | `feat(notify)`: the daily digest note: timer row, `digest` config, `digest_sent`, the digest when away ends | sonnet | the timer pattern of the pause expiry | failed send; restart before and after the send; empty window (18 to 20) |
| 14 | `feat(ui)`: Settings view, header gear and Away pill, the lane chip | opus | a new view with forms, confirmation and fail-closed states on desktop and phone, with render fixtures | read error shows no value; a refused change leaves the old value on screen (34, 35, 38) |
| 15 | `feat(ui)`: reason chips in Needs you, the `limit` item, fanin's decisions in the Decisions view, `fanin overview` and `fanin why` | sonnet | fields the API already serves after tasks 4, 5 and 9; existing components | an item without a class shows "other", never nothing (35, 37, 39) |
| 16 | `feat(ui)`: Digest view | sonnet | one API answer, components of Stats and Decisions | empty and error states; counts equal the note's (36) |
| 17 | `feat(stats)`: `auto_answers`, `auto_refusals` by class and limit, `owner_wait` by class | sonnet | counts over events with typed attrs, as Stats v2 task 10 | update equals rebuild (40) |

File names other plans build on ([operator run](../../spec/operator-run.md#slice-plan),
[assistant](../../spec/assistant.md#slice-plan)): task 10 creates `internal/store/owner_setting.go` (the table
`owner_settings` and its methods), `internal/owner/settings.go` (set, reset and the effective value) and
`internal/api/settings_routes.go` (`/api/v1/settings`); task 12 creates the package `internal/daily`; task 14 creates
`internal/api/web/settings.js` and `internal/api/web/settings.css`; task 16 creates
`internal/api/web/report-digest.js` (the block "What happened without you" of Report; there is no Digest view).

Tasks 1 to 5 change nothing the owner sees except the answers that exist today. The first new answer is possible
after task 6: until then the scheduler offers only the `transient` stops, so the default `autopilot` behaves as
today's `auto_answer: true`. Tasks 10 to 13 need none of 6 to 9 and can run beside them.

## Decisions (self)

1. Two policies, `autopilot` and `ask`; `auto_answer: false` becomes `ask` (variant 1).
2. Important: "per run" is read as the unattended run of a project, ended by any owner event, not as a worker run
   or a day (variant 4). A worker run creates no tasks and merges once, so a limit there would bound nothing.
3. Important: the policy the owner sets in the UI is a store row that wins over the config file (variant 6). It adds
   a table and a second source of truth, shown as "set here" with Reset.
4. Important: costly rework and loosening a guard become `fanin_ask` classes. This narrows what ADR-0018 lets a
   worker decide with `important`, as the owner's list asks.
5. A worker's dialog is never answered with an option; fanin redirects once (variant 2).
6. `cancel`, `release`, `mark done` and `lift ci hold` stay the owner's under every policy; the ci-hold questions
   (MG-8, MG-17) stay as they are.
7. The high-priority refusal of today's auto answer is dropped; the `high-impact` label is the mark for "ask me".
8. Away is one switch for the daemon, not per project, and has no "urgent" exception: quiet means quiet, and the
   digest still arrives.
9. One digest a day, counts and one link; the full content is in the UI and the CLI (variant 7).
10. Every fanin answer is a decision row, also a transient retry: one place to look. The Decisions view gets a
    filter so they do not bury the workers' decisions.
11. Requirements live in the spec (AU-1 to AU-40) and move into `docs/dev/scenarios/AU.md` with their tests, as the
    agent-UI spec does; this PR adds no scenario without a test. No ADR in this PR: it ships with task 2.
12. No limit can be set to "unlimited".
13. A stop that no row of the spec's tables clearly names asks the cause `other`, so it stays the owner's
    ([stop causes](../../spec/autopilot.md#stop-causes)).
14. The cause travels on the move's `task_state` (attr `stop_cause`), so a stuck question asked later or after a
    restart has it; `retryable` is only read on old events, and old open questions migrate to `transient` or `other`.
15. The cause `AskStuck` takes counts only for a stop that recorded none.
16. The class table is in code before every row has a command: `AutoAnswer` answers every routine `stuck` row, a
    failed task with a transient cause included, and refuses the other routine rows until fanin has a command for
    them ([classes](../../spec/autopilot.md#classes)).
17. Recommending `lift ci hold`, `mark done`, `Accept as it is`, `cancel`, `release` or `release dependents` sets an
    owner-only class, whatever the stop's cause
    ([classes](../../spec/autopilot.md#classes)).
18. Every refusal of an open question logs `auto_refused` with its `class`, from `AutoAnswer` or the scheduler
    ([classes](../../spec/autopilot.md#classes)).
