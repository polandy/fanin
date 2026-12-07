---
name: cli
paths:
  - "cmd/fanin/**"
  - "internal/cli/**"
---
# CLI

The owner's `fanin` binary: it reads the board and queues work through the daemon's API.

## Sub-features

- `fanin version`, `fanin status` (one line per project), `fanin task list`, `fanin overview`.
- `fanin task add` queues a task (`--project`, `--analyze|--task|--plan`).

## How to get to it (user POV)

The owner runs `fanin <command>` in a shell with `FANIN_URL` and `FANIN_TOKEN` set.

## Driving it with the built binary

Preconditions: Launch and Doctor passed; the helpers load `FANIN_URL`, `FANIN_TOKEN` and the built `fanin` from the run.

- `helpers/drive-cli.sh` captures `fanin version`, `fanin status` and `fanin task list --project demo` into
  `$EVIDENCE_DIR/cli/` (`.cmd`, `.out`, `.err`, `.exit`) and expects the line `demo ` in `status.out`.
- `helpers/queue-task.sh <feature> <name> task <text>` runs `fanin task add --project demo --task <text>` and prints the
  task ID (`demo-1`).

## Gotchas

- The worker sandbox of this repo may deny `fanin task add`; then run with `FANIN_QUEUE_VIA=api`, which posts the same
  body to `POST /api/v1/tasks`, and say so in the verdict.
- `fanin status` prints `loop=idle` until the scheduler has work; the first line is the build and its commit.
