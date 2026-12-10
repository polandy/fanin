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
silent wait; the ceiling asks only about a parked PR that waits for the owner and has no question of its own, and
otherwise stays a waiting reason.

## Consequences

- Nothing new to keep consistent: the class follows the task, hold and suspect rows already stored.
- A deadlock needs `max_parked_prs` parked PRs and the owner's silence; both are asked about.
- Deferred: conflict catch-up after the next merge is derived as an owner trigger, not tracked.

## Amendment 2026-12-03: the slot and the PR lane are two limits

Measured over 7 days, the gate phase held a single-slot project's slot longer than the implementation did (fanin
56.5 h gating against 35.3 h running; framehive 17.7 against 5.4; glissando 14.4 against 7.8), while the worker sat
idle and the queue waited. The limits now bound different things:

- `max_parallel` bounds the workers that work: a run counts only in `starting`, `working` or `stalled`, so a task
  in `gating`, `post_merge` or merging takes no slot (it keeps its slot number).
- `max_active_prs` bounds the open PRs, gating ones included. It must be greater than `max_parallel` for the change
  to help; `fanin config validate` warns when it is not.
- A gate return (`gating` to `running`) needs a free slot like any start. It waits for one, and while it waits no
  queued new task takes the slot it will use, so a red PR never starves behind new work. The fix lane keeps its
  extra slot.

## Amendment 2026-12-10: more active PRs for disjoint scopes

With `max_active_prs: 1` every further task waited behind one PR, even when the two touched no common file (arch
review E09). A project may now set `max_active_prs_disjoint` (default: `max_active_prs`, so off; never below it):

- Past `max_active_prs` and below `max_active_prs_disjoint`, an ordinary task starts only when its `allowed_paths`
  are disjoint from those of every active PR's task (`scope.Disjoint`, SC-18). The check is conservative: any glob
  pair that could match a common path overlaps, and a task or PR without `allowed_paths` overlaps everything.
- The parked ceiling, the fix lane and the serial merge with re-gate stay: two disjoint PRs still merge one at a
  time, each re-gated on the new base.
- The scope is the declared one, not the PR's diff; a PR outside its scope is already red on `fanin/scope` (SC-1).
