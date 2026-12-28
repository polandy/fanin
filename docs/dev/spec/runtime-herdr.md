# herdr runtime spec

`internal/runtime` defines the `WorkerRuntime` interface (concept D2); `internal/runtime/herdr` is its first
adapter. Every herdr call goes through `runtime.Runner`, every wait through the injected `Clock`.

## Interface

| Method | Does |
|---|---|
| `Start(ctx, RunSpec) (RunHandle, error)` | workspace, tab, agent start, prompt; returns once the agent works |
| `Prompt(ctx, RunHandle, text) error` | sends text; a refusal is an error at once (SP-5, AW-13); text left in the box gets Enter only, and text still there after `UnsentEnters` Enters is `ErrNotSubmitted` (SP-30); only part of the text in the box gets no Enter and is `ErrPasteBroken` (AW-63) |
| `Observe(ctx, RunHandle) (<-chan RunEvent, error)` | polls herdr and the pane and streams `RunEvent`s (see Observe) |
| `Stop(ctx, RunHandle) error` | closes the run's pane, never its tab (FP-7, MG-7); asks `agent get` first: a gone agent, or one in another pane, counts as closed and an unknown status is an error (WD-23) |

`RunSpec` carries the task and run IDs (for logs), the project label, host, worktree and its branch (empty for opencode, which starts in the checkout), agent name, short title, model, prompt and MCP config path, plus the worker kind (`claude` or
`opencode`; empty is claude), the base branch, a directory to put first on the pane's PATH and the endpoint of the run's kind, if it has one.
The session name is `<project> · <short title> · <agent>` (SP-1); the title is left out when empty. Agent names
are slot names without a lane (C-SLOTS). `RunHandle` names host, agent, workspace, tab and pane, plus the task and run IDs and the project for logs.

Errors are sentinels in `internal/runtime`, matched with `errors.Is`: `ErrInvalidSpec`, `ErrOddAnswer`,
`ErrStartFailed`, `ErrAgentTaken`, `ErrTrustDialog`, `ErrPromptRefused`, `ErrNotWorking`, `ErrStatusUnknown`,
`ErrUnreachable`, `ErrNotSubmitted`, `ErrPasteBroken`.
Each wraps herdr's `*runtime.ExitError` where there is one, and names the agent, pane and tab.

## herdr commands

Taken from the bash orchestrator's `spawn.sh`, `lib.sh` and `finish.sh`, which drive the herdr in use today.
A run on another host prefixes every command with `herdr --machine <host>`. Every answer is JSON on stdout.

| Step | argv after `herdr` | Answer read |
|---|---|---|
| find workspace | `workspace list` | `.result.workspaces[] \| {label, workspace_id}` |
| create workspace | `workspace create --cwd <worktree> --label <project> --no-focus` | `.result.workspace.workspace_id` |
| new tab | `tab create --workspace <ws> --cwd <worktree> --label <agent> --no-focus` | `.result.tab.tab_id`, `.result.root_pane.pane_id` |
| PATH | `pane run <pane> 'set -gx PATH <dir> $PATH'`, only with a PATH directory | exit code |
| temp directory | `pane run <pane> "set -gx TMPDIR '<dir>'; set -gx CLAUDE_CODE_TMPDIR '<dir>'"`, only with a temp directory (SP-39) | exit code |
| start | `agent start <agent> --pane <pane> --timeout <ms> --kind claude -- --permission-mode <mode> --strict-mcp-config --mcp-config <file> [--settings <file>] [--model <m>] --name <session>` | exit code |
| start (opencode) | `agent start <agent> --pane <pane> --timeout <ms> --kind opencode -- <project>` | exit code |
| status | `agent get <agent>` | `.result.agent.agent_status`, `.result.agent.pane_id` |
| listed? | `agent list` | `.result.agents[].name` |
| pane text | `pane read <pane> --lines <n>` | plain text |
| prompt | `agent prompt <agent> <text>` | exit code |
| Enter | `agent send-keys <agent> enter` | exit code |
| key | `agent send-keys <agent> <key>` (an owner's option number, OA-1) | exit code |
| typed text | `pane send-text <pane> <text>`, then Enter (a free-text dialog option, OA-21; `agent prompt` refuses a blocked agent) | exit code |
| close | `pane close <pane>` | exit code |

`<mode>` is the run spec's permission mode, `auto` when it names none (PM-17).

herdr reports `working`, `blocked`, `idle` and `done`. The adapter adds `gone` for an agent that `agent get`
cannot read and `agent list` does not list. A failing or unreadable `agent list`, or an agent that is listed but
has no readable status, is `ErrStatusUnknown` (SP-11): never a verdict, and never followed by a second start.

## Start (SP-1 to SP-6, SP-29)

1. Reuse the workspace labelled with the project, else create it. Open a new tab labelled with the agent.
2. Wait `ShellPause` (5 s) for the pane's shell, then put the PATH directory first and export the run's temp directory when the spec has them.
3. `agent start`. On failure, ask for the agent's status:
   - listed in this pane: started, go on (SP-3);
   - listed in another pane: `ErrAgentTaken`, no prompt (SP-3);
   - gone: read 30 pane lines; claude's `trust this folder` dialog is `ErrTrustDialog`, naming pane and tab
     (SP-4); else retry after `StartInterval`, up to `StartTries` tries. The last failure is `ErrStartFailed`
     with herdr's last error (SP-2). An error that carries a herdr validation code (`invalid_<field>`, e.g.
     `invalid_agent_name`) is never retried: it is `ErrInvalidSpec` at once (SP-15).
