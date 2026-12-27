# ADR-0039: The full CI runs at the merge turn, then one run lands a train of PRs

Status: accepted (owner, 2026-12-27). The owner ordered stages 1 and 2 and fanin-1407. Built so far, and called by nothing yet: the forge and git parts of fanin-1860. It amends [ADR-0035](0035-ordered-merge-turn.md), whose option C it takes up,
and changes the merge safety argument of [ADR-0015](0015-serial-merge-under-a-project-lock.md) in stage 2.

## Context

With the ordered merge turn a PR is caught up once and lands alone: one CI round per merge. Measured on 2026-12-27 over
12 hours and six GitHub projects:

- The forge's runners are the narrow place: 33,700 job minutes, 47 jobs at once on average, a median wait for a runner of
  15 minutes in honeycomb and 6.5 in fanin, while three of five worker hosts were idle.
- fanin merged two PRs an hour; seven ready PRs stood in the line and 220 queued tasks waited for one of the open PRs.
- Job minutes per merged PR: honeycomb 2,300 (7 merged), Stella 345 (22), fanin 330 (22), skipper-cd 180 (10).
  Cancelled runs took 27 % of all minutes, honeycomb's browser tests alone 29 %.

### What the spike found

Read-only: a clone of this repository, run lists of the forge, and GitHub's documentation.

| Question | Finding |
|---|---|
| Can CI run on a ref fanind pushes? | Yes, when the workflow lists the ref under `on: push`. Checks belong to the pushed commit. `workflow_dispatch` is no way: on a PR's head branch its checks [satisfy no required check](https://docs.github.com/en/pull-requests/collaborating-with-pull-requests/collaborating-on-repositories-with-code-quality-features/troubleshooting-required-status-checks) |
| Is a skipped job harmless? | No. A job skipped by an `if:` reports success (same page), and fanin's gate lets `skipped` pass too. A costly job that is merely skipped would look green |
| Can the landed tree be known before the merge? | Yes. For the last 300 squash merges `git merge-tree --write-tree <parent> <PR head>` (git 2.56) gave the tree GitHub landed, 300 of 300, 24 of them with a head behind the base |
| Can heads be stacked without their catch-up? | Mostly. The same 300 PRs, pure base merges stripped, stacked in merge order: with 2, 3 and 4 members 5, 12 and 23 of the 300 members conflicted with an earlier member. Every train without a conflict (145 of 150, 90 of 100, 56 of 75) gave exactly the tree `main` had |
| How often is a PR red after its catch-up? | 11 to 13 % of the finished CI runs on a base-merge head failed (fanin 35 of 275, honeycomb 16 of 130, Stella 12 of 107, skipper-cd 11 of 92) |

The spike pushed no ref. Proven afterwards on a real PR of this repository (fanin-1860, 2026-12-27): the owner's orchestrator
pushed a PR's head to `fanin/full-proof`. The run it started (event `push`) showed in the check runs of the commit, in
`gh pr checks` and in the PR's `statusCheckRollup`, with the PR's head commit. The run's own `pull_requests` list was empty, so
checks are read by commit, never through the PRs a run names. Such a ref is never pushed by hand; only fanind pushes its two refs.

One successful PR run costs 169 job minutes in honeycomb (browser tests 114, mutation 19), 62 in Stella (e2e 55), 55 in
fanin (shuffled tests 18, render 7, integration 2) and 20 in skipper-cd (browser tests 12), the mean of six runs each.

## Options

When the costly part runs (it is mandatory once on exactly what is merged, whichever is chosen):

- **On every push**, as today.
- **On a head whose review is ready.** A red browser test shows before the turn. But the catch-up at the turn makes a new
  head, so the run is needed again: about 3 full runs per merged PR (estimate).
- **On the head with the merge turn.** About 1.5 full runs per merged PR (estimate). A red one shows late and costs the turn.

What starts the costly part:

- **A. A label on the PR.** It stays on the PR, so every later push runs the costly part again, unless fanind removes it
  first; a push can overtake that. Without the label the heavy jobs are skipped, which reads as success.
- **A2. The PR stays a draft until its review is ready,** and the workflow skips heavy jobs on drafts. The skipped jobs read as success, fanind
  must turn the PR back into a draft in every fix round, and a draft already means "never merge without the owner" (MG-19). It cannot test a train.
- **B. `workflow_dispatch` by fanind.** Its checks do not count for the PR.
- **C. A re-run of a light run,** as honeycomb does for release PRs. The gate check stays red until then, so "quick part
  green" cannot be told from red, and it cannot test a train.
