## Stats facts

**SF-1**
- `model.Derive` turns one task's events, its runs and its ledger rows into one `task_facts` row and one `run_facts`
  row per run, and reads no clock. `task_facts`: project, `created_at`, `first_started_at`, `first_gating_at`,
  `finished_at`, `outcome`, runs, nudges by kind, reviews, `first_review` verdict, real and artefact questions,
  `owner_wait_seconds` (real questions only, each answered question paired with the oldest open one), red gate
  verdicts, billable tokens, nudge-phase tokens, `usd_eq` and `zero_touch`.
- Source: —. Test: `internal/model/stats_derive_test.go`. Mark: CHANGES (metrics M03).

**SF-2**
- A task ends `merged` (a `merged` event; `finished_at` is its time), `done` (state done without a merge), `failed`,
  `canceled`, or stays open with `finished_at` unset. A reopened task takes its last state. `zero_touch` is a merged
  task with no `worker_nudged`, no real question and exactly one run; artefact questions do not count.
- Source: —. Test: `internal/model/stats_derive_test.go`. Mark: CHANGES (metrics M03).

**SF-3**
- `run_facts` carries host, normalised model (the one with the most billable tokens), start, end, run state and the
  billable tokens by phase (`implementation`, `fix`, `nudge`). `usd_eq` is the row sum and `null` when a ledger row
  of the run is unpriced, never 0.
- Source: —. Test: `internal/model/stats_derive_test.go`. Mark: CHANGES (metrics M03).

**SF-4**
- Events written before `attrs` carry their reason in `detail`. The legacy parser reads a `worker_nudged` detail
  (the template name, `compact`, `diagnosis`) as its kind, a deadlock question as `artefact` and any other as
  `real`, and a `review_posted`, `review_failed` or `review_timed_out` without a `review_result` as a review
  verdict. A fact row built from any parsed event has `legacy` set; attrs always win over the parser; an unknown
  nudge detail counts under `unknown`.
- Source: —. Test: `internal/model/stats_legacy_test.go`. Mark: CHANGES (metrics M03).

**SF-5**
- `UpdateStats` re-derives every task with an event after the watermark `last_seq`, and every task whose ledger rows
  changed since (marked in `stats_dirty`, as worker tokens are booked without an event), and moves the watermark to the
  last event read, in one write transaction (derived beforehand on a read snapshot, SF-35); it rebuilds instead (SF-6) when the stored `facts_version` differs from
  `model.FactsVersion`: the facts and the watermark commit together or not at all. A run that
  stopped between an event and the watermark derives the same rows again. An unreadable event is an error and
  leaves facts and watermark as they were.
- Source: —. Test: `internal/store/stats_test.go`. Mark: CHANGES (metrics M03).

**SF-6**
- `RebuildStats` recomputes the facts of every task that has events from the event log and the ledger and gives the
  same rows as the incremental update; facts of a task whose events are gone are kept. A stored
  `facts_version` that differs from `model.FactsVersion` (every database before the first update) makes
  `UpdateStats` rebuild; at the current version it only updates.
- Source: —. Test: `internal/store/stats_test.go`. Mark: CHANGES (metrics M03).

**SF-7**
- `fanin stats rebuild` calls `POST /api/v1/stats/rebuild` (owner token) and prints the tasks and runs it rebuilt;
  without the stats service the endpoint answers 500, and a failed rebuild is an error that names the cause.
- Source: —. Test: `internal/api/stats_route_test.go`, `cmd/fanin/cmd_stats_test.go`. Mark: CHANGES (metrics M03).

**SF-8**
- fanind updates the facts when an event is committed, not on a timer: it runs `UpdateStats` at start and
  after committed transitions (at most once per interval, SF-36).
- Source: —. Test: `cmd/fanind/stats_test.go`. Mark: CHANGES (metrics M03).

**SF-9**
- `capacity_changed` is an event of fanind itself (no project). Its attrs are `host` (non-empty), `slots` (a whole
  number, 0 allowed) and `reachable` (`true` or `false`); any other key or value is `ErrInvalidAttrs`.
- Source: —. Test: `internal/model/attrs_test.go`, `internal/model/event_test.go`. Mark: CHANGES (metrics M04).

**SF-10**
- `model.SlotHours` gives busy, available and unreachable slot-seconds per hour and host, from the capacity timeline
  and the run spans: a run over an hour boundary splits between the hours, a capacity change in the middle of an hour
  weights each part by its time, a capacity from before the window carries in, an open run lasts to the horizon and a
  host without a capacity event has no available time. Time in which a host is unreachable counts as available and
  is also listed as unreachable.
- Source: —. Test: `internal/model/stats_slots_test.go`. Mark: CHANGES (metrics M04).

**SF-11**
- `UpdateStats` writes `slot_hourly` from the `capacity_changed` events and `run_facts`, up to the time of the last
  event, in the transaction of the facts. A later update recomputes from the hour of the old horizon or of the first
  new change, and an update without news leaves the rows as they are; `RebuildStats` gives the same rows.
- Source: —. Test: `internal/store/slots_test.go`. Mark: CHANGES (metrics M04).

**SF-12**
- fanind records the slots of each host (the `max_parallel` of the projects placed there; hosts without projects
  have 0) at start and after each config reload, and `Store.RecordCapacity` appends a `capacity_changed` event only
  for a host whose slots or reachability differ from its last event; an invalid host entry appends nothing. fanind
  has no reachability probe yet, so it records every host as reachable.
- Source: —. Test: `internal/store/slots_test.go`, `cmd/fanind/capacity_test.go`, `internal/reload/reload_test.go`.
  Mark: CHANGES (metrics M04).

