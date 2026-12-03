## 23. Worker roles

**RL-1**
- A project's `roles.picker|worker|reviewer.model` names the model of each role. Without it a role keeps today's
  choice: the picker model of `worker-kinds.yaml`, `model` or the kind default, `review_model`. A roles entry wins
  over the plain key. A worker or picker model outside its kind's `models`, or an unknown role, is a config error
  naming the key. The picker run of a project uses its picker role's model.
- Source: —. Test: `internal/config/roles_test.go`, `internal/pick/pick_test.go`, `internal/sched/dispatch_test.go`. Mark: CHANGES (new key).

**RL-2**
- `fanin doctor` has a `models` row per project: each role's model must exist for its runtime (kind models for
  picker and worker, a Claude alias or `claude-…` id for a Claude reviewer, a line of `opencode models` for an
  opencode reviewer). An opencode that does not answer is a FAIL row, never ok.
- Source: —. Test: `internal/doctor/models_test.go`. Mark: CHANGES (C-CONFIG).

**RL-3**
- A project with a `render` review check gets a `review-image` row: ok for a Claude reviewer, FAIL for an opencode
  reviewer (opencode does not report image input) naming `review_kind: claude`. A project without the check gets no
  row.
- Source: —. Test: `internal/doctor/models_test.go`. Mark: CHANGES (C-CONFIG).
