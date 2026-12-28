## Observability

Metrics, `fanin doctor` and structured logs ([spec](spec/observability.md)).

**OB-1**
- `GET /metrics` (metrics or owner token, OB-47) serves the Prometheus text format: tasks and runs per project and
  state, and the counters of runs started, nudges, merges and adapter errors. A store that cannot be read is
  a 500, never partial numbers.
- Source: —. Test: `internal/metrics/metrics_test.go`, `internal/api/metrics_route_test.go`. Mark: CHANGES (C-STORE).

**OB-2**
- Every number is counted from the store, so a store transition raises its counter in the same commit and a
  restart loses nothing.
- Source: —. Test: `internal/metrics/metrics_test.go`. Mark: CHANGES (C-STORE).

**OB-3**
- `fanin doctor` prints one row per check: config, store, herdr, forge auth and branch protection per project
  (`fanin/review` required), systemd. A component that does not answer is a FAIL row and exit 1, never ok. A check
  that cannot run here (a project on a remote host) is a `skip` with its reason. No token is printed.
- Source: —. Test: `internal/doctor/doctor_test.go`, `cmd/fanin/cmd_doctor_test.go`. Mark: CHANGES (C-CONFIG).

**OB-4**
- Every task-bound log line of the scheduler carries `project`, `task_id` and `run_id`.
- Source: —. Test: `internal/sched/logids_test.go`. Mark: CHANGES (C-LOG).

**OB-5**
- The snapshot's runs carry their nudges counted by kind (the template name), from the run's `worker_nudged`
  events.
- Source: —. Test: `internal/api/api_test.go`. Mark: CHANGES.

**OB-6**
- Given: LLM calls fanind causes: a worker run, a headless pick, plan or review.
- Then: every call books its tokens in the store's token ledger as input, cache creation, cache read and output,
  never merged. A worker run's usage updates are split by phase: `implementation`, each fix round (`fix-N`) and each
  other nudge (`nudge-<template>`); a nudge opens its phase, so the reading before it closes the phase before.
  The snapshot's `tokens` and `fanin overview` give totals per project, task shape, model and phase, with the
  billing-weighted figure (cache creation 1.25, cache read 0.1, output 5, against uncached input 1).
- For every headless caller a zero or absent `usage` is read from the answer's `modelUsage`. An answer where neither
  counts a token, or a worker phase left without any usage update, is booked as a missing reading and shown as
  `MISSING`; it is never counted as zero tokens. A failed call books nothing, except a review that started the model
  (SF-96).
- Source: —. Test: `internal/model/tokens_test.go`, `internal/store/usage_test.go`,
  `internal/runtime/headless/headless_test.go`, `internal/sched/tokens_test.go`, `internal/api/api_test.go`,
  `cmd/fanin/cmd_overview_test.go`. Mark: CHANGES (C-BUDGET).

**OB-7**
- Given: a task changes state.
- Then: its `task_state` event names the state the task left and the one it entered (`from`, `to`) next to the
  free-text detail. A `task_state` without both known states, or another event type with one, is refused; rows
  written before read with both empty.
- Source: —. Test: `internal/store/tx_test.go`, `internal/store/status_test.go`. Mark: CHANGES (C-STORE).

**OB-8**
- Given: a worker run whose status line names its Claude Code transcript.
- Then: each status-line update reads the transcript (the main file and every `subagents/*.jsonl` next to it) and
  sends, with the budget, the cumulative calls and tokens per model and main/subagent: input, cache write, cache
  read and output, one call per message id with its last usage, `<synthetic>` and a half-written last line skipped.
  A main-thread call whose context (input, cache write, cache read) reaches `rollover_pct` of the window is late.
  fanind books what grew since the run's last reading of that session into the run's current phase, per model and
  main/subagent, as it books headless calls. Worker behaviour does not change.
- An unreadable transcript still sends the budget and books one missing reading; a shrinking reading or a negative
  count is refused. A status line without a transcript path keeps the old uncached booking.
