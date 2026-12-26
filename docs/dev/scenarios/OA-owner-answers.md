## Owner answers, dialogs, loop-all `next:`

These scenarios cover how owner answers reach workers and what the owner session runs next.

**OA-1**
- `answer.sh` on a blocked dialog: only an option number 1-9 is pressed as a key. Free text is refused, with the
  dialog's options, and nothing is sent or recorded.
- Source: `answer.sh`. Test: `cmd/fanin/cmd_mcp_test.go`, `cmd/fanin/cmd_owner_test.go`, `internal/api/owner_routes_test.go`, `internal/api/web_routes_test.go`, `internal/owner/owner_test.go`, `internal/runtime/hc/input_test.go`, `internal/runtime/herdr/agent_test.go`, `internal/runtime/herdr/observe_test.go`, `internal/sched/owner_test.go`. Mark: CHANGES (C-LOOP): `POST /tasks/{id}/answer` validates the option,
  and fanind presses it as a key in the run's pane (`herdr agent send-keys`).

**OA-2**
- A question in the transcript (the worker is idle): the answer goes in as a prompt, and
  `owner answer for <agent>: …` is logged.
- Source: `answer.sh`. Test: `internal/api/owner_routes_test.go`, `internal/owner/owner_test.go`, `internal/sched/owner_test.go`, `internal/store/question_test.go`. Mark: PARITY (as an event).

**OA-3**
- Given: a gone agent, an ended run, herdr not answering, or a failed send.
- Then: ERROR, and nothing is recorded; the question stays open.
- Test: `cmd/fanin/cmd_mcp_test.go`, `cmd/fanin/cmd_owner_test.go`, `internal/api/owner_routes_test.go`, `internal/owner/owner_test.go`, `internal/runtime/hc/input_test.go`, `internal/runtime/herdr/agent_test.go`, `internal/sched/owner_test.go`. Mark: PARITY.

**OA-4**
- `loop-all.sh` runs every loop detached, collects `idle`/`done`, and returns at the first attention line with a
  `next:` recipe:
  - dialog or answer for `blocked`.
  - `merge pr=… go: finish.sh` for `ready`, with no `then:` for an owner task.
  - `restart:` for `paused`.
  - `tell-owner`.
- It ends `running: … | continue:` or "all loops ended".
- Source: `loop-all.sh`. Test: —. Mark: CHANGES (C-LOOP). Retired after step 3.

**OA-5**
- A loop started elsewhere is reported, not watched or restarted.
- A result that arrived while nobody watched is reported first.
- A loop that ended without a line (killed) needs the orchestrator.
- Source: `loop-all.sh`. Test: —. Mark: CHANGES (C-LOOP).

**OA-6**
- The owner's go on a `ready` PR runs `finish.sh <p> <n> <agent>`.
- Source: `loop.sh ready()`. Test: `cmd/fanin/cmd_owner_test.go`, `internal/api/owner_routes_test.go`, `internal/owner/commands_test.go`, `internal/sched/shape_pr_test.go`. Mark: PARITY (`POST /tasks/{id}/go`).

**OA-7**
- Signal is a note to self only (`--to` must be the own number), prefixed `[<host>/orchestrator]`, at most 600
  chars, and logged with `--project`.
- Source: `signal.sh`. Test: `internal/config/notify_test.go`, `internal/notify/notify_test.go`, `internal/owner/notify_test.go`. Mark: PARITY (the push channel links to `/#/task/<id>`).

**OA-8**
- `fanin task cancel <task> [--replacement <id>] [--reason <text>]` (owner token, `POST /api/v1/tasks/{id}/cancel`) ends a stale task
  for good: a queued task leaves the queue; a running, gating or needs_owner task has its open run canceled, its
  slot and merge lock freed and its worker's pane closed, so the next queued task spawns. Nothing is merged and
  nothing is written to the forge; the PR stays as it is. Its open question closes, and one `task_cancelled`
  event with the reason (or `cancelled by the owner`) goes to the log and the board.
- A done, merged (`post_merge`) or already canceled task is refused with 409 and nothing is logged; an unknown
  task is 404, a missing token 401. A go that waits for the lock when the cancel lands drops its merge.
- Source: —. Test: —. Mark: CHANGES (a task merged outside fanind blocked its slot in `gating`).

**OA-9**
- Every owner question carries its ID and the task revision it was asked at (`wire.Question.id`,
  `task_revision`). An answer may name both (`question_id`, `revision`; `fanin answer --question --revision`, the
  `fanin_answer` arguments, and always from the web UI).
- An answer that names a closed question (answered in the pane, superseded by a newer dialog), a question that
  is no longer open, an unknown question, or a revision the task has moved on from is refused
  with 409 `stale` and a message that says to read the question again. Nothing is delivered or recorded; the UI
  refreshes its inbox. An answer that names no question takes the task's only open question; with several it is refused
  (OA-53), and a number for a question that a timeout replaced is too (WD-40).
- Source: watcher (an answer typed in the pane while the owner answered the old question). Test: —. Mark: CHANGES.

**OA-10**
- Every task row has a `revision`, 1 at creation and one more on every write. `Tx.SetTaskStateAt` writes only
  at the revision the caller read; any other is `*store.StaleRevisionError` (`store.ErrStaleRevision`) naming
  both revisions, and the transaction writes nothing.
- Two writers that read the same revision: the first write lands, the second is refused. This complements the
  project leases (C-LOCK), which serialise merges, not task rows.
- An owner answer is such a writer: when the task moved on while the answer was delivered, the question closes
  and the task stays as the other writer left it.
- Source: —. Test: —. Mark: CHANGES.

**OA-11**
- `fanin task resume <task> [--reason <text>]` (owner token, `POST /api/v1/tasks/{id}/resume`, MCP
  `fanin_resume`) queues a `paused`, `needs_owner` or `failed` task again. In one transaction its open run ends `canceled`
  with the resume detail, its open questions close, the task moves to `queued`, and one `task_resumed` event
  records `resumed by the owner: <reason>` (default `resumed by the owner`); the scheduler closes the pane of the
  run it ended and frees a merge lock the task left.
- The next spawn of a task with earlier runs skips the picker: it keeps the last run's hint and worktree and its
  prompt carries the handover of the last run (branch, open PR, errors, tail). The resumed task gets one more run;
  a spent budget on it pauses the task again.
- Any other state is refused with 409 and nothing is logged; an unknown task is 404, a missing token 401.
- Source: incident 2026-11-29 (no way to resume a paused task). Test: `internal/owner/stuck_test.go`,
  `internal/sched/resume_task_test.go`, `internal/api/owner_routes_test.go`, `cmd/fanin/cmd_owner_test.go`,
  `internal/ownermcp/ownermcp_test.go`. Mark: CHANGES.

**OA-12**
- `fanin task release <task> [--drop-after <id>] [--reason <text>]` (owner token, `POST /api/v1/tasks/{id}/release`, MCP
  `fanin_release`) drops a queued task's `after` waits on `failed` or `canceled` tasks, so a chain stranded
  behind them runs on without cancel and re-add. Waits on other tasks stay. One `task_released` event records
  `released by the owner: dropped <ids>: <reason>`. `--drop-after <id>` (`drop_after`) drops only that wait.
- A task that is not queued, has no such wait, or whose `--drop-after` names a task that is not a failed or
  canceled after-task, is refused with 409 and nothing is logged; an unknown task is 404, a missing token 401.
- Source: incident 2026-11-29 (H6, a chain stranded behind a failed task). Test: `internal/owner/stuck_test.go`,
  `internal/store/status_test.go`, `internal/api/owner_routes_test.go`, `cmd/fanin/cmd_owner_test.go`,
  `internal/ownermcp/ownermcp_test.go`. Mark: CHANGES.

**OA-13**
- Given: a task stops progressing without a result the scheduler acts on: paused (budget, wall time, review
  nudges, conflicts), or failed (worker timeout after its last run, failed spawn, failed gate).
- Then: its slot is free and the owner gets one question of kind `stuck` (no run, no free text) through the
  questions list and the push channel: `<task> is <state>: <detail>` with the options `resume` (recommended: a
  fresh run with the handover of the last run), `release dependents` (only when queued tasks wait on a failed
  task) and `cancel`. A task with an open question gets no second one. On start the loop asks for every such task
  that has none.
