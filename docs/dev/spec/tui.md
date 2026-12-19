# TUI

Status: specified, not built. `fanin tui` is a terminal client for the owner, phone first, with the same data and
words as the [web UI](ui.md). It reads the [API](api.md) through `internal/api/client` and needs no new endpoint.
Scenarios: TU-1 to TU-28 ([`scenarios/TU-tui.md`](../scenarios/TU-tui.md)). Owner-approved concept revision 2.2,
2026-12-03.

## Principles

- **Areas, not columns.** Every view is a scrolling list in at most two areas stacked vertically, each with a
  titled frame. No side-by-side columns, no side panels, no overlay over content. Details open in place: one line
  per item, the focused item expands, everything else stays one line.
- **One main action per view.** Inbox: answer (`1`-`9`). Board, Pipeline, Hosts: open (Enter). Task: the one
  action of its state (`g` go, `r` resume) on its own key. Everything else sits in a numbered action sheet (`m`).
- **Sheets, not dialogs.** Actions, confirm, owner token and view choice are sheets: they replace the list, have
  numbered entries and `b` for back, and work the same at 44 and 120 columns.
- **Phone first.** Reference size 44x30 (a phone terminal in portrait at the default font). Every action is a
  lowercase letter, a digit or Enter; nothing needs Shift, Ctrl, Alt, Esc, F-keys or chords. Esc and the arrow keys
  are silent aliases for `b` and `j` `k`.
- **Same data, same words as the web UI.** Snapshot and stream from `internal/api/client`. The stage mapping
  (`stageOf`), the needs-you order, the pill texts (`your go`, `asks you`, `merge in flight`) and the state icons
  are ported to `internal/tui/stage.go` and bound to the web cases by table tests. UI text is English.
- **Same security model.** Reads need no token; commands need the owner token or the trusted proxy. The token lives
  in memory only, is never logged and is forgotten on 401. Every error is shown with its API code and message;
  commands are never retried silently. Commands with consequences go through the confirm sheet.
- **Readable without colour.** Every state has an icon and a word; colour only adds to them.
- **Nothing disappears.** The message line stays until the next message or `b`; the error log only grows; a
  sticky second line shows offline and 401 until the state is gone.

## Layout

Each screen is, top to bottom: the header (line 1: view, counters, connection), one or two areas, the message line
(second to last) and the key line (last). Only the Inbox (Question, Queue) and the Task view (Task, Log) have two
areas; every other view and every sheet has one. Wider terminals get longer lines, more visible items and more
air, never more columns; from 100 columns the content stays at about 100 characters. Below 44 columns the TUI
shows `terminal too narrow (min 44)` with a key hint.

Golden sizes: 44x30 (phone), 80x24 and 120x40.

### Palette

Six meanings, the same in every view and at every width. Colour always adds to icon and word, never replaces
them.

| Meaning | Where | Icon / word | ANSI 16 | Dark | Light |
|---|---|---|---|---|---|
| Attention (needs owner) | open question, `your go`, ready for go, reconnecting, ⚠ lines | `?` `asks you` `need you` | yellow (3) | `#f5c542` | `#9a5b00` |
| Running | run, gate or merge running, used slots | `▶` `◆` `»` `█` | blue (4) | `#6fa8ff` | `#1f4fb8` |
| Waiting (waiting, blocked) | queued, paused, hold, idle, free slots, header and key line | `◌` `‖` `⊘` `░` | bright black (8) | `#8a8f98` | `#6b7076` |
| Done (ok) | merged, done, answered, live, reachable, confirmations in the message line | `✓` `● live` | green (2) | `#5fd38a` | `#1b7a3e` |
| Error | failed, offline, stale, 401/409/5xx, `FAIL` in the log, error log | `✕` `FAIL` | red (1) | `#ff6b6b` | `#b3261e` |
| Accent (focus, keys) | focus line (tinted background plus `▶`), option digits and sheet keys | `▶` at line start, `1-9`, `y`, `b` | cyan (6), focus: reverse | `#39d0e0` | `#0c7d8c` |

- **Rules.** A line has at most one state colour, on its icon and first word; the rest is foreground. Titles and
  free text are never coloured. Header and key line are Waiting grey; only the live indicator carries its state
  colour. Red and yellow appear only when something concerns the owner or is an error.
- **No project colours.** `project_info.color` is not used; projects are told apart by name.
- **Profiles.** Lip Gloss picks dark or light by the terminal background (`AdaptiveColor`); `CompleteColor` names
  the 16-colour, 256-colour and TrueColor value of each meaning. `NO_COLOR`, `TERM=dumb` or no TTY: ASCII colour
  profile, focus as `▶` without background (the golden profile). 16 colours: the ANSI column, focus as reverse.
  256 colours and TrueColor: the hex values. Each variant reaches at least 4.5:1 contrast on its background
  (`#0a0a0c` dark, `#fbfbf8` light).
- **Test (TU-24).** Goldens are colour-free. One test renders a screen (from PR 3 the Inbox) in the ANSI
  profile and checks that exactly the six colour codes occur and that every coloured span contains an icon or a
  palette word.

State icons: `◌` queued, `▶` running, `◆` gating, `?` asks you, `✓` ready or done, `‖` paused, `⊘` blocked or hold,
`✕` failed, `»` merging; always with the word.