- **D. A push of the head to a ref of fanind's own.** The workflow lists the ref; the same way serves a train.

How a train lands:

- **E. Fast-forward the base to the tested commit.** Atomic, and the tree is the tested one by construction. But the PRs
  show as closed, not merged; the merged state, the squash record, `scripts/ci-reuse.sh` and release tools read that. fanind would push to `main`, which no part of it may do.
- **F. The forge's own merge queue.** It knows no hold of fanin and no line, needs `fanin/review` and the go posted on
  its merge groups, merges on its own and does not exist on Gitea (ADR-0014).
- **G. One squash merge per member through the forge, each tree predicted before and checked after.** Not atomic: a stop in
  the middle leaves a prefix on the base.

How a red train is split:

- **H. Drop the newest member and test again.** Up to n runs, one at a time.
- **I. Bisect.** Fewer runs for long trains, no gain up to four members.
- **J. Test every prefix at once.** One round, but n runs each time, on the runners that are the narrow place.

## Decision

The costly part runs at the merge turn. D, G and H, in three stages, ordered by job minutes saved per effort. Each stage ships alone and is off by default.
Stage 2 is built right away but switched on only after stage 1 has measured the red rate at the merge turn.

| Stage | Saves in 12 h | Effort |
|---|---|---|
| 1. Full set at the merge turn | 15,500 to 19,800 job minutes, 46 to 59 % | 4 tasks |
| 2. Merge train | about 1,700 more, and up to four merges per CI round instead of one | 5 tasks |
| 3. Finished PRs free their place | none; it uses the idle hosts, and before stage 2 it would only make the line longer | 1 task |

### Stage 1: the full set runs at the merge turn

- **Quick and full.** `gate.full_checks` names the checks of the costly part; every other check is quick. Quick checks run
  on every push. Unset, everything stays as it is.
- **Signal.** When a PR has the turn and is up to date with the base, fanind pushes its head to the ref `fanin/full`. The
  project's workflow runs the costly jobs on `push` to that ref only. There is one ref per project, as there is one turn; a
  concurrency group on it cancels a run that a newer head replaced.
- **Forks.** A fork's code is never pushed to any ref of fanind's, neither `fanin/full` nor `fanin/train`, alone or merged into a
  train's tip, since a push run sees the repository's secrets. So a fork's PR never gets a proof, and fanind never merges it while `gate.full_checks` is set. It does not
  take the turn; fanind asks the owner once. It lands when someone who has read the change brings it into a branch of the repository: that
  branch's PR is an ordinary one, and the fork's PR is closed. A PR whose origin cannot be read counts as a fork's.
- **What the gate says.** Quick checks green and the review ready is "quick green": enough to enter the line and to take the
  turn, never enough to merge. "All green" also needs every name of `gate.full_checks` with the state `success` on that
  very commit. For these names `skipped`, `cancelled`, absent and unreadable are not green.
- **One summary job.** The workflow ends in one job (`if: always()`) that fails unless every costly job succeeded; it may
  accept a skip only for a reason it checks itself, such as no app file changed. `gate.full_checks` names that job (`full set`), so a
  new shard cannot be forgotten. A light run never reports `full set` as success.
- **The switch.** Merging a project's workflow change alone changes nothing. The repository variable `FULL_AT_TURN` decides:

  | Value | What runs |
  |---|---|
  | unset, or anything else than the two below | every run is full, as today |
  | `release` | only release PRs run light, everything else runs full |
  | `true` | the costly jobs run only on `fanin/full` and `fanin/train`; release PRs run light too |

- **The order.** First the workflow is merged, then branch protection requires `full set`, then the variable is set. The other way round is
  unsafe: while `full set` is not required, the skipped costly jobs count as success and a light PR could merge without them. Switching back goes in reverse, the variable first.
- **What a release PR is.** Its branch has exactly the name release-please uses in that repository and its author is the release app or bot. Anything else,
  such as another branch with the same prefix, runs full.
- **Quick jobs count in the full set.** A quick job that is skipped on a push to `fanin/full` becomes the newest check of its name on that commit and
  hides a red or unfinished one of the PR's run. So `full set` is green only when every quick job is proven green for that very commit: it runs in the same run, or the
  summary job reads the PR's run of that commit, which must be complete with every quick job `success`. Missing, pending, skipped or unreadable is red. No PR run exists for the commit of a
  train, so there the quick jobs always run.
