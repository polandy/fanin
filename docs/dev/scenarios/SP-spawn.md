## Spawn

These scenarios cover starting a worker and handing it its prompt.

**SP-1**
- Given: a task and a free agent name.
- When: spawning.
- Then:
  - The project's herdr workspace is found or created, and a new tab is created.
  - Claude starts with the worker MCP config and the session name `<label> · <short title> · <agent>`.
  - The prompt is sent and the worker is seen working.
- Source: `spawn.sh:73-143`. Test: `internal/runtime/hc/start_test.go`, `internal/runtime/herdr/start_integration_test.go`, `internal/runtime/herdr/start_test.go`. Mark: PARITY.

**SP-2**
- Given: the start fails without an agent appearing.
- Then: retry up to 8× at 120 s. If every try fails, the last herdr error is in the message and the tab closes
  (SP-16).
- Source: `spawn.sh:104-122`. Test: `internal/runtime/hc/start_test.go`, `internal/runtime/herdr/start_test.go`. Mark: CHANGES: bash left the tab open.

**SP-3**
- Given: herdr errors after the agent was created, or an older agent of that name lives elsewhere.
- Then: no second start and no prompt to the foreign agent.
- Source: `spawn.sh:104-122`. Test: `internal/runtime/hc/start_test.go`, `internal/runtime/herdr/start_test.go`. Mark: PARITY.

**SP-4**
- Given: Claude shows the folder trust dialog at start.
- Then: the spawn dies at once, naming the pane for the owner.
- Source: `spawn.sh:~118`. Test: `internal/runtime/herdr/start_test.go`. Mark: PARITY.

**SP-5**
- Given: herdr refuses the prompt, or answers oddly before the start.
- Then: the spawn fails with the reason and the pane name, and never reports a started worker.
- Source: `spawn.sh:133-143`. Test: `internal/runtime/herdr/start_test.go`. Mark: PARITY.

**SP-6**
- Given: the prompt is not taken by the input box.
- Then: check 10× at 3 s, resend on an empty box, else press Enter.
- Source: `spawn.sh:133-143`. Test: `internal/runtime/hc/start_test.go`, `internal/runtime/herdr/start_test.go`. Mark: PARITY (adapter detail).

**SP-7**
- The prompt is `worker[-oc][-gitea][-analyze].md`, with `{{INCLUDE:part}}` and `{{REPO}}/{{BASE}}/{{HINT}}`
  filled in.
- A hint is inserted literally. A missing part fails rather than leaving the include in.
- The status-line sentence appears once, right before the format line. The worker runs no review of its own,
  neither of its local diff nor of the PR: fanind's `fanin/review` is the one review per head (OC-15).
- The push limits (`worker-never-merge`, `hard-limits-hosts`) say they cover the project repo (`origin`) only; a step the
  project's own docs require in another repo (e.g. PR screenshots to an assets repo) is part of the task, not an owner decision.
- Source: `lib.sh render_prompt`, `prompts/`. Test: `internal/prompt/prompt_test.go`, `internal/prompt/worker_test.go`, `internal/sched/dispatch_test.go`. Mark: CHANGES (C-REPORT).
  Templates move to `internal/prompt`; the status-line part becomes "call `fanin_report`".

**SP-8**
- Given: a spawn fails.
- Then: the loop logs `spawn failed <agent>`, ends `ERROR`, and the next spawn skips that number.
- Source: `loop.sh:450-455`, `next_agent`. Test: `internal/sched/dispatch_test.go`, `internal/sched/faults_test.go`, `internal/sched/timer_test.go`. Mark: CHANGES (C-STORE).
  A failed run is a run row; numbering comes from the store.

