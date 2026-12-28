# Scheduler: spawn, quota and clashes

The spawn of a picked task, model quota and quota-aware dispatch, and clashes between open PRs (component `Admission`). Index and shared context: [sched](sched.md).

## Spawn

A Claude worker starts in its kind's permission mode (`config.WorkerKind.Permission`: `auto`, or `dontAsk` for an
endpoint kind, [launch](config.md#launch-of-an-endpoint-kind-mc-18-mc-21-to-mc-25)) and the run's deny list and hooks ([ADR-0019](../adr/0019-workers-in-permission-mode-auto.md)). After
a quota fallback the mode is the fallback kind's; an opencode run takes none. The spec carries the mode, and the
transaction that writes the run puts it on the run's `run_started` event (attr `permission_mode`), so the permission
hook knows it (PM-18, PM-15). Every start writes it: dispatch, a stacked start and a handover, whose follow-up run
takes the mode of its own spec at the handover and starts with that recorded mode, even after a config reload; one
that recorded `auto` whose kind no longer runs `auto` by its launch fails instead of starting (`errModeChanged`).
`launch` hands the spec's mode to `Files.Prepare`, so a `dontAsk` run's settings get the `unasked` hook (PM-20). A run whose settings file cannot be
written fails before it starts (SP-8, PM-19).

One transaction writes the run row in state `starting`:

- ID `<task>-run-<n>`;
- agent `<task>-<n>`, where n is one past the task's latest run, so a failed run's number is never reused. A name
  over herdr's 32 characters of `[a-z0-9_-]` becomes `<prefix>-<8 hex of sha256(task)>-<n>` (`AgentName`, SP-14);
- the task moves to running.

Then, in the background:

1. `RunFiles.Prepare` writes `runs/<run>/mcp.json` next to the store. It is mode 0600 and holds the run token.
2. `Worktrees.Prepare` (`internal/worktree`) readies the run's worktree for a Claude worker (SP-12), see below.
   With `From` and `FromBranch` set and no `Adopt`, a new branch starts at the commit `From` of `origin/<FromBranch>`,
   fetched in place of the base; a failed fetch adds no worktree and a project on a remote host is refused with `ErrGit` (CH-81).
3. `WorkerRuntime.Start` starts the worker there.

A task with `branch` continues that pushed branch (SP-17): its tree has the usual path but `Adopt` set, so `Prepare`
checks out `origin/<branch>` (after `ls-remote` proves it exists) instead of branching from the base. A local branch
without a worktree that equals `origin/<branch>` is checked out at the path as is; a diverging one is `ErrBranchExists`.

A branch origin lacks is `ErrBranchMissing` (SP-41). For a task without `pr`, `startFresh` releases the task's claim on
the local branch of that name, so the reaper never deletes it, then in one transaction ends the run failed, clears the
task's `branch` and queues the task again; the detail of both state events is `branch missing on origin: <branch>; ...`.
The next dispatch starts on a new branch from the base, without a handover until a worker has started (`startsFresh`).
A task with `pr` fails with the reason and keeps its branch, and so does any task whose branch origin did not answer for.

When another worktree has the branch checked out, `Prepare` returns `*worktree.HeldError` (an `ErrInUse`) naming
that holder (SP-19). The scheduler looks for the task of the project, other than the spawning one, with a run whose
worktree is the holder. Only a `done`, `canceled` or `failed` holder is released: `Worktrees.Release` refuses a dirty tree
(`ErrDirty`) or one whose `HEAD` `origin/<branch>` lacks after a fetch (`ErrUnpushed`), else removes the tree and
deletes the local branch, and `Prepare` runs once more. A live holder keeps its tree, as does a path no task has; the spawn then fails on the original `ErrInUse`, naming
the holder task and its state. A refused release, a git failure
or an unreadable store fails the spawn with that cause.

A queued task that continues a branch never meets a live holder: `branchWait` keeps it from every pick (the ready
queue, the fix lane and the hold-fix slot) while another task of the project that is `running`, `needs_owner` or
`paused` holds its branch (the task's `branch`, a run's branch or its worktree's branch), so an owner replacement on a running task's branch
stays queued and can be named in `task cancel --replacement` (SP-37).

A cancelled task's kept worktree is salvaged before the reaper or a replacement touches it (SP-36):
`salvageCancelled`, on `task_cancelled` before the panes close, stops the last run's live worker and, off the loop,
runs `Salvager.Salvage` (`GitBranchWork.Salvage`: commit the uncommitted work with hooks skipped, push `HEAD` to the
branch without force when it holds commits past `origin/<base>`). The branch is `wip/<task>`, or the replacement's
branch when it continues the run's branch, so SP-19 can release the old tree. The replacement is the task at the end of
the `superseded_by` chain. On a push, a queued replacement with no branch and no run gets the pushed branch
(`Tx.SetTaskBranch`) and adopts it, in the transaction that appends `salvage_ended`; the event's detail is `work pushed to
<branch>`, `no work to push` or `work not pushed: <cause>`. A replacement named during the job that needs the work on
another branch gets a second push before the end is recorded. A failed push logs `SalvageFailedLog` and frees the
replacement; the reaper then keeps the unpushed tree (SW-9).

The wait for a salvage comes from the store (SP-42), so it holds across a restart. `salvageOwed` says a task still owes
one: it is a `canceled` PR task with a run and an open worktree resource, and no `salvage_ended` is newer than its last
`task_cancelled`. `branchWait` holds a task while a task of `Store.CanceledFor` (every canceled task whose chain leads to
it) owes one, and `picked` asks `branchWait` again right before the start. The reaper leaves the worktree and the local
branch of such a task alone, so a worktree it already failed on (`last_error`) is past its salvage: trees an earlier
fanind kept are not pushed again. `salvaging` is only the mark of the jobs that run in this process, by cancelled task: it
keeps a job from running twice and saves the reads.

A salvage without a job is started by the reconciliation pass (`resumeSalvages`, before the workers are reaped), as after
a restart or when the end could not be recorded. `Salvage` may run twice: a clean tree commits nothing and a pushed `HEAD`
pushes nothing new. One that cannot start holds its project for `RetryAfter`; the `EventAttempts`-th failure, like the
quarantine of the cancel event, records the end as failed, so no replacement waits for ever. The quarantine records it
only for a salvage that is still owed and has no running job: a recorded end stays the only one.

The worktree is `<dir>/<repo>-<slug>` on branch `<type>/<slug>`. `<dir>` is the project's `worktree_dir`, else the
checkout's parent. `<slug>` is the task ID without its `<project>-` prefix plus at most four words of the hint (else
the task title), cut at 40 characters. `<type>` is the hint's Conventional Commit type, else `feat`; an analysis
or answer task gets `docs` and `analysis` leads its words. The task ID keeps two slots of one project apart, and the
name is a function of task and hint, so a follow-up run gets the same tree. A task keeps the path its worktree was registered at
(the open `worktree` resource of the task, `treeFor`): every later step (save the work, verify, gate, reaper) uses it, so a
`worktree_dir` reload (`ClassNextRun`) reaches only a task without an open worktree. Tasks of an earlier fanind need no
migration: launch registered their worktree already (SW-10). `Prepare` takes one lock per checkout and
reads `git worktree list --porcelain`: the tree with that branch at that path is reused. A path that has another
branch, a branch checked out elsewhere (`ErrInUse`) or a local branch without a worktree (`ErrBranchExists`) is
refused; else `git fetch origin <base>` and `git worktree add -b <branch> <path> origin/<base>` create both. Any git
failure (dirty or existing path, full disk, no remote) is `ErrGit`. The spec's `Worktree` and `Branch` and the
prompt's `{{WORKTREE}}` and `{{BRANCH}}` name the tree; the worker creates none of its own. An opencode worker keeps
the checkout, since it works in a sandbox clone. `internal/cleanup` removes the tree after the merge (MG-7).

When the start succeeds, the run gets its workspace, tab and pane (`Tx.SetRunWorker`), moves to working, and the
task's `stall` and `worker_timeout` timers are armed. A result the worker reported before that, which the loop read
while the run was still starting, is reported again: the transaction that records the start appends a second
`result_reported`, so the next step takes it, with the retry and quarantine of any event (FP-11), also after a restart
(SP-38).

A failed write, worktree or start ends the run failed, with detail `spawn failed <agent>: <cause>`, and the task failed
(SP-8). A Claude spawn without `Deps.Worktrees` fails closed with `ErrNoWorktrees`. A worker kind whose runtime is not herdr is refused with `ErrWorkerKind`, and so is an opencode task on a
forge that is not GitHub or of a shape other than PR (SP-9). An opencode spec carries kind `opencode` and the
project's base. A started worker that cannot be
recorded is logged as having unknown status and keeps its slot: no second worker is started.

A `git fetch` or `git ls-remote` that fails on the network while preparing the worktree (`runtime.IsNetworkError`: DNS, refused, timed out, unreachable, git's net timeout) ends the run failed (`git network down: ...`) and keeps the task queued behind a `spawn_retry` timer: 60 s doubling, capped at `gate.NetworkBackoffMax`, no stuck budget spent. After `gate.network_outage` the spawn fails as SP-8 with a retryable stuck question, `resume` recommended; other git errors fail at once (SP-32). The outage start is kept in memory, so a restart begins the bound again.

## Model quota (GH-64 to GH-70)

The Claude subscription's usage limit is waited out like a forge rate limit: no question, no counted step, and the
runs it stopped carry on by themselves after the reset.

- **Detection (GH-64).** `quota.Find` looks for the notice (`5-hour limit reached ∙ resets 3pm`, `weekly limit
  reached`, `usage limit reached`, `Claude AI usage limit reached|<epoch>`) in the last `quota.NoticeLines` (12)
  non-empty lines; a notice further up the scrollback is history. The herdr and hc adapters set `RunEvent.Quota` on
  `idle` and `stalled` events; `headless.Run` wraps `quota.ErrLimited` (`*quota.LimitedError`) when the failed
  `claude -p` output shows it, so review, verify and arbiter runs report it. `quota.Until` reads the reset: the
  epoch, else the next such clock time (an optional weekday, `am`/`pm`, a `(Zone/Name)`, else the clock's zone),
  else `quota.DefaultWait` (15 min), bounded to `quota.MinWait` (1 min) and `quota.MaxWait` (5 h); a longer limit
  is probed again at the cap.
- **Backoff (GH-65, GH-66).** One daemon-wide `quota.Backoff` per kind (`claude`; fanind has one account) lives in
  `Deps.Quota` and is extended, never shortened. While it lasts: `dispatch` fills no slot in any project (the picker
  is Claude too), the loop-stall watch raises nothing, `review`, `verify` and `arbitrate` arm a re-gate at the reset
  instead of starting, and every `idle`, quiet `stalled`, stall-timer or timeout-timer step of a live run holds the
  run instead of judging it. A run is held in memory (`quotaHolds`): its tail is stored, a `quota_resume` timer is
  armed at the reset, its `stall`, `worker_timeout` and `await` timers that fall due move past the reset
  (`sched: timer held on the model quota`), and the held time is added to its `worker_max_wall`. No ladder count,
  stall, fix round, review or verify attempt and no run of `max_runs_per_task` is spent. A nudge due meanwhile
  (`nudgeWith`) is kept and sent, and counted, at the reset in place of the resume nudge. An `idle` without the
  notice while no backoff lasts takes the silent-stop ladder unchanged; a reported run or one with a stored result
  is left to the gate (AW-57).
- **Reset (GH-67).** `quota_resume` re-arms itself while an extended backoff lasts. Then it restarts the run's stall
  window (activity now, fresh `stall` and `worker_timeout` timers) and sends the owed nudge or `nudge-quota-resumed`
  (`worker_nudged` kind `quota`). The loop wakes at the reset and fills slots again. A run that shows the notice
  again extends the backoff and is held again.
- **Agents (GH-68).** A review, verify or arbiter run that fails with `quota.ErrLimited` extends the backoff and
  arms the re-gate at the reset; it counts toward no `ReviewAttempts` or `VerifyAttempts` and an escalated arbiter
  run asks no owner.
- **Visibility (GH-69).** Each hold or deferral appends `model_quota_limited` (observation) with `claude quota
  exhausted until HH:MM UTC`. A backoff that opens while none lasts and more than `quota.EpisodeGap` (30 min) after
  the last notified reset sends one owner note (key `quota:claude`, not a question) and counts
  `fanin_model_quota_limited_total`. `Snapshot.model_limits` lists the lasting backoffs; `fanin status` and `fanin
  overview` print `claude quota exhausted until HH:MM UTC`.
- **Restart (GH-70).** The backoff and the holds are in memory; the pane re-shows the notice on the first
  observation. On start a `needs_owner` task blocked as `no status` whose live latest run has no stored `done_pr`
  but a tail with the notice goes back to `running` (`usage limit, held until the reset`), its stuck question
  closes and the run is held until the reset.

## Quota-aware dispatch (QD-1 to QD-9)

The backoff above reacts once a limit is hit; this gate acts before a run starts. It applies to a task whose worker
kind has a `usage` block; any other kind starts as before (QD-9).
- **Reading (QD-2).** `Deps.Usage` (`UsageReader`; fanind wires `CommandUsage`, the kind's `usage.command` through
  `runtime.Runner` with `quota.ReadTimeout`) returns a `quota.Reading`. The read runs off the loop and posts its answer;
  a reading serves for `quota.ReadEvery` (1 min). A failed command, bad output, a missing `five_hour` or `weekly`
  window, a `used_pct` outside 0 to 100 or a missing reset is `quota.ErrUsageUnknown`. While a read runs, the task is
  skipped without an event.
- **Gate (QD-3 to QD-5).** In `fill`, after the next task is chosen and before the pick, `quotaGate` takes the task's
  kind and the model `chooseModel` gives without a pick. The need is `Store.NeedTokens` (median billable tokens of the
  worker phases of the finished runs of project, shape and model, once `quota.MinNeedRuns` exist), else
  `usage.need_tokens`. `Reading.Short` compares it with each window that applies to the model: runway is
  `(100 - used_pct)%` of `five_hour_tokens` or `weekly_tokens`; of several short windows the latest reset wins. An
  unknown reading waits `usage.recheck` from the read. A short or unknown runway is a planned wait in memory
  (`quotaPlan.waits`): one `model_quota_planned` event (observation) per new reason, the queue wait kind `model_quota`
  (planned; `fanin why` shows `timer`), no state change, no run, no count. `nextTask` and the fix-lane pickers skip the
  task until the wait ends; the loop wakes then (`nextQuotaWake`), and the loop-stall watch raises nothing for the
  project meanwhile.
- **Fallback (QD-6, QD-7).** A short or unknown runway walks the project's `quota_fallback` in order, skipping the
  task's own kind and model. The first candidate whose own runway covers its need is taken: `model_quota_fallback`
  names the move, and `spec` starts the run with that kind and model (rule `RuleQuotaFallback`, stored as the task's
  model choice). A candidate kind without `usage` is not gated; an unknown or short one is skipped. Without a list
  nothing else is taken.
- **Warning (QD-8).** Each window of a reading at or past `usage.warn_pct` appends `model_quota_warning`, counts
  `fanin_model_quota_warning_total` and sends one owner note (key `quota-warn:<kind>:<window>:<model>`), once per
  window reset.
- **Restart.** Readings, waits and warnings are in memory; after a restart the first dispatch reads again.

## Clashes (CH-30 to CH-37, CH-45, CH-46, CH-48 to CH-53, CH-70 to CH-76)

Parallel tasks of one project must not add the same path or the same number of a numbered series (`clash_series`,
default `adr/(\d{4})-` and `migrations/(\d{4})_`; see [config](config.md)). `internal/clash` is the pure check; `ClashChecks` (`Deps.Clashes`,
nil turns the check off) reads what each open PR adds (`forge.AddedFiles`, so a file a PR only modifies never
counts), the files of `origin/<base>`, and posts `fanin/clash`.

- On every final gate step of a task without a gate error, a background scan lists the PRs of the project's open
  tasks (`openPRs`), reads what each adds and runs `clash.Detect`. The PR with the higher number was opened later
  and yields; the earlier keeps the slot, whichever gated first. An unreadable listing is logged; the merge-time
  backstop still stops the clash.
- For each clash that involves the gated PR, the loop appends one `clash_detected` event to the yielding task per
  pair of PRs and slot (detail `<keep PR>/<yield PR>/<slot>`; never an owner attention item) and tells its worker.
  The note names the other task and PR, the path or number and, for a number, the next free number: one above every
  number of the series on the base and in every open PR's added files at that moment.
- A run that is working or stalled gets the note as a `nudge-clash` nudge. A run that has reported is handed over
  (rollover reason `clash`): the fresh run's prompt carries the note and its report is gated as usual.
- Backstop: under the merge lock, after the re-gate and before the merge, the clash check runs again for the PR.
  When it is the yielding side, `fanin/clash` is posted as failure (`clash with #<n>: <slot>`), nothing merges, the
  worker is told as above (also when the event exists) and the standing go merges the next green head. Otherwise the
  status is posted as success.

### A red fanin/clash (CH-70)

A gate red with cause `clash` (the head's `fanin/clash` failed) is no CI red: `redPR` reads no failed CI log, counts
no fix round and runs neither triage, breaker nor diagnosis run. `clashRed` sends the worker back with `nudge-clash`;
its note is the status description (`clash with #<n>: <slot>`, the other PR and the path or number) and the rule
that the later PR yields and renumbers onto the next free number after the other PR's. The worker's next push is gated as usual: a renumbered head carries no `fanin/clash` failure and goes
green. A task that got `ClashNudges` (3) clash nudges, counted over its runs as in CH-46, and is still red for a
clash goes to the owner (`ClashUnresolved`) instead of another nudge. A clash beside failed CI checks is named in
the fix nudge's reasons; the CI fix comes first.

### Gapless series (CH-45)

A series in `clash_gapless` (default `migrations/(\d{4})_`) is numbered in PR-open order, so the later PR of a clash
does not take "the next free number": an earlier open PR still holds the number before it, and the store refuses a
gap. `clashNote.wait` lists the earlier open PRs that add to the series (`clash.Blockers`). `clashTell` then appends
the `clash_detected` event and one `merge_held` event (`ClashWaitDetail`) and sends no note, so the task parks with a
reason and without an owner question; `clashBackstop` still posts `fanin/clash` failure. On `merged`,
`task_cancelled` and a task that failed, `clashResumeScan` reads the waiting tasks (`clashWaiting`: the last
`merge_held` of the task is a clash wait with no `clash_detected` `ClashResumedDetail` after it). A task with no earlier
open PR left in its series gets that event and, when its number is not main's next free one, the note
`merge main and renumber to <n>` through the CH-35 and CH-36 delivery.

### Resumed clash (CH-46)

`recordClash` stores the note in the `clash_detected` event (`note` attr); `continuation` lists the latest one as an
open item of the resumed run's handover. `clashHold` sits in front of the gate for `done_pr` (PR and analysis shapes)
and `pushed`: for a task with a recorded clash it reads `clashRead` in the background and, while the PR still yields,
sets the run working and sends `nudge-clash` (`ClashNudges` at most, then `clashNudgeText` hands over). Otherwise
`release` runs the original path.

### Reserved numbers (CH-48 to CH-53)

A project with `reserve_numbers: true` prevents a series clash instead of repairing it. `internal/reserve` hands
out the numbers of the project's series (`clash_series`, or the defaults) to tasks; the clash detection above stays
the fallback for projects without it and for a PR of no open task.

- The worker prompt lists the series (`prompt.Vars.Series`, `SeriesHeading`) and tells the worker to take every
  number of them from `fanin_reserve`, never from its checkout; a second file of a series takes `further: true`.
- `fanin_reserve` (`POST /api/v1/runs/{id}/reserve`) checks the run token, picks the series by its pattern or a
  path of one of its files, fetches `origin/<base>` into the project checkout and lists it (an unreadable base is an
  error, never a number), and with `Tx.ClaimNumber` answers the lowest number above the base's highest that the task
  already holds (CH-102); with none, or with `further`, it records with `Tx.ReserveNumber` the lowest number above the base's highest that no
  task holds: max(base, reserved) + 1, or a number a canceled task gave back. The write transaction serialises two
  tasks that reserve at once; the primary key refuses a second holder.
- A task that moves to `done` or `canceled` releases its numbers in the same transaction (`setTaskState`); a merged
  number is on the base by then. A `failed` task keeps them, it may be queued again.
- The gate (`gate.Target.Reserved`, filled by `forges.For` from `store.PRReservations`) reads the files the PR adds
  and is RED `reserve` for each file of a series whose number the PR's task did not reserve: "call fanin_reserve
  ... and rename the file". The scheduler sends the fix nudge, as for `series`.
- The renamed file stays in the task's scope: a rename (or a delete and an add) of a series file that `allowed_paths`
  names in full to a number the task holds, where only the number in the file name changes, is implied by the task,
  with no widening ([gate](gate.md#renumbered-series-files-scenarios-ch-106-to-ch-109), CH-106 to CH-109).

### Reserved number wait (CH-71 to CH-76)

Numbers of a gapless series (`clash_gapless`) are reserved in order, so a task above lower numbers that other open
tasks hold cannot pass its verify or CI until those merge: the store refuses the gap. That is a wait, as CH-45 is
for a clash, never a failure and never a question.

- `lowerHolders` reads, for each gapless series in which the task holds a number, the numbers other tasks hold below
  its lowest one (`store.SeriesReservations`). A task's lowest number counts, so two tasks never wait on each other.
- `parkOnReserve` runs first on a `blocked` result with reason `verify_red_outside_diff` or `needs_decision`, and in
  `redPR` on a red cause `ci` or `verify` before the shared-red, hold and fix paths. With lower holders it queues the
  task again through `parkAfter` (as BR-8 does): an `after` wait on each holder task, the run ended, one
  `task_resumed` with `ReserveWaitDetail` naming the numbers and tasks, a gating task passing through running. The
  `after` waits keep the series order: 0107 waits on the holders of 0105 and 0106, 0106 only on 0105. Its next run
  is a continuation whose handover reason is that detail, so the worker merges `origin/<base>` first. A `failed`
  holder keeps its number and the queued task waits on it, which asks the owner as for any failed predecessor.
- A lower number that already merged is no longer held, yet a branch that has not merged the base since still has the
  gap. So before a `verify_red_outside_diff` report of a PR task counts towards a suspect test (BR-2), and after the
  own red check (BR-18), `gapRed` (`internal/sched/reserve_gap.go`) takes, for each gapless series the task holds a
  number in, the number right below its lowest one and reads off the loop whether a base file with that number is
  tracked in the run's worktree. If not, no suspect test is recorded and no fix task queued: the run goes back to
  `working` with `nudge-reserve-gap` (merge `origin/<base>`, verify, finish). After `ReserveGapNudges` (1) such nudge
  the next report with the gap pauses the task with `ReserveGapDetail`. A number not on the base and held by nobody
  counts as a gap too, until the gap scan below moves the holder down. An unreadable base or worktree is logged and
  leaves the report to BR-2 (CH-117).
- The wait is read from the reservations, not from the worker's words: no blocked reason of its own, so the MCP
  contract stays as it is and a worker that only says `verify_red_outside_diff` parks all the same.
- A `needs_secret` or `env_broken` block is never parked: it needs the owner or the machine whatever the series.
- A parked waiter takes no `max_active_prs` place: `openPRsOf` gives a queued task with `after` waits and lower
  holders the class `parked` with unpark `reserve_merged` (`reserveParked`), so the holders it waits on still start
  (CH-76).
- `gapHeld` runs at the start of each `fill` of a project with `reserve_numbers`: it reads the holders of its gapless
  series and, when a holder of the last read is gone (a task ended `done` or `canceled` and gave its number back) or
  no read ran yet since the start, starts `gapScan` and starts no task of the project while it is in flight
  (`gapState`); `fill` stops picking while one is in flight. Each continuation asks `gapHeld` again after the pick, so
  the holders are read after the ready tasks: a waiter whose wait the cancel's transaction dropped never starts
  before its renumber, even when the cancel commits between `fill`'s check and its pick. In the background the scan reads the base (`ClashChecks.BaseFiles`, after a fetch)
  and the holders, and `reserveMoves` gives the holders above the base's highest number the next numbers in order; a
  number on the base or below stays, so a merge moves nothing. `gapClose` applies the moves in one transaction only
  while the holders are still the ones read (`errGapStale` otherwise; the next step scans again), with one
  `clash_detected` per moved holder (`ReserveRenumberDetail`, the note in its `note` attr). A live run is told through
  `clashNudgeText`; a queued task reads the note as an open item of its continuation (CH-46). An unreadable base is
  logged, moves nothing and is not retried until the next given-back number.
- The worker prompt adds `SeriesWaitInstruction` to the reserve block: commit, push, report `blocked` with reason
  `verify_red_outside_diff`, never ask.

## Backlog pull (CH-120 to CH-125)

With the project key `backlog_pull: fixes` (default `off`, live; [config](config.md)) a free slot takes the next
parked fix from the backlog by itself. With `off` or without the key no backlog task ever leaves the backlog without
the owner (CH-13, CH-14). The rule is in `internal/sched/backlog_pull.go`; `fill` reaches it at one place, its pick
(`Admission.pickOrPull`: the pick, then `pullBacklog` when the pick found nothing, then the pick once more).

- **When (CH-120).** `fill` asks only after its normal pick found no task for a free slot within `max_parallel`: the
  fix lane's slots, the hold-fix slot and `return_slots` never pull. Queued work therefore always goes first, and a
  queued task that cannot start does not stop the pull. Nothing is asked where `fill` does not run or ends earlier:
  a paused or held project, a drain, a reserve gap scan, an exhausted model quota (`quotaUntil`), a project whose
  hosts hold every queued task. Only then the backlog is read (`Store.Backlog`), so a project with queued work that
  starts or with full slots pays no query.
- **One per slot.** A pull moves exactly one task to `queued` and the normal pick runs once more: it starts the task
  and takes the slot. A further free slot pulls the next one in the same way. While a pulled task still waits for its first start, nothing
  more is pulled, in this step and after a restart (`Store.PulledWaiting`: a task with the pull's `task_state` event
  that is in any open state but `running`, so `queued`, `failed`, `paused`, `needs_owner`, `gating` or `post_merge`,
  and has no `run_state` event to `working` newer than its newest pull event; a `running` task holds its slot itself). So a pulled task that does
  not start after all costs one task per slot, never the backlog: a hold or a full host that arrived in between
  leaves it queued, a refused start (a missing `instructions_file`, a worker kind that is not configured) leaves it
  failed, a start that met a network outage leaves it queued behind `spawn_retry` with a failed run, a start whose
  environment is broken (`env_broken`, e.g. a `verify_run.maintain.setup` that fails) leaves it paused. The hold ends once a run
  of the task works or the owner dealt with it (a cancel, or a retry that starts).
- **Which tasks (CH-121).** `PullsTask`: state `backlog`, shape `pr`, no milestone, no `learn` label, and a title
  that starts with `fix: `, `perf: `, `fix(<scope>): ` or `perf(<scope>): ` after one optional leading `# `. The match
  is case-sensitive and takes no `!`: a breaking fix, a title in capitals, any other type, an untyped title, a plan,
  an analysis, a decision, a learn task and a task of a milestone stay parked until the owner promotes them.
- **Same checks (CH-122).** The pull writes no second admission: it runs `nextTask`, the pick of a queued task,
  over a copy of the project view in which the parked fixes are `queued` (`queuedView`, behind `pullView`). So
  `Store.ReadyOf` (every `after` met), the quota skips, the backoff, `model.Admit` (active and parked PR limits,
  serial, lanes, file reservations), the fix-lane order, the dispatch holds, the host hold, the branch wait and the
  placement (a host with room) decide as they do for a queued task, and the pick order (priority, owner's rank, task
  ID) chooses among the candidates. The probe has no owner channel, so a refused candidate opens no parked question;
  a task that fails a check gets no event and no log line. When the probe names a task that is not a candidate,
  nothing is pulled. Three reads come before the probe and each stops the pull for the whole project:
  `Store.MilestoneOpen` (a milestone that is active, accepting or accepted holds the backlog back on purpose; a
  planned or closed one does not), `Store.Paused` (a pause that waits for the next worker would otherwise be consumed
  by the pulled task) and `Store.PulledWaiting`.
- **Quota.** After the probe `Scheduler.pullRunway` asks the quota gate's own rule (`runway`, QD-5) for the task's
  kind and the model `chooseModel` gives: a kind without `usage` passes; a short runway, an unknown reading, a
  reading that is still being read and a refused model choice pull nothing. The pull plans no wait, takes no
  `quota_fallback` candidate and writes no `model_quota_planned`. It reads the usage through the gate's reader, at
  most once per `quota.ReadEvery`, and only for a candidate that passed every other check; the answer wakes the loop
  and the next step asks again. A failed read is logged by the reader (`QuotaUsageUnread`, with the cause). A window
  past `usage.warn_pct` is recorded as for the gate (QD-8), on the project, not on the parked task. Apart from that
  read the pull makes no call of its own: no forge, host or model call.
- **Move (CH-123).** `Store.PullBacklog` is one transaction: it reads the task again and moves it to `queued` only
  while it is still in the backlog, `PullsTask` accepts the row read there and the project has no open milestone,
  read in the same transaction. A task dropped, promoted, canceled, retitled to another type or moved into a
  milestone since the probe, and any task once a milestone was activated since, stays as it is and nothing is
  queued for it in this step. The `task_state` event's detail is `store.BacklogPullDetail` (`pulled from the backlog
  by fanin: a slot was free`), actor fanin; an owner's promote reads `promoted from the backlog by the owner`. After
  the move the task is an ordinary queued task, also across a restart.
- **`fanin why` (CH-125).** For a backlog task that `PullsTask` accepts in a project with `backlog_pull: fixes`
  (`api.Config.BacklogPulls`, wired in `cmd/fanind/backlog_pull.go`), the sentence names the pull beside the promote:
  "is in the backlog until the owner promotes it or fanin pulls it for a free slot once it could start
  and no milestone is open (backlog_pull: fixes)". It does not run the admission probe or read the milestones, so
  it does not say whether the task could start now. For a queued task whose newest `task_state` event is the pull's, the reason that holds it is followed by
  "fanin pulled it from the backlog: a slot was free."; a promoted task and a task that left `queued` get no such
  note. An unreadable `task_state` read is the route's 500, never a sentence without the note.
- **Failures.** An unreadable backlog, milestone, pause or pulled-task read pulls nothing and is logged as
  `BacklogPullUnread` with the error; a failed move is logged as `BacklogPullFailed`, the task stays in the backlog;
  the next step asks again. Neither fails the step or holds the project. An admission host without the quota answer
  (a test fake) pulls nothing.

## Archived fix tasks (BR-19)

`suspect_tests`, `suspect_waits` and the `after` waits keep a task's id after retention moved the task to
`task_tombstones` ([store](store.md#archive)). The scheduler reads such an id with `TaskRef`, live row or tombstone:

- `queueSuspectFix` (`fixEnded`): an archived fix task is finished, so the namings since it count as after any finished
  one. An id in neither table counts as finished too and is logged once per process as a warning (`FixUnknownLog`).
- `joinFixLane`: an archived predecessor of the fix task has ended and joins no lane.
- `resumeTestWaiters`: the wait of an archived waiter is dropped and the other waiters move on.
- `waitedOnFix`: an archived fix task that ended `done` has merged, so the same red after it asks the owner; an
  unknown one has not.

Any other store error stays an error. A fix task of an active hold is never archived, so the hold readers use the live
row; `LaneMatch` reads `fix_causes` only for tasks it listed from `tasks`, and `FixedSuspects` reads no task.

A row that is missing while the start resumes a task stops only that task ([restart](sched-restart.md), BR-20).

## Open

- The permission mode is not set where the spawn writes the run's settings (`internal/sched/files.go` only writes the
  deny list, the allowlist and the hooks, the same in every mode): the herdr and hc adapters pass the run's
  `--permission-mode` on the command line ([ADR-0019](../adr/0019-workers-in-permission-mode-auto.md)).
- The MCP config path of a remote worker and a forge seam for the picker request.
