## Await, stall, nudge budgets

These scenarios cover waiting for a worker's result and nudging it when it stops.

**AW-1**
- Given: a worker prints a status line in its reply.
- Then:
  - The line is taken only when printed after the last nudge marker.
  - Not as a status: lines inside the echoed prompt, a nudge text sitting in the input box, and a line cut at
    the screen edge.
  - A wrapped line is joined first.
- Source: `lib.sh status_line`, `await.sh:116-126`. Test: `internal/api/report_routes_test.go`, `internal/report/report_test.go`. Mark: CHANGES (C-REPORT).
  `fanin_report` replaces the scraping; a report counts only when it comes from the current run's token.

**AW-2**
- Given: a long BLOCKED question.
- Then: it stays one line, cut to 400 chars.
- Source: `await.sh:116-126`. Test: `internal/model/result_test.go`, `internal/report/report_test.go`. Mark: PARITY (field caps, ADDENDUM
  §2.10.1-5).

**AW-3**
- Given: a background agent, subagent or shell footer is live.
- Then: keep waiting (up to 50 waits, `MAX_BG_WAITS`) and pick up the later status. A stale footer far up the
  scrollback does not count.
- Source: `await.sh:149-167`. Test: `internal/runtime/herdr/observe_test.go`. Mark: PARITY.

**AW-4**
- Given: a pane unchanged for 3 slices of 300 s (only timers or a spinner change).
- Then: `NO-STATUS stalled:quiet`. Real output resets the count.
- Source: `await.sh:95-114`. Test: `internal/runtime/herdr/observe_test.go`. Mark: CHANGES (C-REPORT).
  A stall is a missing heartbeat for `stall_after`: the agent hooks' (AW-21) or `fanin_progress`. The pane
  fingerprint stays as a fallback for runs without hooks (AW-23).

**AW-5**
- Given: a background shell whose tail stays the same for one 20 min window.
- Then: `stalled:bg-shell`. A change restarts the window.
- Source: `await.sh:149-167`. Test: `internal/runtime/hc/observe_more_test.go`, `internal/runtime/herdr/observe_test.go`. Mark: CHANGES (C-REPORT), same as AW-4.

**AW-6**
- Given: a herdr read fails.
- Then: retry 3× at 30 s, then `herdr unreachable`. The loop ends `ERROR` and never nudges or blocks the worker. A
  hiccup between two samples is re-read and not taken as "settled".
- Source: `await.sh:48-64`, `loop.sh:561`. Test: `internal/runtime/herdr/observe_test.go`. Mark: PARITY.

**AW-7**
- Given: an idle worker whose pane reads empty once.
- Then: read again, never NO-STATUS. A gone agent has no retry.
- Source: `await.sh:48-64`. Test: `internal/runtime/herdr/observe_test.go`. Mark: PARITY.

**AW-8**
- Given: text fanin sent (the start prompt, a nudge, a resume) left unsent in an idle worker's input box, at any
  point in the run.
