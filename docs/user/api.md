# API, tokens and MCP

`fanind` serves an HTTP API under `/api/v1`. The CLI, the web UI and the MCP servers are clients of it; you can call
it from your own scripts too. This page says which credential each route takes, where the contract is served, and
how to set up MCP.

## Credentials

Five credentials exist. Each opens only what is listed; the server compares them in constant time and never logs
them. The names of the variables that hold them are set in `fanin.yaml` ([Configuration](configuration.md)).

| Tier | Credential | Opens | Config key |
| --- | --- | --- | --- |
| public | none | `GET /api/v1/health`, `GET /api/v1/whoami`, `GET /api/v1/openapi.yaml` | |
| read | owner token, a signed-in web session or a trusted proxy's user header | every other `GET` | `owner_token_env` |
| metrics | metrics token (or what the read tier takes) | `GET /metrics`, nothing else | `metrics_token_env` |
| queue | queue token (or the owner token) | `POST /api/v1/tasks` and `PATCH /api/v1/tasks/{id}` (a queue token edits only tasks it queued) | `queue_token_env` |
| owner | owner token | every other command: answer, release, resume, priority, hold, `go` and `cancel` (these two only ask) | `owner_token_env` |
| confirm | confirm token | `POST /api/v1/confirmations/{id}/approve` and `/deny`, nothing else | `owner_confirm_token_env` |

Worker run tokens (`/api/v1/runs/{id}/...`) and webhook signatures (`POST /api/v1/webhooks/{name}`) are separate and
not for scripts. The authoritative per-route list is the spec, `x-fanin-auth` on each operation.

Things to know:

- The confirm token is separate on purpose (ADR-0023):
  the owner token alone cannot approve a `go` or `cancel`, and the confirm token opens no other route. The confirm token must
  differ from the owner and the queue token, or `fanind` refuses to start.
- A read needs a credential today: a `GET` other than the three public routes answers 401 without the owner token, a
  session or a trusted proxy (`GET /metrics` also takes the metrics token). Keep `listen` on loopback or a
  tailnet or other private network, and put an HTTPS reverse proxy in front for anything wider. The public routes carry no task data, but they are reachable by anyone
  who can reach the port.