**SP-9**
- Given: an opencode worker.
- Then:
  - GitHub projects only. Gitea projects, analysis questions and unknown kinds are refused.
  - The sandbox clone is synced to `origin/main`; a dirty clone stops the spawn before any herdr call ("is not
    clean").
  - The shim is put on PATH and the oc prompt is sent.
- Source: `spawn.sh:58-71`. Test: `internal/intake/intake_test.go`, `internal/runtime/herdr/opencode_test.go`, `internal/runtime/opencode/opencode_test.go`, `internal/sched/shape_oc_test.go`. Mark: PARITY.

**SP-10**
- Given: the state names a live worker of this project/lane and no `--agent` was given.
- Then: that worker is resumed, not a second one started. A worker that chain.sh keeps open for the owner is
  skipped, and a fresh one starts beside it.
- Source: `loop.sh:146-156,398-410`. Test: `cmd/fanind/sched_test.go`, `internal/sched/faults_test.go`, `internal/sched/resume_test.go`. Mark: CHANGES (C-STORE).
  The live run comes from the store, not from herdr plus log parsing.

**SP-11**
- Given: herdr cannot say whether the worker lives.
- Then: `ERROR: status of <agent> unknown …, no second worker started`.
- Source: `loop.sh:398`. Test: `internal/runtime/herdr/start_test.go`, `internal/sched/chain_test.go`, `internal/sched/faults_test.go`, `internal/sched/resume_test.go`. Mark: PARITY.

**SP-12**
- Given: a Claude worker is spawned for a task.
- Then: fanind creates its own git worktree and branch from `origin/<base>` (or reuses the one a follow-up run of
  the task already has) and starts the pane there; the prompt and the handover name both. Two slots of one project
  never share one. A failed `git worktree add` (branch exists, path taken, full disk) fails the spawn before the
  start. A task keeps the path of its open worktree when `worktree_dir` changes later; only a task without one takes
  the new dir. The commit guard, the stop guard and `fanin_verify` resolve that same path (one resolver with spawn),
  and a command whose working directory is missing fails naming the directory, not the program.
- Source: —. Test: `internal/sched/treepath_test.go`, `internal/runtime/runtime_test.go`. Mark: CHANGES. The bash worker created its worktree from the prompt.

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
  `ErrInUse` unless SP-19 releases it (SP-35 adopts a clean unowned one), a branch origin lacks `ErrBranchMissing` (SP-41 follows), a local branch without a worktree is checked out at the run's path when it equals
  `origin/<branch>`, else `ErrBranchExists`; each fails the spawn before the start. `pr` needs `branch`; both are for owner tasks, not on the base branch, not for
  opencode.
- Source: honeycomb #465 (a handover merged the old branch into a new one and closed the old PR). Test:
  `internal/worktree/worktree_test.go`, `internal/sched/worktree_test.go`, `internal/intake/intake_test.go`.
  Mark: CHANGES.

**SP-41**
- Given: the start of a task that continues `branch` meets `worktree.ErrBranchMissing`: origin answered that it has no
  such branch.
- Then:
  - Without `pr`: the run ends failed and the task is queued again with its `branch` cleared, both with the detail
    `branch missing on origin: <branch>; starting on a new branch from <base>` in their state events. The next run gets
    a new branch from the base; its prompt neither continues a branch nor carries a handover until a worker started. No
    stuck question is asked, of the task or of the tasks that wait on it.
  - With `pr`: the spawn fails as SP-8 does and the branch stays, because the task's work lives there.
  - Only origin's answer counts (`git ls-remote --exit-code` ends with 2, for a remote host asked from the mirror after
    its fetch failed). A network error while asking is retried as SP-32; an auth or any other error fails the spawn as
    SP-8 does, and the owner can resume. Both keep the branch.
  - A local branch of that name is neither deleted nor overwritten: the task's claim on it is released, so the reaper
    leaves it too. A store that fails keeps the branch and fails the spawn.
