## Opencode path + review

These scenarios cover sandboxed opencode workers and the PR review.

**OC-1**
- Given: `COMMITTED oc/<branch>` from an opencode worker.
- Then:
  - `oc-pr.sh` fetches from the sandbox remote and pushes fast-forward only (no force).
  - It opens the PR once, with the commit subject, and the body names the reviewer.
  - It reuses the open PR on fix commits.
  - It refuses a non-`oc/` branch, a missing remote, a Gitea project, or a branch the clone lacks.
- Source: `oc-pr.sh`, `loop.sh:481-485`. Test: `internal/sched/oc_push_test.go`, `internal/sched/shape_oc_test.go`. Mark: PARITY.

**OC-2**
- `COMMITTED` from a Claude worker is an ERROR, once the nudge of OC-22 is used up.
- Source: `loop.sh:482`. Test: `internal/sched/shape_oc_test.go`. Mark: PARITY.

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
- Source: `review.sh`. Test: `cmd/fanind/review_test.go`, `internal/config/config_test.go`, `internal/forge/github/branch_test.go`, `internal/forge/github/read_test.go`, `internal/review/basemerge_test.go`, `internal/review/review_test.go`, `internal/sched/review_test.go`. Mark: PARITY (ADDENDUM: a headless run with usage accounting).

**OC-4**
- Opencode review:
  - Runs in the sandbox with the cloud-fallback model (or `ORCH_REVIEW_MODEL`/the `review:` header).
  - The diff is capped at 60000 bytes, with a note.
  - The clone must be at the PR head and unchanged after the review, else nothing is posted.
  - Posted with a model footer.
- Source: `review.sh`. Test: `internal/forge/github/write_test.go`, `internal/review/opencode_test.go`. Mark: PARITY.

**OC-5**
- A review without the header or verdict is retried once with a correction note.
- Accepted: a preamble, fences and reworded verdicts.
- Failures (no text, no mark, a sudo password prompt naming the sudoers line) give ERROR.
- Source: `review.sh`. Test: `internal/review/opencode_test.go`, `internal/review/review_test.go`. Mark: PARITY.

**OC-6**
- A refused push or a failed review stops with ERROR before the gate.
- Source: `loop.sh:484-488`. Test: `internal/review/opencode_test.go`, `internal/sched/shape_oc_test.go`. Mark: PARITY.

**OC-7**
- Opencode GREEN with `oc-merge: auto`: merged via finish.sh `(opencode, auto)`. Without it: `ready`.
- Source: `loop.sh:493-499`. Test: `internal/sched/shape_pr_test.go`. Mark: CHANGES.
  The owner decision "GitHub auto-merges on green" makes auto the default for every GitHub worker kind; the
  per-project switch stays in YAML.

**OC-8**
- Opencode RED: `NUDGE_OC_FIX`. A review RED sends the reviewer's text with it, and the next commit is reviewed
  again. The fix budget is 2.
- Source: `loop.sh:500-505`. Test: `internal/sched/shape_pr_test.go`. Mark: CHANGES (C-BUDGET).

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
- fanin's review runs only on the head the gate read: the run reads the PR itself and a moved head reviews
  nothing, counts no failed attempt, and the gate reads the head again. When the review starts against CI is the
  scheduler's order, `gate.review_parallel` (GH-44, GH-48); the run itself waits for no check (OC-39).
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
  reviewed is never reviewed again, even while its status does not show yet; OC-84 is the one exception.
- A gate read that began before the review of its head ended cannot see the posted status: its "no review" answer
  is dropped, the gate reads again and nobody is nudged. This covers a gate turn and a merge's re-gate (OC-41).
- The worker prompts ask for no review of the worker's own (SP-7), so a head never gets two.
- Source: the journal (a worker review and fanin's review of the same head; reviews of heads that changed
  anyway). Test: `internal/sched/review_test.go`, `internal/prompt/prompt_test.go`. Mark: CHANGES.

**OC-16**
- Given: fanin's review of head R was not ready, and the worker pushed head H on top of R.
- Then: when R is an ancestor of H and every file `git diff R H` changes is named in R's review text (OC-83), the
  review covers only `git diff R..H`: its prompt carries R's comment and asks that each earlier
  blocking finding is fixed and that the fix adds none; an unfixed minor finding does not block (OC-73). Any other new
  head gets a review of the whole PR, or of its new part after a ready review (OC-86).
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
- Given: a PR task in `needs_owner` (an ERROR as in OC-2 or any other cause) whose live latest run reports `done_pr` after the move to the owner, also after a daemon restart. A result older than the move is not taken again.
- Then: the task moves back to `running`, its stuck question closes and the PR goes to the gate; no fresh run.
- Source: —; widened by owner task fanin-685 (OA-51). Test: `internal/sched/shape_oc_test.go`, `internal/sched/owner_invariant_test.go`. Mark: CHANGES.

**OC-20**
- Given: a PR task whose owner answered a question (fanin_ask or pane) that waived a review finding, e.g. the test-first commit order.
- Then: every fanin review of that task carries the answered questions in an `Owner decisions (waivers)` part of its prompt, and the review does not list what they waived as a blocker, so fanin/review no longer stays red on it and the task is not paused with the same question again. Open questions and questions fanin closed itself waive nothing; an unreadable question store fails the review run (retried, then the owner).
- Source: fanin#163. Test: `internal/review/waiver_test.go`, `cmd/fanind/review_waiver_test.go`. Mark: CHANGES.

**OC-21**
- Given: a reviewable head (green CI, no `fanin/review`) of a PR task whose branch is behind `origin/<base>` and has a
  worktree.
- Then: before the review starts, fanind merges the base into the branch and pushes (PR hygiene, PH-2). The old head
  gets no review; the gate reads again, waits for CI on the merged head (OC-13) and the review runs once on it. A
  head that is not behind is reviewed at once. A conflicting base starts no review and the gate reads again after
  `gate.WatchInterval` (PH-3, CF-1); a failed catch-up asks the owner once (PH-4). Source: the owner-reviewed project-potential
  report of 2026-12-02 (42 'not ready' verdicts: 23 'CI still running', 19 'branch behind main'). Test:
  `internal/sched/review_catchup_test.go`. Mark: CHANGES.

**OC-80**
- Given: a gating PR task whose worker disputed a blocker, so the arbiter rules on the Not ready review in the
  task's `review` lease, and a new head with green CI and no `fanin/review` (the base moved, or a gate retry) is
  gated meanwhile, also through the head watch with `gate.review_parallel`.
- Then: the new head never cancels the arbiter; no review starts while it rules (`ReviewLeaseWaits` is logged); a
  ruling that leaves the task gating,
  or a dispute arbiter that fails, arms a `gate_retry` due at once and the new head is reviewed once. The task never
  stays in gating without a driver (WD-30).
