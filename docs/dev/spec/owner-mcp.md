# Owner MCP server

Status: implemented in `internal/apimcp` (read-only tier), `internal/queuemcp` (queue tier), `internal/ownermcp` (owner tier) and `cmd/fanin/cmd_mcp.go` (stdio). Direction:
[concept](../concept.md), D1: the owner's MCP server lives in the `fanin` binary. User view:
[operation](../../user/operation.md).

## Tiers

`fanin mcp [--tier read|queue|owner]` (SCENARIOS OA-84, OA-88). The default is `read`; `--tier owner` serves the owner server below
and needs the owner token (`FANIN_TOKEN`), else it exits 2 naming the variable. An unknown tier exits 2. The tiers are
separate servers, not a superset (the queue tier serves only `fanin_task_add`): `fanin_status` and `fanin_questions` exist in both with different shapes, so one
session registers one of them.

### Read-only tier (`internal/apimcp`)

- A sibling package of `ownermcp`, not a part of it: its client is the `apimcp.Reader` interface, which lists only the
  read calls of the API client (`Snapshot`, `OpenTasks`, `Task`, `TaskRuns`, `Run`, `EventLog`, `QuestionsFor`).
  A write tool does not compile, and the package imports nothing of `ownermcp`. `*client.Client` satisfies it (a
  compile-time assertion).
