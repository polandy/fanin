# Push channel

Status: implemented in `internal/notify`, wired in `internal/owner` (`Service.SetNotifier`) and `cmd/fanind`.
Direction: [concept](../concept.md), owner UI. Scenarios: OA-7, OA-19.

## Interface

`notify.Notifier.Notify(ctx, Note)` delivers a `Note{Project, TaskID, Text, To}` to the owner. `To` empty means the
owner's own number; any other value is `notify.ErrForeignRecipient` and nothing is sent.

| Adapter | Config | Effect |
|---|---|---|
| `Log` | `notify.kind: log` (default) | logs project, task and text |
| `Signal` | `notify.kind: signal` | runs `signal-cli -a <number> send -m <message> <number>` through `runtime.Runner` |
| `Webhook` | `notify.kind: webhook` | POSTs a JSON body to `notify.webhook_url` through `net/http` |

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