- Then: after every input fanin sends, the observer confirms from the screen that the box is empty or the agent
  works. While the text stays, it presses Enter, at most `UnsentEnters` (2) times per input, and after an Enter waits
  at most `SubmitGrace` (120 s) for "working" without sending `idle`. Text still unsent after the last Enter is one
  `stalled` event with reason `unsent-input` (run attr `unsent_input`) instead of `idle`, which takes the AW-10 stall
  ladder. An empty box gets no Enter; text fanin did not send (the owner typing, claude's grey suggestion) is left
  alone. What counts as fanin's text is AW-48.
  A paste placeholder (`❯ [Pasted text #1 +42 lines]`) counts as unsent text even where the box frame is not
  readable. The ladder's hand-over of such a stall names the cause `message not submitted`, never `no status`, and
  rolls over to a fresh run while `runs < max_runs_per_task`; the owner is asked only after that.
- Source: `await.sh:73-91`. Test: `internal/runtime/herdr/observe_test.go`, `internal/runtime/hc/observe_more_test.go`, `internal/sched/attrs_test.go`, `internal/sched/budget_test.go`. Mark: CHANGES (the bash loop pressed Enter only on `--resume`).

**AW-9**
- Given: an approval dialog or an AskUserQuestion dialog.
- Then:
  - `blocked NO-STATUS dialog: <question + options>`, and the loop ends `blocked <agent>: dialog: …`.
  - It says "unreadable" when no text can be read.
  - A numbered list in a normal reply is no dialog.
- Source: `await.sh:116-126`, `loop.sh:565-571`. Test: `internal/owner/owner_test.go`, `internal/runtime/herdr/observe_test.go`, `internal/sched/owner_test.go`. Mark: CHANGES (C-LOOP).
  It becomes an `owner_questions` row (`needs_owner`), shown in the UI under Needs you, and one note to the owner. The same
  dialog again asks nothing new; a changed dialog supersedes the open question. An unreadable dialog is asked with
  its screen text (AW-70).

**AW-10**
- Given: NO-STATUS with a stall mark.
- Then: one stall nudge. A second stall gives `blocked …: no progress for 20 min after the stall nudge; tail: …`.
- Source: `loop.sh:572-580`. Test: `internal/prompt/handover_test.go`, `internal/sched/budget_faults_test.go`, `internal/sched/budget_test.go`, `internal/sched/timer_test.go`. Mark: CHANGES (C-BUDGET).
  The second stall may roll over to a fresh run while `runs < max_runs_per_task`, else `needs_owner`.
  A run that waits on the owner has no stall mark: while its last event is a dialog with no later sign of work,
  or its task has an open question of this run, the stall is spared (`stall spared: waits on the owner`). The
  owner's answer restarts the `stall_after` clock.

**AW-11**
- Given: NO-STATUS without dialog or stall.
- Then, in order:
  - A live bg footer: wait again (at most 3×).
  - Else one `NUDGE_CONTINUE`.
  - Else one `NUDGE_SECURE` if there are unpushed commits.
  - Else `blocked …: no status; unpushed: …; tail: …`.
- Source: `loop.sh:581-600`. Test: `internal/prompt/handover_test.go`, `internal/runtime/herdr/observe_test.go`, `internal/sched/budget_faults_test.go`, `internal/sched/budget_test.go`, `internal/sched/needs_owner_test.go`. Mark: CHANGES (C-REPORT).
  A run that ends without `fanin_report` or `result.json` follows the same ladder.

**AW-12**
- Given: a silent stop.
- Then: the worker's last words are logged (input box and footer dropped) and the full tail goes to
  `state/<agent>.tail`. The unpushed scan covers only this lane's branches.
- Source: `loop.sh last_said, unpushed_work`. Test: `internal/runtime/herdr/observe_test.go`, `internal/sched/budget_test.go`, `internal/sched/unpushed_test.go`. Mark: CHANGES (C-STORE, C-SLOTS).
  The tail is kept per run in `tail.txt` of its run directory (SQ-41); the scan is per run branch.

**AW-13**
- Given: any nudge that herdr cannot deliver.
- Then: the loop ends `ERROR: nudge to <agent> failed` at once, and nothing is awaited after it.
- Source: `lib.sh nudge`, `loop.sh prompt_worker`. Test: `internal/runtime/herdr/agent_test.go`, `internal/sched/budget_faults_test.go`, `internal/sched/budget_test.go`. Mark: PARITY.

**AW-14**
- Given: a Claude worker's status line updates.
- Then: `fanin worker-usage` posts the context tokens and the context share to `POST /api/v1/runs/{id}/usage`.
  fanind adds each new response's tokens to the run's total and stores the share. A repeated update counts
  nothing. A wrong token or an older run records nothing. `max_tokens_per_run` and `rollover_pct` then hand the
  run over (C-BUDGET).
- Source: —. Test: `internal/model/usage_test.go`, `internal/report/report_test.go`,
  `internal/api/report_routes_test.go`, `pkg/faninmcp/statusline_test.go`, `pkg/faninmcp/mcpconfig_test.go`,
  `cmd/fanin/cmd_workerusage_test.go`,
  `internal/sched/resume_test.go`, `internal/runtime/herdr/start_test.go`. Mark: CHANGES (C-BUDGET).

**AW-15**
- Given: a run has reported its result (run state `reported`), e.g. `done_pr #n`, and a `token_usage` update then
  shows its budget spent.
- Then: the budget check skips the run: its result goes through its shape's rules, so the PR is gated, never
  paused or handed over. The budget counts again once a nudge sends the run back to working.
- Source: incident 2026-11-29 (a reported `done_pr` paused by `token budget spent`). Test:
  `internal/sched/budget_test.go`. Mark: CHANGES (C-BUDGET).

**AW-16**
- Given: a task is paused (budget spent on its last run, wall time, review nudges or conflicts spent).
- Then: in the same transaction its open run ends `canceled` with the `paused …` detail and its timers disarm;
  its worker's pane closes (a pane that cannot be closed is logged `close it by hand`). The slot is free at once,
  so the project's next queued task spawns.
- Source: incident 2026-11-29 (a paused task's `reported` run kept the project's only slot). Test:
  `internal/sched/budget_test.go`. Mark: CHANGES (C-SLOTS).

**AW-17**
- Given: a worker calls `fanin_verify` and its project has `verify` steps.
- Then: fanind runs the steps in order in the run's worktree (`sh -c`, `FANIN_PROJECT`) and answers once: `pass`
  with the steps, or `fail` at the first step that exits non-zero, with its exit code and the end of its stdout
  then stderr (60 lines, 6000 bytes). Later steps do not run. A progress note goes out before each step. A step
  that cannot be started is an error, never a verdict.
- Source: workers polled a background verify shell turn by turn, each turn a full-context call and a false stall
  signal. Test: `internal/verify/verify_test.go`, `internal/api/verify_route_test.go`,
  `pkg/faninmcp/verify_test.go`, `internal/config/config_test.go`. Mark: CHANGES (new).

**AW-18**
- Given: a `verify` step runs past `verify_timeout` (default 15m).
- Then: it is killed and the answer is `timeout` at that step, naming the limit; later steps do not run.
- Source: as AW-17. Test: `internal/verify/verify_test.go`. Mark: CHANGES (new).

**AW-19**
- Given: a `verify` step marked `heavy` while another heavy step runs on the same host.
- Then: it waits for that host's lease and runs once it is free; still taken after `verify_timeout`, the answer is
  `busy` at that step, with the wait and the run's place in the queue (AW-67), and that step did not run. A
  canceled call stops waiting and takes no lease. Light steps and steps on other hosts never wait.
- Source: as AW-17; two full suites at once on one host slow both past their limits. Test:
  `internal/verify/verify_test.go`. Mark: CHANGES (new).

**AW-20**
- Given: `fanin_verify` from an older run, with a wrong token, for a project without `verify` steps, or for a run
  without a worktree (opencode).
- Then: refused before any command runs: 401 or 409 as for reports, 409 for no steps or no worktree; the tool error
  tells the worker to run its checks itself.
- Source: as AW-17. Test: `internal/verify/verify_test.go`, `internal/api/verify_route_test.go`,
  `internal/report/report_test.go`, `pkg/faninmcp/verify_test.go`. Mark: CHANGES (new).

**AW-21**
- Given: a Claude worker whose run settings install fanin's hooks, calling tools.
- Then: every tool call runs `fanin worker-hook tool`, which posts a heartbeat with the run token and prints
  nothing, so it costs no tokens. fanind records at most one `progress` event (`hook`) per 30 s per run; each one
  resets the stall timer. From the first one on, the run's quiet pane is no stall; without heartbeats for
  `stall_after` the run still stalls.
- Source: issue #105; the heartbeat no longer depends on the model calling `fanin_progress`. Test:
  `internal/report/hook_test.go`, `internal/api/hook_route_test.go`, `internal/sched/hook_test.go`,
  `cmd/fanin/cmd_workerhook_test.go`. Mark: CHANGES (new).

**AW-22**
- Given: the worker ends its turn (Stop hook) or its session (SessionEnd hook).
- Then: a stop before the run has a result is refused once: the hook prints Claude Code's `block` decision with a
  reason that names `fanin_report`, and fanind records the note `hook: stop refused, no result` in the run's
  progress record with a `hook_progress` beat (OB-15). The stop that
  follows (`stop_hook_active`) is let through as `worker_stopped` `stop: no result`, so the session never loops; a
  stop with a result is `stop: reported`. A session end is `worker_stopped` `session end: <reason>`. A hook that
  cannot reach fanind or read its input exits 1, never 2, so it blocks nothing; a wrong token or older run records
  nothing.
- Source: issue #105. Test: as AW-21. Mark: CHANGES (new).

**AW-23**
- Given: a run without hooks (opencode, or a Claude worker that never sent one).
- Then: the pane fingerprint stays the stall signal: a quiet pane stalls and nudges the run as in AW-4.
- Source: issue #105. Test: `internal/sched/hook_test.go`. Mark: CHANGES (new).

**AW-24**
- Given: a worker calls `fanin_ask` with a question, 2 to 4 options and the number of its recommended option.
- Then: fanind stores it as an owner question of kind `tool` of the run, moves the task to `needs_owner`, notifies
  the owner and holds the call open. The owner's option answer closes the question, moves the task back to
  `running` and is the tool result (`the owner picked option 2: wait`, followed by the spec hint of OA-66); nothing is typed or pressed in the pane.
  The same question asked again while open waits on the open one; another question closes the open one
  `superseded by a newer question`.
- Source: workers asked in pane text that fanin read back and answered by typing digits. Test:
  `internal/owner/tool_test.go`, `internal/ask/ask_test.go`, `internal/api/ask_route_test.go`,
  `pkg/faninmcp/ask_test.go`, `internal/sched/owner_test.go`. Mark: CHANGES (new).

**AW-25**
- Given: a `fanin_ask` question with `allow_text`.
- Then: the owner may answer with free text instead of an option number; the text is the tool result
  (`the owner answered: <text>`, followed by the spec hint of OA-66). Without `allow_text`, free text is refused as for any question and the call
  keeps waiting.
- Source: as AW-24. Test: `internal/owner/tool_test.go`, `internal/ask/ask_test.go`, `pkg/faninmcp/ask_test.go`.
  Mark: CHANGES (new).

**AW-26**
- Given: a `fanin_ask` question that fanin closes before the owner answers (answered in the pane, superseded, the
  task ended).
- Then: the call returns that close as no owner answer (`fanin closed the question without an owner answer: ...`),
  and an owner answer to the closed question is refused as stale; nothing is recorded.
- Source: as AW-24. Test: `internal/owner/tool_test.go`, `internal/ask/ask_test.go`,
  `internal/store/question_test.go`, `pkg/faninmcp/ask_test.go`. Mark: CHANGES (new).

**AW-27**
- Given: the run ends (fails, is canceled, succeeds) while its `fanin_ask` question is open.
- Then: the run's open tool questions close in the same transition with `worker ended: run <id> is <state>`, so
  the owner is never asked something no worker waits for; an owner answer to it is stale, and `fanin_ask` from the
  ended run is refused with 409.
- Source: as AW-24. Test: `internal/owner/tool_test.go`, `internal/ask/ask_test.go`,
  `internal/store/question_test.go`, `internal/sched/owner_test.go`, `internal/api/ask_route_test.go`.
  Mark: CHANGES (new).

**AW-28**
- Given: `fanin_ask` with a wrong token, from an unknown run, or with a question the owner could not answer by
  picking an option (no or out-of-range recommendation, fewer than 2 or more than 4 options, an empty or repeated
  label, an empty or over-long question or label).
- Then: refused before anything is stored: 401, 404, or 400 naming the fix; the tool error shows it.
- Source: as AW-24. Test: `internal/ask/ask_test.go`, `internal/api/ask_route_test.go`,
  `pkg/faninmcp/ask_test.go`. Mark: CHANGES (new).

**AW-29**
- Given: an idle worker held by its own live background work (a background shell, task, agent or monitor in its
  footer), such as long repeated test runs.
- Then: while the pane output changes, each change is a sign of work (`background` event with `Grew`): no stall, no
  nudge, however long the hold lasts. Output that stays silent for the project's `stall_after` stalls the run and
  climbs the ladder; the detail names it: `stalled: no heartbeat for <stall_after>; background work held it, its
  pane output did not change for <d>`. The worker timeout still spares a hold for `BGFooterMax` (180 min) without
  output growth. A stall the timer spares for live background work (growing output, a lease, a working child
  process) writes one progress event with the reason (`stall spared: bg`, `stall spared: <signal>`), so the stuck
  budget, WD-13 and the progress invariant count it as progress. That event does not move the stall clock: silent
  output still stalls one `stall_after` after the spare. Once the worker works again or the footer is gone, the stall path runs as before. A
  project whose commands stay silent for long sets a larger `stall_after` in its project file.
- Source: workers blocked as stalled while their own `--repeat-each` runs went on; rollovers over 7 days
  (11x `stalled: bg-shell`, 6x `no heartbeat 30m`) in a project whose e2e runs take over 30 min. Test:
  `internal/sched/timer_test.go`, `internal/runtime/herdr/observe_test.go`,
  `internal/runtime/screen/footer_test.go` (a monitor count in the footer is live work). Mark: CHANGES (new).

**AW-30**
- Given: a task waits on the owner (`needs_owner` or `paused`) while its run is live, e.g. after a reported
  `blocked`.
- Then: the run uses no slot of `max_parallel`; its pane stays open and keeps its slot number, so the next ready
  task starts on the lowest number no live run has. Once the owner resumes the task, its run counts again, even
  past `max_parallel`.
- Source: two tasks blocked on a red CI outside their diff held both slots of `max_parallel: 2`, so the queued CI
  fix never started. Test: `internal/sched/admission_test.go`, `internal/sched/dispatch_test.go`. Mark: CHANGES (C-SLOTS).

**AW-31**
- Given: a worker that keeps sending `fanin_progress` heartbeats but makes no headway (the same step again and
  again).
- Then: every heartbeat restarts the `stall` and `worker_timeout` clocks, so neither fires and the run holds its
  slot; the owner needs a progress-without-change signal to see it.
- Source: stall analysis of the pipeline runs; no fix yet. Test: —. Mark: CHANGES (new), open in
  `scripts/scenario-open.txt`.

**AW-32**
- Given: a worker blocked in `fanin_ask` that the owner does not answer.
- Then: the stall is spared (AW-10) and the question stays open; the owner needs a reminder after a limit, or the
  run a bound, so the slot is not held for ever.
- Source: stall analysis of the pipeline runs; no fix yet. Test: —. Mark: CHANGES (new), open in
  `scripts/scenario-open.txt`.

**AW-33**
- Given: a working run with no heartbeat for `stall_after` whose task holds an unexpired background lease (a gate
  read, review or other verification), or whose `Deps.Busy` probe reports a tool call in flight or a child
  process of its session using CPU.
- Then: no stall, no nudge, no handover: the stall timer logs `stall spared: <signal>` and looks again one
  `stall_after` later; the worker timeout spares it too. A run whose signals are all silent is nudged as before.
  An unreadable signal is an error, never a verdict.
- Source: issue #106; every avoided nudge saves a full-context model turn. Test:
  `internal/sched/admission_test.go`, `internal/sched/busy_test.go`. Mark: CHANGES (new).

**AW-34**
- Given: a running fanind with a worker whose session has a tool call in flight or a child process using CPU.
- Then: the real `BusyProbe` reports it, so AW-33 spares the run in production; today nothing wires `Deps.Busy`.
- Source: issue #106; hook events do not tell PreToolUse from PostToolUse, so the probe needs its own seam. Test: —.
  Mark: CHANGES (new), open in `scripts/scenario-open.txt`.

**AW-35**
- Given: a run handed over for any reason (tokens, context, fix rounds, stall, wall time) on a branch with commits,
  an open PR with checks, a red review and a failed verify step.
- Then: fanind builds the handover note in Go from facts: the commits past the base and their diff stat, the PR
  with its state, head and checks, the red review's findings and the last failing verify step (cleared by a later
  pass). An unreadable fact says `Unreadable: <err>` in its section, never a guess. A task canceled while the
  facts are read starts no fresh run.
