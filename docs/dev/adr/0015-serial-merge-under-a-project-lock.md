# ADR-0015: Serial merge under a project lock, with a re-gate

Status: accepted, amended by [ADR-0035](0035-ordered-merge-turn.md) (the merge line in front of the lock)
and [ADR-0039](0039-full-ci-at-the-merge-turn-and-merge-train.md) (a merge needs a proof of the tested tree; a train member may lack the members before it)

## Context

[ADR-0014](0014-fanin-merges-green-prs-itself.md) has fanin merge green PRs. Two PRs of one project can be green at
the same time, and the second one was judged against a base the first one then changed. A merge also takes minutes
(forge call, post-merge hook), and fanind may be stopped or crash in the middle of it.

## Options

- **A. Merge in parallel, trust the forge.** The forge refuses a PR that is not mergeable. It does not see a green
  verdict that went stale because the base moved, a clash with the other PR, or a hold from a failed post-merge hook.
- **B. One in-memory mutex per project.** Serial inside one process. It is lost on a restart, so a restart in the
  middle of a merge cannot tell a dead holder from a live one, and a second daemon is not excluded.
- **C. A store lock per project with a lease, and a re-gate whenever the merge waited.** Serial across restarts; a
  dead holder's lock expires. Costs a gate read after each wait, and the lease needs renewal.

## Decision

Option C (`internal/sched/merge_serial.go`). `mergeOnce` takes the project lock through `store.AcquireLock` (holder
the task ID, lease `merge.lock_lease`). A held lock is waited for up to `merge.lock_wait` (`store.WaitLock`); a longer
wait goes to the owner. `renewLock` renews the lease every half lease. The holds, the base CI and the pre-merge
checks run only under the lock, so a merge that waits for the lock is not paused by the hold of the hook running
before it.

The gate is read again under the lock (`regate`) when the merge waited, when a held merge retries, when the owner's
go is bound to a head, and when no ready head is known. A red re-gate sends the worker back to work and the go
stands; a pending one reads again on its timers; a green one names the head to merge. `Merger.Merge` is bound to
that head (`forge.ErrHeadMoved` merges nothing and gates the new head). The lock is released after the merge and
hook; one lost to an expired lease is only logged, because the merge may still be running.

## Consequences

- Two merges of one project never overlap, across a restart; a dead holder blocks the project for at most
  `merge.lock_lease`.
- Every wait costs one gate read, and the re-gate is the reason a merge can turn into a nudge instead of a merge.
- A lock lost to a slow renew is not fatal to the merge in flight; the head binding still stops a stale merge.
- Revisit if a forge offers a merge queue that can require fanin's review and the owner's go as statuses (see
  ADR-0014).

Tested by the scenario prefixes MG (MG-1 to MG-6, MG-8, MG-11, MG-20, MG-22), RP (RP-6, RP-27) and CF (CF-3).
