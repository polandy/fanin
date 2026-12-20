# Stats facts (metrics M03)

Scenarios: `docs/dev/scenarios/SF-stats-facts.md`. Concept: the owner-approved metrics concept; this page is the part that
ships with M03: the derivation, the watermark, the rebuild and the legacy parser.

## Truth and derivation

The event log and the token ledger are the only truth. `task_facts` and `run_facts` are a derived layer that can be
dropped and rebuilt at any time. `model.Derive(Input) (TaskFacts, []RunFacts)` is a pure function of one task's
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
on `token_usage` adds a mark for the task to `stats_dirty` (one row per change, with a growing `id`); `UpdateStats`
re-derives those tasks too and clears the marks it read, up to that `id`, in the same transaction. A cost backfill that
re-prices rows marks them the same way. A failed update leaves facts and watermark as they were.
A stored version other than `model.FactsVersion` makes `UpdateStats` rebuild; the migration seeds version 0, so a
database from before this feature is backfilled at its first start. fanind runs `UpdateStats` at start, where an
error stops the start, and after committed transitions (`Store.Changed`), with no timer while nothing commits.

The store has one write connection, which the scheduler's transitions share. An update therefore never derives on it
(SF-35): it reads the watermark, the events, the ledger and the stored facts on a second, query-only connection in one
read transaction (a WAL snapshot), computes the task, run, slot and hourly rows there, and only then takes the write
connection for one short transaction that replaces those rows and moves the watermark. That transaction first checks
that `stats_state` still holds what the snapshot read; when another update or a rebuild moved it meanwhile, nothing is
written and the update fails with `ErrStatsMoved` (the next commit derives again). Events and ledger marks committed
after the snapshot stay above the watermark or the cleared marks, so the next update picks them up. fanind runs at
most one update per `statsMinInterval` (10 s); commits within it share one update (SF-36). Each update reports its
derive time, its wait for the write connection and its write time; fanind logs them at debug and warns when the
wait plus the write exceed one second.

## Rebuild

`Store.RebuildStats` (`fanin stats rebuild`, `POST /api/v1/stats/rebuild`) re-derives every task that has events.
Facts of a task whose events are gone stay, since they are history the log no longer holds; a task with a
`pruned_tasks` row is never re-derived (see Event pruning).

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

`slot_hourly(hour, host, busy_seconds, available_seconds, unreachable_seconds)` is derived by `model.SlotHours` from
the capacity events and the held spans of `slot_spans`, in the update of `UpdateStats`, up to the time of the last
event (`stats_state.slot_horizon`). Busy is the time a run held a slot on the host (SF-32), available the time the
slots existed, so utilisation is `sum(busy) / sum(available)` over any window and host set. Unreachable time stays in available and is
also kept as `unreachable_seconds`. A held span counts to its end, an open one to the horizon, and a host has no
available time before its first event. `peak_workers` is the most runs alive on the host at once in the hour, from the
run lifetimes of `run_facts`. An update recomputes from the hour of the old horizon, of the first new
capacity event or of the first run start of a re-derived task; a rebuild recomputes all hours, so the rows depend on
the capacity events that are still in the log. The facts version is 5 (held spans, task times and slot classes
arrived with 4, tokens by model, fix rounds and the merged diff size with 5), so databases before this are rebuilt
once.

## Slot waits, task times and held slots

Scenarios SF-29 to SF-34. The derivation follows each task's state through its events (`stats/timeline.go`):

- `working_seconds` and `gating_seconds`: the time in `running` and in `gating`. Only closed stretches count, so the
  same events always give the same facts; an open task's current stretch adds nothing yet.
- `slot_waits` and `return_slot_wait_seconds`: a `slot_wait_started` event of a gating task opens a wait; the task's
  next state change (back to running, a park, a cancel) closes it. A repeat while a wait is open (a restart appends it
  again) counts once; a task that never waits has 0.
- `queued_seconds`: creation to the first run start. `queued_by_kind`: each queued stretch summed under the kind the
  last `queue_waiting` event named (a JSON object); the kind stays across a requeue until an event names another.
- `pr_opened_at` and `pr_open_seconds`: the first `done_pr` report and, for a merged task, the seconds from it to the
  merge.
- Held spans (`slot_spans(run_id, task_id, project, host, class, started_at, ended_at)`): the task's latest run holds
  a slot while `model.HoldsSlot` says so, from the task states and the run states of the log (the `state` attr of
  `run_state`, else its `from -> to` detail, which sets `legacy`). A gating task, a task that waits on the owner and a
  queued one hold none. The class is `fix_lane` for a fix-lane task, `gate_return` for a span opened by a return from
  gating, else the run's earlier class, else `fresh`. A span still open when its run ended closes at `ended_at`; one of
  a live run has no end and counts to the horizon.

