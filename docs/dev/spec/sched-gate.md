# Scheduler: gate control

PR tasks, the PR head trigger, the review run, the broken gate and the forge CI outage (component `GateControl`). Index and shared context: [sched](sched.md).

## PR tasks (GH-7 to GH-16, GT-7, GT-8, OC-7, OC-8, CF-1 to CF-3)

A PR task (the default shape) ends by the result its run reports. `issue`, `nothing` and `blocked` end it as an
analysis does; any other kind but `done_pr` goes to the owner as blocked (`reported <kind> without a PR`). A
`nothing` whose reason names none of the task's subject words (an owner task's title without `follow-up: `, else
the picked hint; words of 4 letters or more, generic ones aside) still ends the task idle, but logs a warning and a
`nothing_off_topic` event naming the subject (OC-46). A
`pushed` report from a worker that opens its own PR (the `worker` template) is nudged first (GH-16): while the task
has had fewer than `PushedNudges` (1) `nudge-pushed`, the run goes back to `working` with its stall and timeout
timers armed and gets `nudge-pushed` (open the PR, report `done_pr`); the next `pushed` goes to the owner.

On `done_pr` fanind first pushes what the worker left behind (GH-100): off the loop it counts the commits of the run's
worktree that no `origin` ref has and pushes them to the run's branch, never forced and without committing uncommitted
files. The PR is read only after that push, so the gate judges the head the worker finished. A forge that still shows
the head from before the push is read again on the `head_retry` timer (`gate.MaxReadErrors` reads, then the owner is
asked); the old head is never gated for it. The old head is the one gated before or, on a task never gated, the first
other head the forge shows. Any newer head is taken, and once the forge moved past the old head no later head is
refused, so a worker nudged before the gate (PH-10) can push and report again.

A push that origin refuses because it has another head (non-fast-forward) may have raced the worker's own push, so
fanind asks origin for the branch head. When that is the worktree's `HEAD`, the worker has pushed and the task goes on as
after a push of fanind's own. When it differs, or origin cannot be read, no gate starts and nobody is asked yet: the
whole step runs again on the `head_retry` timer, with the same doubling wait and the same count as the head reads above
(`gate.MaxReadErrors` tries in all). A push that landed meanwhile leaves nothing to push; fanind then asks
origin again and the gate starts on the head origin has now, which may be newer than the worktree's `HEAD` at the
refusal. The head origin had at the refusal counts as the head from before the push, so it is not gated when the forge
still shows it, unless origin is still at it once nothing is left to push: then it holds the worktree's commits. The push is never
forced and nothing is rebased. The last refused try asks the owner as below; when origin could not be read, the question
names that error too.

Any other scan or push that fails, and the last refused try, starts no gate and never counts as nothing
unpushed: the task goes to `needs_owner` with one question, `unpushed commits of #<n>: <git error>`, whose `retry gate`
pushes again; the run stays `reported` and its worker open. A task that ended while git ran starts nothing. A run
without an open worktree (opencode) has nothing to push.

Then the PR is read once (the head check, GH-14). It goes to the owner as blocked, never gated, when:

- it heads the base branch, or no branch: `#<n> heads the base branch <base>; push a feature branch …`;
- the task names a `pr` or `branch` and the PR is another or heads another (GH-15): `#<n> is not the task's PR
  #<pr>`, `#<n> heads <head>, not the task's branch <branch>`;
- another live task's latest run has that branch or reported that PR: `#<n> is claimed by task <id>`.

The GH-15 case with an unclaimed head asks the owner instead (GH-64): the `task_state` carries `adopt_branch` and
`adopt_pr`, and the `stuck` question offers `adopt branch <head>` (sets the task's branch and PR and the run's branch,
appends `gate_retried`), `close PR, keep branch` (resume; the owner closes the PR on the forge) and `cancel`, never
`retry gate`; `AutoAnswer` refuses it.

