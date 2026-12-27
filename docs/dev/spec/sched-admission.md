# Scheduler: admission

Slots, serial projects and lanes, the choice of the next task, and budgets (component `Admission`). Index and shared context: [sched](sched.md).

## Slots (C-SLOTS)

A project has `max_parallel` slots, numbered from 1. A slot is used by the latest run of every task that is
neither queued nor ended while that run is `starting`, `working` or `stalled`, and by every running picker. The
live run of a task that waits on the owner (`needs_owner` or `paused`) keeps its slot number but counts against no
slot, so a blocked task never starves the queue (AW-30); a run the owner resumes counts again, even past
`max_parallel`. So does the run of a task in `gating` or `post_merge` (or with a merge in flight): the worker is
idle while CI, review and merge run, so it takes no slot and the next queued task starts (CH-9). A new run starts
once fewer than `max_parallel` count and gets the lowest number no live run or picker has. The live run of a queued
or ended task counts against no slot but keeps its number until its worker is closed, so no other run takes it. A task
has one live run: a start cancels the task's earlier live runs and closes their workers, and the store refuses a run
on a slot another live run of the project holds (SP-31). An unreadable run is an error, never a free slot.

### Serial projects (CH-58, CH-59)

A project with `serial: true` runs one task at a time through its merge. Every started task of the project that
holds a PR (`model.HeldPR`: a reported `done_pr` or a continued `pr`, in any state but done, canceled or
`post_merge`) or whose newest run is live (`model.HeldOpen`: not queued, not ended, run `starting`, `working`,
`stalled` or `reported`) holds the project: running, asking the owner (`needs_owner`), `paused`, `failed` with its
PR open, `gating`, waiting for a merge behind a hold, or in a fix round. `openPRsOf` adds such a PR-less holder for a
serial project only, and `model.Admit` refuses every other ready task while any holder is open, whatever its PR class
and priority (a `high` task no longer passes a parked PR) and whatever `max_parallel`, `max_active_prs` or
`max_parked_prs` allow; AW-30 and CH-9 still free the slot count, but the serial rule holds the next task back. Let
through, as in the PR lane, are the holder itself, a task that continues its PR (same `pr` or `branch`), a plan task
and the fix lane, so the fix task of a ci hold still unblocks a merge-held holder (MG-8). The project frees on the
holder's merge (`post_merge`), cancel, or once it ends without a PR or live run (done, or failed after its run
ended); the next step then starts the next task. The refusal is a `SkipActivePR` skip with `Serial` set: its reason is
`waits (serial project: PR #<n> of <task> is open)` (or `<task> is open` without a PR), the waiting text
`waits on <task>: serial project, one task at a time through its merge`. A holder that waits on the owner is an owner
reason, live while the project has an open owner question; without one the liveness check raises the deadlock
question as for the parked ceiling. The default `false` keeps the rules above; the API snapshot reports the setting
as `project_info.serial` and applies the same rule to its waiting reasons.

#### Disjoint tasks beside the holder (CH-60 to CH-62)

`serial_parallel: disjoint` (default `off`, read only with `serial: true`) lets a serial project run more than one
task through its merge when their files cannot meet. `limits(p)` sets `model.Limits.Disjoint`, `Slots`
(`max_parallel`) and `Overlap` (`scope.PathsOverlap`); `openPRsOf` gives each holder its task's `allowed_paths`
(`OpenPR.Paths`). `model.Admit` then admits a ready task beside the holders only when it has `allowed_paths`, every
holder has them too, no holder's list overlaps its own (CH-61), and fewer than `max_parallel` tasks hold the project.
The PR limits `max_active_prs` and `max_parked_prs` stay out of it, as under plain `serial`; every holder, a parked
PR as much as a live run, counts against `max_parallel` until it merges, is canceled or ends, so the project never
has more than `max_parallel` tasks in flight. A refusal is the serial `SkipActivePR` skip with `Overlap`
(`waits (serial project: paths overlap <task>)`, queue view `paths overlap <task>`, text `waits on <task>: paths
overlap <task>, which holds the serial project`), with `Unscoped` for a task without `allowed_paths` (`a task without
allowed_paths runs alone`), or with `Holders` at `max_parallel` (`at most <n> disjoint tasks at a time through their
merge`). The picker tries tasks in the same order as before and skips a refused one, so a disjoint task behind an
overlapping one still starts. Fix lane, plan tasks and a holder's continuation pass as in CH-58. Without an
overlap judge `Admit` treats every pair as overlapping (fail closed). The API snapshot reads the setting from
`project_info.serial_parallel` (empty while off) and applies the same rule to its waiting reasons.