- **The proof.** The merge call takes a proof: the tested commit, its tree and its green full checks. Under the project lock
  fanind reads the base head, computes the tree the merge will give and refuses the merge when it is not the proven tree,
  or when any part cannot be read. No code path merges without a proof while `gate.full_checks` is set.
- **On the forge.** Branch protection requires the quick checks and `full set`, so the forge's auto-merge, such as a Dependabot workflow's, waits for it like any
  other merge. `full set` never runs on the head of a train member, so before stage 2 is switched on the status `fanin/full` is required in its place. fanind posts that status on the PR head as
  success right before the merge, never earlier, and sets it to pending when the merge does not happen. So a merge by hand is
  blocked too. fanind never takes this status as its own proof, and the gate treats it as fanin's status, not as a
  required check that never started.
- **Red.** A red full set is a red CI: the PR leaves the line, the worker gets the log, the next PR takes the turn.
- **Release PRs.** A release PR is rewritten on every push to the base and ran its CI each time: in seven days 213 runs in
  Stella (118 finished) and 162 in skipper-cd (148 finished). It waits for the owner's go, so it is not in line, and its full set
  runs only after the go, when it is about to be released. The go is for quick green; the merge still needs the full set green on that head.
  Of the finished runs' minutes about 600 in 12 hours are costly ones (estimate); they are part of the saving below, not on top of it.
  A release PR runs light only with the switch at `release` or `true`. honeycomb already does this with a light run whose gate check stays red. Risk: a release-only failure shows after the go, and a push to the base replaces
  the head and ends the go, unless `merge.release_freeze: auto` holds the other merges (MG-31).

The saving is an estimate. It counts every PR run of the 12 hours as one full run (run-equivalents: honeycomb 95, Stella 123, fanin 131, skipper-cd 89) and
keeps 1.5 to 3 full runs per merged PR:

| Project | Costly minutes per run | Saved in 12 h |
|---|---|---|
| honeycomb | 132 | 9,900 to 11,200 |
| Stella | 55 | 3,200 to 5,000 |
| fanin | 27 | 1,700 to 2,600 |
| skipper-cd | 12 | 700 to 900 |

The browser tests' measured 29 % (9,800 minutes) agrees with honeycomb's row within about 10 %. The savings overlap with the
27 % of cancelled minutes and must not be added to them.

### Stage 2: the merge train

- **Members.** The PR with the turn leads. Behind it, in line order, board PRs that are quick green, reviewed, under no hold and,
  where they need it, have the owner's go. A train never waits to fill. A PR that conflicts with an earlier member, or adds a series number an earlier one adds, stays in
  line for the next train.
- **Never.** A fork's PR boards no train, neither as leader nor behind one (stage 1, Forks). The build checks every member again before it pushes `fanin/train`.
- **Alone.** A release PR, and a PR that changes a workflow, a guard path or the owner-path list, rides alone: it changes
  the rules the others were judged by.
- **Build.** In its own bare repo ([`own_repo.go`](../../../internal/sched/own_repo.go)) fanind starts at the base head M0. For each member it merges the
  approved head onto the tip and commits the tree as one squash-shaped commit, so T1 to Tn are the trees the squash
  merges must give. It pushes the tip to the ref `fanin/train`, where the project runs the quick and the full set. No member's branch is touched, so its head, review and go stay valid.
- **Size.** At most four. CI runs per settled PR (landed or proven red), when each member is red with probability p:

  | p | alone | 2 | 3 | 4 | 6 | 8 |
  |---|---|---|---|---|---|---|
  | 0.05 | 1.00 | 0.56 | 0.43 | 0.38 | 0.36 | 0.38 |
  | 0.12 (measured) | 1.00 | 0.65 | 0.58 | 0.58 | 0.66 | 0.78 |
  | 0.20 | 1.00 | 0.76 | 0.76 | 0.83 | 1.04 | 1.31 |
  | 0.30 | 1.00 | 0.89 | 0.99 | 1.16 | 1.58 | 2.07 |

- **Red train.** The newest member drops out and the shorter train is tested. When it turns green it lands, and the member dropped last is
  the red one: it was green without it and red with it on the same base. That member goes to its worker with the log of the smallest red train; those dropped before it keep their place. A
  leader that is red alone is the red one. A red check is never run again to get green.