A run takes the PR's head as its branch, even when the worker opened the PR from a branch other than the one it was
given (GH-31); the task then continues on that branch, so the next worktree is prepared on it (SP-17), unless it already
names one. A report on a head that is still red ends here (see [A report on an unmoved red head](#a-report-on-an-unmoved-red-head-gh-109-to-gh-111)). `Deps.Hygiene` then repairs the PR's title and a behind base
(PH-1 to PH-24, see [gate](gate.md#pr-hygiene-scenarios-ph-1-to-ph-24)) and reads the PR again when it changed;
a repair that fails goes to the owner as `PR hygiene #<n>: …` and never gates. `Deps.Scopes` then posts `fanin/scope` on the head from the task's
`allowed_paths` (SC-2, see [gate](gate.md#task-scope-scenarios-sc-1-sc-2)); the read's checks take its result, so
a file outside the scope is RED, CI. A scope that cannot be posted goes to the owner as
`ERROR #<n>: fanin/scope not posted: …` and never gates. The gate then starts from that same read and runs on its timers as for
an analysis. A final answer decides:

| Verdict | Then |
|---|---|
| GitHub `GREEN` | `green #<n>: GREEN <title> (auto)` and the merge starts without the owner |
| Gitea `GREEN docs` | the same with `(docs-only, auto)` |
| Gitea `GREEN code` | `ready #<n>: …; changes more than docs, the owner's go merges` |
| Gitea `NOCI` | `ready #<n>: …; no CI, the owner's go merges` |
| opencode `GREEN` | auto with `(opencode, auto)`; with `oc_merge: manual` ready with `oc_merge manual, …` |
| RED, CI, only on the checks of an active ci hold | parked on the hold before any nudge (`parkOnHold`, GH-49): no nudge, no fix round, no diagnosis; see Parked on a ci hold |
| RED, CI | `nudge-fix` with the digest (≤ 4 KB, GH-21) of the failed CI log from `Deps.FailLog`; its failing tests also go to the suspect-test table, each first read on the base head through `Deps.MainTests` (`CIMainTests`: green checks or a failed log that does not name it mean it passes; a pass skips the table and the fix task, prefixes the digest with a passes-on-main note and logs a `suspect_test` event with the head; an unreadable result queues as before and is warned about, GH-58), and a suspect fix task's prompt carries the same digest; a CI red whose test passed on main or on an earlier green head of a PR whose diff matches no `source_paths` is nondeterministic: it queues the fix task, pauses the PR on it and sends no nudge (TR-11); a go test timeout (GH-38) puts the hung tests in the digest's headline; the findings of its lint job (≤ `fix_lint_lines`, deduplicated by rule and message) follow with the instruction to fix them as their messages say, and a log fanind cannot read leaves the nudge as it was (GH-71); the fix round counts against `fix_rounds_per_run` |
| RED, conflict | one `nudge-conflict`, from the same fix budget; a further conflict is read again first: one that is gone, or a branch that already holds the base head, is gated again after `ReviewRepoll` (CF-5, CF-6), a confirmed one nudges again, never a pause for the owner (CF-2) |
| RED, no verify | fanin's verify of the head in the background (`LeaseVerify`, see verify.md), up to `VerifyAttempts` failed runs per head (a held project verify lock waits and counts none, VF-51); without `Deps.Verifier`, as RED (VF-10, VF-30) |
| RED, verify | `nudge-verify` with the findings and the evidence directory, from the fix budget; a `skill_broken` run nudges nobody: one maintenance task, the owner asked once (VF-11, VF-12) |
| RED, no review | fanin's review of the head (see Review run); without `Deps.Reviewer`, as RED, review |
| RED, review | `nudge-review` with the text fanind kept from the newest review (whole, Blockers first, then Findings, from `Deps.ReviewText`; the gate's reasons when it is unreadable), up to 3 per run (`review_nudges`, not the fix budget); the next pauses the task, its detail listing the open blockers |
| RED, closed or timed out | blocked to the owner |
| RED, unposted | broken gate: the project stops (see Broken gate) |
| RED, behind | `nudge-fix` whose hint asks to merge the base and push, from the fix budget; no hold (GH-59) |
| RED, never started | blocked to the owner for this PR only, like a timeout: `needs_owner`, no hold, the project's other tasks go on (GH-59) |
| RED, forge outage | merges of the project held until the forge reports operational (see Forge CI outage) |

Auto-merge is the default (MG-13): a project merges on GREEN without the owner. GREEN already means CI, a ready review
newer than the head and no guard loosening (QL-6); the verify stage joins it once enabled (VF-10). A Gitea project
with `quality.mirror` gets plain `GREEN` from the mirror run on its head (GT-11), so it takes the GitHub row;
without `quality.mirror` the Gitea rows `GREEN code` and `NOCI` stay ready for the go. The owner's go stays for
three cases: a release PR (`IsReleaseBranch`: the run's head branch matches `release-please--branches--*` or `merge.release_branches`, never the title; the verdict
reads `ready #<n>: …; release PR, the owner's go merges`, also under `merge.auto_paths`), a guard loosening (RED,
cause `owner`) and a project with `merge.policy: go`.

Under `merge.policy: go` (MG-12) every verdict that the table merges on its own becomes `ready #<n>: <result>;
merge.policy go, the owner's go merges` instead, with the pre-go check run first. With `merge.auto_paths` set,
the gate also reads the PR's changed files: when all match, the PR merges with `(merge.auto_paths, auto)`; an
unreadable list goes to the owner as `file list #<n>: <error>` and never merges. The loop keeps the head of each
ready verdict under `go` (`gate.Result.Head`), and the owner's go is bound to it.

A green PR that delivers a mockup never merges before a human approves it (MG-13). A run delivers one when its result
text names a `.html` path or its task is labelled `design` (`MockupLabel`). `gatedPR` then moves the task to
`needs_owner` with a `mockup` question `approve mockup <path>?` and disarms its timers, and merges nothing; tasks
queued `--after` it stay blocked. The approval is the answered `approve` of a `mockup` question bound to the run:
the owner's `approve` gates the PR again and the merge rules above apply. `request changes` prompts the same run's
worker with the owner's text; its next result asks again. `reject` cancels the task.

A RED with more than one cause (`gate.Result.Also`: a conflict, failed checks, a review that is not ready) gets
one nudge (GH-17): the nudge of its first cause, as in the table, with every reason as `HINT`, the kept review
text when a review is among them and the failed CI log's digest when CI is. It counts as one fix round against
`fix_rounds_per_run` and uses up no review nudge; a conflict among them still uses the task's conflict nudge.

The gate names the cause of a RED (`gate.Result.Cause`). A red that comes after the task gated longer than the
cache TTL, on a run with a large context, is not nudged into the cold session but handed over to a fresh run with
the nudge as its first instruction ([cold gate wake](worker-lifecycle.md#cold-gate-wake-aw-64), AW-64); the
counts below are the same. A nudge moves the run back to `working` and the task to
`running` with the verdict as detail, arms the stall and timeout timers again and sends the gate's reasons as
`HINT`. A fix round past `fix_rounds_per_run` hands the run over, or pauses the task once `max_runs_per_task` runs
are used (see Budgets). With an `effort_ladder` on the worker kind, the run's first red first sends `/effort <ladder[1]>`
to the warm session (a `worker_nudged` event `kind=effort`, ledger label `fix-N/<level>`, AW-58); a red after that hands the run
over at once. A paused review reads `paused <agent>: #<n> RED <reasons>; review nudges
spent: 3 of 3`; a conflict pauses only through the spent fix budget.

A review nudge opens with one checklist of every open blocking blocker (must-fix, critical, description) of the PR's
ledger, across all rounds, never a follow-up, then the kept text of the latest review (OC-47). A review nudge is at most one per review text and PR head of a run (`ReviewRepoll`, `ReviewRepolls`): the same pair
again sends and counts nothing, the task keeps gating on a `gate_poll` timer and pauses after 20 reads without news. The
memory is the loop's, so a restart may send one extra nudge. Before a review nudge the gate checks for a fresh review
of the unchanged head (`freshReviewTurn`): a failed computed fact that passes now, a fresh review still running, or one
that is still not ready, which pauses the task once; see [review](review.md#a-fresh-review-of-an-unchanged-head-scenarios-oc-63-to-oc-67).

A run that used `DiagnosisAfterFixRounds` (2) fix rounds and goes red again with a CI or conflict cause is not nudged
a third time: it is handed over once to a diagnosis run on the project's `model_rules.upgrade` model (AW-39), whose
handover asks for the root cause first. It needs an upgrade model that differs from the task's model, a Claude
worker and a run left under `max_runs_per_task`; a task that left a weak project kind has no upgrade model (MC-20),
here or for the arbiter. The `worker_nudged` event with the detail `diagnosis` marks the
task's one use; later runs take the task's stored model again.

Red-cause breaker (GH-33): a CI red whose red cause equals that of the task's previous red CI verdict is
not nudged. The cause key lists the sorted failed checks, each with its failing step and normalised first error line
read from the failed CI log (`digest.Job.FirstError`); the gate verdict stores it in `cause`, and a check or a
verdict without it keeps the plain check name. The first repeat starts the diagnosis run above with the failure in its handover and records
`breaker_opened` (`diagnosis: <checks>`); a further repeat, or a repeat the diagnosis run cannot start for, records
`breaker_opened` (`paused: <checks>`) and asks the owner, never auto-answered, with `resume` recommended. Another
cause nudges as usual.

Before that pause the breaker looks for open fixes of the red (GH-101, `parkRedOnFix`): when each failing test of the
failed log (reduced to its top-level name, `model.TestName`) is covered by an open fix-lane task, by the tests of its
recorded fix cause or by the name as a whole word in its title or text, the task is parked behind those tasks with
`parkBehindFix`, as in [blocked reasons](sched-tasks.md#blocked-reasons-br-1-to-br-8) (BR-15, BR-16), and records no
`breaker_opened`. A test counts for the first open lane task that covers it; duplicates cover nothing, they end with their
original. A red that may hold more than the named tests is never covered: a failed job without a test name, an
unreadable log, or a list as long as `digest.MaxTests`. The log is that of one workflow run, so each failed check of the
verdict (`gate.Result.Failed`) must also be a job in it (`holdsChecks`): a check without a job there, or one name that
failed in two workflows, asks the owner. A log cut to `forge.FailLogMax` starts with `digest.CutMark`, which sets
`Digest.Cut`, and asks too. The diagnosis run still comes first.

Runaway runs (AW-40, AW-41): before a handover or a continuation starts a run, the scheduler compares the lead of the
task's last `RunawayRepeats` (2) runs: the first worker question of a run (`tool`, `transcript` or `dialog`), else its
`blocked` text, folded by case and whitespace. Equal non-empty leads start no run: the task is paused with the detail
`runaway: ...` and the owner gets one stuck question naming the lead with `cancel` and `redirect` (free text, required).
A redirect queues the task with the text as its `task_resumed` reason, which the next handover carries; runs up to the
one the question names no longer count.

### A report on an unmoved red head (GH-109 to GH-111)

A gate turn on a head that did not move can only repeat its result. So before hygiene, scope and gate, `unmovedReport`
looks at a `done_pr` on the `gated_head` of a run that was put to work after the last gate start:

- **Still open** is a check of the newest red CI verdict that the PR read just now still shows finished and red, and
  fanind's newest review of the head when it is not ready and came before the last message to the worker.
- **First report** of a run on a head: the run goes back to `working` with `nudge-no-push`. No fix round and no review nudge is
  counted, because the worker got no new finding. The `head` on the `worker_nudged` event is the memory, so it survives a
  restart and holds per run and head.
- **A stop** with the stored `done_pr` counts as a report (AW-57), but not while the answer to the report is still being
  prepared (`watch.unanswered`): reading the CI log takes seconds, and the turn that reported ends meanwhile.
- **Second report**: a stuck question with what is open and the worker's last output, no gate turn. It recommends
  `resume` for a review; a CI red takes the recommendation of `askRepeatedRed`.

The check runs before hygiene, so fanind's own base merge does not move the head and start a new CI run for a worker that
changed nothing. A red the base has fixed meanwhile still gets through: the nudge says to merge the base and push.

A fix may need no push. An edited PR title or body therefore goes to the gate: the red CI verdict stores the fingerprint
of the text it was read with (`description`), the review stores its own (OC-30). Both are
compared with the PR read of the report, not with a second read. Any edit counts, as fanind cannot know which checks
read the text. An edit that fixes nothing costs one gate turn, and its verdict stores the new fingerprint. The gate
also keeps every case where it decides something else: ci holds (GH-49), a fresh run's red that the base has too (GH-32), a
fact that passes now, accepted or disputed blockers, a red scope. A review posted by someone else than fanind is not looked
at; the gate re-reads it as in GH-10.

### Failure triage

Failure triage (TR-1 to TR-9; idea adopted from herdr-spec-kit's triage skill): a CI or verify red that would end in
a failure handover (the run used `DiagnosisAfterFixRounds` fix rounds, its next fix round spends
`fix_rounds_per_run`, or its red cause repeats as in GH-33) first gets one triage of the run, when `Deps.Triage` is
set. The triage is a headless run (`internal/triage`) on the picker model (`roles.picker.model`, else
`picker.model`) in the project directory, read-only (`Read`, `Glob`, `Grep`), capped at `triage.MaxTurns` (8) turns
and `triage.DefaultTimeout` (5 min), under a `triage` lease. Its prompt carries the task text, the red and the red
cause key (failing step and first error). Its last line must be `TRIAGE <class>: <diagnosis>`; its tokens are fix
usage labelled `triage`. While it runs, a red of the task waits for it; a run is triaged once.

The cause key's first error skips nix progress lines (`copying path`, `building`, download sizes) and, when the first error
line is the `make: ***` or `##[error]` terminator, is the last non-progress line before it (TR-7); only a real fetch
error (`unable to download`, an HTTP error) reads as an environment cause.

The failed log is read per failed job through the jobs logs API, so a finished failed job is readable while sibling
jobs of the run still run; the run-level `--log-failed` is never the only source. A Playwright failure (the `N) [project] › file:line › name`
or `✘` line, then its `Error:` line and expect diff) is the job's first error, before any generic stderr noise such
as a Fontconfig warning, and its spec file counts as a failing test file (TR-8). Before the triage run starts, fanind
reads that digest: an unreadable log is class `failed` with the diagnosis `logs unreadable: <reason>`, never
`environment` (TR-9); a deterministic red of tests or lint inside the task's own `allowed_paths` is class `capability`
with the diagnosis `the task's own test fails: <step>: <first error>`, so the run resumes with the extracted failure
and no triage run is spent. Both decisions are recorded in the PR's `## Decisions (self)`.

| Class | What follows |
|---|---|
| `brief`, `environment` | No new run: `needs_owner` with `blocked <agent>: triage <class>: <diagnosis>; evidence: <cause>; recommended: <fix>, then resume`; the stuck question recommends `resume`. |
| `flaky` | Nothing is rerun, not even to classify or gather data: the task stays red and only a new head can turn its gate green ([gate](gate.md#a-red-head-stays-red-scenarios-gh-83)). fanind queues one high-priority fix lane task `fix(test): red outside the diff: <suspect>` (the digest's first failing test, else the failed checks, else `fanin/verify`; an open task naming it or a lane task fixing it is named instead, CH-39). Its text names the task, run, PR, red head, red cause, the count of red reads of that head and the diagnosis, then the CI log digest, which lists each failed step's `-test.shuffle` seeds. The suspect is recorded for the run with that fix task. The red path then goes on as for `capability`, and the fix nudge of each red on that head ends with `triage flaky: <diagnosis>; fix task <id> queued for <suspect>; the red stands on head <H> until a new head`, so the worker knows the red stands. |
| `capability` | Today's path (diagnosis run, breaker, fix nudge or `fix_budget` rollover). A handover of the run carries `Triage (capability): <diagnosis>` as an open item, and its reason starts with `triage capability: `. The breaker then compares the red with the one before the triaged head, as without the triage. |
| `failed` | A failed or timed-out run, junk, an unknown class or a lease an earlier fanind left: today's path, unchanged. Never a pass. |

A new fix task of a red base branch gets a `fix_origin` event (UI-30): the `head` attr is the red commit, the `pr` attr the
PR number its headline ends with (`BranchHead.Title`, GitHub only), and the detail `fixes red <base> after #<pr>`, or
`fixes red <base> at <short sha>` without a PR number.

The triage request carries the task's decisions the worker recorded with `fanin_decide` (question, chosen option, why),
and the prompt says a choice listed there is never owner-only: such a red is never class `brief` for that choice and
goes to the worker as a fix nudge (TR-10). A description-only red does not pin its head
([gate](gate.md#a-red-head-stays-red-scenarios-gh-83), GH-93).

Each outcome appends a `triaged` event of the run with the class in `triage_class`, the red head in `head` and the
diagnosis as detail; the snapshot's and task read's `task.triage` is the latest class.

A ready PR waits gating for the owner's go. A red re-gate under the merge (see Merge) takes the same nudges; the
go stands, so a ready PR after the fix merges without a new go; a conflict there is CF-3. A re-gate that finds a
head without a review that fanin has not reviewed starts fanin's review as the gate turn does and nudges nobody;
the go stands, so a ready review merges and a not ready one sends its blockers (OC-41). A re-gate whose
`no_review` is older than the end of fanin's review of that head is dropped and the gate reads again, as in a gate
turn (OC-15, [sched-merge](sched-merge.md)). Under `merge.policy:
go` a go stands only for its own head: a ready verdict for another head drops it and waits for a new go, unless fanind's own
pure catch-ups lie between ([MG-43](sched-merge.md#the-gated-question-and-its-go-mg-15-mg-16-mg-34)).

While a PR waits for the go, its base may move so that the two conflict (CF-7, `ready_conflict.go`). The head read below
brings the mergeable state. `CONFLICTING` is read once more off the loop with the checks of CF-5 and CF-6
(`rereadConflict`). A confirmed conflict replaces the ready verdict by a pending one with reason `conflict` and the attr
`base_conflict`, and closes the `gated` question, in one transaction, and a gate turn starts from that read, so the
conflict takes the red path above with its budget. The same transaction stores the loop state without the ready, asked
and go heads and with a fresh gate state, so a restart right after it reads the gate and the nudge follows. Until that
turn's verdict `Tx.LeftForConflict` refuses a go with the reason; a go recorded just before the conflict verdict and not
yet applied ends with `go_ended` (`goOvertaken`). These two and `fanin why` read the attr `base_conflict`, not the
reason, which series, reserve and clash reds share. The new head needs a new go (MG-34). A PR that is only behind its
base is left alone: a catch-up would move the head under the owner, and the merge catches up anyway.

A step that hit a forge rate limit starts again by itself at the reset plus `gate.RateLimitMargin` (GH-106). The task
and run are read anew to pick the timer:

- task `gating`: `gate_retry`, the gate reads again;
- task `running`, its run reported `done_pr` or `blocked`: `head_retry`;
- task `running`, run not reported: no timer, only the event, since the next report reads the forge anyway;
- any other state: nothing is deferred and the owner is asked.

On `head_retry` a `done_pr` run has its head read again. If the owner answered its scope question with leave as is,
the PR is gated with `fanin/scope` red instead, and the scope is not weighed again (SC-6). A `blocked` run is weighed against the scope again only when
the task's newest `forge_rate_limited` event is newer than its newest `result_reported`; otherwise the timer is
dropped. A widened scope that could not be posted on a `gating` task is posted on the `gate_retry` before the gate
reads, and the gate reads at once after it (the mark is loop state: after a restart the gate reads the old status).

A merge whose re-gate or restart check hits a limit is over (GH-107): the task goes back to `gating` without a merge,
neither in memory nor in the store, and the normal gate turn after the reset decides anew. So the gate, the merge rule,
the release rule, the holds and the config of that moment apply, after a restart during the wait too, and nothing merges
without a new verdict of the current head. A go given for a head still merges on a green for that head. A merge a restart
had cut off keeps no go without a head.

The forge may have merged such a cut-off merge already. The unconfirmed merge is noted on a `forge_rate_limited` event
(attr `cut_merge`: `own` or `outside`, attr `pr`). The note starts nothing. When the gate turn reads that PR as closed and
the forge shows it merged, it ends through the merge path, so the post-merge hook runs once
([merge](sched-merge.md)); without the note a merge outside fanind runs no hook, as before.

## PR head trigger (GH-39 to GH-43)

The gate also starts on a new PR head without a worker report. fanind reads the head of a PR task that is
`gating`, or `running` with a known PR (a `done_pr` result of an earlier run, and a latest run that works, stalls or
was reported by a head move). Two triggers read it: a forge `push` webhook for the PR's branch (`sched.HeadSeen`,
see [intake](intake.md#webhooks)) and each reconcile pass (`ReconcileEvery`) as the fallback. A task with a head
read or a gate read in flight is read by the next pass.

- head = `gated_head`: nothing, unless the PR waits for the owner's go (a ready verdict for that head, no merge, hold or
  gate step in flight). Then its mergeable state counts (CF-7): `CONFLICTING` goes the way described above, `UNKNOWN` is
  logged and the next read decides. After each merge fanind did in a project (`mergeDone`) the PRs that wait for the go
  there are read at once (`readWaiting`); there is no loop of its own, and the GitHub client's PR view cache serves the
  second read within `pr_view_ttl`, so there the CF-6 check of the branch is what confirms the conflict. Only PR tasks
  are read: an analysis PR has no head read.
- head ≠ `gated_head`, task `running`: as if `done_pr` had come. The run moves to `reported` (detail `PR head
  moved`) with its stall and timeout timers disarmed, then the head check, hygiene and scope run as for `done_pr`
  and the gate starts on that head.
- the same, but the working run did not push that head (GH-105): the run stays `working` with its timers, gets one
  `nudge-head-moved`, and the gate starts on the head the same way. fanind knows it from the head origin had for the
  branch before the run's worker started (`BranchWork.RemoteHead`, follow-up runs only), stored as `head` on the
  `run_state` event that sets the run working. An unread one is logged, and every head then counts as the run's push. A
  red verdict nudges the run even after a wait past the cache TTL, a green one merges and ends the run `succeeded`.
- the way to the gate ends without a gate start (GH-104): the next pass starts it again. While a step is in flight
  (`headStep`) or a `head_retry` timer is armed it goes on by itself. After a scope widening `gateReposted` starts the gate
  also for a run a head move brought there, which has no `done_pr`. A worker sent back for a broken PR rule is waited for.
  A `head_retry` that fires while the run is still at work reads the head again and keeps the outage count of PH-15.
- a newer head comes while a step of the older one is in flight (GH-104): fanind keeps it as the task's newer head and
  does not start the older head's gate, because a `gating` task takes a new head without a scope check. When the last step
  ended, the PR is read again and that head goes through hygiene and scope to its own gate. Two turns never run side by
  side. The head of fanind's own base merge replaces the turn's head and is not newer.
- head ≠ `gated_head` on a carried gate (GH-105): the gate started while the run was at work, so the run may push heads
  whose scope nobody checked. The old head's gate wait and reviews end, the task goes back to `running` (`PR head
  moved`), and the head goes through hygiene and scope like any new head of a running task. The gate counts as carried
  while the run is at work and, after its `done_pr`, as long as the task's last `gate_started` event is older than the
  run's move to `reported`. A final gate answer for another head than the gated one is dropped and the PR read again
  (`uncheckedHead`), and a merge of a carried gate binds only to its gated head (`checkedHead`), else it ends as a moved
  head. While fanind catches the branch up, the head waits for a later read. A base merge fanind made keeps the run
  `working`.
- head ≠ `gated_head` on a carried gate, but the head only adds base merges fanind made itself (MG-56, `head_gating.go`):
  the task stays `gating` and is gated again on the new head, so it keeps its place in the
  [merge line](sched-merge.md#merge-line-mg-44-to-mg-50).
  - *Record.* Every base merge fanind makes and the forge names appends a `base_merged` event with the head before (`from`)
    and the merge commit (`head`), so the answer is the same after the catch-up has ended and after a restart. A merge that
    was pushed before a later step of the same repair failed is recorded too; an update that found the base already in the
    branch made no merge and counts as a moved head. A merge the forge does not name (Gitea, a fork's PR on GitHub) is not
    recorded and its head counts as a push: it cannot be told from a base merge somebody else pushed.
  - *Proof.* fanind walks from the new head back to the gated one: each commit must be a recorded one and a pure merge of the
    base (MG-43).
  - *Checks.* The new head then gets the same checks as any other head of a carried gate, only without leaving `gating`: PR
    hygiene, with its rules and the duplicate file numbers (PH-10, PH-19), then `fanin/scope`, whose implied files are
    recorded as one decision (SC-24). When hygiene itself pushes another base merge, the PR is read again and that head is
    judged instead; when that hygiene failed after its push, the head keeps the place but a standing go does not cross it.
    During a drain nothing is judged; a later read takes the head.
    The one check not asked again is the claim (GH-15, GH-64): the head stays on the branch that was claimed before.
  - *Else.* Anything else leaves the gate as above: another commit, a merge somebody else made, a merge that cannot be
    read, a hygiene violation, a hygiene that failed or found the worktree in use, a scope that is not green or cannot be
    posted.
  - The `gate_started` event of such a turn has the attr `from` and leaves the gate carried, so a later push of the run
    still gets its own hygiene and scope check. An event that could not be stored is logged; after a restart that head
    counts as a push.
- head ≠ `gated_head`, any other task `gating`: the old head's gate wait ends and a fresh gate turn starts on the new head,
  unless a gate read, a merge or a hold is in flight; the next pass retries then.
- head unreadable (the gate reader or the PR read fails): `sched: PR head unreadable, no gate started` at error
  level; nothing starts and no verdict is recorded.
- an empty `gated_head` (a task gated before the column existed) takes the head read without a turn.

`gated_head` is set in the transaction of the `gate_started` event, survives a restart with the loop state and is
dropped when the task ends. This trigger is how a fix push after a nudge is gated again: the nudges ask for no
report (GH-60). A `done_pr` that comes after a head-triggered turn starts no second turn: the task is
already `gating` and its gate timers stay armed (GH-41).

### A review pause whose save moves the head (AW-65)

A pause on a review verdict (review nudges spent, a fresh review still not ready, a nudged review without news) stops
the worker and saves its work like any pause ([handover](handover.md), AW-51), but its run stays `reported` until
the save is recorded. fanind then asks `origin` itself for the branch head (`git ls-remote`, no tracking ref and no
cached PR view) and compares it with `gated_head`:

- another head: in the transaction of `work_saved` the task goes back to `running` with `gate_retried`, no question is
  asked, and the gate starts on the saved head the `done_pr` way, with no live worker (as after OC-69). The run and its
  `review_nudges` are kept, so a not-ready verdict on that head pauses again, now with the question. The worker is
  closed by then and nothing is saved twice, so each saved head is gated at most once.
- the same head, an unreadable head (named in `work_saved`) or a worker that cannot be stopped: the run ends
  `canceled` and the stuck question is asked as before.

While the forge still shows the reviewed head, the missing worker is no gap the reconcile pass repairs. A task or run
that moved on during the save is left alone. Pauses for another cause (wall time, budgets, environment) never gate
again. A restart during the save leaves the task paused with its reported run and asks the question.

## Review run (OC-3, concept D5)

A GitHub head whose checks are all green and that has no `fanin/review` status is RED with cause `no_review` and
the head (`gate.Result.Head`). For a PR or an analysis task the scheduler then starts `Deps.Reviewer` on that head
(fanind:
`review.Reviewer` with the project's `review_skill`, `review_model` and `review_timeout`, see
[`review.md`](review.md)) in the background:

- One run per task at a time; a gate read while it runs, or while the arbiter rules in the same lease, starts none
  (the catch-up before the review logs `ReviewLeaseWaits`); the lease's end reads the gate again (OC-80). The run
  takes no worker slot.
- Before the run starts, fanind catches the branch up (OC-21): with `Deps.Hygiene` set it merges `origin/<base>` into a
  behind branch and pushes it, in the background. A merge is a new head, so no review starts for the old one
  (`ReviewCatchUp`); a `gate_retry` due at once reads the PR, waits for CI on the merged head and reviews it. A
  conflict starts no review (`ReviewCatchUpConflict`, re-read after `gate.WatchInterval`); a failed catch-up asks
  the owner like PH-4. A head that is not behind is reviewed at once.
- With `gate.review_parallel` (the default, GitHub only) the review starts with the gate turn instead (GH-44): a
  gate turn that waits for CI on a head without a `fanin/review` status and not yet reviewed starts the run at once,
  and CI is waited for in parallel. GREEN needs both on the same head; a red check nudges `nudge-fix`, review
  blockers while CI runs nudge `nudge-review` (the gate's RED, GH-46), a red check and blockers of one head one
  nudge (GH-17). A nudge back to work, or a new head gated (GH-39), cancels the running review, never the arbiter
  (OC-80): its lease ends,
  its ctx is cancelled (`ReviewCancelled`), and its late result finds no lease and is dropped (`LeaseStaleLog`,
  GH-45, GH-47). No new review of the task starts until that result is back; then a gating task gets a
  `gate_retry` due at once, which reviews the current head. `false` keeps the serial order below (GH-48).
- The run checks on its own read that the PR still has that head (OC-13). If
  not (`review.ErrNotSettled`) it reviews nothing, counts no attempt and arms a `gate_retry` due after
  `gate.WatchInterval`; the gate reads the head again and reviews the head it finds.
- Every run ends with one log line and one event, both with the PR and the head (OC-14): `review_posted`
  (`sched: fanin review posted`), `review_timed_out` (a `headless.ErrTimeout`: `ReviewTimedOut`) or
  `review_failed` (`ReviewFailed`, or `ReviewWaits` when not settled); the last counted attempt logs
  `ReviewCapped`. The event detail reads `#<n> head <sha>`, with `: <error>` when the run failed.
- While the project's forge account is under a rate hold (GH-95) no review starts: no lease, no log line, a
  `gate_retry` due at the end of the hold. A run that fails with a forge rate limit, or fails for any reason while
  the hold is active, counts no attempt, posts no result and arms nothing but that `gate_retry` (GH-108); a failure
  after the hold ended counts as below. A usage limit of the model is handled first (GH-68). A rate limit on a queued
  task's fresh review (OC-64) starts the hold too. A queued task whose fresh review waits for the hold stays held:
  no worker starts until the hold ends and the review has run, also when that review ran and failed in the hold. Its
  `gate_retry` belongs to the queued task, not to the ended run: neither a run or task event read after the dispatch nor
  the reconcile pass disarms it, so the loop wakes at the end of the hold (`freshHoldTimer`).
- A review, a verify or the catch-up before them that fails on a forge network failure (`forge.Transient`, never a
  rate limit; GH-112) counts no attempt, posts no result and sets no hold: the task stays gating behind a
  `gate_retry`, 60 s, doubling, capped at `gate.NetworkBackoffMax` (`ForgeOutageRetry`). The three share one outage
  per task and head, held in memory (a restart starts it again). It counts failures in a row, so it ends when a review
  or a verify returns without error or fails for another cause, when a catch-up succeeds and no review or verify runs
  behind it, on a green gate read, on a new head, when the task ends, or when `gate.network_outage` is spent. A
  catch-up that succeeds before a run that then fails on the network keeps it. A spent outage asks the owner one question
  `forge unreachable since <HH:MM UTC>: <error>`, without a broken gate hold (GH-113). A verify that fails on a rate
  limit waits for the reset like a gate step (GH-106).
- After a run finished, its comments are read again after 10, 30 and 60 s (`github.MergeRetryDelays`) while the
  forge is unreachable, so a finished review is not paid for twice; when all reads fail, the wait above applies and
  a new review runs later. The opencode review reads once.
- Before the run starts, a `gate_retry` due after 60 s is armed, so a run cut short by a restart starts again.
- A posted verdict arms a `gate_retry` due at once: the gate reads the PR again and sees the new status.
- A failed run without a standing not ready answer (OC-85) posts nothing, logs `sched: fanin review failed, the next gate tick runs it again` with the error and
  arms a `gate_retry` due after 60 s; that read starts the review again. The task stays gating, nobody is nudged.
- Failed runs are counted per head (`ReviewAttempts`, 3): no comment, an unreadable verdict, a timeout or any other
  error; a forge network failure is not counted (above). The third failure on one head logs
  `sched: fanin review failed on every attempt, the owner gets the task`,
  arms no retry and stops the project as a broken gate (see Broken gate) with the cause
  `fanin review of head <sha> failed 3 of 3 times; review it by hand or post fanin/review on the head: <error>`.
  A new head, a posted verdict, the hand-over or a cancel starts the count again.
  The count and its head are part of the task's loop state, written with the review's end event, so a restart
  keeps them (SP-18).
- A new push is a new head without a status, so the next read starts a new run. A head fanin already reviewed
  that still reads `no_review` goes on as RED, review: one review per head (OC-15). Only a read that began after
  the review ended counts for that: an older one's `no_review` is dropped (`ReviewOutran`) and the gate reads
  again. A red or pending head is
  never `no_review`, so it starts none, and the PR hygiene runs before the first gate read.
- The run gets the head fanin reviewed last on the task (`since`, the loop state's review head, "" for none), so a
  fix push on a not-ready review can be reviewed on its own diff (OC-16, [`review.md`](review.md)).
- An owner `Accept as it is` on a blocker question gates the same head again without a second review, also when the
  worker is gone and nothing but follow-up blockers stands: the kept run is gated, no worker is queued (OC-69,
  [`review.md`](review.md)).

## Broken gate (GH-20)

A gate that cannot reach a verdict stops its project instead of freeing the slot for the next task. Two causes
count: the review run failed on every attempt on one head (`ReviewAttempts`), and a required check nobody posts
while a run of the head was active (RED `unposted`, see [`gate.md`](gate.md); one that never started with nothing
running is RED `never_started` or `behind`, scoped to its PR, GH-59), for a PR or an analysis task. A forge outage
during a review or verify is neither (GH-113). In one transaction the scheduler:

- sets a `stop` hold on the project with reason `broken gate #<n>: <cause>`, or reuses the project's active
  `stop` hold, so a second broken gate sets no second hold;
- moves the task to `needs_owner` with `ERROR #<n>: <cause>; new workers and merges held for all slots until
  'fanin hold lift <id>'` and asks the stuck question (OA-16), whose text carries that detail; without an owner
  channel the detail goes out as a note.

It logs `sched: the gate cannot reach a verdict, the project is held` with the PR and the hold. The task asks once:
it stays `needs_owner`, so no later tick asks again. The hold stops every fresh worker of the project, including
the ones the PR limits (CH-8) let through, and its merges, like a `stop_all` hook hold (MG-9); other
projects go on. Running workers go on. `fanin hold lift <id>` lifts it: the held merges start again and the next
step fills the free slots; the task itself waits for the owner's answer to its question.

A later gate of the same PR that is green (review included) lifts the hold by itself (GH-92): the scheduler lifts
the project's active `stop` hold whose reason starts `broken gate #<n>:` for that PR's number, with a
`hold_lifted` event ending in `a later gate of the PR is green`, and the merge goes on. A `stop` hold with any
other reason (set by the owner, a hook or another cause), or one of another PR, stays. When a second broken gate
reused the first one's hold, the hold keeps the first PR's number and lifts on that PR's green gate.

## Forge CI outage (GH-56)

A RED `forge_outage` (the head's runs ended in `startup_failure`) is the forge's fault, not the gate's. With
`Deps.Outages` set, the scheduler sets one `merge` hold on the project (reason `forge CI outage #<n>: <cause>`, or
reuses the active one), asks the owner nothing, arms the task's `forge_outage` timer at `gate.github.status_interval`
and logs `forge_outage` `held`. Workers keep starting. Each firing reads the status page off the loop
(`gate.github.status_url`, component `gate.github.status_component`): not operational or unreadable logs `degraded`
and polls again. Operational reruns the head's `startup_failure` runs once (`gh run rerun`), logs `rerun`, lifts the
hold, disarms the timer, logs `lifted` and reads the gate afresh. A `startup_failure` on the head already rerun logs
`persisted` and is a broken gate (GH-20). Without `Deps.Outages` the outage is a broken gate at once. The
reconciliation pass lifts an outage hold that no gating task polls for any more (the task was cancelled).

## Open

- The sandbox review takes its model from `review_model` only; the LLM policy's `cloud-fallback` model is not
  read by fanind yet.
