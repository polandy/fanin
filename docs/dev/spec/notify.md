# Push channel

Status: implemented in `internal/notify`, wired in `internal/owner` (`Service.SetNotifier`) and `cmd/fanind`.
Direction: [concept](../concept.md), owner UI. Scenarios: OA-7, OA-19, OA-33 to OA-39.

## Interface

`notify.Notifier.Notify(ctx, Note)` delivers a `Note{Project, TaskID, Text, To}` to the owner. `To` empty means the
owner's own number; any other value is `notify.ErrForeignRecipient` and nothing is sent.
`notify.Questions{N}` adapts a `Notifier` to the owner port `owner.Notifier`: one `PriorityHigh` note per new
question, keyed `notify.TaskKey`, state `notify.QuestionState`.

| Adapter | Config | Effect |
|---|---|---|
| `Log` | `notify.kind: log` (default) | logs project, task and text |
| `Signal` | `notify.kind: signal` | runs `signal-cli -a <number> send -m <message> <number>` through `runtime.Runner` |
| `Webhook` | `notify.kind: webhook` | POSTs a JSON body to `notify.webhook_url` through `net/http` |
| `Ntfy` | `notify.kind: ntfy` | publishes one JSON message per note to `notify.ntfy_url`, topic `notify.ntfy_topic`; wrapped in a `Queue` |

`notify.New(config.Notify, runner, host, log, opts...)` picks the adapter (`WithGetenv` and `WithClock` inject the
environment and the clock); an unknown kind is `notify.ErrKind`.

## Message

`<prefix> <text> <ui_url>/#/task/<id>`. The prefix is `notify.prefix`, default `[<host>/fanin]`. The whole message
is at most `notify.MaxChars` (600) characters: the text is cut with `…`, the prefix and the link stay.

## Webhook

The body is `notify.webhook_body` (default `{"text":"{{.Message}}"}`), a `text/template` over `Message`, `Text`,
`Link`, `Prefix`, `Project` and `TaskID`. Every field is JSON-escaped and the rendered body must be valid JSON; a
sample note is rendered at start, so a bad template is `notify.ErrWebhookBody`. `Message` follows the message rules
below. The request is `POST` with `Content-Type: application/json` and, when set, `notify.webhook_header` with the
value of `$notify.webhook_header_env`. An empty variable is `notify.ErrWebhookEnv` and an invalid URL is
`notify.ErrWebhookURL`, both at start. A redirect is not followed and counts as a non-2xx answer. One send is
bounded by `notify.WebhookTimeout` (10 s, timed through the injected `Clock`). A note with a `To` is
`ErrForeignRecipient`.

## Failure and privacy

- A failed send is `notify.ErrSend`. For Signal it names the exit code, never the argv or stderr of `signal-cli`,
  which hold the number; for the webhook it names the status code or the cause class (timed out, stopped, no
  answer), never the URL, its credentials or the header value. The number, the URL and the header value are in
  no log line and no event.
- `owner.Service.Ask` stores the question first, then notifies. The outcome is an event with the project:
  `notified` (`owner notified of question <id>`) or `notify_failed`. The question and the `needs_owner` state stay
  either way, so the owner still finds it in the UI, the CLI and `fanin wait`.

## ntfy

`Note` also carries `Priority` (low, default, high) and an optional `Key` and `State` naming the open item and its
state. `Ntfy` publishes `{topic, title, message, priority, click}`: title `<prefix> <project>`, message
`<project> <task>: <reason>` (paths and tokens scrubbed, cut to `MaxChars`), priority 5, 3 or 2, and `click`
`<ui_url>/#/task/<id>` (the UI-17 link; the UI root for a note without a task). There are no `actions`, so no
button can carry a token. The access token (`$notify.ntfy_token_env`, optional) is sent as `Authorization: Bearer`
only. An empty variable is `ErrNtfyEnv` and a bad URL or topic `ErrNtfyURL`, both at start. One publish is bounded
by `NtfyTimeout` (10 s, injected `Clock`).