- Each option of every `stuck` question (OA-13, OA-14, OA-16, MG-8, MG-17, AW-40) carries a one-sentence description
  from one table in `internal/owner/stuck_describe.go`, filled in the transaction that builds the question: `resume` "Queue it
  for a fresh run", `release` "Start it without waiting for <dead task ids>", `release dependents` "Let the <n> tasks
  that wait on this one start without it", `cancel` "Cancel this task; <n> open tasks that wait on it get stuck too"
  (n counts the open tasks that wait on it, also through another waiter; with none: "Cancel this task; nothing else
  waits on it"), `retry gate` "Run the gate again on the same head", `mark done` "Treat it as done without a merge",
  `keep ci hold` "Keep the project on hold until CI is fixed", `lift ci hold` "Let the project run although CI is
  red", `requeue fix` "Queue the CI fix task again with your hint", `redirect` "Resume it with your text as the
  instruction for the next run". The labels stay the command names; questions asked before keep their texts. The
  API sends `recommended` counted from 1, so the UI marks it "(recommended)" and preselects it on touch.
- Source: owner addition 2026-11-29 (no silent stall); descriptions 2026-12-05 (fanin-516). Test:
  `internal/sched/stuck_test.go`, `internal/owner/stuck_test.go`, `internal/owner/stuck_describe_test.go`,
  `scripts/render/needs.test.js`. Mark: CHANGES.

**OA-14**
- Given: a queued task waits (`after`) on a task that ended `failed` or `canceled`.
- Then: the waiting task gets its own `stuck` question: `<task> waits on failed <id>` with the options `release`
  (recommended; "Start it without waiting for <id>") and `cancel` (OA-13 descriptions). A wait on a paused task is not stranded: the paused task has its own question. Once
  the waiting task starts (the task it waited on got done), its open question closes with `task started`.
- Source: owner addition 2026-11-29 (H6). Test: `internal/sched/stuck_test.go`, `internal/store/question_test.go`.
  Mark: CHANGES.

**OA-15**
- Given: the owner answers a `stuck` question (`fanin answer`, the UI or `fanin_answer`).
- Then: nothing goes to a worker; the picked option runs as the owner command: `resume` is `ResumeTask`,
  `release` is `ReleaseTask`, `release dependents` releases each queued task that waits on this one, `cancel` is
  `Cancel`, each with the reason `owner answered question <id>`. The commands close the question. A command that
  is refused (the task moved on) is the answer's error and the question stays open.
  `fanin answer <task> --question <id> --text NOTE <resume number>` resumes with NOTE as the resume reason; a note
  with any other option, or text without the resume number, is refused with 400 naming the accepted form
  (`answer with an option number ...; to resume with a note: N --text NOTE`) and the text it received.
- Source: owner addition 2026-11-29. Test: `internal/owner/stuck_test.go`. Mark: CHANGES.

**OA-16**
- Given: the scheduler moves a task to `needs_owner` (a worker blocked or silent, a stall after its nudge with the
  runs spent, an unreadable gate, forge or review, a pre-go check that failed, a head that may not be gated, a
  second `pushed` report).
- Then: the same transaction stores one `stuck` question: `<task> is needs_owner: <detail>`, pushed as a note. A
  task whose latest run reported `done_pr` gets `retry gate` (recommended), `resume`, `mark done` and `cancel`;
  any other gets `resume` (recommended), `mark done` and `cancel`. A task that already has an open question (a
  dialog, a plan) gets none. No `needs_owner` task is left without an open question; on start the loop asks for
  every one that has none.
- Source: owner addition 2026-11-30 (a block left only cancel). Test: `internal/sched/stuck_test.go`,
  `internal/owner/stuck_test.go`. Mark: CHANGES.

**OA-17**
- Given: the owner answers a `needs_owner` task's `stuck` question with `retry gate` or `mark done`.
- Then: `retry gate` moves the task back to `running`, logs `gate_retried` with the reported run, and the
  scheduler gates the run's PR again from the head read. `mark done` ends the task `done` and its open run
  `canceled` with `marked done by the owner`, logs `task_marked_done`, and the scheduler closes the worker's pane;
  tasks that wait on it start. Either closes the question. `retry gate` is offered, and accepted, when the task has a PR (its own, or the latest run's `done_pr`); without one, or either
  option on a task that is not `needs_owner`, is refused and the question stays open.
- Source: owner addition 2026-11-30. Test: `internal/owner/stuck_test.go`, `internal/sched/stuck_test.go`.
  Mark: CHANGES.

**OA-18**
- Given: a task has an open `stuck` question and its condition no longer holds: the task left the state it was
  asked about by another path (it ended `done`, went back to `running`), or a queued task's failed or canceled
  wait was resumed.
- Then: the question closes with `no longer stuck: <task> is <state>` and a `question_answered` event, so the
  owner sees no stale question. A task that ends `done` or `canceled` closes every open question, of any kind;
  on start the loop closes the stale questions left from before. An answer that still reaches a stale question
  (the task moved on after the owner read it) closes it with the same `no longer stuck` note, returned as the
  answer's detail, runs no command and gets no 409.
- Source: owner addition 2026-11-30. Test: `internal/sched/stuck_test.go`, `internal/owner/owner_wait_test.go`,
  `internal/owner/stuck_test.go`.
  Mark: CHANGES.

**OA-19**
- Given: `notify.kind: webhook` with a URL, a body template and optionally a header whose value comes from a
  named environment variable.
- Then: each owner note is POSTed as JSON with the same message rules as Signal (prefix, at most 600 chars, link
  to `/#/task/<id>`). A non-2xx answer, no answer or a timeout is `ErrSend` naming the status code or cause only;
  the URL's credentials and the header value are in no log line, error or event. An empty header variable, a bad
  URL or a template that renders no JSON stops `fanind` at start.
- Source: owner addition 2026-11-30. Test: `internal/notify/webhook_test.go`, `internal/config/notify_test.go`.
  Mark: CHANGES.

**OA-20**
- Given: a queued task.
- Then: `fanin task priority <task> high|normal` (`POST /api/v1/tasks/{id}/priority`, MCP `fanin_priority`)
  sets its priority and logs `task_prioritized` with `priority set by the owner: <old> -> <new>`. A task that
  is not queued is refused with 409, an unknown priority with 400 and an unknown task with 404; nothing changes
  and nothing is logged then.
- Source: owner addition 2026-11-30. Test: `internal/owner/priority_test.go`, `internal/api/owner_routes_test.go`,
  `internal/ownermcp/ownermcp_test.go`, `cmd/fanin/cmd_owner_test.go`. Mark: CHANGES.

**OA-21**
- Given: a dialog that offers `Type something.` (or `Chat about this`).
- Then: `fanin answer <task> --text "..."` (`AnswerRequest.text`, MCP `fanin_answer` `text`) presses that option and
  types the text into the dialog; the answer is logged as `<label>: <text>`. Text on a question without a
  free-text option, text with a plain option number, or the free-text option without text is refused with
  400 and a message naming the fix; nothing is sent or recorded.
  The text is typed into the dialog's text field and submitted, never sent as a prompt: the worker is still
  blocked in the dialog. A refused text records nothing and the question stays open.
  `fanin answer` takes its flags before or after the positional answer (`answer t 2 --text "..."` equals
  `answer t --text "..." 2`); an unknown `--flag` is a usage error, never part of the answer text.
- Source: owner addition 2026-11-30. Test: `internal/owner/text_test.go`, `internal/sched/owner_test.go`,
  `internal/runtime/herdr/agent_test.go`, `internal/api/owner_routes_test.go`, `cmd/fanin/cmd_owner_test.go`.
  Mark: CHANGES.

**OA-22**
- Given: the owner cancels a task that queued tasks of any project wait on (`after`).
- Then: with `--replacement <id>` (`CancelRequest.replacement`) the same transaction rewrites the `after` of every
  queued task that waited on the canceled one to the replacement (each task once), and `task_cancelled` records
  `<reason>; replaced by <id> for <tasks>`. A replacement that is the task itself, unknown, of another project,
  `failed` or `canceled`, or that waits (directly or through others) on a task whose wait moves to it, so the
  rewrite would close a cycle, is refused with 409 naming the cycle; nothing changes and nothing is logged.
- Without a replacement the same transaction drops the wait of each queued dependent on the canceled task, as the
  answer `release` would: `task_released`, one open decision (`fanin decision list --open`: chosen `release`, why
  `predecessor canceled without replacement`) and no owner question, no note. That decision is taken by fanind
  (`decided_by` `fanind`), so the review does not count it as a worker decision (OC-68). A `stuck` question of that kind
  already open (an earlier version) is closed and released the same way at start-up, once. A dependent that
  still waits on a failed task is asked as in OA-14. No LLM is asked.
- With `--cascade` (`CancelRequest.cascade`, `fanin_cancel` `cascade`) the same transaction cancels the queued
  dependents too, recursively, with the same reason: no question, no decision. A cascade with a replacement is
  refused with 409.
- Source: owner addition 2026-12-01 (a canceled task stranded its chain until the next stuck sweep). Test:
  `internal/owner/cancel_test.go`, `internal/api/owner_routes_test.go`, `cmd/fanin/cmd_owner_test.go`.
  Mark: CHANGES.

**OA-23**
- Given: a project under the policy `autopilot` (the built-in) and a task paused or `needs_owner` whose open `stuck`
  question recommends `resume`.
- Then: while `auto_answer_grace` (default 5 min) has not passed since the question was asked it stays open. Once it
  has, fanind answers it with the recommended option as its own answer (`answered_by` fanin), runs that option's
  command and logs `auto_answered` with `auto-answered <task>: <option>`. A question closed meanwhile is left alone.
- Source: owner addition 2026-12-02 (a human answered most of these with the recommendation). Test:
  `internal/owner/auto_test.go`, `internal/sched/auto_answer_test.go`. Mark: CHANGES.

**OA-24**
- Given: a `needs_owner` task whose latest run reported a PR, so its `stuck` question recommends `retry gate`.
- Then: after the grace period fanind answers `retry gate`, the task runs again, `gate_retried` is logged and so is
  `auto-answered <task>: retry gate`.
- Source: owner addition 2026-12-02. Test: `internal/owner/auto_test.go`. Mark: CHANGES.

**OA-25**
- Given: an open question the auto answer must not take: a `transcript`, `dialog`, `tool` or `plan` question; a
  `stuck` question whose recommendation is not `resume` or `retry gate` (`release`, `cancel`, `mark done`,
  `keep ci hold`); a stuck question of a `failed` task whose cause is neither `worker` nor `transient`; a task with
  a label `release`, `high-impact`, `secrets`, `deletion` or `deploy` (a high priority alone refuses nothing); a task whose [limits on self-help](../spec/autopilot.md#per-task) are
  reached (AU-8 to AU-10); or a question no retry
  can help (its cause is not `transient`: a spent run budget, a spawn failure, a branch identity block, a worktree in
  use, a history rewrite, a blocked worker; only a failed read a retry can clear is `transient`).
- Then: the question stays open for the owner, no answer and no `auto_answered` event is recorded, and the
  scheduler does not offer it again; the refusal is logged and `auto_refused` is
  recorded once per question, also across a restart, with the autopilot class of the question (AU-2). The recommendation of a non-retryable question is `cancel`, never `resume` or `retry gate`, so a
  task is never run again with the same input; OA-54 names the two exceptions, which recommend `resume`. A routine retryable question in the same pass is still answered.
  Every `askOwner` site sets the flag (a table test over the sites asserts it).
- Source: owner addition 2026-12-02, extended by the owner 2026-12-06. Test: `internal/owner/auto_test.go`,
  `internal/sched/auto_answer_test.go`, `internal/sched/ask_retryable_test.go`, `internal/owner/limits_test.go`. Mark: CHANGES.

**OA-26**
- Given: a project whose stored policy is `ask`.
- Then: no question is answered by fanind, however long it waits.
- Source: owner addition 2026-12-02. Test: `internal/sched/auto_answer_test.go`. Mark: CHANGES.

**OA-27**
- Given: any tool of the owner or the worker MCP server.
- Then: it carries a title and `readOnlyHint`, `destructiveHint`, `idempotentHint` and `openWorldHint`; a test lists
  the tools and fails for one that is not classified, so a new tool cannot ship without them.
- Source: owner decision 2026-12-03. Test: `internal/ownermcp/ownermcp_test.go`, `pkg/faninmcp/toolkit_test.go`.
  Mark: CHANGES.

**OA-28**
- Given: a tool call that names an argument the tool's input schema does not have.
- Then: the call is answered with the JSON-RPC error -32602 naming the key and the known arguments; the handler
  does not run and nothing reaches the daemon.
- Source: owner decision 2026-12-03. Test: `internal/ownermcp/ownermcp_test.go`, `pkg/faninmcp/toolkit_test.go`.
  Mark: CHANGES.

**OA-29**
- Given: `fanin_go` or `fanin_cancel` called without `confirm: true`.
- Then: a tool error asks the agent to ask the owner and call again with `confirm=true`; nothing is sent to the
  daemon and the task stays as it was. Both tools are `destructiveHint`.
- Source: owner decision 2026-12-03. Test: `internal/ownermcp/ownermcp_test.go`, `cmd/fanin/cmd_mcp_test.go`.
  Mark: CHANGES.

**OA-30**
- Given: the owner MCP server.
- Then: `fanin_task_add` (`POST /api/v1/tasks`), `fanin_task_list` (`GET /api/v1/tasks`) and `fanin_cancel`
  (`POST /api/v1/tasks/{id}/cancel`, with `replacement` and `reason`) call the same client methods as
  `fanin task add|list|cancel`. `fanin_task_add` without a project and one of `task`, `analyze` or `plan` is
  refused before any call.
- Source: owner decision 2026-12-03. Test: `internal/ownermcp/ownermcp_test.go`, `cmd/fanin/cmd_mcp_test.go`.
  Mark: CHANGES.

**OA-31**
- Given: a task with two open questions at once, an older permission question and the dialog the permitted call
  opened (same task revision).
- Then: an answer that names the older question is delivered for that question (OA-53); answering the dialog
  no longer closes the permission question, which stays open for its own answer. The web UI shows every open
  question of a task with its own answer buttons and always sends `question_id`.
- A refusal of an answer from the web UI (409 or any other error) is shown at the question with the server message
  until the owner dismisses it; the snapshot refresh that follows a `stale` answer does not clear it. A command
  error that has no question (lift, go, cancel) stays in the banner with a Dismiss button.
- Source: owner, seen live 2026-12-03. Test: `internal/api/owner_routes_test.go`, `scripts/render/drawer.test.js`. Mark: CHANGES.

**OA-32**
- Given: a queued or paused task, an owner token.
- Then: `fanin task expedite <task> --reason TEXT` (`POST /api/v1/tasks/{id}/expedite`, body `{"reason"}`) sets
  `fix_lane` on the task for good (and `OwnerTask` when the task has its own text), queues a paused task again, and
  logs `task_expedited` with `expedited by the owner: <reason>`. No hold and no project-wide block is set. The task
  then takes the fix-lane admission (CH-8): it passes `max_active_prs` and `max_parked_prs` and takes the lane slot
  past `max_parallel`, so the next dispatch pass spawns it. A stop hold or a merge hold still stops it; a running
  task is never preempted.
- Then: a task that is running, gating, done, canceled or failed is refused with 409; a full lane queues the task
  in lane order (CH-21), it is never refused; an empty reason with 400; an unknown
  task with 404; a call without the owner token with 401. Nothing changes and nothing is logged then.
- The board, `fanin overview` and the snapshot mark the task as `fix_lane`.
- Source: owner addition 2026-12-04 (also decision D5: re-mark old fix-like tasks). Test:
  `internal/owner/expedite_test.go`, `internal/sched/expedite_test.go`, `internal/api/owner_routes_test.go`,
  `cmd/fanin/cmd_owner_test.go`, `cmd/fanin/cmd_overview_test.go`. Mark: CHANGES.

**OA-33**
- Given: `notify.kind: ntfy` and an owner event of each kind.
- Then: one ntfy message is published per note, with `priority` 5 for a failed task, a task that needs the owner,
  a question or a hold set, 3 for a PR ready for go and 2 for a hold lifted; the topic is `notify.ntfy_topic`.
  The message names the project, the task id and a one-line reason.
- Source: owner addition 2026-12-04. Test: `internal/notify/ntfy_test.go`, `internal/notify/relay_test.go`. Mark: CHANGES.

**OA-34**
- Given: a note for a task.
- Then: the message's click URL is `<ui_url>/#/task/<id>` (the link of UI-17, no other format); it has no action
  buttons; the access token travels only as the `Authorization` header, never in the body or the log; absolute
  paths and token-like text in the reason are scrubbed.
- Source: owner addition 2026-12-04. Test: `internal/notify/ntfy_test.go`. Mark: CHANGES.

**OA-35**
- Given: two notes with the same key and state, such as the same failed task.
- Then: one message goes out; a note of the same key in a new state, or of another key, is sent.
- Source: owner addition 2026-12-04. Test: `internal/notify/ntfy_test.go`. Mark: CHANGES.

**OA-36**
- Given: ntfy answers with an error or is down.
- Then: `Notify` still returns at once; the failure is logged and the same note is retried with a doubling backoff
  (5 s up to 5 min) until it is sent, so no owner event is dropped and the scheduler is never blocked.
- Source: owner addition 2026-12-04. Test: `internal/notify/ntfy_test.go`. Mark: CHANGES.

**OA-37**
- Given: a host config without `notify.kind: ntfy`, or with it and an empty `ntfy_token_env` variable.
- Then: without ntfy nothing is sent and no queue runs; `ntfy_url`, `ntfy_topic` and `ui_url` are required with
  ntfy, `ntfy_token_env` is optional and only names a variable; an empty variable is refused at start.
- Source: owner addition 2026-12-04. Test: `internal/notify/ntfy_test.go`, `internal/config/notify_test.go`. Mark: CHANGES.

**OA-38**
- Given: ntfy is configured and the store gets a task that failed, a task that needs the owner (with and without
  an open question), a gate verdict "ready", and a ci hold set and lifted.
- Then: the relay turns each into one note (the task that already has an open question adds none, its question note
  covers it); events from before the daemon started are not replayed.
- Source: owner addition 2026-12-04. Test: `internal/notify/relay_test.go`. Mark: CHANGES.

**OA-39**
- Given: `fanin doctor`.
- Then: without ntfy config the `notify` row is `skip` and says off, never fail; with ntfy it is ok, or fail when
  the token variable is empty; the token value is never printed.
- Source: owner addition 2026-12-04. Test: `internal/doctor/doctor_test.go`. Mark: CHANGES.

**OA-40**
- Given: a running task and its worker calls `fanin_decide` with a routine question, 2 options, the chosen one and a
  one-line why.
- Then: fanind stores a pending decision on the task and logs `worker_decided`; it opens no question, the task stays
  `running` and exactly one event is added. The prompt tells the worker to decide a routine question itself and to
  use `fanin_ask` only for the owner-only classes (`faninmcp.NonRoutineClasses`).
- Source: owner addition 2026-12-05. Test: `internal/decide/decide_test.go`, `pkg/faninmcp/ask_test.go`,
  `internal/prompt/worker_test.go`. Mark: CHANGES.

**OA-41**
- Given: a task with a label in `owner.HighImpactLabels`, a call not marked routine, an invalid decision or a wrong
  run token.
- Then: `fanin_decide` is refused with an error that says to use `fanin_ask`; nothing is recorded and no event is
  logged.
- Source: owner addition 2026-12-05. Test: `internal/decide/decide_test.go`, `pkg/faninmcp/ask_test.go`. Mark: CHANGES.

**OA-42**
- Given: worker decisions.
- Then: `fanin decision list [--open]` (`--open`: pending or legacy open), the snapshot and the web UI show them with
  their state (pending, confirmed, overturned, void); `fanin decision confirm <id>` marks a pending one confirmed and
  logs `decision_reviewed`; an unknown ID is `ErrNotFound`.
- Source: owner addition 2026-12-05. Test: `internal/owner/decision_test.go`, `internal/decide/decide_test.go`. Mark: CHANGES.

**OA-43**
- Given: a decision that is already confirmed, overturned or void.
- Then: confirm is refused with `ErrDecisionResolved` (409) and changes nothing; overturn is refused the same way for
  an overturned or void one (a confirmed one is OA-96).
- Source: owner addition 2026-12-05. Test: `internal/owner/decision_test.go`, `internal/decide/decide_test.go`. Mark: CHANGES.

**OA-44**
- Given: a pending decision is overturned with a correction text.
- Then: while the task's run is live the correction is delivered to the worker; after the run a follow-up task is
  queued on the same project and linked on the decision. A failed delivery or queue records nothing, and an empty
  text is refused.
- Source: owner addition 2026-12-05. Test: `internal/owner/decision_test.go`. Mark: CHANGES.

**OA-45**
- Given: a running task and its worker calls `fanin_ask` without an owner-only `class` (secret, delete, release,
  deploy, irreversible), or with an unknown one.
- Then: without a class the tool answers that the question is routine and to use `fanin_decide`; fanind stores no
  question, the task state and its events stay as they are. An unknown class is refused (400). Each of the five
  classes still opens an owner question and waits. The planner and reviewer prompts carry the same rule.
- Source: owner addition 2026-12-05 (fanin-412). Test: `internal/ask/ask_test.go`, `pkg/faninmcp/ask_test.go`,
  `internal/plan/plan_test.go`, `internal/review/review_test.go`. Mark: CHANGES.

**OA-46**
- Given: worker decisions of which some carry the `important` flag (set through `fanin_decide`).
- Then: the flag is stored and shown in the API, `fanin decision list` (`IMPORTANT`) and the web UI,
  and important decisions are listed before the others.
- Source: owner addition 2026-12-05 (fanin-412). Test: `internal/store/decision_test.go`,
  `internal/decide/decide_test.go`, `cmd/fanin/cmd_decision_test.go`. Mark: CHANGES.

**OA-47**
- Given: the owner cancels a task that queued tasks wait on, without `--replacement`, and another open task of the
  project has the same title.
- Then: the title names no replacement: no code compares titles, the dependents are asked as in OA-22, and only
  `superseded_by` (OA-48, OA-49) makes a task the replacement.
- Source: owner addition 2026-12-05 (fanin-273); rewritten by owner decision 2026-12-05 (fanin-453: a title match
  guessed). Test: `internal/owner/cancel_test.go`. Mark: CHANGES.

**OA-48**
- Given: a failed or canceled task whose dependents are asked as stuck.
- When: the owner runs `fanin task supersede <old> <new>` (`POST /api/v1/tasks/{id}/supersede`, MCP
  `fanin_supersede`).
- Then: `old.superseded_by` is `new`, `task_superseded` records `<old> superseded by <new>[: <reason>]` with the
  actor, and each wait on old resolves to the end of the chain: a done end counts as done, an open end as waiting
  without a stuck question, so the open stuck questions close. Unknown ids, old equal to new, an old task that is
  not failed or canceled, a canceled or foreign new task, and a chain or wait cycle are refused (409; a missing new id is 400) naming the rule
  and change nothing.
- Source: owner decision 2026-12-05 (fanin-453). Test: `internal/owner/supersede_test.go`,
  `internal/api/supersede_route_test.go`, `cmd/fanin/supersede_test.go`. Mark: CHANGES.

**OA-49**
- Given: a replacement named on another write.
- When: `fanin task cancel <t> --replacement <r>`, `fanin task add --replaces <old>` or a task import with
  `replaces`.
- Then: the same rules as OA-48 set `superseded_by` in the same transaction and append `task_superseded` with the
  actor; cancel still moves the waits as in OA-22. A refused pair fails the whole write.
- Source: owner decision 2026-12-05 (fanin-453). Test: `internal/owner/supersede_test.go`,
  `internal/intake/replaces_test.go`. Mark: CHANGES.

**OA-50**
- Given: a project under `autopilot` and an open stuck question past its grace on a task that waits on a hold or a
  fix (a suspect wait, GH-49 or BR-6).
- Then: fanin does not answer it and arms no timer for it: the lift or the fix merge moves the task on. Other due
  questions are answered as usual. An unreadable wait table is an error, never an answer.
- Source: owner task fanin-608 (2026-12-06). Test: `internal/sched/auto_answer_test.go`. Mark: CHANGES.

**OA-51**
- Given: a `needs_owner` task (or `paused`, `failed`) whose last open question closes without a state change, or
  a `needs_owner` PR task whose live latest run reports `done_pr` with a PR after the move to the owner, also after
  a daemon restart.
- Then: a stopped task always has an open owner question. A closed last question is asked again at once as a
  `stuck` question with the current reason and options; the reconciliation pass (WD-8) asks too, even while another
  repair of the task waits out its backoff. A fresh `done_pr` moves the task back to `running`, closes its stuck
  question and gates the PR (OC-19); a result older than the move is not taken again. The scheduler test harness
  flags a stopped task without an open question after every step.
- Source: owner task fanin-685 (fanin-680 sat in `needs_owner` for hours without a question). Test:
  `internal/sched/owner_invariant_test.go`, `internal/sched/shape_oc_test.go`. Mark: CHANGES.

**OA-52**
- Given: the owner runs a workaround: hold add, hold lift, hold fix, task resume, task cancel with a replacement,
  task scope --add, task expedite, or answers a question with something other than its recommended option.
- Then: the command's transaction also logs one `owner_intervened` event with a kind key (`hold_add`, `hold_lift`,
  `hold_fix`, `task_resume`, `task_cancel_replace`, `task_scope_add`, `task_expedite`, `answer_off_recommendation`)
  and the task id (the fix task for a hold). A refused command, a cancel without a replacement, an answer that
  matches the recommendation and any answer or step by fanin (`answered_by` fanin, auto answers, pane answers) log
  none. The stats measure `owner_interventions` counts them, broken down by project or kind, in the stats API and in
  `fanin stats breakdown`.
- Source: owner task fanin-644. Test: `internal/owner/intervention_test.go`, `internal/store/question_test.go`, `internal/store/statsquery_test.go`,
  `internal/model/stats_interventions_test.go`, `internal/api/stats_interventions_test.go`, `cmd/fanin/cmd_stats_test.go`.
  Mark: CHANGES.

**OA-53**
- Given: a task with two open questions (a permission prompt and the worker's dialog).
- Then: `fanin answer <task> <n>` (CLI, `POST /api/v1/tasks/{id}/answer`, `fanin_answer`) without `--question` is
  refused with 409 `conflict`; the error lists each open question's ID, kind and options and names `--question`.
  Nothing is delivered or recorded and both questions stay open. With `--question ID` only that question is
  delivered and closed; the other stays open and the task stays `needs_owner` until none is left. No answer closes
  another open question as a side effect. With exactly one open question the answer needs no ID, as before,
  unless a timeout replaced it (WD-40).
- Source: owner, a Deny for a permission prompt landed as "Changes needed" on a mockup approval. Test:
  `internal/owner/answer_multi_test.go` (`TestOA53...`), `internal/api/owner_routes_test.go`. Mark: CHANGES.

**OA-54**
- Given: a `stuck` question whose cause no retry helps (its cause is not `transient`), for a task that open tasks wait on
  (`after`, also through another waiter), or for a task whose newest answered question is a `blocker` question the
  owner answered `Accept as it is`.
- Then: the question recommends `resume` (or `retry gate` where OA-13 offers it), never `cancel`: canceling would
  strand the waiters, and the owner has just ruled the PR acceptable. The question stays non-retryable, so the auto
  answer (OA-25) still leaves it to the owner. Without waiters and without such an answer the recommendation stays
  `cancel`.
- Source: owner task fanin-729 (a mockup with a review blocker the owner accepted was parked and the stuck question
  recommended `cancel` although four open tasks waited on it). Test: `internal/owner/stuck_test.go`
  (`TestStuckRecommendation`), `internal/sched/stuck_test.go`. Mark: CHANGES.

**OA-55**
- Given: queued or paused tasks of one project.
- Then: `fanin task move <task> --before <t2> | --after <t2> | --top | --bottom` (CLI, `POST /api/v1/tasks/{id}/move`,
  owner token needed) sets the task's rank to the midpoint between its new neighbours among the project's queued and
  paused tasks, and logs `task_moved` (detail `moved by the owner: before t2`). When no gap is left, the project's
  ranks are renumbered `RankGap` apart in one store transaction; a write error mid-renumber leaves the old order
  intact. An unknown task or reference is 404, a task or reference that is not queued or paused and a move across
  projects are 409, a missing or unknown placement and a move relative to itself are 400, a missing token is 401.
  Dependencies (`--after`) are not touched. A fix-lane task (`fix_lane_seq` not 0) moved against another one, or with
  `--top` or `--bottom`, also takes that place in the lane: the existing `fix_lane_seq` values of the project's queued
  and paused lane tasks are handed out again in the new order, in the same transaction, and the queue revision is
  bumped. No value is added, no other project's value changes and no `lane_slots` row is taken or freed. A move between
  a lane task and a task outside the lane is 409; the message names both tasks and says that the fix lane keeps its own
  order, and nothing is changed or logged. The lane order is not the whole pick order: ready tasks are picked by
  priority, open PR, milestone, owner task, overlap with an active PR, then lane order (between two lane tasks only),
  then rank, so a task outside the lane can be picked before a lane task; only the lane's extra slot goes by lane order
  alone. A batch takes `rank-top` and `rank-after:<t>` besides the four placements: they set the rank only, never the
  lane, also next to a task on the other side of its edge (OA-61); `task move` refuses them with 400.
  A move committed before a slot frees decides the next start, also when both commit during a scheduler step (CH-90).
- Source: owner task fanin-402 (2026-12-07), fanin-1137, fanin-1621. Test: `internal/owner/move_test.go`,
  `internal/store/rank_test.go`, `internal/store/move_lane_test.go`, `internal/sched/lane_slots_test.go`,
  `internal/api/move_route_test.go`, `cmd/fanin/cmd_task_move_test.go`. Mark: CHANGES.

**OA-56**
- Given: a request to `POST /api/v1/decisions/{id}/confirm` or `POST /api/v1/decisions/confirm`, or `fanin decision confirm`.
- Then: the daemon answers 410 `gone` with a message that names fanin-1063 and says the merge confirms a decision; nothing is
  confirmed and no `decision_reviewed` is logged; the CLI exits 1 with that message. The owner service keeps
  `ConfirmDecision(s)` for an early confirm, which no route or screen calls.
- Source: owner task fanin-1064 (replaces fanin-773). Test: `internal/api/decision_routes_test.go` (`TestConfirmRoutesGone`),
  `internal/owner/decision_test.go`, `cmd/fanin/cmd_decision_test.go`. Mark: CHANGES (rewritten).

**OA-57**
- Given: the web UI's script and markup.
- Then: there is no "Accept all", no `actionAcceptAll`, no accept sheet and no `/decisions/confirm` call in the web UI.
- Source: owner task fanin-1064 (replaces fanin-773). Test: `internal/api/decision_routes_test.go` (`TestWebHasNoAcceptAll`).
  Mark: CHANGES (rewritten).

**OA-58**
- Given: a review `blocker` question (`allow_text` true) and, for the unpark case, a `parked` question of the same task.
- Then: `answer --question <id> --text NOTE <n>` on any non-stuck question that allows text picks option n and stores
  `<label>: NOTE`; an option number out of range is refused and the question stays open. Answering the `parked`
  question (Unpark) resumes the task but leaves an open `blocker` question open until the owner answers it.
- Source: owner task fanin-802 (2026-12-10). Test: `internal/owner/blocker_text_test.go`. Mark: CHANGES (new).

**OA-59**
- Given: a `stuck` question for a fix-lane task (`fix_lane`) whose cause no retry helps (its cause is not `transient`), with no
  waiters and no accepted blocker.
- Then: the question recommends `retry gate` where OA-13 offers it (a PR exists and only the gate is pending), else
  `resume`, never `cancel`: the fix lane is stuck until the owner unparks it, which is what the parked question's
  text recommends too (CH-40), so the recommended index and the note agree.
- Source: owner task fanin-847 (honeycomb-340: the note said "Recommended: unpark it" while `recommended` pointed at
  `cancel`). Test: `internal/owner/stuck_test.go` (`TestStuckFixLaneRecommendation`). Mark: CHANGES (new).

**OA-60**
- Given: a `stuck` question for a failed, paused or needs_owner task whose cause no retry helps (its cause is not `transient`)
  and that has an open PR (the task's `pr` or the last run's reported PR) or dependents.
- Then: the question recommends `resume`, never `cancel`. A task with neither still recommends `cancel` (OA-54).
- Source: owner task fanin-921. Test: `internal/owner/stuck_test.go` (`TestStuckOpenPRRecommendation`). Mark: NEW.

**OA-61**
- Given: queued and paused tasks of one project, a running task, a task of another project.
- Then: `POST /api/v1/projects/{p}/queue/batch` (owner token; CLI `fanin task batch <p> [--revision N]
  <task>=top|bottom|before:<t>|after:<t>|high|normal|low ...`; owner MCP `fanin_queue_batch`) applies its ops (a
  priority change, a move, or both, priority first) in one store transaction: all or none, one `task_prioritized` or
  `task_moved` per op. A chain moves as one block (head first, each kid `after` the one before). The answer carries the
  project's queue revision and the undo: the inverse batch (old priorities, then each moved task `after` its old
  predecessor or `top`, in the old order; with fix-lane tasks, first the lane order (`after` or `top` among lane
  tasks), then the rank order, with `rank-after` or `rank-top` wherever the task or its predecessor is a lane task,
  OA-55) guarded by that revision. A chain's kid on the other side of the fix lane's edge from its head is left out of
  the block. The queue revision is bumped by store triggers on
  every insert, delete or change of state, rank, priority, fix lane, waits or project of a queued or paused task,
  whatever code wrote it; a change to a running task or another project leaves it. A batch whose revision is no
  longer the queue's is 409 `stale` ("the queue changed ... read it again") and changes nothing. No ops or more than
  `MaxQueueBatchOps`, an op with neither priority nor place, a bad placement or priority are 400; a task that is not
  queued (priority) or not queued or paused (move), or one of another project, is 409; an unknown task or project 404;
  a missing token 401.
- Source: owner task fanin-805 (queue view 4/7, mockup v2 approved 2026-12-09). Test:
  `internal/store/queue_revision_test.go`, `internal/owner/queue_batch_test.go`, `internal/api/queue_batch_route_test.go`,
  `cmd/fanin/cmd_task_batch_test.go`, `internal/ownermcp/ownermcp_test.go`. Mark: CHANGES (new).

**OA-62**
- Given: a queue batch and the scheduler starting a task of the same project.
- Then: the start and the batch never interleave (one store write transaction each). A task that started before the
  batch refuses the whole batch (409, ops before it roll back). A start that comes mid-batch waits for the batch's
  commit and then goes through; the batch is applied whole, and its undo is refused because the start bumped the queue
  revision.
- Source: owner task fanin-805. Test: `internal/owner/queue_batch_test.go` (`TestQueueBatchRace`, a test seam runs the
  start from inside the batch's transaction). Mark: CHANGES (new).

**OA-63**
- Given: a replacement named by `fanin task cancel --replacement`, `fanin task add --replaces`, `fanin task
  supersede` or fanind's scope replacement (SC-14), while the replacement is still open.
- Then: in the same transaction the replacement inherits what made the old task a fix: the fix lane with the old
  task's place (`fix_lane_seq`, the earlier of both) and fix cause, the `fix_task` of the suspect tests (`--fix-for`
  links) and of the active ci holds, the lane tasks queued behind it (`duplicate_of`), and the old task's priority
  when it ranks higher. A done or merged replacement inherits nothing. A store error rolls back the whole write.
- Source: owner task fanin-971. Test: `internal/owner/inherit_test.go`. Mark: CHANGES.

**OA-64**
- Given: a worker takes a decision with `fanin_decide`.
- Then: the worker prompt and the tool's answer tell it to write the chosen behaviour into the spec or concept
  document of the affected feature in the same PR as normal spec text (no decision log), an architecture decision with
  a rationale into an ADR the spec links, and to name the decision under `## Decisions (self)` in the PR description
  with a link to that spec section, or with `no spec impact: <reason>`; the prompt says the merge of the PR confirms
  it, no owner reviews it; the review enforces it (OC-52, OC-68).
- Source: owner task fanin-767. Test: `internal/prompt/worker_test.go`, `pkg/faninmcp/ask_test.go`. Mark: CHANGES.

**OA-65**
- Given: the owner overturns a decision (`fanin decision overturn`).
- Then: the correction delivered to the live worker and the text of the follow-up task both say to update the spec
  or concept document of the affected feature to the corrected behaviour in the same PR.
- Source: owner task fanin-767. Test: `internal/owner/decision_test.go`. Mark: CHANGES.

**OA-66**
- Given: the owner answers a worker's `fanin_ask` question with an option or free text.
- Then: the tool result after the answer says that an answer which decides how the project behaves goes into the
  spec or concept document of the affected feature in the worker's PR, as for a decision of its own.
- Source: owner task fanin-767. Test: `pkg/faninmcp/ask_test.go`. Mark: CHANGES.

**OA-67**
- Given: a replacement named by cancel `--replacement`, `task add --replaces`, `task supersede` or fanind's scope
  replacement (SC-14), while the replacement is queued or paused.
- Then: in the same transaction the replacement takes the rank (queue place) of the replaced task, so the tasks ranked
  behind the old one stay behind the replacement; every `after` on the old task points at the replacement (OA-22). The
  `task_superseded` detail ends with `; inherited rank <n>`. A replaced task without a rank (0) leaves the replacement
  at its append place and the detail ends with `; replaced task has no rank, replacement keeps its own place`.
- Source: owner task fanin-1028. Test: `internal/owner/rank_inherit_test.go`. Mark: CHANGES.

**OA-68**
- Given: the owner token's `POST /api/v1/tasks/{id}/go` or `/cancel` (the CLI, the web UI, an agent).
- Then: the command is checked as before (409 and 404 unchanged) and stored as a pending confirmation: 202
  `wire.Confirmation` (`id`, `action`, `task`, `expires_at`, 15 minutes on the injected clock) and a
  `confirmation_requested` event. The task does not change until the confirm token calls
  `POST /api/v1/confirmations/{id}/approve`, which re-checks the task and runs the go or cancel in one transaction; `/deny`
  closes it without applying. `GET /api/v1/confirmations` lists the pending ones. `resume`, `answer` and `release` stay immediate.
- Source: owner task fanin-289-api-confirm-store (ADR-0023). Test: `internal/store/confirmation_test.go`,
  `internal/owner/confirm_test.go`, `internal/api/confirm_routes_test.go`, `internal/api/owner_routes_test.go`,
  `cmd/fanin/cmd_owner_test.go`. Mark: CHANGES (new).

**OA-69**
- Given: a pending confirmation and the owner token, the queue token, no token or a wrong one.
- Then: approve and deny answer 401 `unauthorized` and apply nothing; only the confirm token passes. The confirm token on
  go, cancel or any other command is 401 too. A session and a proxy user are no confirm credential.
- Source: owner task fanin-289-api-confirm-store. Test: `internal/api/confirm_routes_test.go`. Mark: CHANGES (new).

**OA-70**
- Given: a pending confirmation at or past its `expires_at`.
- Then: approve is 409 `conflict` naming the expiry, applies nothing and closes the row `expired`; deny does the same.
  A pending row past its expiry lists as `expired`, never as pending.
- Source: owner task fanin-289-api-confirm-store. Test: `internal/store/confirmation_test.go`,
  `internal/owner/confirm_test.go`, `internal/api/confirm_routes_test.go`. Mark: CHANGES (new).

**OA-71**
- Given: a pending confirmation whose task changed state before the approval (a go on a task no longer in gating, a cancel of
  a task that ended).
- Then: approve is 409 `conflict` with the go's or cancel's own reason, applies nothing and closes the row `denied`.
- Source: owner task fanin-289-api-confirm-store. Test: `internal/owner/confirm_test.go`, `internal/api/confirm_routes_test.go`. Mark: CHANGES (new).

**OA-72**
- Given: a confirmation that was approved.
- Then: a second approve is 409 `conflict` and appends no second `owner_go`; the go applied once.
- Source: owner task fanin-289-api-confirm-store. Test: `internal/store/confirmation_test.go`,
  `internal/owner/confirm_test.go`, `internal/api/confirm_routes_test.go`. Mark: CHANGES (new).

**OA-73**
- Given: no confirm token (`owner_confirm_token_env` unset or its variable empty), or a store that cannot be written.
- Then: go and cancel answer 500 `internal` naming `owner_confirm_token_env` and the fix, store nothing and change nothing; an
  empty bearer never matches the unset token.
- Source: owner task fanin-289-api-confirm-store. Test: `internal/api/confirm_routes_test.go`. Mark: CHANGES (new).

**OA-74**
- Given: a pending confirmation and a restart of fanind.
- Then: the row is still pending after the store reopens, with the same id and expiry.
- Source: owner task fanin-289-api-confirm-store. Test: `internal/store/confirmation_test.go` (`TestConfirmationSurvivesReopen`). Mark: CHANGES (new).

**OA-75**
- Given: `owner_confirm_token_env` in `fanin.yaml`.
- Then: it is an upper-case variable name that differs from `owner_token_env` and `queue_token_env`, else the config is invalid
  (rule `confirm-token`). Its value is a secret for the workers' environment. `fanin doctor` fails when it is unset, empty or
  holds the owner token's value; `api.New` refuses a confirm token equal to the owner or queue token.
- Source: owner task fanin-289-api-confirm-store. Test: `internal/config/confirm_token_test.go`,
  `internal/doctor/confirm_test.go`, `internal/api/confirm_routes_test.go`. Mark: CHANGES (new).

**OA-76**
- Given: `fanin go <task>` or `fanin task cancel <task>` with the owner token, and `fanin confirm <id>` or `fanin deny <id>`.
- Then: go and cancel request the action and print `<task>: <action> waits for the owner's confirmation <id> until
  <expiry>; approve: fanin confirm <id>, deny: fanin deny <id>`, exit 0, and change nothing. `fanin confirm` and
  `fanin deny` send the approve or deny with the confirm token from `FANIN_CONFIRM_TOKEN` and print the daemon's
  answer; a closed or expired confirmation exits 1 with the daemon's message. No output contains the token.
- Source: owner task fanin-656. Test: `cmd/fanin/cmd_confirm_test.go`. Mark: CHANGES (new).

**OA-77**
- Given: `fanin confirm`, `fanin deny`, `fanin go --confirm` or `fanin task cancel --confirm` without `FANIN_CONFIRM_TOKEN`,
  and `--confirm` with it.
- Then: without the variable each exits 2 with the fix naming `FANIN_CONFIRM_TOKEN` and sends nothing. With it,
  `--confirm` requests with the owner token and approves with the confirm token in one command; when the approval
  fails it exits 1 and names the still pending id.
- Source: owner task fanin-656. Test: `cmd/fanin/cmd_confirm_test.go`. Mark: CHANGES (new).

**OA-78**
- Given: `fanin_go` or `fanin_cancel` of the owner MCP with `confirm: true`.
- Then: the tool only requests the action and answers the same pending line as the CLI, then that only the owner
  approves it (`fanin confirm <id>` or Approve in the web UI) and that no MCP tool can approve it. There is no approve or
  deny tool, and the task does not change.
- Source: owner task fanin-656. Test: `cmd/fanin/cmd_mcp_test.go` (`TestOwnerMCP`), `internal/ownermcp/ownermcp_test.go`.
  Mark: CHANGES (new).

**OA-79**
- Given: the web UI's `POST /api/v1/confirmations/session` with a token, then approve or deny with the cookie.
- Then: the right confirm token sets `fanin_confirm` (HttpOnly, SameSite=Strict, path `/api/v1/confirmations`, 8 hours)
  and the cookie approves from the UI's own origin without a bearer. A wrong, empty or owner token is 401 and sets no
  cookie; without the owner it is 401; without a configured confirm token 500. The cookie is 403 cross-site, 401 beside
  the owner bearer, 401 when signed with the owner token's key or expired; sign-out drops it (ADR-0024).
- Source: owner task fanin-656. Test: `internal/api/confirm_session_test.go`. Mark: CHANGES (new).

**OA-80**
- Given: a daemon with a confirm token, a pending confirmation and an unlocked confirm session.
- Then: no file of the embedded web UI, no snapshot, confirmations list or whoami answer contains the confirm token.
- Source: owner task fanin-656. Test: `internal/api/confirm_session_test.go`. Mark: CHANGES (new).

**OA-81**
- Given: `fanin mcp` without `--tier` (the read-only tier, `internal/apimcp`).
- Then: the tool list is exactly the pinned golden (`fanin_status`, `fanin_tasks`, `fanin_task`, `fanin_runs`,
  `fanin_events`, `fanin_questions`, `fanin_hosts`); every tool has the `fanin_` prefix and `readOnlyHint` with a closed
  world, so no tool can change state; an unknown argument is refused with -32602 naming it. The server's client is an
  interface of read methods only (compile-time).
- Source: owner task fanin-289. Test: `internal/apimcp/apimcp_test.go`. Mark: CHANGES (new).

**OA-82**
- Given: the same fixed daemon answers for the API client and for the read-only MCP tools.
- Then: each tool's JSON equals the client call's JSON (`fanin_hosts` the snapshot's hosts, `[]` when none), with the
  filters passed on, and no request carries an Authorization header.
- Source: owner task fanin-289. Test: `internal/apimcp/apimcp_test.go`. Mark: CHANGES (new).

**OA-83**
- Given: a read-only tool whose daemon call fails, or a call without its required argument.
- Then: an API error is an `IsError` result with status, code and message; an unreachable daemon names the URL and
  `FANIN_URL`; a missing or conflicting argument is refused before any call.
- Source: owner task fanin-289. Test: `internal/apimcp/apimcp_test.go`. Mark: CHANGES (new).

**OA-84**
- Given: `fanin mcp` with no flag, with `--tier read`, with `--tier owner` with and without `FANIN_TOKEN`, and with an
  unknown tier or an argument.
- Then: the default and `read` serve the read-only tools and ignore any token; `owner` serves the owner tools, none of
  which approves a confirmation; `owner` without the token and every bad tier or argument exit 2 naming the fix.
- Source: owner task fanin-289. Test: `cmd/fanin/cmd_mcp_test.go`. Mark: CHANGES (new).

**OA-85**
- Given: the queue-tier server (`internal/queuemcp`) with a queue client, and with none.
- Then: with a client the tool list is exactly `fanin_task_add`, a write tool with a closed world, and an unknown
  argument is refused with -32602 before any call; with no client no tool is listed.
- Source: owner task fanin-428. Test: `internal/queuemcp/queuemcp_test.go`. Mark: CHANGES (new).

**OA-86**
- Given: a fake daemon behind the queue-tier tool.
- Then: `fanin_task_add` sends one `POST /api/v1/tasks` with `Authorization: Bearer <queue token>` and the body of
  its arguments (`project`, `task`, `priority`, `after`, `model`, `allowed_paths`, or `analyze` / `plan` as the shape), and answers the
  queued task.
- Source: owner task fanin-428. Test: `internal/queuemcp/queuemcp_test.go`. Mark: CHANGES (new).

**OA-87**
- Given: `fanin_task_add` in the queue tier with a missing project, a missing or doubled shape, an unknown project, an
  unknown `after` id, a wrong token or an unreachable daemon.
- Then: each is an `IsError` result naming the cause; the first three send nothing; the daemon's refusals show its
  message (known projects, the bad id, the 401); an unreachable daemon names the URL and `FANIN_URL`.
- Source: owner task fanin-428. Test: `internal/queuemcp/queuemcp_test.go`. Mark: CHANGES (new).

**OA-88**
- Given: `fanin mcp --tier queue` with and without `FANIN_QUEUE_TOKEN`, and with only the owner token set.
- Then: with the variable it serves only `fanin_task_add`; without it, even with `FANIN_TOKEN`, it exits 2 naming
  `FANIN_QUEUE_TOKEN`.
- Source: owner task fanin-428. Test: `cmd/fanin/cmd_mcp_test.go` (`TestOA84McpTierSelectsTheServer`). Mark: CHANGES (new).

**OA-89**
- Given: a task whose history holds auto_answered, arbiter_ruled, late_result and reconciled events.
- Then: its `task_loop` row counts the auto answers and the arbiter rulings, and each run's row keeps the seq of its
  newest late result and of its newest late result decision (a reconciled with a late-result prefix); another
  reconciled reason decides none.
- Source: arch review E14, owner task fanin-853. Test: `internal/store/oafacts_test.go`. Mark: CHANGES (new).

**OA-90**
- Given: a database before migration 0096 with those events.
- Then: the migration backfills the same counts and seqs from the events; a task without events gets zeros.
- Source: arch review E14, owner task fanin-853. Test: `internal/store/oafacts_test.go`. Mark: CHANGES (new).

**OA-91**
- Given: a task auto-answered before.
- Then: `AutoAnswer` counts the limits from the task's `auto_answered` and `auto_resumed` events, so no counter can
  drift (AU-7); the facts row keeps counting the auto answers.
- Source: arch review E14, owner task fanin-853. Test: `internal/owner/autofacts_test.go`. Mark: CHANGES (new).

**OA-93**
- Given: the non-test files of `internal/sched`, `internal/owner` and `internal/arbiter`.
- Then: none outside the shrinking `eventsReaders` list calls `Store.Events`; a file on the list that no longer calls
  it fails too, so the list only shrinks. The API read routes may keep the call. The limits on self-help read three
  event types by query (`Store.TaskEventsOfType`), since they are counted from events by design (AU-7).
- Source: arch review E14, owner task fanin-853. Test: `internal/sched/eventsguard_test.go`. Mark: CHANGES (new).

**OA-94**
- Given: planted source with a `Store.Events` call, and look-alikes (`Events(ctx)`, `EventsAfter`, a constant).
- Then: the guard finds the planted call and none of the look-alikes.
- Source: arch review E14, owner task fanin-853. Test: `internal/sched/eventsguard_test.go`. Mark: CHANGES (new).

**OA-95**
- Given: a queued, paused or waiting fix-lane task, an owner token.
- Then: `fanin task expedite <task> --reason TEXT --now` (`POST /api/v1/tasks/{id}/expedite` with `"now": true`) puts
  the task in the fix lane as OA-32 does and marks it to start now (`tasks.start_now`); the ack says `in the fix lane,
  starts now`, the snapshot task has `start_now`, `task_expedited` has the detail `expedited by the owner: <reason>
  (start now)` and the attr `start_now=true`, and one `owner_intervened` `task_expedite` is logged. A task already in
  the lane only takes the mark, without a duplicate check. A duplicate match without `force` sets no mark; with `force`
  it does. The mark is gone once the task leaves queued. Without `now` nothing is marked.
- Source: owner request 2026-12-17 (fanin-1056). Test: `internal/owner/expedite_now_test.go`,
  `internal/api/owner_routes_test.go`, `cmd/fanin/cmd_owner_test.go`. Mark: CHANGES (new).

**OA-96**
- Given: a task with pending worker decisions whose PR merges, by fanind or elsewhere.
- Then: in the merge's transaction every pending, legacy open and void decision of the task becomes `confirmed` with
  `resolved_by` `merge` and the PR number, one `decision_reviewed` each ("confirmed by merge of PR #<n>"); an
  overturned one stays. The owner can still overturn a confirmed decision: it always becomes a follow-up task, even
  while a run of the task is live.
- Source: owner decision 2026-12-17 (fanin-1063). Test: `internal/store/decision_test.go`,
  `internal/sched/decision_merge_test.go`, `internal/owner/decision_test.go`, `cmd/fanin/cmd_decision_test.go`.
  Mark: CHANGES (new).

**OA-97**
- Given: a task with pending decisions that moves to `done` or `canceled` without a merge.
- Then: in the same transaction its pending and legacy open decisions become `void` with `resolved_by` `task_end`, one
  `decision_reviewed` each; none stays unsettled, and a void decision cannot be overturned.
- Source: owner decision 2026-12-17 (fanin-1063). Test: `internal/store/decision_test.go`. Mark: CHANGES (new).

**OA-98**
- Given: decisions still `open` (recorded for the owner's review) when the store opens with schema 101 or later.
- Then: each is confirmed with `resolved_by` `migration`, one `decision_reviewed` each, and one log line counts them;
  a second open changes and logs nothing.
- Source: owner decision 2026-12-17 (fanin-1063). Test: `internal/store/decision_test.go`. Mark: CHANGES (new).

**OA-99**
- Given: a worker records a decision with `fanin_decide`.
- Then: no owner surface reports it as an owner item: `fanin wait --owner` skips `worker_decided` and returns the next
  owner event, the notification relay sends no note, `fanin overview` has no decision section, and the decision is
  stored `pending`, so the web UI's open count stays 0.
- Source: owner decision 2026-12-17 (fanin-1063). Test: `internal/api/owner_routes_test.go`,
  `internal/notify/relay_test.go`, `cmd/fanin/cmd_decision_test.go`. Mark: CHANGES (new).

**OA-100**
- Given: a paused, needs_owner or failed task and `fanin task resume <task> --note TEXT` (owner tier; the API body's
  `note`).
- Then: the note is trimmed and stored as an `owner_note` event on the task in the resume's transaction, and the task's
  next run's prompt carries it once under "Note from the owner:", the runs after it do not; an empty or blank note is
  refused with a bad request before anything changes; without `--note` no event is stored, unless the latest run
  reported `blocked` (OA-104).
- Source: owner request 2026-12-17 (fanin-1049). Test: `internal/owner/hand_note_test.go`,
  `internal/sched/hand_note_test.go`, `internal/api/owner_routes_test.go`, `cmd/fanin/cmd_owner_test.go`.
  Mark: CHANGES (new).

**OA-101**
- Given: `fanin answer <task> … --note TEXT` on an open question whose answer queues the task for a fresh run (a stuck
  question's resume, redirect or open-pr, or a question of a task without a live run).
- Then: the note is stored as an `owner_note` event in the answer's transaction and reaches the next run as in OA-100,
  whatever the question's `allow_text` says; `allow_text` stays the rule for the free-text answer. An empty note is
  refused before the answer is recorded.
- Source: owner request 2026-12-17 (fanin-1049). Test: `internal/owner/hand_note_test.go`. Mark: CHANGES (new).

**OA-102**
- Given: a note on a resume of a task that cannot resume, or on an answer after which the task is not queued (cancel,
  release dependents, a question of a live run, a parked, milestone, gated or mockup answer, a plan task, a stuck question or revision that went stale). A run whose spawn failed does not consume the note: the retried run carries it.
- Then: the command is refused with `no next run` (HTTP 409; a task that cannot resume keeps its `not resumable`
  error), the answer is not recorded, the question stays open and no `owner_note` is stored.
- Source: owner request 2026-12-17 (fanin-1049). Test: `internal/owner/hand_note_test.go`. Mark: CHANGES (new).

**OA-103**
- Given: a task with a `task_expedited` event is superseded (`fanin task cancel --replacement`, `task add --replaces`,
  `task supersede`, fanind's scope or lane duplicate replacement), and the replacement is open and got the fix lane
  (OA-63).
- Then: in the same transaction the replacement gets `task_expedited` with the original detail plus `from <old>` and
  the attr `inherited_from`, without `start_now`, and the `task_superseded` detail names both tasks. So it passes a ci
  hold as the old task did (MG-8), also after a replacement of a replacement; a stop hold still stops it. The copy is
  no owner touch and no steering (SF-59). A task that was not expedited passes nothing on, a done or merged replacement
  inherits nothing, and a store error rolls back the whole supersede.
- Source: owner task fanin-1128. Test: `internal/sched/hold_expedite_test.go`, `internal/owner/inherit_test.go`,
  `internal/model/stats_touch_test.go`. Mark: CHANGES (new).

**OA-104**
- Given: a task whose latest run reported `blocked`, and the owner answers its stuck question `resume` without a note
  or typed text, or runs `fanin task resume` without `--note`.
- Then: `owner.ResumeWithoutNote` is stored as an `owner_note` event in the resume's transaction and reaches the next
  run's prompt as in OA-100: once, kept when a spawn fails, rolled back with the resume. A note or typed text replaces
  the sentence. fanind's own answers and resumes, a plan task, a task without a run, a run that did not report
  `blocked` and every other option store none. The `resume` option of a plan task's stuck question does not say that a
  note reaches the run.
- Source: owner task fanin-1298. Test: `internal/owner/hand_note_test.go`, `internal/sched/hand_note_test.go`,
  `cmd/fanin/cmd_owner_test.go`. Mark: CHANGES (new).

**OA-105**
- Given: a worker's dialog with several questions.
- Then: each question becomes its own owner question once the one before it is answered, with its own options; the
  option whose label holds `(Recommended)` is the recommended one, else the first. A question that appears while an
  answer is being delivered waits for it and never supersedes the answered question. `Type something else` is a
  free-text option like `Type something.` (OA-21).
- Source: owner task fanin-1750. Test: `internal/owner/dialog_test.go`, `internal/sched/dialog_pages_test.go`. Mark: NEW.

**OA-106**
- Given: a task in `gating` whose PR fanind knows at a head, and the owner token's go.
- Then: the pending confirmation stores the PR and the full head. Approving after a push (a gated or verdict head
  that differs) is 409 naming both short heads, closes the row `denied` and records no `owner_go`; the task still
  waits in `gating`, and a second approve is `ErrConfirmClosed`. A head that cannot be read is refused and closes the
  row too. A go request while fanind knows no PR head, or while the gated head is newer than the latest verdict's, is
  409 and stores nothing; a go for a new head is a new row. The
  applied `owner_go` carries the stored head. Approve and cancel behave so with the token and with the confirm session.
- Source: owner task fanin-1700. Test: `internal/owner/confirm_head_test.go`, `internal/api/confirm_head_test.go`.
  Mark: CHANGES (new).

**OA-107**
- Given: a go confirmation whose task's latest verdict, read on the server, has the reason `guarded_path` (an owner
  path, QL-16, or a loosened guard, QL-6).
- Then: approving with the bare confirm token is 403 naming the confirm session, applies nothing and leaves the row
  pending; the web UI's signed-in confirm session approves the same row on the same head. The token is refused the
  same way while the head's latest verdict is not ready for the go, and works after the ready verdict. After a push the
  token's approve is OA-106's refusal and closes the row. The scheduler's ready verdict of such a PR carries the
  reason. A cancel of such a task stays confirmable by the token. The `Go` answer of the task's gated question (owner
  token) is 403 in the same cases, naming `fanin go` and the session; no `owner_go` is recorded and the question stays
  open.
- Source: owner task fanin-1700. Test: `internal/owner/confirm_head_test.go`, `internal/owner/gated_go_test.go`,
  `internal/api/confirm_head_test.go`, `internal/sched/gate_go_test.go`. Mark: CHANGES (new).

**OA-108**
- Given: a pending go confirmation and a store whose write fails at the approve.
- Then: the row stays pending and no `owner_go` is recorded; the next approve applies the go once, and a second
  approve of the same id is `ErrConfirmClosed`.
- Source: owner task fanin-1700. Test: `internal/owner/confirm_head_test.go`. Mark: CHANGES (new).

**OA-109**
- Given: a store with confirmations from before migration 0128: an open go, an open cancel and an approved go.
- Then: the migration ends the open go as `denied` with a stale reason; the cancel and the approved go are unchanged.
- Source: owner task fanin-1700. Test: `internal/store/confirmation_head_test.go`. Mark: CHANGES (new).