`slot_class_hourly(hour, project, class, busy_seconds)` sums the held spans per project and class, beside
`slot_hourly` and recomputed with it. The rollup stores them as `slot_held` (dimension: the class); compaction deletes
them with the other slot hours and retention deletes ended spans with the facts.

## Rollups, compaction and retention (metrics M06)

Scenarios SF-13 to SF-17. `model.Rollup` sums the facts, the ledger and `slot_hourly` into `stats_hourly(hour,
project, metric, dimension, sum, count)`; the metric names are constants in `stats/rollup.go`. Task metrics
(`finished`, `zero_touch`, `nudges`, `questions`, `red_gates`) land in the hour the task finished, `tokens` (billable,
by model) in the hour of the ledger row's last booking (a worker's row grows in place, so it lands in the hour of its
last report), slot metrics (by host, no project) in their hour. Percentiles are not stored; they are computed from
`task_facts` at query time.

`UpdateStats` recomputes the hourly rows from the creation hour of each re-derived task and from the hour the slot
rows were recomputed from, in the same update; a rebuild recomputes everything not yet compacted. Rows do not
depend on the order of updates.

Retention (owner decision of 2026-12-02): facts and CI counts 400 days (`model.FactsRetention`, `model.CIRetention`;
single CI runs for `model.CIDetailRetention`, 30 days, then as daily counts, [store](store.md)),
hourly rows 90 days (`model.HourlyRetention`), daily rows unlimited. Once per new day (the first update after the
cutoff, `now - 90 days` rounded down to midnight UTC, moves) the hours before the cutoff are summed into
`stats_daily` and deleted, with the matching `slot_hourly` rows, and facts of tasks finished over 400 days ago are
deleted. `stats_state.compacted_to` marks the cutoff; nothing recomputes before it, so a rebuild keeps the days it
cannot prove. Days are UTC; the chosen zone is applied by the reader.

## Stats API (metrics M07)

