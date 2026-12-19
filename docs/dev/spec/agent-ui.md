# Agent UI spec

Status: spec of record, not implemented. Its requirements are AG-1 to AG-30 below; each moves into
[`scenarios.md`](../scenarios.md) with the PR that implements it, together with its test.
Direction: [ADR-0003](../adr/0003-worker-runtime-hc.md), steps in [concept](../concept.md#worker-runtime-adr-0003).
Views: [ui](ui.md). Routes: [api](api.md). Questions and answers: [owner](owner.md).

The owner watches, prompts, answers, stops, kills and takes over running agents from fanin's web UI, its TUI and
its CLI. Every one of them goes through fanind's API with the owner token, and every owner action is an event in the
task's log. No client talks to hc or herdr; no page names them except as the run's `runtime` field.

## Terms

- **Agent**: one unfinished run of an open task that has a worker handle (`runs.agent` set), plus the fleet's owner
  sessions, which are listed but never controlled (AG-3).
- **Screen**: the last lines of the agent's terminal as text, read through `WorkerRuntime.Screen`.
- **Hold**: the owner holds a run (takeover). fanin sends it nothing and its timers stand still until release.
- **Terminal runtime**: a runtime that implements `Attach` (hc). herdr answers `Attach` with a new sentinel
  `runtime.ErrNotSupported` (step 4); headless runs have no agent at all.

## Agents list

**AG-1.** `snapshot.agents` is one `wire.Agent` per agent, ordered: waiting on the owner first (an open question,
oldest first), then held by the owner, then stalled, then working, then idle; ties by project in config order, then
agent name. The daemon sorts; clients never reorder.

| Field | Source | Empty when |
|---|---|---|
| `run_id`, `task_id`, `project`, `title` | the run and its task | never (owner sessions: only `project` and `agent`) |
| `host`, `agent`, `runtime`, `kind`, `model` | as in `wire.Run` ([api](api.md#run)) | as there |
| `state` | `waiting_owner`, `held`, `stalled`, `working`, `idle` or `unreachable` (constants in `wire`) | never |
| `question_id` | the open question the agent waits on | `state` is not `waiting_owner` |
| `dialog_kind` | the question's kind: `dialog`, `tool` or `transcript` | as above |
| `tokens` | `budget.total_tokens` of the run | 0 before the first usage report |
| `context_pct` | as in `wire.Run` | 0 when unknown |
| `since` | when the run entered `state` | never |
| `held_by` | `web`, `tui` or `cli`: the client that took the hold | not held |
| `live` | the runtime can stream a terminal (AG-9) | herdr runs |
| `owner_session` | the fleet lists the agent as an owner session | managed runs |

**AG-2.** The list filters by project and host (`#agents?project=<p>&host=<h>` in the web UI, the same filter keys in
the TUI). A filter with no match says so; it is never an empty page without words.

**AG-3.** Owner sessions from the fleet are listed below the managed agents with state and host only. They have no
detail page and no controls: fanin did not start them and never types into them.

**AG-4.** An unreachable host keeps its agents in the list with `state` `unreachable` and the last known fields; the
controls on them are disabled with the reason. A store or fleet read that fails fails the snapshot (500) as today.

## Agent detail

The web UI shows it at `#agent/<run_id>`; the task page links each unfinished run there. It has five parts: the header
(task, project, host, model, state, tokens, context bar, `since`), the screen, the prompt box, the dialog panel and the
controls.

### Screen

**AG-5.** On open the page reads `GET /api/v1/runs/{id}/screen?lines=<n>` (`n` 1 to `api.MaxScreenLines` = 500,
default 60): `wire.Screen` `{lines: [...], cols, rows, cursor, at, complete}`. `complete` is false when the runtime
gave only the visible screen (hc while the root is not idle). Text is set as text, never as HTML.

**AG-6.** Then the page opens the terminal stream in observe mode (AG-24) and replaces the screen with each `frame`.
The screen is read-only: no key reaches the agent from it in observe mode. The nav marker says `live`, `reconnecting`
or `stored tail`.

**AG-7.** A run whose runtime cannot stream (herdr) shows the screen read once and a Refresh button; a finished run
shows its stored `tail` from the task read ([api](api.md#task-read)). Neither shows a live marker.

**AG-8.** The screen is owner data: the screen and stream routes require the owner token, an exception to "GET needs
no token" in [api](api.md#owner-token). The token never rides in a URL; the stream takes it as the `Authorization`
header (fetch stream, not `EventSource`).

**AG-9.** `live` is true only when the run's runtime implements `Attach`; a client reads it, never the runtime name.

### Prompt box

**AG-10.** A free text box sends `POST /api/v1/runs/{id}/prompt` `{"text": "...", "revision": <task_revision>}`. The
text is typed and submitted as one prompt (`WorkerRuntime.Prompt`). Empty text is 400 `bad_request`; text over
`api.MaxPromptBytes` (16 KiB) is 413 `too_large`. The box keeps its text until the API answers 200.

**AG-11.** Each prompt logs `owner_prompted` with the run, the client (`web`, `tui`, `cli`) and the text cut to a new
limit `model.MaxPromptLogRunes` (2000); the full text is never posted to a forge. A prompt to a working agent is delivered like
any prompt (the agent queues it); fanin adds no wording of its own.

**AG-12.** A prompt to an agent that waits on a dialog is 409 `blocked` (a new code in `wire`) naming the open
question: the owner answers the dialog (AG-14) or takes over. A finished or gone run is 409 `conflict`; an unreachable runtime is 502
`delivery_failed`, never resent on its own (HC-8). A stale `revision` is 409 `stale` (as OA-9).

### Dialogs

**AG-13.** An open question of the run (kind `dialog`, `tool` or `transcript`) shows above the prompt box: the text,
one button per option (the recommended one marked), and a free-text field when the question allows text or an option
is a free-text option (OA-21). Permission dialogs show their options as read from the screen (HC-11).

**AG-14.** A button or the free-text field calls the existing `POST /api/v1/tasks/{id}/answer` with `question_id` and
`revision`, so the event is the one `fanin answer` logs. No new answer route.

**AG-15.** A dialog whose options could not be read (`DialogUnreadable`) shows the text, the screen and only the
Take over control: fanin never guesses an option number.

**AG-16.** An answer typed in the terminal during a hold closes the question as `answered in the pane` (WA-3); the
dialog panel disappears on the next event.

### Controls

**AG-17. Stop (interrupt).** `POST /api/v1/runs/{id}/interrupt` sends the runtime's interrupt (`WorkerRuntime.
Interrupt`: Escape for claude) and takes the hold in the same transaction (AG-19): the owner stopped the turn, so
fanin must not nudge the idle agent that follows. Logs `owner_interrupted`.

**AG-18. Kill.** `POST /api/v1/runs/{id}/kill` (body `wire.ReasonRequest`) ends the run's terminal through
`WorkerRuntime.Stop`, ends the run `canceled` with `killed by the owner: <reason>` and moves the task to `paused`; the
owner resumes it (new run) or cancels it. Logs `owner_killed`. The web UI and TUI ask for confirmation; the CLI needs
`--yes`. A run whose terminal is already gone is still ended, without an error.

**AG-19. Take over.** `POST /api/v1/runs/{id}/takeover` (body `{"client": "web|tui|cli"}`) puts the run in the hold:
`runs.held_by` (a new column, store migration in step 6) is set and `owner_attached` is logged. While it holds:

- fanin sends no prompt, key, nudge or resume Enter to the run (sched skips the run in every send path);
- the `stall` and `worker_timeout` timers stand still: the remaining time is stored and the timer is disarmed;
- a stop without a result is not a stuck task; it waits for the release;
- `fanin_report`, `fanin_ask` and usage still work: a `done_pr` report starts the gate as usual and ends the hold
  when the run ends;
- runtime events still update `state` and `since`; the list shows `held`.

**AG-20. Release.** `POST /api/v1/runs/{id}/release` ends the hold: `owner_released` is logged, the timers re-arm
with their stored remaining time, and the scheduler reads the run's current runtime state once, as after a restart.
An idle run without a result then follows the normal stuck path. A run that is not held is 409 `conflict`.

**AG-21. A hold expires.** A hold with no owner input and no attached control client for `takeover_idle` (config,
default 60 min, at most 24 h) is released with the reason `expired`, and the owner gets one note. A forgotten hold
never keeps a slot forever.

**AG-22.** Every control is refused with 409 `conflict` on a finished run, and with the run's state in the message.
The UI shows the API's message in the notice bar and retries nothing on its own.

## Terminal stream

**AG-23.** `GET /api/v1/runs/{id}/terminal?mode=observe|control&format=frames|raw` is a fetch-readable SSE stream:

| Event | Data | When |
|---|---|---|
| `frame` | `wire.Screen` (lines, size, cursor) | on connect, after every screen change (coalesced to at most `api.FramesPerSecond` = 10), after `missed` |
| `raw` | base64 bytes of the terminal's output | `format=raw` only (the CLI attach) |
| `size` | `{cols, rows}` | the terminal was resized |
| `state` | the agent's `state` and `question_id` | the agent's state changed |
| `end` | `{reason}` | the run ended or the hold was taken by another client |

**AG-24.** `mode=observe` is the default and the web UI's only mode outside a hold. `mode=control` is accepted only on
a held run and only for the client that holds it; anything else is 409 `conflict`.

**AG-25.** `POST /api/v1/runs/{id}/terminal/input` `{"data": "<base64>"}` or `{"keys": ["enter", "esc", ...]}` sends
input in control mode (`WorkerRuntime.Attach` input). Key names are constants of a new type `runtime.Key`; an unknown name is
400. Input to a run that is not held by the caller is 409. Input is not logged byte by byte; the hold logs one
`owner_input` count per release.

**AG-26.** A stream ends when the run ends, the request context ends, or the hold moves to another client. A second
control client takes the hold only with `{"steal": true}`, which ends the first client's stream with `end` reason
`taken`.

## CLI

**AG-27.** `fanin attach <task|run>` takes the hold (client `cli`), opens the stream with `mode=control&format=raw`,
puts the local terminal in raw mode and passes keys through as `data`. `ctrl-]` detaches and releases; `--keep` keeps
the hold on detach; `--observe` attaches read-only without a hold. A task resolves to its unfinished run; a task
without one, or a herdr run, is an error naming the fix (`fanin attach` needs `worker_runtime: hc`). The local
terminal is restored on every exit path.

**AG-28.** One-shot commands mirror the routes: `fanin prompt <task|run> <text>` (or `-` for stdin),
`fanin interrupt`, `fanin kill --yes [--reason]`, `fanin takeover`, `fanin release`, `fanin screen [--lines n]
[--follow]`, and `fanin agents [--project p] [--host h]` for the list (AG-1 order).

## TUI

**AG-29.** `fanin tui` has the same three views, keyboard-first, every action on one key and listed in a footer line:

| View | Keys |
|---|---|
| Agents | `j`/`k` move, `enter` detail, `/` filter, `p` project filter, `h` host filter, `a` jump to the next agent waiting on the owner, `q` quit |
| Detail | `i` prompt box (enter sends, esc leaves), `1`–`9` answer the open dialog, `t` free-text answer, `s` stop, `K` kill (asks y/n), `o` take over, `r` release, `g` attach (the AG-27 attach inside the TUI, `ctrl-]` back), `esc` back |
| Dialog | shown inside the detail, options numbered as in the question, recommended one marked `*` |

The TUI reads the same snapshot, stream and routes as the web UI and logs the same events with client `tui`.
Colours come from `project_info` (UI-6); state is never shown by colour alone.

## Events

**AG-30.** New `model.EventType` constants: `owner_prompted`, `owner_interrupted`, `owner_killed`, `owner_attached`,
`owner_released` (detail: client, reason, input count). They go to the task's event log and the SSE stream like every
other event. They are not forge posts.

## API routes and the migration steps

| Route | Requirement | ADR-0003 step |
|---|---|---|
| `GET /api/v1/runs/{id}/screen` | AG-5, AG-7 | 5 (on step 4's `Screen`) |
| `POST /api/v1/runs/{id}/prompt` | AG-10 to AG-12 | 5 |
| `POST /api/v1/runs/{id}/keys` (named keys outside a hold, e.g. Enter after an owner's paste) | AG-25 key names | 5 |
| `POST /api/v1/runs/{id}/interrupt` | AG-17 | 5 (on step 4's `Interrupt`); the hold it takes needs step 6 |
| `POST /api/v1/runs/{id}/kill` | AG-18 | 5 |
| `POST /api/v1/runs/{id}/takeover`, `/release` | AG-19 to AG-21 | 6 |
| `GET /api/v1/runs/{id}/terminal`, `POST .../terminal/input` | AG-23 to AG-26 | 7 (on step 4's `Attach`) |
| `snapshot.agents`, web views `#agents`, `#agent/<run>` | AG-1 to AG-16 | 8 |
| `fanin attach` | AG-27 | 9 |
| `fanin prompt`, `interrupt`, `kill`, `takeover`, `release`, `screen`, `agents` | AG-28 | 5, 6 and 9, each with its route |
| `fanin tui` | AG-29 | after 9 |

Steps 5 and 6 work for herdr runs too (prompt, keys, interrupt, kill, hold); screen falls back to herdr's pane read.
Only the stream and attach need a terminal runtime.

## Tests

Each PR adds its AG IDs to `scenarios/AG-<area>.md` (a new area file) with tests: route tests with a fake `WorkerRuntime` and real SQLite (every
error code above, the token on screen and stream, the logged event per action), sched tests on the manual clock for
the hold (no nudge, timers stand still and re-arm with the remaining time, expiry, a report during a hold), a client
test that the web UI's and the CLI's prompt and answer requests log the same events, and the render check for
`#agents` and `#agent/<run>` from the fixture (UI-1). The CLI attach is tested with a fake stream and a pty only under
`-tags integration`.

## Out of scope

- Typing into owner sessions, or any terminal without the run's `fanin.run` label.
- A terminal emulator in the browser: the web UI shows `frame` text, without colours in the first version; full
  interaction is `fanin attach` or the TUI.
- Starting an agent by hand from the UI (tasks start agents), resizing a worker's terminal from the web UI, file
  upload into a terminal, and a recording or replay of a session.
- Headless runs (picker, review, plan, triage): they have no agent.
- hc's own UI and any route that exposes hc addresses.
- Multi-user access: one owner token, no roles.

## Open decisions for the owner

- Stop also takes the hold (AG-17), so fanin does not nudge right after; the alternative is a plain interrupt.
- A kill pauses the task (AG-18) rather than failing it.
- A hold expires after `takeover_idle` (AG-21, default 60 min).
