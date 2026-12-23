# ADR-0031: The level deployed of a wait is what the running fanind records

Status: accepted

## Context

A task may wait for a task of another project ([spec](../spec/cross-project.md)). "Merged" and "merged and checked"
do not say that the fanind that runs contains the change, and that is what a task needs that uses a new fanin
feature. fanin already keeps a deploy record, for its own repository only (`self_deploy.project`).

## Decision

The level `deployed` means: **the running fanind has recorded that it contains the merge.**

- It exists only for the project fanin deploys. For any other project `@deployed` is refused with the way out.
- It holds at the moment the waiting task starts, not forever. A later start on another build does not count for tasks
  still queued; a task that has started is not touched, as after a revert of a merged task.
- It fails closed: record unreadable, running commit unknown, hook failed or never run means the wait stays.

Refused alternatives:

- **A per-project deploy signal.** A feature of its own; a project whose post-merge hook deploys it gets "deployed"
  from `@verified`.
- **Treating verified as deployed.** A passed hook on fanin only records the merge as pending; the running daemon
  would not contain it yet, so the waiting task would start without the feature.
- **Pulling started work back after a rollback.** It would stop or undo work already done for a rare case.

## Consequences

- The level is only as true as the record: a post-merge hook that does not run `deploy-self.sh record` leaves nothing
  pending, so deployed equals verified. Guards: `@deployed` is refused without a `post_merge_hook`, and `fanin doctor`
  warns about a record with no deployed commit.
- The record needs a lock around every read-change-write before the level can rely on it.
- A new event type `task_deployed`; no schema change.