### Areas and frames

- **From 80 columns: a titled frame.** `┌─ Title ─…─┐`, side lines, `└─…─┘`. Content stays at 78 or 118
  characters. Two frames stand directly on top of each other, with no blank line.
- **At 44 columns: the title line only.** `─ Title ────` above the area, no side lines, no closing line; it replaces
  the blank line under the header and costs nothing. A second area's title line separates the two; a plain line
  stands before the message line.
- **Titles carry content.** Counters, project, slots, run, state: `Question · fanin-341`, `Queue · 7 more`,
  `2/3 slots · host w1`, `Log · run 2 · following`. The header keeps view, counters and connection.
- **Focus.** The area with keyboard focus has a heavy line (`┏━ Title ━┓`, at 44 columns `━ Title ━━`) and its
  title in Accent; the other a light line with a plain title. Lines are dimmed. Heavy versus light keeps focus
  visible without colour. `j` on the last line of the upper area moves into the lower one, `k` on its first line
  moves back; there is no separate key.
- **ASCII fallback** (no UTF-8 locale, `TERM=dumb` or `--ascii`): `+ - |` for light and `+ = |` for heavy lines,
  `>` for `▶`, the icons `o * # ? + = - x ^` for `◌ ▶ ◆ ? ✓ ‖ ⊘ ✕ »`, `> v` for `▸ ▾`, `@ ~ x` for the connection dot
  (live, reconnecting, offline), `#` and `.` for bars, `..` for the ellipsis, `.` for the separator dot.
  `NO_COLOR` alone keeps the characters and drops only the colour.
- **Implementation.** `internal/tui/frame.go`: `Frame{Title, Focused, Width, Boxed, Glyphs}` with
  `Render(body []string) []string`, a pure function. Lip Gloss' `Border` is not used (no title in the line, no
  44-column form). Table test 44/80/120 x focused/unfocused x Unicode/ASCII (TU-25).

ASCII fallback at 44x30:

```text
 Inbox . 3 need you            @ live 12:04
= Question . fanin-341 =====================
> fanin-341 . fanin . asks you . 12 min
  Store migration: wire.Task gets
  allowed_paths
...
- Queue . 7 more ---------------------------
  ? herdr-88   4 min  Pane split API
  + fanin-339  2 min  your go . PR #74
  x fanin-337  8 min  run 3 failed
  o herdr-91  40 min  waits on 87 x
  2 more . holds, paused                  >

--------------------------------------------
 + answered 340 . 2) Rename.. . 12:03
 1-9 answer  j k  m more  v views  ? help
```

## Header and connection

```text
 Inbox · 3 need you            ● live 12:04
 Inbox · 3 need you      ◌ reconnecting 4 s
 Inbox · 3 need you         ✕ offline 12:04
 ✕ offline · last data 12:03 · r retry
 ✕ token rejected (401) · next command asks
```

At 44 columns: three header states; the two sticky lines (offline, 401) appear as line 2 and go only with their
state. At 80 columns the header adds the attempt, the backoff and the time of the last data:

```text
 fanin · Inbox · 3 need you                                     ● live 12:04:31
 fanin · Inbox · 3 need you  ◌ reconnecting · try 3 in 4 s · last data 12:03:58
 fanin · Inbox · 3 need you       ✕ offline since 12:04:10 · last data 12:03:58
 ✕ offline: GET /api/v1/events: connection refused · retry in 30 s · r retry now
```

A proxy user from `GET /api/v1/whoami` is named in the header. When the last data is older than 30 s the header
shows `✕ offline · last 11:31` instead of `● live` and the confirm sheet warns `data is 3 min old`.

## Views

### Inbox

The start view (`--view` overrides it). One list in the order of the web UI's review mode: open questions (oldest
first), ready for go, failed runs, dead waits, holds, paused projects. Only the focused item is expanded; the last
two groups (holds, paused) are folded until Enter opens them, or open by default when there is room. Main action:
`1`-`9` answers, `t` writes a free-text answer; on a task instead of a question its state's one action is on the
card (`g` go), everything else under `m`.

```text
 Inbox · 3 need you            ● live 12:04
━ Question · fanin-341 ━━━━━━━━━━━━━━━━━━━━━
▶ fanin-341 · fanin · asks you · 12 min
  Store migration: wire.Task gets
  allowed_paths

  The migration adds a column. Keep
  the old column for one release or
  drop it now?

  1  Keep it one release  *
     safer rollback; a follow-up
     task drops it
  2  Drop it now
     smaller diff; breaks a downgrade
  t  write an answer
─ Queue · 7 more ───────────────────────────
  ? herdr-88   4 min  Pane split API
  ? nixos-12   1 min  Rebuild after ke…
  ✓ fanin-339  2 min  your go · PR #74
  ✕ fanin-337  8 min  run 3 failed
  ◌ herdr-91  40 min  waits on 87 ✕
  2 more · holds, paused                  ▸

────────────────────────────────────────────
 ✓ answered 340 · 2) Rename… · 12:03
 1-9 answer  j k  m more  v views  ? help
```

After a digit the options give way to a `sending` line and the card takes no digit until the ack:

```text
━ Question · fanin-341 ━━━━━━━━━━━━━━━━━━━━━
▶ fanin-341 · fanin · asks you · 12 min
  Store migration: wire.Task gets
  allowed_paths

  ▮ sending 1) Keep it one release …
─ Queue · 7 more ───────────────────────────
...
 ▮ sending answer for fanin-341 …
 j k  v views  ? help
```

After the ack the focus moves to the next question; the answered card stays as one line
`✓ fanin-341  answered ✓ 1) Keep it…` until the next snapshot drops it, and the message line reads
`✓ answered 341 · 1) Keep it… · seq 48214`.

At 80 columns the same list in frames, options with their description on one line:

```text
 fanin · Inbox · 3 need you                                     ● live 12:04:31
┏━ Question · fanin-341 · run 2 · revision 3 ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┓
┃▶ fanin-341 · fanin · asks you · 12 min · run 2 · revision 3                  ┃
┃  Store migration: wire.Task gets allowed_paths                               ┃
┃                                                                              ┃
┃  The migration adds a column. Keep the old one for a release or drop it now? ┃
┃                                                                              ┃
┃  1  Keep it one release  *   safer rollback; a follow-up task drops it       ┃
┃  2  Drop it now              smaller diff; breaks a downgrade                ┃
┃  t  write an answer                                                          ┃
┗━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┛
┌─ Queue · 7 more ─────────────────────────────────────────────────────────────┐
│  ? herdr-88     4 min   Pane split API                                       │
│  ? nixos-12     1 min   Rebuild after kernel bump                            │
│  ✓ fanin-339    2 min   Redact hosts in forge posts · your go · #74 green    │
│  ✕ fanin-337    8 min   doctor model checks · run 3 failed · exit 1          │
│  ◌ herdr-91    40 min   Follow-up: pane focus · waits on herdr-87 (failed)   │
│  2 more · holds, paused                                                    ▸ │
└──────────────────────────────────────────────────────────────────────────────┘
 ✓ answered fanin-340 · 2) Rename the flag · seq 48211 · 12:03:58
 1-9 answer   t text   j k move   Enter open   m more   v views   ? help   q
```

### Board

One list grouped by stage: Needs you, Queued, Running, Gating, Ready for go, Done today. Enter folds a group open
or shut; at start only Needs you is open, wider terminals open as many groups as fit without scrolling (Needs you
first). Enter on a task opens it. `f` cycles a project filter; with a filter the project line (slots, host, lock,
hold, pause) stands below the list. From 80 columns a project column is added.

```text
 Board · all projects          ● live 12:04
━ Tasks by stage · 23 ━━━━━━━━━━━━━━━━━━━━━━
▶ ? Needs you                          6  ▾
    ? fanin-341  12m  Store migration…
    ? herdr-88    4m  Pane split API
    ? nixos-12    1m  Rebuild after ke…
    ✕ fanin-337   8m  run 3 failed
    ◌ herdr-91   40m  waits on 87 ✕
    ⊘ herdr-90    1h  hold ci · blocks 2
  ◌ Queued                             4  ▸
  ▶ Running                            3  ▸
  ◆ Gating                             2  ▸
  ✓ Ready for go                       1  ▸
  ✓ Done today                         7  ▸

────────────────────────────────────────────
 ✓ answered 341 · 1) Keep it… · seq 48214
 Enter open  j k  f project  v views  ? help
```

With the filter `f` on one project:

```text
 Board · fanin                 ● live 12:04
━ fanin · by stage · 11 ━━━━━━━━━━━━━━━━━━━━
  ? Needs you                          3  ▸
  ◌ Queued                             2  ▸
▶ ▶ Running                            1  ▾
    ▶ fanin-344  38m  run 2 · claude · w1
  ◆ Gating                                0
  ✓ Ready for go                       1  ▾
    ✓ fanin-339   2m  your go · PR #74
  ✓ Done today                         4  ▸

  fanin · 2/3 slots · host w1 · managed
  lock fanind · no hold · not paused
```

### Pipeline

The same list engine as the Board, grouped per project: one project per screen with the stages Queued, Needs you,
Running, Gating, Merging, Done as groups; `f` moves to the next project. The area title is the project line;
dependencies (`after`) stand in the row text. At 44 columns empty stages are hidden and the title shows only slots
and host (a stale host with `✕ stale`); from 80 columns all stages show and the title adds lock, hold and pause.
`m` on a group line opens the project's action sheet (pause, resume, CI hold, lift).

```text
 Pipeline · fanin 1/3          ● live 12:04
━ 2/3 slots · host w1 ━━━━━━━━━━━━━━━━━━━━━━
  ◌ Queued                             2  ▾
    ◌ fanin-350  after 341
    ◌ fanin-351  after 350
▶ ? Needs you                          3  ▾
    ? fanin-341  asks you · 12m
    ✕ fanin-337  run 3 failed · 8m
    ✓ fanin-339  your go · PR #74
  ▶ Running                            1  ▾
    ▶ fanin-344  run 2 · claude · 38m
  ✓ Done                               4  ▸
```