- Source: issue #107; a fresh run rebuilt this state at full price from the pane tail. Test:
  `internal/sched/handover_facts_test.go`, `internal/sched/branchwork_test.go`, `internal/prompt/handover_test.go`.
  Mark: CHANGES (C-BUDGET).

**AW-36**
- Given: a run handed over with uncommitted work in its worktree.
- Then: before the fresh run starts, fanind commits it (`chore(wip): ...`, hooks skipped) and pushes it to the
  run's branch, and the handover's Open names the commit. A clean tree commits nothing; a failed save is noted
  under Open and the handover goes on.
- Source: issue #107; work in progress was lost to a handover. Test: `internal/sched/handover_facts_test.go`,
  `internal/sched/branchwork_test.go`. Mark: CHANGES (C-BUDGET).

**AW-37**
- Given: a Claude run whose context reaches `rollover_pct` while its tokens and fix rounds are within budget.
- Then: fanind sends it `/compact` and the same session goes on, up to `CompactionsPerRun` (2) times per run; the
  next full context hands over. An opencode run hands over at once.
- Source: issue #107; a compaction keeps the session's context for far fewer tokens than a fresh run. Test:
  `internal/sched/handover_facts_test.go`. Mark: CHANGES (C-BUDGET).

**AW-38**
- Given: a Claude run whose responses read most of their context from the prompt cache.
- Then: `max_tokens_per_run` is measured on billable-weighted tokens (input 1, cache creation 1.25, cache read
  0.1, output 5), not on the cumulative cached input, so a cached context does not hand the run over early. The
  limit is the project's `budgets.max_tokens_per_run` (a project value over the `fanin.yaml` default over the
  3 000 000 schema default), and the rollover text names that key and the limit it measured.
