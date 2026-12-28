## Merge lock, post-merge hook, merge hold

These scenarios cover how merges are serialised and what happens after one.

**MG-1**
- One merge (re-gate, finish, hook) at a time per project, across lanes.
- With no contention, the hook runs once in `STATE_DIR` with `ORCH_PROJECT`/`PR`/`LANE`; there is no re-gate and
  no wait.
- Source: `loop.sh:285-316`. Test: `cmd/fanind/merge_test.go`, `internal/hook/hook_test.go`, `internal/sched/merge_bind_test.go`, `internal/sched/merge_serial_test.go`, `internal/store/lock_test.go`. Mark: CHANGES (C-LOCK).
  The lock is a `project_locks` row with holder and lease; the hook gets the same environment.

**MG-2**
- Given: the lock is taken.
- Then: wait up to 3600 s, re-gate after the other merge's hook ended, then merge. A red re-gate gives a nudge
  instead, and the merge happens on the next green. A timeout gives `ERROR: merge lock … held for over …s by …`.
- Source: `loop.sh:293-301,340-345,359`. Test: `internal/sched/merge_queue_test.go`, `internal/sched/merge_serial_test.go`, `internal/store/lock_test.go`. Mark: CHANGES (C-LOCK).

**MG-3**
- Given: the lock holder dies in finish.sh.
- Then: the lock frees and the next merge proceeds.
- Source: `flock` semantics. Test: `internal/sched/merge_serial_test.go`, `internal/store/lock_test.go`. Mark: CHANGES (C-LOCK).
  The lease expires, or the holding run is known dead.

**MG-4**
- Given: the hook fails.
- Then:
  - The PR counts as merged, and the loop ends `ERROR … merging held for all lanes until rm <hold>`.
  - The hold says `failed: <last line>`.
  - Every other merge pauses with `paused #n: merge held (…) (worker still open)`.
- Source: `loop.sh:346-358`, `merge_serial`. Test: `cmd/fanin/cmd_owner_test.go`, `cmd/fanind/merge_test.go`, `internal/api/owner_routes_test.go`, `internal/hook/hook_test.go`, `internal/owner/commands_test.go`, `internal/sched/merge_serial_test.go`, `internal/store/hold_test.go`. Mark: CHANGES (C-STORE).
  The hold is a `holds` row, lifted by `fanin hold lift` or the UI.

**MG-5**
- Given: the holder dies inside its hook.
- Then: the deploy state is unknown, the hold stays, and the others pause.
- Source: `merge_serial` (the hold is written before the hook). Test: `internal/hook/hook_test.go`, `internal/sched/merge_serial_test.go`, `internal/sched/restart_test.go`. Mark: PARITY (write the hold
  before the hook runs).

**MG-6**
- finish.sh:
  - Squash merge with subject `<title> (#n)` and a body of trailers only.
- fanind (beyond finish.sh):
  - The body is a short summary of the PR description (no checklists, test plan or setup sections), then the
    configured `merge.trailers`; an empty description gives trailers only.
  - The final trailer paragraph also carries every `Key: Value` trailer of the PR commits and of a trailing
    trailer block of the PR description (`Spec-Unchanged`, `Co-Authored-By`, `Refs`), deduplicated, so a
    trailer check that passed on the PR passes on the main commit.
  - A title without a Conventional Commit type merges nothing.
  - The merge is bound to the gated head with `--match-head-commit` (GitHub) or `head_commit_id` (Gitea); a head
    that moved, seen before the merge or refused by the forge, merges nothing and is gated again. GitHub's refusal
    is recognised with a straight apostrophe (`didn't`) and with the typographic one (`didn’t`, U+2019).
  - A merge command that fails is followed by a re-read of the PR: a PR that is merged is success whatever the exit
    said; only a PR still open (or an unreadable re-read) keeps the error. The forge's stderr in the error is
    printable and cut to 512 bytes.
  - On GitHub, network failures are retried at 10/30/60 s, and the PR is checked for MERGED before a retry merges
    again.
  - Gitea uses `delete_branch`.
  - A view without a head branch dies before the merge.
- Source: `finish.sh`. Test: `cmd/fanind/merge_test.go`, `internal/config/config_test.go`, `internal/forge/forge_test.go`, `internal/forge/gitea/read_test.go`, `internal/forge/gitea/write_test.go`, `internal/forge/github/read_test.go`, `internal/forge/github/write_test.go`, `internal/sched/merge_policy_test.go`. Mark: PARITY.

**MG-7**
- After a merge: delete the remote branch on the forge, release the task's worktree and local branch through the
  reaper's removal function, and prune the remote refs.
  - A clean checkout on the base is fast-forwarded.
  - A dirty worktree, or a checkout off base or diverged, stays as it is, with a warning.
- Then close the pane (never the tab). The bash tab title restore is not carried over.
- Source: `finish.sh`, `remote/cleanup-branch.sh`. Test: `cmd/fanind/merge_test.go`, `internal/cleanup/cleanup_test.go`, `internal/runtime/hc/input_test.go`, `internal/runtime/herdr/agent_test.go`, `internal/sched/merge_cleanup_test.go`. Mark: PARITY.