```text
 fanin · Pipeline · fanin (1 of 3)                              ● live 12:04:31
┏━ 2/3 slots · host w1 · managed · lock fanind (fresh) · no hold · not paused ━┓
┃  ◌ Queued                                                               2  ▾ ┃
┃    ◌ fanin-350   4 min   Allowed paths in the worker hook · after fanin-341  ┃
┃    ◌ fanin-351   4 min   Allowed paths in doctor · after fanin-350           ┃
┃▶ ? Needs you                                                            3  ▾ ┃
┃    ? fanin-341  12 min   Store migration: wire.Task allowed_paths · asks you ┃
┃    ✕ fanin-337   8 min   doctor model checks · run 3 failed · exit 1         ┃
┃    ✓ fanin-339   2 min   Redact hosts in forge posts · your go · #74 green   ┃
┃  ▶ Running                                                              1  ▾ ┃
┃    ▶ fanin-344  38 min   Store migration: allowed_paths · run 2 · w1         ┃
┃  ◆ Gating                                                                  0 ┃
┃  » Merging                                                                 0 ┃
┃  ✓ Done                                                                 4  ▸ ┃
┗━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┛
 ✓ answered fanin-341 · 1) Keep it one release · seq 48214 · 12:04:33
 Enter open   j k move   f next project   m project actions   v views   ?   q
```

### Hosts

One card per host: reachability with time, a capacity bar (used/capacity), projects. Workers are folded and open
with Enter; Enter on a worker opens its task. A stale host stays listed with a warning and its last known state
(TU-20).

```text
 Hosts · 2 · 5/7 used          ● live 12:04
━ 2 hosts · 5/7 slots used ━━━━━━━━━━━━━━━━━
▶ w1  ● reachable 12:04          ████░░ 4/6
    fanin, herdr · 3 managed · 1 owner  ▾
    ▶ claude-1  fanin-344  working
    ? claude-2  fanin-341  waiting 12m
    ▶ codex-1   herdr-89   working
    · main      owner      idle

  w2  ✕ stale since 11:31        █░░░░░ 1/1
    ⚠ probe failed (exit 255)
    nixos · 1 managed · last known        ▸
```

`waiting 12m` is `waiting_owner`.

### Task detail with log

On top: what holds now (state, run, duration, PR) and the one main action of the state (`g` go when gating, `1`-`9`
on an open question, `r` resume when failed, otherwise none); more actions behind `m`. Below, foldable sections:
Prompt, Runs, Question, Events, Log. The log follows the end (`following`) until the owner scrolls up with `k`;
the title then shows `paused · 12 new lines` and Enter follows again (TU-23). Long lines wrap, never cut.

Folded, 44x30:

```text
 fanin-344                     ● live 12:04
━ Task ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
 Store migration: wire.Task gets
 allowed_paths

 ▶ running · run 2 · 38 min · ctx 41%
 PR #95 · feat/allowed-paths · rev 3
 m  more actions (cancel, priority…)

   Prompt                                 ▸
   Runs                                2  ▸
   Question · answered 11:55           1  ▸
▶  Events · live                       3  ▾
     12:03  progress  tests green, docs
     11:55  answer    1) Keep it one…
     11:26  run       run 2 started · w1
   Log · run 2 · following                ▸

────────────────────────────────────────────
 ✓ answered 341 · 1) Keep it… · seq 48214
 Enter open  j k  m actions  b back  ? help
```

Log open, 44x30: the Task area shrinks to two lines, the focused Log area fills the rest:

```text
 fanin-344                     ● live 12:04
─ Task ─────────────────────────────────────
 ▶ running · run 2 · 38 min · ctx 41%
 Enter  sections · m actions
━ Log · run 2 · following ━━━━━━━━━━━━━━━━━━
 ok   internal/store   1.84s
 $ go test ./internal/hook/...
 --- FAIL: TestAllowedPathsDeny (0.01s)
     hook_test.go:88: want deny,
       got allow
 FAIL
 ...
 ▌

────────────────────────────────────────────
 ✓ answered 341 · 1) Keep it… · seq 48214
 k scroll · pauses  Enter follow  b back
```

Log open, 80x24: two frames, the focus in the log:

```text
 fanin · fanin-344 · Store migration: wire.Task allowed_paths   ● live 12:04:31
┌─ Task ───────────────────────────────────────────────────────────────────────┐
│ ▶ running · run 2 · claude on w1 · 38 min · ctx 41% · PR #95                 │
│ m  more actions (cancel, priority up/down)                                   │
│                                                                              │
│   Prompt                                                                   ▸ │
│   Runs                                                                  2  ▸ │
│   Question · answered 11:55 · 1) Keep it one release                    1  ▸ │
│   Events · live                                                         3  ▸ │
└──────────────────────────────────────────────────────────────────────────────┘
┏━ Log · run 2 · following ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┓
┃ $ go test ./internal/hook/...                                                ┃
┃ --- FAIL: TestAllowedPathsDeny (0.01s)                                       ┃
┃     hook_test.go:88: want deny, got allow                                    ┃
┃ ▌                                                                            ┃
┗━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┛
 ✓ answered fanin-341 · 1) Keep it one release · seq 48214 · 12:04:33
 Enter open/collapse   j k move · scroll   m actions   b back   ? help   q quit
```

### Help and Errors

Help is its own view, no overlay, short enough for a phone; at 80 and 120 columns it is the same single list with
more air. Errors is an append-only log of the session that never clears itself; its count of unread entries stands
in the views sheet and the header until the view is opened.

