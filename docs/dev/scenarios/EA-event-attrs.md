## Event attrs

**EA-1**
- An event carries `attrs`, a flat JSON object of string values stored in `events.attrs` (empty for none). Each
  event type allows a fixed set of keys, and each key a fixed set of values, as Go constants in `internal/model`.
  `detail` stays the human text. An event written with attrs reads back with the same attrs; an event without
  attrs reads back with none. Numbers are decimal strings (`round`).
- Source: —. Test: `internal/model/attrs_test.go`, `internal/store/attrs_test.go`. Mark: CHANGES (metrics step 1).

**EA-2**
- An event with an unknown key, a key of another event type, an unknown value, or attrs on a type that has none is
  refused with `store.ErrInvalid` wrapping `model.ErrInvalidAttrs`; the error names the key, the value and the
  allowed ones. Stored attrs that do not parse are an error on read, never an empty answer.
- Source: —. Test: `internal/model/attrs_test.go`, `internal/store/attrs_test.go`. Mark: CHANGES (metrics step 1).

**EA-3**
- A `gate_verdict` carries `verdict` (`green` or `red`) and, for red, `reason`: `ci_red`, `review_not_ready`,
  `behind`, `conflict`, `checks_pending`, `closed` or `guarded_path`. A red gate result is recorded as a `gate_verdict` after the
  worker was sent back or the owner asked; a pending or unread verdict carries no attrs. The nudge that follows
  carries the matching kind (`fix`, `review`, `conflict`).
- Source: —. Test: `internal/sched/attrs_test.go`. Mark: CHANGES (metrics step 1).

