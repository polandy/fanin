## 39. API contract

The HTTP API and the CLI are contracts: `docs/dev/openapi.yaml` describes `/api/v1`, and a golden file lists the CLI's
commands and flags ([spec](spec/api.md#contract)); the breaking-change check
against `origin/main` is `make api-breaking`, tested by `scripts/test-checks.sh`.

**AC-1**
- Given: the routes the server registers under `/api/v1` and the exported types of `internal/api/wire`.
- Then: `docs/dev/openapi.yaml` has exactly those operations, each command route with the security scheme of its
  `Auth`, and exactly one schema per wire type with the same fields, kinds and required set; every `$ref` resolves.
- Source: issue #185. Test: `internal/api/openapi_test.go`. Mark: CHANGES (new).

**AC-2**
- Given: the `fanin` CLI's registered commands and every flag its flag sets define.
- Then: they equal `cmd/fanin/testdata/cli-surface.golden`; a removed or renamed command or flag fails the test, and
  `go test ./cmd/fanin -update` rewrites the file for a deliberate change.
- Source: issue #185. Test: `cmd/fanin/cli_surface_test.go`. Mark: CHANGES (new).
