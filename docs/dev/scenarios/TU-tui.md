## 43. TUI

`fanin tui`, the terminal client for the owner: phone first, same data and words as the web UI, keys without
Shift ([spec](../spec/tui.md)). Every scenario stays open until the TUI PR named in `scripts/scenario-open.txt` tests
it.

**TU-1**
- Given: `fanin tui` in a terminal, against a running fanind.
- Then: it starts in the Inbox (or the `--view` given) and `q` quits at once, without a question, with exit 0.
- Source: spec/tui.md, PR 1. Mark: CHANGES (new).

**TU-2**
- Given: `fanin tui` without a TTY on stdin or stdout.
- Then: it does not start; the error names the missing terminal and the fix (`fanin overview` for a one-shot view).
- Source: spec/tui.md, PR 1. Mark: CHANGES (new).

**TU-3**
- Given: the feed live, reconnecting and offline, with and without a proxy user from `whoami`, and a failed
  `whoami`.
- Then: the header shows `● live`, `◌ reconnecting` with the attempt, `✕ offline` with the time of the last data;
  data older than 30 s is marked stale; a proxy user is named; a failed `whoami` is an
  error, never "no proxy".
- Source: spec/tui.md, PR 5. Mark: CHANGES (new).

**TU-4**
- Given: the snapshot fixture and the clock at 12:04:31, at 44x30, 80x24 and 120x40, and at 43 columns.
- Then: every view matches its golden, no line is wider than the terminal, every golden has exactly the rows; at 43
  columns the TUI shows `terminal too narrow (min 44)`.
- Source: spec/tui.md, PR 1. Mark: CHANGES (new).

**TU-5**
- Given: 50 events arrive within one second.
- Then: the TUI fetches one snapshot per 200 ms wave (five), never one per event; one `clock.After` per wave.
- Source: spec/tui.md, PR 2. Mark: CHANGES (new).

**TU-6**
- Given: the event stream ends after seq 120.
- Then: the feed backs off 1, 2, 4, 8, 16, 30 s on the injected clock and reconnects with `after=120`; no event is
  lost or applied twice; `r` reconnects at once.
- Source: spec/tui.md, PR 2. Mark: CHANGES (new).

**TU-7**
- Given: three failed connection attempts, or 30 s without data.
- Then: the header turns offline and the sticky line `✕ offline · last data … · r retry` stays until the stream is
  back; commands say `cannot send while offline` and are not queued.
- Source: spec/tui.md, PR 2. Mark: CHANGES (new).

**TU-8**
- Given: an open stream that delivers no byte for 75 s.
- Then: the watchdog aborts the request and the feed reconnects with its cursor.
- Source: spec/tui.md, PR 2. Mark: CHANGES (new).

**TU-9**
- Given: a snapshot with questions, a task ready for go, a failed run, a dead wait, a hold and a paused project.
- Then: the Inbox lists them in that order, questions oldest first, as the web UI's review mode does.
- Source: spec/tui.md, PR 3. Mark: CHANGES (new).

**TU-10**
- Given: an open question and the digit `1`.
- Then: one `POST /tasks/{id}/answer` with `answer`, `question_id` and `revision` from the snapshot; the card shows
  `sending` and takes no digit until the ack; the message line shows the ack's seq.
- Source: spec/tui.md, PR 3. Mark: CHANGES (new).

**TU-11**
- Given: the answer comes back 409 `stale`.
- Then: the card stays, reloads and shows `⚠ question changed · read again`; nothing is sent again.
- Source: spec/tui.md, PR 3. Mark: CHANGES (new).

**TU-12**
- Given: the answer comes back 5xx or the network fails.
- Then: the card stays, the message line shows status and code with `m to retry`, the error log gains an entry;
  nothing is retried automatically.
- Source: spec/tui.md, PR 3. Mark: CHANGES (new).

**TU-13**
- Given: `g` on a gating task, or a cancel, resume, release, pause or lift from the action sheet.
- Then: the confirm sheet opens and no request is sent until `y`; `b` closes it with nothing sent.
- Source: spec/tui.md, PR 4. Mark: CHANGES (new).

