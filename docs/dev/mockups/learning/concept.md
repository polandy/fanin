# Learning: fanin improves itself from its statistics

Placed by the [target of the whole web UI](../ui-target/concept.md) (approved 2026-12-22): there is no Learning view; what the owner reads is the list "Changes, and whether they helped" of `#report`, and a learning that needs the owner is an Inbox item. Where this text names another place, tab, menu or word, the target wins.

Status: concept and mockup; the Learning view is not built. The loop design (sections 1 to 3), the API sketch and the task list below are replaced by
the [learning loop concept](../../concepts/learning-loop.md) of 2026-12-22, which is built on measured history. The
Learning view (section 4) and the mockup stay the target of a later view.
Mockup: [`index.html`](index.html) (one self-contained file, no external requests; desktop and phone, light and dark).
Builds on the [stats spec](../../spec/stats.md) (facts, targets, markers, compare), the
[quality spec](../../spec/quality.md) (review findings, lessons with decay, promotion to checks, guard), the
[prompt spec](../../spec/prompt.md), [shared skills](../../claude-shared.md), the owner-intervention log
([owner spec](../../spec/owner.md), OA-52) and the [UI spec](../../spec/ui.md).

Owner request of 2026-12-13: fanin learns from its statistics and optimises what it hands to workers (worker prompt,
`/pr-review`, the other skills, model and effort), automatically, and the owner sees all of it.

## The loop in one paragraph

Once a day fanin reads its stats per project, task shape, model and skill version. A measure that is off by more
than noise, on enough samples, is a **signal**. For a signal fanin queues one **learn task**; its worker writes one
small change with a stated, measurable **hypothesis** and opens one **learn PR**, which passes the normal gate and
merges on green. The merge sets a **stats marker**. fanin then compares the target measure before and after the
marker and **keeps**, **adjusts** (once) or **reverts** the change, with the numbers. Each of these steps is one row
of the Learning view, and one line of the weekly report sums the week.

There is one record for all of it, the **learning**: signal, hypothesis, change, PR, marker, measured effect, state.
It is not a second learning system: lessons, red causes, review findings and owner interventions stay what they are
and become the *signal sources* of this loop; markers and compare stay the *proof*.

## What exists and what this adds

