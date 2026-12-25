# Runner timeouts

Every external process goes through `runtime.Runner` and has a limit (SCENARIOS FP-8, FP-9).

- `runtime.Cmd.Timeout` is required. `Cmd.Validate` refuses a zero or negative one (`runtime.ErrNoTimeout`) and an
  empty argv; the exec runner, `runtime.Timed` and the test `RecordingRunner` all call it before anything runs.
- `runtime.Timed(inner, clock, log)` bounds each call on the injected `Clock`. At expiry it cancels the call's
  context and returns a `*runtime.TimeoutError` (matches `runtime.ErrTimeout`). `exec.Runner` is `Timed` over the
  real process runner; its zero value uses the wall clock.
- The process runner starts the command in its own process group and, on cancel, sends SIGKILL to the whole group,
  so a child (`sleep`, a build tool) does not outlive the limit.
- The runner never retries. A caller treats a timeout like any other failed call: a gate or forge read is an
  error, not a verdict (FP-6); a pane call fails the step.

Limits are constants in `internal/runtime`: `GitTimeout` (local git), `GitNetTimeout` (fetch, push, pull, clone,
ls-remote, bundle, lfs; chosen by `runtime.GitLimit`), `ForgeTimeout` (a `gh` call), `PaneTimeout` (a herdr call; `agent
start` adds `StartTimeout`) and `ToolTimeout` (docker, signal-cli, sudo probes). Longer waits own their limit:
`github.WatchRunTimeout`, `hook.DefaultTimeout` (post-merge hook when `Request.Timeout` is zero),
`hook.PreGoTimeout`, `headless.Spec.Timeout` and the opencode review timeout plus `ToolTimeout`.

The hook and headless runtimes no longer run their own timer: they set `Cmd.Timeout` and map `runtime.ErrTimeout`
to their own `TimeoutLine` / `headless.ErrTimeout`.
