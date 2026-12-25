## What

A worker's permission prompt that no rule decides no longer holds the worker for hours:

- **Deadline (PM-10, PM-11).** The owner question stays open for `permission.PromptTimeout` (2 minutes, injected clock) from its stored asked-at time. Without an owner answer fanin closes it itself (`answered_by=fanin`, answer `denied by rule: <Tool> <first word>`, redacted with `forge.Redact`, never the full command) and denies the prompt. The reason names the rule, says nobody is asked further and names the form to use: a single `rm`/`mv`, the Write or Edit tool, or "go on without it and note it in the PR". An owner answer before the deadline wins; at the deadline it is refused. The deadline never allows. On start-up `Service.Resume` denies open permission questions past their deadline and arms the rest; the hook's retry waits on the same stored question.
- **Move and delete forms (PM-12 to PM-14).** `allowrule.Moves` allows exactly `rm [-f] <path>...`, `rm -r[f] <path>...` and `mv [-n|-f] <path> <path>`, each path strictly inside the task's worktree or the run's temp directory, after resolving each parent (and an `mv` target directory) on the worker's host (`filepath.EvalSymlinks` locally, a `cd -P`/`pwd -P` script through the host runner remotely; no answer refuses). Refused: shell operators, newline, redirection, substitution, variables, globs, braces, `~`, quotes, backslash, any non-clean path (`.`, `..`, `//`, trailing `/`), the roots themselves, `.git`, guarded and owner paths (also a directory holding one), every other option.
- **Hook cwd.** `faninmcp.Hook.Cwd` carries Claude's hook `cwd` for relative paths; `faninmcp.Protocol` 4 → 5. `MinProtocol` stays 1: an older host sends no cwd, so only absolute paths count (fails closed).
- The sentence "Nothing that deletes is approved" in the spec now names the exception.

## Tests

- `internal/allowrule/move_test.go`: table of every form and every refusal of point 5, real symlinks in a temp dir, host resolver fakes, `FuzzMoves` (no allowed command holds a shell metacharacter, quote, backslash or `..`).
- `internal/permission/deadline_test.go`: deny after the deadline on the manual clock with the form in the reason, answer one tick before (wins) and at the deadline (refused), redaction, restart with the real store (stored deadline kept, past deadline denied on start-up, armed deadline after start-up), rm/mv allowed through `Decide`, symlink out asked.
- `cmd/fanind/permission_test.go`: guarded globs and the run's places, local and remote.
- `go test -race -shuffle=on -count=30 -cpu 1,4 ./internal/permission/` green.

## Decisions (self)

- Scratch directory = the run's temp directory, not Claude's shared `/tmp/claude-<uid>`: [spec, Move and delete forms](docs/dev/spec/permission.md#move-and-delete-forms).
- Every non-clean path is refused, also a `..` that stays inside and a trailing `/`: [spec, Move and delete forms](docs/dev/spec/permission.md#move-and-delete-forms).
- Guard and owner globs refuse any overlap with the path or what lies below it; the owner list is read from the project's checkout and an unreadable one refuses: [spec, Move and delete forms](docs/dev/spec/permission.md#move-and-delete-forms).
- The denial by rule is fanin's answer to the question (redacted tool and command word), no new event type; without the hook's cwd relative paths are refused: [spec, Decision](docs/dev/spec/permission.md#decision).

## Protocol

`faninmcp.Protocol` raised to 5 (the hook sends `cwd` in a permission event). `MinProtocol` unchanged: older hosts keep working, with relative paths refused.

## Size

About 1250 lines in 16 files, over the 600-line note mark: most is tests (the refusal table, restart and wiring tests) and spec text. The production code is about 450 lines (`internal/allowrule/move.go`, `internal/permission/service.go`, `cmd/fanind/permission.go`).