4. `agent prompt`; a refusal is `ErrPromptRefused` with herdr's reason and the pane (SP-5). A tab or workspace
   answer without its ids is `ErrOddAnswer`, before any start (SP-5).
5. Up to `WorkChecks` times, every `WorkCheckInterval`: `blocked` ends the start, and so does `working` for
   opencode. Otherwise read 6 pane lines. A claude whose box no longer holds unsent input (`screen.UnsentInput`,
   e.g. `❯ [Pasted text #1 +36 lines]`) and that herdr calls `working` has taken the prompt: the start ends.
   Unsent input gets Enter only, never a second paste, even while herdr already calls the agent `working` (SP-29);
   an empty input box (claude: `❯` alone or with its `Try "` hint; opencode: `┃  Ask anything`) gets the prompt
   again, any other box gets Enter (SP-6), except a box that holds only the start of the prompt: it gets neither,
   and after the last check it is `ErrNotWorking` wrapping `ErrPasteBroken` (AW-63). After the last check it is `ErrNotWorking` with the status; when the
   prompt still sits in the box it also wraps `ErrPromptRefused` and says so, naming the agent and the pane (SP-29).

A failed pane read, resend or Enter is an error, not a skipped step.

`Start` refuses an agent name that is not 1 to 32 characters of `[a-z0-9_-]` with `ErrInvalidSpec` before any
herdr call (SP-14). Any failure after the tab was created, except a trust dialog the owner must answer (SP-4),
closes the tab's root pane with `pane close`, which closes the one-pane tab (SP-16). A failed close is named in
the error with `close it by hand`.

## Observe (AW-3 to AW-9, AW-12, WA-3)

The pane text is read only to spot dialogs, stalls and live background work, never for the result (C-REPORT):
the result comes from `fanin_report` or `result.json`.

Every `PollInterval` one probe runs `agent get` and `pane read <pane> --lines 200`. Its events:

| Event | When | Carries |
|---|---|---|
| `working` | the agent starts working | |
| `idle` | herdr says `idle` or `done`, once per stop | `LastWords`, `Tail` |
| `gone` | herdr no longer lists the agent; the channel closes, the pane is not read (AW-7) | |
| `dialog` | every poll while herdr says `blocked`, with `Repeat` when the page is the one sent before (AW-71); a final page with every answer gets one `1` key instead (HC-26) | `Dialog`, `Options`, `Screen` |
| `background` | an idle agent's live background footer starts holding it, once per hold (AW-29) | |
| `stalled` | see Stalls | `Reason`, `LastWords`, `Tail` |
| `answered_in_pane` | the agent leaves a dialog, or goes from idle to working, and fanin sent it no prompt, Enter or key since it began waiting (WA-3) | |
| `unreachable` | a read stayed failed after every retry, or an Enter failed; the channel closes | `Err` |

