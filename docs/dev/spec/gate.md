# Gate spec

`internal/gate` reads a PR from its forge and answers GREEN, PENDING or RED with reasons, or an error. It decides
nudges, readies and waits, never the merge: fanin merges through `Deps.Merger` ([ADR-0014](../adr/0014-fanin-merges-green-prs-itself.md)). An unreadable
answer is an error wrapping `gate.ErrUnreadable`, never a verdict (SCENARIOS FP-6).

## Reads

`gate.Read(ctx, reader, target)` reads one PR once. The target names the forge kind, the repo, the PR number and
the base the PR must aim at. A target without repo or with a PR number below 1 is `forge.ErrInvalidRequest`
before any forge call; a worker's PR number goes through `forge.ParseNumber` first (GT-6).

## GitHub verdicts (SCENARIOS GH-1 to GH-5, GH-20, GH-24, GH-25, GH-27)

The review is a commit status `fanin/review` (`gate.ReviewContext`) on the PR head (concept D5): the forge reads
the head's checks only, so a review of an older head is no review. Only the newest `fanin/review` status counts;
its description carries the review's reasons. A ready one from before the review marker is no review and the head is
reviewed again ([review.md](review.md#whose-comment-is-the-review-scenarios-oc-82-to-oc-84), OC-84). Names below
`fanin/` count only as commit statuses: any workflow or app can name a check run so (`forge.Check.CheckRun`), so a check
run with such a name is a failed check in whatever state it is, and never that status (`gate.OwnChecks`, GH-114). Every other check is CI. The first rule that matches wins:

| Rule | Verdict |
|---|---|
| PR not open | RED `PR is MERGED, not OPEN` |
| `CONFLICTING` | RED `CONFLICTING`, failed checks and review reasons appended |
| A failed or cancelled check (any state but success, skipped or pending) | RED `failed: …`, review reasons appended |
| `Target.ReviewParallel` and a review on the head with a verdict that is not ready | RED `review: not ready: <description>`, cause `review`, while CI still runs (GH-46) |
| A check pending | PENDING `checks running` (without `Target.ReviewParallel` review findings wait until CI settles); `Result.Unposted` names the required checks nobody posted yet; `Result.Pending` names every pending check, in the reason and the log |
| A pending check outside `gate.required_checks` | PENDING `advisory checks pending` for `gate.github.advisory_wait` from its first sighting (no `max_waits` used), then the verdict as if it were absent, with `Result.Advisory` as a note (GH-23); without `required_checks` every check is required |
| No CI check | PENDING `no checks` |
| Mergeable not `MERGEABLE` | PENDING `mergeable UNKNOWN` |
| `Target.VerifyRequired`, CI green, no `fanin/verify` status on the head (or a pending one) | RED `no verify for head <sha>` or `verify has no verdict`, cause `no_verify`, `Result.Head` the head (VF-10) |
| `Target.VerifyRequired`, newest `fanin/verify` not success | RED `verify: failed[: <description>]`, cause `verify`; it comes before the review rule (VF-10) |
| No review on the head | RED `no review for head <sha>`, cause `no_review`, `Result.Head` the head |
| Review pending or skipped | RED `review has no verdict` |
| Review failed | RED `review: not ready: <description>` |
| Otherwise | GREEN `<title>` |

A GREEN GitHub verdict names the review that passed: `Result.Reviewer` is `fanin/review`. A Gitea verdict names
none.

Review reasons are appended only for a review on the head without a ready verdict; a head without a review adds
none: a missing review is no reason while CI still runs or failed. So one RED names everything a worker must fix on
that head (GH-17). A PR that cannot be read (GH-5), including a review status without a readable time, is an
error.

A required status nobody posted yet (GitHub's `EXPECTED`, which has no time) is read as a pending check with
`forge.Check.Expected` set (GH-20). It keeps the verdict PENDING like any running check, and the PENDING names it in
`Result.Unposted`. An expected `fanin/review` is no review.

Several runs of one check (workflow and name) on the head are reduced to one first (GH-24, GH-25, GH-26): the run
that completed last counts (`forge.Check.UpdatedAt`; a run in progress competes by `forge.Check.StartedAt`, GH-27), so a cancelled run superseded by a newer run, pending or finished, is ignored and
a cancelled run that is the latest on the head stays failed (a timeout or a manual cancel). Runs of an older head
are not in the rollup of the head and never count. A run without a start time (a queued one, a commit status) falls
back to: a cancelled run is dropped when another run exists, an unfinished run beats a finished one, then the
newest by time counts; a check whose only run is cancelled stays failed. The GitHub forge reduces the rollup when
it reads it (`forge.LatestPerCheck`), so the review evidence and every other reader see the latest run per check too.

## Queued, running and required checks (SCENARIOS GH-22)

`forge.Check.Queued` marks a pending check that waits for a runner: a GitHub check run whose status is not
`IN_PROGRESS`, a Gitea status `pending` (`running` runs). `Result.Queued` and `Result.Running` count the pending
checks of each phase with the age of the oldest (`Jobs.Oldest`, measured against `Target.Now`; zero when the forge
gave no time). The wait is `checks queued` when nothing runs, else `checks running`. `Result.String` appends both
counts to a PENDING.

`gate.required_checks` of the project reaches the gate as `Target.Required`. A name that is not among the head's
checks, or is `Expected`, is not started: it fills `Result.Unposted` and, when nothing else is pending, the wait
is `required checks not started`. The wait limits (`max_waits` on GitHub, `max_polls` on Gitea) then end RED
`unposted`.

On GitHub the required checks are also read from the forge (SCENARIOS GH-27): `forge.RequiredChecks` lists the
checks of the base branch's rulesets (`rules/branches/<b>`) and branch protection
(`branches/<b>/protection/required_status_checks`; a 404 there is no protection). `forges.For` puts them after
`gate.required_checks` in `Target.Required`, cached per project and base for 10 minutes. A failing read fails the
gate read like any unreadable answer. A required check not started while nothing else runs ends RED `never_started`
after `gate.github.required_wait` (default 15 m), not after `max_waits`: `required check <name> never started on
<sha>`, with `Result.Head` set; the pending result carries the head for it. At that point the watcher compares the
head with the base (`forge.BaseSync.BaseAhead`): a head that lacks base commits, such as a branch older than a CI
change, ends RED `behind` instead (`…; the head is <n> commits behind <base>: merge <base> into the branch and
push`). A reader without the compare or a compare that fails is an unreadable read, retried like one (GH-59). While a workflow run of the head is
queued or in progress (`forge.RunReader`, `gh run list --commit`), `required_wait` does not apply, whatever
the run's last update (GH-29). When nothing runs and runs of the head ended in `startup_failure`
(`RunState.StartupFailed`), the forge could not start them: the read ends RED `forge_outage` at once (`forge CI
outage: workflow run <id> ended in startup_failure on <sha>`, `Result.Head` set), never `unposted` (GH-56). A merge refused with
`forge.ErrMergePolicy` re-reads the gate once for that head; a second refusal on a green gate asks the owner.

## Quick green and all green (SCENARIOS GH-118, GH-119)

`gate.full_checks` lists the costly checks of a GitHub project; it reaches the gate as `Target.FullChecks`. Without it
nothing in this section applies and the fields below stay empty. With it the gate tells two answers apart:

| Answer | Holds when | Verdict | Good for |
|---|---|---|---|
| quick green | every check but the full checks is green by the rules above and the review is ready | PENDING `full checks not green: <names>` (`gate.WaitFull`), `Result.Head` the head | entering the merge line and taking the turn, never a merge |
| all green | quick green, and every full check has the state success on that head | GREEN `<title>` | the merge |

`Result.QuickGreen` and `Result.AllGreen` say which holds, `Result.FullMissing` names the full checks without a success
(for every verdict), and `Result.FullChecks` is the list the answer was read with. The existing green means all green,
so a caller that knows only `Verdict` merges nothing on quick green. A RED is never quick green, also when one of the
checks of the PR's content (series, reservation, learn, timing) made it RED.

**Reading a full check.** The latest run per workflow and name counts, as for every check. Only a success is green. A
full check that is skipped, neutral, absent, `EXPECTED` or pending is missing: it is set aside for quick green, holds no
advisory wait and never enters `Result.Unposted`, also when `gate.required_checks` or the branch protection lists it.
GitHub's conclusion `NEUTRAL` stays the state success for every other check, and `forge.Check.Neutral` marks it. A failed
or cancelled full check is RED with cause `ci`, like any other check. A name that several workflows post needs a success
from each. What cannot be read is an error, never a verdict. At least one check outside the list has to be on the head:
until a full check is green, a head without one is `no checks`.

**Waits.** The quick green wait uses the limits of pending checks (`gate.github.max_waits`) and then ends RED `timeout`,
never `unposted` or `never_started`. The timing check runs before a missing review and on all green, the
owner-path rules on all green only, as they do for a green verdict without the setting.

**`fanin/full`** (`gate.FullContext`) is fanin's own status about the full checks. With `gate.full_checks` set the gate
leaves it out: its success proves no check, its failure or absence holds nothing, it is no CI check, and a branch
protection that requires it does not make it a required check that has not started. Without the setting the gate reads
it like any other check, so a leftover requirement still shows as not started. A check run of that name is no status of
fanin's and stays a CI RED (GH-114).

**Gitea.** Only the GitHub gate reads full checks. The config refuses the key for a project on another forge, and
`gate.Read` answers such a target with `forge.ErrInvalidRequest`, so the setting is never silently ignored.

## Gitea verdicts (SCENARIOS GT-3 to GT-6)

All RED reasons are given together: the PR is not open, it aims at another base, `CONFLICTING`, failed checks. A
conflict thus wins over running checks. Without a RED reason: running checks are PENDING `checks running`, no
status is PENDING `no checks`, an unknown mergeable is PENDING. A `fanin/review` status is one more check here,
so a review still running keeps the gate PENDING. Otherwise the files decide: docs-only is
`GREEN docs`, anything else `GREEN code`.

A project with `quality.mirror` on Gitea is judged differently (GT-11, GT-12): `gate.Target.Mirror` runs the mirror on
the PR head and its result is the one CI check `fanin/mirror`, instead of the forge's statuses. Only the
`fanin/review` and `fanin/scope` statuses are read from the forge; `gate.Required` is not used. The verdict is then
the GitHub one (plain `GREEN`, `RED` with cause `ci`, `no_review` or `review`), so the PR merges like a GitHub
PR, and a red mirror adds `mirror log: <end of output>` to the reasons. A PR that is not open, aims at another base
or conflicts is RED without a mirror run. A mirror that cannot run (fetch, checkout, timeout) is an error wrapping
`ErrUnreadable`, never a verdict. fanind (`cmd/fanind/mirror.go`) fetches `refs/pull/<n>/head`, checks the head out
detached beside the checkout, runs the command with the push-verify timeout and removes the worktree; it keeps the
outcome per head, so the gate's polls run the mirror once per head.

An unreadable PR is an error. Unreadable statuses (`forge.ErrChecksUnreadable`) are PENDING
`statuses unreadable`; unreadable files are PENDING `files unreadable`; neither is ever GREEN.

## Verdict record (SCENARIOS UI-11)

The scheduler records each verdict it acts on as a `gate_verdict` event. The detail is the JSON of
`model.GateVerdict`, one line:

| Field | Content |
|---|---|
| `gate` | the forge kind that read the PR (`github`, `gitea`); `none` when fanind has no gate reader |
| `state` | `green`, `pending` (the gate was not read) or `red` |
| `ready` | true when the PR waits for the owner's go, false when it merges without the owner |
| `pr` | the PR number, above 0 |
| `repo` | the forge repo the gate read; empty without a gate reader |
| `head` | the head SHA the verdict is for |
| `summary` | the verdict text, such as `GREEN fix it; changes more than docs, the owner's go merges` |
| `reviewer` | the review that passed (`Result.Reviewer`); empty when none is known |
| `at` | when the scheduler recorded it |

`GateVerdict.Line()` is the one-line form that logs, the event stream and `fanin overview` show:
`ready #<n>: <summary>` or `green #<n>: <summary>`, the text these events carried before UI-11.

`model.ParseGateVerdict(detail, at)` reads both forms. A detail that starts with `{` is the JSON above. An old
`ready #<n>: <summary>` or `green #<n>: <summary>` line still parses (the store holds such events): gate, repo,
head and reviewer stay empty, `at` is the event's time, and the state is `green`, or `pending` for the gate-unread
note. Anything else is an error wrapping `model.ErrMalformedVerdict`, never a verdict: JSON that does not decode
or names an unknown field, a state outside the three, a PR below 1, or a line without a PR number.

## Gate phase (SCENARIOS GH-84 to GH-90, GH-120)

A gating task stays in the task state `gating`; what it waits on is its **gate phase**, a view the daemon computes and
every client shows as it is (`tasks[].gate` of the snapshot, see [ui](ui.md#gate-object-tasksgate)). No client derives
a phase.

**Conditions.** Each gate turn (`gateRead`, pending answers included) derives four conditions from the PR it read
(`gate.NewReading`):

| Condition | Values | From |
|---|---|---|
| up to date with the base | `up_to_date`, `behind` (with the commit count when the gate compared), `conflict`, `unknown` | `Mergeable` (`CONFLICTING` is `conflict`, `MERGEABLE` is `up_to_date`, anything else `unknown`); a `behind` red (`Result.Behind`) or a base merge fanind runs before the review or verify (`catchUpThen`) is `behind` |
| CI | `running` (n of m green and the open checks), `green`, `red` (the failed checks), `none` (no check), `unknown` | the latest check of each name except `fanin/review`, `fanin/verify` included; a required check nobody posted counts as open; a head without a needed verify verdict has `fanin/verify` open; a sticky red (GH-83) stays `red` with its failed checks |
| review | `runs`, `ready`, `adopted`, `not_ready`, `none`, `unknown` | the newest `fanin/review` status of the head; a review lease in flight is `runs`; `adopted` is a success that no review run of this head posted (the base-merge carry, `review_skip_paths`, the owner's acceptance, `gate.ReviewAdopted`); a state outside success, pending and failure is `unknown` |
| merge turn | `none` (not in line), `queued` (position from 1 and the task ahead), `next`, `merging` | the API: the task that holds its project's `merge` lease merges; behind it stand the tasks of the stored [merge line](sched-merge.md#merge-line-mg-44-to-mg-50), the one with the turn first (`next`, also while its catch-up CI runs), the waiting ones by position; a gating task not in line whose phase would be merging follows by the start of its phase; a parked task has no place of its own (MG-48) |

A read that fails (an error of the turn, a final `ErrUnreachable`, or a failed read the watcher retries) keeps the
head of the reading before and sets every condition to `unknown` (`gate.UnreadableReading`).

**Precedence.** The phase is the first row that holds (`gate.PhaseOf`); CI and a review that run at once are `ci_runs`:

| Phase | Word | Holds when | Waits on |
|---|---|---|---|
| `undriven` | Nothing drives this | an open undriven episode (WD-30) | `owner` |
| `waits_go` | Waits for your go | a ready verdict waits for the go, or an open owner question of the task | `owner` |
| `unreadable` | Gate unreadable | no reading stored yet, a failed read, or CI or review `unknown` | `forge` |
| `being_fixed` | Being fixed | CI `red`, base `conflict` or review `not_ready` | `worker` |
| `catching_up` | Catching up with main | base `behind` | `fanin` |
| `ci_runs` | CI runs | CI `running` | `ci` |
| `review_runs` | Review runs | review `runs` or `none` (fanind starts it next) | `review` |
| `held` | Held | an active hold that stops the task's merge (`Hold.StopsMerge`) | `hold` |
| `merge_turn` | Waits for merge turn | turn `queued` | `merge_turn` |
| `ci_runs` | CI runs | a full check is missing (GH-120) | `ci` |
| `merging` | Merging | none of the above | `fanin` |

A reading that is missing, unreadable or has an `unknown` CI or review never reaches a row below `unreadable`, so an
unreadable forge answer never shows a green-looking phase (GH-88, GH-89). A base `unknown` (GitHub still computes
`mergeable`) blocks nothing.

**Missing full checks (GH-120).** `GateReading.FullMissing` names the [full checks](#quick-green-and-all-green-scenarios-gh-118-gh-119)
without a success. Unless they failed, they and `fanin/full` count neither in the CI numbers nor as open, so the CI
condition is the one of the quick checks. A head past every other row is then `ci_runs`, never `merging`, with the
sentence "Quick green on abc123d; e2e must still pass before it merges." and no ETA. The sentences of `held` and
`merge_turn` say "Quick green" instead of "Green", and those of `review_runs` say "the quick checks are green". It
adds no phase value, so no client changes. The step of a gate turn that waits carries `FullChecks` and `FullMissing`
and nothing else of the answer, so the stored reading names them while the head is quick green.

**Record.** The scheduler stores the reading with the phase it gives on its own (`gate.ReadingPhase`, the rows from
`unreadable` down without the hold and the turn) in `task_gate` (see [store](store.md#tables)). A read whose reading
equals the stored one (`GateReading.SameAs`, the CI start time left out) writes nothing. A changed reading rewrites the
row; a changed phase also sets `since` to now and appends one `gate_phase` event (attrs `gate_phase`, `head`; detail
`<word> #<pr> at <head>`). The row is read from the store on each turn, so a restart neither loses the object nor
appends an event for an unchanged read (GH-86, GH-87).

**Object.** The API builds the gate object of every gating task from the stored record and the facts the snapshot
already holds (the undriven episode, the verdict's `ready`, the open questions, the holds, the `merge` leases, the stored merge line):
`phase`, `word`, `sentence`, `waits_on`, `since` (the start of the fact that sets the phase: the undriven episode, the
go or question, the hold, else the stored phase's `since`), `head`, the four conditions and `eta`. The sentence names
the numbers, for example "CI runs on abc123d: 9 of 12 green, test and e2e still running. Usually green after 13 min,
about 6 min left." It names at most three checks and counts the rest.

**ETA (GH-90).** Only for `ci_runs` and only with history: the median CI time of the project's newest
`gate.UsualHeads` (20) heads whose stored CI runs all passed, from the first start to the last finish
(`Store.CIGreenSpans`), with at least `gate.UsualMinHeads` (3) of them. `eta` is the oldest open check's start plus
that median; once it is past the sentence says "this run takes longer" and `eta` is absent. Without history, or
without a start time, there is no `eta` and no `usual_minutes`. An unreadable history fails the snapshot, never a
gate without it.

## Gate start (SCENARIOS GH-39 to GH-43)

Each gate turn the scheduler starts appends one `gate_started` event, detail `#<n> at <head>` (attr `from`, the head before,
on fanind's own base merge of a carried gate, MG-56), in the transaction
that moves the task to `gating`; the task's loop state keeps that head as `gated_head` (`task_loop.gated_head`). A
turn starts on a `done_pr` report or on a new PR head without one (see [sched](sched-gate.md#pr-head-trigger-gh-39-to-gh-43)).
A head equal to `gated_head` starts no turn, so a webhook and a reconcile pass that see the same head give one
`gate_started`. A head that cannot be read starts nothing and records no verdict.

## Task scope (SCENARIOS SC-1 to SC-36)

`internal/scope` owns a task's `allowed_paths`. `scope.Validate` takes at most `scope.MaxPaths` (20) entries, each
repo-relative: none empty, absolute, with a drive prefix, a backslash, a `..` segment, a control character or a
malformed glob (`scope.ErrInvalid`). An entry ending in `/` holds everything below it, `*` stays inside one
directory and a `**` segment spans any number of directories. Validation and matching live in the leaf
`internal/pathglob` (`scope.Validate`, `scope.Match`, `scope.ErrInvalid`, `scope.WorkflowDirs` and
`scope.CIGuardPaths` re-export it), so `internal/config` checks globs without depending on the forge layer
(SCENARIOS QL-36).

`scope.Post` posts the commit status `fanin/scope` (`scope.Context`) on the PR head: failure with the files outside
the scope (cut to 140 runes) when the PR's changed files (its diff against the base) leave it, success otherwise or
when the task has no scope (its files are then not read). The files are counted from the merge base of the head and
the current base ([forge](forge.md#changed-files-of-a-github-pull-request-scenarios-sc-41)). A file list that cannot be read posts nothing and is an
error, as is a failed post. The gate reads `fanin/scope` as one more CI check, so a failure is RED cause `ci`;
a branch protection can require it like `fanin/review`. It never counts as the project's CI: a head whose only
check is `fanin/scope` is PENDING `no checks` (Gitea: on the way to `NOCI`).

`fanin/verify/<name>` is the status fanind posts per verify entry (`gate.VerifyEntryPrefix`) from the outcomes the
verify service records on a clean head (`verify.Book`): at the next gate read of a PR with that head or before its
merge, once per head (SCENARIOS GT-14). Like `fanin/scope` it never counts as the project's CI, so a runner-less
Gitea project stays `NOCI`; a failed one is a failed check, RED cause `ci`. Before the merge fanind compares the
base's required contexts (`forge.RequiredContexts`, Gitea branch protection; exact or glob) with the head's statuses;
a missing or failed one is `forge.ErrChecksMissing` and goes to the owner naming them, with `retry gate`, before any
merge call. Gitea's HTTP 405 on a merge is `forge.ErrMergePolicy`; with missing contexts it becomes
`ErrChecksMissing` too (SCENARIOS GT-15, GT-16).

`scope.Match` and `scope.Outside` are the one matcher: the push guard and `fanin_verify` check the branch's diff
against `allowed_paths` with the same functions before the push ([guard](guard.md), SCENARIOS GD-10), so the gate
posts `fanin/scope` red only for what the guard could not see.

`scope.ImportFollowUps` (SC-18) takes a file outside the scope as in scope when its diff holds only import lines and
qualifier renames and every changed import points into the scope (the package moved between two in-scope
directories). `fanin/scope` then reads the PR's patches and succeeds with `import follow-up: <files>` in its
description; the push guard reads `git diff -U0` of the outside paths. Any other changed line keeps the file red.

`scope.Resolve` (SC-21..SC-23) takes files outside the scope as in scope when the task's own scope implies them, so a
worker never asks to widen for them: the test file of an allowed file (same directory and stem, Go `_test.go`, JS
`.test.js`), the scenario file of each scenario ID the task text cites with the spec page it links first, and the
fixtures of an enum (`scope.Registries`, the one enum → fixtures table) whose declaring file the diff adds a constant
to. It never implies a `quality.guard_paths` file, a workflow directory, `scope.CIGuardPaths` or
`scope.ProtectedPaths` (`.github/`, `.gitea/`, `.forgejo/`, `.claude/`, `Makefile`, `secrets/`). `fanin/scope`
(`scope.PostFor`), `fanin_verify` and the push guard call it after the import follow-ups; the description lists
`implied by the task: <files>`, and the scheduler records the files as one decision by fanind on the run (SC-24). The
scenario pages are read from the project's checkout; a page that cannot be read is an error.

### Scope as a hint (SCENARIOS SC-57 to SC-64)

`projects.<p>.scope_mode` is `enforce` (default, everything else in this chapter) or `advise`, where `allowed_paths` is a hint
for lane, order and review ([ADR-0037](../adr/0037-allowed-paths-as-a-hint.md)). `config.Project.ScopeAdvises(task)` is the
one predicate; it reads fanind's own config, never a file of the project's repository. A task that is
`model.Task.Fenced` keeps the fence: one with the label `learn` or `verify-maintain`, or one from a webhook (label `webhook`, or for a task queued before
that label an ID `<project>-issue-<n>` or `<project>-alert-<hex>`). Under `advise` fanind never widens a fenced task
(`scope.RefusedFenced`, docs and companions included) nor replaces it; the owner gets the scope question. Under `enforce`
these tasks are widened as before.

What stays held (SC-65, SC-35): `scope.Held` names the files outside that `advise` treats as `enforce` does. These are the fixed
protected paths (`scope.Protected` without the project's guard paths: forge directories, `Makefile`, `.golangci*`, check, ci and
verify scripts, `.claude/` except feature maps, secret-like files) and a `scope_shared_paths` file whose patch does not tighten
it. They fail `fanin_verify`, the push guard and `fanin/scope`, no rule widens them, and the owner gets a scope question that names
only them. Widening the list is no go: the gate still holds the head for the [fixed protected paths](#fixed-protected-paths-scenarios-ql-60-to-ql-64-sc-66).
A question on a held file stays open on a mode change. The points below are about the other files outside.

- Verify and push: `verify.Service.Run` passes the scope check and names the files once in `note` (`scope.Advice`, at most 20
  names); the push guard and `fanin_push` hand the note on. An unreadable diff stays an error (SC-57).
- Status: `scope.PostFor` posts success with the number of files outside (`scope.DescriptionAdvised`); `scope.AreaOf` reads
  them, and a list or diff that cannot be read is an error (SC-58). A moved file counts by its old and its new name, so the
  review sees a file moved into the area (`scope.WithMoved`, SC-62).
- No question: `fanin_ask` opens none for `widen_paths`; a `blocked` report on files outside gets `nudge-scope-hint`, at most
  `sched.ScopeHintNudges` (3) per task, then the usual way of a `blocked` report; one with reason `needs_secret` takes that way
  at once. `sched.asHint` reads the current mode
  before each widening, replacement and question, also after a read off the loop (SC-59, SC-60).
- Mode change: the first step after a start or a reload closes the open scope questions of tasks whose list became a hint
  (`owner.SupersedeScopeTx`, answer `model.ScopeHinted` by fanin). A question on a held file or with an owner-only class stays open. A
  change back to `enforce` counts from the next push and the next head; it takes back no posted status (SC-60).
- Review: the prompt lists the files outside and the task text (`review.OutsideScope`, [review](review.md)) (SC-62). It takes a
  renumbered series file as in scope exactly as `fanin/scope` does ([below](#renumbered-series-files-scenarios-ch-106-to-ch-109)).
- Hygiene: `hygiene.Tidy` names files that look checked in by accident ([PR hygiene](#pr-hygiene-scenarios-ph-1-to-ph-20)) (SC-63).
- The floor: owner paths, `quality.guard_paths`, the guard check, the review and CI read the real diff and do not know the
  mode (SC-64).

Lanes (`config.Project.LaneFor`), `disjoint` admission and overlap ordering (`scope.PathsOverlap`) read `allowed_paths`
itself, not the scope verdict, so they work the same in both modes.

### Renumbered series files (SCENARIOS CH-106 to CH-109)

In a project with `reserve_numbers: true`, a task whose `allowed_paths` name a series file by a number it cannot
take (main took it, `fanin_reserve` gave the next) adds or renames the file to the reserved number (an ADR moves from
`0027-` to `0028-`). `scope.Resolve` (`scope.Renumbered`) takes the new path as in scope, rule `renumbered series
file, series <pattern>, reserved number <n>`, under a strict rule:

- **A. Only the number differs.** The old path is an entry of the task's `allowed_paths` written out in full; a glob or a
  directory entry does not count, not even for a file whose name equals the entry (`0027_[ab].sql`, `0027_*.sql`,
  `0027_{a,b}.sql`). An entry is written out in full when no character of it is pattern syntax to the glob matcher
  (`path.Match` and the brace expansion), asked of the matcher itself, not of a hand-kept list. The new path has the
  same directory, the same prefix, the same suffix (slug and complete extension) and the same zero padding. The number
  counts only in the file name, never in a directory name, and only as a whole run of digits: letters in the number, or
  a series pattern that takes a part of it, are out. The new path is a git rename target (git's default similarity)
  whose source is the old path, or an added file.
- **B. The old file is gone.** The diff against the merge base deletes the old path or names it as the rename source, so
  the file existed in the merge base; a file that never existed there proves nothing, and a planned number that was never
  created stays outside. The old path must also be absent from the tree of the judged head commit (`git ls-tree
  <head> -- <path>`; a head that cannot be read is an error, never gone; a reader without that lookup takes nothing).
  A file renamed to another name is the source of that name only, never of an added file. One old file gives exactly
  one new file, counted over all series (two `clash_series` patterns that read two numbers of one file name give two
  targets), and exactly one removed file in exactly one series fits it; with several, all stay outside.
- **C. No protected path.** Neither path is `scope.Protected` (guard paths, workflow and CI directories, verify
  scripts, lint and scope config, secret-like files).
- **D. No shared path.** A target in `scope_shared_paths` is judged by the shared-path rule only.
- The number is one the task holds in that series (`store.Reservations`).

Anything else, and anything unclear, is outside the scope and judged as before. The reservations and the head tree are read only for a candidate;
an unreadable answer is an error, never a verdict (CH-109). Without `reserve_numbers` the rule is off. The readers
agree: `fanin/scope` (`forges.renumberFacts`: `store.PRReservations`, numbers of a PR of another task count as none;
the head tree is the PR head SHA in the project checkout or, for a remote project, the mirror, fetched from origin when
missing there), `fanin_verify` and the push guard (`verify.Deps.Reservations`; their patch diff runs with
`--no-renames`, so they list the changes with `git diff -M --name-status` and look the old path up in the `HEAD` tree
with `git ls-tree`), and the widening path after a red `fanin/scope`, which drops exactly the files
the posted verdict took as renumbered (`scope.RenumberedPaths`), so no widening event or question names them. The
blocked-report path has no verdict and keeps every file outside. The scheduler records the file in its one
implied-files decision by fanind, which names the series and the number.

### Shared paths (SCENARIOS SC-34 to SC-36)

Ratchet files that every task adding a scenario test edits (`scripts/scenario-open.txt`, `quality/baseline.json`)
are shared paths: a task changes them without owning them, only in the tightening direction. Owning them through
`allowed_paths` would serialise every such task (scope refusals for another task's scope, replacements, disjoint
admission waits), so the list lives in config as `projects.<p>.scope_shared_paths`, never as literals in code. It
holds exact files only; a glob, a directory, or a file under a workflow directory, `scope.CIGuardPaths` or `secrets/`
is a config error (`config.ErrSharedPath`). A shared path may also be a `quality.guard_paths` file.

- Tightening (`loosen.Ratchet`, stricter than the guard's `loosen.Diff` and failing closed): a removed line tightens
  unless it holds a floor (`min`, `cover`, `floor`, `fail_under`); a changed number line tightens only when it pairs
  with the same line, numbers masked, whose numbers stay or move the strict way (down, up for a floor); every other
  added line loosens, a reworded reason included. A file without a patch is no tightening.
- Scope: `scope.Resolve` takes a shared path outside `allowed_paths` as in scope when its patch tightens it
  (`shared path, tightened`), guard path or not; a loosened or unreadable one stays outside, so `fanin/scope`,
  `fanin_verify` and the push guard refuse it alike (SC-34, SC-35). A file inside `allowed_paths` is the task's own
  and is not judged here; `quality.guard_paths` still guards it at the gate (QL-6).
- Widening: `scope.CheckWiden` refuses a request that names a shared path (`scope.RefusedShared`), before every
  other rule and also for a worker's scope question, so a loosening goes to the owner as a scope question and is
  never widened by fanind. Before the head check and a `blocked` report hand the PR's outside files to
  `sched.widenOrAsk`, `sched.prFilesOutside` drops the shared paths the PR tightens (`scope.DropTightened`), so a
  tightened shared path never makes a mixed request a refusal.
- Clash: two tasks whose `allowed_paths` share only shared paths do not overlap
  (`scope.PathsOverlapExcept`, used by serial_parallel disjoint admission and the queue's `paths overlap`); a list of
  shared paths only overlaps no scoped list, an empty list still overlaps every list. A changed shared path is no
  added file, so the clash detector (`internal/clash`) never sees it.
- Conflict: two tightenings of one shared path that merge into a stale or re-added value are recomputed by the
  worker after it merges the base, never resolved by asking for a scope widening (SC-36). The worker prompt names
  the shared paths and this rule (`prompt.SharedHeading`). In this repository the recompute is
  `go run ./cmd/scenariocheck -prune` (drops each open line whose ID now has a test or that repeats, and writes the
  new count into `quality/baseline.json`'s `scenario_open`), then `scripts/ratchet-measure.sh` for the other
  baseline numbers; the union merge of `scripts/scenario-open.txt` can bring a removed line back, which the prune
  drops again.

`scope.Merge` is the one merge of every widening: over `scope.MaxPaths` entries it runs `scope.Compact` (SC-10):
exact files of one directory sharing a basename prefix (up to the first `_` or `.`) and extension become
`dir/prefix*.ext`, then those sharing an extension become `dir/*.ext`, each glob at the place of its first file;
still over the cap, the entries under the deepest directory holding two or more become `dir/**`, repeated until the
list fits (never a brace glob).
A glob that could reach a `quality.guard_paths` file, a workflow directory (`scope.WorkflowDirs`) or
`scope.CIGuardPaths` is not made; globs and directories already in the list stay. A list still over the cap is
`scope.ErrInvalid`. `sched.widenOrAsk` checks `scope.Merge` before offering `Widen allowed_paths`: when it would
fail, it raises the stuck question `sched.ScopeOverflowText` instead (SC-11).

A live task's scope widens through `owner.WidenScope` ([owner](owner.md)). Its `scope_widened` event makes the
scheduler (`sched.repostScope`) post `fanin/scope` again with the new list on the current head of the PR the task
holds: the newest run that reported a PR, whatever its state and whatever a later run reported, else the task's
own PR; without one it posts nothing (SC-7). When the task is running and its latest run reported `done_pr` on that
PR, the gate starts from that head with the new status; otherwise it starts at the worker's next report. A failed
post goes to the owner like any scope post.

### fanind widens on its own (SCENARIOS SC-4 to SC-8)

`scope.CheckWiden` is the one rule. It passes only when `projects.<p>.scope_auto_widen` is on (default true), every
path is an exact file (no glob character, no trailing `/`), none matches `quality.guard_paths` or a forge workflow
directory (`scope.WorkflowDirs`), none is protected (`scope.Protected`, the same classification as a worker's scope question, SC-33), none is held by another started task (SC-29, SC-41) unless it is a companion of the task's own change (SC-37, SC-38), the task's self-widened files
of the current fix round stay at most `scope.MaxSelfWidened` (10, SC-39) and `allowed_paths`
stays at most `scope.MaxPaths` after `scope.Merge` compacted it (SC-10). A request of exact files only under
`docs/dev/` and `docs/user/` (`scope.DocDirs`) that touches no guard path and no protected path (`scope.Protected`) passes
the first rule even where `scope_auto_widen` is off (as does an exact feature map file, SC-33), for every project and every task including fix-lane tasks (SC-32);
the other rules still apply, and one workflow, CI, guard or secret file in the request keeps the whole request a scope
question. Otherwise it returns the first rule that failed (`scope.Refusal`).
`owner.AutoWidenTx` applies it: on a pass it widens like `fanin task scope --add` (`scope_widened`, actor
`fanind`), counts the files and records one decision with `decided_by: fanind`.

A holder that never started does not count as another open task's scope (SC-29): `owner.scopeHolders` leaves out
of the rule's other scopes every task that holds a requested file while it is `queued` or `backlog` with no run, no
branch and no PR, and is not in the widening task's `after`. On a pass each such holder gains an `after` on the
widened task, keeps its own `allowed_paths`, and the decision's reason names it (`<holders>, never started, now wait
on <task>`). The running task keeps its run and its work; the holder starts once the task is done and takes its
changes from `main`. A holder that is running, paused, waits for the owner or has a PR still refuses with
`scope.RefusedOtherTask` when it [holds the file](#what-a-started-task-holds-scenarios-sc-41-to-sc-45), and the
replacement below applies.

On a worker's scope question a holder is a task whose `allowed_paths` overlap a requested path (`scope.Overlaps`),
the same relation the question rule refuses on, so a never-started task with a broad glob (`cmd/**/testdata/**`,
`config/**`) waits on the running task as above instead of sending the question to the owner (SC-31). An exact file
overlaps a glob only when the glob matches it; only two globs or directories are compared by their literal prefix,
so `cmd/fanin/*.go` holds no `cmd/fanin/testdata/` file and neither refuses nor waits. Because the never-started
holders are left out before the rule runs, a widening they alone held passes, and the replacement (which refuses a
high-priority task, a task with a branch or a PR) is never tried for it.

#### What a started task holds (SCENARIOS SC-41 to SC-45)

For a request of exact files only, a started task (it has a run, a branch or a PR) holds a file when an entry of its
`allowed_paths` names that file (`scope.NamedBy`) or the commits of its branch past `origin/<base>` changed it, a
renamed file under both names. A glob or directory entry alone holds nothing (SC-41,
[ADR-0033](../adr/0033-a-glob-holds-no-file.md)). Edits the holder has not committed are not part of its diff.

`sched.startCompanions` reads the diffs off the loop with the companion facts, through the optional
`sched.HolderDiffReader` of `Deps.Branches` (`GitBranchWork.BranchFiles` in the holder's worktree), for each started task
that covers a requested file only by a glob. `owner.AutoWidenTx` gets them as `AutoWiden.Diffs`. A holder whose diff is
missing (git failed, no worktree, no reader, started during the read, not at rest on its branch) refuses its files with
`scope.RefusedUnreadable`; that wins over `scope.RefusedOtherTask`, so no replacement is tried (SC-44). A
companion passes whatever the diff says, so it needs none.

The diff is that of the holder's branch by name, never of `HEAD`: a rebase that stopped on a conflict or a detached
`HEAD` shows only part of the work, or none. It joins the files changed on the local branch and on the branch head of
origin, each against its merge base with the current base head of origin, so a file only origin has counts and a pure
merge of the base there adds nothing (SC-48). `BranchFiles` asks origin for both heads and fetches them without moving a ref of
the worktree, since the holder's lease push relies on them. A branch that was never pushed is read locally alone; an
origin that cannot be read refuses as unreadable. The worktree must also be at rest on that branch.

On a worker host the clone has no origin, and a [feed](remote-hosts.md#faninds-git-work-in-a-remote-worktree-rh-39) would
move its `refs/remotes/origin/*`. So `BranchFiles` asks the runner for the stand-in of origin (`sched.OriginRunner`,
`hostGit.OriginOf`): it fetches both heads into the project's mirror on the control host, moving no ref there either, and
diffs the pushed head in the mirror. The local branch is diffed on the host against its `refs/remotes/origin/<base>`, the
base of the last feed: the worktree can only have merged a base that was fed, so the merge base is the same. A missing
mirror or a missing `refs/remotes/origin/<base>` refuses as unreadable (SC-49).

`BranchFiles` answers an error when `HEAD` is not the holder's branch, when a `MERGE_HEAD` or `REBASE_HEAD` exists, when
git cannot tell, or when the holder has no branch, so the request is refused as unreadable (SC-47). The same holds when
the holder's run recorded a branch or PR head other than the branch of its worktree: the diff would miss what that
branch changed, so none is read (SC-50).

The diff stands for a holder's work only while nothing says the work went elsewhere, so `cleanReports` looks at the state
of its reports first (SC-54). A holder is weighed by its diff only when both hold:

- it has exactly one run, which is live or succeeded, not timed out, handed over, failed or canceled;
- that run reported nothing, or exactly one result was accepted, a `done_pr`, and no other report came.

In every other state it holds every file its globs name, as without this rule, and the request is refused with
`scope.RefusedOtherTask`: after a result without a PR, a second result, any `late_result`, or a report that was not stored.
The last kind leaves a `progress` event: with the attr `description_refused` for a `done_pr` refused for its description,
also when the next one was accepted, and with `report_dropped` for the others
([worker contract](worker-contract.md)). An `event_suppressed` for `progress` counts too, since the write budget may have
dropped such a note. None of this expires: the task holds its globs until it ends. A second late result of a kind that
the store does not keep (WD-20) needs no note, since the first one already decides.

For a holder with a clean state the branch of its run and of its result must be the worktree's (SC-50, SC-53). For the PR
of the result and of the task the forge must name that branch as the head, not a fork's, at the commit origin's branch had
when it was diffed; a head that cannot be read refuses as unreadable (SC-51). GitHub's PR view does not say whether a PR is a
fork's, but a fork's head commit is another one. A push between the two reads refuses too. On the loop the holder is
read once more: one whose worktree, PRs or report state changed during the read counts as unreadable.

An entry with an escape, such as `app/x\].ts`, is no exact file (`scope.ExactFile`): git names the file without the
backslash, so it would never be found in a diff. It is weighed as a glob is, and a started task's glob holds it (SC-52).

The other rules still see every covered file: one on the owner-path list refuses with `scope.RefusedOwnerPath` also when
only a glob covers it, and an unreadable base tree or list refuses it with `scope.RefusedUnreadable` (SC-45). A glob still
holds all it covers when the request holds a glob or directory, when the holder never started but does not wait
either (paused without a run, or in the task's `after`), and in a serial project with
`serial_parallel: disjoint` or `optimistic`, which keeps its own refusal (`scope.RefusedSerialHolder`, CH-62, CH-93).

On a pass the holder keeps its `allowed_paths` and gains no `after`, and the decision's reason names the files a glob
covered. When both tasks come to edit the file, the later PR gets the merge conflict nudge.

#### A refused scope question is recorded (SCENARIOS SC-46)

Each time fanind weighs a worker's scope question and refuses it, `owner.RefuseWidenTx` appends `auto_refused` for the
task and run with the attrs `rule` (the text of the `scope.Refusal`) and `question` (its ID), also when the replacement
of SC-14 follows. `Tx.AnswerQuestion` puts the `rule` of the question's newest such event on its `question_answered`
event, whoever answers. A scope question fanind raises itself has the rule in its text and writes no `auto_refused`.

#### Companions another started task holds (SCENARIOS SC-37, SC-38)

A file another started task holds passes when it is an exact file and a rule makes it a companion of what the task
owns: a file of the base branch inside its `allowed_paths`, or an entry of them. Every held file of a request needs a
rule; one without refuses the request as before. The guard, workflow and protected rules, exact files only and both
caps run as for any other file. The rules (`scope.WidenFacts.TakenCompanions`), the first that matches is cited:

- A project's `scope_companions` pair `{when, allow}`: the file matches `allow` and the task owns a file matching
  `when` (SC-37).
- `review_blocker`: an open blocker of the newest review of the task's own PR names the file in its summary, evidence
  or acceptance. The text comes from the stored blocker ledger, taken on the head of the newest `review_result`, never
  from the worker's request; a follow-up, a done blocker, one kept from an older review and a newer ready review name
  nothing. A failed review run is no review.
- `test_sibling`: the test file of a file the task owns, as `scope.Resolve` pairs them (SC-21). A glob pair cannot say
  "sibling", and an `allow` of `**/*_test.go` would reach guarded paths, so this is no config rule.
- `new_file`: the base branch lacks the file, and the task owns an existing file in the same directory.
- `own_docs`: a file under `docs/user/`, `docs/dev/spec/` or `docs/dev/scenarios/`, and the task owns a code file
  (a source extension outside `docs/`).

`sched.autoWiden` first applies the rule without companions. On `scope.RefusedOtherTask` it reads the base tree
(`ClashChecks.BaseFiles`, after a fetch) and the owner-path list on `origin/<base>` off the loop and weighs the request
again, before any replacement can cancel the task and before the refusal of `serial_parallel: disjoint` and
`optimistic` (`scope.RefusedSerialHolder`). On a pass the holder keeps its `allowed_paths` and gains no `after`, and the decision
names each file with its rule. Files the task came to own during the read (a glob only when an entry covers all it may name) pass with no write but the question's
answer, so a blocked worker is still nudged. Overlapping edits are left to the base sync and the conflict round.

A companion on the project's owner-path list, or that list, refuses with `scope.RefusedOwnerPath`: the owner gets the
question and the task is not replaced. A base tree, owner-path list or review result that cannot be read refuses with
`scope.RefusedUnreadable`: nothing is widened or replaced and the question stays open. With an unreadable base tree or
list the rule without companions is applied once more, so files the task owns by then, or no started task holds any
more, still pass.

`config.validateCompanions` refuses an `allow` glob that can reach a workflow directory, a CI guard, verify script or
protected path, a `quality.guard_paths` entry or an entry of the owner-path list (`pathglob.Intersects`,
`config.ErrCompanion`). It reads that list from the project's checkout and skips a checkout or file that does not
exist; the list of the base branch is checked at each widening either way. Secret-like patterns match in every
directory, so they are refused per file, not per glob.

#### The cap counts per fix round (SCENARIOS SC-39)

A round starts with the task and again at the first red gate verdict or not-ready review on a head
(`owner.roundStart`, from the recorded `gate_verdict` and `review_result` events). A later verdict on a head that
already started a round, a ready or failed review and a verdict without a head start none. `scope_self_widened.seq`
holds the task's newest event when a file was added, and the cap counts the files after the round's start, so a restart
changes nothing. The cap of `scope.MaxPaths` entries is not per round.

`scope.CheckWiden` runs at four entries:

- The head check: when `fanin/scope` posts red and the PR's files leave the scope, `sched.widenOrAsk` takes the
  outside files instead of the gate. A pass is reposted and gated as above, no worker run and no question.
- A worker's scope question (`question_asked` of kind `scope`): when its recommended option is `Widen allowed_paths`
  and no path is protected (SC-30), it is answered `Widen allowed_paths` by fanind; the paths may be directories or
  globs. `ask.Service` expands each `{a,b}` group of `widen_paths` and of the paths the text names
  (`scope.ExpandBraces`) and drops a nested, unbalanced or over-long brace pattern, so no brace pattern is stored as
  a literal path; a question left with no path is refused as invalid (SC-31). The waiting `fanin_ask` call returns
  this answer as fanind's pick with the widened paths, not as a close (SC-56, [worker contract](worker-contract.md#ask)).
  `scope.Protected` lists the protected paths: `quality.guard_paths`, `scope.WorkflowDirs`,
  `scope.CIGuardPaths`, `scope.ProtectedPaths`, `scope.VerifyScripts` and `scope.SecretLike`, with the gate's
  [fixed protected paths](#fixed-protected-paths-scenarios-ql-60-to-ql-64-sc-66) among them (SC-66), a glob or directory
  counting when it may cover one (`scope.Overlaps`). An exact feature map file (`scope.FeatureMapGlob`, `.claude/skills/verify-<project>/features/*.md`), which a project's review rules require to be kept up to date, is a doc file and not protected, on a refused push and on a scope question alike; every other file under `.claude/` stays protected (SC-33). A protected path (`scope.RefusedProtected`) leaves the question
  open and `sched.nameProtected` appends the protected paths to its text; a recommendation to keep the scope is
  never answered. A scope question fanind raised itself after a refusal (`sched.ScopeAskText`,
  `sched.ScopeOverflowText`) is never weighed again, so the refusal stands until the owner answers. The `scope_widened` event and the decision carry the worker's question as the reason.
- A `blocked` report while the files of the PR the task holds leave the scope: a pass nudges the worker on with
  `nudge-scope-widened`, in place of the stuck question.
- A `blocked` report whose `widen_paths` name files outside the scope (a push the verify scope step refused, with or
  without a PR): those files go to `sched.widenOrAsk` first, a pass nudges the worker on as above (SC-9).

A refusal raises one scope question (`sched.ScopeAskText`) with the files as `widen_paths` and the rule in the text;
a worker's own question stays open for the owner. `Widen allowed_paths` widens and reposts as above, so the gate
goes on without a second question. `Leave as is` changes nothing: a `done_pr` run is gated with `fanin/scope` red
and nudged, a `blocked` run goes to the stuck question.
`Leave as is` covers only the head the question was about (`owner_questions.head`). When the PR has another head by then,
that head goes through hygiene and the scope check first (`headTurn`), so `fanin/scope` is posted on it and the owner is
asked again when its files are outside (SC-6).

The owner's note for the next run (OA-100..OA-102): `fanin answer --note` and `fanin task resume --note` append an
`owner_note` event (detail: the trimmed note) in the transaction that queues the task, and refuse where the task is
not `queued` afterwards, is a plan task (its planner takes no note; plan questions take feedback text), went stale (a stuck question whose task no longer is stuck, a task written during the answer) (`owner.ErrNoNextRun`, nothing recorded) or the note is blank (`owner.ErrEmptyNote`). `sched.spec` appends a
`Note from the owner:` block (`prompt.OwnerNoteHeading`) with every note newer than the latest `run_started` of a run whose worker started (a pane is set),
so a failed spawn keeps the note for the retry and exactly the next run carries it, once, a follow-up run of the same task included only if it is newer.
When the owner resumes a task whose latest run reported `blocked` and leaves no note (the stuck answer `resume`
without typed text, or `task resume` without `--note`), the resume's transaction appends `owner.ResumeWithoutNote` as
that note: take the option the blocked report recommended, record it as a decision, do not ask again. fanind's own
resumes, a plan task and a run that did not report `blocked` get none (OA-104).

An answered scope question stays the task's record (SC-28). An answer to a worker's scope question other than
`Widen allowed_paths`, given by the owner or in the pane, binds every later run: `sched.spec` appends an `Owner answers
(binding):` block (`prompt.OwnerAnswersHeading`), one `question → answer` line per such answer, to the run's prompt,
a new run and a follow-up run alike, so the text of a started task, which `task edit` refuses to change, need not be
amended. A later scope question of the same task whose paths all lie in the `widen_paths` of such an answer opens no
question: `owner.AskRun` hands back the answered question, so the worker reads the recorded answer at once and the
question count stays. A scope question for other paths is asked as before. A store that cannot be read refuses the
spawn or the ask with an error; an answer that cannot be recorded is refused (`owner: record the answer`), never
dropped.

A refusal for another open task's scope (`scope.RefusedOtherTask`) first narrows the files (SC-27):
`sched.startReplace` reads the run's changed files off the loop through the optional `sched.Salvager` of
`Deps.Branches` (`GitBranchWork.Changed`: the diff of `origin/<base>...HEAD`, the uncommitted and the untracked files)
and posts back `replaceChanged`, which keeps of the requested files and globs only the changed files outside the
task's `allowed_paths`. No such file, an unreadable list or no `Salvager` takes no replacement and goes on as below
(the worker's scope question stays open; a refused push raises the scope question); a run that ended or a question
answered meanwhile takes nothing. Then `sched.replaceOwned` (SC-14) runs on the narrowed files. It acts
only when every file lies in the `allowed_paths` of other open tasks of the project, none is a guarded path
(`quality.guard_paths`, `scope.WorkflowDirs`, the `Edit(...)` globs of the worker deny list `sched.deniedClaude`) and
the task is a `pr` task with no PR, no pushed branch (no `branch`/`pr` on the task, no run result `pushed`,
`done_pr` or with a PR), no `high` priority and none of the labels `release`, `secrets`, `deletion`, `deploy`.
Then one transaction queues the replacement through `intake.Queue` (the task's prompt plus a line naming the owning
tasks, the task's own `after` and never the owning tasks (SC-26), `allowed_paths` the task's list merged with the
narrowed files, model, worker, priority, labels and milestone carried over), records a decision by `fanind`, answers the open scope question by `fanin` and cancels
the task with `owner.CancelReplacedTx` and reason `scope owned by <tasks>`, so `superseded_by` and the dependents
move to the replacement as in OA-49, the fix lane, fix-for links and priority are inherited (OA-63), and the cancel
pushes the run's work for the replacement to continue (SP-36). A rule that fails, an intake refusal or a bad
replacement (a wait cycle) rolls the transaction back and the scope question stays with the owner as above
(SC-15); a store error rolls back the replacement, the cancel and the answer together and is an error (SC-16).

## Causes

Every RED carries its cause (`gate.Cause`): `closed` (not open, or another base), `conflict`, `ci` (failed
checks; on Gitea any other RED), `no_verify` and `verify` (the verify stage after CI, VF-10), `no_review` (a GitHub head without any review, every other check green), `review`
(none with a verdict, or a failed one), `timeout` (a wait or poll limit) or `unposted` (a GitHub wait limit
reached while a required check was never posted, GH-20) or `never_started` and `behind` (a required check absent
after `required_wait` with nothing running, on a current head or one behind the base, GH-59) or `series` (MG-30) or `reserve` (a new numbered file whose number the PR's task did not reserve, CH-53) or `learn_modifies_code` (a PR of a task labelled `learn` that modifies, renames or deletes a file that is not Markdown, LR-24) or `learned` (a learn task's PR whose body lacks its `## Learned` section or `Learned-Cause` trailer, [learn](learn.md), LR-8) or `timing_fix` (a diff that only loosens test timing, QL-39) or `forge_outage` (runs of the head ended in `startup_failure`, GH-56) or `clash` (the newest `fanin/clash` status of the head failed, CH-70). A conflict wins over failed checks. The scheduler picks the nudge by it.
`Result.Also` lists the causes the reasons name besides `Cause`, in the order `conflict`, `ci`, `clash`, `review`
(GH-17); `Cause` is the first of them. A RED with one cause has none. A `ci` RED with no other cause whose failed
checks are all named by the project's active ci hold parks the task on that hold instead of a nudge (GH-49).

`fanin/clash` (`gate.ClashContext`, posted by the merge-time backstop of [sched](sched-dispatch.md#a-red-faninclash-ch-70))
is fanin's own status, not a CI check: GitHub, Gitea and the mirror gate read its newest status apart from the CI
checks, it never counts as CI for `no checks`, never enters `Failed`, the red-cause key or the stored CI runs, and
its failure is the red cause `clash` with the reason `clash: <description>` and the head, without waiting for running
CI. Beside a conflict or failed checks it rides along in `Also`. The scheduler hands it to the worker as a clash,
never as a CI failure (CH-70).

## Pre-go check on another host (SCENARIOS GT-13)

`pre_go_check_host` (an ssh destination from the project file, never hard-coded) moves the pre-go check
(`hook.PreGo`, see [sched](sched-merge.md#pre-go-check-gt-8)) off the daemon host: no fetch and no worktree, one call
`ssh -o BatchMode=yes -o ConnectTimeout=15 <host> <pre_go_check> '<branch>' '<head sha>'` through `runtime.Runner`, with
no extra environment, so no secret reaches the command line. The timeout is `pre_go_check_timeout`, else
`hook.PreGoTimeout` (30m); the `pre_go` lease follows it. The causes stay apart, none of them merges and each asks the owner
(fail closed):

| Cause | Error | Detected by |
| --- | --- | --- |
| host unreachable | `ErrPreGoUnreachable` | ssh exit 255; the message carries the ssh error |
| timeout | `ErrPreGoTimeout` | `runtime.ErrTimeout`; the message names the limit |
| check failed | `ErrPreGoFailed` | any other non-zero exit; the message carries the exit code and the last 3 output lines |
| stale | `ErrPreGoStale` | the stdout line `FANIN_HEAD=<sha>` is missing or not the PR head the scheduler passed |

The `FANIN_HEAD=` line is removed from the output that ends the ready line. A PR head that changed while the check
ran is gated again, so a result for an older head never stands. `fanin doctor` row `pre-go-host` runs `ssh <host> true`.

## Never merge a stale head (SCENARIOS MG-29, MG-30)

fanin never merges a head that lacks the current base: it updates the branch and gates the new head again (CI and a
newer review), and a PR adding a series number (`clash_series`) the base took since the branch point is RED `series`
before CI: "renumber X after merging main".

## The failed log of a red (SCENARIOS GH-114)

The scheduler reads the failed CI log of a final CI red once per verdict, in the background job that read the gate
(`finalReads`) or re-gated under the merge lock (`withRedLog`, after the lock is released), before the verdict is
posted to the loop. The digest is kept per task in `ciLogs` until the next final verdict, a failed read as
`digest.Unreadable`, and is not read again in between:

- On the loop `ciDigest` only looks the digest up. A gate red whose digest is missing fails the step with
  `ErrLogNotRead`, never a verdict without it, and the reconciler reads the gate again.
- Off the loop `readCIDigest` (fix nudge, handover, flaky triage) uses the kept digest and reads the log only when there
  is none, as for a red with a conflict as its first cause, or after a restart.
- After a restart the digest is gone. The question of a second `done_pr` on the red head then waits for a background
  read (`withCIDigest`), and a resumed task stays queued until the read is back (`continuation`).
- A red an earlier run already got on that head (GH-32) also needs the base: `readGateLogs` reads the base checks and,
  when the base is red on the same checks, its failed log, so `repeatRed` and `setCIHold` read nothing.
- A gate read may end while a triage or a main check of the red before it still runs. When its verdict renewed the
  record and no digest is there yet, the late answer is dropped and the gate is read again (`overtaken`).
- The main check of the failing tests (`MainTests.TestsOnMain`) takes all tests of the digest in one call, and its
  answer is kept with the digest.

While the loop waits for such a read, the task's state budget stands still: the check looks again after `SlotRepoll`
and the budget counts anew from the last look. The read is bounded by the forge timeout of each call and, in a gate
turn, by the gate lease. Reads hold the budget for one gate lease at most, counted from the first hold since the task's
newest progress; a new gate turn does not start that time again (GH-115).

A read that panics, in the reader or in the parse, is a failed read (`readDigest`, GH-116): the panic is logged once as
an error, the digest is kept as `digest.Unreadable` and the wait ends. So a queued task starts with a digest that says
so instead of reading again on every pass, and a gate or merge turn keeps its red. A panic in the main check of the
failing tests leaves their result on main unknown, as a failed check does.

## A red head stays red (SCENARIOS GH-83)

A red build is never flaky and never merges on a rerun. Once a gate read recorded a CI red on head H (a red
`gate_verdict` with `reason` `ci_red` and its failed checks), every later green read of H, in the gate turn and in the
re-gate under the merge lock, is turned back into that red: the failed checks and red cause of the earlier verdict,
and the reasons end with "red earlier on this head; a later green attempt of the same head never counts, only a new
head can turn the gate green". A green attempt of a rerun job, whoever started it, therefore changes nothing; only a
new head (a fix commit or a branch update) can turn the gate green. fanind itself never reruns a red job (it
reruns only runs it [stopped itself](#ci-fanind-stopped-scenarios-gh-121-to-gh-124)): a flaky triage queues a fix task
instead ([sched](sched-gate.md#failure-triage)). A red whose failed checks all read only the PR title or body
(`description`, `spec trailers`, `conventional title`, `title`) never pins the head (GH-93): a body edit re-runs those checks on the same head, and when they pass the same
head can go green. A red that names any other check sticks as above. Only CI reds stick: a review, conflict, behind,
series, pending or verify red may turn green on the same head, as a new review or a new base can change them. A
forge outage (`startup_failure`) is no red and is rerun as GH-56 says.

## CI fanind stopped (SCENARIOS GH-121 to GH-124)

The scheduler cancels the CI runs of a head its review sent back ([sched](sched-merge.md#the-ci-of-a-sent-back-head-gh-121-to-gh-123)).
The stop belongs to the head: `Target.Stopped` (`gate.StoppedHeads`) has one `gate.StoppedCI` for every head of the task
that was stopped, and the gate, the rerun and the review use the one of the head they read (`StoppedHeads.Of`). So a push
back to a head stopped earlier finds its stop again, also when another head was stopped since and after a restart
(GH-124). A `StoppedCI` carries what the newest `ci_cancelled` of its head and the `ci_cancel_accepted` and `ci_rerun`
after it on the same head say: the head, the time of the stop, all runs fanind set out to cancel with their attempt,
those whose cancel the forge accepted, the runs started again and when their stopped attempt ended, and the lost runs.
Two questions are kept apart (GH-124):

- **May a red check be excused?** Only one of a recorded run, which is one the `ci_cancel_accepted` names.
- **May the head be green?** Not before a `ci_rerun` answers the `ci_cancelled`, whether or not a cancel is known to be
  accepted: a cancel whose answer was lost may have worked, and its skipped jobs read as passed.

| Run of the `ci_cancelled`, read again | Accepted | Not accepted, or not known |
| --- | --- | --- |
| still going, or not readable | PENDING | PENDING; a failed or cancelled check is red |
| ended by itself, no job cancelled | counts as without a stop | counts as without a stop |
| only the cancel ended it | rerun once, PENDING until then | lost: RED, no rerun |
| ended cancelled in any other way | lost: RED, no rerun | lost: RED, no rerun |

A lost run turns the head RED ("CI run 7 ended cancelled …", cause CI) also when its checks read success or skipped, and
then no run of the head is started again: it needs a new commit. The rules on that head:

- A check of a recorded run (by `forge.Check.RunID`) that ended cancelled or failed after the stop reads as pending,
  never red. A failed one is a job with `if: always()` that fails because the jobs it needs were cancelled. A check
  that failed or ended cancelled before the stop (its own `timeout-minutes`, a manual cancel) stays red, and its run is
  not started again (GH-124). The stop time is fanind's clock and the end of a check the forge's, so doubt decides for
  red: a check that ended at the very time of the stop, or without an end time, is red. A job that failed by itself after the cancel was
  recorded is held only until the `ci_rerun`: its run is not started again, so the check is red, and the verdict records
  it like any CI red (GH-83).
- A check does not name its attempt. So a check of a later attempt of a recorded run (a rerun by hand, or one whose
  `ci_rerun` was not stored) can read as pending until every recorded run has ended; then the attempt is compared and
  the run is not started again; when it ended cancelled, it is lost (GH-124).
- Until a `ci_rerun` answers the `ci_cancelled`, the head is never green: what would be GREEN is PENDING with `Wait`
  "rerun of the CI fanind stopped pending" (`gate.WaitStopped`), also when no check reads cancelled, since a job that
  needs a cancelled one can be reported as skipped, which passes. The step names the head to the scheduler (`Step.Stopped`),
  which reruns the runs of that head. The wait counts like any GitHub PENDING (`max_waits`).
- With [full checks](#quick-green-and-all-green-scenarios-gh-118-gh-119) such a head is not quick green either:
  `Result.QuickGreen` stays false until the `ci_rerun`. A full check the cancel left counts as missing, not as failed.
- A review that is not ready is red at once on such a head, also without `Target.ReviewParallel`: its CI does not run,
  so there is nothing to wait for, and a rejected head is never rerun.
- After the rerun, every ended check of a rerun run reads as pending, whatever its state (skipped and success too), until
  it is proven to be of the new attempt: its `StartedAt` is after the end of the stopped attempt. Both times are the
  forge's own. A check without a start time proves nothing and waits. A check of the new attempt counts as today, also
  when it failed or was cancelled.
- A held check is never advisory, also when `gate.required_checks` does not list it: it is not dropped after
  `gate.github.advisory_wait`, and holds the head until the new attempt posts or the wait limits end it RED. A held
  full check counts as missing. A pending check of the new attempt that is not required stays advisory.
- A check run named like a status of fanind's own (`fanin/...`, GH-114) is never held: it is red on a stopped head too.
- The evidence of a review of such a head shows the checks the same way, held ones as pending
  ([review](review.md#evidence-and-claims-scenarios-oc-9)).
- A cancelled check of any other run, one that ended before the stop, or one on a head without a
  `ci_cancel_accepted`, is red as today (GH-124).

## A fix round that edits only the PR description (SCENARIOS GH-91)

A fix round need not push a commit: the description can be the fix (a check that wants images in it), and the forge
re-runs the check on the edit event a little later. After a CI red was recorded on head H (`Target.EarlierReds`), a
read of H whose every failed check ran no later than that verdict is not final: the gate answers `PENDING` with
`Wait` "re-run of the red check pending" and keeps the red in `Result.Rerun`. It reads again every `WatchInterval`
for `gate.github.required_wait` (the same bound as a required check that did not start). Within it a newer run
that is pending keeps the wait, one that passes makes the gate green, one that is red again ends RED as usual
(the repeated red then goes to the owner, GH-32). Without a newer run by the deadline the stored red is the
answer, so the worker is nudged or the owner asked as before. A green reached after such a wait is exempt from
"a red head stays red" (GH-83): the re-run is the one fanind waited for. A check without a finish time is never
stale, so a read that cannot tell stays red.

## Fixed protected paths (SCENARIOS QL-60 to QL-64, SC-66)

Every project has these, whether or not it sets `quality.guard_paths` or `gate.owner_paths_file` and whether or not the
task has `allowed_paths`. The list is code (`internal/pathglob`), so no config, PR or task removes an entry; a project
setting only adds to it. The gate and the widening rule (`scope.Protected`) read the same two lists:

| List | Files | Holds a green PR for the owner's go |
|---|---|---|
| `pathglob.OwnerGoPaths` | `.github/workflows/`, `.gitea/workflows/`, `.forgejo/workflows/`, `secrets/` | on every change: edited, added, deleted or renamed |
| `pathglob.LoosenCheckPaths` | `.claude/`, `Makefile`, `.golangci*`, `scripts/verify*`, `scripts/ci*`, `scripts/check-*` | when the loosening check of [quality](quality.md) (QL-6) finds a loosening, or the file is moved away |

The project's owner-path list file itself is held on every change too ([owner paths](#owner-paths-scenarios-ql-16-ql-48-ql-51-ql-55-ql-56)).

- After every other check is green and no go is bound to the head, `gate.Read` reads the file list and the diff of every
  PR. A renamed file counts under both names, and so does a file only the diff names.
- A file of the first list is RED with cause `owner`, reasons `changes protected files: <files>` and
  `gate.ProtectedNeedGo`. A file of the second list gives the reasons of `quality.guard_paths`. One RED joins them with
  the project's own findings, protected files first, then owner paths, then loosenings. The go covers that exact head.
- A feature map (`scope.IsFeatureMap`) counts as docs and is not on the second list; `quality.guard_paths` may still
  name it.
- Fail closed: a file list or diff that cannot be read, a forge without diffs and a guarded file the diff does not show
  are errors wrapping `ErrUnreadable`. A guarded file without hunks, one that is or was a symlink or submodule, and one
  renamed onto a guarded path (the diff hides the content it brings) are ambiguous changes, so they need the go.
- A diff the forge refuses for its size (`forge.ErrTooLarge`: GitHub above 300 files or 20,000 lines, Gitea above
  `gitea.MaxBody`) is replaced by the complete file list (`forge.CompleteFiles`, [forge](forge.md#a-diff-that-is-too-large-scenarios-ql-64)),
  old names of renames included, as patches without hunks. A PR without a protected or guarded file and off the owner
  paths passes, unless it changes only tests and docs ([timing-only fixes](#timing-only-fixes-scenarios-ql-37-to-ql-40)); one with such a file is RED for the owner's go, never the second check's. A list that cannot be read,
  is empty or may be cut is an error wrapping `ErrUnreadable` (QL-64).
- The second guard check keeps its rules ([below](#what-the-second-guard-check-may-clear-scenarios-ql-55-ql-56)): a file
  of the first list is the owner's alone; of the second list, only an ambiguous change of `Makefile` or `.golangci*` is
  checkable.
- The worker hears it at its push ([guard](guard.md#files-that-need-the-owners-go-gd-17)).

A dependency update by the project's bot (Dependabot, Renovate) that raises pinned versions in a workflow file gets no
new stop. It is recognised by having no task: the gate reads only the PRs of tasks, and a bot's PR merges by the forge's
auto-merge under the project's branch protection, as before. A task that takes such a PR over is a task like any other,
so its workflow change needs the go; the gate never exempts a PR by its author or branch name, which a worker's later
push would inherit.

## Owner paths (SCENARIOS QL-16, QL-48, QL-51, QL-55, QL-56, QL-58, QL-59)

`gate.owner_paths_file` names a file in the project's repo that lists the paths whose change needs the owner's go,
whatever the diff does: one glob per line in `allowed_paths` syntax (`dir/` holds everything below it, `*` stays
in one directory, `**` spans any), blank lines and lines starting with `#` ignored. It ships with the code, so a
change to the guard code and to its list are reviewed together.

After every other check is green and no go is bound to the head, `gate.Read` lists the PR's files once and reads
the list from the base branch (`forge.FileReader`), never from the PR head, so a PR cannot drop its own entry.
A renamed file counts under its old path too, here and for `quality.guard_paths`, where an old path that matches
is RED with `guarded file <old path>: moved away` whatever the diff does (QL-51). The old paths come from the
`rename from` lines of the diff (`forge.Patches`), unquoted where git quotes them; a diff that cannot be read, or a
rename without its old path, is an error wrapping `ErrUnreadable`.
The list file always counts as listed: editing it needs the go too. A match is RED with cause `owner` (event
reason `guarded_path`), reasons `changes owner paths: <files>` and `gate.OwnerPathsNeedGo`; the scheduler treats
it like a loosening guarded diff (QL-6): ready for go with one owner question (MG-15), and the go on that head
merges it. The `quality.guard_paths` loosening check runs too, and one RED names the findings of both, so the owner
sees everything the go releases and a go is not carried over a finding it did not name (MG-43).

Fail closed: a list missing on the base, an entry `allowed_paths` would refuse (absolute, `..`, a malformed glob)
or a forge without `FileReader` is the same RED with the cause as its first reason. A file list or list read that
fails (network, auth) is an error wrapping `ErrUnreadable`, retried like any unreadable gate, never a pass.

The list may have a second, checkable part: the line `[checkable]` (`gate.CheckableSection`), alone and at most
once, starts it. The entries before it are for the owner only; a file that matches only entries after it may be
released by the second check (`gate.OwnerList`: `OwnerOnly` and `CheckableOf`). A file both parts match is
owner-only, as is a file neither matches and the list file itself. A second section line, or any other line in square
brackets without a slash, is an invalid line, so a typo never becomes a glob. The gate and the companion rules hold
every entry of both parts: a PR on a checkable path is RED with cause `owner` until its head is cleared (below). An older fanind reads
`[checkable]` as a glob that matches only a root file with a one-letter name, so in practice nothing, and holds every
entry, so a rollback stays safe.

Shared ratchet files (SCENARIOS QL-59): a matched file that is an exact entry of `projects.<p>.scope_shared_paths`
(`Target.SharedPaths`) and that the PR only tightens is no changed owner path. The judgement is `loosen.Ratchet`
through `scope.DropTightened`, the same as the scope check (SC-34), and it fails closed: the file stays an owner path
when the forge refuses the diff for its size (QL-64), when the diff has no patch or more than one for it, when the file is
or was no regular file or the diff shows no mode (a pure rename), when a hunk's lines do not match its header counts
(a truncated patch, or a binary file with no hunks), when a hunk range starts at line 0 (a new, emptied or deleted
file), when the file is not on the base branch (moved in), when an added line is not a JSON value line
(`"key": N`) that swaps the number of a removed line with the same key in its hunk (so a number in a scenario ID or a
key, such as `VF-14` turned into `VF-9`, is never read as a limit; a patch of removals alone passes), and when any
line loosens. A diff or base read that fails and a forge without diffs (`forge.Patches`) are
an error wrapping `ErrUnreadable`. The list file itself and every glob entry are never exempt. The RED keeps its form
and names only the files still matched, so a PR on gate code that also tightens a shared file names only the gate
code.

fanin's own list is [`.fanin/owner-paths`](../../../.fanin/owner-paths), the whole wall of code that can give, carry,
skip or judge a go (SCENARIOS QL-58): scope checks and widening, the gate and its verdicts, quality guards, owner-only
actions and their authorisation (all of `internal/owner/`), merge policy, hold handling, the hooks that deny pushes, the
config code and schema that switch any of these, the list itself with the agent instructions (`.fanin/`, `.claude/`,
`CLAUDE.md`), CI and checks (`.github/`, `Makefile`, `scripts/`, `quality/`, `.golangci.yml`), path matching and the
review (`internal/pathglob/`, `internal/review/`), the forge code that reads a PR's diff, files, head, base, checks and
required contexts, the kept GitHub diffs and compare answers the gate reads (`internal/forge/github/cache.go`), the
scheduler readers that forward the owner-path list and the PR diff to the gate (`ci.go`, `reader_forward.go`,
`shape_pr_read.go`), the scheduler files that answer, carry, park, replay, bind, re-arm or accept a go (merge turn and
queue, the go's re-gate and review, held merges, repairs and phases of a standing go, the refusal of an overtaken go,
the replay after a restart, the learn task's go event, the analysis PR's standing go), and the store code that keeps the
go state (`internal/store/loop.go`, `internal/store/loopfacts.go`, `internal/store/restartfacts.go`). The scheduler
files that only route or count the `owner_go` event (`events.go`, `reconciler.go`, `state_budget.go`) stay outside: a
change there can lose a go, never give one, since the listed files decide what a go does. The present groups come first;
a new group is appended at the end of the file. An entry a wider entry covers is dropped.
`internal/gate/owner_paths_test.go` holds the wall as a list: each of its files, and every file below its directories,
must exist and be matched by the owner-only part, every entry must match a file of the repository (`.git` and `vendor/`
aside; the entries of the second guard check's code that is not built yet are the one exception), and no entry may be
covered by another. `internal/owner/` is one directory entry that holds every file below it, new and
nested ones too, and no entry names a single file of it (owner decision, 2026-12-25).

### What the second guard check may clear (SCENARIOS QL-55, QL-56)

`Target.GuardCleared` is the head the second guard check ([guard-check](guard-check.md)) cleared, empty for none.
Nothing sets it yet, so nothing passes that did not pass before; fanin's own list already names the paths of that
code. For a green PR without a go the gate evaluates both guard settings, `gate.owner_paths_file` and
`quality.guard_paths`, together with the [fixed protected paths](#fixed-protected-paths-scenarios-ql-60-to-ql-64-sc-66),
joins their reasons and decides in this order. "Guarded by either setting" includes the fixed paths:

1. The owner's alone, never `Result.Checkable`: a file of the first part of the list or the list itself; a list that is
   missing, invalid or that the forge cannot read; a file guarded by either setting that the PR moves away; and a file
   guarded by either setting that is in a workflow directory (`pathglob.WorkflowDirs`), under a `.claude/` directory at
   any depth, a `scripts/check-*`, `scripts/verify*` or `scripts/ci*` file (`pathglob.CIGuardPaths`,
   `pathglob.VerifyScripts`) or secret-like (`scope.SecretLike`), whatever the project's list says.
2. The owner's alone too: a definite loosening of a file on `quality.guard_paths` or `pathglob.LoosenCheckPaths`, which is every `loosen.Kind` but
   `Ambiguous`, and an ambiguous one whose diff the forge did not give. An ambiguous change with a diff is checkable.
3. What remains is `Checkable`. When `GuardCleared` equals the PR's head and neither is empty, the result is the green
   one, unchanged. Otherwise it is RED with cause `owner`, and `Result.GuardFiles` names the files that hold the PR.

One owner-only file makes the whole PR the owner's: it is not `Checkable`, `GuardFiles` is empty and a cleared head
releases nothing. A `quality.guard_paths` file that only tightens holds nothing, so alone it stays green and it is not
in `GuardFiles`; when it is of a kind of step 1 and another file holds the PR, the PR is still the owner's alone.
`loosen.Diff` is not run on a file only the owner-path list names: its word list is made for config lines and would
call Go code a loosening. A read that fails is an error also when the head is cleared.

## Timing-only fixes (SCENARIOS QL-37 to QL-40)

Owner rule: a timing failure is never fixed by a longer timeout, a retry, a sleep, `waitForTimeout`, `test.slow()`, a
skip or fixme, or retry config; the fix gives the production code a deterministic seam (a completion signal, a
settled state, an injected clock) and the test asserts on it. The gate enforces the mechanical part on every PR, not
only on fix tasks: `cmd/fanind` sets `Target.TimingCheck` for every target.

When every other check is green, or only the review is missing (`no_review`, so no review run is spent on such a
diff), `gate.Read` reads the PR's diff (`forge.Patches`) and `timingfix.Only` judges it. A pending or otherwise red
head reads nothing. The diff is timing-only when all of these hold:

- every changed file is a test file (`_test.go`, `*.spec.*`/`*.test.*` scripts, `_test.py`, `test_*.py`,
  `conftest.py`, a path under `test/`, `tests/`, `e2e/`, `__tests__/` or `testdata/`, or a Playwright, Vitest, Jest,
  Cypress or Karma config) or a Markdown doc; any other file counts as a seam change;
- every added code line of a test file is a timing line: it names a timeout, deadline, sleep, `.slow(`, retry or
  retries, a skip call, fixme, flaky or a Go `time.Second`/`Millisecond`/`Minute`; blank and comment lines do not
  count;
- every removed code line is a timing line too, or an added timing line only extends it by one insertion
  (`toBeVisible()` becoming `toBeVisible({ timeout: n })`);
- at least one timing line is added, so removing a sleep is never flagged.

Any other added or removed line (a new assertion, an emitted signal) counts as a seam and the gate stays as it was;
so does a test file without hunks (binary), which cannot be judged. A timing-only diff is RED with cause
`timing_fix` (event reason `timing_fix`, red cause `test`), the head, its first five timing lines as `<file>: <line>`
and `gate.TimingFixReason`. The scheduler treats it like a CI red: a `nudge-fix` round naming the reasons, no owner
question. The check runs before the owner-path and guard checks, so the worker fixes the diff before the owner is
asked for a go. A forge without `Patches` or any other diff read that fails is an error wrapping `ErrUnreadable`, never a pass.

A diff the forge refuses for its size cannot be judged either (QL-64). When every file of the complete file list is a
test file or a Markdown doc by its new name, the otherwise green PR is RED with cause `owner` and reason
`gate.TimingNotJudged`, joined after the findings of the owner-path and guard checks. Only the owner's go for that head
releases it, never the second guard check. With any other file the gate stays as it was.

The review prompt and every prompt that fixes a failing test carry the same rule (`prompt.TimingRule`, QL-40): the
`nudge-fix` round, the ci hold fix task (`CIFixGuide`), the suspect-test fix task (`SuspectFixGuide`) and the flaky
triage's fix task (`FlakyFixText`). They also require a `Root cause:` section in the PR description that names the
cause, not the symptom. A diff that raises a timeout next to a real seam passes the gate; the review judges it.

## Docs-only (SCENARIOS GH-12)

`gate.DocsOnly(files)`: the list is non-empty and every path starts with `docs/` or ends in `.md`, except any
`CLAUDE.md` and anything under a `.claude/` directory, which count as code.

## Waits (SCENARIOS GH-6, GH-7, GH-20, GH-29, GT-4)

`gate.NewWatcher(reader, clock, limits, project, task, target)` runs one task's gate with the `gate` limits of the
project config. `Turn(ctx, timers, state)` reads once and returns a `Step`: a final result, a final error, or a
timer row it armed through `timers` (a `store.Tx`) to come back. A timer that cannot be armed is an error. The
`State` counts what the episode used up; the caller keeps it with the task, and a new head starts from the zero
state. A webhook may re-gate before the
timer is due; every turn counts.

| Case | Timer | Limit | Then |
|---|---|---|---|
| Read failed | `gate_retry`, 60 s, doubling (60 s, 2, 4, 8 min) | 5 failed reads in a row | `gate unreachable` (`gate.ErrUnreachable`), no verdict, nobody nudged |
| Forge rate limit (`forge.ErrRateLimited`) | `gate_retry` at the reset plus `gate.RateLimitMargin` (5 s); uses up no wait and no read error | `gate.rate_limit_resets` (default 3) guessed resets in a row; a reset the forge named is not counted (GH-103), such limits end after `gate.KnownRateLimitMax` (6 h) since the first without a good read | `gate unreachable` naming the count or the time, one question (GH-94) |
| GitHub PENDING | `gate_wait` every 30 s (`gate.WatchInterval`) within a wait of `watch_timeout` | `max_waits` | RED `still <reason> after <n> waits`; with `Result.Unposted` and nothing running RED `never_started` `required check <name> never started on <sha>` after `required_wait`, RED `behind` when the head lacks base commits (GH-59); with a check running, `required check <name> never posted after <n> waits` (`required checks <a>, <b> …` for more) |
| Forge network failure (refused, DNS, timeout, 5xx; `forge.ErrNetwork`) | `gate_retry`, 60 s, doubling, capped at 10 min (`gate.NetworkBackoffMax`); uses up no wait and no read error | `gate.network_outage` since the first failure in a row | `gate unreachable`, a retryable question with `retry gate` recommended (GH-57) |
| Forge network failure in a review, a verify or the catch-up before them (GH-112) | `gate_retry`, the same backoff; no attempt counted | `gate.network_outage` since the first failure in a row | `forge unreachable since <HH:MM UTC>: <error>`, one question, no project hold (GH-113) |
| GitHub verdict after a wait | `gate_settle`, `settle`, once | | the next read is final |
| Gitea `no checks` | `gate_poll`, `poll_interval` | `noci_after_polls` | `NOCI` |
| Gitea other PENDING | `gate_poll`, `poll_interval` | `max_polls` | RED `still <reason> after <n> polls`; with `Result.Unposted` RED `unposted` `required check <name> never posted after <n> polls` |

A GitHub wait is a watch: the first PENDING read opens a wait of `watch_timeout`, and the gate reads again every
`gate.WatchInterval` inside it, so checks that turn green, or a mergeable state GitHub has just computed, are read
within 30 s. A PENDING read after the wait has run out opens the next wait.

An invalid target is final at once with `forge.ErrInvalidRequest`; a read refused as `forge.ErrAuth` or
`forge.ErrNotFound` is final at once with that error, since no retry can help (GH-57).

## PR hygiene (SCENARIOS PH-1 to PH-24)

`internal/hygiene` and `sched.PRHygiene` run on every reported PR head after the head check and before the scope
check and the gate, so no review or nudge is spent on what needs no judgement and no LLM is called:

- **Title.** A title that fails `^<type>(\(scope\))?!?: \S` (types of `worktree.Types`) is set through the forge's
  `SetTitle` (`gh pr edit`, Gitea `PATCH /pulls/{n}`) to `hygiene.Rewrite`: the task title when it already matches,
  else `<type>: <task title>` with the head branch's type or `feat`.
- **Behind base.** In the worktree of the task that owns the PR now (`worktree.Prefix`), provided it has the head
  branch checked out, else the one that has it, `git fetch origin <base> <branch>`. When `origin/<base>` is already in `origin/<branch>` nothing is
  done (PH-6). Otherwise the remote head is merged into the local branch first (`git merge --no-edit
  origin/<branch>`, a fast-forward when possible, never a reset or rebase; PH-5), then `origin/<base>`, then
  `git push origin HEAD:refs/heads/<branch>`. A refused push fetches again and runs the whole sequence once more
  before it is an error (PH-7). A branch without a worktree (an opencode sandbox) is skipped. A conflict, with the
  remote head or the base, is aborted and left to the gate, which reads `CONFLICTING` and sends the conflict nudge
  (CF-1, CF-2, CF-5, CF-6); this is the only repair that ends in a worker nudge.
- **Tree in use (PH-21 to PH-24).** The merge runs in the task's own worktree, guarded in place rather than in a
  throwaway worktree: the smaller change, and both callers (`hygieneHead` and `catchUpThen`) get it from
  `hygiene.Tidy`. Before any merge it reads `git status --porcelain --untracked-files=no` (without the optional index
  lock, so the read never blocks the worker's git) and `MERGE_HEAD`. A changed tracked file or an open merge is
  `Report.InUse`, with the worktree and the files: no merge, abort or reset follows. Untracked files do not count,
  since git never overwrites them in a merge and workers keep scratch files such as PR images there. `git merge
  --abort` runs only on a conflict of the merge this call started (exit code 1 with `MERGE_HEAD`); a merge git refused
  is checked again and is `InUse` when work appeared meanwhile. The reset after a failed merge check (PH-17) is `git
  reset --keep`, which never drops an uncommitted change. On `InUse` the scheduler asks the runtime's newest event of
  the run's worker (`watch.worksInTree`): working, answered in its pane, held by its own background work, or a status not
  read or lost is at work; idle, quiet, in a dialog or gone is not, so a reported worker idle in its pane ends the
  wait. At work: no question, and hygiene waits behind a timer of `gate.RetryInterval`, looking only at the worker
  until it stops. The timer is `head_retry` for a reported head and `gate_retry` for the catch-up before a review or
  verify, whose task is gating: `head_retry` drives only a running task. Not at work: one question,
  `PR hygiene #n: uncommitted work in the worktree: …`, that names the worktree, the files (ten at most) and an open
  merge, recommends `retry gate` and lists `cancel` last; it is not auto-answered. A clean tree is merged whether or
  not the worker works.
- **Project rules.** With `pr_title_pattern` or `commit_trailers` set, `hygiene.Check` runs on the head after the
  repairs (the commits come from `Forge.Commits`; a key counts when any commit carries it as a trailer). A broken rule
  is `Report.Violations`: the scheduler sends one `nudge-hygiene` with the exact corrections, sets the task back to
  running and gates nothing; the nudge counts no fix round (PH-10). After `sched.RuleNudges` such nudges on a task the
  head is gated (PH-12). Unreadable commits are `hygiene.ErrCommits`, handled like any hygiene failure.
- **Leftovers (SC-63).** In a project with `scope_mode: advise`, `hygiene.Tidy` names PR files in a folder `.shots`, `shots`,
  `.screenshots`, `.logs`, `.idea`, `.vs` or `__MACOSX`, and files named `.DS_Store`, `Thumbs.db`, `desktop.ini`, `*~`, `*.swp`,
  `*.swo`, `*.orig` or `*.rej` outside a `testdata` folder, unless the base branch has that very file. They go into `Violations` like a broken project rule. A file
  list or base file that cannot be read is `hygiene.ErrFiles`, never "no leftover".
- **Numbers (PH-18, PH-19).** `hygiene.Tidy.NumberCheck` (on in `cmd/fanind`) reads `origin/<branch>` against
  `origin/<base>` in the same worktree after the catch-up. (a) `hygiene.BodyNumbers`: on a PR body line that says
  something is added (add, new, create, introduce, renumber), a numbered file name (`0082_x.sql`), a `migration NNNN`
  or `ADR-NNNN` number of a `clash_series` series the diff touches, or, on a line that says "scenario", a scenario id
  (`GH-76`, `UI-R34`) must be in the diff; a stale one is a violation naming it and what the diff has. (b)
  `hygiene.Duplicates`: two tracked files of one series with the same number, one of them not on the base (a merge of
  the base kept a number the base took), is a violation to merge the base, renumber and push. Both ride the
  `nudge-hygiene` path of the project rules (no fix round, `RuleNudges`), so the worker is sent back before the review
  and nothing reaches the base. A git answer it cannot read is `ErrGit`, never a pass. The review prompt tells the
  reviewer that fanind has checked these numbers and that no follow-up is filed for a mismatch (PH-20).
- **Scope and required checks** stay Go too: `fanin/scope` is posted next (SC-2) and the gate holds a head without
  any CI check PENDING `no checks`, never green.

A repair that moved the head or the title makes the scheduler read the PR again, so scope and gate see the new
head. An unreadable worktree (`git status` or `MERGE_HEAD`) is `hygiene.ErrStatus`, never clean: both callers try again
with the backoff of PH-14 until `gate.network_outage` is spent, then ask the owner (PH-24). A failed title, fetch, merge (not a conflict) or push is `hygiene.ErrTitle`, `ErrGit` or
`ErrPush` (a push refused twice); the scheduler reads the PR once more: merged (the owner's squash merge deleted the
branch), it ends the task through the merge path with `merged outside fanind: #<n>` and runs the post-merge hook
(PH-8); otherwise it asks the owner once (`PR hygiene #n: …`) and gates nothing.

## A failed review keeps a driver (OC-39)

A head with no review gets fanin's review run once its checks are green. A run that fails (unreadable comment, killed
run, runtime error) is retried through a gate timer after `gate.RetryInterval`; the `sched.ReviewAttempts`-th failure on
one head hands the task to the owner with one question that names the review failure (`gateBroken`). A run a restart cut
off is run again and counts no try. If recording a failure fails in the store, the gate wait is kept, so the reconciler's
`no_gate` repair reads the gate again and starts the review; a `no_gate` loop that still ends in the owner question
names the failed review (`sched.ReconcileReviewDetail`), never only the generic loop text.

A review comment is read from its `## PR quality review` heading on; text before it, even on the heading's line, is
dropped and logged (`review.ReviewPreambleDropped`). A comment with no such heading is unreadable.