`notify.New` returns the `Ntfy` inside a `Queue`. `Queue.Notify` only enqueues and drops a note whose `Key` has
that `State` already; `Queue.Run` sends in order and retries a failed note forever with a doubling backoff
(`QueueBackoffMin` 5 s to `QueueBackoffMax` 5 min), logging each failure. The scheduler and the owner service are
never blocked and no note is dropped while the daemon runs. `fanind` starts `Queue.Run` and the `Relay` only for
ntfy; every other kind behaves as before.

`Relay` reads store events after the newest at start and notes: `task_state` to `failed` (high) and to
`needs_owner` (high, skipped when the task has an open question, which `owner.Service.Ask` notes itself),
`gate_verdict` "ready" (default), `hold_set` (high) and `hold_lifted` (low). Keys are `task/<id>` and
`hold/<project>/<hold id>`.

`fanin doctor` has a `notify` row: `skip` ("off") without ntfy, ok with it, fail for an empty token variable.

## Words

The notes about a merge stop and the state-budget reminder use the words of the [UI](ui.md#words-d43) (UT-19): "merge stop" for a hold, "pull
request" for PR, "automatic merge" for auto-merge. A quoted command stays as it is typed.

| Note | Text |
|---|---|
| unreadable base branch (watch) | `base watch of <project>: CI of <base> unreadable: <error>; no merge stop opens until a read succeeds, 'fanin hold add ci' opens one by hand` |
| unreadable re-read of a stop | `merge stop <id> of ci: the CI of <base> is unreadable: <error>; the merge stop stays until a read succeeds or 'fanin hold lift <id>'` |
| cancelled fix task, no owner service | `<task id> is cancelled; the merge stop <id> (ci) still stands: <reason>; 'fanin hold lift <id>' lifts it` |
| bot pull requests | `the automatic merge of bot pull requests of <project> does not follow its merge stops: <error>; fanind tries again every <period>, or set it by hand on the pull request` |
| state-budget reminder ([WD-28](sched-timers.md)) | `Task <task id> has been in <phase> for <age> without progress (budget <limit>). It waits for <thing>. Recommended: <command>.` |

The reminder's `<thing>` and `<command>` say "pull request" for PR and "checks" for gate; a task behind the limit of
parked pull requests "waits for a free place among the open pull requests". Its event detail carries the same
sentences. `<phase>` is the phase's identifier.

## Target: approvals and Inbox links (approved 2026-12-22, not built)

From the [target](ui.md#target-inbox-work-report-ask-approved-2026-12-22-not-built) (UT-7, UT-8, UT-15):

- **Approval notes.** `owner.Service` sends one `PriorityHigh` note when a go or cancel is asked without
  `approves_now`: "Approval needed: merge <project> #<n> (<task title>). Valid until <HH:MM>." or "Approval needed:
  cancel <task id> (<task title>). Valid until <HH:MM>."; a merge without a pull request number says "merge <task id>".
  This is the only definition of the text. Key `confirm/<cf id>`, state `asked`. Five minutes before
  `expires_at` every still pending request sends "5 min left: …" with the same text after the colon, state
  `reminder`. They go out on every adapter, as question notes do. The outcome is the event `notified` or
  `notify_failed`; the request stays either way.
- **`Note.Always`.** A note with `Always` is sent while the owner is away ([autopilot](autopilot.md#owner-away));
  only approval notes set it, the first one and the reminder. Decision (2026-12-22): an approval expires after 15
  minutes, so a note held back until the owner returns would report only what is already lost.
- **`Note.Path`.** A note may name the hash path of its target; the link is then `<ui_url>/#<path>` instead of the
  task link. Approval notes use `inbox/cf-<n>`, question notes `inbox/q-<question id>`, the daily summary
  `report?date=<yyyy-mm-dd>`. A note without a path keeps the task link.
- **Words.** The other texts use the [target words](ui.md#words-d43): "ready to merge" for "ready for your go",
  "stuck: nothing moves it" for undriven, "merges are
  stopped" for the `hold set` and `hold lifted` pushes of a `hold_set` or `hold_lifted` event.
