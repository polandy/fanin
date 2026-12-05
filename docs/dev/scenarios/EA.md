## 44. Event attrs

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
- A `question_asked` carries `kind` (`real`, or `artefact` for a stalled or parked question); a
  `question_answered` also carries `answered_by` (`owner`, `orchestrator` for the pane, `auto` for fanin).
- Source: —. Test: `internal/model/attrs_test.go`, `internal/store/attrs_test.go`. Mark: CHANGES (metrics step 1).

**EA-6**
- Every `worker_nudged` carries `kind`: `fix`, `review`, `stall`, `continue`, `verify_red`, `conflict`, `secure`,
  `regate`, `ci_fixed`, `pushed`, `late`, `compact` or `diagnosis`; a nudge template without a kind is an error. A
  stall `run_state` carries `reason` `quiet`, `bg_shell` or `no_heartbeat`; a rollover carries `token_budget`,
  `context_full`, `fix_budget`, `wall_time`, `stall`, `timeout`, `diagnosis`, `arbiter` or `lost`.
- Source: —. Test: `internal/sched/attrs_test.go`. Mark: CHANGES (metrics step 1).
