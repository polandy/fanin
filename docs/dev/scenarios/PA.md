## 40. Proxy auth

Behind a reverse proxy that authenticates the user, the web UI runs commands without the owner token
([spec](../spec/api.md#trusted-proxy-scenarios-pa-1pa-5)).

**PA-1**
- Given: `fanin.yaml` with or without `trusted_proxy`.
- Then: without the block proxy auth is off. A block with an empty or missing `cidrs`, an entry that is no CIDR or
  that covers every address (`0.0.0.0/0`, `::/0`), a missing or malformed `user_header` or an unknown key is refused
  at load, naming the entry; `api.New` refuses the same.
- Source: owner order 2026-12-03. Test: `internal/config/proxy_test.go`, `internal/api/proxy_auth_test.go`,
  `cmd/fanind/proxy_test.go`. Mark: CHANGES (new).

**PA-2**
- Given: a command without a token from a TCP peer in `cidrs`, with a non-empty user header.
- Then: it is accepted, and every event it appends records that user as `actor`.
- Source: owner order 2026-12-03. Test: `internal/api/proxy_auth_test.go`, `internal/store/actor_test.go`. Mark: CHANGES (new).

**PA-3**
- Given: a command without a valid token that lacks one of the two: a trusted TCP peer (a forwarded address does not
  count) or a non-empty user header; or proxy auth is off; or a wrong token; or a browser call from another site.
- Then: 401 `unauthorized`, or 403 `forbidden` for the cross-site call; the store is unchanged.
- Source: owner order 2026-12-03. Test: `internal/api/proxy_auth_test.go`. Mark: CHANGES (new).

**PA-4**
- Given: proxy auth on.
- Then: the owner token still works and records `owner`; run-token and webhook routes answer as without it.
- Source: owner order 2026-12-03. Test: `internal/api/proxy_auth_test.go`. Mark: CHANGES (new).

**PA-5**
- Given: the web UI.
- Then: `GET /api/v1/whoami` names the proxy user behind a trusted proxy, so the page sends commands and reads with no
  token of its own; the token prompt is gone (UI-R06 replaced it by the OIDC sign-in).
- Source: owner order 2026-12-03. Test: `internal/api/proxy_auth_test.go`,
  `scripts/render/app-requests.test.js`. Mark: CHANGES (new).

**PA-6**
- Given: `trusted_proxy.secret_header` and `secret_env` set.
- Then: a command without a token is accepted only when peer CIDR, user header and the secret (constant-time compare)
  all match; a missing or wrong secret, or a secret from a peer outside `cidrs`, is 401 and logged without the value.
  One of the two keys alone is refused at load and by `api.New`; an empty `secret_env` variable stops `fanind` at
  start. Owner token, run-token and webhook paths are unchanged.
- Source: owner order 2026-12-07. Test: `internal/api/proxy_auth_test.go`, `internal/config/proxy_test.go`,
  `cmd/fanind/proxy_test.go`. Mark: CHANGES (new).
