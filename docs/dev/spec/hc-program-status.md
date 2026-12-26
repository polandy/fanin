# hc program status: spike record and go/no-go

Spike for an `hc` (herdr-core) `WorkerRuntime` adapter (concept D2). No production code. It records what a real
Claude Code worker reports over OSC 7501 (the Program Status Protocol) and what `hc` makes of it.

## Setup

- `herdr-core` 0.1.22, linux-x86_64 static build from `releases.herdr.dev/core/0.1.22/`; sha256
  `3054ec3992ce80c5715d721caa9dcefa6056721d15dc113f4750afce763ba5df` matches the release manifest.
- Claude Code 2.1.310, model haiku, started as `hc run --bg --name <n> --cwd <dir> claude ...`.
- Isolated core: own `HC_SESSION`, short `XDG_RUNTIME_DIR` (`/tmp/hcs134`) and scratch `XDG_CONFIG_HOME`,
  `XDG_STATE_HOME`, `XDG_DATA_HOME`. `hc events --json` followed it. The core was stopped and the directory removed
  afterwards. No other hc session and no herdr worker was touched.
- The permission, question, shell and subagent runs used `--permission-mode default`; the user's default is auto mode,
  which never prompts.

## What hc stores

`hc get <t>` and the `status` event carry `{status, records, reported}`:

- `status` is the root record: `state` (`idle|working|done|blocked|error`), optional `kind`
  (`permission|question|auth`, blocked only), `msg`, `title`, `progress`, `app` (`claude-code`).
- `records` are child records keyed by `id`; `clear` removes a record and its children.
- `reported` is false until the first report. A program that never reported has `status: null`.
- `turn` goes up each time the root record leaves `working`, for any reason (a block counts), and a `turn` event
  follows. Events have no timestamps; `status_ms` on `hc get` is the last change of the state word.
- `hc send` to a blocked terminal is refused (`kind: blocked`, exit 9) unless `--force`.

## Observed table

`seq` is the event stream's number. Only state changes produce a `status` event; a repeat of the same record produces
none.

| Case | Status sequence (root unless noted) | `turn` | Notes |
|---|---|---|---|
| Start, before any dialog | none; `reported=false`, `status=null` | 0 | Claude reports nothing until its first prompt is ready |
| Folder-trust prompt | none; still `status=null`, `reported=false` | 0 | Only the screen shows it: "Is this a project you created or one you trust?", options `No, exit` / `Yes, I trust this folder` |
| Ready at the prompt | `idle` (`app=claude-code`), `title` event "Claude Code" | 0 | First report arrives after the trust answer |
| Tool call (Read) | `working` ... `done` | 0 -> 1 on `done` | No event per tool: the tool shows only as `title` events ("Reading a.txt") |
| Turn end | `done` | +1 | `done`, not `idle`, after a turn; `idle` only at startup |
| Permission prompt | `working` -> `blocked`, `kind=permission`, `msg="approve Bash: touch /tmp/.../perm.txt"` | +1 on `blocked` | Tool name and command in `msg`; the options (`Yes`, `Yes, and always allow ...`, `... switch to auto mode`, `No`) are screen-only |
| After approving | `working` -> `done`; `kind` and `msg` dropped | no change on `working`, +1 on `done` | `blocked` -> `working` is not a turn end |
| Question tool (AskUserQuestion) | `working` -> `blocked`, `kind=question`, `msg="answer: Which colour do you prefer? (Red · Green · Blue)"` | +1 on `blocked` | Question and option labels in `msg`, options joined by ` · `. The auto-added "Type something." and "Chat about this" rows are screen-only |
| Question tool, several questions | stays `blocked` from the first question to the submit | | Seen 2026-12-26. The status says nothing about the later pages; only the screen does (see below) |
| After answering | `working` -> `done` | +1 on `done` | |
| Background shell, turn ends | `working` -> `done`, no `msg`, no child record | +1 | "1 shell still running" shows only on the screen (turn summary and footer `· 1 shell`) |
| Background shell exits | `working` -> `done` with no user input | +1 | Claude wakes itself to read the result: a new unprompted turn |
| Subagent running | root `working`; child record `id=<agent id>`, `state=working`, `title="Read file and list directory"` | no change | The child record is replaced by an empty `records` when the subagent ends |
| Subagent needs permission | child record stays `working`; root `blocked`, `kind=permission`, `msg="approve Bash: ..."` | +1 | The blocked state is on the root, not on the child |
| Subagent finishes | records cleared, root `working` -> `done` | +1 on `done` | |