- Source: issue #107; runs handed over on cached input they did not pay for. Test:
  `internal/report/transcript_test.go`, `internal/model/usage_test.go`, `internal/sched/handover_facts_test.go`.
  Mark: CHANGES (C-BUDGET).

**AW-39**
- Given: a PR run that used two fix rounds and goes red again, a project with `model_rules.upgrade`, and a task that
  has not had a diagnosis run and has a run left under `max_runs_per_task`.
- Then: instead of the third fix nudge the run is handed over to one fresh diagnosis run on the upgrade model; its
  handover asks for the root cause first. The use is recorded as a `worker_nudged` event with the detail `diagnosis`,
  so a task gets at most one. Later runs use the task's stored model again. Without an upgrade model (or for an
  opencode task) the third red is a fix nudge as before.
- Source: project-potential report 2026-12-02, measure 8: 17 tasks with four or more fix rounds used 57% of the
  measured tokens. Test: `internal/sched/diagnosis_test.go`. Mark: CHANGES (C-BUDGET).

**AW-40**
- Given: the last two runs of a task (`RunawayRepeats`) each asked the same question (a worker question, compared by case and whitespace) or each reported `blocked` with the same text, and a handover or a continuation would start a third.
- Then:
  - No new run starts. The task is paused (its live run ends canceled, its pane closes) with detail `runaway: 2 runs in a row hit "<lead>"`.
  - The owner gets one stuck question naming the repeated lead, with the options `cancel` (recommended; its description gives no count) and `redirect` (free text). `cancel` cancels the task; `redirect` needs text and queues the task with the text as its resume reason, which the next run's handover carries. `redirect` without text is refused. fanin never auto-answers it.
  - Runs up to the one the question names do not count again, so a redirected task needs two new repeats to park again.
- Source: owner addition 2026-12-05 (fanin-418). Test: `internal/sched/timers_test.go`, `internal/sched/runaway_test.go`, `internal/owner/runaway_test.go`. Mark: CHANGES (C-BUDGET)

**AW-41**
- Given: consecutive runs of a task whose questions or blocked texts differ.
- Then: handovers go on as before; only `max_runs_per_task` bounds them.
- Source: owner addition 2026-12-05 (fanin-418). Test: `internal/sched/runaway_test.go`. Mark: CHANGES (C-BUDGET)

