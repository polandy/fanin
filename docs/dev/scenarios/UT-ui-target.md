## UI target

The daemon requirements of the [web UI target](../spec/ui.md#target-inbox-work-report-ask-approved-2026-12-22-not-built),
each added with the PR that builds it.

**UT-1**
- Given: a go or cancel request with an `origin` and `approves_now`.
- Then: `confirmations` stores `requested_by` (an empty origin as `api`), `approves_now`, `reminded_at` and
  `dismissed_at`. An identical request while one is pending returns that row unchanged and says that it created none.
  Only an expired row can be dismissed; a pending or answered one is `ErrConfirmationNotExpired` and stays as it is.
  A row written before the columns reads with origin `api`.
- Source: —. Test: `internal/store/confirmation_shown_test.go`. Mark: CHANGES (new).

**UT-2**
- Given: the confirmations at a time.
- Then: the shown set is the pending rows, the next to expire first, and then, for 24 hours after expiry, each expired
  row that is not dismissed and has no newer row of the same action and task, the latest first. A row is expired from
  its `expires_at` on, whether it is stored `pending` or `expired`. A reminder is due for a pending row from five
  minutes before expiry, once, and not for a request with five minutes or less to run. A store that cannot be read is
  an error, never an empty list.
- Source: —. Test: `internal/store/confirmation_shown_test.go`. Mark: CHANGES (new).

**UT-3**
- Given: `POST /api/v1/tasks/{id}/go` or `/cancel` with the owner token and an optional body with `origin` and
  `approves_now`.
- Then: the pending row stores both; no body, an empty body or a missing origin is `api` and `false`, and unknown keys
  are ignored. An origin other than `web`, `cli`, `mcp` or `api` is 400 `origin: "<value>" is not one of web, cli,
  mcp, api` and stores nothing; so is a body that is no JSON or has a wrong type. The 202 answer carries `created`,
  false when an identical pending request was returned. The `confirmation_requested` event carries the attrs `origin`
  and `approves_now`. A store that cannot be written is an error and stores nothing. Neither value approves anything
  or skips a check: the task changes only when the confirm token approves.
- Source: —. Test: `internal/api/confirm_routes_test.go`, `internal/owner/confirm_test.go`. Mark: CHANGES (new).

**UT-4**
- Given: the snapshot, with go or cancel confirmations that are pending or expired.
- Then: `confirmations` lists the shown set of UT-2, each with `requested_at`, `requested_by` and `status` (`pending`
  or `expired`). Only a `pending` row gives its task the attention `confirm` (the newest one when there are several)
  and counts as waiting; the web UI draws no card for an `expired` one. `GET /api/v1/confirmations` lists the pending
  rows only, with the same three fields. An expiry shows with the next snapshot build, at most 10 s late. An
  unreadable confirmations read fails the snapshot with 500, never an empty list.
- Source: —. Test: `internal/api/confirm_routes_test.go`, `internal/api/renderfixture/fixture_test.go`. Mark: CHANGES (new).

**UT-6**
- Given: `fanin go`, `fanin task cancel` and the owner MCP tools `fanin_go` and `fanin_cancel` ask for a confirmation.
- Then: the command line sends `origin: "cli"`, with `approves_now: true` only for `--confirm` and `false` otherwise;
  the MCP tools send `origin: "mcp"` and never `approves_now`; other client callers send `api`. A cancel keeps its
  reason, replacement and cascade. A 400 for the origin is printed with the daemon's message and exit code 1, and
  nothing is approved. Flags, output and exit codes do not change.
- Source: —. Test: `cmd/fanin/cmd_confirm_test.go`, `internal/ownermcp/confirm_test.go`. Mark: CHANGES (new).

**UT-9**
- Given: a task with a pull request, a result file or attachments, and the owner questions about it.
- Then: `task.links` on `GET /api/v1/tasks/{id}` lists, in this order, the pull request (when `pr_url` is set), the
  result (when `result_url` is set) and one link per attachment: `mockup` while the task has an open question of kind
  `mockup`, else `file`. An open `mockup` question carries one `mockup` link per attachment and then the pull request
  link, every other open question the pull request link alone, and an answered one none. The task read,
  `GET /api/v1/questions` and the snapshot serve the same links for one question; without attachment and pull request
  there is no `links` key. An attachment list, task or gate event that cannot be read is a 500, never a question
  without its link.
- Source: —. Test: `internal/api/links_test.go`. Mark: CHANGES (new).

**UT-14**
- Given: the events of the log.
- Then: `GET /api/v1/owner/acts?limit=&before=` lists one act per event of an owner actor (not empty, not the queue
  token, not fanind) of a listed type, newest first, with its sentence from the
  [table](../spec/ui.md#inbox-data-snapshotinbox). A confirmation closed for another reason than the owner's denial is
  no act; an owner repair is one act and an inherited expedite none.
  `limit` is 1 to 100 (default 20), `before` an event sequence; `next_before` is set only when older acts exist, and
  skipped events do not shorten a page. A value outside its range is 400, the queue token is 401, and an event that
  cannot be read is a 500, never a shorter list.
- Source: —. Test: `internal/api/owner_acts_route_test.go`. Mark: CHANGES (new).

**UT-16**
- Given: a go or cancel confirmation, served by the 202 answer, `GET /api/v1/confirmations` or the snapshot.
- Then: it carries `project`, `task_title`, `pr` (left out without one), `title`, `effects`, `dependents` (`id`,
  `title`, `project` of every open task that waits for it, directly or through others), `verb` and `danger`. The
  sentences say what the command does ([owner](../spec/owner.md#confirmation-of-go-and-cancel)), a line only for an
  effect it has. A go counts as able to start only the tasks the merge leaves without an unmet after wait; only a task
  of the same project keeps a PR open. A read they need that fails is a 500, never a confirmation without its effects;
  a wait on a broken superseded chain or on a missing task is logged and counts for no task.
- Source: —. Test: `internal/api/confirm_effects_test.go`, `cmd/fanind/closesprs_test.go`. Mark: CHANGES (new).

**UT-17**
- Given: `GET /api/v1/confirmations/session` with the owner's access.
- Then: 200 `{"unlocked": true, "until": <the cookie's expiry>}` with a valid confirm cookie, `{"unlocked": false}`
  without one or with a tampered or expired one; the read sets no cookie. The queue token is 401. Without a confirm
  token it is the 500 of go and cancel, never `unlocked`.
- Source: —. Test: `internal/api/confirm_session_test.go`. Mark: CHANGES (new).

**UT-19**
- Given: a push about a merge stop: an unreadable base branch (watch or re-read of the stop), a cancelled fix task of
  a standing stop, bot pull requests whose automatic merge does not follow the stops, or a task past its state budget.
- Then: the text says "merge stop", "pull request" and "automatic merge" as the UI does; a quoted command
  (`fanin hold lift <id>`, `fanin hold add ci`) stays as it is typed. The state-budget reminder and its event detail say
  "pull request" and "checks" in every phase, and "a free place" for the limit of parked pull requests. Keys, states, priorities, recipients and the
  time of sending are those of before.
- Source: —. Test: `internal/sched/ci_test.go`, `internal/sched/base_watch_test.go`,
  `internal/sched/bot_hold_test.go`, `internal/sched/state_budget_note_test.go`,
  `internal/sched/state_budget_chain_test.go`. Mark: CHANGES (new).
