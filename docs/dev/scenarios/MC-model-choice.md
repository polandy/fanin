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
- A worker kind may name an `endpoint`: `base_url`, `models` (alias to endpoint model id), `config_dir` and an optional
  `key_file`. The aliases are the kind's models. `key_file` is not read when the config loads.
- Source: —. Test: `internal/config/endpoint_test.go`. Mark: CHANGES (new key).

**MC-10**
- `base_url` is `https`, or `http` to a loopback address (`localhost`, `127.0.0.0/8`, `[::1]`), without user info,
  query or fragment, with a port of at most 65535. Neither a schema error of `worker-kinds.yaml` nor an endpoint error
  repeats a value, so a key or URL password stays out of it, whatever else is wrong.
- Source: —. Test: `internal/config/endpoint_test.go`. Mark: CHANGES (new).

**MC-11**
- A missing or unknown endpoint key, a relative `key_file` or `config_dir`, `models` beside `endpoint` and an endpoint
  on the `opencode` kind refuse the whole config; a reload keeps the old one. The schema and the Go check agree.
- Source: —. Test: `internal/config/endpoint_test.go`, `internal/reload/reload_test.go`. Mark: CHANGES (new).

**MC-12**
- A model rule, default or project model that names no alias of the endpoint kind is a config error.
- Source: —. Test: `internal/config/endpoint_test.go`. Mark: CHANGES (new).

**MC-13**
- A kind without an endpoint behaves as before.
- Source: —. Test: `internal/config/endpoint_test.go`. Mark: PARITY.

**MC-14**
- A test-only fake `/v1/messages` server records method, path, headers (key redacted) and model, and answers a fixed
  stream, 401, 500, or nothing until the client gives up.
- Source: —. Test: `internal/testutil/fakeendpoint/fakeendpoint_test.go`. Mark: CHANGES (new).

**MC-15**
- The shipped `config/examples` names an endpoint kind and loads.
- Source: —. Test: `internal/config/endpoint_test.go`. Mark: CHANGES (new).

**MC-16**
- `endpoint.host` names the only host the kind's runs start on (LD-33). A loopback `base_url` (`http` or `https`)
  without it is a config error. A host name hosts.yaml lacks loads: the tasks wait instead.
- Source: —. Test: `internal/config/endpointhost_test.go`. Mark: CHANGES (new key).

**MC-19**
- A worker kind's `weak` is true with an `endpoint` and false without unless set; `intake.weak_max_paths` is at least 1,
  default 3.
- Source: —. Test: `internal/config/weak_test.go`. Mark: CHANGES (new keys).

**MC-20**
- A task on another kind than its project's weak `worker_kind` (rerouted, or `--worker` named) keeps every project
  model setting (`model_rules`, `worker_model`, `model`, a picked model, the `upgrade` flag) in the usual precedence. An
  alias that kind lacks is `ErrModel`, never its default. The diagnosis and arbiter upgrade run (AW-39) start only when
  the kind has the `model_rules.upgrade` alias.
- A reroute whose path, label, shape, `worker_model`, `model` or `upgrade` choice would be `ErrModel` is refused at
  intake with the finding `reroute_model`, which names the model and the rule; no stronger kind is suggested.
- Source: —. Test: `internal/config/weak_test.go`, `internal/intake/weak_test.go`. Mark: CHANGES (new).
