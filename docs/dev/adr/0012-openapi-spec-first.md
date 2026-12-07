# ADR-0012: the OpenAPI file is the source; the Go client is generated from it

Status: accepted (2026-12-07)

## Context

`docs/dev/openapi.yaml` describes `/api/v1` and is checked against the registry and the wire types (AC-1, AP-2, AP-3),
while `internal/api/client` was written by hand against `internal/api/wire`. Three descriptions of one API could drift,
and a new endpoint meant editing the spec, the wire types, the handler and the client path strings.

## Decision

Spec first. The YAML is the contract; `oapi-codegen` (vendored, `go tool`, client and models only) generates
`internal/api/gen` from it, and `make gen-check` in `make ci` fails when the committed code is stale.
`internal/api/client` stays as a thin hand-written wrapper over the generated client: the CLI's method names,
`*client.Error` and the wire types do not change. `wire` stays the server's and the wrapper's type set; a test fails
when a wire type and its generated model differ.

## Alternatives

- Code first: generate the spec from the Go types and routes. Rejected: the spec carries what Go cannot (auth tiers,
  error answers, descriptions, the breaking-change base for `make api-breaking`), and a generated spec would be diffed
  by oasdiff against itself.
- Alias `wire` types to the generated ones. Rejected for now: optional properties become pointers, which would change
  every server and CLI call site; the agreement test gives the same safety without the churn.
- Generate the server too. Rejected: handlers, the registry and the auth tiers are hand-written and tested (AP-2).

## Consequences

- A new endpoint starts in the YAML, then `make gen`, the handler and the wrapper method.
- The generated file is large (about 14k lines); it is committed and rewritten only
  by `make gen`.
- `oapi-codegen` and its runtime join `go.mod` and `vendor/`; govulncheck and lint cover them.
