# fanin acceptance scenarios

Today's behaviour of the bash orchestrator that fanin replaces (a private repo, frozen for bug fixes only), written
as the scenarios fanin must pass. Derived from `.claude/skills/orchestrate/{scripts,tests,prompts}`, `SKILL.md`,
`CLAUDE.md` and `.claude/settings.json`.

## How to read this

- **Source** uses `script:line` relative to `scripts/` of the bash orchestrator. Line numbers are from its frozen
  version and are approximate where a range is given.
- **CONCEPT §x** and **ADDENDUM §x** point to the original design drafts; their decisions are summarised in
  [`concept.md`](concept.md).
- **Test** gives `tests/<file>#<case>` when a numbered case covers the scenario today, `tests/<file>` (unnumbered
  block) when the file covers it without a number, and `—` when nothing does. fanin needs a test for every
  scenario, including the `—` ones.
- **Mark**:
  - `PARITY`: fanin must behave the same, as seen from the owner and the forge.
  - `CHANGES`: an owner decision of 2026-11-24 changes the behaviour. The line after it says what replaces it.
    Today's test is then a reference, not a target.
- Words used throughout:
  - **Worker statuses**: `DONE PR #n`, `PUSHED <branch>`, `COMMITTED <branch>`, `ISSUE #n`, `NOTHING: …`,
    `BLOCKED: …`.
  - **Loop results**: `idle`, `done`, `ready #n`, `blocked <agent>`, `paused #n`, `stopped`, `ERROR`.
  - **Gate verdicts**: `GREEN`, `PENDING`, `RED`, plus Gitea's `GREEN docs`, `GREEN code` and `NOCI`.

### Changes that run through many scenarios

These are stated once here; the scenarios point back to them.

| Tag | Today | fanin |
|---|---|---|
| C-REPORT | The worker's status is scraped from the pane (`await.sh`, `lib.sh status_line`) | The worker reports through the MCP tool `fanin_report`; `result.json` is the fallback. Pane reading stays only for dialog and stall detection |
| C-STORE | `state/<label>.md` is an append-only log, plus lock and hold files | SQLite is the source of truth; `state/*.md` is rendered from it |
| C-SLOTS | Named lanes `a`–`z`: the `lanes:` header, agent `<p>-<l>-<n>`, branch `lane-<l>-` | Anonymous slots per project/host. No lane names in agent or branch names, no per-lane lock or stop file |
| C-LOOP | The owner session is the event loop (`loop-all.sh`, `watch-agents.sh`, Stop hook) | fanin is the event loop from step 3 on. The owner session only answers through `fanin` MCP/CLI/UI |
| C-CONFIG | State header keys plus `projects.conf` | YAML + JSON Schema (`config/fanin.yaml`, `config/projects/*.yaml`, `worker-kinds.yaml`) |
| C-BUDGET | Per loop: 2 fix nudges, 3 review nudges, 3 stalls | Per run: `fix_rounds_per_run 2`, `rollover_pct 75`, `max_tokens_per_run 3M` (billable-weighted, AW-38). Per task: `max_runs_per_task 3`. A full budget gives a fresh run with a handover (ADDENDUM §2.10) |
| C-LOCK | `flock` on fds 8/9 and a watchdog that kills hung loops by PID | Store rows (`project_locks`, `timers`) with leases; there are no loop processes to kill |

---

## 1. Pick

These scenarios cover how the next task is chosen and with which model.

**PK-1**
- Given: a GitHub project with open todos and no task named by the owner.
- When: the loop needs a task.
- Then: the picker runs headless as haiku, read-only (`gh pr list`/`gh issue list` allowed), in the repo, with a
  600 s timeout. Its last `PICK sonnet|opus: <task>` line sets the task and model.
- Source: `pick.sh`, `loop.sh:433-440`. Test: `pick.sh#1`. Mark: PARITY.

**PK-2**
- Given: a Gitea project.
- When: the picker runs.
- Then: it gets no gh tools, uses its own in-progress rule and uses the project's base branch.
- Source: `pick.sh`. Test: `pick.sh#2`. Mark: PARITY.

**PK-3**
- Given: the picker answers `NOTHING: …`.
- Then: the loop logs it and ends `idle`. No worker is started.
- Source: `loop.sh:436`. Test: `pick.sh#3`. Mark: PARITY.

**PK-4**
- Given: the picker prints junk, an unknown model, a PICK inside a line, or nothing at all (a timeout).
- Then: the picker prints `ERROR` with the output's tail, never a pick. The loop logs "pick failed" and spawns a
  worker that chooses its own task.
- Source: `pick.sh`, `loop.sh:441`. Test: `pick.sh#4,#5`. Mark: PARITY.

**PK-5**
- Given: an owner model, a `model:` header and a picked model.
- Then: the worker model is the owner model, else the header model, else the picked one. Opencode workers get no
  model (the sandbox config fixes it).
- Source: `loop.sh:444-447`. Test: `loop.sh#5`. Mark: CHANGES (C-CONFIG).
  The precedence stays; the header becomes project YAML.

**PK-6**
- Given: an owner task (`--task`) or an owner question (`--analyze`).
- Then: no picker runs. The task is tagged as an owner task and the loop ends after its first merge with `done`
  (it does not take the next todo).
- Source: `loop.sh:405,422-432,269-275`. Test: `loop.sh#5`, `chain.sh#1`. Mark: PARITY.

**PK-7**
- Given: `--task` together with `--analyze`, `--worker opencode` without `--task`, or an unknown model.
- Then: usage error before any spawn.
- Source: `loop.sh:37-79`. Test: `loop.sh#9`. Mark: PARITY (CLI validation).

**PK-8**
- Given: a pick that cost tokens, whether it ends in a pick or `NOTHING`.
- Then: the task gets a `token_usage` event `pick: N tokens (…)` with counts only. A pick without usage (a failed
  one) records no event. The picker model stays the kind's choice (`haiku` is a valid `picker.model`).
- Source: `loop.sh`. Test: `PK-8`. Mark: CHANGES (C-BUDGET): the bash loop did not count the picker.

**PK-9**
- Given: a todo file with checklist lines `- [ ] <ID> <title>` and `- [x] …`, prose, nested lines; or one that has
  no checklist line, an ID-less line or a broken box; or an empty one.
- Then: the parser returns the items in file order. The broken files are `ErrTodo`; the empty one has no items.
- Source: new (C-PICK). Test: `PK-9`. Mark: CHANGES (C-PICK): the model read free-form todo docs.

**PK-10**
- Given: a todo file that parses.
- When: the loop needs a task.
- Then: the first open item is picked in Go, with no model run and no model in the pick. Items named by an open PR
  (head branch or title), a remote branch, an open `needs-owner` issue (GitHub) or the in-progress list are skipped;
  an ID matches as a whole token, `AP-2` not `ap-20`. No item left ends `idle` (PK-3). A failed forge or git read is
  `ErrBadPick`, never a verdict (PK-4).
- Source: new (C-PICK). Test: `PK-10`. Mark: CHANGES (C-PICK).

**PK-11**
- Given: a missing todo file or one that does not parse.
- Then: the model picker (PK-1, PK-2) answers instead; the pick is logged, the task gets a `pick_fallback` event and
  `fanin_pick_fallbacks_total` counts it, also when the model's run fails.
- Source: new (C-PICK). Test: `PK-11`. Mark: CHANGES (C-PICK).

## 2. Spawn

These scenarios cover starting a worker and handing it its prompt.

**SP-1**
- Given: a task and a free agent name.
- When: spawning.
- Then:
  - The project's herdr workspace is found or created, and a new tab is created.
  - Claude starts with the worker MCP config and the session name `<label> · <short title> · <agent>`.
  - The prompt is sent and the worker is seen working.
- Source: `spawn.sh:73-143`. Test: `spawn.sh#1`. Mark: PARITY.

**SP-2**
- Given: the start fails without an agent appearing.
- Then: retry up to 8× at 120 s. If every try fails, the last herdr error is in the message and the tab closes
  (SP-16).
- Source: `spawn.sh:104-122`. Test: `spawn.sh#3,#4`. Mark: CHANGES: bash left the tab open.

**SP-3**
- Given: herdr errors after the agent was created, or an older agent of that name lives elsewhere.
- Then: no second start and no prompt to the foreign agent.
- Source: `spawn.sh:104-122`. Test: `spawn.sh#2,#2b`. Mark: PARITY.

**SP-4**
- Given: Claude shows the folder trust dialog at start.
- Then: the spawn dies at once, naming the pane for the owner.
- Source: `spawn.sh:~118`. Test: `spawn.sh#5`. Mark: PARITY.

**SP-5**
- Given: herdr refuses the prompt, or answers oddly before the start.
- Then: the spawn fails with the reason and the pane name, and never reports a started worker.
- Source: `spawn.sh:133-143`. Test: `spawn.sh#6,#7`. Mark: PARITY.

**SP-6**
- Given: the prompt is not taken by the input box.
- Then: check 10× at 3 s, resend on an empty box, else press Enter.
- Source: `spawn.sh:133-143`. Test: `spawn.sh#1`. Mark: PARITY (adapter detail).

**SP-7**
- The prompt is `worker[-oc][-gitea][-analyze].md`, with `{{INCLUDE:part}}` and `{{REPO}}/{{BASE}}/{{HINT}}`
  filled in.
- A hint is inserted literally. A missing part fails rather than leaving the include in.
- The status-line sentence appears once, right before the format line. The worker runs no review of its own,
  neither of its local diff nor of the PR: fanind's `fanin/review` is the one review per head (OC-15).
- Source: `lib.sh render_prompt`, `prompts/`. Test: `prompts.sh#1-#4`. Mark: CHANGES (C-REPORT).
  Templates move to `internal/prompt`; the status-line part becomes "call `fanin_report`".

**SP-8**
- Given: a spawn fails.
- Then: the loop logs `spawn failed <agent>`, ends `ERROR`, and the next spawn skips that number.
- Source: `loop.sh:450-455`, `next_agent`. Test: `loop.sh#38`. Mark: CHANGES (C-STORE).
  A failed run is a run row; numbering comes from the store.

**SP-9**
- Given: an opencode worker.
- Then:
  - GitHub projects only. Gitea projects, analysis questions and unknown kinds are refused.
  - The sandbox clone is synced to `origin/main`; a dirty clone stops the spawn before any herdr call ("is not
    clean").
  - The shim is put on PATH and the oc prompt is sent.
- Source: `spawn.sh:58-71`. Test: `spawn-oc.sh#1-#3`. Mark: PARITY.

**SP-10**
- Given: the state names a live worker of this project/lane and no `--agent` was given.
- Then: that worker is resumed, not a second one started. A worker that chain.sh keeps open for the owner is
  skipped, and a fresh one starts beside it.
- Source: `loop.sh:146-156,398-410`. Test: `loop.sh#36,#36c`. Mark: CHANGES (C-STORE).
  The live run comes from the store, not from herdr plus log parsing.

**SP-11**
- Given: herdr cannot say whether the worker lives.
- Then: `ERROR: status of <agent> unknown …, no second worker started`.
- Source: `loop.sh:398`. Test: `loop.sh#36`. Mark: PARITY.

**SP-12**
- Given: a Claude worker is spawned for a task.
- Then: fanind creates its own git worktree and branch from `origin/<base>` (or reuses the one a follow-up run of
  the task already has) and starts the pane there; the prompt and the handover name both. Two slots of one project
  never share one. A failed `git worktree add` (branch exists, path taken, full disk) fails the spawn before the
  start.
- Source: —. Mark: CHANGES. The bash worker created its worktree from the prompt.

**SP-13**
- Given: a worker is spawned for a task.
- Then: the run's Claude settings deny `fanin answer`, `fanin task`, `gh pr merge`, `gh api` calls on commit
  statuses and the owner MCP server's `fanin_answer`; the run's opencode config denies the same commands. The
  worker's environment holds only the daemon URL, the run ID and the run token: `fanin/review` and `fanin/scope`
  are posted by fanind with a credential the worker does not carry.
- Source: —. Test: `internal/sched/deny_test.go`. Mark: CHANGES. The bash worker could run any of these.

**SP-14**
- Given: a task whose ID is long or has characters herdr refuses, e.g. `nix-darwin-config-nix-darwin-config-3`.
- Then: its agent name is `<task>-<n>` when that has at most 32 characters of `[a-z0-9_-]`; otherwise the task
  ID is lowered, every other character becomes `-`, and it is cut so that `<prefix>-<8 hex of sha256(task)>-<n>`
  fits in 32. The name is a function of task and run number, so two tasks never share one. The herdr adapter
  refuses any other name with `ErrInvalidSpec` before its first herdr call.
- Source: incident 2026-11-29 (`invalid_agent_name` for a 39-character name, 8 tries). Test:
  `internal/sched/agentname_test.go`, `internal/runtime/herdr/start_test.go`. Mark: CHANGES.

**SP-15**
- Given: herdr refuses a start with a validation code (`invalid_<field>` in its error, e.g. `invalid_agent_name`).
- Then: no retry: the start fails at once with `ErrInvalidSpec` and herdr's error, the run and task fail, and the
  owner gets the stuck question (OA-13).
- Source: incident 2026-11-29 (the same refusal retried 8 times). Test: `internal/runtime/herdr/start_test.go`.
  Mark: CHANGES.

**SP-16**
- Given: a start fails after its tab was created (start, prompt or work check failed, odd answer).
- Then: the adapter closes the tab's pane (`pane close`), so the failed spawn leaves no tab. A trust dialog
  (SP-4) stays open for the owner. A pane that cannot be closed is named in the error with `close it by hand`.
- Source: incident 2026-11-29 (tabs of failed spawns left behind). Test: `internal/runtime/herdr/start_test.go`.
  Mark: CHANGES.

**SP-17**
- Given: a task names `branch` (and optionally `pr`) of a pushed branch to continue.
- Then: `Worktrees.Prepare` adopts `origin/<branch>` as the run's branch: a worktree that already has it at the
  run's path is reused, else a fresh one checks it out from origin. A branch another worktree has checked out is
  `ErrInUse` unless SP-19 releases it, a branch origin lacks `ErrBranchMissing`, a local branch without a worktree
  `ErrBranchExists`; each fails the spawn before the start. `pr` needs `branch`; both are for owner tasks, not on the base branch, not for
  opencode.
- Source: honeycomb #465 (a handover merged the old branch into a new one and closed the old PR). Test:
  `internal/worktree/worktree_test.go`, `internal/sched/worktree_test.go`, `internal/intake/intake_test.go`.
  Mark: CHANGES.

**SP-18**
- Given: fanind stops and starts again while a task runs, gates with pending checks, gates with a review in
  flight, waits green with a held merge, merges, or runs its post-merge hook.
- Then: the task ends as it would have without the restart, and no second worker, review, merge or hook starts.
  The loop's state of each task (gate state and phase, reviewed head, failed reviews on one head, held merge,
  standing go, merge in flight) lives in `task_loop`, written in the transaction of the transition it belongs to;
  a review capped before the restart goes to the owner on the same failure as without it; a PR the daemon's own merge left `MERGED` goes to `post_merge`, never to RED; a hook cut
  off by the stop keeps its hold (MG-5) and fails the task's hook. A result reported while fanind was down, or
  whose handling a stop cut off, is taken on the start; so is a first gate read cut off before its phase was
  stored. Every scenario chain, rebuilt on the same store after each of its steps, ends as it does uninterrupted.
- Source: `docs/dev/spec/sched.md` (Restart). Test: `internal/sched/restart_test.go`,
  `internal/sched/chain_test.go`, `internal/store/loop_test.go`. Mark: CHANGES. The bash loop restarted only
  while idle.

## 3. Await, stall, nudge budgets

These scenarios cover waiting for a worker's result and nudging it when it stops.

**SP-19**
- Given: a task adopts a branch (SP-17) that the worktree of another task of the project still has checked out.
- Then: a holder task that is `done` or `canceled` has its worktree released when it is clean and origin has its
  `HEAD`: the tree is removed, the local branch deleted, and the spawn goes on. A dirty tree (`ErrDirty`), unpushed
  commits (`ErrUnpushed`), a git failure or an unreadable store fails the spawn before the start, naming the tree
  and the fix. A holder that is live or `failed` (it may be requeued), and a tree no task has, are never released;
  the spawn fails on `ErrInUse`.
- Source: fanin task 138 (a follow-up of a finished task's PR failed with `branch is checked out in` the old worktree).
  Test: `internal/worktree/worktree_test.go`, `internal/sched/worktree_test.go`. Mark: CHANGES.

**SP-20**
- Given: fanind restarts while a run is `starting` and has no stored pane (the spawn never finished: every `hc run`
  failed, or the daemon stopped before the start was recorded).
- Then: the run ends `failed` with `never started: <agent> had no terminal when fanind restarted`, its task goes
  back to `queued` and gets a fresh run; if that spawn fails too, the task fails with `spawn failed` and the cause.
  A `starting` run with a stored pane is observed as before. A cancel or resume of the task stops a spawn still
  retrying at once (its start ctx is cancelled; the run stays `canceled`). `fanin task resume` also takes a running
  task whose latest run is `starting` with no pane; any other running task is refused.
- Source: a deploy where every `hc run` failed and fanind was restarted: two tasks stayed `running` for good.
  Test: `internal/sched/resume_test.go`, `internal/sched/cancel_test.go`, `internal/owner/stuck_test.go`.
  Mark: CHANGES. SP-11 keeps its slot for a run that did start but whose status is unknown.

**AW-1**
- Given: a worker prints a status line in its reply.
- Then:
  - The line is taken only when printed after the last nudge marker.
  - Not as a status: lines inside the echoed prompt, a nudge text sitting in the input box, and a line cut at
    the screen edge.
  - A wrapped line is joined first.
- Source: `lib.sh status_line`, `await.sh:116-126`. Test: `await.sh#6,#10,#11,#22`, plus the unnumbered
  cut/wrap blocks. Mark: CHANGES (C-REPORT).
  `fanin_report` replaces the scraping; a report counts only when it comes from the current run's token.

**AW-2**
- Given: a long BLOCKED question.
- Then: it stays one line, cut to 400 chars.
- Source: `await.sh:116-126`. Test: `await.sh` (unnumbered "long BLOCKED"). Mark: PARITY (field caps, ADDENDUM
  §2.10.1-5).

**AW-3**
- Given: a background agent, subagent or shell footer is live.
- Then: keep waiting (up to 50 waits, `MAX_BG_WAITS`) and pick up the later status. A stale footer far up the
  scrollback does not count.
- Source: `await.sh:149-167`. Test: `await.sh#1-#5,#7`. Mark: PARITY.

**AW-4**
- Given: a pane unchanged for 3 slices of 300 s (only timers or a spinner change).
- Then: `NO-STATUS stalled:quiet`. Real output resets the count.
- Source: `await.sh:95-114`. Test: `await.sh#13-#16`. Mark: CHANGES (C-REPORT).
  A stall is a missing heartbeat for `stall_after`: the agent hooks' (AW-21) or `fanin_progress`. The pane
  fingerprint stays as a fallback for runs without hooks (AW-23).

**AW-5**
- Given: a background shell whose tail stays the same for one 20 min window.
- Then: `stalled:bg-shell`. A change restarts the window.
- Source: `await.sh:149-167`. Test: `await.sh#17-#21`. Mark: CHANGES (C-REPORT), same as AW-4.

**AW-6**
- Given: a herdr read fails.
- Then: retry 3× at 30 s, then `herdr unreachable`. The loop ends `ERROR` and never nudges or blocks the worker. A
  hiccup between two samples is re-read and not taken as "settled".
- Source: `await.sh:48-64`, `loop.sh:561`. Test: `await.sh#25`, `loop.sh#39`. Mark: PARITY.

**AW-7**
- Given: an idle worker whose pane reads empty once.
- Then: read again, never NO-STATUS. A gone agent has no retry.
- Source: `await.sh:48-64`. Test: `await.sh` (unnumbered). Mark: PARITY.

**AW-8**
- Given: `--resume` with a nudge left unsent in the input box.
- Then: submit it with Enter (at most 2×) and wait at most `RESUME_GRACE_S=120` for "working".
- Source: `await.sh:73-91`. Test: `await.sh#8,#9,#12`. Mark: PARITY (adapter detail).

**AW-9**
- Given: an approval dialog or an AskUserQuestion dialog.
- Then:
  - `blocked NO-STATUS dialog: <question + options>`, and the loop ends `blocked <agent>: dialog: …`.
  - It says "unreadable" when no text can be read.
  - A numbered list in a normal reply is no dialog.
- Source: `await.sh:116-126`, `loop.sh:565-571`. Test: `await.sh#26`, `loop.sh#41b`. Mark: CHANGES (C-LOOP).
  It becomes an `owner_questions` row (`needs_owner`), shown in the UI inbox, and one note to the owner. The same
  dialog again asks nothing new; a changed dialog supersedes the open question. An unreadable dialog only notes the
  owner (answer it in the pane).

**AW-10**
- Given: NO-STATUS with a stall mark.
- Then: one stall nudge. A second stall gives `blocked …: no progress for 20 min after the stall nudge; tail: …`.
- Source: `loop.sh:572-580`. Test: `loop.sh#29`. Mark: CHANGES (C-BUDGET).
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
- Source: `loop.sh:581-600`. Test: `loop.sh#16,#16a` and "two silent stops block". Mark: CHANGES (C-REPORT).
  A run that ends without `fanin_report` or `result.json` follows the same ladder.

**AW-12**
- Given: a silent stop.
- Then: the worker's last words are logged (input box and footer dropped) and the full tail goes to
  `state/<agent>.tail`. The unpushed scan covers only this lane's branches.
- Source: `loop.sh last_said, unpushed_work`. Test: `loop.sh#16a,#16`. Mark: CHANGES (C-STORE, C-SLOTS).
  The tail is stored per run; the scan is per run branch.

**AW-13**
- Given: any nudge that herdr cannot deliver.
- Then: the loop ends `ERROR: nudge to <agent> failed` at once, and nothing is awaited after it.
- Source: `lib.sh nudge`, `loop.sh prompt_worker`. Test: `loop.sh#30`. Mark: PARITY.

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
  `busy` at that step and nothing ran. A canceled call stops waiting and takes no lease. Light steps and steps on
  other hosts never wait.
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
  reason that names `fanin_report`, and fanind records `progress` `hook: stop refused, no result`. The stop that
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
  `running` and is the tool result (`the owner picked option 2: wait`); nothing is typed or pressed in the pane.
  The same question asked again while open waits on the open one; another question closes the open one
  `superseded by a newer question`.
- Source: workers asked in pane text that fanin read back and answered by typing digits. Test:
  `internal/owner/tool_test.go`, `internal/ask/ask_test.go`, `internal/api/ask_route_test.go`,
  `pkg/faninmcp/ask_test.go`, `internal/sched/owner_test.go`. Mark: CHANGES (new).

**AW-25**
- Given: a `fanin_ask` question with `allow_text`.
- Then: the owner may answer with free text instead of an option number; the text is the tool result
  (`the owner answered: <text>`). Without `allow_text`, free text is refused as for any question and the call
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
  footer), such as long repeated test runs, past `stall_after` without a heartbeat.
