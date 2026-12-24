## API contract

The HTTP API and the CLI are contracts: `docs/dev/openapi.yaml` describes `/api/v1`, and a golden file lists the CLI's
commands and flags ([spec](spec/api.md#contract)); the breaking-change check
against the merge base with `origin/main` is `make api-breaking`, tested by `scripts/test-checks.sh`.

**AC-1**
- Given: the routes the server registers under `/api/v1` and the exported types of `internal/api/wire`.
- Then: `docs/dev/openapi.yaml` has exactly those operations, each command route with the security scheme of its
  `Auth`, and exactly one schema per wire type with the same fields, kinds and required set; every `$ref` resolves.
- Source: issue #185. Test: `internal/api/openapi_test.go`. Mark: CHANGES (new).

**AC-2**
- Given: the `fanin` CLI's registered commands and every flag its flag sets define.
- Then: they equal `cmd/fanin/testdata/cli-surface.golden`; a removed or renamed command or flag fails the test, and
  `go test ./cmd/fanin -update` rewrites the file for a deliberate change.
- Source: issue #185. Test: `cmd/fanin/cli_surface_test.go`. Mark: CHANGES (new).

**AC-3**
- Given: a branch that does not touch the spec, while main gained an API path after the branch point.
- Then: `make api-breaking` compares against the merge base of `HEAD` and `origin/main` and passes; a path the branch
  removed from the merge base still fails (exit 1); a clone without the merge base exits 2 and says to fetch more history.
- Source: issue #541. Test: `scripts/test-api-breaking.sh`, run by `internal/api`
  `TestAC3APIBreakingComparesAgainstMergeBase` and by `scripts/test-checks.sh`. Mark: CHANGES (new).

**AC-4**
- Given: a configured queue token and every command route of the registry.
- Then: `POST /api/v1/tasks` (`AuthQueue`) accepts the queue token and the owner token; every other command route
  answers the queue token, a wrong token and no token with 401 and accepts the owner token.
- Source: issue #289. Test: `internal/api/queue_token_test.go`. Mark: CHANGES (new).

**AC-5**
- Given: no queue token configured.
- Then: an empty, bare or wrong bearer on `POST /api/v1/tasks` is a 401; only the owner token works. `queue_token_env`
  is a secret name: it is in the effective view as set or unset, doctor warns when it names an unset variable, and
  no log line holds it.
- Source: issue #289. Test: `internal/api/queue_token_test.go`, `internal/config/effective_test.go`,
  `internal/doctor/doctor_test.go`. Mark: CHANGES (new).

**AC-10**
- Given: every exported type of `internal/api/wire` and the models `oapi-codegen` generated from the spec.
- Then: each has a generated model of the same name with the same JSON properties, nested structs included; a field
  added to one side only fails the test.
- Source: issue #289. Test: `internal/api/wire/gen_agree_test.go`. Mark: CHANGES (new).

**AC-11**
- Given: `internal/api/gen` and a spec edited without `make gen`.
- Then: `make gen-check` (part of `make ci`) regenerates the client into a scratch file, passes on the committed one
  and exits 1 with a diff when the spec changed.
- Source: issue #289. Test: `scripts/test-checks.sh`, `internal/api/gen/gen_integration_test.go`. Mark: CHANGES (new).

**AC-6**
- Given: done tasks finished before, inside and (more than `DoneLimit` = 200) beyond the window of `done_since`
  (default 7 days; a Go duration such as `72h`).
- Then: `GET /api/v1/snapshot` shapes `merged_today` and the board's Erledigt counts from the newest 200 done tasks
  inside the window only and says how many done tasks it left out in `done_omitted`. A queued task waiting on a task
  done before the window still counts that wait as met. A `done_since` that is no positive duration is a 400.
- Source: owner's task fanin-651 (arch review E16). Test: `internal/api/snapshot_bound_test.go`
  (`TestAC6SnapshotDoneWindow`, `TestAC6StoreDoneSinceLimit`). Mark: CHANGES (new).

**AC-7**
- Given: a snapshot read with 1 open task and with 50 open tasks, each with a run.
- Then: the SQL queries of the snapshot are the same number: runs, nudge counts and gate verdicts of the open tasks
  are one `IN (...)` query each, never one per task. A wait on a superseded task is still read per wait.
- Source: owner's task fanin-651. Test: `internal/api/snapshot_bound_test.go` (`TestAC7SnapshotQueryCount`, counted
  by `store.Queries`). Mark: CHANGES (new).

**AC-8**
- Given: the store fails reading any one section of the snapshot (done tasks, runs, verdicts, token totals, worker
  decisions).
- Then: the snapshot is a 500 naming the cause and carries no partial body.
- Source: owner's task fanin-651. Test: `internal/api/snapshot_bound_test.go` (`TestAC8SnapshotFailsWhole`).
  Mark: CHANGES (new).

**AC-9**
- Given: recorded worker decisions of any number and state.
- Then: the snapshot has an empty deprecated `worker_decisions` (kept for older clients, ADR-0012) and `worker_decisions_total` 0; decisions are read with `GET /api/v1/decisions`
  and the task read.
- Source: owner's task fanin-651, rewritten by fanin-1064. Test: `internal/api/snapshot_bound_test.go`
  (`TestAC9SnapshotHasNoDecisions`). Mark: CHANGES (rewritten).

**AC-10**
- Given: `api.max_streams` (default 32) SSE streams and long-poll waits open at once.
- Then: the next `GET /api/v1/events`, `/api/v1/tasks/{id}/events` or `/api/v1/wait` answers 503 `busy` with
  `Retry-After: 5` and a message naming `api.max_streams`; `fanin_api_streams_open` shows the open streams and
  `fanin_api_streams_refused_total` counts the refusals. A `max_streams` below 1 or an unknown `api` key is a config
  error.
- Source: owner's task fanin-468 (arch review E17). Test: `internal/api/stream_bound_test.go` (`TestAC10StreamCap`),
  `internal/metrics/streams_test.go`, `internal/config/api_test.go`. Mark: CHANGES (new).

**AC-11**
- Given: an SSE stream or a wait that writes events, a page event, a keepalive or its answer.
- Then: every write and flush follows a write deadline of the deadline clock's now (the wall clock in fanind, a
  manual clock in tests) plus `api.stream_write_timeout` (default `30s`), so a client that stops reading cannot hold
  the stream past it. When the stream ends it flushes under that deadline, then clears it (zero time), so a reused
  keep-alive connection carries no stale deadline. A writer without deadlines (a test recorder) is still served.