**AW-42**
- Given: a working or stalled run whose worker has no MCP and writes `result.json` into its run directory.
- Then: fanind reads it within 5 seconds and stores it like a `fanin_report` (same token check, same late-result
  rule), then deletes the file. An unreadable file, an unknown kind or a wrong token is no result: the file stays
  and the refusal is logged once. A reported or ended run's file is not read.
- Source: concept D2, C-REPORT; worker-contract `result.json`. Test: `internal/resultwatch/feed_test.go`.
  Mark: CHANGES (C-REPORT).

**AW-43**
- Given: a worker `fanin_ask` of a run that ended or that a newer run of its task replaced (a resume landed between
  the run's liveness check and the ask).
- Then: the question is refused with `owner: run is no longer current`; no question, no `question_asked` and no
  `needs_owner` state is written.
- Source: owner addition 2026-12-06 (fanin-638). Test: `internal/owner/tool_test.go`. Mark: CHANGES (C-LOOP)

**AW-44**
- Given: an idle or stalled worker whose screen tail shows fanin's text still in the input box (`❯ [Pasted text #1 +21
  lines]`), including after a fanind restart, when the observer no longer knows what it sent.
- Then: the scheduler presses Enter, keeps the run and logs `unsent message submitted`; the run is never classified
  as stopped without a result nor blocked for it. At most one such Enter per watch until the worker works again; a
  failed Enter, or text still unsent at the next idle, takes today's handling (AW-8, AW-10, AW-11).
- Source: fanin-693. Test: `internal/sched/unsent_test.go`. Mark: NEW.

**AW-45**
- Given: a message fanin sends to a running worker (nudge, fix round, compact, owner answer) that the runtime reports
  unsent (`ErrNotSubmitted`, HC-22, SP-30).
- Then: the scheduler presses Enter once more, never a second send, logs `unsent message submitted` and keeps the
  run, instead of waiting for a stall. A failed Enter is the send's error, wrapping both causes.
- Source: fanin-693. Test: `internal/sched/unsent_test.go`. Mark: NEW.

**AW-46**
- Given: a worker tool or hook call (`fanin_report`, `fanin_verify`, the guard and heartbeat hooks) finds the daemon
  refusing (`ECONNREFUSED`) or resetting the connection.
- Then: the client retries with a doubling backoff (1 s up to 15 s) and succeeds once fanind answers; any other
  transport error is not retried.
- Source: owner addition 2026-12-07 (fanin-695). Test: `pkg/faninmcp/retry_test.go`. Mark: CHANGES (C-LOOP)

**AW-48**
- Given: a fanin worker's real claude screen: the input box border carries the session title (`--name`), the input
  line is `❯` plus a no-break space, and fanin's nudge sits in the box collapsed (`[Pasted text #2 +15 lines]`) or
  inline, wrapped over several lines; or the box shows claude's grey suggestion.
- Then: fanin's text is recognised as unsent: a paste placeholder always, inline text when it starts the text fanin
  last pasted into that terminal, white space and hc's `<hc from=…>` envelope ignored. A suggestion or other text
  is not. The confirm step (HC-22, SP-30) and the observers (AW-8) press Enter on it; the stuck-run check (AW-44)
  submits it instead of blocking. After a fanind restart, when the sent text is unknown, only a placeholder counts.
  A worker that is still blocked as `message not submitted` records `resume` on its `task_state`, so the owner
  question recommends resume, never cancel; a `no status` block follows AW-49.
- Source: fanin-706 (fanin-344 run 1 blocked `no status` with its nudge unsent; measured: one Enter submits the paste,
  the check never saw it). Test: `internal/runtime/screen/unsent_test.go`, `internal/runtime/hc/input_test.go`,
  `internal/runtime/hc/observe_more_test.go`, `internal/runtime/herdr/submit_test.go`, `internal/sched/unsent_test.go`.
  Mark: NEW.

**AW-47**
- Given: the daemon stays unreachable for the whole retry budget (2 minutes of waits).
- Then: the call fails with `faninmcp: fanind unreachable`, naming the daemon address and that every connection was
  refused or reset for the whole window. The worker prompt says a short outage is expected and to retry, never to
  report `blocked` for it.
- Source: owner addition 2026-12-07 (fanin-695). Test: `pkg/faninmcp/retry_test.go`. Mark: CHANGES (C-LOOP)

**AW-49**
- Given: a worker that stopped without a result (AW-11) and the ladder is spent.
- Then: the stuck question recommends `resume` when work is at stake: the task has an open PR, commits are unpushed or
  cannot be listed, or the pane tail shows unsent input (the Enter of AW-44 was already tried). It recommends `cancel`
  only when there is nothing to keep. The task_state carries `resume`, so the recommendation holds (OA-25, GH-53).
- Source: owner addition 2026-12-07 (fanin-712). Test: `internal/sched/keep_work_test.go`. Mark: NEW.

**AW-50**
- Given: a nudge that ends in `unreachable` or `prompt refused` (not a gone terminal, HC-11), so the run ends and the
  task goes `failed`.
- Then: the task is queued again once for a fresh run 30 minutes later (`TimerAutoResume`, stored, so a restart keeps
  it), and `auto_resumed` names the cause. Nothing happens before the 30 minutes; a task that moved on meanwhile only
  loses the timer. A second such failure of the same task arms nothing and asks the owner as before. A spent fix
  budget, a spawn failure and an identity block never arm it.
- Source: owner addition 2026-12-07 (fanin-381). Test: `internal/sched/auto_resume_test.go`. Mark: NEW.

**AW-51**
- Given: a run stops at its wall time (or another spent budget) and the task is paused at `max_runs_per_task`; the
  worktree has local commits, uncommitted changes, or both, and the push may fail.
- Then: after the stop, fanind saves the work like a handover (AW-36): uncommitted changes as the `chore(wip)`
  commit, and unpushed local commits are pushed even on a clean tree. `work_saved` names what was saved or the
  failed push (logged, never holding the pause), and the stuck question is asked only after it.
- Source: owner addition 2026-12-08 (fanin-776; runs 3 and 4 paused at the limit without saving). Test:
  `internal/sched/wall_stop_test.go`, `internal/sched/branchwork_test.go`. Mark: NEW.

**AW-52**
- Given: a task paused at `max_runs_per_task` after its work was saved (AW-51).
- Then: the stuck question offers `open pr` (open a PR with the current state) besides `resume` and `cancel`. It
  recommends `open pr` when the branch has commits past the base, `cancel` when it has none, and `resume` when the
  branch is unreadable. `open pr` starts one more run whose only job is to merge the base, run the CI mirror, push
  and open the PR, listing what is unfinished in its body.
- Source: owner addition 2026-12-08 (fanin-776). Test: `internal/sched/wall_stop_test.go`. Mark: NEW.

**AW-53**
- Given: the owner resumed a task past `max_runs_per_task` and the extra run pauses again.
- Then: the detail reads `<m> of <m> runs used, <k> extra granted by the owner`, never `<n> of <m>` with `n > m`.
- Source: owner addition 2026-12-08 (fanin-776). Test: `internal/sched/wall_stop_test.go`. Mark: NEW.

**AW-54**
- Given: a live run that reported `done_pr` for PR #n and reports `done_pr` for #n again (any `text`).
- Then: HTTP 200 `{"status":"unchanged"}`, no event and no state change; `done_pr` is a one-time report.
- Source: arch review E01. Test: `internal/report/unchanged_test.go`. Mark: CHANGES (WD-18).

**AW-55**
- Given: a live run that reported `done_pr` for PR #n and reports `done_pr` for another PR.
- Then: handled as before: a new `result_reported` event and the usual PR rules.
- Source: arch review E01. Test: `internal/report/unchanged_test.go`. Mark: NEW.

**AW-56**
- Given: a worker that stops (idle) while its own `fanin_verify` (the Stop hook) is in flight.
- Then: the stop is not judged. No nudge, no stall nudge and no `needs_owner`; the wait is re-armed every
  `FooterWait` without spending a footer wait. Once the verify settles, the ladder of AW-11 runs; when the run's
  newest verify outcome is `pass`, `NUDGE_CONTINUE` is skipped and the unpushed scan sends the worker to push
  (`NUDGE_SECURE`) without an owner question. A stop with no verify in flight takes AW-11 as before.
- Source: owner addition 2026-12-10 (fanin-478 run 2). Test: `internal/sched/verify_stop_test.go`. Mark: NEW.

**AW-57**
- Given: a live run (`working`/`stalled`) that holds a stored result no `result_reported` event delivered, for
  example a fix round whose repeated `done_pr` was `unchanged` (WD-18), and a worker that stops (idle), also while
  its Stop hook runs or twice in a row.
- Then: the stop is not judged. The run is taken as reported and its PR is gated like any reported run: no nudge,
  no `needs_owner`. A stop of a run without a stored result takes AW-11 as before.
- Given: fanind starts with a `needs_owner` task blocked as `no status` whose live latest run holds a `done_pr`.
- Then: the task goes back to `running` (`result stored, gated: #<pr>`), the stuck question closes and the PR is
  gated, without a new worker. Without a stored result the task stays blocked.
- Source: incident 2026-12-10 (fanin-844, fanin-846, fanin-845 run 1 blocked after a fix round). Test:
  `internal/sched/stored_result_test.go`. Mark: NEW.

**AW-58**
- Given: a Claude run whose worker kind lists an `effort_ladder` of two or more levels, and a red gate on its PR.
- Then: on the run's first red the run keeps its session: fanind sends `/effort <ladder[1]>` before the fix nudge, once
  per run, and appends a `worker_nudged` event (`kind=effort`, `effort=<level>`). The fix round's token-ledger label
  carries the level (`fix-1/<level>`), and the run's `effort` shows in the snapshot. A kind without an
  `effort_ladder` (the default) and an opencode run skip the step. If the next fix round is red as well, the run rolls
  over (`fix_budget`) without waiting for `fix_rounds_per_run`; triage and the handover run as before.
- Source: owner task fanin-867 (retry ladder step 1 of herdr-spec-kit). Test: `internal/sched/effort_test.go`. Mark: NEW.

**AW-59**
- Given: a diagnosis run's handover for a task whose branch holds a merge commit past the base that kept conflict
  markers or dropped a file the branch added.
- Then: the handover carries the section `Last merge commit` with the findings (file, line); a clean last merge, a
  branch without a merge and a branch work that cannot inspect merges leave it out; an unreadable merge says so.
- Source: owner task fanin-829. Test: `internal/sched/branchwork_test.go`, `internal/prompt/handover_test.go`.
  Mark: CHANGES (new).

**AW-60**
- Given: a worker that stopped without a result, the ladder of AW-11 is spent, and the block would be
  `blocked …: no status` recommending `resume` (AW-49).
- Then: fanind resumes the task once by itself instead of asking: the run ends canceled, its pane closes, the task is
  queued again with the detail `auto-resumed after a stall: <agent>: no status; unpushed: …; tail: …` (shown in status
  and the snapshot), and `auto_resumed` (`kind=stall`) carries the same reason; the next run continues the branch
  like an owner's resume (OA-11). Only when the worktree is on the run's branch (read through git), the unpushed scan
  read that branch, and the run has a pane. It still asks the owner as before when: the task was resumed by itself
  after a stall already (second stall), an earlier run of the task rolled over (a stall after a handover), the task
  has used `max_runs_per_task` runs, a Claude usage-limit backoff is active (GH-65, GH-70 resume at the reset), the
  worktree or branch cannot be read or is not the run's, the cause is unsent input, or the recommendation is
  `cancel`. A worker that reported `blocked` itself never takes this path. The stall auto-resume and AW-50 each
  count only their own `auto_resumed` kind.
- Source: owner task fanin-864. Test: `internal/sched/stall_resume_test.go`. Mark: NEW.

**AW-61**
- Given: a live run of a task whose project, shape and model have finished runs in the token ledger.
- Then:
  - With fewer than `MinBudgetSamples` (5) finished runs nothing changes: no warning, no event, no metric.
  - From 5 samples the median of their billable tokens is the run's measured budget (the same median as QD-3). When
    the run's billable tokens reach 3x the median fanind appends one `token_over_budget` event (`level=3x`, `median`,
    `tokens`) and counts `fanin_token_over_budget_total{level="3x"}`; at 6x it does the same for `level=6x`. Each level
    fires once per run, also when a run crosses both levels in one report.
  - The median is read again at every check, so runs finished since move it; a run already over a level is not warned
    again.
  - The newest event of the run shows in the snapshot (`budget.over_budget`, `budget.token_median`) and in `fanin
    status`.
  - It is a warning only: `max_tokens_per_run` stays the hard stop (AW-38) and the roll-over, compaction and handover
    paths are unchanged.
