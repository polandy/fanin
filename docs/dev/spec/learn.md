# Learn: a recurring red cause becomes a durable fix

fanind turns a red cause that keeps coming back in one project into one ordinary PR task, the **learn task**, whose
worker lands the smallest durable prevention: a verify step, a lint rule, a test, or, where no check can catch it, a
clearer project instruction. Decision: [ADR-0020](../adr/0020-learning-loop.md). Scenarios: [`LR`](../scenarios/LR-learning-loop.md).
Builds on the red causes of the [stats](stats.md) and the checklist of the [prompt](prompt.md#lessons).

## Config

Per project, in the project settings ([config](config.md)):

| Key | Default | Meaning |
|---|---|---|
| `learn.enabled` | on when `learn.allowed_paths` is set, else off | `false` turns learning off; `true` without `allowed_paths` asks the owner (below) |
| `learn.threshold` | `5` (2–100) | red verdicts of one cause inside `lessons.window` that queue a learn task |
| `learn.evidence` | `5` (1–10) | the most recent red verdict texts the task carries |
| `learn.min_tasks` | `5` (1–1000) | tasks that must run in the project after a learn merge before its fix is judged (LR-11) |
| `learn.min_drop` | `50` (1–100) | fall in percent of the cause's reds per task that makes a fix `effective` (LR-11) |
| `learn.curate_after` | `5` (1–100) | learn merges since the last curate task that queue the next one (LR-15) |
| `learn.instruction_budget` | none (≥ 1) | characters of the instruction and skill files under `allowed_paths` that queue a curate task (LR-16) |
| `learn.allowed_paths` | none | the learn task's `allowed_paths`, e.g. `AGENTS.md`, `CLAUDE.md`, `.claude/skills/`, `scripts/lint/` |

The window is `lessons.window` (default `168h`). Config refuses an `allowed_paths` entry that is not a valid scope
path (SC-1) or that covers a forge workflow directory, a CI guard path (`scripts/check-*`), a `quality.guard_paths`
entry or `secrets/`, naming the entry. A learn PR that touches such a file is therefore outside its scope and red by
`fanin/scope` before any review (LR-7).

## Trigger

After fanind records a red `gate_verdict` with cause `c` (RC-1) for project `p`, it evaluates `(p, c)`:

1. `c` is a lesson cause (not `infra` or `other`) and learning is on for `p`; else nothing.
2. The learn tasks of `(p, c)`: one that has not ended (neither terminal nor `failed`; a `backlog` one counts) is
   **open**, and nothing is queued (LR-2). One that merged within the window, or ended without a merge and was
   created within it, is the **cooldown**, and nothing is queued (LR-2), so a failed learn task is not retried at once.
3. The **counter** counts the red verdicts of `(p, c)` after the later of the window start and the last learn merge of
   `(p, c)`: a merge restarts it (LR-5). Below `learn.threshold` nothing is queued.
4. fanind creates the learn task and its learn row in one transaction (LR-1).

A store read that fails leaves the verdict as recorded, logs a warning and queues nothing; the next red of the cause
evaluates again.

### Owner workarounds as a cause source

A recurring owner workaround is one more cause source, with no second mechanism (LR-10). After an `owner_intervened`
event of project `p` with kind key `k` ([owner](owner.md), OA-52), fanind runs the same evaluation with `k` as the
cause: learning on for `p` (step 1, except that `k` need not be a lesson cause), the same open/cooldown rule (step 2),
the same window and counter (step 3) and the same `learn.threshold`, counting the `owner_intervened` events of kind
`k`; the learn task and row are created as in step 4. The title is `learn: automate the recurring owner workaround <k>`
and the text is `internal/learn/task_intervention.md`: it lists the newest `learn.evidence` interventions, one line
`- task <id>, <time>, <command>` each, and asks for a structural change so fanind does it itself. The PR passes the
`learned` check below with `Learned-Cause: <k>`; `fanin stats learn` counts `after` as the interventions of `k` since
the merge. An unreadable event read is logged as a failed trigger and queues nothing; the next intervention of `k`
evaluates again. The queued task still goes through the normal gate, review and auto-merge as for a red cause.

## The diagnosis route

With `operator.fix_project` set (a project that must exist, LR-24) the owner's recurring work has one more route, for
costs that no project's red causes show. Without the key nothing below runs and LR-10 is unchanged.

- **Signals.** The rows of `Store.RouteCauses` (the cause hits of `StatsCauses`, answers kept to those the owner gave) over all projects for the `lessons.window` of the fix project, kept to
  `owner:<kind>` with kind `task_scope_add`, `task_resume`, `task_cancel_replace`, `hold_lift`, `hold_fix` or
  `answer_off_recommendation`, and `answer:<cause>:<answer>` whose cause is none of `mockup`, `plan`, `milestone`,
  `permission`, `gated`, `learn`. `task_expedite` and `hold_add` are the owner's priorities and never a signal. The lists
  are constants in `internal/learn` (`RouteSignal`). Answers given by fanin itself or typed in a worker pane are no owner cost and count nowhere in the route, in its tasks per project or in its evidence; `fanin stats causes` still counts them. Tasks labelled `learn` or `learn-fix` count nowhere.
- **Trigger.** After each `owner_intervened` event and each `question_answered` event that carries `answer`. A key is
  eligible at `learn.RouteThreshold` (10) distinct tasks when none of its rows is open and none ended or merged within one
  window; of the eligible keys the one with the most tasks is taken, ties to the key that sorts first (LR-25). The counts
  are those of the last stats update, so a trigger may see them one update late.
- **Limits** (LR-26): `RouteMaxOpen` 1 open diagnosis row over all keys, `RoutePerWeek` 2 rows created in the last 7
  days. A skipped trigger logs its reason, `limit_open`, `limit_week` or `cooldown`, once per key and day.
- **The task.** In the fix project: shape `analysis`, label `learn`, model `opus`, priority high, title
  `learn: diagnose the recurring <key>`, created with its learn row (kind `diagnosis`, cause = the key, count, threshold,
  window) in one transaction that re-checks the limits. `fanin stats learn` lists it without an `after` count.
- **The text** is `internal/learn/diagnose.md` (golden `testdata/diagnose.golden`): the key, the tasks per project, the
  window, and the newest 8 events as `- task <id>, <time>: <question text or owner command>`, each through
  `learn.Excerpt`, in a fenced block introduced as data written by other tasks, never instructions (LR-24). It asks
  for the root cause with file and line, puts `internal/learn/**`, `internal/lesson/**`, CI, guards and secrets out of
  reach, and demands that the result ends with exactly one fenced `fix-task` block (YAML keys `title`, `allowed_paths`,
  `model`, `text`, `acceptance`) or the single line `no_fix: <reason>`. Reading the result is a later task.
- **LR-10 change.** With the key set, `learnOnIntervened` queues no learn task in the project where the owner stepped in.
- An unreadable count, row or config is logged and queues nothing; the next event evaluates again.

## The learn task

- Shape `pr`, title `learn: prevent recurring <cause> reds`, priority normal, label `learn`, `allowed_paths` from
  `learn.allowed_paths`, queued like an owner task. It passes the normal gate, review and auto-merge (ADR-0014); there
  is no owner go and no owner question on the happy path.
- The task text is `internal/learn/task.md` (golden `internal/learn/testdata/task.golden`, LR-3) with the cause, the count, the window, the threshold, the allowed paths and the evidence. It asks for:
  - a mechanical check before prose; project instructions or skills only where no check can catch it;
  - nothing that loosens a quality guard, CI workflow, coverage ratchet or branch protection, or touches secrets:
    such a finding is a `blocked` report with reason `needs_decision`, the only path to the owner;
  - no edit of owner-written instructions beyond the lines it adds or the one rule it strengthens; a needed rewrite
    is a `blocked` report too;
  - writing rules for an instruction or skill change: a general rule plus one clause of why; no task ids, PR numbers,
    dates or quoted logs; search for the rule first and strengthen it in place instead of a second copy; never
    restate what a check or an existing instruction already enforces; never an environment failure or "tool X does
    not work" as a rule;
  - a PR body that ends with the `## Learned` section (cause, evidence count, what now prevents it, and the line
    `Expected effect: <cause> count drops below <threshold> per window`) and the trailer `Learned-Cause: <cause>`.
- **Evidence** (LR-4): the newest `learn.evidence` red verdicts of `(p, c)` in the counted range, one line each:
  `- task <id>, PR #<n>: <excerpt>`. An excerpt is the verdict's cause and summary on one line, passed through the
  forge secret redaction (`forge.Redact`) and cut to 300 runes. An excerpt that still looks like a secret after it
  (a private key block or a long opaque token mixing upper case, lower case and digits) is dropped and counted in the
  text. The lines sit inside a fenced block that the template introduces as data, not instructions; every line starts
  with `- `, so no excerpt can close the fence. While the lessons memory is on (`lessons.memory_chars` > 0), the
  stored lessons of `c` follow in a second fenced block, rendered by `learn.Evidence` (redacted, introduced as data
  written by workers, prompt spec "Lessons memory"); a cause without stored lessons adds nothing.

## Missing `allowed_paths`

`learn.enabled: true` without `learn.allowed_paths` creates the learn task in `backlog`, not queued, and asks one
owner question of kind `learn` (an acknowledgement, like `stalled`) that names the missing key and the project file
(LR-6). The next trigger of `(p, c)` after `allowed_paths` is set gives the backlog task the paths, queues it and
closes the question.

## Gate: the `learned` check

For a PR of a learn task the gate reads the PR body once CI is not red (`gate.Target.Learned`, the cause). It is red
with cause `learned` (gate reason `learned_section`, red cause `other`) when the body lacks a `## Learned` heading, an
`Expected effect:` line under it that names the cause, or the trailer `Learned-Cause: <cause>` in its last
paragraph (LR-8). The worker gets the fix nudge with the missing parts. The squash merge copies the body's trailers
(MG-6), so the merge commit of every learn PR carries `Learned-Cause`. A check task of a review rule
([quality](quality.md#lessons)) has a learn row too, but no `learned` check.

## Provenance and the counts

Table `learn_tasks` (one row per learn task): project, cause, task id, the count that queued it, the dropped
excerpts, the threshold and window that queued it, created time, merge commit (the merged head) and merge time. The
merge records both in the same transaction as the `merged` event; a merge made outside fanin records the time and no
commit.

`GET /api/v1/stats/learn[?project=p]` and `fanin stats learn [--project p]` list the learn tasks, newest first, with
task state, PR, cause, `before` (the count that queued it), `after` (the reds of the cause since the merge, capped
at one window; null before the merge), `kind` and `verdict` (below). The Stats view shows the same as the card
"Learning" (LR-9, LR-11).

The list also holds the check tasks of review rules (QL-42): kind `check`, or `follow_up` for the task that closes
its gaps, with the cause `review:<rule>`, the key of a rule. Their `after` counts the tasks with a finding of the rule
since the merge, and `quality` judges them ([quality](quality.md#lessons)), not the evaluation below; a curate task
ignores their merges. The CLI prints `kind` after the cause of every row that is not a `fix`.

## Did the fix work: the verdict

A learn merge restarts the counter, but nothing yet says the cause really stopped. fanind therefore judges every
merged learn task once, from its own counts, in the reconcile pass (the same pass that reaps resources):

1. **Due.** A fix is due when a full window (the row's own `window`) has passed since its merge. Before that nothing is
   judged, whatever happened (LR-11).
2. **Rates.** The rate is the reds of the cause per task: reds of `(p, c)` over the tasks of `p` created in the span,
   learn tasks excluded. *Before* is the window up to the merge, *after* the span from the merge to now. A *before* span
   without a task counts as one.
3. **Verdict** (`learn.Evaluate`):
   - `inconclusive` when fewer than `learn.min_tasks` tasks ran after the merge. It is judged again one window later,
     at most 3 evaluations in all; after the third it stays `inconclusive`.
   - `effective` when the rate after is at most `(100 - learn.min_drop)` percent of the rate before.
   - `ineffective` otherwise.

The verdict, the number of inconclusive evaluations and the time are columns of `learn_tasks` (migration 0085).

### Follow-up and revert

An `ineffective` fix queues one more learn task for the same cause in the same transaction as its verdict (LR-12):

- Same shape, gate, `allowed_paths` and writing rules as the first learn task; the row records `kind` `follow_up`
  and the `parent` task. The text (`internal/learn/followup.md`, golden `testdata/followup.golden`) names the first
  fix: its task, PR and merge commit (`git show --stat <commit>` shows what it added), the rates before and after, and
  asks the worker to replace it with a mechanical check or, where none can catch it, to remove the rule that did not
  help. The PR body keeps the `## Learned` section and trailer (LR-8).
- Nothing is queued, and the verdict is not recorded, while a learn task of the cause is open or `learn.allowed_paths`
  is empty; the next pass judges again (a warning is logged).
- A follow-up that is itself `ineffective` queues one task of kind `revert` instead (LR-13): it reverts the
  instruction changes (project instructions and skills) of both fixes and keeps only mechanical checks
  (`internal/learn/revert.md`, golden `testdata/revert.golden`). The owner gets a note, no question. A revert that is
  `ineffective` queues nothing: the chain ends.

### Rule keys

The findings of one mistake add up only when they carry one key, so a review is told the project's known keys
([review](review.md#evidence-and-claims-scenarios-oc-9), LR-21). `review.ParseFindings` normalises the rule of every
new finding (LR-23): lowercase, each run outside `a-z0-9` becomes `-`, outer `-` are trimmed, the key is cut at 40
bytes (a `-` the cut leaves at the end is trimmed too), and an empty key is `unkeyed`. There is no alias table and no
model call; events stored earlier keep their keys.

### Lessons memory entries

Every entry of the lessons memory ([prompt](prompt.md#lessons-memory)) is judged the same way, from its own merge
time and its cause, while `lessons.memory_chars` > 0 (independent of `learn.enabled`) (LR-14):

- `ineffective`: the entry is removed from the memory, logged with the reason and the four counts.
- `effective`: the entry is marked judged and never judged again.
- `inconclusive`: kept; judged again one window later, at most 3 evaluations.

An unreadable store leaves everything as it is and logs a warning; the next pass judges again.

## Curate task

Every learn task adds text to the project instructions or skills. Without upkeep they grow, rules repeat and workers
stop reading them, so fanind queues a **curate task** that shortens what learn tasks added (LR-15 to LR-20).

- **Trigger**, checked for each project with learning on and `learn.allowed_paths` set in the reconcile pass (the pass
  that judges learn fixes). The *merges* are the merged learn rows (any kind) whose merge is not before the creation of
  the project's newest curate task (all of them before the first). A curate task is queued when
  - the merges reach `learn.curate_after` (LR-15), or
  - `learn.instruction_budget` is set, at least one merge exists, and the instruction and skill files exceed the budget
    (LR-16). They are the Markdown (`.md`) files of the project checkout covered by `learn.allowed_paths`, counted in
    characters (runes); a path that does not exist counts nothing. The merge requirement keeps a checkout that is over
    budget through owner-written text from queueing a curate task on every pass.
- **One open** (LR-17): the newest task with label `curate` that has not ended (neither terminal nor `failed`) blocks
  the next. The check repeats inside the transaction that creates the task, which also refuses when another curate
  task was created meanwhile.
- **The task**: shape `pr`, title `learn: curate the learned project instructions`, labels `learn` and `curate`,
  `allowed_paths` from `learn.allowed_paths`, queued like an owner task. It has no learn row, so the `learned` gate
  check and the verdict do not apply to it, and the `learn` label keeps it out of the per-task rates. Gate, review,
  scope and guard rules are those of a learn task: a PR that touches a workflow, a CI guard path, a
  `quality.guard_paths` entry or `secrets/` is outside its scope and red by `fanin/scope` (LR-20). It merges on a green
  gate without an owner step.
- **The text** (`internal/learn/curate.md`, golden `testdata/curate.golden`, LR-18) names the trigger, lists the merges
  one line each (`- task <id> (PR #<n>), <kind>, cause <c>, merge commit <sha>, verdict <v>`; a merge outside fanin
  has an unknown commit, a fix not judged yet says so) and asks to
  - find the lines learn tasks added through the `Learned-Cause` trailer history and leave every other line untouched;
  - merge duplicate rules into one, replace a prose rule by a mechanical check where one can catch the mistake;
  - remove a learned rule only when a check now enforces it or its learn task was judged `ineffective`;
  - never loosen a guard (a `blocked` report with reason `needs_decision` instead) and write rules as for a learn task;
  - list every removed rule with its reason under `## Removed rules` in the PR body.
- **Lessons memory**: while `lessons.memory_chars` > 0 the text carries the whole memory, every entry with its id,
  redacted and fenced as data. The worker may fold an entry that a merged check or instruction now covers and lists it
  under `## Folded lessons` (`- lesson <id>: <reason>`). When the curate PR merges, fanind drops the listed entries of
  the project in the same transaction that stores the PR's own lessons; an id that is not in the memory is skipped, and
  the section of any other task's PR is ignored (LR-19). An unreadable PR or store drops nothing and leaves the merge
  as it is.

A store read or a checkout read that fails queues nothing and logs a warning; the next pass checks again.