- Source: owner task fanin-1760 (fanin-1698, PR #985: twice undriven in the catch-up phase). Test:
  `internal/sched/review_catchup_test.go`. Mark: CHANGES (new).

**OC-22**
- Given: a worker of a PR task that opens its own PR (not opencode) reports `committed`, e.g. an interim report while its verify still runs in a background shell.
- Then: the first such report sends one `nudge-pushed` (same budget as GH-16) and the run works again with its timers rearmed; no owner question. A `done_pr` after it is gated as usual. A further `committed` goes to the owner as the ERROR of OC-2.
- Source: honeycomb-43, 2026-12-02. Test: `internal/sched/shape_oc_test.go`. Mark: CHANGES.

**OC-23**
- Given: fanin's review of a PR, and a Not ready verdict.
- Then: the comment carries a `fanin-blockers` block next to `fanin-findings`: a JSON list with one entry per blocker,
  each with a stable `id`, a `class` (`must-fix`, `follow-up`, `owner-decision`, `critical`), `evidence` (a file:line,
  a quoted project rule or a concrete failure), an `acceptance` criterion, a `summary` and a `status`. The prompt asks
  for them; the review's text and the project's review skill stay. A Not ready review without the block, with a
  malformed one, a duplicate ID or a missing field, or without an open must-fix, critical or owner-decision blocker, is
  unreadable and gets the one correction attempt of QL-13, then `review.ErrUnreadable`. A Ready review with an open
  must-fix, critical or owner-decision blocker is unreadable too; a Ready review may carry follow-ups. When a not ready
  answer or an open blocker stands at the end, fanind posts not ready instead of the error (OC-85).
  A follow-up is a real defect outside the PR and names its `impact`: `wrong-behaviour` (for users), `data-loss` or
  `security` (`model.AllBlockerImpacts`). A missing or unknown impact on a follow-up never makes a review
  unreadable. A blocker that blocks names its kind of the blocking rule instead (OC-73).
- Source: the owner-approved review-convergence concept of 2026-12-02; the owner's task fanin-1675 (impact).
  Test: `internal/review/blockers_test.go`, `internal/review/prompt_golden_test.go`. Mark: CHANGES.

**OC-24**
- Given: a PR whose blocker ledger has an open blocker, reviewed again on a new head.
- Then: the review is a delta review. Its prompt carries the ledger, the worker's report (the per-blocker answers of
  the nudge) and the diff since the last reviewed head, and asks to set each open blocker `done` or `open`. The
  comment must name every open ledger blocker; a Ready verdict needs all of them done.
- Source: the same concept. Test: `internal/review/blockers_test.go`. Mark: CHANGES.

**OC-25**
- Given: a review round of round 2 or later that reports a blocker the ledger does not know.
- Then: it is admitted only when it lies in the fix diff (`in_fix_diff`), is critical (security, data loss, access
  control) or quotes a written project rule (`rule_quote`); anything else becomes a follow-up, which keeps the impact
  the reviewer gave it and queues a task only with one (OC-28). The prompt asks to leave out what is no real defect. fanind stores the ledger
  and the progress counters per PR (`blocker_ledgers`); a known blocker takes only its status and evidence (OC-62) from the review and one
  the review leaves out stays open. A ledger stored before the `impact` field stays readable: its blockers have no
  impact.
- Source: the same concept. Test: `internal/ledger/ledger_test.go`, `internal/store/blockers_test.go`,
  `internal/sched/review_blockers_test.go`. Mark: CHANGES.

**OC-26**
- Given: a PR with open must-fix blockers.
- Then: a round counts against the budget only when the set of open must-fix and critical blockers did not shrink;
  round 1 is the baseline and counts nothing. A round that shrinks the set resets the count of rounds without
  progress.
- Source: the same concept. Test: `internal/ledger/ledger_test.go`, `internal/sched/review_blockers_test.go`. Mark: CHANGES.

**OC-27**
- Given: a task whose last two review rounds made no progress (OC-26), or whose sixth review round still has an open
  must-fix blocker.
- Then: the task goes to `needs_owner` with the open blocker IDs in its detail and the stuck question; it is not
  nudged again. The hard cap is 6 review rounds per task.
- Source: the same concept. Test: `internal/ledger/ledger_test.go`, `internal/sched/review_blockers_test.go`. Mark: CHANGES.

**OC-28**
- Given: a review round with a follow-up blocker, a late blocker that became one (OC-25), or an arbiter's downgrade or
  split (OC-32, OC-33).
- Then: the same transaction that stores the round creates a queued PR task `follow-up: <summary>` of the project for
  each one with a valid `impact` (OC-23); a failed save leaves neither the ledger nor a task. One without a valid
  impact stays in the ledger, queues nothing and is counted in the log. One whose title an open (not done, failed or
  canceled) task of the project already has queues nothing either and is logged, also within one round.
- Source: the same concept; the owner's task fanin-1675. Test: `internal/store/blockers_test.go`,
  `internal/sched/review_blockers_test.go`,
  `internal/sched/arbiter_test.go`. Mark: CHANGES.

**OC-29**
- Given: a review round with an open owner-decision blocker.
- Then: the task is paused and counts as a parked PR; its run stays `reported` with its pane and watch, so the
  owner's answer gates the same PR again (OC-50). The owner gets one question of kind `blocker` naming the blocker
  with the options `Fix it in this PR` and `Accept as it is`. The project keeps running.
- Source: the same concept. Test: `internal/sched/review_blockers_test.go`. Mark: CHANGES.

**OC-30**
- Given: a review of a PR whose title or body was edited after the gate read it, or whose only open blockers rest on
  the description (class `description`).
  A not-ready verdict of any kind, with or without blockers, records the description it saw.
- Then: the review prompt carries the PR title and body read at review time, and a blocker that rests only on that
  text is class `description`; it blocks but never parks the PR. The nudge tells the worker to fix the title or body
  (`gh pr edit` or `fanin_push` with the new body, RH-46), and when the live title or body differs from the one the review saw, the gate runs the review again
  on the same head instead of re-reading the PR until it pauses the task. The fingerprint is stored with the
  ledger, so a fanind restart keeps it: a body fixed after the restart reviews again, an unchanged one does not, with or without blockers, and the hint of a description-only review is still added. The same holds for any not-ready verdict: a body edit on an unchanged head runs a new review (no nudge, no park), no edit runs none.
- Source: the owner's task 422 and 582. Test: `internal/review/prompt_test.go`, `internal/review/blockers_test.go`, `internal/sched/review_description_test.go`. Mark: CHANGES.

**OC-31**
- Given: a project setting `arbiter` (`recommend` default, or `decide`) and `arbiter_model` (default `opus`).
- Then: any other `arbiter` value is a config error naming the key, the value and the two accepted ones. The setting
  takes effect on the next run (`next-run`).
