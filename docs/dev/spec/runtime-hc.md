# hc runtime spec

Status: spec of record. Its scenarios are HC-1 to HC-18 in [`scenarios/HC-hc-runtime.md`](../scenarios/HC-hc-runtime.md).

`internal/runtime/hc` is a second `WorkerRuntime` adapter (concept D2) beside
[`runtime-herdr.md`](runtime-herdr.md). It drives `hc` (herdr-core, 0.1.22 or newer) instead of `herdr`. The spike
in [`hc-program-status.md`](hc-program-status.md) is the evidence for every status rule below. The interface, the
`RunEvent` types and the sentinels stay as they are; callers never know which adapter runs a task.
[ADR-0003](../adr/0003-worker-runtime-hc.md) makes hc the target runtime for interactive workers, with `fanind` as
its only client; this spec covers the adapter as it is today.

Every `hc` call goes through `runtime.Runner`, every wait through the injected `Clock`. The adapter supports
`Kind` claude only; an opencode spec is `ErrInvalidSpec` before any `hc` call (see Config).

## Terminals and `RunHandle`

One run is one hc terminal. hc has no workspace or tab: the terminal is the unit the owner attaches to
(`hc attach`).

- **Name.** The terminal's `--name` is the agent name. hc's name rule (1 to 32 of `[a-z0-9_-]`, unique among live
  terminals of one core) is the agent rule of SP-14, so the same check runs before any `hc` call.
- **Address.** `hc run` answers with the terminal's `address`: `t7` on this host, `<machine>/t7` on another.
  The adapter keeps that address, never the name, for every later call: a name can be reused once the terminal
  finished, an address cannot.
- **Host.** `RunSpec.Host` empty or `local` runs here; any other host runs with `--on <host>`. The hc machine name
  is the host's name in `hosts.yaml`; `fanin doctor` checks that `hc machine ls` lists it (see Config). A remote
  run's address is always `<host>/t7` (a bare answer is qualified with the host), so every later call (read, send,
  keys, get, kill, rm, events) reaches the host's terminal and never a control-host terminal of the same number.
  A remote `RunSpec` whose `Worktree`, `MCPConfig`, `Settings`, `SkillDir`, `PathDir`, `Endpoint.ConfigDir` or
  `Endpoint.KeyFile` lies under the control host's
  run directory (`Config.LocalRunDir`) is `ErrInvalidSpec` before any hc call: those paths are on the host (RH-16).
