## hc runtime

The hc adapter (`docs/dev/spec/runtime-hc.md`). Fake hc in tests; the integration tests put a fake `hc` on PATH.

**HC-1**
- A bad agent name or a non-claude kind is `ErrInvalidSpec` before any `hc` call.
- Source: —. Test: `internal/runtime/hc/start_test.go`. Mark: CHANGES (new).

**HC-2**
- An `hc run` answer without `address` is `ErrOddAnswer` and nothing is prompted. Retries, `name_taken` and refused
  specs follow SP-2, SP-3 and SP-15.
- Source: —. Test: `internal/runtime/hc/start_test.go`. Mark: CHANGES (new).

**HC-3**
- The first root `working` or `blocked` within `ReadyWindow` ends Start; an idle claude is nudged as in SP-6.
- Source: —. Test: `internal/runtime/hc/start_test.go`, `internal/runtime/hc/hc_integration_test.go`. Mark: CHANGES (new).

**HC-4**
- A terminal that finishes before any report is `ErrStartFailed` with its exit code and screen tail.
- Source: —. Test: `internal/runtime/hc/start_test.go`. Mark: CHANGES (new).

**HC-5**
- No report within `ReadyWindow` and a trust dialog on screen is `ErrTrustDialog` and the terminal stays for the
  owner; no report and no dialog is `ErrStartFailed`.
- Source: —. Test: `internal/runtime/hc/start_test.go`. Mark: CHANGES (new).

**HC-6**
- A failed Start after `hc run` kills and removes the terminal; a failed cleanup is named in the error.
- Source: —. Test: `internal/runtime/hc/start_test.go`. Mark: CHANGES (new).

**HC-7**
- `hc send` refused as `blocked` (or `finished`, `not_found`, `cancelled`, `status_mismatch`) is
  `ErrPromptRefused`; no call ever carries `--force`.
- Source: —. Test: `internal/runtime/hc/input_test.go`, `internal/runtime/hc/hc_integration_test.go`. Mark: CHANGES (new).

**HC-8**
- A failed send is not resent by the adapter; an unreachable hc, an unreadable answer or a timeout is
  `ErrUnreachable`.
- Source: —. Test: `internal/runtime/hc/input_test.go`. Mark: CHANGES (new).

**HC-9**
- Root `working`, `blocked` and `done` map to `working`, `dialog` and `idle`; a repeat makes no event. `done` with a
  child record waits for it; `error` is `idle` with status `error`; an unknown word or line is `unreachable`.
- Source: —. Test: `internal/runtime/hc/observe_test.go`. Mark: CHANGES (new).

**HC-10**
- A question block takes `Dialog` and `Options` of the first question from `msg`, whose labels are whole; the screen is read for later pages and checkboxes (HC-26, HC-27). The options are the trailing `(A · B)` group only, and an `Other` in the question adds the free-text row. The group opens at the `(` that the final `)` closes and that follows a space, so a label may hold parentheses (`(Recommended)`); with unbalanced parentheses the options are what follows the last question mark.
- Source: —. Test: `internal/runtime/hc/observe_test.go`. Mark: CHANGES (new).

**HC-11**
- A permission or auth block takes `Options` from the screen; none found is `DialogUnreadable`. A screen read that
  keeps failing is `unreachable` after the retries.
- Source: —. Test: `internal/runtime/hc/observe_test.go`. Mark: CHANGES (new).

**HC-12**
- `title` and `turn` lines keep a working run from a `quiet` stall; heartbeats do not.
- Source: —. Test: `internal/runtime/hc/observe_more_test.go`. Mark: CHANGES (new).

**HC-13**
- A root `done` with a live shell footer sends no `idle` until the hold ends; that `idle` carries `BGFooter`. A
  footer gone at the recheck is a plain `idle`.
- Source: —. Test: `internal/runtime/hc/observe_more_test.go`. Mark: CHANGES (new).

**HC-14**
- A self-started turn after a `BGFooter` idle is `working`, not `answered_in_pane`.
- Source: —. Test: `internal/runtime/hc/observe_more_test.go`. Mark: CHANGES (new).

**HC-15**
- A silent or ended stream, a `lost` or a `restarted` line re-opens the stream; a change made meanwhile yields its
  event once; lines up to a fresh snapshot are dropped. After the retries it is `unreachable`, or `gone` when hc no
  longer knows the terminal.
- Source: —. Test: `internal/runtime/hc/observe_more_test.go`. Mark: CHANGES (new).

**HC-16**
- A `finished` or `removed` terminal is `gone` and the channel closes. A recorded hc 0.1.22 stream replays.
- Source: —. Test: `internal/runtime/hc/observe_more_test.go`, `internal/runtime/hc/hc_integration_test.go`. Mark: CHANGES (new).

**HC-17**
- `worker_runtime` picks the runtime per project, herdr by default; `hc` with an opencode kind is a config error. A
  run stores its runtime and keeps it after the project switches back.
- Source: —. Test: `internal/config/runtime_test.go`, `internal/runtime/switch_test.go`, `internal/sched/runtime_test.go`. Mark: CHANGES (C-CONFIG).

**HC-18**
- `fanin doctor` has an `hc` row per project on hc and, for a project with several hosts, per host: hc 0.1.22 or
  newer, and a host that is local or listed by `hc machine ls`. A missing or old hc, or an unknown host, is FAIL naming the fix.