**MG-8**
- CI hold:
  - While `state/<p>.ci-hold` stands: no fresh worker ("paused: CI held, no new worker") and no merge (CI-HELD),
    except by the named ci-fix worker.
  - The ci-fix worker starts even when every slot is used, e.g. by a working run and a green PR the hold keeps
    from merging: it takes one slot past `max_parallel`.
  - An expedited fix-lane task (`fanin task expedite`: `tasks.fix_lane` and a `task_expedited` event) starts
    while the hold stands, so the daemon's own repairs never queue behind it; the scheduler logs the pass and
    records `hold_passed` (`<detail> <hold id>`) once per task. Its merge is admitted past the hold (MG-19),
    `fix_lane_slots` still apply, and a stop hold still keeps it. A fix-lane task that was not expedited and any
    other task wait as before.
  - A new hold takes an open task as its fix task instead of queuing a second one when an earlier hold's fix task
    stands, or when the task's open PR has no failed or cancelled check (pending checks still gate) and its diff touches
    every failing job. Nothing is queued; a `suspect_test` event on the reused task names it ("no fix task queued: open
    task <id> already names <red checks>", the text of the verify-red suspect match, BR-6).
  - The fix's merge lifts the hold and nudges the other workers with `NUDGE_CI_FIXED`.
  - A ci hold marks its fix task as fix lane for good (`tasks.fix_lane`, also for `hold add ci --fix` and `hold
    fix`): a lifted hold (e.g. a green base) leaves the running fix in the lane, and the lift nudges every live
    worker but the fix task with `NUDGE_CI_FIXED`; a green lift tells the fix task itself with `nudge-ci-green`
    (MG-35).
  - A failed nudge is named in the lift line.
  - When the store cannot list the live workers after a lift, the hold stays lifted, no worker is nudged and the read
    fails as an error, never as "no live worker".
  - `--ci-fix` without a hold merges like any task.
  - Only a failed newest completed run of a check on the base head opens a hold; a cancelled, skipped or
    superseded run does not.
  - Before each held merge and on a timer the hold is read again: a green base head lifts it with an event that
    names the green SHA, cancels a fix task that never started and nudges the live workers with `NUDGE_CI_FIXED`.
  - Cancelling the fix task reads the base: green lifts the hold; still red asks, unless the hold adopted the task (it
    is replaced, see below), a `stuck` question (`keep ci
    hold` (recommended: `requeue fix` cannot resume a canceled task), `lift ci hold`).
  - An unreadable base CI is never a verdict: before a merge it goes to the owner, on the timer it is a note.
  - A base that went red on its own (a CI job timeout, no fanind merge) gets its hold from the base watch
    (MG-24). The owner can also open one by hand: `fanin hold add ci --project <p> --fix <task> [--reason TEXT]`. The fix task must be an unfinished task of the
    project and the project must have no ci hold for it yet; otherwise it is refused. The hold is an ordinary `ci`
    hold, so the fix task skips the PR limits (CH-8) and takes the extra slot, and a green base lifts it. A
    hand-opened hold, not an exemption of high-priority tasks, was chosen because the hold model already carries
    the fix task, the slot, the lift on green and the recheck timer.
  - A new hold adopts an existing fix instead of queueing a duplicate: an unfinished task of the project titled
    `fix red CI on …` (a fix task of an earlier hold), else the first unfinished task whose open PR has no failed
    or cancelled check (pending checks still gate) and whose diff touches every failing job. An unreadable PR is no verdict: the
    merge goes to the owner and no hold opens.
  - A diff touches a failing job when it changes or deletes the workflow file of the job's failed run, or a file outside
    the workflow directories whose name is a whole word of the check's name. The diff is the compare list of SC-55, by
    its new paths only; a PR for which the forge client lists 300 or more files is no fix, as that list may be of an old base. A PR that renames the red workflow, or moves it out of
    its directory, is therefore no fix: the hold stays and queues its own fix task. A name of fewer than 4
    characters or a generic one (`test`, `build`, `main`, `index`, `lint`, `release`, …) never matches. When the
    workflow is unknown (an unreadable run, a commit status, Gitea), a workflow change does not count. A PR that
    changes one of two red workflows is no fix. In doubt the hold queues its own fix task.
  - A hold whose adopted task ended without a merge (cancelled, failed, reported `nothing`) or whose PR has a failed
    check or was closed gets a new fix task by itself while the base is still red, also when it is red on another
    check by then: at once on a cancel or a `nothing`, else on the timer. No question is asked and the adopted task is
    otherwise left alone. An unsettled or unreadable base leaves it to the next read. Each red base head gets at most
    one own fix task: an open one is taken again, and when it ended the owner is asked as for any fix task. A task the
    owner named (`hold fix`, `hold add ci --fix`) is never replaced. A merge of the adopted task lifts the hold; a base
    still red on the new head opens a new hold.
  - `fanin hold fix <hold> <task>` points an active ci hold at an existing unfinished task of its project that no
    other ci hold names; the task's merge then lifts it.
  - A ci hold remembers the base head SHA it opened for. A lifted hold does not re-open for that head; it waits
    for a new head that is red.
  - On the timer, a fix task whose PR is merged, by fanind or by anyone else, lifts the hold with `fix PR merged
    #<n>`; the unstarted fix tasks of the project are cancelled with the lift and the live workers get
    `NUDGE_CI_FIXED`, which ends them with `nothing`. An unreadable PR keeps the hold and is noted like an
    unreadable base.
  - A fix task that reports `nothing` while its hold stands goes to `needs_owner` with the task's text and the hold
    stays: it is not lifted and not opened again for the same head. The owner is asked (MG-17).
  - A base red only on checks named in `merge.head_only_checks` opens no hold, and a green PR merges through a
    standing ci hold then; any other failed check, a `merge` hold or a `stop` hold still holds the merge.
  - A gating task whose PR the forge shows merged (by anyone but fanind) ends `done` with `merged outside fanind:
    #<n>`, lifts the ci hold it fixed and runs no hook; a closed unmerged or unreadable PR goes to the owner.
- Source: `loop.sh:298,319-329,415-418,457`, owner addition 2026-11-30 (a hold reflects the base as it is now).
  Test: `internal/sched/merge_queue_test.go`, `internal/sched/dispatch_test.go`,
  `internal/sched/hold_expedite_test.go`,
  `internal/sched/merge_ci_test.go`, `internal/sched/ci_adopt_test.go`, `internal/sched/ci_renew_test.go`, `internal/forge/github/run_workflow_test.go`, `internal/sched/ci_stop_test.go`, `cmd/fanind/cifixes_test.go`, `internal/store/hold_test.go`, `internal/owner/stuck_test.go`, `internal/owner/commands_test.go`,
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

**MG-13**
- Given: a PR task whose result text names a self-contained `.html` path, or a task labelled `design`, and a green
  gate.
- Then: nothing merges. The task goes to `needs_owner` with a `mockup` question `approve mockup <path>?` (`#<pr>` for a
  label without a path) and the options `approve`, `request changes` (needs `--text`) and `reject`. Tasks queued
  `--after` it stay queued, as it is not done.
- `approve` records the answer and gates the PR again (`gate_retried`); a green gate then merges as usual. `request
  changes` prompts the same run's worker with the owner's text and the task runs again; its next result asks again.
  `reject` cancels the task and merges nothing. Request changes without text is refused.
- Source: —. Test: `internal/sched/mockup_test.go`. Mark: NEW.

**MG-12**
- Given: a project with `merge.policy` and optionally `merge.auto_paths`, on GitHub or Gitea.
- Then: `auto` (the default) merges a green PR as before. Under `go` a verdict that would merge on its own becomes
  `ready #<pr>: <result>; merge.policy go, the owner's go merges`, with the `pre_go_check` output after it, and
  the task waits in `gating` for `fanin go`.
- A PR whose changed files all match `merge.auto_paths` merges without the go (`green ... (merge.auto_paths,
  auto)`); one file outside waits for the go. An unreadable file list moves the task to `needs_owner` with
  `file list #<pr>: <error>` and merges nothing.
- The go is for the head of the ready verdict: the merge re-gates under the lock, and a green head that moved
  since gets a new ready verdict and waits for a new go, unless only fanind's own catch-ups moved it (MG-43). A red re-gate's fix needs a new go too.
- The ready head and the go's head are in `task_loop`, so a go given before or during a restart merges after it;
  a go appended while fanind was down, newer than the task's last verdict, is applied at the start.
- An unknown policy or an `auto_paths` entry outside the repo or with a bad glob is a config error naming the key.
- Source: —. Test: `internal/sched/merge_queue_test.go`, `internal/sched/merge_policy_test.go`, `internal/config/config_test.go`,
  `internal/store/loop_test.go`. Mark: NEW.

**MG-13**
- Given: a project with the default `merge.policy` (`auto`, also when the key is absent).
- Then: it merges on GREEN without the owner's go: CI, a ready review newer than the head and no guard loosening
  (and a passed verify on a head that needs one, VF-10). A Gitea project with `quality.mirror` takes the same path (GT-11).
- The owner's go stays for: (a) a release PR, told by its head branch (`release-please--branches--*` or `merge.release_branches`), never by its
  title (a worker PR titled `chore(release): …` merges on GREEN): the
  verdict is `ready #<pr>: …; release PR, the owner's go merges`, `merge.auto_paths` does not release it;
  (b) a guard loosening (QL-6, RED cause `owner`, shown as ready for go, MG-15); (c) `merge.policy: go` (MG-12).
- Source: owner decision Q-26. Test: `internal/sched/merge_release_test.go`, `internal/sched/merge_policy_test.go`,
  `internal/gate/guard_test.go`. Mark: CHANGES.

**MG-14**
- Given: a ci hold names fix task A, and the PR of task B is green and its merge is held by that hold.
- When: the hold is re-pointed to B (`fanin hold fix`), or lifted.
- Then: the held merge of B starts again at once with a re-gate; B is no longer held by its own hold and merges, or
  lands in ready for go when it needs a go. Nothing waits for the hold's re-read timer.
- Source: incident 2026-12-04 (fanin-386, PR #223, stuck 10 hours). Test: `internal/sched/gate_go_test.go`.
  Mark: NEW.

**MG-19**
- Given: a ci hold names fix task A, and the PR of task B (fix lane, not A) or of task C (not fix lane) is green.
- Then: B's merge passes the ci hold with a `merge_admitted` event (`merge admitted past ci hold <id>: fix lane`);
  C stays held. A `merge` or `stop` hold still holds B. The ci hold stays until its own recheck lifts it.
- Source: incident 2026-12-13 (the coverage-timeout fix held by the hold whose fix PR timed out). Test:
  `internal/sched/merge_fixlane_test.go`. Mark: NEW.

**MG-15**
- Given: a green PR whose merge needs the owner's go: a guard loosening (QL-6), a release PR or `merge.policy: go`.
- Then: the task stays in `gating` with a green gate verdict that is ready (`ready #<pr>: …`), so it shows under
  "ready for go"; fanind raises exactly one `gated` owner question naming the PR and the finding. It is closed by
  the go or the merge. A loosening is never a silent `ready=false` and never `needs_owner`.
- The gate reads a guarded diff through the reader the scheduler wraps for its first PR read, so a forge that
  offers diffs is not reported as unreadable.
- Source: incident 2026-12-04 (fanin-386, PR #223). Test: `internal/sched/gate_go_test.go`. Mark: NEW.

**MG-16**
- Given: a `gating` task whose newest gate verdict is green but not ready, with no merge, held merge, pre-go
  check, armed timer, worker turn or open owner question.
- Then: after `loop_stall_after` this stuck state is logged as an error and raised as one `gated` owner question
  naming the PR; it is asked again only after that question closed. A task inside the limit asks nothing.
- A verdict for an older head is stale: a gate wait, verify or review in progress on a newer head is not stuck, so
  the alarm and the question stay away until that head's gate ends.
- Before asking, the gate of the PR is read again: only a green read of the verdict's head asks, and the question
  carries that head. A head that moved to a new commit since the green read (its checks pending), a read that is not
  green or an unreadable gate asks nothing and gates the current head again.
- Source: incident 2026-12-04 (fanin-386, PR #223); fanin-905 (a stale question for a head whose checks were all
  pending). Test: `internal/sched/gate_go_test.go`. Mark: NEW.

**MG-17**
- Given: a ci hold on a red base head that no code fix can clear (a check that reads only the head commit, e.g. a
  trailer check, fails for a squash commit already on main) and its fix task reports `nothing` while the base is
  still red (a green base ends the fix task `done` instead, MG-35).
- Then: the fix task is `needs_owner` with a `stuck` question whose options are `lift ci hold` (recommended; the next
  merge clears main), `requeue fix` (takes the owner's hint as text and queues the fix task again with it) and `keep
  ci hold`. fanin never answers it on its own. `requeue fix` without a hint is refused. A `needs_owner` fix task
  whose run reported anything but `nothing` keeps the generic options.
- After the hold is lifted, by this answer or by `fanin hold lift`, no ci hold and no fix task opens for the same
  red head SHA; the next merges go through. A new red head opens a new hold (MG-8).
- Source: incident 2026-12-04. Test: `internal/owner/stuck_test.go`, `internal/sched/ci_stop_test.go`,
  `internal/sched/ci_adopt_test.go`. Mark: NEW.

**MG-18**
- Given: a ci hold on a red base head that no code fix can clear (MG-17), only fanind running.
- Then:
  - The fix task's prompt tells it that a red it cannot fix in code is no `nothing`: it lands a legitimate commit of
    its own as its PR (e.g. a dated docs note recording the missing decision, with the trailers the check wants),
    and fanind merges that fix PR under the hold on a green gate.
  - Once the fix task has reported `nothing`, a PR that is green on every gate (CI, review) merges under the hold as
    the healing merge, while the base is still on the red head the hold opened for. The hold stays until the base
    reads green on the timer or before a merge (MG-8), so no owner or orchestrator step clears it.
  - A red that the healing merge did not heal (the base moved to another red head) keeps the hold and holds the
    next merge; a fix task that has not reported `nothing` heals nothing.
- Source: incident 2026-12-02 (framehive main red on a HEAD-only trailer check, 7 hours). Test:
  `internal/sched/ci_heal_test.go`. Mark: NEW.

**MG-19**
- Given: a PR task whose PR is a draft (forge `isDraft` on GitHub, `draft` on Gitea), e.g. a mockup awaiting the
  owner's approval, and a gate that is green otherwise.
- Then: nothing merges and no merge is attempted. The task stays in `gating` with a ready green verdict (`…; the PR is
  a draft; mark it ready on the forge, then fanin go`) and fanind raises exactly one `gated` owner question naming
  the PR; it is never a failed merge and never `needs_owner`. After the PR is marked ready, `fanin go` merges it. A
  go while the PR still reads as a draft re-gates, merges nothing and waits again with the same single question.
- Source: owner addition 2026-12-05 (fanin-424). Test: `internal/sched/draft_pr_test.go`,
  `internal/forge/github/read_test.go`, `internal/forge/gitea/read_test.go`. Mark: NEW.

**MG-20**
- Given: a green gate verdict and a merge that follows it: on its own, on the owner's go, after a re-gate or after a
  restart.
- Then:
  - Every green verdict records its head (`task_loop.ready_head`). The merge is bound to the go's head if there is
    one, else to the head a re-gate under the lock read green, else to that ready head; it never merges whatever
    head the PR has at that moment.
  - A push between the verdict and the merge makes the forge refuse it (`ErrHeadMoved`); nothing merges and the
    task gates the new head, then merges that one.
  - With no head known (no ready head, e.g. loop state of an older version), nothing merges: the merge re-gates
    under the lock and is logged; only a head the re-gate reads green merges.
  - A restart between the verdict and the merge binds the persisted ready head.
  - A Gitea PR without CI (NOCI, GT-8) records the head its gate read, and the go is for that head: it re-gates and
    merges that head only while the read still finds no checks; another head without checks merges nothing; checks that started meanwhile give a new gate turn, an unreadable head
    asks the owner.
  - `Merger.Merge` with an empty head is `forge.ErrNoHead` in every adapter and calls no forge.
- Source: arch review E05. Test: `internal/sched/merge_queue_test.go`, `internal/sched/merge_bind_test.go`, `cmd/fanind/merge_test.go`,
  `internal/forge/github/write_test.go`, `internal/forge/gitea/write_test.go`, `internal/sched/shape_pr_test.go`.
  Mark: NEW.

**MG-21**
- Given: a post-merge hook run after a merge.
- Then: the hook's environment carries `FANIN_PROJECT`, `FANIN_PR`, `FANIN_MERGE_SHA` (the merged PR head),
  `FANIN_TASK_ID` (the merged task), `FANIN_HOOK_RUN_ID` (`<task id>-<merge sha short>`, the same for every attempt of that merge) and
  `FANIN_HOOK_ATTEMPT` (`1`, or `2` on the retry after a restart, RP-26). A hook must be safe to run twice for the
  same `FANIN_HOOK_RUN_ID`; a project whose hook is not opts out with `hook.retry: false`. A retry reuses the running
  hold of the cut attempt.
- Source: arch review E43. Test: `internal/hook/hook_test.go`, `internal/sched/merge_serial_test.go`,
  `internal/sched/restart_results_test.go`. Mark: NEW.

**MG-22**
- Given: a merge or a pre-go check whose activity lease expired (WD-9), with `merge.retry_attempts` (default 3).
- Then:
  - The step starts again after a backoff of 1, 2 and 4 min; each retry is a `merge_retried` event with
    `attempt` and `reason` (`merge_lease`, `pre_go_lease`) and counts in `fanin_merge_retries_total{reason}`.
  - A merge retry reads the PR first: merged records the merge once (no second forge merge, no question); open
    merges it; unreadable goes to the owner as `ERROR #<n>: merge state unreadable ...`, never a verdict.
  - A pre-go retry runs the check again; the standing go merges on its ready verdict.
  - Only the expiry after the last retry asks the owner, once, as WD-9 does.
- Source: arch review E04. Test: `internal/sched/merge_queue_test.go`, `internal/sched/merge_retry_test.go`. Mark: NEW.

**MG-23**
- Given: a green PR whose merge the forge refuses because it no longer merges cleanly into its base (`gh pr merge`:
  "the merge commit cannot be cleanly created"), with `merge.conflict_runs` (default 2).
- Then:
  - The forge client answers `forge.ErrNotMergeable`, never the `gh auth status` hint; an auth failure stays
    `forge.ErrAuth` with the hint.
  - Below the limit the task gets a fresh run without an owner question: a `task_resumed` event names the
    conflict; the run merges the base into the branch, runs the CI mirror and pushes, and the gate starts again on
    the new head.
  - After `merge.conflict_runs` such runs (or with 0) the task goes to needs_owner and the question recommends
    `resume`, not `retry gate`.
  - An auth failure goes to needs_owner with the auth hint at once.
- Source: owner report (fanin-620, PR #368). Test: `internal/sched/merge_conflict_test.go`,
  `internal/forge/github/write_test.go`. Mark: NEW.

**MG-24**
- Given: a project with base CI and no active ci hold whose base head goes red on its own, with no fanind merge.
- Then:
  - Within `BaseWatchEvery` (5 min) the base watch timer reads the base head and opens the project's ci hold through
    `openCIHold`, the call the merge path makes: on an existing `fix red CI on …` task or the one new fix task
    (fanin-609); the watch queues no task of its own.
  - The next tick sees the active hold and opens no second one; the existing lift path lifts it and nudges the live
    workers to merge `origin/<base>`.
  - A tick while the project's base read is still in flight re-arms the timer and starts no second read.
- Source: owner task fanin-644 (duty 5). Test: `internal/sched/base_watch_test.go`. Mark: NEW.

**MG-25**
- Given: a base watch tick on a base head that is green, unsettled, red only on `merge.head_only_checks`, or red on
  the SHA of a ci hold that was lifted.
- Then: no hold opens and no task is queued; a lifted head logs `CIHoldSkippedLog`.
- Source: owner task fanin-644. Test: `internal/sched/base_watch_test.go`. Mark: NEW.

**MG-26**
- Given: a base watch tick whose base read fails.
- Then: it is logged and the owner gets one note per project until a read succeeds; a later failure notes again.
  It never opens a hold.
- Source: owner task fanin-644. Test: `internal/sched/base_watch_test.go`. Mark: NEW.

**MG-27**
- Given: a green gate whose merge GitHub refuses with `refusing to allow an OAuth App to create or update workflow …
  without workflow scope`.
- Then: the forge wraps it as `ErrTokenScope` (never `ErrAuth`, never retried). The task goes to needs_owner with
  `merge refused, token scope missing:` and the advice to merge it yourself then mark done, or refresh the token and
  retry the gate. The stuck question recommends `mark done`, never `cancel`; no fresh run starts.
- Source: owner task fanin-715. Test: `internal/sched/token_scope_test.go`, `internal/forge/github/scopes_test.go`.
  Mark: NEW.

**MG-28**
- Given: a PR that changes a path under `.github/workflows/` and a token whose reported scopes lack `workflow`.
- Then: at the task's first gate read the owner gets one note naming the files, the missing scope and the fix. A token
  with the scope, one that reports none, or a PR outside the workflows gets no note.
- Source: owner task fanin-715. Test: `internal/sched/token_scope_test.go`. Mark: NEW.

**MG-29**
- Given: a green PR with the go whose head lacks commits of the current base (forge compare `head...base` ahead by
  more than 0).
- Then: fanin never merges that head. It updates the branch on the forge (GitHub `merges`, whose answer must
  name the head as first parent, `update-branch` bound to the head for a fork, Gitea `pulls/{n}/update`) and gates the new head again: CI and a review newer than it; the go is judged on the green
  new head (MG-43). A compare that
  cannot be read merges nothing and asks the owner; a head that contains the base merges without an update.
- Source: owner task fanin-728 (two PRs each green on their own head both added migration 0061). Test:
  `internal/sched/stale_head_test.go`, `internal/forge/github/basesync_test.go`,
  `internal/forge/gitea/basesync_test.go`. Mark: NEW.

**MG-30**
- Given: a PR that adds a file numbered in a `clash_series` series (default `adr/NNNN-` and `migrations/NNNN_`) whose
  number a file the base added since the branch point already has.
- Then: the gate is RED with cause `series` before CI ends, reason `<path> takes number N of series S, which <base>
  already has as <path>; renumber <path> after merging <base>`, and the worker gets a fix nudge. An unreadable compare
  is an error, never a verdict; distinct numbers keep the verdict.
- Source: owner task fanin-728. Test: `internal/gate/series_test.go`. Mark: NEW.

**MG-31**
- Given: a project whose release PR `#<n>` waits for its CI while other PRs keep merging and regenerating it.
- When: the owner runs `fanin hold add release --project <p> --pr <n> [--reason TEXT]`, or gives the go on a release
  PR (MG-13) of a project with `merge.release_freeze: auto` (default `off`).
- Then:
  - A `release` hold opens that names `#<n>`. Every merge of the project but PR `#<n>`'s is held
    (`merge_held … (release hold <id>: …)`); PR `#<n>` itself merges as usual. Workers keep running and no task is
    parked or started again; the held tasks wait in `gating`. A PR number below 1, or a second release hold on the
    same PR, is refused.
  - `fanin status`, `fanin overview` and the snapshot show the hold with `(waits for #<n>)` (`pr` on the wire).
  - It lifts itself once `#<n>` is merged (by fanind, at once, or by anyone, on the next read) or closed unmerged:
    fanind reads the PR every `ReleaseHoldRecheck` (2 min); the lift names `release PR merged #<n>` or `release PR
    closed unmerged #<n>`. An unreadable PR is logged and keeps the hold. `fanin hold lift <id>` lifts it by hand.
  - On the lift every held merge starts again at once with a re-gate (MG-14).
- Source: owner task fanin-640 (the orchestrator froze a busy project with `fanin pause` and a ci hold on an
  unrelated task). Test: `internal/sched/release_hold_test.go`, `internal/store/hold_test.go`,
  `internal/model/hold_test.go`, `internal/owner/commands_test.go`, `internal/api/owner_routes_test.go`,
  `cmd/fanin/cmd_owner_test.go`, `cmd/fanin/cmd_status_test.go`, `cmd/fanin/cmd_overview_test.go`,
  `internal/config/config_test.go`. Mark: NEW.

**MG-32**
- Given: a merge attempt that ends after its context was cancelled, after its lease ended, or after its task ended.
- Then: the end is dropped. The retry attempts of the task are kept (no `retryDone`) and no state changes; a live
  lease is ended only when the context is live. Each branch is driven directly, so the statement stays covered
  whatever the timing of a harness shutdown (`make coverage-stable`).
- Source: owner task fanin-940 (PR #614 went red on a block only a racing merge end reached). Test:
  `internal/sched/merge_ended_test.go`. Mark: NEW.

**MG-33**
- Given: an owner's go (or mockup approval) for head H, and a squash-merge the forge refuses because the head moved
  (`gh` 422 "Expected head sha didn't match current head ref", "Head branch was modified", Gitea's equivalent).
- Then: the refusal is never an owner question. fanind gates the new head and merges it once it is green and
  reviewed. The go stands only when the new head holds nothing but fanind's own pure base merges on top of H
  (MG-43); a base merge by anyone else, any other new commit, or a history that cannot be read ends the go and asks again. An open, mergeable PR's stuck
  question never recommends cancel. A move counts as fanind's own sync only by merge commits of the base only: a
  merged branch that is not the base, or an unreadable count or worktree, is not one (tests
  `MG-33_a_merge_of_a_branch_that_is_not_the_base_drops_the_go`, `MG-33_an_unreadable_count_is_an_error`,
  `MG-33_an_unreadable_worktree_carries_no_go`).
- Source: owner task fanin-900. Test: `internal/forge/github/write_test.go`, `internal/sched/carry_go_test.go`,
  `internal/sched/branchwork_test.go`, `internal/owner/stuck_test.go`. Mark: CHANGES (MG-43).

**MG-34**
- Given: an open `gated` question, asked for the PR head it names.
- Then: its `Go` answer gives the owner's go for that head (`owner_go` with attr `head`); the merge merges only that
  head. A `Go` while the task's gated head or newest verdict head is another one is refused (`ErrHeadMoved`), records
  nothing and leaves the question open; a stored go whose head the scheduler already moved past starts no merge.
  `Leave it` stays an acknowledgement. A go answered while fanind is down keeps its head after the start.
  A re-read of the gate that is pending keeps the go (MG-39).
- Source: fanin-905. Test: `internal/sched/merge_queue_test.go`, `internal/owner/gated_go_test.go`, `internal/sched/gate_go_test.go`. Mark: NEW.

**MG-35**
- Given: a ci hold on red base head R with its fix task, and the base turns green without the fix (another task's
  merge fixed it).
- Then:
  - The ci hold timer or the next held merge reads the base: green on the base head lifts the hold by itself
    (`hold_lifted` `ci hold <id> lifted: <base> green at <sha>`, log line `sched: ci hold lifted`). A green read is
    of a head newer than R unless the head is not R and every check on it ended before the hold opened: that is an
    older head (a stale read), the hold stays and `sched: ci hold stays, the green base head is older than its red
    head` is logged. A check without a time proves nothing. A green re-run on R itself still lifts the hold (MG-8).
  - The lift tells the fix task: a live fix run gets `nudge-ci-green` (merge the base; keep a change of value, else
    close its PR and report `nothing`); a fix task waiting on the owner after it reported `nothing` ends `done` with
    `ci fix not needed, the red base is green again: <text>` and its stuck and parked questions close. A queued fix
    task is cancelled as before (MG-8).
  - A fix task that reports `nothing` while its hold stands reads the base first: a green newer head lifts the hold
    and ends the task `done` with the same detail, no `needs_owner`, no question. Still red, unsettled, an older
    head or an unreadable base keeps the hold and asks the owner once, as in MG-17 (unreadable names the error).
  - A fix task with an open PR is never dropped silently: the `hold_lifted` cause and its done detail end with
    `; fix task <id> keeps PR #<n> open`.
- Source: incident 2026-12-16/17 (honeycomb: main CI red, fixed by another task's merge; the fix task reported
  nothing and the owner had to answer two questions by hand). Test: `internal/sched/ci_green_test.go`,
  `internal/sched/merge_ci_test.go`. Mark: NEW.

**MG-36**
- Given: a merge the forge refuses because the PR head moved after the gate (MG-33), repeatedly.
- Then: each refusal drops the old verdict and runs the whole gate again on the new head; no merge is ever bound to
  a head other than the gated one. The `merge.moved_rounds`-th (default 3) consecutive refusal merges nothing and asks
  the owner (needs_owner); a merge, a conflict or an owner question resets the count.
- Source: owner task fanin-1070. Test: `internal/sched/moved_rounds_test.go`. Mark: NEW.

**MG-37**
- Given: the PR head moves only because fanind updated the branch with the base (the stale-head backstop of MG-29,
  or a refused merge whose new head differs from the gated one by merge commits of the base only; test
  `MG-33_only_merge_commits_past_the_approved_head_count_as_a_base_merge`).
- Then: the new head is gated again and the move does not count toward `merge.moved_rounds`; a head with a worker
  commit counts as in MG-36. Three own syncs ask no owner; two own syncs and a worker push count 1; three worker
  pushes ask the owner.
- The forge may apply an accepted update late: while the PR still answers the old head within `SyncGrace` (2 min),
  fanind reads the head again, sends no second update and counts nothing, so five such rounds ask no owner and send
  one update per head. Once the head changed, a worker commit on top of the sync counts. A second update the forge
  refuses as a moved head because the first one landed is not counted. A head unchanged after the grace is an update
  without effect: it counts, and the owner is asked at the limit. An unreadable comparison counts nothing yet and is
  made again.
- fanind always syncs a stale head: it does not skip the sync when the forge would merge
  without it, because MG-29 gates what lands on the current base.
- Source: owner task fanin-1080 (PR #783 parked after three own syncs), owner task fanin-1194 (a late
  update counted as a foreign push). Test: `internal/sched/moved_rounds_test.go`, `internal/sched/own_sync_test.go`.
  Mark: CHANGES (new).

**MG-38**
- Given: a project on GitHub whose bot PRs (opened by a GitHub App, such as Dependabot or Renovate) have the forge's
  auto-merge on.
- When: a `ci` or `release` hold opens, by itself or by hand.
- Then:
  - fanind switches auto-merge off on each open bot PR into the base branch and stores its setting (method, subject,
    body) first. A PR switched off does not merge by auto-merge while the hold stands. fanind looks again every
    `BotHoldRecheck` (2 min), so a bot PR opened or switched on during the hold is held from the next pass on; until
    then it can merge. A bot that merges by its own API call is not stopped.
  - The PR the hold waits for is spared: the release PR of a release hold, the fix task's PR of a ci hold. PRs of
    people, PRs into another branch and the other hold kinds are left alone.
  - Once no such hold stands, on every lift path and after a restart, each PR gets exactly its stored setting back; a
    lift while a pass runs is followed by another pass. A PR that is no longer open, or whose auto-merge is on again,
    gets no call.
  - A refused read or switch changes nothing for good: the setting stays stored, the next pass tries again, and the
    owner gets one note per project until a pass succeeds (none for a network failure or a rate limit).
  - On Gitea nothing is switched: its API does not show the setting to restore.
- Source: owner task fanin-1126 (four bot merges during one ci hold, one broke the verify skill). Test:
  `internal/sched/bot_hold_test.go`, `internal/store/bot_hold_test.go`, `internal/forge/github/automerge_test.go`,
  `cmd/fanind/bot_hold_test.go`. Mark: NEW.

**MG-39**
- Given: an owner's go for head H of a PR whose diff needs the go, and a merge that reads the gate again under the
  lock and finds it pending (the forge has no mergeable state yet after another merge).
- Then: the next final read that is still H merges on that go; the owner is not asked again, also when fanind
  restarts between the two reads. A moved head, a draft PR or a standing go not given for H merges nothing and asks
  once.
- Source: incident 2026-12-22 (the owner was asked a second time for the same head). Test:
  `internal/sched/gate_go_again_test.go`. Mark: NEW.

**MG-40**
- Given: a gating task whose newest run reported something other than `done_pr` that a green gate answers (e.g.
  `blocked` with `verify_red_outside_diff`) while another run of the task reported the PR.
- Then: once the gate is green, or on the owner's go, that PR merges exactly once, after the gate was read again under
  the merge lock; no second `gated` question opens. A red second read merges nothing and sends the worker back (MG-2).
- A PR that fanind opened for a pushed branch (GT-1) is in the task only, not in a run's result: it merges in the same
  way, also after its checks were pending or fanind restarted.
- That second read merges a Gitea head without any check only when the owner's go was given for that very head (GT-8).
  Without such a go, also after a wait for the lock, it is pending: the gate reads on and ends NOCI, ready for the go.
- A merge that started on its own is no go: a PR that needs one after such a pending read waits for it.
- A gating task with no PR at all merges nothing: one warning names the task and the newest result's kind, and the
  step fails with `ErrNoMergePR`.
- Source: owner task fanin-1234 (a green PR never merged, and the go changed nothing). Test:
  `internal/sched/merge_serial_test.go`, `internal/sched/open_pushed_test.go`. Mark: NEW.

**MG-41**
- Given: a gating PR task whose newest run reported `blocked` with `needs_decision`, `needs_secret`, `env_broken` or no
  reason, e.g. after a head move put the task into the gate.
- Then: the PR never merges on a green gate: the task goes to `needs_owner` with the worker's text and one question, at
  once, or with the green verdict when a gate read, review, check or merge was in flight. A held merge that starts
  again and a go given meanwhile ask the same and merge nothing. A block reported while a merge is in flight, before
  its forge call (e.g. it waits for the lock, reads the gate again or ends held), stops that merge and asks once.
- The block outlives a handover: a newer run without a result does not end it, so a green head of that run asks too. It
  ends when a newer run reports a result, when a late `done_pr` of the blocked run is adopted (SC-20, SC-40), or when
  the owner answers the question about it with a resume or `retry gate`. Only the move right after that question counts:
  once fanind moved the task on, a resume or retry answers another question and the block stands. fanind's own resume
  and its auto answer (OA-23) do not end it either.
- `retry gate` on that question gates the head the PR has, unchanged or not, whether the newest run reported the block,
  reported nothing or still works. A failed head read is repeated as in GH-28, one a stop cut off is taken on the start.
- Source: second guard check of PR #868. Test: `internal/sched/merge_guard_test.go`. Mark: NEW.

**MG-42**
- Given: a gating task whose own PR (`tasks.pr`) is not the one a `done_pr` of its runs names, e.g. an earlier run
  reported another PR whose gate never started.
- Then: only the task's own PR is gated and merged, also on a gate timer. Without a `tasks.pr` an older run's `done_pr`
  merges nothing.
- Source: second guard check of PR #868. Test: `internal/sched/merge_guard_test.go`,
  `internal/sched/open_pushed_test.go`. Mark: NEW.

**MG-43**
- Given: a green PR that needs the owner's go, and a base that moves before the question or between the go and the merge.
- Then, before the question: a head behind the base is updated first, and the one question names the resulting green head.
  A base that moves again during that catch-up, an update without effect, an unreadable compare or a refused update does
  not keep the question back; a conflict starts a conflict run instead (MG-23).
- Then, after the go: the go stays valid across fanind's own catch-ups. Each merge commit between the go's head and the
  new head is judged by itself: it is the very commit fanind made, the forge says its second parent is on the base, and a fresh `git merge-tree --write-tree`
  of its parents is clean and gives its tree. CI and the review of the new head count as always. One go, one catch-up,
  one merge, exactly one question; `go_carried` names both heads.
- A hand edit in the merge, a conflict, a second parent off the base, an unreadable git answer, a worker commit on top, a
  merge of unknown author, a restart before the judgement, a merge given up before or a PR turned draft ends the go:
  `go_ended` names the reason, nothing merges and one new question names the new head.
- The merge is judged in a repo of fanind's own: a merge driver in the worktree's config with `info/attributes`, a
  replace ref or an `ours` driver named in `.gitattributes` makes no edited merge pure. Another merge on the go's head
  than the one fanind made ends the go, even a pure one, and so does a forge that names no merge commit. A base merge
  the worker made and fanind only pushed is not fanind's.
- A go covers only the owner-path findings, guard loosenings and missing CI its question named: one that is new on the
  new head, for example because the owner-path list on the base grew, or a finding after a restart that forgot the
  question, ends the go and asks again.
- An `origin` a worker rewrote never carries a go: a clean merge of a forged base is not pure, and an `origin` that named
  another repo since fanind started gives no answer.
- A restart during the check before a question still leads to the question. A gate read started during a check voids its
  answer, and a check that fails leaves a gate wait. A head that moves while a question is open closes that question and
  asks one for the new head.
- Source: owner task fanin-1612 (skipper-cd-63 and fanin-1571 each asked twice for an unchanged PR). Test:
  `internal/sched/go_carry_test.go`, `internal/sched/pure_merge_test.go`,
  `internal/sched/realgit/pure_merge_integration_test.go`, `internal/sched/branchwork_test.go`,
  `internal/hygiene/hygiene_test.go`, `cmd/fanind/basesync_test.go`. Mark: NEW.

**MG-44**
- Given: several green PRs of one project that may merge, all behind the base.
- Then: each gets a position when it is first green. Only the first is updated with the base; the others get no branch
  update and keep their head and green result until their turn, so each PR catches up once.
- The positions and the turn are stored: after a daemon restart the same PR has the turn and the order is the same. An
  unreadable line starts no merge.
- Source: owner task fanin-997 (gate visibility series, approved 2026-12-14; 2,210 runner minutes in 12 hours went into
  catch-ups of PRs that were ready). Test: `internal/sched/merge_queue_test.go`, `internal/store/merge_turn_test.go`.
  Mark: NEW.

**MG-45**
- Given: the first PR in line was updated with the base and its CI runs.
- Then: it keeps the turn until it merged. A PR behind it that is up to date and green does not overtake it. A head that
  lacks the current base is never merged (MG-29). A go carried to the new head (MG-43) keeps the turn.
- Source: owner task fanin-997. Test: `internal/sched/merge_queue_test.go`, `internal/store/merge_turn_test.go`.
  Mark: NEW.

**MG-46**
- Given: the PR with the turn cannot use it.
- Then:
  - A red catch-up, a conflict with the base or a closed PR takes it out of the line and the next PR gets the turn. Once
    green again it enters at the end.
  - A hold that stops it but not a waiting PR passes the turn on at once, past every PR it stops; each keeps its position. A hold that stops every
    PR keeps the turn, and the lift starts the held merges in line order.
  - A PR whose go ended on the new head and that waits for the owner again, or that nothing moves any more, passes the turn on and keeps its position.
  - A lease, hold or line that cannot be read, or a failed write, keeps the turn. A merge that took the turn but failed to begin
    starts again on the next loop step, without a restart or a lifted hold, also when no other PR waits.
- Source: owner task fanin-997. Test: `internal/sched/merge_queue_test.go`, `internal/store/merge_turn_test.go`.
  Mark: NEW.

**MG-47**
- Given: the PR with the turn has not merged after `MergeTurnLimit` (1 h) and another PR waits.
- Then: the turn passes on and the PR goes to the end of the line; it merges after the others once it is green. A PR alone
  in line keeps its turn.
- Source: owner task fanin-997. Test: `internal/sched/merge_queue_test.go`, `internal/store/merge_turn_test.go`.
  Mark: NEW.

**MG-48**
- Given: a stored merge line.
- Then: the `turn` of the `gate` object follows it: `next` for the PR with the turn, also while its catch-up CI runs,
  `queued` with `position` and `ahead` for the waiting ones by position, `none` for a parked one, also when it is green. An unreadable line
  fails the snapshot.
- Source: owner task fanin-997. Test: `internal/api/gate_view_test.go`. Mark: NEW.

**MG-49**
- Given: fanind updates the branch of a green PR.
- Then: `fanin_green_discarded_total{project}` rises by one only when that PR had been caught up before in the same place
  in line, so an earlier CI result is thrown away. The first catch-up and a repeated request for the same head count
  nothing; with the ordered turn the value stays 0. A record the store refuses is logged and the merge goes on.
- Source: owner task fanin-997. Test: `internal/sched/merge_queue_test.go`, `internal/sched/stale_head_test.go`,
  `internal/store/merge_turn_test.go`, `internal/metrics/metrics_test.go`. Mark: NEW.

**MG-50**
- Given: a green PR that may merge, on its own or on the owner's go, and waits, in line or on a hold. Its line entry stores the
  approved head and config and whether a go was given for that head. Meanwhile its head changes (a push outside
  `merge.auto_paths`, or any push to an analysis PR) or a reload or restart brings another project config.
- Then: nothing that happens during the wait changes the entry, a leftover gate timer that reads the new head green neither.
  When the merge starts, the head is compared before its CI counts: with CI pending, red or green, nothing merges and the go
  ends. The PR goes through one normal gate turn with the present config, keeps its place, and waits for the owner's go when
  the head or the config now needs one. This holds for a turn that passed on, the turn limit, a restart and a lifted hold.
  An unknown head or config counts as changed.
- The head of an open go question is no ready head: only the go makes it one, also after a restart.
- A go given before any verdict merges only the head the gate had read by then. A PR whose head and config are unchanged
  merges straight away, an analysis PR on its go too.
- Source: guard checks of PR #968. Test: `internal/sched/merge_decided_test.go`, `internal/sched/go_review_test.go`, `internal/sched/merge_queue_test.go`,
  `internal/store/merge_turn_test.go`. Mark: NEW.

**MG-51**
- Given: a green PR that waits for the owner's go with its `gated` question open for head H. The question offers
  `Go`, `Leave it` and `Send it back` (`model.GatedSendBack`, a free-text option).
- Then: `Send it back` with a text closes the question and appends `owner_sent_back` (attr `head` H, the trimmed
  text as detail); it is no go and appends no `owner_go`. Without a text, or with a blank one, it is refused
  (`ErrInvalidAnswer`, naming the option that takes text) and records nothing; a head that moved
  (`ErrHeadMoved`), a task no longer in `gating` or not of shape `pr`, a go given for that head since the question was
  asked (`ErrNotReady`) or a note for the next run (`ErrNoNextRun`) is refused too. fanind ends a go for H, sends the worker back to work with the review nudge naming H and the
  owner's text (`OwnerFindingLead`), counting no review nudge, and hands a cold or gone worker over to a fresh run with
  it. Nothing merges; the worker's new head is gated in the normal way, with a fresh review, and asks again. The
  same answer works through the API (`answer` 3 with `text`), `fanin answer <task> 3 --text TEXT`, the owner MCP's
  `fanin_answer` and the web UI, where the option opens a text field and sends nothing without a text, by mouse and
  by touch, with no sideways scroll at 360, 390 and 1194 px. The opened field, its note, focus and caret survive a
  changed snapshot in the drawer, on the task page and in review; the note survives a reload, keeps its option picked on
  touch, and goes with its question.
- Source: owner task fanin-1660. Test: `internal/owner/gated_back_test.go`, `internal/sched/gated_back_test.go`,
  `cmd/fanin/cmd_answer_back_test.go`, `internal/ownermcp/ownermcp_test.go`, `scripts/render/sendback.test.js`.
  Mark: NEW.

**MG-52**
- Given: the owner sent head H back (MG-51).
- Then: H never merges, nor does any older head the owner sent back. `fanin go` or a `Go` answer is refused
  (`ErrNotReady`) while the task's gated head, else its newest verdict head, is a sent-back head or unknown, and the
  approval of a go confirmation asked before the send back is refused whatever head waits by then; a go for the
  worker's new head is taken. A merge of H that waited in line (a hold, the merge turn, the base CI) is dropped right
  before the forge call (`sentBackStop`), and a send back once that call is recorded (`merge_called`) is refused until
  the call failed (`merge_call_failed`), when the same question takes it again. A gate
  turn asks for no go while the finding is undelivered: it sends the worker back with the owner's text on any head (as
  after a restart, a slot wait or a head that moved meanwhile), also when the head turned red meanwhile (CI, review or a
  base conflict, whose line follows `SentBackRedLead`), while a PR closed or merged meanwhile takes its own path and
  nudges no worker (merged elsewhere ends merged, MG-8). A nudge whose record failed is delivered again; the delivery is
  recorded (`sent_back_delivered`) only once the nudge is sent or the fresh run that carries it is created: a nudge a
  quota backoff or a down host holds, or a cold handover a down host holds, records nothing, and after a restart the
  finding still reaches the worker (or a fresh run) at the reset or once the host is up. Once delivered, a green sent-back head means the worker reported it again without a
  push and the task goes to the owner (`needs_owner`, `SentBackUnmovedDetail`), a red one takes the normal red path.
- Source: owner task fanin-1660. Test: `internal/owner/gated_back_test.go`, `internal/sched/gated_back_test.go`.
  Mark: NEW.

**MG-53**
- Given: a merge runs on its own goroutine while the loop works on.
- Then: the merge's send-back check and its `merge_called` record (`sentBackStop`) and its `merge_call_failed` record
  write through `Store.Transition`, never the loop-only `transition`. A loop-state write from a goroutine `goCounted`
  started is refused with `ErrOffLoop` and runs nothing, so no merge reads or overwrites the loop's maps.
- Source: guard checks of PR #1069. Test: `internal/sched/gated_back_test.go`. Mark: NEW.

**MG-56**
- Given: a task with a place in the merge line whose gate is carried (GH-105). fanind merges the base into its branch itself,
  and the new PR head is read only after that catch-up ended.
- Then: the new head gets the hygiene check (PH-10, PH-19) and `fanin/scope`, the task stays `gating` and is gated again on
  it; its entry, position and turn stay. The same holds for several own merges in a row, also when the hygiene of one
  pushes the next, after a restart between the catch-up and the head read, and when the repair that pushed the merge
  failed afterwards. Files the scope implies are recorded as in SC-24. During a drain the head waits for a later read.
- An update of the branch that finds the base already there made no merge: it is a moved head and records nothing.
- A head that holds anything else leaves the gate and loses the place as in GH-105: a push instead of or on top of the own
  merge, before or after that merge was gated, a pure base merge somebody else made, and an own merge onto a head nobody
  gated. A pure base merge the forge did not name for fanind counts as somebody else's. An own merge that cannot be read,
  that breaks a hygiene rule or holds a duplicate file number, whose hygiene fails or finds the worktree in use, or whose
  scope is red or cannot be posted, leaves it too.
- A go is carried or ended by MG-43 alone. A base merge that a hygiene pushed before it failed keeps the place, but the go
  ends there and is asked again.
- Source: owner task fanin-1855 (a task with a go lost its place after more than three hours in line). Test:
  `internal/sched/merge_turn_keep_test.go`, `internal/forge/github/basesync_test.go`, `internal/sched/head_carry_test.go`. Mark: NEW.

**MG-57**
- Given: fanind pushes a commit to a ref of its own, so that the project's CI runs on it (ADR-0039).
- Then: only `fanin/full` and `fanin/train` are pushed, never another branch and never the project's base. The push names the
  PRs the commit is made of; for `fanin/full` this is one PR, and the commit is its head. Any other request is refused
  before a network call.
- Each named PR is read from the forge first. A PR whose head is in a fork, or whose head repository cannot be read, a PR
  that is not open, one that is at another head, and one whose own branch has the ref's name push nothing.
- The push replaces only the commit fanind expects on the ref (a lease), or creates the ref when it expects none. Another
  commit there is `ErrPushRejected` and stays. It goes to the project's repository on
  github.com only, over https or ssh: another host, a local path and any other scheme push nothing, also with the same
  owner/name. So does a URL whose text names github.com while git connects elsewhere (`%2F` or a bracket before the `@`).
  A project whose `origin` named another
  repo since fanind started pushes nothing.
- Source: owner task fanin-1860. Test: `internal/sched/own_repo_test.go`, `internal/sched/realgit/own_ref_integration_test.go`,
  `internal/forge/pushed_ref_test.go`, `internal/forge/github/read_test.go`,
  `cmd/fanind/pushed_refs_test.go`. Mark: NEW.

**MG-58**
- Given: a base head and a PR head.
- Then: the tree their squash merge will give is `git merge-tree --write-tree <base head> <head>` in fanind's own bare repo.
  A conflict is `ErrMergeConflicts`; a failed or unreadable git answer is another error. Neither gives a tree.
- Source: owner task fanin-1860. Test: `internal/sched/own_repo_test.go`,
  `internal/sched/realgit/own_ref_integration_test.go`. Mark: NEW.

**MG-59**
- Given: a commit with checks of more than one run, such as the PR's own run and the run of `fanin/full`.
- Then: every check of that commit is read with its name, state and the ref its run was for, over all pages. The newest run of a
  check wins only among the runs of one ref, so a skipped job on `fanin/full` never hides a red one of the PR's run. A
  commit status, and a run whose branch the forge does not name, has no ref. An answer for another commit, a list that ends
  early or one past the page limit is unreadable. The tree of a commit is read from the forge the same way.
- A forge without this, such as Gitea, answers `ErrNoPushedRefs` to the push, the checks and the tree, before any call to it.
- Source: owner task fanin-1860. Test: `internal/forge/pushed_ref_test.go`, `internal/forge/github/ref_checks_test.go`,
  `cmd/fanind/pushed_refs_test.go`. Mark: NEW.
