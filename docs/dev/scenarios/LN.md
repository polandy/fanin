## 8. Lanes

These scenarios cover today's named lanes, which slots replace.

**LN-1**
- The default lane `a` keeps today's names. Lane `b` uses agents `<p>-b-<n>`, tags its state lines, has the loop
  line `repo/b:`, and gets the branch hint `lane-b-`.
- Source: `lib.sh`, `loop.sh`. Test: `internal/sched/dispatch_test.go`. Mark: CHANGES (C-SLOTS).
  There are no lane names; a task gets a free slot and its branch is its own.

**LN-2**
- `--lane` without a `lanes:` header, for an unlisted lane, or with a malformed name: refused before any spawn.
- Source: `loop.sh:37-79`. Test: `cmd/fanind/sched_test.go`, `internal/config/config_test.go`, `internal/sched/dispatch_test.go`. Mark: CHANGES (C-SLOTS).
  Becomes `max_parallel` per project.

**LN-3**
- Each lane has its own lock and stop file, and ignores the other lane's live worker.
- Source: `loop.sh:88-89,414`. Test: `internal/sched/dispatch_test.go`. Mark: CHANGES (C-SLOTS).
  Pausing is per task or per project.

**LN-4**
- Lanes take only owner tasks with Claude workers: the picker, `--analyze` and opencode are refused.
- Source: `loop.sh:420-421`. Test: `internal/sched/dispatch_test.go`. Mark: CHANGES (C-SLOTS).
  Any task kind may take a slot.

**LN-5**
- `open_readies`, `lane_events` and the lane branch filter are scoped to a lane. A merge logged by any lane closes
  a ready.
- Source: `lib.sh`. Test: `cmd/fanind/sched_test.go`, `internal/sched/dispatch_test.go`. Mark: CHANGES (C-STORE).
  These are queries by `task_id`.

**LN-6**
- Parity that survives slots: two tasks of one project never merge at once (MG-1), and a project-wide hold stops
  every slot (MG-4, MG-8).
- Test: `internal/sched/merge_serial_test.go`. Mark: PARITY.
