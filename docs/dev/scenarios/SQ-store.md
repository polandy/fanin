## Store

**SQ-1**
- Each store connection keeps one prepared statement per query text, so a repeated query is parsed once. A query run
  again while its earlier rows are still open, a multi-statement exec and any query past `maxCachedStmts` kept
  statements run unkept, and all answer as before. A statement that does not prepare is an error and is not kept.
  `Close` finalizes the kept statements.
- Source: —. Test: `internal/store/stmtcache_test.go`. Mark: CHANGES (new).

**SQ-2**
- `store.ReadOnly()` opens the database in SQLite read-only mode and never migrates. When the stored schema version
  equals the build's latest migration, `Open` succeeds and the store reads.
- Source: `docs/dev/spec/store.md`. Test: `internal/store/readonly_test.go`. Mark: CHANGES (new).

**SQ-3**
- A read-only `Open` of a database with pending migrations returns `store.ErrSchemaMismatch` naming both versions
  and the fix (start fanind once to migrate); the stored schema version is unchanged.
- Source: `docs/dev/spec/store.md`. Test: `internal/store/readonly_test.go`. Mark: CHANGES (new).

**SQ-4**
- A read-only `Open` of a database with a newer schema than the build knows returns `store.ErrSchemaMismatch`
  (upgrade fanin and fanind together); a database file that does not exist is an error, not a created file.
- Source: `docs/dev/spec/store.md`. Test: `internal/store/readonly_test.go`. Mark: CHANGES (new).

**SQ-5**
- A write through a read-only store returns SQLite's read-only error, wrapped; it is never a silent no-op.
- Source: `docs/dev/spec/store.md`. Test: `internal/store/readonly_test.go`. Mark: CHANGES (new).

**SQ-6**
- The `fanin` CLI opens the store read-only: against a database at schema N-1 a command fails with the schema
  mismatch error and the stored version is still N-1 afterwards.
- Source: `docs/user/operation.md`. Test: `cmd/fanin/store_readonly_test.go`. Mark: CHANGES (new).

**SQ-7**
- Every `store.Open` call under `cmd/fanin` and `internal/doctor` passes `store.ReadOnly()`; fanind is the only caller that migrates.
- Source: `docs/dev/spec/store.md`. Test: `cmd/fanin/store_readonly_test.go`. Mark: CHANGES (new).

**SQ-8**
- `Store.Backup(ctx, dest)` writes a consistent copy with `VACUUM INTO` and checks it with `PRAGMA integrity_check`
  before renaming it to dest. A store with tasks in several states, runs, events, open questions and a decision,
  backed up and opened as a fresh store, reads back every row unchanged.
- Source: `docs/dev/spec/store.md`. Test: `internal/store/backup_test.go`. Mark: CHANGES (new).

**SQ-9**
- A backup that cannot be written (unwritable directory, failed rename) returns an error naming the path and
  leaves no file behind; dest is never half written.
- Source: `docs/dev/spec/store.md`. Test: `internal/store/backup_test.go`. Mark: CHANGES (new).

**SQ-10**
- A migrating `Open` runs `PRAGMA quick_check`; a damaged or non-SQLite file is `store.ErrCorrupt` naming the file
  and the restore section of `docs/user/operation.md`, and fanind does not start.
- Source: `docs/user/operation.md`. Test: `internal/store/backup_test.go`, `cmd/fanind/main_test.go`.
  Mark: CHANGES (new).

**SQ-11**
- Before a migrating `Open` applies pending migrations from version N to M (N > 0) it writes
  `<db>.pre-N-to-M.bak` with `Backup`. When that backup fails, no migration runs, `Open` returns the error and the
  schema version is unchanged. Without pending migrations no backup is written.
- Before the backup the free space of the target directory must cover the database size plus a margin; otherwise
  `Open` returns `ErrMigration` naming both sizes and the fix, writes no backup and runs no migration. After a
  successful migration only the newest two files named exactly `<db>.pre-N-to-M.bak` stay; each deletion is logged, a
  failed one is logged and does not fail `Open`. `fanin doctor` lists the backups and their total size.