- The queue token is for a script or tool that only adds tasks: if it leaks, the damage is more queued tasks.
- The metrics token is for Prometheus: it reads `GET /metrics` and opens no other route, reads included. It needs at
  least 32 characters and must differ from every other secret of the config, or `fanind` refuses to start. Setup and a scrape example:
  [Metrics token and Prometheus](configuration.md#metrics-token-and-prometheus).

## Set the variables

In the shell that runs your script or `fanin` (never in an agent's or worker's environment, least of all the confirm
token):

```sh
export FANIN_URL=http://127.0.0.1:7420     # where fanind listens (listen in fanin.yaml)
export FANIN_TOKEN=...                      # the owner token (or the queue token for a queue-only script)
export FANIN_CONFIRM_TOKEN=...              # the confirm token, only in the terminal where you approve
```

`fanind` reads these secrets from the variables that `owner_token_env`, `queue_token_env` and
`owner_confirm_token_env` name (in the examples `FANIN_OWNER_TOKEN`, `FANIN_QUEUE_TOKEN` and `FANIN_CONFIRM_TOKEN`), so
the CLI's `FANIN_TOKEN` holds the same value as the daemon's `FANIN_OWNER_TOKEN`. A client sends its token as
`Authorization: Bearer <token>`.

## The spec

`GET /api/v1/openapi.yaml` serves the OpenAPI 3 contract of the running daemon, with no credential:

```sh
curl -fsS "$FANIN_URL/api/v1/openapi.yaml" -o fanin-openapi.yaml
```

It is the same file as `docs/dev/openapi.yaml` in the repository, and a change that breaks it fails the repository's
CI. Every operation names its tier in `x-fanin-auth`, and the `securitySchemes` name the four bearer credentials.

### Generate a client

Any OpenAPI 3 generator works. For Go, with `oapi-codegen` (the repository's own client in `internal/api/gen` is made
this way):

```sh
go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@latest \
  -generate types,client -package fanin -o fanin.gen.go fanin-openapi.yaml
```

For another language use its generator, for example `openapi-generator-cli generate -i fanin-openapi.yaml -g python
-o ./fanin-client`. Give the generated client a request hook that sets the `Authorization` header with the token of
the tier you need.

## Example in Go: queue a task, then approve its go

`go` only asks. A script with the owner token gets a pending confirmation; the owner then approves it with the
confirm token, which a script should never hold. So the script asks and a human confirms:

```go
package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
)

func main() {
	base, token := os.Getenv("FANIN_URL"), os.Getenv("FANIN_TOKEN")
	req, _ := http.NewRequest(http.MethodPost, base+"/api/v1/tasks/"+os.Args[1]+"/go", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	// 202 with {"id": "...", "action": "go", "task": "...", "expires_at": "..."}
	fmt.Println(resp.Status, string(body))
}
```

The answer is `202` with a confirmation id and an expiry (15 minutes). Nothing has changed yet. Approve it in your own
terminal, where `FANIN_CONFIRM_TOKEN` is set:

```sh
fanin confirm <id>      # approve; fanin deny <id> drops it
```

The same two steps over HTTP are `POST /api/v1/confirmations/<id>/approve` with `Authorization: Bearer
$FANIN_CONFIRM_TOKEN`. The owner token on that route is a 401. Without `FANIN_CONFIRM_TOKEN` set, `fanin confirm`
prints the fix and exits 2 without sending anything. Approve in the web UI works too
([Operation](operation.md#approving-go-and-cancel-in-the-web-ui)).

## MCP

`fanin mcp` serves MCP tools over stdio for an agent session such as Claude Code. The full tool lists are in
[Operation](operation.md#mcp-server); this is the setup.

Read-only, the default: it holds no token and has no write tool.

```json
{"mcpServers": {"fanin": {"command": "fanin", "args": ["mcp"], "env": {"FANIN_URL": "http://127.0.0.1:7420"}}}}
```

Because it sends no credential, it can read only what the daemon answers without one; a daemon that needs the owner
for reads answers its tools with the 401 as a tool error. To let an agent read and act, use the owner tier:

```json
{"mcpServers": {"fanin": {"command": "fanin", "args": ["mcp", "--tier", "owner"], "env": {"FANIN_URL": "http://127.0.0.1:7420", "FANIN_TOKEN": "<owner token>"}}}}
```

`fanin mcp --tier owner` exits 2 without `FANIN_TOKEN`. Its tools answer questions, queue and edit tasks, release and
resume. Give the owner tier only to a session you trust to act as you for those.

To let an agent queue tasks and nothing else, use the queue tier. It holds only the queue token and serves one tool,
`fanin_task_add` (`project`, one of `task`, `analyze` or `plan`, optional `priority`, `after`, `model`, `allowed_paths`). A task text must be complete (`allowed_paths`, lines naming its tests
and docs, a `Recommended model:` line, the project's minimum length), else it is refused with each finding:

```json
{"mcpServers": {"fanin": {"command": "fanin", "args": ["mcp", "--tier", "queue"], "env": {"FANIN_URL": "http://127.0.0.1:7420", "FANIN_QUEUE_TOKEN": "<queue token>"}}}}
```

`fanin mcp --tier queue` exits 2 without `FANIN_QUEUE_TOKEN`; it never reads `FANIN_TOKEN`.

### Why an agent cannot approve go or cancel

`fanin_go` and `fanin_cancel` only ask, exactly like the CLI with the owner token: they return the pending
confirmation. No MCP tool holds the confirm token, and the approve route refuses the owner token, so an agent
session can propose a `go` or `cancel` but you decide it, with `fanin confirm <id>` in your terminal or Approve in
the web UI. Never export `FANIN_CONFIRM_TOKEN` in the environment that starts an agent.
