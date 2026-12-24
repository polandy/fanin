# Scheduler spec

Status: implemented in `internal/sched` and wired into `cmd/fanind` for every project with `loop: fanin`.
Direction: [concept](../concept.md) D1, C-LOOP, C-SLOTS and C-BUDGET. Scenarios: PK-3 to PK-6, SP-8, SP-32, SP-10, SP-11,
LN-1 to LN-6, CH-6 to CH-8, WD-1 to WD-3, WD-5, WD-10, WD-11, FP-3, FP-6, AW-10 to AW-13, GH-11, GH-12, GH-20, MG-1 to MG-5, MG-8, FP-21 to FP-24.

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
| Phases | [sched-phases](sched-phases.md) | loop state, decision facts, resume by task phase |
| Files | [sched-files](sched-files.md) | every production file with its purpose and main test |
