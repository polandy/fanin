## 10. watch-agents, arm/park/check, Stop hook

These scenarios cover how the owner session learns that a worker settled.

**WA-1**
- The watcher watches every named herdr agent on the control host and the worker host that no running loop covers.
  - A loop covers only its own lane's workers; the opencode loop covers only `oc-` workers.
  - Once a loop is gone, or a watchdog mark exists, its worker is watched.
- Source: `watch-agents.sh loop_covers`. Test: —.
  Mark: CHANGES (C-LOOP).
  fanin supervises every run it started; agents it did not start are owner sessions and not its business.

**WA-2**
- Given: one agent settles while another hangs.
- Then: the watcher reports the settled one (`== a (m): <line>`) and parks it. The hung wait is killed.
- Source: `watch-agents.sh`. Test: `cmd/fanin/cmd_owner_test.go`, `internal/api/owner_routes_test.go`. Mark: CHANGES (C-LOOP): `fanin wait --owner`
  returns one event.

**WA-7**
- Given: a `question_asked` event whose question was closed (answered, superseded, or closed by a resume, cancel or
  run end) before `fanin wait --owner` reached it.
- Then: `wait --owner` skips it and returns the next owner event; a question still open is delivered once. The event
  carries the question's ID (`question`) and the task revision it was raised at (`task_revision`). An unreadable
  question is an error, never a skip.
- Source: owner addition 2026-12-06 (fanin-638). Test: `internal/api/owner_routes_test.go`,
  `internal/store/attrs_test.go`. Mark: CHANGES (C-LOOP)

**WA-3**
- `arm <agent> "<answer start>"` expects a new status after an answer.
- `park <agent> <why>` keeps an agent watched for a pane answer: it reports `answered-in-pane`, or the pane
  vanishing, as a fresh report.
  - An unchanged parked agent only shows as `still-parked` after 3 waits.
  - A re-park keeps the line.
- Source: `watch-agents.sh`, `await.sh:130-144`. Test: `internal/owner/owner_test.go`, `internal/runtime/herdr/observe_test.go`, `internal/sched/owner_test.go`, `internal/store/question_test.go`. Mark: CHANGES (C-LOOP).
  An answer typed in the pane is detected by the adapter, and the question row is closed `answered in the pane`;
  the task goes back to running. A key fanin pressed is no pane answer.

**WA-4**
- The Stop hook (`watch-agents.sh check`) refuses to end the owner's reply (exit 2) while an agent is unwatched or
  the watcher is missing.
  - A list failure blocks once per failure.
  - It is skipped on the dev machine, and in a checkout without the default state dir.
- Source: `.claude/settings.json`, `watch-agents.sh check`. Test: —. Mark: CHANGES
  (C-LOOP). Retired after step 3.

**WA-5**
- Given: a machine that herdr cannot list.
- Then: the watcher says so and exits 1, never "nothing to watch". Dead entries are pruned only when every machine
  answered.
- Source: `watch-agents.sh`. Test: —. Mark: PARITY (host down ≠ agents gone).

**WA-6**
- A watcher still listing holds its lock without having written its set. The lock is not inherited by the waits.
- Source: `watch-agents.sh`. Test: —. Mark: CHANGES (C-LOCK).

**WA-8**
- Given: `fanin wait` is blocked and fanind drops the connection (a restart for a deploy) or answers 5xx.
- Then: the wait reconnects with the same `--after` cursor after a doubling backoff (500ms up to 10s), so the next
  event is returned once. A refused connection is retried once fanind was reached; a first refused one is an error.
  A 4xx (such as a 401) ends the wait at once, and so does the end of the context, during a backoff too.
- Source: owner addition 2026-12-10 (fanin-437). Test: `internal/api/client/wait_test.go`. Mark: CHANGES (C-LOOP)