**TU-14**
- Given: an open confirm sheet and an event that changes its target's state.
- Then: the sheet shows `no longer applicable` instead of the action and `y` sends nothing.
- Source: spec/tui.md, PR 4. Mark: CHANGES (new).

**TU-15**
- Given: a command that comes back 409 conflict.
- Then: the error log holds time, call, status, server message and consequence; the message line names it.
- Source: spec/tui.md, PR 4. Mark: CHANGES (new).

**TU-16**
- Given: an owner token from the token sheet or `--token-file`.
- Then: no view, golden, message line, error log entry or log record contains it.
- Source: spec/tui.md, PR 5. Mark: CHANGES (new).

**TU-17**
- Given: a command that comes back 401.
- Then: the token is forgotten, the sticky line `✕ token rejected (401)` shows, and the next command opens the
  token sheet; nothing is resent.
- Source: spec/tui.md, PR 5. Mark: CHANGES (new).

**TU-18**
- Given: the stage cases of the web UI's `stageOf`.
- Then: `internal/tui/stage.go` puts each task in the same Board stage with the same pill text and icon.
- Source: spec/tui.md, PR 6. Mark: CHANGES (new).

**TU-19**
- Given: two projects with tasks in every stage and dependencies.
- Then: the Pipeline shows one project per screen grouped by stage, the project line as the area title, `after`
  in the row text; `f` moves to the next project.
- Source: spec/tui.md, PR 7. Mark: CHANGES (new).

**TU-20**
- Given: a host whose probe has gone stale.
- Then: it stays in Hosts with `✕ stale since …`, the probe error and its last known state.
- Source: spec/tui.md, PR 8. Mark: CHANGES (new).

**TU-21**
- Given: every view and sheet built so far (PR 1: header, help, views sheet; each later PR adds its own).
- Then: every action is reachable by a lowercase letter, a digit or Enter; Esc and the arrow keys work as silent
  aliases and are never shown; a key that is no sheet entry says `not in this sheet · b closes`.
- Source: spec/tui.md, PR 1. Mark: CHANGES (new).

**TU-22**
- Given: an open task detail and events for it and for other tasks.
- Then: `GET /tasks/{id}` reloads only on an event with that `task_id`, once per wave.
- Source: spec/tui.md, PR 9. Mark: CHANGES (new).

**TU-23**
- Given: the log paused with `k` while new lines arrive.
- Then: the scroll position holds, the title shows `paused · N new lines`, and Enter follows the end again.
- Source: spec/tui.md, PR 9. Mark: CHANGES (new).

**TU-24**
- Given: a screen in the ANSI profile (from PR 3 the Inbox), and with `NO_COLOR`, `TERM=dumb` or no UTF-8
  locale.
- Then: exactly the six palette colours occur and every coloured span holds an icon or a palette word; without
  colour the view is the colour-free golden, with ASCII glyphs where the locale needs them.
- Source: spec/tui.md, PR 1. Mark: CHANGES (new).

**TU-25**
- Given: `Frame.Render` at 44, 80 and 120 columns, focused and unfocused, Unicode and ASCII.
- Then: boxed frames from 80 columns and title lines at 44, heavy lines for focus, the ASCII glyphs as specified.
- Source: spec/tui.md, PR 1. Mark: CHANGES (new).

**TU-26**
- Given: `anim.Frame` for variant A at 0, 100, …, 1200 ms, at 44 and 80 columns.
- Then: each frame matches its golden; the frame depends on elapsed time on the injected clock, and the animation
  is over at 1.5 s without another tick.
- Source: spec/tui.md, PR 11. Mark: CHANGES (new).

**TU-27**
- Given: a key during the start animation.
- Then: the next view is the start view and the key had no effect there.
- Source: spec/tui.md, PR 11. Mark: CHANGES (new).

**TU-28**
- Given: the first snapshot arrives during the start animation, or fails.
- Then: a snapshot is held until the last frame and then shown; an error ends the animation at once with the
  offline header. `--no-anim`, `FANIN_NO_ANIM`, `NO_COLOR`, `TERM=dumb`, fewer than 10 lines and `anim: off` each
  start without animation.
- Source: spec/tui.md, PR 11. Mark: CHANGES (new).
