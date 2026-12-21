## Model choice per task

**MC-1**
- A project's `model_rules` choose the worker model without a model call: the default model per task shape
  (`shapes`), upgraded by the task's `--upgrade` flag (`upgrade`), a task label (`labels`, first listed label wins) or a
  path of the task's `allowed_paths` (`paths`, first listed glob wins). Without a matching rule the choice is today's:
  `model`, the picked model, the kind default. A worker kind without models takes none.
- Source: —. Test: `internal/config/modelrules_test.go`, `internal/sched/modelrules_test.go`,
  `cmd/fanin/cmd_task_test.go`. Mark: CHANGES (new key).

**MC-2**
- Precedence: the owner's `--model`, the upgrade flag, a label, a path, the shape default, `model`, the picked model,
  the kind default. The choice names the rule that made it: `owner`, `flag`, `label:<l>`, `path:<glob>`,
  `shape:<s>`, `project`, `picked`, `default`, `none`.
- Source: —. Test: `internal/config/modelrules_test.go`. Mark: CHANGES (new).

**MC-3**
- A rule model outside the worker kind's `models`, an unknown shape key, a bad glob and an unknown `roles.planner`
  model are config errors naming the key; a rule model the task's own worker kind does not take is `ErrModel` and the
  task fails.
- Source: —. Test: `internal/config/modelrules_test.go`. Mark: CHANGES (C-CONFIG).

**MC-4**
- The run starts with the chosen model; `--label` and `--upgrade` of `fanin task add` (and `labels` and `upgrade` of
  `POST /api/v1/tasks`, the labels of a webhook issue) are the inputs.
- Source: —. Test: `internal/sched/modelrules_test.go`. Mark: CHANGES (new).

**MC-5**
- The chosen model and its rule are stored on the task when its run starts (`model` and `model_rule` of the task in
  the snapshot and `GET /api/v1/tasks`, `fanin task list`, the pipeline drawer). A restart or a hand-over run keeps the
  stored choice.
- Source: —. Test: `internal/sched/modelrules_test.go`, `internal/store/modelchoice_test.go`,
  `cmd/fanin/cmd_task_test.go`. Mark: CHANGES (new column).

**MC-6**
- `roles.planner.model` is the model of a plan run; without it the plan task's worker model. The picker and the
  reviewer keep `roles.picker.model` and `roles.reviewer.model` (RL-1).
- Source: —. Test: `internal/sched/modelrules_test.go`, `internal/config/modelrules_test.go`. Mark: CHANGES (new key).

**MC-7**
- A model listed under a worker kind's `opt_in_models` (Fable) is chosen only by an explicit owner model (`--model`
  or a run override). A default, picker, rule, label, path, shape or upgrade never yields it: a config that names it
  there is an error naming the key, and a picked one is `ErrModel`. An unknown model is `ErrModel`.
- Source: —. Test: `internal/config/optin_test.go`, `internal/sched/modelrules_test.go`. Mark: CHANGES (new key).

**MC-8**
- A project's `worker_model` is the model of every task without an explicit model (`--model`) and without the
  `--upgrade` flag, so also the tasks fanind creates itself (ci-hold and red-outside-the-diff fixes, follow-ups,
  splits); it wins over `model_rules` and `model`. Unset keeps MC-1. A value outside the kind's `models` or an
  opt-in model is a config error naming `/worker_model`.
- Source: —. Test: `internal/config/modelrules_test.go`, `internal/sched/modelrules_test.go`. Mark: CHANGES (new key).

**MC-9**
- A worker kind's `model_ladder` (or the project's own, when every rung is a model of the task's kind) lists models
  cheapest first. A task without an owner `--model` starts on the rung of its stored level (0 at the start), whatever
  `model_rules`, `worker_model`, `model` or `--upgrade` would choose; the rule is `ladder:<level>`. When a run spends
  its fix rounds (a `fix_budget` roll-over, from the gate or the budget check), the task moves one rung up before the
  hand-over: `tasks.model_level`, the chosen model and its rule are stored together, the level never goes down, and
  the event `model_escalated` carries `from`, `to`, `reason` `fix_rounds` and `model_level`. The next run starts on
  the next model; a restart keeps the level. A token or context budget roll-over keeps the model. A rung outside the
  kind's `models` or an opt-in rung is a config error naming the key.
- Source: owner task fanin-1021. Test: `internal/sched/modelladder_test.go`, `internal/store/modellevel_test.go`,
  `internal/config/modelladder_test.go`. Mark: CHANGES (new key, new column).

**MC-10**
- The review's second not-ready verdict of one run (a review red on a new head after one review nudge) moves the task
  one rung up like MC-9, with reason `review_not_ready`, and hands the run over to a fresh run on the next model
  instead of a second review nudge; the roll-over reason is `review_not_ready`. A missing review is no verdict. The
  review model (`review_model`) is not affected.
- Source: owner task fanin-1021. Test: `internal/sched/modelladder_test.go`. Mark: CHANGES (new).

**MC-11**
- No escalation, and the path the task takes without a ladder, when: the owner pinned the model with `--model`; the
  task is on the top rung (a fresh run on the same model, then paused at `max_runs_per_task`; the review nudges, then
  paused); the task has no run left; or the gate answer is unreadable (an error, never a verdict).
- Source: owner task fanin-1021. Test: `internal/sched/modelladder_test.go`. Mark: CHANGES (new).

**MC-12**
- The stats measure `model_escalations` counts the `model_escalated` events in the window (lower is better); `by=kind`
  groups them by the ladder level reached, `by=project` by project, and the drill-down lists the tasks.
- Source: owner task fanin-1021. Test: `internal/model/stats_escalation_test.go`,
  `internal/store/stats_escalation_test.go`. Mark: CHANGES (new measure).