- **Labels.** Every terminal carries `fanin.task=<task id>`, `fanin.run=<run id>` and `fanin.project=<project>`.
  They let `fanind` find its own terminals after a restart and tell them from the owner's; what a restart keeps and
  what it redoes is in [sched: Restart at any time](sched-restart.md#restart-at-any-time-rp-1-to-rp-7-dp-5).
- **Parent.** Workers start with `--no-parent --no-notify`. A child of a terminal ends with its parent; a worker
  must outlive a `fanind` restart, and its notes must not be typed into whatever terminal started `fanind`.

`RunHandle` gains one field, `Runtime` (`herdr` or `hc`; empty is herdr for rows written before this adapter).
For an hc run it holds `Host`, `Agent` (the terminal name) and `Pane` (the terminal address); `Workspace` and `Tab`
stay empty. Code that asks "does this run have a live worker" keeps reading `Pane != ""`. The store keeps
`Runtime` with the worker columns, and the daemon picks the adapter by the handle's `Runtime`, not by the current
config: a run started under herdr finishes under herdr after the project switches.

## hc commands

Every call passes `--json`; `read` answers plain text. An error is `{error: {kind, message, hint}}` on stderr with
a non-zero exit code. The adapter matches on `kind`, never on the message.

| Step | argv after `hc` | Answer read |
|---|---|---|
| start | `run --bg --json --no-parent --no-notify [--on <host>] --name <agent> --cwd <worktree> --label fanin.task=<id> --label fanin.run=<id> --label fanin.project=<p> -- <launch>` | `.address`, `.state`, `.exit_code` |
| state | `get --json <addr>` | `.state` (`live` \| `finished`), `.status`, `.records`, `.reported`, `.turn`, `.labels` |
| events | `events --json --terminal <addr>` (long-lived, see Observe) | one JSON line per fact |
| screen | `read --lines <n> <addr>` | plain text |
| prompt | `send --json <addr> <text>` | `.started`, `.status`, `.turn` |
| key | `keys --json <addr> <key>` (an owner's option number, OA-1, or `enter`) | `.status`, `.turn` |
| typed text | `send --force --json <addr> <text>` (a free-text dialog answer, OA-21) | `.status`, `.turn` |
| stop | `kill --json <addr>`, then `rm --json <addr>` | exit code |
| version | `--version` (doctor only) | `hc <semver>` |
| machines | `machine ls --json` (doctor only) | machine names |

`<launch>` is the claude command line of the herdr adapter: `claude --permission-mode <mode> --strict-mcp-config
--mcp-config <file> [--settings <file>] [--model <m>] --name <session> <prompt>`, where `<mode>` is the run spec's
permission mode, `auto` when it names none (PM-17). The prompt goes in as claude's
first argument, so no send can be dropped while claude boots. With a temp directory the launch starts with
`env TMPDIR=<dir> CLAUDE_CODE_TMPDIR=<dir>` (SP-39). With a PATH directory the launch is
`sh -c 'PATH="$0:$PATH" exec "$@"' <dir> claude ...`; the `exec` leaves claude as the terminal's own program, so its
status reports reach hc. A run with `RunSpec.Endpoint` ([launch](config.md#launch-of-an-endpoint-kind-mc-18-mc-21-to-mc-25))
adds the endpoint's variables to the `env` prefix and puts `sh -c <wrapper> fanin-endpoint` in front of `claude`, with
`--permission-mode dontAsk`, the endpoint's model id and, with a skill directory, `--plugin-dir <dir>/.claude`; the
wrapper checks the config directory and reads the key on the run's host, and starts claude with `--setting-sources user`.
The argv shows in `hc get` and `hc ls`; a prompt never carries a secret.

`send --force` answers a dialog, so only Type uses it. Never used: `wait --children` (see Observe), `interrupt`,
`server stop` or `server restart`, `keep`.

## Start (HC-1 to HC-6)

1. Refuse a bad agent name or a kind other than claude with `ErrInvalidSpec` (HC-1).
2. `hc run`. On an error kind:
   - `name_taken`: `hc get` on the name (`<host>/<agent>` for a remote host); a live terminal labelled with this run is the run's own (started,
     go on, like SP-3); any other is `ErrAgentTaken`, no prompt.
   - `invalid_params`, `invalid_template`, `config`: `ErrInvalidSpec` at once, never retried (SP-15).
   - A missing `hc` executable (`runtime.ErrProgramMissing`) is `ErrStartFailed` at once with the unit PATH hint (HC-19).
   - `machine_unknown`: `ErrInvalidSpec` naming the host and the fix `hc machine add`.
   - `spawn_failed`, `unavailable`, a timeout or an unreadable answer: retry after `StartInterval`, up to
     `StartTries`; the last is `ErrStartFailed` with hc's last error (SP-2).
   - An answer without `address` is `ErrOddAnswer` (HC-2).
3. Open the event stream (Observe) and wait up to `ReadyWindow` for the first root status:
   - `working` or `blocked`: the start is done (HC-3).
   - `idle`: claude is at its prompt and did not take the first argument. Read 6 screen lines: an empty input box
     gets `hc send` with the prompt again, any other box gets `hc keys enter` (SP-6). After `WorkChecks` without
     `working` it is `ErrNotWorking` with the status.
   - The terminal finishes: `ErrStartFailed` with its exit code and the last 30 screen lines (HC-4).
   - No report at all (`reported=false`): read 30 screen lines. claude's `trust this folder` dialog is
     `ErrTrustDialog`, naming the address; the terminal stays for the owner (SP-4, HC-5). Anything else is
     `ErrStartFailed` with the screen tail. A missing report alone is never taken as a trust dialog: a slow start
     reports nothing either.
4. Any failure after `hc run` answered, except a trust dialog, runs Stop on the terminal; a failed stop is named
   in the error with `stop it by hand` (SP-16, HC-6).

A failed screen read, resend or key during Start is an error, not a skipped step.

## Prompt, Press and Type

- **Prompt** is `hc send <addr> <text>`, never with `--force` and never with `--if`. Error kinds:
  `blocked` (exit 9: the worker waits on a dialog), `finished` (exit 11), `not_found`, `cancelled` and
  `status_mismatch` are `ErrPromptRefused` with hc's kind and message (SP-5, AW-13, HC-7). `unavailable` or an
  unreadable answer is `ErrUnreachable`. hc wants a read of the screen before each send, so Prompt reads first
  (`hc read`); a send that fails without a kind is retried once after a fresh read, and a second failure is
  `ErrUnreachable` (HC-8, HC-20). `not_found` on the read or the send also wraps `ErrTerminalGone` (HC-21).
  After the send Prompt reads the input box: text still there gets Enter only, at most `UnsentEnters` times
  `WorkCheckInterval` apart, and text left after that is `ErrNotSubmitted` naming task, terminal and status (HC-22).
  Enter goes only on a whole paste; a box that holds only the start of the text gets none and ends as
  `ErrPasteBroken`, as in the herdr adapter's paste check (AW-63). Start's kick leaves such a box alone too.
- **Press** is `hc keys <addr> <key>`. hc lets keys through to a blocked terminal, which is the point: an owner's
  option number answers the dialog (OA-1). `finished` and `not_found` are `ErrPromptRefused`; `invalid_params` is
  `ErrInvalidSpec`; `unavailable` is `ErrUnreachable`.
- **Type** is `hc send --force <addr> <text>`, after Press opened a dialog's free-text field (OA-21): plain `send`
  is refused while the terminal is blocked. `finished` and `not_found` are `ErrPromptRefused`; anything else is
  `ErrUnreachable` and is never resent on its own.

## Observe (HC-9 to HC-16)

Observe is event-driven. One long-lived `hc events --json --terminal <addr>` per run delivers a snapshot, then
every fact change in order (`status`, `turn`, `title`, `finished`, `lost`, `restarted`, `removed`, ...), a
`heartbeat` every 15 s, and `missed` plus a fresh snapshot when the reader fell behind. Each line carries `seq`;
after a `missed` snapshot, lines whose `seq` is not above the snapshot's are dropped. The exact line shapes are
pinned by a fixture recorded from hc 0.1.22 under `internal/runtime/hc/testdata`, the first commit of the code PR.

`runtime.Runner` only runs and waits. The adapter needs a second seam, `runtime.Streamer`
(`Stream(ctx, Cmd) (<-chan string, error)`: stdout lines until the process ends or `ctx` ends), with the exec
implementation in `internal/runtime/exec` and a hand-written fake for tests. The goroutine that reads it starts
through `safego.Go`.

### Status mapping

Only the root record decides the state; child records (subagents) only hold an idle back.

| Root record | Event | Carries |
|---|---|---|
| `working` (from any state) | `working`, once per change | |
| `blocked`, `kind=question` | `dialog` | `Dialog` = `msg` cut to 400 runes; `Options` = the labels of the trailing `(A · B)` group (else after the last question mark), split on ` · `; a question that names `Other` gets claude's `Type something.` row appended, so the owner can answer with text; the question text stays whole (HC-10). Later pages, checkboxes and the first look after a restart come from the screen (HC-26, HC-27) |
| `blocked`, `kind=permission` or `auth` | `dialog` | `Dialog` = `msg`; `Options` from a screen read (see Screen reads); none found is `DialogUnreadable` (HC-11) |
| `blocked`, same `kind` and `msg` again | none | a repeat is not a new dialog |
| heartbeat while `blocked` | `dialog`, with `Repeat` when the page is the one sent before; on a final page with every answer one `1` key instead (HC-26, AW-71) | `Dialog`, `Options`, `Screen` |
| `blocked` -> `working`, and fanin sent no prompt, key or Enter since the block | `answered_in_pane` (WA-3) | |
| `done` or `idle`, no child record | `idle` after the screen check, once per stop (HC-9) | `LastWords`, `Tail` |
| `done` with a child record | none: a subagent still runs | |
| `error` | `idle` with `Status=error` | `LastWords`, `Tail`: the scheduler treats it as a stop without a result |
| terminal `finished` or `removed` | `gone`, the channel closes (AW-7, HC-16) | |
| any other word | `unreachable`, wrapping `ErrOddAnswer` | |

`turn` is never read as "finished": a block also moves it (spike finding 6). `title` lines (the current tool) are
not events; they restart the stall window like output does (HC-12).

**`hc wait --children any` is not a finish signal.** It reports a turn end as `done` while a claude worker only
waits on its own background shell, and that shell's exit later starts an unprompted turn. The adapter never calls
`hc wait`; a root `done` passes the background footer check before it becomes `idle` (HC-13).

### Screen reads

Program status removes the state guessing, not the screen parsing. `hc read --lines 200 <addr>` runs only for:

- **Trust dialog** at Start (see Start): it gives no status at all.
- **Permission options.** The status names the command, not the options (`Yes`, `Yes, and always allow ...`,
  `No`). The herdr dialog parser (AW-9) reads them from the bottom `PageLines` (80). It keys on numbered options and
  claude's `❯` cursor, not on their wording, so a reworded option list still parses.
- **Dialog pages (HC-26).** A blocked terminal is read when it blocks and at every heartbeat, because the status does
  not change between the questions of one dialog.
- **Background footer (AW-3, AW-11).** A root `done` is checked for a footer in the bottom `FooterLines` that
  counts live shells, tasks or agents. While it holds, no `idle` is sent for up to `MaxBGWaits` slices of
  `StallSlice`; the `idle` after the hold carries `BGFooter`. A self-started turn after a `BGFooter` idle is
  `working`, not `answered_in_pane`: the footer said a shell was live (HC-14).
- **`bg-shell` stall (AW-5).** An idle agent held by the footer whose screen stays the same for `BGShellWindow`
  is `stalled` with reason `bg-shell`.
- **`LastWords` and `Tail` (AW-12)** on `idle` and `stalled`, as in the herdr adapter.

While the root is `working`, `blocked` or `error`, hc answers a history read with the screen only, marked
incomplete. That is enough for the dialog and the footer; `Tail` takes what came.

### Stalls, resume, liveness

- **`quiet` stall (AW-4).** A `working` root with no `status`, `title` or `turn` line for `StallSlices` times
  `StallSlice` is `stalled` with reason `quiet`. The heartbeat does not count as activity. No fingerprint is
  needed: status lines replace it. The daemon's `fanin_progress` heartbeat stays the primary stall signal.
- **Windows in heartbeats.** The quiet stall, the footer recheck every `StallSlice`, the footer hold and
  `BGShellWindow` are counted in heartbeats (`Heartbeat`, 15 s each), not read from the clock: a line is then
  judged by what came before it, never by when the reader happened to wake.
- **Unsent input (AW-8).** On Observe's start, the snapshot is the first sample; after each input fanin sends, the
  next heartbeat reads the screen of an idle root. Text left in the input box gets `hc keys enter` up to
  `UnsentEnters` times, then one `stalled` event with reason `unsent-input` and `Unsent` set, as in the herdr
  adapter. Fanin's text is a paste placeholder or the start of the text fanin last sent that terminal; claude's
  titled box and the no-break space after `❯` are read as such, a grey suggestion is not (AW-48, HC-23).
- **Paste check and acknowledgement (AW-62, AW-63).** As in the herdr adapter: a half paste in the box gets no
  Enter and one `stalled` event with reason `paste-broken`; a paste with no beat after it for `AckWait` is pasted
  once more, and a re-send with none for another `AckWait` is one `stalled` event with reason `unacknowledged`. The
  check runs on each heartbeat line of a root that is not blocked, after fanin's text left the box, and its window
  is counted in heartbeats like the others.
- **Liveness (HC-15).** No line, heartbeat included, for `HeartbeatMiss` (45 s), or the stream process ending
  while `ctx` lives, re-opens the stream up to `ReadRetries` times, `ReadRetryInterval` apart. The fresh snapshot
  is compared with the last known root record, so a change made while the stream was down still produces its
  event once. After the last retry the event is `unreachable`, wrapping `ErrUnreachable` and hc's error.
- **Core restart (HC-15).** A `restarted` or `lost` line ends the stream on hc's side; the adapter re-opens it as
  above. A `lost` terminal without `--keep` finishes, which the next snapshot shows as `gone`.

Every event carries the root `state` as `Status` and the clock time `At`. The channel closes when `ctx` ends.

## Stop

`hc kill <addr>`, then `hc rm <addr>`. `not_found` on either is done already. `live` on `rm` (the kill did not
take) and any other error are returned, naming the address (FP-7, MG-7: only the run's own terminal). Stop never
touches a terminal without the run's `fanin.run` label.

## Failure mapping

Fail closed: an unreadable `hc` answer is an error, never a verdict.

| hc answer | Start | Prompt / Press | Observe |
|---|---|---|---|
| exit 3 `not_found` | `ErrStartFailed` | `ErrPromptRefused` | `gone` once `hc get` also says `not_found`, else `unreachable` |
| exit 9 `blocked` | n/a | `ErrPromptRefused`, never retried with `--force` | n/a |
| exit 10 `status_mismatch` | n/a | `ErrPromptRefused` | n/a |
| exit 11 `finished` | `ErrStartFailed` | `ErrPromptRefused` | `gone` |
| `name_taken` | `ErrAgentTaken`, or adopt its own run | n/a | n/a |
| `invalid_params`, `config`, `machine_unknown` | `ErrInvalidSpec` | `ErrInvalidSpec` | `unreachable` |
| `machine_offline`, `unreachable` (the machine is down) | retry, then `ErrStartFailed` | `ErrUnreachable` | `unreachable` wrapping `ErrStatusUnknown`; never `gone` |
| `unavailable`, timeout, other exit | retry, then `ErrStartFailed` | `ErrUnreachable` | retry, then `unreachable` |
| JSON without the read field, unknown status word | `ErrOddAnswer` | `ErrOddAnswer` | `unreachable` wrapping `ErrOddAnswer` |

Each error wraps the `*runtime.ExitError` where there is one and names the agent and the address.

## Limits

`hc.Config`, defaults from `DefaultConfig()`. Fields shared with `herdr.Config` keep its defaults.

| Field | Default | Scenario |
|---|---|---|
| `StartTries` | 8 | SP-2 |
| `StartInterval` | 120 s | SP-2 |
| `ReadyWindow` | 120 s | HC-3, HC-5 |
| `WorkChecks` | 10 | SP-6 |
| `WorkCheckInterval` | 3 s | SP-6 |
| `Heartbeat` | 15 s, hc's heartbeat period | HC-12, HC-13 |
| `HeartbeatMiss` | 45 s (three heartbeats) | HC-15 |
| `ReadRetries` | 3 | HC-15 |
| `ReadRetryInterval` | 30 s | HC-15 |
| `StallSlice` | 300 s | AW-4 |
| `StallSlices` | 3 | AW-4 |
| `BGShellWindow` | 20 min | AW-5 |
| `MaxBGWaits` | 50 slices | AW-3 |
| `UnsentEnters` | 2 Enters per fanin input | AW-8, HC-22 |
| `SubmitGrace` | 120 s after an Enter | AW-8 |
| `AckWait` | 5 min per paste and per re-send | AW-62 |
| `LocalRunDir` | empty (no check); fanind sets the run directory | RH-16 |
| `Acks` | nil (no check); fanind sets the store | AW-62 |

## Config

A project setting picks the terminal runtime; herdr stays the default.

| Key | Type | Default | Notes |
|---|---|---|---|
| `worker_runtime` | `herdr` \| `hc` | `herdr` | runtime for the project's interactive workers; allowed under `defaults` |

- It applies to worker kinds whose `runtime` in `worker-kinds.yaml` is `herdr` (the interactive ones). A headless
  kind (pickers, reviews) is not affected.
- `worker_runtime: hc` with an opencode `worker_kind` or `fallback` is a load error (rule `runtime-kind`): the
  opencode sandbox wrapper only wraps herdr.
- `fanin doctor` checks, for each project on `hc`: `hc --version` is 0.1.22 or newer, and the project's host is
  `local` or listed by `hc machine ls`. A failed check names the project, the host and the fix.
- The switch takes effect for new runs; a live run keeps the runtime in its handle (see Terminals).

The key goes into [`config.md`](config.md) and the JSON Schema with the code PR, not before: a documented key the
loader refuses would be wrong.

## Scenarios

In [`scenarios/HC-hc-runtime.md`](../scenarios/HC-hc-runtime.md), with their tests:

| ID | Scenario |
|---|---|
| HC-1 | a bad agent name or a non-claude kind is `ErrInvalidSpec` before any `hc` call |
| HC-2 | an `hc run` answer without `address` is `ErrOddAnswer` and nothing is prompted |
| HC-3 | the first root `working` or `blocked` within `ReadyWindow` ends Start |
| HC-4 | a terminal that finishes before any report is `ErrStartFailed` with its exit code and screen tail |
| HC-5 | no report and a trust dialog on screen is `ErrTrustDialog`, the terminal stays; no report and no dialog is `ErrStartFailed` |
| HC-6 | a failed Start after `hc run` kills and removes the terminal |
| HC-7 | `hc send` refused as `blocked` is `ErrPromptRefused`; no call ever carries `--force` |
| HC-8 | a failed send is not resent by the adapter |
| HC-9 | root `working`, `blocked` and `done` map to `working`, `dialog` and `idle`; a repeat makes no event |
| HC-10 | a question block takes `Dialog` and `Options` from `msg` without a screen read |
| HC-11 | a permission block takes `Options` from the screen; none found is `DialogUnreadable` |
| HC-12 | `title` lines keep a working run from a `quiet` stall; heartbeats do not |
| HC-13 | a root `done` with a live shell footer sends no `idle` until the hold ends; the `idle` carries `BGFooter` |
| HC-14 | a self-started turn after a `BGFooter` idle is `working`, not `answered_in_pane` |
| HC-15 | a silent or ended stream is re-opened; a change made meanwhile yields its event once; after the retries `unreachable` |
| HC-16 | a `finished` or `removed` terminal is `gone` and the channel closes |
| HC-17 | `worker_runtime` picks the runtime per project, herdr by default; a run keeps the runtime it started in |
| HC-18 | `fanin doctor` checks hc's version and host for each project on hc, and resolves tools on the fanind unit's PATH |
| HC-19 | a missing `hc` executable fails the start at once, never retried |
| HC-22 | a message left in the input box gets Enter only; still unsent after `UnsentEnters` is `ErrNotSubmitted` |
| HC-23 | the confirm step reads claude's titled box with a no-break space; a suggestion gets no Enter |
| HC-26 | every question of a dialog is reported in turn, the answered final page is submitted once |
| HC-27 | a multi-select, unreadable or unfinished page gets no key |

## Not yet

- opencode under hc, and hc for headless runs.
- Templates (`hc run <template>`): the launch line stays fanin's own.
- Remote Control names, as in the herdr adapter.
