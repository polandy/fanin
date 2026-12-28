# Scheduler: merge queue

The serial merge, the CI hold, the gated question and its go, and the release hold (component `MergeQueue`). Index and shared context: [sched](sched.md).

## Merge (MG-1 to MG-6, MG-8, MG-11, MG-20, MG-22, MG-40 to MG-42, RP-27, LN-6)

The owner's go (`owner_go`) on a gating task merges its PR, when `Deps.Merger` is
set. `Deps.Merger` needs `Deps.Hook` and `Deps.StateDir`, else `New` returns `ErrMergeDeps`. One merge per project
runs at a time ([ADR-0015](../adr/0015-serial-merge-under-a-project-lock.md)), in the order of the
[merge line](#merge-line-mg-44-to-mg-50):

- The merged PR is the task's own (`tasks.pr`, `mergePR`): each gate start stores the PR it reads there, so it is the
  PR of the green verdict. It counts once a run reported a `done_pr` or `pushed` its branch (GT-1), or while the newest
  run has no result, also when a later run reported something else. A `done_pr` that names another PR never replaces
  it, neither for the merge nor for the gate timer, a restart, a recheck or a repair (MG-42). Without a `tasks.pr`
  only the newest run's own `done_pr` counts, never an older one. When the newest result is not a `done_pr` of that
  PR, the gate is read again under the lock before the merge (MG-40). A gating task without such a PR merges nothing:
  `sched: gating task has no PR to merge` is logged with the kind of the newest result, and the step fails with
  `ErrNoMergePR`.
- A standing block never merges (MG-41, `openBlock`): the newest run with a result reported `blocked` for any reason
  but `verify_red_outside_diff`, the only one a green gate disproves; a block without a reason stands too. It outlives a
  handover and ends only as listed under "How a standing block ends". The task goes to
  `needs_owner` with `blocked <agent>: <text>`, as in BR-3, and its gate ends. The owner is asked as soon as the
  report arrives; while a gate read, review or check is in flight, the green verdict asks instead. Each merge
  start of a PR task checks it again, so a held merge or a go given before the owner saw the block asks too and merges
  nothing. A merge in flight reads the runs once more right before the forge call: a block reported while it waited for
  the lock or read the gate stops it (`sched: merge stopped, the worker reported a block`), and the owner is asked when
  it ends, also when it ends held. A red gate sends the worker back as usual.
- How a standing block ends (MG-41). `standingBlock` reads the newest result, `blockAnswered` the `task_state` events
  after it; nothing else is asked, so every way is one of these:

  | Way | Ends the block |
  |---|---|
  | A newer run reports a result of any kind, or fanind hands it the late result of a run after the block (WD-10) | yes; a new `blocked` is a new block |
  | A late `done_pr` of the blocked run is adopted: by the reconcile pass (SC-20, SC-40, WD-10) or the owner's repair (WD-31) | yes, the worker's own later report |
  | The owner answers the block's question, also when it names an own red (BR-18): resume (also with text, `open pr`, `close PR`, or from the parked question of that same stop, CH-8) or `retry gate` | yes, only as the move right after the question |
  | The owner resumes or retries after any other move, so on another question | no |
  | fanind's auto answer to the block's question (`fanin answered question`, OA-23) | no |
  | fanind moves the task itself: restart, stall, fix merged, hold lifted, head move, handover, blocker accepted | no |
  | Scope, blocker, mockup and `adopt` answers, a go, a lifted hold, a green gate | no; the next green gate or merge start asks |
  | `mark done`, `cancel`, a merge on the forge by hand | the task ends; fanind merges nothing |
- The merge takes the project lock (`store.AcquireLock`, holder the task ID, lease `merge.lock_lease`) and renews it
  every half lease. A held lock is waited for up to `merge.lock_wait`; a longer wait goes to the owner as
  `ERROR #<n>: merge lock of project <p> held for over <wait> by <holder>`. An expired lease of a dead holder is
  taken over (MG-3). A lock lost to an expired lease is only logged, on renew and on release: the merge goes on.
- Under the lock it checks the holds (`store.MergeHold`). A held merge logs `merge_held` with `paused #<n>: merge
  held (<kind> hold <id>: <reason>) (worker <agent> still open)` and waits; a `hold_lifted` of the project starts
  every held merge again. The holds are checked only under the lock, so a merge that waits for the lock is not
  paused by the hold of the hook running before it.
- Under `merge.policy: go` a go bound to a head always re-gates under the lock; a green head other than the go's
  gets a new ready verdict and waits for a new go (MG-12), unless the go is carried to it (MG-43, below).
- After a wait for the lock, and on every retry of a held merge, the gate is read again (`gate.Watcher`): another
  merge may have changed the base. Another head than the approved one decides anew, whatever its CI says (MG-50). A red re-gate sends the run back to working with `re-gate #<n> <verdict>`
  and the `nudge-regate` nudge; a go bound to no head stands, so a next green report on the same head merges without a new go, while
  a go bound to a head ends on the worker's fix commit and is asked again (MG-43, below). A pending
  re-gate reads the gate again on its timers and merges once it settles green. So does a re-gate that reads
  `no_review` for a head whose review by fanin ended after the merge began (`mergeJob.reviewed`, `ReviewOutran`,
  OC-15, OC-41): nobody is nudged, and the new read needs green checks and a ready review as any other. The go is
  kept as given: one for a head covers only that head (MG-43), one bound to no head is not bound to the head read,
  because a bound go would also cover owner findings the owner was never asked about; it merges only the head in the line entry (MG-50). An unreadable re-gate, or none
  without `Deps.Gates`, goes to the owner.
- A gate timer that falls due while the task's own merge is in flight is disarmed and reads nothing (MG-11); the
  merge's end decides the task, so a MERGED read of its own PR never takes the closed-PR RED path. A merge step
  that fails logs `task_id` and `run_id`. A MERGED read of a PR whose merge fanind did not make asks the owner.
- `Deps.Merger.Merge` squash-merges the PR bound to a head (MG-6, MG-20), never to an empty one: the go's head,
  else the head of a green re-gate, else the ready head. A green head the merge rule lets merge is the ready head
  (`task_loop.ready_head`); one the owner is asked about is only the asked head (`task_loop.asked_head`) until a go makes it
  the ready head (`allowAsked`, MG-50). So a merge on its own, after a go or after a restart is bound to the head the gate
  passed. A go binds to the asked head, else the ready head. An analysis task's go merges it without a re-gate when it
  did not wait (MG-1), and covers no owner finding. With no head known (no ready head, e.g. loop state of an older version)
  the merge logs it and re-gates under the lock instead; only a head that re-gate reads green merges. A NOCI
  verdict (GT-8) records the head its gate read, so its go is for that head: it re-gates, and a Gitea re-gate that finds
  no checks reads the PR once more and merges that head while it still has no checks (a different head is a moved head).
  Without a go for a head, a re-gate that finds no checks is pending and never merges (MG-40): the gate reads on and ends
  NOCI, ready for the go. A merge that started on its own leaves no standing go, so a PR that needs the go after a
  pending re-gate waits for it (`dropUngivenGo`).
  `merged` is logged and the task moves to `post_merge` with `merged #<n>`. A head that moved (`forge.ErrHeadMoved`, before the merge or refused by the forge) merges
  nothing: the task gets a new gate turn, as for a moved re-gate, and the go is judged on the new green head (MG-43). The refusals are counted per task; a move that is only fanind's own base sync (its branch update, or a new head that differs by merge commits of the base only) gates again and is not counted (MG-37); a stale head is always synced, never skipped for a forge that would merge it as is; the `merge.moved_rounds`-th (default 3) in a row asks the owner instead (MG-36), and a merge, a conflict or an owner question resets the count.
  The forge applies an accepted branch update asynchronously, so fanind remembers per task the head it asked the
  update for and when (`MergeQueue.syncs`). While the PR still answers that head within `SyncGrace` (2 min on the
  scheduler's clock), the gate reads it again every 20 s; that turn records no verdict, sends no second update and
  counts nothing. The go for the old head stands until the new head is green and is judged then (MG-43). Once the head changed, `OnlyMerges`
  from the remembered head decides: merge commits of the base only is fanind's own sync, anything else counts; a comparison that
  cannot be read counts nothing yet and is made again on the next gate turn, but a head that is itself behind the
  base and still cannot be compared counts. A head unchanged after the grace is an update without effect: it counts
  and the update may be sent again. An update refused as `forge.ErrHeadMoved` is judged the same way. The remembered
  sync is in memory only: after a restart the update may be sent once more, and its answer is judged by comparing the
  PR's head with the gated one, where a head that has not changed counts.
  A head counts as moved by merge commits of the base only (`OnlyMerges`, MG-37) when it descends from the old one, its
  first-parent line holds no commit but merges, and it brings no other commit the base lacks: the first-parent commits
  since the old head are as many as all commits reachable from the new head but from neither the old head nor
  `origin/<base>`. A merge of any other branch brings more, so it is not the base's. A count that cannot be read is an
  error, never a yes. What a merge commit itself changes is not compared here; the new head is gated and reviewed anyway.
  Every merge fanind gives up, whether for the moved heads, a refused or failed merge, an unreadable re-gate, the last
  conflict run or a spent merge lease, asks the owner with the attr `merge_given_up` on the `task_state` event, which
  frees the task's lane (CH-77). A failed pre-go check, a wait for the go and a failed post-merge hook do not carry it.
  A PR the forge
  refuses as not mergeable (`forge.ErrNotMergeable`, no auth hint) ends its run and queues the task for a fresh run
  with a `task_resumed` event `merge conflict, new run: ...` that merges the base into the branch, runs the CI
  mirror and pushes; the gate then starts on the new head. After `merge.conflict_runs` (default 2) such runs the
  owner is asked and the stuck question recommends `resume`, not `retry gate` (MG-23). Any other failed merge goes
  to the owner.
- A store error in the merge is retried after the backoff of an expired lease (1, 2 and 4 min, at most
  `merge.retry_attempts`), each retry a `merge_retried` event with `reason=store_error` (RP-27). Before the forge
  call the whole merge runs again; after a forge merge only the record is retried and `Merge` is never called
  again. Once the attempts are spent the error stands as a failed step. A store error after the record (the CI
  hold or the hook) is not retried.
- The squash commit reads like a hand-written Conventional Commit (MG-6): the subject is the PR title plus
  ` (#<n>)`, the body is a summary of the PR description followed by one trailer paragraph: the `merge.trailers` lines, then the trailers of the PR commits and of the
  PR description's trailing trailer block, deduplicated. The summary
  (`forge.SquashSummary`) drops HTML comments, fenced blocks, headings, checklist items, attribution lines and the
  sections `Test plan`, `Testing`, `Tests`, `How to test`, `Setup`, `Checklist`, `Verification` and `Screenshots`,
  and keeps at most 12 lines. An empty description gives a body of trailers only. A title without a Conventional
  Commit type (`feat`, `fix`, `docs`, `chore`, `refactor`, `test`, `ci`) or a malformed trailer merges nothing
  and goes to the owner as a failed merge.
- The post-merge hook (`internal/hook`) runs in `Deps.StateDir` under a merge hold. On success the run ends
  succeeded, the task `done` and the pane is closed. A failed hook leaves its hold: the PR counts as merged, the
  detail is `ERROR #<n>: post-merge hook failed: <last line>; merging held for all slots until 'fanin hold lift
  <id>'` and the owner gets a note. A restart inside the hook keeps the hold (MG-5) and runs the hook once more
  with attempt 2, or ends the task as failed (see Restart, RP-26).
- The hook runs `sh -c <post_merge_hook>` through `runtime.Runner` with `FANIN_PROJECT`, `FANIN_PR`,
  `FANIN_MERGE_SHA` (the merged head, stored as attr `head` on the `merged` event), `FANIN_TASK_ID`, `FANIN_HOOK_RUN_ID`
  (`<task id>-<merge sha short>`) and `FANIN_HOOK_ATTEMPT` (1 or 2), and no lane variable (MG-21). A hook must be
  safe to run twice for one run id; `hook.retry: false` opts a project out of the retry. An empty
  `post_merge_hook` runs nothing and holds nothing.
- `post_merge_fail` picks the hold kind (MG-9). `hold_merges` writes a `merge` hold. `stop_all` writes a `stop`
  hold, which also stops every fresh worker of the project: `nextTask` skips the held tasks, and a task held while
  its picker ran is logged with `paused: stop hold, no new worker` and the hold's id and reason. Running workers go on. Its failed
  detail reads `merging and new workers held for all slots until 'fanin hold lift <id>'`. The lift starts the held
  merges again and the next step fills the free slots.
- `post_merge_hook_timeout` kills the hook through its ctx on `Deps.Clock` (MG-10). A killed hook fails like a
  non-zero exit, with the last line `post-merge hook timed out after <d>`.

### Merge line (MG-44 to MG-50)

In front of the project lock stands one line per project ([ADR-0035](../adr/0035-ordered-merge-turn.md)), stored in
`merge_turns` and driven by `MergeQueue` (`takeTurn`, `advanceTurns`). Only the PR with the turn begins a merge, so of
the PRs in line only its branch is updated with the base; the others keep their head and their green result.

- **Entry.** A task enters at the first green verdict that may merge: on its own, or with the owner's go. A PR that
  still waits for the go is not in line and blocks nobody; its one catch-up before the question
  ([MG-43](#the-question-is-asked-on-a-current-head-mg-43-go_currentgo)) needs no turn. A new entry goes to the end; a
  task that is still in line keeps its position.
- **Turn.** The task with the lowest position takes the free turn, and keeps it through its branch update, the CI and
  the review of the new head, until its merge is recorded. An up-to-date PR behind it does not overtake. A go
  that is carried to the new head (MG-43) keeps the turn, also while it is judged off the loop. The head is still
  compared with the base under the lock before each merge, so a head that is behind never merges (MG-29).
- **Waiting.** A PR without the turn is kept like a held merge (`Scheduler.held`, phase `merge_locked`), so a restart
  finds it again and the stuck check and the driver check leave it alone. Its merge starts with a re-gate.
- **Approved for one head and config** (`merge_decided.go`, MG-50). When a verdict or a go puts a PR in line, its row stores
  what was approved (`model.MergeApproval`): the head, the fingerprint of the project config, and whether the owner's go
  was needed and given for that head. Nothing that happens while the PR waits changes this record: no gate read, no verdict, no
  second go. Every merge start compares it once, in one place:
  - the present config, before anything is read (`bindApproval`);
  - the PR head the re-gate under the lock reads, before its CI counts (`otherHead`), so a pending, a red and a green head
    are treated alike.

  Any difference, or an unknown value, merges nothing and ends the go, for an analysis PR too (`go_ended`; only a base
  merge fanind made itself carries a go, MG-43). The PR goes through one normal gate turn with the present config (file list,
  `merge.auto_paths`, owner findings, scope, CI, review), keeps its place, and then merges or waits for the owner's go. This
  covers a turn that passed on, the limit, a restart, a lifted hold and a retried merge. Any changed key of the project counts,
  also one a new fanind version adds: it costs a gate read, not a CI run or a review.
  - The ready head is set only once the merge rule (`goRule`) or a go allowed the merge; the head of an open go question is
    the asked head. A gate timer that fires while the PR waits therefore approves nothing.
  - A go given before any verdict, during the review for example, is for the head the gate read last. It covers no owner
    finding, as no question named one, and ends when another head turns green (`dropUngivenGo`).
- **Leaving.** The row is deleted in the transaction that moves the task out of `gating` (trigger `merge_turns_leave`): a
  merge, a red gate that sends the worker back, a conflict run, a question to the owner, a closed PR, a cancel. A PR
  that comes back green enters at the end.
- **Own catch-up on a carried gate** (MG-56). The head fanind's own base merge gives does not take the task out of `gating`,
  also when the head is read only after the catch-up ended or after a restart, so entry, position and turn stay, provided the head
  passes hygiene and scope and the forge named the merge commit. A push
  by anybody else on a carried gate moves the task to `running` and it loses its place. How fanind tells them apart:
  [PR head trigger](sched-gate.md#pr-head-trigger-gh-39-to-gh-43). This record never carries a go: a go still ends when a
  restart falls between the catch-up and its judgement (MG-43).
- **Passing the turn on.** While another PR waits and fanind does not drain, each loop step checks the task with the turn, unless its merge is in
  flight or waits out a retry backoff. The turn passes on when:
  - nothing moves the task any more: no gate read, wait or timer, no catch-up, verify, review or pre-go check. This
    covers a PR whose go ended on its new head, which asks again, and a red one that waits for a slot. It is parked: it keeps
    its position and enters again with its next green.
  - a hold stops it but not a waiting PR, for example a release hold for that PR. It is parked and the first PR no hold
    stops takes the turn; the stopped ones before it are parked in the same step. A hold that stops every PR keeps the turn, as passing it on would only discard the catch-up.
  - it has had the turn for `MergeTurnLimit` (1 h). It is parked at the end of the line. The limit is a constant and
    counts from when it took the turn; a PR alone in line has none.
- **Holds.** A merge a hold pauses is parked too. On the lift the held merges enter again in the order of their
  positions, so the first one takes the turn.
- **Metric.** Each branch update of the merge path stores the head it was for. An update of another green head of the
  same place in line throws the result of the earlier catch-up away and appends `green_discarded`
  (`fanin_green_discarded_total`, expected 0). It happens when the turn passed on or the base moved without fanind. The
  first catch-up of a PR in line is needed and not counted, nor is the one before the go's question. A failed write of this record is logged and stops nothing.
- An unreadable merge line starts no merge; the step fails and is retried. A merge that took the turn but failed to
  begin (an unreadable store, a lease not written) keeps the turn and stays held; the next loop step starts it again.

### fanind's own refs and the predicted tree (MG-57, MG-58)

Two parts of [ADR-0039](../adr/0039-full-ci-at-the-merge-turn-and-merge-train.md) that the merge turn will use; nothing calls them yet, and without `gate.full_checks` nothing will.
Both run in the bare repo of fanind's own (`OwnRepos`, see [MG-43](#a-go-survives-faninds-own-catch-up-mg-43-carry_gogo)).

- **Push** (`GitBranchWork.PushRef`). It pushes a commit to `fanin/full` or `fanin/train` and refuses every other ref and the
  project's base before any call.
  - The request names the PRs the commit is made of: one PR at that very commit for `fanin/full`, every member for
    `fanin/train`. The push reads each from the forge itself. A fork's head, a head of unknown origin, a PR that is not
    open or is at another head, and a PR whose own branch has the ref's name push nothing.
  - The commit of `fanin/full` is fetched by its id first; the tip of a train is already in the own repo.
  - `--force-with-lease=<ref>:<expected commit>` binds the push to the commit fanind expects there, none for a new ref. Another
    commit is `ErrPushRejected`. A ref that already holds the commit is success, and starts no new run.
  - It pushes to the URL of `origin`, which must be exactly the project's repository on github.com, over https or ssh
    (`forge.IsGitHubRemote`). Another host, a local path, another scheme and an ssh host alias push nothing, also when the path
    ends in the same owner/name. The URL is matched as text against the plain https, ssh and scp-like spellings, never
    parsed: git can read another host than a URL parser out of an escape (`%2F`) or a bracket, so a URL with either, or with
    a port that is not GitHub's, pushes nothing. A project whose `origin` named another repo since
    fanind started pushes nothing until a restart, as for a go (MG-43).
- **Predicted tree** (`GitBranchWork.PredictTree`). `git merge-tree --write-tree <base head> <head>` gives the tree the squash
  merge will land. A conflict is `ErrMergeConflicts`, a failed or unreadable git another error; neither gives a tree.

The checks and the tree of a commit come from the forge: [forge](forge.md#ci-on-a-ref-fanind-pushes-scenarios-mg-57-mg-59).

### Pre-go check (GT-8)

With `pre_go_check` set, a PR that waits for the owner's go runs `Deps.PreGo` (`internal/hook`, `hook.PreGo`)
before the `ready` verdict: fetch base and branch, a throwaway worktree under `<state dir>/prego/`, `sh -c` the
command there with `FANIN_PROJECT`, `FANIN_PR`, `FANIN_BASE`, `FANIN_BRANCH` and `FANIN_BASE_REF`, then the worktree
is removed. The check runs off the loop under a `pre_go` lease (see Activity leases); the lease marks the task and
a go that arrives meanwhile is kept as the standing go and merges after the verdict. Its stdout (lines joined with `; `, at most 600 runes) ends the ready
detail. A failed check, a fetch or worktree error, a missing `Deps.PreGo` or an empty run branch goes to the owner as
`pre-go check #<n>: ...` and never merges (FP-6). With `pre_go_check_host` the check runs over ssh instead (GT-13, see [gate](gate.md#pre-go-check-on-another-host-scenarios-gt-13)). User interface: `docs/user/pre-go-check.md`.

### CI hold (MG-8)

`Deps.BaseCI` reads the checks on the head of the project's base branch, with the head's SHA. Every check on the
base head counts as required. Per check name only the newest completed run counts (by its end time); pending runs
are not completed. The base is:

- red when the newest completed run of a check failed; a cancelled or skipped run never makes it red, so a run
  superseded by a newer one counts by the newer one;
- green when it is not red, no check is pending, the newest run of every check succeeded or was skipped, and at
  least one succeeded;
- unsettled otherwise (a pending check, a cancelled run with nothing newer, no checks).

Before a merge the base is read. With no `ci` hold, a red base creates an owner task `fix red CI on <base>:
<names>`, a `ci` hold naming it as the fix task, in one transaction; the hold's `hold_set` event arms its `ci_hold` timer,
and the merge is then held. A `ci` hold stops every merge but its fix task's, and every fresh worker but the fix task's: `nextTask` skips
the held tasks, and a task held while its picker ran is logged with `paused: CI held, no new worker` and stays
queued. The fix task never waits for a slot: with every slot used it takes slot `max_parallel + 1` (see Slots).
The fix task's own merge skips the base check and lifts the hold with the merge; the project's other live workers
get the `nudge-ci-fixed` nudge, and a nudge that fails is named in the merged detail.

The hold is re-read against the base as it is now: before each merge it holds, and every `CIHoldRecheck` (5 min)
on its `ci_hold` timer, which `Run` arms at its start for a hold that has none. A green base lifts the hold with
the detail `ci hold <id> lifted: <base> green at <sha>`. In the same transaction a fix task that never started (queued,
no run) is cancelled with `ci hold <id> lifted: <base> green at <sha>, fix not needed`. Then every live worker of the
project but the fix task gets the `nudge-ci-fixed` nudge; a failed nudge is logged. A red or unsettled
base keeps the hold; the timer reads it again, and disarms once the hold is gone.

A green lift tells the fix task that its red is gone (MG-35, `ci_green.go`). A live fix run gets `nudge-ci-green`
(event kind `ci_fixed`); a fix task in `needs_owner` whose last run reported `nothing` ends `done` with
`CIRedGoneDetail` (`ci fix not needed, the red base is green again: <text>`) and its questions close. An unfinished
fix task with an open PR adds `; fix task <id> keeps PR #<n> open` to the lift cause, so the `hold_lifted` event names
the PR; the done detail names it too. A green read counts only for a head newer than the hold's red head
(`olderGreen`): a head that is not `BaseSHA` and whose checks all ended before the hold opened is an older head, a
stale read, and keeps the hold with `CIOlderGreenLog`. fanind cannot order commits from a forge head read, so the
check times stand in for the order; a check without a time proves nothing and counts as newer, and a green re-run on
the red head itself lifts the hold.

The owner cancelling the fix task reads the base at once: green lifts the hold as above; an adopted task is replaced
(`renewCIFix`, below); else red, unsettled or unreadable keeps it and asks a `stuck` question about the cancelled fix task (`keep ci hold` leaves it to the timer, `lift ci
hold` lifts it now, see [owner](owner.md)).

A fix task that reports `nothing` while its hold stands first reads the base off the loop (MG-35): a green newer head
lifts the hold and ends the task `done` with `CIRedGoneDetail`, without `needs_owner`. A red, unsettled, older or
unreadable base (the error is named in the detail) makes it `needs_owner`, and the owner is asked once to lift the
hold, requeue the fix with a hint or keep the hold (MG-17). A lifted hold never reopens for the same red head SHA.

A red that only the next merge can heal clears without the owner (MG-18). The fix task's prompt (`CIFixGuide`) asks it
to land a commit of its own, e.g. a dated docs note, when no code fixes the red; its PR merges under the hold as the
fix. It ends with the timing rule (`prompt.TimingRule`, QL-40), as do the suspect-test and flaky-triage fix tasks. Once the fix task reported `nothing` and the base is still on the head the hold opened for (`BaseSHA`), any PR
green on every gate merges under the hold (`healsRed`); the timer or the next merge lifts the hold on a green base.
A base on another red head, or a fix task that reported nothing else, keeps the merges held.

A green PR that is a draft (`forge.PR.Draft`, `gate.Result.Draft`) is never merged: the task waits in `gating` as ready
for go with one `gated` question and the note `DraftNote`, and a re-gate under the merge lock that still reads a draft
waits again instead of calling the forge (MG-19).

A new ci-hold fix task gets the failed run of the red base head, read off the loop through `BaseFailLogs.FailedLogOn` (optional on `Deps.FailLog`, GH-114), and carries the rendered digest (GH-38) in its prompt and up to 3 test names in its title; without the reader the task is as before.

### The gated question and its Go (MG-15, MG-16, MG-34)

A green PR that waits for the owner's go raises one `gated` question (`askGated`). The question stores the PR head it
was asked for (`model.OwnerQuestion.Head`, column `owner_questions.head`), the head of the green verdict. Its options
are `Go` (`model.GatedGo`), `Leave it` and `Send it back` (`model.GatedSendBack`, a free-text option); `Leave it`
only acknowledges it, `Send it back` is described below.

`Go` is the owner's go for that head: `owner.Service` records the answer and appends `owner_go` with the attr `head`
in one transaction (`answerGatedGo`). Before it does, it reads the task's known heads (`Tx.PRHeads`: `gated_head`, the
head of the last gate turn, and the head of the newest gate verdict); when either is set and is not the question's
head, the answer is refused with `owner.ErrHeadMoved` (which also wraps `ErrNotReady`, 409), nothing is recorded and
the question stays open. The scheduler binds a go that names a head to that head (`goHead`) instead of the ready
head, and drops it, starting no merge, when the task's gated head is already another one; the re-gate under the merge
lock then merges only that head (`mergeEnd.moved` for any other). `goWhileDown` reads the head of the stored
`owner_go` too. `fanin go` names no head and binds to the asked head, else the ready head (MG-12).

#### Send it back (MG-51, MG-52, `send_back.go`)

`Send it back` hands a green PR back to its worker when the owner's second look finds a flaw. It needs a text: the
option without one, or with a blank one, is `ErrInvalidAnswer` naming the option, and nothing is recorded. It is never
a go and never merges.

- Owner side (`owner.answerSendBack`): the task must be a `pr` task in `gating` (else `ErrNotReady`; a stuck-green
  question of another shape offers the option too, and only Go or Leave it apply there) and the question's head current
  (`headCurrent`, the same check as `Go`, else `ErrHeadMoved`). An `owner_go` for that head, or one without a head,
  appended since the question was asked refuses it (`goSince`, `ErrNotReady`): the loop may already merge on it. A
  `merge_called` for that head since the question was asked refuses it too (`mergeCalledSince`, `ErrNotReady`, "that
  merge can no longer be stopped") until a later `merge_call_failed` of that head says the forge call ended without a
  merge; then the same question takes `Send it back` again. One transaction answers the question (`Send it back: <text>`) and appends
  `owner_sent_back` with the attr `head` (the question's head, else the gated or verdict head; none known is
  `ErrNotReady`) and the trimmed text as detail. A note for the next run is refused (`ErrNoNextRun`): the text is the
  note.
- A sent-back head never merges (MG-52), and this holds for every head the owner ever sent back, not only the newest:
  - `checkGo` refuses a go (`fanin go`, a `Go` answer) while the task's gated head, else its newest verdict head, is a
    sent-back head or unknown. A go for the worker's new head is taken.
  - `Approve` of a go confirmation asked before a send back of its task closes it as stale (`goSentBack`), whatever
    head waits by then.
  - Right before the forge call, the merge checks the send backs and records `merge_called` for its head in one
    transaction (`sentBackStop`). A sent-back head drops the merge as outdated, so the gate decides anew; this covers a
    merge that waited in line (a hold, the merge turn, the base CI) when the owner answered. The owner side refuses a
    send back once `merge_called` is in, so exactly one of the two wins. A forge call that returns an error appends
    `merge_call_failed` with its head right after it (`mergeCallEnded`); a failed record leaves the send back refused.
    The merge goroutine writes both through `Store.Transition`, never the loop's `transition`: a loop-state write
    from a goroutine `goCounted` started is refused with `ErrOffLoop` and runs nothing (MG-53).
- Scheduler (`ownerSentBack`): a gating PR task's latest run goes back to work through `sendBack`: it waits for a slot
  like any gate return, ends a go for that head (`go_ended`, `the owner sent the PR back`), closes the gated question and
  forgets the head's review, then nudges with `nudge-review` whose hint names the PR, the head and the owner's text after
  `OwnerFindingLead`. It counts no review nudge. A cold or gone worker is handed over to a fresh run with that nudge
  (`nudgeRed`, AW-64). `sent_back_delivered` is appended in the transaction that records the nudge as sent
  (`withRecord`), never while a quota backoff or a down host holds the nudge in memory (`deferNudge`); for a cold or
  gone worker it is appended in the transaction that creates the fresh run carrying the finding (`handOpts.also`), never
  while a down host holds the handover or when the handover stops at the run budget. A send back
  without it is undelivered: when the send back put the run to work but the nudge failed (a store error), the retried
  event delivers it again; on start (`resumeSentBacks`) each open PR task's newest undelivered send back goes to its
  working run, or waits for the slot, the reset or the host as any send back does; a failed one waits for the next gate
  turn. Any other task that left `gating` waits for its next gate turn.
- A gate turn of a task with a send back (`gatedSentBack`, before the red path and `settleGo`) neither merges nor asks.
  An undelivered send back goes to the worker on any head, so a head that moved during a slot or drain wait never merges
  or asks before the worker read the finding. It goes also on a red whose fix is the worker's (`workerRed`: CI, review,
  a base conflict and the other causes `redPR` sends back), whose line follows `SentBackRedLead`. Any other red (a closed
  or merged PR, a forge outage, an unposted check) takes its own path, so a PR merged elsewhere ends merged (MG-8), and
  the send back waits for a later gate turn. Once delivered, a green or owner-red verdict on a head the owner ever sent
  back means the worker reported it again without a push, and the task goes to the owner (`needs_owner`,
  `SentBackUnmovedDetail`); a red one takes the normal red path. The worker's new head is gated in the normal way, with a
  fresh review, and the gated question is asked again for it.
- The worker's text reuses `nudge-review` instead of a template of its own: the owner's finding is a review finding,
  so the worker fixes it on the same branch and pushes, exactly as for a review red.

#### The question is asked on a current head (MG-43, `go_current.go`)

Before a green PR becomes ready for go, `askCurrent` compares its head with the base (`Deps.BaseSync.Behind`). This
covers every PR that waits for a go: a guard loosening, a release PR, `merge.policy: go`, a draft, NOCI and an analysis
PR. A head behind the base gets a branch update, no ready verdict and no question; the new head is gated (CI, review) and
the question is raised for that one.

- One catch-up per question: a head that is a pure merge of the base onto the updated head (`catchUpOf`, whoever made it:
  the question names the head it is for) is asked for even when the base moved again meanwhile, so a busy base never
  keeps the question back. A check that fails is logged and the branch is updated once more. An update still without
  effect after `SyncGrace` is not sent again for the question either.
- An unreadable compare or a failed update is logged and the question is asked on the head as it is: the merge compares
  again and merges nothing stale (MG-29). An update refused as a conflict starts the conflict run (MG-23) instead of a
  question; one refused for a moved head gates again.
- The head that is asked for is stored as the gated head, in the transaction of the ready verdict (`verdictTx`), so its
  `Go` is not refused before the head poll saw it.
- An open question for another head is closed and asked anew for the current one (`askGated`): its `Go` would be refused.
  The next question gets a catch-up of its own.

#### A go survives fanind's own catch-up (MG-43, `carry_go.go`)

A standing go for another head than the one that just ended green is settled before the verdict is applied (`settleGo`).
`goCrosses` walks from the new head back along the first parents to the go's head. Every commit on the way is judged by
itself and must meet all of these:

- fanind made it: its commit id is one fanind recorded (`MergeQueue.made`, in memory only) when it made the merge. The id
  is the forge's answer to a branch update, or the commit of a catch-up fanind pushed itself (before a review, or when a
  run reports; `hygiene.Report.Commit`, set only when that catch-up's own merge of the base moved `HEAD`: a base merge
  the worker made and did not push is pushed but stays the worker's). On GitHub the update is
  `POST /repos/<repo>/merges`, which answers the commit and its parents; a first parent other than the updated head is a
  moved head. Gitea and the branch of a GitHub fork name no commit, so the go ends there. Another merge on the same head is not fanind's, pure or not.
- It has two parents and the forge says that its base branch holds the second one (`BaseCommits.OnBase`: a compare finds
  no commit of it beyond the base).
- `git merge-tree --write-tree` of both parents exits clean and gives exactly the commit's tree (`pureMerge`).

The go must also cover what the gate of the new head needs the owner for (`uncovered`): each reason of a RED with cause
`owner` (owner paths, a missing list, a loosened guard) and a NOCI verdict must be one the question for the go's head was
asked with (`GateControl.covers`, set when the question is asked). The base can grow the owner-path list, so a pure merge
can bring a finding the owner never saw. Reasons are compared as text, so a reason that changed at all asks again. The
record is in memory only: after a restart a go is still carried to a head without such a finding, but not to one with it.

The base is never read from git: a worker can point `origin` at a repo of its own. The compare runs with the forge client
of fanind's config. Its repo name comes from `origin`, so once a project's `origin` named another repo since fanind
started, `OnBase` answers `errOriginMoved` and the go ends, until a restart; renaming a repo costs the same.

The merge is judged in a bare repo of fanind's own (`OwnRepos`, `<state dir>/purity/<project>.git`), into which each
check fetches the commit from the URL of `origin`. That URL only delivers objects, and the commit id
proves them. The repo shares no objects, refs, config or attributes with a worktree. Git runs there without the user's and the system's config and attributes and with replace refs off, so only
its built-in merge decides: a merge that needs another driver differs or conflicts, and ends the go. The first check of
a project fetches its whole history.

Then the go moves to the new head with a `go_carried` event (`go carried from <old> to <new>: pure merge of <base>`,
attrs `from` and `head`) and merges it under the lock as a go for that head; CI and the review of the new head count as
for any other. Anything else ends the go with a `go_ended` event (`go for <old> ended: <reason>`, same attrs) and asks
again: a commit of a worker, a base merge someone else made, a hand edit in the merge, a force-push, an unreadable
answer of git or the store, a task without a worktree, a merge given up before. A base that conflicts ends the go at once
(no `head` attr). A restart forgets who made a merge, so a go whose catch-up was not judged yet ends too. The event and
the moved go are one transaction. The state is per task and its one PR, so a go never reaches another PR.

An analysis PR's go is for one head too, but it is not carried: a catch-up after it asks again.

Both steps run off the loop (`aside`). A newer step, any gate read started since (`gateRead` drops the pending step), a
gate wait or a merge of the task, also a held or waiting one, makes their answer void; only the fact that fanind made a
merge is kept. While a step is pending the task's stored loop phase is `reading`, so a restart reads the gate again and
reaches the question; it ends with the ready verdict's transaction. A step whose end fails leaves a gate wait, so the
reconciler reads the gate again.

When a later gate read lands a PR in ready for go again (`awaitGo`) and a standing go was given for exactly that head
(`standingGo`), for example after a pending re-read under the merge lock, the ready verdict is recorded and the merge
starts instead of a new question (MG-39). Any other head the go was not carried to, a standing go without that head or a
draft drops it and asks. A red that only the owner releases does not carry the draft mark, so for such a draft the
re-gate under the lock refuses the merge and the next gate turn asks. Both draft cases end the go with a `go_ended`
event (`the PR is a draft`, MG-43).

The stuck check (`watchGated`, MG-16) raises a gating task whose newest verdict is green but not ready and that waits
on nothing after `loop_stall_after`. That verdict may be for a head that moved before fanind's head poll saw it, so the
check never asks from the stored verdict alone: it reads the gate of the PR once off the loop (`recheckGreen`, one
`gate.Read` per task at a time, `stuckReads`, which counts as something the task waits on). Back on the loop
(`stuckRead`) it asks only when the task is still gating on the same verdict, still waits on nothing and the read is
green on the verdict's head (any head when the verdict names none); the question carries that head. Any other read, a
moved head, checks not green, or an unreadable gate, asks nothing and starts a gate turn on the current head, so the
task keeps gating and the gate of the new head decides. Without `Deps.Gates` it asks from the verdict.

A base that went red without a fanind merge gets its hold from the base watch (MG-24 to MG-26). `Run` arms one
`base_watch` timer per project with `Deps.BaseCI` (no task, due every `BaseWatchEvery`, 5 min; a project added by a
reload gets one too). Each tick re-arms, then reads off the loop, one read per project at a time, under the
project's merge lock (holder `base-watch`; a held lock skips the tick, as that merge reads the base itself). With an
active ci hold it reads nothing. Otherwise it reads the base head with `BaseCI.BaseChecks` and judges it with
`baseVerdict`: a red head that is not red on `merge.head_only_checks` alone goes to `openCIHold`, the same call the
merge path makes, so a head whose hold was lifted (`LastCIBase`) opens none and the fix task is the one `openCIHold`
adopts or creates under fanin-609's one fix task per cause; the watch queues no task of its own. Green or unsettled
does nothing. An unreadable base, or a fix PR `adoptableFix` cannot read, is logged (`BaseWatchUnreadLog`) and noted
to the owner once per project until a read succeeds; it is never a hold. The owner can still open one with `fanin
hold add ci` (see [owner](owner.md)).

A ci hold has a `scope` (SCENARIOS FX-2): `base` (default) is lifted by a green base head or its fix merge; `branches`
only by its fix merge. `recheck` reads no base for a branches hold, `liftGreen` refuses it, and `liftBecause` cancels no
queued fix task of it. `holds.scope` and `holds.prs` (comma-separated PR numbers a branches hold covers) come from
migration 0083; the snapshot shows both.

The shared-red detector (SCENARIOS FX-3, `shared_red.go`) opens a branches hold on its own. In `redPR`, before
`parkOnHold`, a pure CI red (no further cause) of a PR is reduced to the digest cause key of its failed log (checks,
kind and failing tests; a red without a test or with an unreadable log counts toward none, the latter appends
`shared_red_unreadable`). The loop keeps the last key per PR task (`sharedReds`, in memory; a green verdict, another
cause or the task's end drops it). When `projects.<p>.shared_red_min_prs` open PR tasks hold the same key and no ci
hold stands, one transaction opens a ci hold with scope `branches`, reason `model.SharedRedPrefix` plus the checks
and the PR list, on one fix task: the open lane task `LaneMatch` finds for the cause, else a new owner task (fix lane,
priority high, prompt with the PRs and the digest). Each PR's tests are linked to the fix task in `suspect_tests`, so
`parkOnHold` (which reads the checks after either reason prefix) parks a PR red only on them and nudges one red on
another test. A standing shared-red hold folds a further cause in: its checks, PRs and fix cause grow, the fix task's
prompt names it while the task has not started, and `shared_red_opened` is appended again; a base hold is never
touched. A PR gated red before the hold opened took its fix round and parks on its next red. The lift is the
branches hold's (fix merge only); `LiftHoldBecause` appends `shared_red_lifted` for a hold with the shared-red reason,
whoever lifts it. The in-memory keys start empty after a restart, so a restart delays a detection and never causes one.

Boundaries of the base watch:

- fanin-610: everything after the hold is open (fix task, parked PRs, lift, nudges) stays fanin-610's; the base
  watch only decides when to open it.
- fanin-612: its part of the hold path stays as fanin-612 leaves it; the base watch does not touch it.
- fanin-397: the base watch adds no merge-step behaviour and no new lift rule; the existing lift path lifts its hold
  and nudges the live workers to merge `origin/<base>`.

A new hold adopts an existing fix: `adoptableFix` takes an unfinished task titled `fix red CI on …`, else the first
unfinished task whose PR (`Task.PR`, or the PR of its last `done_pr`) `Deps.CIFixes.FixesRed` calls green with a
diff that touches every failing job; without `Deps.CIFixes` only the title rule applies, and an unreadable PR goes to the
owner like an unreadable base, with no hold. The hold stores the base head SHA it opened for (`Hold.BaseSHA`);
`openCIHold` opens none while the newest ci hold of the project, lifted or not, has the head's SHA. The timer also
asks `CIFixes.Merged` for the fix task's PR: a merged PR lifts the hold (`fix PR merged #<n>`) through the same
`liftBecause`, which cancels every unstarted `fix red CI on …` task of the project and nudges the live workers.

`CIFixes.RedJobs` reads the workflow file of each failing check from its run (`RunWorkflow` of the forge client, each run once); a
check without a readable run has none, which is logged (`CIWorkflowUnreadLog`) and is no error. `touchesJob` then wants
that very file, or a file outside the workflow directories, not named like the red workflow file, whose name is a whole
word of the check's name, at least `minFixName` characters long and not in `genericNames`. The changed files are `Files` of
the forge client ([compare list](forge.md#changed-files-of-a-github-pull-request-scenarios-sc-55)), which name a renamed
file by its new path only, so a PR that renames the red workflow gets no adoption and the hold queues its own fix task.
A list of `maxFixFiles` (300) or more entries may be the pull request's own, so a PR with such a list is no fix either.

`setCIHold` marks a task it did not queue with a `suspect_test` event that carries the `hold_id`, written after the hold is
committed: when that write fails (`CIAdoptionUnrecordedLog`), the hold stands and the task does not count as adopted. While that event is
newer than the hold's last `hold_set` on the task, the task counts as adopted (`adoptedFix`); `hold fix` ends that.
`renewCIFix` (`ci_renew.go`) replaces an adopted task that ended, or whose PR `CIFixes.Broken` calls red or closed
unmerged, once the base reads red on more than `merge.head_only_checks`. It runs on the hold's timer, on a cancel and on
a reported `nothing`, which then ends the adopted task `done`. In one transaction it takes the open task whose
`fix_origin` names the red head, else queues one, and points the hold at it (`Tx.SetHoldFix`). A head whose own fix task
ended gets no second one, so the owner is asked as before.

A fix task the hold did not adopt that reports `nothing` while its hold stands goes to `needs_owner` with `ci fix found no code defect, hold
stays: <text>`; the hold stays, so the red head is not held again. A base red only on checks named in
`merge.head_only_checks` (they judge the head commit, so only the next merge turns them green) opens no hold, and a
merge goes through a standing ci hold then (`Store.MergeHoldThrough`); a `merge` or `stop` hold still holds it.
The merge of a task with `fix_lane` set also passes a ci hold of its project, its fix task or any other lane task
(`admitFixLane`, MG-19): `mergeHeld` appends `merge_admitted` (`merge admitted past ci hold <id>: fix lane`) and asks
`MergeHoldThrough` again, so a `merge` or `stop` hold still holds it. The ci hold stays until its own recheck lifts it.

A PR the gate reads as not open (`closed`) is read once through `CIFixes.Merged`: merged outside fanind, the task
ends `done` with `merged outside fanind: #<n>` (a `merged` event, the ci hold it fixed lifted, no post-merge hook);
unmerged or unreadable, it goes to the owner as before. A merge a rate limit kept from being confirmed after a restart
ends through the merge path instead, with its hook ([rate limit waits](sched-gate.md), GH-107).
A failed PR hygiene reads the PR the same way (PH-8) and, when
it is merged, ends the task through the merge path: the same `merged outside fanind: #<n>` record, with the PR head
as `head`, and the post-merge hook runs once.

An unreadable base CI is never a verdict. Before a merge it goes to the owner as `ERROR #<n>: CI of <base>
unreadable: <cause>`; on the timer it is logged and the owner gets one note per hold until a read succeeds again.
Without `Deps.BaseCI` nothing is read, the timer only re-arms and no hold is lifted but by its fix or by hand.

### Release hold (MG-31)

A `release` hold (`model.HoldRelease`) carries the release PR in `holds.pr` (migration 0074). `model.Hold.StopsMerge`
is the one merge rule of every hold kind: a ci hold spares its fix task (and `mergeHeld` admits any fix-lane task past it, MG-19), a release hold the task whose PR is its PR;
`Store.MergeHold` takes the task's PR for it, and the snapshot's PR classes and `why` use the same rule. A release
hold never stops a fresh worker (`DispatchHold` ignores it), so nothing is parked and no run starts again.

It opens by hand through `Owner.AddReleaseHold` (`POST /api/v1/projects/{p}/holds/release`, `fanin hold add
release`), one per PR, or in `ownerGo` (`freezeOnGo`) when `merge.release_freeze` is `auto` and the go is for a
release PR (`IsReleaseBranch` or the milestone release role). Its hold_set arms one project timer
`TimerReleaseHold`; every `ReleaseHoldRecheck` it reads each release PR through `Deps.PRs` off the loop and lifts a
hold whose PR is `MERGED` or `CLOSED`. A failed read is logged (`ReleaseUnreadLog`) and keeps the hold; the timer
disarms once no release hold stands. A fanind merge lifts the hold of its PR at once (`laneMerged`,
`releaseMerged`). Every lift goes through hold_lifted, so `retryHeld` restarts the held merges with a re-gate.

### Bot PRs under a hold (MG-38)

The forge's auto-merge knows no hold, so `bot_hold.go` switches it off on bot PRs while a `ci` or `release` hold stands
and restores it afterwards. The alternative, a pending commit status fanind owns, holds a PR only where branch
protection requires it, and then needs a post on every head of every PR: a fanind outage would block the whole repo.

`holdBots` runs at the start, on `hold_set` and on `hold_lifted`. While such a hold stands or a setting is still owed
it arms the project timer `TimerBotHold` (`BotHoldRecheck`, 2 min) and starts one `botPass` per project off the loop; a
call while one runs makes another follow. A pass compares the bot PRs (`Deps.Bots`) with the holds as they stand at
that moment, so every lift path, overlapping holds and a restart need no code of their own:

- A bot PR into the base with auto-merge on, stopped by a hold: its setting goes into `bot_holds` (migration 0113),
  then auto-merge is switched off. A crash in between loses no setting.
- A stored setting whose PR no hold stops: it is set again, then its row is deleted. A PR whose auto-merge is on
  already only loses the row. A PR missing from the list is read first; only a merged or closed one loses its row
  without a restore.

A hold spares the PR it waits for, the rule of `Hold.StopsMerge`: the release PR, or the fix task's PR. Stopping it
would keep the hold from ever lifting. A bot PR is one whose author GitHub marks as an app (`is_bot`); a bot that runs
under a user account is not seen, and auto-merge a person set on their own PR is left alone. On Gitea `Deps.Bots`
answers `forge.ErrNoAutoMerges` and nothing is switched ([forge](forge.md)).

A refused forge call is logged (`BotHoldFailedLog`), keeps its row and is tried again on the timer. The owner gets one
note per project until a pass succeeds; a network failure or a rate limit is only logged. The timer disarms once no
hold stands, no setting is owed and no pass runs. These gaps stay: a bot PR can still merge before the first pass that
sees its auto-merge on (at most `BotHoldRecheck` for one opened or switched on during the hold); a bot that merges by
its own API call, without the forge's auto-merge, is not stopped; and auto-merge that a person switches off during the
hold comes back on the lift.

### A green head whose review is due keeps a driver (OC-80, `catchup.go`, `arbiter.go`)

A green head without a `fanin/review` status that fanin has not reviewed reaches the merge only through its review.
The gate turn, a go's re-gate (`goReview`) and a parallel gate turn (`reviewEarly`) all start it through
`catchUpThenReview`, and every way out of it leaves the task a driver (WD-30) or a reason:

- A catch-up of the task in flight: that catch-up is the driver. Its end re-gates a merged or moved head, re-gates
  a conflict after `gate.WatchInterval`, starts the review or asks the owner (OC-21, PH-4).
- A lease of the same kind held: the arbiter runs in the `review` lease too (OC-31), so a review due while it rules
  waits like one due while a review runs. `ReviewLeaseWaits` is logged with the PR, the head and the kind, nothing
  starts, and the lease is the driver. Every end of that lease that leaves the task gating arms a `gate_retry` due
  at once, which reviews the head: a posted or failed review (OC-14), an arbiter ruling that only stores the ledger
  (no handover, no park, no question) and a dispute ruling that fails. A ruling that hands over, parks or asks leaves
  the run, the pause or the question as the driver.
- A new head gated or a nudge back to work while the arbiter rules never cancels it (`endReviews` skips the lease of
  subject `arbiter`): with `gate.review_parallel` a cancelled arbiter would leave the review drain set with nothing to
  clear it, and its ruling would be dropped. The new head waits for the lease, and the ruling's `gate_retry` reviews it.
- `review` itself: a quota backoff or a forge rate hold arms a `gate_retry` at its end (GH-66, GH-95); a cancelled
  review that is still on its way back re-gates when it returns (GH-47).

The gap this closes (fanin-1698): a worker's `disputed` line sent a Not ready review to the arbiter, a new head
without a review was gated while it ruled, `catchUpThen` found the `review` lease held, and the ruling stored the
ledger and returned without a timer, so the task sat in gating with no driver until the undriven watchdog flagged it.

## The CI of a sent back head (GH-121 to GH-123)

A head whose review is not ready gets a new commit, so its CI only takes runners from other PRs. With
`gate.github.cancel_rejected_ci` and `Deps.CIRuns` set, `stopRejectedCI` (`internal/sched/ci_cancel.go`) runs right
after the nudge that carries the review was delivered: a review nudge, a fix or conflict nudge that names the review
too, or the first prompt of the fresh run that takes over a cold worker or one whose terminal is gone.

- It cancels only when the gated head is the newest reviewed one, that review is not ready and not accepted, no arbiter
  rules on the task, and an open blocker needs a commit: one that is neither of class `description` (an edit of the PR
  text resolves it) nor `follow_up` (it has its own task). A head is stopped at most once, whichever heads were
  stopped since: a second stop would hide the runs of the first.
- `CIRuns.ActiveRuns` lists the runs off the loop: `pull_request` runs of the head that have not ended, none on the base
  branch, and none at all when the PR has moved to another head. A forge without `forge.RunCanceler` (Gitea) has none.
- The event `ci_cancelled` (attrs `head`, `runs`, `attempts`) is stored first, and only while the task is still running
  or queued; then each run is cancelled. A run that has ended is no error. Any other error is logged with the run id
  (`sched: cancel of a CI run not confirmed, the gate reads the run again`), and so is an unreadable run list; neither
  changes the gate.
- After the calls `ci_cancel_accepted` (attrs `head`, `runs`, `attempts`) stores the runs whose cancel the forge
  accepted. Only their cancelled checks are held and only they are rerun. A run whose cancel failed or that had already
  ended is not among them; when none is, or fanind stops before the event is stored, there is no event. That a cancel
  is not known to be accepted never means that it did not happen: `ci_cancelled` alone keeps the head from green, and
  its runs are read again (GH-124). The events are read per head (`StoppedCI`): each stopped head keeps its own
  newest `ci_cancelled` with its accept and `ci_rerun`, and those of another head are ignored.
- A known CI failure of the head stays in the nudge that was sent.

A fresh review can find the same head ready without a new commit. The gate then reads PENDING
([gate](gate.md#ci-fanind-stopped-scenarios-gh-121-to-gh-124)) and `rerunStopped` answers the cancel of the gated head: it waits until
every run of the `ci_cancelled` has ended and its cancel was answered, reruns those that only an accepted cancel ended,
and stores `ci_rerun` with the runs it started and `stopped_end`, when the last of their stopped attempts ended by the
forge's clock (neither attr when it started none). A run that ended cancelled and is not rerun is lost: `ci_rerun` names
it in `lost`, no run of the head is rerun, and the gate is RED. A run that ended by itself is in neither. A failed
rerun, or a run that has not ended, is tried again at the next gate read. A rerun whose event was lost in a restart is
not repeated: its run is active, or no longer ended by the cancel.

`forge.RunLister.RunEnd` reads the jobs of each recorded run that GitHub concluded as `cancelled` or as `failure`,
with the time of the `ci_cancelled` and the stopped attempt. Only the cancel ended the run when its newest attempt is
that one (an unknown or later one is not), every cancelled job ended after that time, and
no job failed or every failed one started after the first cancelled job ended, such as an `if: always()` job that checks
its cancelled needs. A run concluded as `failure` also needs a cancelled job. A job that failed by itself, before or after
the cancel was recorded, or that ended cancelled before it (its own timeout, a manual cancel; GH-124), is a real red: its
run is not rerun, so it stays red after `ci_rerun`, is recorded and sticks to the head (GH-83). An unknown conclusion, a
missing time or an equal one counts as such a red, since the stop is timed by fanind's clock and the jobs by the forge's.

## Cleanup after the merge (MG-7)

After a merge the pane closes, then `Deps.Cleaner` (`internal/cleanup`) deletes the PR's head branch on the forge,
removes the worktree that has it checked out, prunes, deletes the local branch and prunes the remote. A
branch, worktree or pane that is already gone counts as done; any other failed step is logged as `CleanupFailed`
and never changes the merge record. A dirty worktree stays, with its local branch; the reaper keeps
it registered with `last_error` `dirty`, reports it once as `resource_kept` (SW-9) and removes it once it is
clean. A follow-up that adopts the branch meanwhile fails with `ErrDirty` (SP-19).

## Open

- The CI hold counts every check on the base head as required; fanin reads no branch protection.
- AP-32b: the forge's auto-merge and the wait for `MERGED`, the go as the commit status `fanin/owner-go`,
  remote git through the host runner (FP-4). Until then a green PR merges through `Deps.Merger` ([ADR-0014](../adr/0014-fanin-merges-green-prs-itself.md)), and without one it stays gating.
- One CI round per merge is the limit of the merge line. [ADR-0039](../adr/0039-full-ci-at-the-merge-turn-and-merge-train.md)
  (accepted, its forge and git parts built, not used yet) decides what comes next:
  - The costly CI runs only at the merge turn, started by a push to a ref of fanind's own. No code of a fork is pushed there.
  - A train of at most four PRs is tested by one run and lands by one squash merge per member; a red train drops its newest member.
  - The owner's go stays for one PR and one head, never for a train.
  - A heavy test run on a worker host is a hint for the worker, never a merge proof.
  - Finished PRs in the line free their place, up to `merge.free_places`.

  Until the train is built and switched on, a head behind the base never merges, whatever its place in line (MG-29).
- The fast-forward of a clean checkout on the base after a merge is not done yet (MG-7).