- Source: owner task fanin-1609 (a replaced task's branch was deleted on origin before the task got its slot). Test:
  `internal/sched/branch_missing_test.go`, `internal/sched/branch_missing_faults_test.go`,
  `internal/mirror/missing_test.go`, `internal/runtime/gitnet_test.go`. Mark: NEW.

**SP-18**
- Given: fanind stops and starts again while a task runs, gates with pending checks, gates with a review in
  flight, waits green with a held merge, merges, or runs its post-merge hook.
- Then: the task ends as it would have without the restart, and no second worker, review, merge or hook starts.
  The loop's state of each task (gate state and phase, reviewed head, failed reviews on one head, held merge,
  standing go, merge in flight) lives in `task_loop`, written in the transaction of the transition it belongs to;
  a review capped before the restart goes to the owner on the same failure as without it; a PR the daemon's own merge left `MERGED` goes to `post_merge`, never to RED; a hook cut
  off by the stop keeps its hold (MG-5) and fails the task's hook. A result reported while fanind was down, or
  whose handling a stop cut off, is taken on the start; so is a first gate read cut off before its phase was
  stored. Every gating task leaves a restart with an armed gate timer, a hold, a merge in progress, a go or a
  gate turn started: a stored gate state without a phase or a timer is read again at once. Every scenario
  chain, rebuilt on the same store after each of its steps, ends as it does uninterrupted.
- Source: `docs/dev/spec/sched-restart.md` (Restart). Test: `internal/sched/restart_test.go`,
  `internal/sched/chain_test.go`, `internal/store/loop_test.go`. Mark: CHANGES. The bash loop restarted only
  while idle.

**SP-19**
- Given: a task adopts a branch (SP-17) that the worktree of another task of the project still has checked out.
- Then: a holder task that is `done`, `canceled` or `failed` has its worktree released when it is clean and origin has its
  `HEAD`: the tree is removed, the local branch deleted, and the spawn goes on. A dirty tree (`ErrDirty`), unpushed
  commits (`ErrUnpushed`), a git failure or an unreadable store fails the spawn before the start, naming the tree
  and the fix. A holder that is live, and a tree no task has, are never released: a `running`, `needs_owner` or
  `paused` task whose branch is the adopted one keeps the task queued (SP-37); any other live holder (its error names
  the task and its state) fails the spawn on `ErrInUse`, and so does a tree no task has unless SP-35 adopts a clean one.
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

**SP-21**
- Given: a gating task whose runs name no `done_pr` PR, when its gate timer fires or fanind starts again.
- Then: the result decides, never a silent no-op: `blocked` asks the owner with the worker's text; any other kind
  blocks the task (`needs_owner`); no result reads the gate of the task's own PR, and a task without one asks
  the owner. The gate state is dropped on every exit but the read.
- Source: fanin-364. Test: `internal/sched/gate_noresult_test.go`. Mark: CHANGES.

**SP-22**
- Given: fanind's environment holds the owner token, the forge tokens and other variables.
- Then: a child process started through `runtime/exec` (headless picker, plan, review, verify, hooks, hc, herdr,
  git, gh) gets only the names of `runtime.ChildEnvAllow` from it (`PATH`, `HOME`, `LANG`, `LC_*`, `XDG_*`,
  `GIT_*` but `GIT_ASKPASS`, ...) plus its command's own `Env`; no owner or forge token variable reaches it.
- Source: fanin-452 (arch review E11). Test: `internal/runtime/env_test.go`,
  `internal/runtime/exec/exec_integration_test.go`. Mark: CHANGES. The bash loop passed its whole environment on.

**SP-23**
- Given: a command whose own `Env` names a secret of fanind's secrets list.
- Then: the variable is stripped all the same, unless the command's `Secrets` allows that name for this call.
- Source: fanin-452. Test: `internal/runtime/env_test.go`, `internal/runtime/exec/exec_integration_test.go`.
  Mark: CHANGES.