Every event carries herdr's `Status` and the clock time `At`. The channel also closes when `ctx` ends.

- **Reads (AW-6, AW-7).** A failed `agent get` (with its `agent list`), a failed `pane read` and an empty pane
  are re-read up to `ReadRetries` times, `ReadRetryInterval` apart. A failed read is never a sample, so a hiccup
  between two samples neither stalls nor settles the run. After the last retry the event is `unreachable`, wrapping
  `ErrUnreachable` and herdr's error. A status word other than `working`, `blocked`, `idle` or `done` is an odd
  answer and goes the same way.
- **Dialogs (AW-9).** The bottom `PageLines` (80) are searched for numbered options counted from 1, at least two,
  one of them behind claude's `❯` cursor. The question is the nearest text line above the first option.
  `Dialog` is `<question> 1. <option> / 2. <option>`, cut to 400 runes; `Options` are the labels without their
  numbers. A blocked pane without such options is `unreadable` and has no `Options`, nor has a multi-select page (HC-27). A numbered list in a reply has no cursor and is no dialog.
- **Background work (AW-3).** A footer in the bottom `FooterLines` (4) that counts background tasks, agents or
  shells holds an idle agent: `background` is sent once as the hold begins, and no `idle` is sent for up to
  `MaxBGWaits` (50) slices of `StallSlice`. The `idle`
  sent once the hold is over carries `BGFooter`, so the scheduler waits again (AW-11). A footer further up the
  scrollback does not count.
- **Stalls (AW-4, AW-5).** The pane fingerprint drops the spinner line and timers and token counts. A working
  agent whose fingerprint stays the same for `StallSlices` (3) times `StallSlice` (300 s) is `stalled` with reason
  `quiet`; an idle agent held by a live shell footer whose tail stays the same for `BGShellWindow` (20 min) is
  `stalled` with reason `bg-shell`. Real output restarts the window, and each stall starts the next one. The
  daemon takes a missing `fanin_progress` heartbeat as the stall signal; the fingerprint is the fallback for
  workers without MCP.
