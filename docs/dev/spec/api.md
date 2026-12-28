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
- Every route is in `docs/dev/openapi.yaml` with its auth tier in `x-fanin-auth`: `public` (no credentials), `read`
  (a GET, needs the owner), `owner`, `queue` or `run` (a command and its token) or `webhook` (signature); see
  [OpenAPI spec](#openapi-spec).

## Owner token

- `api.New` refuses an empty owner token (`ErrNoOwnerToken`): command endpoints fail closed.
- Every route whose method is not GET or HEAD is a command endpoint. `New` wraps it; a route cannot opt out.
  - No or wrong `Authorization: Bearer <token>`: 401 `unauthorized`. The token is compared in constant time and is
    never logged.
  - A correct token on a request that carries webhook headers (`X-GitHub-*`, `X-Gitea-*`, `X-Gogs-*`,
    `X-Gitlab-*`, `X-Hub-Signature*`): 403 `forbidden`. A webhook proves itself by its signature on its own intake
    route, never as the owner.
  - The body is capped at `api.MaxBodyBytes` (1 MiB).
- A route with `Auth: api.AuthQueue` (`POST /api/v1/tasks`, its dry run `POST /api/v1/tasks/check` and `PATCH /api/v1/tasks/{id}`) takes the queue token (`queue_token_env`, actor `queue`)
  or anything `AuthOwner` takes. The queue token is compared in constant time and never logged. An unset queue token
  matches nothing, not even an empty bearer: only the owner token works. The queue token on any other command
  route, or on a GET, is a wrong token: 401 (SCENARIOS AC-4, AC-5). The webhook-header 403 and the body cap apply.
- A route with `Auth: api.AuthConfirm` (`POST /api/v1/confirmations/{id}/approve` and `/deny`) takes only the confirm token
  (`owner_confirm_token_env`, actor `owner-confirm`) or, without any bearer, the confirm cookie `fanin_confirm` from the
  UI's own origin (a cross-site one is 403; SCENARIOS OA-79, [ADR-0024](../adr/0024-web-ui-confirm-session-cookie.md)). The owner token, the queue token, a session and a proxy user are 401
  `unauthorized`, and a bearer decides alone, so the owner token beside a valid cookie is 401 too: an agent that holds the owner token cannot approve its own go or cancel (SCENARIOS OA-69). An unset
  confirm token matches nothing, not even an empty bearer. The confirm token opens no other route. `New` refuses a
  confirm token equal to the owner or queue token (`ErrConfirmTokenShared`). The webhook-header 403 and the body cap apply.
- A route with `Auth: api.AuthMetrics` (only `GET /metrics`) takes the metrics token (`metrics_token_env`) or anything
  `AuthOwner` takes. The metrics token is compared in constant time, never logged and carries no actor. An unset one
  matches nothing, not even an empty bearer. On any other owner, queue or confirm route it is a wrong token: 401; a
  run or webhook route treats it as any unknown one. `New` refuses a metrics token below 32
  characters (`config.ErrMetricsTokenShort`) and one equal to the owner, queue or confirm token or to any other secret
  of the config, such as the trusted proxy's (`config.ErrMetricsTokenShared`) (SCENARIOS OB-47, OB-49).
- A route with `Auth: api.AuthRun` takes a worker's run token instead: the middleware only requires a non-empty
  bearer, and the handler checks it against the run inside the store transaction (see
  [worker contract](worker-contract.md)). The webhook-header 403 and the body cap apply as above.
- A route with `Auth: api.AuthWebhook` (only `POST /api/v1/webhooks/{name}`) takes no token and skips the
  webhook-header 403: the handler checks the delivery's signature instead ([intake](intake.md#webhooks)). The body
  cap applies.
- Every other route needs the owner (SCENARIOS UI-R06): GETs go through `readGuard`, commands through `guard`. A
  bearer that is present decides alone (valid: actor `owner`; wrong: 401). Without one, a valid session cookie
  (actor: its user) or the trusted proxy's user (PA-1) counts. A command from a session or proxy with a cross-site
  `Sec-Fetch-Site` is a 403. A route with `Auth: api.AuthPublic` has no guard: `health`, `whoami`, the static page and
  the `/auth/` routes.

## Web sign-in (SCENARIOS UI-R06)

`oidc` in fanin.yaml ([config](config.md)) enables it; without the block the routes answer 404 and only the bearer
and the proxy sign in.

| Route | Behaviour |
|---|---|
| `GET /auth/login?return=<path>` | PKCE S256, state and nonce in the `fanin_oidc` cookie (10 min, Path `/auth/`), 302 to the issuer. `return` must be a path on this host (single leading `/`, no `//`, backslash or control character); anything else becomes `/ui/` |
| `GET /auth/callback` | checks state and the id token (signature RS256/ES256 from the issuer's JWKS, `iss`, `aud`, `exp` with 30 s skew, `nonce`), then the allowed `sub` or verified `email`; sets `fanin_session` and 302s to `return`. 403 on a bad state, token or identity; 502 `provider_down` when the issuer or its token endpoint fails |
| `POST /auth/logout` | clears the cookie, 204 |

The session is a signed cookie, not a stored row: `fanin_session` holds user and expiry, sealed with HMAC-SHA256 under a
key derived from the owner token, so rotating the owner token ends every session. It lasts 30 days and is renewed
when more than an hour old. Sign-out clears the cookie only; there is no server-side revocation
([ADR 0008](adr/0008-web-ui-exposure-and-authentication.md)).

## Trusted proxy (SCENARIOS PA-1..PA-5)

`api.Config.TrustedProxy` (from `trusted_proxy` in `fanin.yaml`, off without it) lets a reverse proxy that
authenticates the user stand in for the owner token on owner routes. A command without an `Authorization` header is
accepted when both hold:

- the TCP peer (`RemoteAddr`) lies in one of the prefixes; `X-Forwarded-For` and `X-Real-IP` are never read;
- the configured user header is non-empty after trimming;
- with `SecretHeader`/`Secret` set (`trusted_proxy.secret_header` + `secret_env`), that header equals the secret
  (`crypto/subtle.ConstantTimeCompare`). A missing or wrong secret is a 401, logged as `api: trusted proxy secret
  refused` with the header name and `missing`/`wrong`, never the value (PA-6). `New` refuses one of the two alone.

The rest stays: a wrong bearer token is a 401 even with the header, a browser call whose `Sec-Fetch-Site` is present
and not `same-origin` is a 403 `forbidden` (no other site can ride the proxy's login), and webhook headers are a 403.
Run-token and webhook routes ignore the proxy. `New` refuses a block without prefixes or header, or with a prefix of
length 0 (`ErrBadTrustedProxy`).

The command's actor is the user from the header; with the owner token it is `owner` (`model.ActorOwner`). The guard
puts it into the request context (`model.WithActor`), and every event the command's transaction appends carries it
in `actor` ([store](store.md#transactions)).

## Route registry

A file adds its endpoints with `api.RegisterBuiltin(fn)` from `init`; `fn` calls `Registry.Add(api.Route{Pattern,
Handler})`. `api.RegisterBuiltins(reg)` applies every such function, and `api.New` serves the registry. Handlers get
the `*api.Server` (`Source()`, `Clock()`, `Logger()`, `Projects()`). Other strands add endpoints in their own files and touch
none of the existing ones.

## Endpoints

| Route | Answer |
|---|---|
| `GET /api/v1/health` | `wire.Health`: `{"status": "ok" or "degraded", "version", "problems" (why degraded: a database over its budget, OB-28), "forge_tokens": [{"forge", "env", "set"}]}`; `set` says whether the forge's `token_env` is non-empty in fanind's environment, never the value (HL-1) |
| `GET /api/v1/snapshot` | `wire.Snapshot`: open tasks, their runs, open questions, the go and cancel `confirmations` (the pending ones and, for 24 hours, the expired ones not dismissed or asked again, each as in `GET /api/v1/confirmations` with its `status`; UI-37, UT-4), active holds, project locks with `stale`, the newest event per project, the owner board per project (ST-2 sections plus `running`, `gating` with its gate `stage`, and `failed`; UI-7, UI-8) and the hosts ([ui](ui.md)), the projects (config order first, see [daemon](daemon.md)) and `project_info` per project (see below), the token totals `tokens` and the per-task `task_tokens` ([observability](observability.md#price-table-and-per-task-tokens-scenario-ob-9)), the build `version` and `commit`, `deploy` (running, merged and deployed commit, `deployed_at`, `behind`; DP-2; `pending`: the merged tasks no deploy has built, each with its commit and its `live_runs`; DP-16), `leases` (the activity leases in flight: project, task, kind, subject, taken and expiry time) and `drain` (`draining`, in either stage; `stage`: `verify_hold` or `draining`, absent when fanind does not drain, RP-53; the `verifying` runs; DP-6; `deploy` with `since` and `until` while a deploy drain holds, DP-19), `milestones` (the planned and open ones, always a list; MS-14), and `last_seq`. The snapshot is bounded (AC-6..AC-9, UI-R26): done tasks only within `?done_since=` (a Go duration, default 7 days) and at most 200, the rest counted in `done_omitted`; task `prompt` is empty (read `GET /api/v1/tasks/{id}`); the snapshot's deprecated `worker_decisions` is always empty (decisions are read with `GET /api/v1/decisions` and the task read, AC-9); a decision is no owner item (OA-99); its queries do not grow with the open tasks |
| `GET /metrics` | Prometheus text format, needs the metrics token or the owner (OB-47), see [observability](observability.md); `api.Config.Metrics` supplies the handler, without it the route is a 500 |
| `GET /ui/` | the embedded web UI, see [ui](ui.md); `GET /` redirects there |
| `GET /api/v1/events` | server-sent events, see below |
| `GET /api/v1/tasks/{id}/live` | server-sent screen of the task's running worker while the client stays; never stored, read-only, at most `api.live_viewers` at once; see [Live view](#live-view-scenarios-ac-20ac-23) |
| `GET /api/v1/whoami` | public; `wire.WhoAmI`: `proxy_user`, `user` (the signed-in session user), `oidc` (sign-in is configured) and `session` (the request carries a valid session); `{}` when none applies. The UI asks it to show the user and to tell an unconfigured sign-in from an expired session (PA-5, UI-R06) |
| `GET /api/v1/queue` | `wire.QueueView`: per configured project (config order) `paused`, `slots` of `max_parallel`, and `entries`: its queued tasks, the ready ones first in the exact order the scheduler's picker tries them (`sortPickOrder`: priority, open PR, milestone, owner task, overlap with an active PR, fix-lane order, rank, id) with `position` (1-based), `overlap`, `fix_lane`, `rank`, then the tasks that wait on an `after` (position 0). `wait` (nil when nothing holds the task back) is the `model.WaitingOf` verdict the scheduler records as `queue_waiting`: `kind` (`predecessor` with `blocked_by`, `slots_busy`, `project_paused`, `owner_question` for a task that needs the owner's answer, `active_pr`, `parked_ceiling`, `hold`, `fix_lane`, `duplicate`), `class`, `short`, `text`. The scheduler publishes it after each dispatch pass from the same ready list, open PRs and overlap cache `nextTask` reads, so the view cannot disagree with the picker; a project not yet published lists no entries; 500 without a scheduler (SCENARIOS CH-47) |
| `GET /api/v1/questions?project=&task=` | `wire.Questions`: the open owner questions, oldest first, narrowed by a configured project and a task id; an unknown project or malformed task is a 400 (AC-28) |
| `GET /api/v1/decisions?project=&state=&q=&before=&limit=` | `wire.Decisions`: one page of the decisions log, newest first (AC-35): `decisions`, `total` (the matches over every page) and `next_before` (the `before` of the next page, absent on the last). `project` and `state` (`open`, `pending`, `confirmed`, `overturned`, `void`) filter exactly, `q` matches the question, the chosen option and the task id without regard to case; `limit` is 1 to 200, default 50. A `state` that is no decision state, a `limit` outside the range and a `before` that is no cursor are a 400 naming the value and what is allowed. With `open=true` only the unsettled ones (`pending`, legacy `open`), unpaged. A decision carries `resolved_by` (`merge`, `task_end`, `migration`, empty for the owner), `pr`, `spec_path` and `spec_anchor` when known (SCENARIOS OA-42, OA-96, AC-35) |
| `POST /api/v1/decisions/{id}/confirm`, `POST /api/v1/decisions/confirm` | removed: always 410 `gone` with a message naming fanin-1063 and the overturn route; a decision is confirmed when its PR merges (SCENARIOS OA-56) |
| `POST /api/v1/decisions/{id}/overturn` | body `wire.OverturnRequest` (`text`); `wire.Ack` whose detail says whether the correction went to the running worker or names the follow-up task (always a follow-up for a confirmed decision, OA-96); 400 empty text, 404 unknown, 409 `conflict` when overturned, void or no follow-up queue, 502 `delivery_failed` (SCENARIOS OA-43, OA-44) |
| `POST /api/v1/runs/{id}/reserve` | run token; body `faninmcp.Reserve`, answer `faninmcp.ReserveAnswer`; 400 for a project without `reserve_numbers` or an unknown series, 503 for an unreadable base, see [worker contract](worker-contract.md#reserve) (SCENARIOS CH-52) |
| `POST /api/v1/runs/{id}/push` | run token; body `faninmcp.Push` (`branch`, optional `title`, `body`), answer `faninmcp.PushAnswer`; a `body` is also set on the run's PR that is already open (`updated: true`, RH-43); 401 wrong token, 403 a branch that is not the run's own or is the base, `main` or `master`, or a push guard tier that is not green (the message carries the outcome; fanind runs the tier before it delivers, and the run's branch must be checked out at one commit meanwhile), 503 `draining` in a drain, 409 a run that is not current, 502 `delivery_failed` for a failed delivery, never a success; 500 without `Config.Push`, see [remote hosts: Delivery](remote-hosts.md#delivery-fanin_push-rh-21-to-rh-25-rh-35-to-rh-37) (SCENARIOS RH-35 to RH-37) |
| `POST /api/v1/runs/{id}/decide` | run token; body `faninmcp.Decide`, answer `faninmcp.DecideAnswer`; 400 invalid or not routine, 409 for a high-impact task, see [worker contract](worker-contract.md#decide) (SCENARIOS OA-40, OA-41) |
| `GET /api/v1/wait?owner=&after=` | one `wire.Event`, see [owner](owner.md) |
| `GET /api/v1/tasks?project=&status=&limit=` | `wire.Tasks`: the open tasks, narrowed by a configured project and an open `status`, cut at `limit` (no default cut; over `wire.ListPageMax` clamped with a `notice`); an unknown value or a limit below 1 is a 400 naming key, value and valid options (AC-27) |
| `GET /api/v1/tasks/{id}/runs` | `wire.Runs`: the task's runs by number, never with report tokens; 404 unknown task (AC-24) |
| `GET /api/v1/runs/{id}` | `wire.Run`: one run without tail or progress, never its report token; 404 unknown (AC-25) |
| `GET /api/v1/events/log?after=&type=&task=&project=&limit=` | `wire.EventLog`: a JSON page of the event log in seq order, narrowed by event type, task and configured project; `limit` defaults to `wire.EventLogSize` (100), clamped to `wire.EventLogMax` (1000) with a `notice`; `next_cursor` is the seq to pass as `after` while more follow. `GET /api/v1/events` stays the stream (AC-29) |
| `GET /api/v1/tasks?state=&limit=&cursor=` | `wire.Tasks`: a page of the task history, see [Paged history](#paged-history) (AC-13) |
| `GET /api/v1/tasks/{id}` | `wire.TaskDetail`: one task, open or closed, see [Task read](#task-read) (UI-10) |
| `POST /api/v1/tasks` | body `wire.TaskRequest`; 201 `wire.Task`. 400 for a request that breaks an intake rule or has thin-task findings without `accept_warnings` (IN-26), 404 unknown project, 409 task ID exists. With `dry_run` it queues nothing and answers 200 `wire.TaskCheck` (IN-27), see [intake](intake.md) |
| `POST /api/v1/tasks/check` | queue tier; body `wire.TaskRequest`; 200 `wire.TaskCheck` (`warnings`, always a list; `lane`; `strict`): intake's dry run, nothing queued. Refusals as `POST /api/v1/tasks` (400, 404, 409), see [intake](intake.md#dry-run-and-repo-tree-scenarios-in-24-in-25) (SCENARIOS IN-24) |
| `PATCH /api/v1/tasks/{id}` | queue tier; body `wire.EditTaskRequest` (`task`, `title`, `model`, `priority`, `after`; an absent field keeps its value); `wire.EditedTask` (`task`, `fields`, `warnings`). 400 for a value that breaks an intake rule or a wait cycle, 403 `forbidden` for the queue token on a task it did not queue, 404 unknown, 409 `conflict` when the task is not queued or backlog or has a run, see [intake](intake.md#edit-a-queued-task-scenarios-in-7in-13) (SCENARIOS IN-7..IN-11) |
| `POST /api/v1/tasks/{id}/answer` | body `wire.AnswerRequest` (`answer`, optional `question_id`, `revision` and `note` for the next run, OA-100..OA-102: 400 for a blank note, 409 `no next run`); `wire.Ack`. 400 with the options, 404 no open question, 409 `stale` for an answer bound to a closed question or a past revision (SCENARIOS OA-9), 409 `conflict` for an answer without `question_id` when the task has several open questions (OA-53), 502 `delivery_failed` |
| `POST /api/v1/tasks/{id}/go` | owner tier; optional body `wire.GoRequest` (`origin`: `web`, `cli`, `mcp` or `api`, missing means `api`; `approves_now`), stored with the request and information only; unknown keys are ignored (UT-3). 400 `origin: "<value>" is not one of web, cli, mcp, api` or for a body that is no JSON, nothing stored. 202 `wire.Confirmation` (`id`, `action`, `task`, `expires_at`, `requested_at`, `requested_by`, `status`, `created`: false when an identical pending request was returned) and the event `confirmation_requested`: the task changes only when the confirm token approves it ([Confirmation](owner.md#confirmation-of-go-and-cancel), SCENARIOS OA-68). 409 `conflict` when the task is not in `gating`, 404 when unknown, 500 `internal` naming `owner_confirm_token_env` while no confirm token is configured, and nothing is stored (OA-73) |
| `POST /api/v1/tasks/{id}/cancel` | owner tier; optional body `wire.CancelRequest` (`reason`, `replacement`, `cascade`, and `origin`, `approves_now` as for go); 202 `wire.Confirmation` as for go, 400 for an unknown origin (UT-3). 409 `conflict` when the task is done, merged or canceled, or the replacement is unknown, dead, of another project or closes a wait cycle (OA-22), 404 when unknown, 400 on a body that is no JSON (SCENARIOS OA-8), 500 without a confirm token (OA-73) |
| `GET /api/v1/confirmations` | `wire.Confirmations`: the pending, unexpired confirmations, newest first (OA-68), each with `requested_at`, `requested_by` and `status` (UT-4); a cancel's entry carries its `reason`, `replacement` and `cascade`. Every served confirmation, here, in the snapshot and in the 202 answers, also carries `project`, `task_title`, `pr`, `title`, `effects`, `dependents` (`id`, `title`, `project`), `verb` and `danger` ([Confirmation](owner.md#confirmation-of-go-and-cancel), UT-16); 500 when a read they need fails |
| `GET /api/v1/confirmations/session` | owner tier (read guard); 200 `wire.ConfirmSession`: `unlocked`, and `until` (the cookie's expiry) only when unlocked. No cookie, a tampered or an expired one is `unlocked: false`. Sets and extends nothing; 500 without a configured confirm token (UT-17) |
| `POST /api/v1/confirmations/session` | owner tier (the web UI's session); body `wire.ConfirmSessionRequest` (`token`). The right confirm token sets the cookie `fanin_confirm` (HttpOnly, SameSite=Strict, `Secure` over HTTPS, path `/api/v1/confirmations`, `ConfirmSessionTTL` 8 h, payload issued and expiry signed with an HMAC key derived from the confirm token, never from the owner token) and answers `wire.Ack` with the expiry; the token is never echoed. 401 for a wrong or empty token and no cookie, 400 for a body that is no JSON, 500 without a configured confirm token. `POST /auth/logout` drops the cookie too (SCENARIOS OA-79) |
| `POST /api/v1/confirmations/{id}/approve` | confirm tier; `wire.Ack`. Checks the task again and runs the go or cancel in one transaction. 409 `conflict` for a confirmation that is closed (a second approve, OA-72), expired (OA-70, closed as `expired`) or whose task changed meanwhile (OA-71, closed as `denied`), 404 unknown id, 401 for any other token (OA-69); nothing is applied on a 409 |
| `POST /api/v1/confirmations/{id}/deny` | confirm tier; `wire.Ack`; closes the confirmation as `denied` and applies nothing. 409 for a closed or expired one, 404, 401 as approve |
| `POST /api/v1/tasks/{id}/resume` | optional body `wire.ReasonRequest` (`reason`, `note` for the next run: 400 when blank, 409 `no next run`); `wire.Ack`; 409 `conflict` when the task is not `paused`, `needs_owner` or `failed`, 404 when unknown, 400 on a body that is no JSON (SCENARIOS OA-11) |
| `POST /api/v1/tasks/{id}/release` | optional body `wire.ReleaseRequest` (`reason`, `drop_after`); `wire.Ack`; 409 `conflict` when the task is not queued, waits on no failed or canceled task, or `drop_after` is not one of them, 404 when unknown, 400 on a body that is no JSON (SCENARIOS OA-12) |
| `GET /api/v1/milestones?project=` | `wire.Milestones`: every milestone, optionally of one project, with progress and forecast (SCENARIOS MS-14, [milestone](milestone.md)) |
| `GET /api/v1/milestones/{id}` | `wire.MilestoneDetail`: the milestone and its tasks; 404 when unknown |
| `POST /api/v1/milestones` | body `wire.MilestoneRequest` (`project`, `title`, `goal`); 201 `wire.Milestone`; 409 `conflict` for a project without a `milestones` block or a missing title or goal (SCENARIOS MS-1) |
| `POST /api/v1/milestones/{id}/propose`, `/close` | optional body `wire.ReasonRequest`; `wire.Ack`; propose asks the start question, close writes the retrospective; 409 `conflict` for a refusal (a second open start question, a milestone not planned), 404 when unknown (SCENARIOS MS-3, MS-13) |
| `POST /api/v1/tasks/{id}/milestone` | body `wire.TaskMilestoneRequest` (`milestone`: an ID, `""` for none, absent for no change; `size`: `S`, `M` or `L`); `wire.Ack`; 409 `conflict` for a refusal, 404 when unknown (SCENARIOS MS-4, MS-12) |
| `POST /api/v1/holds/{id}/lift` | `wire.Ack`; 404 for no active hold |
| `POST /api/v1/holds/{id}/fix` | body `wire.CIHoldRequest` (only `fix`); `wire.Ack`; 404 for an unknown hold or task, 400 for a bad fix task (SCENARIOS MG-8) |
| `POST /api/v1/projects/{p}/holds/ci` | body `wire.CIHoldRequest` (`fix`, `reason`, `scope` base or branches, `prs`); `wire.Ack` whose detail names the new ci hold; 404 for an unknown project or task, 400 for a bad fix task or an unknown scope (SCENARIOS MG-8, FX-2) |
| `GET /api/v1/projects/{p}/paths?prefix=` | `wire.PathList` (`prefix`, `entries` of `path`, `dir`, `files`, `truncated`): one directory of a local project's repo tree, at most 50 entries; 404 unknown project, 409 `conflict` for a project on another host or a fanind without a file lister, 500 when the listing fails, see [intake](intake.md#dry-run-and-repo-tree-scenarios-in-24-in-25) (SCENARIOS IN-25) |
| `POST /api/v1/projects/{p}/verify/init` | optional body `wire.VerifyInitRequest` (`app`); 201 with the queued `wire.Task`; 409 `conflict` for a refusal (no `verify_run`, app mismatch, skill dir on base, paused project), 404 for an unknown project, 500 without `Config.VerifyInit` (SCENARIOS VF-23) |
| `GET /api/v1/settings` | `wire.Settings`: the global autonomy `policy` and `limits`, and per configured project the value with `own` (it has a setting of its own); 500 naming scope and key when a stored setting does not read (AU-23, AU-25) |
| `PUT /api/v1/settings/autonomy`, `PUT /api/v1/projects/{p}/autonomy`, `DELETE /api/v1/projects/{p}/autonomy` | owner token only; body `wire.AutonomyRequest` (only the keys it names change; 400 for an unknown key or policy, a limit below 1 or a body that names nothing); DELETE lets the project follow the global value; `wire.Ack`; 404 for a project outside the config ([autopilot](autopilot.md#owner-settings)) |
| `POST /api/v1/projects/{p}/pause`, `/resume` | `wire.Ack`; 404 for a project outside the config; `pause` takes an optional body `wire.PauseRequest` (`for`, a Go duration above zero: the project resumes by itself then, FP-13), 400 for a bad duration |
| `POST /api/v1/runs/{id}/report`, `/progress`, `/usage` | run token; `wire.Ack`, see [worker contract](worker-contract.md); a report identical to the run's recorded result is 200 with `status` `unchanged` (`wire.StatusUnchanged`) and records nothing (SCENARIOS WD-18) |
| `POST /api/v1/tasks/{id}/scope` | body `wire.ScopeRequest` (`add`: globs, `reason` optional); `wire.Ack`; 400 on no globs, an invalid glob or a body that is no JSON, 404 when unknown, 409 when the task is finished (SCENARIOS SC-3) |
| `POST /api/v1/tasks/{id}/move` | body `wire.MoveRequest` (`place`: `before`, `after`, `top` or `bottom`; `ref` for the first two); `wire.Ack`; 409 `conflict` when the task or `ref` is not queued or paused or lies in another project, 404 when unknown, 400 on a bad placement, a move relative to itself or a body that is no JSON (SCENARIOS OA-55) |
| `POST /api/v1/projects/{p}/queue/batch` | body `wire.QueueBatchRequest` (`ops`: each `task` plus `priority` and/or `place` with `ref` as in `/move`, priority first; optional `revision`); `wire.QueueBatchResult` (`status`, `revision`: the project's queue revision after the batch, `undo`: the inverse batch with that `revision`). One store transaction, all ops or none, one `task_prioritized` or `task_moved` per op; a chain moves as one block (its head, then each kid `after` the one before; kids across the fix lane's edge are left out). A batch also takes the places `rank-top` and `rank-after` (with `ref`), which set the rank only, never the fix lane; `/move` refuses them with 400. 409 `stale` when `revision` is set and the queue changed since, 409 `conflict` when a task is not in the queue or lies in another project, 404 for an unknown task or project, 400 for no ops, more than `model.MaxQueueBatchOps` (200), an op with neither priority nor place, a bad placement or priority, or a body that is no JSON (SCENARIOS OA-61, OA-62) |
| `POST /api/v1/tasks/{id}/priority` | body `wire.PriorityRequest` (`priority`: `high`, `normal` or `low`; the Queue view's one-click button offers `high` and `normal`, its Queue… bar also `low`); `wire.Ack`; 409 `conflict` when the task is not queued, 404 when unknown, 400 on an unknown priority or a body that is no JSON (SCENARIOS OA-20) |
| `POST /api/v1/tasks/{id}/lane` | body `wire.LaneRequest` (`lane`: a lane of the task's `serial_parallel: lanes` project); `wire.Ack` (`lane <name>`); logs `task_edited` with `edited: lane <old> -> <new>`; 409 `conflict` when the task is not queued, 404 when unknown, 400 for a lane the project does not have, a project without lanes or a body that is no JSON (SCENARIOS CH-66). `wire.TaskRequest.lane` names the lane at intake, `wire.Task.lane` and `wire.QueueEntry.lane` carry it, and `project_info` gives `lanes` and `default_lane` (SCENARIOS CH-64, CH-65, CH-68) |
| `POST /api/v1/tasks/{id}/expedite` | body `wire.ReasonRequest` (`reason`, required); `wire.Ack`; 409 `conflict` when the task is not queued or paused (a full lane queues it, CH-21), 404 when unknown, 400 without a reason or on a body that is no JSON (SCENARIOS OA-32) |
| `POST /api/v1/tasks/{id}/expedite` with `now` | `wire.ReasonRequest.now` also starts the task at the next dispatch pass, ahead of every queued task, past the serial rule and a full fix lane (sched CH-63); the ack `detail` is `in the fix lane, starts now`; a duplicate match sets no start now. The snapshot task carries `start_now` until the task leaves queued (SCENARIOS OA-95) |
| `POST /api/v1/tasks/{id}/expedite` with `force` | `wire.ReasonRequest.force` enters the lane although an open lane task fixes the same cause; without it a match answers 200 with a `wire.Ack` whose `detail` names the open task (`duplicate of fix task <id>: ...`) and the task stays queued with `duplicate_of` (`wire.Task.duplicate_of`); `wire.TaskRequest.force` does the same for `fix_for` on `POST /api/v1/tasks` (SCENARIOS CH-39) |
| `POST /api/v1/tasks/{id}/promote` | optional body `wire.ReasonRequest`; `wire.Ack`; moves a backlog task to queued; 409 `conflict` when the task is not in the backlog, 404 when unknown (SCENARIOS CH-14) |
| `POST /api/v1/tasks/{id}/repair` | no body; `wire.Ack` (`repaired: <repair>`); runs the repair the open undriven episode names and ends it; 409 `conflict` when the task has a driver again or no episode is open, the message naming why; 404 when unknown; starts work, so 503 in a drain (SCENARIOS WD-31) |
| `POST /api/v1/tasks/{id}/drop` | optional body `wire.ReasonRequest`; `wire.Ack`; cancels a backlog task; 409 `conflict` when it is not in the backlog, 404 when unknown (SCENARIOS CH-15) |
| `POST /api/v1/drain/cancel` | `wire.Ack`; ends the drain `POST /api/v1/drain` started, in either stage, so activities, spawns and the work-starting routes run again; a no-op 200 (`not draining; nothing to cancel`) when fanind does not drain; 409 `conflict` during a stop; 500 without `Config.Drain` (SCENARIOS DP-13) |
| `GET /api/v1/deploy/main` | read; `wire.DeployMain` `{project, head, title, ci, failing, deployed, behind}`: the head of the self-deploy project's base branch, `ci` `green` (every newest check passed or was skipped, one passed), `red` (`failing` names the failed checks), `pending` (a check runs or was cancelled) or `unknown` (no check reported); `behind` is true when the deployed commit is not `head`. 404 `not_found` without `self_deploy`; 502 `delivery_failed` when the forge cannot be read, never a verdict (SCENARIOS DP-20) |
| `POST /api/v1/deploy/drain` | owner; body `wire.DeployDrainRequest` `{for}`; `wire.Ack` `deploy drain until <RFC 3339>`; a stored drain with a deadline: no worker spawn, auto answer or auto resume until it expires; 400 `bad_request` for a duration not above zero (SCENARIOS DP-17, DP-19) |
| `POST /api/v1/drain` | `wire.Ack`; fanind drains without stopping. While a verify run is in flight it first holds new ones only: `verify` and `/push` answer 503 `draining`, all other work goes on, and the snapshot's `drain.stage` is `verify_hold`. Once the last one ended, or at once without one, the stage is `draining`: no new activity or spawn, and the routes marked `Route.StartsWork` (`POST /api/v1/tasks`, task `go`, `resume`, `promote`, `repair`, project `resume`, `verify/init`) and `POST /api/v1/runs/{id}/verify` and `/push` answer 503 `draining` until fanind restarts; a second call is a no-op 200; 500 without `Config.Drain` (SCENARIOS RP-20, RP-53, DP-7) |
| `POST /api/v1/config/reload` | `wire.Ack` whose detail lists the changed keys by class; 400 `bad_request` for a config the validator refuses, 409 `conflict` for one the scheduler or a consumer refuses (live tasks, a restart needed), 500 without `Config.Reload` or for a reload applied but not recorded ([config](config.md#runtime-reload), SCENARIOS CR-1 to CR-5, CR-10) |
| `POST /api/v1/webhooks/{name}` | signature, no token; `wire.WebhookResult` `{outcome, task}`: 201 `queued`, 200 `duplicate` or `ignored`, 202 `deploying` or `head_seen` (a branch push handed to the scheduler). 401 bad signature (nothing queued), 404 unknown webhook, 400 unreadable payload, 503 `busy` release queue, 413 too large |

The owner routes answer 500 when the server has no `Config.Owner`, the milestone routes when it has no `Config.Milestones`, the decision routes when it has no `Config.Decisions`, `POST /api/v1/runs/{id}/decide` when it has no `Config.Decide`, `POST /api/v1/tasks` when it has no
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
| `model` | the task's effective model: the chosen one once a run started, else owner, project, picked | no model |
| `model_rule` | the rule that chose `model` (`owner`, `flag`, `label:x`, `path:glob`, `shape:x`, `project`, `picked`, `default`, `none`; MC-5); `labels` and `upgrade` are the rule inputs | before the first run |

Every one is `omitempty`: an unknown host, kind or project gives an empty field, never an error. `Config.Kinds`
resolves `kind` and `runtime`; without it both stay empty.

## Project info

`wire.Snapshot.project_info` has one `wire.ProjectInfo` per name in `projects`, in the same order, so the CLI, TUI
and web UI read a project's facts and colour instead of each deriving them (UI-6). `projects` stays for older clients.

| Field | Source | Empty when |
|---|---|---|
| `name` | the project name | never |
| `slots_used`, `active_prs`, `parked_prs` | the store: runs in `starting`, `working` or `stalled` of tasks that are not waiting on the owner, gating or in post_merge; PRs by class (CH-12) | never |
| `state_budgets` | `worker_max_wall` (running) and `review_timeout` (gating, post_merge), in seconds; absent when none is set | the UI marks a task `over` its budget (UI-R27); a task's `state_since` is when it entered its state (OB-37) |
| `host`, `forge`, `worker_kind`, `max_parallel` | `projects/<name>.yaml` with defaults applied | `error` is set |
| `runtime` | `runtime` of `worker_kind` in `worker-kinds.yaml` | the kind has no entry, or `error` is set |
| `models` | `models` of `worker_kind` in `worker-kinds.yaml`, in config order; the New task form's model list (UI-R60) | the kind lists none or has no entry, or `error` is set |
| `paused` | a row in `project_pauses`: a pause requested, or one a worker start consumed, until `project_resumed` | never; `false` when not paused |
| `paused_since`, `resume_at` | `requested_at` and `resume_at` of that row; `resume_at` is absent for a pause without an end (FP-16) | absent when not paused |
| `color` | the `color` override, else `PALETTE[fnv1a32(name) % 8]` (UI-4) | never |
| `color_source` | `override` when the project file sets `color`, else `derived` | never |
| `error` | why the project's config could not be read, e.g. it left the config | the config was read |

A project whose config cannot be read keeps its entry with `error`, the derived colour and its pause flag; the
snapshot still answers 200. An unreadable pause table is a store error: the snapshot answers 500, as for every other
store read. `Config.ProjectInfo` resolves the config part; without it each entry carries only `name`, `paused` and
the derived colour.

## Host

`wire.Host` is one worker host of `snapshot.hosts` ([ui](ui.md)). The fleet (`api.Config.Fleet`) names the hosts
and their workers; the daemon adds the load from the config and the store, so no client does the arithmetic
(UI-9):

| Field | Source | Empty when |
|---|---|---|
| `capacity` | the sum of `max_parallel` of the projects whose `host` is this host (`api.Config.Placement`) | 0 for a host without projects |
| `used` | the unfinished runs of open tasks whose stored worker host (`runs.host`) is this host | 0 when none runs there |
| `projects` | the names of those projects, in config order | an empty list, never null |
| `reachable` | the fleet read the host (`warning` is empty) | false while the host does not answer |
| `last_seen` | the later of the fleet's own `last_seen` and the daemon's last snapshot that read the host | the host was never read since the daemon started |
| `state` | the health probe of a remote worker host: `up`, `tunnel_down`, `unreachable` or `version_mismatch` ([remote hosts](remote-hosts.md#health-rh-28-to-rh-31), RH-30) | the daemon does not probe the host |
| `state_cause` | why the probe finds the host not `up` | the host is `up` or not probed |
| `state_note` | `other build <version>` of an `up` host whose build is not `fanind`'s (RH-42) | the host is not `up`, runs the same build or is not probed |
| `state_since` | when `state` last changed | the host is not probed |

### Host load

`host.load` (`wire.HostLoad`) is the keeper's own view of a worker host ([placement](placement.md), UI-38 to UI-41). It
is absent while `placement.load` is `off`, so the snapshot of an `off` daemon is as before. `api.Config.HostLoads` asks
the keeper for each host by name; a host the keeper has no entry for gets state `unknown`, never an error. A client prints
the block and judges nothing.

| Field | Meaning |
|---|---|
| `state` | `room`, `full` or `unknown`; `unknown` is never room. A client that does not know a value shows no reading |
| `mode` | the mode in force, `observe` or `enforce`. In `observe` the held tasks are those it would hold, in `enforce` those it holds |
| `measure` | what decided the state: `workers`, `disk`, `memory`, `load`, `swap` or `reading`; absent for `room` |
| `sentence` | the state in words with its value and limit: `Has room`, `Full: load 3.1 per core, limit 1.0`, `No reading: <reason>` |
| `load_per_core`, `memory_available_bytes`, `memory_available_percent`, `disk_free_bytes` | `{value, limit}` as the judge sees them, with the settling charge; one the reading lacks, or any while the reading is older than 90 s, is absent |
| `workers` | `{value: live workers, limit: max_workers}` |
| `reading_age_seconds` | the age of the last reading; absent before the first |
| `settling` | the starts still charged on top of the reading (3 min each) |
| `held_tasks`, `held_since` | the ids the host holds, an empty list for none, and when the oldest was first held |

The keeper lists a task as held while the judge holds it and it is asked again within one settling time (3 min); a task
it admits, or asks for another host, leaves the list. A host with state `room` lists none. `project_info[].rank` is `top` for a top-ranked project and absent for a normal one.

- An unreachable host keeps `capacity`, `used` and `projects`: they come from the config and the store, not from
  the host. Only `workers` is empty.
- A probed host whose `state` is not `up` lists its live runs in `workers` with status `unknown` (RH-31).
- `used` counts where a run lives, not where its project lives now: a project moved to another host frees its old
  host's slots only when its runs there end. `used` can therefore exceed `capacity`; a client clamps its bar and
  never divides by a `capacity` of 0.
- A host the fleet does not list is not shown, even when a project names it.

### Host idle

`host.idle` (`wire.HostIdle`) is set while the host has had free places for 15 minutes with queued work waiting that
may run there ([placement](placement.md#the-idle-watch), LD-22), in every mode of `placement.load`; it is absent
otherwise. `api.Config.HostIdle` asks the keeper for each host by name, beside `HostLoads`, because the load block is
absent while `placement.load` is `off` and the idle block is not. A client prints `sentence` and judges nothing.

| Field | Meaning |
|---|---|
| `since` | when the free places and the waiting work began |
| `free` | `max_workers` less the runs on the host that hold a slot |
| `waiting` | the queued tasks of the `loop: fanin` projects that list the host and may run there |
| `kind` | the wait kind of the cause that holds the most of them back; `ready` when nothing holds them |
| `task` | the root task of that wait; absent without one |
| `project` | the project of the root when it is another one, else that of the cause's first waiting task |
| `sentence` | the state in one sentence, e.g. `Host far: 3 of 4 places free for 15 min while 5 tasks wait. 4 stand behind t-1, which is running.` |

## Task read

`GET /api/v1/tasks/{id}` answers `wire.TaskDetail` for one task in any state, so a link to a done task keeps working
(UI-10). A task archived out of the live store is read from its archive line through `Config.Archive` with the same
reads, so its detail is the same as before; a damaged archive is a 500 `internal`, never a 404 (OB-41,
[store](store.md#archive)):

| Field | Content |
|---|---|
| `task` | `wire.Task` |
| `runs` | every run by number, as in the snapshot plus `tail`, the worker's pane tail at its latest stop |
| `questions` | every question of the task, oldest first, open or answered; an answered one carries `answer`, `answered_at` and `answered_by` (`owner`, `pane` for an answer typed in the worker's pane, `fanin` for a close fanin made itself; empty for rows answered before migration 0021) |
| `verdicts` | every `gate_verdict` event of the task, oldest first |
| `events` | the newest `wire.DetailEvents` (50) events of the task, oldest first (AC-14) |
| `events_truncated` | true when older events were left out |
| `events_next_cursor` | the cursor of `GET /api/v1/tasks/{id}/events` after the newest event shown; absent when the task has none |
| `edits` | every edit of the task, oldest first: `seq`, `at`, `actor`, `fields` and `before` (`title`, `text`, `model`, `priority`, `after`) (IN-7) |

- Each run of a task read carries `progress`, its progress record (OB-15): `at` and `note` of its newest note,
  `verify_step`, `failed_step` and `verify_outcome`, `notes` (the count) and `recent` (the newest
  `store.ProgressNotesKept` notes, oldest first); a run without a note since the record has none, and its notes are
  `progress` events. The snapshot never carries it.
- The snapshot never carries `tail` (size). The task read keeps the last `api.MaxTailBytes` (16 KiB) of each tail,
  cut at a line start where one is in reach, and sets `tail_truncated`. The tail is read from `tail.txt` in the
  run's directory below `RunsDir` (SQ-41), so the API and the run directories share a host; without `RunsDir`, or
  with an unreadable file, the tail is empty, the error is logged and the rest of the task answers.
- An id that is longer than `api.MaxTaskIDBytes` (256), is no valid UTF-8, or holds whitespace or a control
  character is a 400 `bad_request`; an unknown id is a 404 `not_found`.
- Any unreadable store answer is a 500 `internal` with only the error body, never part of the task.
- Lists are `[]`, never `null`: a task without runs answers `"runs": []`.

## Waiting reasons (SCENARIOS UI-R15)

`wire.Task.waiting` (omitted when nothing holds the task back) is `{kind, short, text, root?}` for a queued task.
`kind` is `predecessor`, `owner_question`, `project_paused`, `active_pr`, `parked_ceiling`, `hold`, `fix_lane`, `duplicate` (CH-39) or
`slots_busy`, checked in that order; also `model_quota`, `host` (no host takes the task and one is not `up`, RH-31) and `host_full` (no host takes it for
other reasons, LD-17); the last two come from the scheduler's published queue. `fanin why` answers
both with the code `timer`: a new code would break the closed set of the contract. `short` is the line of a row, `text` the full sentence, `root` the task a chain
member finally waits for (its `text` names the root's own reason). `wire.ProjectInfo.why_nothing` is one line when the
project has ready tasks, none of them startable and no worker; it is empty otherwise. Both are derived in
`model.WaitingOf` and `model.WhyNothingStarts` from the same rules the scheduler applies (`Admit`, `Evaluate`, the
fix lane, the slots), never in a client.

For a wait on a task of another project, `text`, `kind`'s class and `root` come from that task and its project, built
like the scheduler's ([sentences](cross-project.md#sentences), XP-19). The facts are the snapshot's own. A task it does
not hold (done before `done_since`, canceled, failed or archived) is read with `TaskRef`, and the hook outcome behind a
replaced verified wait is read too. An unreadable read fails the request (XP-19b); a wait whose chain has no end (a
missing task, a loop, more than 16 replacements) is not one on another project and keeps the answer. Where such a chain
is behind the other project's task, that task reads as in the queue (XP-19c).

## Owner lists of the board (SCENARIOS BR-21)

`board.waiting` and `board.ready` are what the owner acts on. For a gating task `model.AwaitsOwner`
([admission](sched-admission.md#whoever-waits-for-the-owner-holds-only-its-own-files-ch-110-to-ch-114-ch-116)) is the
one rule for "the next step is the owner's". `buildBoard` asks it for every gating task of every project, from the
task's own events (the newest `gate_verdict`, `owner_go`, `go_carried`, `go_ended` and `task_resumed`) and its open
`gated` question with the head it was asked for. A task the rule names is on exactly one of the two lists:

- `ready` when its verdict is ready for the go and is the gate's current one. `gate_verdict.ready` of the entry is
  true and `gate_verdict.head` is the head the go is for; `fanin overview` adds `give the go for head <head>` to its
  line. A PR whose go ended (`go_ended`) or was dropped by a resume after it is listed again.
- `waiting` otherwise, with a `reason` that says what the owner does: `give the go for head <head>: the PR changes a
  guarded path` for a red `guarded_path` verdict, and `answer question <id>` with `question_id` for a green verdict
  that is not ready and has an open go question for its head. A verdict the gate has since left behind (UI-31) lists
  its task here too, with `give the go for head <head>` naming the verdict's head, for as long as admission counts the
  holder as waiting for the owner.

A gating task the rule does not name is on neither list and stays under `gating` only: pending CI, a running review or
fix, a green verdict that merges by itself (also while a hold stops the merge), a go question for an older head, and a
given or carried go that stands.

- A PR that is ready for the go stays under `ready` while a hold stops merges: the go is still the owner's. Admission
  keeps the place of such a holder (CH-110), so a task behind it waits as planned.
- A ready verdict newer than its newest go, given (`owner_go`) or carried (`go_carried`), is `ready` again when that
  go names no head (UI-7): such a go cannot be shown to be for the verdict's head. A go that names the verdict's
  head stands, whichever of the two is newer; so a carried go for the head stands after a given go without one.
- `needs_owner`, `paused` and `failed` tasks are under `waiting` as before, with their open question or, without
  one, the detail of their stop as `reason`; the owner answers or resumes.
- Failure paths: the events and the go question of a gating task are read per task, and a read that fails is a 500
  whose error names the task, never a task missing from the lists. A verdict detail that does not parse lists the
  task under `waiting` as `unparsed` ([below](#gate-verdict-and-pr-link)); it does not fail the answer. The batch
  read of the go events that marks the holders for the waiting reasons (`markOwnerWaits`) stays logged when it fails
  and keeps every holder's place (CH-110); the board's own read of the same events then decides the lists.

In a `serial_parallel` project, a queued task behind the reservation of a holder that waits for the owner (CH-112),
or behind any holder the rule names, has `wait_kind` `stuck` on the board and in `waiting`, and `wait_on` names the
holder's PR. Behind a holder whose go stands it stays `planned`. In a project without `serial_parallel` the holders
are not marked (`markOwnerWaits`), so a task behind a PR that waits for the go stays `planned` there, while the board
still lists that PR under `ready` or `waiting`.

## Gate verdict and PR link

`wire.Task` (snapshot `tasks`, `GET /api/v1/tasks`) `wire.BoardReady` and `wire.BoardGate` carry the task's latest gate verdict as
`gate_verdict` and its PR link as `pr_url` (UI-11). Both are `omitempty` on a task without a `gate_verdict` event.

- `gate_verdict` is `wire.GateVerdict`: `gate`, `state`, `ready`, `pr`, `head`, `summary`, `reviewer` and `at`, read
  by `model.ParseGateVerdict` from the event ([gate](gate.md#verdict-record-scenarios-ui-11)), old ready lines
  included.
- A detail that does not parse is never an error of the answer: `state` is `unparsed`, `summary` the raw detail,
  `at` the event's time, and the error is logged once per event (`task_id`, `project`, `seq`). The board lists
  such a task under `waiting`, never under `ready`.
- `pr_url` comes from `Config.PRLinks(project, repo, pr)`. fanind builds it from `forges.yaml` with
  `forge.PRURL`: `<url>/<repo>/pull/<n>` for GitHub (`url` defaults to `https://github.com`) and
  `<url>/<repo>/pulls/<n>` for Gitea. A forge without a base URL, an unknown project or forge, a verdict without
  a repo (old lines, no gate reader) or no `PRLinks` leaves it empty.
- A verdict and its attention belong to one head (UI-31). When the task's newest `gate_started` event is newer than
  its newest verdict and names another head (detail `#<pr> at <sha>`), the snapshot and the board show no verdict,
  no attention and no `ready` entry of the old head, and `GET /api/v1/tasks/{id}/why` says the gate runs on the new
  head and the verdict of the old one is old. A verdict with an empty head counts as not current once a gate start
  is known (fail closed); a gate start without a head, or none at all, leaves the verdict standing.
- A task with a PR (`pr`) carries `pr_url` in the snapshot and the task read even without a verdict (UI-30): the
  project's forge link of that PR number. A verdict's link wins.
- The task read of a fix task of a red base branch carries `fix_origin` (UI-30): `pr` and `pr_url` (when the red head's
  headline names a PR), `head` (the commit that went red) and `detail`, the recorded `fix_origin` event's sentence.
- The task read (`GET /api/v1/tasks/{id}`) also carries `forge_links` and `known_shas` (UI-29): `forge_links` holds the
  prefixes `pr`, `commit`, `branch` and `run` built by `forge.NewLinks` (GitHub `pull/`, `tree/`; Gitea `pulls/`,
  `src/branch/`; both `commit/` and `actions/runs/`), from `Config.ForgeLinks(project, repo)`; the repo is the newest
  verdict's, else read once from the checkout's `origin`. `known_shas` are the heads of the task's verdicts. A project
  without a forge URL or repo has neither. The UI only appends a value to a prefix.
- `wire.Event.detail` of a `gate_verdict` event (stream, `wait`, `latest`) is `GateVerdict.Line()`, the text it had
  before UI-11; a detail that does not parse is passed on as it is.

## Verify read views (SCENARIOS VU-10 to VU-18)

Read auth, read-only; [verify](verify.md#read-views) defines the rules. Each answers `configured: false` with a
`message` for a project without `verify_run`, 404 for an unknown project, task or feature, and 500 when git, the skill
or the store cannot be read (and without `Config.VerifyViews`).

- `GET /api/v1/projects/{p}/verify` is `wire.VerifyProject`: `skill`, `base`, `base_sha`, `features` (each
  `wire.VerifyFeature`: `name`, `file`, `paths`, `sub_features`, `user_path`, `gotchas`, `last` with verdict, head, run
  and date or null), `gaps` (`never_verified`, `unmapped` at most 200, `unmapped_total`) and `last_run`.
- `GET /api/v1/tasks/{id}/verify` is `wire.VerifyTask`: `state` (`never_verified` or `verified`), the newest `run`,
  `pr`, `head`, `verdict`, `mode`, `map_source`, `touched`, `driven`, `reasons` and `evidence` (`swept`, `files`).
- `GET /api/v1/projects/{p}/verify/features/{name}/history?limit=N` is `wire.VerifyHistory`: the newest N runs (default
  20, 1 to 200, else 400) each with `regression`, and `regression` of the newest driven run.
- `GET /api/v1/verify/runs/{run}/evidence/{name}` serves one manifest-listed file, `?attempt=<n>` names the attempt
  (the task view's `url` carries it). Traversal, an unlisted file or a symlink is 404, a removed directory 404
  "evidence swept", a size or sha256 mismatch 500, a type outside the allow-list 415. `Content-Type` follows the kind
  (`text/plain` for a terminal capture) with `X-Content-Type-Options: nosniff`.
- `snapshot.board[].verify` is `wire.BoardVerify` (`failing` features, `last` run); absent without `verify_run`.

## Verify evidence (SCENARIOS VF-37, VF-38)

Owner auth only. fanind reads `runs/<run>/evidence/<attempt>/` (and the legacy `runs/<run>/evidence/`, attempt 0)
below the store directory (`Config.RunsDir`; without it both
routes answer 500); [verify](verify.md#evidence) defines the layout.

- `GET /api/v1/tasks/{id}/evidence` is `wire.EvidenceList`: `task_id`, `current_head` (the task's latest gate verdict
  head) and `runs`, one entry per verify attempt, newest run and attempt first (VF-49). Each `wire.EvidenceRun` has
  `run`, `number`, `attempt` (omitted for 0), `head` (from the manifest), `verdict`
  and `reasons` (from `verify.json`), `stale` (the head is not the current head; false without a current head),
  `files` and `error`. A file has `name`, `kind`, `feature`, `bytes`, `sha256`, `content_type` and `url`. A run
  without a manifest is left out; an unreadable manifest or `verify.json` keeps the run with `error` naming it.
  An unknown task is 404.
- `GET /api/v1/tasks/{id}/evidence/{run}/{name}` serves one file. `name` is one path segment, so send a `/` in it as
  `%2F`. `?attempt=<n>` names the attempt (the list's `url` carries it); without it the legacy directory is read, a
  value that is no attempt number is 400 and a missing attempt 404. The run must belong to the task; the name is looked up in the manifest by exact match and is never joined
  from the request. A name the manifest does not list, a local-path escape or a symlink is 404; an extension outside
  png, jpg, jpeg, txt, log and json is 415; a file over `MaxEvidenceFileBytes` (8 MiB) is 413 `too_large`. The file
  is read through `os.Root`, so no symlink leaves the run directory. The answer carries `Content-Disposition: inline`,
  `X-Content-Type-Options: nosniff` and `Content-Security-Policy: sandbox`.
- The forge never gets evidence: the `fanin/verify` status has the generic description and a link to fanin (VF-39).

- Behaviour change (fanin-509): `events` held the whole log before; a long-lived task's read grew without bound. A
  client that needs older events pages them with `GET /api/v1/tasks/{id}/events` from the start.

## Paged history

The history reads page with a keyset cursor (SCENARIOS AC-13..AC-17):

- `GET /api/v1/tasks?state=done|failed|canceled[&project=P]` lists the tasks in that state newest first by
  `(finished_at, id)`, where `finished_at` is when the task entered the state (`state_since`, index
  `tasks_state_finished`). Without `state` the route lists the open tasks, unpaged unless `limit` cuts them (AC-27).
- `GET /api/v1/tasks/{id}/events` with `Accept: application/json` (and not `text/event-stream`) answers
  `wire.TaskEvents`, the task's events oldest first by `seq`; `after=<seq>` starts after that event instead of a
  `cursor` (both is a 400, AC-26). Any other `Accept` keeps the event stream below; the
  JSON page takes no stream slot. An unknown task is a 404.
- `limit` defaults to `wire.ListPageSize` (50); one over `wire.ListPageMax` (200) is clamped, and the answer says so
  in `limit` and `notice`. `next_cursor` is set while more rows follow; pass it back unchanged as `cursor`. A cursor
  is base64url JSON of the last row's position (`(finished_at, id)` or `seq`) and its listing; it is opaque to
  clients.
- A malformed `state`, `limit` (no number, below 1) or `cursor` (no base64, no cursor, one of the other listing),
  and `cursor` on `GET /api/v1/tasks` without `state`, are a 400 `bad_request` naming the parameter. An
  unreadable store is a 500 `internal`, never a short page.
- The CLI pages through both: `fanin task list --state done [--project P] [--limit N]` and
  `fanin task events <id> [--limit N]` follow `next_cursor` with pages of `--limit` rows and print every row.

## Event stream

- `GET /api/v1/events?after=<seq>` (or the `Last-Event-ID` header; the header wins, as it is the browser's own
  reconnect cursor, UI-R08) streams the event log from the event after `seq`, then each new one. `?task=<id>` (or
  `GET /api/v1/tasks/{id}/events`) sends only that task's events. No cursor means the log from the start, a page at a time. A bad cursor or
  `limit` is a 400.
- A replay is paged (UI-R09): `?limit=N` (default `wire.EventPageSize` = 500, at most `wire.EventPageMax` = 2000)
  caps the events it sends. When more are waiting, the stream sends `event: page`, `id: <last seq>`,
  `data: {"next": <last seq>}` (`wire.EventPage`) with `retry: 100` and closes; the client reopens with
  `after=<next>`. A replay that fits stays open for new events. The Go client (`client.Events`) and the web UI's
  task history follow the pages themselves.
- One SSE event per log entry: `id: <seq>`, `event: <type>` (a `model.EventType`) and `data:` the `wire.Event` JSON.
- The handler takes `Store.Changed()` before it reads, then waits on that channel, the request context and a
  keep-alive timer; nothing polls. `Store.Changed` closes after each committed `Transition` that changed a row.
- The snapshot answers with `ETag: "<last event seq>-<config generation>-<body hash>"` and `Cache-Control: no-cache`;
  a matching `If-None-Match` gets 304 without a body (AC-18). The server keeps the last built snapshot, one entry,
  keyed by the last event sequence, `Store.WriteCount` (every committed write except a `Transition` that changed no
  row, so a lock or lease without an event counts), the config generation (`api.Config.ConfigGeneration`, `config.Live.Generation`: one per reload), the done
  window, the in-memory drain and limits and the self-deploy record file. A request with the same key inside
  `api.SnapshotCacheMaxAge` (10 s) is answered from it without building: 304 to a matching tag, else the cached body.
  Past the max age it is built again, so the hosts and the clock-derived values show within 10 s; an unchanged body
  keeps its tag. Runs and nudge counts are batch reads. There is at most one build per key in flight (AC-39): a
  request for that key waits for it, or until its own context ends, and takes its result. The build does not end when
  the request that started it goes away. A failed build answers every waiter 500 and caches nothing; the next request
  builds again. The entry also keeps the facts it was built from: `GET /api/v1/tasks/{id}/why` uses them while its key
  (default done window) matches and the entry is inside the max age, else it reads them itself and caches nothing; a
  gating task's `why` shapes its snapshot once from them (AC-38).
  `application/json` answers are gzipped when the client accepts it; the event stream never is. Embedded static files
  carry an `ETag` from the commit and the file hash. `http.Server.IdleTimeout` is `cmd/fanind` `IdleTimeout` (2 min).
  (UI-R08)
- The open task list (`GET /api/v1/tasks` without an ended `state`) reads the newest `gate_verdict` and `triaged`
  event of all listed tasks, one query per type, and no other event (AC-37).

- The stream answers with `Cache-Control: no-cache` and `X-Accel-Buffering: no`, so a buffering reverse proxy passes
  each event on at once. An idle stream gets `event: heartbeat` with an empty `data:` line every
  `api.KeepAliveEvery` (25 s, from the injected clock); EventSource sees it, the Go client skips it (AC-19).
- The snapshot's `stream` (`wire.Stream`) names `heartbeat_ms`, `heartbeat_event`, every `event_types` the stream
  sends (`model.AllEventTypes`) and the `refresh_types` after which the snapshot reads differently (all but
  `api.QuietEventTypes`: `progress`, `token_usage`). The web UI subscribes from these lists and keeps none of its own
  (AC-19, UI-R28).

### Stream bounds (SCENARIOS AC-10..AC-12)

- The SSE routes (`/api/v1/events`, `/api/v1/tasks/{id}/events`) and `GET /api/v1/wait` share one counting semaphore
  of `api.max_streams` slots (default 32), taken after the token check. Over the cap the answer is 503 `busy` with
  `Retry-After: 5` and a message naming `api.max_streams`. `fanin_api_streams_open` is the slots held,
  `fanin_api_streams_refused_total` the refusals ([observability](observability.md)).
- Before every write and flush the handler's writer sets
  `http.NewResponseController(w).SetWriteDeadline(now + api.stream_write_timeout)` (default 30 s). `now` comes from
  `Config.DeadlineClock`: nil, as in fanind, means `clock.Real`, since the connection compares the deadline to the
  wall clock; tests pass a manual clock with a recorded writer. A writer without deadlines (`http.ErrNotSupported`, a test recorder) is written without one.
- When the handler returns, the stream flushes what is left under a deadline, then clears it (zero time), so a
  reused keep-alive connection carries no stale deadline into its next response.
- A failed write, flush or deadline ends the handler; it gives its slot back on return, so a client that stops
  reading holds a goroutine and the store at most one `stream_write_timeout`.

## Live view (SCENARIOS AC-20..AC-23)

`GET /api/v1/tasks/{id}/live` streams what a running worker shows right now, for the web UI's live view
([ui](ui.md#live-view-scenarios-ui-r29)). It is ephemeral, read-only and bounded:

- **On demand.** fanind reads the screen only while a client holds the stream: one read on open, then one per tick
  of `api.LiveEvery` (1 s), with the pane read the runtime's Observe probe already takes (`runtime.ScreenReader`:
  herdr `pane read --lines 200`, hc `read --lines 200`; the opencode sandbox hands it to herdr). No second capture
  path. When the client leaves (closes the view, hides the tab, leaves the page) the request context ends, the ticker
  stops and no further read happens. The ticker is injected (`Config.LiveTicker`); tests send each tick.
- **Only on change.** A `screen` event (`wire.LiveScreen`: run, text, time, viewers) goes out on open and then only
  when the text or the viewer count changed. The text is the pane read with terminal escapes and control characters
  stripped, trailing blanks trimmed, cut to the newest `MaxTailBytes` (16 KiB) from a line start (`truncated`).
- **Never stored.** Nothing of the stream is written to the store, the event log or the run directory; it appends no
  event type, so the scheduler is never woken by it. The SSE event names `screen`, `ended` and `error` belong to
  this stream only (`wire.LiveScreenEvent` etc.), not to the event log.
- **Read-only.** The route is a GET under the read tier (owner token, session or trusted proxy); a worker's run
  token is a wrong bearer and gets 401. No route of the live view takes input: keys and text reach a worker only
  through the owner commands.
- **Bounded.** At most `api.live_viewers` (default 3) views are open in fanind at once; the next is 503 `busy` with
  `Retry-After: 5` and a message naming `api.live_viewers`. The view also takes an `api.max_streams` slot and
  writes under the stream write deadline (AC-11). Each run re-read on a tick checks the run: once it is terminal
  the stream sends `ended` (`wire.LiveEnd`: run, state) and closes; a failed screen read sends `error`
  (`wire.Error`) and closes. A heartbeat keeps an unchanged stream open past proxies.
- **Answers before the stream:** 400 for a malformed id, 404 for an unknown task, 409 `conflict` when the task's
  newest run is terminal or has no pane yet, 500 when fanind runs without a scheduler (no worker runtime).

## Contract

`docs/dev/openapi.yaml` (OpenAPI 3.0) is the contract of `/api/v1`: every route with its security scheme, request body,
answers and error codes, and one schema per `internal/api/wire` type. Three checks keep it true:

- `internal/api/openapi_test.go` (AC-1) compares the file with the routes of the registry and the exported structs of
  `internal/api/wire`: an undocumented route or type, an extra one, a field whose name, kind or required-ness differs
  from the Go type, a command route whose scheme is not its `Auth`, or a dangling `$ref` fails the test. The bodies of
  the worker routes (`/runs/{id}/...`) are `pkg/faninmcp` types and are written inline.
- `make api-breaking` (in `make ci`) runs `oasdiff breaking` of the file at the merge base with `origin/main` (not its moving tip) against the one in the branch
  (`scripts/check-api-breaking.sh`). A removed route, parameter or field, a narrowed type or a removed optional
  response field fails; an added route or field passes. `oasdiff` is pinned by the flake; nothing is fetched at run time.
  A deliberate break is a new API version, not an edit of `/api/v1`. When the merge base has no file yet, the check passes.
- `cmd/fanin/cli_surface_test.go` (AC-2) compares the CLI's commands and flags with `cmd/fanin/testdata/cli-surface.golden`.
  A removed or renamed flag fails the test; a deliberate change runs `go test ./cmd/fanin -update` and says so in the PR.
  Flags are read from the `flag.FlagSet` calls and `"--name"` constants in `cmd/fanin`; a flag defined any other way is not seen.

## OpenAPI spec

`GET /api/v1/openapi.yaml` serves `docs/dev/openapi.yaml` with no token (SCENARIOS AP-1). The file is embedded by the `docs/dev` Go package (`docs/dev/embed.go`), so there is no second copy to keep equal; AP-1 checks the served bytes against the file. Each operation carries `x-fanin-auth`;
`internal/api/openapi_contract_test.go` compares the `(method, path)` set and the tier of each with the registry, so a
route without a spec entry fails (AP-2), and validates the real snapshot, tasks and questions answers against the
spec's schemas with a validator for the subset the file uses (AP-3). A schema keyword outside the subset fails the
test; extend `validate` first.

## Go client

`client.New(baseURL, token, httpClient)`: `Health`, `Snapshot`, `Events(ctx, after, ready, fn)` and `Post(ctx, path,
body, out)` for the typed calls other strands add. `Task(ctx, id)` reads one task. Owner calls: `Answer`, `Go`, `LiftHold`, `Pause`, `Resume`,
`Questions`, the targeted reads `TaskRuns`, `Run`, `TaskEventsAfter`, `OpenTasks`, `QuestionsFor` and `EventLog`
(AC-24..AC-29), and `Wait(ctx, owner, after)` (`client.FromNow` for only new events). A failed call is a `*client.Error` (`errors.As`).

`internal/api/client` is the thin hand-written wrapper over `internal/api/gen`, the client `oapi-codegen` generates from
`docs/dev/openapi.yaml` ([ADR-0012](../adr/0012-openapi-spec-first.md)). The wrapper keeps the method names, the
`internal/api/wire` request and answer types and `*client.Error`; the generated client builds each URL (path escaping,
query) and sends it, the wrapper adds the bearer token, encodes the body and decodes the answer or the error format.
`Post` stays for calls without a typed method. `make gen` rewrites `internal/api/gen` (`go tool oapi-codegen`, vendored,
config in `internal/api/gen/oapi-codegen.yaml`; client and models only, no server). `make gen-check`, part of
`make ci`, fails when the committed code differs from a fresh generation, so a spec edit without `make gen` is red
(AC-11). `internal/api/wire/gen_agree_test.go` fails when a wire type and its generated model differ in a JSON
property (AC-10); a new endpoint is spec first: edit the YAML, `make gen`, then the wrapper method.

## Tests

`targeted_reads_test.go` (AC-24..AC-33): the targeted reads with every filter and limit boundary, the seeded report
token that never appears, 401 without the owner, 500 for each unreadable read, the client methods and the schema
check; `internal/store/events_filter_test.go` (AC-34): the filtered event read and its index.

`internal/api/api_test.go` (httptest, real SQLite): POST without a token 401 and with it 200; a webhook-shaped call
refused; a route registered from its own function; the snapshot golden file (`go test ./internal/api -update`, with a paused project, an override colour and an unreadable project config); `projectinfo_test.go` for UI-6, including an unreadable pause table (500);
SSE after a store write, waiting on a channel; resume by cursor; keep-alive from the manual clock. `owner_routes_test.go`: every owner route through the client with a fake
`Deliverer`, its failure codes (cancel: done, unknown, no token, bad body), and `wait` with a cursor, a cancel and a bad parameter. `webhook_routes_test.go`:
a bad signature 401 with nothing queued, no token needed, a signed call on a command endpoint refused, and each
outcome's and error's status. `task_read_test.go` (UI-10): the whole task with runs, tail, question history and
verdicts; the tail cap; a closed task after a restart; a task without runs; 404, 400 and a 500 for each failed read.
`proxy_auth_test.go` (PA-1..PA-5): a trusted peer with the header accepted and recorded as the actor; refused without
or with a blank header, from an untrusted peer, through `X-Forwarded-For`, with the block off, with a wrong token,
cross-site and with webhook headers, each leaving the store unchanged; run and webhook routes unchanged; `whoami`;
`New` refusing a bad block.
`live_test.go` (AC-20..AC-23, real SQLite, fake screens, an injected ticker): reads start on open, one per tick, a frame
only on change, none after the client left (the ticker's stop is the signal); escapes stripped; a whole session
leaves the store rows, the event log, the change signal and the runs directory unchanged (`storetest.WriteCount`);
the viewer cap with its 503 and the freed place; the ended and error frames; 404, 409 and 500 before any read; a run
token and no token 401, no input route.

## Routes of the UI target (approved 2026-12-22, not built)

The [target](ui.md#target-inbox-work-report-ask-approved-2026-12-22-not-built) adds, each with its build task (spec first in `docs/dev/openapi.yaml`):

| Route | Tier | Does |
|---|---|---|
| `POST /api/v1/confirmations/{id}/dismiss` | owner | hides an expired confirmation (UT-5) |
| `GET /api/v1/owner/acts?limit=&before=` | read | built: `wire.OwnerActs` `{acts: [{at, text, task?, project?}], next_before?}`, what the owner decided, newest first; `limit` 1 to 100 (default 20) and `before` (an event sequence) are a 400 outside their range; the queue and run tokens are 401 ([acts](ui.md#inbox-data-snapshotinbox), UT-14) |
| `POST /api/v1/tasks/{id}/stop` | owner | ends the run of a running task; with `restart` a fresh run takes over (UT-24) |
| `POST /api/v1/tasks/{id}/note` | owner | hands one sentence to the running worker (UT-25) |

The snapshot gains `inbox` (UT-10 to UT-13), `tasks[].long` (UT-22), `project_info[].bottleneck` (UT-20), more
fields on `confirmations[]` (UT-4) and `questions[].links`; the task read gains `task.links` (UT-9).
