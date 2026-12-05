# Stats facts (metrics M03)

Scenarios: `docs/dev/scenarios/SF.md`. Concept: the owner-approved metrics concept; this page is the part that
ships with M03: the derivation, the watermark, the rebuild and the legacy parser.

## Truth and derivation

The event log and the token ledger are the only truth. `task_facts` and `run_facts` are a derived layer that can be
dropped and rebuilt at any time. `stats.Derive(Input) (TaskFacts, []RunFacts)` is a pure function of one task's
events, its run rows and its ledger rows; it reads no clock and no store.

- Outcome: a `merged` event gives `merged` (`finished_at` is the last one); otherwise the last `done`, `failed` or
  `canceled` task state; otherwise the task is open and `finished_at` is unset.
- Zero-touch: merged, no `worker_nudged` event, no real owner question, exactly one run. Artefact questions (the
  deadlock notice of a project) do not count.
- Questions are paired by class: an answer closes the oldest open question of its class, or the oldest overall
  when it carries no class. Only real questions add to `owner_wait_seconds`.
- Tokens: billable tokens of all ledger rows of the task (cache write 1.25, cache read 0.1, output 5), the nudge
  phase on its own, and `usd_eq`, which is NULL when any row has no price. A run's model is the one with the most
  billable tokens in that run.

## Watermark and update

`stats_state(last_seq, facts_version)` is one row. `Store.UpdateStats` re-derives every task with an event after
`last_seq` (all events of the task, not only the new ones, so the update equals a rebuild) and moves the watermark to
the last event, in the same transaction as the facts. Worker-phase ledger rows are booked without an event, so a trigger
on `token_usage` marks the task in `stats_dirty`; `UpdateStats` re-derives those tasks too and clears the marks in the
same transaction. A cost backfill that re-prices rows marks them the same way. A failed update leaves facts and watermark as they were.
A stored version other than `stats.FactsVersion` makes `UpdateStats` rebuild; the migration seeds version 0, so a
database from before this feature is backfilled at its first start. fanind runs `UpdateStats` at start, where an
error stops the start, and after each committed transition (`Store.Changed`), with no timer.

## Rebuild

`Store.RebuildStats` (`fanin stats rebuild`, `POST /api/v1/stats/rebuild`) re-derives every task that has events.
Facts of a task whose events are gone stay, since they are history the log no longer holds.

## Legacy parser

Events before typed attributes (M01) carry their meaning in `detail`. `stats/legacy.go` maps the known nudge
templates (and `compact`, `diagnosis`) to a nudge kind, tells a project deadlock notice (artefact) from any other
question (real), and reads the verdict out of `review_posted`, `review_failed` and `review_timed_out`. A text it does
not know becomes the kind `unknown`, never an error. Any fact read this way sets `legacy`. Typed attributes always
win; legacy review events are used only when the task has no `review_result`.

## Slot occupancy (metrics M04)

Scenarios SF-9 to SF-12. `capacity_changed` (attrs `host`, `slots`, `reachable`) is a daemon event: fanind records
each host's slots, the `max_parallel` of the projects placed on it, at start and after each config reload, and only
when they differ from the host's last event. There is no reachability probe yet, so `reachable` is always `true`;
a probe only has to call `Store.RecordCapacity`.

`slot_hourly(hour, host, busy_seconds, available_seconds, unreachable_seconds)` is derived by `stats.SlotHours` from
the capacity events and the run spans of `run_facts`, in the transaction of `UpdateStats`, up to the time of the last
event (`stats_state.slot_horizon`). Busy is the time a run existed on the host, available the time the slots existed,
so utilisation is `sum(busy) / sum(available)` over any window and host set. Unreachable time stays in available and is
also kept as `unreachable_seconds`. A run counts to its end (`ended_at`), an open run to the horizon, and a host has no
available time before its first event. An update recomputes from the hour of the old horizon, of the first new
capacity event or of the first run start of a re-derived task; a rebuild recomputes all hours, so the rows depend on
the capacity events that are still in the log. The facts version is 2, so databases before this are rebuilt once.