- Each tool is one `Reader` call and its JSON (`json.MarshalIndent`, as the owner tools): `fanin_status` (the
  snapshot), `fanin_tasks` (`project`, `status`, `limit`), `fanin_task` (`task`: the task with runs, questions,
  verdicts and events), `fanin_runs` (`task` for its runs, or `run` for one), `fanin_events` (`after` cursor,
  `type`, `task`, `project`, `limit`; `next_cursor` is the next `after`), `fanin_questions` (`project`, `task`) and
  `fanin_hosts` (the snapshot's hosts; `[]` without a fleet view).
- The server holds no token: the client is built without one, so only the daemon's unauthenticated read routes
  answer. Known gap: the daemon's read tier needs the owner token, a session or a trusted proxy ([API](api.md#owner-token)),
  so against such a daemon every tool answers a 401 tool error until the daemon opens a token-free read route or the
  read-only server takes a read credential (follow-up; [user page](../../user/api.md#mcp) says so). Every tool is `faninmcp.ReadOnlyTool`; `internal/apimcp/testdata/tools.golden.json` pins the list and schemas
  (`go test ./internal/apimcp -update`) and the test fails for a tool that is not read-only (OA-81).
- Parity (OA-82): `TestOA82EveryToolMatchesTheClientOnTheSameFixtures` serves fixed answers, calls the client and the
  tool and compares the JSON; it also asserts no request carried an Authorization header.
- A failed call is an `IsError` result with status, code and message of the API error, or, for a connection failure,
  the daemon URL and the fix (OA-83). Missing arguments are refused before any call; unknown arguments are -32602 as
  below.

### Queue tier (`internal/queuemcp`)

`fanin mcp --tier queue` serves one tool, `fanin_task_add`, so an agent can queue work without holding the owner token.
Queueing is `POST /api/v1/tasks`, which takes the queue token or the owner token ([API](api.md)).

- The token is `$FANIN_QUEUE_TOKEN` and nothing else: the tier ignores `FANIN_TOKEN` and `--token`, and without the
  variable it exits 2 naming it (OA-88). The server itself (`queuemcp.New`) lists no tool when it is given no client
  (OA-85).
- The package's client interface is `Adder`, one method (`AddTask`), so no other command route compiles; the daemon
  also lets the queue token open only `POST` and `PATCH` of tasks.
- `fanin_task_add` takes `project`, exactly one of `task`, `analyze` or `plan` (the shape), and optional `priority`,
  `after`, `model`, `allowed_paths` (the task's file scope). It takes no `accept_warnings`: a task text with
  thin-task findings is refused ([intake](intake.md#thin-task-check-scenarios-in-14-to-in-18), IN-26), so it needs
  `allowed_paths` or a project default. It answers the queued task as JSON (OA-86). It is a write tool, not destructive, closed world; an
  unknown argument is -32602 (OA-85).
- Failures are tool errors (OA-87): a missing project or shape, or more than one shape, is refused before any call; an
  unknown project or an unknown `after` id carries the daemon's message; a wrong token is the daemon's 401; an
  unreachable daemon names the URL and `FANIN_URL`.

## Design (owner tier)

- `ownermcp.New(client, baseURL, version)` returns an `mcp.Server` of the official Go SDK (vendored). `fanin mcp`
  runs it on `mcp.StdioTransport`; tests run it on in-memory transports.
- Every tool calls the `internal/api/client` method the CLI command calls (`Questions`, `Answer`, `Go`,
  `ResumeTask`, `ReleaseTask`, `SetPriority`, `EditTask`, `Snapshot`, `AddTask`, `Tasks`, `Cancel`). Validation stays in the
  daemon route, so an invalid option is refused with the options exactly as by `fanin answer` (OA-1).
  `TestOwnerMCP` runs the same cases through both and compares.
- Tools: `fanin_questions`, `fanin_answer` (`task`, `answer`, optional `question_id` and `revision` from `fanin_questions`, SCENARIOS OA-9), `fanin_go`, `fanin_resume` and `fanin_release` (`task`, optional `reason`; release also `drop_after`, SCENARIOS OA-11, OA-12), `fanin_priority` (`task`, `priority`, SCENARIOS OA-20), `fanin_task_edit` (`task`, optional `text`, `title`, `model`, `priority`, `after`; only the given fields are sent, SCENARIOS IN-7), `fanin_queue_batch` (`project`, `ops`, optional `revision`; answers the revision and the undo batch as JSON, SCENARIOS OA-61), `fanin_status`, and (OA-30) `fanin_task_add`
  (the body of `POST /api/v1/tasks`: `project` and one of `task`, `analyze`, `plan`, plus the optional fields),
  `fanin_task_list` (optional `project`) and `fanin_cancel` (`task`, optional `replacement`, `reason`). Inputs are
  structs with `jsonschema` tags; `testdata/tools.golden.json` pins the schemas (`go test ./internal/ownermcp -update`).
- A failed call is a tool result with `IsError` set: an API error carries its status, code and message; a
  connection failure names the daemon URL and the fix. Missing arguments are refused before any call.
- Annotations (OA-27): every tool is built with `faninmcp.ReadOnlyTool` or `faninmcp.WriteTool`, which set the
  title and the four hints (`openWorldHint` is always false: fanin acts on its own store). `fanin_questions`,
  `fanin_status` and `fanin_task_list` are read-only; `fanin_go` and `fanin_cancel` are destructive;
  `fanin_release`, `fanin_priority` and `fanin_task_edit` are idempotent. The tests list the tools and fail for an unclassified one.
- Unknown arguments (OA-28): `faninmcp.RejectUnknownArguments` answers a call with an argument the tool's
  schema lacks with -32602 naming the key; the handler does not run.
- Confirmation (OA-29): `fanin_go` and `fanin_cancel` refuse without `confirm: true`, which the agent passes only
  after the owner agreed. Elicitation is not used: this SDK serves it as a multi-round-trip result from protocol
  2026-07-28 and as a request before, and the parameter works with every client.
- Pending confirmation (OA-78, [ADR-0023](../adr/0023-two-step-confirmation-with-a-separate-credential.md)): with
  `confirm: true`, `fanin_go` and `fanin_cancel` only request the action (`client.RequestGoAs`, `RequestCancelAs`); nothing
  changes yet. The answer is the line `fanin go` and `fanin task cancel` print (`client.PendingLine`: `<task>: <action>
  waits for the owner's confirmation <id> until <expiry>`), then that only the owner approves it, with
  `fanin confirm <id>` or Approve in the web UI, and that no MCP tool can approve it. There is no approve or deny tool:
  `fanin mcp` holds only the owner token, never the confirm token. `confirm: true` stays, so the tool schema is
  unchanged; `TestOwnerMCP` checks that the CLI and the tool name the same confirmation.

Rules for all fanin MCP servers: [mcp-conventions](../mcp-conventions.md).
