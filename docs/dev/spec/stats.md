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
- Review rows are written per review run: each one that started the model books exactly one row of phase `review`, the
  sum of its tries or `missing = 1` without a reading, also when the review fails (SF-93 to SF-97). When claude's
  `usage` is all zero, as for a skill with `context: fork`, the tokens are the sum of its `modelUsage`.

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

## Owner touches (SF-59 to SF-61)

`zero_touch_ratio` counts nudges and runs, not who stepped in. `Derive` also counts what anyone who is not fanin did to
each task, from its events, and keeps it in `task_facts` (`owner_touches`, `owner_steers`, `touch_causes`,
`touch_kinds`, `touch_actors`; migrations 0110 and 0120, `FactsVersion` 9, so the first start rebuilds).

- A **touch** is an event of anyone who is not fanin (the actor is neither empty nor `fanind`): a `question_answered`
  not closed by fanin itself (`answered_by` other than `auto`), `owner_go`, `task_resumed`, `gate_retried`,
  `task_released`, `task_marked_done`, `scope_widened`, `task_edited` or `owner_intervened`.
- `touch_actors` counts the touches by **actor kind**: `owner_key` (actor `owner`), `confirm` (`owner-confirm`),
  `queue` (the queue key) and `person` (any other actor, such as a signed-in person). The facts never keep the actor's
  name. A touch of several events takes the actor kind of its first.
- A task whose events are pruned cannot be derived again: it keeps the counts from before and an empty `touch_actors`.
- Events within 15 s of the first event of a touch (`model.TouchWindow`) are that one touch: an answer and the
  resume that follows it, or an off-recommendation answer and its `owner_intervened`, count once.
- **Steering** is queue work by anyone who is not fanin. It is counted apart in `owner_steers`, is no touch, opens no
  15 s window and is absent from `touch_kinds`, `touch_causes` and `touch_actors` (SF-98):
  - at any time: `task_prioritized`, `task_moved`, `task_expedited` and `owner_intervened` of kind `task_expedite`;
  - before the task's first `run_started`, when no worker and no pull request exist yet: `task_edited`,
    `scope_widened` and `owner_intervened` of kind `task_scope_add`, `hold_add`, `hold_lift` or `hold_fix`. After it
    they are touches.
  A `task_expedited` a replacement inherited (attr `inherited_from`, OA-103) is neither.
- Each touch has a **kind** (`answer`, `go`, `resume`, `retry`, `release`, `mark_done`, `scope_widen`, `edit`,
  `intervene`) and a **cause key**: for an answer the kind of the closed question (the `cause` attr of
  `question_answered`), else the touch kind.
- A task is **touch-free** when it merged with zero touches. `touch_free_ratio` is the touch-free share of the merged
  tasks; `owner_touches` sums the touches of the tasks finished in the window. Both read the facts, so they reach back
  as far as the facts do (400 days), not into the rollups. `breakdown` takes `by=project`, `by=kind` (touch kind) or
  `by=cause` for `owner_touches`. The gate is not changed: the numbers only measure.
- `fanin stats report` prints one line: the touches, the touch-free share and the touches by cause.

## Recurring costs (SF-89 to SF-92)

One table says which costs recur and whether they moved. `model.CauseKeyOf` builds the keys:

| Key | Event |
|---|---|
| `red:<cause>` | a red `gate_verdict` (`model.RedCauseOf`); `infra` is left out |
| `owner:<kind>` | `owner_intervened`, by its `kind` attribute |
| `answer:<cause>:<answer>` | `question_answered` with the `answer` attribute (EA-16); `<cause>` is its `cause` attribute, `none` when empty |

`Store.UpdateStats` writes each task's cost events and gate verdicts to `cause_hits`, one row per event, next to its
facts. Archive and prune keep those rows, as they keep the facts, so every range stays complete (they are deleted
with the facts after 400 days). Events of tasks labelled `learn` or `learn-fix` and events of no task get no row.
`Store.StatsCauses(project, from, to)` reads `(from, to]` from there and counts per key the distinct tasks and the
events, next to the gated tasks (distinct tasks with any `gate_verdict`); like the facts it follows the event log
by up to one stats update. It also reads the time of the oldest counted answer and the time the rows are complete
from: the oldest event at the first update, or, for tasks archived or pruned before the table existed, the finish of
the last such task. Events written before the `answer` attribute have none and count nowhere.

