# Scheduler: stacked tasks

How fanind starts a task that builds on another task's open PR (`chain.stack`, component `Admission`). The relation
itself (`run_stacks`, `model.RunStack`) is described in [store](store.md); the admission of its two holders is CH-79
in [sched-admission](sched-admission.md). Index and shared context: [sched](sched.md). Scenarios: CH-78, CH-118,
CH-119. Syncing, holding the PR back and landing the branch are not part of this file yet; leave `chain.stack` off
until they are.

## Start (CH-118, CH-119)

`stackReady` adds to the ready tasks each queued task that may start stacked: one with an active relation whose
predecessor is still open (`queued`, `running`, `gating`, `needs_owner`, `paused`), and with `chain.stack` a fresh one.
A fresh one needs all of:

- `Store.OnlyOpenAfter` names exactly one unfinished `after` task, in the same project (a task never starts on the
  branch of a task of another project), `gating`, shape `pr`, with a PR and a branch, and its gate record holds a head;
- no active relation in the project, which also rules out a stack on a stacked task;
- shape `pr`, a Claude worker, no own `branch` or `pr`, no earlier run, not in the fix lane.

Never stacked are therefore: a task with two unfinished `after` tasks, one with a verified (`@verified`) edge, an
opencode task, a fix-lane task, an analysis or plan task, a task that already has a branch, a PR or a run, and every
task of a project on a remote host, whose clone is fed with the base only. Without `StackWork` in `Deps.Branches`
nothing stacks. These tasks wait for the merge as before.

`nextTask` and `admit` ignore the predecessor (`model.WithoutHolder`) for the stacked task; every other holder counts
under `serial`, `disjoint`, `lanes` and the PR limits, and `openPRsOf` marks the stacked holder (`StackOn`). This is the
one exception to `serial: true`. Slots count as usual: with `max_parallel: 1` a fix round of the predecessor waits
for the stacked worker unless `return_slots` is 1.

The relation is written in the spawn transaction, right after the run. A predecessor that left `gating` since the pick
is `errStackMoved`: no run is written and the next step picks again. A follow-up run and a handover take the relation
over (`Tx.CarryStack`), so a restart keeps it (CH-78). Each start appends `stack_changed` with kind `started`. An
unreadable store is an error of the step, never "not stacked".

The worktree branches from the synced head of the predecessor's branch (`RunSpec.From`, `FromBranch`). After the tree
is there the prompt gets a section with the predecessor task, its PR, branch and head and the files its PR touches
(`StackWork.StackFiles`, `git diff --name-only --no-renames origin/<base>...<head>`). The worker may change those files
where its own work needs it, never reverts or reworks that change and never pushes to that branch; it takes newer
commits of the branch over by merge, opens no PR and reports `pushed`. Holding the PR back is not built yet (NEW-12):
a `pushed` report takes the normal path, so the worker is nudged to open the PR (Gitea: fanind opens it) and the PR
carries the predecessor's commits; this is why config validation refuses `chain.stack: true`, under `defaults` and per project, at load, start and reload
(`config.ErrChainStack`); the sched tests set it below the config layer. An unreadable file list does not stop the
start: it is logged and the prompt names the git command instead.

The hold-back piece (NEW-12 to NEW-14) must cover, before the refusal is lifted:

- no merge of a stacked PR before its predecessor merged;
- end the relation and tell the worker and the owner when the predecessor is cancelled, failed or rewritten;
- a second run after the predecessor is done must not start at its old head;
- switching the key off ends queued stacks;
- `max_active_prs` is exceeded by one while a stack runs.
