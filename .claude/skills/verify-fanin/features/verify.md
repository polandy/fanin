---
name: verify
paths:
  - "internal/verify/**"
  - "internal/verifyinit/**"
  - "internal/skills/**"
  - "cmd/fanin/cmd_verify.go"
---
# Verify setup

`fanin verify init <project>` queues the one-time task that writes a project's verify skill.

## Sub-features

- `fanin verify init <project> [--app NAME]`: the task ID is printed.
- The project's `verify_run.skill` decides the app; a project without it is refused.

## How to get to it (user POV)

The owner runs `fanin verify init <project>` once, then follows the task like any other.

## Driving it with the CLI

Preconditions: Launch and Doctor passed; the fixture project `demo` has `verify_run: {skill: verify-demo}`.

- `helpers/drive-verify.sh` runs `fanin verify init demo`, captures it in `$EVIDENCE_DIR/verify/init.*` and checks the
  printed task ID in `fanin task list --project demo`.

## Gotchas

- `--app` is prefixed with `verify-`: `--app verify-demo` means `verify-verify-demo` and conflicts with the project.
- Without `verify_run` the call fails with 409 and the fix in the message; that is the expected refusal, not a bug.