### Pages of the question tool

Read from the screen of Claude Code 2.1.354 on 2026-12-26 (default input, 140 columns):

| Page | Screen | Keys |
|---|---|---|
| One question | header `Ask · <header>`, the question, numbered options, last `Type something else` | a number answers and ends the dialog |
| One of several | tab bar `Ask  Colour ✔   Size   Submit`; `✔` marks an answered question | a number answers and opens the next page |
| Free text | the `Type something else` row | its number, the text, Enter; then the next page |
| Multi-select | options `[ ] Ham` / `[✔] Ham`, then an unnumbered `Next` or `Submit` row | a number only toggles; its tab gets `✔` at the first toggle |
| Final page | every tab `✔`, one `<header>: <answer>` line each, `1. Submit answers`, `2. Cancel` | `1` submits |

fanin follows these pages as SCENARIOS HC-26 and HC-27 say. A layout it does not know is never submitted: its options
are asked as a normal question, or its screen text is (AW-70).

## Findings

1. Claude Code reports OSC 7501 on its own; no hook or wrapper is needed. `hc` adds no agent-specific logic (its
   rule: status comes only from OSC 7501).
2. Blocked status carries kind and a message that names the thing to approve or answer. For a question the message
   holds the option labels; for a permission it does not.
3. Dialog options for permission and for the trust prompt are not in the status. Both stay screen reads
   (`hc read`), and options are pressed with `hc keys` (digits or `down`/`enter`).
4. The trust dialog gives no status at all. "Not reported" is the only program-side signal and cannot be told apart
   from a slow start; the screen has to say it (today's `ErrTrustDialog` path).
5. A running background shell is invisible in status. After the turn ends the root is `done` exactly as for a
   finished worker, and the shell's exit later starts an unprompted turn. The `bg-shell` stall reason and the
   background footer check (AW-4, AW-5, AW-11) stay screen reads.
6. A blocked turn counts as a turn end (`turn` +1). A consumer that counts turns must not read `turn` as "the worker
   finished"; it must read the root state.
7. A subagent's own progress is visible as a child record, and its blocks surface on the root. The child's title is
   the task description, not a tool name.

## Mapping to `RunEvent`

| `RunEvent` | From hc |
|---|---|
| `working` | root `working` (or `idle -> working`) |
| `idle` | root `done` (or `idle`) with no child record; `LastWords` and `Tail` from `hc read` |
| `dialog` | root `blocked`; `kind` picks the form: `question` -> options from `msg`; `permission` -> options from the screen; `Dialog` from `msg` |
| `stalled` (`quiet`) | root `working` and no `status` event or output for the stall window; program status makes this exact where the herdr adapter polls the pane |
| `stalled` (`bg-shell`) | root `done` and the screen footer shows a live shell; not derivable from status |
| `answered_in_pane` | `blocked` -> `working` without a `Press` from fanin |
| `gone` | terminal `state: finished` in `hc get` (not observed in this spike) |
| `unreachable` | `hc` exit code or an unreadable answer; fail closed |

## Go / no-go

**Go** for an `hc` `WorkerRuntime` adapter, with these limits:

- Observe can be event-driven (`hc events --terminal <t> --json`) instead of polling, and `working`, `idle`,
  `dialog` and `answered_in_pane` come straight from the root record, with no screen scraping for the state.
- Dialog text and, for questions, options come from `msg`. Permission options and the trust prompt still need a
  screen read; the adapter keeps the screen parser for those and for `LastWords`, `Tail` and the background footer.
- The adapter cannot drop its screen reads for the bg-shell stall and the trust dialog. Program status removes the
  state guessing, not the screen parsing.
- Start must not wait on the first status report as the proof the worker works: a trust dialog gives none. Treat
  "no report within the ready window" as `ErrTrustDialog` only after the screen confirms it, otherwise as
  `ErrStartFailed`.
- `hc send` already refuses a blocked terminal; the adapter's `Prompt` should surface that refusal as
  `ErrPromptRefused` and never pass `--force`.

The adapter spec is [`runtime-hc.md`](runtime-hc.md). It covers the follow-ups: the `hc` command table (`run`,
`send`, `keys`, `read`, `events`, `kill`), how `RunHandle` names a
terminal, and the options a permission dialog needs when Claude's wording changes.
