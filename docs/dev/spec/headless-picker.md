# Headless runtime and picker spec

`internal/runtime/headless` runs one short `claude -p` session to completion; `internal/pick` builds on it to choose
the next task. Both go through `runtime.Runner`, every wait through the injected `Clock`. The headless runtime is
synchronous (`Run`, no pane to observe), so it does not implement the herdr-shaped `WorkerRuntime`; opencode joins it
later as another argv behind the same `Run`.

## Headless run

`Run(ctx, Spec) (Result, error)` starts `claude -p --output-format json --model <model> [--allowedTools <a,b>]` in
`Spec.Dir` with the prompt on stdin. The JSON answer gives `Result.Output` (the final text) and `Result.Usage`
(input, output, cache creation and cache read tokens).

- `Spec.Env` is added to the process environment, such as the review's `GIT_LFS_SKIP_SMUDGE=1`.
- `Spec.Endpoint` runs the same command line behind the key wrapper, with the endpoint's variables and model id; an
  unusable key file is `runtime.ErrEndpointKey`, a config directory with credentials of its own is
  `runtime.ErrEndpointConfig`, and nothing is started; the wrapper adds `--setting-sources user`,
  and the repository's deny and ask rules go along as denials (`runtime.ErrRepoRules` when they cannot be read)
  ([launch](config.md#launch-of-an-endpoint-kind-mc-18-mc-21-to-mc-25)).
- `Spec.Timeout` is armed on the Clock; past it the process is killed and `Run` returns `ErrTimeout` with the output tail.
- A non-zero exit is the runner's `*runtime.ExitError`; unparsable JSON, `is_error` or an empty result is `runtime.ErrOddAnswer`.
- A spec without model, prompt or a positive timeout is `runtime.ErrInvalidSpec`; nothing is started.

## Todo picker

`pick.Chooser` is what the scheduler calls first for a task without a prompt (PK-9..PK-11). It picks in Go and runs
the model picker below only when the todo file does not parse. It spends no tokens.

- The todo file is the project's `todo_file` (default `TODO.md`) in the checkout. Each item is one checklist line,
  `- [ ] <ID> <title>` (`*` works too, nesting is ignored); `- [x]` is done. Other text is ignored. An empty file has
  no items. Text without any checklist line, or a `[ ]` line without an ID, is `ErrTodo` (PK-9).
- The first open item that nothing names is the pick. An item is named when its ID, as a whole token and ignoring
  case, is in the head branch or title of an open PR, in a remote branch (`git ls-remote --heads origin`), in the
  title of an open `needs-owner` issue (GitHub only; the forge seam has no Gitea issue read) or in the request's
  in-progress list (PK-10). `AP-2` does not match `ap-20`.
- The pick is `<ID> <title>` with no model: the routing rules (MC-1) choose it. No item left is idle (PK-3).
- A read of the forge, git or the todo file that fails is `ErrBadPick`, never an empty answer; the worker then picks
  its own task (PK-4).
- A missing or unparsable todo file runs the model picker, logs `pick: todo file unusable, the model picks` and
  adds a `pick_fallback` event to the task, counted as `fanin_pick_fallbacks_total` (PK-11). The model's pick is used
  as before, tokens included (PK-8).

## Picker

`Picker.Pick(ctx, Request) (Result, error)` runs the picker with the model and timeout of `pick.Config` (the picker
model comes from the worker kind's config; default timeout 600 s, PK-1).

| Forge | Allowed tools | In-progress rule |
|---|---|---|
| github | `Read,Glob,Grep,Bash(gh pr list:*),Bash(gh issue list:*)` | `gh pr list` / `gh issue list` (PK-1) |
| gitea | `Read,Glob,Grep` | the request's in-progress list; the project's base branch (PK-2) |

The prompt names the project, the base branch, the in-progress rule and the answer contract. The last non-empty line
of the output decides:

- `PICK sonnet|opus: <task>` sets task and model (PK-1).
- `NOTHING: <reason>` is an idle result; no worker starts (PK-3).
- Anything else (junk, an unknown model, a PICK inside a line or before the last line, no task, a timeout, a failed
  run) is `ErrBadPick` with the output tail, never a pick (PK-4). The caller logs "pick failed" and spawns a worker
  that chooses its own task.