**SP-24**
- Given: a GitHub forge whose `token_env` holds a token.
- Then: every gh call of the forge adapter (and the picker's owner-issue read) gets the token as
  `GH_TOKEN` in its own `Env`, allowed through for that call; without a token gh uses its own login and gets no
  `GH_TOKEN`.
- Source: fanin-452. Test: `internal/forge/github/token_test.go`, `cmd/fanind/childenv_test.go`. Mark: CHANGES.

**SP-25**
- Given: the config at fanind's start.
- Then: the secrets list holds `owner_token_env`, every forge's `token_env`, every webhook's `secret_env`,
  `notify.webhook_header_env`, `notify.ntfy_token_env` and `GH_TOKEN`, each once; an empty name adds nothing.
- Source: fanin-452. Test: `internal/config/secrets_test.go`, `cmd/fanind/childenv_test.go`. Mark: CHANGES.

**SP-26**
- Given: two ref-updating git calls (fetch, pull, push, worktree, branch, update-ref, tag, remote, gc, pack-refs) in
  one project clone or its worktrees at the same time, from any fanind path (spawn, pre-go hook, hygiene, stop guard).
- Then: the runner runs them one after the other, so two fetches never race on one `refs/remotes/origin/*` ref
  ("cannot lock ref"); a waiter whose context ends returns without running; a read-only git call never waits.
- Test: `internal/runtime/gitlock_test.go`. Mark: NEW.

**SP-27**
- Given: ref-updating git calls in the clones of two different projects.
- Then: they run in parallel.
- Test: `internal/runtime/gitlock_test.go`. Mark: NEW.

**SP-28**
- Given: a spawn whose git call fails on a lock held outside fanind (`cannot lock ref`, `Unable to create ...lock`).
- Then: the run ends failed and the task is queued again through the normal dispatch, once (`git lock busy: ...`);
  a second lock error of the task, or any other git error, fails the spawn as SP-8 does, and the stuck question
  follows.
- Test: `internal/sched/worktree_test.go`, `internal/runtime/gitlock_test.go`. Mark: NEW.

**SP-29**
- Given: a claude worker's pasted prompt still sits in its input box (`❯ [Pasted text #1 +36 lines]`) after the
  prompt's Enter, while herdr calls the agent idle or already working.
- Then:
  - Start is not done: each check presses Enter again, never a second paste, until the box no longer holds the
    prompt; only then does a `working` status end the start.
  - A box that still holds it at the last check fails the spawn with `ErrPromptRefused` (and `ErrNotWorking`),
    naming the agent, the pane and the status, so the run never starts as a silent worker that ends in "no status".
- Test: `internal/runtime/herdr/submit_test.go`. Mark: NEW.

**SP-30**
- Given: a message sent to a running herdr worker (`Prompt`) whose pasted text stays in the input box.
- Then: as SP-29 for the start prompt: Prompt presses Enter only, never a second paste, waiting `WorkCheckInterval`
  after each, until the box is empty. Text still there after `UnsentEnters` Enters is `ErrNotSubmitted` naming the
  agent, the pane and the status.
- Test: `internal/runtime/herdr/submit_test.go`. Mark: NEW.

**SP-31**
- Given: a task whose run is still live when it is started again (queued while its run works), or a run created on a
  slot a live run still holds.
- Then:
  - Starting the run cancels every earlier live run of the task (`superseded by a new run of the task`) and closes
    its worker, so a task has one live run.
  - A queued task's live run still holds its slot for the dispatcher, so no other task takes it.
  - The store refuses a run on a slot a live run holds (`ErrRunLive`).
  - A question of a run that ended or that a newer run replaced is refused (`ErrStaleRun`) and filed nowhere.
- Test: `internal/sched/one_run_test.go`, `internal/store/run_live_test.go`, `internal/owner/tool_test.go`. Mark: NEW.

**SP-32**
- Given: a spawn whose `git fetch` or `git ls-remote` of the worktree preparation fails on the network (DNS, connection refused or
  timed out, network unreachable, git's net timeout).
- Then:
  - The run ends failed (`git network down: ...`) and the task stays queued; it is dispatched again after a backoff
    of 60 s doubling, capped at 10 min (`spawn_retry` timer). No question is asked and the stuck budget is not spent.
  - The first fetch that works spawns the worker as usual.
  - An outage that lasts `gate.network_outage` (default `2h`, the gate's bound) fails the spawn as SP-8 does: one
    stuck question, `resume` recommended.
  - Any other git error (auth, missing ref, conflict) fails the spawn at once.
- Test: `internal/sched/spawn_network_test.go`, `internal/runtime/gitnet_test.go`. Mark: NEW.

**SP-33**
- Given: a follow-up run reuses its worktree (SP-12) and a dependency dir (see GD-11) below it, to a depth of four, is
  a symlink that leads outside the worktree.
- Then: before the worker starts, `Prepare` removes that link (never its target), so the project's install command
  fills a real directory. Links inside the worktree, real directories and other names stay; a missing worktree has
  nothing to repair; a tree or link that cannot be read or removed fails the prepare with `ErrRepair` naming the fix.
- Source: owner task fanin-814. Test: `internal/worktree/deplinks_test.go`. Mark: CHANGES (new).

**SP-34**
- Given: a ref-updating git call (SP-26) that fails with a ref-lock error (`cannot lock ref`,
  `unable to update local ref`, `Unable to create ...lock`), e.g. a fetch racing a git process outside fanind.
- Then: the runner runs it again up to three times, two seconds apart on the injected clock, with the clone's lock
  free while it waits; the error that still stands afterwards surfaces unchanged with its text (SP-28 follows). Any
  other error is not retried; a waiter whose context ends returns at once.
- Source: owner task fanin-947. Test: `internal/runtime/gitlock_test.go`. Mark: NEW.

**SP-35**
- Given: a task's branch is checked out in a worktree of the same project at another path than the run's (e.g. after a
  `worktree_dir` change), and no other task of the project owns that worktree.
- Then: when the worktree is clean (`Worktrees.Adoptable`) and no other live run of the task exists, the run adopts that
  path: it is registered as the run's worktree (a later `treeFor` finds it), prepared there and the worker starts in it.
  A dirty worktree (`ErrDirty`), one a live run of the task owns, a git failure or an unreadable store fails the spawn on
  `ErrInUse`, naming the worktree and the fix. The project's primary checkout is never adopted (`ErrInUse`). A worktree of another task keeps SP-19.
- Source: owner task fanin-981. Test: `internal/worktree/adopt_integration_test.go`, `internal/sched/worktree_test.go`.
  Mark: NEW.

**SP-36**
- Given: a task is cancelled (by the owner or by fanind's replacement) while its last run's worktree is still open.
- Then: off the loop the scheduler stops the run's live worker, commits what is uncommitted (hooks skipped) and,
  when `HEAD` holds commits past `origin/<base>`, pushes it to `wip/<task>`, or to the replacement's branch when the
  replacement continues the run's branch. A queued replacement without a branch and without a run then continues
  the pushed branch. The replacement is not dispatched, and the reaper leaves the worktree and branch, from the
  cancel on until the end of the push is recorded (SP-42). A failed
  push is logged, the worktree stays (SW-9) and the replacement starts fresh.
- Source: owner task fanin-971 (2026-12-14: two finished commits stayed in a kept worktree).
  Test: `internal/sched/replace_keep_test.go`, `internal/sched/branchwork_test.go`. Mark: CHANGES (C-LOOP).

**SP-37**
- Given: a queued task continues branch B (`--branch`) while another `running`, `needs_owner` or `paused` task of the
  project holds B (its `branch`, a run's branch or its worktree's branch).
- Then: the task is not dispatched and stays queued, so it can be named in `task cancel --replacement`; once that
  task is cancelled and its work pushed (SP-36), it starts and SP-19 releases the old worktree.
- Source: owner task fanin-971 (2026-12-14: a replacement on a running task's branch failed at once).
  Test: `internal/sched/replace_keep_test.go`. Mark: CHANGES (C-LOOP).

**SP-42**
- Given: a queued task replaces one or more cancelled tasks, directly or through a task that was replaced itself, and the
  work of one of them (SP-36) is not saved yet.
- Then: the replacement does not start, whatever the order of cancel, dispatch and restart. The wait comes from the store:
  a cancelled task with a run and an open worktree owes a salvage until a `salvage_ended` event follows its cancel.
  - A stop or a crash during the salvage: the new daemon keeps the wait, its reaper leaves the worktree alone, and it starts the
    salvage again, also for a task cancelled without a replacement.
  - A cancel that lands while the picker runs: the wait is read again right before the start and the task stays queued.
  - One replacement for two tasks waits for both salvages and continues the branch of the one that ended first.
  - `task supersede` during the salvage of a plain cancel holds the replacement too. When the replacement continues the
    branch of the cancelled run, the work is pushed again to that branch before the end is recorded.
  - A cancel the loop has not read yet holds the replacement, with or without a branch.
  - A salvage that failed, a quarantined cancel event (FP-11) and a salvage that could not be started
    `EventAttempts` times after a restart are ends too: the replacement starts fresh. An end the store cannot record is no
    end: the salvage runs again.
  - The quarantine of a cancel whose salvage ended already, or that owed none, records no end.
  - A replaced task without a run or an open worktree holds nothing: the replacement starts in the first step.
  - A cancel or a supersede that commits after the replacement started, or after the salvage ended, changes nothing.
  - An unreadable store is an error, never a free start, also in the reaper: a task or runs it cannot read leave the
    worktree unmarked and the salvage owed.
- Source: owner task fanin-1466 (delta check of PR #881, 2026-12-23). Test: `internal/sched/replace_keep_test.go`,
  `internal/store/replaced_test.go`. Mark: NEW.

**SP-38**
- Given: a worker reports its result (any kind) after its runtime started it and before fanind recorded that start, so
  the loop reads `result_reported` while the run is still `starting`.
- Then: the transaction that moves the run to `working` appends `result_reported` again, and the next step takes the
  result like any report: a `done_pr` is gated, a `blocked` asks the owner. A result the loop has not read yet is left to
  its event, so it is taken once. A failed take is retried after `RetryAfter`, and a restart before the take still takes
  it.
- Source: owner task fanin-1220. Test: `internal/sched/early_result_test.go`. Mark: NEW.

**SP-39**
- Given: fanind starts a claude worker, a review, a verify run or a `fanin_verify` step of a run, on its own host or
  over the runner of a remote one.
- Then: the run's directory `<temp>/fanin-run-<uid>/<run id>` exists before the start, mode 0700 like its root, and the
  process has it as `TMPDIR` in place of the inherited one, a claude process as `CLAUDE_CODE_TMPDIR` too; a `fanin_verify` step gets the
  sub-directory `verify`. An opencode worker, which runs as another user, gets none. A directory that cannot be made, or
  a symlink, a file or another user's directory in its place, stops that start with an error that names the path.
- Source: owner task fanin-1238 (2026-12-22: a full temp quota failed every worker's verify). Test:
  `internal/runtime/runtmp/runtmp_test.go`, `internal/runtime/runtmp/remote_integration_test.go`, `internal/runtime/tempdir_test.go`,
  `internal/runtime/herdr/start_test.go`, `internal/runtime/hc/start_test.go`, `internal/sched/run_temp_test.go`,
  `internal/review/tempdir_test.go`, `internal/verify/agent_test.go`, `internal/verify/verify_test.go`,
  `cmd/fanind/runtemp_test.go`. Mark: NEW.

**SP-40**
- Given: fanind runs under systemd and the herdr or hc server outside its unit.
- Then: the shipped unit has no private `/tmp` and may write there (`ReadWritePaths=/tmp`), so a worker sees the directory
  of SP-39. `fanin doctor` has a `unit-tmp` row that is FAIL with the fix for a loaded unit with `PrivateTmp=yes`, and
  `skip`, never ok, when systemd does not answer, the unit is not loaded or the answer is odd.
- Source: review of PR #873. Test: `internal/doctor/unit_tmp_test.go`. Mark: NEW.

**SP-43**
- Given: a run is handed over and the store read of the task's runs fails when the fresh run is about to start.
- Then: the task stays `running` and the fresh run stays `starting` (no failed spawn); after `RetryAfter` the launch is
  tried again and the run starts.
- Source: CI red of PR #887 (`TestTimerFaultSweep`). Test: `internal/sched/handover_facts_test.go`. Mark: NEW.
