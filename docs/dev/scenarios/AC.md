## 39. API contract

The HTTP API and the CLI are contracts: `docs/dev/openapi.yaml` describes `/api/v1`, and a golden file lists the CLI's
commands and flags ([spec](spec/api.md#contract)); the breaking-change check
against the merge base with `origin/main` is `make api-breaking`, tested by `scripts/test-checks.sh`.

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

**AC-3**
- Given: a branch that does not touch the spec, while main gained an API path after the branch point.
- Then: `make api-breaking` compares against the merge base of `HEAD` and `origin/main` and passes; a path the branch
  removed from the merge base still fails (exit 1); a clone without the merge base exits 2 and says to fetch more history.
- Source: issue #541. Test: `scripts/test-checks.sh`. Mark: CHANGES (new).

**AP-1**
- Given: the daemon's API without a token.
- Then: `GET /api/v1/openapi.yaml` answers 200 `application/yaml` with the embedded copy of `docs/dev/openapi.yaml`, byte for byte.
- Source: issue #289. Test: `internal/api/openapi_contract_test.go`. Mark: CHANGES (new).

**AP-2**
- Given: the registry that `RegisterBuiltins` fills.
- Then: the set of `(method, path)` under `/api/v1` and the auth tier of each (`x-fanin-auth`: `public`, `read`, `owner`,
  `run`, `webhook`) equal the spec's; a route without a spec entry fails the drift test.
- Source: issue #289. Test: `internal/api/openapi_contract_test.go`. Mark: CHANGES (new).

**AP-3**
- Given: the real SQLite fixtures behind `GET /api/v1/snapshot`, `/tasks` and `/questions`.
- Then: each response body validates against its schema of the spec (kinds, required fields, no unknown property);
  the validator rejects a wrong kind, a missing required field and an unknown property.
- Source: issue #289. Test: `internal/api/openapi_contract_test.go`. Mark: CHANGES (new).

**AC-4**
- Given: a configured queue token and every command route of the registry.
- Then: `POST /api/v1/tasks` (`AuthQueue`) accepts the queue token and the owner token; every other command route
  answers the queue token, a wrong token and no token with 401 and accepts the owner token.
- Source: issue #289. Test: `internal/api/queue_token_test.go`. Mark: CHANGES (new).

**AC-5**
- Given: no queue token configured.
- Then: an empty, bare or wrong bearer on `POST /api/v1/tasks` is a 401; only the owner token works. `queue_token_env`
  is a secret name: it is in the effective view as set or unset, doctor warns when it names an unset variable, and
  no log line holds it.
- Source: issue #289. Test: `internal/api/queue_token_test.go`, `internal/config/effective_test.go`,
  `internal/doctor/doctor_test.go`. Mark: CHANGES (new).

**AC-6**
- Given: every exported type of `internal/api/wire` and the models `oapi-codegen` generated from the spec.
- Then: each has a generated model of the same name with the same JSON properties, nested structs included; a field
  added to one side only fails the test.
- Source: issue #289. Test: `internal/api/wire/gen_agree_test.go`. Mark: CHANGES (new).

**AC-7**
- Given: `internal/api/gen` and a spec edited without `make gen`.
- Then: `make gen-check` (part of `make ci`) regenerates the client into a scratch file, passes on the committed one
  and exits 1 with a diff when the spec changed.
- Source: issue #289. Test: `scripts/test-checks.sh`, `internal/api/apibreaking_integration_test.go`. Mark: CHANGES (new).