```text
 Help                          ● live 12:04
─ Keys ─────────────────────────────────────
 j k      move
 Enter    open · expand · collapse
 b        back · close
 n        next that needs you

 v        views, then 1-6
 m        actions for the item
 1-9  t   answer: option · text
 g  y     go · confirm in a sheet
 f        project filter
 r        retry when offline
 q        quit

 One lowercase key, a digit or Enter.
 Nothing needs Shift, Ctrl, Alt or F-keys.
```

```text
 Errors · 1 new                ● live 12:04
━ 3 entries · 1 new ━━━━━━━━━━━━━━━━━━━━━━━━
▶ 12:03:58  POST /tasks/fanin-337/cancel
   409 conflict · task is done; nothing
   to cancel
   → not sent again; press m to retry

  11:31:02  GET /events
   stream closed · reconnect 1 s… 30 s
   → offline 11:31–11:33 · data may be
   stale; commands are not retried

  11:30:40  POST /tasks/fanin-341/answer
   401 unauthorized · token forgotten
   → press any command to enter a token

────────────────────────────────────────────
 m retry  Enter details  j k  b back
```

Each entry: time, call, status and server message, consequence.

## Sheets

A sheet replaces the list under the header until it is closed; header and key line stay. At 44 columns it has its
title line, from 80 columns its frame. At most nine numbered entries plus `b`; at most one sheet is open. A key
that is no entry does nothing and the message line says `not in this sheet · b closes`.

- **Actions (`m`).** Every command of the focused item's state, numbered, with one line of consequence. Task:
  resume, cancel, priority up and down, open. Project (on a group line): pause, resume, hold ci, lift. Hold: lift.
  Error entry: retry the command.
- **Confirm.** Shows what is sent and why it is allowed now; sends only on `y`. No countdown: it stays until the
  owner decides. If an event changes the target's state (task no longer gating, question already answered) the
  sheet shows `no longer applicable` instead of the action (TU-14). The same form serves go, lift hold, cancel
  (with an optional reason: `r` opens the field, Enter closes it), resume, release and pause.
- **Views (`v`).** The only way to change the view: `1` Inbox, `2` Board, `3` Pipeline, `4` Hosts, `5` Errors,
  `6` Help.
- **Owner token.** Opens on the first command without a token; input hidden.

```text
 Inbox · fanin-337             ● live 12:04
━ Actions · fanin-337 ━━━━━━━━━━━━━━━━━━━━━━
 fanin-337 · fanin · failed · 8 min
 doctor model checks
 run 3 failed · exit 1 · host w1

  1  Resume          starts run 4
  2  Cancel          keeps branch and PR
  3  Priority up     queue order +1
  4  Priority down   queue order -1
  5  Open task       runs, events, log
  b  Back

────────────────────────────────────────────
 ✓ answered 341 · 1) Keep it… · seq 48214
 1-5 choose  b back  ? help
```

```text
 Inbox · fanin-339             ● live 12:04
━ Confirm · go fanin-339 ━━━━━━━━━━━━━━━━━━━
 Redact hosts in forge posts
 fanin · gating · PR #74

 gate green · head 3f9c1a2
 reviewer ready · 12:02

 The merge starts on the next tick.
 A red CI afterwards sets a hold.

  y  yes, go
  b  back

 Nothing is sent until you press y.

────────────────────────────────────────────

 y confirm  b back
```

```text
 Views                         ● live 12:04
━ Views ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
  1  Inbox        3 need you
  2  Board        by stage
  3  Pipeline     by project
  4  Hosts        2 · 1 stale
  5  Errors       1 new
  6  Help
  b  Back

 Current: Inbox
```

From 80 columns the confirm sheet also names the call (`Sends POST /api/v1/tasks/fanin-337/cancel`) and shows the
reason field as a framed input line. Width only adds air; the shape stays the phone's.

## Keys

Every action is exactly one lowercase letter, a digit or Enter, and the same key does the same thing in every view
(TU-21).

| Key | Effect | Where |
|---|---|---|
| `j` `k` | focus one line down / up; scroll in the open log (`k` stops following) | everywhere |
| Enter | open the focused item: fold a group or section, open a task, follow the log again | everywhere |
| `b` | back: close a sheet, leave the task detail, acknowledge the message line | everywhere |
| `n` | jump to the next item that needs the owner (inbox order), across views | everywhere |
| `v` | views sheet | everywhere |
| `m` | action sheet for the focused item | lists, task, errors |
| `1`-`9` | pick a question option; pick a sheet entry | open question, sheet |
| `t` | free-text answer: an input line under the question, Enter sends, `b` discards | open question |
| `g` | go for the focused task with a green gate; opens the confirm sheet | task in gating |
| `y` | send, in the confirm sheet only | sheet |
| `r` | reconnect now when offline; edit the reason in the confirm sheet; resume on a failed task card | status, sheet, task |
| `f` | cycle the project filter (Board, Inbox); next project (Pipeline) | lists |
| `?` | help view | everywhere |
| `q` | quit at once, no question | everywhere |

Esc and the arrow keys are silent aliases for `b` and `j` `k`: never shown, never required. The mouse wheel
scrolls lists (phone terminals send swipes as wheel events); there are no click actions.

The agents view of [agent-ui](agent-ui.md) (AG-29) becomes entry 7 of the views sheet later. AG-29 predates this
spec: its Shift and Esc keys and its project colours conflict with the key and palette rules here and are
reconciled when that view is built.