- Source: —. Test: `pkg/faninmcp/transcript_test.go`, `pkg/faninmcp/statusline_test.go`,
  `pkg/faninmcp/mcpconfig_test.go`, `cmd/fanin/cmd_workerusage_test.go`, `internal/model/transcript_test.go`,
  `internal/store/transcript_test.go`, `internal/report/transcript_test.go`, `internal/sched/resume_test.go`.
  Mark: CHANGES (C-BUDGET).

**OB-9**
- Given: a dated `prices` list in `fanin.yaml` (USD per million tokens of input, cache write, cache read, output per
  model and start day, OB-13).
- Then: the snapshot's `task_tokens` lists the newest 50 tasks with tokens: per model the totals, model calls, late
  calls, subagent tokens and USD-eq, and per task the PR, the USD-eq sum and the unpriced models. A model without a
  price has USD-eq `null` and is named in `unpriced`, never counted as 0. `fanin overview` prints one line per task
  of the project: tokens, USD-eq, cache-read share, late calls, subagent share and the quality record.
- A price table with a negative price, a missing kind or an unknown key stops fanind at start; an unreadable ledger
  fails the snapshot.
- Source: —. Test: `internal/config/prices_test.go`, `internal/store/transcript_test.go`,
  `internal/api/tokens_test.go`, `cmd/fanin/cmd_overview_test.go`.
  Mark: CHANGES (C-BUDGET).

**OB-10**
- Given: a task of shape pr.
- Then: the store keeps its quality record: the first review verdict (`ready` or `not_ready`, later ones do not
  change it), its fix rounds (CI, conflict and review nudges over all runs) and its red CI gate verdicts. An unknown
  verdict or task is an error.
- Source: —. Test: `internal/store/transcript_test.go`, `internal/sched/tokens_test.go`. Mark: CHANGES (C-BUDGET).

**OB-11**
- Given: a running scheduler.
- Then: `/metrics` lists `fanin_reconcile_repairs_total` (`reconciled` events), `fanin_late_reports_total`
  (`late_result` events), `fanin_tasks_without_driver` (the last reconciliation pass), `fanin_nudges_avoided_total`
  (a review, conflict or fix nudge withheld for a spent budget) and `fanin_oldest_gate_episode_seconds` (age at
  scrape time). Each is 0 without a loop or without the condition.
- Source: —. Test: `internal/metrics/loop_test.go`, `internal/sched/loopstats_test.go`. Mark: CHANGES (new).

**OB-12**
- Given: `models.aliases` in `fanin.yaml` (alias to canonical model name).
- Then: every ledger row is written under the canonical name; a name without an alias stays as it is and an empty
  name becomes `unknown`. An alias chain, an alias to itself or a price listed under an alias stops fanind at start
  with the key named.
- Source: —. Test: `internal/model/cost_test.go`, `internal/config/prices_test.go`, `internal/store/cost_test.go`.
  Mark: CHANGES (C-CONFIG).

**OB-13**
- Given: a price list with entries from different days for one model.
- Then: each booked delta is priced at the booking day's list price (an entry applies from its UTC day) and stored as
  `usd_eq` on the ledger row. Zero tokens cost 0; tokens of a model without a price give `null`, never 0, and a sum
  over a `null` row is `null`. A negative price, a duplicate model and day or a bad date stops fanind at start.
- Source: —. Test: `internal/model/cost_test.go`, `internal/config/prices_test.go`, `internal/store/cost_test.go`,
  `internal/api/tokens_test.go`. Mark: CHANGES (C-CONFIG).

**OB-14**
- Given: ledger rows written before the cost table, under other names or without `usd_eq`.
- Then: at start fanind renames them to the canonical name (merging into an existing row, each side priced at its
  own day) and prices every unpriced row that now has a price. A second run changes nothing; a ledger that cannot be
  read or written stops the start.