A row holds the key and, for the window and the window of the same length before it, the tasks and their rate per
100 gated tasks. The rate has no target and is still judged (SF-72 is about the measures): its status follows the
regression rule of the stats (`stats.regression`, default 20 % and 20 samples, where a sample is a gated task):

- `too_little_data`: either window has too few gated tasks, or the window before starts before the rows are
  complete, or, for an `answer:` key, before the oldest counted answer.
- `regressed` / `improved`: the rate rose / fell by more than the relative limit.
- `steady`: everything else, including a key that had no task in the window before (no change can be computed; the
  two rates show it).

Rows are sorted by tasks of the window, then key, at most 30; a key of the window before alone is a row with 0
tasks. `GET /api/v1/stats/causes?range=7d&project=p` and `fanin stats causes [--range 7d] [--project P]` show them;
an unreadable store is a 500, never an empty table. `fanin stats report` ends with the block "Recurring costs", the
first five rows; a failed read prints its error there and the rest of the report stays.

## The plan: planned in total, done and open

The plan counts tasks, one each whatever its size (SF-108).
`internal/model/stats_plan.go` is pure: it reads no store and no clock.

- **Done**: a task in state done, merged or finished without a PR; it counts at its end. **Dropped**: a canceled task
  that nothing took over. **Open**: everything else, a failed task too (it can go back to the queue).
- **Added**: an item's first task was created. A zero creation time is before the first recorded moment: the item is
  in every opening figure and never in Added.
- **Planned in total** = open at the start + added - dropped, so **open = planned in total - done** and
  OpenEnd = OpenStart + Added - Dropped - Finished hold at every moment.

`model.PlanItems` turns tasks into items. Every task starts as its own item. A canceled or failed task with
`superseded_by` hands over to that task when the replacement is in the list, in the same project, created no earlier
(equal is allowed), and not already chosen by another task. Of several tasks that name the same replacement the one
created first wins, a tie by ID; the others end as their own state says (canceled: dropped, failed: open). A chain is
one item: project, origin and creation of its first task, end, end time, merge and last task of its last. A task that
hands over neither adds nor drops; a retry, a second run or a reopened task changes nothing, since only the first
creation and the present end count. A task whose chain comes back to it is on a cycle and hands nothing over, so two
tasks that name each other are two items; the walk has no hop limit. An end recorded before the item's
creation counts at the creation. Items come in the input order of their last task. A supersede link set later
corrects the past: the two tasks are one item from then on. Callers filter items by project, never tasks.

`model.PlanOver(items, window)` counts moments in `(from, to]`: open at both edges, added (split by origin), dropped,
finished and merged. `model.PlanSeries(items, span, now, recordedFrom)` gives one point per bucket of the span,
counting `(start, end]` from the bucket start, also when the first bucket starts before the window. A bucket that ends
at or before `recordedFrom` (`model.PlanRecordedFrom`: the earliest known creation) is not recorded and stays zero;
the bucket that holds now is a part. The last bucket ends at the earliest of its own end, the window end and now, so
the points add up to `PlanOver(items, span.Window)`. Planned starts at the number open at the start of the first
recorded bucket and Done at 0.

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

Which runs count (SF-85): every run with a held span or a lifetime, on the host it is stored with. A run stored without
a host counts on `local`, the host of the runs the scheduler starts or hands over, in `slot_utilisation`,
`peak_workers` and the busy-slot metric; the slots of `local` are that host's `max_parallel`. An imported run of a
remote project is stored without a host as well and counts on `local` too. `FactsVersion` 10 makes the first start
rebuild the slot hours.

## Slot waits, task times and held slots

Scenarios SF-29 to SF-34. The derivation follows each task's state through its events (`stats/timeline.go`):

- `working_seconds` and `gating_seconds`: the time in `running` and in `gating`. Only closed stretches count, so the
  same events always give the same facts; an open task's current stretch adds nothing yet.
- `slot_waits` and `return_slot_wait_seconds`: a `slot_wait_started` event of a gating task opens a wait; the task's
  next state change (back to running, a park, a cancel) closes it. A repeat while a wait is open (a restart appends it
  again) counts once; a task that never waits has 0.
- `queued_seconds`: creation to the first run start. `queued_by_kind`: each queued stretch summed under the kind the
  last `queue_waiting` event named (a JSON object); the kind stays across a requeue until an event names another.
  A kind that returns within a minute of its last record appends no event yet (SF-31), so that time counts under the
  last recorded kind.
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
last report), slot metrics (by host, no project) in their hour. `tokens_kind`, `tokens_unpriced` and `usd_eq` land in the same hour as
`tokens` (see "Long windows"). Percentiles are not stored; they are computed from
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

