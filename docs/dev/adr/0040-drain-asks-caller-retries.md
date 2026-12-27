# ADR-0040: A drain asks a verify step to end; it never decides that the step ended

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
- A kill that fails (ssh error, its 30 s limit, an unreadable process group) is logged once. The step keeps its lease and
  its place in the drain until its command returned or hit `verify_timeout`. Until then the stage stays `verify_hold`, and
  `deploy-self.sh` waits or gives up and cancels, as on main.
- The wire format is unchanged (`faninmcp.Protocol` and `MinProtocol` stay, ADR-0032). An older `fanin` on a worker
  host shows the 503 as before.
- Left as on main: a step past `verify_timeout`, or one stopped by fanind's own stop, survives on a remote host with
  the lease free. A restart starts with empty leases. Passes are kept in memory only, so after the restart every
  waiting caller runs its tier again.

## Deviations from the design

- The kill script stays byte-equal to main. It exits 0 when it finds no group file and leaves the cancel marker, so the
  wrapper does not start the step (VF-65). Only an unreadable group (an empty or non-numeric file) counts as a failed
  kill, not a missing file.
- A tier is also asked `refused` before the progress note of its next step, so a refused step sends no `verify: <step>`
  note for a step that never ran.
- The worker's wait is scenario AW-73, the area of the worker's calls to fanind. The numbers RP-60 to RP-63 stay unused.
