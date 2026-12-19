## 33. Model choice per task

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