- Source: —. Test: `internal/store/cost_test.go`, `cmd/fanind/cost_test.go`. Mark: CHANGES (C-STORE).

**OB-15**
- Given: a working run whose worker calls `fanin_progress` without a note, or whose hooks send a tool-call beat.
- Then: the heartbeat is a telemetry row (`heartbeat`, `hook_progress`), never an event; it signals no store
  change, so it reaches no SSE client. A progress note with text, and the refused stop, update the run's one
  `run_progress` record in place (the newest note, the verify fold, the note count and the newest
  `store.ProgressNotesKept` notes) and append no event; for a run that is not `stalled` the write signals no
  change. A heartbeat, note or refused stop of a `stalled` run moves it back to `working` in the same
  transaction, and that `run_state` event (detail `progress`) is the only event it appends. A wrong run token
  changes nothing; a failed write fails the report call. The task read carries the record as `progress` of each
  run, and the task page reads its current note and kept notes from it. Since a note sends no stream event, an open
  task page whose newest run has not ended reads the task again every 20 s (`TP_NOTE_POLL_MS`), so a new note
  reaches its reports and the live view without a reload. `progress` events stored before the record
  stay until event retention removes them, and the readers still take them.
- Source: `docs/dev/spec/observability.md`. Test: `internal/report/hook_test.go`, `internal/report/report_test.go`,
  `internal/report/progress_record_test.go`, `internal/store/run_progress_test.go`, `internal/api/task_read_test.go`,
  `internal/api/hook_route_test.go`, `scripts/render/live.test.js`. Mark: CHANGES (new).

**OB-16**
- Given: heartbeats written as telemetry.
- Then: they wake no scheduler step. The stall timer counts the newest liveness row and the `at` of the run's
  `run_progress` record as activity, so a run that only sends heartbeats or notes is not stalled; a `hook_progress`
  row makes the run hooked, so its quiet pane is no stall, while a bare `heartbeat` is no hook.
- Source: `docs/dev/spec/observability.md`. Test: `internal/sched/telemetry_test.go`, `internal/sched/hook_test.go`,
  `internal/sched/progress_record_test.go`.
  Mark: CHANGES (new).

**OB-17**
- Given: `telemetry_retention` (default 336h).
- Then: once a day the scheduler prunes telemetry older than the limit into daily sums (SQ-15). A failing pass logs
  `telemetry retention failed`, keeps every row, fails no step and runs again an hour later.
- Source: `docs/user/configuration.md`. Test: `internal/sched/telemetry_test.go`. Mark: CHANGES (new).

**OB-21**
- Given: the config key `metrics.prometheus.enabled` (default false, live-reloadable).
- Then: off, `GET /metrics` answers 404; on, it serves the text format. An unknown key under `metrics` is a config
  error.
- Source: `docs/user/configuration.md`. Test: `internal/config/metrics_test.go`, `internal/metrics/facts_test.go`.
  Mark: CHANGES (metrics M09).

**OB-22**
- Given: stored task, run and CI facts, capacity events and review events.
- Then: a scrape adds histograms (cycle and stage times, owner-question wait), counters (finished tasks, reviews,
  CI runs, flakes, reverts, nudges, owner questions, billable tokens, USD-eq) and gauges (slots busy and capacity,
  oldest queued, last merge). Labels are low-cardinality: never a task, run or PR. A facts error is a 500, never
  a partial answer.
- Source: `docs/dev/spec/observability.md`. Test: `internal/metrics/facts_test.go`, `internal/store/metricsdata_test.go`,
  `internal/model/stats_derive_test.go`. Mark: CHANGES (metrics M09).

**OB-23**
- Given: a daemon restarted over the same database.
- Then: the facts-derived counters and histograms read the same as before the restart, as they are computed from
  the store at scrape time. Retention that deletes old facts lowers them.
- Source: `docs/dev/spec/observability.md`. Test: `internal/metrics/facts_test.go`. Mark: CHANGES (metrics M09).