- Source: `docs/dev/spec/store.md`. Test: `internal/store/backup_test.go`, `internal/store/backup_rotate_test.go`, `internal/doctor/doctor_test.go`. Mark: CHANGES (new).

**SQ-12**
- `fanin backup` opens the store read-only and writes `fanin-<UTC timestamp>.db` into `--dir`, by default
  `backups/` next to the store file.
- Source: `docs/user/operation.md`. Test: `cmd/fanin/cmd_backup_test.go`. Mark: CHANGES (new).

**SQ-13**
- After a backup, `fanin backup --keep N` (default 7, at least 1) deletes all but the newest N files named
  `fanin-<UTC timestamp>.db` in the directory; every other file is left alone.
- Source: `docs/user/operation.md`. Test: `cmd/fanin/cmd_backup_test.go`. Mark: CHANGES (new).

**SQ-14**
- The test-only option `WithWriteHook` calls its hook before each write transaction commits, with the running write
  count and the op (the store method; a transition lists its event types). An error from the hook rolls the whole
  transaction back and is returned to the caller. The test-only option `WithReadHook` calls its hook before each
  query of the writer connection, with the query text; an error from it fails that read and is returned.
- Source: `docs/dev/spec/store.md`. Test: `internal/store/writehook_test.go`. Mark: CHANGES (new).

**SQ-15**
- `storetest.FailAt(n, err)` fails write n only; `storetest.CrashAt(n)` fails write n and every later one with
  `storetest.ErrCrash`, which the scheduler harness takes as a crash.
- Source: `docs/dev/spec/quality.md`. Test: `internal/storetest/storetest_test.go`. Mark: CHANGES (new).

**SQ-16**
- No non-test source outside the store and `storetest` names `WithWriteHook` or imports `storetest`, so fanind
  never opens its store with a write hook. The same holds for `WithReadHook`.
- Source: `docs/dev/spec/store.md`. Test: `internal/store/nohook_test.go`. Mark: CHANGES (new).

**SQ-17**
- A telemetry write (`heartbeat`, `hook_progress`, `token_usage`) is made in a quiet transaction: it appends no
  event, keeps the event seq and does not signal `Changed`. A quiet transaction refuses an event, a row of an
  unknown kind is `model.ErrUnknownValue`. A headless call's token reading (pick, plan, review, arbiter) is a
  `token_usage` telemetry row with label, model and counts, never an event. Beats of one run and kind on one UTC
  day are one `telemetry_beat` row (`beats` = N, `last_at` = the newest); a beat after midnight UTC opens a new
  row; `LastSeen` is the newest beat across days.
- Source: `docs/dev/spec/store.md`. Test: `internal/store/telemetry_test.go`. Mark: CHANGES (new).

**SQ-18**
- `PruneTelemetry(before)` rolls every telemetry row and beat row older than `before` into `telemetry_daily` (per UTC day:
  the liveness kinds counted per run, `token_usage` summed per project and model) and deletes those rows,
  in one transaction. Newer rows stay; a later pass adds to an existing day. It deletes no event.
- Source: `docs/dev/spec/store.md`. Test: `internal/store/telemetry_test.go`. Mark: CHANGES (new).

**SQ-19**
- A retention pass that fails returns the error and rolls back: every telemetry row stays and no daily sum is
  written.
- Source: `docs/dev/spec/store.md`. Test: `internal/store/telemetry_test.go`. Mark: CHANGES (new).

**SQ-20**
- Migration 0046 moves the `progress` events `hook` and `heartbeat` and every `token_usage` event into `telemetry`
  (time, project, task, run kept; a moved `token_usage` keeps its summary line as `detail`). Every other event stays
  with its seq; the gaps stay and nothing renumbers. Migration 0089 folds the beat rows into `telemetry_beat` per
  run, kind and day and deletes them.
- Source: `docs/dev/spec/store.md`. Test: `internal/store/telemetry_test.go`, `internal/store/budgetcheck_test.go`.
  Mark: CHANGES (new).

