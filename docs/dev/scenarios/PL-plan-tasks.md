## Plan tasks

A task of shape `plan`: a read-only plan run, the owner's approval of one revision, then the queued tasks
([spec](spec/plan.md)).

**PL-1**
- `fanin task add --plan TEXT` queues an owner task of shape `plan`. With `--task` or `--analyze`, with
  `--worker opencode` or with `--allow` it is a 400 (usage error, exit 2) and queues nothing.
- Source: —. Test: `internal/intake/intake_test.go`, `cmd/fanin/cmd_task_test.go`. Mark: CHANGES (C-LOOP).

**PL-2**
- The plan is the last ```json block of the run's output, valid against `plan.schema.json`: mode `options` with 2-3
  approaches (risks, non-goals) and a recommended one, or mode `review` with only risks and gaps; then 1-20 tasks
  with a unique key, a prompt, `allowed_paths` and checks, `after` only on earlier keys or on IDs of existing open tasks (PL-7). Anything else, a failed run,
  a plan task the config refuses, or no planner or owner channel ends the task failed with `plan failed: …` and a
  note to the owner; no plan question is asked and nothing is queued. The failed task gets its `stuck` question
  (OA-13).
- Source: —. Test: `internal/plan/plan_test.go`, `internal/sched/plan_test.go`. Mark: CHANGES (C-LOOP).

**PL-3**
- The plan run reads the project's repo with `Read`, `Glob` and `Grep` only, holds the task's slot and records its
  tokens. A valid plan is stored as the next revision and asked as an owner question of kind `plan` in one
  transaction; the task waits in `needs_owner`. A task canceled during its run is asked nothing.
- Source: —. Test: `internal/plan/plan_test.go`, `internal/sched/plan_test.go`, `internal/owner/owner_test.go`.
  Mark: CHANGES (C-LOOP).

**PL-4**
- `approve` queues every task of that revision as owner task `<plan>-<key>`, with its scope, its order and its checks
  in the prompt, and ends the plan task done, all in one transaction; one task that cannot be queued queues none and
  fails the plan. `drop` ends it done and queues nothing. Any other answer reruns the planner with the previous plan
  and the feedback as the next revision.
- Source: —. Test: `internal/sched/plan_test.go`, `internal/store/plan_test.go`, `internal/plan/plan_test.go`.
  Mark: CHANGES (C-LOOP).

**PL-5**
- The planner prompt asks for tasks of at most about 400 changed lines and 15 files and to split larger ones into
  `after`-chained tasks, so a review chain delivers one finding cluster per PR. The cap is soft: no check rejects a
  larger task or plan.
- Source: project-potential report 2026-12-02 (measure 7). Test: `internal/plan/plan_test.go`. Mark: CHANGES (C-LOOP).

**PL-6**
- Given: fanind stops (SIGTERM) while a plan run is in flight and the run ends in error, e.g. exit 143.
- Then: the task stays queued at the same plan revision with one `plan_requeued` event naming the revision; no
  `plan failed`, no owner question, and the owner's answer to the previous revision is kept for the next run. A run
  that fails with no stop still fails the task (PL-2). A refused event write is logged at error level and the task
  fails as in PL-2.
- Source: —. Test: `internal/sched/plan_test.go`. Mark: CHANGES (new).

**PL-7**
- A task's `after` may name, besides earlier plan keys, the ID of an existing task of the same project that is not
  done, failed or canceled. The planner prompt says so and the plan question lists these edges per task. Approve
  queues them as ordinary `after` edges. An existing task that is done already meets the edge: it is dropped and
  the plan question notes it. An unknown ID, a task of another project or a failed or canceled task fails the
  plan naming the entry; approve re-checks inside its transaction, so a task that finished since the plan fails it
  and queues nothing.
- Source: owner task 663. Test: `internal/plan/plan_test.go`, `internal/sched/plan_test.go`. Mark: CHANGES (C-LOOP).

**PL-8**
- A literal path in a plan task's `allowed_paths` must exist on the base branch or be listed in the task's `creates`;
  globs are not checked. A missing path whose basename prefixes exactly one file of its directory is repaired to that
  file with a `plan_path_repaired` event; any other missing path sends the plan back to the planner once with the
  list, and a second miss fails the plan naming the paths. A task that names code under a spec area also gets that
  area's scenario file and spec (at most two areas), so no worker needs a scope widening to ship its docs.
- Source: owner task 1093 (the remote-hosts plan named `docs/dev/scenarios/RH.md` for 15 tasks). Test:
  `internal/plan/paths_test.go`, `internal/sched/plan_test.go`. Mark: CHANGES (C-LOOP).
