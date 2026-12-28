# ADR-0042: The verify hold starts no step and the caller retries; it never ends a step

Status: accepted (owner task fanin-1770, design A cut down to its first two changes, 2026-12-28).

## Context

A drain for a self-deploy first holds new verify runs until those in flight ended (RP-53). On 2026-12-26 that hold
lasted 21 minutes. Six runs were in flight, but fanin's tier has one heavy step, so their steps ran one after another
on the host lease. The hold waited for a queue of tiers, most of them not running at all, and it pushed back every
`fanin_push` behind it.

On main one fact ends a verify step: its command returned. That frees the host lease, ends the drain's count and
answers the caller. Earlier rounds of PR #1068 also ended running steps from the drain: first by canceling the call
and inferring from a kill script whether the step was gone, then by a bounded hold (`self_deploy.verify_hold_max`)
whose cut ran the kill script on the step's host. Each review round found one more case where the kill's answer and
the real processes disagreed: a process in a group of its own outlived a cut that counted as worked, and a failed kill
in a gone worktree never released the lease.

## Options

- **P. Patch the kill on.** Close each finding as it comes. Every round added state that infers whether a step is gone.
- **A. The drain only asks, the caller retries, plus a bounded hold** that asks the step's host to end the step.
- **L. A without the bounded hold.** The hold starts no step and ends lease waits; a running step ends by itself. The
  hold lasts the rest of the longest step that runs (about 2 minutes that day, at most its `verify_timeout`).
- **D. Only the worker's `fanin` waits out a 503 `draining`.** Pushes are still held for the whole queue.
- **C. Steps outlive the restart and the new fanind adopts them.** Well over 1000 lines.

## Decision

Option L, with three invariants:

- **I1.** A tier's drain count and a heavy step's host lease end only when `runner.Run` of the step returned. No drain
  path cancels the step's context or kills its processes; `detached` ends only with fanind's stop, as on main.
- **I2.** The drain makes one request: held. No step starts and no lease wait goes on, so a tier that waits for the
  lease or stands between two steps answers `drain.ErrDraining`. It touches neither the count, the lease nor the
  stage. The hold becomes the full drain only when the last command returned.
- **I3.** fanind stores nothing about a refused call. The caller owns the retry: `fanin_verify` and `fanin_push` send
  again every 30 s while fanind answers 503 `draining`, for up to an hour (`selfdeploy.DrainLimit`). A progress note
  goes out every tenth round.

A bounded hold was left out on purpose: a kill from the drain could not prove that no process of the step lives on
beside the caller's repeat, and the hold alone already cuts the 21 minutes to about 2.

## Consequences

- If the hold has to wait for a running step, it waits. The step's own `verify_timeout` is the bound, and
  `deploy-self.sh` waits or gives up and cancels, as on main.
- A step that ends in the hold keeps its verdict. A fail stays a fail, and the pass of a last step stays a pass. A
  pass with steps left is refused at the next step.
- The kill of an ended run's step (VF-64 to VF-66) is as on main, byte for byte.
- The wire format is unchanged (`faninmcp.Protocol` and `MinProtocol` stay, ADR-0032). An older `fanin` on a worker
  host shows the 503 as before.
- Left as on main: a step past `verify_timeout`, or one stopped by fanind's own stop, survives on a remote host with
  the lease free. A restart starts with empty leases. Passes are kept in memory only, so after the restart every
  waiting caller runs its tier again.

## Deviations from the design

- The bounded hold of design A (`self_deploy.verify_hold_max` and its cut) is not built; see Decision.
- The worker's wait is scenario AW-75, the area of the worker's calls to fanind. The numbers RP-59 to RP-63 stay unused.
