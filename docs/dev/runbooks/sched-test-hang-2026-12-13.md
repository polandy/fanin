# Sched test hang on main, 2026-12-13

`make ci-test` on main timed out after 10m. `TestQuotaPlanFault/QD-5` sat 8 min in `harness.settle`
while `Scheduler.Run` idled in its select; `TestPreGoRemote/GT-13` only waited on a `t.Parallel` slot.

## Cause

The loop plans a quota wait in a step and computes its wake afterwards. If the clock passes the wait's
end between the two (the test advances it right after the planned event), `nextQuotaWake` saw an ended
wait and returned no wake. Nothing else was due, so the loop never stepped again.

## Fix

`nextQuotaWake` wakes the loop once, now, for a wait that ended unwoken (`plannedWait.woken`).
Covered by `TestQuotaPlanWake`.
