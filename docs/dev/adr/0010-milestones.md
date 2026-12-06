# ADR-0010: Milestones as an opt-in increment per project

Status: accepted

## Context

fanin merges each task on its own. Some projects need to ship in increments: a goal, a bounded set of tasks, an
acceptance test of the whole and a release, with the owner deciding only at the start and at the acceptance.
Projects without that need must behave as before. fanin has no lessons path a retrospective could be written to.

## Options

- **A.** A milestone entity per project with its own state machine, driven by an idempotent advancer in the
  scheduler step; the owner touch points are ordinary owner questions on decision tasks fanin queues itself. Costs a
  table, a question kind and a role label per queued task.
- **B.** Milestones as labels on tasks, with the acceptance and release queued by hand. Costs nothing in the store,
  but every step needs the owner, which defeats the two-touch-point goal.
- **C.** Milestones in an external tracker (forge milestones). Ties fanin to one forge and makes an unreadable
  tracker a new failure path in the scheduler.

## Decision

Option A, opt-in per project with a `milestones` block. The acceptance verdict reuses the worker result: `nothing`
passes, `issue` fails with the failures separated by `;`. The retrospective goes onto the milestone row and its
close event, since there is no lessons path.

## Consequences

- One open milestone per project is enforced by the store, so two activations at once cannot both win.
- New unassigned work waits in backlog while a milestone is open; fix and PR follow-up work does not.
- The release PR waits for the owner's go by its label, whatever its title.
- The acceptance agent must follow the `;` convention; an acceptance without a verdict asks the owner.
- If a lessons store appears, the retrospective should be written there too.
