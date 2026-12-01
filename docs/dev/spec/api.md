# HTTP API and SSE

Status: implemented in `internal/api` (server), `internal/api/wire` (JSON types) and `internal/api/client` (Go
client for the CLI). Direction: [concept](../concept.md), owner UI. Rules: [guidelines](../guidelines.md), HTTP.

## Conventions

- `net/http` with the Go 1.22 mux patterns (`"GET /api/v1/health"`); no framework. Paths start with `/api/v1/`.
- Bodies are JSON. Every non-2xx answer is `{"error": {"code": "<code>", "message": "<what, and the fix>"}}` with
  one of the codes in `wire`: `not_found`, `unauthorized`, `forbidden`, `bad_request`, `too_large`, `conflict`, `delivery_failed`,
  `busy`, `internal`.
  An unknown path is a JSON 404 too.
- An unreadable store is a 500 `internal`, never an empty answer.

## Owner token

- `api.New` refuses an empty owner token (`ErrNoOwnerToken`): command endpoints fail closed.
- Every route whose method is not GET or HEAD is a command endpoint. `New` wraps it; a route cannot opt out.
  - No or wrong `Authorization: Bearer <token>`: 401 `unauthorized`. The token is compared in constant time and is
    never logged.
  - A correct token on a request that carries webhook headers (`X-GitHub-*`, `X-Gitea-*`, `X-Gogs-*`,
    `X-Gitlab-*`, `X-Hub-Signature*`): 403 `forbidden`. A webhook proves itself by its signature on its own intake
    route, never as the owner.
  - The body is capped at `api.MaxBodyBytes` (1 MiB).
- A route with `Auth: api.AuthRun` takes a worker's run token instead: the middleware only requires a non-empty
  bearer, and the handler checks it against the run inside the store transaction (see
  [worker contract](worker-contract.md)). The webhook-header 403 and the body cap apply as above.
- A route with `Auth: api.AuthWebhook` (only `POST /api/v1/webhooks/{name}`) takes no token and skips the
  webhook-header 403: the handler checks the delivery's signature instead ([intake](intake.md#webhooks)). The body
  cap applies.
- GET endpoints need no token: the API is meant for a loopback or tailnet listener.

## Route registry

A file adds its endpoints with `api.RegisterBuiltin(fn)` from `init`; `fn` calls `Registry.Add(api.Route{Pattern,
Handler})`. `api.RegisterBuiltins(reg)` applies every such function, and `api.New` serves the registry. Handlers get
the `*api.Server` (`Source()`, `Clock()`, `Logger()`, `Projects()`). Other strands add endpoints in their own files and touch
none of the existing ones.

## Endpoints

