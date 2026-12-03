# MCP conventions

Rules for every MCP server in fanin and in the apps built beside it. Owner decision 2026-12-03. Current servers:
the owner server ([spec](spec/owner-mcp.md), `internal/ownermcp`) and the worker server (`pkg/faninmcp`).

## Rules

1. **An adapter, no logic.** A tool unmarshals its input, calls the one API client method the CLI calls, and
   renders the answer. Validation, state and policy stay in the daemon route, so the CLI and the tool refuse the
   same input with the same words. The only checks in a tool are a missing required argument and the
   confirmation, both before any call.
2. **Names.** `<app>_<noun>[_<verb>]`, snake_case, ASCII: `fanin_task_add`, `fanin_task_list`, `fanin_cancel`.
   A verb alone (`fanin_go`, `fanin_cancel`) is allowed where the noun is the app's only subject. One server
   name per app (`fanin-owner`, `fanin-worker`).
3. **Resources.** Read-only state worth reading without a call is a resource under `<app>://`, for example
   `fanin://status`. A resource never changes anything.
4. **Four annotations on every tool**, plus a human title: `readOnlyHint`, `destructiveHint`, `idempotentHint`,
   `openWorldHint`. Set them through one helper per server, never by hand, so none is left at the protocol
   default (destructive and open world both default to true). `openWorldHint` is false unless the tool reaches
   outside the app's own store. `destructiveHint` marks what cannot be undone or discards work (merge, cancel,
   delete). The annotations are hints for the client's prompt; they never replace the checks below.
5. **Errors.** A failed call is a tool result with `isError` set and a message that names the call, the cause and
   the fix (a connection failure names the daemon URL). Never a success message for a failed call, never a
   guessed verdict for an unreadable answer. Protocol faults are JSON-RPC errors: an unknown tool or an unknown
   argument is -32602 naming the key, and nothing runs.
6. **Read first.** A server ships its read tools and resources before any write tool. A write tool needs its
   read counterpart, so an agent can look before it acts (`fanin_task_list` before `fanin_cancel`).
7. **Writes sit behind a scope or a flag, and a confirmation.** (Target: the owner server today has the
   confirmation only, see [ADR-0006](adr/0006-mcp-confirm-parameter.md); scope and flag come with a later slice.) A write tool is available only with a token whose
   scope allows it, or with an explicit flag at server start. A destructive tool also refuses without
   `confirm: true`, which the agent passes only after the human agreed (elicitation may replace the parameter
   where every supported client and protocol version serves it).
8. **Irreversible operations never without `dryRun`.** (Target for new tools: `fanin_go` and `fanin_cancel` have
   no `dryRun` yet.) A tool that deletes, merges or overwrites takes `dryRun`
   and answers what it would do; the real call comes second.
9. **Transport.** stdio as a sidecar command (`fanin mcp`, `fanin worker-mcp`) or Streamable HTTP inside the
   server process, authenticated with the bearer token the API already uses. No second credential, no
   unauthenticated listener.
10. **Tests** run the server over `mcp.NewInMemoryTransports()` against a fake daemon (or a real store through the
    API handler), never over a subprocess.

## Checklist for a new tool

- [ ] Name follows `<app>_<noun>[_<verb>]`; the constant lives next to the others.
- [ ] Input is a struct with `jsonschema` tags; optional fields are `omitempty`; no free-form `map` argument.
- [ ] It calls one existing client method; no logic of its own beyond rule 1.
- [ ] Built with `ReadOnlyTool` or `WriteTool`; destructive and idempotent chosen on purpose.
- [ ] The classification table in the server's test has a row for it (the test fails without one).
- [ ] A destructive tool has `confirm`, refuses without it and sends nothing; an irreversible one has `dryRun`.
- [ ] The golden schema is regenerated and the diff reviewed (`go test ./internal/ownermcp -update`).
- [ ] Spec, user docs (`docs/user/operation.md`) and a scenario ID in `docs/dev/scenarios.md` are in the same PR.

## Test form

One in-memory session per case; the fake daemon records what it received, so "nothing happened" is asserted
against a positive count of zero next to a call that did arrive.

```go
func TestOAnnnToolRefusesWithoutConfirm(t *testing.T) {
	rec := &recorder{body: `{"status":"ok","detail":"done"}`} // fake daemon: counts requests
	url := rec.start(t)
	cs := connect(t, client.New(url, "tok", nil), url)

	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: ToolCancel, Arguments: map[string]any{"task": "a1"}})
	if err != nil || !res.IsError || !strings.Contains(resultText(res), "confirm=true") || len(rec.paths) != 0 {
		t.Errorf(...) // tool error, no daemon call
	}
	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: ToolCancel,
		Arguments: map[string]any{"task": "a1", "confirm": true}})
	// want success and exactly one request: "POST /api/v1/tasks/a1/cancel"
}
```

Required cases per server:

| Case | Asserts |
|---|---|
| Classification table | every listed tool has a title and the four hints, equal to the table; a tool missing from the table fails; `Unclassified` flags a bare tool |
| Unknown argument | `-32602` naming the key (`errors.As` to `*jsonrpc.Error`), zero daemon requests |
| Missing argument | tool error before any call |
| Connection failure | tool error naming the daemon URL, per tool |
| Golden schema | `testdata/tools.golden.json` pins names, schemas, titles and hints |
| CLI parity | `TestOwnerMCP` runs the same case through the CLI command and the tool and compares |