- Source: owner's task fanin-468. Test: `internal/api/stream_bound_test.go` (`TestAC11EveryStreamWriteHasADeadline`,
  `TestAC11WriterWithoutDeadlineStillServed`), `internal/config/api_test.go`. Mark: CHANGES (new).

**AC-12**
- Given: a stream or a wait whose write fails, at `api.max_streams` = 1.
- Then: the handler returns at once and gives its slot back: the next stream is served, not refused, and
  `fanin_api_streams_open` is back to 0.
- Source: owner's task fanin-468. Test: `internal/api/stream_bound_test.go`
  (`TestAC12FailedWriteEndsTheStreamAndFreesTheSlot`). Mark: CHANGES (new).

**AC-13**
- Given: ended tasks in `done`, `failed` or `canceled`, some finished in the same instant.
- Then: `GET /api/v1/tasks?state=<state>[&project=P]&limit=N&cursor=C` lists them newest first by `(finished_at, id)`;
  `limit` defaults to `ListPageSize` = 50; `next_cursor`, an opaque base64 cursor of the last row's
  `(finished_at, id)`, is set while more rows follow. Following it from the first page returns every row exactly
  once. Without `state` the route lists the open tasks as before.
- Source: owner's task fanin-509 (arch review E32). Test: `internal/api/task_history_test.go`
  (`TestAC13TaskHistoryPagesNewestFirst`), `internal/store/ended_test.go` (`TestAC13EndedTasksKeyset`).
  Mark: CHANGES (new).

**AC-14**
- Given: a task with 120 events, and a request to `GET /api/v1/tasks/{id}/events` with `Accept: application/json`.
- Then: the answer is a JSON page of the task's events oldest first by `seq`, with the same `limit` and `cursor` rules
  as AC-13; paging through returns each event exactly once. Without that `Accept` the route stays the event stream.
  `GET /api/v1/tasks/{id}` carries only the newest `DetailEvents` = 50 events, `events_truncated` when older ones
  were left out, `events_next_cursor` to continue after the newest shown one, and every gate verdict.
- Source: owner's task fanin-509. Test: `internal/api/task_history_test.go` (`TestAC14TaskEventsPageOldestFirst`,
  `TestAC14EventPageIsJSON`), `internal/store/ended_test.go` (`TestAC14LastTaskEvents`). Mark: CHANGES (new).

**AC-15**
- Given: a paged read with a malformed `cursor` (no base64, no JSON, or a cursor of the other listing), a `limit`
  that is no number or below 1, a `state` that is not ended, or `limit`/`cursor` on `GET /tasks` without `state`.
- Then: 400 `bad_request` whose message names the parameter; a `limit` over `ListPageMax` = 200 is clamped to 200,
  and the answer says so in `limit` and `notice`.
