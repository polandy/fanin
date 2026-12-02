# ADR-0004: Active and parked PR limits with a fix lane replace one open PR per project

Status: accepted (owner decision 2026-12-02)

## Context

CH-8 allowed one open fanin PR per project, whatever its task state. A PR paused on a red outside its diff, failed
or waiting for the owner blocked every other task, including the suspect fix that would unblock it: a deadlock that
needed a hand-opened ci hold. Stage 1 of the no-deadlock design removes it.

## Options

- **A. Keep one open PR, exempt more tasks.** Each new fix kind needs its own exemption; parked work still blocks.
- **B. Store a PR class and park reason on the task.** A new task state to keep consistent with the gate, holds and
  suspect waits.
- **C. Derive the class from the task state and its holds, limit active and parked PRs apart, give fixes a lane.**

## Decision

C. A PR is active (running, gating, queued), parked (paused, needs_owner, failed, merge held) or free. A project
admits an ordinary task below `max_active_prs` (1) and `max_parked_prs` (2). The fix lane (ci-hold fix, suspect fix,
`--fix-for`) passes both limits and `max_parallel` through the one extra slot, one task at a time, marked by
`tasks.fix_lane`. Chain tasks lose their exemption. A parked PR names its reason and unpark trigger: fix merged,
hold lifted, or the owner. Reaching the parked ceiling and a parked fix-lane task are owner questions, never a
silent wait.

## Consequences

- Nothing new to keep consistent: the class follows the task, hold and suspect rows already stored.
- A deadlock needs `max_parked_prs` parked PRs and the owner's silence; both are asked about.
- Deferred: conflict catch-up after the next merge is derived as an owner trigger, not tracked.