**OB-24**
- Given: one phase of a scheduler loop step (events, timers, dispatch, reconciliation, a posted result, ...) that
  takes `SlowStep` (5 s, on the injected clock) or longer.
- Then: `sched: slow loop step` is logged at warn with `phase` and `took`; a faster phase logs nothing.
- Source: owner task fanin-692 (2026-12-07). Test: `internal/sched/step_test.go`. Mark: CHANGES (new).

**OB-25**
- Given: `event_rate.max_per_type` (default 1000, at least 1) and `event_rate.window` (default 10m), evaluated every
  minute on the injected clock.
- Then: a type with more events in the window than the limit raises one owner notice (type, count, top project and
  task) and one `event_rate_exceeded` event; a sustained burst stays one; the type is noticed again only after its
  count fell back to the limit or below; each type has its own alarm; under the limit nothing is raised. An unreadable
  count is an error, never a verdict. A bad or unknown `event_rate` key is a config error.
- Source: owner task fanin-724 (2026-12-07). Test: `internal/eventrate/eventrate_test.go`, `internal/store/eventrate_test.go`,
  `internal/config/eventrate_test.go`. Mark: CHANGES (new).

**OB-26**
- Given: a store with events from the last hour and older ones.
- Then: `fanin doctor` prints a `store-events` row with the database size and the events of the last hour per type,
  most frequent first; older events are left out.
- Source: owner task fanin-724 (2026-12-07). Test: `internal/doctor/doctor_test.go`. Mark: CHANGES (new).

**OB-27**
- Given: a database with rows in `events`, `timers`, `runs`, `ci_heads`, `telemetry` and `tasks`.
- Then: `Store.Size` returns the page size, page count, free page count, the WAL file size and the highest rowid of
  each of those tables on the reader connection; its row queries plan no scan of a table. `Store.TableBytes` adds
  bytes per table from `dbstat`, or none when the build lacks it. `GET /metrics` lists `fanin_db_bytes`,
  `fanin_db_wal_bytes`, `fanin_db_free_bytes` and `fanin_db_rows{table}` once a sample exists, and `fanin doctor`
  prints the same numbers in its `store-events` row.
- Source: owner task fanin-737 (2026-12-08). Test: `internal/store/size_test.go`, `internal/metrics/metrics_test.go`,
  `internal/doctor/doctor_test.go`. Mark: CHANGES (new).

**OB-28**
- Given: `store_budget.size_mb` (default 500), `wal_mb` (default 64) and `growth_per_day_mb` (default 50), sampled
  every minute on the injected clock.
- Then: a crossed budget raises one owner notice naming the number and the budget and makes `GET /api/v1/health`
  `degraded` with `problems`; still crossed an hour later it raises none; back under and crossed again it raises one
  more; still crossed a day after the last notice it raises one more. Growth is the change since the oldest sample of
  the last 24 hours scaled to a day, judged once the samples span ten minutes. A bad or unknown `store_budget` key
  is a config error.
- Source: owner task fanin-737 (2026-12-08). Test: `internal/dbsize/dbsize_test.go`, `internal/config/storebudget_test.go`,
  `internal/api/api_test.go`. Mark: CHANGES (new).

**OB-29**
- Given: `Store.Size` fails.
- Then: the failure is logged, health is `degraded` naming the unreadable size, no budget notice is raised, the
  sampler tries again at the next tick and the scheduler keeps running; a size that reads again clears the problem.
- Source: owner task fanin-737 (2026-12-08). Test: `internal/dbsize/dbsize_test.go`. Mark: CHANGES (new).

**OB-30**
- Given: `metrics.Timings` with one observation per histogram on the injected clock.
- Then: `GET /metrics` lists `fanin_gate_ci_wait_seconds`, `fanin_review_seconds`, `fanin_gate_fix_rounds`,
  `fanin_time_to_merge_seconds`, `fanin_task_state_seconds{state}`, `fanin_loop_step_seconds` and
  `fanin_store_wait_seconds` as histograms; the observation lands in its bucket and not the one below, `_sum` and
  `_count` follow, a second observation adds to the same series. Without timings every histogram and every task state
  is listed at 0. The whole scrape parses as Prometheus text.