A running holder's scope can grow (CH-62). fanind's own widening already refuses a file in another open task's
`allowed_paths` (SC-4, SC-30), here also one only a glob covers (SC-41), unless it is a companion of the holder's own change (SC-37, SC-38,
[gate](gate.md#companions-another-started-task-holds-scenarios-sc-37-sc-38)); in a disjoint project that refusal becomes `scope.RefusedSerialHolder` and goes to the
owner like any other refused widening (a scope question, or the worker's question left open) instead of the
replacement of SC-14, so no running task is canceled or replaced for it. The owner's own `fanin task scope` stays the
owner's call and widens as before; a task queued meanwhile is then judged against the widened list.

#### Any task beside the holders (CH-91 to CH-94)

`serial_parallel: optimistic` (read only with `serial: true`) lets a serial project run up to `max_parallel` tasks
through their merge whatever files they touch. `limits(p)` sets `model.Limits.Optimistic` and `Slots`; the holders
are those of `serial` (a live run or an open PR, parked or not, until merge, cancel or end), and `model.Admit` admits a
ready task while fewer than `max_parallel` of them hold the project. `allowed_paths` play no part: a task without them
is admitted like any other. `max_active_prs` and `max_parked_prs` stay out of it, as under `disjoint`. A refusal is the
serial `SkipActivePR` skip with `Holders` and `Optimistic` (reason `waits (serial project: <n> tasks hold it,
max_parallel reached)`, text `waits on <task>: serial project, <n> tasks hold it, max_parallel reached`); the next step
after a holder's merge or cancel starts the next task. Fix lane, plan tasks and a holder's continuation pass as in
CH-58, stack partners as in CH-79, and the pick order is unchanged: the overlap rank (CH-41) still puts a task that meets an active PR's
changed file behind the others. A holder that waits for the owner frees its place and reserves no file (CH-111,
CH-116). An unreadable holder run fails the step and starts nothing.

Two tasks that change the same file meet at the merge, not at the start: the merge lock stays serial, the later PR
takes the base in (GD-9, MG-7) and its review must be newer than that head. The scope rule is that of `disjoint`: a
widening into another holder's `allowed_paths` is `scope.RefusedSerialHolder`, an owner question and never a
replacement (CH-93), and companions still widen (SC-37, SC-38). `config validate` refuses `optimistic` without
`serial: true` and with `max_parallel` below 2 (rule `optimistic`, CH-94).

#### One task per lane (CH-64 to CH-69)

`serial_parallel: lanes` (read only with `serial: true`) splits a serial project into the lanes of its `lanes`
setting, a list of `{name, paths}`: the one lane without `paths` is the default lane. One task per lane holds the
project at a time, under the same holder rule as `serial` (a live run or an open PR, parked or not), so a UI task
and a backend task go through their merge side by side while two tasks of one lane never do. `limits(p)` sets
`model.Limits.Lanes` (the lane names) and `DefaultLane` from `config.Project.LanesOn`; `openPRsOf` gives each holder
its task's lane and fix-lane mark (`OpenPR.Lane`, `OpenPR.FixLane`). `model.Admit` then admits a ready task when no
holder outside the fix lane is in its lane; a task or holder whose lane is empty or no longer configured counts as
the default lane. The in-flight cap counts per lane (CH-69): holders of other lanes never count against a task, so
five gating backend PRs leave the ui lane free and every lane with a ready task gets its slot through its merge;
`max_parallel` (the lane count) still caps the running workers, and a gating holder takes no slot (CH-9). A refusal
is the serial `SkipActivePR` skip with `Lane` and a holder of that lane as `Wait` (reason and waiting text
`waits on <task>: lane <name> busy`, queue view `lane <name> busy`), which `fanin why`, the snapshot's waiting line
and `fanin status`'s lane line all show; the project-wide `serial project, at most <n> disjoint tasks at a time
through their merge` is the disjoint rule's and never names a lanes project's wait. `allowed_paths` play no part in admission: files both lanes may touch (`docs/**`,
`docs/dev/openapi.yaml`) are allowed in both, and a conflict there goes through the usual base merge (GD-9, MG-7),
never a hold. The picker tries tasks in the usual order and skips a refused one, so the highest-priority ready task
of a free lane starts and a waiting task of one lane never blocks the other. The fix lane keeps its own slots
(CH-19): a fix-lane task neither waits on a lane nor holds one. A plan task passes as in CH-58; a resumed
holder waits for its lane (CH-77, below). Scope widening keeps its plain rule (SC-4, SC-14); `RefusedSerialHolder` (CH-62) stays a rule of `disjoint` and `optimistic`.
A lane holder that waits on the owner frees its lane (CH-77) and keeps only its files (CH-111 to CH-114, below).

#### Whoever waits for the owner holds only its own files (CH-110 to CH-114, CH-116)

In a project with `serial_parallel` (lanes, disjoint or optimistic), `model.AwaitsOwner` is the one rule for a holder
whose next step is the owner's (CH-110):

- `needs_owner`, whatever its newest gate verdict (a given-up merge is one of them);
- `paused` on a cause only the owner clears (`model.UnparkOwner`, a `stop_cause` other than `transient`) with no green
  newest verdict; a pause that waits on a fix or a hold is not one;
- `gating` with a green newest verdict and no standing go, when the verdict is ready for the go (`Ready`, the
  ordinary PR that waits for the go, with or without a question) or an open `gated` question was asked for its head
  (`OwnerQuestion.Head`, MG-34: a guard loosening, MG-15, or a stuck green, MG-16); or with a red verdict of reason
  `guarded_path`. A go stands when the newest `owner_go` or `go_carried` event (MG-43) is not older than the newest
  `go_ended` or `task_resumed` and names the verdict's head or no head; so a given go, one carried over a pure base
  merge and one a later ready verdict merges on hold the holder's place until it merges, and a go that ended frees it
  again. A resume drops the loop's go (a given-up merge, then the owner's resume, appends no `go_ended`), so a go older
  than the newest `task_resumed` no longer stands and a PR ready for go again frees its place. The rule reads only
  these events, so the scheduler, the board and a restart agree. A gating task whose CI,
  review or fix still runs (pending, red for another reason, green that merges on its own, a stuck-green question for
  an older head) and one behind a merge hold do not wait for the owner. An unreadable verdict is an error: the pass
  fails and the holder keeps its place.

Such a holder frees its lane, its place among the `max_parallel` holders of `disjoint` and `optimistic`, and its fix
lane slot (`holdsLane`); it counts against no limit but the cap below (CH-111). Under `lanes` and `disjoint` it keeps
a reservation (CH-112): the
files its PR changes, as the overlap cache of CH-41 reads them (`OpenPR.Files`, read off the loop and kept while the
holder waits); before a read answered, its `allowed_paths`; a holder with neither reserves nothing, as CH-77 always
freed it. A ready task whose `allowed_paths` may touch a reserved file (`limits.Overlap` against each file), and one
without `allowed_paths`, waits behind the first such holder with `waits on <holder>: it waits for the owner and holds
<file>` (`model.ReservedBy`, queue view short `reserved by <holder>`); every other task passes and is then judged by
the lane, disjoint or optimistic rule against the holders that do not wait. `scope_shared_paths` reserve nothing.
That wait has the class `stuck` (`Skip.WaitClass`, BR-21), as has any wait behind a holder the rule names: only the
owner ends it. The queue view, `fanin status`, `fanin why`, the board and `fanin overview` read that class, and the
board lists the holder under `waiting` or `ready` by the same rule ([api](api.md#owner-lists-of-the-board-scenarios-br-21)).
A moved file is reserved under each name the file list gives; the GitHub reader names it by its new name only
(SC-55), so its old name is reserved only before the read answered, through the holder's `allowed_paths`, until a
reader lists both names.

Under `optimistic` such a holder reserves nothing (CH-116): no file of its PR and, before the read answered, not its
`allowed_paths`, so a ready task that may touch one of them, and one without `allowed_paths`, is judged by the
optimistic rule against the holders that do not wait, as it would be beside a running holder: two tasks that change
the same file meet at the merge (CH-91). The overlap rank (CH-41) still puts such a task behind the others, order
only. The queue view, `fanin why`, the snapshot and `fanin status` read the same `model.Admit`, so none names the
holder as a wait. The cap below holds in every mode.

At most `max_parked_prs` holders of a project wait this way (CH-113, `model.OwnerCapped`): at the cap no new ordinary
task starts, a `high` one included, with `waits (<n> tasks wait for the owner, max_parked_prs is <m>: <tasks>)`;
the fix lane, a plan task and a holder's continuation still pass. The owner gets one `parked` question that names the
cap, the count and the waiting tasks, also when each of them has its own question; `askedCeiling` keeps it to one
across passes and restarts, and it closes once the project is below the cap.

When the owner answers, the task goes on as before (CH-114): a go merges the head it was given for, also while another
task runs in its lane or the fix lane is full, since gating and merging take no lane and the gate's fix nudge returns
on a return slot (CH-54). The lane invariant (FX-5, FX-6) sees no violation in that: the merging task is no queued
occupant and waits on nothing. Everything here is read from the store, so a restart changes none of it. A project
without `serial_parallel` keeps the rules above unchanged, its fix lane slots included.

When the owner answers, the task is queued and holds its lane again, so no new task of the lane starts before it. It
does not start beside another holder of its lane: it waits (`lane <name> busy`) and is the next one started there
once that holder merged or left the lane. Two kinds of holder never make it wait: another queued one, so two resumed
tasks cannot wait on each other, and one that itself waits on the owner, whatever the count, so an answer is enough
to go on. An answer that only reads the gate of the open PR again starts no worker and does not queue.

A strictly serial project (`serial: true` without lanes) never parks a holder this way. `model.AwaitsOwner` and
`model.UnparkOf` are the one rule for the scheduler (`openPRsOf`) and the API snapshot (`markOwnerWaits`), so the
board names a lane busy exactly when the scheduler holds it. An unreadable verdict is an error, never "green" or
"red": the scheduler's pass over the project fails, is logged and retried; the snapshot logs it and shows the lane
busy. The snapshot has no PR file list, so its reservation line names the holder's `allowed_paths`.

`config validate` refuses lanes that cannot run (CH-67): `lanes` without `serial_parallel: lanes` (an old list of
lane names stays the retired key of LN-2), `serial_parallel: lanes` without `serial: true`, fewer than two lanes, a
lane name twice, not exactly one lane without paths, an invalid path, `max_parallel` other than the lane count, or
`max_active_prs` below it.

A task's lane (`tasks.lane`) is set at intake (CH-65): `fanin task add --lane <name>` (or `lane` in the request)
names it and must be a lane of the project, else intake derives it: the first lane, in config order, whose paths
cover every code path of the task, its `allowed_paths` minus `config.SharedLanePaths` (`docs/**`,
`cmd/**/testdata/**`, `quality/**`), else the default lane; a task without code paths falls into the default lane.
A path is covered when every file it may name matches a lane glob (`pathglob.Covers`, judged conservatively: a
`**` of the task's path only under a `**` of the lane's). A project without lanes stores none. Widening a task's
scope later leaves its lane alone; `fanin task lane <task> <name>` (`POST /api/v1/tasks/{id}/lane`, CH-66) re-tags a
queued task and logs `task_edited` with `edited: lane <old> -> <new>` (`none` for a task without one).

The API snapshot reads the lanes from `project_info.lanes` and `default_lane` (with `serial_parallel: lanes`),
carries each task's `lane`, and applies the same rule to its waiting reasons; the queue view carries each entry's
`lane` and shows it as a chip; `fanin status` prints one line per lane under the project: its holders or `free`, the
count of its queued tasks and the first one's waiting line (CH-68).

A gate return (`gating` to `running`: a fix, review, conflict or regate nudge, or a diagnosis run) is a start and
needs a free slot (CH-10). Without one, `redPR` leaves the task in `gating`, remembers it in `awaitSlot` and arms a
gate poll; `fill` reserves a slot for each waiting return before it starts a queued task, so a red PR goes before
new work, and arms the poll at once when a slot frees. The first `awaitSlot` of a wait appends `slot_wait_started`
(the run of the return) with the reason `ready task skipped: no slot` and logs `ready task skipped` (class `self`, event
`a slot frees`); a re-poll of the same wait appends nothing, a restart may append it again, and the stats
derivation counts a repeat inside an open wait once. `returnMax` lets a gate return use `max_parallel + return_slots`
(plus `fix_lane_slots` for a fix-lane task), while `fill` starts new work only below `max_parallel`, so the
`return_slots` are for returns alone; with the default 0 a return waits as above (CH-54). The wait ends at the task's next state change (SF-29). The
liveness check of every project, paused ones too, appends `queue_waiting` (attr `kind`, a `model.WaitKind` from
`model.WaitingOf`) when the dominant wait kind of a queued task changes (SF-31), at most once per kind and task in
`queueWaitWindow` (one minute). A kind the task did not have recorded within that window is recorded at once; one it
did is skipped, row and event together, and recorded at the first pass after the window if it still holds. So a kind
that alternates writes at most two events a minute, while the queue view shows the current reason. An alternation
still records one of the two every minute, so it still restarts the `queued_blocked` budget, once a minute instead of
on every pass. The last recorded kind is the `queue_wait` row of the task, the time each kind was recorded its
`queue_wait_at` row: the store writes both and appends the event in one transaction, and deletes them once the task
leaves `queued`, so a requeued task starts a new window. A pass over one project never touches another's rows, and a
restart records nothing again. The fix lane returns through the extra slot. The counts come
from the stored task and run states, so a restart keeps them (CH-11). Lanes are gone: neither the
agent name nor any other identifier carries a lane (LN-1 to LN-4).
When every slot is used, the fix task of a ci hold still starts, on slot `max_parallel + 1`: the runs that fill
the slots may be the very runs the hold blocks, and they free no slot until it is lifted (MG-8).

## Choosing a task

`fill` takes the project's ready tasks in order: `high` priority first, then tasks that continue an open PR (`pr`
set), then owner tasks, then tasks whose `allowed_paths` match no changed file of an active PR of the project, then the
oldest (SCENARIOS CH-6, CH-7, CH-25). The overlap rank (`internal/sched/overlap.go`) defers a task, never skips it: it starts when
nothing else of its class is ready. The fix lane, a task continuing a PR and a task without `allowed_paths` never
overlap. The rank reads only the loop's cache of each active PR's changed files (CH-41): a background read (the
forge seam behind `PRs` lists them) posts them back, requested at most once per `OverlapRefresh` (1 min) per PR and
never awaited. An entry that is missing, older than `OverlapFresh` (5 min) or failed ranks as without the rule; a
failed read logs a warning once. A task's `after` waits bind whatever its priority, since only ready tasks
are ranked. An `ID@started` wait (CH-95) is met by the `run_started` transaction of `ID`, so the waiting task is ready in
the next step; the level gives it no priority. It skips a task that a picker holds and a task
that a hold blocks. A ci hold lets its fix task through, and `dispatchHold` also lets an expedited fix-lane task
(`tasks.fix_lane` and a `task_expedited` event) pass every ci hold, never a stop hold; its first pass logs and appends
`hold_passed` once per task. Its merge passes a ci hold too (`merge_admitted`, MG-19); a merge or stop hold still holds it ([the rule](sched-merge.md)). A replacement of an expedited task inherits its `task_expedited` event in the supersede write, so it passes the ci hold too, through any chain of replacements (OA-103).

A project has at most `max_active_prs` active and `max_parked_prs` parked fanin PRs (SCENARIOS CH-8, ADR-0004); a
serial project admits no second task while one holds it, unless `serial_parallel: disjoint` admits one whose paths
overlap no holder's, `serial_parallel: lanes` one of a free lane or `serial_parallel: optimistic` any one while fewer
than `max_parallel` hold it (see [Serial projects](#serial-projects-ch-58-ch-59)).
The PR lane is separate from the slots: a gating PR holds a lane place but no slot, so `max_active_prs` must be
greater than `max_parallel` for gating to free anything (`config validate` warns, CH-12).
A started task that is not done, canceled or merging holds the PR its newest run reported (`done_pr`), else the `pr`
it continues, or, with `after` and no PR yet, a PR-less slot. `internal/sched/pileup.go` classifies each (`openPRs`)
and `model.Admit` decides: active = running, gating or queued; parked = paused, `needs_owner`, failed or gating with
a merge hold, with a reason and unpark trigger from `parkOf` (a hold or waits only on base checks: `hold_lifted`;
a suspect wait: `fix_merged`; else `owner`). `nextTask`, `picked` and the stalled-loop `skipOf` all call it. An
ordinary task waits at `max_active_prs` and is refused at `max_parked_prs`, which counts only the parked PRs whose
trigger is the owner; the others are named in the reason (`not counted, waiting on a hold or fix: …`) and never
raise the ceiling, nor do they count for the ceiling question or the liveness check (CH-38); let through are the
holder itself, a task that continues that PR (same `pr` or `branch`), a plan task and the fix lane. A chain task (`after`) has no
exemption. An unreadable task, run, hold or suspect row fails the step and spawns nothing.

The fix lane (`fixLane`) is the fix task of a ci hold plus every open task with `tasks.fix_lane` set: the suspect
fix of `queueSuspectFix` and a task added with `--fix-for`. It takes the extra slots (`fix_lane_slots` past
`max_parallel`), and `fixLaneBusy` holds a task back once that many other lane tasks hold a recorded slot or are
being picked; a parked one holds no slot: paused, `needs_owner`, failed, or gating behind a hold that stops its merge,
classed by `model.ClassOf` as the PR lane does (CH-19, CH-20, CH-26). The slots are recorded, never derived (FX-4,
[Lane slots and the waits-for invariant](#lane-slots-and-the-waits-for-invariant-fx-4-to-fx-6)). The fix task of an active ci hold is never
refused by `fixLaneBusy`; `fill` lets it take one physical slot past `max_parallel + fix_lane_slots`
(`holdFixExtraSlots`), given to no other lane task (CH-28). A ready lane task that waits for a slot gets the skip
`fix_lane` (waiting kind `fix_lane`), whose reason names the lane tasks that hold the slots (CH-27). An unreadable
hold answer fails the step and starts nothing (CH-29). A lane task that fixes a running lane task (`--fix-for`, found by `fixDepth` through `FixWaiters`) is not refused by `fixLaneBusy` for a full lane, one level deep (`model.MaxFixDepth`, CH-55); a deeper one is never started and gets `fix_blocked` with the reason `depth` and one owner question (CH-56). Waiting lane tasks start in lane
order, `tasks.fix_lane_seq` (set once when the task joins the lane, migration 0043, so a restart keeps it); `Expedite`
never refuses for a full lane, the task queues behind the others (CH-21, CH-22) and a store error is returned (CH-23).
The owner's `task move` changes that order (OA-55): between two lane tasks, or with `--top` or `--bottom`, `Tx.MoveTask`
permutes the existing `fix_lane_seq` values of the project's queued and paused lane tasks in the transaction of the rank
write and bumps the queue revision. A move across the lane's edge is refused (`store.ErrMixedLane`, 409). Lane order is
only one key of the pick order in a regular slot: `nextTask` sorts ready tasks by priority, open PR, milestone, owner
task, overlap with an active PR, then lane order (which ties any pair with a task outside the lane), then rank, so a
normal task can be picked before a lane task; the lane's extra slot (`fixLaneTask`) goes by `fix_lane_seq` alone. A
batch undo restores the lane order first and then the rank order, using the rank-only placements `rank-top` and
`rank-after` next to lane tasks, since a plain move would refuse the edge or change the lane (OA-61).
A pick reads the queue order first and then what is free (lane occupants, holds), and an owner's commit may land in
between. So `pickInOrder` compares the queued tasks and their pick keys before and after each pick of `fill` and
`fillPausedLane` and picks again when they differ: a move committed before a slot frees always decides who takes it
(CH-90). Without a write in between, the second read is the kept view and costs no query; a write that leaves the order
alone does not repeat the pick. `--fix-for <task|pr|hold>` records a suspect test and a wait for the target, so
`resumeFixWaiters` queues it again once when the fix merges (BR-6); a hold target only marks the lane.

A task that neither its host, a hold nor a branch wait keeps back is then [placed](placement.md#the-seam): without a host
in the answer (a needed label, the `host_check`, the health or the mirror, [allowed hosts](placement.md#the-allowed-hosts)) it
waits as `host` or `host_full` and the next ready task is tried in the same pass. The answer is asked again when the run is
written. The load of the host chooses among the allowed ones; with `placement.load: observe` what it would hold is
[recorded](placement.md#the-modes), and with `enforce` a host that is full or without a reading
[holds](placement.md#the-hold) the start in the same skip: wait kind `host_full`, no picker call, no run row, no stuck
budget and no stalled-loop question. A start whose picker runs is charged on its host until its run is written.

While the load can hold a start (`LoadWatch.Holds`), `dispatch` does not fill each project in turn but gives one start at
a time to the project whose offer comes first (`dispatch_offer.go`): the fix lane, then rank `top`, then rank
`normal`, each by longest waiting ([order of the waiters](placement.md#order-of-the-waiters)). The project's fill then
tries its offered task first and keeps its pick order otherwise (`fillTurn`). A project that starts nothing in its turn
is left out for the rest of the pass. With `off` and `observe` dispatch is unchanged.

### Lane slots and the waits-for invariant (FX-4 to FX-6)

Who occupies the fix lane is the table `lane_slots` (one row per occupant: task, project, lane `fix`, since), read by
`laneHolders` through `Store.LaneOccupants` and by the snapshot's waiting lines through `LaneOccupantsByProject` with the slot count `project_info.fix_lane_slots`.
`writeRun` takes the slot of a lane task in the transaction that sets it running and writes its run
(`Tx.TakeLaneSlot`, idempotent); `Tx.setTaskState` releases it in the transaction of every move to a state
`model.LeavesLane` names (`needs_owner`, `paused`, `failed`, `post_merge`, done, canceled). A resumed lane task is
queued without a slot and competes for one in lane order like any waiting lane task, in the lane's own slots past
`max_parallel`, so it starts ahead of ordinary tasks without re-claiming a slot it gave up. The fill re-reads the
slots before each pick, so two resumes in the same tick start at most as many runs as free slots; a queued task with
an old run is never a holder by itself, which made two resumed lane tasks wait on each other before (seen
2026-12-21). The serial `lanes` of `serial_parallel` stay derived from the open PRs (`model.Admit`): a holder there is
always admitted to continue its own PR, so it cannot wait on itself, and the invariant check below watches the fix
lane, where it could.

After each project's fill, `fillChecked` runs `checkInvariants` (`internal/sched/lane_invariant.go`). It builds the
waits-for graph (`model.WaitsFor`): a ready lane task the full lane keeps back waits on each holder, a queued task on
each open task of its `after`, and a ready task a dispatch hold keeps back on the hold's open fix task (read only
while a hold names a fix task). Two violations count. A **stale occupant** is a holder that is queued with no live run
and no picker while a lane task waits: one transaction frees its slot and appends `sched_invariant_violated`
(`kind=stale_occupant`), and the project is filled again, which starts the oldest waiting lane task (FX-5). A **wait
cycle** (`WaitsFor.Cycle`, the first in ID order, starting at its smallest ID) appends `sched_invariant_violated`
(`kind=wait_cycle`) on that task (FX-6); a cycle of `after` edges or holds alone is not changed, since only the owner
drops a dependency or lifts a hold. Each new violation sends one owner note (`InvariantNotePrefix`, notify key per
violation); the scheduler keeps the standing violations' keys per project and forgets those that cleared, so a
violation that comes back is reported again. An unreadable read, or a failed release or event write, fails the
project's step like a failed fill (FP-12).

Start now (CH-63): `fill` first runs `fillStartNow`, before the ordinary pass and also for a paused project. It
takes the ready tasks with `tasks.start_now` (`Store.StartNowTasks`; set by the owner's expedite with `now`, OA-95) in
lane order and starts each on the lowest free slot number (`load.anySlot`): past `max_parallel`, `fix_lane_slots`,
the hold fix's extra slot, the gate-return reservations, the serial rule and the PR limits (it is a lane task, so
`model.Admit` lets it through) and a pause; every start now is an owner intervention, so the slots it overruns are
bounded by the owner's own presses. It skips a task a picker holds, one backing off after a network failure or waiting
on the quota, and one a hold keeps back (`dispatchHold`: a stop hold stops it, a ci hold passes as for any expedited
task). A task blocked by `after` is not ready, so start now waits for its dependency. The start appends `fix_admitted`
(`fix lane task started now by the owner`), and the task's move to running clears the mark, so a later retry waits in
lane order again.

One fix-lane task per red cause (CH-39): a lane task records its cause in `fix_causes` (`model.FixCause`: the digest
cause key when fanind made the task and a test is named, test names and repository file paths read literally from its
text with `model.CauseOfText`; a task without a record is read from its own text). `store.EnterFixLane` is the one
way into the lane for `Expedite`, `--fix-for`; `queueSuspectFix` and `setCIHold` call `LaneMatch` first and return
or adopt the open task instead of creating a second one. A match is the same key, a shared test name or a shared
file, never a check name alone. Without `force`, a match leaves the task queued with `tasks.duplicate_of` set
(`store.Ready` skips it), appends `fix_duplicate`, and `noteDuplicate` prompts the open task's live worker with the
duplicate's text (`DupNoteHeader`). `settleDuplicates` runs on the open task's `merged` (duplicates cancelled and
superseded by it) and on its failed or canceled state (the oldest live duplicate enters the lane, the others are
re-pointed to it). A store error reading the lane tasks or a cause aborts the transaction: nothing is marked.

`model.Admit` lets a `high` task through the parked ceiling, except one labelled `learn`
([learn](learn.md#the-learn-task)), and the ceiling reason lists the parked PRs that hold it.

`watchParked` (`internal/sched/parked.go`) raises one `parked` question when a ready task is refused at the ceiling
and a parked PR that only the owner unparks has no open question of its own (`ownerParked`; the question names those
PRs), and one per fix-lane task that parks, naming the chain it blocks, unless the task has an open scope question (SC-32): one question per cause. Each closes once its cause is gone. The board
shows a waiting task under `next` with `blocked` and `waits (active PR #<n> of <task>)`. A `stop` hold (MG-9, GH-20)
comes first: it keeps even the tasks the limits let through.

- An owner task spawns at once and never runs the picker (PK-6). A review follow-up is one (OC-45).
- Any other task first runs the picker in `internal/pick` ([headless picker](headless-picker.md)). Its slot is
  held in memory while the picker runs.
  - A pick spawns with the picked hint and model.
  - `NOTHING` moves the task through running to done with detail `idle: <reason>`, and starts no worker (PK-3).
  - A failed pick spawns with an empty hint, so the worker chooses its own task (PK-4).
- The model follows `config.WorkerModel`: the owner's model, then the project's, then the picked one, then the
  kind's default. A kind without models gets none (PK-5).
- A pause with an expiry (`resume_at`) ends in the `pauses` loop phase: once the clock reaches it the scheduler
  runs `AutoResume` (`project_resumed`, detail `auto`) and un-stops the project; the next wake is armed for the
  earliest `resume_at`. A manual resume deletes the row and so the expiry; a restart reads it from the store (FP-13..FP-15).
- A pending pause is consumed before the picker and again in the spawn transaction. The project then starts no
  worker until `project_resumed`. The stop is stored: the consumed flag keeps its `project_pauses` row with
  `consumed_at`, and `Run` restores every such project as stopped on start, so a daemon restart spawns no worker
  there (SCENARIOS FP-2).
- A pause, pending or consumed, never holds an expedited fix-lane task: the lane still starts its tasks, one at a
  time (a second waits until the first parks or ends), and nothing else. A fix task does not consume a pending
  pause, and its merge, failure or park does not lift it; only `resume` or the expiry does. `fanin status` shows
  `project paused (fix lane open)` while the lane has an open task (SCENARIOS FP-20).

## Budgets (C-BUDGET)

Each queued budget check (UI-R09) tests the run's budget against the project's `budgets`. A Claude worker's status line
sends the tokens and the context share through `report.Service.Usage` ([worker contract](worker-contract.md#usage),
AW-14):

- `max_tokens_per_run`, on billable-weighted tokens (AW-38);
- `rollover_pct` of the context;
- `fix_rounds_per_run`.

Next to the fixed cap, a measured budget warns (AW-61): the median billable tokens of the finished runs of the run's
project, shape and model (the ledger median of QD-3, `Store.NeedTokens`) once `model.MinBudgetSamples` (5) exist. A run
reaching 3x or 6x of it appends `token_over_budget` (attrs `level`, `median`, `tokens`) and counts
`fanin_token_over_budget_total{level}`, once per run and level; the median is read at every check. The newest event
shows as `budget.over_budget` and `budget.token_median` in the snapshot and in `fanin status`. It never stops a run.

A spent budget on a live latest run hands the run over. A run that is gating returns its task to running. Once
the task has used `max_runs_per_task` runs, it moves to `paused` with `paused <agent>: <reason>; <n> of <m> runs
used` instead (past the limit: `<m> of <m> runs used, <k> extra granted by the owner`, AW-53); its work is saved
and pushed after the stop and the stuck question offers `open pr` (AW-51, AW-52). A full context alone first compacts a Claude run in place (AW-37). The format, the saved work and
the fallbacks are in the [handover spec](handover.md).

A run that has reported (`reported`) is not checked: its result is in and goes through its shape's rules, so a
`done_pr` is gated, never paused or handed over. Its budget counts again once a nudge sends it back to working
(AW-15).

Every pause ends the task's run: in the transaction that moves the task to `paused`, its open run ends `canceled`
with the `paused …` detail and its timers disarm. The loop then closes the worker's pane (`Runtime.Stop`; a
failure logs that it must be closed by hand), so the slot is free at once (AW-16). This holds for a spent budget,
the wall limit, spent review nudges and a second conflict.

## Open

- A pending pause does not stop a handover; the fresh run continues the task.