Five owner-read routes answer the dashboard (the web UI's `#stats` view, [ui](ui.md) "Stats"; in the [target](ui.md#target-inbox-work-report-ask-approved-2026-12-22-not-built) the six headline numbers are on `#report`, the list on `#report/numbers` and `#stats` is their detail page): `GET /api/v1/stats/summary`, `series`, `breakdown`, `tasks` and
`health` (contract: `docs/dev/openapi.yaml`). Ranges `today`, `1h`, `12h`, `24h`, `2d`, `7d`, `30d` and `90d` are
rolling windows `(from, now]`; `today` starts at 00:00 in `tz` and an empty range is `7d`. The half-open window counts
a fact at the boundary once: at `from` in the window before, at now in this one.

### Windows, time zone and project sets (SF-51 to SF-53, SF-55)

Every range-bound route (summary, series, breakdown, tasks, view, token-cost, cost, cache-loss) also takes an
absolute window: `from` and `to`, RFC 3339 instants, `(from, to]`; `to` may be left out and is then now
(`model.ParseSpan`). `tz` is an IANA name (default UTC) that aligns `today` and the buckets; it never moves the window
itself. A 400 names the value and the fix for: `from` not before `to`, `to` after now, a time that is no RFC 3339
instant, `to` without `from`, an unknown `tz`, a `range` together with `from`/`to`, an unknown range. The web UI sends
whole days as instants of the browser's zone and leaves `to` out for a range that ends today, so a clock skew between
browser and fanind never makes `to` lie after now.

The series bucket follows the window's length (`model.BucketFor`): hours up to 2 days, days up to 62, weeks up to 366,
months above, so a series has about 15 to 60 bars at any length. A calendar range crossing a DST change is an hour
longer or shorter, which never moves it to the next size. Hours are whole hours of the absolute time line; days,
weeks (from Monday) and months start at local midnight in `tz`, so a 25-hour day is one bucket. The first bucket may
start before `from` and is clipped to the window; a window that ends exactly on a bucket start has no bucket for that
instant, the last bucket holds it. `bucket` names the bucket of a series and of the tasks drill-down.

`project` may repeat (`project=a&project=b`) and is a set; absent is all projects (`model.Data.ForProjects`). A name
fanind's config does not list is a 400 naming the configured ones, so a typo is never an empty answer; the history of
a project removed from the config stays in "all". Every answer carries `projects` (the set, `[]` for all), `tz`, and
`project`, the set's one member or empty.

`data_from` is the start of the first UTC day of the token ledger (`token_usage_daily`). The view always carries it,
absent on an empty ledger; every other answer carries it only when its window starts before it. The UI disables the
days before it and says a clipped range is clipped instead of drawing zeros.

### Long windows (SF-54)

Task facts are kept 400 days and read directly, so counts and percentiles over a long window stay exact. The ledger
has no retention and grows with every run, so a long window reads its old part from the rollup instead: ledger rows
older than `model.RawLedgerSpan` (30 days before now, on the hour) come from `stats_hourly` after the compaction mark
and from `stats_daily` before it, as one priced and one unpriced row per bucket, project and model, at the bucket's
start and without a task (`model.RolledTokens`). The rollup metrics behind them are `tokens_kind` and
`tokens_unpriced` (raw tokens by `model/kind`, the kinds `input`, `cache_write`, `cache_read`, `output`) and `usd_eq`
(micro-USD of the priced rows by model, each row rounded before it is summed). Like the daily CI counts, a rolled
bucket counts in a window when its start lies in it. Their sums equal a read of the rows to the micro-dollar, before
and after compaction; migration 0108 backfilled them from the ledger. A tasks drill-down of tokens shows the rolled
part as the row without a task. Slot measures have no rollup read: `slot_hourly` is kept 90 days, so slot
utilisation, occupancy and peak workers reach back that far.

Latency: a read of 400 days touches at most 30 days of ledger rows plus at most 1440 hourly and 310 daily rollup
buckets per project and model, and the task facts of the window; the read cache (below) keeps one base read.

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
| `touch_free_ratio` | ratio | merged: share with zero touches by anyone who is not fanin ([Owner touches](#owner-touches-sf-59-to-sf-61)) |
| `owner_touches` | count | finished tasks with a touch: sum of the touches by anyone who is not fanin; lower is better, no target |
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
| `escaped_defects` | count | tasks with a non-empty `found_by` by creation, not by finish ([Escaped defects](#escaped-defects-sf-100-to-sf-107)); lower is better, no target |
| `escapes_per_100_merges` | count | `escaped_defects` times 100 over the merges of the window; no value without a merge; lower is better, no target |
| `auto_answers`, `auto_refusals` | count | `auto_answered` and `auto_refused` events in the window, read from the event log at query time ([autopilot](autopilot.md#stats), AU-40); fewer refusals is better, no target |
| `owner_wait` | seconds | mean wait per real question answered in the window by someone other than fanin, read from the event log at query time (AU-40); lower is better, no target |

The project set filters every metric but slot utilisation and peak workers, which belong to hosts. `breakdown` takes
`by=project` (all but those two), `host` (slot utilisation, peak workers), `model` (tokens and the split measures),
`size` (the split measures, [below](#split-by-worker-model-and-size-class-sf-62)), `class` (slot
occupancy: `fresh`, `gate_return`, `fix_lane`) or `kind` (queued wait: the mean seconds per wait kind over the tasks
that waited that kind; owner interventions: the count per kind key such as `task_resume`, `hold_add` or
`answer_off_recommendation`, see [owner](owner.md); red causes: the count per cause key such as `lint`, `coverage` or
`infra`, RC-6) or `found_by` (escaped defects: the count per finder, SF-104). The arbiter measures break down by
project only; the Stats view's Arbiter card shows the four per project. `auto_answers`, `auto_refusals` and
`owner_wait` also break down by `class`, and `auto_refusals` by `limit` ([autopilot](autopilot.md#stats), AU-40).
`fanin stats breakdown [--metric M] [--by project|model|size|class|limit|kind|cause|found_by] [--range R] [--project
P]` prints it, by default the owner interventions per project. `tasks` lists the tasks behind a metric, worst first,
optionally for one series `bucket`;
ledger rows without a task form one row without an ID, and slot utilisation, peak workers and slot occupancy have
none. `health` reports the watermark against the newest event, the facts version against `model.FactsVersion`,
`compacted_to`, `slot_horizon`, coverage per metric over 30 days and the gaps (`stale_facts`, `events_behind`,
`legacy_facts`, `unpriced_tokens`, `no_capacity`, `no_prices`, `busy_unknown`; SF-72). `no_prices` stands when the
window holds token rows and none has a list price; it counts the rows and replaces `unpriced_tokens`. `busy_unknown`
stands when the slot hours hold no busy second while the class hours hold some; it counts the slot hours. The view
words both without the count: "no token row of the last 30 days has a list price, so USD figures are missing or $0:
check prices in fanin.yaml" and "the busy time of the workers is not recorded, so Slot utilisation shows 0 %";
`fanin stats report` names a hint for both. Bad parameters are a 400 naming the valid values; an unreadable
store is a 500. Change markers and the before/after compare build on these routes, see below.

`GET /api/v1/stats/view` answers the full `#stats` view in one round trip: the `summary`, the `health` and the
breakdowns the view shows (slot utilisation by host, tokens by model, red CI, the four arbiter measures, merged by
project and the three split measures by model and by size), each equal to its own route's answer (SF-44). It reads the store once over the widest window its parts
need (the previous window of the range or the 30 days of `health`, whichever starts earlier) and cuts each part's
window from that read. It also carries `cost`, the answer of `GET /api/v1/stats/cost` (cut from the same read, before
the project set narrows it), and `data_from`. The single routes stay for the drill-downs, the phone's Today section and
the CLI.

### Escaped defects (SF-100 to SF-107)

A defect that got past the gate is a task that says who found it. `found_by` is a column of `tasks` (default empty)
and a field of the task read and of `POST /api/v1/tasks`, one of:

| Value | Found by | Set by |
| --- | --- | --- |
| `ci_main` | red on the base branch after a merge | fanind, on the fix task it creates for a ci hold (SF-102) |
| `gate_other` | red outside the diff of another PR | fanind, on the suspect fix it queues for a test it does not lay on the PR's diff: a test named by `verify_red_outside_diff`, a test of the CI digest that is not green on the base, and a red triaged as flaky that is not green on the base or whose base result is unreadable (SF-107) |
| `review_follow_up` | a review blocker of class follow-up | fanind, on the follow-up task it queues (SF-103) |
| `acceptance` | an acceptance check | the owner, `--found-by` |
| `owner` | the owner | the owner, `--found-by` |
| `production` | production | the owner, `--found-by` |

`fanin task add --found-by <value>` and `found_by` of `POST /api/v1/tasks` set it; it needs no `--fix-for` (the
origin may be unknown) and `--fix-for` without it stays allowed. Intake refuses another value naming the six (SF-101).
A ci hold that reuses an open lane task, or a shared red of several branches (one fix for many PRs, not one PR's
escape), sets no value; fanind never guesses a value from a title.

`escaped_defects` counts the tasks with a value created in the window (by `created_at`, read from `tasks` at query
time, so a later finish does not move it); `escapes_per_100_merges` divides it by the merges of the window (the
`merged` measure) times 100 and has no value without a merge, never 0. It has no drill-down: drill `escaped_defects`.
An unreadable `tasks` table fails the read (500), never a zero (SF-106).

Old rows are not back-filled: migration 0127 records under `stats_state.found_by_from` the creation of the newest task
before the column, and tasks up to it count nowhere. Summary, series and breakdown carry it as `covered_from` when the
window starts before it, so a window that reaches back past it reads as partly covered; a store that started with the
column has none.

### Split by worker model and size class (SF-62)

`tokens_per_merge`, `first_review_ready_ratio` and `runs_per_merge` break down by `model` and `size`, so model routing
can be tightened on data.

- **Run model.** The model with the most billable tokens among the run's worker rows (phases `implementation`, `fix`,
  `nudge`). Review and arbiter tokens are booked on the worker's run and never name its model. A task whose events are
  pruned keeps the run model derived before (facts version 7 changed it, so the first start rebuilds).
- **Model, tokens.** Tokens are attributed per run, to the run's model; they include the run's review and arbiter
  tokens, so the rows stay comparable with the overall `tokens_per_merge`.
  A merged task counts in every model that ran it, with the tokens and `usd_eq` of that model's runs, so a task that
  escalated counts in both rows. Ledger rows without a run are no worker's and are left out, so the rows need not add
  up to the overall figure.
- **Model, first review and runs.** The task counts once, under the model it started on: that of its first run that
  names a model. Its escalations show as runs of the starting model.
- `unknown` is a task or run that names no model.
- **Size.** The task's size class `S`, `M` or `L`, an unset size counting as `M` (MS-12); `unknown` for a task whose
  row is gone (archived).

The read attaches the run models from `run_facts` and the size from `tasks`; nothing new is stored, so older tasks
split too. `fanin stats breakdown --metric runs_per_merge --by model [--project P]` prints a split, and the Stats
view's Routing card shows both.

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
- Any committed write (a transition, a stats update, a ledger or CI row), a window that starts earlier, a move of the
  ledger cut (`model.RawLedgerSpan`, once an hour) or a failed read sends the next read to the tables again; a failed read is never kept. One lock serves concurrent reads, so a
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
  logged, never a failed reload. Behaviour keys are every applied key but `stats`, `metrics`, `prices`, `subscription`,
  `telemetry_retention` and colours.
- **Compare.** `GET /api/v1/stats/compare?marker=<id>&window=7d[&project=]` (window 1h, 12h, 24h, 2d, 7d, 30d, 90d) takes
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
Verdict column (`pending` for a merged fix not judged yet). *Target: the rows also feed the list "Changes, and
whether they helped" of `#report` ([target](ui.md#target-inbox-work-report-ask-approved-2026-12-22-not-built)): `effective` reads "helped", `pending` and `inconclusive` "measuring", a
reverted fix "taken back".*

## Prompt cache lost while waiting (SF-45 to SF-47)

A run that idles longer than the prompt cache TTL pays to rewrite its context on the next call. The stats read this
from the event log at query time (no stored facts, so a changed `cache_ttl` applies to old runs too):
`GET /api/v1/stats/cache-loss` and the report section list the runs whose idle waits (real owner question, gating
stretch that ends with the same run back at work, requeue gap) were longer than the TTL of their worker kind (`cache_ttl`, 5m or 1h), by wait kind, with the
estimate `mean context per call x (cache write price - cache read price)` per lost wait. The context is the run's
cache creation plus cache read tokens over its transcript model calls; the prices are the dated list prices of the
run's model. It is an estimate: the real context at the wait differs from the mean, and 1h cache writes are priced
higher than 5m ones by the provider, which the table of list prices does not model. A gating stretch that ends in a
merge, a handover to a fresh run or a move to the owner wakes no idle session and counts nothing; the before and after
of the cold gate wake are recorded in [worker lifecycle](worker-lifecycle.md#measure).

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

## Cost: paid subscription against the API equivalent (SF-56 to SF-58)

The owner pays a subscription, not list prices. `GET /api/v1/stats/cost` sets the two side by side and never adds
them: `paid_usd` is real spend, `api_usd` what the same tokens would have cost at API list prices (hypothetical).

- **Paid.** `subscription: [{from, monthly_usd}]` in fanin.yaml (live, [config](config.md)) is the dated fee; one
  holds from its calendar day until the next one's. `model.PaidUSD` sums over the calendar days of `tz` the fee of the
  day's month over that month's days, times the share of the day inside the window, so a calendar month costs exactly
  its fee and a DST day counts whole. All of the fee is fanin's: interactive use of the same account is not measured,
  so paid is an upper bound. Without any fee in the window `paid_usd`, `factor`, `paid_per_merge` and every paid split
  are absent, never 0.
- **API equivalent.** The sum of `usd_eq` of the priced ledger rows, each priced at the list price of its booking day.
  Unpriced rows count in `unpriced_rows` and `unpriced_tokens` and stay out of it: unknown is not free.
- **Splits.** By project, by model and by token kind, each with cost and tokens: a row's USD is split over its kinds by
  the list prices of its day, scaled to add up to the row (by the billable weights when the model has no price any
  more). Paid is split by API share, so the parts add up to paid. A project set gets its share of the fee: paid of all
  projects times the set's API equivalent over all projects'; nothing spent leaves the set's paid absent.
- **Top tasks.** The 10 tasks with the largest API equivalent in the window, merged or not (ties by task id), with
  their tokens, runs (the facts' runs for a task that finished in the window, else the distinct runs of its rows),
  outcome (empty unless it finished in the window) and paid share.
- **Per merged PR.** `paid_per_merge` and `api_per_merge` divide by the merges of the window, so unmerged work is part
  of the price of a merge; absent without a merge. `factor` is `api_usd / paid_usd`.
- **Series.** Per bucket of the span the API equivalent by model and the paid fee (times the set's share of the whole
  window, so the series adds up to the total).
- **Prices and limits.** The answer lists the configured prices with their `checked` day and the subscription fees.
  `limits` carries the scheduler's last 5-hour and weekly reading of each worker kind with `usage` configured
  (`Scheduler.UsageReadings`, read every minute for dispatch); a failed reading is `unknown` with no windows, never a
  meter; no kind read means no `limits`. Readings are not stored, so there is no history.
- **Every project.** `every_project` is the billable tokens of each project with rows in the window, whatever the
  set, so the project picker shows every project's share without a read per project.
- **Known gap.** The ledger has one cache write column, so 1-hour cache writes are priced at the 5-minute rate and the
  API equivalent of a 1h-TTL kind is a little low; the UI states it in the footnote.

`fanin stats report` prints the section "Cost" from the same answer: paid, API equivalent, value factor, per merged PR,
unpriced rows, the per project and per model split, the top tasks and the limits now.

## Targets, regression and the service level expectation (metrics M08)

`fanin.yaml` takes a live `stats` section: `targets.<measure>: {min, max}` for `cycle_time_p50`, `cycle_time_p85`,
`first_review_ready_ratio`, `zero_touch_ratio`, `touch_free_ratio`, `tokens_per_merge`, `ci_red_ratio` and `slot_utilisation` (cycle times
as durations such as `45m`, read as seconds), and `regression: {relative, min_sample}`. An unset target keeps the
owner's initial value of 2026-12-02 (`model.DefaultTargets`, to revisit after four weeks): cycle p50 at most 45 min,
p85 at most 2 h, first-review ready at least 60 %, zero-touch at least 40 %, touch-free at least 40 % (SF-99), tokens per merge at most 1.5M, red CI at
most 10 %, utilisation 35 to 80 %; regression is 20 % worse than the window before with at least 20 samples.

`summary` adds to each metric its `target`, a `status` and `change` against the previous window. A metric without a
target is `not_judged`, never `regressed`, and the view shows it without a status dot or colour (SF-72); its `change`
is still served. For a metric with a target, `status` is
`too_little_data` when the value has fewer samples than `min_sample` (no colour), else `missed` outside the target,
else `regressed` when it moved in its bad direction by more than `relative` (the previous window needs `min_sample`
samples too), else `ok`; `regressed` is also set on a miss that got worse. Bad direction is up for durations, tokens
and red CI, down for the three ratios that should rise; slot utilisation is a band and has no regression. Values on a bound are within it. The `sle` block states the cycle time service level expectation: the p85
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
