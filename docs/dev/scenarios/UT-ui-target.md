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
