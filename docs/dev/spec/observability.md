# Observability

Structured logs with IDs, Prometheus metrics, `fanin overview` and `fanin doctor` (concept: Observability;
scenarios OB-1 to OB-4, OB-47, OB-48, ST-2).

## Metrics

`internal/metrics` renders the text format at scrape time from `store` count queries (`TaskCounts`, `RunCounts`,
`EventCounts`), so a restart loses nothing and a transition raises its counter in the commit that appends its
event. A store error is a 500 with the cause; the endpoint never answers with partial numbers.

| Metric | Type | Labels | Source |
|---|---|---|---|
| `fanin_build_info` | gauge | `version`, `commit` | always 1; the build version and commit of the running fanind (BV-2) |
| `fanin_tasks` | gauge | `project`, `state` | tasks per state, every state listed |
| `fanin_runs` | gauge | `project`, `state` | runs per state of their task's project |
| `fanin_runs_started_total` | counter | `project` | `run_started` events |
| `fanin_nudges_total` | counter | `project` | `worker_nudged` events |
| `fanin_merges_total` | counter | `project` | `merged` events |
| `fanin_green_discarded_total` | counter | `project` | `green_discarded` events: a green result thrown away because a caught-up PR had to catch up again; expected 0 (MG-49) |
| `fanin_reconcile_repairs_total` | counter | `project` | `reconciled` events (OB-11) |
| `fanin_reconcile_loops_total` | counter | `reason` | repairs that kept failing and went to the owner; restarts at 0 with the daemon (WD-16) |
| `fanin_merge_retries_total` | counter | `reason` | retries of a pre-go check or merge (`pre_go_lease`, `merge_lease`, `store_error`); restarts at 0 with the daemon (MG-22, RP-27) |
| `fanin_resources_open` | gauge | `kind` | registered resources not yet released, summed over projects, every kind listed (SW-6) |
| `fanin_pick_fallbacks_total` | counter | `project` | `pick_fallback` events (PK-11) |
| `fanin_late_reports_total` | counter | `project` | `late_result` events (OB-11) |
| `fanin_tasks_without_driver` | gauge | | open tasks the last reconciliation pass found without a driver (unobserved run, missing timers, unread gate, running without a live run, `post_merge` without its merge, gating idle after a merge error, or none of the drivers of WD-30), each task once; 0 until the first pass (OB-11, WD-30) |
| `fanin_nudges_avoided_total` | counter | | nudges withheld because a budget (fix rounds, tokens, context, review or conflict nudges) was spent; counted in the process, so it restarts at 0 (OB-11) |
| `fanin_reconcile_deferrals_total` | counter | | reconciliation passes that were due while store events were unread and waited, at most `ReconcileMaxDefer` (WD-8); counted in the process, so it restarts at 0 |
| `fanin_api_streams_open` | gauge | | SSE streams and waits of the API holding a slot of `api.max_streams` (AC-10) |
| `fanin_api_streams_refused_total` | counter | | SSE streams and waits refused with 503 over `api.max_streams` (AC-10); counted in the process, so it restarts at 0 |
| `fanin_task_state_age_seconds` | gauge | `project`, `state` | age at scrape time of the oldest open task in the state (`tasks.state_since`, moved by a state change only), 0 without one; no series for done and canceled (OB-37) |
| `fanin_oldest_gate_episode_seconds` | gauge | | age at scrape time of the oldest open gate episode, 0 without one (OB-11) |
| `fanin_stalled_projects` | gauge | | projects the loop raised as stalled (ready task, no worker, no event for `loop_stall_after`) that have not recovered (WD-13) |
| `fanin_stall_alarms_total` | counter | | stalled project loops raised to the owner; counted in the process, so it restarts at 0 (WD-13) |
| `fanin_phase_violations_total` | counter | | task phase changes the transition table does not list, each refused with its write (`model.ErrPhaseTransition`, the failed step's log line names it); counted in the process, so it restarts at 0 (RP-47, RP-49) |
| `fanin_state_budget_held_total` | counter | `cause` | budget checks that did not count the budget: `drain`, `verify` or `slot` (WD-34); restarts at 0 |
| `fanin_state_budget_exceeded_total` | counter | `phase` | tasks past a `budgets.state` limit without progress, one per phase and start; counted in the process, so it restarts at 0. The age itself is `fanin_task_state_age_seconds` (WD-28) |
| `fanin_adapter_errors_total` | counter | `adapter` (`hook`, `notify`), `project` | `hook_failed`, `notify_failed` events |
| `fanin_host_load_per_core` | gauge | `host` | 1-minute load per core of the last reading; no series without a current one (LD-9) |
| `fanin_host_memory_available_bytes` | gauge | `host` | available memory of the last reading; no series without a current one |
| `fanin_host_full` | gauge | `host` | 1 while the host is over a limit, 0 with room or unknown ([placement](placement.md#the-rule)) |
| `fanin_host_would_hold_total` | counter | `host` | starts that went ahead only because no hold is in force; restarts at 0 with the daemon (LD-9) |
| `fanin_host_idle_places` | gauge | `host` | the free places of a host that has had them for 15 minutes while work that may run there waits, else 0; in every `placement.load` mode ([placement](placement.md#the-idle-watch), LD-22) |
| `fanin_events_suppressed_total` | counter | `type` | events the store's write budget dropped, every observation type listed; counted in the process, so it restarts at 0 (SQ-22) |

Without any task the series carry `project=""` and the value 0. `GET /metrics` is off by default (`metrics.prometheus.enabled`, live; 404 when off, OB-21).

It needs the metrics token or the owner (OB-47). The metrics token (`metrics_token_env`, optional) is for the scraper:
it opens `GET /metrics` and no other route, so a leaked one shows numbers and changes nothing. Without it, or with its
variable empty, only the owner reads the metrics, anyone else gets 401. How the token is checked is in
[api](api.md#owner-token). The dashboard over these metrics is in
[grafana-dashboard](../concepts/grafana-dashboard.md).

### Fact series (scenarios OB-22, OB-23)

With the switch on, `internal/metrics` also derives series from the stored facts at scrape time, so a restart
loses nothing (OB-23); retention that deletes old facts lowers them. Labels are `project`, `outcome`, `verdict`,
`conclusion`, `phase`, `model`, `host`, `kind`, `stage`; never a task, run or PR.

| Series | Type | Meaning |
|---|---|---|
| `fanin_task_cycle_duration_seconds{project}`, `fanin_task_stage_duration_seconds{stage}` | histogram | cycle time and its queue, implementation and gate stages |
| `fanin_tasks_finished_total{outcome}` | counter | finished tasks |
| `fanin_reviews_total{verdict}`, `fanin_first_reviews_total{verdict}` | counter | review results, first review per task |
| `fanin_ci_runs_total{project,conclusion}`, `fanin_ci_flakes_total`, `fanin_reverts_total` | counter | stored CI data only: single runs plus the folded daily counts |
| `fanin_nudges_by_kind_total{kind}`, `fanin_owner_questions_total{kind}`, `fanin_owner_question_wait_seconds` | counter, histogram | nudges, real owner questions and their wait |
| `fanin_billable_tokens_total{project,phase}`, `fanin_model_billable_tokens_total{model}`, `fanin_cost_usd_total{project}` | counter | tokens, and USD-eq at list price |
| `fanin_slots_busy`, `fanin_slots_capacity`, `fanin_slot_busy_seconds_total` | gauge, counter | per host; busy counts, from the live runs and not the facts (`Store.HostRuns`), those that hold a slot at the scrape (`model.HoldsSlot`, OB-48): a run whose task gates, merges, is paused or waits for the owner holds none; a run without a host counts on `local` |
| `fanin_last_merge_timestamp_seconds`, `fanin_oldest_queued_task_timestamp_seconds`, `fanin_oldest_gate_episode_timestamp_seconds`, `fanin_stats_rollup_last_success_timestamp_seconds` | gauge | staleness |

## Watchdog (scenario WD-12)

`internal/watchdog` feeds systemd's watchdog. When `NOTIFY_SOCKET` and `WATCHDOG_USEC` are set (the unit has
`WatchdogSec`), the scheduler loop sends `WATCHDOG=1` through `Deps.Beat` after each completed iteration (step,
flush, wake computation) and after each post it applied, at most once per a quarter of the interval. Nothing else
feeds it: a loop that is stuck in a step or a post stops feeding and systemd restarts fanind. An idle loop wakes at least every `ReconcileEvery` (60 s), so
`WatchdogSec` must stay well above that; the unit uses 180 s. A bad `WATCHDOG_USEC` stops fanind at start; a failed
send is logged and tried again. Without the variables the feeder is off. A daemon with no `loop: fanin` project has no loop to feed from: a
ticker (`Feeder.Run`, every quarter of the interval) feeds instead, so the unit's `WatchdogSec` never restarts it.

## Build info (scenario BV-2)

`version.CommitID` is the `-X ...version.Commit` stamp (`make build`, the flake), else the `vcs.revision` of
`go build`, else `unknown`. `GET /api/v1/health` and the snapshot carry `commit` next to `version`, the metric
`fanin_build_info` has the `commit` label, and `fanin status` leads with `fanind <version> (<commit>)`.

### Deploy status (scenario DP-20)

What an operator reads to answer "is main deployed, and is main healthy": `snapshot.deploy` (`running`, `merged`, `deployed`, `deployed_at`, `behind`, `pending`) and `snapshot.drain.deploy`, plus `GET /api/v1/deploy/main` for the CI state of the self-deploy project's main head. The web view [Deploy status](ui.md#deploy-status-scenario-ui-r59) shows them together. `deployed_at` is the time `fanin deploy deployed` recorded; the record file keeps it as `deployed_at`.

## Token accounting (scenario OB-6)

The `token_usage` table is the ledger; `run_phase` holds the phase each run is in. Headless calls (pick, plan,
review) book one row each, with the model that ran them, and a `token_usage` telemetry row with counts and model,
never an event (SQ-17). A worker's
usage updates add to the row of the run's current phase (`implementation` until the first nudge); `nudgeWith` opens
the next phase in the same transaction that counts the nudge: `fix-N` when it counted a fix round, else
`nudge-<template>`. A phase left with no update books one missing reading. For every
headless caller a zero or absent `usage` is read from the answer's `modelUsage`; `headless.Usage.Missing` marks a
reading where neither counts a token. A failed call books nothing, except a review that started the model (SF-96). A
status line without a transcript path carries no cache split; its tokens are
then uncached input and output.

`GET /api/v1/snapshot` lists `tokens`: totals per project, task shape, model (empty: the kind's default) and phase,
with `calls`, `missing`, the four counts and `billable`. Billable is weighted against uncached input: cache
creation 1.25, cache read 0.1, output 5.

## Worker transcripts (scenario OB-8)

- **OB-8.1** `fanin worker-usage` reads `transcript_path` of its status line: the main JSONL and the
  `<session>/subagents/*.jsonl` files. An assistant line counts once per `message.id`, with its last usage; model
  `<synthetic>` and a half-written last line are skipped. A sidechain line or a subagent file is subagent usage.
- **OB-8.2** It sends the cumulative reading `{session, groups}` with the budget, one group per model and
  main/subagent: calls, late calls and the four counts. A main-thread call is late when its input, cache write and
  cache read reach `context_window_size × FANIN_ROLLOVER_PCT / 100`; fanind writes `FANIN_ROLLOVER_PCT` (the
  project's `rollover_pct`) into the run's `mcp.json`.
- **OB-8.3** An unreadable transcript sends `transcript_unread` instead; fanind books one missing reading into the
  current phase. Without a transcript path the budget alone is booked as before.
- **OB-8.4** fanind keeps the last reading per run, session, model and main/subagent in `run_transcript` and books
  the growth since then into `token_usage` (columns `model_calls`, `late_calls`, `subagent`). A reading below the
  last one is refused (`ErrInvalid`); no growth books nothing.

## Price table and per-task tokens (scenario OB-9)

- **OB-9.1** `prices` in `fanin.yaml` is a dated list, see OB-13. There are no built-in prices.
- **OB-9.2** USD-eq is Σ count × price / 10⁶, stored per ledger row (OB-13) and summed by the snapshot. A model
  without a price has USD-eq `null`; a task with one is listed in `unpriced` and has no USD-eq sum.
- **OB-9.3** The snapshot's `task_tokens` holds the 50 tasks with the newest ledger rows: project, task, title,
  shape, PR (from the latest run's result, else the task), the per-model totals with `usd_eq`, `unpriced` and the
  quality record. Each `tokens` entry carries `model_calls`, `late_calls`, `subagent` and `usd_eq` too.
- **OB-9.4** `fanin overview` prints, after the token totals, `worker tokens per task:` with one line per task:
  `#<pr>` or `no PR`, task, title, tokens, USD-eq (`%.4f` or `unpriced (<models>)`), cache-read share of the input
  side, late of model calls, subagent share of all tokens, first review, fix rounds and red CI.

## Model names, dated prices and backfill (scenarios OB-12 to OB-14)

- **OB-12.1** `models.aliases` maps a name the worker reports to the canonical model name. The ledger stores the
  canonical name; an empty name is `unknown`. An alias that points at another alias or at itself, or a price under
  an alias, is a config error.
- **OB-13.1** `prices` lists `{model, from, input, cache_write, cache_read, output}` (USD per million tokens). The
  price of a row is the entry with the latest `from` (a UTC day) not after the booking day.
- **OB-13.2** `token_usage.usd_eq` holds the price of each booked delta at the booking day. A growing row adds the
  new delta's price; `null` stays `null` until the backfill. No price for a model with tokens is `null`, zero tokens
  are 0. The snapshot sums `usd_eq`; the sum is `null` if any row is.
- **OB-14.1** At start fanind runs `BackfillCost` in one transaction: it renames non-canonical rows (a worker-phase
  row merges into the existing canonical row after both sides were priced at their own day), then prices all rows
  with `usd_eq IS NULL` that have a price. It is idempotent. A change of `models` or `prices` applies live to new
  rows; history follows at the next start. A failure stops the start.

## Quality record (scenario OB-10)

- **OB-10.1** `task_quality` keeps per task the first review verdict; only the first `ready` or `not_ready` is
  stored.
- **OB-10.2** Every gate verdict that is red for CI (cause or also) adds one red CI run.
- **OB-10.3** Fix rounds are summed over the task's runs: fix rounds plus review nudges.

## fanin overview

Prints a `Gate` block of the gating tasks ([daemon](daemon.md) "Gate phase lines"), then the snapshot's board per
project: done this run (count and the newest four), next, waiting for owner,
holds (with the `fanin hold lift` command) and decisions, then the project's token totals, if it has any (one line
per shape, model and phase; a missing reading is flagged) and its worker tokens per task (OB-9.4).
`fanin overview [project...]`.

## fanin doctor

`fanin doctor` (needs `--config`) prints a table `CHECK SUBJECT STATUS DETAIL` and exits 1 on any `FAIL` row.

| Check | Subject | How |
|---|---|---|
| `config` | | `config.Load`; an invalid config fails every dependent row |
| `store` | | the file exists, passes `quick_check` and opens read-only; pending migrations are a `warn` and skip `store-events` and `store-archive`, a newer schema fails (SQ-55) |
| `store-backups` | | the `<db>.pre-N-to-M.bak` files next to the store and their total size (SQ-11) |
| `store-archive` | | the archived task count, the files in `archive/` next to the store and their total size; fail when the directory or the tombstones cannot be read (OB-44, [store](store.md#archive)) |
| `store-events` | | the database size (file plus WAL) and the events of the last hour per type, most frequent first (OB-26) |
| `herdr` | | `herdr workspace list`; `skip` when no worker kind runs in herdr |
| `forge-auth` | project | `gh auth status`, or an authenticated `GET /api/v1/user` on a Gitea forge |
| `branch-protection` | project | the base branch requires `fanin/review` (`gh api`, or Gitea's `branch_protections`) |
| `verify-skill` | project | with `verify_run`: `.claude/skills/<skill>` exists on `origin/<base>` (VF-5) |
| `pre-go-host` | project | with `pre_go_check_host`: `ssh <host> true` answers without a prompt (GT-13) |
| `verify-host` | project | with `verify_run`: the host is `local` and the checkout is a directory (VF-6) |
| `moved-key` | project | `warn` per [moved key](autopilot.md#the-moved-key-auto_answer) the config still writes (AU-22) |
| `systemd` | `fanind` | `systemctl is-active fanind` is `active` |

Every call goes through `runtime.Runner`. The Gitea token goes to `curl` on stdin, never into argv. Every detail is
scrubbed of the configured token values and of anything that looks like a credential. A project on a remote host
is a `skip` with its reason: run `fanin doctor` there.

## Event rate alarm (scenarios OB-25, OB-26)

A runaway writer once appended 8.6M identical `queue_waiting` events in 22 hours. `internal/eventrate` evaluates the
log every minute on the injected clock: `store.EventRates` counts the events of the window per type (a bisection over
the sequence number finds the window start, the `events_type` index counts), so no state is lost on a restart. A type
with more than `event_rate.max_per_type` events (default 1000) in `event_rate.window` (default 10m) raises one owner
notice (high priority, key `event-rate/<type>`) naming the type, the count and the top project and task, and appends
one `event_rate_exceeded` event (no project, detail the same text). The type is noticed again only after its count
fell back to the threshold or below. An unreadable count is an error in the log, never a verdict. `fanin doctor`
shows the same per-type counts for the last hour next to the database size.

The alarm only reports; the store's event write budget cuts the writer off (see
[store](store.md#event-write-budget-scenarios-sq-22-to-sq-25)). Each `event_suppressed` raises the same owner notice
from the scheduler, high priority with the key `event-rate/<suppressed type>` and the same dedup state, so a burst
the watcher already reported is not reported twice.

## Database size budget (scenarios OB-27 to OB-29)

The database once grew from 50 MB to 1.6 GB, its WAL past 400 MB, unnoticed. `internal/dbsize` samples
`Store.Size` every minute on the injected clock, on the store's reader connection: `PRAGMA page_size`, `page_count`,
`freelist_count`, the WAL file size and `MAX(rowid)` of `events`, `timers`, `runs`, `ci_heads` (`ci_runs` has no rowid), `telemetry` and
`tasks` (an index-less b-tree end read; a test asserts no plan scans a table). `Store.TableBytes` reads `dbstat`
per table, but it walks every page, so only `fanin doctor` calls it, and only when the driver build has the module.

The sample feeds `fanin_db_bytes`, `fanin_db_wal_bytes`, `fanin_db_free_bytes` and `fanin_db_rows{table}` (absent
until the first sample). Three budgets, set in `store_budget` ([config](config.md#store_budget)): the file, the
WAL, and the growth of file plus WAL per day. Growth is extrapolated from the oldest sample within 24 hours, once
the samples span ten minutes, so a runaway shows within hours.

A crossed budget raises one high-priority owner notice (key `db-size/<size|wal|growth>`) and `GET /api/v1/health`
answers `status: degraded` with `problems` naming the number and the budget. The notice repeats at most once a
day while the budget stays crossed; it comes again at once after the number fell back under and crossed again. A
failing `Size` is logged, listed as a problem in health, raises no budget notice and never stops the sampler or the
scheduler.

## Duration histograms (scenarios OB-30 to OB-36)

`internal/metrics.Timings` holds histograms fanind observes in the process on the injected clock; like the other
in-process counters they restart at 0 with the daemon. Every histogram is listed at zero before its first
observation; the bucket bounds are the `*Buckets` variables in `internal/metrics/timings.go` (seconds, rounds for
fix rounds). The type is a small hand-written histogram, no client library.

| Metric | Type | Labels | Observed |
|---|---|---|---|
| `fanin_gate_ci_wait_seconds` | histogram | | at a gate's final read: the time since the task's last `gate_started` (OB-31) |
| `fanin_review_seconds` | histogram | | around each fanin review run (OB-31) |
| `fanin_gate_fix_rounds` | histogram | | at each merge, fanin's or an outside one: the fix rounds summed over the task's runs (OB-32) |
| `fanin_time_to_merge_seconds` | histogram | | at each merge: the time since the task was created (OB-32) |
| `fanin_task_state_seconds` | histogram | `state` | after the commit of each task transition: the time the task spent in the state it leaves, since its last `task_state` event into it, else since it was created; every state listed; a rolled-back transition observes nothing (OB-33) |
| `fanin_loop_step_seconds` | histogram | | around each scheduler loop step (OB-34) |
| `fanin_store_wait_seconds` | histogram | | in each store transaction: the time to get the one write connection (OB-35) |
| `fanin_store_rows` | gauge | `table` | `COUNT(*)` of `tasks`, `events`, `telemetry` and `runs` on the reader connection at the end of each reconciliation pass; absent until the first sample (OB-36) |
| `fanin_store_row_errors_total` | counter | | row counts that failed; the gauge keeps the last sample (OB-36) |

`fanin_store_rows` is the exact count, next to `fanin_db_rows` (the highest rowid, which overstates after pruning).

### Reading the ADR-0004 hours

[ADR-0004](../adr/0004-active-and-parked-pr-limits.md) weighs the hours tasks spend gating against the hours they
spend running. `fanin_task_state_seconds` observes a stay when it ends, so the hours of a window are

```promql
increase(fanin_task_state_seconds_sum{state="gating"}[7d]) / 3600
increase(fanin_task_state_seconds_sum{state="running"}[7d]) / 3600
```

summed over all tasks; a stay still open at the window end counts in the window it ends in. `_count` is the number
of stays, and `histogram_quantile` over `_bucket` gives the typical one. The 2026-12-03 amendment's numbers came
from the event log; the histogram gives the same reading live.

## Telemetry and liveness (scenarios OB-15 to OB-17)

Heartbeats, hook tool-call beats and headless token readings go to the `telemetry` table, not the event log
(see [store](store.md#retention)). They wake no scheduler step and reach no SSE client (OB-15).

- **OB-15** A progress note (`fanin_progress` with text, a verify note, the hook's refused stop) updates the run's
  one `run_progress` record in place instead of appending a `progress` event: it wakes no scheduler step and no
  SSE client. Only a note or heartbeat of a `stalled` run appends an event, the `run_state` that moves it back to
  `working`, in the same transaction. Why: progress events were a fifth of the event log, about seven per run,
  each an audit row that woke every reader, while only the stall timer and the handover read them. The task page
  keeps the newest `store.ProgressNotesKept` (10) notes of a run from the record; older single notes are gone.
- **OB-16** The stall timer counts a run's newest heartbeat or hook beat and its progress record's `at` as
  activity, next to its newest event; a quiet pane is ignored once the run has a `hook_progress` row. The loop's
  stall check with no busy worker (`LastEventAt`) still reads events only.
- **OB-17** fanind runs a retention pass at start and then every 24 hours (`sched.RetentionEvery`): telemetry
  older than `telemetry_retention` (default 14 days) is rolled into `telemetry_daily` and deleted. The pass logs
  `sched: telemetry pruned` with the row count; a failure logs `sched: telemetry retention failed` and retries
  after an hour (`sched.RetentionRetry`). Telemetry pruning deletes no event.
- **OB-38** The same pass then prunes events ([ADR-0025](../adr/0025-event-retention.md)): it calls
  `Store.PruneEvents` with `now - event_retention` for tasks and `now - min(event_retention, 30 days)` for daemon
  events, in batches of `store.EventPruneTasks` tasks and `store.EventPruneDaemon` daemon events, each its own
  transaction, until a batch is not full. It logs `sched: events pruned` with `tasks`, `task_events`,
  `daemon_events` and `batches`. A failed batch rolls back whole and is logged as `sched: event retention failed`,
  and the pass runs again after `sched.RetentionRetry`. `event_retention: 0s` turns it off.

## Logs

Every task-bound line carries `project`, `task_id` and `run_id` (`sched.logFor`); `internal/sched/logids_test.go`
runs the dispatch, spawn failure, timeout and nudge paths and checks every line.
