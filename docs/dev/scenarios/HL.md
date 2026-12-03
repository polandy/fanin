## 26. Health

**HL-1**
- `GET /api/v1/health` lists per configured forge, sorted by name, the `token_env` variable and whether it is set
  and non-empty in fanind's environment (`forge_tokens`: `forge`, `env`, `set`); the value is never in the answer.
- Source: —. Test: `internal/api/api_test.go`, `cmd/fanind/forgetokens_test.go`. Mark: CHANGES (new).