| Route | Answer |
|---|---|
| `GET /api/v1/health` | `wire.Health`: `{"status": "ok", "version", "forge_tokens": [{"forge", "env", "set"}]}`; `set` says whether the forge's `token_env` is non-empty in fanind's environment, never the value (HL-1) |
| `GET /api/v1/snapshot` | `wire.Snapshot`: open tasks, their runs, open questions, active holds, project locks with `stale`, the newest event per project, the owner board per project and the hosts ([ui](ui.md)), the projects (config order first, see [daemon](daemon.md)), the build `version`, and `last_seq` |
| `GET /metrics` | Prometheus text format, no token, see [observability](observability.md); `api.Config.Metrics` supplies the handler, without it the route is a 500 |
| `GET /ui/` | the embedded web UI, see [ui](ui.md); `GET /` redirects there |
| `GET /api/v1/events` | server-sent events, see below |
| `GET /api/v1/questions` | `wire.Questions`: the open owner questions, oldest first |
| `GET /api/v1/wait?owner=&after=` | one `wire.Event`, see [owner](owner.md) |
| `GET /api/v1/tasks?project=` | `wire.Tasks`: the open tasks, optionally of one project |
| `GET /api/v1/tasks/{id}` | `wire.TaskDetail`: one task, open or closed, see [Task read](#task-read) (UI-10) |
| `POST /api/v1/tasks` | body `wire.TaskRequest`; 201 `wire.Task`. 400 for a request that breaks an intake rule, 404 unknown project, 409 task ID exists, see [intake](intake.md) |
| `POST /api/v1/tasks/{id}/answer` | body `wire.AnswerRequest` (`answer`, optional `question_id` and `revision`); `wire.Ack`. 400 with the options, 404 no open question, 409 `stale` for an answer bound to a closed or older question or a past revision (SCENARIOS OA-9), 502 `delivery_failed` |
| `POST /api/v1/tasks/{id}/go` | `wire.Ack`; 409 `conflict` when the task is not in `gating` |
| `POST /api/v1/tasks/{id}/cancel` | optional body `wire.CancelRequest` (`reason`); `wire.Ack`; 409 `conflict` when the task is done, merged or canceled, 404 when unknown, 400 on a body that is no JSON (SCENARIOS OA-8) |
| `POST /api/v1/tasks/{id}/resume` | optional body `wire.ReasonRequest` (`reason`); `wire.Ack`; 409 `conflict` when the task is not `paused`, `needs_owner` or `failed`, 404 when unknown, 400 on a body that is no JSON (SCENARIOS OA-11) |
| `POST /api/v1/tasks/{id}/release` | optional body `wire.ReleaseRequest` (`reason`, `drop_after`); `wire.Ack`; 409 `conflict` when the task is not queued, waits on no failed or canceled task, or `drop_after` is not one of them, 404 when unknown, 400 on a body that is no JSON (SCENARIOS OA-12) |
| `POST /api/v1/holds/{id}/lift` | `wire.Ack`; 404 for no active hold |
| `POST /api/v1/projects/{p}/pause`, `/resume` | `wire.Ack`; 404 for a project outside the config |
| `POST /api/v1/runs/{id}/report`, `/progress`, `/usage` | run token; `wire.Ack`, see [worker contract](worker-contract.md) |
| `POST /api/v1/tasks/{id}/priority` | body `wire.PriorityRequest` (`priority`: `high` or `normal`); `wire.Ack`; 409 `conflict` when the task is not queued, 404 when unknown, 400 on an unknown priority or a body that is no JSON (SCENARIOS OA-20) |
| `POST /api/v1/webhooks/{name}` | signature, no token; `wire.WebhookResult` `{outcome, task}`: 201 `queued`, 200 `duplicate` or `ignored`, 202 `deploying`. 401 bad signature (nothing queued), 404 unknown webhook, 400 unreadable payload, 503 `busy` release queue, 413 too large |

The owner routes answer 500 when the server has no `Config.Owner`, `POST /api/v1/tasks` when it has no
`Config.Intake`, the run routes when it has no `Config.Reports`.

The snapshot never carries a run's report token. `last_seq` is read before the rest, so a client that opens the
stream with `after=<last_seq>` sees every later change at least once.

## Run

`wire.Run` is one worker session; its report token is never part of the API. Besides the ids, number, slot, branch,
state, budget, `context_pct` (0 to 100), result and times it names where and how the run lives (UI-3):

| Field | Source | Empty when |
|---|---|---|
| `context_pct` | `runs.context_pct`, the share of the context window in use | never empty; 0 when unknown |
| `nudges` | the run's `worker_nudged` events counted by template name, e.g. `{"nudge-fix": 2}` (OB-5) | the run got no nudge |
| `host` | the run's stored worker handle (`runs.host`) | the run has not started |
| `agent` | `runs.agent`, the agent name on the host | the run has not started |
| `kind` | the task's worker kind, else the project's `worker_kind` | the project left the config and the task named no kind |
| `runtime` | `runtime` of that kind in `worker-kinds.yaml` | the kind is unknown |
| `model` | the task's effective model (owner, project, picked) | no model |

Every one is `omitempty`: an unknown host, kind or project gives an empty field, never an error. `Config.Kinds`
resolves `kind` and `runtime`; without it both stay empty.

## Task read

`GET /api/v1/tasks/{id}` answers `wire.TaskDetail` for one task in any state, so a link to a done task keeps working
(UI-10):

| Field | Content |
|---|---|
| `task` | `wire.Task` |
| `runs` | every run by number, as in the snapshot plus `tail`, the worker's pane tail at its latest stop |
| `questions` | every question of the task, oldest first, open or answered; an answered one carries `answer`, `answered_at` and `answered_by` (`owner`, `pane` for an answer typed in the worker's pane, `fanin` for a close fanin made itself; empty for rows answered before migration 0019) |
| `verdicts` | the task's `gate_verdict` events, oldest first |
| `events` | the task's whole event log, oldest first |

- The snapshot never carries `tail` (size). The task read keeps the last `api.MaxTailBytes` (16 KiB) of each tail,
  cut at a line start where one is in reach, and sets `tail_truncated`.
- An id that is longer than `api.MaxTaskIDBytes` (256), is no valid UTF-8, or holds whitespace or a control
  character is a 400 `bad_request`; an unknown id is a 404 `not_found`.
- Any unreadable store answer is a 500 `internal` with only the error body, never part of the task.
- Lists are `[]`, never `null`: a task without runs answers `"runs": []`.

## Event stream

- `GET /api/v1/events?after=<seq>` (or the `Last-Event-ID` header; `after` wins) streams the event log from the
  event after `seq`, then each new one. No cursor means the whole log. A bad cursor is a 400.
- One SSE event per log entry: `id: <seq>`, `event: <type>` (a `model.EventType`) and `data:` the `wire.Event` JSON.
- The handler takes `Store.Changed()` before it reads, then waits on that channel, the request context and a
  keep-alive timer; nothing polls. `Store.Changed` closes after each committed `Transition`.
- An idle stream gets `: keepalive` every `api.KeepAliveEvery` (25 s, from the injected clock).

## Go client

`client.New(baseURL, token, httpClient)`: `Health`, `Snapshot`, `Events(ctx, after, ready, fn)` and `Post(ctx, path,
body, out)` for the typed calls other strands add. `Task(ctx, id)` reads one task. Owner calls: `Answer`, `Go`, `LiftHold`, `Pause`, `Resume`,
`Questions` and `Wait(ctx, owner, after)` (`client.FromNow` for only new events). A failed call is a `*client.Error` (`errors.As`).

## Tests

`internal/api/api_test.go` (httptest, real SQLite): POST without a token 401 and with it 200; a webhook-shaped call
refused; a route registered from its own function; the snapshot golden file (`go test ./internal/api -update`);
SSE after a store write, waiting on a channel; resume by cursor; keep-alive from the manual clock. `owner_routes_test.go`: every owner route through the client with a fake
`Deliverer`, its failure codes (cancel: done, unknown, no token, bad body), and `wait` with a cursor, a cancel and a bad parameter. `webhook_routes_test.go`:
a bad signature 401 with nothing queued, no token needed, a signed call on a command endpoint refused, and each
outcome's and error's status. `task_read_test.go` (UI-10): the whole task with runs, tail, question history and
verdicts; the tail cap; a closed task after a restart; a task without runs; 404, 400 and a 500 for each failed read.