**EA-4**
- Each fanin review run ends with a `review_result` beside `review_posted`, `review_failed` or `review_timed_out`:
  `verdict` (`ready`, `not_ready` or `failed`), `round` (the task's review_result count plus one) and `head`. A head
  that is not settled records none.
- Source: —. Test: `internal/sched/attrs_test.go`. Mark: CHANGES (metrics step 1).

**EA-5**
- A `question_asked` carries `kind` (`real`, or `artefact` for a stalled, parked or learn question), `question` (its ID) and
  `task_revision`; a
  `question_answered` also carries `answered_by` (`owner`, `orchestrator` for the pane, `auto` for fanin) and `question`, the
  ID it closed. Both carry `class`, the stop class of the question (AU-40).
- Source: —. Test: `internal/model/attrs_test.go`, `internal/store/attrs_test.go`. Mark: CHANGES (metrics step 1).

**EA-6**
- Every `worker_nudged` carries `kind`: `fix`, `review`, `stall`, `continue`, `verify_red`, `conflict`, `secure`,
  `regate`, `ci_fixed`, `pushed`, `late`, `compact`, `diagnosis`, `clash`, `scope`,
  `verify`, `hygiene`, `quota`, `effort`, `head_moved` or `no_push`; a nudge template without a kind is an error. A
  stall `run_state` carries `reason` `quiet`, `bg_shell`, `no_heartbeat`, `unsent_input`, `unacknowledged` or `paste_broken`; a rollover carries `token_budget`,
  `context_full`, `fix_budget`, `wall_time`, `stall`, `timeout`, `diagnosis`, `arbiter` or `lost`.
- Source: —. Test: `internal/sched/attrs_test.go`. Mark: CHANGES (metrics step 1).

**EA-7**
- A `gate_verdict` that says a PR waits for the owner's go carries `ready` (`true`), `pr` (the PR number) and
  `summary` beside `verdict`. The notify relay words the ready note from `pr` and `summary`; a reworded `detail`
  does not change the note.
- Source: —. Test: `internal/sched/attrs_test.go`, `internal/notify/relay_attrs_test.go`. Mark: CHANGES (read typed attrs).

**EA-8**
- A `suspect_test` on the task a ci hold adopted as its fix carries that `hold_id` (MG-8).
- A `hold_set` and a `hold_lifted` carry `hold_kind` (`merge`, `ci` or `stop`), `hold_id` and, when there is one,
  `reason`. The notify relay words the hold note and its dedup key from them; a reworded `detail` does not change
  the note.
- Source: —. Test: `internal/store/hold_test.go`, `internal/notify/relay_attrs_test.go`. Mark: CHANGES (read typed attrs).

**EA-9**
- A `progress` event of a verify run carries `verify_step` (the step it starts) or `verify_outcome` (`pass`, `fail`,
  `timeout` or `busy`). The handover reads the failing step from them; a reworded `detail`, or a step named like an
  outcome, does not change the result. The verify service writes them (EA-13); a note stored before it takes the legacy parse (EA-14).
  The store folds them into the task's verify facts when it appends the event (SCENARIOS RP-32). A note written
  since the progress record (OB-15) carries the same attrs into `Tx.NoteProgress`, which folds them into the run's
  record and the task's verify facts alike and refuses malformed ones as the event append did.
- Source: —. Test: `internal/store/restartfacts_test.go`, `internal/store/run_progress_test.go`,
  `internal/sched/handover_attrs_test.go`. Mark: CHANGES (read typed attrs).

**EA-10**
- An event written before attrs (no attrs at all) goes through one fallback parse per reader, in a function named
  `legacy…`: the ready note, the hold note and the verify progress. Those functions are the only place that parses a
  `detail`.
- Source: —. Test: `internal/notify/relay_attrs_test.go`, `internal/store/restartfacts_test.go`. Mark: CHANGES (read typed attrs).

**EA-11**
- A malformed attr is an error that wraps `model.ErrInvalidAttrs`, never a zero value: a `pr` that is not a whole
  number of 1 or more, a hold without `hold_kind` or `hold_id`, a `hold_kind` or `verify_outcome` outside its list,
  or a progress event with both a step and an outcome; the store refuses to append such a progress event.
- Source: —. Test: `internal/notify/relay_attrs_test.go`, `internal/store/restartfacts_test.go`, `internal/store/hold_test.go`. Mark: CHANGES (read typed attrs).

**EA-12**
- No `strings.Cut`, `Split` or `Fields`, and no `fmt.Sscanf`, takes a field named `Detail` in `internal/notify` or
  `internal/sched` outside a function named `legacy…`, and no `model.Attrs` literal in the producing packages has a
  string-literal key.
- Source: —. Test: `internal/model/attrs_lint_test.go`. Mark: CHANGES (read typed attrs).

**EA-13**
- Every progress note of a verify run, written through the real verify service and `report.Service`, carries
  `verify_step` (the step it starts) or `verify_outcome` (the run's end) as attrs next to its `verify: <note>`
  text, folded into the run's progress record (OB-15). The handover's next prompt names the failed step and
  outcome from them.
- Source: —. Test: `internal/verify/verify_test.go`, `internal/report/report_test.go`, `internal/sched/handover_attrs_test.go`. Mark: CHANGES (write typed attrs).

**EA-14**
- A verify `progress` event stored before attrs (no attrs, `verify: <note>` detail) is still read: the handover names
  its failed step. The fallback stays until no stored event predates the attrs (retention pruned or backfilled).
- Source: —. Test: `internal/sched/handover_attrs_test.go`. Mark: CHANGES (write typed attrs).

**EA-15**
- For `gate_verdict`, `review_result` and `run_state`, `detail` is the short text for people and holds no value that
  is an attr. A new `gate_verdict` keeps gate, PR, repo, head, reason, red checks, cause, repeat, reviewer, ready and
  state as attrs and only its summary as detail; `review_result` keeps the head as attr and `#<pr>` plus an error as
  detail; `run_state` keeps the from and to state as attrs and no default detail. `model.EventLine` builds the line
  of a row from both (one function per type); a row stored before the change still renders and parses through the
  old shape, and a malformed attr is `ErrInvalidAttrs`. A lint test fails when a writer passes an attr value in `detail`.
- Source: —. Test: `internal/model/event_line_test.go`, `internal/model/attrs_detail_lint_test.go`. Mark: CHANGES (write typed attrs).

**EA-16**
- A `question_answered` whose answer chose an option of the question (by the owner, the orchestrator or fanind's
  own answering) carries `answer`: the option label lower-cased, every run outside `[a-z0-9]` one `-`, trimmed,
  cut to 40 characters, `text` when nothing is left. The owner's free-text answer is `text`. A question closed
  because the task or the project moved on has no `answer`.
- Source: owner task fanin-1565. Test: `internal/model/stats_causes_test.go`, `internal/store/statscauses_test.go`.
  Mark: CHANGES (new).
