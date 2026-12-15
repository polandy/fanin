# ADR-0022: Go and cancel need a second step with a separate credential

Status: accepted (owner task fanin-289-api-confirm-store, 2026-12-15)

## Context

`go` releases a task to merge and `cancel` ends it for good. Both ran at once for anyone holding the owner token, which
CLI sessions, the web UI and agents all carry. An agent with the owner token could therefore approve its own merge.

## Decision

- `POST /api/v1/tasks/{id}/go` and `/cancel` with the owner token only check the command and store a pending
  confirmation (table `confirmations`, 15 minutes, event `confirmation_requested`); they answer 202 `wire.Confirmation`.
- `POST /api/v1/confirmations/{id}/approve` and `/deny` take only a second token, `owner_confirm_token_env`
  (`api.AuthConfirm`). The owner token and the queue token are 401 there. The config refuses the same variable name as the
  owner or queue token; `api.New` refuses the same value.
- Approve re-checks the task and runs the existing go or cancel in one transaction with closing the row, so it applies
  once: a second approve, an approve after the expiry and an approve after the task changed are 409 and apply nothing.
- Without a confirm token, or with an unwritable store, go and cancel answer 500 and store nothing (fail closed).
- `resume`, `answer`, `release` and the other commands stay immediate for now.

## Alternatives

- **Confirm flag on the same endpoint.** A caller with the owner token would set it; no second credential.
- **Approval by a session or the proxy user.** The web UI would approve with a click, but a session is a credential the
  owner token's holder can often obtain too; a token kept apart is the property that matters. A UI step can hold the
  confirm token later.
- **Sign the request instead of storing it.** Needs the same second secret and loses the list of pending asks.

## Consequences

- An approver needs the confirm token and an extra call. The CLI, MCP tools and the web UI still send go and cancel and now
  get a pending acknowledgement (`client.Go` and `Cancel` return `Ack{Status: "pending"}` naming the confirmation); migrating
  them to approve is the next task.
- Pending rows expire on the store's clock and are never deleted, so the table is an audit of asks.
