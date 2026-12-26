# Operator run: fanind calls a short, bounded model run when its own rules run out

Placed by the [target of the whole web UI](../ui-target/concept.md) (approved 2026-12-22): a rescue is an entry of `#report/log` with its detail page `#report/log/<id>`, a run that handed over is an Inbox item, and its settings are the card "When fanin is stuck" of `#system/settings`; the UI says "rescue". Where this text names another place, tab, menu or word, the target wins.

Status: approved by the owner 2026-12-21 (concept, mockup and the [decisions](#decisions-self) below); nothing built.
Spec: [operator-run](../../spec/operator-run.md) (triggers, capability tier, budgets, OR-1 to OR-46, slices).
Mockup: [`index.html`](index.html) (one self-contained file, no external requests; desktop and phone, light and dark);
real renders in [`shots/`](shots/).
Builds on the [autopilot](../autopilot/concept.md) ([spec](../../spec/autopilot.md)),
[ADR-0018](../../adr/0018-automatic-owner-answers-and-workers-never-ask.md),
[ADR-0023](../../adr/0023-two-step-confirmation-with-a-separate-credential.md), the
[owner channel](../../spec/owner.md), the [owner MCP tiers](../../spec/owner-mcp.md), the
[driver invariant](../../spec/sched-reconcile.md#driver-invariant-wd-30-wd-31), [learn](../../spec/learn.md),
[stats](../../spec/stats.md) and the [self-deploy trigger](../../spec/daemon.md).

## Why

fanind stalls in ways its rules do not cover yet, and today a human orchestrator session sits beside it and unsticks
it. Measured over 10 days, about 120 manual interventions:

| What the orchestrator did | Count | Who should do it |
|---|---|---|
| re-trigger a gate, resume a task | 60 | code: autopilot classes `transient`, `gate`, `worker`, `budget`, `own_red` |
| unstick a lane or the scheduler (a fix-lane deadlock, a paused task holding a lane) | 34 | code, once fixed (waits-for cycle detector with one atomic lane slot; a paused task frees its lane). Until a fix lands: the operator run |
| answer a routine question | 29 | code: autopilot's class table. The rest of class `other`: the operator run |
| widen a task's scope | 20 | code: the SC-4 rule (`scope`) |
| expedite a fix of fanind | 19 | the operator run, for fix tasks only |
| wait out a forge rate limit | 15 | code: the call limiter and the gate's wait (ADR-0026) |
| clean up branches, replace tasks | 15 | code: the reaper. A replacement is a cancel: the owner, from a proposal |
| deploy fanind after a merge | each merge | code: the self-deploy trigger |
| write a fix task for each intervention | each one | the operator run: it is its required output |
| performance and bottleneck reports | weekly | Stats (the bottleneck sentence). Not an operator job |

So most of it is code that exists or is specified. What is left is the stall **nobody wrote a rule for yet**. That
needs judgement once, and a fix task so it needs none the second time. The owner wants no permanently running
orchestrator session and wants to work through the web UI only.

## The idea in one paragraph

**Code first, a model second, the owner last.** When a *measured* condition says fanind is stuck and its own rules
did not heal it, fanind starts one short headless model run: the **operator run**. The run sees fanind through a
closed set of tools that exists in code (read status, a few safe owner commands, write a fix task) and nothing
else: no shell, no repository, no token. It diagnoses, takes at most a handful of steps, and must end with a report
and a **fix task** that makes fanind handle this case in code. fanind, not the model, then checks whether the
trigger is gone. Every step is an intervention in the digest; every run is a number in Stats. The number that
matters is **operator runs per week, and it should go to 0**: a run is a gap in fanind, never a feature.

## How it relates to the autopilot

The autopilot stays what it is: a table in code, no model. The operator run does not widen the table, it sits behind
it.

| | Autopilot | Operator run |
|---|---|---|
| Decides by | a class table in code, the question's recommendation | a model, inside a tool tier in code |
| Acts on | one stop of one task that a row names | a stall no row names, across tasks of a project |
| Starts | on every routine stop, after the grace | only on one of five measured triggers |
| Bound | limits per task and per unattended run | one run per trigger, caps per run, runs per 24 h |
| Owner-only classes | never | never: the same list, checked first, in the same code |
| Leaves behind | a decision row | interventions, a report and a fix task |
| Good value of its count | any | 0 |

Rules that tie them together:

- **A stop a row names is the autopilot's.** The operator run is never offered a question the table answers.
- **The operator's steps count toward the autopilot's limits.** A task that was resumed 2 times is not resumed a third
  time by the operator either. At a task limit the run may diagnose, write the fix task, expedite it and attach its
  finding to the owner's question, so the owner answers with one tap and knows why.
- **The limit questions stay the owner's.** No operator run answers `limit`, `stalled` or any owner-only
  question. A question that closes during a run closes because fanind saw its cause go away, not because the run
  answered it.
- **Policy `ask` means no operator run** for that project.
- **What the operator does twice becomes a row.** Its fix task is how a case moves from the right column to the left.
  The first such row is known already: an `undriven` task whose repair fanind itself named (WD-31) is repaired by
  code once (slice 1); only a repair that did not heal reaches the operator.

ADR-0018 dropped "let the model decide what to ask" because a boundary in a prompt can be talked across. That holds
here: the operator's boundary is the tool tier, enforced by the daemon per call, and the prompt carries no
permission. The model chooses *which* allowed step, never *whether* a step is allowed.

## Triggers: only what is measured

A run never starts because a model, a worker or a text says so. `operator.Evaluate` is a pure function over store
rows; each trigger is a rule with a number, and the run detail shows the rule and the values that fired it.

| Key | Fires when | Default |
|---|---|---|
| `unhealed` | an invariant is broken and fanind's own repair did not heal it: an `undriven` episode still open after the code repair, a `reconcile_loop`, a deadlock found by the liveness check, or a `fix_blocked` lane task | 10 min after the flag |
| `idle` | a project has ready tasks, free slots and no working run for N minutes, and no open owner question explains it | N = 20 min |
| `repeat` | the same intervention kind was needed 3 times in 24 h in one project (the owner's `owner_intervened` or fanind's own) | 3 in 24 h |
| `limit` | the autopilot hit a per-task limit (`answers_per_task`, `resumes_per_task`, a class limit, `same_cause`) | at once, after the grace |
| `red_main` | the base branch is red and no open fix task is tied to it (no ci hold with a fix task) | 15 min red |

Each trigger has an **episode**: kind, project, subject (task, cause or hold) and the event that opened it. One
episode gets at most one run, ever. A trigger that clears while its run waits is dropped and recorded. Thresholds
live in the config file and are shown read-only in Settings; the owner tunes them from the shadow numbers (see
Rollout), not by feel.

## What the run may do: a closed tier in code

The run is a headless model process started through `runtime.Runner` on the control host, outside the worker
slots, with one MCP server (`fanin mcp --tier operator`) and every built-in tool switched off. The tier is closed
three times: the package's client interface lists only these calls (another call does not compile), the daemon
checks each call against `operator.Allowed` with a token that is minted for this run and dies with it, and a test
walks every owner route and fails for one that is not classified.

| Step | Tool | The check in code |
|---|---|---|
| read status, why, events, a task with its runs and questions, stats | `fanin_status`, `fanin_why`, `fanin_events`, `fanin_task`, `fanin_stats` | read-only, capped in size, forge redaction applied |
| a routine answer | `fanin_op_answer` | the question's class is not owner-only; the option is the recommended one; its command is in this table |
| resume a task | `fanin_op_resume` | paused, `needs_owner` or failed; not held by the owner; the autopilot's limits |
| retry a gate | `fanin_op_retry_gate` | latest run reported `done_pr`; the limits |
| run the repair fanind named | `fanin_op_repair` | an open `undriven` episode; exactly the named repair (WD-31) |
| widen a scope | `fanin_op_widen` | the SC-4 rule: exact files, no guard path, no workflow directory, no glob |
| expedite or raise a task | `fanin_op_expedite` | only a task with a fix cause (fix lane, `--fix-for`, a ci hold's fix task); never the order of feature work |
| write a fix task | `fanin_op_fix_task` | the fix project only; the project's default scope; one fix per cause (CH-39); counts toward `new_tasks_per_run` |
| hold a red main with its fix | `fanin_op_hold_fix` | the base is red and has no fix task; adds the ci hold and the fix task in one transaction. Never lifts |
| propose an owner command | `fanin_op_propose` | a closed list: cancel (with replacement), release, lift hold, mark done, pause or resume a project. Nothing runs |
| end with the report | `fanin_op_report` | cause key, what it found, the fix task. Required |

Each step that changes something appends one `operator_intervened` event in the command's transaction (kind, run,
trigger, task), and the report ties the run's fix task to every one of them. A refused step is an event too
(`operator_refused`, with the rule) and shows in the run's timeline; a refusal is not hidden and not retried.

**Never, whatever the prompt, the evidence or the report says:** go; cancel; release; mark done; lift a hold; merge;
deploy (the self-deploy trigger is the only deployer and holds on a red main); delete anything (a branch, a
worktree, a task, an event, data); loosen a guard, CI, branch protection or a permission; touch a secret or read an
environment; approve a mockup, a concept, a plan or a milestone; answer an owner-only or `limit` question; start or
resume a project; change settings, policy, away or its own budgets; act on a task labelled high-impact or in a
paused project; write free text into a worker's pane. None of these has a tool, a route for the operator token or a
row in `operator.Allowed`; "never" is the absence of code, not a sentence in a prompt.

Free text the model writes goes to exactly three places: the fix task's text (a normal task: worker, gate, review),
the `because` of a step (200 characters, shown as data) and the report (shown as data, never executed, never put
into another prompt).

## Budgets

| Budget | Key (`operator.limits`) | Default | Hard ceiling in code |
|---|---|---|---|
| runs per trigger episode | none | 1 | 1 |
| runs in any 24 h, whole daemon | `runs_per_day` | 6 | 24 |
| wall time per run | `minutes_per_run` | 10 | 30 |
| tokens per run (input and output) | `tokens_per_run` | 300 000 | 1 000 000 |
| steps that change something per run | `steps_per_run` | 6 | 12 |
| fix tasks per run | none | 2 | 2 |
| runs at once | none | 1 | 1 |

- **A hit limit becomes one owner question, never a retry.** A run that reaches its time, token or step cap is
  stopped and ends `handed_over`: its steps so far stand, the owner gets the trigger with what the run found. At
  `runs_per_day` fanind opens one `limit` question (`fanin started 6 operator runs in 24 hours. Continue?`,
  options `continue` and `keep the operator off`); until it is answered a trigger goes to the owner as it does
  today. fanin never answers it.
- **24 hours, rolling**, not a calendar day: a day boundary would reset a runaway at midnight with nobody looking
  (the autopilot's variant 4).
- **The circuit breaker.** When the operator itself needed the same intervention kind 3 times in 24 h, that kind is
  off until its fix task merges; the `repeat` trigger then asks the owner instead of starting a run, and expedites
  the fix task.
- **No budget can be "unlimited"**, and the ceilings are constants: a setting above one is refused.
- A run is never restarted: after a daemon restart a run without its process is `failed` (`restart`) and its
  trigger goes to the owner. The self-deploy drain waits for a live run (it is an activity), at most the time cap.

## What a run ends as

| State | Meaning | Decided by |
|---|---|---|
| `cleared` | the trigger's rule is false at the re-check, 10 min after the report | fanind, from store rows |
| `handed_over` | the trigger still stands, a cap was hit, or the run proposed an owner command | fanind |
| `failed` | the process crashed, was stopped, timed out without a report, or the daemon restarted | fanind |
| `skipped` | the trigger cleared before the run started | fanind |
| `relapsed` | a cleared trigger fired again for the same subject within 24 h | fanind; it gets no second run |

Every state but `cleared` and `skipped` ends in **one** owner item: the question the trigger already has (a
`stalled`, a limit refusal) gains the run's report, or one `operator` question opens. The push for it is held
while the run is live (at most the time cap), so a stall the run clears never wakes the owner; it is in the digest.

**Every run leaves a fix task.** The report names one it wrote or an open one of the same cause. A run that ends
without (a crash, a cap) gets one from fanind itself, from a fixed template with the trigger's rule and values:
"operator run 14 for `unhealed` left no fix task; find why fanind needed it". Without a configured fix project
(a daemon that does not develop fanin) the finding is kept as a draft issue the owner can copy; nothing is sent
anywhere.

## Modes

| Mode | What a run does |
|---|---|
| `off` | no run; triggers are still measured and counted ("would have started"), every stall goes to the owner |
| `propose` (default) | reads, reports, writes the fix task; every other step becomes a proposal the owner taps |
| `act` | takes the steps of the tier itself |

`propose` is the default because trust in an operator is earned with numbers: Stats shows how many proposals the
owner took unchanged (`operator_agreement`). The switch to `act` is one confirmation in Settings, global with a
per-project override, as the policy is.

## What the owner sees

All views follow the UI rules: tokens and type scale of `style.css`, 44 px targets on touch, no sideways scroll at
390 px, no state by colour alone, relative times with the absolute time as title, one confirmation for a command.

### Digest

No fifth counter: a run is a kind of intervention and the counters stay four. The **Interventions** counter gains a
second line in the warn tone, "2 operator runs", and the section starts with the group **Operator runs**: one row
per run with the trigger in words ("fanin · nothing started for 24 min with 3 ready tasks"), the outcome pill
(✓ cleared, ! handed to you, ✕ failed, ↺ relapsed), the steps as a count, the fix task with its state, and "Open
run". The note gains the count only when it is not 0:
`fanin digest: 2 need you · 14 decided (1 important) · 7 interventions (2 operator runs) · 9 merged`.

A run that handed over is also in **Needs you**, with the reason chip "operator: handed over" and the run's finding
as the "why" line, so the owner reads the diagnosis before the options.

### Run detail (`#operator/<id>`)

One page, top to bottom in the order the owner asks:

1. **Head**: "Operator run 14", the outcome pill, project, started, duration; two meters, time and tokens against
   their caps, each with the numbers as text. While it runs: a live line and **Stop run** (an owner command, one
   confirmation).
2. **Why it started**: the trigger's rule and the measured values, as a sentence and a small table. No model text.
3. **What it found**: the report: cause in one sentence, then the evidence it cites as links to tasks and events.
   Marked "written by the operator run".
4. **What it did**: the timeline of steps: time, the step in words, the task, the `because`, and the result. A
   refused step is in the list with the rule that refused it. In `propose` mode each step is a proposal with
   **Do it**.
5. **Left for you**: proposals of owner commands, each with its sentence and a button that runs the normal owner
   command through the normal confirmation (go and cancel still need the approval of ADR-0023).
6. **Fix task**: id, title, state, "until this merges fanin can need an operator run for the same cause again".
7. **After the run**: fanind's re-check: "Checked 14:32: the project is moving again" or "The trigger still stands".

States: loading skeleton; a read error with Retry; an unknown id.

### Run list (`#operator`)

Reached from Settings, Stats and the digest. A headline "Operator runs this week: 5 · target 0" with the last eight
weeks as bars (with the numbers), filters by trigger and outcome, then the rows of the digest group. Empty: "No
operator run. fanin handled everything with its own rules."

### Settings (a card in `#settings`, after Limits)

- **Mode**: three radio cards, Off, Propose, Act, each with one line of what it means.
- **Budgets**: four number fields with their unit, a sentence each and the ceiling ("at most 24"); no field takes 0,
  blank or more than its ceiling. A usage line: "2 of 6 runs used in the last 24 hours".
- **What starts a run**: the five triggers with their current thresholds, read-only, "set in the config file".
- **What an operator run can never do**: the never list, read-only, collapsed.
- A read error shows no value and "Could not read the settings. No operator run starts until fanin can."

### Elsewhere

- **Task page, activity**: "operator run 14: resume (because: the run ended without a result after the lane was
  freed)" with a link to the run.
- **Lane head**: while a run is live for the project, a chip "⟳ operator run" that opens it.
- **Stats, Autonomy**: `operator_runs` per week with the target line at 0, by trigger, by outcome; the share that
  cleared; tokens spent; the time from a run to its merged fix; runs whose cause already had a merged fix
  (`operator_repeat`: the fix did not work); in `propose` mode the agreement.

### How the mockup was checked

Real renders from the pinned Playwright image (`mcr.microsoft.com/playwright:v1.65.1-noble`, the version
`scripts/render/package.json` pins), no network: every view and the two states (no runs, read error) at 1280, 390,
360 and 320 px, light and dark. Measured on each: 0 px horizontal scroll, no element past the right edge, no
control under 44 px on the phone widths, no page error; taking a proposal and a budget above its ceiling were
driven once per device. The shots in [`shots/`](shots/) are full-page, so the phone tab bar is drawn at the end of
the page instead of over it.

## Failure modes and how each is contained

**An LLM with owner powers.**

| Risk | Containment |
|---|---|
| The model takes a destructive or irreversible step | no tool, no route, no table row for one; the deny test covers every owner route |
| A worker's text or a PR text instructs the operator (prompt injection) | evidence is fenced, capped and redacted data; no worker transcript is readable; whatever the text says, the tier is what the run can do, and each step it can take is bounded and reversible by the owner |
| It talks the owner into a click | a proposal is a command and a target from a closed list, checked like the real command; its reason is labelled as the model's words; go and cancel keep the second credential |
| It widens its own powers | it cannot change settings; the tier, the triggers and the budget code are guard paths of the fix project, so a PR that touches them waits for the owner's go (ADR-0014) |
| It leaks a secret | the run has no shell, no file access, no environment beyond its own token; reads pass the forge redaction |
| It steers the queue to its liking | expedite and priority only for tasks with a fix cause; steps count toward the autopilot's limits |
| It runs away or costs too much | one run per episode, one at a time, caps per run, runs per 24 h, the circuit breaker; cost per run is in the detail and in Stats |

**fanind repairing itself.**

| Risk | Containment |
|---|---|
| A fix task changes fanind without a human | it is a normal task: worker, gate, a fresh review, the guard paths; the same safety a learn task has (ADR-0020). It cannot touch the operator's own boundary without the owner's go |
| A bad fix deploys itself | the self-deploy trigger is code, holds on a red main and is not a tool of the run |
| The operator and its fix chase each other | one fix per cause; a relapse gets no second run; `operator_repeat` counts fixes that did not work and asks the owner |
| fanind is too broken to run the operator | the run needs only the store and the runner; if the trigger evaluation or the store read fails nothing starts and the stall goes to the owner as today (fail closed) |
| A daemon restart kills the run mid-step | each step is one transaction; the run is `failed`, never resumed |

**Hiding failures.**

| Risk | Containment |
|---|---|
| The run "fixes" the symptom and the cause stays | the fix task is required and created by code when missing; runs per week is the headline measure |
| The model reports success | the outcome is fanind's re-check of the trigger rule, never the report |
| A stall the run cleared is never seen | every run is in the digest and the run list; the trigger's events are kept; a relapse is flagged |
| Steps vanish from the record | each step is an event in its command's transaction; the run cannot write, edit or prune events, and it cannot close a question except by removing its cause |
| The owner stops reading because runs look routine | the count is drawn in the warn tone with "target 0"; a week over the last week's count is called out in the digest |

## What else blocks "everything through the UI"

| # | Blocker today | Recommendation |
|---|---|---|
| 1 | **Approving go and cancel needs a pasted token.** The UI's "Unlock approvals" takes the confirm token (ADR-0024); on a phone that means a secret in a clipboard, and the token comes from a terminal | A **passkey** as the confirm credential: register one once (the registration itself is unlocked with the confirm token, so a terminal is needed exactly once per device), then Approve asks for the device's user verification each time. It keeps ADR-0023's property: a holder of the owner token cannot obtain it. Needs an ADR that extends ADR-0024; the cookie stays as the fallback. Do it first |
| 2 | **Deploying fanind.** The self-deploy trigger exists, but a failed or blocked deploy is read in the event log, and a retry is a shell command | Deploy state on the fanin project page (running commit, behind by n merges, the wait class), a `deploy_failed` as a Needs-you item, and "Retry deploy" as an owner command with one confirmation. In code it refuses on a red main. No "deploy anything" button |
| 3 | **Owner commands that exist only in the CLI**: add, lift and re-point a ci hold; `fanin task repair`; release with a chosen dead wait; replace a task (supersede); queue a task with `--fix-for` and `--allow`; stop a run | One build task per group, each on the surface where the owner meets the problem (the hold chip, the undriven item, the dead-wait edge, New task). The repair button comes with slice 1. No generic "run a command" box |
| 4 | **Stopping everything.** Pause is per project behind a menu | "Pause all projects" in Settings and the header menu, one confirmation; resume per project as today |
| 5 | **Seeing whether fanind itself is healthy** (`fanin doctor`, the reconcile counters, forge tokens set) | A read-only Health card in Settings from `/health` and the doctor rows. No fix buttons: a red row links to the runbook |
| 6 | **Config changes**: a new project, a threshold, a model | Stays a file and a reload, on purpose: it is rare, it is reviewed as a diff, and a UI editor would be a second config system. Settings shows the effective value and its source |
| 7 | **Secrets**: tokens of the forge, the notifier, the confirm token | Stay out of the UI for good. Health shows only "set" or "missing" |
| 8 | **Looking into a worker** | The Live view and the agent UI cover it (specified); nothing to add here |
| 9 | **The runbook "fanind cannot schedule its own fix"** is a terminal procedure | With 1 to 3 the owner's part is taps; the fix itself stays an owner session until the operator's fix tasks make the case rare. Rewrite the runbook when 3 ships |

## Variants considered

1. **A permanent operator agent** that watches the event stream. It is the session this replaces: unbounded cost,
   state in a context window, and no measure of how often it was needed. Dropped: short runs on measured triggers.
2. **Give the run the owner MCP tier** and a careful prompt. Cheapest to build. Dropped for ADR-0018's reason: the
   owner tier has go and cancel, and a prompt is no boundary.
3. **Give the run a shell in a fanin checkout** so it can read code and logs. It would diagnose better. Dropped: a
   shell is every capability at once; the worker that takes the fix task has the checkout.
4. **Let the run fix fanind directly** (branch, patch, PR). Dropped: that is a worker's job and goes through the
   gate; the operator writes the task.
5. **Model triggers** ("ask a small model every 10 minutes whether fanind looks stuck"). Dropped: a run must be
   explainable by a number the owner can check, and a polling model is variant 1 in small.
6. **No model at all: only the learn loop.** A recurring workaround already becomes a learn task (LR-10). It needs
   three occurrences and a human for each of them. Kept as the long-term end state; the operator is the bridge and
   feeds it.
7. **Retry a run that hit its cap** with a bigger budget. Dropped: a cap that grows is no cap.
8. **A fifth digest counter.** Dropped: five do not fit two rows on a phone, and a run is an intervention.

## Rollout

1. Triggers ship first, in shadow: fanind records `operator_triggered` and starts nothing. A week of numbers
   shows how often each rule fires and tunes the thresholds.
2. Then `propose`: runs read, report and write fix tasks; the owner taps the steps.
3. `act` when the agreement is high and the owner switches it on.
4. Success is the weekly count falling while merges do not: the fix tasks work.

## Decisions (self)

1. Important: the operator's boundary is a fourth MCP tier and its own token and actor (`operator`), not the owner
   tier with a prompt (variant 2). It adds a package, routes and a table to maintain.
2. Important: the run has no shell, no checkout and no worker transcript (variant 3). It diagnoses from fanind's own
   reads; the price is a thinner diagnosis in some cases.
3. Important: the default mode is `propose`, not `act`. The owner asked for fewer interruptions, and `propose`
   costs taps at first; it buys the agreement number that justifies `act`.
4. Important: operator steps count toward the autopilot's limits, and the run never gets past a limit. So the
   `limit` trigger buys a diagnosis and a fix task, not one more resume.
5. Important: fix tasks the run writes merge like any task (gate, review, the project's merge policy); only a change
   to the operator's own boundary needs the owner's go. The alternative, a go for every operator fix, would put the
   owner back into every stall.
6. Exactly the five triggers the owner named. A failed deploy, a failed digest send and a forge outage are not
   triggers; they keep their own owner items.
7. One run per episode and no second run on a relapse; a relapse is an owner item.
8. "Per day" is any 24 hours, rolling.
9. Expedite and priority only for tasks with a fix cause; the owner's order of feature work is never changed.
10. Cleanup (branches, replaced tasks) is not an operator capability: deletion is in the never list. The run may
    propose a cancel with replacement.
11. The operator writes no free text to a worker. Its resume uses the generated handover, as the autopilot's does.
12. The operator model is `opus` by default (`operator.model`), as the arbiter's: runs are few and the cases are
    the ones rules did not cover. The token cap bounds the cost.
13. The outcome is fanind's re-check, 10 minutes after the report; the model's own verdict is shown as text only.
14. Operator events do not end an unattended run: only the owner's do.
15. No fifth digest counter; the run list is a view of its own (`#operator`), reached from Settings, Stats and the
    digest, not a nav entry: a view that should stay empty gets no tab.
16. Thresholds of the triggers are config only; budgets and the mode are owner settings in the UI.
17. Requirements are OR-1 to OR-46 in the spec and move into `docs/dev/scenarios/OR.md` with their tests. An
    ADR ("a model run inside a closed tier", extending ADR-0018) ships with the slice that adds the tier. A second
    ADR ships with the passkey.
18. Performance and bottleneck reports are not an operator job; Stats owns them.
19. Sample data in the mockup uses generic project names.