**SF-13**
- `model.Rollup` sums task facts, ledger rows and slot hours into hourly rows `(hour, project, metric, dimension, sum,
  count)`: `finished` by outcome, `zero_touch` (zero-touch merges over merges), `nudges` by kind, `questions` by class,
  `red_gates`, `tokens` by model (billable) and the slot metrics by host (`slot_busy`, `slot_available`,
  `slot_unreachable`, project empty). A task counts in the hour it finished and open tasks count nowhere; tokens and
  slot seconds count in the hour they were booked. It is pure: the same input gives the same rows.
- Source: —. Test: `internal/model/stats_rollup_test.go`. Mark: CHANGES (metrics M06).

**SF-14**
- `UpdateStats` writes `stats_hourly` in the transaction of the facts, from the hour a change can touch (the creation
  of a re-derived task, the slot hours it recomputed). An update without news leaves the rows as they are, and an
  update after news gives the rows of `RebuildStats`.
- Source: —. Test: `internal/store/rollup_test.go`. Mark: CHANGES (metrics M06).

**SF-15**
- Hours older than 90 days are folded into `stats_daily` (day = midnight UTC) with the same sums, then deleted from
  `stats_hourly` and `slot_hourly`; days are kept without limit. A rebuild recomputes only from the compaction mark
  (`stats_state.compacted_to`), so it neither brings back hourly rows nor changes a day. The check runs in each
  update and folds once per new day.
- Source: —. Test: `internal/store/rollup_test.go`. Mark: CHANGES (metrics M06).

**SF-16**
- Facts of a task that finished more than 400 days ago are deleted (`task_facts`, `run_facts`) with the daily
  compaction, and neither an update nor a rebuild writes them again; their daily sums stay.
- Source: —. Test: `internal/store/rollup_test.go`. Mark: CHANGES (metrics M06).

**SF-17**
- `Store.PruneEvents` (event retention, ADR-0025) and `Store.ArchiveTasks` (ADR-0022, OB-40, after a verified
  archive write) are the only paths that delete events. `PruneEvents` deletes only events at or
  below the stats watermark. A task goes whole: only a terminal task whose facts finished before the window and
  whose events all lie below the watermark and before the window, never an open task of any age. It never deletes a
  `capacity_changed` event or the newest daemon event of a project and type, and nothing while the stored facts
  version differs from `model.FactsVersion`. One call is one transaction of at most its batch sizes; a failed batch
  rolls back whole and the next call prunes it. A pruned task gets a `pruned_tasks` mark, and its facts are final:
  a rebuild, a facts version bump and a later ledger mark keep them unchanged.
- Source: [ADR-0025](../adr/0025-event-retention.md). Test: `internal/store/rollup_test.go`,
  `internal/store/prune_test.go`. Mark: CHANGES (metrics M06).

**SF-18**
- `range` on the stats routes is `today`, `1h`, `12h`, `24h`, `2d`, `7d` or `30d`, a rolling window `(from, now]`;
  `today` starts at 00:00 UTC and an empty range is `7d`. A merge exactly at `from` counts in the window before, one
  exactly at now in this one. An unknown range, metric, `by` or `bucket` is a 400 that names the parameter and the
  valid values, and the store is not read.
- Source: —. Test: `internal/model/stats_query_test.go`, `internal/store/statsquery_test.go`,
  `internal/api/stats_query_route_test.go`. Mark: CHANGES (metrics M07).

**SF-19**
- `GET /api/v1/stats/summary` answers every metric over the range and over the same span before it: merged PRs,
  cycle time p50/p85, lead time p50, first-review ready ratio, zero-touch ratio, runs and tokens per merge, tokens,
  real owner questions, red CI ratio and slot utilisation, each with samples, coverage and, beside tokens, the USD
  list-price equivalent (null when a row is unpriced). A ratio, percentile or mean without samples is null, a count
  is 0. An unreadable store is a 500, never an empty answer. Responses match the OpenAPI schemas.
- Source: —. Test: `internal/model/stats_query_test.go`, `internal/api/stats_query_route_test.go`. Mark: CHANGES
  (metrics M07).

**SF-20**
- `GET /api/v1/stats/series` answers one metric per hour for ranges up to `2d` and `today`, per UTC day for `7d`
  and `30d`. Buckets are UTC-aligned, the first one clipped to the window, and the counts add up to the summary's.
- Source: —. Test: `internal/model/stats_query_test.go`, `internal/api/stats_query_route_test.go`. Mark: CHANGES
  (metrics M07).

**SF-21**
- `GET /api/v1/stats/breakdown` splits a metric by `project` (every metric but slot utilisation, any range), `host`
  (slot utilisation) or `model` (tokens), sorted by key. A project with finished tasks but no merge shows merged 0.
- Source: —. Test: `internal/model/stats_query_test.go`, `internal/api/stats_query_route_test.go`. Mark: CHANGES
  (metrics M07).

**SF-22**
- `GET /api/v1/stats/tasks` lists the tasks behind a metric, worst first, with their page link (`/#/task/<id>`);
  their samples add up to the metric's. `bucket` (the RFC 3339 start of a series bucket) narrows it to that bucket.
  Ledger rows without a task form one row without an ID; slot utilisation has no drill-down (400).
- Source: —. Test: `internal/model/stats_query_test.go`, `internal/api/stats_query_route_test.go`. Mark: CHANGES
  (metrics M07).

