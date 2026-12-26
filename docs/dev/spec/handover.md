# Handover spec

Status: implemented in `internal/prompt` (`Handover.Markdown`) and `internal/sched` (`handOver`).
Direction: [concept](../concept.md) C-BUDGET. Scenarios: AW-10, WD-5, AW-35 to AW-38, AW-64, AW-72, the C-BUDGET row.

A run that has spent a budget is not nudged on and on. The scheduler ends it `rolled_over` and starts a fresh run
of the same task. The fresh run's prompt is the task's worker prompt with the same hint, followed by the handover
document below.

## When a run is handed over

| Trigger | Reason in the handover | Fallback after `max_runs_per_task` |
|---|---|---|
| `billable_tokens >= max_tokens_per_run` (AW-38) | `token budget spent: <n> of <limit> billable-weighted tokens (budgets.max_tokens_per_run)` | `paused` |
| `context_pct >= rollover_pct` | `context <n>% full, roll-over at <limit>%` | `paused` |
| `fix_rounds > fix_rounds_per_run` | `fix budget spent: fix round <n> of <limit>` | `paused` |
| a working run past `worker_max_wall` (WD-5) | `wall time spent: running for <d>, limit <max>` | `paused` |
| a second stall after the stall nudge (AW-10) | `no progress for <stall_after> after the stall nudge; tail: <last words>` | `needs_owner` |
| a gate red after a gating wait past the cache TTL on a large context ([cold gate wake](worker-lifecycle.md#cold-gate-wake-aw-64), AW-64) | `gate red after <wait> idle, past the <ttl> prompt cache`; the nudge is the first open item | none: with no run left the session is nudged |

The budgets are checked from the run's running total: `Tx.SetRunBudget` stores it when a Claude worker's status line
sends its usage and queues one budget check per run (no event, UI-R09); the scheduler works the queue on each pass
and clears a check only after it ran ([worker contract](worker-contract.md#usage), AW-14). All limits come from the
project's `budgets` in the config.

The token budget counts billable-weighted tokens (AW-38), not tokens processed: uncached input weighs 1, cache
creation 1.25, cache reads 0.1 and output 5 (`model.TokenCount.Billable`). A reading with a transcript adds the
billable figure of what the transcript booked; a reading without one takes the part of the context the last
response already had as cache reads and the rest as uncached input (`model.Budget.Add`). `total_tokens` still
counts every processed token for the report.

The wall time of a run leaves out the time the model quota held it and the time fanind refused its verify runs and
pushes for a drain ([wall credit](sched-timers.md), WD-39). So a finished run that waits for a restart to push is not
handed over for that wait. `<d>` in the reason is the whole time since the run's start, the credit included.

## A repeated red check (GH-32)

Before a red CI verdict spends fix rounds or a handover, `repeatRed` reads the task's earlier `gate_verdict` events.
A red verdict of another run with the same `head` and the same `red` checks makes this one a repeat: no run starts on
that head. A check red on the base head too opens a ci hold on the adoptable or new fix task and pauses the task as a
waiter on that fix. A red of the PR alone does not reach the gate while the PR text is the same: the report is answered
as in GH-109. With an edited PR text one fix round follows and the next repeat asks the owner. The scheduler stamps `Head`
and `Failed` on the gate result from the PR it read (`ciTap.stampRed`).

## Compaction instead of a handover

A full context alone (`context_pct >= rollover_pct`, tokens and fix rounds within their budgets) does not hand a
Claude run over at once (AW-37). fanind sends the worker `CompactCommand` (`/compact Keep the task, the branch, the
PR, the open steps and the last failures.`), counts it in the run's `compactions`, marks the run `compacting` and
appends a `worker_nudged` event with the detail `compact`. Usage readings while it compacts check nothing; the
first reading below `rollover_pct` ends the compaction. A run that has compacted `CompactionsPerRun` (2) times, an
opencode run, or a run that spent tokens or fix rounds as well, hands over as before. A lost compact prompt fails
the run like a lost nudge.

When the task already has `max_runs_per_task` runs, no new run starts. The task moves to the fallback state with
the detail `paused <agent>: <reason>; <n> of <m> runs used` (or `blocked …` for `needs_owner`); runs past the
limit, which the owner granted by resuming, read `<m> of <m> runs used, <k> extra granted by the owner`, never
`n > m` (AW-53). The `task_state` of a pause carries the rollover reason (`reason` attr). A `needs_owner` task
keeps its worker's pane open; a `paused` one ends its run `canceled` and closes the pane (AW-16).

A paused run with a worktree keeps its work like a handover (AW-51): after the stop, in the background, fanind
saves the work (step 1 below) and reads the branch's commits past `origin/<base>`, then appends `work_saved`
(detail: what was saved and pushed, or the save error, and the commit count; `commits` attr, absent when the
branch is unreadable) and asks the stuck question in the same transaction. Until then no stuck question is asked
for the task. A pause on a review verdict whose save moved the PR head is gated again instead of asked about (AW-65,
see [sched-gate](sched-gate.md#a-review-pause-whose-save-moves-the-head-aw-65)). For a pause at the run limit, the question offers `open pr` (open a PR with the current state)
before `resume` and `cancel` (AW-52) and recommends from `work_saved`: commits past the base → `open pr`, none →
`cancel`, an unreadable branch → `resume`. `open pr` resumes the task (`task_resumed` with the `kind` attr `ship`)
into one more run whose handover says under Open that its only job is to merge `origin/<base>`, run the CI mirror,
push and open the PR with the current state, listing what is unfinished in the body.

A task the owner resumed (`fanin task resume`, OA-11) spawns with the handover of its last run and the reason
`resumed` plus the resume detail.

## Format

The document is Markdown, appended after the rendered worker prompt and one blank line. Its sections always come
in this order, and a section with nothing recorded says so:

````text
## Handover from run <n>

Run <n> of this task ended: <reason>. You are its fresh run: carry on from this state on the same branch and do
not start over.

### State

<the run's last fanin_progress text, else "Last report: <kind> <text>", else "No progress was reported.">

### Open

- <PR #<n> is open; carry it on instead of opening a new one.>
- <The run was blocked: <question>>
- <fanin resumed this task: take the option your blocked report recommends, …>
- <The run was asked to push its commits and did not report; check for unpushed commits first.>

### Answers of the owner

<These questions were asked by earlier runs of this task and answered. An answered question is settled: do not ask it
again, act on the answer.>

- <question> → <answer> (note: <note>)

### Branch

`<branch>`

### Commits

- <hash> <subject>

```text
<diff stat against origin/<base>>
```

### Pull request

- PR #<n>: <state>, head <sha>
- <check>: <state>

### Failed CI log

```text
<the digest of the PR's failed CI log>
```

### Last merge commit

```text
<what the branch's last merge commit dropped or left conflicted>
```

### Review findings

```text
<the red review's findings>
```

### Last failing step

verify step `<step>`: <fail|timeout>

### Worktree

`<path>`

### Last errors

- run <run id>: <detail>

### Tail

```text
<the last 40 lines of the run's pane tail>
```
````

- **State** is the spent run's newest note: the `note` of its `run_progress` record, else for a run from before the
  record its newest `progress` detail (`progress` on its `runs` row), else its last report.
- **Open** lists the PR of a `done_pr` report, the question of a `blocked` report, and a note on unpushed commits
  once the run got `NUDGE_SECURE`. When fanin's newest
  auto answer for the task has class `undecided` and names this run ([autopilot](autopilot.md#classes)), Open also says
  to take the option the blocked report recommends, record it with `fanin_decide` (`important`) and not ask again.
- **Answers of the owner** lists, oldest first and from all earlier runs of the task, each answered question of a
  worker (kinds `transcript`, `dialog`, `tool`, `scope`) with its answer and, when the answer came with a note for the
  next run (`owner_note` event of the same transaction), the note. fanind's own questions (stuck, parked, gated, the
  unknown-status question of a worker, ...), questions fanin closed itself, a question closed with `answered in the
  pane` (no answer was recorded) and a pane-only dialog stay out. fanind's own scope question stays in: the owner's
  widen or leave decision binds later runs. An answer is listed whether or not it reached its run. A question,
  answer or note is put on one line and cut at `HandoverAnswerMax` (400) runes with `…`. The section says that an
  answered question is settled; without an answer it says `No answers recorded.` An unreadable store fails the
  handover like the other facts of the task (AW-72).
- **Branch** is the run's branch: the one stored on the run, else the branch of its first report, else the
  prepared worktree's branch. Without one,
  the section tells the worker to find it with `git branch` and `git worktree list`.
- **Commits** are the branch's commits past the base, newest first, then their diff stat. Without a commit it says
  `No commit past the base branch.`; a run without a worktree (opencode) has none.
- **Pull request** is the task's PR with its state, short head and every check. Without a PR it says `No pull
  request recorded.`
- **Failed CI log** is the GH-21 digest of the PR's failed CI log: failing tests, their assertion lines and the
  last lines of each step. Only a diagnosis run's handover and the run resumed from a repeated-red question that
  recommended `resume` carry it (GH-53); every other handover leaves the section out.
- **Last merge commit** is the merge check (`internal/mergecheck`) on the newest merge commit past the base: conflict
  markers it kept and branch-added files it dropped (AW-59). Only a diagnosis run's handover carries it, and only
  when the merge has a finding; every other handover leaves the section out.
- **Review findings** is the text of the review when its check is red, else `No open review findings.`
- **Last failing step** is the verify step of the task's last `verify: fail` or `verify: timeout` progress note,
  cleared by a later `verify: pass` (`failed_step` on its `task_loop` row, which a note in the progress record and a
  `progress` event from before it fold alike). Without one it says `No failed verify step since the last green one.`
- **Worktree** is the path fanind prepared for the task (SP-12), the follow-up run's too. Without one, the section
  tells the worker to find it with `git worktree list`.
- **Last errors** are the newest `HandoverErrors` (5) `run_state` details of the task that start with `stalled: `,
  `spawn failed `, `worker timeout: `, `rolled over: ` or `nudge to `, oldest first (`run_errors` on its `task_loop` row).
- **Tail** is the last `HandoverTailLines` (40) non-blank lines of `tail.txt` in the run's directory (AW-12, RP-44).
  The run directory is kept while its task is open (the reaper removes it only `RunDirRetain` after the task is
  `done` or `canceled`), so a follow-up run always finds the file of its predecessor; a missing or unreadable file
  is logged and hands over `NoTail`. Its code fence is longer
  than any backtick run in the tail, so the tail cannot close it.

The fresh run takes over the slot, the hint and the branch, and gets a new number, agent, token and budget. The
spent worker is stopped. A failed stop is logged, and its pane stays open.

## Saving the work and reading the facts

After the stop and before the fresh run starts, in the background (`safego.Go`), fanind does two things:

1. **Save the work** (AW-36). In a run with a prepared worktree, `BranchWork.Save` runs `git status --porcelain`.
   If anything is uncommitted, it runs `git add -A`, `git commit --no-verify -m "chore(wip): save the work of run
   <n> at its handover"` and `git push --no-verify origin HEAD:refs/heads/<branch>`. Open then says `fanind
   committed the uncommitted work as <hash> and pushed <branch>.` A clean tree commits nothing, but local commits
   not on any `origin` ref (`git rev-list --count HEAD --not --remotes=origin`) are pushed as
   `git push --no-verify origin <head>:refs/heads/<branch>` (AW-51). A failed save is
   logged and noted under Open (`fanind could not save the work: <err>; it stays uncommitted in the worktree.`);
   it never holds the handover. The commit skips hooks on purpose: it saves work, and the next run makes it green.
2. **Read the facts** (AW-35). `BranchWork.Log` reads the branch's commits past `origin/<base>` (at most
   `MaxHandoverCommits`, 30) and their diff stat. `PRViews.PRView` reads the task's PR (the task's, else the one
   of a `done_pr` report) with its checks. If the review check (`gate.ReviewContext`) is red, `ReviewText` reads
   the review findings. A fact that cannot be read is named in its section as `Unreadable: <err>`, never guessed
   or left out.

The fresh run starts once the facts are in, unless the task moved on meanwhile (a newer run, or the run is no
longer `starting`, e.g. the owner canceled it). When the task's runs cannot be read at that point, the step fails
and nothing is decided: the run stays `starting` and fanind tries the launch again after `RetryAfter` (SP-43).

## Open questions

- The handover template of the private ADDENDUM §2.10 is not in this repo. This format is fanin's own, and its
  sections may need to follow that template once it is published.
- A run's branch is unknown until its first report names one. A run that stalls before that hands over without a
  branch.
- Claude Code compacts on `/compact` only between turns. A worker in a long turn compacts late, and its context may
  go on filling meanwhile; the next full context after `CompactionsPerRun` compactions hands it over.
