# Scheduler spec

Status: implemented in `internal/sched` and wired into `cmd/fanind` for every project with `loop: fanin`.
Direction: [concept](../concept.md) D1, C-LOOP, C-SLOTS and C-BUDGET. Scenarios: PK-3 to PK-6, SP-8, SP-32, SP-10, SP-11,
LN-1 to LN-6, CH-6 to CH-8, WD-1 to WD-3, WD-5, WD-10, WD-11, FP-3, FP-6, AW-10 to AW-13, GH-11, GH-12, GH-20, MG-1 to MG-5, MG-8, FP-21 to FP-24.

`fanind` is the event loop. The owner session only answers. The bash orchestrator keeps every project with
`loop: bash` (the default), and `fanind --shadow` keeps importing the bash state of those projects only.

The spec is one file per scheduler component, each under 300 lines. A non-testable gap sits in the owning file's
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

## Model ladder

Scenarios: MC-9 to MC-12. Config: `model_ladder` of a worker kind, or of a project
([configuration](../../user/configuration.md#model-ladder)).

A ladder lists models of the kind, cheapest first. The project's own ladder applies while every rung is a model of the
task's worker kind (a task on another kind, by `--kind` or `fallback`, takes that kind's ladder); otherwise the kind's.

- **Start.** A task without an owner `--model` runs the rung of its stored level, `tasks.model_level`, 0 at the start.
  The ladder wins over every model rule, `worker_model`, `model`, the picked model and `--upgrade`; the rule is
  `ladder:<level>`, which the task view and `fanin task list` show with the model. A level past the top runs the top
  rung (a ladder shortened by a reload). A diagnosis run (AW-39) on a ladder keeps the ladder's model; the ladder is
  the task's upgrade path. A quota fallback (QD-6) still replaces the model for its run.
- **Triggers.** A run that spends its fix rounds: every `fix_budget` roll-over, from the gate's fix round
  (`budgets.fix_rounds_per_run` spent, or the red round after the effort step) or from the budget check. A run whose
  review says not ready a second time: the review red on a new head after one review nudge of the same run
  (`ReviewNotReadyEscalation`); a missing review is no verdict, and a red repeated on the same head is no second
  verdict. A token or context budget, a stall or any other roll-over keeps the model.
- **Step.** Before the hand-over, one transaction raises `model_level` by one, stores the next rung as the task's
  chosen model with rule `ladder:<level>`, and appends `model_escalated` (attrs `from`, `to`, `reason` `fix_rounds` or
  `review_not_ready`, `model_level`). The update only raises: a level never goes down within the task, and a restart
  or a later hand-over reads it back. The run is then handed over as before; a second not-ready review hands over with
  roll-over reason `review_not_ready` instead of the second review nudge.
- **No step.** An owner `--model` pins the model; the top rung, or a task without a run left (`max_runs_per_task`),
  takes the path it takes without a ladder (a fresh run on the same model, then paused for the owner; review nudges,
  then paused). An unreadable gate answer is an error, never a verdict, so it never escalates.
- **Not affected.** The review model (`review_model`, `roles.reviewer`), the arbiter and the picker.
- **Stats.** The measure `model_escalations` counts the `model_escalated` events in the window; `by=kind` groups them
  by the level reached, `by=project` by project, and the drill-down lists the tasks (MC-12).
