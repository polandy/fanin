# Grafana dashboard: is all well, and what is slow

Status: approved by the owner (task fanin-1843); fanin ships no dashboard file. The metrics that exist are in the
[observability spec](../spec/observability.md); how Prometheus gets its token is in
[Configuration](../../user/configuration.md#metrics-token-and-prometheus).

## Not built yet

A panel whose heading says "not built yet" stays empty until a later task adds what it reads:

| Missing | Panels |
|---|---|
| `fanin_tasks_waiting{project,reason,class}` | 8 |
| `fanin_ready_to_merge_seconds{project}` (histogram) | 10 |
| `fanin_touch_free_merges_total{project}` | 11a |
| `fanin_zero_touch_merges_total{project}` | 11b |
| `fanin_merged_first_reviews_total{project,verdict}` | 12 |
| `fanin_tokens_spent_total{project,model}` | 13, 15 |
| the label `project` on `fanin_task_stage_duration_seconds` (today it has `stage` only) | 14a, 14e |
| `fanin_gate_phase_seconds{project,phase}` (histogram) | 14b, 14c, 14d, 14e |
| `fanin_tasks_created_total{project}` | 16, "Added per day" |

The `project` variable filters panel 16 as well; the approved text below names 6 and 8 to 15 only.

## Dashboard

- **Every text in Grafana is English**: titles, legends, value mappings, alerts.
- Default range 30 days, refresh 1 min. Panel 7 has a fixed relative time of 24 h; the tiles are instant.
- Variables: `project` = `label_values(fanin_tasks, project)`, `host` = `label_values(fanin_slots_capacity, host)`;
  both multi-value with All = `.*`.
- `host` filters panel 7 only. `project` filters 6 and 8 to 15. Tiles 1 to 5 ignore both, so a filter never hides a
  fault.
- The scrape job is assumed to be called `fanin`.
- Rolling windows are 7 days, the default range of the Report.

## PromQL per panel

### 1 All good? (stat, instant, ignores the filters)

```promql
max(
  label_replace(3 * (1 - max(up{job="fanin"})), "check", "up", "", "")
  or label_replace(2 * ((sum(fanin_tasks_without_driver) + sum(fanin_stalled_projects)) > bool 0), "check", "undriven", "", "")
  or label_replace(max(fanin_task_state_age_seconds{state="needs_owner"}) > bool 14400, "check", "question", "", "")
  or label_replace(sum(fanin_host_idle_places) > bool 0, "check", "idle", "", "")
  or label_replace(count((max_over_time(fanin_slots_capacity[7d]) > 0) and (fanin_slots_capacity == 0)) > bool 0, "check", "away", "", "")
)
```

Value mappings: 0 `✓ All good` green, 1 `! Take a look` orange, 2 `✕ Act now` red, 3 `✕ fanind is down` red. No value:
`✕ No data` red. When fanind is down only `up` is left, so the result is 3.

### 2 Without driver (stat, ignores the filters)

```promql
sum(fanin_tasks_without_driver) + sum(fanin_stalled_projects)
```

0 maps to `✓ none` green, from 1 red.

### 3 Oldest open question (stat, ignores the filters)

```promql
max(fanin_task_state_age_seconds{state="needs_owner"})
```

Unit seconds. 0 maps to `✓ none`, neutral below 4 h, orange from 14400. Tasks waiting for a go are in `gating` and are
not counted; the web UI inbox shows them.

### 4 Hosts away (stat, ignores the filters)

```promql
count((max_over_time(fanin_slots_capacity[7d]) > 0) and (fanin_slots_capacity == 0)) or vector(0)
```

0 maps to `✓ none`, from 1 orange. The 7 day window drops a host that was retired: `fanin_slots_capacity` lists every
host ever recorded.

### 5 Idle slots despite work (stat, ignores the filters)

```promql
sum(fanin_host_idle_places)
```

0 maps to `✓ none`, from 1 orange. The metric already waits 15 minutes.

### 6 Merges in 24 hours (stat with sparkline)

```promql
round(sum(increase(fanin_tasks_finished_total{outcome="merged",project=~"$project"}[24h])))
```

No threshold: throughput follows what is queued, the Report does not judge it either.

### 7 Hosts, last 24 hours (state timeline, relative time 24h)

```promql
(fanin_slots_capacity{host=~"$host"} == 0) * 0 + 4
or on (host) ((fanin_host_idle_places{host=~"$host"} > 0) * 0 + 3)
or on (host) ((fanin_host_full{host=~"$host"} == 1) * 0 + 2)
or on (host) ((fanin_slots_busy{host=~"$host"} >= on (host) fanin_slots_capacity{host=~"$host"}) * 0 + 2)
or on (host) ((fanin_slots_busy{host=~"$host"} > 0) * 0 + 1)
or on (host) (fanin_slots_busy{host=~"$host"} * 0)
```

Value mappings: 0 `idle` grey, 1 `working` blue, 2 `full` dark blue, 3 `idle!` orange, 4 `away` red. Legend
`{{host}}`. Check first that the slot metrics and the host metrics use the same `host` value for the control host.

### 8 What tasks wait for (bar gauge, instant) (not built yet)

```promql
sort_desc(sum by (reason, class) (fanin_tasks_waiting{project=~"$project"}) > 0)
```

Unit tasks. Rename the 13 reasons to plain English with value mappings or a rename transformation. `class="stuck"`
orange with the word `stuck`, `planned` blue with `planned`.

### 9a Longest in the same state: age (table, instant)

```promql
max by (project, state) (fanin_task_state_age_seconds{state!~"backlog|queued",project=~"$project"}) > 0
```

Join 9a and 9b on project and state, sort by age, limit 8. Column `Status` is the age again with range mappings: below
4 h `normal`, from 4 h `long` orange, from 24 h `too long` red.

### 9b Longest in the same state: count

```promql
sum by (project, state) (fanin_tasks{state!~"backlog|queued|done|canceled",project=~"$project"}) > 0
```

### 10 Ready to merged (time series, two queries) (not built yet)

```promql
histogram_quantile(0.5, sum by (le) (increase(fanin_ready_to_merge_seconds_bucket{project=~"$project"}[7d])))
```

Second query with `0.85`, dashed. Unit seconds. Target line 14400 for the median. The target is a bucket bound, so
whether the median is above or below it is right; the value between two bounds is interpolated and differs from the
exact median of the Report.

### 11a Merged without intervention: no one intervened (time series, unit 0-1 as percent) (not built yet)

```promql
sum(increase(fanin_touch_free_merges_total{project=~"$project"}[7d])) / sum(increase(fanin_tasks_finished_total{outcome="merged",project=~"$project"}[7d]))
```

Target line 0.4.

### 11b Merged without intervention: first run, no nudges (not built yet)

```promql
sum(increase(fanin_zero_touch_merges_total{project=~"$project"}[7d])) / sum(increase(fanin_tasks_finished_total{outcome="merged",project=~"$project"}[7d]))
```

Dashed.

### 12 First review ready (time series, percent) (not built yet)

```promql
sum(increase(fanin_merged_first_reviews_total{verdict="ready",project=~"$project"}[7d])) / sum(increase(fanin_merged_first_reviews_total{project=~"$project"}[7d]))
```

Target line 0.6.

### 13 Tokens per merge (time series) (not built yet)

```promql
sum(increase(fanin_tokens_spent_total{project=~"$project"}[7d])) / sum(increase(fanin_tasks_finished_total{outcome="merged",project=~"$project"}[7d]))
```

Target line 1500000. All tokens of the window, also those of work that did not merge, as in the Report.

### 14a Where time goes: Work (time series, stacked bars, min interval 1d) (not built yet)

```promql
sum(increase(fanin_task_stage_duration_seconds_sum{stage="implementation",project=~"$project"}[7d])) / sum(increase(fanin_tasks_finished_total{outcome="merged",project=~"$project"}[7d]))
```

Unit seconds. Means, because medians of parts do not add up.

### 14b CI (not built yet)

```promql
sum(increase(fanin_gate_phase_seconds_sum{phase="ci_runs",project=~"$project"}[7d])) / sum(increase(fanin_tasks_finished_total{outcome="merged",project=~"$project"}[7d]))
```

While CI and review both run, the gate phase is `ci_runs`.

### 14c Review (not built yet)

```promql
sum(increase(fanin_gate_phase_seconds_sum{phase="review_runs",project=~"$project"}[7d])) / sum(increase(fanin_tasks_finished_total{outcome="merged",project=~"$project"}[7d]))
```

### 14d Merge queue (not built yet)

```promql
sum(increase(fanin_gate_phase_seconds_sum{phase="merge_turn",project=~"$project"}[7d])) / sum(increase(fanin_tasks_finished_total{outcome="merged",project=~"$project"}[7d]))
```

This is how long a green PR waits for its turn.

### 14e Rework and other (not built yet)

```promql
clamp_min(sum(increase(fanin_task_stage_duration_seconds_sum{stage="gate",project=~"$project"}[7d])) - sum(increase(fanin_gate_phase_seconds_sum{phase=~"ci_runs|review_runs|merge_turn",project=~"$project"}[7d])), 0) / sum(increase(fanin_tasks_finished_total{outcome="merged",project=~"$project"}[7d]))
```

### 15 Tokens per day by model (time series, stacked bars, min interval 1d) (not built yet)

```promql
sum by (model) (increase(fanin_tokens_spent_total{project=~"$project"}[1d]))
```

### 16 Tasks added and done per project (three time series) ("Added per day" not built yet)

Added per day (bars, one colour per project):

```promql
sum by (project) (increase(fanin_tasks_created_total{project=~"$project"}[1d]))
```

Done per day (bars, same colours):

```promql
sum by (project) (increase(fanin_tasks_finished_total{outcome=~"merged|done",project=~"$project"}[1d]))
```

Open now (line per project; it rises when more is added than done):

```promql
sum by (project) (fanin_tasks{state!~"done|canceled",project=~"$project"})
```

Cancelled tasks leave "open" without counting as done; the panel description says so.

## Traps

- **Counters that fall.** Prometheus reads a drop as a restart, and `increase()` then adds the whole remaining total.
  Event pruning (90 days, ADR-0025) lowers every counter that counts events: `fanin_merges_total`,
  `fanin_runs_started_total`, `fanin_nudges_total`, `fanin_reviews_total`, `fanin_owner_question_wait_seconds`. Hourly
  compaction lowers `fanin_slot_busy_seconds_total`. None of them is used here. Do not swap them in.
- Counters from the facts fall when facts pass 400 days: `fanin_tasks_finished_total`, the stage histogram and the new
  fact counters. Before that happens, take `finished` and `zero_touch` from the rollups, whose daily rows are kept,
  and add rollups for the others.
- `outcome="failed"` can fall when a task is queued again. Only `merged` is used.
- In-process histograms (`fanin_time_to_merge_seconds`, `fanin_gate_ci_wait_seconds`, `fanin_review_seconds`) restart
  at 0 with the daemon and lose what was observed since the last scrape. `fanin_time_to_merge_seconds` also includes
  planned waiting. That is why panel 10 needs its own metric.
- Do not show `fanin_ci_runs_total` as "red CI": one red check among many hides a red push (finding V5 of the Report
  concept).
- With few merges in 7 days the ratios jump. The Report judges nothing below 20 merges; the trend panels here have a
  target line and no status colour.

## Alerts

Two, in Grafana, with a mute timing from 22:00 to 07:00 in the owner's time zone. An alert that still fires in the
morning is sent then.

1. fanind does not answer, for 10m:

   ```promql
   max(up{job="fanin"}) == 0 or absent(up{job="fanin"})
   ```

2. Idle slots despite work, for 1h45m:

   ```promql
   sum(fanin_host_idle_places) > 0
   ```

The second waits 1 h 45 min because the metric itself waits 15 min. Undriven tasks, stalled projects and the database
size are left out: fanind reports them itself.
