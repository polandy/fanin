## OpenAPI contract

The OpenAPI description of the daemon API (`docs/dev/openapi.yaml`) against the registry and the fixtures.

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