- Then: no stall, no nudge: the stall timer logs `stall spared: own background work` and looks again one
  `stall_after` later, and the worker timeout spares it too. The spare ends `BGFooterMax` (180 min) after the hold
  began, and the stall ladder climbs as usual. Once the worker works again or the footer is gone, the stall path
  runs as before.
- Source: workers blocked as stalled while their own `--repeat-each` runs went on. Test:
  `internal/sched/timer_test.go`, `internal/runtime/herdr/observe_test.go`,
  `internal/runtime/screen/footer_test.go` (a monitor count in the footer is live work). Mark: CHANGES (new).

**AW-30**
- Given: a task waits on the owner (`needs_owner` or `paused`) while its run is live, e.g. after a reported
  `blocked`.
- Then: the run uses no slot of `max_parallel`; its pane stays open and keeps its slot number, so the next ready
  task starts on the lowest number no live run has. Once the owner resumes the task, its run counts again, even
  past `max_parallel`.
- Source: two tasks blocked on a red CI outside their diff held both slots of `max_parallel: 2`, so the queued CI
  fix never started. Test: `internal/sched/dispatch_test.go`. Mark: CHANGES (C-SLOTS).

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
  `internal/sched/busy_test.go`. Mark: CHANGES (new).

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
  0.1, output 5), not on the cumulative cached input, so a cached context does not hand the run over early.
- Source: issue #107; runs handed over on cached input they did not pay for. Test:
  `internal/report/transcript_test.go`, `internal/model/usage_test.go`, `internal/sched/handover_facts_test.go`.
  Mark: CHANGES (C-BUDGET).

## 4. GitHub gate

These scenarios cover `pr-gate.sh` and the waits around it.

**GH-1**
- Given: the PR is open and mergeable, checks passed (skipped is fine), and the last "PR quality review" comment
  has a "Merge readiness" verdict of ready, updated after the head commit.
- Then: `GREEN <title>`.
- Source: `pr-gate.sh:30-60`. Test: `pr-gate.sh#1,#4`. Mark: PARITY.

**GH-2**
- Then RED for each of these:
  - The review is older than the head commit.
  - The verdict is "not ready" below the heading.
  - There is no verdict, or no review at all.
  - Only the last review comment counts.
- Source: `pr-gate.sh`. Test: `pr-gate.sh#2,#3,#5,#6`. Mark: PARITY.

**GH-3**
- Then PENDING for each of these:
  - Checks running (review findings wait until CI settles).
  - No checks yet.
  - `mergeable=UNKNOWN`.
- Source: `pr-gate.sh`. Test: `pr-gate.sh#7-#9`. Mark: PARITY.

**GH-4**
- Then RED for each of these:
  - A failed or cancelled check, ahead of running ones, with the review reasons appended.
  - `CONFLICTING`.
  - The PR is not open.
- Source: `pr-gate.sh`. Test: `pr-gate.sh#10,#11`. Mark: PARITY.

**GH-5**
- Given: the PR, the review edit time or the PR JSON cannot be read.
- Then: an error and a non-zero exit, never a verdict.
- Source: `pr-gate.sh`. Test: `pr-gate.sh#12-#14`. Mark: PARITY.

**GH-6**
- Given: the gate itself fails or prints nothing.
- Then: retry 3× at 60 s, then `ERROR: gate unreachable`. Nobody is nudged.
- Source: `loop.sh:193-203`. Test: `loop.sh#34`. Mark: PARITY.

**GH-7**
- Given: PENDING.
- Then: wait with `gh pr checks --watch` (at most 1800 s, 20 s settle), up to 12 waits, then
  `RED: still … after 12 waits`. Network failures of the watch do not use up a wait (at most 6).
- Source: `loop.sh:206-219`. Test: `loop.sh#1,#35`. Mark: CHANGES.
  fanin polls through `timers` every 30 s within each wait; the limits become config.

**GH-8**
- Given: DONE, and the worker ended right after its review.
- Then: the loop waits for CI itself and merges without a nudge.
- Source: `loop.sh:467-480`. Test: `loop.sh#1`. Mark: PARITY.

**GH-9**
- Given: RED from CI.
- Then: a fix nudge with the reason and the digest (at most 4 KB, redacted) of the failed CI log (GH-21), up to 2, then
  `paused #n: … (worker <a> still open)`. The log goes in as the GH-21 digest; a log that cannot be read is warned
  about and the digest says so.
- Source: `loop.sh:237-266`. Test: `loop.sh#3`. Mark: CHANGES (C-BUDGET).
  After 2 fix rounds in a run, a fresh run starts with a handover; after 3 runs, `paused`.

**GH-10**
- Given: a review-only RED.
- Then: the review nudge carries the review comment's whole text, Blockers first, then Findings (the gate's reasons if it is unreadable), does not use the fix budget, up to 3, then `paused`, the detail listing the open blockers.
- And: a review text already nudged on the same PR head is not nudged again and not counted; the gate reads the PR again every 30 s (20 times, then `paused`) until a new head or a new review text arrives. Exactly one nudge goes out per review text and head.
- Source: `loop.sh:237-266`. Test: `loop.sh#2,#4`. Mark: CHANGES (C-BUDGET), same as GH-9.

**GH-11**
- Given: an analysis DONE PR that is GREEN but changes more than docs.
- Then: `ready` for the owner's go, no merge.
- Source: `loop.sh:472-476`. Test: `docs-only.sh`. Mark: PARITY.

**GH-12**
- The docs-only rule: the file list is non-empty and every path matches `^docs/|\.md$`, except any `CLAUDE.md`
  and anything under `.claude/` (that counts as code).
- Source: `lib.sh:26-34`. Test: `docs-only.sh`. Mark: PARITY.

**GH-13**
- Given: a GitHub DONE PR that is GREEN.
- Then: it merges without the owner (merge grant).
- Source: `loop.sh:477`, `SKILL.md` ground rules. Test: `loop.sh#1`. Mark: PARITY (owner decision: GitHub
  auto-merges on green).

**GH-14**
- Given: a DONE line without a PR number, a PR that another lane's worker claims, or a PR that heads the base
  branch.
- Then: `blocked` with the line, never gated or merged.
- Source: `loop.sh:378-395`. Test: `loop.sh#37,#41`. Mark: CHANGES (C-REPORT).
  `fanin_report` carries the PR number; fanin checks that the PR's head is the run's branch.

**GH-15**
- Given: a task that names `pr` or `branch`, and a run that reports a PR.
- Then: the PR must be the task's `pr` and its head the task's `branch`; any other is `blocked`, never gated. The
  task's own PR and branch pass the head check.
- Source: —. Test: `internal/sched/shape_pr_test.go`. Mark: CHANGES.

**GH-16**
- Given: a worker of a PR task reports `pushed` (a branch, no PR).
- Then: the first such report of the task sends one `nudge-pushed` back to the run (open the PR, report
  `done_pr`), the run works again and its timers rearm; a `done_pr` after it is gated as usual, without the
  owner. A second `pushed` report of the task goes to the owner: `needs_owner` with `reported pushed without a
  PR` and its question (OA-16).
- Source: owner addition 2026-11-30 (a worker that forgot the PR was blocked at once). Test:
  `internal/sched/shape_pr_test.go`. Mark: CHANGES.

**GH-19**
- Given: a worker of a PR task got `nudge-secure` after a stall and reports `pushed` (it only waited on a long local
  verification).
- Then: `nudge-secure` is worded per task kind (`nudge-secure-pr` for a PR task: push and carry on, no report). The
  `pushed` report is an intermediate safe point: one `nudge-secured` (carry on, open the PR, report `done_pr`) sends
  the run back to work with its timers rearmed, without using the `nudge-pushed` of GH-16; the task stays live and
  the owner is not asked.
- Source: a PR task blocked as pushed without a PR after it waited on its verification. Test:
  `internal/sched/shape_pr_test.go`. Mark: CHANGES.

**GH-17**
- Given: a GitHub head that is red for more than one reason: a conflict with the base, failed checks, a review
  that is not ready.
- Then: the gate's RED names all of them; the worker gets one nudge with every reason, the review comment's text
  and the failed step's log, and it counts as one fix round, never as a fix round plus a review nudge.
- Source: the journal (a fix nudge for CI, then a separate review nudge for the same head). Test:
  `internal/gate/github_test.go`, `internal/sched/shape_pr_test.go`. Mark: CHANGES.

**GH-18**
- Given: a worker of a PR task whose PR is known (the run reported `done_pr` before, or the task names `pr`)
  reports `pushed`, e.g. after it pushed review fixes to that PR.
- Then: the report is stored as `done_pr` for that PR and gated again; a `pushed` without a known PR keeps GH-16.
  The red-PR nudges (`nudge-fix`, `nudge-review`, `nudge-conflict`, `nudge-regate`) ask for `done_pr` with this
  PR's number.
- Source: the journal (a task was blocked as pushed without a PR after a review nudge). Test:
  `internal/report/report_test.go`, `internal/prompt/prompt_test.go`. Mark: CHANGES.

**GH-20**
- Given: a gate that cannot reach a verdict: fanin's review failed on every attempt on one head, or a required
  status check nobody posts (GitHub `EXPECTED`) keeps the PR pending past the wait limit.
- Then: the forge reads an `EXPECTED` status as a pending check marked expected; the wait limit ends RED with cause
  `unposted`, `required check <name> never posted after <n> waits`. The scheduler sets one `stop` hold on the
  project (or reuses the active one) and moves the task to `needs_owner` with one question that names the cause
  and `fanin hold lift <id>`. No fresh worker of that project starts, not even one the one-open-PR cap lets through;
  other projects go on; more ticks ask no second question and set no second hold. The lift starts the project's
  next task.
- Source: owner addition 2026-12-01 (a failed review freed the slot and the next task started from the base).
  Test: `internal/forge/github/read_test.go`, `internal/gate/github_test.go`, `internal/gate/wait_test.go`,
  `internal/sched/broken_gate_test.go`. Mark: CHANGES.

**GH-21**
- Given: a RED from CI whose failed run log fanind can read.
- Then: fanind parses the log in Go into a digest of at most 4 KB: per failing step the job, the step, the failing
  test identifiers (`go test`, pytest and Playwright output) and the last lines of the step's log. The fix nudge
  carries the digest instead of a raw log tail. Each failing test is also reported once per task to the
  suspect-test table (BR-2), so a test that fails in two unrelated tasks queues one fix task without a model. A log
  that cannot be read gives a digest that says so, with the cause; the nudge still goes out.
- Source: owner addition 2026-12-02 (workers spent turns fetching and reading full logs). Test:
  `internal/digest/digest_test.go`, `internal/sched/shape_pr_test.go`. Mark: CHANGES (GH-9).

**GH-22**
- Given: a PR whose checks are pending, on GitHub or Gitea; and a project that lists `gate.required_checks`.
- Then: the gate tells the pending checks apart. A check that waits for a runner (GitHub check run not
  `IN_PROGRESS`, Gitea status `pending`) is queued; one that runs (GitHub `IN_PROGRESS`, Gitea `running`) is running.
  The PENDING verdict counts both and reports the age of the oldest of each (`queued 2, oldest 12m0s; running 1,
  oldest 3m0s`); a check without a time has no age. With nothing running the wait is `checks queued`, and a limit
  reached then is `still checks queued after <n> waits|polls`. A required check that is not in the head's checks
  (or is `EXPECTED`) is `never started`: the verdict is PENDING `required checks not started` naming it in
  `Result.Unposted`, and the wait limit ends RED `unposted` (`required check <name> never posted after <n> waits`
  on GitHub, `… polls` on Gitea) instead of waiting for ever.
- `fanin doctor` warns (`job-timeouts`, status `warn`, no failure) about each workflow job of a local project's
  `.github/workflows` and `.gitea/workflows` without `timeout-minutes`; a job calling a reusable workflow counts as
  set; a workflow file that cannot be parsed fails the row.
- Source: owner addition 2026-12-02 (a queued job with no runner looked like a running one). Test:
  `internal/gate/phases_test.go`, `internal/forge/github/read_test.go`, `internal/forge/gitea/read_test.go`,
  `internal/doctor/doctor_test.go`. Mark: CHANGES.

