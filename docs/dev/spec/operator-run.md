# Operator run spec

Status: spec of record, not implemented; the owner approved the concept and the mockup on 2026-12-21. Its
requirements are OR-1 to OR-46 below; each moves into [`scenarios.md`](../scenarios.md) (area `OR`) with the PR that
implements it, together with its test. Concept, views, failure modes and decisions:
[concept](../mockups/operator-run/concept.md); mockup: [`index.html`](../mockups/operator-run/index.html). Builds on
[autopilot](autopilot.md) (classes, limits, digest, settings),
[ADR-0018](../adr/0018-automatic-owner-answers-and-workers-never-ask.md), the [owner channel](owner.md), the [MCP
tiers](owner-mcp.md), [sched-reconcile](sched-reconcile.md#driver-invariant-wd-30-wd-31),
[sched-timers](sched-timers.md), [learn](learn.md), [stats](stats.md) and [daemon](daemon.md).

An operator run is one short headless model run that fanind starts when a measured trigger says it is stuck and its
own rules did not heal it. The run acts only through a closed tool tier, is bounded per run and per 24 hours, and
ends with a report and a fix task. The measure `operator_runs` per week has the target 0.

## Terms

- **Trigger**: a rule over store rows with a threshold. **Episode**: one firing of a trigger for one subject, keyed
  `(kind, project, subject, opening event seq)`.
- **Step**: one tool call of the run that changes the store. **Proposal**: an owner command the run names and does
  not run.
- **Fix project**: the project that holds fanind's own source (`operator.fix_project`); fix tasks are queued there.
- **Actor** `operator` (`model.ActorOperator`): distinct from `owner` and `fanind`. An operator event never
  ends an unattended run ([autopilot](autopilot.md#terms)).

## Triggers

`operator.Evaluate(view) []Trigger` is a pure function of the open tasks, runs, questions, holds, the base state per
project and the events of the last 24 hours. It runs after the reconcile pass (every `ReconcileEvery`) and never
on unread events. No model call, no text of a worker or a PR is an input (OR-1).

| Kind | Rule | Subject | Threshold (`operator.triggers`) |
|---|---|---|---|
| `unhealed` | an `undriven` episode open (WD-30) after the code repair of slice 1 ran or was refused; or a `reconcile_loop` (WD-16); or a deadlock `stalled` question raised by `checkLiveness` (WD-14); or a `fix_blocked` (WD-27) | the task, or the project for a deadlock | `unhealed_after`: 10m |
| `idle` | a project that is not paused or held has a ready task, a free slot, no run that is starting or working and no `task_state` change, and no open owner question of a class other than `project` | the project | `idle_after`: 20m |
| `repeat` | `owner_intervened` or `operator_intervened` events of one kind key in one project within 24 h reach the count | project and kind | `repeat_count`: 3 |
| `limit` | an `auto_refused` with `limit` of `answers_per_task`, `resumes_per_task`, a class limit or `same_cause` | the task | none (after `auto_answer_grace`) |
| `red_main` | the project's base branch is red and no unfinished task is the fix task of an active ci hold or of the red's suspect key | the project | `red_main_after`: 15m |

- An episode opens with `operator_triggered` (attrs `kind`, `subject`, the measured values, `mode`). One
  episode starts at most one run; a second evaluation of the same episode appends nothing (OR-2).
- A project `limit` question (`new_tasks_per_run`, `merges_per_run`) is no trigger (OR-3).
- A project under policy `ask`, a paused project and a task with a high-impact label open no episode (OR-4).
- A failed store read fails the evaluation: nothing is triggered and the step is retried; an unreadable answer is
  never "no trigger" silently, it is logged and counted (`fanin_operator_eval_errors_total`) (OR-5).
- With mode `off` episodes are still recorded (shadow), and nothing starts (OR-6).

## The run

- **Queue.** At most one run is live in the daemon. Waiting episodes start oldest first. An episode whose rule is
  false when its turn comes is `skipped` (`operator_run_ended`, `outcome=skipped`) (OR-7).
- **Process.** `operator.Runner` starts a headless model process through `runtime.Runner` on the control host, in
  an empty directory under the state directory, with the model `operator.model` (default `opus`), every
  built-in tool disabled and one MCP server: `fanin mcp --tier operator`. Its environment holds the run token and
  the daemon URL and nothing else of fanind's environment. It takes no worker slot and holds an activity lease, so
  the self-deploy drain waits for it (OR-8).
- **Token.** fanind mints a random token per run, stores its hash on the run row and accepts it only on
  `/api/v1/operator/*`, only while the run is `running`. The owner, confirm and queue tokens are refused on those
  routes; the run token is refused on every other route (OR-9).
- **Prompt.** A fixed template (`internal/operator/prompt.md`, golden file) plus the trigger as data: kind, rule,
  measured values, subject ids. Text that came from a worker, a PR or a verdict is not in the prompt; the run reads
  it through the read tools, where it is fenced, capped and passed through the forge redaction (OR-10).
- **Record.** Table `operator_runs`: id, episode key, kind, project, subject, mode, model, state, started, ended,
  tokens in and out, steps, cause key, report, fix task, outcome, re-check time. Events: `operator_run_started`,
  `operator_intervened`, `operator_refused`, `operator_proposed`, `operator_run_ended`. Budget counts are read
  from the events, so a restart keeps them (OR-11).
- **Restart.** A `running` row without a live process at start is `failed` with reason `restart`; a run is never
  started twice (OR-12).

## Capability tier

`internal/operatormcp` is a sibling of `apimcp`, `queuemcp` and `ownermcp`. Its client interface
(`operatormcp.Client`) lists only the calls below, so another call does not compile; it imports nothing of
`ownermcp`. `testdata/tools.golden.json` pins the tools and schemas; unknown arguments are -32602 (OR-13).

The daemon is the boundary: every `/api/v1/operator/*` route runs `operator.Allowed(step, run, task, project)`, a
pure table, before the owner service is called, and the owner service's `Operator*` methods run the existing
command with the actor `operator` (OR-14).

| Tool | Runs | Refused (`ErrOperatorRefused`, with the rule) when |
|---|---|---|
| `fanin_status`, `fanin_why`, `fanin_events`, `fanin_task`, `fanin_stats` | the read routes, capped (`operator.ReadCap` per answer) | never; no worker transcript, no file, no config value of a `*_env` key is served |
| `fanin_op_answer(question, option)` | the option's command | the class is owner-only or `limit`; the option is not the recommended one; its command is not `resume`, `retry gate`, `Keep waiting`, `Widen allowed_paths` or `Fix it in this PR`; the autopilot table answers this class itself |
| `fanin_op_resume(task, because)` | `ResumeTask` with the generated handover | state not `paused`, `needs_owner` or `failed`; held by the owner; `resumes_per_task`, `answers_per_task` or `same_cause` reached |
| `fanin_op_retry_gate(task, because)` | `gate_retried` | latest run has no `done_pr`; the limits |
| `fanin_op_repair(task)` | the repair the `undriven` event named | no open episode; `owner.ErrHasDriver` |
| `fanin_op_widen(task, paths, because)` | `WidenScope` | a path fails the SC-4 rule (guard path, workflow directory, glob); the SC-4 caps |
| `fanin_op_expedite(task, because)` | `ExpediteMatched` or `SetPriority(high)` | the task has no fix cause (not in the fix lane, no `fix-for`, not a hold's fix task, not an operator fix task) |
| `fanin_op_fix_task(title, text, cause, for_task)` | a task in the fix project with the project's default `allowed_paths`, the label `operator-fix` and the cause key | no fix project; a second open fix of the cause (answers the open one, CH-39); the run's third; `new_tasks_per_run` reached |
| `fanin_op_hold_fix(project, title, text)` | the fix task and `AddCIHold` in one transaction | the base is not red; a fix task exists |
| `fanin_op_propose(command, target, why)` | stores a proposal; nothing else | the command is not `cancel` (with replacement), `release`, `lift hold`, `mark done`, `pause project` or `resume project`; the real command's request check refuses; the run's fourth |
| `fanin_op_report(cause, summary, fix_task)` | ends the run | `fix_task` is not an unfinished task of the fix project with that cause; a second report |

- Every step that changes the store appends `operator_intervened` in the command's transaction (attrs `kind`,
  `run`, `trigger`, the task). The kinds are constants beside the owner's (`model.InterventionOperatorResume` and
  so on) and map one to one onto the owner kinds, so `repeat` counts both (OR-15).
- A step that starts a run or answers a stop also appends the autopilot's count event, so `answers_per_task`,
  `resumes_per_task`, the class limits and `same_cause` see it (OR-16).
- A refused step appends `operator_refused` (attrs `tool`, `rule`); it changes nothing else and the tool answers
  the rule as an error (OR-17).
- In mode `propose` every tool but the reads, `fanin_op_fix_task`, `fanin_op_propose` and `fanin_op_report`
  runs the same check and then stores a proposal of that step instead of running it (OR-18).
- `because` is cut to 200 characters, `summary` to 2000; both are stored and shown as data and never reach a
  prompt of a worker, a reviewer or a later operator run (OR-19).

### Never

No tool, no operator route and no row of `operator.Allowed` exists for: go, cancel, release, mark done, lifting a
hold, a merge, a deploy, any deletion, a guard, CI or branch-protection change, a permission, a secret, an
approval of a mockup, concept, plan or milestone, an answer to an owner-only or `limit` question, a project
pause or resume, a settings, policy, away or budget change, stopping a worker, typing into a worker's pane.

- `TestOROwnerRoutesAreClassified` walks the API's route table: every route is `read`, `operator` or `never`
  in one list, a route missing from it fails the test, and each `never` route answers 403 for a valid run token
  next to a route that answers 200 (OR-20).
- The paths `internal/operator/**`, `internal/operatormcp/**` and the operator routes are added to the fix
  project's `quality.guard_paths` by its config; a fix task's scope cannot contain them, and a PR that touches
  them waits for the owner's go (OR-21).
- The self-deploy trigger starts no deploy while the fix project has an active ci hold (a red main) (OR-22).

## Budgets

| Key (`operator.limits`) | Default | Ceiling (constant) | At the limit |
|---|---|---|---|
| `runs_per_day` | 6 | 24 | one `limit` question (`operator_runs`) for the daemon, options `continue` (recommended) and `keep the operator off`; until answered no run starts and each trigger keeps its own owner item |
| `minutes_per_run` | 10 | 30 | the process is stopped through the runner; the run ends `handed_over`, reason `time` |
| `tokens_per_run` | 300000 | 1000000 | the same, reason `tokens`; counted from the run's usage stream, input and output |
| `steps_per_run` | 6 | 12 | the next step is refused (`rule=steps`); reads and the report still work |

- "Per day" is the 24 hours before now, counted from `operator_run_started` events (OR-23).
- Every key is an integer of at least 1 and at most its ceiling; anything else is a config error naming key, value
  and fix, or `ErrInvalidSetting` for an owner setting (OR-24).
- A run that hit a cap is not started again and no other run is started for its episode (OR-25).
- fanin never answers the `operator_runs` question; `continue` is an owner event and restarts the count at 0
  (OR-26).
- **Circuit breaker.** When `operator_intervened` events of one kind reach `repeat_count` within 24 h, that kind
  is refused (`rule=breaker`) until the fix task of the newest of them merges, the `repeat` episode starts no run
  and opens one owner question naming the fix task, and the fix task is expedited by code (OR-27).

## Ending and outcome

- The run ends by its report, a cap, a stop (`fanin operator stop <run>`, an owner command) or its process's end.
  `operator_run_ended` carries the state, the reason, tokens, steps and the fix task (OR-28).
- **Fix task guarantee.** When a run ends without a valid `fix_task`, fanind creates one in the same transaction
  from `internal/operator/task_nofix.md` with the trigger's rule and values. Without a fix project the finding is
  stored as a draft on the run row and the run is marked `no_fix_project` (OR-29).
- **Re-check.** `operator.recheck_after` (10m) after the end, `Evaluate` decides: rule false is `cleared`, rule
  true is `handed_over`. The report's own verdict is never read for this (OR-30).
- **Relapse.** An episode of the same kind and subject within 24 h of a `cleared` run marks that run `relapsed`,
  starts no run and opens the owner item (OR-31).
- **One owner item.** `handed_over`, `failed` and `relapsed` end in exactly one open question: the open question
  of the trigger's subject gains the run (`operator_run` on the question, the report as its `why`), else one
  question of the new kind `model.QuestionOperator` (class `other`, so owner-only) opens. A second ending of the
  same episode opens none (OR-32).
- **Held push.** While an episode waits or its run is live, the note of the trigger's own question is held, at most
  `minutes_per_run` plus the queue wait capped at `minutes_per_run`; then it goes out at high priority with the
  run's link. A cleared episode sends no note (OR-33).
- **Proposals.** A proposal is a row (run, command, target, why, state `open`, `taken`, `dismissed`, `stale`).
  `POST /api/v1/operator/proposals/{id}/take` (owner token) runs the real owner command, so go and cancel answer
  the pending confirmation of ADR-0023; a proposal whose target changed is `stale` and takes nothing (OR-34).

## Modes and settings

```yaml
operator:
  mode: propose              # off | propose | act
  model: opus
  fix_project: fanin         # optional
  recheck_after: 10m
  limits: {runs_per_day: 6, minutes_per_run: 10, tokens_per_run: 300000, steps_per_run: 6}
  triggers: {unhealed_after: 10m, idle_after: 20m, repeat_count: 3, red_main_after: 15m}
projects:
  example:
    operator: {mode: act}    # only mode may differ per project
```

- `mode` and `limits` are also owner settings (`owner_settings` rows, the order of
  [autopilot](autopilot.md#owner-settings)): `SetOperator(scope, mode, limits)`, `ResetOperator(scope)`, events
  `operator_set`. `triggers`, `model` and `fix_project` are config only (OR-35).
- Routes: `GET /api/v1/settings` gains `operator` (effective values, sources, ceilings, runs used in 24 h, the
  trigger thresholds); `PUT` and `DELETE /api/v1/settings/operator`, `PUT /api/v1/projects/{p}/operator`. CLI:
  `fanin operator [show|set|reset|runs|run <id>|stop <id>]`. All are owner commands; the queue token, a worker and
  the run token are refused (OR-36).
- An unreadable setting starts no run and is an error, never a default (OR-37).
- Reads: `GET /api/v1/operator/runs` (filters `kind`, `outcome`, `project`, a cursor) and
  `GET /api/v1/operator/runs/{id}` (the row, its trigger values, steps, refusals, proposals, the fix task with its
  state, the re-check) on the owner's read tier (OR-38).

## Digest, notes and stats

- `digest.Build` gains `operator_runs` inside the Interventions section: per run the trigger sentence, outcome,
  step count, fix task and its state. The Interventions count includes operator steps; the section's second count
  is the runs. The note reads `... · stuck 7 times (2 rescues) · ...`; with 0 runs the bracket is absent
  (OR-39).
- A `handed_over`, `failed` or `relapsed` run is an Inbox item of kind `rescue` ("fanin is stuck") with the run's reason (OR-40).
- A week whose run count is above the week before is one line at the top of the Interventions section (OR-41).
- Stats ([stats](stats.md)): `operator_runs` (count, `by=trigger|outcome|project`, lower is better, target 0),
  `operator_cleared_ratio`, `operator_tokens`, `operator_fix_lead` (run end to its fix task's merge, p50),
  `operator_repeat` (runs whose cause key had a merged fix before the run), `operator_agreement` (proposals taken
  unchanged of those answered) and `operator_shadow` (episodes that started no run, by reason). Update equals
  rebuild (OR-42).

## UI

Views and states are in the [concept](../mockups/operator-run/concept.md#what-the-owner-sees); their place and
words follow the [target](ui.md#target-inbox-work-report-ask-approved-2026-12-22-not-built): the UI says "rescue" and "fanin was stuck", never "operator run".

- Settings (`#system/settings`): the card "When fanin is stuck" (mode Off, Propose, Act; budgets with ceilings and the usage line, triggers and the never list
  read-only); a change goes through the one confirmation; a read error shows no value (OR-43).
- No run list of its own: a rescue is an entry of `#report/log` ("Everything decided", filter "fanin") and of its
  task's activity. The entry opens the run detail `#report/log/<id>`: the seven blocks of the concept in that order; a refused
  step is listed with its rule; a live run has Stop run; proposals run through the usual confirmation; loading,
  error, unknown id and empty states (OR-44).
- The number "fanin was stuck" of the Report block "What happened without you", the Inbox item with "Why it is
  yours" and its proposals ("Do it…", "None of these", "What fanin tried"), the task page's activity line, and "a
  rescue is running" on the project's Work card while a run is live (OR-45).
- No sideways scroll at 390, 360 and 320 px; light and dark; every outcome is a symbol and a word, not a colour
  alone; render fixtures hold a cleared, a handed-over, a failed and a live run (OR-46).

## Requirements

Each becomes a scenario with a deterministic test (manual clock, real SQLite, a fake runner, no sleeps). A "never"
or "nothing starts" row asserts the refusal next to a positive signal (the event, the open question).

| ID | Requirement |
|---|---|
| OR-1 | `Evaluate` is pure: the same view gives the same triggers; one table test row per trigger kind and per sub-rule of `unhealed`, each at, below and above its threshold |
| OR-2 | One `operator_triggered` per episode; a second pass and a restart append none and start no second run |
| OR-3 | A project `limit` question opens no episode |
| OR-4 | Policy `ask`, a paused project and a high-impact task open no episode; the stall still reaches the owner |
| OR-5 | A failed read in the evaluation triggers nothing, is logged and counted, and is retried |
| OR-6 | Mode `off`: the episode is recorded with `mode=off`, no process starts |
| OR-7 | One run at a time; a second episode waits and starts after the first ends; a cleared waiting episode is `skipped` |
| OR-8 | The process starts with only the operator MCP server, no built-in tool and an environment of two variables; it holds an activity lease and no worker slot |
| OR-9 | The run token works only on operator routes and only while its run is `running`; owner, confirm and queue tokens are 401 there; an ended run's token is 401 |
| OR-10 | The prompt is the template plus typed trigger values; a worker's text in the store never appears in it (golden) |
| OR-11 | Budget counts come from events: after a restart the next start sees the same counts |
| OR-12 | A restart marks a live run `failed` (`restart`) and starts none for its episode |
| OR-13 | The operator MCP lists exactly the golden tools; an unknown argument is -32602; the package does not import `ownermcp` |
| OR-14 | Every operator route calls `Allowed` first; one table test row per tool and per refusal rule of the tier table |
| OR-15 | Each changing step appends one `operator_intervened` in its transaction; a failed command appends none |
| OR-16 | Operator steps count toward `answers_per_task`, `resumes_per_task`, class limits and `same_cause`; a resume at the limit is refused with the task unchanged |
| OR-17 | A refused step appends `operator_refused` with the rule and changes nothing else |
| OR-18 | Mode `propose`: a checked step is stored as a proposal and nothing runs; a step the check refuses is refused, not proposed |
| OR-19 | `because` and `summary` are cut, stored as data and appear in no prompt (golden of the worker handover and the next operator prompt) |
| OR-20 | Every API route is classified; each `never` route is 403 for a valid run token; a new unclassified route fails the test |
| OR-21 | A fix task's scope cannot contain the operator paths; a PR that touches them is a guard PR and waits for the go |
| OR-22 | No self-deploy starts while the fix project has an active ci hold; `deploy_waiting` names it |
| OR-23 | `runs_per_day` counts the last 24 hours on the injected clock; a run 24 h and 1 s old does not count |
| OR-24 | A limit below 1 or above its ceiling is refused in config and as a setting, naming key, value and fix |
| OR-25 | A run stopped at the time, token or step cap ends `handed_over` with the reason; no further run for the episode |
| OR-26 | At `runs_per_day`: one `operator_runs` question, no run starts, a second trigger opens no second question, fanin never answers it, `continue` resets |
| OR-27 | The breaker: the third same-kind operator step in 24 h turns the kind off until its fix task merges; one owner question; the fix task is expedited |
| OR-28 | Every end appends one `operator_run_ended` with state, reason, tokens, steps and fix task |
| OR-29 | A run that ends without a fix task gets one from the template in the same transaction; without a fix project the draft is stored |
| OR-30 | The outcome is the re-check: a report that claims success with the rule still true is `handed_over` |
| OR-31 | A relapse within 24 h marks the run `relapsed`, starts no run and opens the owner item |
| OR-32 | `handed_over`, `failed` and `relapsed` leave exactly one open owner question carrying the run |
| OR-33 | The trigger's note is held while the run is live and sent after; a cleared episode sends none; the bound holds with a queue |
| OR-34 | Taking a proposal runs the real command with its checks; go and cancel become pending confirmations; a stale proposal takes nothing |
| OR-35 | The effective mode and limits follow the settings order; `triggers`, `model` and `fix_project` cannot be set as owner settings |
| OR-36 | The queue token, a worker and the run token cannot change operator settings or stop a run |
| OR-37 | An unreadable operator setting starts no run and is an error |
| OR-38 | The run read serves trigger values, steps, refusals, proposals, fix task state and re-check; an unknown id is 404 |
| OR-39 | Digest: runs inside Interventions; note, CLI and API agree; the bracket is absent at 0 runs |
| OR-40 | A handed-over, failed or relapsed run is an Inbox item with its reason |
| OR-41 | A week above the week before is called out in the digest |
| OR-42 | The seven stats measures; update equals rebuild |
| OR-43 | Settings card: values, sources, ceilings, usage; a refused change leaves the old value; a read error shows none |
| OR-44 | Log entries and run detail: the blocks in order, refusals shown, Stop run on a live run, the four states |
| OR-45 | The Report number, the Inbox item with its reason and proposals, the task activity line and the Work card line |
| OR-46 | No sideways scroll at 390, 360 and 320 px, light and dark; outcomes as symbol and word |

## Slice plan

The slices start after the autopilot chain ([concept](../mockups/autopilot/concept.md#implementation-tasks), tasks 1
to 17): they need its `StopCause`, class table, limits from events, `owner_settings`, the digest builder and the
Settings view. Each slice is one PR that starts with its spec change and moves its OR rows into
`docs/dev/scenarios/OR.md` with their tests. Sonnet takes a slice whose shape is fixed by this spec and an existing
pattern; opus takes one that is a security boundary or changes scheduler behaviour.

| # | Slice | Model | Why that model | Needs | OR |
|---|---|---|---|---|---|
| 1 | `feat(owner)`: autopilot class `undriven`: fanind runs the repair it named (WD-31) once per episode, as a `fanind` decision; the Repair button in the UI's undriven item | sonnet | one more routine row in the class table and one existing command; the pattern of autopilot task 6 | AU 6 | (AU table) |
| 2 | `feat(model)`: `ActorOperator`, the operator intervention kinds, the five event types with typed attrs, `QuestionOperator`, the `operator_runs` and proposals tables | sonnet | constants, a migration and store methods in the pattern of `confirmations` | AU 1 | 11, 15 |
| 3 | `feat(config)`: the `operator` block, schema, ceilings, examples, reload class; the operator guard paths in the fix project's example config | sonnet | schema and validation in the pattern of `autonomy` | AU 3 | 21, 24 |
| 4 | `feat(operator)`: `Evaluate`, episodes and `operator_triggered`, wired after the reconcile pass, shadow only (nothing starts); `operator_shadow` | opus | reads the liveness, driver and hold facts of the scheduler; a wrong rule is noise or a runaway, and every sub-rule needs its boundary test | 2, 3 | 1 to 6 |
| 5 | `feat(owner)`: `operator.Allowed` and the `Operator*` commands with their events, the autopilot counts, the breaker; ADR "a model run inside a closed tier" | opus | this is the security boundary: an exhaustive refusal table and the tie into the autopilot limits | 2, AU 4 | 14 to 17, 19, 27 |
| 6 | `feat(api,mcp)`: the run token, `/api/v1/operator/*`, `internal/operatormcp`, `fanin mcp --tier operator`, the route classification list (`internal/api/route_class.go`) and its test | opus | an auth tier; the deny test must cover every route and fail closed | 5 | 9, 13, 20 |
| 7 | `feat(operator)`: the runner: queue, process start, time, token and step caps, stop, restart, the fix task guarantee, the prompt template | opus | process control with caps and restart safety under the injected clock; failure paths dominate | 4, 6 | 7, 8, 10, 12, 23, 25, 28, 29 |
| 8 | `feat(operator)`: re-check, relapse, the one owner item, the held push | sonnet | rules over events and questions that this spec fixes; the pattern of `CloseStale` and the notifier check | 7, AU 11 | 30 to 33 |
| 9 | `feat(owner)`: mode `propose`, proposals and taking them, `runs_per_day` and its question | sonnet | the `limit` question pattern of autopilot task 9 and the confirmation request that exists | 7, AU 9 | 18, 26, 34 |
| 10 | `feat(owner)`: operator settings, routes, `fanin operator`, the worker deny list, the run reads | sonnet | the pattern of autopilot task 10 | 2, AU 10 | 35 to 38 |
| 11 | `feat(sched)`: self-deploy holds on a red main | sonnet | one condition and one wait reason in `selfdeploy` | none | 22 |
| 12 | `feat(digest)`: runs in the builder, the note, the Inbox item, the week line | sonnet | a pure function with golden answers | 8, AU 12 | 39 to 41 |
| 13 | `feat(ui)`: the Settings card | sonnet | extends the Settings view with components it has | 10, AU 14 | 43 |
| 14 | `feat(ui)`: the log entries and the run detail, the Report number, the Inbox item and the Work card line | opus | a new view with a live state, proposals through the confirmation, four fixtures, phone and desktop | 10, 12, AU 16 | 44 to 46 |
| 15 | `feat(stats)`: the measures and the Autonomy rows | sonnet | counts over typed events, as autopilot task 17 | 8, AU 17 | 42 |

File names other plans build on ([assistant](assistant.md#slice-plan)): slice 2 creates `internal/model/proposal.go`
(the type and its states) and `internal/store/proposal.go` (the table `proposals` and its methods) for the proposals
and `internal/model/operator_run.go` and `internal/store/operator_run.go` for the runs; slice 9 creates
`internal/owner/proposal.go` (propose and take); slice 14 creates `internal/api/web/operator.js` (the log
entries and the run detail; *target D38:* no run list, [ui](ui.md#report)). Slices 10 and 13 extend the autopilot's settings files, whose names are pinned under the
[autopilot's task table](../mockups/autopilot/concept.md#implementation-tasks).

Slices 1 to 4 and 11 change nothing the owner did not have: 4 only records. The first model run is possible after
7, in mode `propose` after 9. Slices 10 to 15 can run beside 8 and 9.

The blockers of "everything through the UI" are a chain of their own
([concept](../mockups/operator-run/concept.md#what-else-blocks-everything-through-the-ui)); none needs a slice
above, and U1 is worth doing first:

| # | Task | Model | Why that model |
|---|---|---|---|
| U1 | `feat(api,ui)`: a passkey as the confirm credential (registration unlocked by the confirm token, user verification per approval), with its ADR | opus | an authentication change with a new ceremony; must keep ADR-0023's property and fail closed |
| U2 | `feat(ui)`: deploy state on the project page, `deploy_failed` as an Inbox item, "Retry deploy" | sonnet | reads events that exist; one owner command |
| U3 | `feat(ui)`: hold add, lift and re-point; release with a chosen wait; replace a task; fix-for and allow in New task | sonnet | routes and client calls exist; one component per command |
| U4 | `feat(ui)`: "Pause all projects" | sonnet | a loop over a command that exists, one confirmation |
| U5 | `feat(ui)`: the read-only Health card | sonnet | one read route, rows of text |