**SF-23**
- `GET /api/v1/stats/health` answers the facts watermark against the newest event, the facts version against this
  fanind's, the compaction and slot horizons, coverage per metric over 30 days and the gaps: stale facts, events
  behind, legacy facts, unpriced ledger rows and host hours without capacity.
- Source: —. Test: `internal/store/statsquery_test.go`, `internal/api/stats_query_route_test.go`. Mark: CHANGES
  (metrics M07).

**SF-24**
- `model.DefaultTargets` holds the owner's initial targets (2026-12-02): cycle p50 at most 45 min, p85 at most 2 h,
  first-review ready ratio at least 0.60, zero-touch ratio at least 0.40, touch-free ratio at least 0.40 (SF-99), tokens per merge at most 1.5M, red CI ratio
  at most 0.10, slot utilisation 0.35 to 0.80; regression: 20 % worse than the previous window with at least 20
  samples.
- Source: —. Test: `internal/model/stats_targets_test.go`. Mark: CHANGES (metrics M08).

**SF-25**
- `Targets.Assess` gives a measure a status: `too_little_data` when the value is missing or has fewer samples than
  `min_sample` (no colour), else `missed` when it is outside its target, else `regressed` when it moved in its bad
  direction by more than `relative` against the previous window (which also needs `min_sample` samples), else `ok`.
  A value exactly on the target or exactly at the threshold is not a miss and not a regression. A measure without a
  target is not judged (SF-72); slot utilisation has a band and no regression direction.
- Source: —. Test: `internal/model/stats_targets_test.go`. Mark: CHANGES (metrics M08).

**SF-26**
- The service level expectation of cycle time p85: `Targets.SLE` answers the target, the observed p85, the share of
  merged tasks of the window that merged within the target, the sample count and whether the expectation is met
  (observed p85 at most the target). Without a p85 target or without samples `met` is null.
- Source: —. Test: `internal/model/stats_targets_test.go`. Mark: CHANGES (metrics M08).

**SF-27**
- `fanin.yaml` takes `stats.targets.<measure>` as `{min, max}` (cycle times as durations such as `45m`, the others as
  numbers) and `stats.regression` as `{relative, min_sample}`; an unset key keeps its default, an unknown measure or key
  is an error, and the key is live.
- Source: `stats`. Test: `internal/config/stats_test.go`. Mark: CHANGES (metrics M08).

**SF-28**
- `GET /api/v1/stats/summary` carries per metric its `target`, `status`, `regressed` and `change` against the previous
  window, and an `sle` block for cycle time p85; the targets come from the live config.
- Source: —. Test: `internal/api/stats_query_route_test.go`. Mark: CHANGES (metrics M08).

**SF-29**
- A gate return that waits for a slot appends `slot_wait_started` once per wait, however often its gate is read again.
  The wait ends at the task's next state change (running, a park, a cancel); its seconds add to
  `return_slot_wait_seconds` and the wait to `slot_waits`. A repeat inside an open wait (after a restart) counts once;
  a task that never waits has zero.
