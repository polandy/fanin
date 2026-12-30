# Store

Status: implemented in `internal/store`. Decision: [concept D3](../concept.md#d3-sqlite-is-the-single-source-of-truth),
tags C-STORE and C-LOCK.

## Database

- One SQLite file, opened with `store.Open(ctx, path, clock)` through `modernc.org/sqlite` (pure Go).
- Pragmas on every connection: `journal_mode=WAL`, `busy_timeout` = `store.BusyTimeout` (5 s), `foreign_keys=ON`.
  Write transactions start with `BEGIN IMMEDIATE`, so two writers never deadlock on a lock upgrade.
- `Open` refuses a file whose journal mode does not become `wal` (for example on a file system without shared
  memory), and a path with `?` or `#`.
- The store holds one connection; `fanind` is the only writer. Inside `Transition`, read and write through the
  `Tx` only: a `Store` method called there waits for the connection the transaction holds.
- API reads run on a pool of their own (SQ-37 to SQ-39). After migrating, `Open` opens the same file a second
  time as a `ReadOnly()` store (`mode=ro`, `query_only`) with up to `store.ReadPoolConns` (4) connections; an
  error there fails `Open` and closes the rest, and `Close` closes the pool with the store. `Store.Reader` answers
  it as a `store.Reader`, the read methods the API needs plus `Changed`, which follows the write store's commits.
  `fanind` hands it to `api.Config.Source`, so the GET routes, the snapshot and the event stream never wait for the
  scheduler's write connection and the other way round: WAL lets a read transaction stay open while a write
  commits. The Reader's value has no write method, and a raw write on the pool fails read-only. Commands and the
  scheduler keep the write store. A `ReadOnly()` store opened on its own (the CLI) uses the same pool size.
- Each connection keeps one prepared statement per query text, up to `maxCachedStmts` (256), and finalizes them on
  close (SQ-1): parsing the SQL was half the CPU of a query. A query run again while its earlier rows are open, a
  multi-statement exec and queries past the bound are prepared for that run only.
- The reads the scheduler repeats every step have an index in their `ORDER BY` order (0050, SQ-21), so SQLite walks
  the index instead of sorting into a temp B-tree, which allocates every row (`docs/dev/guidelines.md`, Race-run
  speed). A new per-step read with an `ORDER BY` gets such an index and joins `TestOrderedReads`, which covers the
  per-step event reads on the lean rows too (see Event rows).
- The writer sets `journal_size_limit` to `store.JournalSizeLimit` (64 MB), so a checkpoint that completes cuts the
  WAL file back. A database created by this build gets `auto_vacuum = INCREMENTAL`; an older file (mode 0) is
  rewritten into it once, as the last step of a writable `Open` (`compactOnce`: checkpoint, `VACUUM`, checkpoint; SQ-54). It
  needs `CompactSpaceFactor` (2) times the file size plus `BackupMarginBytes` free; too little space, an unreadable
  probe or a failed statement is a warning, the file stays in mode 0 and the next start tries again.
  `Store.AutoVacuum` reports the mode, `fanin doctor` shows it (SQ-33).
- Times are stored as Unix nanoseconds in UTC; `0` means unset. They come from the injected `clock.Clock`, never
  from the wall clock.

## Migrations

- Embedded from `internal/store/migrations/NNNN_slug.sql`, numbered from `0001` without gaps.
- `schema_migrations` records every applied version. `Open` applies the pending ones in order, each in its own
  transaction: a failed migration rolls back completely, keeps the earlier ones and fails `Open` with
  `store.ErrMigration`.
- A database with a higher version than the build knows is refused (`ErrMigration`): an older `fanind` never
  writes to a newer schema.
- Only `fanind` migrates. `store.ReadOnly()` opens SQLite with `mode=ro` and `query_only`, never runs the migration
  step and wants the stored version to equal the build's latest migration; an older or a newer schema returns
  `store.ErrSchemaMismatch` with both versions and the fix (SQ-2 to SQ-5). Every `store.Open` under `cmd/fanin`
  and `internal/doctor` passes it (SQ-6, SQ-7), so a newer CLI never migrates the database of an older running `fanind`. A write through
  such a store fails with SQLite's read-only error. An older schema is `store.ErrSchemaOlder`, an `ErrSchemaMismatch`:
  `fanin doctor` warns about it, because a deploy runs the new doctor before the restart (SQ-55).
- Two files with the same number fail `Open` and the CI test `TestMigrationsAreSequential`, naming both: parallel PRs pick the same next number without a git conflict, so renumber the later one after merging `origin/main`.
- A migration is never edited after it shipped; a change is a new file.
- Before a migrating `Open` applies pending migrations from version N > 0 to M, it writes
  `<path>.pre-N-to-M.bak` with `Backup`. When that fails, no migration runs and `Open` returns the error wrapped in
  `ErrMigration` (SQ-11). A fresh database (version 0) and a current one write no backup.
- Before `Backup` the free space of the target directory (an injected probe, `statfs` by default) must cover the
  database size plus `store.BackupMarginBytes` (64 MiB). Otherwise `Open` returns `ErrMigration` naming the needed
  and the free bytes and the directory; no backup is written and no migration runs. An unreadable probe is the same error.
- After a successful migration `Open` keeps the newest `store.MigrationBackupsKept` (2) files named exactly
  `<path>.pre-N-to-M.bak` (ordered by M, then N) and deletes older ones, logging each deletion. A failed deletion is
  logged as a warning and never fails `Open`. Files with any other name are never touched.

## Backup and integrity

- `Store.Backup(ctx, dest)` runs `VACUUM INTO` an empty temp file in dest's directory, checks the copy with
  `PRAGMA integrity_check` through its own `immutable=1` connection, syncs it, renames it to dest and syncs the
  directory. Any failure removes the temp file and returns a wrapped error; dest is never half written (SQ-8,
  SQ-9). It works on a `ReadOnly()` store: `query_only` blocks `VACUUM INTO`, so `Backup` lifts it on its pinned
  connection for the copy only and sets it back; `mode=ro` still keeps the database itself unwritable.
- A migrating `Open` runs `PRAGMA quick_check` after the journal-mode check and before migrating. Anything but `ok`,
  and a file SQLite reports as `SQLITE_CORRUPT` or `SQLITE_NOTADB`, is `store.ErrCorrupt` naming the file and
  `store.RestoreDoc` (`docs/user/operation.md#backup-and-restore`); `fanind` does not start (SQ-10).
- `fanin backup [--dir DIR] [--keep N]` (`cmd/fanin/cmd_backup.go`) opens the store read-only and writes
  `fanin-<UTC time>.db` (`20060102T150405Z`) into DIR, by default `backups/` next to the store (SQ-12). It then deletes
  all but the newest N (default 7) files whose name matches exactly that pattern (SQ-13).
  `deploy/systemd/fanin-backup.{service,timer}` run it daily.

## Tables

| Table | Key | Holds |
|---|---|---|
| `tasks` | `id` | `model.Task`; `host` (0121 and 0123, LD-14) is the host the task keeps ([kept host](kept-host.md#the-kept-host)), `local` written out, empty while none is chosen: `Tx.PlaceTask` sets it, releasing the last open `worktree` and `local_branch` row clears it, every read but `readTask` in a transition has it; `lane` (0104, CH-64 to CH-66) is the task's lane in a `serial_parallel: lanes` project, empty elsewhere: `Tx.CreateTask` writes it apart from the insert and `Tx.SetTaskLane` re-sets it; `Store.Task`, `ProjectTasks` and `OpenTasks` read it after `taskColumns` (`currentColumns`), while `readTask` in a transition leaves it out, so a store at an older schema still reads its tasks there (`Tx.TaskLane` reads it alone); `start_now` (0100, CH-63) is 1 while the owner's start now stands: `Tx.SetTaskStartNow` sets it, any state change but to `queued` clears it, and `Store.StartNowTasks` reads it apart from `taskColumns` (as `phase`), so a store at an older schema still reads its tasks; `phase` (0098, RP-45 to RP-50) is the task's `model.TaskPhase`, empty until the scheduler's first start backfills it; a write whose change of it the transition table does not list fails with `model.ErrPhaseTransition`, and `Store.TaskPhases` reads it with the state for the restart (see [model](model.md#task-phases)); `after_ids` is a JSON array, `worker_kind` (0003) the owner's worker kind or empty; `revision` (0008) counts the row's writes; `branch` and `pr` (0010) are the branch and PR the task continues, empty and 0 for none; `priority` (0014) is `high` or `normal` (CH-6); `labels` (JSON array) and `upgrade` (0024) feed the model rules, `chosen_model` and `model_rule` (0024) are the model a run started with and the rule that chose it (MC-5) |
| `queue_revisions` | `project` | `revision` (0079) of the project's queue: triggers on `tasks` bump it on an insert or delete of a queued or paused task and on a change of `state`, `rank`, `priority`, `fix_lane`, `after_ids` or `project` of a task that is or was queued or paused, whatever code wrote it; a project without a row is at 0. `QueueRevision` reads it, `Tx.QueueOrder` lists the queued and paused tasks by rank (SCENARIOS OA-61) |
| `runs` | `id`, unique (`task_id`, `number`) | `model.Run` with its budget columns; `result` is the JSON report or empty; host, agent, workspace, tab and pane (0004, `Tx.SetRunWorker`); `context_pct`, the ladder counts `footer_waits`, `continue_nudges`, `secure_nudges`, the `hint` and `hint_is_prompt` (0086; the `hint` is empty and the flag set when it equals the task's prompt, SQ-40); the pane `tail` (0005) was dropped by 0090 (SQ-43), the tail is the file `tail.txt` of the run directory (SQ-41); `seen_input`, `seen_output`, the last counted status-line snapshot (0006); `runtime`, the terminal runtime the run started in, empty for herdr (0020, HC-17); `billable_tokens`, `compactions`, `compacting` (0028, AW-37, AW-38); the `hint` is capped at `model.RunHintCap` (SQ-34, see Retention); the run facts (0071, RP-32): `result_seq` and `state_seq` (its newest `result_reported` and `run_state`), `progress` (its newest `progress` detail), `verify_outcome` (its newest verify note's outcome, AW-56), written by `Tx.AppendEvent`; `late_seq` and `late_decided_seq` (0096, OA-89): the newest late result event and decision of the run |
| `run_progress` | `run_id` | the progress record of a run (0091, OB-15): `at` and `note` of its newest note, `verify_step`, `verify_failed_step` and `verify_outcome` (the fold of its verify notes, like the task's), `notes` (every note counted) and `recent` (JSON: the newest `ProgressNotesKept` notes with their time); `Tx.NoteProgress` upserts it and folds a verify note into the task's `task_loop` verify facts, appending no event, so `Store.Quiet` may write it. It is not pruned: one small row per run |
| `confirmations` | `id` (autoincrement; shown as `cf-<id>`), index (`status`, `requested_at`) | a go or cancel waiting for the confirm token (0094, SCENARIOS OA-68): `action` (`go`, `cancel`), `task_id`, `requested_at`, `expires_at`, `status` (`pending`, `approved`, `denied`, `expired`), `reason` (the cancel's), `replacement`, `cascade`, `closed_reason`; 0125 (UT-1) adds `requested_by` (default `api`), `approves_now`, and the nullable `reminded_at` and `dismissed_at`. `Tx.AddConfirmation` stores a pending row and appends `confirmation_requested` (the same open request returns its row unchanged, with `Created` false), `Tx.Confirmation` reads one (`ErrNotFound` for an unknown id), `Tx.CloseConfirmation` moves a pending row once and appends `confirmation_closed` (`ErrNotPending` otherwise), `Store.Confirmations(status)` lists newest first, at most 100, a pending row past `expires_at` as `expired`. `Store.ShownConfirmations`, `Store.DueConfirmationReminders`, `Tx.DismissConfirmation` and `Tx.MarkConfirmationReminded` follow [owner](owner.md#confirmation-of-go-and-cancel). Rows are never deleted |
| `events` | `seq` (autoincrement) | the append-only `model.Event` log, as lean rows since 0105 (see Event rows): `type_id` and `project_id` name rows of `event_types` and `projects`, `run_no` is the run's number within the task (0 none, -1 kept in `event_run_ids`); `task_id` is empty for project events; `from_state` and `to_state` (0018) are the states a `task_state` event moves its task between, empty on every other event and on rows written before; `actor` (0029) is who ran the command that appended it, empty for events the daemon appends itself; `attrs` (0030) the typed attributes of the event as sorted-key JSON, empty for none (SCENARIOS EA-1, `model.Attrs`) |
| `lane_slots` | `task_id`, index (`project`, `lane`) | the recorded occupants of a project's lanes (0111, SCENARIOS FX-4): `project`, `lane` (`fix`, `model.LaneFix`), `since`. `Tx.TakeLaneSlot` records one in the transaction that starts the task's run (a held slot stays), `Tx.setTaskState` deletes it in every move to a state `model.LeavesLane` names, `Tx.ReleaseLaneSlot` frees it for the invariant check; `Store.LaneOccupants` and `LaneOccupantsByProject` read them. 0111 recorded every running or gating fix-lane task |
| `queue_wait_at` | (`task_id`, `kind`) | when each wait kind of a queued task was last recorded (0112, SCENARIOS SF-31): `project`, `at`; written with the `queue_wait` row by `Tx.RecordQueueWait`, pruned with it, read by `Store.RecentQueueWaits` |
| `scope_self_widened` | (`task_id`, `path`) | the files fanind added to a task's `allowed_paths` on its own (0051); `seq` (0115) is the task's newest event when the file was added, which the cap per fix round counts by (SC-39) |
| `project_locks` | `project` | holder, `acquired_at`, `expires_at` |
| `merge_turns` | `task_id`, unique (`project`, `position`) | the place of a gating task in its project's merge line (0124, SCENARIOS MG-44 to MG-50; [sched](sched-merge.md#merge-line-mg-44-to-mg-50)): `position`, `entered_at`, `turn_since` (NULL without the turn), `parked`, `synced_head` (the head of the last catch-up), `head`, `config` and `go` (what the merge was approved with: the PR head, the fingerprint of the project config, and whether the owner's go was given for that head, MG-50). `Tx.EnterMergeLine`, `ApproveMergeTurn`, `TakeMergeTurn`, `ParkMergeTurn`, `RequeueMergeTurn` and `SyncMergeTurn` write it, `Store.MergeTurns` reads every line; the trigger `merge_turns_leave` deletes the row when the task leaves `gating` |
| `holds` | `id` | `model.Hold`; `lifted_at = 0` while active; `base_sha` (0025) is the base head a ci hold opened for, `Store.LastCIBase` reads the newest, `Tx.SetHoldFix` re-points a ci hold (MG-8) |
| `bot_holds` | (`project`, `pr`) | the auto-merge setting fanind switched off on a bot PR for a ci or release hold (0113, SCENARIOS MG-38): `method`, `subject` and `body` (NULL when the setting had none), `held_at`; written by `Tx.SaveBotHold` before the forge call, deleted by `Tx.DropBotHold` once restored, read by `Store.BotHolds` |
| `owner_settings` | (`scope`, `key`) | a setting the owner changed ([autopilot](autopilot.md#owner-settings), 0126, SCENARIOS SQ-56): `scope` is `global` (`store.OwnerScopeGlobal`) or a project, `value` is opaque text whose meaning belongs to the package that owns `key`, `set_at`; written by `Tx.SetOwnerSetting` (an empty `scope`, `key` or `value` is `ErrInvalid`), deleted by `Tx.DropOwnerSetting`, read by `Tx.OwnerSetting`, `Store.OwnerSetting` and `Store.OwnerSettings` (by `scope`, `key`) |
| `timers` | `id` | project, task, kind, `due_at`; armed timers only: `Tx.DisarmTimer` deletes the row (0065, SQ-35) |
| `owner_questions` | `id` | `model.OwnerQuestion`; `cause` (0114) is the `model.StopCause` the task stops for ([autopilot](autopilot.md#stop-causes)); an unknown value is a corrupt row; `widen_paths` (0040) is the JSON list a `scope` question widens the task by; `options` is JSON, `kind` and `allow_text` (0002), `answered_at = 0` while open; `task_revision` (0008) the task's revision when it was asked; `answered_by` (0021) who closed it: `owner`, `pane` or `fanin`, empty for rows answered before; `head` (0099) the PR head a `gated` question was asked for (its `Go` binds to it, MG-34) or whose files a `scope` question fanind raised is about (`Leave as is` covers only that head, SC-6), empty for other kinds; `SetRunState` to a terminal state closes the run's open `tool` questions with `worker ended: run <id> is <state>` (`store.RunEndedAnswer`), answered by `fanin` |
| `project_pauses` | `project` | pause flag, `requested_at` (0002); `consumed_at` (0011) once a worker start consumed it (see Pause); `resume_at` (0060) is the deadline of a pause with an expiry, NULL for none (FP-13) |
| `suspect_tests` | `rowid`, index (`project`, `test`, `reported_at`) | `model.SuspectTest` (0015): one row per `verify_red_outside_diff` report, `fix_task` the fix task it queued or empty; `Tx.AddSuspectTest` appends the `suspect_test` event (BR-2) |
| `suspect_waits` | (`task_id`, `test`), index (`project`, `test`) | a task paused on a suspect test until its fix task merges (0026): `waited_at`; `Tx.AddSuspectWait` appends `suspect_wait`, `SuspectWaiters` and `DropSuspectWait` read and clear it (BR-6) |
| `leases` | (`task_id`, `kind`) | an activity lease of a task (0019, see Leases): project, `kind` (`model.LeaseKind`), `token`, `subject`, `taken_at`, `expires_at` |
| `event_cursors` | `project` | the scheduler's event cursor of a project (0023, SCENARIOS FP-10): `seq`, the last store event the project applied or skipped |
| `event_types`, `projects` | `id` | the dictionaries of the event row (0105): `name` is unique; a name gets its row on first use and its id never changes |
| `event_run_ids` | `seq` | the run id of an event whose run names no run of the event's own task (0105) |
| `project_latest` | `project_id` | the `seq` of each project's newest event (0105), kept by the append and repaired by the retention pass |
| `task_loop` | `task_id` | the scheduler's resume state of an open task (0012, see Restart): `gate_state` (JSON the store does not read), `gate_phase`, `review_head`, `go_stands`, `ready_head` and `go_head` (0013), `asked_head` (0124, the head the owner is asked about), `review_fail_head` and `review_fails` (0017, the failed review runs on that head), `repairs` (0031, JSON: the reconcile repairs per reason, WD-16), `updated_at`; and the decision facts (0069, RP-29 to RP-31): `has_loop` (the row holds a loop state; `CreateTask` inserts a facts-only row with 0, `DropLoopState` replaces the row with one), `verdict_seq`, `verdict_detail` and `verdict_at` (the newest `gate_verdict`), `review_rounds` (the `review_result` count), `nudges` (JSON: `worker_nudged` count per detail), `reported_runs` (JSON: the runs with a `result_reported` after the last `task_state`, which clears it); the restart facts (0071, RP-32 to RP-36): `asked_seq` (the newest `result_reported` or `gate_retried`), `go_seq` (the newest `owner_go`) and `owner_go_head` (0102, RP-51: the head that go named, empty when none; backfilled from the event's attrs), `merged_head`, `hook_starts`, `hook_status` and `hook_detail` (since the last `merged`), `verify_step`, `failed_step` and `failed_outcome` (the verify progress fold), `run_errors` (JSON: the newest `RunErrorsKept` run errors); the counts of 0096 (OA-89, OA-90): `auto_answers` (the `auto_answered` events) and `arbiter_rulings` (the `arbiter_ruled` ones). `Tx.AppendEvent` updates them with the event; the migrations backfilled them once from the events. The loop state's `Merging` and `Held` have no column (0103 dropped `merging` and `held`, RP-52): `SetLoopState` hands them to the phase its transaction derives (`merging`, `merge_locked`), and every read of a loop state (`LoopStates`, the phase derivation) gives them back from `tasks.phase`; without a phaser they are not kept. 0103 wrote the phase the two columns gave into every `gating` task (`merging` first, then `merge_locked`) and cleared a stored `merging` or `merge_locked` they did not give, for the scheduler's start to derive again; the held merge's detail stays on its `merge_held` event only |
| `ci_heads` | `id`, unique (`project`, `head`) | one PR head the gate read checks on (0088, SCENARIOS CI-1): task, PR, `branch` (`pr`; `main` is reserved), each stored once instead of on every run; the fold deletes a head without runs |
| `ci_checks` | `id`, unique `name` | one check name (0088); never deleted |
| `ci_runs` | (`head_id`, `check_id`, `finished_at`) `WITHOUT ROWID`, index `finished_at` | one completed check run of a PR head inside the detail window (0037, 0088, SCENARIOS CI-1 to CI-3): start, finish, duration, `conclusion` and red-CI `reason` as the small integer codes of `internal/model` (`model.CIConclusionCode`, `model.CIReasonCode`; an unknown stored code is an error), `flake` (a green run after a red one of the same check on the same head). `Tx.RecordCI` writes it from the PR the gate already read, `Store.CIRuns` reads it; no log content is kept |
| `ci_daily` | (`day`, `project`, `check_id`, `conclusion`, `reason`) `WITHOUT ROWID`, index (`project`, `day`) | the runs of one UTC day folded out of `ci_runs` (0088, SCENARIOS CI-5): `runs`, `flakes`, `duration_sum_ns`. `Tx.RecordCI` folds, `Store.CIDaily` reads it |
| `resources` | `id`, unique (`kind`, `locator`), partial index on the open rows | an external resource fanind creates (0045, SCENARIOS SW-6): `kind` (`model.ResourceKind`: `worktree`, `review_worktree`, `pane`, `local_branch`, `run_dir`), `locator`, project, task, run, `created_at`, `released_at` (NULL while open), `last_error` (`dirty` for a kept dirty worktree). `RegisterResource` inserts it before the creation and reopens a known locator, `ReleaseResource` (by id) and `ReleaseResourceAt` (by kind and locator) release it, `OpenResources` and `ResourceCounts` read the open ones, `Tx.MarkResource` sets `last_error` and returns the one before |
| `verify_runs` | `id` (autoincrement), indexes (`project`, `created_at`, `id`) and (`task_id`, `created_at`, `id`) | one verify run of a PR head (0067, SCENARIOS VU-4 to VU-9): project, task, run, PR, head, `base_sha`, `verdict` (`pass`, `fail`, `skill_broken`), `features` (JSON list of `model.FeatureResult`, `[]` for none), `evidence_dir` (empty when no run was needed), `created_at`. `Store.RecordVerifyRun` writes it; `VerifyRunsByProject`, `VerifyRunsByTask`, `VerifyRunsByFeature` and `VerifyRunsByRun` (an empty run is `ErrInvalid`; VU-19) read it newest first, at most `model.VerifyRunsMax` (200) rows, a limit below 1 is `ErrInvalid`. `EvidenceGone` is set at read time when `evidence_dir` no longer exists (swept, SW-4) and is not stored. A record only, never the source of the feature map; rows are kept |
| `number_reservations` | (`project`, `series`, `number`), index `task_id` | a number of a numbered series a task reserved through `fanin_reserve` (0080, SCENARIOS CH-48 to CH-51): `task_id`, `created_at`. `Tx.ReserveNumber` inserts the lowest free number above the base's highest; `Tx.ClaimNumber` answers a number the task already holds above it first (CH-102 to CH-105); `SetTaskState` to `done` or `canceled` deletes the task's rows; `Reservations` and `PRReservations` read them |
| `learn_entries` | `id`, index (`project`, `cause`) | one entry of a project's lessons memory (0081, SCENARIOS RC-7 to RC-13): `cause`, `rule`, `why`, `bad`, `good`, `trigger`, `check_cmd` (empty for none), provenance `task_id`, `pr`, `merged_at`, `hits`, `last_hit_at`. `Tx.AddLearnEntry` inserts with one hit, `Tx.StrengthenLearnEntry` counts a hit and fills empty fields, `DeleteLearnEntry` removes one (an unknown one is `ErrNotFound`), `LearnEntries` reads them |
| `learn_counts` | (`project`, `outcome`) | what the lessons memory did with the lessons it was given (0081, RC-8, RC-14): `n` per `model.LearnOutcome`; `Tx.CountLearn` adds, `LearnCounts` reads |
| `learn_tasks` | `task_id`, index (`project`, `cause`) | one learn task fanind queued for a recurring red cause (0082, SCENARIOS LR-1, LR-5, LR-9): `cause`, the `count`, `threshold` and `window_seconds` that queued it, `dropped` evidence excerpts, `created_at`, `merge_commit` and `merged_at` (empty and 0 until the merge). `Tx.CreateLearn` inserts, `Tx.MarkLearnMerged` records the merge, `LearnOf`, `LearnRows` and `PRLearnCause` read; spec `learn.md` |
| `explore_runs` | `id`, index (`project`, `id`) | one explore run of a project (0087, SCENARIOS EX-15, EX-24): `started_at`, `finished_at` (0 while running), `status` (`store.ExploreRunRunning`, `ExploreRunFinished`, `ExploreRunErrored`), `seed`, `tool_version`, `duration_ns`, `exit_reason`, `artifact_dir`. `Tx.StartExploreRun` inserts a running row, `Tx.FinishExploreRun` ends it once (finished or errored, else `ErrInvalid` or `ErrNotFound`), `Store.LastExploreRun` reads the newest of a project (none is `ErrNotFound`) |
| `explore_findings` | `id`, unique (`project`, `fingerprint`) | one finding of a project (0087, SCENARIOS EX-11 to EX-13; spec `explore.md`): `run_id` (first sight), `last_run_id`, `property`, `trace_path`, `screenshots` (JSON list), `repro_cmd`, `status` (`store.FindingNew`, `FindingConfirmed`, `FindingIgnored`), `task_id` (empty while none), `first_seen`, `last_seen`, `seen_count`. `Tx.UpsertExploreFinding` inserts as `new` or, for a known fingerprint, only moves `last_seen`, `last_run_id` and `seen_count` (first_seen, status, task and trace stay); `Tx.SetFindingTask` and `Tx.SetFindingStatus` change one (unknown is `ErrNotFound`), `Store.ListFindings` reads a project's, last seen first |
| `formal_results` | (`run_id`, `area`), index (`project`, `area`, `checked_at`) | the formal-verification result of a run per area (0084, SCENARIOS FV-12): outcome, tool, version, bounds, counterexample and state graph JSON (capped, `ErrFormalTooLarge`), sync commit, head sha, `checked_at`. `Tx.RecordFormalResult` writes, `FormalResultsByRun` and `FormalResultsByProject` (latest per area) read |
| `task_gate` | `task_id` | the last gate reading of a task with the phase it gives (0093, SCENARIOS GH-84 to GH-87; spec [gate](gate.md#gate-phase-scenarios-gh-84-to-gh-90)): `head`, `gate_phase` (a `model.GatePhase`), `since` (when that phase began), `read_at`, `reading` (JSON of `model.GateReading`: the four conditions, open and failed checks, the CI start). `Tx.SetGateRecord` replaces it; the scheduler writes it only when a read changes the reading, and `since` only when the phase changes. `Store.GateRecord` and `Store.GateRecordsOf` read it; a reading that is not JSON is `ErrCorrupt`. The row stays when the task leaves `gating`; only a gating task shows it. Not to be confused with `task_loop.gate_phase`, the gate work in flight of the resume state |
| `task_facts` | `task_id` | the derived facts of a task ([stats](stats.md)); `touch_actors` (0120) is the JSON map of its touches by actor kind; a derived row without a touch holds `null`, a row not rewritten since 0120 holds `{}`, and both read as none; a value that is not JSON is `ErrCorrupt` |
| `run_stacks` | `run_id`, indexes (`project`, `ended`) and `task_id` | a run whose branch builds on the open PR of another task (0116, CH-78): the predecessor `on_task` with its `branch` and `pr`, the predecessor heads (`synced_head` the branch holds, `head` the newest known, `told_head` the newest compared with the run's files, `sent_back_head` the one a done report was sent back for, `done_head` the one a report was accepted at) and `ended` (`landed`, `conflict`, `orphaned`, empty while active). The task's next run takes an active relation over with `done_head` emptied; it is archived with its run |
| `task_tombstones` | `id`, index `project` | what stays live of an archived task (0107, OB-43): project, title, state, PR, `superseded_by`, `after_ids`, `created_at`, `finished_at`, `archived_at`, `archive_file`, `origin` (0117, SF-88; empty = not recorded); the trigger `tasks_archived_id` refuses a task insert with an archived id. See [Archive](#archive) |
| `ci_reverts` | (`project`, `pr`) | a PR titled `Revert "<title> (#N)"` whose #N merged in the project within `model.RevertWindow` before it was first seen (0037, CI-4): the reverting task, the reverted PR and task, `merged_at`, `seen_at`; `Store.CIReverts` reads it |

## Event attrs

Each event type allows a fixed key set (`model.Attrs.Validate`; keys are `model.Attr*` constants). `detail` stays
the text for people; a reader takes values from the attrs and never parses `detail`. An event written before its
attrs existed has none, and its reader goes through one `legacy…` function that parses `detail`; a test
(`internal/model/attrs_lint_test.go`) keeps every other `strings.Cut`, `Split`, `Fields` or `Sscanf` over a `Detail`
out of `internal/notify` and `internal/sched` (SCENARIOS EA-10, EA-12). A malformed attr is an error wrapping
`model.ErrInvalidAttrs`, never a zero value (EA-11).

`detail` holds no value that is an attr (EA-15): for `gate_verdict`, `review_result` and `run_state` a writer puts each
value into the attrs only and the people text into `detail`; `model.EventLine` builds the line of a row from both, one
function per type, and the API task history and the board use it. A row stored before keeps its old shape and renders
as it is: a `gate_verdict` without the `gate` attr goes through `model.ParseGateVerdict`. `TestNoAttrValueInDetail`
(`internal/model/attrs_detail_lint_test.go`) fails when a writer passes an attr value in `detail` of those types.
The newest verdict's attrs are kept in `task_loop.verdict_attrs` next to `verdict_detail`.

| Event type | Keys |
|---|---|
| `gate_verdict` | `gate` (forge kind or `none`; marks the attrs shape), `pr`, `verdict` (`green`, `red`; none while pending), `reason` (a red one), `ready` (`true`) on a verdict that waits for the owner's go, `repo`, `head`, `red` (JSON list of failed checks), `cause`, `repeat` (`true`), `base_conflict` (`true`) when the forge says the PR conflicts with its base (CF-7; `reason` `conflict` also covers series, reserve and clash reds), `reviewer`, `description` (the fingerprint of the PR title and body a red CI verdict was read with, GH-111); `detail` is the summary only (EA-15). A row before it has `verdict`, `reason` and, if ready, `ready`, `pr`, `summary` (EA-7) |
| `review_result` | `verdict`, `round`, `head`, `failed_facts` (the computed facts the review saw failing, comma-separated, `none` when all passed; absent on a review without facts, OC-63), and on a posted review `review_kind` (`whole`, `fix_diff`, `new_part`, `carried`, `skipped`), `earlier_head`, `decisions_key`, `base_branch`, `merge_base` and `fallback` (OC-88); `detail` is `#<pr>` and the error of a failed run (EA-15), or that the review did not finish and its not ready stands (`sched.HeldDetail`, OC-85) |
| `review_requested` | `head`, `reason` (`fact`, `resume`, `restart`); `detail` is `#<pr>` (OC-63 to OC-65) |
| `merged` | `head`, the PR head the merge merged; none on a merge outside fanind seen by the gate (MG-8) or one recorded before it (MG-21); a merge outside fanind seen by PR hygiene (PH-8) has it; `pr`, the merged PR's number, on every merge recorded since VF-29 |
| `worker_nudged` | `kind`; `head`, the PR head a `no_push` nudge is about (GH-109) |
| `run_state` | `state` (the state moved to), `from_state` (the state left; EA-15), `reason` (stall or rollover), `head` (origin's branch head before a follow-up run's worker started, on its move to `working`; GH-105); the default `detail` is empty and the line is `<from> -> <to>` |
| `question_asked` | `kind`; `class` (AU-40) |
| `question_answered` | `kind`, `answered_by`; `question`, the ID it closed (AU-40); `answer` when an option or a free text of the owner answered it (EA-16); `rule` when fanind had refused the scope question (SC-46); `class` as on its `question_asked` (AU-40) |
| `auto_answered` | `class`, `stop_cause`, `option`: the pick and the stop it answered (AU-7) |
| `auto_refused` | `question` (its ID); `class` and, at a limit on self-help, `limit` of a stuck question (AU-2, AU-8); `rule` of a refused scope question (SC-46) |
| `hold_set`, `hold_lifted` | `hold_kind` (`merge`, `ci`, `stop`), `hold_id`, `reason` when there is one (EA-8) |
| `progress` | `description_refused` (AW-66) or `report_dropped` (SC-54) of a report that was not stored; of a verify run: `verify_step` (the step it starts) or `verify_outcome` (`pass`, `fail`, `timeout`, `busy`) (EA-9); since the progress record (OB-15) they go into `Tx.NoteProgress` with the same validation, no longer onto an event; the verify service wrote them on every verify progress event, next to the `verify: <note>` detail (EA-13); the handover and the Stop judge (AW-56) read them, and an event stored before them is still read from its detail (EA-14) |
| `event_suppressed` | `suppressed_type` (the dropped type), `dropped` (the drops since the previous `event_suppressed` of the type and task) (SQ-23) |
| `host_state` | `host`, `host_was` and `host_state` (each a `model.HostState`, RH-28); a daemon event |
| `host_held` | `host`, `host_state` (a `model.HostState`, RH-31) |
| `host_load` | `host`, `load_was` and `load_state` (each a `model.HostLoadState`), `measure` (a `model.HostMeasure`), `value` and `limit` when something was measured; the detail `would_hold` marks a start that would be held (LD-9); a daemon event |
| `stack_changed` | `kind` (a `model.StackStep`), `head` (the synced head), `note` (CH-78) |
| `gate_phase` | `gate_phase` (a `model.GatePhase`), `head` when the reading names one; appended only when the phase of a gating task changes (GH-86) |
| `budget_exceeded` | `phase` (a `model.BudgetPhase`), `budget_s` (the budget in seconds), `since` (RFC 3339, when the phase began or last made progress) (WD-28) |
| `timer_failed` | `timer` (the kind), `timer_id` (the id the timer keeps while it is tried again); the detail is the handler's error (WD-41) |

Enum columns hold the lowercase `internal/model` constants. Reading a value that `model.Parse*` does not know, or
JSON that does not decode, is `store.ErrCorrupt`, never a state.

## Transactions

`Store.Transition(ctx, fn)` runs `fn` with a `*store.Tx` in one write transaction: it commits when `fn` returns
nil and rolls back every row and event otherwise. An actor in `ctx` (`model.WithActor`) goes onto every event the
transaction appends. Each `Tx` write appends its event in the same transaction:

| `Tx` method | Event |
|---|---|
| `CreateTask` | `task_created` |
| `SetTaskState` (checked by `model.TaskState.CanTransition`) | `task_state` with `From`, `To` and the detail |
| `CreateRun` (a run's `PermissionMode`, when set, goes into the attr `permission_mode`, one of `model.PermissionModes`; `Store.RunPermissionMode` reads it back, an event without it as `auto`, PM-18) | `run_started` |
| `SetRunState` and `SetRunStateAttrs` (checked by `model.RunState.CanTransition`; a terminal state sets `ended_at`; the latter puts attrs such as the stall or rollover `reason` on the event) | `run_state` |
| `SetRunResult` (normalised and validated) | `result_reported` |
| `SetRunBudget` (the run's running total; it queues a budget check, `Store.BudgetChecks` / `ClearBudgetCheck`, UI-R09) | none |
| `SetRunCounts` (only the ladder and compaction counts, never the tokens), `SetRunBranch` (the scheduler's own bookkeeping) | none |
| `SetHold` / `LiftHold` | `hold_set` / `hold_lifted` |
| `AskQuestion` (validated) / `AnswerQuestion` (with `model.AnsweredBy`) | `question_asked` / `question_answered` |
| `CloseTaskQuestions(task, kind, answer)` (fanin's own close of every open question of a kind, none is fine) | `question_answered` per question |
| `RequestPause` / `RequestPauseUntil` / `RequestPauseFor` / `Resume` / `AutoResume` / `ConsumePause` | `project_paused` / `project_resumed` (detail `resumed`, or `auto` from `AutoResume`) / `pause_consumed`; `DuePauses(now)` lists the pauses whose `resume_at` passed, `Pauses` all of them (FP-13, FP-16) |
| `AppendEvent` | any other event type, such as `notified` and `notify_failed`; a `task_state` needs both known states, any other type none; attrs must pass `model.Attrs.Validate` for the type (`ErrInvalid`) |

Every task write bumps `tasks.revision`. `Tx.SetTaskStateAt(ctx, id, rev, to, detail)` writes only when the task
is still at `rev`; otherwise it returns `*store.StaleRevisionError` (task, expected and actual revision), matching
`store.ErrStaleRevision`, and writes nothing (SCENARIOS OA-10). `SetTaskState` writes at the revision it reads.
Questions are ordered by insertion (`rowid`), so two asked at the same instant keep their order.

Tests inject faults with `store.WithWriteHook(func(n int, op string) error)`: the hook runs before each write
commits, with the running write count and the op (the store method; `Transition` lists its event types), and an
error from it rolls the write back and is returned (SQ-14). `storetest.FailAt` and `storetest.CrashAt` build such
hooks (SQ-15). `store.WithReadHook(func(query string) error)` runs before each query of the writer connection, and
an error from it fails that read (SQ-14). fanind never sets either (SQ-16).

`store.WithPageCount()` makes `PageReads()` count the database pages read from the file since `Open` by the writer,
the stats reader and the read pool (the maintenance connection is not counted): each connection adds SQLite's cache
misses after a statement runs and after its rows close. Without the option nothing is read and `PageReads` is 0. A
driver connection that cannot report them fails `Open` with `ErrNoPageCount` (SQ-49).

### Event write budget (SCENARIOS SQ-22 to SQ-25)

`AppendEvent` charges each event to a budget per (type, project, task) before it inserts it. `model.EventClasses`,
next to `model.AllEventTypes`, puts every type in one class: `state` types (`task_state`, `run_state`, `merged`,
`question_*`, `hold_*`, every daemon type, `event_suppressed` itself, `permission_denied` (a run's denial count is
its number of them, PM-15) and every type a decision reads) are never dropped; `observation` types (`progress`,
`queue_waiting`, `gate_started`, `reconciled`, `worker_nudged`, `notified`,
`notify_failed`, `permission_approved`, `forge_rate_limited`, `forge_hold_started`, `forge_hold_lifted`, `model_quota_limited`, and any type missing from the table) get
`model.ObservationEventLimit` (120) appends per sliding `model.EventBudgetWindow` (1m) on the injected clock. A test
fails when a type of `AllEventTypes` is in neither class or a daemon type is an observation.

An observation over the budget is not inserted: `AppendEvent` returns seq 0 and no error, so the transaction commits
its row writes as usual. The first drop of a key appends one `event_suppressed` (attrs `suppressed_type` and
`dropped`, the drops since the key's previous `event_suppressed`) and opens a quiet window of `EventBudgetWindow`;
later drops in it only count, and the next drop after it appends the next `event_suppressed` with their sum. The
`event_suppressed` is part of the transaction: its failure rolls back every row like any other write. The budget is
in memory: a `Tx` stages its changes and `Transition` applies them only after the commit, so a rolled-back
transaction charges nothing; a restart starts every budget empty. Idle keys are swept once per window. The scheduler
raises the event-rate alarm for each `event_suppressed` (see [observability](observability.md#event-rate-alarm-scenarios-ob-25-ob-26)).
Why: a scheduler bug appended one identical event hundreds of times per second for a day, 13M rows and 99.7 % of the
log; the rate alarm told the owner but nothing stopped the writer.

`Tx.Run`, `Tx.LatestRun` (the task's run with the highest number) and `Tx.Task` read inside the transaction, so a
check and the write it guards see the same rows. `ArmTimer` and `DisarmTimer` write no event; they ride in the transaction of the state change they belong to.

`Tx.OpenWaits(ctx)` reads the waits of all projects as a `model.WaitGraph` (SCENARIOS XP-22b to XP-22d): the `after_ids`
of every task that is not in a terminal state and has a wait, and `superseded_by` of every failed or canceled task in
`tasks` and `task_tombstones`. A malformed `after_ids` is `ErrCorrupt` with the task's ID and no graph. It exists on
`Tx` only, so a cycle check and the wait it allows are one transaction; see [cross-project](cross-project.md#cycles).

## Event rows

An event row stores its repeating strings once (migration 0105, SCENARIOS SQ-45). `type_id` and `project_id` point at
the dictionaries `event_types` and `projects`, which `Tx.AppendEvent` fills on first use; `run_no` is the number of
the event's run among the runs of its own task, 0 for none. A run id that names no run of the event's task, or a run
that is not stored yet, is kept whole in `event_run_ids` and the row says -1, so every `model.Event` round trips; the
wire format and `model.Event` are unchanged. Reads map the ids back in Go: each store keeps the dictionaries and the
run numbers per task in memory, loaded on a miss. A read inside a `Transition` never fills that cache, since a rolled
back dictionary row frees its id for another name; it reads the one row instead. An id no dictionary holds, or a run
number the task does not have, is `ErrCorrupt`. Aggregate reads (counts, rates, metrics) name the ids in SQL.

The table has three indexes, (`task_id`, `seq`), (`type_id`, `seq`) and `events_task_type` (`task_id`, `type_id`, `seq`;
migration 0118). There is no project index: the newest event of
each project is the row `project_latest` the append keeps, which `LatestEvents` and `LastEventAt` (the time of the
project's newest event) read, and the retention pass repoints a row whose event it deleted. A read of one type in one
project (`LastProjectEvent`, `ProjectEventsAfter`, the revert lookup, the red evidence) searches (`type_id`, `seq`)
and filters `project_id`: an index (`type_id`, `project_id`, `seq`) would sort every plain type read in a temp B-tree,
as `EXPLAIN QUERY PLAN` shows. `EventsFiltered` with only a project walks `seq` in order and filters the project, so a
page stops at its limit (AC-34). A read by task and type uses `events_task_type` (`LastTaskEvent`, `LatestEventsOf`,
`TaskEventsOfType`, `NudgeCounts`, `QueuedBy`), so it costs a few pages per task however many other events the task
holds (SQ-48); only `NudgeCounts` sorts its matched rows in a temp B-tree for its own `GROUP BY`. `TestEventReadPlans` runs every events read of the store and checks its plan: an
index or the `seq` key, no full scan except the whole-log counts, the time-window task list and the retention pass,
and no temp B-tree for an `ORDER BY seq` except a read of several types, which sorts only the rows it matched.

`late_result` stays once per run and kind (WD-20) by a lookup in the appending transaction instead of a partial
unique index, which would need a fixed type id; the store's single writer makes the check race-free.

The view `events_v` shows the rows with the old column names (`type`, `project`, `run_id`) for people and tools
that query the file by hand; the store never reads it.

Migration 0105 renames the old table to `events_old`, creates the lean one and the dictionaries, and copies the
`sqlite_sequence` value, so a new event never takes a seq the old table handed out. `Open` then copies the rows over
in batches of `store.EventRebuildBatch` (5000), one transaction each, keeping every `seq`, and moves the watermark
`event_rebuild.done_seq` in the same transaction; an `Open` stopped between batches resumes above it without loss or
duplicate (SQ-46). After the last batch it checks that no old row is missing, drops `events_old` and the watermark in
one transaction and runs the storage maintenance pass until it frees no more pages. A `ReadOnly()` open while the
copy is pending is `ErrSchemaMismatch`.

## Events are the audit log

Events are the audit log and the SSE source; a decision never reads them. The owner's auto answer, the arbiter and the
late result pass decide on state rows: `task_loop.auto_answers` and `arbiter_rulings` (counts) and, per run,
`runs.late_seq` (the newest `late_result` event) and `runs.late_decided_seq` (the newest `reconciled` event whose detail
starts with a `model.LateReconcileDetails` prefix), kept by `Tx.AppendEvent` and backfilled once by migration 0096; a
late result is undecided while `late_seq` is set and `late_decided_seq` is not above it (OA-89, OA-90).
`TestNoEventReadsInDecisions` fails when a non-test file of `internal/owner` or `internal/arbiter`, or one of
`internal/sched` outside its shrinking `eventsReaders` list, calls `Store.Events` (OA-93, OA-94); the API read routes
may keep it. Each remaining reader moves onto facts the same way and leaves the list. The limits on self-help are
counted from events by design ([autopilot](autopilot.md#per-task)): they query `auto_answered`, `auto_resumed` and
`auto_refused` by type (`TaskEventsOfType`).
The holder rule of a widening reads a task's report events by type (`TaskEventsOfType`, indexed by task and type), to
see whether a second, late or dropped report came besides the run's result (SC-54).

## Feed for the API

- `Changed()` returns a channel that closes after the next committed `Transition` that changed a row; take it before
  reading, then wait on it. A rolled-back transaction does not close it.
- `Transition` compares SQLite's `total_changes()` before `fn` and after the phase sync. Equal values mean the commit
  changed no row: it closes no `Changed` channel and adds nothing to `WriteCount`, while the write hook runs and the
  event budget and the left states are applied as after any commit. So a transition whose only event the write budget
  dropped wakes nobody (SQ-50). An UPDATE that matches a row counts as a change even when it writes the same values.
  Every other committed write counts in `WriteCount`, whatever it changed.
- `EventsAfter(ctx, seq, limit)` reads events above `seq` in append order; `LastEventSeq` is the newest `seq`
  (0 when empty); `AllHolds` lists the active holds of every project; `Locks` lists every lock row, expired leases
  included; `LatestEvents` returns the newest event of each project. `OpenTaskQuestion` is the newest open question of a
  task; `Paused` reads a project's pending pause flag and `Stopped` lists the projects whose pause was consumed. The SSE stream and the snapshot build on them
  ([api](api.md)).

## Project lock (C-LOCK)

One row per project in `project_locks`, with a holder (a task or run ID) and a lease.

- `AcquireLock(ctx, LockRequest{Project, Holder, Lease})` takes a free or expired lock. A live lease of any
  holder, the same holder included, is a `*store.LockHeldError` matching `store.ErrLockHeld` (SCENARIOS MG-1,
  FP-1).
- `WaitLock(ctx, req, timeout)` retries until the lock is free. A release by the same store wakes it at once;
  a release by another process or an expired lease is seen within `store.LockPoll` (1 s). After `timeout` on the
  store clock it returns a `*LockHeldError` with the holder and the time waited, matching `ErrLockHeld` and
  `ErrLockTimeout` (SCENARIOS MG-2). `OnLockWait(fn)` calls fn each time it blocks, so a test can advance the clock.
- A lease that is not renewed in time frees the lock: a holder that died stops renewing (SCENARIOS MG-3).
  `RenewLock` extends a live lease; `ReleaseLock` frees it, and both return `store.ErrLockNotHeld` for a holder
  that does not hold it (the scheduler releases a run it knows is dead the same way).

## Leases

One row per task and activity kind in `leases` marks background work in flight (SCENARIOS WD-9).

- `TakeLease(ctx, LeaseRequest{Project, TaskID, Kind, Subject, Term})` stores a lease until now plus `Term` with a
  fresh token. Any stored lease of that task and kind, even an expired one, is `store.ErrLeaseHeld` until it ends.
- `EndLease(ctx, lease)`, and `Tx.EndLease` inside a transition, deletes the row only while the lease's token holds
  it and reports whether it did; false means it ended or was replaced before.
- `HasLease` reads whether a task holds a lease of a kind; `Leases` returns every row (an unknown kind is
  `ErrCorrupt`); `DropLeases(ctx, project)` deletes a project's rows, as a restart does.

## Holds

- `Holds(ctx, project)` lists the active holds.
- `MergeHold(ctx, project, task)` returns the oldest hold that stops `task` from merging: every `merge` and `stop`
  hold, and a `ci` hold unless `task` is its `FixTask` (SCENARIOS MG-4, MG-8, MG-9).
- `DispatchHold(ctx, project, task)` returns the oldest hold that stops a fresh worker for `task`: every `stop`
  hold, and a `ci` hold unless `task` is its fix task (SCENARIOS MG-8, MG-9).
  `DispatchHoldThrough(…, ciThrough)` skips every `ci` hold when set, for an expedited fix-lane task (MG-8).
- `LastTaskEvent(ctx, task, type)` reads a task's newest event of a type; none is `ErrNotFound`.
- `LiftHold` lifts one hold by ID; the project's other holds stay.
- `Tx.SetHoldReason` rewrites the reason of an active hold, as a failed post-merge hook does with its last output
  line (SCENARIOS MG-4); it writes no event.

## Restart

A restart opens the same file and reads:

- `OpenTasks(ctx)`: every task in a non-terminal state (`model.TaskState.Terminal`), oldest first, to re-attach
  to its run.
- `Ready(ctx, project)`: the queued tasks whose `After` tasks are all done, each resolved through `superseded_by`
  to its chain end first; a cycle or an overlong chain fails the read. A task that is not done holds back only
  the tasks that name it (SCENARIOS CH-2, CH-17). `ResolveAfter(ctx, id)` (and `Tx.ResolveAfter`) gives the chain
  end; `Tx.SetTaskSupersededBy` writes `tasks.superseded_by` (migration 0039). `Tx.NextTaskID` gives the next free `<project>-<n>`.
- `ArmedTimers(ctx)` to re-arm every timer, and `DueTimers(ctx)` for those already due at the clock's now.
- `OpenQuestions(ctx)` for the questions still waiting for the owner; `Tx.OpenRunQuestions(ctx, run)` for those of
  one run, oldest first.
- `CanceledFor(ctx, task)`: the canceled tasks whose `superseded_by` chain leads to the task, for the salvage wait (SP-42).
- `ProjectTasks(ctx, project)`, `ProjectQuestions(ctx, project)` and `Projects(ctx)` for the per-project Markdown render
  (`docs/dev/spec/render.md`); they return every row, whatever its age or state.
- `DecisionFacts(ctx, id)`: the decision facts of a task from its `task_loop` row (see sched-phases.md, Decision facts);
  an unknown task has none, a known task without a row is `ErrNotFound`, a broken `nudges`, `reported_runs` or `run_errors` is
  `ErrCorrupt`, and an event onto a broken one fails its transaction.
- `RunDecisionFacts(ctx, id)`: the run facts of a run from its `runs` row (0071): `result_seq`, `state_seq`,
  `progress` and `verify_outcome`, the last two from its `run_progress` record when it has one (a non-empty
  outcome there wins), else from the event-fed columns; an unknown run is `ErrNotFound`.
- `RunProgress(ctx, id)`: the run's progress record; `ok` is false when the run sent no note since the record, and
  an unreadable `recent` is `ErrCorrupt`.
- `LoopStates(ctx)`: the `task_loop` rows with `has_loop` set, which the scheduler writes with `Tx.SetLoopState` (an upsert) and
  `Tx.DropLoopState` whenever its state of a task changes (SCENARIOS SP-18). A `gate_state` that is not JSON is
  `ErrCorrupt`. Neither write appends an event: the rows are the loop's bookkeeping, not history.
- `EventCursors(ctx)`: the `event_cursors` rows. The scheduler writes them with `Tx.SetEventCursor` (an upsert, in
  the transaction of its loop state) or `SaveEventCursors(ctx, cursors)`, one transaction that signals no change,
  since no reader of `Changed` waits on a cursor (SCENARIOS FP-10). An empty project or a negative seq is
  `ErrInvalid`.

## Retention

The store keeps everything but telemetry, old events and archived tasks. Lifted holds and answered questions of a live
task are never deleted or rewritten. Events are deleted only by `PruneEvents` below the stats watermark (SF-17) and by
the archive pass below, which the daily retention pass calls ([ADR-0025](../adr/0025-event-retention.md), OB-38), and once by
migration 0122: of the `queue_waiting` rows of a task it deletes each one that repeats the kind and text of the one before
it, except the task's newest (SQ-53). The task facts stay the same. A store from before 0105 keeps its repeats, because its
events are copied after the migrations. The daily pass deletes the events of a `done` or
`canceled` task that finished more than `event_retention` ago (default 90 days, `0s` turns it off), and events
without a task after the shorter of `event_retention` and `model.DaemonEventRetention` (30 days). It keeps
`capacity_changed` and the newest daemon event of each project and type. A task goes whole: all of its events lie
below the watermark and before the window, or none goes. Each batch (`EventPruneTasks` tasks, `EventPruneDaemon`
daemon events) is its own transaction and writes `pruned_tasks(task_id, events, through_seq, pruned_at)` (migration
0097). `Store.PrunedEvents` reads that row, so the task detail, its event page, `fanin task events` and the task page
say "older events pruned" instead of showing a silent gap (OB-39). Past the window, a task's history is its task row,
runs, questions and `task_facts`. The event write budget (see Transactions) keeps a runaway writer of observation
events from filling the log inside the window.

### Archive

Whole tasks leave the live store once they finished more than `archive_after` ago (default 336h, 14 days,
`model.DefaultArchiveAfter`; `0s` turns it off) ([ADR-0022](../adr/0022-archive-finished-tasks.md), OB-40 to OB-45).
After the event prune, the daily retention pass calls `Store.ArchiveTasks` in batches of `ArchiveBatchTasks` (100)
until one is not full. A batch takes a `done` or `canceled` task whose `task_facts.finished_at` lies before the
window, whose events all lie at or below the stats watermark (facts version current), that belongs to no milestone,
and that no learn task, lease, armed timer, open question, active hold (`fix_task`) or project lock names. `failed`
tasks stay live.

- **Format.** `archive/` beside the store file (`archive.DirOf`), one file `<project>-<YYYY-MM>.jsonl.gz` per project
  and UTC month the task finished, one JSON line per task sorted by id: `task`, `project`, `finished_at` and `tables`,
  each table's rows as column maps (bytes as `{"blob": base64}`, text that is not UTF-8 as `{"raw_text": base64}`).
  The line holds the moved tables `tasks`, `runs`, `run_progress`, `run_transcript`, `run_phase`, `run_stacks`, `events`,
  `owner_questions`, `decisions`, `plans`, `task_edits`, `task_files`, `task_attachments`, `blocker_ledgers`,
  `task_loop`, `task_gate`, `number_reservations`, `queue_wait`, `queue_wait_at`, `scope_self_widened` and `budget_checks`, plus
  copies of `token_usage`, `verify_runs` and `pruned_tasks`, which stay live. Event rows are written by name
  (`type`, `project`, `run_id` in place of `type_id`, `project_id`, `run_no`), so a line holds no dictionary id; the
  view maps them back onto its own ids and `event_run_ids`, and the delete drops the task's `event_run_ids` rows and
  repairs `project_latest`. Equal lines give equal file bytes.
- **Write, verify, delete.** The rows are read on one snapshot; each file is read (a corrupt one stops the batch and is
  never written over), the batch's lines replace the same tasks in it, the file is replaced atomically and read back
  line by line (`archive.ErrVerify` on a difference). Only then, in one transaction per batch, each task is checked
  again (it still qualifies and its rows still encode to the archived line, else it stays live and counts as
  `Changed`), its tombstone is written and its moved rows are deleted, children first. A write or verify failure
  deletes nothing; a crash before the delete leaves the task live and the next pass rewrites the same bytes.
- **What stays live.** `task_facts`, `run_facts`, `slot_spans`, the rollups, the token ledger, `verify_runs`,
  `pruned_tasks`, `task_quality`, `fix_causes` and the CI, learn, suspect and telemetry rows. `deriveTask` keeps the
  stored facts of a tombstoned task, so a rebuild never needs archived rows.
- **Tombstones.** `task_tombstones` (migration 0107) keeps the id, project, title, state, PR, `superseded_by`,
  `after_ids`, creation and finish time, `archived_at`, the archive file and, since 0117, `origin` (SF-88):
  `fix` (the task is in the fix lane), else `follow_up` (label `learn` or `verify-maintain`, or a title that starts
  with `follow-up: `), else `planned`. A live task's origin is computed when it is read, not stored. An empty value is
  a task archived before the column, with no backfill: it reads as `follow_up` when the title has that prefix, else it
  is unknown, shown as "Origin not recorded" and never counted as planned. Any other value is a corrupt row. `TaskRef` (store and `Tx`) answers the
  live row or the tombstone as a task; `Ready`, `ResolveAfter`, `DoneIDsOf` and the intake's wait check use it.
  `NextTaskID` counts tombstones, and the trigger `tasks_archived_id` refuses an archived id, which `CreateTask`
  reports as `ErrInvalid`.
- **Reads.** `Store.ArchivedTask(id, dir)` reads the tombstone and its line and returns an `ArchiveView`: a
  throwaway store, a fresh file in the temp directory migrated per read (about 0.1 s), holding the task's rows,
  removed on `Close`. The store takes the archive directory as the `ArchiveFiles` interface (`archive.Dir` in
  fanind); the line codec is `model.ArchiveLine`. A task
  without a tombstone is `ErrNotFound`; an unreadable file or a missing line is that archive error
  (`archive.ErrCorrupt`, `archive.ErrMissing`, `fs.ErrNotExist`), never `ErrNotFound`. The task read of the API uses
  it ([api](api.md#task-read)). Lists read only the live store.

Telemetry is the exception (arch review E06, SCENARIOS SQ-17 to SQ-20). Two tables hold the high-frequency signals no
decision reads from the event log. `telemetry(id, at, project, task_id, run_id, kind, attrs)` holds `token_usage` (the
counts of one headless call, in `attrs`). `telemetry_beat(run_id, kind, day, project, task_id, last_at, beats)`, primary
key (`run_id`, `kind`, `day`), holds the liveness beats `heartbeat` (a `fanin_progress` without a note) and
`hook_progress` (a hook tool-call beat), one row per run, kind and UTC day: a beat is an upsert that sets `last_at` and
adds one to `beats`. `Store.Quiet` writes both in a transaction that signals no change, so a row wakes no scheduler
step and reaches no SSE client; `AppendEvent` inside it is `ErrInvalid`. `LastSeen(run, kinds...)` reads
`MAX(last_at)` of the run's beat rows (the primary key). `PruneTelemetry(before)` rolls every `token_usage` row older
than `before` and every beat row whose `last_at` is older into `telemetry_daily`, beats as a count per run, kind and UTC
day, token_usage as sums per project, model and day, and deletes them, in one transaction; a failed delete rolls the
sums back too. It deletes no event. Migration 0046 moved the existing `progress` events with detail `heartbeat` or
`hook` and the `token_usage` events to telemetry; their seqs stay as gaps. Migration 0089 folded the per-beat rows into
`telemetry_beat` and dropped the index `telemetry_run_at`, which only served `LastSeen`; `telemetry_at` (prune) and
`telemetry_task` (`TaskTelemetry`) stay. The per-beat time inside the retention window is gone: the newest beat per day
and the count are what readers use (`internal/stats` and the UI read no single beat).
A heartbeat of a stalled run also appends the `run_state` event that moves it back to `working` (OB-15).
Why: these rows were most of the event log, each woke the scheduler and every SSE client, and nothing reads
them after a few hours. Keeping them as events forever keeps that growth; deleting old events of those types breaks
the audit trail for every reader. A separate table that wakes nothing, with daily sums past the window, keeps the
event log to what decisions read; per-beat detail older than `telemetry_retention` is gone, cost history stays in
the `token_usage` ledger.
The token ledger has a daily rollup (SQ-47): `token_usage_daily(day, project, shape, model, phase, …)` holds, per UTC
day of the row's `at`, the sums `TokenTotals` reads: `calls` (row count), `missing`, `model_calls`, `late_calls`,
`subagent_tokens`, the four token kinds and `usd_eq` with `usd_unpriced`, the number of rows without a price (a group's
`usd_eq` is absent while any row of it is unpriced, as in a scan). Triggers on `token_usage` (insert, update, delete)
apply the change in the same statement, so a growing worker row that crosses midnight, `BackfillCost`'s renames and merges
and any other writer stay exact, and a failed rollup write fails the ledger write and rolls the transaction back: nothing
is lost or counted twice. Migration 0106 creates the table and backfills it from the existing ledger. `TokenTotals`
reads the rollup only; its output, and the API of `TokenTotals`, are unchanged. Why triggers and not a fold of closed
days: a row's `at` moves forward when it grows, so a folded past day would need unfolding; the trigger moves the row's
contribution between days instead, and no snapshot scans the ledger.
Storage maintenance (SQ-29 to SQ-32): the retention pass ends with `Store.Maintain`, outside any `Transition`. It
runs `PRAGMA wal_checkpoint(TRUNCATE)` on its own connection (busy timeout `BusyTimeout`) once the WAL is
`WALCheckpointMin` (1 MiB) or larger, since SQLite's automatic checkpoint keeps a smaller one in check, so a reader it waits for
never holds the store's connection; a busy answer is `Maintenance.Busy`, not an error. Under a constant writer and
overlapping readers no checkpoint completes and SQLite never shrinks the WAL by itself, which let it grow past 400 MB.
In incremental mode a freelist above `VacuumFreelistMin` pages is cut by `incremental_vacuum(VacuumPageCap)`; the cap
keeps the write lock short. The scheduler logs one line per pass (`wal_before`, `wal_after`, `pages_freed`) and runs a
busy or failed pass again after `RetentionRetry`.
The pane tail of a run is not in the store (SQ-41 to SQ-43). Rewriting it (about 240 lines, 13 KB) into the `runs`
row on every pane event was the largest single source of write volume, and it is a screen capture, not state. It is
the file `tail.txt` in the run directory (`internal/runtail`: `Read(runDir)`, `Write(runDir, text)`), replaced by
temp file and rename on each pane event that carries a tail, with no store write; a missing file is an empty tail. The
file lives and goes with the run directory (SW-20). `CreateRun` cuts the `hint` to `model.RunHintCap` (8 KiB) at a
rune boundary.
A run's `hint` is stored only when it differs from its task's prompt (SQ-40): a run with `hint_is_prompt` reads
the task's prompt in the `runs` select itself, and an empty hint stays "no hint"; a run whose task row is gone reads
as `ErrCorrupt`. A follow-up run copies what it read, so it stores the same. A prompt edit first copies the old prompt
into the `hint` of the task's flagged runs, so an edit never changes what an earlier run was given. Migration 0086 adds the flag; `Open` then empties the non-empty hints equal to their prompt and flags them once, in
transactions of 200 runs.
Migration 0090 drops `runs.tail`. Before it, right after the pre-migration backup, `Open` writes the stored tail of
each live run whose run directory exists (the runs directory next to the store file, `runtail.RunsDir`) to its
`tail.txt`, through the `store.WithTailKeeper` callback (`runtail.Keeper`; the store imports no file package), and
fails with `ErrNoTailKeeper` when live tails exist and no keeper was given; the tails of ended runs go with the
column. A run directory that cannot be written fails the open, so nothing is migrated (SQ-43). The 0064 marker and its trim of ended tails are gone with the column.
Four tables are working state, not history: a `timers` row is deleted when its timer is disarmed (SQ-35; no reader
needs a disarmed timer, the event log records what a timer caused), a `project_locks` row is deleted on release, a `task_loop` row is
replaced on every change and deleted once the loop holds nothing for its task, and an `event_cursors` row is
replaced as its project's events are applied.

`ci_runs`, `ci_daily` and `ci_reverts` are history with a limit (CI-5). `Tx.RecordCI` reads the stored `(head, check,
finish)` keys of the PR head first and inserts only new runs; `Store.CIPending` makes the same read, so the gate opens
no write transaction for an observation the store already holds (CI-1). In the transaction that stores a new
observation it folds: single runs that finished before `model.CIDetailCutoff` (the UTC midnight before
`now - model.CIDetailRetention`, 30 days) are summed into their day's `ci_daily` row and deleted, with the heads left
without runs; a run that finished before the cutoff is not stored again, so a re-read of a folded run counts once.
Daily rows and reverts older than `model.CIRetention` (400 days) are deleted by `Store.PruneCI` in the daily retention
pass. The fold rolls back with the observation. No reader needs single runs older than the detail window: the flake mark compares runs of one head, and
the stats ranges reach 30 days at most.
Migration 0088 renames the old `ci_runs` to `ci_runs_v1`; `Open` then moves its rows into `ci_heads`, `ci_checks` and
`ci_runs` in transactions of 500 rows, each deleting what it moved, checks that `ci_runs` gained every row and drops
`ci_runs_v1`. A legacy row it cannot map (an unknown conclusion or reason) fails the open and stays, so the next open
goes on from there. The red-CI reason comes from an ordered default table of
check-name fragments in `model.ClassifyCI`; a project-config override is a later step.

The derived stats layer has its own limits (SCENARIOS SF-15, SF-16): `task_facts` and `run_facts` 400 days,
`stats_hourly` and `slot_hourly` 90 days, then folded into `stats_daily`, which is kept. `Store.PruneEvents` never
deletes past the stats watermark (SF-17); see `spec/stats.md` and Retention above.

A stats update reads the slot horizon (`stats_state.slot_horizon`, the latest event time) from its watermark on:
the stored value covers the events up to `last_seq`, and the update takes the larger of it and the latest `at` of the
events after `last_seq`. With no stored horizon (a zero mark) it reads all events once. An update with nothing to
derive therefore does not walk the `events` table (SF-63).
