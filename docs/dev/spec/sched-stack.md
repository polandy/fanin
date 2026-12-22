# Scheduler: stacked tasks

How fanind starts, syncs and lands a task that builds on another task's open PR (`chain.stack`, component `Admission`
and the step phase `stacks`). The rule itself is
[Overlap in a serial project](sched-admission.md#overlap-in-a-serial-project). Index and shared context:
[sched](sched.md). Scenarios: CH-78 to CH-89.

## Start (CH-78, CH-79)

`stackReady` adds to the ready tasks each queued task whose only unfinished `after` task (`Store.OnlyOpenAfter`,
resolved through `superseded_by`) is `gating` with a PR whose head the gate has read. Never stacked are:

- a task that waits for a verified deploy (`@verified`), because its predecessor's code must run first;
- a fix-lane task, an analysis or plan task, a task with its own `branch` or `pr` or with an earlier run;
- an opencode task, whose delivery fanind does itself;
- any task while the project has an active stack, which also rules out a stack on a stacked task.

`model.Admit` ignores the predecessor for the stacked task and the stacked task for the predecessor, so a fix round of
the predecessor is never held back by it. Every other holder counts under the project's normal rule (`serial`,
`disjoint`, `lanes`, the PR limits), and slots count as usual: with `max_parallel: 1` a fix round of the predecessor
waits for the stacked worker unless `return_slots` is 1.

The relation is one row of `run_stacks` (`model.RunStack`): predecessor, its branch and PR, the synced head, the
newest known head, the head the worker was told of, was sent back for and has finished against. It is written with the
run, and a follow-up run takes it over, so a restart or a handover keeps it (CH-88). The worktree branches from the
synced head. The prompt ends with a section that names the predecessor, its branch and the files its PR touches.
Every step is a `stack_changed` event.

## Sync (CH-80 to CH-83)

The phase `stacks` runs before dispatch and reads the predecessor's head from its gate record. When the head moved, a
background read compares the files changed since the synced head with the branch diff of the stacked worktree
(uncommitted and untracked files included) and the task's `allowed_paths`:

| Result | Worker at work | Run reported |
| --- | --- | --- |
| the worktree holds the head | recorded as synced | recorded as synced, report accepted |
| shared file, or the comparison failed (logged as an error) | one `nudge-stack-sync` for the newest head | sent back |
| no shared file | no nudge, shown as behind | sent back once, then accepted |

A run is sent back at most once per predecessor head. If it reports again without the merge, the report is accepted and
the replay settles the difference. A finished run that waits for the merge is sent back only by a later move in a
shared file. A worktree that is behind is read again every `StackRecheck` (5 min).

## No PR before the merge (CH-84)

The report of a stacked run opens and gates no PR; the run waits in `reported` without a state budget. The guard
denies `gh pr create`, and `fanin_push` is refused with the hint to push with git and report `pushed`.

## Landing (CH-85, CH-86)

Once the predecessor has merged and no worker is at work in the tree, `GitBranchWork.Replay` picks the commits after the
synced head onto `origin/<base>` in a throwaway worktree. If a single commit conflicts only because a later one
settles it, the commits are squashed to one and picked again. A clean result is pushed with `--force-with-lease` and
the worktree is moved to it. Then a GitHub worker is told to open the PR (`nudge-stack-landed`); on Gitea fanind opens
it. A queued task's next run gets the news as a handover note.

A conflict leaves the branch as it is and goes to the worker as `nudge-conflict` with the files, or as a note to the
next run. Uncommitted work goes back to the worker. A replay that fails `StackReplayTries` (3) times asks the owner.

## A lost predecessor (CH-87)

A predecessor that is canceled, failed or done without a merge, and not superseded, ends the relation and sets the
stacked task to `needs_owner` with one question. A failed task that fanind resumes by itself, a fix round and a pause
do not. A superseded predecessor hands the relation to its replacement once that has a PR.

## Visibility (CH-89)

The snapshot task carries `stack` (`on`, `pr`, `synced`, `behind`, `text`), and `fanin why` ends its sentence with the
same text: `stacked on <task>, in sync with <short head>` or `behind <task>`.
