---
name: agents
description: List the live fanin worker runs, one line each, runs waiting on the owner first. Use when asked "which agents are running", "who is working" or "agents".
---

# fanin agents

One line per live run from the snapshot API. The daemon comes only from `$FANIN_URL`; if it is unset, say so and
stop. Reading needs no token.

```sh
curl -fsS "$FANIN_URL/api/v1/snapshot" | jq -r '
  (.questions | map(.run_id)) as $asking
  | .runs[] | select(.ended_at == null) | [($asking | index(.id) | if . then 0 else 1 end), .] | @json'
```

A run is live when it has no `ended_at`. Sort and print:

1. Runs with an open question (`questions[].run_id` equals the run's `id`) first, marked `WAITING`.
2. Then by project and task.

Each line: `<mark> <project> <task_id> run <number> <state> <host>/<agent> <kind> <model> ctx <context_pct>%`, with the
task title when the line stays short. Leave out empty fields (`host`, `agent`, `kind` and `model` are optional).
Take the project and title from the run's task in `tasks[]`. For a `WAITING` run add the question text and the
command `fanin answer <task> --question <id> --revision <task_revision> <n>`.

Say so when no run is live. An unreachable daemon is an error to report, never "no agents". Change nothing.