- **Landing.** Under the project lock, in line order, for each member k:
  1. The base head is the one fanind left there (M0, or its own merge k-1), and the member still has the approved head and config, a ready review, its go and an open PR.
  2. The predicted tree of the base head and the member's head is Tk.
  3. `fanin/full` is posted on the head, then the squash merge is called, bound to that head.
  4. The merge commit is read from the forge: its parent is the base head of step 1 and its tree is Tk.

  The last tree is Tn, the tested one. The store records each member when step 4 holds; no event says "train landed" before the
  last one.
- **Post-merge hooks** run after the last merge, one per member in line order. The trees between T1 and Tn were never tested, so none of them is
  deployed.
- **The turn.** A train is one turn: `MergeTurnLimit` counts for it as a whole.
- **Forge.** GitHub first. A Gitea project keeps the turn of stage 1 until its CI on a pushed ref is proven.

**The merge safety argument.** MG-29 says that a head without the current base never merges. Its purpose is that no untested tree lands. For
every merge outside a train the rule stays as it is. A member's head does lack the members before it; it merges only when the base is exactly
the one its train was built on and the merge gives exactly the tested chain. If either is not proven, the
member is a stale head and does not merge. This is the one change of the safety argument.

**The owner's go.** A go is for one PR and one head, never for a train (MG-12, MG-34). A PR that needs it boards only after it
was given. The train does not touch the head, so the go stands without `go_carried`. A push, a changed config or a withdrawn go ends the
membership (MG-50). A go never covers another member, and no question asks for a train.

**Failure paths.** All fail closed:

| What happens | What fanind does |
|---|---|
| The tree or the parent after a merge is not the expected one | Stops, records the merge as it is, sets a `merge` hold and asks the owner with both trees. It reverts nothing itself |
| The forge fails in the middle | Reads the PR again. Merged: step 4 decides. Open: the usual retries, then the train stops. Unreadable: nothing is claimed, no further merge, the owner is asked |
| The train stops after k of n | Only the k members are recorded as merged; the rest keep their places. The base now has an untested tree: fanind runs the quick and the full set on the base head, and nothing merges and no hook runs before that is green. Red opens the usual CI hold |
| A member turns red, gets a push, loses its go, becomes a draft or is closed before the landing | It leaves. The others keep their places and form a new train, which needs a new CI run |
| The same during the landing | The members before it are merged. The train stops after them as above, and those behind it ride the next train |
| The base moves without fanind | The train is dissolved and built again. Its lost result counts in `fanin_green_discarded_total` |
| fanind restarts | The train, its trees and its members are stored. Each member is read from the forge and the landing goes on from step 1 or 4. A member that is not merged but already has `fanin/full` as success gets it set back to pending first, also when its train is gone; if that write fails, nothing merges and it is retried. The same holds for a single PR of stage 1 |

**The runs on `main`.** `scripts/ci-reuse.sh` compares the tree of `main` with the PR head, which differs for a train member. It must accept the
train's green commit with the same tree instead. A push of a member before the last has no tested tree; its run may be skipped only when the next member's
commit is already on `main`. Without this change each member costs a full run on `main` and the saving is gone.

The saving is an estimate: 58 % of the final run of each merged PR remains, so 42 % of about 169, 62, 55 and 20 minutes for 7, 22, 22 and 10 merges
is saved, about 1,700 minutes in 12 hours. The larger gain is the pace: up to four merges per round, and no second review round, since no head changes.

### Beside the stages

Two measures need no stage and keep the rule that the full set runs once on GitHub on exactly what is merged.

**CI of a head the review sent back is stopped (fanin-1407).** The worker will push a new head, so the rest of the run is waste.

- Saving: not measured. About 450 job minutes in 12 hours after stage 1, if one refused review per merged PR stops half of a quick run (estimate). Before stage 1
  it is more, as the costly jobs run then too. It needs `gate.review_parallel` (GH-46): without it the review starts after CI and nothing is left to stop.
- Mandatory: a stopped run is never green. fanind marks the red as the review's, not as a CI failure.
- Risk: a head can become ready without a push, by an edited PR text (GH-91) or an arbiter's ruling. Its stopped CI must then start again on the same head.
- Fit: it stops only runs of that PR's own head, never `fanin/full` or `fanin/train`; a member that leaves a train replaces the train's run by itself.
  It can ship before stage 1 and shrinks the 27 % of cancelled minutes only in part, since most of them come from new pushes.

**Heavy tests run on an idle worker host before the push.** An opt-in heavy step of the project runs on a host with room; a red one goes back to the worker.

- Saving: about 700 job minutes in 12 hours (estimate): one full set in four that would be red at the turn is avoided. The larger gain is the turn,
  which a red full set wastes, and a lower red rate, on which the size of a train depends.