- Source: owner's task fanin-509. Test: `internal/api/task_history_test.go` (`TestAC15PageParametersAreChecked`).
  Mark: CHANGES (new).

**AC-16**
- Given: a store whose paged reads fail.
- Then: both paged reads answer 500 `internal`, never a short page.
- Source: owner's task fanin-509. Test: `internal/api/task_history_test.go` (`TestAC16PagedReadsFailClosed`).
  Mark: CHANGES (new).

**AC-17**
- Given: `fanin task list --state <ended> [--project P] [--limit N]` and `fanin task events <id> [--limit N]`.
- Then: `task list` follows `next_cursor` with pages of `--limit` rows until the end and prints every row once, newest
  first in the `task list` line format. `task events` prints only the newest `--limit` events (default 50), oldest
  first as `seq`, time, type and detail; "older events pruned" shows only when the output starts at the first event. An open
  state, `--limit` without `--state`, a limit below 1 or a wrong argument count is a usage error.
- Source: owner's task fanin-509. Test: `cmd/fanin/cmd_task_history_test.go` (`TestAC17TaskHistoryCommands`).
  Mark: CHANGES (new).

**AC-18**
- Given: `GET /api/v1/snapshot` twice at the same last event sequence and config generation, then after a new event,
  a config reload, a store write without an event (a merge lock), a forge limit, a new self-deploy record,
  `api.SnapshotCacheMaxAge` (10 s) on the injected clock, another `done_since`, or a failing store read.
- Then: the `ETag` is `"<last event seq>-<config generation>-<body hash>"`. The server keeps one built snapshot per
  sequence, `Store.WriteCount`, generation, query, in-memory drain and limits and the deploy record file; a matching
  `If-None-Match` gets 304 and a plain read the cached body, both without building it again. A new event, a store
  write, a forge limit, a deploy record or a reload (every `config.Live.Set` is a new generation) builds again with a
  new tag. Past the max age it builds again: an unchanged body keeps its tag (304), a change outside the store
  (hosts, the clock) gets a new one. A failed build answers 500 and is never cached or replaced by the old entry.
- Source: owner's task fanin-652 (arch review E16). Test: `internal/api/snapshot_cache_test.go`
  (`TestAC18SameSeqAnswers304WithoutBuilding`, `TestAC18NewEventBuildsWithNewETag`,
  `TestAC18ConfigReloadChangesETag`, `TestAC18MaxAgeRebuilds`, `TestAC18CacheIsPerQuery`,
  `TestAC18FailedBuildIsNotCached`, `TestAC18LiveStateChangesETagAtOnce`, `TestAC18StoreWriteWithoutEventRebuilds`,
  `TestAC18DeployRecordChangesETagAtOnce`), `internal/config/live_gen_test.go` (`TestAC18LiveGenerationCountsSets`),
  `internal/store/writecount_test.go` (`TestAC18WriteCount`). Mark: CHANGES (new).

**AC-19**
- Given: an event stream, idle for `api.KeepAliveEvery` (25 s) on the injected clock, behind a reverse proxy.
- Then: the answer has `Cache-Control: no-cache` and `X-Accel-Buffering: no`; an idle stream sends
  `event: heartbeat` with an empty `data:` line (`wire.HeartbeatType`), which the Go client skips. The snapshot's
  `stream` names `heartbeat_ms`, `heartbeat_event`, every `event_types` the stream sends (`model.AllEventTypes`) and
  the `refresh_types` that change the snapshot (all but `progress` and `token_usage`);
  `scripts/render/stream-types.json` is the same section for the browser tests' stub.
- Source: owner's task fanin-652 (merged fanin-351). Test: `internal/api/snapshot_cache_test.go`
  (`TestAC19SnapshotNamesTheStream`, `TestAC19StreamHeartbeat`), `internal/api/client/client_test.go`
  (`TestAC19ClientSkipsHeartbeats`). Mark: CHANGES (new).

**AC-20**
- Given: a running task whose newest run works in a pane, and the owner opens `GET /api/v1/tasks/{id}/live`.
- Then: fanind reads the worker's screen once on open and once per tick of `api.LiveEvery` (1 s), with the pane read
  the runtime's observe probe takes (`runtime.ScreenReader`: herdr and hc, opencode through herdr; no second capture
  path), and sends a `screen` frame only when the text or the viewer count changed. The text has its terminal escapes
  and control characters stripped. Once the client leaves, the ticker stops and no further read happens.
