# ADR-0006: Destructive MCP tools confirm through a parameter, not elicitation

Status: accepted (owner decision 2026-12-03, MCP slice 1)

## Context

`fanin_go` (merge) and `fanin_cancel` are destructive. The owner wants a confirmation before they run. MCP offers
elicitation: the server asks the human through the client.

## Options

- **A. Elicitation.** The human answers in the client. This SDK serves it as a server request before protocol
  2026-07-28 and as a multi-round-trip result (`InputRequests`) from it, and a client may not support it at all, so
  the server would carry two paths and a fallback.
- **B. A `confirm: true` argument.** One path for every client and protocol version; the agent passes it only after
  the owner agreed. The destructive hint lets the client prompt as well.

## Decision

B. Without `confirm: true` the tool answers with a tool error and sends nothing to the daemon (OA-29). Elicitation
can replace the parameter once every supported client and protocol version serves it.

## Consequences

The confirmation is an agreement the agent reports, not one the server witnesses; the client's own permission prompt
for a destructive tool is the second line.
