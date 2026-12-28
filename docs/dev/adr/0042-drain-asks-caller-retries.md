# ADR-0042: A drain asks a verify step to end; it never decides that the step ended

Status: accepted (owner task fanin-1770, design A, 2026-12-27).

## Context

A drain for a self-deploy first holds new verify runs until those in flight ended (RP-53). On 2026-12-26 that hold
lasted 21 minutes. Six runs were in flight, but fanin's tier has one heavy step, so their steps ran one after another
on the host lease. The hold waited for a queue of tiers, most of them not running at all, and it pushed back every
`fanin_push` behind it.

On main one fact ends a verify step: its command returned. That frees the host lease, ends the drain's count and
answers the caller. A first fix (PR #1068 up to 39bbcbea) added a second source of truth: the cut canceled the local
call, then a kill script's exit code, a group file and an in-memory retry inferred whether the step was gone. It also
moved the caller's retry into fanind (a `drain_repeats` table and a replay after the restart). Each review round
found one more case where that inferred state and the real process or the real caller disagreed.

## Options

- **P. Patch on.** Store the group file with the repeat row and kill before the replay. It closes one finding and adds
  a third copy of "is the step gone".
- **A. The drain only asks, release is observed, the caller retries.** About 260 lines.
- **L. A without the kill.** The hold lasts the rest of the longest step that runs (7 to 10 minutes that day).
- **D. Only the worker's `fanin` waits out a 503 `draining`.** Pushes are still held for the whole queue.
- **C. Steps outlive the restart and the new fanind adopts them.** Leases, counts, output and exit codes would have to
  survive a restart. The unit has `KillMode=mixed`. Well over 1000 lines.

## Decision

Option A, with three invariants:

- **I1.** A tier's drain count and a heavy step's host lease end only when `runner.Run` of the step returned. No drain
  path cancels the step's context; `detached` ends only with fanind's stop, as on main.
- **I2.** The drain makes two requests and nothing else. Held: no step starts and no lease wait goes on, so a tier that
  waits for the lease or stands between two steps answers `drain.ErrDraining`. Cut, at
  `self_deploy.verify_hold_max`: the kill script runs on the step's host, the same path as the end of a run (VF-66).
  Neither touches the count, the lease or the stage. The hold becomes the full drain only when the last command
  returned.
- **I3.** fanind stores nothing about a refused or stopped call. The caller owns the retry: `fanin_verify` and
  `fanin_push` send again every 30 s while fanind answers 503 `draining`, for up to an hour (`selfdeploy.DrainLimit`).
  A progress note goes out every tenth round.

P and C are rejected for the reason in Context: P keeps the inferred state, and C makes it larger.

## Consequences

- A step that ends in the hold keeps its verdict. A fail stays a fail, and the pass of a last step stays a pass. A
  pass with steps left is refused at the next step.
- A kill counts as worked only when no process of the step is left, whatever its group: the kill script ends the
  step's group, every process that carries the step's `FANIN_VERIFY_STEP` and every descendant of either, stopped
  first so none forks unseen, and lists them again after the kill. A step that moved work into a group or session of
  its own (`timeout`, `setsid`, job control) therefore cannot outlive a cut that answers `drain.ErrInterrupted`, and
  the caller's repeat never starts a second heavy step beside it.
- A kill that fails (ssh error, its 30 s limit, an unreadable process group, a process of the step still alive after
  it) is logged and repeated every 30 s. The step keeps its lease and its place in the drain until its command returned
  or hit `verify_timeout` and a kill found nothing of it left. Until then the stage stays `verify_hold`, and
  `deploy-self.sh` waits or gives up and cancels, as on main.
- The wire format is unchanged (`faninmcp.Protocol` and `MinProtocol` stay, ADR-0032). An older `fanin` on a worker
  host shows the 503 as before.
- Left as on main: a step past `verify_timeout`, or one stopped by fanind's own stop, survives on a remote host with
  the lease free. A restart starts with empty leases. Passes are kept in memory only, so after the restart every
  waiting caller runs its tier again.

## Deviations from the design

- The kill script is no longer byte-equal to main: killing the process group alone let a step's process in a group of
  its own outlive a cut that counted as worked, and the repeat started a second heavy step in the same worktree. The
  wrapper now marks every process of the step, and the kill fails while one is left (see Consequences). Without a group
  file it still leaves the cancel marker, so the wrapper does not start the step (VF-65); a missing file is no failed
  kill, an unreadable group (an empty or non-numeric file) is. A process that clears its environment and leaves both
  the group and its parent is not found.
- The worker's wait is scenario AW-75, the area of the worker's calls to fanind. The numbers RP-60 to RP-63 stay unused.
