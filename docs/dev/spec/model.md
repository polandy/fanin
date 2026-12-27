# Data model

Status: implemented in `internal/model`. Decision: [concept D6](../concept.md#d6-the-data-model-follows-the-symphony-spec).

fanin's domain types follow OpenAI's Symphony SPEC, pinned at commit
[`be10a1b`](https://github.com/openai/symphony/blob/be10a1b79df723d6d7612b5651c8522704dafb2e/SPEC.md)
(2026-09-15). Section numbers below refer to that version. Rows marked **fanin** have no counterpart in the SPEC.

## Entities

| fanin (`internal/model`) | Symphony SPEC | Notes |
|---|---|---|
| `Task` | §4.1.1 Issue | fanin owns its tasks in the store instead of reading a tracker. `ID` is the dispatch identity (`id`); `Title`, `Prompt` map to `title`, `description` |
| `Task.After` | §4.1.1 `blocked_by` | Hard dependencies: a task is dispatched only after every listed task is `done` (SCENARIOS CH-1) |
| `Task.SupersededBy` | — | **fanin**: the task that replaces a failed or canceled task. `ResolveAfter` follows it from a wait to the chain end, at most `MaxSupersedeHops` (16); a cycle is `ErrSupersedeCycle`, a longer chain `ErrSupersedeTooLong`, never a guess (SCENARIOS CH-17, OA-48) |
| `Task.Shape` (`pr`, `analysis`, `decision`, `plan`) | — | **fanin**: how a task ends (a PR, a report, an owner decision, queued tasks) |
| `Task.OwnerTask` | — | **fanin**: a task the owner named; its project loop ends after its first merge (SCENARIOS PK-6) |
| `Task.Priority` | — | **fanin**: `high`, `normal` (default; `high` when intake gets a `PR`) or `low`; the scheduler starts ready tasks by priority, then tasks with a `PR`, then rank (SCENARIOS CH-6, CH-7, CH-42, OA-20) |
| `Task.Rank` | — | **fanin**: sparse integer (`tasks.rank`, migration 0063), a new task gets the project's max + `RankGap` (1024); orders the queue within a priority, ties by task ID; `task move` sets it (SCENARIOS CH-42, OA-55) |
| `Task.Model()` | — | Owner model, else project model, else picked model (SCENARIOS PK-5); **fanin**. Worker kinds without a model choice (opencode) ignore it in the runtime adapter |
| `Run` | §4.1.5 Run Attempt | `Number` counts from 1 (the SPEC's `attempt` is `null` for the first run) |
| `Run.Slot` | §8.3 concurrency slot | Anonymous slot per project and host (concept C-SLOTS) |
| `Run.Token` | — | **fanin**: the run's report token; a `fanin_report` counts only with the current run's token. Prints and logs as `[redacted]` |
| `Run.Budget` | §4.1.6 token counters | Input, output and total tokens as in the SPEC, plus **fanin** fix rounds, review nudges, stalls, `context_pct` and the nudge-ladder counts `footer_waits`, `continue_nudges`, `secure_nudges` (concept C-BUDGET, AW-11), and the last counted status-line snapshot `SeenInput`, `SeenOutput`; `BillableTokens` (the billable-weighted total the token budget checks, AW-38), `Compactions` and `Compacting` (AW-37); `Budget.Add` sums a `Usage` into it (AW-14) |
| `Result` | §10.4 `turn_completed` / `turn_input_required` | **fanin**: the structured worker report (below) |
| `Event` | §10.4 emitted runtime events | fanin's events are durable store rows, appended in the state change's transaction (concept D3) |
| `Verdict` | — | **fanin**: forge gates (below) |
| `Hold` | — | **fanin**: project holds (below) |
| `Task.Revision` | — | **fanin**: counts the writes of the task row from `model.FirstRevision`; a write at a stale revision is refused (SCENARIOS OA-10) |
| `OwnerQuestion` | §10.5 user input policy | **fanin**: the SPEC fails or auto-answers input requests; fanin parks the task as `needs_owner` |
| `OwnerQuestion.TaskRevision` | — | **fanin**: the task's revision when the question was asked; an answer naming another is stale (SCENARIOS OA-9) |

## Task states

Symphony §7.1 has claim states only (`Unclaimed`, `Claimed`, `Running`, `RetryQueued`, `Released`) and leaves the
rest to the tracker. fanin keeps the whole lifecycle in one table, because it owns the gates and the merge.

| fanin `TaskState` | Symphony | Allowed next states |
|---|---|---|
| `queued` | Unclaimed, RetryQueued | `running`, `canceled` |
| `running` | Claimed + Running | `gating`, `queued`, `needs_owner`, `paused`, `done`, `failed`, `canceled` |
| `gating` | — **fanin** (forge gates) | `running`, `post_merge`, `done`, `needs_owner`, `paused`, `failed`, `canceled` |
| `post_merge` | — **fanin** (post-merge hooks) | `done`, `gating`, `needs_owner` |
| `needs_owner` | — **fanin** | `queued`, `running`, `done`, `canceled` |
| `paused` | — **fanin** (budget spent) | `queued`, `canceled` |
| `failed` | Released (error) | `queued`, `canceled` |
| `done` | Released (terminal) | — |
| `canceled` | Released (terminal) | — |

- `running -> queued` is the SPEC's continuation retry: a spent run hands over to a fresh run.
- `gating -> running` is a fix round: CI or review is red and the worker is nudged.
- `gating -> done` is a merge without a post-merge hook; `post_merge -> done` follows the hook whether it
  passes or fails, since a failed hook leaves a `merge` hold, not a failed task (SCENARIOS MG-4).
- `post_merge -> gating` is the reconciliation pass finding the PR of a stranded `post_merge` task not merged;
  `post_merge -> needs_owner` is that repair's bound (SCENARIOS WD-25).
- Any change not in the table returns an error wrapping `model.ErrTransition`.

## Task phases

A `TaskState` says little about what happens next: `gating` alone covers a PR whose gate was not read, a CI wait,
a review, a go wait, a held merge and a merge in flight. `model.TaskPhase` names one real situation each, and each
phase belongs to exactly one state (`TaskPhase.State()`). The store keeps it in `tasks.phase` (migration 0098),
written with every change of its inputs and checked against the transition table; the scheduler's restart resumes
each open task by it (see [sched](sched-phases.md#resume-by-task-phase-rp-49-to-rp-51); step 2 of 3, arch review E07).

| Phase | State | Situation (`sched.DerivePhase`, first match) |
|---|---|---|
| `backlog` | `backlog` | an idea, never picked |
| `starting` | `queued` | the picker runs for it (a `pick` lease) |
| `queued` | `queued` | waits for a slot, or its spawn never started (SP-20) |
| `gate_fix` | `running` | a worker works on a PR fanin gated before (the loop state's `gated_head` is set) |
| `working` | `running` | a worker works, no gate turn yet |
| `waiting_owner` | `needs_owner` | an owner question is open |
| `merging` | `gating` | a merge in flight (`merging` in the loop state; a `merge` lease alone is none, RP-52) |
| `merge_locked` | `gating` | a merge a hold paused (`held`) |
| `gate_ready` | `gating` | green and ready: the pre-go check runs (phase `checking`, a `pre_go` lease), or the go stands on the ready head |
| `gate_review` | `gating` | fanin's review runs (a `review` lease) |
| `waiting_go` | `gating` | asked head, no go yet (`merge.policy: go`) |
| `gate_wait_ci` | `gating` | a gate read in flight (phase `reading`), a stored gate wait, or a standing go the gate re-reads for |
| `pr_open` | `gating` | a PR whose gate holds nothing yet: the first read, or a read a stop cut off |
| `merge_hook` | `post_merge` | the post-merge hook runs (the `merge` lease is held) |
| `post_merge` | `post_merge` | merged, the hook not running |
| `paused`, `done`, `failed`, `canceled` | the same | as the state |

`sched.DerivePhase(task, loop, leases)` is a pure function of the task row, its loop state (zero without one) and
its leases. The store calls it through `store.Phaser`, which the scheduler installs at the start of `Run`; the same
start backfills every task whose `phase` is empty (the rows before 0098). Every `Tx.CreateTask`, state change,
`SetLoopState`, `DropLoopState`, lease take, end and drop stores the derived phase in its own transaction; each state
change of a transaction is a phase step of its own, and the transaction's last writes are derived once more before
the commit. A store without a phaser (the CLI, a store test) writes no phase. A phase that cannot be read or written
fails the write.

### Phase transitions

`model.PhaseTransitions` is the table, `model.CanTransitionPhase(from, to)` checks it (the same phase always
passes). A change not in the table is refused: the write returns an error wrapping `model.ErrPhaseTransition` (and
`model.ErrTransition`) that names the task, `from`, `to` and the allowed phases, its transaction rolls back, and the
refusal is counted in `fanin_phase_violations_total` (RP-47, RP-49). The step that wrote it fails like any store
error: an event's handler holds its project and is retried after `RetryAfter`, and the `EventAttempts`-th failure
quarantines the event (FP-11, FP-12). A change from an empty phase (a row the backfill has not reached) is not
checked. The edges:

- `backlog` → `queued`, `canceled`.
- `queued`, `starting` → each other, `working`, `gate_fix`, `paused`, `canceled`, `backlog`.
- `working` ↔ `gate_fix`; both → `queued` (handover), `waiting_owner`, `paused`, `done`, `failed`, `canceled`, and
  the gate entries `pr_open`, `gate_wait_ci`, `gate_review`, `gate_ready`, `waiting_go` (the loop state may still
  hold a wait, a review, a ready head or a go from an earlier round).
- `waiting_owner` → `queued`, `working`, `gate_fix`, `done`, `canceled`.
- each gating phase (`pr_open`, `gate_wait_ci`, `gate_review`, `gate_ready`, `waiting_go`, `merge_locked`,
  `merging`) → every other gating phase (a gate read can land on any), `working`, `gate_fix`, `post_merge`,
  `done`, `waiting_owner`, `paused`, `failed`, `canceled`; only `merging` → `merge_hook`. A merge's lease ends
  before the loop applies its result, so the merge record follows whatever gate phase the loop stored after it.
- `merge_hook` ↔ `post_merge`; both → `done`, `waiting_owner` and the gate entries (WD-25: the PR is not merged).
- `paused` → `queued`, `starting`, `working`, `gate_fix`, `canceled`.
- `failed` → `queued`, `starting`, `canceled`.
- `done`, `canceled`: none.

The harness asserts after every step, and the random driver over every seed, that each stored phase equals
`DerivePhase` of the stored rows (RP-48).

## Run states

| fanin `RunState` | Symphony §7.2 | Allowed next states |
|---|---|---|
| `starting` | PreparingWorkspace … InitializingSession | `working`, `failed`, `canceled` |
| `working` | StreamingTurn | `reported`, `stalled`, `failed`, `timed_out`, `rolled_over`, `canceled` |
| `stalled` | Stalled (non-terminal in fanin) | `working`, `failed`, `timed_out`, `rolled_over`, `canceled` |
| `reported` | Finishing | `working`, `succeeded`, `rolled_over`, `canceled` |
| `succeeded` | Succeeded | — |
| `failed` | Failed | — |
| `timed_out` | TimedOut | — |
| `rolled_over` | — **fanin** | — |
| `canceled` | CanceledByReconciliation | — |

- A stall is not terminal in fanin: one nudge may bring the worker back (SCENARIOS AW-10).
- `reported` means the worker has reported and stays open; a red gate nudges it back to `working`.
- `rolled_over` ends a run whose budget is spent; the next run of the task gets a handover (concept C-BUDGET).

## Worker results

The bash statuses become `ResultKind` values; each kind requires one field (`Result.Validate`).

| Kind | Bash status | Required field |
|---|---|---|
| `done_pr` | `DONE PR #n` | `PR` |
| `pushed` | `PUSHED <branch>` | `Branch` |
| `committed` | `COMMITTED <branch>` | `Branch` |
| `issue` | `ISSUE #n` | `Issue` |
| `nothing` | `NOTHING: …` | `Text` |
| `blocked` | `BLOCKED: …` | `Text` |

`Result.Normalize` joins every whitespace run of `Branch` and `Text` into one space and cuts them to
`model.FieldCap` (400) characters (SCENARIOS AW-2). The optional `IssueURL` of an `issue` must be an absolute
`http(s)` URL of at most `FieldCap` characters; it is refused, never cut.

Event details are cut to `FieldCap` too, except a structured `gate_verdict` record: `GateVerdict.Detail` keeps it
within `model.VerdictCap` (4000 bytes) by shortening the summary before encoding, the store keeps it whole and refuses
a longer one. A gating task whose latest verdict does not parse reads the gate again (SCENARIOS GH-51).

## fanin additions

- **Gate verdicts** (`green`, `pending`, `red`): one gate's answer for one PR head. An unreadable gate is an
  error, never a verdict (SCENARIOS FP-6).
- **Holds** (`merge`, `ci`): a `merge` hold is written before a post-merge hook runs and stays when the hook
  fails or its outcome is unknown (SCENARIOS MG-4, MG-5). A `ci` hold names its `FixTask`, whose merge lifts it
  (SCENARIOS MG-8).
- **Post-merge hooks**: the `post_merge` task state and the `hook_*` events. The SPEC's workspace hooks (§9.4)
  run around a run, not after a merge.
- **Owner questions** (`needs_owner`): a question that stands on its own, 2 to 4 options with distinct labels (a `dialog` takes up to
  `MaxDialogOptions` = 9, its keys 1-9),
  and the index of the recommended option (`OwnerQuestion.Validate`; the API sends it counted from 1). Its `Kind` is `dialog`, `transcript`, `plan`
  or `stuck` (a stopped task, OA-13);
  only a transcript question may allow free text. Owner commands log `owner_go` (attr `head` when a gated question's `Go` gave it, MG-34), `owner_sent_back` (a gated question's `Send it back`: attr `head` is the head that never merges, detail the owner's text for the worker, MG-51), `sent_back_delivered` (the worker got that text: recorded with the nudge once sent; attr `head`, MG-52), `merge_called` (fanind calls the forge merge of the head in attr `head`; a send back after it is refused, MG-52), `merge_call_failed` (that call ended without a merge; a send back is taken again, MG-52), `task_cancelled`, `task_superseded`, `task_resumed`, `owner_note` (the owner's note for the task's next run; detail: the note, OA-100), `task_released`, `task_prioritized`, `task_edited` (the owner or the queue token edited a task that never started; detail `edited: <fields>`, the values before in `task_edits`, IN-7; the owner's re-tag of a queued task's lane, detail `edited: lane <old> -> <new>`, CH-66; fanind logs it, as actor `fanind`, on a queued task whose wait moved to a replacement, detail `fanin moved the wait from <old> to <new>: <old> was replaced`, XP-42, XP-44), `task_moved` (the owner moved a queued task in its project's queue, OA-55), `task_expedited` (attr `start_now=true` with the owner's start now, OA-95; attr `inherited_from=<old task>` on the copy a replacement inherits, OA-103), `fix_origin` (the merge that turned the base red, on its fix task, UI-30), `confirmation_requested` and `confirmation_closed` (a go or cancel waits for the confirm token, and how it closed: `<id> <status>: <why>`, OA-68; `confirmation_requested` has the attrs `origin` and `approves_now`, UT-3), `shared_red_opened` (on the fix task: a red cause shared by `shared_red_min_prs` open PRs opened a branches ci hold, or folded into the standing one; attrs `hold_id`, `cause`, FX-3), `shared_red_lifted` (on the fix task: the shared-red hold was lifted; attrs `hold_id`, `reason`), `shared_red_unreadable` (on a PR task: its failed log was unreadable, so its red counts toward no shared red; attrs `pr`, `head`), `verify_maintain_skipped` (on a project: a weekly verify-maintain task was not queued because the skill dir is not on the base branch; owner attention, VF-29), `skipped_precheck` (on a project: a cron date whose precheck exited non-zero or timed out, IN-20), `cron_missed` (on a project: a cron date older than its `grace` when found, IN-21), `fix_duplicate` (a fix task held out of the lane behind an open task for the same cause; `tasks.duplicate_of` names it, causes live in `fix_causes`, CH-39), `fix_queued` (a task joined the fix lane, once; `source` attr `ci`, `owner` or `expedite`, WD-27), `fix_admitted` (a lane task started), `fix_blocked` (a ready lane task cannot start; `reason` attr `stop_hold`, `no_slot` or `store_unreadable`, WD-27), `sched_invariant_violated` (the scheduler found a stale fix-lane occupant, freed its slot, or a wait cycle; `kind` attr `stale_occupant` or `wait_cycle`, FX-5, FX-6), `hold_passed` (an expedited fix-lane task started past a ci hold, once per task; detail names the hold, MG-8), `merge_admitted` (a fix-lane merge passed a ci hold of its project; detail names the hold, MG-19), `green_discarded` (fanind updated the branch of a green PR it had caught up before; detail names the PR, the head and the base, MG-49), `base_merged` (fanind itself merged the base into the branch of a PR; attrs `from`, the head before, and `head`, the merge commit; a merge the forge did not name is not recorded, MG-56), `stack_changed` (a step of the relation between a run and the open PR its branch builds on; attrs `kind`, a `model.StackStep`: `started`, `synced`, `landed`, `conflict` or `orphaned`, `head`, the synced head, and `note`, the text for the task's next run; CH-78), `clash_detected` (the PR of the task clashes with an earlier one; detail `<keep PR>/<yield PR>/<slot>`, CH-34), `owner_intervened` (an owner workaround; the `kind` attr is its key, OA-52), `scope_widened` (a task's `allowed_paths` grew, SC-3), `autonomy_set` (the owner changed the autonomy policy or limits; detail `<scope>: policy ask -> autopilot`, no project for the global setting, AU-23), `gate_retried`, `task_marked_done`, `suspect_wait` (a task paused on a red test until its fix merges, BR-6), `auto_answered` (fanind answered a routine stuck question, OA-23), `auto_refused` (fanind left a question to the owner: an owner-only class, a recommendation no row picks, a spent limit or a cause no retry can clear; attr `class` is the autopilot class, OA-25, AU-2; for a worker's scope question attr `rule` is the widening rule that refused it, which its `question_answered` event carries too, and `question` its ID, SC-46), `auto_resumed` (a task whose worker could not be reached was queued again by fanind after 30 minutes, once per task, AW-50; with `kind=stall` a run that stalled without a status and was resumed by fanind at once, once per task, AW-60), `work_saved` (the work of a paused run was committed and pushed after its stop; the `commits` attr counts the branch's commits past the base, AW-51; `task_resumed` carries the `kind` attr `ship` when the owner chose `open pr`, AW-52),
  `project_paused`, `project_resumed` and `pause_consumed`, see [owner](owner.md). The push channel logs `notified` and
  `notify_failed`, see [notify](notify.md). fanin's review run ends with `review_posted`, `review_failed` or
  `review_timed_out`, see [sched](sched-gate.md#review-run-oc-3-concept-d5); a fresh review fanind asks for on an unchanged
  head logs `review_requested` (attrs `head`, `reason`: `fact`, `resume` or `restart`, OC-63 to OC-65). The reconciliation pass logs `reconciled` (and `reconcile_loop` when a repair kept failing, WD-16) with the
  reason as its detail, see [sched](sched-reconcile.md#reconciliation-wd-8); a go that moved to a new head logs `go_carried`, one that did not `go_ended` with the reason (attrs `from`, `head`, MG-43); a retried pre-go check or merge logs `merge_retried` (attrs `attempt` and `reason`: `pre_go_lease`, `merge_lease` or `store_error`, MG-22, RP-27); a gate step deferred by a forge rate limit logs `forge_rate_limited` (GH-35); a run held or an agent deferred on the model usage limit logs `model_quota_limited` (GH-65); a run start held on a short or unknown usage runway logs `model_quota_planned` (QD-4, QD-5), one moved to a `quota_fallback` candidate `model_quota_fallback` (QD-6), and a usage window past its `warn_pct` `model_quota_warning` (QD-8); a run past 3x or 6x the ledger median of its project, shape and model logs `token_over_budget` (attrs `level`, `median`, `tokens`, AW-61); the CI runs fanind cancels on a head its review sent back log `ci_cancelled` before the call, and their rerun on the same head `ci_rerun` (attrs `head`, `runs`: the run ids, comma-separated; `ci_rerun` also `stopped_end`, when the stopped attempts ended by the forge's clock, and neither when it started none, GH-121, GH-123); a forge CI outage (runs ended in `startup_failure`) logs `forge_outage` per step (attrs `outage_step`: `held`, `degraded`, `rerun`, `lifted` or `persisted`, and `head`, GH-56); its reaper logs `resource_kept` once for a dirty worktree it keeps (SW-9); it logs `host_state` for each health change of a worker host and `host_held` for a nudge or handover that waits for one ([remote hosts](remote-hosts.md#health-rh-28-to-rh-31), RH-28, RH-31); `host_load` for each change of a worker host's load state and for a start the load would hold ([placement](placement.md#the-modes), LD-9); `verify_hold_started` when a drain begins to hold new verify runs and pushes ([drain](sched-restart.md#drain-rp-16-to-rp-20-rp-41-to-rp-43-rp-53-to-rp-57), WD-39); `host_idle` when a worker host has had free places for 15 minutes while work that may run there waits, when the cause that holds most of that work back changes, and when it ends (attrs `host`, `host_idle_state`: `idle` or `busy`, `free`, `waiting`, `kind`: a wait kind or `ready`, `task` when the wait has a root, `since`; a daemon event without a project, [placement](placement.md#the-idle-watch), LD-22, LD-27); it logs `wip_branch_deleted` for the wip branch it deleted on the forge (SW-21); the end of a cancelled task's salvage logs `salvage_ended`, its detail says whether the work was pushed (SP-42). A store event the loop gave up on logs
  `event_quarantined`, see [sched](sched-reactor.md#reactor). A pick the model made because the todo file did not parse logs
  `pick_fallback`, see [headless picker](headless-picker.md#todo-picker). A `nothing` result about another subject
  than the task's logs `nothing_off_topic` (OC-46), see [sched](sched-gate.md#pr-tasks-gh-7-to-gh-16-gt-7-gt-8-oc-7-oc-8-cf-1-to-cf-3).

## Rules

- Stored values are the lowercase constants. `Parse*` turns a stored string back into its type and returns
  `model.ErrUnknownValue` for anything else, so an unknown value from the store is an error, never a state.
- No package outside `internal/model` spells a task or run state as a string literal;
  `TestNoStateLiteralsOutsideModel` enforces it.

## Backlog state

`backlog` is a task state for an idea that is not a task yet (SCENARIOS CH-13..CH-16). It is filed by `task add --backlog`,
enters from `queued` only when a task moves into a planned milestone (SCENARIOS MS-4),
leaves only to `queued` (promote, or the backlog pull of a project with `backlog_pull: fixes`, [sched](sched-dispatch.md#backlog-pull-ch-120-to-ch-125); each a state change with its own detail) or `canceled` (drop, `task_cancelled`), is never picked by the scheduler while it is in the backlog, has stage `backlog` and
no attention or waiting reason, and is listed apart in `board[].backlog`, `fanin status` and `fanin overview`.
