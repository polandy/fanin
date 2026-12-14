# ADR-0021: Fix admission: a fix never waits behind a limit that the red it fixes occupies

Status: accepted (owner decisions 2026-12-02 to 2026-12-06, written down 2026-12-14)

## Context

ADR-0004 gave fixes a lane past `max_active_prs`, `max_parked_prs` and `max_parallel`. Measured waits of 165-362 min
for a fix, and a ci hold's fix task queued for over an hour, showed that a limit can still be taken by the very work
the fix would free: lane slots held by PRs that a hold stops from merging, or by a lane task whose own fix is queued
behind it.

## Invariant

A fix never waits behind a limit that the red it fixes occupies. If the red holds a slot, a PR place or a lane slot,
the fix does not queue behind that.

## Decision: the rules as built

- **`fix_lane_slots`** (integer >= 1, default 2, CH-19, CH-24): at most that many lane tasks run past
  `max_parallel`. A further one waits in lane order (`fix_lane_seq`, CH-22) and the waiting reason names the holders
  (CH-27).
- **Hold-blocked lane tasks take no slot** (CH-20, CH-26): a lane task that is paused, `needs_owner`, failed or
  gating behind a hold that stops its merge is parked and frees its slot.
- **The ci hold's fix always starts** (CH-28): `fixLaneBusy` never refuses it and it takes one physical slot past
  `max_parallel + fix_lane_slots` (`holdFixExtraSlots`).
- **One fix per cause** (CH-39): a second task for the same cause stays queued as `duplicate_of` the open fix;
  `--force` enters the lane anyway.
- **PRs park on the hold** (ADR-0004): a PR that a hold stops is parked and counts toward no ceiling it does not
  fill by waiting on the owner.
- **A fix of a running lane task** (CH-55, CH-56): a task added with `--fix-for` a running lane task is admitted
  without a free lane slot, one level deep (`model.MaxFixDepth`). A fix of that fix is refused with `fix_blocked`
  reason `depth` and one owner question.

## Owner decisions that still stand

- A stop hold blocks a fix too, but it is reported: a ready lane task under a stop hold raises `fix_blocked`
  (`stop_hold`) and one owner question (WD-27); it is never a silent wait.
- A merge hold blocks a fix's merge, not its run.
- No preemption: a running task is never stopped to make room for a fix.
- No rerun of red jobs to get a green: a red check gets a fix (TR-4 keeps its one operational rerun of a forge outage).

## Options rejected

- **A fixed limit of two lane tasks.** The first draft. Replaced by the configurable `fix_lane_slots` because a
  project with one slot needs one and a busy one needs more.
- **Preempt a running task for a fix.** Loses work; the lane's own slots and parking make it unnecessary.
- **Unlimited depth of fixes of fixes.** A runaway chain would fill every slot with fixes of fixes; one level is
  admitted and the next is an owner question.
- **Rerun red jobs.** Hides the cause and hands the owner a flake.
- **Let a stop hold pass for a fix.** A stop hold means the owner wants no work; the fix is reported instead.

## Differences from the first draft

The first draft allowed a fixed two lane tasks at once. It was replaced by `fix_lane_slots` (default 2). The draft
also counted a hold-blocked lane task as a holder; it now takes no slot (CH-26).

## Consequences

- Nothing new in the store: depth follows the `fix-for:` suspect rows already written by `--fix-for`.
- A fix chain deeper than one level needs the owner; see
  [`runbooks/fanind-cannot-schedule-its-fix.md`](../runbooks/fanind-cannot-schedule-its-fix.md).
