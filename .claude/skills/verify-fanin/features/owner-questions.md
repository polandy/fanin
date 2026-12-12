---
name: owner-questions
paths:
  - "internal/ask/**"
  - "internal/owner/**"
  - "internal/ownermcp/**"
  - "internal/decide/**"
  - "pkg/faninmcp/**"
  - "cmd/fanin/cmd_answer.go"
  - "cmd/fanin/cmd_wait.go"
---
# Owner questions

A worker asks the owner a non-routine question; the owner sees it and answers; the worker's call returns the answer.

## Sub-features

- `fanin wait --owner` prints the next owner event.
- `fanin answer <task> <option>` answers the open question.
- The needs-you page shows the waiting task.

## How to get to it (user POV)

The owner is told by `fanin wait --owner`, reads `fanin overview` or `/ui/#needs`, then runs `fanin answer`.

## Driving it with the CLI and Playwright

Preconditions: Launch and Doctor passed.

- `helpers/drive-question.sh` queues a task (the scheduler starts a run through the fake `herdr`), reads the run id and
  token from `<state dir>/runs/<run>/mcp.json`, posts a question of class `deploy` to `POST /api/v1/runs/<run>/ask` (the
  worker's own call, blocking), waits with `fanin wait --owner`, captures `fanin overview` (`needs_owner`), screenshots
  `#needs`, runs `fanin answer <task> 1` and checks that the ask returned `owner: true, option: 1`.
- Evidence lands in `$EVIDENCE_DIR/owner-questions/`.

## Gotchas

- fanin refuses a routine question (`routine: true`, no question opened); the drive uses a non-routine class.
- The worker is the boundary stand-in: no real Claude runs, the fake herdr only answers the calls the scheduler makes.
