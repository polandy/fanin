## 46. Stats facts

**SF-1**
- `stats.Derive` turns one task's events, its runs and its ledger rows into one `task_facts` row and one `run_facts`
  row per run, and reads no clock. `task_facts`: project, `created_at`, `first_started_at`, `first_gating_at`,
  `finished_at`, `outcome`, runs, nudges by kind, reviews, `first_review` verdict, real and artefact questions,
  `owner_wait_seconds` (real questions only, each answered question paired with the oldest open one), red gate
  verdicts, billable tokens, nudge-phase tokens, `usd_eq` and `zero_touch`.
- Source: —. Test: `internal/stats/derive_test.go`. Mark: CHANGES (metrics M03).

**SF-2**
- A task ends `merged` (a `merged` event; `finished_at` is its time), `done` (state done without a merge), `failed`,
  `canceled`, or stays open with `finished_at` unset. A reopened task takes its last state. `zero_touch` is a merged
  task with no `worker_nudged`, no real question and exactly one run; artefact questions do not count.
- Source: —. Test: `internal/stats/derive_test.go`. Mark: CHANGES (metrics M03).

**SF-3**
- `run_facts` carries host, normalised model (the one with the most billable tokens), start, end, run state and the
  billable tokens by phase (`implementation`, `fix`, `nudge`). `usd_eq` is the row sum and `null` when a ledger row
  of the run is unpriced, never 0.
- Source: —. Test: `internal/stats/derive_test.go`. Mark: CHANGES (metrics M03).

**SF-4**
- Events written before `attrs` carry their reason in `detail`. The legacy parser reads a `worker_nudged` detail
  (the template name, `compact`, `diagnosis`) as its kind, a deadlock question as `artefact` and any other as
  `real`, and a `review_posted`, `review_failed` or `review_timed_out` without a `review_result` as a review
  verdict. A fact row built from any parsed event has `legacy` set; attrs always win over the parser; an unknown
  nudge detail counts under `unknown`.
- Source: —. Test: `internal/stats/legacy_test.go`. Mark: CHANGES (metrics M03).

**SF-5**
- `UpdateStats` re-derives every task with an event after the watermark `last_seq`, and every task whose ledger rows
  changed since (marked in `stats_dirty`, as worker tokens are booked without an event), and moves the watermark to the
  last event read, in one transaction; it rebuilds instead (SF-6) when the stored `facts_version` differs from
  `stats.FactsVersion`: the facts and the watermark commit together or not at all. A run that
  stopped between an event and the watermark derives the same rows again. An unreadable event is an error and
  leaves facts and watermark as they were.
- Source: —. Test: `internal/store/stats_test.go`. Mark: CHANGES (metrics M03).

**SF-6**
- `RebuildStats` recomputes the facts of every task that has events from the event log and the ledger and gives the
  same rows as the incremental update; facts of a task whose events are gone are kept. A stored
  `facts_version` that differs from `stats.FactsVersion` (every database before the first update) makes
  `UpdateStats` rebuild; at the current version it only updates.
- Source: —. Test: `internal/store/stats_test.go`. Mark: CHANGES (metrics M03).

**SF-7**
- `fanin stats rebuild` calls `POST /api/v1/stats/rebuild` (owner token) and prints the tasks and runs it rebuilt;
  without the stats service the endpoint answers 500, and a failed rebuild is an error that names the cause.
- Source: —. Test: `internal/api/stats_route_test.go`, `cmd/fanin/cmd_stats_test.go`. Mark: CHANGES (metrics M03).

**SF-8**
- fanind updates the facts when an event is committed, not on a timer: it runs `UpdateStats` at start and
  after each committed transition.
- Source: —. Test: `cmd/fanind/stats_test.go`. Mark: CHANGES (metrics M03).
