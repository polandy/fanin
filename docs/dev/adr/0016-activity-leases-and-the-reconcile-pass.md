# ADR-0016: Activity leases and the reconcile pass (edge plus level triggering)

Status: accepted

## Context

The scheduler reacts to events (edge triggering): a result row gates, a timer fires, a review ends. Background work
(a gate read, a review, a pre-go check, a pick, a plan run, a merge) runs off the loop and can hang, die with the
process, or return after the world moved on. A lost event or a cut-off turn then leaves an open task that nothing
moves. An in-memory flag per activity does not survive a restart, and a hung activity never clears it.

## Options

- **A. Edge triggering only, with in-memory flags.** Simple. A lost event or a hung activity strands a task for good.
- **B. A timeout in each activity.** Bounds the activity, but nothing notices a task left with no driver, and a
  result that returns late still applies.
- **C. A store lease per activity plus a level-triggered reconcile pass.** The lease is the flag, it expires, and a
  pass over store rows repairs any open task without a driver. Costs a table, a token check on every result and a
  bounded set of repairs.

## Decision

Option C. Every background activity holds a row in the `leases` table, one per task and kind
(`internal/sched/lease.go`, `model.Lease*`). `takeLease` stores it and returns a ctx that ends with the lease. The
term is the activity's own limit plus `LeaseSlack` (10 min) (`leaseTerm`). The loop ends the lease by its token
before it applies a result (`endLease`); a lease that ended before drops the result with a warning
(`LeaseStaleLog`).

The reconcile pass (`WD-8`, `internal/sched/repairs.go`) runs at the first step and every `ReconcileEvery`, in plain
Go over store rows, with no LLM call and no nudge. `expireLeases` ends each expired lease with a `reconciled` event
in one transaction, cancels the activity and restarts or reports it per kind (`expired` callback). The pass repairs
a gap at most `ReconcileMaxRepairs` (3) times per task and reason, with `ReconcileBackoff` (60 s, 2 min, 4 min); the
counts live in `task_loop.repairs`. A gap that still stands moves the task to `needs_owner` with a stuck question
(`reconcile_loop`). An unreadable lease or store is an error, never a verdict.

## Consequences

- A hung or lost activity ends in a restart of that activity or in the owner's question, never in silence.
- A late result cannot apply twice or after its replacement: the token decides.
- Every new background activity must take a lease and name what its expiry does.
- Repairs are bounded, so a repair that does nothing becomes an owner question instead of a loop.
- A `review` or `merge` lease keeps a result file across a restart for the start to act on
  ([ADR-0017](0017-restart-resumption-from-store-rows.md)).

Tested by the scenario prefixes WD (WD-8, WD-9, WD-16), RP (RP-15, RP-21 to RP-25) and MG (MG-22).