- Tools are resolved with the PATH of the fanind unit (`systemctl show fanind -p Environment`), never the shell's:
  a `daemon-path` row per `hc`, `gh`, `git`, `claude`, and the `hc` row FAILs when hc is not on it, naming the
  shell's directory of hc to add. A unit that cannot be read or sets no PATH is `skip`.
- Source: incident 2026-12 (doctor said hc ok, the unit PATH lacked it). Test: `internal/doctor/hc_test.go`.
  Mark: CHANGES (C-CONFIG).

**HC-19**
- Given: `hc run` cannot start because the `hc` executable is not on the PATH of the process.
- Then: no retry: the start fails at once with `ErrStartFailed` wrapping `ErrProgramMissing`, naming the unit PATH fix.
- Source: incident 2026-12 (8 tries of `exec: hc: executable file not found`). Test:
  `internal/runtime/hc/start_test.go`, `internal/runtime/exec/exec_integration_test.go`. Mark: CHANGES.

**HC-20**
- Given: hc wants a read of the screen before each send, and a send can fail without a verdict.
- Then: `Prompt` reads the screen, then sends. A send that fails without an hc kind is retried once after a fresh read;
  a second failure is `ErrUnreachable` naming the agent and the terminal. A refusal kind is never retried.
- Source: incident 2026-12 (nudges to a finished worker failed the task). Test: `internal/runtime/hc/input_test.go`.
  Mark: CHANGES (new).

**HC-21**
- Given: the worker's terminal is gone (`not_found` on the read or the send).
- Then: the error wraps `ErrPromptRefused` and `ErrTerminalGone`; a nudge that meets it queues the task again with a
  `task_resumed` event, so a new run continues it, instead of failing the task.
- Source: incident 2026-12. Test: `internal/runtime/hc/input_test.go`, `internal/sched/budget_test.go`. Mark: CHANGES (new).

**HC-22**
- Given: a message sent to a running worker (`Prompt`) whose text stays in the input box.
- Then: Prompt reads the box after the send and presses Enter only, never a second send, waiting `WorkCheckInterval`
  after each Enter, until the box is empty. Text still there after `UnsentEnters` Enters, or an unreadable box, is
  `ErrNotSubmitted` naming the agent, the task, the terminal and the status.
- Source: fanin-693. Test: `internal/runtime/hc/input_test.go`. Mark: NEW.

**HC-23**
- Given: a message sent to an idle fanin worker whose screen is claude's real one: a titled input box (`--name`) and a
  no-break space after `❯`, with the paste collapsed or inline in it, or claude's grey suggestion.
- Then: the confirm step of HC-22 sees fanin's paste and presses Enter until the box is empty; a terminal that never
  takes it is `ErrNotSubmitted`. A suggestion gets no Enter (AW-48).
- Source: fanin-706. Test: `internal/runtime/hc/input_test.go`. Mark: NEW.

**HC-24**
- `fanin doctor` has a `service-cgroup` row for `herdr`, and for `hc` when a project runs on hc: it finds the server
  PIDs with `pgrep -x`, reads `/proc/<pid>/cgroup` through a reader and FAILs when a PID sits in the cgroup of
  `fanind.service`, naming the PID and the fix (run it as its own user service, then restart it); a stop of the unit
  would kill the workers otherwise.
- No process found is `warn`. An unreadable cgroup file or a PID that is no number is FAIL naming it, never ok.
- Source: arch review E42. Test: `internal/doctor/cgroup_test.go`. Mark: NEW.

**HC-25**
- Given: a `Prompt` or a key whose terminal vanishes after the send: the read of the input box, or `hc keys`,
  answers `not_found`.
- Then: the error is `ErrTerminalGone` (with `ErrPromptRefused`) like HC-21, not `ErrNotSubmitted` or `ErrUnreachable`.
- Source: owner task fanin-921. Test: `internal/runtime/hc/input_test.go`. Mark: NEW.

**HC-26**
- Given: an AskUserQuestion dialog with several questions, on hc or herdr. Program status stays `blocked` throughout.
- Then: while the terminal is blocked, every look reads the screen; a new page is a new `dialog` event with the options
  the screen shows. The final page (`Submit answers`, `Cancel`) is submitted by fanin with one key when every question
  tab carries its `✔`. If that page still shows afterwards, it is reported as a dialog and never submitted twice. A
  question page after the submit is a new dialog, also without `working` between, and its final page is submitted too.
- After a fanind restart the page on the screen is reported, not claude's `msg`, which may name an earlier question.
- Source: owner task fanin-1750. Test: `internal/runtime/hc/dialog_test.go`, `internal/runtime/herdr/dialog_test.go`, `internal/runtime/screen/page_test.go`. Mark: NEW.

**HC-27**
- Given: a multi-select page, an unreadable page, or a submit page whose tabs do not all carry a `✔`.
- Then: fanin presses nothing. The first two are `dialog` events without `Options`, carrying the screen text (AW-70);
  the last is a normal dialog whose option the owner picks. After a page that was read, an unreadable one is reported
  at the second look in a row, so a repaint does not replace the open question.
- Source: owner task fanin-1750. Test: `internal/runtime/hc/dialog_test.go`, `internal/runtime/herdr/dialog_test.go`, `internal/runtime/screen/page_test.go`. Mark: NEW.