- Source: owner's task fanin-782. Test: `internal/api/live_test.go` (`TestAC20LiveReadsOnlyWhileOpen`,
  `TestAC20LiveStripsEscapes`), `internal/runtime/screen_test.go` (`TestAC20SwitchScreen`),
  `internal/runtime/herdr/screen_test.go`, `internal/runtime/hc/screen_test.go`,
  `internal/runtime/opencode/screen_test.go` (`TestAC20Screen`, `TestAC20ScreenPassesThrough`),
  `cmd/fanind/live_test.go` (`TestAC20LiveScreensReadTheRunsPane`). Mark: CHANGES (new).

**AC-21**
- Given: a live view that was opened, sent frames and closed.
- Then: the store has the same rows, no write transaction ran, no event was appended (the event sequence is
  unchanged), the store's change signal did not fire (the scheduler is not woken) and the runs directory is empty.
- Source: owner's task fanin-782. Test: `internal/api/live_test.go` (`TestAC21LiveStoresNothing`). Mark: CHANGES (new).

**AC-22**
- Given: `api.live_viewers` (default 3) live views open, a run that ends, a screen read that fails, a task without a
  working run.
- Then: the next view is 503 `busy` with `Retry-After: 5` and a message naming `api.live_viewers`, and a closed view
  frees its place; a view whose run ended sends `ended` with the run's state and closes; a failed read sends `error`
  with the cause and closes; an unknown task is 404, a task whose newest run ended or has no pane is 409, and fanind
  without a worker runtime is 500, each before any read. A `live_viewers` below 1 is a config error.
- Source: owner's task fanin-782. Test: `internal/api/live_test.go` (`TestAC22LiveViewerCap`, `TestAC22LiveEnds`,
  `TestAC22LiveRefusals`), `internal/config/api_test.go`. Mark: CHANGES (new).

**AC-23**
- Given: a request to the live view with a worker's run token, with no token, or with a method other than GET.
- Then: the run token and no token are 401 (the route is in the read tier: owner token, session or trusted proxy), and
  no route of the live view takes input (404); no screen is read.
- Source: owner's task fanin-782. Test: `internal/api/live_test.go` (`TestAC23LiveNeedsTheOwner`). Mark: CHANGES (new).

**AC-24**
- Given: a task with runs, a task without runs, an unknown id and an id with whitespace.
- Then: `GET /api/v1/tasks/{id}/runs` answers the runs by number (an empty list for none); an unknown task is 404 and a
  malformed id 400.
- Source: owner's task fanin-653. Test: `internal/api/targeted_reads_test.go` (`TestAC24TaskRuns`). Mark: CHANGES (new).

**AC-25**
- Given: a run with a seeded report token, an unknown run id and a malformed one.
- Then: `GET /api/v1/runs/{id}` answers the run without its report token; unknown is 404, malformed 400.
- Source: owner's task fanin-653. Test: `internal/api/targeted_reads_test.go` (`TestAC25RunRead`). Mark: CHANGES (new).

**AC-26**
- Given: `GET /api/v1/tasks/{id}/events` as JSON with `after=<seq>` and `limit=<n>`.
- Then: the page holds the task's events with a seq above `after`, at most `limit` (default `ListPageSize`, clamped to
  `ListPageMax` with a notice); a bad `after`, a bad `limit` or `after` together with `cursor` is a 400 naming the key.
- Source: owner's task fanin-653. Test: `internal/api/targeted_reads_test.go` (`TestAC26TaskEventsAfter`). Mark: CHANGES (new).

**AC-27**
- Given: `GET /api/v1/tasks` with `project`, `status` (an open task state) and `limit` (at most `ListPageMax`).
- Then: the open tasks are narrowed by each filter and cut at `limit`; a limit over the maximum is clamped with a
  notice; an unknown project or status, an ended status or a limit below 1 is a 400 naming key, value and valid options.
- Source: owner's task fanin-653. Test: `internal/api/targeted_reads_test.go` (`TestAC27TaskListFilters`). Mark: CHANGES (new).

**AC-28**
- Given: `GET /api/v1/questions` with `project` and `task`.
- Then: the open questions are narrowed by both; an unknown project or a malformed task id is a 400 naming the key.
- Source: owner's task fanin-653. Test: `internal/api/targeted_reads_test.go` (`TestAC28QuestionFilters`). Mark: CHANGES (new).

**AC-29**
- Given: `GET /api/v1/events/log` with `after`, `type`, `task`, `project` and `limit`.
- Then: a JSON page of the log in seq order, narrowed by the filters, at most `limit` (default `EventLogSize`, clamped
  to `EventLogMax` with a notice), with `next_cursor` (pass it as `after`) while more follow; a bad value is a 400 naming
  key, value and valid options. `GET /api/v1/events` stays the stream.