- Source: owner task fanin-869 (budget per kind and tier from herdr-spec-kit). Test: `internal/sched/measured_budget_test.go`,
  `internal/model/tokenbudget_test.go`, `internal/metrics/loop_test.go`, `cmd/fanin/cmd_status_test.go`. Mark: NEW.

**AW-62**
- Given: fanin pastes a message into a running claude worker's box (the start prompt, a nudge, a fix round, an owner
  answer) on the herdr or hc runtime, and the run has sent at least one liveness beat (`heartbeat` or
  `hook_progress`, OB-16).
- Then: the message counts as delivered only once the worker acknowledges it: a beat at or after the send, read from
  the store. Without one for `AckWait` (5 min) the observer pastes the same text once more and logs `message re-sent,
  no acknowledgement`; without one for another `AckWait` after the re-send it sends one `stalled` event with reason
  `unacknowledged` (run attr `unacknowledged`), which takes the AW-10 stall ladder. Nothing is re-sent while fanin's
  text still sits in the box (AW-8 handles it) or a dialog shows, and a run that never sent a beat (no hooks, no MCP)
  is not checked. A failed re-send escalates at once. An unreadable beat is no verdict: the check waits for the next
  probe. Keys and dialog answers are not re-sent.
- Source: owner task fanin-873 (firstmate: an inbox rung until acknowledged, busy state never guessed). Test:
  `internal/runtime/ack_test.go`, `internal/runtime/herdr/ack_test.go`, `internal/runtime/hc/ack_test.go`,
  `internal/sched/unacked_test.go`. Mark: NEW.

