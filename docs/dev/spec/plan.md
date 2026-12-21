# Plan tasks

Status: implemented in `internal/plan`, `internal/sched/shape_plan.go`, `internal/store/plan.go` and
`fanin task add --plan`. Scenarios: PL-1 to PL-5.

A plan task turns an owner goal into queued tasks. A short read-only headless run explores the repo and answers with a
plan. The owner approves one revision of it through the owner channel, and fanind then queues the plan's tasks.

## Intake (PL-1)

`fanin task add --project P --plan TEXT` (wire `plan`, `intake.TaskRequest.Plan`) queues an owner task of shape
`plan`. It takes `--model`, `--worker` and `--after` like any owner task. It is refused (400, exit 2) with
`--task` or `--analyze`, with `--worker opencode` (opencode never plans), or with `--allow`, because each task of
the plan carries its own scope.

## The plan (PL-2)

The planner's answer is the last fenced ` ```json ` block of its output. It is validated against the embedded
`internal/plan/plan.schema.json` and then against the rules the schema cannot state:

| Field | Rule |
|---|---|
| `mode` | `options` for a goal: 2 or 3 `approaches` (each with `name`, `summary`, `risks`, `non_goals`) and `recommended`, an index into them. `review` for a concrete owner plan: no approaches, `recommended` 0, only `risks` and `gaps` |
| `summary` | one text |
| `tasks` | 1 to 20, the tasks of the recommended approach only (or of the reviewed plan) |
| `tasks[].key` | `^[a-z0-9][a-z0-9-]{0,31}$`, unique in the plan |
| `tasks[].title`, `prompt` | the queued task's first line and body |
| `tasks[].allowed_paths` | at most 20, each passing `scope.Validate` (SC-1); empty means no scope |
| `tasks[].creates` | optional; entries of `allowed_paths` the task creates, so they need not exist on the base branch (PL-8) |
| `tasks[].checks` | 1 to 10 commands or acceptance points |
| `tasks[].model` | optional; checked against the worker kind's models |
| `tasks[].after` | keys of earlier tasks of the plan, or IDs of existing open tasks of the project (PL-7) |

Unknown keys, no block, junk, a broken rule, a failed run or a timeout are `plan.ErrBadPlan`, never a plan: the
plan task ends `failed` with `plan failed: <cause>` and the owner gets a note. The same happens when a plan task
breaks the config (an unknown model, say) or when `Deps.Planner` or `Deps.Owner` is nil (`sched.ErrNoPlanner`):
fanind fails closed.

## Scope paths (PL-8)

A planner that runs with a repo (`Planner.WithRepo`, always in fanind) checks each task's `allowed_paths` against the
files of the base branch (`git ls-tree`) before the answer counts as a plan:

- A literal path (no `*?[{`, no trailing `/`) must exist, as a file or a directory, or be listed in the task's
  `creates`. A glob is never checked.
- A missing literal path whose basename, up to its extension, prefixes exactly one file of the same directory with
  the same extension, followed by `-`, `_` or `.` (`docs/dev/scenarios/RH.md` and `RH-remote-hosts.md`), is repaired
  to that file. Each repair is a `plan_path_repaired` event on the plan task, written with the plan question.
- Any other missing path (no match or several) sends the plan back to the planner once with the list of paths; a
  second answer that still has one is a bad plan (PL-2) naming them.
- A task whose scope names code under `internal/<pkg>/`, `cmd/<name>/` or `pkg/<name>/` gets the scenario files that
  cite that directory most (at most two areas, most citations first) and the spec each of them links in its header,
  so the repo rule "specs ship with their code" needs no widening. A doc the scope already covers is not added; a
  task without code gets none.
- A base branch that cannot be read is a bad plan, never a pass.

## Soft size cap (PL-5)

The planner prompt asks for tasks of at most about `plan.SoftMaxChangedLines` (400) changed lines and
`plan.SoftMaxChangedFiles` (15) files, and to split a larger task into `after`-chained tasks, so a review chain
delivers one finding cluster per PR. The cap is soft: validation and queueing never reject a larger task. The effect
is measured on the merged PRs' size and review count (Stella baseline: median 1075 lines in 47 files, up to 14
reviews per PR), not gated.

## The run (PL-3)

`plan.Planner` runs `claude -p` through the headless runtime (see [headless runtime](headless-picker.md)) in the
project's repo with the tools `Read`, `Glob` and `Grep` only, so it changes nothing. It runs with the model of the
task's worker (`config.WorkerModel`) and a 600 s timeout. The prompt carries the owner's text, the schema and, for a
revision, the previous plan and the owner's feedback. The run holds the task's slot as a pick does, and its tokens
are a `token_usage` event `plan: <n> tokens …`.

A valid plan is stored as revision `n` (`plans` table, with its feedback and question ID). In the same transaction
the task moves to `needs_owner`, and an owner question of kind `plan` is asked (`owner.Service.AskWith`). The
question text stands alone: the approaches with risks and non-goals, the recommended one marked, the risks, the gaps,
and each task with its paths, checks and order. A task that left `queued` during the run, a cancel for example, is
asked nothing and its plan is dropped.

## The answer (PL-4)

The answer goes through the owner channel like any other: CLI, MCP or UI, bound to the task revision (OA-9). A plan
answer is not delivered to a worker; it is recorded and the task goes back to `queued`. The scheduler then reads it:

- `approve` (option 1) queues every task of that revision in one transaction and ends the plan task `done` with
  `plan revision <n> approved: queued <k> tasks`. Each task is an owner PR task `<plan task ID>-<key>` in the
  plan task's project, with the plan task's worker kind, the plan task's `model`, `allowed_paths` and `after`
  (mapped to sibling IDs). Its prompt is the title, the prompt and the checks, which the worker must pass and the
  review verifies (see [worker contract](worker-contract.md)). An `after` ID of an existing task stays an ordinary
  `after` edge, like `task add --after`. If one task cannot be queued (its ID exists, say),
  nothing is queued and the plan task fails.
- An existing task named in `after` (PL-7) must be of the plan task's project and not failed or canceled; one that is done is
  already met, so the edge is dropped and the plan question notes it. The
  plan is checked when it is made and again inside the approve transaction; a task that finished in between fails
  the plan naming the entry, and nothing is queued. The plan question lists each task's `waits on existing tasks`.
- `drop` (option 2) ends the plan task `done` with `plan revision <n> dropped by the owner` and queues nothing.
- Any other text is feedback: the planner runs again with the previous plan and the text, and its answer is
  revision `n+1`. To choose another approach, the owner names it in the feedback.

While a plan question is open, a scheduler restart finds the task `needs_owner` and leaves it there.