- Mandatory: the binding full set stays on GitHub. A green run on a host is a hint for the worker; no gate, no status and no merge proof reads it.
- Risk: browser suites load a host that other workers share, so the step uses the heavy place of the host (AW-19) and is skipped, not waited for, when none is idle.
  A host differs from the runner, so either result can be wrong.
- Only the project's own branches, never a fork's code. No self-hosted runner is attached to a public repository: a fork's PR could run its code on it.
- Order: after stage 1, before stage 2.

### Stage 3: does a finished PR count against `max_parallel`?

Today a gating task takes no worker slot (CH-9). But a project with `serial_parallel: optimistic` or `disjoint` admits a task only while
fewer than `max_parallel` tasks hold the project, and every open PR is a holder until it merges. That is why tasks queue
while hosts are idle.

The rule: a PR in the merge line is finished and frees its place, up to `merge.free_places` of them (default 0, today's
behaviour; 4, one full train, is the recommended value). Every further finished PR counts again.

- At most `max_parallel` workers run, and at most `max_parallel + merge.free_places` PRs hold the project, besides those that wait for the owner
  (CH-110). When the line is longer than one train lands, nothing new starts, so the line cannot grow without end.
- A PR whose quick checks or review still run is not finished and counts. One that turns red leaves the line and counts again; its
  return waits for a slot as in CH-10.
- `disjoint` still refuses a task whose files overlap with a finished PR. `lanes`, plain `serial` and projects without `serial`, which `max_active_prs`
  bounds, stay as they are.

## Tasks

Each task writes its scenarios first and takes the next free scenario IDs then. Existing test files are extended where named. A project's workflow and branch
protection are guard changes and need the owner's go. The project workflows ship dormant behind the repository variable
`FULL_AT_TURN` (stage 1, The switch), the light release run included. A row without a task ID is not ordered yet.

| Stage | Task | Files | Tests |
|---|---|---|---|
| 1 | fanin-1859. Gate: quick green and all green | `internal/config`, `internal/gate/github.go`, `internal/gate/phase.go`, `docs/dev/spec/gate.md` | `internal/gate/github_test.go`, `internal/gate/phase_test.go` |
| 1 | fanin-1860. Forge: push a ref, read checks of a commit; proof on a real PR | `internal/forge/github/`, `internal/sched/own_repo.go`, `cmd/fanind/forge.go` | `internal/forge/github/write_test.go`, `internal/sched/realgit/` |
| 1 | fanin-1861. Line: the turn starts the full set, the merge needs the proof | `internal/sched/merge_queue.go`, `merge_serial.go`, `merge_regate.go`, `base_sync.go`, a migration | `internal/sched/merge_queue_test.go`, `merge_guard_test.go`, `internal/store/merge_turn_test.go` |
| 1 | fanin-1862, honeycomb-826, stella-217, skipper-cd-328. Project workflow and protection | `.github/workflows/` and the gate script of each project | the project's own script tests |
| beside | fanin-1407. Stop the CI of a refused head | set by that task | set by that task |
| beside | Heavy step on an idle host before the push | `internal/config`, `internal/verify`, `docs/dev/spec/worker-contract.md` | `internal/verify` |
| 2 | fanin-1863. Store: a train and its members | `internal/model`, `internal/store`, a migration | `internal/store/merge_train_test.go` |
| 2 | fanin-1864. Build and test a train, split a red one | `internal/sched/merge_train.go`, `own_repo.go` | `internal/sched/merge_train_test.go`, `internal/sched/realgit/` |
| 2 | fanin-1865. Land it, with every failure path and the restart | `internal/sched/merge_train_land.go`, `merge_serial.go`, `restart_phase.go` | `internal/sched/merge_train_land_test.go`, `crash_merge_test.go` |
| 2 | Reuse on `main`, the train ref in the workflow | `scripts/ci-reuse.sh`, `.github/workflows/ci.yml` | `scripts/test-checks.sh` |
| 2 | fanin-1866. Show a train in the snapshot and the gate sentence, metrics | `internal/api`, `internal/metrics` | `internal/api/gate_view_test.go`, `internal/metrics/metrics_test.go` |
| 3 | `merge.free_places` in the admission | `internal/config`, `internal/model/pileup.go`, `internal/sched/pileup.go` | `internal/model/pileup_test.go`, `internal/sched/serial_optimistic_test.go`, `serial_disjoint_test.go` |

## Test plan