**AW-63**
- Given: fanin's text still in a claude worker's input box when fanin would press Enter on it (the start check SP-6,
  the confirm step SP-30 and HC-22, the observers' AW-8 Enter).
- Then: Enter is pressed only when the paste is collapsed into claude's placeholder (`[Pasted text #1 +42 lines]`)
  or the whole sent text stands in the box (claude leaves a short paste inline). A box that holds only part of the
  sent text gets no Enter and no second paste: the confirm step answers `ErrPasteBroken` (never `ErrNotSubmitted`, so
  the AW-45 Enter does not run either) and the observers send one `stalled` event with reason `paste-broken` (run
  attr `paste_broken`, `Unsent` unset). The scheduler hands such a run over at once, without a stall nudge, since
  more text pasted onto half a paste only adds to it.
- Source: owner task fanin-873 (Orca's paste check). Test: `internal/runtime/screen/unsent_test.go`,
  `internal/runtime/herdr/submit_test.go`, `internal/runtime/hc/input_test.go`, `internal/runtime/herdr/ack_test.go`,
  `internal/runtime/hc/ack_test.go`, `internal/sched/unacked_test.go`. Mark: NEW.

**AW-64**
- Given: a PR task's gate answers red (fix, conflict, verify, review, clash or hygiene nudge) after the task gated
  longer than the cache TTL of its worker kind (`cache_ttl`), and the run's last context (`seen_input`) is at least
  `budgets.cold_handover_tokens` (default 60000, `0` turns it off).
- Then: the cold session is not nudged. The nudge is counted on the run as before, the run ends `rolled_over` with
  reason `cache_cold`, and the next run starts on the same branch with the handover whose first open item is the
  nudge text after `ColdFirstInstruction`, plus the failed CI log digest when the nudge had one. The next run starts
  with the old run's fix rounds and review nudges, so every gate budget is reached at the same red. A wait within the
  TTL, a smaller context, an opencode run and a task that used `max_runs_per_task` runs get the warm nudge as before.
- Source: owner task fanin-1136. Test: `internal/sched/cold_wait_test.go`, `internal/config/config_test.go`. Mark: NEW.

**AW-65**
- Given: a PR task pauses on a review verdict, and the save of its work (AW-51) leaves another head on `origin` than
  the one the review judged.
- Then: the task is gated on the saved head with no question, no live worker and its review nudges kept; a not-ready
  verdict on that head pauses it with the normal question. Without a new head, with an unreadable one or with a worker
  that cannot be stopped the question comes as before. A pause for the wall limit stays paused, and a task canceled
  during the save starts nothing.
- Source: owner task fanin-1144. Test: `internal/sched/review_pause_test.go`. Mark: NEW.

**AW-66**
- Given: a worker reports `done_pr`, its run is current and holds no result, and the PR description misses a
  decision recorded with `fanin_decide`, or names one under `## Decisions (self)` without a spec document the PR
  changes and without `no spec impact: <reason>`.
- Then: the report is refused with the missing items and the instruction to edit the description with `gh pr edit` or `fanin_push`
  and report again; no result is recorded and the run stays working. A PR head is refused only once, also after a
  restart; its next `done_pr` on that head is accepted and the review decides. A new head, or a decision recorded
  after a first `done_pr` was accepted, is checked again: the run need not be without a result. A complete description is accepted at once. A forge
  read that fails, is rate limited or takes over 20 seconds accepts the report and logs a warning. `pushed` turned
  into `done_pr` and every other kind are not checked.
- Source: owner task fanin-1406, per head by owner task fanin-1886. Test: `internal/report/description_test.go`, `internal/review/decisions_test.go`,
  `cmd/fanind/prdescription_test.go`, `internal/api/report_routes_test.go`. Mark: NEW.

**AW-67**
- Given: several runs wait for the lease of one host, and one of them is answered `busy`.
- Then: the lease goes to the runs in the order they first asked. The run answered `busy` keeps its place for
  `verify.KeepPlace` (10m): its next call waits at that place and gets the lease before every run that asked
  later. While it is away the lease passes it by, so a run that never calls again holds up nobody. A call after
  `KeepPlace` queues last. A canceled wait gives its place up. A wait whose time ends in the moment the lease is
  granted takes the lease; a host never has two holders.
- Source: incident 2026-12-24 (a run answered `busy` lost its place, repeated its light steps and queued again;
  four finished branches waited over an hour for the slot). Test: `internal/verify/lease_test.go`. Mark: NEW.

**AW-68**
- Given: a `verify` step passed in a worktree with a clean tree, the head, the fetched base commit and the
  fingerprint of the tracked files (size, inode, mtime, ctime) the same before and after the step, and a later call
  (the push guard, a call after `busy`) finds the same project, host, worktree path, head, base commit, step name
  and command, and the ignored files as they were after the step (path, size, mtime, ctime).
- Then: the step is not run again; it is listed in `passed`, takes no lease and counts as passed for the head. The
  token check and the scope check run on every call. A new head, a new base commit, an uncommitted or untracked
  change, another worktree, a changed command, an ignored file added, removed or changed since the pass, or an
  unreadable head, state, base or fingerprint runs the step. A step that changes the tree, during which the head
  moves, or during which a tracked file is changed and put back, stores no pass; a fail or timeout forgets the
  pass. A step that writes ignored build output is reused; reuse is decided when the call starts, so a light step
  that runs again and writes ignored output does not cost the heavy step after it its pass. After a
  wait for the lease the state is read again, so a pass stored meanwhile is used. Passes live in memory, one head
  per worktree, at most `verify.PassedMax`, oldest out first.
- Source: incident 2026-12-24 (the push guard ran the whole tier again on the commit `fanin_verify` had just
  passed, twice the heavy load per branch). Test: `internal/verify/passed_test.go`. Mark: NEW.

**AW-69**
- Given: a `verify` step runs and its caller hangs up (the push hook's timeout, an interrupted tool call).
- Then: the step runs to its end or its limit and its pass is stored as in AW-68; the call ends with an error and
  starts no further step. The next call on that commit runs only what did not pass yet. fanind's stop, after the
  drain, kills a running step; that step stores no pass and runs again. The end of the run cancels its `fanin_verify`
  tier and kills its step too (VF-64).
- Source: incident 2026-12-24 (nine heavy steps ended `signal: killed` when the caller's request was canceled, and
  their work was lost). Test: `internal/verify/passed_test.go`. Mark: NEW.

**AW-70**
- Given: a worker's dialog that no single option number answers: a multi-select question, a page without readable
  options, or options the question model refuses.
- Then: it is an owner question that shows the page's screen text, with the options `Answered in the pane` and `Look at
  the pane again`. Neither presses a key; a terminal that is still blocked after the answer is asked again (AW-71).
- Source: owner task fanin-1750. Test: `internal/owner/dialog_test.go`, `internal/sched/dialog_pages_test.go`, `internal/sched/owner_test.go`. Mark: NEW.

**AW-71**
- Given: a terminal that stays blocked on the same dialog page.
- Then: each look (hc heartbeat, herdr poll) reports the page as a repeat, and the scheduler asks it again when the task
  has no open question and no answer of the run came after the look. With an open question a repeat changes nothing. A
  page is not judged within `DialogSettle` (5 s) after fanin's last input.
- Source: owner task fanin-1750. Test: `internal/runtime/hc/dialog_test.go`, `internal/runtime/herdr/dialog_test.go`, `internal/sched/dialog_pages_test.go`. Mark: NEW.

**AW-72**
- Given: earlier runs of a task asked worker questions (tool, dialog, transcript, scope) that got answers, one with a
  note; fanind's own questions (stuck, parked) were answered too; one question is still open or too long.
- Then: the handover's section `Answers of the owner` lists the worker questions with answer and note, oldest first
  from all earlier runs, and says an answered question is settled; fanind's questions (also its unknown-status question), questions fanin closed, pane answers, pane-only dialogs
  and open ones stay out; every text is cut at 400 runes; with none the section says `No answers recorded.`; an unreadable
  store fails the handover.
- Source: stella-66, 2026-12-26 (run 3 asked again what run 2 had been answered). Test:
  `internal/sched/handover_answers_test.go`, `internal/prompt/handover_test.go`. Mark: NEW.

**AW-73**
- Given: a worker calls `fanin_push` for its branch, and the PR the push opens or reuses is read.
- Then: the push always goes through. When the description misses a decision (the rule of AW-66), the answer names the
  items and the instruction of the AW-66 refusal; a complete description names nothing. A description that cannot be
  read, or takes over 20 seconds, names nothing and logs a warning.
- Source: owner task fanin-1886. Test: `internal/sched/push_decisions_test.go`, `internal/report/description_test.go`,
  `pkg/faninmcp/push_test.go`. Mark: NEW.

**AW-74**
- Given: fanind is about to start a review run on a PR head, and the description misses a decision (AW-66's rule).
- Then: the worker gets the items as `nudge-decisions` (a `review` nudge, counted against the review nudges, recording
  the head) and no review starts; the review runs on the next gate turn, when the description is corrected or the head
  moves. A head is sent back once, also after a restart. A worker that is gone, a spent review nudge budget, a failing
  or slow forge read or a nudged head lets the review run as today, with a warning for the read. OC-52 stays the
  backstop: a missing decision is never ready. An answer that names another head settles the asked head unread: the
  review runs as before, with no second read. A worker that waits for a slot is sent back when it has one, the head
  read again.
- Source: owner task fanin-1886. Test: `internal/sched/review_decisions_test.go`. Mark: NEW.

**AW-75**
- Given: a worker's `fanin_verify` or `fanin_push` that fanind answers 503 `draining` (the verify hold, the full drain, or
  a verify the hold's limit stopped, RP-53, RP-59).
- Then: the worker's `fanin` waits and sends the same call again every 30 s until another answer, the caller's end or one
  hour (`selfdeploy.DrainLimit`), then gives the 503 back; every tenth round it sends the progress note `waiting: fanind
  drains for a deploy`, best effort. Another 503 code or a client without a timer sends once. fanind stores nothing; the
  wire format is unchanged, so an older `fanin` shows the 503 as before.
- Source: owner task fanin-1770 (design A). Test: `pkg/faninmcp/drainwait_test.go`, `internal/api/drain_wait_test.go`.
  Mark: NEW.