| Exists (built or queued) | Role in the loop | This concept adds |
|---|---|---|
| Stats facts, targets, `regression {relative, min_sample}` | measures and the noise rule | the dimensions shape, model and skill version; four measures (see Signals) |
| Markers and `stats/compare` (M12) | proof | marker kind `learn`, compare scoped like the signal, an after window that ends on samples |
| Review findings and lessons with dates and decay (QL-25 to QL-31, built) | signal source; short-term memory in the prompt | a lesson that keeps hitting becomes a durable change with proof |
| Recurring red causes as a checklist (RC-1 to RC-6, PR #557) | signal source (`red_causes`) | a cause that stays on top after the checklist is a signal |
| Structured lessons from fix rounds (queued) | evidence handed to the learn task | nothing new: the learn task reads them |
| Durable learn fixes (queued) | the change | it becomes the learn task of this loop, with a hypothesis and a learnable path |
| Effectiveness check of a learn fix (queued) | the verdict | defined here: windows, rules, revert |
| Curate task (queued) | upkeep | defined here: budget, retire, merge |
| Owner-intervention log (OA-52, built) feeding learn tasks (queued) | signal source | one signal type among the others |
| Promotion of `compiler`/`check` lessons to checks (QL-7) | stays as is | not part of this loop: a check is better than any prompt text |
| Guarded paths (QL-6) | hard limit | learn tasks can never touch them |

## 1. Signals

A signal is `{measure, scope, value, reference, samples}`. The scope is project plus any of shape (`pr`, `analysis`,
`decision`, `plan`), model and skill version. fanin evaluates on the first stats update of a UTC day, over the last
14 days against the 14 days before.

| Measure | Source | Fires when | Typical change |
|---|---|---|---|
| `first_review_ready_ratio` | built | below its target, or regressed | lesson, worker prompt part, pr-review text |
| `fix_rounds_per_merge` | new, from `gate_verdict` reds per merged task | above 1.0, or regressed | lesson, prompt part |
| `red_causes` by kind | PR #557 | one cause has at least 25 % of the reds and at least `min_sample / 4` reds | lesson line, prompt part, project instruction |
| `reruns_per_merge` | new: runs after the first plus re-gates (`runs_per_merge`, nudge kinds) | regressed | prompt part, effort |
| `real_questions` | built | regressed, or the same question class 3 times | project instruction |
| `owner_interventions` by kind | built (OA-52) | the same kind 3 times in one project | project instruction, plan prompt part |
| `tokens_per_merge` | built; budgets per project, shape and model in PR #618 | above its target, or regressed | skill text, model or effort |
| `cache_loss_tokens_per_merge` | PR #619 | regressed | prompt part order, effort |
| `state_time_p85` by state | new, from the state timeline (`working_seconds`, `gating_seconds`, queued, owner wait) | above the state's budget (`state_budgets`) | skill text (review), model |
| lesson hits | built (QL-25) | a prose lesson (`verify`, `review`, `human`) reaches `promote_after` hits twice in a row after decay | durable lesson |

"Regressed" and "enough samples" are the stats rules, not new ones: worse than the reference by more than
`stats.targets.regression.relative` (20 %), with at least `min_sample` (20) samples on both sides.

Noise rules, all of them required before a signal turns into a task:

- **Samples.** Both windows hold `min_sample` samples in the signal's scope. A scope that is too small is widened one
  step (drop the skill version, then the model, then the shape); a project that is still too small produces no
  signal. Count signals (same kind 3 times) need no window.
- **Sustained.** The signal is present on two evaluations in a row.
- **One experiment per measure.** A project runs one learning per target measure at a time and at most
  `quality.auto_task_limit` (3) learn tasks in all. A second signal waits and says so.
- **Cool-down.** After a revert the same signal waits 30 days, so fanin does not retry the same idea weekly.
- **No infra.** `infra` and `other` reds (RC-4) and legacy facts never fire.

Every evaluated signal is listed in the view with its numbers and its status (below threshold, too few samples,
waiting, cool-down, acted), so the owner sees what fanin looked at and left alone.

## 2. Changes fanin makes by itself

Every learnable thing is a file in the project's repository, so a change is a diff, a PR, a gate verdict and a
`git revert`. fanind reads the files from `origin/<base>` at spawn.

| Kind | File | Scope |
|---|---|---|
| `lesson` | `.fanin/learned/lessons.md`: one line per durable lesson, with its learning ID | project |
| `instruction` | the project's `CLAUDE.md` (one section, `## Learned`) | project |
| `prompt` | `.fanin/learned/prompt/<part>.md`: text appended to a learnable part of the worker, plan or nudge prompt | project |
| `skill` | the project's overlay of a shared skill (`.claude/overlays/<skill>.md`, learnable slots only), rendered to `.claude/skills/<skill>/SKILL.md` | project |
| `model` | `.fanin/learned/model.yaml`: model and effort per task shape, within the models the operator config allows | project |

A change to fanin's own templates or to a shared base skill is a learn PR in the fanin repository and follows that
repository's merge rule.

**Versions.** A skill version is the short content hash of the rendered text a run was handed, shown with a counter
per skill and project (`pr-review v14`). The worker prompt, the review skill, the verify skill and the model rule
each have one. Every run records the versions it used (`run_facts`), so each measure can be read per version.

**The learn task.** One task, shape `pr`, title `learn: <what>`, queued by fanind with the signal, its numbers, the
evidence (fix-round lessons, the review findings or red causes behind it, the interventions) and the kind it may
use. Its `allowed_paths` are the learnable files of that kind and nothing else, so the push guard refuses any other
file. The PR body carries the hypothesis in a fixed block: target measure, scope, expected direction, the minimum
effect and the guard measures. A learn PR without a readable hypothesis block is red (fail closed).

**Merge.** The normal gate: checks, review, then auto-merge on green (owner rule: no owner go).

**Hard limits.** A learn task never touches, and its review refuses, anything that loosens a guard:

- `guard_paths`, CI workflows, the mirror, lint and coverage settings, baselines and exception lists, hooks,
  `settings.json` and permissions, anything under `secrets/`;
- the fixed parts of a prompt or skill: hard limits, the owner-input rule, the report instruction, the status line,
  the review's verdict and findings contract, "never merge", "no flaky tests". Only parts and slots marked learnable
  can change, and a learned text is appended to them, never a replacement of fixed text;
- size: learned text per project stays within a byte budget (the lessons budget rule), so learning cannot grow the
  prompt without end; `tokens_per_merge` is a guard measure of every learning.

When the best answer to a signal lies behind a hard limit (the coverage floor is the top red cause), fanin opens no
PR. The learning goes to the owner as one item in Needs you, with the signal, the numbers and options; it stays in
the view as `needs you`.

## 3. Proof

- **Marker.** The merge of a learn PR records a marker of kind `learn` with the learning's ID as `ref`, at the merge
  time. A revert records one too. The Stats view shows them like release and config markers.
- **Windows.** Before: the 14 days up to the marker. After: from the marker until the scope has `min_sample` samples
  of the target measure, at most 28 days. Both sides use the signal's scope (project, shape, model) and compare runs
  by skill version where the change is a skill or prompt, so a run that started before the merge counts as before.
- **Verdict**, taken when the after window closes:

| Result | State | What happens |
|---|---|---|
| target measure better by at least the minimum effect (default 10 %), guards within noise | `kept` | the learning closes; the change stays |
| better, but below the minimum effect, first round | `adjusted` | one follow-up learn PR on the same learning; a new marker and a second window |
| within noise (5 %, `COMPARE_NOISE`), or below the minimum effect in round two | `reverted` | a revert PR through the gate, auto-merged; cool-down |
| worse, or a guard measure regressed | `reverted` | the same, at once |
| the window ended without enough samples | `reverted` | "not proven": no proof, no change |

- **Early stop.** From half the samples on, a guard measure (`first_review_ready_ratio`, `ci_red_ratio`,
  `tokens_per_merge`, `cycle_time_p85`, `real_questions`) that regressed by the stats rule reverts the change without
  waiting.
- **Confounders.** A release or config marker inside either window, and a shift of the project mix, are named on the
  verdict ("fanind 0.42 released during the after window"). The verdict still stands; the owner sees the caveat.
- **Evidence.** The verdict stores the compare answer it was taken from. A revert PR's body quotes it.
- **Upkeep (curate).** Weekly, per project: a kept learning whose text no longer applies (the rule became a check,
  the lesson has not hit for `lesson_decay_weeks` and its measure is on target) is retired by a learn PR of its own;
  overlapping lines are merged. Curating is itself a learning with the hypothesis "no measure gets worse".

No change without a hypothesis: the learn task cannot report `done_pr` without the block, and a learning without a
marker never reaches `measuring`.

## 4. Transparency

### States

| State | Meaning | Colour token (always with its word) |
|---|---|---|
| `queued` | signal fired, learn task queued or running | `--s-queued` |
| `in PR` | learn PR open at the gate | `--s-gating` |
| `measuring` | merged, marker set, after window open (round 1 or 2) | `--s-running` |
| `kept` | proven | `--s-ready` |
| `reverted` | not proven or worse; the revert is merged | `--s-queued` with ↩: a revert is the loop working, not a failure |
| `needs you` | behind a hard limit; the owner decides | `--s-owner` |

### The Learning view (`#learning`)

Desktop: a fifth nav entry, Pipeline · Decisions · Stats · **Learning** · Hosts. Phone: no sixth tab; a "Learning"
row on Now ("2 measuring · 1 reverted this week") and a link in Stats open it as a page with "← Now".

- **Head.** Title, one sentence ("What fanin changed by itself, why, and whether it helped"), the project filter of
  the Stats view (same buttons and colours).
- **Four counters** in the Stats headline-card style: Measuring, Kept, Reverted (both over 30 days), Needs you. A
  click filters the list. Below: "6 decided in 30 days: 4 kept, 2 reverted".
- **Three sections**, a button group with `aria-pressed` like the range switch:
  - **Changes**: one row per learning, newest first, `needs you` on top. A row reads state, kind, the change as one
    sentence, project, the target measure as "before → after" with `n=`, the PR and the age. A measuring row shows
    its progress ("14 of 20 runs").
  - **Skills**: one card per versioned text (worker prompt, pr-review, verify skill, plan prompt, model rule) per
    project: current version, runs on it, its key measure, and the version history with the learning that made each
    version.
  - **Signals**: every evaluated signal with value, reference, samples and status, so the idle cases are visible too.
- **Detail** (drawer from 1100 px, page below, the rule of the stats drill-down; `#learning/<id>`), top to bottom,
  in the order of the owner's questions:
  1. **Why**: the signal as a sentence with its numbers and scope, and "Open in Stats" (`#stats/<measure>?…`).
  2. **Hypothesis**: target, minimum effect, guards.
  3. **What changed**: kind, file, version `v13 → v14`, the PR link, and the diff (added and removed lines carry
     `+` and `−`, not only colour).
  4. **Effect so far**: the target measure per day before and after the marker (a small chart with the marker and
     the target line), the compare table Measure | Before | After | Change with `n=` per side, the guards, caveats,
     and for a measuring learning the progress and when the verdict is due.
  5. **History**: signal, task, PR, merge and marker, verdict, revert PR, each with its time.
  6. **Owner actions**, each through the one confirmation: "Revert now" (measuring or kept) and "Pause learning in
     <project>". A `needs you` learning shows its options instead.
- **States of the view.** Loading skeleton; "Nothing learned yet: fanin needs 20 finished tasks per project before
  it changes anything" with the samples so far; a read error with Retry (fail closed).
- **Links.** Stats markers of kind `learn` link to the learning; the detail links to the Stats drill-down and to the
  compare card with the marker preselected; a learn task's page links to its learning.

The view follows the UI rules: the type scale and tokens of `style.css`, 44 px targets on touch, no sideways scroll
at 390 px, system/dark/light theme, no state by colour alone, times as relative text with the absolute time as
title. A Stats v2 concept has not landed on `main`; the view reuses the Stats classes of today (`stats-kpi`,
`stats-compare-table`) and follows that concept when it lands.

### Weekly report

`fanin stats report` gets one line, built from the same API answer as the view:

```
Learning: 2 merged, 1 kept, 0 reverted, 2 measuring, 1 needs you. Best: first review ready 41% -> 66% (fanin, lesson L-031).
```

Without a learning in the range: `Learning: nothing changed.`

## Variants considered

1. **Learned values in the store or in `fanin.yaml`** instead of files in the project repo. Quicker to apply, but
   then a change has no PR, no review, no diff the owner can read and no `git revert`. Dropped: the owner asked for
   one learn PR per change.
2. **A/B: alternate two skill versions per run** instead of before/after windows. Statistically stronger, since both
   arms see the same days. Dropped for now: it doubles the versions in flight, splits small samples in two and breaks
   the prompt cache between runs. The version dimension on runs keeps this door open.
3. **Propose only, the owner approves each change.** Safe but not automatic; it adds an owner item per change, which
   the owner asked to avoid. Kept only for what lies behind a hard limit.
4. **Keep on "not worse".** Every unproven text would stay and the prompt would grow. Dropped: no proof, no change.
5. **A sixth phone tab.** The tab bar is full at five; Learning is read weekly, not hourly. It is a row on Now.

## API sketch (for the tasks below; no route exists yet)

- `GET /api/v1/learn?project=&state=`: the learnings with signal, hypothesis, change, PR, marker, effect and state,
  plus the counters. `GET /api/v1/learn/{id}` adds the diff, the compare answer and the history.
- `GET /api/v1/learn/signals`, `GET /api/v1/learn/skills`.
- `POST /api/v1/learn/{id}/revert`, `POST /api/v1/projects/{p}/learn/pause` (owner only).
- `stats/compare` takes `measure`, `shape`, `model` and `skill`; `stats/breakdown` takes `by=shape|model|skill`.
- Config: `learn: {min_effect: 0.10, max_window: 28d, cooldown: 30d}` per project; samples and noise come from
  `stats.targets.regression`. A project without `learn` learns nothing.

Scenario area: `LR` (learn), written with each task.

## Implementation tasks

Each is one PR, in this order. "Extends" and "replaces" name the queued learn tasks.

| # | Task | Model | Why that model | Queued task |
|---|---|---|---|---|
| 1 | `feat(stats)`: skill, prompt and model-rule versions on runs (`run_facts`), `by=shape\|model\|skill` and the same filters on summary and compare | opus | touches the pure derivation and the facts version; update must equal rebuild | new |
| 2 | `feat(stats)`: measures `fix_rounds_per_merge`, `reruns_per_merge`, `state_time_p85`; `cache_loss_tokens_per_merge` on top of PR #619 | sonnet | follows the pattern of the existing measures | extends the cache-loss report (#619) |
| 3 | `feat(stats)`: marker kind `learn`; compare by measure and scope, after window that ends on samples | sonnet | small, well-specified extension of M12 | new |
| 4 | `feat(learn)`: signal evaluation (`internal/learn`, pure), the noise rules, `learn` config, `GET /learn/signals`; no action yet, so it runs in shadow | opus | the thresholds and scope widening need care; wrong rules cause useless changes | replaces the triggers of "recurring red causes" follow-ups and of "owner-intervention log feeding learn tasks" |
| 5 | `feat(prompt)`: learned overlay `.fanin/learned/` at spawn (lessons, prompt parts), learnable against fixed parts, byte budget | sonnet | template work pinned by golden files | extends "lessons with dates and decay" (durable lessons beside the decaying ones) |
| 6 | `feat(skills)`: learnable slots in skill overlays and the version stamp | sonnet | extends the shared-skill renderer | new |
| 7 | `feat(learn)`: the learning record and its states; the learn task with evidence, hypothesis block and learnable `allowed_paths`; hard-limit cases go to the owner | opus | state machine, gate and scope interplay, fail-closed paths | replaces "durable learn fixes"; extends "structured lessons from fix rounds" (they are the evidence) |
| 8 | `feat(learn)`: verdict: kept, adjusted, reverted; early stop; revert PR; cool-down | opus | the proof logic; every branch needs a failure path | replaces "effectiveness check of a learn fix" |
| 9 | `feat(api)`: `GET /learn`, `/learn/{id}`, `/learn/skills`, owner commands revert and pause | sonnet | routes over existing rows | new |
| 10 | `feat(ui)`: Learning view, desktop and phone, render fixtures; markers in Stats link to it | opus | a full view with drawer, three sections and render checks | new |
| 11 | `feat(stats)`: the weekly report line | sonnet | one line from one API answer | new |
| 12 | `feat(learn)`: weekly curate (retire, merge, budget) as a learning | sonnet | reuses tasks 7 and 8 | replaces "curate task" |
| 13 | `feat(learn)`: model and effort per task shape (`model.yaml`) with cost and quality as paired measures | opus | two-sided hypothesis (cheaper must not mean worse) | extends the measured token budgets (#618) |

Tasks 1 to 4 change nothing a worker sees: fanin only measures and lists signals. The first automatic change is
possible after task 8.

## Decisions (self)

1. Learned values are files in the project repo, not store rows or operator config (variant 1). Important: it adds
   a directory to each learning project.
2. Unproven changes are reverted, including "too few samples" (variant 4).
3. One adjust round, then revert.
4. One running learning per project and target measure.
5. Phone: no new tab; a row on Now (variant 5).
6. `reverted` is drawn neutral, not red.
7. Skill version: content hash, shown with a counter.
8. Owner actions in the view: "Revert now" and "Pause learning"; nothing else, since the loop is automatic.
9. Scenario area `LR`, because `LN` is taken by lanes.
10. The queued learn tasks are named as the owner named them; a worker cannot read the task queue, so the table
    cites no task IDs for them.