Manual clock, real SQLite, a hand-written fake forge that computes trees; the cases marked git also run with a real repo under `-tags integration`.
Every "nothing merges" is asserted next to a positive signal, such as the recorded stop event.

Stage 1:

1. Quick green without the full checks enters the line and takes the turn; the merge call is not made.
2. Table: each full check absent, pending, skipped, cancelled, failed or unreadable merges nothing; only `success` on the same commit merges.
3. Only the PR with the turn is pushed to `fanin/full`, once per head, after its catch-up. A fork's PR, and one whose origin cannot be read, takes no turn, is never pushed and asks the owner once.
4. The base moves after the full run: the predicted tree differs, nothing merges and the PR catches up again.
5. A refused push of the ref, or a merge-tree error, keeps the turn, merges nothing and is retried.
6. `fanin/full` is success only right before the merge and pending after a merge that did not happen, also after a crash between the two.
7. A red full set sends the worker back with the log and passes the turn on.
8. A restart while the full set runs keeps the turn and pushes no second time.
9. Without `gate.full_checks` the gate and the merge behave as before.
10. A release PR gets the full set only after the go, and merges only when it is green; a new head ends the go.
11. The project's script tests, each value of `FULL_AT_TURN`: unset, empty and unknown run everything; `release` runs only the release PR light; `true` runs the costly jobs on the two refs only.
12. A branch with the release prefix but another name, or with the exact name but another author, runs full.
13. Table for `full set` on `fanin/full`: a quick job red, pending, skipped, missing or unreadable in the PR's run of that commit, or only green on another commit, makes it red. On `fanin/train` the quick jobs run.
14. A light run never reports `full set` as success, so an auto-merge does not get past it.

Beside the stages:

1. A refused review stops the runs of that head only; the red names the review. The same head turned ready without a push runs its CI again before it can merge.
2. A green heavy step on a host leaves the gate, the statuses and the merge proof unchanged; a red one goes to the worker; no idle host skips it.

Stage 2:

1. n ready PRs land in line order after one CI run, and the last landed tree is the tested one (git).
2. A red train drops the newest member and tests again; the member dropped last gets the log, the earlier dropped ones keep their places. Table: the red one is first, in the middle, last; two red ones.
3. A tree mismatch after merge k: hold, owner question with both trees, member k+1 is not merged.
4. A forge error at merge k, answered afterwards as merged, open and unreadable: only proven members are recorded, and no event claims the train.
5. After a stop at k of n no merge and no hook runs until the base head is green; a red base opens the CI hold.
6. A member turns red, is pushed, loses its go, becomes a draft or is closed: before the landing the rest form a new train; during it the members before it stay landed.
7. The base moves between build and landing, and between two merges: no further merge, and the discarded result is counted.
8. A PR that waits for the go does not board; a go given later boards the next train; a member's go is not carried or ended by the train.
9. A fork's PR, ready in every other way, is never a leader or member, and no pushed `fanin/train` tip holds its commits or changes; the own PRs around it form the train. A conflict with an earlier member, a second PR with the same series number, a release PR and a workflow change do not board beside others.
10. A crash before and after each of the four landing steps, then a restart: no member merges twice, none is lost, and no unmerged head keeps `fanin/full` as success.
11. A stale head outside a train still never merges (the tests of MG-29 stay unchanged).
12. `ci-reuse.sh`: the train's green tree is reused; an unknown tree, a red train or an unreadable answer is a full run.

Stage 3:

1. With `free_places: 2`, `max_parallel` holders and two of them in line, two more tasks start; a third finished PR frees nothing.
2. A PR that leaves the line counts again at once, and its return waits for a slot.
3. An unreadable line starts nothing. `free_places: 0`, `lanes` and plain `serial` admit as before.

## Consequences

- The runners do the costly work about once per merge instead of once per push, and a train shares even that run.
- A worker learns of a red browser test only at the merge turn. More PRs turn red there than the 11 to 13 % of today, which were tested on every push. Stage 1 must
  measure this rate before stage 2 is switched on: above 20 % a train of two is the better size.
- A train is not atomic. A stop leaves an untested prefix on the base; the hold and the run on the base head bound it, and no
  hook deploys it.
- The prediction relies on the forge and git merging alike. The check after each merge finds a difference, at the cost of a stopped line.
- Each project must split its workflow and change its branch protection, and a wrong split fails closed: a PR that cannot merge.
- Revisit the size and the split rule with the measured red rate, and option E if the forge can mark PRs as merged by a push.