- Source: owner's task fanin-653. Test: `internal/api/targeted_reads_test.go` (`TestAC29EventLog`). Mark: CHANGES (new).

**AC-30**
- Given: a run with a seeded report token, and each new read.
- Then: no answer holds the token, and the owner token is needed (no token and the run token are 401).
- Source: owner's task fanin-653. Test: `internal/api/targeted_reads_test.go` (`TestAC30NewReadsHideTheTokenAndNeedTheOwner`). Mark: CHANGES (new).

**AC-31**
- Given: a store that cannot be read.
- Then: each new read answers 500 `internal`, never a short or partial answer.
- Source: owner's task fanin-653. Test: `internal/api/targeted_reads_test.go` (`TestAC31NewReadsFailClosed`). Mark: CHANGES (new).

**AC-32**
- Given: the Go client.
- Then: it has a method for each new read.
- Source: owner's task fanin-653. Test: `internal/api/targeted_reads_test.go` (`TestAC32ClientMethods`). Mark: CHANGES (new).

**AC-33**
- Given: the answers of the new reads.
- Then: each validates against its schema in `docs/dev/openapi.yaml`.
- Source: owner's task fanin-653. Test: `internal/api/targeted_reads_test.go` (`TestAC33NewReadsMatchSchemas`). Mark: CHANGES (new).

**AC-34**
- Given: events of several tasks, projects and types in the store.
- Then: `EventsFiltered` narrows by type, task and project, pages after a seq and cuts at the limit; the type and
  task filters read through their index, the project filter walks `seq` in order (events keep no project index,
  SQ-45), and none sorts in a temp B-tree.
- Source: owner's task fanin-653. Test: `internal/store/events_filter_test.go` (`TestAC34EventsFiltered`,
  `TestAC34EventsFilteredUsesIndexes`). Mark: CHANGES (new).

**AC-35**
- Given: more than 50 decisions of several projects and states.
- Then: `GET /api/v1/decisions` returns the newest 50 with `total` of the matches and `next_before`; following it returns the
  rest without a repeat; `project`, `state` and `q` (question, choice, task id, wildcards literal) narrow the matches; a
  bad `state`, `limit` or `before` is a 400 naming the value and what is allowed; `open=true` returns the unsettled ones.
- Source: owner task fanin-1064. Test: `internal/api/decision_routes_test.go` (`TestDecisionsLog`),
  `internal/store/decision_test.go` (`TestDecisionsPageAC35`). Mark: CHANGES (new).

**AC-36**
- Given: a task with decisions in several states, one pending with the review's `fanind-decision-spec` blocker open.
- Then: `GET /api/v1/tasks/{id}` carries `decisions[]` (empty array when none) with `spec_path`, `spec_anchor`, `pr`,
  `resolved_by`, `spec_missing`, and the one-line `decisions_summary`.
- Source: owner task fanin-1064. Test: `internal/api/decision_routes_test.go` (`TestTaskReadDecisions`,
  `TestDecisionsSummary`). Mark: CHANGES (new).

**AC-37**
- Given: 5 or 50 listed open tasks, each with 2,000 events besides its verdict and triage.
- Then: `GET /api/v1/tasks` runs the same number of store queries for both, each further task reads at most 3 database
  pages more, and the body shows the newest verdict and triage class of each task, as its whole event log gives them.
- Source: owner's task fanin-1572. Test: `internal/api/event_reads_test.go` (`TestAC37ListReadsItsEventFactsOnce`,
  `TestAC37ListBodyMatchesTheEventLog`). Mark: CHANGES (new).

**AC-38**
- Given: a snapshot just built, then `GET /api/v1/tasks/{id}/why` for the same cache key.
- Then: why reads no facts of its own; after an event it reads them again, and keeps nothing for the next call.
- Source: owner's task fanin-1572. Test: `internal/api/snapshot_facts_test.go` (`TestAC38WhyUsesTheCachedFacts`).
  Mark: CHANGES (new).

**AC-39**
- Given: 8 concurrent snapshot requests of one cache key.
- Then: one build answers all of them; a failed build gives each its error and is not cached, the next request builds;
  a waiter whose request ends returns while the build runs on; the build also runs on when the request that started it
  ends, and its waiters get the entry.
- Source: owner's task fanin-1572. Test: `internal/api/snapshot_flight_test.go`
  (`TestAC39ConcurrentRequestsBuildOnce`, `TestAC39FailedBuildReachesEveryWaiter`,
  `TestAC39WaiterLeavesWithItsContext`, `TestAC39BuildOutlivesTheRequestThatStartedIt`). Mark: CHANGES (new).