**SQ-21**
- The reads the scheduler repeats every step (`ProjectTasks`, `OpenTasks`, `ArmedTimers`, `DueTimers`, `Holds`,
  `AllHolds`, `OpenQuestions`, `Leases`, the event reads `Events`, `TaskEventsAfter`, `EventsAfter`,
  `LastTaskEvents`, `TaskEventsOfType`, `LatestEventsOf`, `ProjectEventsAfter`, `LastTaskEvent`, `LastProjectEvent`,
  `LastEventAt`, `LatestEvents`, `LastEventSeq`, and the `Tx` forms) walk an index in their `ORDER BY` order: none of
  their query plans sorts in a temp B-tree.
- Source: `docs/dev/spec/store.md`. Test: `internal/store/ordered_reads_test.go`. Mark: CHANGES (new).

**SQ-22**
- Given: a writer appending the same observation event (same type and task) 10 000 times in one clock second, each in
  its own transaction with a row write.
- Then: the log holds `model.ObservationEventLimit` (120) of them and one `event_suppressed`; every row write
  commits; `fanin_events_suppressed_total{type}` counts the drops. Each task has its own budget, and the window
  slides on the injected clock.
- Source: owner task fanin-735 (2026-12-07). Test: `internal/store/eventbudget_test.go`,
  `internal/metrics/metrics_test.go`, `internal/sched/drained_test.go` (a test's dropped marker fails it).
  Mark: CHANGES (new).

**SQ-23**
- Then: an observation over the budget appends one `event_suppressed` per (type, task) and window, with attrs
  `suppressed_type` and `dropped` (the drops since the previous one); it raises the event-rate owner notice
  (key `event-rate/<type>`). An `event_suppressed` that fails rolls its transaction back: no row write commits and
  the budget is as before.
- Source: owner task fanin-735 (2026-12-07). Test: `internal/store/eventbudget_test.go`,
  `internal/sched/suppressed_test.go`. Mark: CHANGES (new).

**SQ-24**
- Then: a state-carrying event (`task_state`, `run_state`, `merged`, `question_*`, `hold_*`, daemon types) is never
  suppressed at any rate.
- Source: owner task fanin-735 (2026-12-07). Test: `internal/store/eventbudget_test.go`, `internal/model/event_test.go`.
  Mark: CHANGES (new).

**SQ-25**
- Then: every type of `model.AllEventTypes` is in `model.EventClasses` as state or observation, a daemon type is
  state, and a type missing from the table counts as an observation; a new type in neither class fails the test.
- Source: owner task fanin-735 (2026-12-07). Test: `internal/model/event_test.go`. Mark: CHANGES (new).

**SQ-26**
- `storetest.WriteCount` counts what a store wrote between `Mark` and `Since`: the write transactions by op (through
  `store.WithWriteHook`), the inserted, updated and deleted rows per table, the appended events per type, and
  whether `Changed()` fired. A fresh `Mark` counts nothing.
- Source: `docs/dev/spec/store.md`. Test: `internal/storetest/storetest_test.go`. Mark: CHANGES (new).

**SQ-27**
- A scheduler pass over an unchanged state writes nothing. Four projects whose queued tasks wait for a predecessor,
  slots, the fix lane, an open question, an active PR, a hold and a pause, with running and gating tasks and an
  armed timer of every kind, run to a fixed point; five more full passes with the clock frozen append no event,
  change no row, commit no write transaction and fire no `Changed()`. A failing pass names the event types, tables
  and ops it wrote.
- Source: `docs/dev/spec/store.md`. Test: `internal/sched/idle_pass_test.go`. Mark: CHANGES (new).

**SQ-28**
- An idle hour over the SQ-27 fixture, the clock advanced a minute per pass, writes only the allow-listed periodic
  writes, each with its count: per project and `BaseWatchEvery` one base watch re-arm (a new timer row that disarms
  the old one) and one take and release of the project lock. Past that list it stays within a named bound of events
  and rows per task and hour (zero today); a failure names what it wrote beyond the list.
- Source: `docs/dev/spec/store.md`. Test: `internal/sched/idle_pass_test.go`. Mark: CHANGES (new).

**SQ-29**
- Given: a database file that does not exist yet, and one that exists from an older build.
- Then: the new file is created with `auto_vacuum = INCREMENTAL`, and the writer sets `journal_size_limit` to
  `store.JournalSizeLimit` (64 MB). An older file that could not be compacted (SQ-54) keeps mode 0; a pass
  vacuums nothing in it.
- Source: owner task fanin-738 (2026-12-08). Test: `internal/store/maintain_test.go`. Mark: CHANGES (new).

**SQ-30**
- Given: a read transaction held on another connection while the writer commits.
- Then: `Store.Maintain` runs `wal_checkpoint(TRUNCATE)` on its own connection and reports `Busy` without an error
  and without blocking the store's writes; once the reader ends, the next pass leaves the `-wal` file at size 0.
- Source: owner task fanin-738 (2026-12-08). Test: `internal/store/maintain_test.go`. Mark: CHANGES (new).

**SQ-31**
- Given: a database in incremental mode whose freelist is above `store.VacuumFreelistMin`.
- Then: a pass runs `incremental_vacuum` for at most `store.VacuumPageCap` pages and reports the pages freed; a freelist
  at or below the threshold is left alone.
- Source: owner task fanin-738 (2026-12-08). Test: `internal/store/maintain_test.go`. Mark: CHANGES (new).

**SQ-32**
- Then: the daily retention pass ends with `Store.Maintain` and logs one line with `wal_before`, `wal_after` and
  `pages_freed`. A busy checkpoint or a failure is logged and the pass runs again after `RetentionRetry`; it fails no
  step.
- Source: owner task fanin-738 (2026-12-08). Test: `internal/sched/telemetry_test.go`. Mark: CHANGES (new).

**SQ-33**
- Then: `fanin doctor` names the database's `auto_vacuum` mode in its store-events row, and for mode 0 says to run a
  `VACUUM` once.
- Source: owner task fanin-738 (2026-12-08). Test: `internal/doctor/doctor_test.go`. Mark: CHANGES (new).

**SQ-34**
- `CreateRun` caps the hint at `model.RunHintCap` (8 KiB). The pane tail is no longer in the store (SQ-41); the
  trim of ended tails that migration 0064 marked is gone with the column.
- Source: owner task fanin-740 (2026-12-08), owner task fanin-750 (2026-12-14). Test:
  `internal/store/runtail_test.go`. Mark: CHANGES (new).

**SQ-35**
- A timer that is disarmed, after it fired or because it is no longer wanted, leaves no row in `timers`; only armed
  timers are stored, so `ArmedTimers` and `DueTimers` read the same rows as before. A delete that fails rolls the
  state change it rides in back. Migration 0065 deletes the disarmed rows an older store still holds and drops the
  `disarmed_at` column.
- Source: owner task fanin-741 (2026-12-08). Test: `internal/store/timer_delete_test.go`. Mark: CHANGES (new).

**SQ-36**
- A scheduler pass reads a project's tasks once and their runs in one batched read, not one read of the runs per
  task and per caller. The queries of a liveness read stay the same whatever the number of tasks, so the `-race`
  run of `internal/sched` stays within its 120 s budget.
- Source: red main CI, `internal/sched` timeout (2026-12-08). Test: `internal/sched/read_once_test.go`. Mark: CHANGES (new).

**SQ-37**
- API reads run on a pool of their own. `Store.Reader` answers a `store.Reader` that reads through a second,
  read-only connection pool on the same file (`mode=ro`, `query_only`, `store.ReadPoolConns` = 4 connections);
  fanind hands it to the API for the GET routes, the snapshot and the event stream, while commands and the
  scheduler keep the write connection. A read transaction held open on the pool does not block a write: the write
  commits while the read is still open, a second read on the pool sees it, the held read keeps its snapshot, and the
  Reader's `Changed` fires on the write store's commit.
- Source: owner task fanin-474, arch review E15 (2026-12-10). Test: `internal/store/readpool_test.go`. Mark: CHANGES (new).

**SQ-38**
- Nothing writes through a Reader: its value has no write method, and a raw write on the read pool fails because the
  pool is read-only; the stored row stays as it was.
- Source: owner task fanin-474 (2026-12-10). Test: `internal/store/readpool_test.go`. Mark: CHANGES (new).

**SQ-39**
- The read pool opens and closes with the store: an error opening it fails `Open` and closes what was opened, a
  read-only open of a missing file fails without creating it, and a read on the Reader after `Close` fails.
- Source: owner task fanin-474 (2026-12-10). Test: `internal/store/readpool_test.go`. Mark: CHANGES (new).

**SQ-40**
- A run stores its `hint` only when it differs from its task's prompt (or the prompt capped at `model.RunHintCap`);
  an equal hint is flagged `hint_is_prompt` and reads as the task's prompt, in every run read. An empty hint is not
  equal: it stays empty (no picked hint), also after a prompt edit. A follow-up run reads the same text as its
  predecessor in both cases. A run whose task row is missing reads as `ErrCorrupt`, never as an empty hint. A prompt
  edit copies the old prompt into the hints of the task's flagged runs first. Migration 0086 flags and empties, once after the
  upgrade and in batches of `hintDedupBatch` runs, the hints equal to their task's prompt and keeps different ones.
- Source: owner task fanin-746 (2026-12-14). Test: `internal/store/runhint_test.go`. Mark: CHANGES (new).

**SQ-41**
- A run's pane tail is the file `tail.txt` in its run directory (`runtail`), never a store row. Each pane event that
  carries a tail (a silent stop, a stall, a quota hold) replaces the file atomically, temp file and rename, and writes
  nothing to the store. `runtail.Read` of a missing file or a missing run directory is an empty tail, not an error;
  an unreadable file is an error for the caller. The task read shows the file of each run (capped as in UI-10); without
  a runs directory, or with an unreadable file, the tail is empty and the rest of the task still answers.
- Source: owner task fanin-750 (2026-12-14). Test: `internal/runtail/runtail_test.go`,
  `internal/sched/runtail_test.go`, `internal/api/task_read_test.go`. Mark: NEW.

**SQ-42**
- A half-written temp file next to `tail.txt` is never read: a reader sees the last whole write. A write into a
  missing or unwritable run directory fails, creates no directory, logs `sched: cannot keep the pane tail` and never
  fails the scheduler step: the stop ladder goes on and the run stays live.
- Source: owner task fanin-750 (2026-12-14). Test: `internal/runtail/runtail_test.go`,
  `internal/sched/runtail_test.go`. Mark: NEW.

**SQ-43**
- Migration 0090 drops `runs.tail`. Before it, after the pre-migration backup, `Open` writes the stored tail of every
  live run (a state that is not terminal) whose run directory exists into its `tail.txt`; a run without a directory
  is skipped and none is created. The tails of ended runs go with the column. A run directory that cannot be written
  fails the open with the run and the fix named, and the schema stays at the old version. The store writes no file
  itself: `store.WithTailKeeper` (fanind passes `runtail.Keeper`) does; an open without one fails
  with `ErrNoTailKeeper` while a live run holds a tail and migrates when none does.
- Source: owner task fanin-750 (2026-12-14). Test: `internal/store/runtail_test.go`. Mark: NEW.

**SQ-44**
- A test outside `store` and `storetest` opens its store from the migrated template (`storetest.Open`,
  `storetest.OpenFile`, `storetest.Path`), not by migrating a fresh database with `store.Open`. The test files that
  still call `store.Open` are a baseline that only shrinks: a new file fails, and a baseline file that no longer calls
  it must leave the list. `internal/intake` is off it: migrating per subtest took the package past its 2m timeout
  under `-race -shuffle=on` on a CI runner.
- Source: owner task fanin-1014 (2026-12-15), `docs/dev/guidelines.md` (Race-run speed). Test:
  `internal/storetest/fresh_test.go`. Mark: NEW.

**SQ-45**
- An event row stores `type_id` and `project_id` from the dictionaries `event_types` and `projects`, filled on first
  use, and `run_no`, the run's number within the event's task (0 for none; -1 with the id kept in `event_run_ids`
  when the run id names no run of the task). Every event type, a daemon event without project, task or run, and a
  run id of another task read back as the `model.Event` appended; a type, project or run id no dictionary or run
  holds is `ErrCorrupt`. The table has the indexes (`task_id`, `seq`) and (`type_id`, `seq`); `project_latest` holds
  each project's newest event, kept by the append and repaired after a delete. Every events read of the store
  searches an index or the `seq` key (whole-log counts, the time-window task list and the retention pass excepted),
  and an `ORDER BY seq` read of one type sorts in no temp B-tree. The view `events_v` shows the old column names.
- Source: owner task fanin-752 (2026-12-19), `docs/dev/spec/store.md` (Event rows). Test:
  `internal/store/eventrow_test.go`, `internal/store/tx_test.go`, `internal/store/ordered_reads_test.go`,
  `internal/store/events_filter_test.go`. Mark: NEW.

**SQ-46**
- Migration 0105 and the rebuild after it move the events onto lean rows in batches of `store.EventRebuildBatch`, one
  transaction each with the watermark `event_rebuild.done_seq`. Every `seq` stays, gaps included, and a new event
  gets a seq above the old table's sequence. An `Open` stopped between batches fails, leaves the copied batches and
  the watermark, and a `ReadOnly()` open is `ErrSchemaMismatch`; the next `Open` resumes above the watermark with
  no event lost or doubled, drops `events_old` and runs the maintenance pass.
- Source: owner task fanin-752 (2026-12-19), `docs/dev/spec/store.md` (Event rows). Test:
  `internal/store/eventrow_test.go`. Mark: NEW.

**SQ-47**
- `TokenTotals` reads `token_usage_daily`, the per-UTC-day rollup of the token ledger that triggers on `token_usage` keep
  exact, and its output equals the sum over every ledger row: for a fixture over several days, a worker row that grows
  after it was first written (also across midnight UTC), a rewritten or deleted row and an unpriced row. A rollup write
  that fails fails the ledger write too, and the ledger keeps the earlier rows only. Migration 0106 backfills the rollup
  from the existing ledger.
- Source: owner task fanin-859 (2026-12-12). Test: `internal/store/usage_daily_test.go`. Mark: NEW.

**SQ-48**
- A read by task and type (`LatestEventsOf`, `LastTaskEvent`, `Tx.LastTaskEvent`, `TaskEventsOfType`,
  `Tx.TaskEventsOfType`, `NudgeCounts`, `Tx.QueuedBy`) searches `events_task_type` (`task_id`, `type_id`, `seq`) with
  no scan and no temp B-tree (`NudgeCounts` groups in one). `LatestEventsOf` of 20 tasks reads at most 3 pages more
  per task with 5,000 other events each than with 10; `LastTaskEvent` of a type the task lacks reads at most 8 pages.
  A store from before the migration gains the index and reads the same events.
- Source: owner task fanin-1570 (2026-12-23), `docs/dev/spec/store.md` (Event rows). Test:
  `internal/store/typeindex_test.go`. Mark: NEW.

**SQ-49**
- With `WithPageCount()`, `PageReads` rises on a read of the writer, of `Reader()` and on `UpdateStats`; without the
  option it is 0. A driver connection without `sqlite.DBStatus` fails `Open` with `ErrNoPageCount`, naming the
  connection.
- Source: owner task fanin-1570 (2026-12-23), `docs/dev/spec/store.md` (Transactions). Test:
  `internal/store/typeindex_test.go`. Mark: NEW.

**SQ-50**
- A `Transition` whose `fn` writes nothing, only reads, or updates no row leaves `WriteCount` and the `Changed` channel
  as they were; one that inserts a row closes the channel and adds 1. One whose only event the write budget dropped is
  silent too, and the drop still counts in `SuppressedCounts`. A change count that cannot be read rolls the
  transition back and is returned.
- Source: owner task fanin-1571 (2026-12-23), `docs/dev/spec/store.md` (Feed for the API). Test:
  `internal/store/idlecommit_test.go`, `internal/sched/drained_test.go` (the harness wakes the loop past the budget).
  Mark: NEW.

**SQ-51**
- Given: a ci hold that names a working fix task and an expedited fix-lane task that is ready but has no lane slot.
- Then: the loop parks. The log holds one `hold_passed`; one post to the loop makes exactly one step, which opens no
  transaction and leaves `WriteCount`; a real write wakes the loop again. A `hold_passed` that cannot be read is an
  error naming the task and the hold, and nothing is written.
- Source: owner task fanin-1571 (2026-12-23), `docs/dev/spec/sched-reactor.md` (step loop). Test:
  `internal/sched/idle_hold_test.go`. Mark: NEW.

**SQ-52**
- Given: projects that a stop hold keeps idle, each with an open task, a start now lane task and ended ones.
- Then: a step on an unchanged store runs at most one `ProjectTasks`, one `RunsOf` and one `EndedTaskSlots` per
  project and one `StartNowTasks` in all, with 2 and with 6 projects, with 10 and with 500 tasks; a second step on the
  same store runs none. Every pick of a step shares that read.
- A write between two phases is seen by the next reader: a new task, a start now mark and the slot of an ended task's
  run. An unreadable read holds the project, or fails the step, keeps nothing, and the retry reads again. A read of the
  open PRs off the loop makes its own read.
- Source: owner task fanin-1573 (2026-12-23), `docs/dev/spec/sched-reactor.md` (step loop). Test:
  `internal/sched/read_once_test.go`. Mark: NEW.

**SQ-53**
- Given: a store before migration 0122 whose tasks hold runs of equal `queue_waiting` events.
- Then: the migration deletes an event whose kind and text equal the task's `queue_waiting` event before it. Every
  change, the newest one per task with its time, other event types and other tasks stay. The task facts, `project_latest`
  and the next seq are as before; `event_run_ids` loses the rows of the deleted events. A failure rolls all of it back.
- Source: owner hotfix (2026-12-24), `docs/dev/spec/store.md` (Retention). Test:
  `internal/store/queue_wait_coalesce_test.go`. Mark: NEW.

**SQ-54**
- Given: a store file with `auto_vacuum` mode 0, opened for writing.
- Then: `Open` compacts it once into incremental mode: the file is smaller, every row and the rowid order stay, and one
  line `store: compacted` is logged. The next open, an incremental file and a read-only open do nothing.
- Too little free space or an unreadable probe logs `store: compaction skipped`, a failed statement `store: compaction
  failed`; the store opens in mode 0. A canceled context is an error.
- Source: owner hotfix (2026-12-24), `docs/dev/spec/store.md` (Database). Test: `internal/store/compact_test.go`.
  Mark: NEW.

**SQ-55**
- Given: a store with pending migrations and `auto_vacuum` mode 0, as the new `fanin doctor` finds it before a deploy
  restarts `fanind`.
- Then: doctor opens it read-only and leaves the file, its schema version and its rows as they are, writes no backup and
  compacts nothing. The `store` row is a `warn` naming both versions, `store-events` and `store-archive` are a `skip`,
  and no row fails. A newer schema and a damaged file stay a FAIL.
- Source: owner hotfix (2026-12-24), `docs/dev/spec/store.md` (Migrations). Test: `internal/doctor/doctor_test.go`.
  Mark: NEW.

**SQ-56**
- Given: an owner setting (scope `global` or a project, key, value) set, replaced, read, dropped and listed, also after
  the store is reopened.
- Then: a newer value replaces the old one and carries the transaction time, the list is ordered by scope and key, and a
  drop removes only its row; a missing row is "not found" on a read and no error on a drop. An empty scope, key or value
  is `ErrInvalid` and stores nothing; a failed read is an error, never "not found".
- Source: `docs/dev/spec/autopilot.md` (Owner settings). Test: `internal/store/owner_setting_test.go`. Mark: NEW.

**SQ-57**
- Given: a store of an older fanind that holds rows of the retired load keeper: a `host_load` of a task and a
  `host_idle` as a daemon event, each with the attrs that build wrote.
- Then: `EventsAfter` returns the row with its attrs and the ordinary event appended after it, `Events` reads the one
  with a task, and `LatestEvents` reads the row while it is its project's newest; neither row is `ErrCorrupt` and no
  read that meets it fails as a whole.
- Source: owner review (2027-01-02), `docs/dev/spec/store.md` (Event rows). Test:
  `internal/store/retired_events_test.go`. Mark: NEW.
