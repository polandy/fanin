# Scheduler spec

Status: implemented in `internal/sched` and wired into `cmd/fanind` for every project with `loop: fanin`.
Direction: [concept](../concept.md) D1, C-LOOP, C-SLOTS and C-BUDGET. Scenarios: PK-3 to PK-6, SP-8, SP-32, SP-10, SP-11,
LN-1 to LN-6, CH-6 to CH-8, WD-1 to WD-3, WD-5, WD-10, WD-11, FP-3, FP-6, AW-10 to AW-13, GH-11, GH-12, GH-20, GH-117, MG-1 to MG-5, MG-8, FP-21 to FP-24.

`fanind` is the event loop. The owner session only answers. The bash orchestrator keeps every project with
`loop: bash` (the default), and `fanind --shadow` keeps importing the bash state of those projects only.

The spec is one file per scheduler component, each under 300 lines (the file table, one row per file, is longer). A non-testable gap sits in the owning file's
"Open" section; a testable one is a scenario (`docs/dev/scenarios/`).

| Part | File | Holds |
| --- | --- | --- |
| Reactor | [sched-reactor](sched-reactor.md) | components, required dependencies, the event loop |
| Admission | [sched-admission](sched-admission.md) | slots, serial projects and lanes, choosing a task, budgets |
| Dispatch | [sched-dispatch](sched-dispatch.md) | spawn, model quota, quota-aware dispatch, clashes |
| Timers and nudges | [sched-timers](sched-timers.md) | watchdog timers, owner dialogs, the nudge ladder |
| Task kinds | [sched-tasks](sched-tasks.md) | analysis and plan tasks, blocked reasons, opencode delivery, learn trigger |
| Gate control | [sched-gate](sched-gate.md) | PR tasks, failure triage, PR head trigger, review run, broken gate, forge CI outage |
| Merge queue | [sched-merge](sched-merge.md) | merge, pre-go check, CI hold, the gated question and its go, release hold |
| Reconcile | [sched-reconcile](sched-reconcile.md) | resume, stuck tasks, scope answers, reconciliation, reaper, cancel, run end, reconfigure |
| Restart | [sched-restart](sched-restart.md) | restart at any time, drain, activity leases, limits |
| Stacked tasks | [sched-stack](sched-stack.md) | a task that starts on the PR branch of its gating predecessor (`chain.stack`) |
| Phases | [sched-phases](sched-phases.md) | loop state, decision facts, resume by task phase |
| Files | [sched-files](sched-files.md) | every production file with its purpose and main test |

## Unpushed commits before a review pause (GH-117)

A review nudged on a PR head is not nudged again on that head; the gate re-reads the PR every `ReviewRepoll` and pauses
the task after `ReviewRepolls` reads without news ([sched-gate](sched-gate.md), GH-10). Before that pause the gate reads
the run's open worktree off the loop, through the optional `AheadReaders` part of the `BranchWork`: whether the tree has
uncommitted files, and how many commits of its `HEAD` the reviewed head lacks. A clean tree with commits past the head
means the worker committed its fixes and stopped while its verify still ran. The task then does not pause: the run goes
back to work with one `nudge-no-push` that names the PR, the head and the number of commits, and tells the worker to
finish the checks the project asks for before a push (`fanin_verify`) and then push. fanind pushes nothing here, so no
commit reaches the PR without that verify. The nudge counts no review nudge and no fix round.

Its `worker_nudged` event carries the `head`, so the stored events bound it to one per run and head, across a restart: a
later pause on that head, or one after any `nudge-no-push` the run already got on it (GH-109), pauses as before. A tree
with uncommitted files or nothing past the head, a run without an open worktree or without a `BranchWork` that reads
one, and the conflict re-read (CF-5) pause as before. An unreadable worktree logs a warning and pauses as before;
unreadable nudge events are an error, never a pause or a nudge. The review budget, the gate's verdict and every guard
stay as they are.