### Answering a question

1. A digit sends `POST /api/v1/tasks/{id}/answer` at once with `answer`, `question_id` and `revision` from the
   snapshot (TU-10). The card shows `sending 1) …` and takes no keys. No second confirmation: answering is the
   inbox's normal case and the revision guards it.
2. On `wire.Ack` the message line says `✓ answered 341 · 1) Keep it… · seq 48214`; the card stays until the
   snapshot removes it, then the next question moves up.
3. 409 `stale` (closed, or a newer revision): the card stays, reloads at once and shows
   `⚠ question changed · read again`; nothing is repeated (TU-11).
4. 401: the token is forgotten and the owner token sheet opens on the next command (TU-17).
5. 5xx or network: an error log entry, the card stays, the message line says
   `✕ not sent · 502 delivery_failed · m to retry` (TU-12).

### Errors stay visible

- **Message line** (second to last line): the last confirmation or error with time and seq, until the next message
  or `b`. No timer clears it.
- **Error log** (view Errors): every failed call, stream drop, 401 and 409 with time, call, status, server message
  and consequence (TU-15). Append-only, in the session only; `1 new` in the views sheet and header until opened.
- **Sticky second header line** while offline or after a 401.
- **Offline** does not grey out the action sheets; it says `cannot send while offline · r to reconnect`. No command
  is ever retried automatically; only reads (snapshot, stream) reconnect by themselves.

## Feed

One snapshot, one stream, everything through `internal/api/client`; no new endpoint.

```text
  fanind                            fanin tui (internal/tui)
  ──────                            ────────────────────────
  GET /snapshot ─────────────────▶  feed: SnapshotMsg{snap}  ─▶ model.apply
  GET /events?after=last_seq ────▶  feed: EventMsg{ev}       ─▶ dirty = true
     (SSE, keepalive 25 s)                                       └ one clock.After(200 ms)
                                                                   └ GET /snapshot
  GET /tasks/{id} ───────────────▶  feed: TaskMsg{detail}    ─▶ task view, tail diffed
     (on open; on every EventMsg with the open task_id, same 200 ms wave)
  GET /whoami (once) ────────────▶  LinkMsg{proxy_user}
  POST /tasks/{id}/… ────────────▶  ResultMsg{cmd, ack|err}  ─▶ message line, error log
  stream error / EOF ────────────▶  LinkMsg{reconnecting, attempt n}
     backoff 1 2 4 8 16 30 s (clock.After); offline after the 3rd failure or 30 s
     r sends ReconnectMsg → attempt now
```

- **One feed goroutine** (`safego.Go`): snapshot, then `Events(ctx, after=last_seq, ready, fn)` in a loop; `fn`
  sends each event to the Bubble Tea program. When the stream ends the loop backs off through the injected
  `clock.Clock` and tries again; the cursor stays the last seen seq, so nothing is lost (TU-6).