- Source: owner task fanin-476 (2026-12-10). Test: `internal/metrics/timings_test.go`. Mark: CHANGES (new).

**OB-31**
- Given: a PR whose CI is pending for 20 minutes after its gate started, and a fanin review that runs 150 s.
- Then: the final gate read observes 1200 s in `fanin_gate_ci_wait_seconds` (from the task's last `gate_started`),
  and the review observes 150 s in `fanin_review_seconds`.
- Source: owner task fanin-476 (2026-12-10). Test: `internal/sched/timings_test.go`. Mark: CHANGES (new).

**OB-32**
- Given: a task merged two hours after it was created, or after two fix rounds.
- Then: the merge observes the time from `task_created` to the merge in `fanin_time_to_merge_seconds` and the fix
  rounds summed over the task's runs in `fanin_gate_fix_rounds`, once per merge.
- Source: owner task fanin-476 (2026-12-10). Test: `internal/sched/timings_test.go`. Mark: CHANGES (new).

**OB-33**
- Given: a task moved queued, running, gating, running, gating on the manual clock.
- Then: each committed transition observes the time spent in the state it leaves (since its last `task_state` event,
  else since it was created), so a state entered twice is observed twice; a rolled-back transition observes nothing.
- Source: owner task fanin-476 (2026-12-10). Test: `internal/store/observer_test.go`. Mark: CHANGES (new).

**OB-34**
- Given: a loop step whose spawn takes 2 s on the clock.
- Then: every loop step observes its duration in `fanin_loop_step_seconds`; that step lands between 1 s and 5 s.
- Source: owner task fanin-476 (2026-12-10). Test: `internal/sched/timings_test.go`. Mark: CHANGES (new).

**OB-35**
- Given: a clock that moves 3 ms between two reads.
- Then: each store transaction observes its wait for the write connection, 3 ms, in `fanin_store_wait_seconds`.
- Source: owner task fanin-476 (2026-12-10). Test: `internal/store/observer_test.go`. Mark: CHANGES (new).

**OB-36**
- Given: the reconcile tick, and a store whose row count fails.
- Then: `Store.RowCounts` counts the rows of `tasks`, `events`, `telemetry` and `runs` on the reader connection; the
  tick sets `fanin_store_rows{table}` (absent before the first sample). A failed count keeps the previous values,
  raises `fanin_store_row_errors_total` and is logged; a closed store answers an error.
- Source: owner task fanin-476 (2026-12-10). Test: `internal/store/observer_test.go`, `internal/metrics/timings_test.go`,
  `internal/sched/timings_test.go`. Mark: CHANGES (new).

**OB-37**
- Given: tasks in several projects and states, each with the time it entered its state (`state_since`: set by a
  state change only, never by a priority, rank or text edit; a task from before the column reads its creation time).
- Then: `fanin_task_state_age_seconds{project,state}` is the age at scrape time, on the injected clock, of the oldest
  task in that state, 0 without one; done and canceled have no series. The snapshot's tasks carry `state_since`.
- Source: owner task fanin-536. Test: `internal/metrics/state_age_test.go`, `internal/store/state_since_test.go`,
  `internal/api/snapshot_state_since_test.go`. Mark: CHANGES (new).

**OB-38**
- Given: `event_retention` (default 2160h, `0s` turns it off) and the daily retention pass (OB-17).
- Then: after the telemetry and CI prunes, the pass calls `Store.PruneEvents` with `now - event_retention` for
  tasks and `now - min(event_retention, 30 days)` for daemon events, in batches of `store.EventPruneTasks` tasks and
  `store.EventPruneDaemon` daemon events, each its own transaction, until a batch is not full, and logs
  `sched: events pruned` with the counts. A failed batch rolls back, is logged as `sched: event retention failed`,
  fails no step and runs again after `sched.RetentionRetry`. A negative or non-duration value is a config error;
  the key is live.
- Source: [ADR-0025](../adr/0025-event-retention.md), `docs/user/configuration.md`. Test:
  `internal/sched/event_retention_test.go`, `internal/config/event_retention_test.go`. Mark: CHANGES (new).

**OB-39**
- Given: a task whose older events the retention pass pruned.
- Then: `GET /api/v1/tasks/{id}` carries `events_pruned` (the count), and so does the JSON event page whose cursor
  starts before the pruned stretch; a later page and a task never pruned carry none. `fanin task events` prints
  `older events pruned: N` first, and the task page shows "Older events pruned (N)" under Activity. An unreadable
  prune mark is a 500, never a page without the notice.
- Source: [ADR-0025](../adr/0025-event-retention.md). Test: `internal/api/pruned_events_test.go`,
  `cmd/fanin/cmd_task_history_test.go`, `scripts/render/taskpage.test.js`. Mark: CHANGES (new).

**OB-40**
- Given: `archive_after` (default 336h, `0s` turns it off) and the daily retention pass (OB-17).
- Then: after the event prune, the pass calls `Store.ArchiveTasks` with `now - archive_after` in batches of
  `store.ArchiveBatchTasks`, until one is not full, and logs `sched: tasks archived` with the counts. A batch takes a
  `done` or `canceled` task whose facts finished before the window, whose events all lie at or below the stats
  watermark, that belongs to no milestone and that no learn task, lease, timer, open question, active hold or project
  lock names. It writes each task as one line (its rows by table) into `archive/<project>-<YYYY-MM>.jsonl.gz` beside
  the store (the month the task finished, UTC), then deletes the moved rows and writes a `task_tombstones` row. A
  `failed`, open or young task stays. `task_facts`, `run_facts`, the token ledger and the verify runs stay live; a
  stats rebuild keeps an archived task's facts. A negative or non-duration value is a config error; the key is live.
- Source: [ADR-0022](../adr/0022-archive-finished-tasks.md), `docs/user/configuration.md`. Test:
  `internal/store/archive_test.go`, `internal/archive/archive_test.go`, `internal/sched/archive_test.go`,
  `internal/config/event_retention_test.go`. Mark: CHANGES (new).

**OB-41**
- Given: a task that is only a tombstone.
- Then: `GET /api/v1/tasks/{id}`, and so `fanin task show`, loads its archive line into a throwaway store and answers
  the same `wire.TaskDetail` as before archiving, events included, also an event whose run id names another task's
  run. A task never archived is still a 404. A missing or corrupt archive
  file, or a file without the task's line, is a 500 naming the file, never a 404 and never an empty history.
- Source: [ADR-0022](../adr/0022-archive-finished-tasks.md). Test: `internal/api/archive_read_test.go`,
  `internal/store/archive_test.go`. Mark: CHANGES (new).

**OB-42**
- Given: an archive batch.
- Then: the order is write, verify, delete. The archive file is replaced atomically and read back; a write or
  read-back failure deletes nothing and is logged as `sched: archive failed`, fails no step and runs again after
  `sched.RetentionRetry`. A crash between the write and the delete leaves the task live; the next pass writes the
  same line again, giving the same file bytes and no second line. A task whose rows changed after the copy stays live
  (`changed`) and is taken by a later batch. A corrupt existing file is never written over.
- Source: [ADR-0022](../adr/0022-archive-finished-tasks.md). Test: `internal/store/archive_test.go`,
  `internal/archive/archive_test.go`, `internal/sched/archive_test.go`. Mark: CHANGES (new).

**OB-43**
- Given: archived tasks.
- Then: their ids stay taken: the next task id counts the tombstones and a create with an archived id is
  `ErrInvalid`. A wait (`after`) on an archived task, its `superseded_by` chain, the ready check, `DoneIDsOf` and the
  intake's wait check read the tombstone's state, title and chain like the live row.
- Source: [ADR-0022](../adr/0022-archive-finished-tasks.md). Test: `internal/store/archive_test.go`. Mark: CHANGES
  (new).

**OB-44**
- Given: the archive directory.
- Then: `fanin archive verify` re-reads every file and prints its size, tasks and rows per table, then checks that
  every tombstone's file holds its line; an unreadable file, a lost file or a lost line fails the command. `fanin
  doctor` shows a `store-archive` row with the archived task count, the file count and their total size.
- Source: [ADR-0022](../adr/0022-archive-finished-tasks.md). Test: `cmd/fanin/cmd_archive_test.go`,
  `internal/archive/archive_test.go`, `internal/doctor/doctor_test.go`. Mark: CHANGES (new).

**OB-45**
- Given: `fanin backup`.
- Then: after the store copy it copies every archive file into `archive/` of the backup directory, replacing each
  copy atomically; a copy that fails fails the backup.
- Source: [ADR-0022](../adr/0022-archive-finished-tasks.md), `docs/user/operation.md`. Test:
  `cmd/fanin/cmd_archive_test.go`. Mark: CHANGES (new).

**OB-46**
- Given: many results of background work (gate reads, verifies, worker events) that wait on the scheduler loop.
- Then: the loop applies every waiting one in the order they came before its next step, whatever woke it, at most
  `PostsPerTurn` (64) per turn; the rest follow after that step. Once ctx ended none runs any more; a drain or stop
  asked for meanwhile begins before the next one. Each result is timed on its own (OB-24).
- Source: owner task fanin-1798 (2026-12-26). Test: `internal/sched/post_test.go` (`TestPostsOfOneTurn`,
  `TestPostsAndTheEndOfTheLoop`). Mark: NEW.

**OB-47**
- Given: `metrics_token_env` in `fanin.yaml`, optional.
- Then: its token answers `GET /metrics` with 200 and is refused on every other registered route, reads included: 401
  on an owner, queue or confirm route, elsewhere the answer an unknown token gets. A wrong token is 401, the owner
  token keeps working. Unset or empty, only the owner reads `/metrics`. The config refuses a variable that is also the
  owner's, the queue's or the confirm token's, and `api.New` an equal value (`config.ErrMetricsTokenShared`), so fanind does
  not start. The token is compared in constant time and never logged; no child process gets the variable; a reload
  keeps the old one. `fanin doctor` skips it when unconfigured and fails on an empty variable or another token's value.
- Source: owner task fanin-1843 (2026-12-28). Test: `internal/api/metrics_token_test.go`,
  `internal/config/metrics_token_test.go`, `internal/doctor/metrics_token_test.go`,
  `cmd/fanind/metrics_token_test.go`. Mark: NEW.

**OB-48**
- Given: live runs in every task state.
- Then: `fanin_slots_busy` counts per host the runs for which `model.HoldsSlot` is true: starting, working or stalled,
  and the task does not gate, merge, pause or wait for the owner. A runs table that cannot be read is a 500.
- Source: owner task fanin-1843 (2026-12-28). Test: `internal/store/metricsdata_test.go`. Mark: NEW.

**OB-49**
- Given: `metrics_token_env` and the other secrets of the config.
- Then: the config refuses a variable that any other secret uses (`SecretEnvNames`, the trusted proxy's secret
  included). `api.New` and the `metrics-token` row of `fanin doctor` refuse a token whose value another of these
  variables holds, and one shorter than 32 characters (`MinMetricsTokenLen`); exactly 32 is accepted. The refusal names
  the variables and the minimum, never a value.
- Source: guard checks of PR #1095 (2026-12-28). Test: `internal/config/metrics_token_test.go`,
  `internal/api/metrics_token_test.go`, `internal/doctor/metrics_token_test.go`, `cmd/fanind/metrics_token_test.go`.
  Mark: NEW.
