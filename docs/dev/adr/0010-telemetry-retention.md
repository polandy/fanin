# ADR-0010: Telemetry apart from events, with a retention pass

Status: accepted

## Context

The store kept everything, and the event log held heartbeats, hook tool-call beats and headless token readings
next to the events decisions read. These rows are most of the log, every one woke the scheduler and every SSE
client, and nothing reads them after a few hours: liveness wants the newest beat, cost wants the ledger. The store
spec said pruning would need its own ADR (arch review E06).

## Options

- **A.** Keep them as events forever. Nothing to build; the log, the wake-ups and the SSE traffic keep growing with
  every worker minute.
- **B.** Delete old events of those types. Smaller log, but events stop being an audit trail that is never
  rewritten, and every reader of the event log has to know which types may vanish.
- **C.** Move them to a `telemetry` table that wakes nothing, read liveness from it, and let a daily pass roll rows
  older than `telemetry_retention` into `telemetry_daily` sums and delete them. Two more tables and a scheduler
  pass; per-beat detail older than the window is gone.

## Decision

C. This pass deletes no event; telemetry keeps 14 days row by row (configurable) and daily sums after that. A kind
that a decision reads from the event log stays an event: a text progress note, the refused stop, and the heartbeat
of a stalled run, which un-stalls it.

## Consequences

The event log and its wake-ups shrink to what decisions read. Liveness reads two sources (events and telemetry).
Cost history stays in the `token_usage` ledger, which the pass does not touch. If per-beat history is ever needed
beyond the window, raise `telemetry_retention`; the migration moved old rows, so seqs have gaps.