- **Coalescing** as in the web UI: an event sets `dirty` and starts at most one 200 ms timer; the timer fetches one
  snapshot for the whole wave. 50 events per second give five snapshots, never fifty (TU-5). Events themselves are
  rendered directly only in the live lines (the task's Events section, the message line).
- **Offline** after the third failed attempt or 30 s without data: offline header and sticky line (TU-7).
- **Task detail**: `GET /api/v1/tasks/{id}` on open, then a reload only when an event with that `task_id` arrives,
  in the same wave (TU-22). The tail (16 KiB per run) is diffed against the last one by common prefix, so only new
  lines are appended and the scroll position holds while paused (TU-23). Closed tasks work because the endpoint
  answers them (UI-10).
- **Watchdog**: the client does not surface keepalives, so `internal/tui` wraps the stream request's body in a
  watchdog `RoundTripper`: 75 s without a byte (three missed keepalives) aborts the request and the loop reconnects
  (TU-8). The watchdog needs no client change.

| Endpoint | When | Client method |
|---|---|---|
| `GET /api/v1/snapshot` | start; after every event wave (200 ms) | `Snapshot` |
| `GET /api/v1/events?after=` | always; reconnect with the cursor | `Events` |
| `GET /api/v1/tasks/{id}` | task open; event with its `task_id` | `Task` |
| `GET /api/v1/whoami` | once at start | new in the client, with TUI PR 5 |
| `POST …/answer`, `/go`, `/cancel`, `/resume`, `/release`, `/priority` | inbox, action and confirm sheets | `Answer`, `Go`, `Cancel`, `ResumeTask`, `ReleaseTask`, `SetPriority` |
| `POST /holds/{id}/lift`, `/projects/{p}/pause`, `/resume`, `/holds/ci` | project and hold action sheets | `LiftHold`, `Pause`, `Resume`, `AddCIHold` |

An uncapped following log (more than 16 KiB without reloading the whole detail) would need a run tail endpoint or
the run screen route of agent-ui; that is a later convenience, not a blocker.

## Owner token

Reading needs no token. `GET /api/v1/whoami` once at start: an empty `proxy_user` means no proxy, a name goes in
the header; a failed or unreadable answer is an error in the error log, never read as "no proxy". The first command
without a token opens the owner token sheet (hidden input, kept in memory only); `--token-file` is the
alternative. The token is never rendered and never logged (TU-16). A 401 forgets it and says
so; the next command asks again (TU-17).

## Start animation

Variant A "Fan-in": dots run in from both edges to the middle, become `fanin tui`, the word rises into the header,
the connection dot lands on the right, the first area's title line draws through and the list appears. It needs no
data before its last frame.

- **Parallel to the data.** Snapshot and events start at once. The animation runs on the empty terminal until both
  its last frame and the first snapshot are there. A snapshot that comes early is held and shown with the last
  frame (TU-28); one that comes late leaves the last frame standing with `◌ loading` in the header. A snapshot
  error ends the animation at once and shows the offline header with the error.
- **Timing.** 1.2 s in 12 steps of 100 ms (13 frames, t = 0 to 1.2 s); hard limit 1.5 s from start, measured on
  the injected clock, not by counting ticks.
- **Skip.** Any key jumps to the end state and is consumed, never passed to the view: no accidental `1` on a
  question (TU-27).
- **Off** with `--no-anim`, `FANIN_NO_ANIM=1`, `NO_COLOR`, `TERM=dumb`, fewer than 10 lines, or permanently with
  `anim: off` in the TUI's user config file `tui.yaml` (under the user config directory). Without a TTY the TUI
  does not start at all (TU-2). Terminals have no standard reduced-motion signal; the config key and the
  environment variable replace it and `fanin tui --help` names both. Without animation the first rendered frame is
  the start view, or its header with `◌ loading`.
- **Glyphs.** Only palette and frame characters. The animation ends exactly in the start view's header and title
  line, so nothing jumps. At 80 and 120 columns the same choreography with the same times runs on the wider middle;
  the word `fanin` stays as the header prefix (`fanin · Inbox`).

Frames at 44 columns, every second of the 13:

```text
t = 0.0 s
 ·                                        ·
    ·                                  ·
 ·                                        ·

t = 0.2 s
        · ·                      · ·
            · ·              · ·
        · ·                      · ·

t = 0.4 s
               · · ·    · · ·
                   · ·· ·
               · · ·    · · ·

t = 0.6 s
                   · · · · ·

t = 0.8 s
                   fanin tui

t = 1.0 s (the state that stays without a snapshot)
 fanin tui                     ◌ connecting
━━━━━━━━━━━━━━━━━━━━━━

t = 1.2 s
 Inbox · 3 need you            ● live 12:04
━ Question · fanin-341 ━━━━━━━━━━━━━━━━━━━━━
▶ fanin-341 · fanin · asks you · 12 min
  Store migration: wire.Task gets
  allowed_paths
```

Tests:

- **Pure function** (TU-26): `anim.Frame(v Variant, elapsed time.Duration, w, h int, final []string) []string`
  computes the frame from elapsed time, not from a counter. Table test over 0, 100, …, 1200 ms at 44 and 80 columns
  against goldens `testdata/anim/A-044-0600.golden` etc.; `-update` rewrites them.
- **Ticks from the clock.** The model gets `tickCmd` from `Clock.After(100 ms)`; the test advances the manual clock
  and sends the `tickMsg` itself. No `time.Sleep`, no wall-clock `tea.Tick`.
- **Skip and hold.** `KeyMsg` during the animation: the next `View()` is the start view and the key had no effect
  there (TU-27). `SnapshotMsg` during the animation: held, the frame stays the animation's, the end state shows
  the data (TU-28). Clock at 1.5 s without another tick: the animation is over.
- **Switches.** `--no-anim`, `FANIN_NO_ANIM`, `NO_COLOR`, `TERM=dumb`, height 9: the first `View()` is the start
  view; one table case per switch.

## Library and tests

Bubble Tea v1.3.11, Lip Gloss v1.1.1, bubbles v1.0.1 (`viewport`, `textinput`) and `x/exp/teatest`, pinned. The Elm
cycle fits the repo rules: every outside influence (feed, clock, keyboard) is a message, every view a string, every
string a golden. v1.3 rather than the v2 beta keeps the pin stable.

- **Goldens** at 44x30, 80x24 and 120x40 from a fixed snapshot fixture (`testdata/snapshot.json`) and a fixed clock
  (12:04:31), ASCII colour profile so the files hold text only. A test checks every line's width against the
  columns and every golden for exactly the rows (TU-4). `go test ./internal/tui -update` rewrites them.
- **Keys as messages:** `tea.KeyMsg` straight into `Update`, then `View` against a golden. Sheets, answers, focus
  changes and folding are tested without a terminal.
- **Time:** a `timerCmd{id, d}` waits on the injected `clock.Clock` and returns a `TickMsg{id}`; the manual clock
  fires it in tests. `time.*` does not occur in `internal/tui` (`make check-no-sleeps`).
- **Feed:** a `Source` interface (snapshot, events, task, whoami, commands) with a hand-written fake that delivers
  events and errors over a channel; tests for coalescing, backoff, cursor, watchdog, 409 stale, 401, offline after
  three failures.
- **teatest** once as a smoke test: start the program with the fake source, send `q`, check the final model. No
  `WaitFor` with a duration; the fake signals.

## Boundaries

- `internal/tui` imports `client`, `wire`, `model`, `clock`, `safego` and `cli`, never `store` or `sched` (a
  depguard rule, its own `ci:` PR).
- Files under 400 lines: one file per view, one per sheet, plus `feed.go`, `keys.go`, `render.go`, `palette.go`,
  `frame.go`, `stage.go`, `anim.go`.
- The TUI PRs touch only `internal/tui`, `cmd/fanin/cmd_tui.go`, `go.mod`/`vendor` (once, PR 1), `docs/user`,
  `docs/dev/scenarios/TU-tui.md`, their own lines in `scripts/scenario-open.txt`, one `Whoami` method in
  `internal/api/client` (PR 5), and two single lines elsewhere: `cmd/fanin/testdata/cli-surface.golden` (the new
  subcommand, AC-2) and, if it changes, the TU index line in `docs/dev/scenarios.md`.
- `fanin overview` and `fanin wait` stay CLI commands; the TUI does not replace them.

## Slicing plan

Eleven PRs, each with its own tests and goldens at all three sizes, each usable on its own.

| # | PR | Content | Scenarios |
|---|---|---|---|
| 1 | `feat(tui): skeleton, sheets and golden harness` | `go.mod`/`vendor`; `fanin tui` with TTY check, `--view`, `--project`; header with three states, message line, help view, views sheet (empty), palette (`palette.go`), frames (`frame.go`), golden harness 44/80/120, stub in `docs/user/operation.md` | TU-1, TU-2, TU-4, TU-21, TU-24, TU-25 |
| 2 | `feat(tui): feed with coalescing and reconnect` | `Source` interface, feed goroutine, 200 ms wave, backoff, watchdog, offline header, `r` | TU-5, TU-6, TU-7, TU-8 |
| 3 | `feat(tui): inbox and answering` | inbox in review order, expanded question, `1`-`9`, `t`, sending/answered, 409 stale, error log (data model) | TU-9, TU-10, TU-11, TU-12 |
| 4 | `feat(tui): action and confirm sheets` | `m` sheet for task, project, hold; `g`; confirm sheet with `y`, reason, self-invalidation | TU-13, TU-14, TU-15 |
| 5 | `feat(tui): owner token and whoami` | token sheet on the first command, `--token-file`, 401 forgets, `whoami` in the client and header, the header states complete | TU-16, TU-17, TU-3 |
| 6 | `feat(tui): board` | list grouped by stage, folding, project filter, auto-open by room | TU-18 |
| 7 | `feat(tui): pipeline` | the same list by project with the project line, `f` next project, project actions | TU-19 |
| 8 | `feat(tui): hosts` | host cards, bars, stale warning, folding workers, Enter opens the task | TU-20 |
| 9 | `feat(tui): task detail with live log` | now lines, sections, log following/paused, reload on `task_id`, tail diff | TU-22, TU-23 |
| 10 | `docs(tui): user guide and scenario sweep` | Errors view finished, `docs/user/tui.md` (keys, phone notes, token), every TU scenario tested under `scenariocheck -strict` | all TU-* |
| 11 | `feat(tui): start animation` | `anim.go` (pure frame function, variant A), splash state in the model, key skips, snapshot held, `--no-anim`, `FANIN_NO_ANIM`, `anim: off`, section in `docs/user/tui.md`; may land any time after PR 3 | TU-26, TU-27, TU-28 |

Each PR removes the lines of the scenarios it tests from `scripts/scenario-open.txt`.

## Decisions

Settled by the owner on 2026-12-03, each on the recommended option:

1. Library: Bubble Tea v1.3.11, Lip Gloss, bubbles, teatest, pinned.
2. Take `bubbles` (`viewport`, `textinput`).
3. Start view: Inbox; `--view` overrides.
4. Confirm: a sheet with `y`, no countdown, invalidated when the target's state changes.
5. Owner token: a sheet on the first command, memory only, `--token-file`.
6. UI language: English, as web UI and CLI.
7. Mouse: wheel scrolling in lists only; no click actions, nothing reachable only by mouse.
8. `fanin overview` and `fanin wait` stay CLI commands.
9. Colour is an extra signal: every state has icon and word, focus is tinted plus `▶`, `NO_COLOR` and the ASCII
   profile are respected, goldens are colour-free.
10. Log tail: reload `GET /api/v1/tasks/{id}` (16 KiB); a following endpoint later only if needed.
11. Error log: in the session only, not on disk; fanind keeps the event log.
12. Boundaries: the two single lines outside the named paths are allowed; the depguard rule for `internal/tui` is
    its own `ci:` PR.
13. Agents view (AG-29): later as entry 7 of the views sheet, not in this plan.
14. Board and Pipeline: one list engine with two groupings, by stage and by project.
15. Phone reference size: 44x30 as third golden size and lower limit; below it `terminal too narrow (min 44)`.
16. Quit: `q` without a question; the server holds all state.
17. Esc and arrow keys: silent aliases for `b` and `j` `k`, never shown.
18. Palette: six meanings with a fixed ANSI-16 mapping and light/dark values, colour only on icon and first word, no
    project colours.
19. Areas and frames: titled frames from 80 columns, title lines only at 44, at most two areas stacked, focus by a
    heavy line plus Accent title, ASCII fallback, own `frame.go`.
20. Start animation: variant A "Fan-in", 1.2 s in 12 steps of 100 ms, any key skips, snapshot in parallel, off with
    `--no-anim`, `FANIN_NO_ANIM`, `NO_COLOR`, `TERM=dumb`, `anim: off`; its own PR 11 after PR 3.