Five owner-read routes answer the dashboard (the web UI's `#stats` view, [ui](ui.md) "Stats"): `GET /api/v1/stats/summary`, `series`, `breakdown`, `tasks` and
`health` (contract: `docs/dev/openapi.yaml`). Ranges `today`, `1h`, `12h`, `24h`, `2d`, `7d` and `30d` are rolling
windows `(from, now]`; `today` starts at 00:00 UTC and an empty range is `7d`. The half-open window counts a fact at
the boundary once: at `from` in the window before, at now in this one. Series buckets are UTC hours up to `2d` and
`today`, UTC days above, the first one clipped to the window.

Rolling windows do not align with `stats_hourly`, so the routes compute from the rows themselves: `task_facts` by
`finished_at`, the token ledger by booking time, PR check runs (`ci_runs` with the head's branch `pr`, by finish; before the
detail cutoff each `ci_daily` count as that many runs at the day's start, without a task) and `slot_hourly`
weighted by the part of each hour inside the window. `model.Compute` is the one formula; series, breakdown and
drill-down call it on a narrower scope, so the drill-down's samples add up to the summary's. Each value carries its
samples and coverage (share of candidate rows that yielded a sample, null without candidates); a ratio, percentile
or mean without samples is null, a count is 0. Percentiles are nearest-rank.

| Metric | Value | Rows |
| --- | --- | --- |
| `merged` | count | tasks with outcome merged |
| `cycle_time_p50`, `cycle_time_p85` | seconds | merged: first start to finish |
| `lead_time_p50` | seconds | merged: creation to finish |
| `first_review_ready_ratio` | ratio | finished with a first review verdict |
| `zero_touch_ratio`, `runs_per_merge`, `tokens_per_merge` | ratio, count, tokens | merged |
| `tokens` | tokens | ledger rows; USD equivalent beside it |
| `real_questions` | count | finished tasks with a real owner question |
| `ci_red_ratio` | ratio | PR check runs, red = failure |
| `slot_utilisation` | ratio | held over available slot-seconds, fleet-wide |
| `return_slot_wait_p50`, `return_slot_wait_p85` | seconds | finished tasks that waited for a slot to return from gating; coverage over the gated ones |
| `pr_open_time_p50`, `pr_open_time_p85` | seconds | merged tasks with a `done_pr` report: report to merge |
| `queued_wait` | seconds | finished tasks that started: mean seconds from creation to the first start |
| `conflict_nudges_per_merge` | count | merged: mean conflict nudges |
| `slot_occupancy` | slots | mean slots held over the window: held slot-seconds over its seconds |
| `peak_workers` | count | most runs alive on one host at once in an hour of the window |
| `owner_interventions` | count | `owner_intervened` events in the window, read from the event log at query time (OA-52); lower is better, no target |
| `arbiter_rulings`, `arbiter_answered`, `arbiter_agreed` | count | `question_asked` events with the `arbiter` attr (a question raised from an arbiter ruling, OC-36), the owner's answers to them, and those that matched the recommended option (OC-42, OC-43) |
| `arbiter_agreement` | ratio | `arbiter_agreed` over `arbiter_answered`; no value without an answer; read-only, nothing switches `arbiter` from it |
| `red_causes` | count | red `gate_verdict` events in the window, read from the event log at query time with their cause key (`red_cause` attr, or derived for an older verdict; [prompt](prompt.md#lessons), RC-6); `infra` included; lower is better, no target |

`project` filters every metric but slot utilisation and peak workers, which belong to hosts. `breakdown` takes
`by=project` (all but those two), `host` (slot utilisation, peak workers), `model` (tokens), `class` (slot
occupancy: `fresh`, `gate_return`, `fix_lane`) or `kind` (queued wait: the mean seconds per wait kind over the tasks
that waited that kind; owner interventions: the count per kind key such as `task_resume`, `hold_add` or
`answer_off_recommendation`, see [owner](owner.md); red causes: the count per cause key such as `lint`, `coverage` or
`infra`, RC-6). The arbiter measures break down by project only; the Stats view's
Arbiter card shows the four per project. `fanin stats breakdown [--metric M] [--by project|kind] [--range R]
[--project P]` prints it, by default the owner interventions per project. `tasks` lists the tasks behind a metric, worst first, optionally for one series `bucket`;
ledger rows without a task form one row without an ID, and slot utilisation, peak workers and slot occupancy have
none. `health` reports the watermark against the newest event, the facts version against `model.FactsVersion`,
`compacted_to`, `slot_horizon`, coverage per metric over 30 days and the gaps (`stale_facts`, `events_behind`,
`legacy_facts`, `unpriced_tokens`, `no_capacity`). Bad parameters are a 400 naming the valid values; an unreadable
store is a 500. Change markers and the before/after compare build on these routes, see below.

`GET /api/v1/stats/view` answers the full `#stats` view in one round trip: the `summary`, the `health` and the
breakdowns the view shows (slot utilisation by host, tokens by model, red CI, the four arbiter measures and merged by
project), each equal to its own route's answer (SF-44). It reads the store once over the widest window its parts
need (the previous window of the range or the 30 days of `health`, whichever starts earlier) and cuts each part's
window from that read. The single routes stay for the drill-downs, the phone's Today section and the CLI.

### Latency and the read cache

Target: a warm stats read answers in under 100 ms on the store of the live daemon (4.5 million events, 30 days of
facts), and the full view is one round trip. Each route used to take about 2.2 s because the arbiter rows were read
with a `WHERE CASE json_valid(attrs) ...` that hid the event type from the planner, so every read scanned and
JSON-parsed the whole event log; the query now narrows by `type IN (question_asked, question_answered)` first and
searches the `events_type` index (SF-43).

`Store.StatsData` keeps the base rows of its last read (SF-43). The rule:

- A read of the tables covers every row from the window's start on, with no upper bound, and is tagged with the
  store's committed-write count (`WriteCount`), taken before the read.
- A later read is cut from the kept rows (`model.Data.Window`: `(from, to]` by row time, slot hours from the hour of
  `from` up to `to`) when no write committed since and its window starts at or after the kept start. The cut equals
  a read of the tables, since the kept rows include everything after the start and nothing changed.
- Any committed write (a transition, a stats update, a ledger or CI row), a window that starts earlier, or a failed
  read sends the next read to the tables again; a failed read is never kept. One lock serves concurrent reads, so a
  cold view costs one read of the tables.
- The cache only sees fanind's own writes: fanind is the single writer of its store. A read-only store
  (`store.ReadOnly`, the CLI's offline commands) does not cache.

Freshness is unchanged: the answer is what a read of the tables gives at that moment, and the facts still follow the
event log as described under "Watermark and update".

## Change markers and compare (metrics M12)

`stats_markers` (migration 0057) keeps `at`, `kind` (`release`, `config`, `manual`), `label` and a `ref`; it has no
retention. `GET /api/v1/stats/markers` lists them oldest first (all up to now, or those in `range`);
`POST /api/v1/stats/markers` (owner only, `{at?, kind?, label}`, time defaults to now, kind to `manual`) adds one and
answers 201. `GET /api/v1/stats/series` carries the markers of its range in `markers`.

- **Release.** fanind start records `fanind <version> (<commit>)` unless the newest release marker has the same `ref`;
  a return to an older build is a new marker.
- **Config.** A reload that applied a behaviour key records `config: <keys>` (cut at 200 characters); a failure is
  logged, never a failed reload. Behaviour keys are every applied key but `stats`, `metrics`, `prices`,
  `telemetry_retention` and colours.
- **Compare.** `GET /api/v1/stats/compare?marker=<id>&window=7d[&project=]` (window 1h, 12h, 24h, 2d, 7d, 30d) takes
  two windows of the same length that meet at the marker: `(at-span, at]` and `(at, at+span]`. A marker younger than
  the span shrinks both sides to its age; a marker at or after now is a 400, an unknown one a 404. Per measure it
  returns both values with their sample sizes, the relative `change` and `too_little_data` when either side has
  fewer samples than `targets.regression.min_sample` (then no change). `projects` is the mix of finished tasks per
  project on each side.

`fanin stats report [--range 7d] [--project p]` (M13, SF-37) is the weekly report: a plain-text rendering of
`summary`, `breakdown` (merged by project, tokens by model) and `health`, with no computation of its own, so a fixed
set of API answers gives the same bytes. It replaces the separate weekly report (fanin-269).

## Lessons memory (RC-14)

`GET /api/v1/stats/lessons[?project=P]` answers each project's lessons memory ([prompt](prompt.md#lessons-memory)):
its entries most-hit first with every field (`cause`, `rule`, `why`, `bad`, `good`, `trigger`, `check`) and their
provenance (`task_id`, `pr`, `merged_at`, `hits`, `last_hit`), the characters they take in a prompt (`chars`, what
`lessons.memory_chars` caps) and the outcome counts since the memory began (`counts`: `added`, `strengthened`,
`malformed`, `rejected`, `evicted`, from `learn_counts`). It is not range-bound: the memory is what the next worker
reads now. An unreadable store is a 500. `fanin stats lessons` and `fanin lessons` print it; the Stats view's Lessons
memory card shows it, read on its own so a failure stays in the card. `DELETE /api/v1/lessons/{project}/{id}` (owner)
removes one entry, `fanin lessons rm <project> <id>` calls it.

## Learn tasks and their verdict (LR-9, LR-11)

`GET /api/v1/stats/learn[?project=P]` lists the learn tasks newest first: `task`, `project`, `cause`, `state`, `pr`,
`before` (the count that queued it), `threshold`, `window_seconds`, `after` (the cause's reds since the merge, at most
one window; null before it), `dropped`, `created_at`, `merge_commit`, `merged_at`, `kind` (`fix`, `follow_up`,
`revert`), `parent` (the learn task a follow-up or revert answers) and `verdict` (`effective`, `ineffective` or
`inconclusive`; absent until the fix was judged, see [learn](learn.md#did-the-fix-work-the-verdict)). An unreadable
store is a 500. `fanin stats learn` prints the verdict at the end of each line and the Learning card shows it in its
Verdict column (`pending` for a merged fix not judged yet).

## Prompt cache lost while waiting (SF-45 to SF-47)

A run that idles longer than the prompt cache TTL pays to rewrite its context on the next call. The stats read this
from the event log at query time (no stored facts, so a changed `cache_ttl` applies to old runs too):
`GET /api/v1/stats/cache-loss` and the report section list the runs whose idle waits (real owner question, gating
stretch, requeue gap) were longer than the TTL of their worker kind (`cache_ttl`, 5m or 1h), by wait kind, with the
estimate `mean context per call x (cache write price - cache read price)` per lost wait. The context is the run's
cache creation plus cache read tokens over its transcript model calls; the prices are the dated list prices of the
run's model. It is an estimate: the real context at the wait differs from the mean, and 1h cache writes are priced
higher than 5m ones by the provider, which the table of list prices does not model.

## Token cost per merged PR (SF-48 to SF-50)

Model choice and fix rounds are judged by what a merged PR cost. `task_facts` keeps per task `model_tokens` (billable
tokens by model over every run and the ledger rows without a run, so retries count), `fix_rounds` (the `fix`,
`review` and `conflict` nudges, the budget's fix rounds) and `diff_lines`. `diff_lines` is read from the `merged`
event: a merge through fanind reads the PR's diff off the forge (`PRDiffSizes`, optional like the other forge reads)
and records the added plus removed lines of its hunks as the attr `diff_lines`; a merge by somebody else, a
restart-resumed merge or a forge that cannot read the diff records none and the fact is -1 (unknown). All three
derive from the event log and the ledger, so `fanin stats rebuild` restores them; a merge whose diff was never
recorded stays unknown after a rebuild.

`model.SummarizeTokenCost` reads the merged tasks of the window (the same rows as `tokens_per_merge`): total, median
and p90 (nearest rank) of the billable tokens per PR overall, per project and per model. A task on two models counts
once in each model with its tokens on that model, and once in its project with all of them. A merged task without any
ledger row is counted as `no_tokens` and is in no figure. Opus tasks are flagged "likely solvable by sonnet": the
task's largest model by tokens contains `opus`, `fix_rounds` is 0 and `diff_lines` is known and at most
`stats.sonnet_candidate.max_diff_lines` (default 100, live, see [config](config.md)). The flag is a hint to tighten
model defaults, not a verdict.

`GET /api/v1/stats/token-cost[?range=&project=]` answers it, `GET /api/v1/stats/view` carries the same answer as
`token_cost`, `fanin stats report` prints the section "Tokens per merged PR" and the Stats view's Cost card shows the
table and the flagged tasks.

## Targets, regression and the service level expectation (metrics M08)

`fanin.yaml` takes a live `stats` section: `targets.<measure>: {min, max}` for `cycle_time_p50`, `cycle_time_p85`,
`first_review_ready_ratio`, `zero_touch_ratio`, `tokens_per_merge`, `ci_red_ratio` and `slot_utilisation` (cycle times
as durations such as `45m`, read as seconds), and `regression: {relative, min_sample}`. An unset target keeps the
owner's initial value of 2026-12-02 (`model.DefaultTargets`, to revisit after four weeks): cycle p50 at most 45 min,
p85 at most 2 h, first-review ready at least 60 %, zero-touch at least 40 %, tokens per merge at most 1.5M, red CI at
most 10 %, utilisation 35 to 80 %; regression is 20 % worse than the window before with at least 20 samples.

`summary` adds to each metric its `target`, a `status` and `change` against the previous window. `status` is
`too_little_data` when the value has fewer samples than `min_sample` (no colour), else `missed` outside the target,
else `regressed` when it moved in its bad direction by more than `relative` (the previous window needs `min_sample`
samples too), else `ok`; `regressed` is also set on a miss that got worse. Bad direction is up for durations, tokens,
runs, questions and red CI, down for merges and the two ratios that should rise; slot utilisation is a band and has no
regression. Values on a bound are within it. The `sle` block states the cycle time service level expectation: the p85
target, the observed p85, the share of merged tasks within the target and whether it is met. Flagging running tasks
older than the target is not part of it.

## Event pruning

`Store.PruneEvents(store.EventPrune)` is the only way event retention may delete ([ADR-0025](../adr/0025-event-retention.md)):
it clamps to the stats watermark. One call is one transaction of at most `Tasks` tasks and `Daemon` daemon events. A
task goes whole: only a task in a terminal state whose facts show it finished before `Before`, and only if every one
of its events is at or below `last_seq` and before `Before` (so a rebuild never sees half a task). Its
`pruned_tasks` row is written in the same transaction. Daemon events without a task go once they are at or below
`last_seq` and before `DaemonBefore`, except `capacity_changed`, which the slot hours need to carry a host's slots
forward, and the newest event of each project and type. While the stored facts version differs from
`model.FactsVersion` it deletes nothing, since a rebuild would still need the log. The daily retention pass calls it
(OB-38).
The facts of a pruned task are final: `deriveTask` keeps the stored `task_facts`, `run_facts` and `slot_spans` of a
task with a `pruned_tasks` row, so a rebuild, a `FactsVersion` bump and a later ledger mark leave them as they were.
A version bump re-derives only the tasks whose events are still in the log.
The same holds for a task archived out of the live store ([ADR-0022](../adr/0022-archive-finished-tasks.md),
[store](store.md#archive)): its `task_facts`, `run_facts`, `slot_spans` and token ledger rows stay live, and
`deriveTask` keeps the facts of a task with a `task_tombstones` row, so the stats, a rebuild and the cost reports
never need archived rows.