- **Unsent input (AW-8).** After every input fanin sends (and once on Observe's start), the next idle sample
  confirms the input box is empty; a working sample confirms it as well. Text still in the box gets Enter, at most
  `UnsentEnters` (2) times per input, and no `idle` is sent until the box is empty or `SubmitGrace` (120 s) after
  the last Enter has passed. Text left after the last Enter is one `stalled` event with reason `unsent-input`; the
  next input fanin sends starts the count again. Text fanin did not send gets no Enter: fanin's text is a paste
  placeholder or the start of the text it last pasted to that agent, a grey suggestion is not (AW-48).
- **Paste check (AW-63).** Fanin presses Enter on its own text only when the paste is whole: claude collapsed it
  into its placeholder (`[Pasted text #1 +42 lines]`), or all of the sent text stands inline in the box, which
  claude does for a short paste (`screen.Collapsed`). A box that holds only the start of the sent text is a half
  paste: no Enter, which would submit half a prompt, and no second paste, which would add to it. The confirm step
  looks `UnsentEnters` more times, `WorkCheckInterval` apart, for the rest to arrive, then answers
  `ErrPasteBroken`, which never wraps `ErrNotSubmitted`. The observer sends one `stalled` event with reason
  `paste-broken`, without `Unsent`, instead of the Enter.
- **Acknowledgement (AW-62).** A pasted text counts as delivered only once the worker acknowledges it: a liveness
  beat (`heartbeat` or `hook_progress`, OB-16) at or after the paste, read through `Config.Acks` (the store's
  `LastSeen`; nil checks nothing). Busy state is never guessed from the pane. Each probe on a working or idle
  agent, once fanin's text has left the box (AW-8 is done), looks: the window starts at the first probe that sees
  the paste. Without a beat for `AckWait` (5 min) the observer pastes the same text once more through `Prompt` and
  logs `message re-sent, no acknowledgement`; without one for another `AckWait` it sends one `stalled` event with
  reason `unacknowledged`. A failed re-send sends it at once. A dialog probe looks at nothing, so nothing is pasted
  into a dialog. A run that never sent a beat (no hooks, no MCP, e.g. opencode) cannot acknowledge and is not
  checked; an unreadable beat is logged and decides nothing until the next probe. Keys and dialog answers are not
  checked. The state lives in the observer: a fanind restart forgets an open check.
- **Last words (AW-12).** `LastWords` is the last 5 non-empty lines above the input box, so the box and the footer
  are dropped. `Tail` is the whole pane read; the daemon stores it per run.

## Limits

`herdr.Config`, defaults from `DefaultConfig()`:

| Field | Default | Scenario |
|---|---|---|
| `StartTries` | 8 | SP-2 |
| `StartTimeout` | 120 s, passed as `--timeout` in ms | SP-2 |
| `StartInterval` | 120 s between tries | SP-2 |
| `ShellPause` | 5 s | SP-1 |
| `WorkChecks` | 10 | SP-6 |
| `WorkCheckInterval` | 3 s | SP-6 |
| `PollInterval` | 30 s between probes | AW-3 to AW-9 |
| `ReadRetries` | 3 | AW-6 |
| `ReadRetryInterval` | 30 s | AW-6 |
| `StallSlice` | 300 s | AW-3, AW-4 |
| `StallSlices` | 3 | AW-4 |
| `BGShellWindow` | 20 min | AW-5 |
| `MaxBGWaits` | 50 slices | AW-3 |
| `UnsentEnters` | 2 Enters per fanin input | AW-8 |
| `SubmitGrace` | 120 s after an Enter | AW-8 |
| `AckWait` | 5 min per paste and per re-send | AW-62 |
| `Acks` | nil (no check); fanind sets the store | AW-62 |

They are not in the YAML config yet; the daemon wiring adds them when it starts workers.

## Opencode workers (SP-9)

`internal/runtime/opencode` wraps the herdr adapter. A claude spec passes through; any kind but claude and
opencode is `ErrInvalidSpec`. For an opencode spec, before any herdr call:

1. `sudo -n -u aiagent git -C /srv/aiagent/<project> status --porcelain`; any line is `opencode.ErrDirtyClone`
   (`<clone> is not clean`, the first 5 lines, and the hint to move the leftovers out, never delete them).
2. `git -C <worktree> fetch -q origin <base>`, then `git bundle create -q - refs/remotes/origin/<base>`.
3. The bundle goes on stdin to `sudo -n -u aiagent sh -c <SyncScript> sh <clone> <base>`, which writes it beside
   the clone and fetches it into `refs/remotes/origin/<base>`: the sandbox has no network.
4. The shim `<state dir>/oc-bin/opencode` (`exec /usr/local/bin/oc "$@"`) is written atomically, mode 0755.
5. herdr starts `--kind opencode` with the shim directory on PATH; the oc prompt follows as for claude.

A sudo password prompt is an error that names the missing NOPASSWD sudoers line. `fanind` always wraps the herdr
runtime this way; the scheduler only sends opencode specs for GitHub PR tasks (see [`sched.md`](sched.md)).

## Endpoint runs (MC-18, MC-24)

A run with `RunSpec.Endpoint` ([launch](config.md#launch-of-an-endpoint-kind-mc-18-mc-21-to-mc-25)) needs `Config.ShimDir`
(`<state dir>/claude-bin`) and a local host; else it is `ErrInvalidSpec`, an unusable key file is `ErrEndpointKey`
and a config directory with credentials of its own `ErrEndpointConfig`, all before any herdr call. After the temp directory, `Start` writes the wrapper `<ShimDir>/claude` atomically (mode
0755, the same for every run, without a key), puts `ShimDir`, quoted, first on the pane's PATH and exports `Endpoint.Env` with
one `pane run`. `agent start` then finds the wrapper, which takes its own directory off PATH and execs the real
`claude` with `--setting-sources user` first. The other flags are those of any claude run but `--permission-mode dontAsk`,
the endpoint's model id and, with a skill directory, `--plugin-dir <dir>/.claude`.

## Not yet

Remote Control names come with a later work package.
