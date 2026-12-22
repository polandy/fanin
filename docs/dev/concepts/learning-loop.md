# Learning loop: how fanin learns best and improves itself

Status: approved by the owner on 2026-12-22, with the tasks T1 to T8 and the three
[decisions](#decisions-of-the-owner) below. Nothing of it is built yet.

This concept **replaces** the loop design and the task list of the first learning concept
([mockups/learning/concept.md](../mockups/learning/concept.md)): its sections 1 to 3, "API sketch" and
"Implementation tasks". The Learning view of that concept (section 4 and its mockup) stays the target of a later
view and is not part of this build. What is built today is described in the [learn spec](../spec/learn.md),
[ADR-0020](../adr/0020-learning-loop.md), the scenarios [LR](../scenarios/LR-learning-loop.md) and
[RC](../scenarios/RC-red-cause-lessons.md) and the [prompt spec](../spec/prompt.md#lessons-memory); this concept
changes parts of it and says which.

All numbers come from a copy of the store of 2026-12-22 and the daemon log, read-only. "Project A" is fanin's own
repository, "project B" a web application with end-to-end and screenshot checks. Together they hold 98 % of the
recorded gate verdicts. The "week" is the last 7 days of the copy, the "week before" the 7 days before that.

## One page

**Answer.** fanin has a complete loop in code that has never run, and a lessons memory that runs but forgets each
lesson after a few hours. Neither is the main problem. The data says where the cost is: most owner touches and most
recurring reds come from how fanind itself behaves, not from what a project's instructions say. Learning works best
when the fix goes **where the cause lives**: a mechanical check or an instruction in the project, or a code and
template fix in fanin. The trigger, the limits and the verdict are deterministic code. A model is used once per
signal, for diagnosis and the change, in a normal worker run. At this volume only large effects can be measured;
the loop says "not proven" instead of guessing, and unproven prose is removed.

**Evidence.**

- The loop never ran: no learn row exists, no project sets a `learn` key, and without `learn.allowed_paths`
  learning is off ([state](#1-current-state)).
- Switched on with its defaults it would have queued 22 learn tasks in 15 days; 8 of the first 11 on reds from
  three tasks or fewer, because it counts verdicts, not tasks ([replay](#replay-of-the-present-trigger)).
- 64 % of all reds are "review not ready" (1191 of 1861). The evidence a learn task gets for them is the text
  "review: not ready": nothing to learn from.
- A lesson lives about 7 to 8 hours before it is evicted; judging one takes 168 hours. Of 151 lessons, one was ever
  judged, and that verdict was empty (0 reds before, 0 after, "effective").
- Three stored lessons said the same about screenshots. The share of tasks with a screenshots red stayed at
  27 % and 26 % while they were in every prompt.
- Fix rounds and nudges cost 13 % of the tokens of the week (17 % the week before). The owner answered 315 stuck
  questions in 14 days with "retry gate" or "resume", and widened a scope by hand 295 times in the week. The fix
  for nearly all of them is fanin code.

**Recommendation.** Design B below: keep the built loop, repair its defects, and add one route for fixes in fanin
itself. Eight tasks. Not the full experiment machine of the first concept: at about 135 merged tasks per project
and week its statistics cannot carry it.

**Quick win.** Offered: switch learning on for project B only, instructions only, threshold 50, for three learn
tasks within a day and little lasting effect. The owner decided against it: learning stays off until T1, T2 and T6
are deployed. The option and its numbers: [quick win](#4-quick-win).

**Tasks.** T1 the trigger counts tasks, has limits, and the verdict is honest · T2 evidence with content ·
T3 stable review rule keys · T4 signals below the cause · T5 a lessons memory that lives · T6 a learn PR adds files
and never edits code · T7 the fix-project route · T8 versions, marker, report line. Details: [tasks](#6-tasks).

### Decisions of the owner

Taken on 2026-12-22. Nothing is open.

| Item | Recommendation | Decision | Consequence |
|---|---|---|---|
| Approve this concept and its task list | approve | approved | T1 to T8 are queued in the order of section 6 |
| Switch the quick win on now, before T1 | yes, project B only | no: the quick win stays off | learning is switched on in project B only, and only after T1, T2 and T6 are deployed; no learn task runs on the present trigger, evidence and guard list |
| Learn PRs in project A merge on green | confirm (it is the standing direction) | confirmed | learn and curate PRs in fanin's own repository merge on a green gate without the owner; one that loosens a guard or touches CI or secrets, and every release PR, still waits for the owner's go. Recorded in [ADR-0014](../adr/0014-fanin-merges-green-prs-itself.md), `CLAUDE.md` and the [guidelines](../guidelines.md) |

Nothing else is the owner's on the happy path. A learn task that could only help by loosening a guard reports `blocked` with
`needs_decision`, as today.

## 1. Current state

### What is built and what ran

| Part | Built | Ran | Evidence |
|---|---|---|---|
| Red cause on every red verdict (RC-1) | yes | yes | 1861 red verdicts carry or derive a cause (`model.RedCauseOf`) |
| Checklist of top causes in the prompt (RC-2 to RC-5) | yes | yes | defaults `lessons.max: 5`, `lessons.window: 168h` |
| Lessons memory (RC-7 to RC-14) | yes | yes, on defaults | 151 added, 143 evicted, 4 strengthened, 4 rejected, 2 malformed; 8 kept |
| Learn task on a recurring cause (LR-1 to LR-8) | yes | never | table `learn_tasks` is empty; the log since 2026-12-08 has no "learn task queued" and no "learn trigger failed" |
| Owner workaround as a cause (LR-10) | yes | never | same switch |
| Verdict, follow-up, revert (LR-11 to LR-13) | yes | never | no learn row to judge |
| Judging lessons entries (LR-14) | yes | once | one "lessons entry evaluated" line in the log |
| Curate task (LR-15 to LR-20) | yes | never | needs learn merges |
| Review lessons with decay and promotion (QL-25 to QL-31) | yes | never | no project has a `quality` block; table `lessons` is empty |

### Why the loop never ran

`Scheduler.learnOnRed` returns at once unless `p.Learn.On()` (`internal/sched/learn_task.go`), and `Learn.On` is
true only with `learn.enabled: true` or a non-empty `learn.allowed_paths` (`internal/config/learn.go`). No file of
the live config directory contains `learn`, `lessons` or `quality`. That is the whole reason. Nothing failed.

### What else would have stopped it or made it useless

Found by reading the code against the recorded history. Each is fixed by a task of section 6.

1. **It counts verdicts, not tasks** (`redVars`, `learn.threshold: 5`). One task that goes red five times in a
   review loop queues a learn task for the whole project. In the replay 4 of the first 11 triggers come from one
   task. (T1)
2. **The evidence of a review red is empty.** `Store.RedEvidence` takes the verdict's cause and summary; for
   `review_not_ready` that is "review: not ready". The findings are in `review_finding` events and are not read. (T2)
3. **`other` never learns.** 114 reds are `other`: a type check, a documentation duty check, a migration clash, a
   render job. They recur and are mechanical, but `RedCause.Lesson` excludes the key. (T4)
4. **No limit across causes.** One task per project and cause, but nothing caps the causes. Switched on today,
   project A would queue 5 learn tasks and project B 4, each on the next red of its cause. (T1)
5. **Queue position.** A learn task has normal priority. In project A it would sit behind 45 queued tasks of its
   lane. (T1)
6. **A zero baseline is "effective".** `learn.Evaluate` holds for 0 reds before and 0 after. The one judged
   lessons entry got its final verdict this way: 0 reds in 263 tasks before, 0 in 143 after. (T1, T5)
7. **The verdict is moved by noise.** `learn.min_tasks: 5` tasks after the merge are enough to call a fix effective
   or not. Section 3 gives the samples a claim needs. (T1)
8. **The config guard is narrower than its promise.** `learn.allowed_paths` refuses workflows, `scripts/check-*`,
   `quality.guard_paths` and `secrets/`. A scratch copy of the live config with
   `allowed_paths: [CLAUDE.md, Makefile, .claude/skills/pr-review/SKILL.md]` validates. No project sets
   `quality.guard_paths`, so the loosening check of the gate (QL-6) is off everywhere, and project B's CI gates are
   scripts that do not match `scripts/check-*`. A learn PR could weaken a gate or the review skill. (T6)
9. **Owner workarounds learn in the wrong place** (LR-10). The task is queued in the project where the owner
   stepped in, with that project's instruction paths. The cause is almost always fanind's behaviour, which no
   project instruction can change. (T7)

### The lessons memory

- **Lifetime.** The budget of 1500 characters holds about four entries. Eviction takes the fewest hits first, then
  the oldest. New entries have one hit, so the memory is a queue of four. From the log lines "lessons learned" the
  time until four more entries arrive is 8.1 hours in project A and 6.5 hours in project B at the median (90th
  percentile 46 and 13 hours). An entry is judged after one window of 168 hours. Lessons do not live long enough to
  be judged, and most workers never see a given lesson.
- **Duplicates.** Two rules are the same when their word sets overlap by 75 % (`learn.Equivalent`). 4 of 155
  accepted entries were merged this way. Three kept entries of project B say "upload the screenshot and write it
  into the PR body before the first gate run" in different words; all three name the same check command. Merging
  by meaning does not happen.
- **Effect.** Screenshot lessons were in every PR prompt of project B from 2026-12-16. Tasks with a screenshots
  red: 38 of 139 gated tasks in the week before, 35 of 133 in the week. No drop is visible. This is an observation
  on one cause, not a test; but there is no sign that a worker who saw the lesson did better.
- **Three systems, one word.** The red-cause checklist, the lessons memory and the review lessons of the quality
  block are separate stores with separate budgets, and all are called lessons. Only the first two run.

## 2. Data: what recurs and what it costs

Red verdicts since 2026-12-07 (older ones are few), by cause, with the distinct tasks:

| Cause | Project A: verdicts / tasks | Project B: verdicts / tasks | What is behind it |
|---|---|---|---|
| `review` | 456 / 107 | 716 / 130 | see the finding families below |
| `e2e` | 12 / 12 | 131 / 62 | the e2e shards of the newest platform version |
| `screenshots` | 0 | 111 / 73 | the PR body lacks the images when the check first runs |
| `conflict` | 76 / 49 | 68 / 32 | the base moved; taken migration numbers |
| `coverage` | 81 / 51 | 0 | a flaky coverage run, and package-fetch failures of the CI counted as coverage |
| `other` | 41 / 27 | 65 / 51 | type check (24 tasks), documentation duty (13), clash, render job |
| `test` | 42 / 32 | 7 / 4 | among them package-fetch failures of the CI |

Review findings of severity blocker or major in 14 days: 111 tasks in project A, 134 in project B. The rule key is
free text written by the reviewer: 1062 findings use 627 different keys, and one rule appears as
`test-first-order`, `test-first-commit-order` and `test-first`. Grouped by hand into families (tasks):

| Family | A | B | A check can hold it |
|---|---|---|---|
| docs or spec not in sync with the change | 27 | 40 | partly (a duty check exists in B) |
| decision without a spec link | 17 | 23 | yes (fanind checks it; the worker learns of it too late) |
| test-first commit order | 19 | 16 | yes (it exists as a fact check) |
| PR description does not match the diff | 22 | 11 | no |
| screenshots | 0 | 32 | yes (the same check as the red cause) |
| feature map not updated | 0 | 29 | yes |
| tests: failure path, strength | 10 | 19 | no |
| long tail, one or two tasks per key | 40 | 25 | no |

Owner involvement:

| What the owner did | Count | Period |
|---|---|---|
| answered a stuck question with "retry gate" | 207 (77 tasks) | 14 days |
| answered a stuck question with "resume" | 108 (67 tasks) | 14 days |
| acknowledged a budget question | 58 | 14 days |
| answered a scope question with "widen" | 57 | 14 days |
| added scope paths to a task (`task_scope_add`) | 295 (107 tasks) | week |
| expedited a task | 70 | week |
| answered against the recommendation | 69 | week |

Tokens: runs of both projects billed 445 M tokens in the week; 56 M (13 %) were fix rounds and nudges. The week
before: 95 M of 551 M (17 %).

### Ranking by cost, and who could have prevented it

Cost is counted in owner touches first (each one also stops a task and loses its prompt cache), then in fix rounds.

| # | Recurring cause | Size | The change that prevents it | Could the present loop find it |
|---|---|---|---|---|
| 1 | a transient forge error, a moved head or a rate limit ends at the owner | 315 answers | fanin code: retry and re-gate by itself | no: it is no red cause, and an answer that follows the recommendation is no workaround kind |
| 2 | the scope is too narrow for the task's own tests and docs | 295 + 57 touches | fanin code (companion rules) and task text (scope from the files the task names) | it would fire (`task_scope_add`), in the wrong project with instruction paths |
| 3 | review not ready | 1172 verdicts; 245 tasks with a blocking finding | a check for the families a check can hold; prompt text for the rest | it fires; the evidence is empty and the keys are fragmented |
| 4 | e2e reds in B | 131 verdicts, 62 tasks | tests of the project; a local run before the push | it fires; the evidence is a job name |
| 5 | screenshots in B | 111 verdicts, 73 tasks | the order of the worker's steps in fanin's own prompt, or a gate that waits for the images | it fires; three lessons did not help |
| 6 | conflicts | 144 verdicts, 81 tasks | fanin code (base sync, number reservation) | it fires; an instruction cannot fix it |
| 7 | `other` checks | 106 verdicts, 78 tasks | config (the check as a local verify step) or a check file | never: `other` is no lesson cause |
| 8 | coverage in A | 81 verdicts; fell from 71 to 9 a week | a flaky test, fixed by a hand-written task; fetch failures belong to `infra` | it fires on a misnamed cause |

Rows 1, 2, 5 and 6 are fanind's own behaviour. They are also what the orchestrator's intervention list holds:
nearly every entry there names a fanin fix task. A loop that can only edit project instructions cannot reach the
largest costs.

### Replay of the present trigger

Rules as built (threshold 5 verdicts, window 7 days, one open task per project and cause, cooldown of one window
after a merge), replayed over the recorded reds, with every learn task assumed to merge 12 hours after it is
queued:

- **22 learn tasks in 15 days.** Eleven between 2026-12-07 and 2026-12-13, eleven more as the cooldowns end.
- Of the first eleven, four fired on one task and eight on three tasks or fewer.
- Eight of the second eleven fired at counts of 31 to 349 verdicts: the cause had not moved, so each first fix
  would have been judged "ineffective" and followed by a second task, then a revert.
- Useful would have been at most the ones with a concrete, project-side cause: screenshots and e2e in project B,
  and those only with better evidence. Review needs T2 to T4; conflict and coverage are not project-side.

With the rule of T1 (10 distinct tasks) the same history gives 16 triggers, none on a single task.

### Weekly figures

The task named a fall of touch-free merges and of first reviews that are ready. From the store copy, merged tasks of
**all projects** (projects A and B hold 271 of the 272 in the week and 343 of the 369 in the week before):

| Measure | Week | Week before |
|---|---|---|
| merged tasks | 272 | 369 |
| touch-free (`zero_touch`) | 32 % | 29 % |
| first review ready | 58 % | 72 % |
| fix rounds per merge | 1.27 | 1.42 |
| red gates per merge | 2.41 | 2.99 |
| billable tokens per merged task | 1.47 M | 1.48 M |

The fall of "first review ready" is reproduced. The fall of touch-free merges is not; the weekly report uses
another window or definition, which was not checked. No cause is shown for either. Confounders in the same days:
daily fanind releases, a change of the lane layout, a different mix of task kinds. This concept claims none.

## 3. The best loop

Five steps. Each says who does it.

| Step | What | Who |
|---|---|---|
| Signal | a recurring cost, keyed and counted in distinct tasks | code |
| Route | where the fix can live: the project, or fanin | code, by the kind of the signal |
| Diagnosis and change | one PR with the smallest durable prevention | one worker run (a model) |
| Effect | the signal's own rate before and after, with a sample floor | code |
| Keep or roll back | a check stays; prose stays only when proven | code queues, a worker run reverts |

### Signals

A signal is `{project, key, tasks, evidence}`. The key is stable text; the count is **distinct tasks** in
`lessons.window`.

| Key | Source | Built |
|---|---|---|
| `<cause>` (`e2e`, `screenshots`, …) | red `gate_verdict` | yes (the count changes in T1) |
| `review:<rule>` | `review_finding` of severity blocker or major | T3, T4 |
| `check:<name>` | red verdicts of cause `other` by failed check name | T4 |
| `answer:<kind>:<answer>` | `question_answered` by the owner or by fanind itself | T7 |
| `task_scope_add` and the other workaround kinds | `owner_intervened` | yes (the route changes in T7) |

`infra` never is a signal. Learn and curate tasks (label `learn`) are left out of every count, so the loop cannot
feed itself. Today only the denominator of the rate leaves them out; T1 does it for the signal count and the numerator,
and T4 and T7 inherit it for their keys.

Not signals in this build: global measures such as tokens per merge or cycle time. They move with the task mix,
and "What can be measured" below shows that a change in them cannot be attributed at this volume. They stay guard
measures.

### Routes

- **Project route.** Keys from reds and review findings of one project. The change is the learn task as built: a
  PR in the project's repository, scope `learn.allowed_paths`, check before prose.
- **Fix-project route.** Keys from owner answers and workaround kinds, and any key that is over the threshold in
  two or more projects at once. The cause is then fanind, or what fanin ships to every project (worker templates,
  the shared review skill, the lesson lines). fanind queues one **diagnosis task** (shape `analysis`) in the fix
  project. Its result carries one fix task as a fenced block (title, `allowed_paths`, text, acceptance test), or
  the line `no_fix: <reason>`. fanind parses the block and queues the fix task through the normal intake checks.
  The fix task is an ordinary task of that project: normal scope, review and gate. This is how fanin improves its
  own code from its own incidents, and how learning crosses projects: one change in what fanin ships, not one PR
  per project.

Operator config is not a route. A diagnosis that ends in "set this config key" is a `blocked` report with
`needs_decision` and the YAML; it is rare, and it is the owner's file.

### Diagnosis and change: which model

- The trigger, the route, the evidence, the limits and the verdict need no model.
- The project learn task runs on the project's default worker model. With the evidence of T2 the work is: read ten
  concrete findings, find the common mistake, write a check or one rule. That is a sonnet-class task.
- The diagnosis task of the fix-project route runs on opus: it reads scheduler and gate code to find why fanind
  asked the owner. Its fix task gets the model the diagnosis names.
- No model call is added inside fanind. Merging lessons by meaning is done by rule (same cause and same check
  command) and, for the rest, by the curate task that exists.

### Effect and verdict

The measure is the signal's own rate: tasks with the signal over tasks that reached the gate, before the merge against
the time since. The two sides grow until they can carry a verdict:

- **Before** starts as the window up to the merge and is extended back, one window at a time, until it holds the
  sample floor, at most 4 windows.
- **After** is the time since the merge. It grows by one window per evaluation, at most 3.

Finished tasks leave the live store after `archive_after` (14 days by default), and their events with them. T1 therefore
keeps a small history of the counted keys, or a span of more than two windows would read data that is gone.

Three rules replace `learn.Evaluate` as built:

1. A baseline of zero is `inconclusive`, never `effective`.
2. A verdict needs a sample floor that depends on the baseline (below). Under the floor it is `inconclusive` and
   is judged again one window later, three times at most, as today.
3. What happens to an unproven change depends on what it is. A **check** stays: it proves itself each time it
   fails on the mistake. **Prose** that is `ineffective`, or still `inconclusive` after the third evaluation, is
   removed by the follow-up and revert chain that exists (LR-12, LR-13). No proof, no text.

### What can be measured at this volume, and what cannot

Each project gates about 135 tasks a week (project B: 133 in the week, 272 in two weeks). To see a rate fall by half with the usual error rates (5 % false
alarm, 80 % power, two-proportion test; own calculation):

| Baseline: share of tasks with the signal | Tasks needed on each side | Before span at 135 a week | Verdict after the merge |
|---|---|---|---|
| 27 % (screenshots in B) | 140 | 2 windows | 2 weeks (second evaluation) |
| 15 % | 280 | 3 windows | 3 weeks (third evaluation) |
| 5 % | 900 | 7 windows, over the cap | none |

The caps set the smallest project that can get a verdict: about 47 gated tasks a week for a baseline of 25 % or more,
about 94 for 15 % to 25 %. Below that every verdict is `inconclusive`, so a check stays and prose is removed.

A move of "first review ready" from 62 % to 80 % needs about 100 tasks per side; a move by 10 points needs about
360, which is five weeks of one project for one experiment. So:

- Frequent signals (a quarter of the tasks or more) can be judged in two weeks. These are few: review as a whole,
  screenshots and e2e in project B.
- Signals under 15 % cannot be judged in a useful time. For them the learn task may land **a check only**; when no
  check can hold the mistake it changes nothing. T1 puts the two floors into code.
- Small improvements of a prompt or skill (a few points) cannot be measured here at all. The loop does not try.
- Alternating two prompt versions run by run would halve the samples per arm and break the prompt cache between
  runs; it stays rejected.
- Automatic prompt search needs many scored runs. GEPA reports strong results with "up to 35× fewer rollouts"
  than reinforcement learning, which still means hundreds to thousands of runs against a fixed metric
  ([arXiv 2507.19457](https://arxiv.org/abs/2507.19457)); one fanin run costs about 1.5 M tokens. What does carry
  over is its finding that a single reflective update from concrete failures often brings a large gain. That is the
  learn task with real evidence.

### Skills and prompts: versions, comparison, rollback

- **Versions.** Every run records a short content hash of the three texts it was handed: the worker template set,
  the review skill and the verify skill (T8). It costs nothing and makes later questions answerable: which
  version a red came from, and whether a release or a skill change sits inside a window.
- **Comparison.** Before and after a learn merge, on the signal's own rate, as above. The merge sets a stats marker
  of kind `learn`, so the compare that exists shows the global measures around it. Two of them are tripwires: when
  "first review ready" or tokens per merge is `regressed` by the stats rule (20 % worse, 20 samples) in the window
  after a prose change, the change counts as `ineffective`.
- **Rollback.** Every change is a PR, so every rollback is a revert PR through the gate, queued by code.
- **Shipped texts.** fanin's own worker templates and the shared review skill change through the fix-project
  route only, as ordinary PRs of the fix project.

Not built: a learned overlay directory per project, learnable slots inside skills, and a model and effort rule
learned from stats. Nothing in the data shows a signal they would have answered, and each needs the statistics
above.

### Lessons memory

The rules after T5. The memory stays per project.

- **Two tiers.** A new entry is a **candidate**. It becomes **active** at its second hit from a different task.
  Only active entries are in a new worker's prompt. A fix nudge also shows the candidates of the cause that just
  went red: that is the worker who needs them, at the moment it needs them.
- **Merging.** Two entries of one cause are the same when their check commands are equal and not empty, or when
  their rules are equivalent as today. The three screenshot lessons become one entry with six hits.
- **Size.** `lessons.memory_chars` (default 1500) is the budget of the active tier. Candidates have their own cap
  of 40 entries per project and cost no prompt space.
- **Expiry.** A candidate without a second hit inside `lessons.window` is dropped. An active entry without a hit in
  four windows is dropped. Past the budget the active entry with the oldest last hit goes first.
- **Promotion.** An active entry that reaches 6 hits shows that prose is not holding the mistake. It calls the
  learn trigger of its cause at once (within the limits), with the entry as evidence; when that PR merges, the
  entry is folded (LR-19).
- **No single-entry verdict.** LR-14 is removed. One entry's effect cannot be told apart from everything else that
  changes in a week; hits and expiry decide.

This follows what ACE reports for agent playbooks: rewriting the whole context each round loses detail ("context
collapse"), short summaries drop what mattered ("brevity bias"), and small structured additions that are counted,
merged and pruned hold up better ([arXiv 2510.04618](https://arxiv.org/abs/2510.04618)).

### Protections

| Risk | What holds it |
|---|---|
| A wrong lesson | it needs two tasks to become active; it expires; the scan and redaction of today; `fanin lessons rm` |
| Self-reinforcement | learn and curate tasks count in no signal and no rate; the second hit must come from another task; the Lessons section of a learn or curate PR is ignored (T1, T5) |
| Instruction bloat | check before prose; unproven prose is reverted; the curate task and `learn.instruction_budget`; the active tier has a fixed budget |
| Prompt injection through logs or review text | evidence is redacted, cut, fenced and introduced as data, as today; a review rule key must match `[a-z0-9-]{1,40}`; finding text passes the same excerpt rule; the fix-task block of a diagnosis passes the normal intake checks, and its scope may not hold a guarded path |
| The loop loosens a guard | T6: a learn PR may add files and edit Markdown, nothing else; config refuses learn paths that reach a workflow, a CI guard, the review skill, worker settings, hooks, the Makefile or lint config; `blocked` for anything behind a guard |
| The loop edits itself | `internal/learn/**` is refused as scope of any task the loop queues; such a diagnosis ends as `no_fix` with a note |
| Run-away cost | per project 1 open learn task, 3 a week and a weekly token budget; 2 open tasks of the fix-project route (T1, T7) |
| The loop is itself the cause | two learn tasks of one project in a row that fail or end `ineffective` open a breaker: no new learn task for 4 windows, one note, no question |

### What the owner sees, and does

- `fanin stats learn` and the Learning card of the Stats view, as built, with the rate as "before → after" with
  its samples, and the state of the limits and the breaker (T8).
- One line in the weekly report: merged, effective, reverted, measuring, blocked (T8).
- A note when a breaker opens or a chain ends in a revert. Notes are not questions.
- A question only for `needs_decision`: a fix that lies behind a guard.

The owner does nothing on the happy path. The Learning view of the first concept is worth building once there are
ten or more learn rows to show; it is not in this task list.

### Designs compared

| | A: switch on what exists | B: repair, and add one route (recommended) | C: the first concept in full |
|---|---|---|---|
| Build | none | 8 tasks | 13 tasks |
| Reaches fanind's own behaviour | no | yes | only as "a learn PR in the fanin repository", with no trigger for it |
| Review reds (64 %) | fires with empty evidence | per rule, with the findings | per measure |
| Lessons memory | forgets in hours | two tiers, merged | a durable lessons file per project |
| Proof | 5 tasks; a zero baseline passes | sample floors; a check or proof | before and after on ten measures, most of which cannot reach their samples |
| Risk | 9 tasks at once; the guard gap | bounded | a large surface: overlays, slots, model rule |
| Owner | sees little | the same views, with honest numbers | a new view |

A is worth having as the quick win on one project. C is the right shape for ten times the volume. B is the
smallest design that reaches the costs of section 2.

## 4. Quick win

**Not taken.** The owner decided on 2026-12-22 that the quick win stays off. Learning is switched on in project B
only, once T1, T2 and T6 are deployed, with the block below and `threshold: 10` (T1 makes it count tasks). The rest
of this section records the option as it was offered.

A task never changes the live config. This block is for the owner or the orchestrator.

Project B, appended to its project file:

```yaml
learn:
  threshold: 50          # verdicts per window; today only review (305), e2e (63) and screenshots (57) pass
  evidence: 10
  min_tasks: 20
  curate_after: 3
  instruction_budget: 12000
  allowed_paths: [CLAUDE.md]
```

- **Checked.** A scratch copy of the live config with this block passes `fanin config validate`. Every value is
  inside its range. `CLAUDE.md` reaches no workflow, CI guard or secret. In project B `AGENTS.md` is a link to it,
  and the file has 7199 characters, under the budget.
- **Why only instructions.** Until T6 a wider path could reach a CI gate (section 1, point 8).
- **Why threshold 50.** The trigger still counts verdicts. 50 keeps the causes with 4 to 7 verdicts a week out.
- **Why not project A.** Its causes over any threshold are review (empty evidence until T2), conflict and coverage
  (not project-side). Its learn task would also wait behind the queue of its lane.
- **Expected first tasks**, each on the next red of its cause, so within hours: "learn: prevent recurring review
  reds", "… e2e reds", "… screenshots reds". The screenshots task gets the three stored lessons as evidence and
  will most likely add the same advice to `CLAUDE.md`. That advice did not move the rate from the prompt, so
  expect `ineffective` after a week, a follow-up, then a revert. The chain ends by itself after three tasks per
  cause.
- **Risk.** Three worker runs (about 1.5 M tokens each) on a project that runs one task at a time; up to six more
  over three weeks if the fixes do not hold. A learn PR can only touch `CLAUDE.md` and passes review.
- **Off again.** Remove the block or set `learn.enabled: false`, then `fanin config reload` (`learn` is a live
  key). Cancel a queued learn task with `fanin task cancel`. A merged learn PR is reverted like any PR.
- **After T1.** Change `threshold` to 10 (it then counts tasks). After T6 the paths may grow by a directory for
  new check files. Project A is switched on by a later decision of the owner, not by this concept.

## 5. Fit with what is queued and planned

| Neighbour | State | Overlap | Order |
|---|---|---|---|
| Autopilot (17 tasks, the first running) | queued | its class table answers "retry gate" and "resume" itself, which removes the owner part of row 1. Each such answer is still a gap in fanind, so T7 counts fanind's own answers too. Its limit `new_tasks_per_run` already counts learn tasks; the limits here are lower | independent: T7 reads the question kind and answer and needs nothing of autopilot |
| Operator run (approved, not queued) | concept | it writes a fix task for every step it takes when fanind is stuck. T7 writes one for costs that recur without a stall. Both use `operator.fix_project` | whichever lands first adds the config key; the other reuses it |
| Companion scope rules, scope from the files a task names, the touch measure | queued | they are the fix for row 2. The loop would have signalled them; it builds none of it | independent |
| Assistant (concept branch) | concept | it reads stats and proposes; deleting a lesson stays the owner's. No learning of its own | none |
| Daily digest (queued with autopilot) | queued | the note of a breaker or of a revert chain belongs in it | T1 writes notes through `notify`; the digest picks notes up by itself |
| First learning concept | approved, not built beyond ADR-0020 | replaced as said at the top | none |

## 6. Tasks

Eight PRs in project A. Lanes as configured: `core` for `internal/sched`, `internal/store` and `internal/model`,
`backend` otherwise. Every task ships its spec text and scenarios, test first, and adds its scenario IDs to
`docs/dev/scenarios/LR-learning-loop.md` or `RC-red-cause-lessons.md` (next free: LR-21, RC-15).
`scripts/scenario-open.txt` and `quality/baseline.json` are shared paths of the project and need no entry. A new
config key gets its schema entry and its row in `docs/dev/spec/config.md` and `docs/user/configuration.md`.

### T1 `fix(learn)`: the trigger counts tasks, has limits, and the verdict is honest

- **Goal.** A learn task is queued for a cause that hit enough different tasks, one at a time, and a verdict is
  only given on enough samples.
- **Settled.**
  - The counter counts distinct task IDs with a red of the cause in the counted range. `learn.threshold` keeps its
    name and range; its default becomes 10.
  - Tasks with label `learn` (learn and curate tasks) count in no signal, neither side of a rate and no evidence: the
    trigger count, the numerator and the denominator, for red causes and owner workaround kinds. The filter sits in the
    learn reads; the prompt checklist (RC-2) and the stats keep counting every task.
  - `learn.max_open` (default 1, range 1–5): open learn tasks per project over all causes, curate tasks included.
    When a red arrives and the limit is reached, nothing is queued. When a slot is free, all causes of the project
    are evaluated and the one with the most tasks is queued; ties go to the key that sorts first.
  - `learn.max_per_week` (default 3, range 1–20): learn tasks created per project in the last 7 days, any kind.
  - `learn.max_tokens_per_week` (default 20000000, at least 1000000): billable tokens of the project's tasks with
    label `learn` in the last 7 days, read from `run_facts`; at or over it nothing is queued. An unreadable sum
    queues nothing.
  - A learn task is created with priority high.
  - Breaker: when the two newest ended learn tasks of a project (kind fix or follow-up) are each `failed`,
    canceled or judged `ineffective`, no learn task is queued for 4 windows from the later end. One note of kind
    `learn` says so; no question. A revert task that merges writes one note too.
  - `learn.Evaluate`: the rate is distinct tasks with a red of the cause over distinct tasks with any gate verdict in
    the span. A baseline of 0 is `inconclusive`. The sample floor on each side is 140 tasks when the baseline rate is
    25 % or more and 280 when it is 15 % or more; below 15 % the verdict is always `inconclusive`. `learn.min_tasks`
    stays as a lower bound of the floor. The floors are constants in `internal/learn`.
  - Before span: it starts as one window of the row up to the merge and is extended back by one window at a time until
    its tasks reach the floor of the rate it then has (140 at 25 % or more, else 280), at most 4 windows
    (`learn.MaxBeforeWindows`). It does not reach past an earlier merge of a learn fix of the same cause that was
    judged `effective`. Under the floor at the cap the verdict is `inconclusive`.
  - After span: from the merge to now, as built, so it grows by one window per evaluation, three at most. At 135 gated
    tasks a week a baseline of 25 % or more gets its verdict at the second evaluation, one of 15 % to 25 % at the third.
  - History: a finished task leaves the live store after `archive_after` (14 days by default), its events with it.
    New table `learn_history` (`project`, `task_id`, `key`, `at`, `keys_version`; all but the version are the primary
    key; migration with the next free number). The transaction that deletes a task's events, in `ArchiveTasks` and in
    `PruneEvents`, first writes one row per gate verdict with the empty key (the task was gated), one per red with its
    cause and one per owner workaround with its kind; tasks with label `learn` write none. One function in
    `internal/store/learn*.go` derives the rows. Every learn count reads live events and history together, distinct by
    task. `keys_version` is a constant, 1 here, that a later task raises when it adds a key family; a rate leaves out,
    on both sides of the fraction, the rows below the version its key needs. The daily retention pass deletes rows older
    than 90 days.
  - A fix that is still `inconclusive` after the third evaluation and whose merge changed only Markdown is treated
    as `ineffective` (it queues the follow-up of LR-12). The row keeps the verdict `inconclusive` and the reason
    `not_proven`.
  - The learn task text (`task.md`) gains one sentence when the baseline is under 15 %: land a check only; when no
    check can hold the mistake, change nothing and report `blocked` with reason `no_fix`.
  - Each skipped trigger logs its reason (`limit_open`, `limit_week`, `limit_tokens`, `breaker`) once per cause
    and day.
- **Paths.** `internal/learn/**`, `internal/sched/learn*.go`, `internal/store/learn*.go`,
  `internal/store/redcause*.go`, `internal/store/statsquery*.go`, `internal/store/archive*.go`,
  `internal/store/prune*.go`, `internal/store/migrations/**`, `internal/sched/retention*.go`,
  `internal/model/learn*.go`, `internal/config/**`, `docs/dev/spec/learn.md`, `docs/dev/spec/config.md`,
  `docs/dev/spec/store.md`, `docs/dev/scenarios/LR-learning-loop.md`, `docs/user/configuration.md`.
- **Lane** core. **After** nothing.
- **Acceptance tests.** Five reds of one task queue nothing; reds of ten tasks queue one task. With one learn task
  open, a second cause over the threshold queues nothing and logs `limit_open`. Two causes over the threshold and a
  free slot queue the one with more tasks. The fourth task of a week is refused. A token sum over the budget
  refuses; an unreadable sum refuses. Two ineffective fixes open the breaker and write one note; after 4 windows it
  queues again. `Evaluate`: a zero baseline, a sample under the floor and a baseline of 10 % are each
  `inconclusive`; 30 % to 10 % on 140 tasks per side is `effective`. At 135 gated tasks a week, with every task archived
  14 days after it finished: a fall from 27 % to 10 % is `inconclusive` at the first evaluation and `effective` at the
  second, with a before span of 2 windows; a fall from 20 % to 8 % is `effective` at the third, with 3 windows; at 60
  tasks a week the 20 % baseline stays `inconclusive`. The before span stops at 4 windows and at an earlier effective
  merge. Reds of ten learn and curate tasks queue nothing, and the same reds after a merge move neither side of the
  rate, before and after those tasks are archived. A Markdown-only fix that is inconclusive three
  times queues the follow-up; one that added a test file does not. The golden of the task text holds the check-only
  sentence.
- **Model.** opus: the selection runs inside the creating transaction, every limit has a failure path, and the history
  is written in the transaction that deletes the events.

### T2 `feat(learn)`: evidence that says what went wrong

- **Goal.** A learn task for `review` carries the findings, and every evidence block carries counts.
- **Settled.**
  - For cause `review` the evidence is built from `review_finding` events of severity blocker or major in the
    counted range, without those of tasks with label `learn`: one line per rule key, most tasks first, at most `learn.evidence` lines, as
    `- <rule> (<layer>, <n> tasks): <path of the newest finding>`. The verdict lines are left out.
  - For every other cause, equal excerpts are folded into one line that ends in `(×<n>)`, most frequent first.
  - Rule key and path pass `learn.Excerpt`. A key that does not match `[a-z0-9-]{1,40}` is dropped and counted as
    dropped.
- **Paths.** `internal/learn/**`, `internal/sched/learn*.go`, `internal/store/learn*.go`,
  `internal/model/learn*.go`, `docs/dev/spec/learn.md`, `docs/dev/scenarios/LR-learning-loop.md`.
- **Lane** core. **After** T1.
- **Acceptance tests.** Findings of three rules in the range render three lines in order of tasks; a minor finding
  is left out; a key with a space is dropped and counted; eight equal CI excerpts render one line with `(×8)`; no
  finding in the range renders `- none readable`; an unreadable event read queues nothing. Golden updated.
- **Model.** sonnet: one store read and a renderer pinned by a golden file.

### T3 `feat(review)`: stable rule keys

- **Goal.** The same rule gets the same key from every review.
- **Settled.**
  - The review prompt gains a block "Known rule keys of this project; reuse one when it fits, write a new key only
    for a new rule": the 40 keys with the most distinct tasks in the last 28 days, one per line with its layer,
    ties by key. Archived tasks are not read, so with the default `archive_after` the block covers about 14 days. The block is data from the store, capped at 2000 bytes; an unreadable store renders no block.
  - On record, a key is lower-cased, every run of characters outside `[a-z0-9]` becomes one `-`, leading and
    trailing `-` are cut, and it is cut to 40 characters. An empty result becomes `unkeyed`.
  - No alias table and no model call. Old events keep their keys.
- **Paths.** `internal/review/**`, `internal/prompt/**`, `internal/sched/review_record*.go`,
  `internal/store/lesson*.go`, `internal/model/finding*.go`, `docs/dev/spec/review.md`,
  `docs/dev/spec/quality.md`, `docs/dev/scenarios/**`.
- **Lane** core. **After** nothing.
- **Acceptance tests.** A project with 45 keys renders the top 40 by tasks; the block is absent without findings
  and on a store error; `Test First / Order` is recorded as `test-first-order`; a key of 60 characters is cut to
  40; a key of only punctuation is `unkeyed`. Golden of the review prompt updated.
- **Model.** sonnet: a query, a template block and a normaliser.

### T4 `feat(learn)`: signals below the cause

- **Goal.** fanin learns from one review rule and from one recurring `other` check, not only from a whole cause.
- **Settled.**
  - New keys: `review:<rule>` (distinct tasks with a blocker or major finding of the rule) and `check:<name>`
    (distinct tasks with a red verdict of cause `other` whose first failed check is `<name>`, normalised like a
    rule key in T3).
  - They are evaluated where the cause is evaluated today: `review:<rule>` after a recorded review, `check:<name>`
    after a red verdict. Threshold, window, open and cooldown rules, limits and breaker are those of T1,
    and so is the rule that tasks with label `learn` count nowhere.
  - The plain cause `review` no longer queues a learn task; its rules do. Every other cause stays.
  - `learn_tasks.cause` holds the key. Titles: `learn: prevent the recurring review finding <rule>` and
    `learn: prevent recurring <name> reds`. The `Learned-Cause` trailer and the `Expected effect` line carry the
    key.
  - Evidence of `review:<rule>`: the newest findings of the rule as `- task <id>, PR #<n>: <path>`. Evidence of
    `check:<name>`: the verdict lines as in T2.
  - The verdict of T1 uses the key's own task count as numerator. The `learn_history` rows of T1 gain the two new keys,
    and `keys_version` goes up by one: a rate of a new key leaves out the rows written before this change.
- **Paths.** `internal/learn/**`, `internal/sched/learn*.go`, `internal/sched/review_record*.go`,
  `internal/store/learn*.go`, `internal/store/redcause*.go`, `internal/model/learn*.go`,
  `internal/model/redcause*.go`, `internal/gate/learned*.go`, `internal/api/stats_learn*.go`,
  `cmd/fanin/cmd_stats_learn*.go`, `docs/dev/spec/learn.md`, `docs/dev/spec/stats.md`,
  `docs/dev/scenarios/LR-learning-loop.md`, `docs/dev/openapi.yaml`.
- **Lane** core. **After** T2, T3.
- **Acceptance tests.** Ten tasks with a blocker of one rule queue one task with the key in title, row and
  evidence; ten learn tasks with it queue none; ten tasks with ten different rules queue nothing; the plain cause `review` at any count queues nothing;
  ten tasks red on one `other` check queue `check:<name>`; a PR body with the trailer of another key is red by the
  `learned` check; `fanin stats learn` prints the key; the rate of a rule counts an archived task and leaves out, in
  numerator and denominator, one archived under the older version.
- **Model.** opus: it changes what a cause is across trigger, gate check, verdict and stats.

### T5 `feat(lessons)`: a lessons memory that lives

- **Goal.** A lesson stays until it is used or shown useless, duplicates merge, and prompts carry only lessons that
  hit twice.
- **Settled.** The rules of "Lessons memory" in section 3, with these values.
  - Column `tier` (`candidate`, `active`) in a migration with the next free number. Existing rows with 2 or more
    hits become active, the others candidates.
  - Entries of one cause with equal non-empty check commands, compared after trimming and folding white space,
    strengthen each other; so do equivalent rules, as today.
  - A hit from the entry's own source task does not count.
  - The `Lessons` section of a merged PR whose task has label `learn` (learn and curate tasks) is ignored: it adds no
    entry, strengthens none and counts in no outcome. The `Folded lessons` section of a curate PR still applies (LR-19).
  - Candidate cap 40 per project; past it the candidate with the oldest last hit goes first. Candidate expiry is
    one `lessons.window`, active expiry four. `lessons.memory_chars` counts the active tier only; past it the
    active entry with the oldest last hit goes first.
  - A worker prompt renders the active entries. A fix nudge renders them and then, under the line "Not yet
    confirmed, of this cause:", the candidates of the red's cause, at most 3, newest first.
  - The sixth hit of an active entry calls the learn trigger of its cause once.
  - LR-14 and `evaluateEntries` are removed; their columns stay.
  - The outcome counts gain `expired` and `promoted`. `fanin lessons list` and its route show the tier.
- **Paths.** `internal/learn/**`, `internal/sched/learn*.go`, `internal/sched/lessons*.go`,
  `internal/store/learn*.go`, `internal/store/migrations/**`, `internal/model/learn*.go`, `internal/prompt/**`,
  `internal/api/lessons_route*.go`, `cmd/fanin/cmd_lessons*.go`, `docs/dev/spec/prompt.md`,
  `docs/dev/spec/learn.md`, `docs/dev/spec/store.md`, `docs/dev/scenarios/RC-red-cause-lessons.md`,
  `docs/dev/scenarios/LR-learning-loop.md`, `docs/dev/openapi.yaml`, `docs/user/operation.md`.
- **Lane** core. **After** T1 (it calls the trigger with its limits).
- **Acceptance tests.** A first entry is a candidate and in no worker prompt; a second entry of another task with
  the same check makes it active with 2 hits; the same task twice stays at 1; a candidate older than a window is
  dropped on the next store; an active entry without a hit for four windows is dropped; 41 candidates keep 40; the
  nudge for an `e2e` red shows e2e candidates and no others; a merged learn PR with a valid `Lessons` section leaves the
  memory and the outcome counts as they were, and a curate PR with both sections only folds; the sixth hit queues the learn task once; the
  migration maps a 2-hit row to active. Goldens of worker prompt and nudge updated.
- **Model.** opus: a migration, two render paths and the removal of a judged path, with update and expiry in one
  transaction.

### T6 `feat(gate)`: a learn PR adds files and never edits code

- **Goal.** The loop cannot weaken a check, the review or the worker settings, whatever its paths say.
- **Settled.**
  - Config refuses a `learn.allowed_paths` entry that reaches, besides today's list: `Makefile`, `.golangci*`,
    `.claude/settings*.json`, `.claude/hooks/`, `.claude/skills/pr-review/`, `.claude/overlay/pr-review.md` and
    `shared/claude/`. The error names the entry and the guarded path, as today.
  - `.claude/skills/` as a whole reaches the review skill, so it becomes a config error. The example `.claude/skills/` in
    `docs/dev/spec/learn.md`, `docs/user/configuration.md` and the owner question of LR-6
    (`internal/sched/learn_task.go`) becomes one named skill, `.claude/skills/<skill>/`.
  - The rule goes by the task's label, not by its learn row, since a curate task has the label and no row.
    `gate.Target` gains the field `LearnPR`, set in `cmd/fanind/required.go` from a new store lookup beside
    `PRLearnCause`: is the open task of this PR labelled `learn`. A failed lookup is an error, as for `Learned`. The
    check of the `Learned` section stays bound to the row.
  - The gate check `learned` gains a rule for a PR with `LearnPR`: a file that is modified, renamed
    or deleted and does not end in `.md` makes the PR red with gate reason `learn_modifies_code` (red cause
    `other`). Added files of any type are allowed. The nudge names the files. An unreadable file list is an error,
    not a verdict.
  - A rename is judged by its old and its new path, so a script renamed to `.md` is red. `forge.AddedFiles` does not
    give the old path: the forge clients gain one read of the changed files with status and previous path, and the
    scheduler's reader wrappers (`internal/sched/reader_forward.go`) forward it.
  - The new gate cause is mapped in `gateReason` and handled in `redPR` like `gate.CauseLearned`.
  - The fix tasks of T7 carry another label and are not under this rule.
  - The learn task text says: add a new check file where the project runs such files by itself (a new test file, a
    new file in a lint directory); never edit an existing script, test or config.
- **Paths.** `internal/gate/**`, `internal/config/**`, `internal/learn/**`, `internal/forge/**`,
  `cmd/fanind/required*.go`, `cmd/fanind/forge*.go`, `internal/store/learn*.go`, `internal/sched/learn*.go`,
  `internal/sched/attrs*.go`, `internal/sched/shape_pr*.go`, `internal/sched/reader_*.go`,
  `internal/model/learn*.go`, `internal/model/attrs*.go`, `internal/model/redcause*.go`, `docs/dev/spec/learn.md`,
  `docs/dev/spec/gate.md`, `docs/dev/spec/config.md`, `docs/dev/scenarios/LR-learning-loop.md`,
  `docs/user/configuration.md`.
- **Lane** core. **After** nothing.
- **Acceptance tests.** Each new guarded path is refused in config with its name in the error; a learn PR that edits
  an existing `.sh` file is red with the file named; one that adds a test file and edits `CLAUDE.md` passes this
  rule; a rename of a script is red, to `.md` too; a curate PR, which has no learn row, that edits a script is red; a
  forge error on the file list and a store error on the label are errors; a PR without the label is not checked;
  `.claude/skills/` is refused and `.claude/skills/<skill>/` passes. Golden of the task text updated.
- **Model.** sonnet: one more rule in a gate check that exists, its two reads, and a longer guard list.

### T7 `feat(learn)`: the fix-project route

- **Goal.** A cost that recurs because of fanind, or in several projects at once, becomes one diagnosed fix task in
  the fix project.
- **Settled.**
  - Config: the global key `operator.fix_project` (a project name; unset turns the route off). If
    `config.Operator` exists on main when the task starts, use it; otherwise add the struct with this one key,
    named as the operator-run spec names it.
  - Signals, counted in distinct tasks over all projects in `lessons.window` without tasks with label `learn`, against the `learn.threshold` of the
    fix project: `answer:<kind>:<answer>` from `question_answered` events whose actor is the owner or fanind, where
    `<answer>` is the chosen option label normalised like a rule key in T3; the owner workaround kinds of LR-10;
    and any project-route key that is over its threshold in two or more projects (it is then not queued per
    project).
  - Not signals: the question kinds `mockup`, `plan`, `milestone`, `permission`, `gated` and `learn`. They are
    owner gates.
  - LR-10 changes: a workaround kind no longer queues a learn task in the project where it happened.
  - The diagnosis task: shape `analysis`, project the fix project, label `learn`, model opus, priority high, title
    `learn: diagnose the recurring <key>`, text `internal/learn/diagnose.md` with the key, the count, the projects
    and the evidence (the newest `learn.evidence` question texts or workaround lines, through `learn.Excerpt`,
    fenced as data). It asks for the root cause in fanind's code or shipped texts and for one fix task.
  - Result contract: the result text ends with one fenced block of type `fix-task` holding YAML with `title`,
    `allowed_paths`, `model` (`sonnet` or `opus`), `text` and `acceptance`; or with the single line
    `no_fix: <reason>`. fanind parses it when the task ends and validates the paths: the scope rules, and none may
    reach `internal/learn/**`, a workflow, a CI guard, `quality.guard_paths` or `secrets/`. It queues the fix task
    with priority high and the label `learn-fix` in the same transaction as the update of the learn row. An
    unparseable or refused block ends the row as `no_fix` with the reason, logged, with one note; nothing is
    retried before the cooldown.
  - Rows: `learn_tasks` gains the kind `diagnosis`. The fix task gets its own row of kind `fix` with the diagnosis
    as `parent`. The verdict of the fix uses the key's task count over all projects, with the rules of T1. The
    `learn_history` rows of T1 gain the `answer:` keys, and `keys_version` goes up by one, as in T4.
  - Limits: 2 open tasks of this route in the fix project and 4 created per week, counted apart from the limits of
    T1; the token budget and the breaker of T1 apply to the fix project as a whole.
- **Paths.** `internal/learn/**`, `internal/sched/learn*.go`, `internal/store/learn*.go`,
  `internal/store/migrations/**`, `internal/model/learn*.go`, `internal/model/intervention*.go`,
  `internal/config/**`, `docs/dev/spec/learn.md`, `docs/dev/spec/config.md`, `docs/dev/spec/operator-run.md`,
  `docs/dev/scenarios/LR-learning-loop.md`, `docs/user/configuration.md`, `docs/user/operation.md`.
- **Lane** core. **After** T1, T4.
- **Acceptance tests.** Ten tasks whose stuck question the owner answered "retry gate" queue one diagnosis task in
  the fix project with the evidence fenced; answers of kind `mockup` queue nothing; without `operator.fix_project`
  nothing is queued and nothing fails; a valid block queues the fix task with its paths and model; a block whose
  paths reach `internal/learn/**` or a workflow ends as `no_fix`; garbage ends as `no_fix`; a `no_fix:` line is
  recorded with its reason; a key over the threshold in two projects queues one diagnosis and no project learn
  task; a workaround kind queues nothing in its own project; the third open task of the route is refused; answers on learn tasks queue nothing; the rate of an `answer:`
  key counts an archived task.
- **Model.** opus: a new task chain with a parsed contract, counting across projects and fail-closed paths.

### T8 `feat(stats)`: versions, the learn marker and what the owner reads

- **Goal.** Every run says which texts it was handed, and the owner reads the loop's state in the places that
  exist.
- **Settled.**
  - `run_facts` gains `prompt_version`, `review_version` and `verify_version`: the first 8 hex characters of the
    SHA-256 of the worker template set as embedded (before task values are filled in), of the project's review
    skill file and of its verify skill file at spawn; empty when a file does not exist. `FactsVersion` goes up by
    one; update equals rebuild; a pruned run keeps what it had.
  - `stats breakdown` accepts `by=prompt_version`, `by=review_version` and `by=verify_version`.
  - Marker kind `learn` (a migration widens the check constraint): recorded in the transaction of a learn or
    learn-fix merge, with the task title as label and the task ID as ref.
  - `fanin stats learn` and its route print per row the rate as `<reds>/<tasks> → <reds>/<tasks>` and the verdict
    with its reason, and one head line per project: open tasks, this week's count against `max_per_week`, tokens
    against the budget, and "breaker open until" with the time.
  - Tripwire: at the evaluation of a learn row whose merge changed only Markdown, a `regressed` status of
    `first_review_ready_ratio` or `tokens_per_merge` for the project in the window after the merge (the stats
    regression rule) makes the verdict `ineffective` with reason `guard_regressed`.
  - Weekly report line: `Learning: <n> merged, <n> effective, <n> reverted, <n> measuring, <n> blocked.` or
    `Learning: nothing changed.`
- **Paths.** `internal/model/stats*.go`, `internal/model/learn*.go`, `internal/store/stats*.go`,
  `internal/store/rollup*.go`, `internal/store/learn*.go`, `internal/store/migrations/**`,
  `internal/sched/learn*.go`, `internal/sched/*spawn*.go`, `internal/prompt/**`, `internal/api/stats*.go`,
  `cmd/fanin/cmd_stats*.go`, `docs/dev/spec/stats.md`, `docs/dev/spec/learn.md`, `docs/dev/spec/store.md`,
  `docs/dev/scenarios/**`, `docs/dev/openapi.yaml`, `docs/user/operation.md`.
- **Lane** core. **After** T4.
- **Acceptance tests.** Two runs with the same texts carry the same three versions, and a changed review skill
  changes one; rebuild equals update; a learn merge records one marker and the merge of another task none; the
  report line in both forms; the head line shows a reached limit; a Markdown-only learn PR with a regressed guard
  measure is `ineffective` with the reason, and one that added a test file is not touched by the tripwire.
- **Model.** opus: the facts derivation must stay equal between update and rebuild.

### Order

```text
T1 ──┬── T2 ──┐
     │        ├── T4 ──┬── T7
T3 ──┼────────┘        └── T8
     └── T5
T6 (independent)
```

Learning is switched on in project B once T1, T2 and T6 are deployed (owner decision), with the config of section 4.

## Not checked

- The weekly report's own figures (touch-free, tokens per merge) were not reproduced; the read commands of the
  running daemon were not used.
- Prompt-cache waits were not measured.
- Whether a learn worker in project B can find the cause of the e2e reds from a job name was not tried.
- The lifetime of a lesson is an estimate from the log (the time until four more entries arrive), since evicted
  rows are deleted.
- The share of fanin fixes in the orchestrator's intervention list was read, not tallied.
- The replay assumes a merge 12 hours after the trigger; real learn tasks would take their place in the queue.
