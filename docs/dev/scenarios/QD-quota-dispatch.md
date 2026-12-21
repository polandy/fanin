## Quota-aware dispatch

The Claude usage-limit backoff (GH-64 to GH-70) reacts once a limit is hit; quota-aware dispatch acts before it is
hit. A worker kind with a `usage` block has its 5-hour and weekly windows read before a run starts; a run whose
estimated need the runway does not cover waits for the reset, or moves to a candidate of the project's
`quota_fallback` list ([spec](../spec/sched-dispatch.md#quota-aware-dispatch-qd-1-to-qd-9)).

**QD-1**
- Given: `worker-kinds.yaml` with a `usage` block on a kind and a project with `quota_fallback`.
- Then: both load; `warn_pct` and `recheck` default to 80 and 10m. An unknown key, an empty `command`, a missing
  capacity, a `warn_pct` outside 1 to 100, a `quota_fallback` kind that is not in `worker-kinds.yaml`, a model its
  kind does not take, or a duplicate candidate fails the load with the file and the pointer.
- Source: owner task fanin-868 (2026-12-13). Test: `internal/config/quota_test.go`. Mark: CHANGES (new).

**QD-2**
- Given: the output of a kind's usage command.
- Then: a reading with a `five_hour` and a `weekly` window (`used_pct`, `resets_at`, an optional `model`) parses.
  A failed command, output that is not the JSON reading, a missing `five_hour` or `weekly` window, a `used_pct`
  outside 0 to 100, or a missing `resets_at` is `quota.ErrUsageUnknown`: unknown, never plenty.
- Source: owner task fanin-868 (2026-12-13). Test: `internal/runtime/quota/usage_test.go`. Mark: CHANGES (new).

**QD-3**
- Given: finished runs of a project in the token ledger.
- Then: a run's need is the median of the billable tokens of its worker phases (implementation, fix, nudge) over
  the runs of the same project, shape and model, once there are `quota.MinNeedRuns` (3) of them; with fewer it is
  the kind's `need_tokens`. The runway of a window is `(100 - used_pct)%` of its configured capacity; a window
  scoped to a model applies only to that model.
- Source: owner task fanin-868 (2026-12-13). Test: `internal/store/quota_need_test.go`,
  `internal/runtime/quota/usage_test.go`. Mark: CHANGES (new).

**QD-4**
- Given: a ready task whose worker kind has a `usage` block and a usage command that fails.
- Then: no pick and no run start; the task stays queued without a failure, one `model_quota_planned` event says
  `claude usage unknown, read again at HH:MM UTC`, and the queue shows the planned wait `model_quota`. After
  `recheck` the usage is read again; a good reading then starts the run.
- Source: owner task fanin-868 (2026-12-13). Test: `internal/sched/quota_plan_test.go`. Mark: CHANGES (new).

**QD-5**
- Given: a ready task whose need is larger than the runway of the 5-hour or the weekly window.
- Then: the dispatch holds as a planned wait: one `model_quota_planned` event names the window, runway, need and
  reset, the task stays queued, no run is spent and nothing fails. The loop wakes at the reset, reads again and
  starts the run.
- Source: owner task fanin-868 (2026-12-13). Test: `internal/sched/quota_plan_test.go`. Mark: CHANGES (new).

**QD-6**
- Given: the runway of the task's kind and model is too short and the project lists `quota_fallback` candidates.
- Then: the first candidate, in list order, whose runway covers its need starts the run with that kind and model
  (model rule `quota_fallback`), and one `model_quota_fallback` event names the move. A candidate whose reading is
  unknown or short is skipped; a model not in the list is never taken.
- Source: owner task fanin-868 (2026-12-13). Test: `internal/sched/quota_plan_test.go`. Mark: CHANGES (new).

**QD-7**
- Given: the runway is too short and the project has no `quota_fallback`, or none of its candidates has runway.
- Then: no other model or kind is taken; the task waits as in QD-5.
- Source: owner task fanin-868 (2026-12-13). Test: `internal/sched/quota_plan_test.go`. Mark: CHANGES (new).

**QD-8**
- Given: a reading with a window past the kind's `warn_pct`.
- Then: a `model_quota_warning` event names the kind, window, use and reset, `fanin_model_quota_warning_total`
  counts it, and the owner gets one note for that window; a later reading of the same window (same reset) sends
  none, the next window sends again.
- Source: owner task fanin-868 (2026-12-13). Test: `internal/sched/quota_plan_test.go`. Mark: CHANGES (new).

**QD-9**
- Given: a worker kind without a `usage` block.
- Then: dispatch reads no usage and starts as before.
- Source: owner task fanin-868 (2026-12-13). Test: `internal/sched/quota_plan_test.go`. Mark: CHANGES (new).