**GH-23**
- Given: a GitHub PR whose required checks passed and a pending check that `gate.required_checks` does not list (such
  as GitHub's `CodeQL` code-scanning results check, which can stay queued for hours); the project lists at least
  one required check.
- Then: the PENDING reason and the gate log name every pending check (`pending: build, lint`). A pending check
  outside `gate.required_checks` holds the gate (`advisory checks pending`) for `gate.github.advisory_wait` (default
  20 m, from its first sighting, using up no `max_waits`), then the gate goes on: the verdict is reached as if it
  were absent and lists it as `Result.Advisory`, shown as `advisory, not waited for: <names>`. Required pending
  checks keep waiting up to the wait limits, and a failed check is RED at once. Without `gate.required_checks`
  every check counts as required.
- Source: owner addition 2026-12-02 (a queued `CodeQL` check held the gate for 1.5 h). Test:
  `internal/gate/advisory_test.go`. Mark: CHANGES.

**GH-24**
- Given: a GitHub PR head whose rollup holds several runs of one check name, such as a green run and a cancelled
  run of a superseded workflow run (concurrency `cancel-in-progress`, a re-triggered workflow).
- Then: the gate judges the newest run per check name. A cancelled run is not red when another run of the check
  exists on the head; of the other runs the newest counts, so a red newest run stays red over a green older one and a
  green newest run beats a red older one. A check whose only run is cancelled is still RED (`ci cancelled`).
- Source: owner addition 2026-12-03 (a green head kept RED for 15 fix rounds because of a cancelled
  superseded run). Test: `internal/gate/github_test.go`. Mark: CHANGES.

## 5. Gitea gate + dry-activate (NixOS config repo)

These scenarios cover `gitea-gate.sh`, `gitea-pr.sh` and the dry-activate step.

**GT-1**
- Given: a `PUSHED <branch>` on a Gitea project.
- Then:
  - Odd or base branches are refused; an open PR for the branch is reused.
  - Otherwise a PR is opened against the base: titled by the oldest commit, the body lists every commit, plus
    the "Opened by the orchestrator" footer.
  - If the open PRs cannot be listed: an error, never a second PR.
- Source: `gitea-pr.sh`. Test: `gitea-pr.sh#1-#6`. Mark: PARITY (fanin's footer reads "Opened by fanin.").

**GT-2**
- Given: PUSHED on a GitHub project.
- Then: `ERROR … is not a gitea project`.
- Source: `loop.sh:506`. Test: `gitea-pr.sh#6`. Mark: PARITY.

**GT-3**
- The verdicts:
  - Open, mergeable, checks green, docs-only: `GREEN docs`.
  - Any non-docs file (CLAUDE.md included): `GREEN code`.
- Source: `gitea-gate.sh`. Test: `gitea-gate.sh#1,#2`. Mark: PARITY.

**GT-4**
- No status yet: PENDING "no checks", which becomes `NOCI` after 5 polls at 60 s.
- Running checks: polled until settled, RED after 40 polls.
- Source: `loop.sh:223-234`. Test: `gitea-gate.sh#3,#4`, `loop.sh#31-#33`. Mark: PARITY (limits become config).

**GT-5**
- Then RED for each of these, all reasons together:
  - A failed check.
  - A conflict (it wins over running checks).
  - The PR is closed or merged, or aimed at another base.
- Source: `gitea-gate.sh`. Test: `gitea-gate.sh#5-#7`. Mark: PARITY.

**GT-6**
- Given: an MCP failure.
- Then:
  - PR unreadable: the gate dies.
  - Status or files unreadable: PENDING, never GREEN.
  - A non-numeric PR dies before any call.
- Source: `gitea-gate.sh`. Test: `gitea-gate.sh#8,#9`. Mark: PARITY.

**GT-7**
- Given: `GREEN docs`.
- Then: auto-merge under the merge lock and post-merge hook, as `(docs-only, auto)`.
- Source: `loop.sh:513-516`. Test: `loop.sh#25`. Mark: PARITY (owner decision).

**GT-8**
- Given: `GREEN code` or `NOCI`.
- Then:
  - `dry-activate.sh` fetches the base and the branch, prints the firewall-diff line, and runs
    `nixos-rebuild dry-activate` in a throwaway worktree.
  - The loop ends `ready #n (ci; dry-activate: firewall: …; would: …)`. The owner's go merges it.
- Source: `loop.sh:520-524`, `dry-activate.sh`. Test: `loop.sh#32` (NOCI path), `firewall-diff.sh`; dry-activate
  itself: —. Mark: PARITY.
- fanin: generic `pre_go_check` (`hook.PreGo`), tests `TestPreGo/GT-8_*` in `internal/sched` and `internal/hook`.
  A failing or missing check asks the owner and never merges (FP-6). The NixOS `dry-activate` stays outside the repo.

**GT-9**
- `firewall-diff`: changes to firewall, openFirewall, iptables/nft, compose ports or `network_mode: host` are
  summarised; otherwise "no port or firewall rule changes".
- Source: `firewall-diff.sh`. Test: `firewall-diff.sh`. Mark: PARITY.
- fanin: not ported; the script stays outside the repo and runs as a project's `pre_go_check`.

**GT-10**
- Gitea calls go through the MCP (`python3 -I gitea_mcp.py`); the token stays in gitea-mcp.
- Source: `lib.sh gitea()`. Test: `gitea-gate.sh`. Mark: CHANGES.
  The Go `forge/gitea` client must keep the token out of fanin's logs and config dumps.

## 6. Conflicts

These scenarios cover a PR that conflicts with main.

**CF-1**
- Given: the gate says `CONFLICTING`.
- Then: one conflict nudge ("merge origin/main"), taken from the CI budget, then a re-gate and a merge.
- Source: `loop.sh:105,237-266`. Test: `loop.sh#26`. Mark: PARITY.

**CF-2**
- Given: the PR still conflicts after that nudge.
- Then: `paused`, even if the CI budget has a nudge left.
- Source: `loop.sh:237-266`. Test: `loop.sh#27`. Mark: PARITY.

**CF-3**
- Given: finish.sh finds the PR conflicting (main moved after the gate).
- Then: it is treated as `RED mergeable=CONFLICTING`, with the conflict nudge, and then merged.
- Source: `loop.sh:347-350`. Test: `loop.sh#28`, `finish.sh#4`. Mark: PARITY.

**CF-4**
- The worker merges `origin/main` into its branch; it never rebases or force-pushes. A rewritten opencode branch
  is refused ("it is never forced").
- Source: `prompts/`, `oc-pr.sh`. Test: `oc-pr.sh#3`. Mark: PARITY.

## 7. Merge lock, post-merge hook, merge hold

These scenarios cover how merges are serialised and what happens after one.

**MG-1**
- One merge (re-gate, finish, hook) at a time per project, across lanes.
- With no contention, the hook runs once in `STATE_DIR` with `ORCH_PROJECT`/`PR`/`LANE`; there is no re-gate and
  no wait.
- Source: `loop.sh:285-316`. Test: `loop.sh#17`. Mark: CHANGES (C-LOCK).
  The lock is a `project_locks` row with holder and lease; the hook gets the same environment.

**MG-2**
- Given: the lock is taken.
- Then: wait up to 3600 s, re-gate after the other merge's hook ended, then merge. A red re-gate gives a nudge
  instead, and the merge happens on the next green. A timeout gives `ERROR: merge lock … held for over …s by …`.
- Source: `loop.sh:293-301,340-345,359`. Test: `loop.sh#19,#23,#24`. Mark: CHANGES (C-LOCK).

**MG-3**
- Given: the lock holder dies in finish.sh.
- Then: the lock frees and the next merge proceeds.
- Source: `flock` semantics. Test: `loop.sh#21`. Mark: CHANGES (C-LOCK).
  The lease expires, or the holding run is known dead.

**MG-4**
- Given: the hook fails.
- Then:
  - The PR counts as merged, and the loop ends `ERROR … merging held for all lanes until rm <hold>`.
  - The hold says `failed: <last line>`.
  - Every other merge pauses with `paused #n: merge held (…) (worker still open)`.
- Source: `loop.sh:346-358`, `merge_serial`. Test: `loop.sh#18,#20`. Mark: CHANGES (C-STORE).
  The hold is a `holds` row, lifted by `fanin hold lift` or the UI.

**MG-5**
- Given: the holder dies inside its hook.
- Then: the deploy state is unknown, the hold stays, and the others pause.
- Source: `merge_serial` (the hold is written before the hook). Test: `loop.sh#22`. Mark: PARITY (write the hold
  before the hook runs).

**MG-6**
- finish.sh:
  - Squash merge with subject `<title> (#n)` and a body of trailers only.
- fanind (beyond finish.sh):
  - The body is a short summary of the PR description (no checklists, test plan or setup sections), then the
    configured `merge.trailers`; an empty description gives trailers only.
  - A title without a Conventional Commit type merges nothing.
  - The merge is bound to the gated head with `--match-head-commit` (GitHub) or `head_commit_id` (Gitea); a head
    that moved, seen before the merge or refused by the forge, merges nothing and is gated again.
  - On GitHub, network failures are retried at 10/30/60 s, and the PR is checked for MERGED before a retry merges
    again.
  - Gitea uses `delete_branch`.
  - A view without a head branch dies before the merge.
- Source: `finish.sh`. Test: `finish.sh#1-#5`. Mark: PARITY.

**MG-7**
- After a merge: delete the remote branch, worktree and local branch, and prune.
  - A clean checkout on the base is fast-forwarded.
  - A dirty worktree, or a checkout off base or diverged, stays as it is, with a warning.
- Then close the pane (never the tab) and restore the tab title.
- Source: `finish.sh`, `remote/cleanup-branch.sh`. Test: `remote.sh#1-#5`. Mark: PARITY.

**MG-8**
- CI hold:
  - While `state/<p>.ci-hold` stands: no fresh worker ("paused: CI held, no new worker") and no merge (CI-HELD),
    except by the named ci-fix worker.
  - The ci-fix worker starts even when every slot is used, e.g. by a working run and a green PR the hold keeps
    from merging: it takes one slot past `max_parallel`.
  - The fix's merge lifts the hold and nudges the other workers with `NUDGE_CI_FIXED`.
  - A failed nudge is named in the lift line.
  - `--ci-fix` without a hold merges like any task.
  - Only a failed newest completed run of a check on the base head opens a hold; a cancelled, skipped or
    superseded run does not.
  - Before each held merge and on a timer the hold is read again: a green base head lifts it with an event that
    names the green SHA, cancels a fix task that never started and nudges the live workers with `NUDGE_CI_FIXED`.
  - Cancelling the fix task reads the base: green lifts the hold; still red asks a `stuck` question (`keep ci
    hold`, `lift ci hold`).
  - An unreadable base CI is never a verdict: before a merge it goes to the owner, on the timer it is a note.
  - A base that went red on its own (a CI job timeout, no fanind merge) has no hold. The owner opens one by hand:
    `fanin hold add ci --project <p> --fix <task> [--reason TEXT]`. The fix task must be an unfinished task of the
    project and the project must have no ci hold for it yet; otherwise it is refused. The hold is an ordinary `ci`
    hold, so the fix task skips the PR limits (CH-8) and takes the extra slot, and a green base lifts it. A
    hand-opened hold, not an exemption of high-priority tasks, was chosen because the hold model already carries
    the fix task, the slot, the lift on green and the recheck timer.
  - A new hold adopts an existing fix instead of queueing a duplicate: an unfinished task of the project titled
    `fix red CI on …` (a fix task of an earlier hold), else the first unfinished task whose open PR is green on
    every check and whose diff touches a failing job (a workflow file, or a file whose name is part of a failing
    check's name). An unreadable PR is no verdict: the merge goes to the owner and no hold opens.
  - `fanin hold fix <hold> <task>` points an active ci hold at an existing unfinished task of its project that no
    other ci hold names; the task's merge then lifts it.
  - A ci hold remembers the base head SHA it opened for. A lifted hold does not re-open for that head; it waits
    for a new head that is red.
  - On the timer, a fix task whose PR is merged, by fanind or by anyone else, lifts the hold with `fix PR merged
    #<n>`; the unstarted fix tasks of the project are cancelled with the lift and the live workers get
    `NUDGE_CI_FIXED`, which ends them with `nothing`. An unreadable PR keeps the hold and is noted like an
    unreadable base.
  - A fix task that reports `nothing` while its hold stands goes to `needs_owner` with the task's text and the hold
    stays: it is not lifted and not opened again for the same head.
  - A base red only on checks named in `merge.head_only_checks` opens no hold, and a green PR merges through a
    standing ci hold then; any other failed check, a `merge` hold or a `stop` hold still holds the merge.
  - A gating task whose PR the forge shows merged (by anyone but fanind) ends `done` with `merged outside fanind:
    #<n>`, lifts the ci hold it fixed and runs no hook; a closed unmerged or unreadable PR goes to the owner.
- Source: `loop.sh:298,319-329,415-418,457`, owner addition 2026-11-30 (a hold reflects the base as it is now).
  Test: `loop.sh#42`, `hc-chain.sh#6-#8c`, `hc-lane.sh#13,#14`, `internal/sched/dispatch_test.go`,
  `internal/sched/merge_ci_test.go`, `internal/sched/ci_adopt_test.go`, `internal/sched/ci_stop_test.go`, `cmd/fanind/cifixes_test.go`, `internal/store/hold_test.go`, `internal/owner/stuck_test.go`, `internal/owner/commands_test.go`,
  `internal/api/owner_routes_test.go`, `cmd/fanin/cmd_owner_test.go`.
  Mark: CHANGES (C-STORE).
  The CI hold becomes a `holds` row of kind `ci` with `fix_task`.

**MG-9**
- Given: `post_merge_fail: stop_all` and a post-merge hook that fails, or a holder that dies inside it.
- Then:
  - The hold is a `stop` hold: no merge and no fresh worker of the project until `fanin hold lift`; running workers
    go on.
  - The detail and the owner's note say `merging and new workers held`; `fanin status` and `fanin overview` show the
    hold with its reason, the hook's last output line.
  - The lift starts the queued tasks again.
  - `hold_merges`, the default, keeps MG-4: only merges are held.
- Source: —. Test: `internal/sched/merge_serial_test.go`, `internal/hook/hook_test.go`. Mark: CHANGES (C-STORE).

**MG-10**
- Given: a post-merge hook still running after `post_merge_hook_timeout` (default 30 min).
- Then: it is killed and fails like MG-4 (or MG-9), with the reason `failed: post-merge hook timed out after <d>`.
- Source: —. Test: `internal/sched/merge_serial_test.go`, `internal/hook/hook_test.go`. Mark: CHANGES (C-STORE).

**MG-11**
- Given: a task whose own merge is in flight (the merger has not returned) and a gate timer that falls due.
- Then: no gate turn runs and the forge is not read; the task stays `gating` until the merge ends. A merge whose
  PR the forge already shows MERGED therefore never reaches the closed-PR RED path and moves to `post_merge`.
- A MERGED read of a merge fanind did not make (no merge in flight) goes to `needs_owner` and notifies the owner.
- A merge record that fails after a concurrent transition is a `step failed` error carrying `task_id` and `run_id`.
- Source: —. Test: `internal/sched/merge_serial_test.go`. Mark: CHANGES (C-STORE).

**MG-12**
- Given: a project with `merge.policy` and optionally `merge.auto_paths`, on GitHub or Gitea.
- Then: `auto` (the default) merges a green PR as before. Under `go` a verdict that would merge on its own becomes
  `ready #<pr>: <result>; merge.policy go, the owner's go merges`, with the `pre_go_check` output after it, and
  the task waits in `gating` for `fanin go`.
- A PR whose changed files all match `merge.auto_paths` merges without the go (`green ... (merge.auto_paths,
  auto)`); one file outside waits for the go. An unreadable file list moves the task to `needs_owner` with
  `file list #<pr>: <error>` and merges nothing.
- The go is for the head of the ready verdict: the merge re-gates under the lock, and a green head that moved
  since gets a new ready verdict and waits for a new go. A red re-gate's fix needs a new go too.
- The ready head and the go's head are in `task_loop`, so a go given before or during a restart merges after it;
  a go appended while fanind was down, newer than the task's last verdict, is applied at the start.
- An unknown policy or an `auto_paths` entry outside the repo or with a bad glob is a config error naming the key.
- Source: —. Test: `internal/sched/merge_policy_test.go`, `internal/config/config_test.go`,
  `internal/store/loop_test.go`. Mark: NEW.

## 8. Lanes

These scenarios cover today's named lanes, which slots replace.

**LN-1**
- The default lane `a` keeps today's names. Lane `b` uses agents `<p>-b-<n>`, tags its state lines, has the loop
  line `repo/b:`, and gets the branch hint `lane-b-`.
- Source: `lib.sh`, `loop.sh`. Test: `lanes.sh#1,#2`, `loop.sh#11`. Mark: CHANGES (C-SLOTS).
  There are no lane names; a task gets a free slot and its branch is its own.

**LN-2**
- `--lane` without a `lanes:` header, for an unlisted lane, or with a malformed name: refused before any spawn.
- Source: `loop.sh:37-79`. Test: `loop.sh#10`, `chain.sh#8`. Mark: CHANGES (C-SLOTS).
  Becomes `max_parallel` per project.

**LN-3**
- Each lane has its own lock and stop file, and ignores the other lane's live worker.
- Source: `loop.sh:88-89,414`. Test: `loop.sh#12-#14`. Mark: CHANGES (C-SLOTS).
  Pausing is per task or per project.

**LN-4**
- Lanes take only owner tasks with Claude workers: the picker, `--analyze` and opencode are refused.
- Source: `loop.sh:420-421`. Test: `loop.sh#15`. Mark: CHANGES (C-SLOTS).
  Any task kind may take a slot.

**LN-5**
- `open_readies`, `lane_events` and the lane branch filter are scoped to a lane. A merge logged by any lane closes
  a ready.
- Source: `lib.sh`. Test: `lanes.sh#3-#6`, `lib-helpers.sh#2`. Mark: CHANGES (C-STORE).
  These are queries by `task_id`.

**LN-6**
- Parity that survives slots: two tasks of one project never merge at once (MG-1), and a project-wide hold stops
  every slot (MG-4, MG-8).
- Test: `loop.sh#18-#22`. Mark: PARITY.

## 9. Chain

These scenarios cover `chain.sh`, which runs a file of tasks in order.

**CH-1**
- One task per line (`model|task`), run as `loop.sh --task` in order with the line's model.
- `#` and blank lines are skipped but still counted.
- The file is re-read before every task.
- Source: `chain.sh`. Test: `chain.sh#1,#4`. Mark: CHANGES.
  A chain becomes queued tasks with `after:` dependencies in the store; edits to the file are re-imported.

**CH-2**
- Given: a non-done task.
- Then: the chain stops and prints a resume command (`--start n --resume-first`). Nothing after it runs.
- Source: `chain.sh`. Test: `chain.sh#2,#3`. Mark: CHANGES.
  Dependent tasks stay queued; the rest of the queue runs.

**CH-3**
- The `.chain.stop` file ends the chain before the next task and is consumed.
- Usage errors and a missing file die before any loop runs.
- Source: `chain.sh`. Test: `chain.sh#5,#6`. Mark: CHANGES (`fanin pause`).

**CH-4**
- `--lane b`: every loop call carries the lane, and the log lines are tagged.
- Source: `chain.sh`. Test: `chain.sh#7`. Mark: CHANGES (C-SLOTS).

**CH-5**
- The hc-chain templates (`docs/dev/lanes-hc-chain/`) add:
  - Cross-lane `dep`s.
  - Parking of blocked tasks.
  - One fresh opus finisher for a paused PR.
  - CI-red-outside-diff, which sets a CI hold and sends one Signal note.
  - `lane.sh` waits on holds and stop files and restarts on a changed tasks file.
  - A lint of the tasks file.
- Source: `docs/dev/lanes-hc-chain/`. Test: `hc-chain.sh#1-#12`, `hc-lane.sh#1-#14`, `lint-tasks.sh#1-#4`.
  Mark: CHANGES.
  These are the reference for fanin's dependency, park and retry rules (`max_runs_per_task`), and its
  CI-hold-on-foreign-red rule.

**CH-6**
- Given: a task has a priority, `high` or `normal` (the default): `fanin task add --priority high`, the
  `priority` field of `POST /api/v1/tasks`. The tasks a plan queues take the plan task's priority.
- Then: the scheduler starts the ready tasks of a project high first, then owner tasks, then the oldest. A task
  with `--after` stays queued until its waits are done, whatever its priority. An unknown priority is refused
  and queues nothing. `task list`, the overview, the board and the snapshot show the priority.
- Source: owner addition 2026-11-30. Test: `internal/sched/priority_test.go`, `internal/intake/intake_test.go`,
  `internal/store/priority_test.go`, `cmd/fanin/cmd_task_test.go`. Mark: CHANGES.

**CH-7**
- Given: a ready task that continues an open PR (`pr` set, SP-17), and older ready tasks without one.
- Then: the scheduler starts the open-PR task first, so the PR merges before new work lands on the base branch
  and conflicts with it. Holds still block it (a ci hold lets only its fix task through) and a `high` task still
  starts before it. A task added with `pr` and no priority is `high`; an explicit `--priority normal` stays normal.
- Source: owner addition 2026-12-01 (two takeover PRs waited 19 hours behind new tasks and ended in merge
  conflicts). Test: `internal/sched/priority_test.go`, `internal/intake/intake_test.go`. Mark: CHANGES.

**CH-8**
- Given: a project with `max_active_prs` (default 1) and `max_parked_prs` (default 2), and tasks that hold an open
  fanin PR that is not merged. The class of each PR is derived from its task, nothing is stored:
  - active: the task is running, gating (merge not stopped by a hold) or queued for its own resume;
  - parked: paused, `needs_owner`, failed, or gating with its merge stopped by a hold;
  - free: done, canceled or in `post_merge`.
- Then: the scheduler starts an ordinary task only while the project has fewer than `max_active_prs` active PRs and
  fewer than `max_parked_prs` parked ones. Let through are the task itself (its resume, a fix nudge, a conflict
  run), a task that continues a PR (same `pr` or `branch`), a plan task and the fix lane. A task added with
  `--after` has no exemption: it counts like any other once its predecessors are done.
  - The fix lane is the fix task of a ci hold, the suspect fix that `queueSuspectFix` creates and a task added with
    `task add --fix-for <task|pr|hold>`. It passes both limits and `max_parallel` through the one extra slot, and
    the project has at most one fix-lane task at a time. A `--fix-for` task pauses its target: when the fix merges
    the target is queued again exactly once (BR-6).
  - Each parked PR has a reason and an unpark trigger: a red outside the diff until its fix merges, a hold until it
    is lifted, anything else (conflict after the nudges, budget, environment, decision) until the owner acts.
  - At `max_parked_prs` with a ready task refused for it, the owner gets one question that names each parked PR,
    its reason and its trigger; no ordinary task starts meanwhile and the question closes once a PR is unparked. A
    fix-lane task that parks (paused, `needs_owner` or failed) opens a question that names the chain it blocks.
  - The board, the snapshot and the overview list a waiting task under Next with `waits (active PR #<n> of
    <task>)`; `fanin status` counts it as `waits <n> (active PR #<n> of <task>)` instead of `ready`.
  - An unreadable task, run, hold or suspect row spawns nothing.
- Source: owner decision 2026-12-02 (stage 1 of the no-deadlock design, replaces the one-open-PR cap of 2026-12-01,
  ADR-0004). Test: `internal/sched/pileup_test.go`, `internal/model/pileup_test.go`,
  `internal/api/board_pileup_test.go`, `cmd/fanin/cmd_status_test.go`, `internal/intake/intake_test.go`. Mark: CHANGES.

## 10. watch-agents, arm/park/check, Stop hook

These scenarios cover how the owner session learns that a worker settled.

**WA-1**
- The watcher watches every named herdr agent on the control host and the worker host that no running loop covers.
  - A loop covers only its own lane's workers; the opencode loop covers only `oc-` workers.
  - Once a loop is gone, or a watchdog mark exists, its worker is watched.
- Source: `watch-agents.sh loop_covers`. Test: `watch-agents.sh` (unnumbered "loop covers"/"watchdog's marker").
  Mark: CHANGES (C-LOOP).
  fanin supervises every run it started; agents it did not start are owner sessions and not its business.

**WA-2**
- Given: one agent settles while another hangs.
- Then: the watcher reports the settled one (`== a (m): <line>`) and parks it. The hung wait is killed.
- Source: `watch-agents.sh`. Test: `watch-agents.sh` (unnumbered). Mark: CHANGES (C-LOOP): `fanin wait --owner`
  returns one event.

**WA-3**
- `arm <agent> "<answer start>"` expects a new status after an answer.
- `park <agent> <why>` keeps an agent watched for a pane answer: it reports `answered-in-pane`, or the pane
  vanishing, as a fresh report.
  - An unchanged parked agent only shows as `still-parked` after 3 waits.
  - A re-park keeps the line.
- Source: `watch-agents.sh`, `await.sh:130-144`. Test: `watch-agents.sh`, `await.sh#27`. Mark: CHANGES (C-LOOP).
  An answer typed in the pane is detected by the adapter, and the question row is closed `answered in the pane`;
  the task goes back to running. A key fanin pressed is no pane answer.

**WA-4**
- The Stop hook (`watch-agents.sh check`) refuses to end the owner's reply (exit 2) while an agent is unwatched or
  the watcher is missing.
  - A list failure blocks once per failure.
  - It is skipped on the dev machine, and in a checkout without the default state dir.
- Source: `.claude/settings.json`, `watch-agents.sh check`. Test: `watch-agents.sh` (unnumbered). Mark: CHANGES
  (C-LOOP). Retired after step 3.

**WA-5**
- Given: a machine that herdr cannot list.
- Then: the watcher says so and exits 1, never "nothing to watch". Dead entries are pruned only when every machine
  answered.
- Source: `watch-agents.sh`. Test: `watch-agents.sh` (unnumbered). Mark: PARITY (host down ≠ agents gone).

**WA-6**
- A watcher still listing holds its lock without having written its set. The lock is not inherited by the waits.
- Source: `watch-agents.sh`. Test: `watch-agents.sh`. Mark: CHANGES (C-LOCK).

## 11. Watchdog

These scenarios cover how a hung loop is detected and killed.

**WD-1**
- A loop is hung when it holds its lock, its newest event (or gate beat) is ≥ 45 min old, and the worker is
  idle, done or gone.
- Then: kill the loop's process subtree (found through the lock's `/proc` fd openers), write the `.watchdog`
  mark, and log `watchdog: … hung`.
- Source: `watchdog.sh`. Test: `watchdog.sh#2,#5,#8`. Mark: CHANGES (C-LOCK).
  fanin has no loop processes. A run without a heartbeat or result for `worker_timeout` is ended by the timer.
  fanin itself is supervised by systemd.

**WD-2**
- Spared:
  - No lock or a dead holder.
  - A working or blocked worker.
  - A merge lock held by the loop.
  - A worker's own bg footer, up to 180 min.
- Source: `watchdog.sh`. Test: `watchdog.sh#1,#3,#4,#10`. Mark: PARITY (as run-timeout exceptions).

**WD-3**
- Given: an unreadable worker status (no jq) or a corrupt event date.
- Then: the watchdog dies loudly or reports the lane unreadable. It never kills.
- Source: `watchdog.sh`. Test: `watchdog.sh#6,#6b,#9`. Mark: PARITY (fail closed: an unknown state never ends a
  run).

**WD-4**
- It works when started by systemd with a bare environment.
- Test: `watchdog.sh#7`. Mark: PARITY (fanin's unit, `deploy/systemd/fanind.service`).

**WD-5**
- Given: a run that is still working `worker_max_wall` (90 min) after its start.
- Then: it is handed over to a fresh run with `wall time spent: …`, or its task pauses after `max_runs_per_task`
  runs. A dialog, a held lock, own background work or an unknown status still spares it.
- Source: none; the bash watchdog has no wall limit. Mark: CHANGES (C-BUDGET).

**WD-6**
- Given: a run that reported `done_pr #n` and was nudged back to working (a fix or review nudge) times out.
- Then: the PR is gated again as if the run had just reported it; the task neither fails nor pauses.
- Source: incident 2026-11-29. Test: `internal/sched/wall_test.go`. Mark: CHANGES.

**WD-7**
- Given: a run without a result times out (`worker_timeout`).
- Then: while the task has used fewer than `max_runs_per_task` runs, the run is handed over to a fresh one with
  `worker timeout: no heartbeat or result for <d>`. Only the last run's timeout fails the task, and then the
  owner gets the stuck question (OA-13).
- Source: incident 2026-11-29. Test: `internal/sched/wall_test.go`. Mark: CHANGES (C-BUDGET).

**WD-8**
- Given: a non-terminal task with no driver in the store: no observed run, no armed timer, no open owner question,
  no hold and no dependency on a non-terminal task.
- Then: a reconciliation pass at the start and every 60 s repairs it from stored state and records `reconciled`
  with the reason. A live run nobody observes is observed again. A working run without its stall or timeout timer
  gets it armed. A gating task without a gate read gets a gate retry. A stopped task without a question gets the
  stuck question. A timer or question the task no longer needs is closed. A gating task whose ready verdict waits
  for the go is left alone. The pass is plain Go over store rows: no LLM call, no nudge. An unreadable store is a
  failed step, repairs nothing, and is retried. The scheduler test harness checks the same invariant after every
  settled step and fails the test when a non-terminal task has no driver, a running task holds a slot without a
  run, or an open question names no open task.
- Source: —. Test: `internal/sched/progress_test.go`, `internal/sched/invariant_test.go`. Mark: NEW.

**WD-9**
- Given: a gate read, review, pre-go check, pick, plan run or merge that never returns.
- Then: it holds a store lease that expires after its own limit plus 10 min. The reconciliation pass ends the
  expired lease with `reconciled` (`activity lease expired: <kind>`) and cancels the activity. Then a gate read
  reads again, a review counts as failed and runs again, a pre-go check or merge asks the owner and never merges,
  a pick spawns without a hint, and a plan task fails. A result that returns after its lease ended is dropped. An
  unwritable lease starts nothing and is retried. An expiry the store cannot record reports nothing until it can.
  A restart drops the leases of the process before it. There is no LLM call.
- Source: —. Test: `internal/sched/lease_test.go`, `internal/store/lease_test.go`. Mark: NEW.

**WD-10**
- Given: a worker whose run fanind timed out or handed over reports a result with its own run token.
- Then: the report is kept as a late result of that run (`late_result`), not refused and not taken as a current
  report. The reconciliation pass adopts it when the task has no newer result: a late `done_pr` becomes the live
  current run's result and the PR is gated, a late `pushed` branch is offered to the current run (`nudge-late`);
  a late result with a newer result on the task is dropped. A wrong token is still refused (401), and so is a
  report of a run that failed, was canceled or succeeded (409). The decision is plain Go: no LLM call.
- Source: —. Test: `internal/report/report_test.go`, `internal/sched/late_result_test.go`. Mark: NEW.

**WD-11**
- Given: a worker whose status cannot be read: its observation cannot start, ends without the agent being gone, or
  the runtime is unreachable.
- Then: the scheduler observes it again with a capped backoff (10 s, doubling up to 5 min) until it reads again; the
  run keeps its slot and is never ended on the unreadable status. Once the status has stayed unknown for
  `unknown_status_limit` (default 30 min) the owner gets one question that names the task and its slot and its task
  waits as `needs_owner`; it asks again only after the status was read once more and lost again. A status that
  recovers before the limit asks nothing.
- Source: —. Test: `internal/sched/observe_test.go`. Mark: NEW.

**WD-12**
- Given: fanind runs under a service-manager watchdog (`NOTIFY_SOCKET`, `WATCHDOG_USEC`).
- Then: the scheduler loop sends `WATCHDOG=1` after each completed iteration, at most once per a quarter of the
  interval. A loop blocked in a step sends nothing, so the manager restarts fanind. Without the variables nothing is
  sent; a non-positive or non-numeric `WATCHDOG_USEC` is an error naming the variable; a failed send is returned
  and retried.
- Source: —. Test: `internal/watchdog/watchdog_test.go`, `internal/sched/loopstats_test.go`. Mark: CHANGES (new).

**WD-13**
- Given: a project with `loop: fanin` and `loop_stall_after` (default 30 min) that has a ready task, no
  worker (no run, picker or planner in a slot) and no event for `loop_stall_after`, for example a pile-up deadlock.
- Then: the loop logs `ready task skipped` with the reason for each ready task (an active PR at
  `max_active_prs`, the parked ceiling, a hold, or "no cause found"),
  logs `project loop stalled`, opens one `stalled` owner question on the oldest ready
  task that names the project, the quiet time, the cause of each task and a recommended action, and counts it in
  `fanin_stalled_projects` and `fanin_stall_alarms_total`. The question moves no task. An event inside the window
  restarts the count; it asks nothing without a ready task; a paused or error-held project is skipped; while the
  question is open it asks no second one; it closes the question once a worker runs or no task is ready. Without an
  owner channel it only logs and counts.
- Source: —. Test: `internal/sched/stalled_test.go`. Mark: NEW.

**WD-14**
- Given: a project the owner has not stopped, with ready tasks and no busy slot (no run, picker or planner works)
  right after a dispatch pass (stage 2 of the no-deadlock design, owner decision 2026-12-02).
- Then: every skipped ready task has a reason of class `self` (an event inside fanin clears it: the merge of a PR,
  a ci hold lifted by its timer or its fix task, an unpark) or `owner` (only the owner clears it), and the event
  it waits for. A self reason is live when something drives that event: its PR's task is active, the hold's re-read
  timer is armed or its fix task runs, a parked PR's fix runs. An owner reason is live when the project has an open
  owner question. When no ready task is startable and no reason is live, the project is deadlocked: in the same
  step it logs each skip with `reason_class`, `event` and `live`, logs `project deadlocked`, opens one `stalled`
  owner question on the oldest ready task naming each reason, its class and event, and a recommended action, and
  counts it in `fanin_stall_alarms_total`. The open question dedupes and closes once a worker runs or no task is
  ready. `loop_stall_after` (WD-13) stays as the backstop. An unreadable store, timer table or question table is an
  error, never a verdict. The board's queued tasks carry `reason_class` (`self` or `owner`) beside `reason`. A
  fixed-seed property test applies random legal events (PRs in every parked state, stop and ci holds, lifts,
  closed PRs, new tasks) and asserts after every settle that a deadlock has its question.
- Source: owner decision 2026-12-02. Test: `internal/model/liveness_test.go`, `internal/sched/liveness_test.go`,
  `internal/api/board_pileup_test.go`. Mark: NEW.

## 12. Opencode path + review

These scenarios cover sandboxed opencode workers and the PR review.

**OC-1**
- Given: `COMMITTED oc/<branch>` from an opencode worker.
- Then:
  - `oc-pr.sh` fetches from the sandbox remote and pushes fast-forward only (no force).
  - It opens the PR once, with the commit subject, and the body names the reviewer.
  - It reuses the open PR on fix commits.
  - It refuses a non-`oc/` branch, a missing remote, a Gitea project, or a branch the clone lacks.
- Source: `oc-pr.sh`, `loop.sh:481-485`. Test: `oc-pr.sh#1-#6`. Mark: PARITY.

**OC-2**
- `COMMITTED` from a Claude worker is an ERROR.
- Source: `loop.sh:482`. Test: `loop.sh#9`. Mark: PARITY.

**OC-3**
- Claude review:
  - Headless `/pr-review` in a detached worktree of the PR branch.
  - Read-only tools plus `gh pr comment`, 1800 s timeout.
  - The prompt tells the skill to skip its fix step, `make ci` and its CI and branch freshness sections.
  - The comment must exist, and is printed cut to 1500 chars.
  - The worktree is removed either way.
  - fanind starts it once CI is green on a head without `fanin/review`: one run per head, outside the worker
    slots; a failed run posts nothing and runs again on the next gate tick.
  - A head that only merges the base into a head with a ready `fanin/review`, without conflicts or own changes,
    gets `fanin/review` ready without a run; CI still gates it. A head with own changes is reviewed. The third failed run on one head
    goes to the owner instead.
- Source: `review.sh`. Test: `review.sh#1-#4`. Mark: PARITY (ADDENDUM: a headless run with usage accounting).

**OC-4**
- Opencode review:
  - Runs in the sandbox with the cloud-fallback model (or `ORCH_REVIEW_MODEL`/the `review:` header).
  - The diff is capped at 60000 bytes, with a note.
  - The clone must be at the PR head and unchanged after the review, else nothing is posted.
  - Posted with a model footer.
- Source: `review.sh`. Test: `review.sh#5-#7`. Mark: PARITY.

**OC-5**
- A review without the header or verdict is retried once with a correction note.
- Accepted: a preamble, fences and reworded verdicts.
- Failures (no text, no mark, a sudo password prompt naming the sudoers line) give ERROR.
- Source: `review.sh`. Test: `review.sh#8-#10`. Mark: PARITY.

**OC-6**
- A refused push or a failed review stops with ERROR before the gate.
- Source: `loop.sh:484-488`. Test: `loop.sh#8`. Mark: PARITY.

**OC-7**
- Opencode GREEN with `oc-merge: auto`: merged via finish.sh `(opencode, auto)`. Without it: `ready`.
- Source: `loop.sh:493-499`. Test: `loop.sh#9a`. Mark: CHANGES.
  The owner decision "GitHub auto-merges on green" makes auto the default for every GitHub worker kind; the
  per-project switch stays in YAML.

**OC-8**
- Opencode RED: `NUDGE_OC_FIX`. A review RED sends the reviewer's text with it, and the next commit is reviewed
  again. The fix budget is 2.
- Source: `loop.sh:500-505`. Test: `loop.sh#6,#7,#9b`. Mark: CHANGES (C-BUDGET).

**OC-9**
- The review prompt has two parts: evidence fanind read itself (the head's checks and, when one failed, the
  failed-step logs, capped) and the worker's `fanin_report`, marked as unverified claims to check against the diff
  and the evidence.
- An unreadable log answer is an ERROR; nothing is posted.
- Source: —. Test: `internal/review/evidence_test.go`. Mark: CHANGES (the bash review saw only the PR).

**OC-10**
- A project with a `render` review check: fanind downloads the head's CI screenshot artifact, checks names,
  widths (default 1280 and 390), file count and bytes, hashes every file with SHA-256 and attaches them to the
  review.
- The review must list every attached file as inspected; one that misses a file is retried once, then ERROR.
- No artifact, a file over a cap, a wrong name or a missing width is an ERROR; nothing is posted.
- Source: —. Test: `internal/review/evidence_test.go`. Mark: CHANGES (new check).

**OC-11**
- Given: `review_kind: claude` (the default) and `COMMITTED oc/<branch>` from an opencode worker.
- Then:
  - fanind pushes the branch and opens or reuses its PR, whose body names the Claude review, its skill and model.
  - No sandbox review runs. The PR's head gets the Claude review of OC-3 with `review_model` once CI is green,
    with its retries and its cap; `oc_merge` applies to the verdict after it (OC-7).
  - `review_kind: opencode` keeps the sandbox review of OC-4 right after the push.
  - A project without the reviewer of its kind is an ERROR before the push. Another `review_kind` is a config
    error.
- Source: —. Test: `internal/sched/shape_oc_test.go`, `internal/sched/oc_push_test.go`. Mark: CHANGES (the bash
  loop always reviewed opencode PRs with opencode).

**OC-12**
- fanind wires the opencode delivery and the sandbox review.
- A checkout without the `aiagent` remote, an unreadable PR, or a verdict still unreadable after the retry is an
  error, so the owner gets an ERROR (OC-6); nothing is posted.
- Source: —. Test: `cmd/fanind/oc_test.go`. Mark: CHANGES (fanind left both unwired).

**OC-13**
- fanin's review of a head starts only once every check of that head is green: the run reads the PR itself and a
  moved head or a pending check reviews nothing, counts no failed attempt, and the gate reads
  the head again.
- Source: the journal (reviews of a head whose checks were still running). Test: `internal/review/review_test.go`,
  `internal/sched/review_test.go`. Mark: CHANGES.

**OC-14**
- A review run always ends with one log line and one event, `review_posted`, `review_failed` or
  `review_timed_out`, each naming the PR and the head.
- A run that posted no comment is retried once with a correction note before it counts as failed.
- Source: the journal (review runs ending with `no review comment`). Test: `internal/review/review_test.go`,
  `internal/sched/review_test.go`. Mark: CHANGES.

**OC-15**
- fanin reviews each head once, and only when the review can change the outcome: after the PR hygiene of PH-1 to
  PH-4 and once every check of the head is green. A red or pending head starts no review; a head fanin already
  reviewed is never reviewed again, even while its status does not show yet.
- The worker prompts ask for no review of the worker's own (SP-7), so a head never gets two.
- Source: the journal (a worker review and fanin's review of the same head; reviews of heads that changed
  anyway). Test: `internal/sched/review_test.go`, `internal/prompt/prompt_test.go`. Mark: CHANGES.

**OC-16**
- Given: fanin's review of head R was not ready, and the worker pushed head H on top of R.
- Then: when R is an ancestor of H and every file `git diff R H` changes is named in R's review comment, the
  review covers only `git diff R..H`: its prompt carries R's comment and asks that each earlier finding is fixed
  and that the fix adds none. Any other new head gets a review of the whole PR.
- An unreadable ancestry, diff or status answer is an error and posts nothing.
- Source: the journal (a full review after a one-line fix). Test: `internal/review/incremental_test.go`,
  `internal/sched/review_test.go`. Mark: CHANGES.

**OC-17**
- Given: a project with `review_skip_paths`.
- Then: a PR whose changed files all match one of the patterns gets `fanin/review` success
  `ready: only low-risk paths changed (review_skip_paths), no review run` and no run; CI still gates it. A PR with
  one other file, or without files, is reviewed.
- Unreadable files are an error and post nothing; a pattern Go cannot read is an invalid spec before anything runs.
- Source: —. Test: `internal/review/incremental_test.go`. Mark: CHANGES.

**OC-18**
- Given: a worker that is not opencode (task or project `worker_kind`).
- Then: its `committed` report is refused with a 400 the tool shows: a <kind> worker does not commit without a PR;
  keep working, wait for your verify, push the branch, open the PR and report `done_pr` with its number. Nothing is
  recorded, the task stays running. An opencode worker's `committed` is taken.
- Source: —. Test: `internal/report/report_test.go`, `cmd/fanind/commitkinds_test.go`. Mark: CHANGES.

**OC-19**
- Given: a PR task in `needs_owner` whose last move to the owner was an ERROR (OC-2), whose live latest run reports `done_pr` afterwards. A `needs_owner` from any other cause is left to the owner.
- Then: the task moves back to `running`, its stuck question closes and the PR goes to the gate; no fresh run.
- Source: —. Test: `internal/sched/shape_oc_test.go`. Mark: CHANGES.

**OC-20**
- Given: a PR task whose owner answered a question (fanin_ask or pane) that waived a review finding, e.g. the test-first commit order.
- Then: every fanin review of that task carries the answered questions in an `Owner decisions (waivers)` part of its prompt, and the review does not list what they waived as a blocker, so fanin/review no longer stays red on it and the task is not paused with the same question again. Open questions and questions fanin closed itself waive nothing; an unreadable question store fails the review run (retried, then the owner).
- Source: fanin#163. Test: `internal/review/waiver_test.go`, `cmd/fanind/review_waiver_test.go`. Mark: CHANGES.

## 13. deploy-release

**DR-1**
- Given: a GitHub repo with a release tag.
- Then:
  - Find the tag (`v`, plain or `<repo>-v`; 10 lookups at 30 s).
  - Find the docker-push workflow run and watch it.
  - Read the image digest.
  - Find exactly one compose module in the NixOS config repo's `origin/master`.
  - If already current: "nothing to do". Else run `loop.sh <nixos-project> --task "bump …" --model sonnet`
    (`--print-task` only prints).
- Source: `deploy-release.sh`. Test: `internal/intake/release_test.go`. Mark: CHANGES.
  Becomes an intake source (release webhook, IN-5) that queues a task on the NixOS config repo. The nixos code gate
  (owner's go) applies.

**DR-2**
- No or several compose modules, no workflow, or no digest: ERROR, no task.
- Source: `deploy-release.sh`. Test: `internal/intake/release_test.go`. Mark: PARITY.

## 14. status / overview / agents

These read-only views move to the snapshot API and the UI.

**ST-1**
- `status.sh`: one line per project/lane with `loop=`, `worker=`, `merge=free|held by …|stale`, `last:` and
  `open:` (ready, blocked, paused, needs-owner, failed, stranded, loop-all result, merge hold, CI hold with fix
  worker).
  - A lock held after its loop died is `stale`.
  - A blocked agent that settled with a new line no longer waits.
  - Without arguments it lists the registry projects in order.
- Source: `status.sh`. Test: `status.sh`, `registry.sh#6`. Mark: CHANGES (C-STORE): `fanin status` and
  `/api/v1/snapshot`.

**ST-2**
- `overview.sh` (German):
  - Sections: Erledigt (the current run only, newest 4 plus a count), Weiter (queued and not started), what waits
    on the owner, CI and merge holds with the file to remove, decisions, and lane blocks.
  - `--close-done` closes finished workers' panes.
- Source: `overview.sh`. Test: `overview.sh#1-#8`, `rotate-state.sh#7`, `cmd/fanin/cmd_overview_test.go`. Mark: CHANGES
  (C-STORE): the UI board (ADDENDUM §2.11.3). `fanin overview` prints the board sections of the snapshot as English
  text: done this run (count and newest four), next, waiting for owner, ready for go (PR number and verdict line,
  the snapshot's `ready` section), holds with the `fanin hold lift` command,
  decisions. An unreachable daemon is an error, never an empty board.

**ST-3**
- `agents.sh` (German): one line per agent, waiting-on-owner first, managed vs owner sessions. One machine down
  gives one warning line, and the other machine is still listed.
- Source: `agents.sh`. Test: `agents.sh`. Mark: CHANGES (Hosts & Worker view).

**ST-4**
- The project registry:
  - `projects.conf` gives path, machine, forge, base and fallback.
  - State header lines win over it.
  - `machine: local` means this host.
  - An unknown machine dies.
- Source: `lib.sh load_project`. Test: `registry.sh#1-#7`, `lib-header.sh#1-#6`. Mark: CHANGES (C-CONFIG).
  JSON Schema validation at load; a bad config refuses to start.

**ST-5**
- Given: a task that stopped without a result the scheduler acts on: `paused`, `failed`, `needs_owner`, or
  `queued` behind a failed or canceled task (stranded).
- Then: the board lists it under waiting for the owner with its reason (its latest `task_state` detail; for a
  stranded task `waits on failed <id>` or `waits on canceled <id>`) and its open question. `fanin overview` prints
  the reason; `fanin status` counts `failed` and `stranded`. A stranded task is not counted as next work.
- Source: incident 2026-11-29 (stuck tasks invisible). Test: `internal/api/board_test.go`,
  `cmd/fanin/cmd_overview_test.go`, `cmd/fanin/cmd_status_test.go`. Mark: CHANGES.

## 15. rotate-state

**RS-1**
- Run manually at ≥ 100 KiB (or with `--force`), keeping 300 records. It keeps:
  - The header and open readies.
  - The newest blocked/paused entry (per lane).
  - Open queued lines and owner decisions of the last 7 days.
  - The highest spawn per prefix and the current run.
- The rest is archived to `state/archive/<p>-<date>.md`. Kept plus archived equals before.
- Source: `rotate-state.sh`. Test: `rotate-state.sh#1-#3b,#6`. Mark: CHANGES (C-STORE).
  The rendered Markdown shows a window. The store keeps everything, with retention by policy.

**RS-2**
- Appends during the swap survive. A failure leaves the file byte for byte as it was.
- Test: `rotate-state.sh#4,#5`. Mark: CHANGES.
  Rendering writes a temp file and renames it; it never edits in place.

## 16. Owner answers, dialogs, loop-all `next:`

These scenarios cover how owner answers reach workers and what the owner session runs next.

**OA-1**
- `answer.sh` on a blocked dialog: only an option number 1-9 is pressed as a key. Free text is refused, with the
  dialog's options, and nothing is sent or recorded.
- Source: `answer.sh`. Test: `answer.sh`. Mark: CHANGES (C-LOOP): `POST /tasks/{id}/answer` validates the option,
  and fanind presses it as a key in the run's pane (`herdr agent send-keys`).

**OA-2**
- A question in the transcript (the worker is idle): the answer goes in as a prompt, and
  `owner answer for <agent>: …` is logged.
- Source: `answer.sh`. Test: `answer.sh`. Mark: PARITY (as an event).

**OA-3**
- Given: a gone agent, an ended run, herdr not answering, or a failed send.
- Then: ERROR, and nothing is recorded; the question stays open.
- Test: `answer.sh`. Mark: PARITY.

**OA-4**
- `loop-all.sh` runs every loop detached, collects `idle`/`done`, and returns at the first attention line with a
  `next:` recipe:
  - dialog or answer for `blocked`.
  - `merge pr=… go: finish.sh` for `ready`, with no `then:` for an owner task.
  - `restart:` for `paused`.
  - `tell-owner`.
- It ends `running: … | continue:` or "all loops ended".
- Source: `loop-all.sh`. Test: `loop-all.sh#1-#6`. Mark: CHANGES (C-LOOP). Retired after step 3.

**OA-5**
- A loop started elsewhere is reported, not watched or restarted.
- A result that arrived while nobody watched is reported first.
- A loop that ended without a line (killed) needs the orchestrator.
- Source: `loop-all.sh`. Test: `loop-all.sh#3,#4,#8`. Mark: CHANGES (C-LOOP).

**OA-6**
- The owner's go on a `ready` PR runs `finish.sh <p> <n> <agent>`.
- Source: `loop.sh ready()`. Test: `loop.sh#5`. Mark: PARITY (`POST /tasks/{id}/go`).

**OA-7**
- Signal is a note to self only (`--to` must be the own number), prefixed `[<host>/orchestrator]`, at most 600
  chars, and logged with `--project`.
- Source: `signal.sh`. Test: `signal.sh`. Mark: PARITY (the push channel links to `/#/task/<id>`).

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
  is not the task's newest open one, an unknown question, or a revision the task has moved on from is refused
  with 409 `stale` and a message that says to read the question again. Nothing is delivered or recorded; the UI
  refreshes its inbox. An answer that names neither still takes the newest open question.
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
- Source: owner addition 2026-11-29 (no silent stall). Test: `internal/sched/stuck_test.go`,
  `internal/owner/stuck_test.go`. Mark: CHANGES.

**OA-14**
- Given: a queued task waits (`after`) on a task that ended `failed` or `canceled`.
- Then: the waiting task gets its own `stuck` question: `<task> waits on failed <id>` with the options `release`
  (recommended) and `cancel`. A wait on a paused task is not stranded: the paused task has its own question. Once
  the waiting task starts (the task it waited on got done), its open question closes with `task started`.
- Source: owner addition 2026-11-29 (H6). Test: `internal/sched/stuck_test.go`, `internal/store/question_test.go`.
  Mark: CHANGES.

**OA-15**
- Given: the owner answers a `stuck` question (`fanin answer`, the UI or `fanin_answer`).
- Then: nothing goes to a worker; the picked option runs as the owner command: `resume` is `ResumeTask`,
  `release` is `ReleaseTask`, `release dependents` releases each queued task that waits on this one, `cancel` is
  `Cancel`, each with the reason `owner answered question <id>`. The commands close the question. A command that
  is refused (the task moved on) is the answer's error and the question stays open.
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
  tasks that wait on it start. Either closes the question. `retry gate` without a reported `done_pr`, or either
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
- Source: owner addition 2026-11-30. Test: `internal/owner/text_test.go`, `internal/sched/owner_test.go`,
  `internal/runtime/herdr/agent_test.go`, `internal/api/owner_routes_test.go`, `cmd/fanin/cmd_owner_test.go`.
  Mark: CHANGES.

**OA-22**
- Given: the owner cancels a task that queued tasks wait on (`after`).
- Then: with `--replacement <id>` (`CancelRequest.replacement`) the same transaction rewrites the `after` of every
  queued task that waited on the canceled one to the replacement (each task once), and `task_cancelled` records
  `<reason>; replaced by <id> for <tasks>`. A replacement that is the task itself, unknown, of another project,
  `failed` or `canceled`, or that waits (directly or through others) on a task whose wait moves to it, so the
  rewrite would close a cycle, is refused with 409 naming the cycle; nothing changes and nothing is logged.
- Without a replacement the same transaction asks each queued dependent that has no open question its `stuck`
  question at once (`<task> waits on canceled <id>`, `release` recommended, `cancel`) and pushes a note, before the
  scheduler sees the cancel. The question closes when the owner answers it (OA-15), cancels the dependent, or the
  wait no longer strands it (OA-18). No LLM is asked.
- Source: owner addition 2026-12-01 (a canceled task stranded its chain until the next stuck sweep). Test:
  `internal/owner/cancel_test.go`, `internal/api/owner_routes_test.go`, `cmd/fanin/cmd_owner_test.go`.
  Mark: CHANGES.

**OA-23**
- Given: a project with `auto_answer: true` (the default) and a task paused or `needs_owner` whose open `stuck`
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
  `keep ci hold`); a stuck question of a `failed` task; a task with `priority: high` or a label `release`,
  `high-impact`, `secrets`, `deletion` or `deploy`; or a task fanind already answered twice.
- Then: the question stays open for the owner, no answer and no `auto_answered` event is recorded, and the
  scheduler does not offer it again; the refusal is logged.
- Source: owner addition 2026-12-02. Test: `internal/owner/auto_test.go`, `internal/sched/auto_answer_test.go`.
  Mark: CHANGES.

**OA-26**
- Given: a project with `auto_answer: false`.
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

## 17. Failure paths

These scenarios cover herdr, gh and ssh errors and the scripts' strictness.

**FP-1**
- Loop lock: a second loop for the same project/lane dies "already running".
- A killed loop frees its lock at once; children never inherit fds 8/9.
- Source: `loop.sh:88-89`, `lib.sh drop_locks`. Test: `loop.sh#13,#40`, `lock-held.sh`. Mark: CHANGES (C-LOCK).

**FP-2**
- The stop file ends the loop `stopped on request` before the next worker, and is consumed.
- A consumed pause keeps the project stopped across a daemon restart until `resume`.
- Source: `loop.sh:414`. Test: `loop.sh#14`. Mark: CHANGES (`fanin pause`).

**FP-3**
- `ISSUE #n` from an analysis: close the pane and end `done: analysis needs-owner <url>`.
- `NOTHING`: close the pane and end `idle`.
- `BLOCKED`: notify and end `blocked`, keeping the pane.
- Source: `loop.sh:529-560`. Test: `loop.sh` (analysis cases). Mark: CHANGES (C-REPORT).

**FP-4**
- Remote repos run through `ssh -o BatchMode=yes … bash -s` with the lock fds closed. A Git LFS repo without
  git-lfs runs in its `nix develop` shell.
- Source: `lib.sh in_repo, lfs_shell`. Test: `remote.sh#5`, `oc-pr.sh#5`, `review.sh#4`. Mark: CHANGES.
  The worker host becomes a result watcher; the host runner owns remote git.

**FP-5**
- `ORCH_DEBUG=1` names every failing command and does not stop the script.
- Source: `lib.sh`. Test: `lib-helpers.sh#7`. Mark: CHANGES (Go: wrapped errors with `%w` plus structured logs).

**FP-6**
- Every herdr, gh and MCP read that fails ends in a named error, never a default verdict:
  - The gate (GH-5, GT-6).
  - The picker (PK-4).
  - Spawn (SP-5).
  - Nudge (AW-13).
  - Await (AW-6).
- Mark: PARITY. This is the single most important invariant.

**FP-7**
- Closing finished agents, then empty tabs and workspaces, never touches a tab where another pane, agent or owner
  session runs.
- Source: `CLAUDE.md`, `overview.sh --close-done`. Test: `overview.sh#5`. Mark: PARITY (the adapter closes the run
  pane on a terminal state, ADDENDUM §2.10.1-1).

**FP-8**
- A command without a positive `Cmd.Timeout` is refused (`runtime.ErrNoTimeout`) before any process starts; every
  forge CLI, git, pane runtime and helper call sets a limit from `runtime`.
- Source: —. Test: —. Mark: ADDENDUM.

**FP-9**
- A call that hangs is killed with its whole process group when its limit elapses on the injected clock, and fails
  with a `*runtime.TimeoutError` (`runtime.ErrTimeout`). The caller treats it like any failed call: a forge read is
  an error, not a verdict; `git` is an error; a pane call fails the step. Nothing retries inside the runner.
- Source: —. Test: —. Mark: ADDENDUM.

**FP-10**
- Each scheduled project's event cursor is stored (`event_cursors`) with the loop's next transition or after the
  step. A store event committed before a stop or crash is applied after the restart; an event applied before the
  stop is not applied again. A project without a stored cursor starts at the last event.
- Source: —. Test: `internal/sched/events_test.go`, `internal/store/cursor_test.go`. Mark: CHANGES (new).

**FP-11**
- A store event whose handler fails `EventAttempts` (5) times is quarantined: an `event_quarantined` event names its
  seq, type, run and error, the project's cursor moves past it, the owner gets a note, and the project's later
  events move. The quarantined event is not read again after a restart.
- Source: —. Test: `internal/sched/events_test.go`. Mark: CHANGES (new).

**FP-12**
- A step error that belongs to one project (its event, timer, slot fill, owner hand-off or merge) holds only that
  project for `RetryAfter`; the other projects keep reading events and starting workers.
- Source: —. Test: `internal/sched/events_test.go`. Mark: CHANGES (new).

## 18. Shadow import

`fanind --shadow DIR` mirrors the bash state into the store during migration step 3 ([spec](spec/shadow.md)).

**SH-1**
- Given: `state/<label>.md` with spawn, pr, blocked, ready, paused, merged and idle lines.
- Then: one task per worker agent with one run, in the state its newest line sets; a new spawn cancels the
  lane's open task; lines of helpers and notes are skipped.
- Source: `status.sh`, `lib.sh EVENT_RE`. Test: `status.sh`. Mark: CHANGES (C-STORE).

**SH-2**
- Given: `.<label>.merge-hold` or `.<label>.ci-hold` (with `ci-fix: <agent>`).
- Then: an active `merge` or `ci` hold with line 1 as reason and the fix agent's task; a removed file lifts it.
- Source: `lib.sh merge_hold, ci_hold`. Test: `status.sh`. Mark: CHANGES (C-STORE).

**SH-3**
- Given: `.<label>.merge.lock` under a flock.
- Then: the project lock, held by the PR's task, renewed each import; a free flock releases it.
- Source: `status.sh merge_field`. Test: `status.sh`. Mark: CHANGES (C-LOCK).

**SH-4**
- Given: a missing directory, an unreadable or non-UTF-8 file, a held lock with bad content, or no `/proc/locks`.
- Then: `shadow.ErrUnreadable` naming the file, and the store unchanged; never an empty status.
- Source: —. Test: —. Mark: CHANGES (FP-6).

**SH-5**
- The importer never writes to the state directory: it is byte for byte the same after an import.
- An import of an unchanged directory writes no row and no event.
- Source: —. Test: —. Mark: CHANGES (C-STORE).

**SH-6**
- `fanind --shadow DIR` imports before it serves and then every interval; `fanin status` shows the imported
  projects. A failed first import stops `fanind` with exit 1.
- Source: —. Test: —. Mark: CHANGES (C-STORE).

## 19. Intake sources

Webhooks, cron and the release webhook queue the same `intake.TaskRequest` as the CLI ([spec](spec/intake.md)).

**IN-1**
- A delivery to `POST /api/v1/webhooks/<name>` without the HMAC-SHA256 signature of its secret, or with a wrong
  one, is 401 and queues nothing. An unknown name is 404. The route needs no owner token, and a webhook delivery
  to a command endpoint is refused. An unset secret stops the start.
- Source: —. Test: `internal/api/webhook_routes_test.go`, `internal/intake/webhook_test.go`, `cmd/fanind/intake_test.go`. Mark: CHANGES (C-LOOP).

**IN-2**
- Forge webhook: an issue that carries the configured label queues one owner task `<project>-issue-<n>`; a
  redelivery queues nothing more. Other events and issues without the label are ignored.
- Source: —. Test: `internal/intake/webhook_test.go`, `cmd/fanind/intake_test.go`. Mark: CHANGES (C-LOOP).

**IN-3**
- Alert webhook: a firing Alertmanager group queues one analysis; a repeat of the same group and start queues
  nothing more; a resolved group is ignored.
- Source: —. Test: `internal/intake/webhook_test.go`. Mark: CHANGES (C-LOOP).

**IN-4**
- Cron: each entry is a `timers` row; every due queues its task exactly once, also across a restart, and arms
  the next due.
- Source: —. Test: `internal/intake/cron_test.go`. Mark: CHANGES (C-LOCK).

**IN-5**
- Release webhook: a published GitHub release starts DR-1 for the webhook's project; any other event or action is
  ignored.
- Source: `deploy-release.sh`. Test: `internal/intake/webhook_test.go`. Mark: CHANGES (C-LOOP).

## 20. Observability

Metrics, `fanin doctor` and structured logs ([spec](spec/observability.md)).

**OB-1**
- `GET /metrics` (no token) serves the Prometheus text format: tasks and runs per project and state, and the
  counters of runs started, nudges, merges and adapter errors. A store that cannot be read is a 500, never partial
  numbers.
- Source: —. Test: `internal/metrics/metrics_test.go`, `internal/api/metrics_route_test.go`. Mark: CHANGES (C-STORE).

**OB-2**
- Every number is counted from the store, so a store transition raises its counter in the same commit and a
  restart loses nothing.
- Source: —. Test: `internal/metrics/metrics_test.go`. Mark: CHANGES (C-STORE).

**OB-3**
- `fanin doctor` prints one row per check: config, store, herdr, forge auth and branch protection per project
  (`fanin/review` required), systemd. A component that does not answer is a FAIL row and exit 1, never ok. A check
  that cannot run here (a project on a remote host) is a `skip` with its reason. No token is printed.
- Source: —. Test: `internal/doctor/doctor_test.go`, `cmd/fanin/cmd_doctor_test.go`. Mark: CHANGES (C-CONFIG).

**OB-4**
- Every task-bound log line of the scheduler carries `project`, `task_id` and `run_id`.
- Source: —. Test: `internal/sched/logids_test.go`. Mark: CHANGES (C-LOG).

**OB-5**
- The snapshot's runs carry their nudges counted by kind (the template name), from the run's `worker_nudged`
  events.
- Source: —. Test: `internal/api/api_test.go`. Mark: CHANGES.

**OB-6**
- Given: LLM calls fanind causes: a worker run, a headless pick, plan or review.
- Then: every call books its tokens in the store's token ledger as input, cache creation, cache read and output,
  never merged. A worker run's usage updates are split by phase: `implementation`, each fix round (`fix-N`) and each
  other nudge (`nudge-<template>`); a nudge opens its phase, so the reading before it closes the phase before.
  The snapshot's `tokens` and `fanin overview` give totals per project, task shape, model and phase, with the
  billing-weighted figure (cache creation 1.25, cache read 0.1, output 5, against uncached input 1).
- A headless answer without a usage object, or a worker phase left without any usage update, is booked as a
  missing reading and shown as `MISSING`; it is never counted as zero tokens. A failed call books nothing.
- Source: —. Test: `internal/model/tokens_test.go`, `internal/store/usage_test.go`,
  `internal/runtime/headless/headless_test.go`, `internal/sched/tokens_test.go`, `internal/api/api_test.go`,
  `cmd/fanin/cmd_overview_test.go`. Mark: CHANGES (C-BUDGET).

**OB-7**
- Given: a task changes state.
- Then: its `task_state` event names the state the task left and the one it entered (`from`, `to`) next to the
  free-text detail. A `task_state` without both known states, or another event type with one, is refused; rows
  written before read with both empty.
- Source: —. Test: `internal/store/tx_test.go`, `internal/store/status_test.go`. Mark: CHANGES (C-STORE).

**OB-8**
- Given: a worker run whose status line names its Claude Code transcript.
- Then: each status-line update reads the transcript (the main file and every `subagents/*.jsonl` next to it) and
  sends, with the budget, the cumulative calls and tokens per model and main/subagent: input, cache write, cache
  read and output, one call per message id with its last usage, `<synthetic>` and a half-written last line skipped.
  A main-thread call whose context (input, cache write, cache read) reaches `rollover_pct` of the window is late.
  fanind books what grew since the run's last reading of that session into the run's current phase, per model and
  main/subagent, as it books headless calls. Worker behaviour does not change.
- An unreadable transcript still sends the budget and books one missing reading; a shrinking reading or a negative
  count is refused. A status line without a transcript path keeps the old uncached booking.
- Source: —. Test: `pkg/faninmcp/transcript_test.go`, `pkg/faninmcp/statusline_test.go`,
  `pkg/faninmcp/mcpconfig_test.go`, `cmd/fanin/cmd_workerusage_test.go`, `internal/model/transcript_test.go`,
  `internal/store/transcript_test.go`, `internal/report/transcript_test.go`, `internal/sched/resume_test.go`.
  Mark: CHANGES (C-BUDGET).

**OB-9**
- Given: a `prices` table in `fanin.yaml` (USD per million tokens of input, cache write, cache read, output per
  model).
- Then: the snapshot's `task_tokens` lists the newest 50 tasks with tokens: per model the totals, model calls, late
  calls, subagent tokens and USD-eq, and per task the PR, the USD-eq sum and the unpriced models. A model without a
  price has USD-eq `null` and is named in `unpriced`, never counted as 0. `fanin overview` prints one line per task
  of the project: tokens, USD-eq, cache-read share, late calls, subagent share and the quality record.
- A price table with a negative price, a missing kind or an unknown key stops fanind at start; an unreadable ledger
  fails the snapshot.
- Source: —. Test: `internal/config/prices_test.go`, `internal/store/transcript_test.go`,
  `internal/api/tokens_test.go`, `cmd/fanin/cmd_overview_test.go`, `cmd/fanind/prices_test.go`.
  Mark: CHANGES (C-BUDGET).

**OB-10**
- Given: a task of shape pr.
- Then: the store keeps its quality record: the first review verdict (`ready` or `not_ready`, later ones do not
  change it), its fix rounds (CI, conflict and review nudges over all runs) and its red CI gate verdicts. An unknown
  verdict or task is an error.
- Source: —. Test: `internal/store/transcript_test.go`, `internal/sched/tokens_test.go`. Mark: CHANGES (C-BUDGET).

**OB-11**
- Given: a running scheduler.
- Then: `/metrics` lists `fanin_reconcile_repairs_total` (`reconciled` events), `fanin_late_reports_total`
  (`late_result` events), `fanin_tasks_without_driver` (the last reconciliation pass), `fanin_nudges_avoided_total`
  (a review, conflict or fix nudge withheld for a spent budget) and `fanin_oldest_gate_episode_seconds` (age at
  scrape time). Each is 0 without a loop or without the condition.
- Source: —. Test: `internal/metrics/loop_test.go`, `internal/sched/loopstats_test.go`. Mark: CHANGES (new).

## 21. Task scope

A task's `allowed_paths` and the `fanin/scope` commit status ([spec](spec/gate.md#task-scope-scenarios-sc-1-sc-2)).

**SC-1**
- A task takes optional `allowed_paths` (`fanin task add --allow`, repeatable): at most 20 repo-relative paths or
  globs. An empty entry, an absolute path, a drive prefix, a backslash (so a UNC path), a `..` segment, a control
  character or a malformed glob is a 400 (usage error, exit 2) and queues nothing.
- Source: —. Test: `internal/scope/scope_test.go`, `internal/intake/intake_test.go`,
  `internal/api/task_routes_test.go`, `cmd/fanin/cmd_task_test.go`. Mark: CHANGES (C-CONFIG).

**SC-2**
- On every reported PR head that passed the head check, fanind posts `fanin/scope` before the gate: failure when the
  PR's diff against its base touches a file outside `allowed_paths`, success otherwise or when the task has none.
  A failure is a CI red and nudges the worker; a file list or post that fails goes to the owner and never gates.
  `fanin/scope` alone is no CI: such a head is PENDING `no checks`, never green.
- Source: —. Test: `internal/scope/scope_test.go`, `internal/sched/scope_test.go`, `cmd/fanind/scope_test.go`,
  `internal/gate/github_test.go`, `internal/gate/gitea_test.go`. Mark: CHANGES (C-LOOP).

## 22. Plan tasks

A task of shape `plan`: a read-only plan run, the owner's approval of one revision, then the queued tasks
([spec](spec/plan.md)).

**PL-1**
- `fanin task add --plan TEXT` queues an owner task of shape `plan`. With `--task` or `--analyze`, with
  `--worker opencode` or with `--allow` it is a 400 (usage error, exit 2) and queues nothing.
- Source: —. Test: `internal/intake/intake_test.go`, `cmd/fanin/cmd_task_test.go`. Mark: CHANGES (C-LOOP).

**PL-2**
- The plan is the last ```json block of the run's output, valid against `plan.schema.json`: mode `options` with 2-3
  approaches (risks, non-goals) and a recommended one, or mode `review` with only risks and gaps; then 1-20 tasks
  with a unique key, a prompt, `allowed_paths` and checks, `after` only on earlier keys. Anything else, a failed run,
  a plan task the config refuses, or no planner or owner channel ends the task failed with `plan failed: …` and a
  note to the owner; no plan question is asked and nothing is queued. The failed task gets its `stuck` question
  (OA-13).
- Source: —. Test: `internal/plan/plan_test.go`, `internal/sched/plan_test.go`. Mark: CHANGES (C-LOOP).

**PL-3**
- The plan run reads the project's repo with `Read`, `Glob` and `Grep` only, holds the task's slot and records its
  tokens. A valid plan is stored as the next revision and asked as an owner question of kind `plan` in one
  transaction; the task waits in `needs_owner`. A task canceled during its run is asked nothing.
- Source: —. Test: `internal/plan/plan_test.go`, `internal/sched/plan_test.go`, `internal/owner/owner_test.go`.
  Mark: CHANGES (C-LOOP).

**PL-4**
- `approve` queues every task of that revision as owner task `<plan>-<key>`, with its scope, its order and its checks
  in the prompt, and ends the plan task done, all in one transaction; one task that cannot be queued queues none and
  fails the plan. `drop` ends it done and queues nothing. Any other answer reruns the planner with the previous plan
  and the feedback as the next revision.
- Source: —. Test: `internal/sched/plan_test.go`, `internal/store/plan_test.go`, `internal/plan/plan_test.go`.
  Mark: CHANGES (C-LOOP).

## 23. Worker roles

**RL-1**
- A project's `roles.picker|worker|reviewer.model` names the model of each role. Without it a role keeps today's
  choice: the picker model of `worker-kinds.yaml`, `model` or the kind default, `review_model`. A roles entry wins
  over the plain key. A worker or picker model outside its kind's `models`, or an unknown role, is a config error
  naming the key. The picker run of a project uses its picker role's model.
- Source: —. Test: `internal/config/roles_test.go`, `internal/pick/pick_test.go`, `internal/sched/dispatch_test.go`. Mark: CHANGES (new key).

**RL-2**
- `fanin doctor` has a `models` row per project: each role's model must exist for its runtime (kind models for
  picker and worker, a Claude alias or `claude-…` id for a Claude reviewer, a line of `opencode models` for an
  opencode reviewer). An opencode that does not answer is a FAIL row, never ok.
- Source: —. Test: `internal/doctor/models_test.go`. Mark: CHANGES (C-CONFIG).

**RL-3**
- A project with a `render` review check gets a `review-image` row: ok for a Claude reviewer, FAIL for an opencode
  reviewer (opencode does not report image input) naming `review_kind: claude`. A project without the check gets no
  row.
- Source: —. Test: `internal/doctor/models_test.go`. Mark: CHANGES (C-CONFIG).

## 24. Forge redaction

**FG-1**
- Every PR title and body, comment and review text, and commit status description fanin posts to a forge passes a
  filter first: absolute paths (two segments or more), `~/` paths, `file://` URLs and private IPv4 addresses
  (10/8, 172.16/12, 192.168/16, 127/8, 169.254/16) become `<path>`, `<home>`, `<file-url>` and `<private-ip>`;
  configured `redaction.hosts` become `<host>`; `redaction.patterns` run last. http(s) links, relative paths and
  public addresses stay. A pattern that does not compile is a config error naming its key. A client built without a
  filter uses the built-in one.
- Source: —. Test: `internal/forge/scrub_test.go`, `internal/forge/github/write_test.go`,
  `internal/forge/gitea/write_test.go`, `internal/config/config_test.go`, `cmd/fanind/main_test.go`.
  Mark: CHANGES (new).

## 25. Project worker instructions

**WI-1**
- A project's `instructions` (text) or `instructions_file` (path in its checkout) is the standing rule block of
  its workers. Neither set means no block.
- Source: bash prompt headers pasted into every task text. Test: `internal/config/instructions_test.go`. Mark: CHANGES (new key).

**WI-2**
- `instructions` and `instructions_file` are project-only keys: both together, an empty text, an absolute or
  `..` file path, a text over 16 KiB and an unknown sibling key are config errors naming the key.
- Source: —. Test: `internal/config/instructions_test.go`. Mark: CHANGES (new).

**WI-3**
- An `instructions_file` that is missing or empty fails the task before its worker starts, naming the key, the
  file and the fix; it is never skipped.
- Source: —. Test: `internal/config/instructions_test.go`, `internal/sched/dispatch_test.go`. Mark: CHANGES (new).

**WI-4**
- A file over 16 KiB, or one that links out of the checkout, is refused the same way.
- Source: —. Test: `internal/config/instructions_test.go`. Mark: CHANGES (new).

**WI-5**
- Every worker prompt ends with the block `Standing rules of this project:` and the rules, after the template and
  before any handover; the rules are inserted as they are, never expanded. Nudges carry no block.
- Source: —. Test: `internal/prompt/prompt_test.go`, `internal/sched/dispatch_test.go`. Mark: CHANGES (new).

## 26. Health

**HL-1**
- `GET /api/v1/health` lists per configured forge, sorted by name, the `token_env` variable and whether it is set
  and non-empty in fanind's environment (`forge_tokens`: `forge`, `env`, `set`); the value is never in the answer.
- Source: —. Test: `internal/api/api_test.go`, `cmd/fanind/forgetokens_test.go`. Mark: CHANGES (new).

## 27. Web UI render check

**UI-1**
- CI renders every web UI view (`inbox`, `board`, `task`, `hosts`) at 1280 and 390 px from fixture data served by a
  fixture fanind (the real `api.Server` and embedded UI over an in-memory source), and uploads the pictures as the
  artifact `fanin-render`.
- Source: —. Test: `internal/api/renderfixture/fixture_test.go`, the `render` CI job. Mark: CHANGES (new).

**UI-2**
- The render fails on a page error, a request that answers 4xx or 5xx or fails, or a page wider than its viewport.
  The script presses no answer, go, cancel or hold button.
- Source: —. Test: `scripts/render/selfcheck.test.js` (Node, run by the `render` CI job). Mark: CHANGES (new).

**UI-3**
- `wire.Run` carries `host`, `agent`, `kind`, `runtime`, `model` and `context_pct`, read from the run's store
  columns and the effective worker kind of its task. A run with an unknown host or kind, or of a project that left
  the config, leaves those fields empty and the snapshot still answers.
- Source: —. Test: `internal/api/api_test.go`, `internal/api/renderfixture/fixture_test.go`, `cmd/fanind/runkinds_test.go`. Mark: CHANGES (new).

**UI-4**
- A project's derived colour is `PALETTE[fnv1a32(name) % 8]` over the UTF-8 bytes of its name, with the palette
  `blue`, `amber`, `violet`, `teal`, `rose`, `green`, `orange`, `cyan` in that order. It depends only on the name,
  so it is the same on every start and in every view; `color` in `projects/<name>.yaml` overrides it.
- Source: —. Test: `internal/palette/palette_test.go`, `internal/config/config_test.go`. Mark: CHANGES (new).

**UI-5**
- A `color` override must be one of the eight palette names, lower case. Any other value, an empty one or another
  case fails config validation with the project file and `/color` named and the allowed names listed.
- Source: —. Test: `internal/config/config_test.go`, `internal/palette/palette_test.go`. Mark: CHANGES (new).

**UI-6**
- The snapshot's `project_info` has one entry per name in `projects`, in that order: `name`, `host`, `forge`,
  `worker_kind`, `runtime`, `max_parallel`, `paused` (a pause flag is set, requested or in force), `color` (the
  effective palette name) and `color_source` (`derived` or `override`). A project whose config cannot be read,
  or that left the config, keeps its entry with `error` set, the derived colour and its pause flag; the snapshot
  still answers. `projects` stays as it is.
- Source: ui-review-2026-11-28 "Proposed API additions" #2. Test: `internal/api/api_test.go`,
  `internal/api/projectinfo_test.go`, `internal/api/renderfixture/fixture_test.go`, `internal/store/pause_test.go`,
  `cmd/fanind/projectinfo_test.go`. Mark: CHANGES (new).

**UI-7**
- Every open task is listed in exactly one board stage of its project: `next`, `waiting`, `decisions`, `running`
  or `gating`. `running` gives the latest run's id, slot, host and start; `gating` gives the PR and the gate stage
  (`checking`, `ready`, `merging`; `post_merge` is `merging`). A task that moves state moves stage in the next
  snapshot; a blocked queued task stays in `next`; a task with a run but no PR has no `pr`. `ready` stays a subset of
  `gating`, and the ST-2 sections keep their content.
- Source: —. Test: `internal/api/board_test.go`, `internal/api/renderfixture/fixture_test.go`. Mark: CHANGES (new).

**UI-8**
- The board's `failed` section counts the project's failed tasks and lists the newest four, last updated first,
  each with its reason (the detail of its latest state change). Failed tasks stay under `waiting`.
- Source: —. Test: `internal/api/board_test.go`. Mark: CHANGES (new).

**UI-9**
- Extends ST-3. Each `snapshot.hosts` entry carries `capacity` (the sum of `max_parallel` of the projects on the
  host), `used` (unfinished runs whose worker lives there), `projects`, `reachable` and `last_seen`. A host
  without projects has capacity 0 and the hosts view still renders. An unreachable host keeps its capacity, used
  slots and projects, with `reachable` false and the time it was last read. A project moved to another host
  counts toward the new host's capacity, while its still-running run keeps a slot on the old host.
- Source: ui-review-2026-11-28 "Proposed API additions" #4. Test: `internal/api/hosts_test.go`,
  `internal/api/renderfixture/fixture_test.go`, `cmd/fanind/placement_test.go`. Mark: CHANGES (new).

**UI-10**
- `GET /api/v1/tasks/{id}` answers one task, open or closed, with all its runs (each with its pane `tail`, capped at
  `api.MaxTailBytes`), every question with its answer and who answered it (`owner`, `pane`, `fanin`), its gate
  verdicts and its event log. A task without runs answers `runs: []`; a task closed before a restart still answers.
  An unknown id is a 404 `not_found`, a malformed id a 400 `bad_request`, an unreadable store a 500 `internal` with
  no part of the task. The snapshot never carries `tail`.
- Source: —. Test: `internal/api/task_read_test.go`, `internal/store/task_questions_test.go`. Mark: CHANGES (new).

**UI-11**
- Every `gate_verdict` event the scheduler records carries a structured detail (`model.GateVerdict`: `gate`,
  `state` green, pending or red, `ready`, `pr`, `repo`, `head`, `summary`, `reviewer`, `at`). The board's ready
  entries and each open task of the snapshot and of `GET /api/v1/tasks` expose it as `gate_verdict`, with `pr_url`
  built by fanind from the forge's base URL, the repo and the PR number; a forge without a base URL, or a verdict
  without a repo, leaves `pr_url` empty.
- An old event with the `ready #<n>: <line>` detail still parses, and `fanin overview` prints the same text as
  before. A detail that parses as neither is marked `unparsed`: the snapshot still answers, the board lists the
  task under waiting, not ready, and the error is logged once per event, never a crash.
- Source: —. Test: `internal/model/verdict_test.go`, `internal/api/verdict_test.go`, `internal/api/board_test.go`,
  `internal/api/board_stages_test.go`,
  `internal/sched/verdict_test.go`, `internal/forge/prurl_test.go`, `cmd/fanind/prlinks_test.go`,
  `cmd/fanin/cmd_overview_test.go`. Mark: CHANGES (new).

**UI-12**
- The pipeline view's layout is a pure function of the snapshot. Columns run Queued, Needs you (`needs_owner`,
  `paused`, `failed` and open decision tasks), Running, Gating, Merging (`post_merge`) and Done; a task is one node
  in one column. There is one lane per project in `projects` order, none for a project with nothing open and no
  done task. Each lane holds its chains (connected over `after`), ordered by their earliest stage, then creation,
  then id; inside a chain a task sits on the row of its lowest upstream and drops a row when the cell is taken, so
  the same snapshot always gives the same layout. An edge runs from the waiting task to the task it waits for; it
  is `hot` when that task is stuck, `dead` when it failed or was canceled, and absent when it is not in the
  snapshot. A stuck task counts the open tasks that transitively wait on it. A lane's done tasks fold into one
  "n done" toggle (`board.done.count`) and unfold on request. A dependency cycle still lays out.
- Source: concept "Pipeline view". Test: `scripts/render/pipeline.test.js` (Node, run by the `render` CI job). Mark: CHANGES (new).

**UI-13**
- The web UI has a `#pipeline` view, read-only, drawn from the snapshot (`tasks`, `board`, `runs`, `locks`, `holds`,
  `project_info`): stage columns with counts, a lane per project with slot use, host, worker kind, lock, hold and
  pause chips, a node per task linking to its task page, edges and the "n done" toggle. The render check opens it
  at 1280 px from the fixture and fails when a column, a lane's nodes, an edge or the toggle is missing.
- Source: concept "Pipeline view". Test: `internal/api/web_routes_test.go`, `scripts/render/shoot.js` (the `render` CI job). Mark: CHANGES (new).

**UI-14**
- Selecting a pipeline node opens a detail drawer: a fixed overlay on the right that never moves or rescales the
  graph. Opening scrolls the selected node into the part of the viewport the drawer does not cover; closing (the
  close button or Escape) restores the exact scroll from before it opened. The drawer's "Now" box explains the
  node's state and offers the owner actions through the existing owner API: an open question's options and free
  text (answer with `question_id` and `revision`), go on a ready PR, lift on the hold a task is the fix for or a
  held merge, and resume on a failed or paused task, cancel on a failed one. Go, lift and cancel send nothing on the first click; the
  second click confirms.
- Source: concept "Detail panel". Test: `scripts/render/drawer.test.js` (a real browser against a stub daemon, the `render` CI job). Mark: CHANGES (new).

**UI-15**
- The web UI has a "Needs you (n)" header button, on every view, whose count is the length of the triage queue and
  which stays at zero. It opens a full-screen review that walks the queue one item at a time in a fixed order:
  open questions (oldest first), PRs ready for go, failed runs, dead waits (not when the upstream is itself a failed
  run in the queue), holds, paused projects. Each item shows the drawer's Now box and what it blocks. After an
  owner action resolves the item the card turns into "Resolved: <action>" and the mode advances to the next pending
  item (at once under reduced motion, else after 500 ms); a refused action leaves the card. Later skips an item
  until the end; the progress bar has one clickable segment per item (done, later, current, pending); the end state
  is "Nothing needs you", "All done · n handled" or "Done for now · n handled · m left for later" with a button that
  reopens the later items. An item that vanishes on a refresh is shown as "Resolved elsewhere", new items append,
  and the position never changes by itself. Keys: `j` `→` `↓` `n` next, `k` `←` `↑` `p` previous, `1`-`9` the
  numbered option or action, `g` go (second press confirms), `l` later, `o` show in the pipeline, `Esc` leave
  (Enter too at the end); a horizontal swipe moves on touch. Leaving restores the view underneath unchanged.
- Source: concept "Review mode". Test: `scripts/render/review.test.js` (a real browser against a stub daemon, the `render` CI job), `internal/api/web_routes_test.go`. Mark: CHANGES (new).

**UI-16**
- At a phone width (860 px and below) the `#pipeline` view is one collapsed card per project instead of the graph,
  most urgent project first (needs you, then stuck, then moving), only the first card open. The card header is one
  tap target (project, hold, lock and pause marks, slots used, chevron) over a summary of the counts needing you,
  stuck, moving, queued and done. An open card shows the hold, lock and pause banners with their actions, each chain
  as a rail with the waiting task above the task it waits for, single tasks by stage, and the done tasks folded into
  "n done · show". A row carries the title, state pill and PR number; the reason, the "blocks n" count and the inline
  action only when the task waits for the owner or is stuck. Tapping a row opens the detail as a bottom sheet over a
  dimmed backdrop (tap closes it) whose actions are pinned full-width at the bottom. A fixed tab bar with Needs you
  (its count the triage queue), Inbox, Board, Pipeline and Hosts replaces the header nav; every touch target is at
  least 44 px high. The review mode works at that width with big Previous, Later and Next buttons. Widening the
  window switches back to the desktop graph.
- Source: concept "Mobile (390 px)". Test: `scripts/render/phone.test.js` (a real browser at 390 px against a stub daemon), `scripts/render/shoot.js` (the fixture at 390 px), both in the `render` CI job, `internal/api/web_routes_test.go`. Mark: CHANGES (new).

**UI-17**
- Phone hotfixes from the phone review. The gate verdict in the drawer and the review pass renders as text: gate,
  state, the PR as a link when the forge has a base URL, the head cut to 7 characters, the reviewer. A task link works
  as `#task/<id>` and as `#/task/<id>`, the form the notifications use (`internal/notify` `taskPath`; a Go test ties the
  constant to `app.js`). Without a hash the phone opens the pipeline, a wider window the inbox. "Nothing waits for you"
  shows only when the Needs you count (questions, go, failures, dead waits, holds, paused projects) is zero; otherwise
  the empty inbox says how many items need the owner. Form fields are at least 16 px so iOS does not zoom on focus.
  An open phone project card lists the tasks that move or need the owner and folds the queued ones into one row
  "n queued · show".
- Source: the owner-approved phone review of the web UI, 2026-12-02. Test: `scripts/render/drawer.test.js`,
  `scripts/render/phone.test.js` (the `render` CI job), `internal/notify/link_internal_test.go`. Mark: CHANGES (new).

**UI-R01**
- Every web and API answer carries a `Content-Security-Policy` without `unsafe-inline` (`script-src 'self'`,
  `manifest-src 'self'`, `frame-ancestors 'none'`) and `X-Content-Type-Options: nosniff`. The page has no inline
  script or style; `el()` applies `style` through the CSSOM. The UI footer and `GET /api/v1/health` show the build id.
- Source: the owner-approved web UI review of 2026-12-02 (C1 part 1, A5, E6). Test: `internal/api/security_headers_test.go`.
  Mark: CHANGES (new).

## 28. Upgrade and build version

An upgrade script and a stamped version ([install](../user/install.md#upgrade)).

**BV-1**
- `make build` stamps `internal/version` from `git describe`. `fanin version`, `fanind`'s start log line,
  `GET /api/v1/health` (`version`), `GET /api/v1/snapshot` (`version`) and the metric `fanin_build_info{version}`
  (value 1) all carry it.
- Source: —. Test: `internal/version/version_test.go`, `internal/api/api_test.go`, `internal/metrics/metrics_test.go`,
  `cmd/fanin/main_test.go`. Mark: CHANGES (new).

**BV-2**
- The build carries its commit (`make build` stamps it, else the VCS data of `go build`, else `unknown`).
  `GET /api/v1/health` and `GET /api/v1/snapshot` (`commit`), `fanin status` (first line `fanind <version>
  (<commit>)`) and the metric `fanin_build_info{version,commit}` report it.
- Source: —. Test: `internal/version/version_test.go`, `internal/api/api_test.go`,
  `internal/metrics/loop_test.go`, `cmd/fanin/cmd_status_test.go`. Mark: CHANGES (new).

**UP-1**
- `scripts/upgrade.sh REF` with a ref that does not build installs nothing and restarts nothing.
- Source: —. Test: `internal/upgrade/upgrade_integration_test.go`. Mark: CHANGES (new).

**UP-2**
- A config the new `fanin config validate` rejects installs nothing and restarts nothing.
- Source: —. Test: `internal/upgrade/upgrade_integration_test.go`. Mark: CHANGES (new).

**UP-3**
- When the health endpoint does not report the new version within the timeout, the script puts the previous
  binaries back, restarts the unit again and exits non-zero.
- Source: —. Test: `internal/upgrade/upgrade_integration_test.go`. Mark: CHANGES (new).

**UP-4**
- A good upgrade renames both binaries into place from temp files, keeps the previous ones as `NAME.prev`, restarts
  the unit and ends when health reports the new version. It never asks the daemon to be idle.
- Source: —. Test: `internal/upgrade/upgrade_integration_test.go`. Mark: CHANGES (new).

**UP-5**
- Install directory, config directory, URL, unit and systemctl command come from flags or `FANIN_*` variables,
  never from the repo; a missing one is an error that names the variable.
- Source: —. Test: `internal/upgrade/upgrade_integration_test.go`. Mark: CHANGES (new).

**UP-6**
- Before anything is installed, `upgrade.sh` runs the new build's `fanin --config <dir> doctor` and, when set
  (`--smoke` or `FANIN_SMOKE`), the spawn smoke check with `FANIN_NEW_BIN_DIR` pointing at the new build. A failing
  doctor or smoke check installs nothing and restarts nothing; a health miss after the restart still rolls back
  (UP-3).
- Source: —. Test: `internal/upgrade/upgrade_integration_test.go`. Mark: CHANGES (new).

**DP-1**
- The self-deploy record `state/deploy.json` holds the newest merged commit (`merged`) and the commit last deployed
  (`deployed`). `fanin deploy merged|deployed <state dir> <commit>` writes one field atomically and keeps the other;
  a commit that is not hex is refused, a corrupt record is an error. `scripts/deploy-self.sh record` records
  `origin/main` as the merged head.
- Source: —. Test: `internal/deploy/deploy_test.go`, `cmd/fanin/cmd_deploy_test.go`,
  `internal/upgrade/deploy_self_integration_test.go`. Mark: CHANGES (new).

**DP-2**
- `GET /api/v1/snapshot` carries `deploy` `{running, merged, deployed, behind}` when the daemon keeps a record.
  `behind` is true when the running commit is not the merged head. `fanin status` and `fanin overview` print
  `deploy: BEHIND head: running <a>, merged <b>`, or `deploy: running <a> is the merged head`; without a merged
  commit they print no deploy line.
- Source: —. Test: `internal/deploy/deploy_test.go`, `cmd/fanin/cmd_deploy_test.go`. Mark: CHANGES (new).

**DP-3**
- `fanin deploy ready` prints `ready` and exits 0 when no phase is in flight that a restart would cut off; otherwise
  it fails and names every such phase (`task <id> is in post-merge`, `project <p> is locked by <holder>`, DP-5's
  starting run), never a stale lock. An unreadable snapshot is an error, never ready. `fanin deploy idle` is the
  former name of the same check. `scripts/deploy-self.sh deploy` records the merged head, waits until `fanin deploy
  ready` succeeds, runs `upgrade.sh` on exactly the recorded commit and records it as deployed. A blocker still
  there at `FANIN_IDLE_TIMEOUT` fails the step, naming it, and upgrades nothing.
- Source: —. Test: `cmd/fanin/cmd_deploy_test.go`, `internal/upgrade/deploy_self_integration_test.go`. Mark: CHANGES (new).

**DP-4**
- `deploy-self.sh deploy` deploys nothing, records no merged head and succeeds when the recorded deployed commit
  differs from the merged head in none of `FANIN_DEPLOY_PATHS` (default `cmd internal pkg web go.mod go.sum
  Makefile`). A failed upgrade (build, doctor, smoke check or health rollback) records no deployed commit, and so
  does a failed write of the merged head: both fail the step. After a deploy, `FANIN_DEPLOY_EVENT_CMD` runs as
  `CMD deployed <commit>` to report the deployed commit; its failure is logged, not fatal.
- Source: —. Test: `internal/upgrade/deploy_self_integration_test.go`. Mark: CHANGES (new).

**DP-5**
- `fanin deploy ready` names only what is not restart-safe. A run in `starting` (its spawn is in flight; a restart
  fails it and queues the task again, SP-20) blocks the deploy as `run <id> of task <task> is starting`. A working,
  idle, asking, gating or reviewing run does not: it survives the restart (RP-1 to RP-7), so a deploy no longer
  waits for live tasks to end.
- Source: —. Test: `cmd/fanin/cmd_deploy_test.go`. Mark: CHANGES (new).

## 29. Blocked reasons

A blocked result names one reason class; `fanind` applies its policy ([sched](spec/sched.md#blocked-reasons-br-1-to-br-5)).

**BR-1**
- Given: a `blocked` report through `fanin_report`, `fanin report`, the report route or `result.json`.
- Then: it needs `reason`, one of `verify_red_outside_diff`, `needs_secret`, `needs_decision`, `env_broken`; an
  unknown or missing reason is refused (400, a tool error, a CLI error). `test` is required for
  `verify_red_outside_diff` and refused on any other reason; `reason` and `test` are refused on other kinds.
- Source: owner addition 2026-11-30. Test: `internal/model/result_test.go`, `cmd/fanin/cmd_report_test.go`,
  `internal/api/report_routes_test.go`. Mark: CHANGES (new).

**BR-2**
- Given: a PR task reports `verify_red_outside_diff` with a test.
- Then: the test is recorded in `suspect_tests` and the worker gets `nudge-verify-red` once: it opens the PR and
  the forge CI decides; no owner question. The second naming of the same test (any task) since its last fix
  task queues one high-priority fix task that names the reporting tasks; further namings queue none while it is
  live.
- Source: owner addition 2026-11-30. Test: `internal/sched/blocked_test.go`, `internal/store/suspect_test.go`.
  Mark: CHANGES (new).

**BR-3**
- Given: a task reports `needs_decision` or `needs_secret`.
- Then: the task moves to `needs_owner` with `blocked <agent>: <text>` and the owner gets the question; no nudge.
- Source: owner addition 2026-11-30. Test: `internal/sched/blocked_test.go`. Mark: CHANGES (new).

**BR-4**
- Given: a task reports `env_broken`.
- Then: the task is paused (`paused <agent>: env_broken: <text>`), its run ends canceled and the slot is free. It
  gets only the OA-13 stuck question (resume, cancel).
- Source: owner addition 2026-11-30. Test: `internal/sched/blocked_test.go`. Mark: CHANGES (new).

**BR-5**
- Given: a task that already got `nudge-verify-red` reports `verify_red_outside_diff` again.
- Then: the task is paused with the test in the detail, the fix task is queued (the second naming), no second
  nudge is sent and only the OA-13 stuck question is open.
- Source: owner addition 2026-11-30. Test: `internal/sched/blocked_test.go`. Mark: CHANGES (new).

**BR-6**
- Given: tasks paused on the same test red outside their diff (BR-5), and the fix task queued for that test.
- Then: the pause records a `suspect_wait` event per task. When the fix task merges, each of them that is still
  paused is queued again once (`task_resumed`: `resumed: fix task <id> merged, <test> was red outside the diff`);
  a merge seen again, or a task the owner already resumed, resumes nothing.
- Source: owner addition 2026-12-02. Test: `internal/sched/blocked_test.go`, `internal/store/suspect_test.go`.
  Mark: CHANGES (new).

## 30. PR hygiene

fanind repairs in Go what needs no judgement before any review or nudge; no LLM call is made
([spec](spec/gate.md#pr-hygiene-scenarios-ph-1-to-ph-4)).

**PH-1**
- Given: a reported PR head whose title fails `<type>[(scope)][!]: <subject>` with a Conventional Commit type.
- Then: fanind sets the title to the task title (kept when it already matches, else `<type>: <task title>` with the
  type of the head branch, `feat` by default), reads the PR again and gates it; no worker is nudged.
- Source: owner addition 2026-11-30. Test: `internal/hygiene/hygiene_test.go`, `internal/sched/hygiene_test.go`,
  `internal/forge/github/write_test.go`, `internal/forge/gitea/write_test.go`. Mark: CHANGES (new).

**PH-2**
- Given: a reported PR head whose branch is behind `origin/<base>` and has a worktree.
- Then: fanind merges `origin/<base>` into that worktree, pushes the branch, reads the PR again and runs the scope
  check and the gate on the new head. A current branch, or one without a worktree, is left alone.
- Source: owner addition 2026-11-30. Test: `internal/hygiene/hygiene_test.go`, `internal/sched/hygiene_test.go`,
  `cmd/fanind/scope_test.go`. Mark: CHANGES (new).

**PH-3**
- Given: the base does not merge cleanly into the branch, or the merge fails for another reason.
- Then: a conflict is aborted (`git merge --abort`) and nothing is pushed; the gate reads `CONFLICTING` and sends the
  one conflict nudge (CF-1, CF-2). Any other merge failure is an error that asks the owner.
- Source: owner addition 2026-11-30. Test: `internal/hygiene/hygiene_test.go`, `internal/sched/hygiene_test.go`.
  Mark: CHANGES (new).

**PH-4**
- Given: the push of the merged base is refused, or the title or the fetch fails.
- Then: the failure is reported once (the task needs the owner, with the git or forge error) and is never retried:
  the head is not gated and no worker is nudged.
- Source: owner addition 2026-11-30. Test: `internal/hygiene/hygiene_test.go`, `internal/sched/hygiene_test.go`.
  Mark: CHANGES (new).

## 31. hc runtime

The hc adapter (`docs/dev/spec/runtime-hc.md`). Fake hc in tests; the integration tests put a fake `hc` on PATH.

**HC-1**
- A bad agent name or a non-claude kind is `ErrInvalidSpec` before any `hc` call.
- Source: —. Test: `internal/runtime/hc/start_test.go`. Mark: CHANGES (new).

**HC-2**
- An `hc run` answer without `address` is `ErrOddAnswer` and nothing is prompted. Retries, `name_taken` and refused
  specs follow SP-2, SP-3 and SP-15.
- Source: —. Test: `internal/runtime/hc/start_test.go`. Mark: CHANGES (new).

**HC-3**
- The first root `working` or `blocked` within `ReadyWindow` ends Start; an idle claude is nudged as in SP-6.
- Source: —. Test: `internal/runtime/hc/start_test.go`, `internal/runtime/hc/hc_integration_test.go`. Mark: CHANGES (new).

**HC-4**
- A terminal that finishes before any report is `ErrStartFailed` with its exit code and screen tail.
- Source: —. Test: `internal/runtime/hc/start_test.go`. Mark: CHANGES (new).

**HC-5**
- No report within `ReadyWindow` and a trust dialog on screen is `ErrTrustDialog` and the terminal stays for the
  owner; no report and no dialog is `ErrStartFailed`.
- Source: —. Test: `internal/runtime/hc/start_test.go`. Mark: CHANGES (new).

**HC-6**
- A failed Start after `hc run` kills and removes the terminal; a failed cleanup is named in the error.
- Source: —. Test: `internal/runtime/hc/start_test.go`. Mark: CHANGES (new).

**HC-7**
- `hc send` refused as `blocked` (or `finished`, `not_found`, `cancelled`, `status_mismatch`) is
  `ErrPromptRefused`; no call ever carries `--force`.
- Source: —. Test: `internal/runtime/hc/input_test.go`, `internal/runtime/hc/hc_integration_test.go`. Mark: CHANGES (new).

**HC-8**
- A failed send is not resent by the adapter; an unreachable hc, an unreadable answer or a timeout is
  `ErrUnreachable`.
- Source: —. Test: `internal/runtime/hc/input_test.go`. Mark: CHANGES (new).

**HC-9**
- Root `working`, `blocked` and `done` map to `working`, `dialog` and `idle`; a repeat makes no event. `done` with a
  child record waits for it; `error` is `idle` with status `error`; an unknown word or line is `unreachable`.
- Source: —. Test: `internal/runtime/hc/observe_test.go`. Mark: CHANGES (new).

**HC-10**
- A question block takes `Dialog` and `Options` from `msg` without a screen read.
- Source: —. Test: `internal/runtime/hc/observe_test.go`. Mark: CHANGES (new).

**HC-11**
- A permission or auth block takes `Options` from the screen; none found is `DialogUnreadable`. A screen read that
  keeps failing is `unreachable` after the retries.
- Source: —. Test: `internal/runtime/hc/observe_test.go`. Mark: CHANGES (new).

**HC-12**
- `title` and `turn` lines keep a working run from a `quiet` stall; heartbeats do not.
- Source: —. Test: `internal/runtime/hc/observe_more_test.go`. Mark: CHANGES (new).

**HC-13**
- A root `done` with a live shell footer sends no `idle` until the hold ends; that `idle` carries `BGFooter`. A
  footer gone at the recheck is a plain `idle`.
- Source: —. Test: `internal/runtime/hc/observe_more_test.go`. Mark: CHANGES (new).

**HC-14**
- A self-started turn after a `BGFooter` idle is `working`, not `answered_in_pane`.
- Source: —. Test: `internal/runtime/hc/observe_more_test.go`. Mark: CHANGES (new).

**HC-15**
- A silent or ended stream, a `lost` or a `restarted` line re-opens the stream; a change made meanwhile yields its
  event once; lines up to a fresh snapshot are dropped. After the retries it is `unreachable`, or `gone` when hc no
  longer knows the terminal.
- Source: —. Test: `internal/runtime/hc/observe_more_test.go`. Mark: CHANGES (new).

**HC-16**
- A `finished` or `removed` terminal is `gone` and the channel closes. A recorded hc 0.1.22 stream replays.
- Source: —. Test: `internal/runtime/hc/observe_more_test.go`, `internal/runtime/hc/hc_integration_test.go`. Mark: CHANGES (new).

**HC-17**
- `worker_runtime` picks the runtime per project, herdr by default; `hc` with an opencode kind is a config error. A
  run stores its runtime and keeps it after the project switches back.
- Source: —. Test: `internal/config/runtime_test.go`, `internal/runtime/switch_test.go`, `internal/sched/runtime_test.go`. Mark: CHANGES (C-CONFIG).

**HC-18**
- `fanin doctor` has an `hc` row per project on hc: hc 0.1.22 or newer, and a host that is local or listed by
  `hc machine ls`. A missing or old hc, or an unknown host, is FAIL naming the fix.
- Tools are resolved with the PATH of the fanind unit (`systemctl show fanind -p Environment`), never the shell's:
  a `daemon-path` row per `hc`, `gh`, `git`, `claude`, and the `hc` row FAILs when hc is not on it, naming the
  shell's directory of hc to add. A unit that cannot be read or sets no PATH is `skip`.
- Source: incident 2026-12 (doctor said hc ok, the unit PATH lacked it). Test: `internal/doctor/hc_test.go`.
  Mark: CHANGES (C-CONFIG).

**HC-19**
- Given: `hc run` cannot start because the `hc` executable is not on the PATH of the process.
- Then: no retry: the start fails at once with `ErrStartFailed` wrapping `ErrProgramMissing`, naming the unit PATH fix.
- Source: incident 2026-12 (8 tries of `exec: hc: executable file not found`). Test:
  `internal/runtime/hc/start_test.go`, `internal/runtime/exec/exec_integration_test.go`. Mark: CHANGES.

**HC-20**
- Given: hc wants a read of the screen before each send, and a send can fail without a verdict.
- Then: `Prompt` reads the screen, then sends. A send that fails without an hc kind is retried once after a fresh read;
  a second failure is `ErrUnreachable` naming the agent and the terminal. A refusal kind is never retried.
- Source: incident 2026-12 (nudges to a finished worker failed the task). Test: `internal/runtime/hc/input_test.go`.
  Mark: CHANGES (new).

**HC-21**
- Given: the worker's terminal is gone (`not_found` on the read or the send).
- Then: the error wraps `ErrPromptRefused` and `ErrTerminalGone`; a nudge that meets it queues the task again with a
  `task_resumed` event, so a new run continues it, instead of failing the task.
- Source: incident 2026-12. Test: `internal/runtime/hc/input_test.go`, `internal/sched/budget_test.go`. Mark: CHANGES (new).

## 32. Store

**SQ-1**
- Each store connection keeps one prepared statement per query text, so a repeated query is parsed once. A query run
  again while its earlier rows are still open, a multi-statement exec and any query past `maxCachedStmts` kept
  statements run unkept, and all answer as before. A statement that does not prepare is an error and is not kept.
  `Close` finalizes the kept statements.
- Source: —. Test: `internal/store/stmtcache_test.go`. Mark: CHANGES (new).

## 33. Model choice per task

**MC-1**
- A project's `model_rules` choose the worker model without a model call: the default model per task shape
  (`shapes`), upgraded by the task's `--upgrade` flag (`upgrade`), a task label (`labels`, first listed label wins) or a
  path of the task's `allowed_paths` (`paths`, first listed glob wins). Without a matching rule the choice is today's:
  `model`, the picked model, the kind default. A worker kind without models takes none.
- Source: —. Test: `internal/config/modelrules_test.go`, `internal/sched/modelrules_test.go`,
  `cmd/fanin/cmd_task_test.go`. Mark: CHANGES (new key).

**MC-2**
- Precedence: the owner's `--model`, the upgrade flag, a label, a path, the shape default, `model`, the picked model,
  the kind default. The choice names the rule that made it: `owner`, `flag`, `label:<l>`, `path:<glob>`,
  `shape:<s>`, `project`, `picked`, `default`, `none`.
- Source: —. Test: `internal/config/modelrules_test.go`. Mark: CHANGES (new).

**MC-3**
- A rule model outside the worker kind's `models`, an unknown shape key, a bad glob and an unknown `roles.planner`
  model are config errors naming the key; a rule model the task's own worker kind does not take is `ErrModel` and the
  task fails.
- Source: —. Test: `internal/config/modelrules_test.go`. Mark: CHANGES (C-CONFIG).

**MC-4**
- The run starts with the chosen model; `--label` and `--upgrade` of `fanin task add` (and `labels` and `upgrade` of
  `POST /api/v1/tasks`, the labels of a webhook issue) are the inputs.
- Source: —. Test: `internal/sched/modelrules_test.go`. Mark: CHANGES (new).

**MC-5**
- The chosen model and its rule are stored on the task when its run starts (`model` and `model_rule` of the task in
  the snapshot and `GET /api/v1/tasks`, `fanin task list`, the pipeline drawer). A restart or a hand-over run keeps the
  stored choice.
- Source: —. Test: `internal/sched/modelrules_test.go`, `internal/store/modelchoice_test.go`,
  `cmd/fanin/cmd_task_test.go`. Mark: CHANGES (new column).

**MC-6**
- `roles.planner.model` is the model of a plan run; without it the plan task's worker model. The picker and the
  reviewer keep `roles.picker.model` and `roles.reviewer.model` (RL-1).
- Source: —. Test: `internal/sched/modelrules_test.go`, `internal/config/modelrules_test.go`. Mark: CHANGES (new key).

**MC-7**
- A model listed under a worker kind's `opt_in_models` (Fable) is chosen only by an explicit owner model (`--model`
  or a run override). A default, picker, rule, label, path, shape or upgrade never yields it: a config that names it
  there is an error naming the key, and a picked one is `ErrModel`. An unknown model is `ErrModel`.
- Source: —. Test: `internal/config/optin_test.go`, `internal/sched/modelrules_test.go`. Mark: CHANGES (new key).

## 34. Worker hooks

**GD-1**
- Given: a Claude worker runs a Bash command containing `git push` (not `--dry-run`).
- Then: the PreToolUse guard hook (matcher `Bash`, timeout `push_verify_timeout`, default 45m) makes fanind run the
  project's `verify` steps in the run's worktree first. Red, timeout or busy denies the push with the failing step
  and its log tail; a verify that cannot run, an unreadable head or a fanind that cannot be reached denies it too
  (fail closed). A project without `verify` steps, or a run without a worktree, is let through. A green head
  (same commit, same uncommitted state) is remembered per run and not verified twice.
- Source: issue #175. Test: `internal/guard/guard_test.go`, `internal/report/hook_test.go`,
  `cmd/fanin/cmd_workerhook_test.go`, `internal/sched/hook_test.go`. Mark: CHANGES (new).

**GD-2**
- Given: a run has reported and its task has an open PR; the worker ends its turn.
- Then: the Stop hook refuses once, naming every unmet condition: uncommitted changes, unpushed commits (or no
  upstream), a branch behind its base (after `git fetch`), an unreadable git answer. The stop after the refusal
  (`stop_hook_active`) goes through. fanind's own review runs after the worker has ended, so it is not a Stop
  condition; a red review wakes the worker through the existing nudge.
- Source: issue #175. Test: `internal/guard/guard_test.go`, `internal/report/hook_test.go`. Mark: CHANGES (new).

**GD-3**
- The run's Claude settings deny `git push` with `--force`, `--force-with-lease` or `-f`, `git rebase`, a push to
  `main` or `master`, `gh pr merge`, and edits to `CHANGELOG*`, lockfiles and the release-please manifest.
- Source: issue #175. Test: `internal/sched/deny_test.go`. Mark: CHANGES (new).

**GD-4**
- A `git commit` while the worktree is on the project's base branch is denied by the guard hook; an unreadable
  branch denies it too.
- Source: issue #175. Test: `internal/guard/guard_test.go`. Mark: CHANGES (new).

**GD-5**
- A SessionStart hook injects the task, base branch, branch and open PR as session context.
- Source: issue #175. Test: `internal/guard/guard_test.go`, `pkg/faninmcp/hook_test.go`. Mark: CHANGES (new).

## 35. Worktree and log sweep

fanind removes what a finished task leaves behind a week later ([spec](spec/sweep.md)).

**SW-1**
- Given: a `done` or `canceled` task whose last change is at least 7 days old and whose worktree is clean and fully
  pushed.
- Then: the hourly sweep removes the worktree and its local branch.
- Source: owner decision 9 of the project-potential report of 2026-12-02. Test: `internal/sweep/sweep_test.go`. Mark: CHANGES (new).

**SW-2**
- Given: a task that is younger than 7 days, or not `done` or `canceled`.
- Then: its worktree and logs stay.
- Source: as SW-1. Test: `internal/sweep/sweep_test.go`. Mark: CHANGES (new).

**SW-3**
- Given: a due worktree that is dirty or has commits origin lacks.
- Then: it stays, with a warning that names the path; the other due worktrees are still swept. Any other failure is
  returned after the remaining ones were tried.
- Source: as SW-1. Test: `internal/sweep/sweep_test.go`. Mark: CHANGES (new).

**SW-4**
- Given: a due task with run directories (`runs/<run>/`: MCP config, settings, `result.json`).
- Then: the sweep removes them, whatever became of the worktree.
- Source: as SW-1. Test: `internal/sweep/sweep_test.go`. Mark: CHANGES (new).

**SW-5**
- `fanin worktrees` lists every linked worktree of each configured project: path, branch, task state (`orphan` when no
  task owns it) and whether HEAD is pushed (`yes`, `no`, or `unknown` when git cannot tell). It deletes nothing.
- Source: as SW-1. Test: `internal/sweep/backlog_test.go`, `cmd/fanin/cmd_worktrees_test.go`. Mark: CHANGES (new).

## 36. Verify run

An opt-in fresh agent run per PR head ([spec](spec/verify.md), [ADR-0005](adr/0005-verify-fresh-run.md)). The block
is `verify_run`; the `verify` step list of AW-17 is separate.

**VF-1**
- Given: a project with and without `verify_run`.
- Then: without it the project is unchanged (no `VerifyRun`); with it, `required_for` defaults to `["**"]`, `host` to
  `local` and `timeout` to 30m, from the embedded schema.
- Source: issue #176. Test: `internal/config/verifyrun_test.go`. Mark: CHANGES (new).

**VF-2**
- Given: an unknown key, a missing `skill`, a bad skill name, timeout or glob, an empty `required_for`, or
  `verify_run` under `defaults`.
- Then: the load fails with the file, the pointer and the rule.
- Source: issue #176. Test: `internal/config/verifyrun_test.go`. Mark: CHANGES (new).

**VF-3**
- Given: `verify_run.host` names a remote host or an unknown one.
- Then: the load fails naming the key, the value and the fix (`host: local`).
- Source: issue #176. Test: `internal/config/verifyrun_test.go`. Mark: CHANGES (new).

**VF-4**
- `fanin config effective` prints `verify_run` with its defaults for a project that sets it, and nothing for one that
  does not.
- Source: issue #176. Test: `internal/config/verifyrun_test.go`. Mark: CHANGES (new).

**VF-5**
- `fanin doctor` row `verify-skill`: ok when `.claude/skills/<skill>` is on `origin/<base>`; FAIL when it is not or
  git cannot say. No row without `verify_run`.
- Source: issue #176. Test: `internal/doctor/verifyrun_test.go`. Mark: CHANGES (new).

**VF-6**
- `fanin doctor` row `verify-host`: ok when the host is `local` and the checkout is a directory; FAIL otherwise.
- Source: issue #176. Test: `internal/doctor/verifyrun_test.go`. Mark: CHANGES (new).

**VF-7**
- Given: a PR head with green checks in a project with `verify_run`.
- Then: a fresh agent runs the skill against that head and sets `fanin/verify`; a new head discards the old verdict.
- Source: issue #176. Test: `internal/verify/agent_test.go`. Mark: CHANGES (new). The `pending` status at run start is
  not posted yet (VF-10).

**VF-8**
- Feature selection: a PR needs a run when a changed file matches `required_for`; a docs-only diff is skipped with
  status success; an unclear diff runs every feature.
- Source: issue #176. Test: —. Mark: CHANGES (new), open in `scripts/scenario-open.txt`.

**VF-9**
- Given: a PR whose changed files all lie under `.claude/skills/verify-*/`.
- Then: it is exempt (bootstrap): `fanin/verify` success without a run.
- Source: issue #176. Test: `internal/verify/agent_test.go`. Mark: CHANGES (new).

**VF-10**
- Gate order: no `fanin/verify` status holds the gate with cause `no_verify`; a pending or red one with cause `verify`;
  the review does not wait for it.
- Source: issue #176. Test: —. Mark: CHANGES (new), open in `scripts/scenario-open.txt`.

**VF-11**
- Verdict `fail`: status failure, and the worker is nudged with the findings and the evidence path.
- Source: issue #176. Test: —. Mark: CHANGES (new), open in `scripts/scenario-open.txt`.

**VF-12**
- Verdict `skill_broken`: no nudge to the worker, the owner is asked. Status error is open: the runner posts no status
  yet, so the gate holds with `no_verify`.
- Source: issue #176. Test: —. Mark: CHANGES (new), open in `scripts/scenario-open.txt`.

**VF-13**
- Evidence: `runs/<run>/evidence/` holds `evidence.json` (written last, atomically) and the files it lists; fanind
  serves exactly those, read-only.
- Source: issue #176. Test: —. Mark: CHANGES (new), open in `scripts/scenario-open.txt`.

**VF-14**
- Cleanup: the PIDs the run started are recorded and their process groups killed when it ends and, for a dead run,
  at fanind start; never by name.
- Source: issue #176. Test: —. Mark: CHANGES (new), open in `scripts/scenario-open.txt`.

**VF-15**
- Given: a skill's `features/` directory of Markdown files with YAML frontmatter (`name`, `paths`) and a body.
- Then: each parses into a feature; an unreadable directory, missing or unknown frontmatter, an empty name or paths, a
  bad glob or a repeated name is an error naming the file and the key.
- Source: issue #176. Test: `internal/verify/featuremap/featuremap_test.go`. Mark: CHANGES (new).

**VF-16**
- Given: a PR's changed files and the feature map.
- Then: a diff only under `.claude/skills/verify-*/` is exempt; a docs-only diff is skipped; otherwise the features
  whose paths match run, and a code file that matches none selects every feature.
- Source: issue #176. Test: `internal/verify/featuremap/featuremap_test.go`. Mark: CHANGES (new).

**VF-17**
- Given: changed files and the feature map.
- Then: `Unmapped` lists the code files no feature covers; `TouchedWithoutUpdate` lists the features whose paths
  changed while no feature file did.
- Source: issue #176. Test: `internal/verify/featuremap/featuremap_test.go`. Mark: CHANGES (new).

**VF-18**
- Given: the embedded `create-verification-skill`.
- Then: its text holds the sections Launch, Doctor, Drive, Evidence, Cleanup and Helpers and each evidence rule (real
  user path only, action/state/side effects, ready from an empty data dir, kill only own PIDs, never delete evidence,
  self-proof attached to the PR).
- Source: issue #176. Test: `internal/skills/skills_test.go`. Mark: CHANGES (new).

**VF-19**
- Given: a run's worktree.
- Then: `skills.Provision` writes the skill atomically under `.claude/skills/` and excludes it through
  `info/exclude`, once and keeping existing lines; it never appears in `git status`.
- Source: issue #176. Test: `internal/skills/skills_test.go`, `internal/skills/skills_integration_test.go`. Mark: CHANGES (new).

**VF-20**
- Given: git cannot name its exclude file, or the skill or exclude file cannot be written, or the skill is unknown.
- Then: `Provision` returns an error matching `ErrProvision` that names the path and the cause.
- Source: issue #176. Test: `internal/skills/skills_test.go`. Mark: CHANGES (new).

**VF-21**
- Given: `fanin verify init <project> [--app NAME]` for a project with `verify_run`, its skill dir not on `origin/<base>`
  and no pause.
- Then: a normal queued PR-shape owner task is created through intake with label `verify-init`, `allowed_paths`
  `.claude/skills/verify-*/**` and a generated prompt: run the provisioned `create-verification-skill`, write
  `.claude/skills/verify-<app>/`, prove it with one real end-to-end run, attach the evidence summary to the PR body, and
  never touch app code. `--app` defaults to the skill name without `verify-`.
- Source: issue #176. Test: `internal/verifyinit/verifyinit_test.go`. Mark: CHANGES (new).

**VF-22**
- Given: `verify init` for a project without `verify_run`, with `--app` naming another dir than `verify_run.skill`,
  whose skill dir is already on `origin/<base>`, that is paused, or whose git cannot answer.
- Then: it is refused, nothing is queued, and the error names the fix (add the block, set `verify_run.skill`, edit or
  delete the existing skill dir, `fanin resume`, fix git). An unreadable git is never "the dir is absent".
- Source: issue #176. Test: `internal/verifyinit/verifyinit_test.go`. Mark: CHANGES (new).

**VF-23**
- Given: `POST /api/v1/projects/{p}/verify/init` and the CLI `fanin verify init`.
- Then: the route answers 201 with the task, 409 `conflict` for a refusal of VF-22, 404 for an unknown project; the CLI
  prints the task ID and wraps the daemon's answer.
- Source: issue #176. Test: `internal/api/verifyinit_route_test.go`, `cmd/fanin/cmd_verify_test.go`. Mark: CHANGES (new).

**VF-24**
- Given: a run of a task labelled `verify-init`.
- Then: after its worktree is prepared, the scheduler provisions `create-verification-skill` into it before the worker
  starts; a failed provision fails the spawn closed, and a daemon without a provisioner fails it too.
- Source: issue #176. Test: `internal/sched/verifyinit_test.go`. Mark: CHANGES (new).

## 37. Quality ladder

Every quality requirement moves as far down as it can: compiler, deterministic checks, verification, review skills,
the human ([spec](spec/quality.md)). The block is `quality`; fanin runs no check itself.

**QL-1**
- Given: a project with and without `quality`.
- Then: without it the project is unchanged (no `Quality`); with it, `promote_after` defaults to 2 and
  `auto_task_limit` to 3, from the embedded schema.
- Source: issue Q-01. Test: `internal/config/quality_test.go`. Mark: CHANGES (new).

**QL-2**
- Given: an unknown key, a missing or empty `mirror`, an unknown `preset` or `nightly` value, a bad `report` name, a
  `promote_after` or `auto_task_limit` below 1, a duplicate glob, or `quality` under `defaults`.
- Then: the load fails with the file and the pointer.
- Source: issue Q-01. Test: `internal/config/quality_test.go`. Mark: CHANGES (new).

**QL-3**
- `fanin config effective` prints `quality` with its defaults for a project that sets it, and nothing for one that
  does not.
- Source: issue Q-01. Test: `internal/config/quality_test.go`. Mark: CHANGES (new).

**QL-4**
- Given: a project with `quality.mirror`.
- Then: the push hook (the verify tier, also behind `fanin_verify`) runs it as one step `mirror` instead of the
  `verify` steps; a red or unreadable run denies the push. The worker prompt names it. Without `quality` both stay
  as before.
- Source: issue Q-01, Q-02. Test: `internal/verify/verify_test.go`, `internal/prompt/worker_test.go`,
  `internal/sched/dispatch_test.go`. Mark: CHANGES (new).

**QL-5**
- Given: `quality.report` names a CI artifact.
- Then: fanin reads `quality-report.json` from the head's artifact; a missing or unparsable report is an error, never
  a pass.
- Source: issue Q-01. Mark: CHANGES (new).

**QL-6**
- Given: a PR that loosens a file matching `quality.guard_paths`.
- Then: it needs the owner's go even on a green gate.
- Source: issue Q-01. Mark: CHANGES (new).

**QL-7**
- Given: a finding seen `quality.promote_after` times.
- Then: it is proposed as a check one rung down the ladder.
- Source: issue Q-01. Mark: CHANGES (new).

**QL-8**
- Given: `quality.nightly` lists a kind.
- Then: fanin shows that kind's nightly CI result and a red one; it runs no nightly check itself.
- Source: issue Q-01. Mark: CHANGES (new).

**QL-9**
- Given: more findings than `quality.auto_task_limit`.
- Then: fanin opens that many tasks at once; the rest wait.
- Source: issue Q-01. Mark: CHANGES (new).

**QL-10**
- Given: a quality requirement fanin proposes.
- Then: it names the lowest ladder rung that can hold it.
- Source: issue Q-01. Mark: CHANGES (new).

**QL-11**
- Given: a project with `quality.mirror`.
- Then: the gate runs it; a red or unreadable run blocks the gate.
- Source: issue Q-01. Mark: CHANGES (new).

## 38. Permission allowlist

A project's `permissions.allow` goes into the run's settings; a prompt it does not cover becomes an owner question
([spec](spec/permission.md)).

**PM-1**
- Given: `permissions.allow` in `defaults` or a project, or neither.
- Then: without it the schema's small default list applies; a project's list replaces it. A blanket rule for Bash or
  an edit tool, a malformed entry, a duplicate or an unknown key is refused at load, naming the entry.
- Source: issue #170. Test: `internal/config/permissions_test.go`, `internal/allowrule/rule_test.go`. Mark: CHANGES (new).

**PM-2**
- Given: a Claude run of a project with `permissions.allow`.
- Then: the run's `settings.json` lists the entries under `permissions.allow` and installs the PermissionRequest
  hook with a timeout of a day.
- Source: issue #170. Test: `internal/sched/permissions_test.go`. Mark: CHANGES (new).

**PM-3**
- Given: a permission prompt that an allowlist entry covers.
- Then: fanind approves it without a question and records a `permission_approved` event with the exact call.
- Source: issue #170. Test: `internal/permission/service_test.go`, `internal/allowrule/rule_test.go`. Mark: CHANGES (new).

**PM-4**
- Given: a permission prompt that no entry covers.
- Then: exactly one owner question of kind `permission` shows the exact command or path; the worker waits for it. Allow
  approves, any other answer denies. The question closes when the run ends.
- Source: issue #170. Test: `internal/permission/service_test.go`, `internal/report/hook_test.go`. Mark: CHANGES (new).

**PM-5**
- Given: a command with a shell operator, substitution or newline, or a path with `..`.
- Then: no pattern entry matches it, so it becomes an owner question.
- Source: issue #170. Test: `internal/allowrule/rule_test.go`, `internal/permission/service_test.go`. Mark: CHANGES (new).

**PM-6**
- Given: Claude Code's PermissionRequest hook input and fanind's answer.
- Then: the hook command parses tool and input, and prints an allow or deny decision; with no verdict it prints nothing.
- Source: issue #170. Test: `pkg/faninmcp/hook_test.go`. Mark: CHANGES (new).

## 39. API contract

The HTTP API and the CLI are contracts: `docs/dev/openapi.yaml` describes `/api/v1`, and a golden file lists the CLI's
commands and flags ([spec](spec/api.md#contract)); the breaking-change check
against `origin/main` is `make api-breaking`, tested by `scripts/test-checks.sh`.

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

## 40. Restart safety

fanind may be restarted at any time (spec/sched.md "Restart at any time"). The test restarts the daemon mid-run in
each phase, with a fake hc and the manual clock, and checks that the run is adopted: its own terminal is observed
again, no second worker is started, no second run exists.

**RP-1**
- Given: a worker working when fanind stops.
- Then: after the start the run is observed on its stored pane, no worker is started, the run stays `working`, its
  stall and timeout timers keep their due times and the stall ladder fires on the old schedule.
- Source: —. Test: `internal/sched/restart_phases_test.go`. Mark: CHANGES (new).

**RP-2**
- Given: a worker idle with a live background footer, one footer wait counted and the await timer armed, when fanind
  stops.
- Then: the footer wait count and the await timer survive. hc emits the idle status again once observed: it counts
  no second wait and arms no second timer while one is armed. An await timer due before the status is known arms
  itself once more one footer wait later instead of ending the ladder step. The ladder then climbs one step per due
  timer as without the restart, to exactly one continue nudge.
- Source: —. Test: `internal/sched/restart_phases_test.go`. Mark: CHANGES (new).

**RP-3**
- Given: a worker in a dialog with one open owner question when fanind stops.
- Then: the question stays open with its ID; the dialog hc emits again is not asked again and sends no second
  note; the owner's answer is pressed into the pane exactly once and closes the question.
- Source: —. Test: `internal/sched/restart_phases_test.go`. Mark: CHANGES (new).

**RP-4**
- Given: a PR gating on pending CI, the gate's wait timer armed, when fanind stops.
- Then: the wait timer, the waits used and the loop state are unchanged after the start; the restart adds no gate
  verdict and no RED. When the timer fires on green CI the PR merges once.
- Source: —. Test: `internal/sched/restart_phases_test.go`. Mark: CHANGES (new).

**RP-5**
- Given: fanin's review run in flight when fanind stops (its process dies with the daemon).
- Then: the review is run once more on the same head; the cut-off review counts as no verdict and nudges no
  worker; the PR merges once.
- Source: —. Test: `internal/sched/restart_phases_test.go`. Mark: CHANGES (new).

**RP-6**
- Given: a merge in flight when fanind stops.
- Then: the resumed merge reads the PR first: shown merged, it goes to post-merge with one hook run and no second
  merge; still open, it merges once more after a re-gate. Neither path marks the task RED, loses the merge or
  leaves the loop state merging.
- Source: —. Test: `internal/sched/restart_phases_test.go`. Mark: CHANGES (new).

**RP-7**
- Given: a run whose progress and `done_pr` result were committed while fanind was down.
- Then: after the start they are applied once: one gate verdict, one merge, one hook run, no second run or worker.
- Source: —. Test: `internal/sched/restart_phases_test.go`. Mark: CHANGES (new).

## Coverage gaps today

These have no test and need one in fanin:

- **Spawn's tab title restore** after a resume.

Write the tests for the failure paths of these first.
