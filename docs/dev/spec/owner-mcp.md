# Owner MCP server

Status: implemented in `internal/ownermcp` (tools) and `cmd/fanin/cmd_mcp.go` (stdio). Direction:
[concept](../concept.md), D1: the owner's MCP server lives in the `fanin` binary. User view:
[operation](../../user/operation.md).

## Design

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
  `confirm: true`, `fanin_go` and `fanin_cancel` only request the action (`client.RequestGo`, `RequestCancel`); nothing
  changes yet. The answer is the line `fanin go` and `fanin task cancel` print (`client.PendingLine`: `<task>: <action>
  waits for the owner's confirmation <id> until <expiry>`), then that only the owner approves it, with
  `fanin confirm <id>` or Approve in the web UI, and that no MCP tool can approve it. There is no approve or deny tool:
  `fanin mcp` holds only the owner token, never the confirm token. `confirm: true` stays, so the tool schema is
  unchanged; `TestOwnerMCP` checks that the CLI and the tool name the same confirmation.

Rules for all fanin MCP servers: [mcp-conventions](../mcp-conventions.md).
