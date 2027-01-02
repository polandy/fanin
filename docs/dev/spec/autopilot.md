# Autopilot spec

Status: spec of record; only the [stop causes](#stop-causes), the [class table](#classes), the offer of every routine
stuck question, the decision of each auto answer and the policy `ask` are implemented
([ADR-0029](../adr/0029-autopilot-is-the-default.md)). Its requirements are AU-1 to AU-40; each moves into
[`scenarios.md`](../scenarios.md) (area `AU`) with the PR that implements it, together with its test.
Concept, views and the task list: [concept](../mockups/autopilot/concept.md); mockup:
[`index.html`](../mockups/autopilot/index.html). Builds on
[ADR-0018](../adr/0018-automatic-owner-answers-and-workers-never-ask.md) (fixed rules in code, never a model's
judgement), [ADR-0014](../adr/0014-fanin-merges-green-prs-itself.md), the [owner channel](owner.md), the
[worker contract](worker-contract.md#decide), [sched](sched-reconcile.md#stuck-tasks-oa-13-oa-14-oa-16-to-oa-18) and
[notify](notify.md).

A narrow exception to fixed rules in code was proposed and withdrawn: the second guard check
([ADR-0036](../adr/0036-second-guard-check.md)), where a model may only remove an owner question for a guarded PR.
Nothing of it runs, so a guard verdict stays the owner's own.

Owner decision of 2026-12-14: fanin needs the owner as little as possible. Handling a routine stop by itself is the
default of every project, not a mode to switch on.

## Terms

- **Stop**: a task that waits for someone. Every stop is an open owner question ([owner](owner.md)); a task never
  stops without one (OA-13).
- **Self-help**: fanin closes a stop itself, with the question's recommended option, as `fanin`.
- **Policy**: `autopilot` (self-help for every routine class, the default) or `ask` (fanin answers no stop itself).
- **Unattended run**: per project, the time since the newest event with the actor `owner` (`model.ActorOwner`): an
  answer, a command, a decision review, a queued task, a settings change. Reading the UI is no event and ends nothing.

This is not a second decision system. It widens the one that exists: `owner.Service.AutoAnswer` and its
`autoRefusal` rules become the class table below, an answer is still an `auto_answered` event, a refusal still
`ErrAutoRefused` and `auto_refused`, and the record the owner reviews is still a `model.Decision`
(`DecidedBy: fanind`, as SC-4 writes today) in the decisions log (`#report/log` in the
[target](ui.md#target-inbox-work-report-ask-approved-2026-12-22-not-built)).

## Classes

Every stop has exactly one class. `owner.Classify(question, task, project)` is a pure function over the question's
kind, its **cause**, its recommended option, the task's labels and the project's guard paths. The cause is a constant
(`model.StopCause`, see [stop causes](#stop-causes)).

The owner-only rows are checked first. A stop that matches no routine row is the owner's: both lists are closed,
and a new kind of stop waits for the owner until a row in code names it (AU-1, AU-2).

The result is the class, whether it is routine and the options fanin may pick. `AutoAnswer` refuses a question whose
class is owner-only or whose recommendation is none of those options, leaves it open and appends `auto_refused` with
the attr `class`. A routine stop is picked only when fanin has a command for its question; today that is the
`stuck` question, and the scheduler offers every one of them after `auto_answer_grace`, whatever its cause:
`AutoAnswer` classifies, checks the limits and records a refusal. The other routine rows are classified and not yet
answered. A stuck question of a non-`transient` cause recommends `resume` only when the task has waiters, a PR,
accepted blockers, dependents, the fix lane or its own failing tests ([OA-25](../scenarios/OA-owner-answers.md));
else it recommends `cancel`, which makes it class `rework`, and it waits for the owner. A `stuck` row needs a `paused` or `needs_owner` task, the `failed` row a `failed`
one; on any other state the class is `other`. Some recommended options set a class of their own, whatever the cause:
`lift ci hold`, `mark done` and `Accept as it is` are `guard`; `cancel`, `release` and `release dependents` are
`rework`. Any other option the row does not pick keeps the row's class and is refused. A `tool` question is a `scope` question only when it names paths. The path part of the SC-4 rule is exact
files, none protected (a guard path, a workflow or CI directory, a verify script, lint or scope config, a secret-like
file); no path at all fails it. Other tasks' scopes and the SC-4 caps are checked by the widening itself.

### Stop causes

Every scheduler site that hands a task to the owner (`toOwner`, `askOwner`, `askOwnerErr`, `AskStuck`) passes a
cause; a site without one does not compile, and a test finds a move into `paused`, `needs_owner` or `failed` or an
owner question that names none. The move's `task_state` records it (attr `stop_cause`), the stuck question copies it
and the question stores it (column `cause`, which replaces `retryable`; `transient` is its old `true`). `AskStuck`'s
own cause counts only for a stop that recorded none, such as a task stranded on a canceled predecessor. An event
written before causes existed is read as `transient` when it carries `retryable`, and as recording none otherwise.

The causes are `transient`, `budget`, `worker`, `undecided`, `env`, `own_red`, `gate`, `scope`, `blocker`,
`parked`, `pane`, the owner-only class keys `deploy`, `release`, `delete`, `secret`, `irreversible`, `guard`,
`rework`, `project`, `approval`, and `other`. A site that no row of the tables below clearly names asks `other`,
which is owner-only. A `fanin_ask` question takes its class as cause, a `permission` question and the go of a
guard-loosening PR `guard`, the ci hold of a canceled fix task `guard`, and a scope question `scope`: whether its
paths pass the SC-4 rule is for `owner.Classify` to read from the paths.

### Owner-only: always waits, whatever the policy

| Class key | What | How fanin knows |
|---|---|---|
| `deploy` | a prod deploy | `fanin_ask` class `deploy`; task label `deploy`; deploy commands are owner commands |
| `release` | a release, a release PR, a milestone's release | `fanin_ask` class `release`; label `release`; the go of a release PR (ADR-0014, `IsReleaseBranch`); a `milestone` question |
| `delete` | deleting data | `fanin_ask` class `delete`; label `deletion` |
| `secret` | a secret or credential | `fanin_ask` class `secret`; label `secrets`; a `blocked` report with reason `needs_secret` |
| `irreversible` | an irreversible step outside the worktree | `fanin_ask` class `irreversible` |
| `guard` | loosening a guard, CI or branch protection | new `fanin_ask` class `guard`; a scope question that fails the SC-4 rule (a path under `quality.guard_paths`, a forge workflow directory, a glob) or names a `scope_shared_paths` file (SC-35); a `permission` question (PM-4); the stuck options `lift ci hold` and `mark done`; the blocker option `Accept as it is` (OC-29); the go of a PR that loosens a quality guard (ADR-0014) |
| `rework` | costly rework: throwing away merged or reviewed work, or redoing a task from the start | new `fanin_ask` class `rework`; the stuck options `cancel`, `release` and `release dependents` (work is dropped or runs without what it waited for) |
| `project` | starting a new project or a paused one | `owner.Service.Resume` and the first `loop: fanin` of a project are owner commands; fanin never clears a pause the owner set (a `resume_at` the owner gave still ends by itself, FP-13); a `stalled` question (WD-13) |
| `approval` | approving a mockup, a concept or a plan | a `mockup` question (MG-13), a `plan` question (PL-3), a milestone start (MS-3). Never approved automatically; tasks queued `--after` it stay blocked |
| `high-impact` | a task the owner marked | a label of `owner.HighImpactLabels` on the task: no question of it is answered and `fanin_decide` is refused (OA-41) |
| `other` | a cause no row names | the default |

`cancel`, `mark done`, `release`, `lift ci hold`, `adopt branch`, `close PR, keep branch`, `redirect` and `open pr`
are never picked by fanin, also when a question recommends them. The merge policy is not part of this:
`merge.policy: go` and `merge.auto_paths` stay what the owner set. An owner-only question waits without a bound
(AW-32 stays open); the digest lists it every day until it is answered.

Today's refusal of every high-priority task (`autoRefusal`) is dropped: a high priority orders the queue, and a task
the owner wants first should not be the one that waits. The label `high-impact` is the owner's mark for "ask me".

### Routine: fanin decides by the recommendation and records it

Under `autopilot`, after `auto_answer_grace` (5 min, so an owner who is there answers first), fanin answers the stop
with the option named here, only when the question recommends it.

| Class key | The stop | fanin's answer | Per task |
|---|---|---|---|
| `choice` | a worker's routine design, wording, scope-detail or implementation choice | none needed: the worker records `fanin_decide` and works on (exists, OA-40) | not limited; a planner or reviewer names it in its result |
| `transient` | a forge or store read failed (cause `transient`) | `resume` or `retry gate` (exists, OA-23) | 2 |
| `budget` | the task is `paused` because its run budget is spent (`max_runs_per_task`, review or fix nudges) | `resume`: one more run with the handover | 1 |
| `worker` | the worker ended without a result, cannot be reached, stalled, its status stayed unknown past `unknown_status_limit` (WD-11), or the reconcile pass gave up (WD-16) | `resume`: a fresh worker on the same branch with the handover. The existing `auto_resumed` (AW-50, AW-60) counts here | 1 per cause |
| `undecided` | a run reported `blocked` with `needs_decision` and no owner-only class | `resume`; the [handover](handover.md#format) tells the worker to take its recommendation and record it with `fanin_decide`, `important` | 1 |
| `env` | a run reported `blocked` with `env_broken` (BR-4) | `resume` once; the re-queue after a restart drain (BR-7) counts, and a repeated cause (BR-14) waits | 1 |
| `own_red` | CI stays red on the task's own tests (GH-53) | `resume` with the failed-log digest | 1 |
| `gate` | a `needs_owner` task whose latest run reported `done_pr` and whose gate could not be read or posted | `retry gate` | 2 |
| `scope` | a scope question whose paths pass the SC-4 rule | `Widen allowed_paths` (exists as fanind's own widening; the worker's scope question joins it) | the SC-4 caps |
| `blocker` | a review's owner-decision blocker (OC-29) or an arbiter's park after a round cap or stall (OC-36) | `Fix it in this PR`, never `Accept as it is` ([below](#blocker-and-parked-answers)) | 1 per blocker |
| `parked` | a `parked` question (CH-8) | its recommendation: `Keep waiting`, or queue the parked fix-lane task | 1 |
| `pane` | a worker's dialog or transcript question, which carries no class | never an option. fanin sends one fixed text (`nudge-decide`: take your recommendation and record it with `fanin_decide`; use `fanin_ask` for the owner-only classes) as a prompt, or into the dialog's free-text option | 1 per run; a dialog without a free-text option waits |
| `failed` | a `failed` task whose cause is `worker` or `transient` | `resume` | 1 |

Each answer runs the option's existing owner command (a blocker: [below](#blocker-and-parked-answers)) with the reason
`fanin answered question <id>` and, in the
same transaction, appends `auto_answered` (attrs `class`, `stop_cause`, `option`) and stores one `model.Decision` with
`DecidedBy: fanind`: the question, its options, the option taken, why (`routine: <class>, <n> of <limit>`), state
`pending`; like a worker decision, the task's merge confirms it and an end without a merge voids it (OA-96, OA-97).
Confirm and Overturn work as for a worker decision (OA-42 to OA-44): an overturn sends the correction to the live
worker or queues a follow-up task (AU-3, AU-4). `<n>` counts this answer among those of the class on the task (`worker`: per
cause), `<limit>` is the class's per-task number below. A command that fails rolls the whole transaction back, and a
question closed as stale stores none. `auto_resumed` (AW-50, AW-60) answers no question and stores no decision.

#### Blocker and parked answers

The scheduler offers `stuck`, `blocker` and `parked` questions (`owner.AutoKinds`); a scope question is weighed by
fanind's own widening (`scope_auto_widen`, not this policy).

- A `parked` answer is the owner's own: `Keep waiting` only closes the question, any other option queues the parked
  fix-lane task. Unparking closes the task's other questions, so fanin answers only when the task has no other open
  question and, if it is stopped, its last stop's cause is none of the owner-only ones (`other` and a missing cause are
  the owner's). It checks this in the answer's transaction and otherwise records `auto_refused`.
- The scheduler acts on the owner's blocker answer only, so fanin queues the task itself in the answer's transaction:
  it cancels the kept run, queues the task and appends `task_resumed` with `queued again to fix the review's blockers`.
  That detail is no owner resume, so no fresh review of the unchanged head comes first (OC-64), and the next run's
  handover says to fix the blockers. It does not count against `resumes_per_task`; one answer per blocker,
  `answers_per_task` and the run budget bound it. A task that is no longer `paused`, has another open question, or
  whose last stop's cause is not `blocker` (the question is left from an earlier stop) keeps the blocker question open
  and records `auto_refused`; this is checked in the answer's transaction too. The next run's handover quotes the
  question, which names the blockers.
- "Per blocker" reads the lines `<id>: ...` of the question after its first line. An ID that an earlier `fanind`
  decision of the task names, or a question that names none, is refused with `limit=class`.

Under `ask` fanin answers nothing: `AutoAnswer` refuses every question with the reason `policy ask`, which is today's
`auto_answer: false` (OA-26), and writes nothing, no `auto_refused` either. It reads the stored policy itself, so a
change after the scheduler offered a question counts, and the question is offered again under `autopilot`. The worker rule is not part of the policy: a worker records routine choices with
`fanin_decide` under either policy, and `fanin_ask` refuses a question without an owner-only class (AU-5).

### Worker classes

`faninmcp.NonRoutineClasses` gains `guard` and `rework`; the worker prompt part `worker-ask.md`, both tool
descriptions and the refusal text read the one list, as today. `fanin_decide` drops "costly rework" from what a
worker may decide with `important`: that is a `fanin_ask` now. Scope outside the task, a spec contradiction, an
incompatible API or schema change and "no clear recommendation" stay `important` decisions (AU-6).

## Bounded self-help

No limit is ever answered with a retry. A limit that is hit ends in exactly one open question for the owner.

### Per task

| Limit | Key (owner setting) | Default | Counts |
|---|---|---|---|
| answers | `answers_per_task` | 4 | every `auto_answered` and `auto_resumed` event of the task |
| resumes | `resumes_per_task` | 2 | those of them that started a new run (`resume`, `auto_resumed`) |
| per class | none, a constant per row | the "Per task" column | `auto_answered` events of the task with that `class` (and `cause` for `worker`) |

Counts are read from the task's events, so a restart keeps them and no counter row can drift (AU-7); the read asks
for the three self-help types only ([store](store.md#tables)). An `auto_answered` event carries `class`,
`stop_cause`, `option` and the run it answered about (the question's, else, for a stuck question, the task's latest,
which the decision names too); one without the attrs counts only as an answer. `auto_resumed` counts as a
resume of class `worker` with cause `worker`. The project's `answers_per_task` and `resumes_per_task` in effect are
read from the [owner settings](#owner-settings) on each offer (`owner.Limits`); `resumes_per_task` refuses only a
`resume` pick, since a retry gate starts no run.

The per-class constants are: `transient` 2, `budget` 1, `worker` 1 per cause, `undecided` 1, `env` 1, `own_red` 1,
`gate` 2, `failed` 1, `parked` 1; `blocker` counts per blocker
([above](#blocker-and-parked-answers)); the other classes have none here. The checks run in this order and the first hit
names the limit: `same_cause`, `class`, `resumes_per_task`, `answers_per_task`. `same_cause` applies when the pick is
`resume` and the newest self-help that started a run had the same cause: a resume that led to the same stop is not
tried again (AU-10).

A stop past a limit is refused with `ErrAutoRefused`: the question stays open, its text gains the limit that was hit
(`fanin resumed this task 2 times; the next one is yours`), `auto_refused` carries `class`, `question` and
`limit=<key>`, and one note goes out at high priority (AU-8, AU-9). A question has one `auto_refused` at most, also
across restarts: fanin reads the task's events before it records one, and an unreadable read answers nothing (OA-25).

### Per unattended run

| Limit | Key (owner setting) | Default | Counts, per project, since the newest owner event |
|---|---|---|---|
| new tasks | `new_tasks_per_run` | 10 | `task_created` events with the actor `fanind`: ci-hold fix tasks, red-test fix tasks, quality and learn tasks. Tasks of a plan the owner approved, of an input module or with the actor `owner` or `queue` do not count |
| merges | `merges_per_run` | 30 | `merged` events |

At the limit fanin opens one `limit` question on the project (a new `model.QuestionLimit`, no task state changes):
`<project>: fanin merged 30 PRs since you last acted. Continue?` with the options `continue` (recommended) and
`pause project`. Until it is answered:

- at the task limit fanin queues no further task of its own; what it would have queued is listed in the question
  and queued on `continue` (a ci hold without its fix task keeps holding, so nothing merges on a red base);
- at the merge limit a green PR stays `gating` with the waiting reason `merge limit` and merges nothing; workers
  keep working.

`continue` is an owner event, so it starts a new unattended run. fanin never answers a `limit` question, and it
opens one per project and limit, not one per task (AU-11 to AU-14). Any owner action in the project resets both
counts, so an owner who looks in daily meets a limit only when something runs away.

## Owner away

`away` is one owner setting for the whole daemon, with an optional end (`until`). It changes the push channel and
nothing else:

- While away, `notify` sends no note. Every note that would have gone out is kept as its event, as today, and shows
  in the digest. The digest note itself is still sent, and so is an approval note (`Note.Always`,
  [notify](notify.md#target-approvals-and-inbox-links-approved-2026-12-22-not-built)): an approval expires in 15
  minutes and cannot wait for the digest (decision of 2026-12-22).
- When `away` ends (by the owner, or at `until`), fanin sends one digest over the away period at once.
- `owner.Classify`, `AutoAnswer`, the limits and the merge path take no `away` input. The same store with `away`
  on and off produces the same decisions, refusals and merges; only `notified` events differ (AU-15, AU-16).
- Away is not a pause: projects run on. Pausing stays `fanin pause`.

## Digest

One digest per day and owner, at `digest.at` (local time, default `07:00`), over the time since the last digest.
`digest.Build(events, questions, decisions, window)` is a pure function; the note, the CLI and the UI render its one
answer (AU-17).

| Section | Holds | Source |
|---|---|---|
| Needs you | the open stops of an owner-only class and every limit that was hit, oldest first, each with its class and reason | open questions, `auto_refused` |
| Decided by itself | decisions recorded in the window, `important` first: workers' (`worker_decided`) and fanin's (`DecidedBy: fanind`) apart | `decisions` |
| Interventions | what fanin did to keep work moving: resumes, gate retries, widenings, redirects (`auto_answered`, `auto_resumed`), and what the owner did by hand (`owner_intervened`, OA-52) | events |
| Ran and merged | per project: merged PRs with title, tasks finished, tasks failed, tasks still running | `merged`, `task_state` |

The note is one message through the configured notifier, at default priority:
`fanin summary: 2 wait for you · 14 decided for you (1 worth a look) · stuck 5 times · 9 merged` and one link,
`<ui_url>/#report?date=<date>` (the Report of that day; there is no Digest view). It carries no task text, so nothing private leaves the host that a question note would
not already carry. A window without any event sends no note unless `digest.when_empty` is set; a failed send is
`notify_failed` and the digest stays readable in the UI and the CLI (AU-18 to AU-20). The timer is a store row, so a
restart neither loses nor repeats a digest; `digest_sent` records the window.

`fanin digest [--date D] [--json]` prints the same sections as text. `GET /api/v1/digest?date=` serves them; without
a date it serves the window that is open now ("since the last digest").

## Settings

### Config

```yaml
digest:
  at: "07:00"
  when_empty: false
```

- The policy and the limits have no config key: they live in the store ([Owner settings](#owner-settings)).
- `auto_answer` is a [moved key](#the-moved-key-auto_answer). `auto_answer_grace` stays a config key.
- `digest` applies from the next digest.

### Owner settings

The owner changes the policy and the limits without editing a file. An owner setting is a store row
(`owner_settings`: scope `global` or a project, key, value, set at, [store](store.md#tables)). The store is the only
home of the policy and the limits: no config key takes part, the global setting is never deleted and nothing resets to
a config value (owner decision of 2026-12-22).

A project's value is, key by key:

1. its own row,
2. else the global row,
3. else the built-in value: policy `autopilot`, `answers_per_task` 4, `resumes_per_task` 2, `new_tasks_per_run` 10,
   `merges_per_run` 30.

A limit is an integer of at least 1: there is no "unlimited". An unreadable setting (a row the store cannot read, a
value that does not parse) is an error that names scope and key: the read gives no values and `AutoAnswer` leaves the
question open until it reads again (fail closed, AU-25); the scheduler holds that project for the retry delay and tries
again. Scope widening (`scope_auto_widen`) does not read the settings and goes on. No project may be named `global`,
the scope of the global setting. The scheduler answers by the policy in effect. `answers_per_task` and
`resumes_per_task` are enforced; the per-run limits are recorded and shown, and not yet enforced.

| Command | Effect |
|---|---|
| `SetAutonomy(scope, policy, limits)` | stores the named keys only and logs `autonomy_set` (`<scope>: policy ask -> autopilot`) with the actor; an unknown policy, a limit below 1 or a call that names nothing is `ErrInvalidSetting` and changes nothing (the route answers 404 for a project the config does not name) |
| `ClearProjectAutonomy(project)` | deletes the project's rows, so it follows the global value again, and logs `autonomy_set`; it refuses the scope `global` |
| `SetAway(on, until)` | sets or clears `away`; logs `away_set` (not built) |

Routes: `GET /api/v1/settings` (the global value, and per project the value with `own: true|false`, whether the project
has a row of its own), `PUT /api/v1/settings/autonomy`, `PUT /api/v1/projects/{p}/autonomy` and its `DELETE`;
`PUT /api/v1/settings/away` is not built. CLI: `fanin autonomy [show|set|clear] [--project P]`; `fanin away [on|off]
[--until T]` is not built. The changes are owner commands: the owner token only, never the queue token (401, as on every
owner route, AC-4), and the worker's settings deny `Bash(fanin autonomy *)` and `Bash(fanin away *)`, as they deny `fanin answer`
(AU-24).

The UI is specified in the [concept](../mockups/autopilot/concept.md#the-views) and placed by the [target](ui.md#target-inbox-work-report-ask-approved-2026-12-22-not-built): the
Settings view is `#system/settings`, reached through the gear and System; the Away switch is its first card and the
header shows the pill "Away"; the policy is one sentence on the project page ("fanin asks you before every merge",
"fanin merges when everything is green") instead of a lane chip; the class or the limit of a waiting item is the
Inbox line "Why it is yours" instead of a reason chip, and a limit that was hit is an Inbox item; the digest is the
block "What happened without you" of `#report`; fanin's decisions are entries of `#report/log`.

### The moved key `auto_answer`

fanin does not read `auto_answer` as a setting: any value loads. It is taken over once per installation (AU-22). At a
start, after the store is open and before the scheduler starts, one transaction writes each written entry as the
project's policy (`false` is `ask`, `true` is `autopilot`), a `false` under `defaults` as the global `ask`, one
`autonomy_set` per row written and the mark `auto_answer_taken_over` (scope `global`). A stored policy stays, and
`true` writes nothing over a global `ask`: the owner's own setting wins. A stored setting that does not parse stops
no start: only the policy rows are read, and `true` writes nothing over an unreadable global policy. The take-over is
all or nothing: one value that is neither `true` nor `false` writes no row and no mark, records
`auto_answer_rejected` with an error line, and the start goes on; the next start tries again. A reload takes nothing
over.

One thing outlives the take-over: a project whose entry is not `true` and that has no stored policy of its own is
treated as `ask`. So neither a refused take-over nor a project added or renamed later turns a written `false` into
answers. `fanin autonomy` shows the stored settings, not that fallback.

`config validate`, `doctor`, the start and a reload say the entry has no effect and can be deleted only once the mark
is stored and the value is `true` or the project has a stored policy. Else they say it still counts and must be kept;
`validate` and `doctor` read the store for this, and a store that does not read, as before the first start, counts.

## Stats

Three measures of the [stats API](stats.md#stats-api-metrics-m07) say how the class table works, so it can be tuned
from numbers (AU-40). They are read from the event log at query time, so a pruned event counts no longer.

| Measure | Value | Break down by |
|---|---|---|
| `auto_answers` | `auto_answered` events of the window | `project`, `class` |
| `auto_refusals` | `auto_refused` events of the window | `project`, `class`, `limit` |
| `owner_wait` | mean seconds a real question waited, per question answered in the window by someone other than fanin | `project`, `class` |

`auto_answers` counts neither `auto_resumed`, which answers no question, nor fanind's own scope widening, which its
scope rules decide. For the same reason `auto_refusals` leaves out a widening rule's refusal (SC-46). `owner_wait` is
the wait of the question answered, paired by the `question` attr; an answer without one closes the oldest open question
of its real/artefact kind. The class is the [class table](#classes)'s: fanind classifies a question when it is asked
and stamps `class` on `question_asked`; `question_answered` repeats it. Class and limit come from those typed attrs,
never from a detail. An event without them counts under `other`; a refusal that carries a class and no limit is `none`
under `by=limit`.

## Decisions (self)

- `AutoAnswer` learns the policy `ask` from the stored settings it reads anyway, not from a value the scheduler passes:
  [routine](#routine-fanin-decides-by-the-recommendation-and-records-it).
- The scheduler offering every routine class does not change what a stuck question recommends, so a lone task whose
  question recommends `cancel` still waits for the owner: [classes](#classes).
- An auto answer to a stuck question records the task's latest run, which the `undecided` handover matches on:
  [per task](#per-task).
- fanin's blocker answer queues a fresh run instead of gating the kept run as the owner's answer does:
  [blocker and parked answers](#blocker-and-parked-answers).
- That run does not count against `resumes_per_task`: [blocker and parked answers](#blocker-and-parked-answers).

## Requirements

Each becomes a scenario with a deterministic test (manual clock, real SQLite, no sleeps). "Never" rows are the
failure paths: each asserts the refusal next to a positive signal (`auto_refused`, the open question).

| ID | Requirement |
|---|---|
| AU-6 | `fanin_ask` accepts `guard` and `rework`; `fanin_decide` text and prompt no longer list costly rework; golden files |
| AU-11 | `new_tasks_per_run` hit: no task is created, one `limit` question lists what waits, a second trigger opens no second question |
| AU-12 | `merges_per_run` hit: the green PR stays `gating` with reason `merge limit`, nothing merges, one `limit` question |
| AU-13 | `continue` queues the waiting tasks or merges the waiting PRs and starts a new unattended run; `pause project` pauses |
| AU-14 | fanin never answers a `limit` question; an owner event in the project resets both counts |
| AU-15 | Away: no note is sent, each is still an event; the digest note is sent |
| AU-16 | The same event sequence with away on and off gives the same answers, refusals, merges and decisions |
| AU-17 | `digest.Build` is pure: the same input gives the same sections; note, CLI and API agree |
| AU-18 | The digest note has the four counts and exactly one link; no task text |
| AU-19 | An empty window sends nothing unless `when_empty`; away ending sends one digest over the away period |
| AU-20 | A failed digest send is `notify_failed`; a restart neither repeats nor skips a digest |
| AU-30 | `pane`: one `nudge-decide` per run; a second dialog of the run waits; a dialog without a free-text option waits; fanin never presses an option |
| AU-34 | Settings view (`#system/settings`): effective policy and source per project, change through the one confirmation, reset; read error shows no value |
| AU-35 | The project page and the task page name the policy in one sentence; an Inbox item says why it is yours from its class or the limit that was hit |
| AU-36 | Report, "What happened without you": the four numbers from the API answer; each links to its list; empty and error states |
| AU-37 | `#report/log`: fanin's decisions carry "fanin" and their class, and the filter "fanin" lists them |
| AU-38 | Away switch in Settings; while away the header shows the pill "Away" on every view |
| AU-39 | `fanin overview` and `fanin why <task>` name the class and the limit of a waiting item |