- Source: —. Test: `internal/sched/admission_test.go`, `internal/sched/slots_gating_test.go`, `internal/model/stats_derive_test.go`. Mark: CHANGES (#620).

**SF-30**
- The facts of a task carry its seconds in `running` (`working_seconds`) and in `gating` (`gating_seconds`), its
  queued seconds from creation to the first run start (`queued_seconds`) and, when merged, the seconds from its first
  `done_pr` report to the merge (`pr_open_seconds`). Only closed stretches count, so the same events give the same facts.
- Source: —. Test: `internal/model/stats_derive_test.go`. Mark: CHANGES (#620).

**SF-31**
- The scheduler appends `queue_waiting` (attr `kind`, a wait kind) when the dominant reason a queued task waits
  changes, paused projects included; the same kind again appends nothing. A kind this task had recorded within the last
  minute is not recorded again (neither row nor event); it is recorded at the first pass after the minute if it still
  holds, and a kind it did not have is recorded at once. A restart writes no duplicate, a failed write records neither
  row nor event. Time within the minute counts under the last recorded kind. The derivation sums each queued stretch into
  `queued_by_kind` under the kind last named; a repeat of the same kind changes nothing.
- Source: —. Test: `internal/sched/queue_wait_test.go`, `internal/store/queue_wait_test.go`, `internal/model/stats_derive_test.go`. Mark: CHANGES (#620).

**SF-32**
- A run holds a slot exactly as `model.HoldsSlot` says, from the task and run states of the log (run states from the
  `state` attr of `run_state`, else its `from -> to` detail). Each held span has a class: `fix_lane` for a fix-lane
  task, `gate_return` when it opens on a return from gating, else the run's earlier class, else `fresh`. Busy time of
  `slot_hourly` is held time, so a run in `gating` or waiting on the owner adds none; `peak_workers` is the most live
  runs of a host at once in the hour. A rebuild gives the same rows and facts as the incremental update.
- Source: —. Test: `internal/model/stats_derive_test.go`, `internal/model/stats_slots_test.go`, `internal/store/slots_test.go`.
  Mark: CHANGES (#620).

**SF-33**
- `slot_class_hourly(hour, project, class, busy_seconds)` holds the held slot-seconds per project and class; the
  rollup sums them as `slot_held` with the class as dimension, and compaction deletes them with `slot_hourly`.
- Source: —. Test: `internal/model/stats_slots_test.go`, `internal/model/stats_rollup_test.go`. Mark: CHANGES (#620).

**SF-34**
- The stats API answers `return_slot_wait_p50`/`p85` (tasks that waited), `pr_open_time_p50`/`p85` (merged tasks
  with a PR), `queued_wait` (mean queued seconds of started tasks, `by=kind` the mean per kind), `conflict_nudges_per_merge`,
  `slot_occupancy` (mean slots held, `by=project` or `class`) and `peak_workers` (`by=host`). A metric without a sample
  is null, not 0; the project filter narrows all but `peak_workers`.
- Source: —. Test: `internal/model/stats_query_test.go`, `internal/api/stats_query_route_test.go`. Mark: CHANGES (#620).

**SF-35**
- `UpdateStats` and `RebuildStats` derive on a query-only connection in one read snapshot and take the write
  connection only for one short transaction that writes the derived rows: a scheduler transition commits while a
  derivation is in progress. Events and ledger bookings committed during the derivation are derived by the next
  update. A write that finds the watermark moved since the snapshot (a concurrent rebuild) writes nothing and is
  `ErrStatsMoved`; a failed write leaves facts and watermark as they were and the store usable. Each update reports
  its derive time, connection wait and write time.
- Source: —. Test: `internal/store/stats_writer_test.go`. Mark: CHANGES (fanin-686).

**SF-36**
- fanind runs at most one stats update per `statsMinInterval`: commits within it share one update, which includes
  all of them; it logs the update's times at debug and warns when the wait for the write connection plus the write
  exceed `statsSlowWrite`.
- Source: —. Test: `cmd/fanind/stats_test.go`. Mark: CHANGES (fanin-686).

**SF-37**
- `fanin stats report [--range 7d] [--project p]` reads `GET /api/v1/stats/summary`, `breakdown` (merged by project,
  tokens by model) and `health` and prints one plain-text report: the window, the cycle time SLE, every metric with
  previous value, change, target and status (tokens lead with the USD list-price equivalent), the per-project and
  per-model splits and the data gaps. It computes nothing itself, so the same API answers give the same bytes. An API
  error (a bad range is a 400) is exit 1 with its cause; an extra argument or unknown flag is a usage error. It
  replaces the weekly report of fanin-269.
- Source: —. Test: `cmd/fanin/cmd_stats_report_test.go`. Mark: CHANGES (metrics M13).

**SF-38**
- Change markers live in `stats_markers` (time, kind `release|config|manual`, label; no retention). The owner adds one
  with `POST /api/v1/stats/markers` (an unknown kind, an empty or over-long label or a bad time is a 400, a non-owner
  is refused); `GET /api/v1/stats/markers` lists them oldest first, `GET /api/v1/stats/series` carries those in its
  range. The compare windows have equal length and meet at the marker; a young marker shrinks both; a marker at or
  after now is a 400 (there is no after side to compare).
- Source: —. Test: `internal/model/stats_marker_test.go`, `internal/store/statsmarkers_test.go`, `internal/api/stats_marker_route_test.go`. Mark: CHANGES (metrics M12).

**SF-39**
- `GET /api/v1/stats/compare?marker=&window=` answers each measure before and after the marker with the sample sizes,
  the change, `too_little_data` below the minimum sample on either side, and the project mix. A bad window is a 400,
  an unknown marker a 404.
- Source: —. Test: `internal/model/stats_marker_test.go`, `internal/api/stats_marker_route_test.go`. Mark: CHANGES (metrics M12).

**SF-40**
- fanind records a release marker at start for a new version and commit, and none when the newest release marker
  has the same version and commit.
- Source: —. Test: `internal/store/statsmarkers_test.go`, `cmd/fanind/stats_test.go`. Mark: CHANGES (metrics M12).

**SF-41**
- A config reload that applies a behaviour key records a config marker naming the keys; keys that only steer the
  stats, metrics, prices or retention record none, and a marker that cannot be written does not fail the reload.
- Source: —. Test: `internal/reload/marker_test.go`. Mark: CHANGES (metrics M12).

**SF-42**
- `GET /api/v1/stats/after-windows` and `fanin stats after-windows [--project p] [--since 14d]` report, from the event
  log alone, for every after-edge whose parent merged after the child existed: the seconds from the parent's first
  green gate verdict to its merge, whether the parent's head changed after it, and whether another ready task or a
  free PR lane existed in the window; per project the gross window, the part not covered by other ready work, and
  both over the parents whose head did not change. A parent merged outside fanin or without a green verdict has no
  window; a multi-parent child has a row per parent; an unreadable event row is an error, never a zero.
- Source: —. Test: `internal/model/stats_afterwindow_test.go`, `internal/store/afterwindow_test.go`, `internal/api/stats_afterwindow_test.go`, `cmd/fanin/cmd_stats_afterwindows_test.go`. Mark: CHANGES (metrics M12).

**SF-43**
- `Store.StatsData` keeps the base rows it read, from the earliest window start asked for onward with no upper
  bound, tagged with the store's committed-write count. A read whose window starts at or after the kept start and
  that no committed write precedes is cut from the kept rows and equals the uncached read; a committed write, an
  earlier start or a failed read makes the next read go to the tables again. The arbiter rows are read through the
  events type index, never by scanning the event log.
- Source: —. Test: `internal/store/statscache_test.go`. Mark: CHANGES (metrics M07).

**SF-44**
- `GET /api/v1/stats/view` answers in one read what the full Stats view shows: the summary, the health and the
  breakdowns of the view, each equal to its own route's answer, from one store read over the widest window they
  need. An unreadable store is a 500, never a partial view. The single routes stay for the drill-downs and the CLI.
- Source: —. Test: `internal/api/stats_query_route_test.go`. Mark: CHANGES (metrics M07).

**SF-45**
- A run's idle waits are derived from its task's events: a real owner question from `question_asked` to its answer, a
  gating stretch (the CI wait) that ends with the task back in `running` on a run that was not rolled over, and a
  requeue gap between running stretches (backoff); an artefact question, a wait still open and a gating stretch that
  ends in a merge, a handover or a move to the owner count nothing. A wait longer than the prompt cache TTL (strictly) loses the cache, one at the TTL or below
  keeps it. The estimate per lost wait is the run's mean context per transcript call (cache creation plus cache read
  tokens over model calls) times the cache write price minus the cache read price of the run's model on the day the
  wait began; a model without a price or a run without a call count has no estimate and is counted unpriced. A run
  without any wait has no row; the sum counts runs, lost waits by kind and the estimate over the priced runs.
- Source: —. Test: `internal/model/cachewait_test.go`. Mark: CHANGES (cache waits).

**SF-46**
- A worker kind takes `cache_ttl: 5m|1h` (default 5m, any other value is refused at load). A project's runs are judged
  against the TTL of its kind, and a kind with `1h` writes `ENABLE_PROMPT_CACHING_1H=1` into the run's Claude settings
  `env`, so its runs ask for the long cache; a kind with `5m`, none or an unknown kind writes none.
- Source: —. Test: `internal/config/cachettl_test.go`, `internal/sched/cachettl_test.go`, `cmd/fanind/cacheloss_test.go`. Mark: CHANGES (cache waits).

**SF-47**
- `GET /api/v1/stats/cache-loss[?range=&project=]` sums, over the waits that ended in the range, the runs with idle
  waits, the runs and waits that lost the cache (lost waits by kind), the wait seconds and the estimated extra cost
  with the count of runs left unpriced; `Store.CacheWaitInputs` reads every task with an event in the window. An
  unreadable store or a daemon without the reader is a 500, never zeros. `fanin stats report` prints the section
  "Prompt cache lost while waiting" from it, or `none`.
- Source: —. Test: `internal/store/cachewait_test.go`, `internal/api/stats_cacheloss_test.go`, `cmd/fanin/cmd_stats_report_test.go`. Mark: CHANGES (cache waits).

**SF-48**
- `task_facts` keeps, per task, the billable tokens by model summed over every run of the task and the ledger rows
  without a run (`model_tokens`, a retry counts), the fix rounds (`fix_rounds`: the `fix`, `review` and `conflict`
  nudges) and the lines the merged PR changed (`diff_lines`, from the `diff_lines` attr of `merged`; -1 when the merge
  recorded none). A task without a ledger row has no `model_tokens`. The facts version is 5, so older facts are
  rebuilt once, and `fanin stats rebuild` gives the same rows as the incremental update.
- Source: —. Test: `internal/model/stats_tokencost_test.go`, `internal/store/tokencost_test.go`. Mark: CHANGES (token cost).

**SF-49**
- `model.SummarizeTokenCost` takes the merged tasks of a window: the total, median and p90 (nearest rank) of their
  billable tokens per PR overall, per project and per model (a task on several models counts once in each, with its
  tokens on that model). A merged task without token data is counted in `no_tokens` and left out of every figure. A
  merged task is flagged as likely solvable by sonnet when its largest model by tokens is an opus (name contains
  `opus`), it had no fix round and its diff is known and at most `stats.sonnet_candidate.max_diff_lines` lines
  (default 100, live, an integer of 0 or more); an unknown diff is never flagged.
- Source: —. Test: `internal/model/stats_tokencost_test.go`, `internal/config/stats_test.go`. Mark: CHANGES (token cost).

**SF-50**
- A merge that goes through fanind reads the PR's diff before it records `merged` and adds the changed lines (added
  plus removed, hunks only) as the attr `diff_lines`; a forge that cannot read the diff, or fails, leaves the attr out
  and the merge stands. `GET /api/v1/stats/token-cost[?range=&project=]` answers the SF-49 figures; the same answer is
  `token_cost` of `GET /api/v1/stats/view`. An unreadable store is a 500, never zeros. `fanin stats report` prints the
  section "Tokens per merged PR" with the per project and per model rows and the candidates of "Likely solvable by
  sonnet", and the Stats view's Cost card shows both.
- Source: —. Test: `internal/sched/merge_diff_test.go`, `internal/forge/diff_test.go`, `internal/api/stats_tokencost_test.go`, `cmd/fanin/cmd_stats_report_test.go`, `scripts/render/stats.test.js`. Mark: CHANGES (token cost).

**SF-51**
- Every stats route (summary, series, breakdown, tasks, view, token-cost, cost, cache-loss) takes a named range
  (`today`, `1h`, `12h`, `24h`, `2d`, `7d`, `30d`, `90d`) or an absolute window `from`/`to` (RFC 3339, `to` defaults
  to now) and `tz` (IANA name, default UTC), which aligns `today` and the buckets. A 400 names the value and the fix
  for: from not before to, to after now, an unparsable time, to without from, an unknown tz, a range together with
  from/to, an unknown range, an unconfigured project.
- Source: owner task fanin-1052. Test: `internal/model/stats_window_test.go`, `internal/api/stats_cost_test.go`. Mark: CHANGES (new).

**SF-52**
- The series bucket follows the window's length: hours up to 2 days, days up to 62, weeks (from Monday) up to 366,
  months above; a DST change inside a calendar range (one hour) does not move it to the next size. Day, week and month
  buckets start at local midnight in `tz`, so a 25-hour day is one bucket and a row lands in the local day it
  happened. A window that ends on a bucket start has no bucket for that instant; the last bucket holds it.
- Source: owner task fanin-1052. Test: `internal/model/stats_window_test.go`. Mark: CHANGES (new).

**SF-53**
- `project` repeats (`project=a&project=b`) and is a set: counts and tokens of a set of two equal the sum of the two
  single answers; no project is all projects. Answers carry `projects` (the set, `[]` for all) and `project` (its one
  member, else empty).
- Source: owner task fanin-1052. Test: `internal/model/stats_window_test.go`, `internal/api/stats_cost_test.go`. Mark: CHANGES (new).

**SF-54**
- The rollups carry `tokens_kind` and `tokens_unpriced` (raw tokens by model and kind) and `usd_eq` (micro-USD of the
  priced rows by model); migration 0108 backfills them from the ledger. Ledger rows older than 30 days
  (`model.RawLedgerSpan`) are read from the rollup, one priced and one unpriced row per bucket at its start, and their
  sums (tokens by kind, billable, unpriced, USD to the micro-dollar) equal a read of the rows, before and after
  compaction into days.
- Source: owner task fanin-1052. Test: `internal/store/statstokens_test.go`, `internal/model/stats_cost_test.go`. Mark: CHANGES (new).

**SF-55**
- `data_from` is the first UTC day of the token ledger. The view always carries it (absent on an empty ledger); the
  other answers carry it only when their window starts before it, so the UI can say the range is clipped.
- Source: owner task fanin-1052. Test: `internal/api/stats_cost_test.go`, `internal/store/statstokens_test.go`. Mark: CHANGES (new).

**SF-56**
- `subscription: [{from, monthly_usd}]` in fanin.yaml (live) is the dated fee; `prices[].checked` the day a price was
  last checked. A duplicate from, a fee of 0 or less or a bad date is refused naming key, value and fix. Paid is the
  fee prorated per calendar day of `tz` (the day's month fee over that month's days, times the share of the day in the
  window); without a fee it is absent, never 0. `GET /api/v1/stats/cost` answers it, `stats/view` carries it as
  `cost`, `fanin stats report` prints the section "Cost"; an unreadable store is a 500.
- Source: owner task fanin-1052. Test: `internal/model/stats_cost_test.go`, `internal/config/subscription_test.go`, `internal/api/stats_cost_test.go`, `cmd/fanin/cmd_stats_report_test.go`. Mark: CHANGES (new).

**SF-57**
- The API equivalent sums `usd_eq` of the priced rows; unpriced rows count apart and stay out of it. The answer
  splits cost and tokens by project, model and token kind (a row's USD split by the kinds' list prices of its day),
  lists the 10 tasks with the largest API equivalent (merged or not, ties by task id) with runs and outcome, and the
  paid figure split by API share, so the parts add up to paid; a project set gets its share of the fee. Per merged PR
  is paid and API over the merges, absent without a merge; the factor is API over paid, absent without a fee. The
  series has per bucket the API equivalent by model and the paid fee.
- Source: owner task fanin-1052. Test: `internal/model/stats_cost_test.go`, `internal/api/stats_cost_test.go`. Mark: CHANGES (new).

**SF-58**
- The cost answer carries `limits`: the scheduler's last 5-hour and weekly usage reading of each worker kind with
  `usage` configured, `unknown` without windows when the command gave none, and no `limits` when no kind was read.
  There is no history.
- Source: owner task fanin-1052. Test: `internal/sched/usage_view_test.go`, `internal/api/stats_cost_test.go`. Mark: CHANGES (new).

**SF-59**
- `model.Derive` counts the owner touches of a task from its events: an event of anyone who is not fanin (SF-73) that is a
  `question_answered` not closed by fanin (`answered_by` not `auto`), `owner_go`, `task_resumed`, `gate_retried`,
  `task_released`, `task_marked_done`, `scope_widened`, `task_edited` or `owner_intervened`. A task answered only by
  fanind is touch-free; a recommended owner answer is a touch; an answer plus its resume within 15 s is one touch, a
  resume 16 s later a second; steering (priority, move, expedite, and queue work before the first run, SF-98) is counted
  apart and is no touch. Each touch has
  a kind and a cause key (the closed question's kind, else the touch kind). The columns survive a write and a read, an
  update equals a rebuild, and an unreadable event row or a corrupt column is an error, never a zero.
- Source: owner task fanin-1102. Test: `internal/model/stats_touch_test.go`, `internal/store/stats_touch_test.go`. Mark: CHANGES (new).

**SF-60**
- `touch_free_ratio` is the share of merged tasks with zero touches and `owner_touches` the sum of the touches of the
  finished tasks; the gate is as strict as before.
- Source: owner task fanin-1102. Test: `internal/model/stats_touch_test.go`. Mark: CHANGES (new).

**SF-61**
- `breakdown --metric owner_touches` takes `by=cause`, `by=kind` and `by=project`; `by=cause` is refused for any other
  measure. `fanin stats report` prints one line with the touches, the touch-free share and the touches by cause.
- Source: owner task fanin-1102. Test: `internal/model/stats_touch_test.go`, `cmd/fanin/cmd_stats_report_test.go`. Mark: CHANGES (new).

**SF-62**
- `tokens_per_merge`, `first_review_ready_ratio` and `runs_per_merge` take `by=model` (the worker model) and
  `by=size` (the task size class). For tokens a merged task counts in every model that ran it, with the tokens of that
  model's runs; the other two count the task under the model of its first run that names one. A run's model comes from its worker
  rows only; review and arbiter tokens count in that run's tokens. A project set keeps
  other projects' tokens and runs out. The Stats view's Routing card shows both splits.
- Source: owner task fanin-1142. Test: `internal/model/stats_split_test.go`, `internal/store/statsquery_test.go`,
  `internal/api/stats_query_route_test.go`, `scripts/render/stats-drill.test.js`. Mark: CHANGES (new).

**SF-63**
- A stats update reads the slot horizon from its watermark on: the stored horizon or, if later, the latest `at` of
  the events after `last_seq`, which equals the latest event time of the whole log. After one update, a second with
  no new event reads at most 600 pages with 1,000 and with 50,000 events, the two counts at most 20 apart. An events
  table it cannot read fails the update and moves no watermark.
- Source: owner task fanin-1574. Test: `internal/store/slots_horizon_test.go`. Mark: CHANGES (new).

**SF-85**
- A run stored without a host counts on `local` in `slot_utilisation`, `peak_workers` and the busy-slot metric; a
  stored host is kept, and a handed-over task's held time counts once. A window without runs has no data, and a failed
  slot read is an error, never zero. `FactsVersion` 10 rebuilds the slot hours once.
- Source: owner task fanin-1172. Test: `internal/store/slots_test.go`, `internal/store/metricsdata_test.go`,
  `internal/model/stats_slots_test.go`. Mark: CHANGES (new).

**SF-88**
- An archived task keeps where it came from: its tombstone records `origin`, the first that matches of `fix` (fix
  lane), `follow_up` (label `learn` or `verify-maintain`, or a title that starts with `follow-up: `) and `planned`
  (everything else). A tombstone without one reads as `follow_up` with that title, else as unknown, never as
  `planned`; a value outside these is a corrupt store error naming the table and the id.
- Source: owner task fanin-1544. Test: `internal/store/origin_test.go`. Mark: CHANGES (new).

**SF-89**
- The recurring costs of a window count, per key `red:<cause>` (not `infra`), `owner:<kind>` and
  `answer:<cause>:<answer>`, the distinct tasks and the events in `(from, to]`, next to the distinct gated tasks.
  Tasks labelled `learn` or `learn-fix`, events of no task and answers without the `answer` attribute count nowhere.
  Archiving or pruning a task, or a rebuild after it, changes none of these figures. An unreadable store is an error.
- Source: owner task fanin-1565. Test: `internal/model/stats_causes_test.go`, `internal/store/statscauses_test.go`.
  Mark: CHANGES (new).

**SF-90**
- A row's status is `regressed` or `improved` when its rate per 100 gated tasks rose or fell past the stats
  regression rule against the window before, else `steady`. It is `too_little_data` with fewer gated tasks than the
  minimum in either window, or when the window before starts before the counts are complete (for an `answer:` key:
  before the oldest counted answer). Rows are sorted by tasks of the window, then key, at most 30.
- Source: owner task fanin-1565. Test: `internal/model/stats_causes_test.go`. Mark: CHANGES (new).

**SF-91**
- `GET /api/v1/stats/causes?range=&project=` answers the rows with both rates and the status, and `answers_from`
  once an answer is counted. An unreadable store is a 500, never an empty table; an unknown range or project is 400.
- Source: owner task fanin-1565. Test: `internal/api/stats_causes_test.go`. Mark: CHANGES (new).

**SF-92**
- `fanin stats causes [--range] [--project]` prints one line per key with both rates and the status and from when
  answers are counted; a failed read exits non-zero. `fanin stats report` ends with the block "Recurring costs",
  its first five rows, or the read error.
- Source: owner task fanin-1565. Test: `cmd/fanin/cmd_stats_causes_test.go`, `cmd/fanin/cmd_stats_report_test.go`.
  Mark: CHANGES (new).

**SF-72**
- A measure without a bound in the targets is `not_judged`, never `ok` or `regressed`, also without enough samples;
  its `change` is still served and the Stats view says "not judged" without a status dot or colour. The health gaps
  name `no_prices` (token rows, none priced; it replaces `unpriced_tokens`) and `busy_unknown` (no busy second in the
  slot hours, some in the class hours), and the view words both without a count. An unreadable store is a 500.
- Source: owner task fanin-1314. Test: `internal/model/stats_targets_test.go`,
  `internal/api/stats_query_route_test.go`, `scripts/render/stats.test.js`. Mark: CHANGES (new).

**SF-73**
- A touch or a steering event counts when its actor is neither empty nor `fanind`: the owner key, a confirmed action,
  the queue key or a signed-in person. `task_facts.touch_actors` counts the touches by actor kind (`owner_key`,
  `confirm`, `queue`, `person`), never by name; two events in one touch window are one touch with the first one's kind.
  An update equals a rebuild, a task whose events are pruned keeps its counts with an empty `touch_actors` (facts
  version 8), and a `touch_actors` that is no JSON fails the read.
- Source: owner task fanin-1315. Test: `internal/model/stats_touch_test.go`, `internal/store/stats_touch_test.go`.
  Mark: CHANGES (new).

**SF-93**
- A review that started the model books exactly one ledger row of phase `review`, labelled `review of <repo>#<number>`,
  with its tokens, also for an incremental review of a later round. When claude's `usage` is all zero (a review skill
  with `context: fork`), the tokens are the sum over its `modelUsage`.
- Source: owner task fanin-1553. Test: `internal/review/review_test.go`,
  `internal/runtime/headless/headless_test.go`. Mark: CHANGES (new).

**SF-94**
- A review whose answer has no token count in `usage` or `modelUsage` books its row with `missing = 1`, never as zero.
- Source: owner task fanin-1553. Test: `internal/review/review_test.go`,
  `internal/runtime/headless/headless_test.go`. Mark: CHANGES (new).

**SF-95**
- A review with a correction retry books one row with the sum of its tries; it is missing only when no try gave a
  reading.
- Source: owner task fanin-1553. Test: `internal/review/review_test.go`. Mark: CHANGES (new).

**SF-96**
- A review that fails after the model ran still books its row: a run that exits non-zero, times out or answers an
  error, no review comment, a status that cannot be posted or a worktree that cannot be released. A model that never
  started books nothing.
- Source: owner task fanin-1553. Test: `internal/review/review_test.go`,
  `internal/runtime/headless/headless_test.go`. Mark: CHANGES (new).

**SF-97**
- A ledger that cannot be written fails the review with the cause.
- Source: owner task fanin-1553. Test: `internal/review/review_test.go`. Mark: CHANGES (new).

**SF-98**
- An event of anyone who is not fanin before the task's first `run_started` that is a `task_edited`, a `scope_widened`
  or an `owner_intervened` of kind `task_scope_add`, `hold_add`, `hold_lift` or `hold_fix` counts in `owner_steers` and
  is no touch; an `owner_intervened` of kind `task_expedite` is steering at any time. Neither is in `touch_kinds`,
  `touch_causes` or `touch_actors`. After the first run started the former are touches, and an answer is one at any
  time. Facts of version 8 are rebuilt; a task with pruned events keeps its counts.
- Source: owner task fanin-1679. Test: `internal/model/stats_touch_test.go`, `internal/store/stats_touch_test.go`.
  Mark: CHANGES (new).

**SF-99**
- `touch_free_ratio` has a default target of at least 0.40 and is better when higher: 0.39 is `missed`, 0.40 is `ok`.
  `stats.targets.touch_free_ratio` overrides it, a min above the max is refused, and `fanin stats report` prints the
  target and status.
- Source: owner task fanin-1679. Test: `internal/model/stats_targets_test.go`, `internal/config/stats_test.go`,
  `cmd/fanin/cmd_stats_report_test.go`. Mark: CHANGES (new).

**SF-100**
- A task added with `--found-by acceptance` (or `found_by` of `POST /api/v1/tasks`) stores it and the task read shows
  it; `--found-by` needs no `--fix-for`, and `--fix-for` without `--found-by` stays allowed with an empty value.
- Source: owner task fanin-1558. Test: `internal/intake/found_by_test.go`, `internal/store/found_by_test.go`,
  `internal/api/found_by_test.go`, `cmd/fanin/cmd_task_found_by_test.go`. Mark: CHANGES (new).

**SF-101**
- An unknown `found_by` is refused at intake and the message lists the six values `ci_main`, `gate_other`,
  `review_follow_up`, `acceptance`, `owner` and `production`; nothing is queued.
- Source: owner task fanin-1558. Test: `internal/intake/found_by_test.go`, `internal/model/stats_escapes_test.go`,
  `cmd/fanin/cmd_task_found_by_test.go`. Mark: CHANGES (new).

**SF-102**
- The fix task fanind queues for a ci hold of a red base branch carries `found_by` `ci_main`; the held task carries
  none.
- Source: owner task fanin-1558. Test: `internal/sched/found_by_test.go`. Mark: CHANGES (new).

**SF-103**
- A follow-up task queued from a review blocker of class follow-up carries `found_by` `review_follow_up`; the
  reviewed task carries none.
- Source: owner task fanin-1558. Test: `internal/store/found_by_test.go`. Mark: CHANGES (new).

**SF-104**
- `escaped_defects` counts the tasks with a non-empty `found_by` created in the window, breaks down `by=found_by` and
  by project and drills down to the tasks. The stats answers carry `covered_from`, the instant the column started,
  when the window starts before it; tasks older than the column have no value and count nowhere.
- Source: owner task fanin-1558. Test: `internal/model/stats_escapes_test.go`, `internal/store/found_by_test.go`,
  `internal/api/found_by_test.go`. Mark: CHANGES (new).

**SF-105**
- `escapes_per_100_merges` is `escaped_defects` times 100 over the merges of the window; a window without a merge
  has no value (not zero), and the metric has no drill-down.
- Source: owner task fanin-1558. Test: `internal/model/stats_escapes_test.go`. Mark: CHANGES (new).

**SF-106**
- An unreadable `tasks` table is an error of the stats read and a 500 of the stats routes, never a count of zero.
- Source: owner task fanin-1558. Test: `internal/store/found_by_test.go`, `internal/api/found_by_test.go`.
  Mark: CHANGES (new).

**SF-107**
- The suspect fix task fanind queues for a test it does not lay on the PR's diff (named by `verify_red_outside_diff`,
  named by the CI digest and not green on the base, or a red triaged as flaky that is not green on the base) carries
  `found_by` `gate_other`; the PR's own task carries none.
- Source: owner task fanin-1558. Test: `internal/sched/found_by_test.go`. Mark: CHANGES (new).

**SF-108**
- `model.PlanItems` folds a canceled or failed task into the task its `superseded_by` names when that one is listed,
  in the same project, created no earlier and not chosen by an earlier-created task (a tie by ID): one item from the
  first creation to the last end. Three tasks folded into one are one item going on and two dropped; a task on a
  cycle hands nothing over. `model.PlanOver` counts in `(from, to]` with OpenEnd = OpenStart + Added - Dropped -
  Finished, a zero creation time in every opening figure and never in Added, and a retry adds nothing.
  `model.PlanSeries` keeps open = planned - done per bucket, with buckets before the record zero and the bucket of now
  ending at now. 200 random histories hold all of it at every event time.
- Source: owner task fanin-1546. Test: `internal/model/stats_plan_test.go`. Mark: CHANGES (new).