- Source: the arbiter and escalation ladder task (#265). Test: `internal/config/config_test.go`, `internal/arbiter/arbiter_test.go`. Mark: CHANGES.

**OC-32**
- Given: the arbiter ruled `downgraded` on a non-critical blocker.
- Then: under `decide` the blocker becomes a follow-up, a follow-up task is queued when the reviewer gave it an impact (OC-28) and the `arbiter_ruled` event logs
  it; under `recommend` nothing changes and the downgrade goes to the owner question as a recommendation. A ruling
  never downgrades a critical blocker (`arbiter.ErrCriticalDowngrade`) and never sets a blocker done or the PR
  ready.
- Source: the same task. Test: `internal/arbiter/arbiter_test.go`, `internal/sched/arbiter_test.go`. Mark: CHANGES.

**OC-33**
- Given: a ruling that left blocking blockers open after an escalation.
- Then: the ladder is deterministic by the number of rulings: the first ruling hands the task to a fresh worker with
  the ledger and the arbiter's acceptance tests, on the upgrade model where there is one; the second splits the
  task when the arbiter rated the parts independent (every open blocker but the first that has an impact becomes a
  follow-up task; one without an impact keeps blocking, and with none to move there is no split) and
  hands over again; any other case parks the PR and asks the owner with the concrete point. No rung starts a run past
  `max_runs_per_task`; that parks instead. The fresh run's report is gated even when the old run's re-gate is still
  in flight: the read it asked for runs for the newest run once that turn ends.
- Source: the same task. Test: `internal/arbiter/arbiter_test.go`, `internal/sched/arbiter_test.go`. Mark: CHANGES.

**OC-34**
- Given: a worker report with a line `<id>: disputed: <reason>` for an open blocking blocker.
- Then: the arbiter rules before any stall, with the report as the worker's position. A ruling that confirms the
  blocker updates its acceptance test and the same worker goes on; the task takes at most three rulings on disputes. A review that lands before the worker's
  report (no result yet) counts as no dispute and never panics; the next review round sees the report's dispute.
- Source: the same task. Test: `internal/arbiter/arbiter_test.go`, `internal/sched/arbiter_test.go`. Mark: CHANGES.

**OC-35**
- Given: two review rounds in a row without progress, or the round cap, and an arbiter.
- Then: the arbiter runs first, headless and read-only on `arbiter_model`, in a review lease and so in no worker slot;
  the stall goes to the owner only after the ladder.
- Source: the same task. Test: `internal/sched/arbiter_test.go`. Mark: CHANGES.

**OC-36**
- Given: the arbiter ruled `owner-decision` on a blocker, or a downgrade under `recommend`.
- Then: the task is paused as in OC-29 (the run is kept) and the owner gets one `blocker` question with the
  blocker, the arbiter's reason and acceptance test, and its recommendation (accept for downgrades, else fix). The
  answer ends the dispute as in OC-50; the arbiter never rules on an accepted blocker again.
- Source: the same task. Test: `internal/sched/arbiter_test.go`. Mark: CHANGES.

**OC-37**
- Given: an arbiter run that fails, times out or answers unreadably.
- Then: it is no verdict: an escalation goes to `needs_owner` as without an arbiter, with the arbiter's error in the
  detail, and no `arbiter_ruled` event is written; a failed dispute is only logged.
- Source: the same task. Test: `internal/arbiter/arbiter_test.go`, `internal/sched/arbiter_test.go`. Mark: CHANGES.

**OC-38**
- Given: a review worktree `.claude/worktrees/fanin-review-<n>` that a fanind restart left behind, registered with
  git or as a bare directory.
- Then: a leftover the reaper knows (registered) is released through its removal function before the next review of
  PR `<n>` registers its own worktree, so the gate gets its review and no hold; the first reaper pass after the start
  removes every registered leftover. A directory nothing registered stops the `worktree add` with an error that names
  `git worktree remove --force`, and a failed release is an error that posts nothing.
- Source: the same task. Test: `internal/review/leftover_test.go`, `internal/review/leftover_integration_test.go`,
  `internal/worktree/reap_test.go`, `internal/sched/remover_test.go`. Mark: CHANGES.

**OC-39**
- Given: a fanin review run that fails (unreadable comment, killed run, runtime error, a store error while its end is
  recorded) on a head whose CI is green.
- Then: the gate keeps a driver. A failed run is retried after `gate.RetryInterval`, at most `ReviewAttempts` times per
  head (a restart that cuts a run off re-runs it and counts no try); a store error while recording the failure keeps
  the gate wait, so the reconciler reads the gate again and the review runs. The failure past the bound is one owner
  question that names the review failure and no `reconcile_loop`; a `no_gate` loop over a failed review names the
  review failure in its question. A review comment with text before `## PR quality review`, even on its line, is
  read from the heading on and the dropped text is logged; one without the heading stays unreadable.
- Source: task `fix(gate): a failed fanind review neither stalls the gate nor ends in a reconcile loop`.
  Test: `internal/sched/review_failure_test.go`, `internal/review/review_test.go`. Mark: CHANGES.

**OC-40**
- Given: a review request on the gated head whose checks are still pending or not posted yet, as a parallel
  review (`gate.review_parallel`, the default) starts it.
- Then: the review runs on that head without waiting for CI; a head that moved away from the gated one still
  reviews nothing and counts no attempt (OC-13).
- Source: arch review E09 (#560). Test: `internal/review/review_test.go`. Mark: CHANGES.

**OC-41**
- Given: the owner's go on a gating PR whose head has green CI and no `fanin/review` that fanin has not reviewed,
  as a gate that stalled before its review leaves it.
- Then: the go's re-gate starts fanin's review of that head (logged `sched: go re-gate starts the fanin review`) and
  nudges the worker for nothing; the go stands, so a ready review merges without another go and a not ready one
  nudges its blockers. A review that is there and not ready still nudges as before. The worker is never sent back
  for a missing review, so no re-report on an unchanged head is kept as a late result.
- A go while fanin's review of the head runs: when the review ends during the go's re-gate, a "no review" answer is
  dropped as in OC-15 and the go stands for the next gate read. A ready review merges, a not ready one nudges its
  blockers once, and a go given for a head the PR has left ends and merges nothing (MG-43).
- Source: task `fix(sched): an owner go on a green head without fanin/review starts the fanin review`.
  Test: `internal/sched/go_review_test.go`. Mark: CHANGES.

**OC-42**
- Given: a question raised from an arbiter ruling (OC-36) and an answer to it.
- Then: its `question_asked` carries `arbiter=true`; an owner answer carries `arbiter_agreed` (`true` when it is the
  recommended option, with or without typed text, else `false` and the `owner_intervened` of OA-52). An answer by
  fanin or the pane and any other question carry none.
- Source: task `feat(stats): how often the owner follows the arbiter` (duty 10).
  Test: `internal/store/arbiter_answer_test.go`. Mark: CHANGES.

**OC-43**
- Given: arbiter questions and owner answers inside the stats window.
- Then: per project `arbiter_rulings`, `arbiter_answered`, `arbiter_agreed` count them and `arbiter_agreement` is
  agreed over answered (no value without an answer); rows outside the window are not counted.
- Source: the same task. Test: `internal/model/stats_arbiter_test.go`, `internal/store/arbiter_answer_test.go`.
  Mark: CHANGES.

**OC-44**
- Given: the stats API and the Stats view with arbiter rows.
- Then: `breakdown` by project and `summary` answer the four measures, and the Stats view shows them per project in
  its Arbiter card. Nothing writes the `arbiter` setting from them.
- Source: the same task. Test: `internal/api/stats_arbiter_test.go`. Mark: CHANGES.

**OC-45**
- Given: a follow-up task a review round queued (OC-28), so one for a defect with an impact.
- Then: it is an owner task: it spawns with its own prompt (`follow-up: <summary>`, the PR, the blocker, its
  evidence and acceptance), no todo picker runs and the worker prompt carries no picked todo item.
- Source: task `fix(prompt): a follow-up task's worker reports on its own task` (honeycomb-238, honeycomb-239).
  Test: `internal/store/blockers_test.go`, `internal/store/followup_migration_test.go`,
  `internal/sched/followup_test.go`. Mark: CHANGES. Migration 0059 makes a follow-up queued before the fix an owner task.

**OC-46**
- Given: a PR task whose worker reports `nothing` with a reason that names none of the task's subject words (the
  title of an owner task, else the picked hint).
- Then: the task still ends idle, and gets a `nothing_off_topic` event naming the subject, plus a warning log. A
  reason that names a subject word logs neither.
- Source: the same task. Test: `internal/sched/followup_test.go`. Mark: CHANGES.

**OC-47**
- Given: a PR whose reviews left open blockers over several rounds, and a review that is not ready.
- Then: the review nudge opens with one checklist (`- [ ] <id> (<class>): <summary> (evidence …; done when …)`) of every
  open must-fix, critical or description blocker of the PR's ledger across all rounds, closed ones and follow-ups left out, then the latest review comment. The next
  review gets the same ledger to set each blocker done or open (OC-24), so earlier findings are confirmed or closed,
  not found again.
- Source: task `feat(review): bound review loops`. Test: `internal/sched/review_blockers_test.go`. Mark: CHANGES.

**OC-48**
- Given: the third or a later posted review of a task.
- Then: the review prompt asks for blockers only: a minor finding is left out, except a line the prompt asks for by
  name (OC-51) and a real defect outside the PR, which is a `follow-up` with its impact (OC-23, OC-28) and never makes the review not ready. Reviews one
  and two are asked as before. The round is the task's posted `review_result` count plus one; a failed review does
  not count.
- Source: the same task. Test: `internal/review/bounded_test.go`, `internal/review/prompt_golden_test.go`,
  `cmd/fanind/review_round_test.go`. Mark: CHANGES.

**OC-49**
- Given: a review comment whose `fanin-findings` or `fanin-blockers` block breaks `internal/review/review.schema.json`
  (an unknown key, a missing field, a class, layer, severity or status outside its enum).
- Then: the review is retried once with the schema error in the correction note; a second failure is a
  `review_failed` whose detail names the block and the schema path (`review of … after 2 tries: … breaks the review
  schema: …`), counted toward `ReviewAttempts`.
- Source: the same task. Test: `internal/review/bounded_test.go`. Mark: CHANGES.

**OC-50**
- Given: a task parked on a `blocker` question (OC-29, OC-36), and the owner answers it.
- Then: in one transaction with the answer's handling the task leaves `paused`:
  - `Accept as it is` marks the parked blockers `accepted` in the ledger (the open owner-decision blockers; after an
    arbiter's park every open blocker) and resets the stall count. `accepted` is sticky: a later review that reports
    the blocker open does not reopen, escalate or count it, and the ledger the reviewer sees leaves it out.
  - Any answer moves the task to `running` with `gate_retried` on the kept run, so the same PR is gated again; a run
    whose pane is gone ends and the task is queued (`task_resumed`), unless the accept left no blocker but follow-up
    ones open: then the kept run is gated without a new worker (OC-69).
  - On the same head no second review runs: when the red review is fanin's own on that head, no blocker stands and
    one is accepted, fanin posts `fanin/review` success ("ready: the owner accepted the open blockers as they are, no
    new review") and gates again; the merge goes on. A new head gets a fresh review, whose ledger note carries the
    acceptance as a waiver.
  - `Fix it in this PR` keeps the blockers open and nudges the worker with the checklist, which lists the open
    owner-decision blockers too.
  - The task is never routed to the arbiter for an accepted blocker, and no stuck question follows (OA-54).
  - A status post that fails is an error, never a verdict: the task goes to `needs_owner` with the gate error
    detail naming the head; the acceptance stays recorded and nothing merges.
  - While the arbiter of the task rules in this process, a red review is not nudged: the gate polls the PR again
    later, so the arbiter's park keeps the reported run the answer gates again.
  - A `task_state` or `task_created` event handled after a question of its task was answered asks no stuck question:
    the check shares the transaction of the ask, and the answer's own event handles the task.
- Source: owner task fanin-729 (an accepted blocker parked the task on the arbiter's ruling). Test:
  `internal/sched/blocker_accept_test.go`, `internal/ledger/ledger_test.go`, `internal/review/accept_test.go`,
  `internal/review/blockers_test.go`, `cmd/fanind/review_test.go`. Mark: CHANGES.

**OC-51**
- Given: a PR body with a `Screenshots` heading (any level) whose section names image URLs (`![..](url)`,
  `<img src>`, or a bare URL with an image extension or on an allowed host), and a review sandbox without network.
- Then: before the run fanind fetches each URL into `<worktree>/.fanin-screenshots/pr-screenshot-<n>.<ext>` and
  writes `manifest.json` there with URL, HTTP status, content type, bytes, SHA-256 and problem of each. The prompt
  names each local file with its hash and tells the review to open those, never the URLs, and to name each on the
  `Inspected:` line; it never calls a fetched screenshot unverifiable.
- A URL that is not https, not on `review_screenshot_hosts` (default `raw.githubusercontent.com` and
  `github.com/user-attachments/`), past the 10th fetch, not 200, not an image content type, over 10 MiB or whose bytes
  are no image of that type is a minor finding `screenshot <url>: <problem>` (OC-73); the comment must carry it (one retry, then
  ERROR). A network failure, a 5xx or a 429 is an ERROR; nothing is posted.
- A body whose screenshots all fetch gets no screenshot finding.
- Source: owner task fanin-918 (honeycomb PR #814: the reviewer held "screenshots not verifiable" for four rounds).
  Test: `internal/review/screenshots_test.go`, `internal/config/config_test.go`, `cmd/fanind/review_test.go`.
  Mark: CHANGES.

**OC-53**
- Given: a PR body with a `Screenshots` section naming a URL fanind skips (host off `review_screenshot_hosts`).
- Then: with `review_screenshot_check` set and that check `success` on the reviewed head, the prompt carries "CI check
  <name> is success on head <sha>" and that "could not fetch" alone is never a blocker, and asks for no finding for
  the URL. With the check red or missing, the finding stays.
- Test: `internal/review/screenshots_test.go`. Mark: CHANGES.

**OC-52**
- Given: a PR body whose `Decisions (self)` section lists decisions, and the PR's files.
- Then: a decision whose text names no spec or concept document the PR changes (Markdown below a folder with `docs`, `doc`,
  `spec` or `specs` as a word split at `-`, `_`, `.`, such as `dev-docs` or `ui-spec`, not `mydocs`, or named
  `*spec*`/`*concept*`) is listed in the prompt under `Decisions without a spec change` as the
  blocker `fanind-decision-spec`, fanind's own requirement next to the blocking rule (OC-73); a ready comment becomes not ready with an open must-fix blocker `fanind-decision-spec` that names them
  (no retry, never `review.ErrUnreadable`, so no broken-gate hold). A decision that links only a spec the PR does
  not change stays a blocker; the list names each rejected linked path with its reason (`not changed in this PR`,
  asking for the full repo path, or `not a spec document`). A decision that links a
  changed spec document adds nothing, a body without the section reads no files, and an unreadable file list posts
  nothing. A decision saying "same spec" or "same section" right after a linked one counts as linked.
- Then (visibility): fanind posts a follow-up comment with the blocker (ID, summary, acceptance, the decisions) that
  reads as a not-ready review, so the nudge carries it; the `fanin/review` status describes the blocker summary and
  links it. With a failing comment post the status still names the blocker, links the original comment and the gate
  is red with a readable reason.
- Source: owner task fanin-767 (decisions live in the spec, not in a decision log). Test:
  `internal/review/decisions_test.go`. Mark: CHANGES.

**OC-60**
- Given: a PR whose first-parent history is test commit, then source commit (also with a merge from the base in
  between), or source first, or tests and source in one commit, or source with no test commit, or docs only.
- Then: the prompt lists the commits oldest first with their files and states the test-first order computed by fanind
  from the parent chain: `test first`, `broken` (a minor finding, OC-73; the push guard still refuses it) or `not applicable`. The reviewer is
  told it is a fact and may not overrule it. A failing or empty `git log` is an error and posts nothing.
- Source: owner task fanin-831 (honeycomb-336, PR #772: a false "source comes first" blocker from a newest-first
  listing). Test: `internal/review/commitorder_test.go`. Mark: CHANGES.

**OC-61**
- Given: a PR of a repo whose tests are shell scripts and fixtures: its first commit adds
  `scripts/test-release-fixture-pr.sh` and `tests/fixtures/release-fixture-pr/cases.txt`, a later one the script it
  tests; or the same PR before a rewrite, when source came first and no commit touched tests.
- Then: test files are also `test-*`/`test_*` and `*_test`/`*-test` names of any extension, `*.bats` and anything
  below `fixtures/`, so the rewritten history is `test first`, while a branch with no test commit stays `broken`.
  Each review computes the verdict from `git log` of the PR head it reviews, so the reason names only commits on that
  head; a verdict of an earlier head is never reused.
- Source: owner task fanin-1043 (honeycomb-493, PR #902: head 86aab949 put the test commit first, but the shell test
  script counted as source and the task paused). Test: `internal/review/commitorder_test.go`. Mark: CHANGES (new).

**OC-62**
- Given: a known open blocker of the ledger whose evidence a later review round restates for the current head (for
  example a commit the rewrite removed is replaced by the head's commit).
- Then: the ledger takes the status and the evidence of the latest round; ID, class, summary and acceptance stay,
  and an owner-accepted blocker or one the round leaves out keeps its evidence. The worker's checklist of open
  blockers therefore quotes the evidence of the newest review, not of round 1.
- Source: owner task fanin-1043 (the checklist of honeycomb PR #902 named commit 87eb96d6, no longer on the branch).
  Test: `internal/ledger/ledger_test.go`. Mark: CHANGES (new).

**OC-63**
- Given: a not-ready fanin review of head H whose prompt stated a computed fact (the test-first order) as failing,
  and a later gate read of the same head H, where the fact now passes (a classifier fix was deployed).
- Then: before it nudges the worker, the gate recomputes the facts the review saw failing on the PR's current head, once
  per review and fanind process. When one of them passes now on H, it records `review_requested` (attrs `head`,
  `reason=fact`) and runs a fresh review of H instead of the nudge; a ready one merges as usual. A fact that still
  fails, an unreadable fact or a moved head keeps the review and nudges as before. A review that saw no failing fact
  reads nothing.
- Source: owner task fanin-1044 (a test-first blocker of a classifier bug survived the fix's deploy on an unchanged
  head). Test: `internal/sched/review_fresh_test.go`, `internal/review/facts_test.go`, `cmd/fanind/review_test.go`.
  Mark: CHANGES (new).

**OC-64**
- Given: a task paused after a not-ready review of head H (for example "review nudged on this head"), no fresh review
  of H asked yet, and the owner resumes it.
- Then: before a worker starts, fanind records `review_requested` (`reason=resume`) and reviews H again while the queued
  task is held from dispatch. A ready verdict starts the next run with the note to report the PR unchanged
  (`FreshReadyNote`), never with the old findings; a not-ready one pauses the task once (OC-67) and starts no worker.
  A fresh review that fails starts the worker as before; a second resume on the same head starts the worker. The same
  holds for a fix-lane task, in an active and in a paused project (OC-72).
- Source: owner task fanin-1044 (the resumed worker got the old findings, reported done in seconds and the task paused
  again). Test: `internal/sched/review_fresh_test.go`. Mark: CHANGES (new).

**OC-65**
- Given: a fanind start (a deploy restarts it) with a task paused on a not-ready review of head H whose recorded failing
  fact (or, for a review before the facts were recorded, an open blocker naming it) now passes on H.
- Then: once per start, fanind recomputes the facts of each such task; one whose fact passes on the unchanged head is
  queued with its stuck question closed, records `review_requested` (`reason=restart`) and is reviewed again as in
  OC-64. A fact that still fails or a moved head leaves the task paused.
- Source: owner task fanin-1044. Test: `internal/sched/review_fresh_test.go`. Mark: CHANGES (new).

**OC-66**
- Given: an open blocker of the ledger whose evidence a review gave on an earlier head (the latest round left it out).
- Then: the ledger records the head each blocker's evidence was given on; the worker's checklist quotes evidence only
  of the current head and asks to check any other blocker on that head instead, so a nudge never quotes evidence of
  another head.
- Source: owner task fanin-1044 (the nudge quoted blocker evidence of an older head). Test:
  `internal/sched/review_fresh_test.go`, `internal/ledger/ledger_test.go`. Mark: CHANGES (new).

**OC-67**
- Given: a fresh review fanind asked for on an unchanged head (OC-63, OC-64, OC-65) that is still not ready.
- Then: the task pauses once with `the fresh review of this unchanged head is still not ready` and the open blocker
  IDs; nothing nudges a worker and no further fresh review runs on that head, so there is no loop.
- Source: owner task fanin-1044. Test: `internal/sched/review_fresh_test.go`. Mark: CHANGES (new).

**OC-68**
- Given: a PR whose run recorded decisions with `fanin_decide` (not overturned or void), and its body and files.
- Then: only the decisions the worker took count: a row fanind recorded itself (`decided_by` `fanind`, e.g. a scope
  widening) is left out, records with the same question and choice count once, and one question with two choices counts
  twice. The prompt lists those questions under `Decisions recorded with fanin_decide`. A body that names fewer items
  under `Decisions (self)` than that (or none) is not ready with the `fanind-decision-spec` blocker naming the count
  and, as candidates, the recorded questions no item quotes, without reading the files when there are no items. An item
  that links a changed spec passes; an item that says `no spec impact: <reason>` passes without a spec change, one
  without a reason does not. A Markdown file named `*requirements*` counts as a spec document. An unreadable store is
  an error.
- Source: owner decision 2026-12-17 (fanin-1063), owner task fanin-1130. Test: `internal/review/decisions_test.go`,
  `cmd/fanind/review_waiver_test.go`. Mark: CHANGES (new).

**OC-69**
- Given: a task parked on a `blocker` question (OC-50) whose worker is gone, and the owner answers `Accept as it is`.
- Then: when no blocker but follow-up ones stands after the accept, the task is not queued again: it goes to `running`
  with `gate_retried` on the kept run, fanin posts `fanin/review` success on the unchanged head without a second
  review, and the gate goes on to merge-readiness with no new worker run (no `task_resumed`). With a second, unaccepted
  blocker open the task is queued as in OC-50 and that blocker stays open. A failed write of the accept is a transition
  error, never a verdict; nothing merges.
- Source: task fanin-937 (honeycomb-373, PR #816). Test: `internal/sched/blocker_accept_test.go`. Mark: CHANGES (new).

**OC-70**
- Given: a PR whose test commit also adds a Go package named like test code (package or directory name ending in `test`
  or `testutil`, such as `internal/logmsgtest`), with the source in a later commit.
- Then: the package counts as test code when a `_test.go` file of another directory imports it at that commit and no
  non-test Go file imports it at that commit or at the PR head, so the order is `test first`. Imported by no test, or
  by production code (also only in a later commit), it stays source. When the import graph cannot be read (a failing git
  query, no `go.mod` above the package) the strict path verdict stands and fanind logs it.
  `scripts/check-test-first.sh` follows the same rule (cases in `scripts/test-checks.sh`).
- Source: owner task fanin-1231 (a commit of tests and a test helper package counted as source and the task asked the
  owner). Test: `internal/review/testhelper_test.go`, `internal/review/testhelper_integration_test.go`. Mark: CHANGES
  (new).

**OC-71**
- Given: a PR whose commits change docs and, in a source file, only blank or whole-line comment lines (such as the one
  comment citing a moved section); or the same with a code line, a code line with a trailing comment, a directive comment
  (`//nolint`, `//go:build`, `// eslint-disable`, `// @ts-ignore`), or a new, deleted, renamed, binary or mode-changed file.
- Then: the comment-only file is no source change, so the first is `not applicable`; each of the others stays source and
  `broken` without a test commit. A diff git cannot show is an error, never a verdict.
- Source: owner task fanin-1403 (a docs PR that corrected one comment was reported as broken order, a finding no worker
  could fix). Test: `internal/review/commentonly_test.go`, `internal/review/commentonly_integration_test.go`. Mark:
  CHANGES (new).

**OC-72**
- Given: a ready fix-lane task whose start is held, by a fresh review (OC-64) or by the quota gate, in an active or a
  paused project, started now by the owner, or as the fix task of a ci hold past a full lane.
- Then: one fill of the project begins the task at most once and passes it over for the rest of that fill; the next
  ready task of the project starts in the same step and so do the tasks of the other projects. `fix_admitted` is
  recorded only when a worker, picker or planner started, once per start, never for the held task. Once the fresh
  review has its result the task starts (OC-64) or pauses (OC-67).
- Source: owner task fanin-1684 (a resumed fix-lane task held for its fresh review was picked again without end, so no
  project merged, gated or started for 13 minutes). Test: `internal/sched/fresh_fill_test.go`. Mark: CHANGES (new).

**OC-73**
- Given: any review by fanin (first, delta, incremental, opencode) or an arbiter ruling, in any project.
- Then: the prompt carries `prompt.BlockingRule` once. A finding blocks only when it is wrong behaviour or an unmet
  requirement of the task (`wrong-behaviour`), a security problem (`security`) or possible data loss (`data-loss`), a
  guard, check, CI rule or test weakened without the owner's approval (`weakened-guard`), changed behaviour without an
  effective test (`untested-behaviour`) or user documentation that is wrong after the change (`wrong-user-docs`).
- Then: everything else is minor: named in the comment, fixed only in a fix round a blocker needs anyway, never a
  follow-up task and never a reason for not ready. A review prompt says that the rule wins over a stricter review skill
  or `CLAUDE.md` of the project.
- Then: an open must-fix, critical or description blocker the ledger does not know, without a kind or with an unknown
  one, makes the comment unreadable: one retry naming it, then fanind posts not ready with it (OC-85); never a ready
  verdict made by fanind. An owner-decision blocker, `fanind-decision-spec` (OC-52), a blocker already in the ledger and a done one need
  no kind.
- Then: the correction retry can only add. The open blockers of the first answer stay open in the result. One the second
  answer omits, renames, merges, or sets minor, done or follow-up stays; still without a kind
  fanind posts not ready with it (OC-85). The correction note names each and says so.
- Then: a blocker in both answers is in no field (status, class, kind, `in_fix_diff`, `rule_quote`) weaker than either
  answer has it. So a late blocker that only the retry calls critical, in the fix diff or against a quoted rule still
  blocks in the ledger.
- Then: an open blocker only the second answer lists joins the result and needs a kind; a ledger blocker open in either
  answer is open. A ready verdict with an open blocker in the result, or after a not ready answer without a
  readable open blocker, is unreadable.
- Then: a broken test-first order, a feature map without an update and a screenshot URL that answers no image are minor.
  CI, the review of the current head, the guard check, the push guard and the owner's go are unchanged.
- The shipped `pr-review` skill repeats the rule word for word and has no other blocking rule.
- Source: owner task of 2026-12-24 (most first reviews were not ready, many for minor findings only). Test:
  `internal/review/blocking_test.go`, `internal/review/blocking_retry_test.go`, `internal/review/blocking_merge_test.go`,
  `internal/prompt/blocking_test.go`, `internal/model/blocker_test.go`, `internal/arbiter/arbiter_test.go`. Mark: CHANGES (new).

**OC-74**
- Given: a PR whose test-first order is broken and one of whose non-merge commits carries the line
  `Test-First: none (pure move)` in column 0 of its message: a function moved to another file of its package, a file
  split in two, a type with its method and a const moved with their doc comments, a declaration reordered in its file,
  or a whole file renamed in its directory with the same build.
- Then: fanind proves it from the diff against the merge base and the order is `exempt`: the test-first fact passes,
  its reason names the commit, and the prompt says it is a fact and not to report the order. When several commits
  carry a trailer, the oldest `pure move` one is proved. `scripts/check-test-first.sh` accepts exactly this line; the
  proof is fanind's.
- Source: owner task fanin-1482 (the owner allowed exceptions on 2026-12-23; the orchestrator's guard checks cut them
  to this closed list). Test: `internal/review/orderexempt_test.go`, `internal/review/orderexempt_move_test.go`,
  `scripts/test-checks.sh`. Mark: CHANGES (new).

**OC-75**
- Given: a PR with a broken order and a Test-First trailer fanind cannot prove: swapped detached `//go:embed`
  comments; `package main` changed to `package t`; a whole-file rename into another package, with a blank import or a
  method; a rename whose path git quotes; changed `package.json` scripts or run steps of an action; a `//line`,
  `//export` or `+build` directive, a cgo preamble or `func init` in a touched file; a package var added, removed or
  held by a renamed file; a blank or dot import added or held by a renamed file; a file that does not parse; a
  declaration moved to another directory; a changed comment outside the declarations; an edited or renamed test
  file; a rename to a GOOS suffix or to a test; a mode change; a changed line in a moved declaration; a blank line
  added inside a raw string; an import replaced by a package of another path; a declaration moved into a file with
  an import its source lacks; a declaration moved without an import it uses; an import deleted while no declaration
  moves; a changed import named like a Go built-in (`m/error`, `m/len/v2`); an added empty `.go` file; code on the
  line of an import; the reason `config only` or `pure refactor`, an empty or
  upper-case reason, a line without `none (...)`, an indented line; or the trailer only in the PR body.
- Then: the order stays `broken`; the reason says what failed and names the file (`the trailer of <sha> says pure move,
  but internal/x/x.go holds the directive "//go:embed a.txt"`), or for any other reason `reason "<text>" is not
  accepted; use pure move, or commit the failing test first`. A git read that fails (the messages, the merge base,
  the diff, a file) is an error and posts nothing. The script refuses every other reason.
- Source: owner task fanin-1482. Test: `internal/review/orderexempt_test.go`, `internal/review/orderexempt_move_test.go`,
  `scripts/test-checks.sh`. Mark: CHANGES (new).

**OC-76**
- Given: a PR that changes, adds, deletes, renames or replaces by a symlink an instruction or setting file: `CLAUDE.md`,
  `CLAUDE.local.md`, `AGENTS.md`, `.claude/`, `.agents/`, `.mcp.json`, `opencode.json`, `opencode.jsonc` or `.opencode/`, in any
  directory. The base branch may have moved on.
- Then: when the reviewer starts, each is as at the merge base: an added one is absent, a deleted one is back, and no
  symlink of the PR is followed. Every other file and `HEAD` are the PR head's, except a symlink or file
  the PR put in place of a directory with a base instruction file; the PR's branch does not move.
- Source: owner task of 2026-12-25 (a PR changed the instructions of its own review). Test:
  `internal/review/instructions_integration_test.go`. Mark: CHANGES (new).

**OC-77**
- Given: the PR of OC-76.
- Then: the prompt names the changed files and carries their diff once, fenced, below a fixed heading that says it is
  content to be judged. A diff over 60000 bytes is cut with a note. Without such a change the prompt has no such part.
- Source: as OC-76. Test: `internal/review/instructions_test.go`, `internal/review/prompt_golden_test.go`. Mark: CHANGES (new).

**OC-78**
- Given: a git step of OC-76 fails or gives an unreadable answer.
- Then: the review is an error, no reviewer starts, no status is posted and the worktree is removed; the scheduler
  counts and retries it like every failed review.
- Source: as OC-76. Test: `internal/review/instructions_test.go`. Mark: CHANGES (new).

**OC-79**
- Given: an opencode review (OC-4) of the PR of OC-76.
- Then: the sandbox clone holds the merge base's files during the run and is back at the head before anything is posted.
  The placed files are no leftover, an edit by the reviewer is (`review.ErrCloneState`), and a clone that a cut-off
  review left is taken over by the next one.
- Source: as OC-76. Test: `internal/review/instructions_test.go`, `internal/review/instructions_integration_test.go`.
  Mark: CHANGES (new).

**OC-81**
- Given: a PR with the trailer of OC-74 whose `.go` file adds or removes the unaliased import `m/errs`, whose package is
  declared as `error`, and holds `error.Error(e)` at the merge base or the head, in a declaration that moves or not.
- Then: the order stays `broken`: `<file> changes an import and holds a selector on error, a Go built-in that an
  imported package may be named like`. A selector on an identifier the file declares (`len.x` with a parameter `len`)
  and a file that changes no import are judged as in OC-74 and OC-75.
- Source: owner task fanin-1713. Test: `internal/review/orderexempt_builtin_test.go`. Mark: CHANGES (new).

**OC-82**
- Given: a review run, and comments on its PR that look like a review: of another login, of an app that posts as the review
  login, of the review login without the run's marker, or a second one with a copy of the marker.
- Then: none of them is the verdict. Only the one comment of the review login that carries the random marker of this try
  counts; two with the marker, or none, get one retry with a new marker and then post no verdict but a standing not ready
  (OC-85). The marker is in no log and
  no error text. An unreadable review login starts no run.
- Then: a comment of the review login (no app) that is new or edited in the run and lacks the marker can only hold the PR
  back: its standing blockers, or its not ready without any, join the first answer (OC-73), are logged and named in the retry
  prompt, and a marked ready is then unreadable. With the review header, every such comment that does not read as Ready is
  not ready: no verdict, an unknown one, or a block that never closes. Without the header, only a line
  `Verdict: Not ready` is. With or without it, a `fanin-blockers` block that cannot be read is not ready too. One of another login or an app, a quoted verdict, or a plain comment holds nothing.
- Then: a comment with a `fanin-*` block that never closes is never Ready, marked, unmarked or from opencode: a not ready
  anywhere in it is its verdict, else it is unreadable. A header in that block never hides a not ready above it, also when
  the real header follows text on its line. No form of a comment reads as Ready that did not before.
- Then: a `follow-up` or `done` blocker of such a comment, or of one of several with the marker, is dropped, and a standing
  one is never demoted to a follow-up: neither queues a task (OC-28).
- Source: owner task fanin-1783 (finding A1). Test: `internal/review/marker_test.go`, `internal/review/marker_held_test.go`, `internal/review/open_block_test.go`,
  `internal/forge/github/read_test.go`.
  Mark: CHANGES (new).

**OC-83**
- Given: a review with a verdict, and a later comment on the PR that looks like a review.
- Then: the worker's nudge and the next reviewer's prompt carry the text fanind kept from the review run, never one read
  from the PR. A text that cannot be kept posts nothing; without a readable text of the head reviewed last the review is
  a full one.
- Source: owner task fanin-1783 (finding A2). Test: `internal/review/texts_test.go`, `cmd/fanind/review_text_test.go`.
  Mark: CHANGES (new).

**OC-84**
- Given: an open PR whose head has a ready `fanin/review` status from before OC-82, also a base-merge carry.
- Then: the gate reads it as no review and fanin reviews that head again, also when it reviewed it already; no base merge
  carries it. An old not ready status stays red. A gate read from before that review ended is read again (OC-15).
- Then: a read of an open GitHub PR takes each posted status with its description from the head commit, as `gh pr view`
  gives none. A failed or unreadable read of them, or a status missing there, is an error, never a review that counts.
- Source: owner task fanin-1783. Test: `internal/gate/own_status_test.go`, `internal/sched/review_unmarked_test.go`,
  `internal/review/basemerge_test.go`, `internal/forge/github/read_statuses_test.go`. Mark: CHANGES (new).

**OC-85**
- Given: a review call that ends in an error (no marked comment, an unreadable or second marked one, a timeout) while a
  not ready answer or an open blocker of the review login stands, marked or not.
- Then: the call ends as a not ready review with the standing blockers and no error: `fanin/review` is a failure on the
  head, the ledger takes the blockers and the worker is nudged. A not ready without a readable open blocker, marked ones
  included, counts as a must-fix blocker too. The cause is logged (`review.HeldPosted`).
- Then: each blocker of such a held review has an ID of its own, `fanind-held-<hash>-<n>`, so nothing the owner accepted
  before covers it. Only one that the ledger blocker of its ID neither settles nor weakens keeps it: that one stands or
  is done there, and its class there is no weaker. An accepted one, an open follow-up or a weaker class there gets a
  `fanind-held-` ID; the ledger never raises a class.
- Then: a comment that names no readable blocker and is edited to another objection on the same head gets another ID, and
  no held blocker gets an ID that is accepted or done in the ledger. So the new objection blocks.
- Then: a finished review gives such an ID to a standing blocker it takes from a comment without the marker, a remembered
  one, or one of several with the marker, when the ledger knows its ID and it does not stand there. So an acceptance older
  than that comment covers none of them either.
- Then: a finished not ready review drops no not ready answer read before it that names no readable open blocker: a
  must-fix blocker with such an ID stands for it, as in a held review. An open blocker of such a comment under the ID of a
  done ledger blocker of no weaker class opens that one again, also when the comment lists it as a follow-up.
- Then: a held review is no round: the round counts of the ledger and of the blockers-only prompt (OC-48) stay, and its
  `review_result` detail says so (`sched.HeldDetail`). The next review covers the whole PR: it is no incremental one (OC-16), its prompt
  has no late-finding rule, and none of its blockers is demoted to a follow-up (OC-24); its prompt says that no finished
  review of the last reviewed head is kept (`review.UnfinishedNote`). The same holds when the kept review is
  unreadable or of another head than the last reviewed one, and for every whole review after a skipped or carried
  head. Only a review of the new part after a carried base merge (OC-86) builds on the text of the review that ran
  before the carry.
- Then: when even that was not possible (the first run timed out, the status or a read failed, a push cancelled the
  review, fanind stopped), the next call on the same head holds every comment of the review login that held the head back
  since the first call began. One that was read stays as it was read, also when it was edited or deleted since. It is
  named in the prompt, and no ready passes over it: only a not ready follows. An unreadable memory starts no run.
- Then: each head has its own memory, which a review of another head leaves alone, and which ends with a posted verdict on
  its head. From then on the ledger holds the blockers (OC-24).
- Source: six guard checks of PR #1053. Test: `internal/sched/review_held_test.go`, `internal/review/hold_test.go`,
  `internal/review/hold_edit_test.go`, `internal/review/marker_held_test.go`. Mark: CHANGES (new).

**OC-86**
- Given: fanin's review of head R was ready, and the PR moved on to head H, which R is an ancestor of, with commits of
  its own and merges of the base.
- Then: the run reads only the new part: the task's own commits (`git log -p --first-parent --diff-merges=off
  --reverse R..H`); every merge of the base between them is clean (OC-87) and adds nothing to it. The prompt carries
  R's review text as fanind kept it (OC-83; when R is a carried base merge, the text of the ready review it carried)
  and the new part, and asks for a verdict on the PR at H under the same
  blocking rule and ledger, checking that the new part does not break what the earlier review relied on. With an open
  ledger blocker the prompt keeps the late-finding rule and neither says that the last review did not finish nor
  orders the diff since R; the run's blockers keep their own `in_fix_diff`. H still gets its own `fanin/review`.
- Source: owner task fanin-1885 (about 400 whole reviews after ready ones in three days, 22 % of those after own
  commits found something). Test: `internal/review/newpart_test.go`, `internal/review/newpart_integration_test.go`.
  Mark: CHANGES (new).

**OC-87**
- Given: as OC-86.
- Then: the new part is read only when everything it builds on is recorded and proven; anything missing or unproven
  reads the whole PR instead, and the result names why. What it builds on is every review that ran from the newest
  whole review up to R (fix diffs and new parts between them included), and the carried base merges among them: a
  carry sets no decisions baseline and does not count, but it records the merged base commit as its merge base and
  its base branch, and both are checked; a carry must stand on the head of the review or carry just before it. So the
  whole PR is read when: a carry recorded no earlier head or carried an older ready head (the branch was reset to it); no finished
  ready review text is kept of R or, when R was carried, of the review that ran before it; no whole review is on
  record; one of those reviews has no decisions key, base branch or merge base recorded, saw another base branch or
  other `## Decisions (self)` items than the PR has now (a fix diff or carry between them launders neither), or its
  merge base is no longer an ancestor of the base (the base was rewritten under the same name); two reviews of a part
  (new part or fix diff) already followed the newest whole one (every third review is whole; a fix diff, also a run
  told to read only the diff since a not-ready head, does not reset the count, a carry or skip does not count); a head skipped by `review_skip_paths` lies after the review that ran,
  up to R (also with a carry between them); R is no ancestor of H, or the head W of the newest whole review is no ancestor of R
  (rewritten); the first-parent chain from H does not reach W through R or holds an octopus merge; a merge since W
  (also one under a fix diff or a carry before R) merged a branch that is not the base or is not clean. A merge of PR
  side P and base side B is clean only when, read from trees and blob ids with renames as both names, it has one
  merge base M, no path changed in both M..P and M..B, and the merge commit holds B's mode and blob where M..B
  changed a path and P's everywhere else; so a file both sides changed (also far apart, binary, `-merge`, or merged
  by `merge=union` or a custom driver), a hand edit in the merge, a base file git moved into a directory the PR
  renamed, or two merge bases read the whole PR, while a merge of disjoint files stays a review of the new part, and
  no setting, attribute or driver of the clone changes that; the new part is empty, touches a protected, workflow, guard, migration or owner
  path (or the owner list), has over 400 changed lines or over half of the PR's own diff, or holds a binary file (a `-` in
  numstat, also through a base `.gitattributes`); or a git call fails or answers unreadably. Such a run is not told to
  read only the diff since R.
- Then: a submodule bump is in the new part even when `.gitmodules` or `diff.ignoreSubmodules` says `ignore = all`.
- Source: as OC-86. Test: `internal/review/newpart_test.go`, `internal/review/newpart_integration_test.go`,
  `internal/review/diffonly_integration_test.go`.
  Mark: CHANGES (new).

**OC-88**
- Given: any posted review.
- Then: its result names what it read (`whole`, `fix_diff`, `new_part`, `carried`, `skipped`); a run told to review
  only the diff since a not-ready head (a delta note with an open ledger blocker after a finished review) is
  `fix_diff` with that head as the earlier one, never `whole`, so it counts toward the third review and sets no
  baseline of a new part (OC-87). Its result also names the earlier head, the
  key of the PR's decisions, the PR's base branch, the merge base it read the PR from and the fallback; a merge base
  git cannot name is an error, never a review that records none. The `review_result` event and the restart file keep them, fanind reads
  them back as the task's review history (without held reviews, OC-85), and the review's token row names the kind in
  its label.
- Source: as OC-86. Test: `internal/review/newpart_test.go`, `internal/review/diffonly_test.go`,
  `internal/sched/attrs_test.go`,
  `cmd/fanind/review_round_test.go`. Mark: CHANGES (new).
