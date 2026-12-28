# Config

Status: implemented in `internal/config`, schemas in `config/schema/`, example tree in `config/examples/`.
Direction: [concept](../concept.md) (Configuration, C-CONFIG). Scenarios: ST-4, PK-5, LN-2, GH-7, GT-4, GT-10, FG-1,
IN-1 to IN-5, DR-1, UI-4, UI-5.

## The directory

`config.Load(dir)` reads one directory:

| File | Schema | Required | Holds |
|---|---|---|---|
| `fanin.yaml` | `fanin.schema.json` | yes | daemon settings and the project defaults |
| `hosts.yaml` | `hosts.schema.json` | no | remote worker hosts |
| `forges.yaml` | `forges.schema.json` | no | forges and their token names |
| `worker-kinds.yaml` | `worker-kinds.schema.json` | no | worker kinds, their models and the picker |
| `triggers.yaml` | `triggers.schema.json` | no | webhooks, cron entries and the release target ([intake](intake.md)) |
| `projects/<name>.yaml` | `project.schema.json` | no | one project; the file name is the project name |

A project file must end in `.yaml`; a `.yml` one is an error. A missing optional file counts as empty, but every reference must resolve: a project names a forge, so
`forges.yaml` is needed as soon as there is a project. Any other `*.yaml` or `*.yml` beside them is an error.
Projects are listed (and `fanin status` shows them) in file-name order.

## Loading

1. Each file is parsed as YAML. Retired keys (`internal/config/keys.go`) are refused first, with their hint.
2. The file is validated against its embedded schema (`config/schema/*.schema.json`, embedded by the Go package
   `config/schema`). Closed objects reject unknown keys.
3. It is decoded with `KnownFields(true)`.
4. Each project is merged: schema defaults, then `defaults` of `fanin.yaml`, then the project file. Maps merge
   key by key; any other value replaces. The schema is the only place a default value lives.
5. References are checked: host, forge, worker kind, fallback kind, `quota_fallback` kinds and models, and models; in `triggers.yaml` the projects,
   the models of their worker kinds and the release section.

Errors: `config.ErrRead` for an unreadable directory or `fanin.yaml`; `config.ErrInvalid` for everything else.
The message names the file, the JSON pointer, the rule (a schema keyword path or one of `file-known`,
`host-known`, `forge-known`, `kind-known`, `model-known`, `project-known`, `release-known`, `retired-key`) and
the fix. A value that breaks the
secret-name rule is not repeated, since it may be a pasted token.

## fanin.yaml

| Key | Type | Default | Notes |
|---|---|---|---|
| `listen` | string | required | host:port of the HTTP API |
| `store` | string | required | SQLite file; relative to the config directory |
| `log.format` | `json` \| `text` | `json` | |
| `log.level` | `debug` \| `info` \| `warn` \| `error` | `info` | |
| `owner_token_env` | secret name | required | variable that holds the owner token |
| `owner_confirm_token_env` | secret name | none | variable that holds the confirm token: it approves or denies a go or cancel (`POST /api/v1/confirmations/{id}/approve`, `/deny`) and calls nothing else. It must differ from `owner_token_env` and `queue_token_env` (the loader refuses the same name, rule `confirm-token`; `api.New` refuses the same value). Unset or empty, `go` and `cancel` answer 500 and change nothing (OA-73); restart-only; `fanin doctor` fails when it is unset, empty or holds the owner token (OA-75) |
| `queue_token_env` | secret name | none | variable that holds the queue token: it adds tasks (`POST /api/v1/tasks`) and calls nothing else; unset or empty, only the owner token adds tasks; restart-only; `fanin doctor` fails when it names an empty variable |
| `metrics_token_env` | secret name | none | variable that holds the metrics token: it reads `GET /metrics` and calls nothing else. It must differ from every other secret variable of the config (`Config.SecretEnvNames`: the other tokens, the forge tokens, the webhook, proxy and notify secrets): the loader refuses the same name, rule `metrics-token`; `MetricsToken.Check`, which `api.New` and `fanin doctor` run, refuses the same value and one below `MinMetricsTokenLen` (32) characters. Unset or empty, only the owner reads the metrics; restart-only; `fanin doctor` fails when it names an empty variable or a token `Check` refuses (OB-47, OB-49) |
| `notify.kind` | `log` \| `signal` \| `webhook` \| `ntfy` | `log` | push channel for owner questions, see [notify](notify.md) |
| `notify.ui_url` | URI | none | UI base URL for the task link; required with `signal`, `webhook` and `ntfy` |
| `notify.signal_number` | `+<6-15 digits>` | none | the owner's own number; required with `signal`; never echoed in an error |
| `notify.prefix` | string | `[<hostname>/fanin]` | starts every note |
| `notify.signal_cli` | string | `signal-cli` | the program |
| `notify.webhook_url` | `http(s)` URL | none | required with `webhook`; may hold credentials; never echoed or logged |
| `notify.webhook_body` | Go template | `{"text":"{{.Message}}"}` | must render JSON; fields `Message`, `Text`, `Link`, `Prefix`, `Project`, `TaskID`, JSON-escaped |
| `notify.webhook_header` | header name | none | one extra request header; needs `webhook_header_env` |
| `notify.webhook_header_env` | secret name | none | variable that holds the header value; empty at start is refused |
| `notify.ntfy_url` | `http(s)` URL | none | required with `ntfy`; may hold credentials; never echoed or logged |
| `notify.ntfy_topic` | string | none | required with `ntfy`; the topic every owner message goes to |
| `notify.ntfy_token_env` | secret name | none | optional variable that holds the ntfy access token; empty at start is refused |
| `redaction.hosts` | list of strings | none | host names replaced by `<host>` in forge posts, see [forge](forge.md#redaction-of-posted-text-scenarios-fg-1) |
| `redaction.patterns` | list of `{match, replace}` | none | regular expressions run after the built-in filter; one that does not compile is a `regexp-compiles` error |
| `models.aliases` | map of name to canonical model name | none | the ledger stores the canonical name; no chains, no self-alias, see [observability](observability.md#model-names-dated-prices-and-backfill-scenarios-ob-12-to-ob-14) |
| `prices` | list of `{model, from, input, cache_write, cache_read, output, checked?}` | none | dated USD per million tokens; `from` is a UTC day (`YYYY-MM-DD`), each model once per day, all four kinds ≥ 0; the row's USD-eq uses the latest entry not after its booking day; an unpriced model has no USD-eq, see [observability](observability.md#model-names-dated-prices-and-backfill-scenarios-ob-12-to-ob-14); `checked` (optional, `YYYY-MM-DD`) is the day the price was last compared with the provider, shown in Stats > Cost |
| `subscription` | list of `{from, monthly_usd}` | none | the dated monthly subscription fee in USD the stats cost answer prorates per calendar day; `from` is a day (`YYYY-MM-DD`), once per day, the fee above 0; a fee holds until the next entry's day; without one there is no paid figure, see [stats](stats.md#cost-paid-subscription-against-the-api-equivalent-sf-56-to-sf-58) |
| `stats.targets.<measure>` | `{min, max}` | per measure | bounds the stats API judges `cycle_time_p50`, `cycle_time_p85` (durations), `first_review_ready_ratio`, `zero_touch_ratio`, `touch_free_ratio`, `tokens_per_merge`, `ci_red_ratio` and `slot_utilisation` against; an unset one keeps its default, a min above its max is refused, see [stats](stats.md#targets-regression-and-the-service-level-expectation-metrics-m08) |
| `trusted_proxy.cidrs` | list of CIDRs, ≥ 1 | none | addresses of a reverse proxy that authenticates the user; a prefix of length 0 is refused (`proxy-cidr`), see [api](api.md#trusted-proxy-scenarios-pa-1pa-5) |
| `trusted_proxy.user_header` | header name | none | required with `cidrs`; the header the proxy sets to the user |
| `trusted_proxy.secret_header` | header name | none | set together with `secret_env`; a fixed header the proxy adds with a shared secret (PA-6) |
| `trusted_proxy.secret_env` | env var name | none | set together with `secret_header`; the variable holding the secret, empty at start is a `fanind` error |
| `api.max_streams` | integer ≥ 1 | `32` | SSE streams and waits open at once; the next one gets 503 with `Retry-After: 5`, see [api](api.md#stream-bounds-scenarios-ac-10ac-12); restart-only |
| `api.stream_write_timeout` | duration | `30s` | write deadline of each write to an SSE stream or wait; restart-only |
| `api.live_viewers` | integer ≥ 1 | `3` | live views of running workers open at once; the next one gets 503 with `Retry-After: 5`, see [api](api.md#live-view-scenarios-ac-20ac-23); restart-only |
| `forge_calls.max_concurrent` | integer ≥ 1 | `4` | `gh` calls running at once across all GitHub forges, see [forge](forge.md#call-limits-and-secondary-rate-limits-scenarios-gh-96-to-gh-99-adr-0026) (GH-98); restart-only |
| `forge_calls.min_spacing` | duration | `250ms` | least time between two `gh` call starts (GH-98); restart-only |
| `forge_calls.secondary_retries` | integer ≥ 1 | `3` | retries of a call that hit a secondary rate limit before it surfaces like a primary limit (GH-96, GH-97); restart-only |
| `forge_calls.pr_view_ttl` | duration | `10s` | how long a PR view is reused; files, commits and diff are kept per head (GH-99); restart-only |
| `self_deploy.project` | project name | none | fanind's own project; a merge of it triggers `command` ([daemon](daemon.md#self-deploy-trigger-internalselfdeploy-scenarios-dp-8-to-dp-12)); an unknown project is refused (`project-known`) |
| `self_deploy.command` | string, required with `project` | none | run through `sh -c` in the state directory with `FANIN_STATE_DIR`; must detach the deploy |
| `self_deploy.retry_after` | duration > 0 | `20m` | the wait after a failed deploy before the next trigger |
| `self_deploy.min_interval` | duration >= 0 | `0` (off) | the least time between the last deploy and the next trigger (DP-26); a negative value is refused |
| `oidc.issuer` | https URL | none | the OIDC provider; http only for a loopback host; the block enables web sign-in, see [api](api.md#web-sign-in-scenarios-ui-r06); restart-only |
| `oidc.client_id` | string | required with `oidc` | the client registered at the provider |
| `oidc.client_secret_file` | path | required with `oidc` | file holding the client secret; read at start, trimmed, never logged; empty is refused |
| `oidc.redirect_url` | URL | required with `oidc` | `https://<host>/auth/callback`; its scheme decides the cookies' `Secure`; the path must be `/auth/callback` |
| `oidc.allowed_subjects` | list of strings | none | `sub` values that may sign in |
| `oidc.allowed_emails` | list of strings | none | verified `email` values that may sign in; at least one of the two lists is required (rule `oidc`) |
| `local_labels` | list of label names | none | what this host offers, as `hosts.<name>.labels` does for a remote one ([placement](placement.md#labels)); live |
| `local_max_workers` | int >= 1 | sum of `max_parallel` of the projects on `local` | how many workers that hold a slot may live on this host ([placement](placement.md#the-keeper)), as `hosts.<name>.max_workers` for a remote one ([placement](placement.md#the-rule)); live |
| `placement.load` | `off`, `observe`, `enforce` | `off` | what the load of a host does to a start there ([placement](placement.md#the-modes)); live |
| `defaults` | settings | `{}` | any key of the project settings below, except the project-only ones |

## hosts.yaml

`hosts.<name>.address` (string, required): the ssh destination. `local`, the host `fanind` runs on, is built in
and may not be listed. `hosts.<name>.labels` (list of names, default none, live) is what the host offers
([placement](placement.md#labels)). `hosts.<name>.max_workers` (int >= 1, default the sum of `max_parallel` of the
projects that may use the host, live) is how many workers may live there ([placement](placement.md#the-rule)).

Keys of a remote worker host ([remote-hosts](remote-hosts.md#hostsyaml-rh-5-rh-6), RH-5, RH-6): `fanin_path` and
`workdir` (absolute paths), `tunnel_port` (1024 to 65535) and `mirror_dir` (relative to the state dir, default `mirrors/<host>`), plus `control_master` (bool, default false; RH-3). Rules beyond the schema:

- A host without `fanin_path`, `workdir` or `tunnel_port`, listed by a `loop: fanin` project, is refused
  (`remote-host-keys`).
- Two `loop: fanin` projects with the same clone or worktree path, `host_paths` included, are refused (`remote-host-path`), unless both list
  only one and the same host.
- Where one of two `loop: fanin` projects has `host_paths`, on a host both list they may not have the same clone, a
  clone or worktree dir inside the other's clone, or the same worktree names (`<worktree dir>/<clone name>-`)
  (`host-paths-apart`); the paths are compared cleaned (`..`, a slash at the end). A shared worktree dir with clones of two names loads, and a pair without `host_paths` is
  checked as before.
- Two hosts of one project with the same `mirror_dir` are refused (`mirror-dir`).
- On such a project `worker_runtime` must be `hc` (`remote-runtime-hc`); an `opencode` kind or fallback
  (`remote-no-opencode`) are refused (an endpoint kind is accepted), and a `verify_run` needs `local` as the first host (`verify-run-home-local`).
- `tunnel_port` is unique across hosts (`tunnel-port-unique`); an absolute `mirror_dir` or one with `..` is refused
  (`mirror-dir`).
- These five keys are restart-only; `address` and `observe` stay live.

## forges.yaml

| Key | Type | Default | Notes |
|---|---|---|---|
| `forges.<name>.kind` | `github` \| `gitea` | required | |
| `forges.<name>.url` | `http(s)://…` | none | required for `gitea` |
| `forges.<name>.token_env` | secret name | one of the two | variable that holds the forge token, read once at start |
| `forges.<name>.token_file` | absolute path | one of the two | file that holds the forge token; read at start and again on every reload (CR-13) |

Exactly one of `token_env` and `token_file` (CR-15). A process cannot change its own environment, so a rotated
token reaches a running `fanind` only through the file. `config.Forge.Token` returns the trimmed file content; a
file that is unreadable or empty is `config.ErrTokenFile` (CR-14). The forge clients share one `forge.Secret` per
forge, so `Secret.Replace` reaches every copy.

## worker-kinds.yaml

| Key | Type | Default | Notes |
|---|---|---|---|
| `kinds.<name>.runtime` | `herdr` \| `headless` | required | |
| `kinds.<name>.models` | list of strings | none | without it the kind takes no model (opencode: the sandbox fixes it) |
| `kinds.<name>.default_model` | string | none | one of `models`; needs `models` |
| `kinds.<name>.opt_in_models` | list | none | models of `models` that only an explicit `--model` selects (MC-7); never a default, picker, project or rule model; needs `models` |
| `kinds.<name>.cache_ttl` | `5m`\|`1h` | `5m` | prompt cache TTL the kind's runs ask for; `1h` sets `ENABLE_PROMPT_CACHING_1H=1` in the run's Claude settings and is the TTL the cache-loss stats judge the kind's waits against (SF-46) |
| `kinds.<name>.effort_ladder` | list | none (off) | reasoning levels, low to high, of a Claude kind (e.g. `[medium, high]`); with two or more, a run's first red gate sends `/effort <second level>` in the warm session before the fix nudge, once per run; a red after it rolls over (AW-58) |
| `kinds.<name>.usage.command` | list of strings | required with `usage` | argv that prints the kind's usage reading as JSON (`quota.ParseReading`); quota-aware dispatch (QD-1) |
| `kinds.<name>.usage.five_hour_tokens`, `.weekly_tokens` | int ≥ 1 | required with `usage` | billable tokens a full 5-hour or weekly window holds |
| `kinds.<name>.usage.need_tokens` | int ≥ 1 | required with `usage` | a run's need while the ledger has fewer than `quota.MinNeedRuns` finished runs of its project, shape and model |
| `kinds.<name>.usage.warn_pct` | 1 to 100 | `80` (`config.DefaultUsageWarnPct`) | window share past which the owner is warned once per window (QD-8) |
| `kinds.<name>.usage.recheck` | duration | `10m` (`config.DefaultUsageRecheck`) | how long an unknown reading holds dispatch before it is read again (QD-4) |
| `kinds.<name>.weak` | bool | `true` with `endpoint`, else `false` | intake checks a task of the kind strictly ([intake](intake.md#weak-worker-kinds-scenarios-in-31-in-32), MC-19); a task that leaves a weak project kind keeps the project's model settings, and a model the new kind lacks is an error (MC-20) |
| `kinds.<name>.endpoint` | block | none | the Anthropic-compatible `/v1/messages` server of the kind (MC-9); see below |
| `kinds.<name>.endpoint.base_url` | URL | required with `endpoint` | `https`, or `http` to `localhost`, `127.0.0.0/8` or `[::1]`; no user info, query or fragment; port at most 65535 |
| `kinds.<name>.endpoint.models` | map | required with `endpoint` | alias to the endpoint's model id, at least one |
| `kinds.<name>.endpoint.config_dir` | absolute path | required with `endpoint` | Claude config directory of the kind's runs |
| `kinds.<name>.endpoint.key_file` | absolute path | none (no key) | holds the endpoint's key; never read at config load |
| `kinds.<name>.permission_mode` | `auto` \| `dontAsk` (`model.PermissionModes`) | `auto`; `dontAsk` with `endpoint` | claude's `--permission-mode` of the kind's runs (PM-16); `auto` beside `endpoint` and any mode on `opencode` are refused |
| `kinds.<name>.endpoint.host` | host name | none; required with a loopback `base_url` | the only host the kind's runs start on (MC-16, LD-33) |
| `picker.kind` | kind name | required with `picker` | |
| `picker.model` | string | required with `picker` | one of the kind's `models` |

An endpoint kind lists its models only in `endpoint.models`: the aliases are the kind's models for `default_model`,
`opt_in_models`, `model_rules` and every other model key, and `models` beside `endpoint` is refused. `config_dir` is
required so that its runs never use the owner's Claude login or allow rules; nothing else of `~/.claude` applies
either, so the owner's own deny and ask rules, hooks and sandbox there do not bind them. The `opencode` kind takes no endpoint,
since the design runs unmodified Claude Code. A bad block refuses the whole config, so a reload keeps the old one
(MC-11). Since a key or a password may sit in the wrong place, neither a schema error of `worker-kinds.yaml`
nor an error of an endpoint block repeats a value (MC-10); a reference error still names the model or kind it could not
resolve.

`permission_mode` is the mode the kind's runs start in. `auto` needs a Claude model and Claude's server-side verdicts,
so an endpoint kind never takes it: without the key an endpoint kind runs `dontAsk`, which denies whatever no allow
rule covers without waiting ([permission](permission.md#permission-mode-dontask), PM-15), and `auto` beside `endpoint`
refuses the config. A Claude kind may set `dontAsk` too; its runs are then decided the same way. The `opencode` kind
takes no mode, since its sandbox has its own permissions. An unknown mode, also in another letter case, refuses the
config without repeating the value (PM-16). A run keeps the mode it started in, recorded on its `run_started` event
(PM-18): a reload that changes `permission_mode` applies to runs started after it.

The design of an endpoint kind: its runs are unmodified Claude Code, never in permission mode `auto`, with fanin's
allowlist and the rules of `config_dir` as their only allow rules, and they start only while the endpoint answers;
reporting, fanin's hooks, gate, review and merge stay as they are. The launch below is built, with the permission mode and
without the allow rules of the repository. Not built yet: the check that the endpoint answers before a start.

`endpoint.host` is `local` or a host of `hosts.yaml`; `key_file` and `config_dir` are paths on it. A loopback
`base_url`, `http` or `https`, requires it: such a server is reachable from its own machine only. An unknown name is
not a config error; the tasks [wait](placement.md#the-allowed-hosts).

### Launch of an endpoint kind (MC-18, MC-21 to MC-25)

`runtime.Endpoint` in `internal/runtime/endpoint.go` holds the base URL, the model id behind the alias, `config_dir`
and the path of `key_file`. The scheduler sets it on the `RunSpec` of a worker and on the headless request of a plan
run, both by the worker kind, and of a pick and a triage by `picker.kind`: a run talks to the server its model name
belongs to. Reviews and verify runs keep their own models on the owner's account.

- **Environment.** `Endpoint.Env` sets `ANTHROPIC_BASE_URL`, `CLAUDE_CONFIG_DIR`, `CLAUDE_CODE_ATTRIBUTION_HEADER=0`
  (`runtime.EnvAttribution`; the attribution line at the start of the system prompt defeats a local server's prefix
  cache) and the endpoint's model id in `ANTHROPIC_MODEL` (main), `ANTHROPIC_DEFAULT_HAIKU_MODEL` (small),
  `CLAUDE_CODE_SUBAGENT_MODEL` and the `SONNET`, `OPUS` and `FABLE` variants of the default model, since a subagent
  that names an alias would else ask for a model the endpoint does not know. `--model` carries the same id.
- **Key.** Only the path of the key file is passed on (`FANIN_ENDPOINT_KEY_FILE`). A small `sh` wrapper reads the first
  line of the file at each start, exports it as `ANTHROPIC_AUTH_TOKEN`, drops the path and execs `claude`. So the key is
  in no argv, run settings, run directory or log. It is in the environment of `claude`, whose commands can read it.
- **No key file.** The token is the placeholder `runtime.NoEndpointKey`, so claude asks for no login.
- **The owner's credentials.** The wrapper unsets `CLAUDE_CODE_OAUTH_TOKEN`, `CLAUDE_CODE_OAUTH_TOKEN_FILE_DESCRIPTOR`,
  `CLAUDE_CODE_API_KEY_FILE_DESCRIPTOR` and every inherited variable that starts with
  `ANTHROPIC_`, `CLAUDE_CODE_USE_` or `CLAUDE_CODE_EXTRA_`, except the base URL and the model variables above. So no key,
  header or extra body reaches the endpoint, and no provider switch (Bedrock, Vertex, Mantle, ...) or
  `ANTHROPIC_UNIX_SOCKET` makes claude ignore the base URL. It goes by prefix because a new claude version adds names. It
  needs `env` and `sed`; when they list nothing, the run does not start.
- **Repository settings (MC-21).** Claude applies the `env` and `apiKeyHelper` of its settings files after the wrapper
  has cleaned the environment, so the wrapper puts `--setting-sources user` first in claude's arguments, for all three
  runtimes. `.claude/settings.json` and `.claude/settings.local.json` of the worktree, and the `settings.local.json` of
  the main checkout, are then not read by claude at all: neither their credentials nor their server, and also not their
  allow rules or hooks. A repository that guards files or commands with a hook of its own (`PreToolUse`) loses that
  guard in these runs. Its deny and ask rules are carried over (MC-23). The same flag leaves out the
  repository's skills, agents and `CLAUDE.md`; the worker prompt tells the run to work by `CLAUDE.md`, so it reads the
  file itself.
- **User settings (MC-21).** `settings.json`, `.claude.json` and `.config.json` in `config_dir` cannot be switched off,
  and their `env` wins over the process environment. If one has a key, at any depth, named `apiKeyHelper`, `primaryApiKey` (the key a
  Console `/login` stores) or like a
  variable the wrapper drops, or a key written with a `\u` escape, the run does not start: `runtime.ErrEndpointConfig`
  from `Endpoint.Ready` on this host, and the wrapper itself on every host. So does a file that cannot be read or
  checked (the wrapper needs `tr` and `grep`). The check runs at the start; a change during the run is not seen.
  Managed settings of the machine (`/etc/claude-code`) are its administrator's and are not checked.
- **The repository's deny and ask rules (MC-23).** `runtime.LocalRepoRules`, or `RemoteRepoRules` on a worker host,
  reads `permissions.deny` and `permissions.ask` of the files claude would have loaded: `.claude/settings.json` and
  `.claude/settings.local.json` of the run's directory, and `.claude/settings.local.json` of the main checkout. Nothing else
  of them is carried over. A headless run (plan, pick, triage) gets them as `--settings` with every ask rule as a deny rule. A
  worker gets them added to its run settings by `sched.Files.CarryRules`, once its worktree is there and before the
  start; in `dontAsk` an ask rule denies there too.
  - A path `/x` is relative to the run's directory in the repository's file only, so it becomes `//<directory>/x`;
    `[`, `]` and `\` in the directory become `?`, which matches them.
  - An exemption (`Read(!.env.example)`) is dropped, since in one list with fanin's rules it would lift those too. So
    the run is denied more than on the owner's account, never less.
  - A file that exists but cannot be read or parsed, or whose lists are no lists of strings, is
    `runtime.ErrRepoRules` and the run does not start: the task of a worker or plan run fails with the reason, a pick or
    triage takes its usual fallback. The files are read once, at the start.
  - Any other key that can restrict a run refuses the start with `runtime.ErrRepoRules`, which names the file and the
    key: `sandbox`, limits on MCP servers (`deniedMcpServers`, ...), plugins, skills, models and modes
    (`permissions.disableBypassPermissionsMode`, a `permissions.defaultMode` of `plan` or `dontAsk`), `agent`, and `env`
    variables that set claude itself (`CLAUDE...`, `DISABLE_...`, except those MC-21 drops). The code lists the keys
    that cannot restrict (`harmlessSettings` in `internal/runtime/reporestrict.go`, from the settings reference and
    schema of claude 2.1.354), so a key it does not know is refused too. A key with the value `null` counts as absent.
    `hooks` and other `env` variables are lost without an error ([ADR-0019](../adr/0019-workers-in-permission-mode-auto.md)).
  - `permissions.allow` in the run's settings is a list even when it is empty: with `null` claude ignores the whole
    block, denials included.
- **fanin's own settings (MC-22).** The run's `--settings` file is no setting source: its allowlist, denials, hooks and
  env apply as in any run and win over `config_dir`. A skill directory (`RunSpec.SkillDir`) is hidden by
  `--setting-sources user`, so `RunSpec.SkillArgs` also passes its `.claude` as `--plugin-dir`; the skill is then
  listed as `.claude:<name>`.
- **How it is tested.** `internal/runtime/endpoint_settings_integration_test.go` plants fake keys in each file and
  asserts the headers a stub server gets; `endpoint_rules_integration_test.go` has the server ask for a denied `.env`
  and asserts that its text does not arrive, with a control without the rules, where it does. CI has no claude, so a fake there loads settings the way claude 2.1.354 was
  measured to; `FANIN_TEST_REAL_CLAUDE=$(command -v claude) go test -tags integration -run Endpoint ./internal/runtime`
  runs the headless cases with the real one too. Run it after a claude update.
- **Where the wrapper sits.** hc and headless put it in front of `claude` in the command line. herdr starts the
  `claude` it finds on the pane's PATH, so the same script is a shim there ([herdr](runtime-herdr.md#endpoint-runs-mc-18-mc-24)).
- **Permission mode.** A worker runs `--permission-mode dontAsk` with the `unasked` hook in its settings
  ([permission](permission.md#permission-mode-dontask), PM-20): a call no rule covers is denied at once.
  `RunSpec.PermissionArg` never gives an endpoint run `auto`, whatever the spec says. Headless runs (plan, pick, triage)
  have no run settings and no hook; they pass `--permission-mode default`, where a call that would ask is denied, since a `defaultMode` of `auto` in the config directory's `settings.json` would win.
- **Fails closed (MC-24).** A key file that is missing, unreadable, no regular file or without a letter or digit on its first line is
  `runtime.ErrEndpointKey` before anything starts; the task of a worker or plan run fails with that reason, which names the file and never its
  content. For a worker on a remote host the wrapper refuses there, and its line is in the start error with the
  terminal's last lines. A failed pick or triage takes its usual fallback. An endpoint
  without base URL, model or config directory is `ErrInvalidSpec`.
- **Remote projects.** A worker on a remote host uses `key_file`, `config_dir` and `base_url` as seen from that host.
  Pick, plan and triage always run on the control host. With `endpoint.host` naming a worker host they are refused
  before the start (`ErrInvalidSpec`, `Endpoint.Host`), since the same loopback URL is another server there: a plan
  task fails with that reason, a pick or triage takes its usual fallback. Without `endpoint.host` they use the same
  values, so the control host needs the key file and the config directory too.
- A kind without an endpoint has the argv and environment it had before (MC-25).

`Config.WorkerModel(project, owner, picked)` gives the worker model (PK-5): the owner's, else the project's
`model`, else the picked one, else the kind's `default_model`; `""` for a kind without models. A model outside
the kind's `models` is `config.ErrModel`.

## Project settings

Project-only keys (not allowed under `defaults`):

| Key | Type | Default | Notes |
|---|---|---|---|
| `path` | absolute path | required | the clone on its host |
| `hosts` | list of names | required, or `host` | the hosts the project may use, `local` or names of `hosts.yaml`, at least one, no duplicates; the first is the home, where a task's first start goes ([kept host](kept-host.md)); restart-only |
| `host` | name | required, or `hosts` | `host: a` means `hosts: [a]`; both keys together are refused (`host-or-hosts`); restart-only |
| `host_paths` | map of host to `{path, worktree_dir}` | none | another clone or worktree dir on a listed host, absolute, at least one key per entry; an unlisted host is refused (`host-paths-listed`) ([placement](placement.md#hosts-of-a-project)); restart-only |
| `needs` | list of label names | none | what every task of the project needs of a host ([placement](placement.md#needs)); live |
| `needs_rules` | list of `{label, needs}` | none | needs added for a task that carries `label`; both keys required; live |
| `host_check` | shell command | none | proves the project's toolchain on a host; tasks start only where it [passed](placement.md#the-host-check); `fanin doctor` runs it too ([remote-hosts](remote-hosts.md#doctor-rh-29)); live |
| `rank` | `top` or `normal` | `normal` | the project's place among those that wait for one host's free slot ([placement](placement.md#order-of-the-waiters)), asked for with `placement.load: enforce`; any other value is a load error; live |
| `forge` | name | required | a forge of `forges.yaml` |
| `max_parallel` | integer ≥ 1 | required | workers that work at once (a gating task takes no slot, CH-9); replaces lanes (LN-2) |
| `fallback` | kind name | none | kind used when `worker_kind` is unavailable |
| `quota_fallback` | list of `{kind, model}` | none | candidates, in order, a run moves to when its own runway is too short (QD-6); each kind is a kind of `worker-kinds.yaml`, each model one of its `models` (none for a kind without models), no duplicates; live |
| `post_merge_hook` | string | none | command run after a merge, under the project lock |
| `pre_go_check` | string | none | command whose output goes with a ready PR before the owner's go |
| `pre_go_check_host` | ssh destination | none | run the check there over ssh with the branch and head SHA as arguments (GT-13); needs `pre_go_check` (rule `pre-go-host-needs-check`) |
| `pre_go_check_timeout` | duration | `30m` | kills a check past it (GT-13); needs `pre_go_check` |
| `verify` | list | none | the fast checks a worker runs with `fanin_verify`: each entry has `name`, `run` (a `sh -c` command in the run's worktree) and optional `heavy: true`, which runs it only while no other heavy step runs on the same host ([worker contract](worker-contract.md#verify), AW-17, AW-19) |
| `formal_verify` | map | `{timeout: 20m}` | the formal verification run: `timeout` (`20m`, positive); a project key only, never under `defaults`, an unknown key is an error ([formal spec](formal.md), FV-1, FV-2) |
| `verify_run` | map | none | opt-in fresh verify agent per PR head: `skill` (required), `required_for` (globs, `["**"]`), `host` (`local` only), `timeout` (`30m`), `model`, `maintain` (`schedule` weekly `M H * * D` or `off`, default `0 3 * * 1`; `on_mapped_merge`, default `true`; the `verify-maintain` loop reads it on its next pass, VF-29; `setup`, a shell command fanind runs in a maintain run's worktree before its worker starts, and `setup_timeout`, default `10m`, VF-59) ([verify spec](verify.md), VF-1 to VF-4); not the `verify` step list |
| `explore` | map | none | opt-in scheduled exploration run: `tool` (`bombadil`), `launch` and `cleanup` (required; a list or a string split on whitespace), `specs` (`[]`), `schedule` (daily `M H * * *`, `0 2 * * *`), `time_limit` (`20m`, at most `max_time_limit`, which is `2h` and at most 24h), `launch_timeout`, `deny_urls`, `confirm`, `keep_days`, `keep_bytes` ([explore spec](explore.md), EX-1); never under `defaults` |
| `quality` | map | none | quality ladder: `mirror`, `guard_paths` (a block needs `mirror`, a non-empty `guard_paths` or both), `preset`, `report`, `api_paths`, `promote_after` (`2`), `nightly`, `auto_task_limit` (`3`), `lesson_decay_weeks` (`8`), `lesson_budget_bytes` (`2048`) ([quality spec](quality.md), QL-1 to QL-3) |
| `pr_title_pattern` | regexp | none | the PR title must match it; fanind checks the title on each reported head and nudges the worker with the correction before the gate, no fix round counted (PH-9, PH-10) |
| `commit_trailers` | list of keys | none | trailer keys (`Spec`, ...) that at least one commit of the PR must each carry; checked like `pr_title_pattern`. Both rules are named in the worker prompt; after 3 nudges on one task the head is gated anyway (PH-12, PH-13) |
| `todo_file` | relative path | `TODO.md` | the checklist the picker reads: `- [ ] <ID> <title>` per open item, `- [x]` when done (PK-9) |
| `worktree_dir` | absolute path | checkout's parent | where fanind creates each run's worktree (SP-12) |
| `instructions` | string | none | standing rules appended to every worker prompt, at most 16 KiB; not with `instructions_file` (WI-1) |
| `instructions_file` | relative path | none | file of the checkout whose text is appended to every worker prompt; missing, empty, over 16 KiB or linked out of the checkout fails the task (WI-3, WI-4) |
| `review_checks` | list | none | extra review evidence; kind `render` attaches CI screenshots ([review spec](review.md), OC-10) |
| `clash_gapless` | list of regexes | `migrations/(\d{4})_` | the `clash_series` patterns whose numbers must stay gapless: the later PR of a clash waits, parked without a question, until the earlier open PRs of the series merge or close, then renumbers to main's next number (CH-45) |
| `reserve_numbers` | bool | `false` | workers reserve the numbers of the `clash_series` through `fanin_reserve`, and the gate turns a PR RED whose new numbered file uses a number its task did not reserve; a task above lower numbers of a gapless series that other open tasks hold parks until they merge, and a canceled holder's number is closed up by the holders above ([sched](sched-dispatch.md#reserved-number-wait-ch-71-to-ch-76), CH-71 to CH-76); off, clashes are repaired by renumbering ([sched](sched-dispatch.md#reserved-numbers-ch-48-to-ch-53), CH-48 to CH-53) |
| `clash_series` | list of regexes | `adr/(\d{4})-`, `migrations/(\d{4})_` | numbered series with one capture group for the number; two open PRs that add the same number in a series clash ([sched spec](sched.md), CH-31) |
| `source_paths` | list of patterns | none | the app code, its tests and their helpers; a red CI test that passed on main or on an earlier head of a PR whose diff touches none of them is nondeterministic: a fix task is queued and the worker is not nudged; unset, the rule is off ([sched spec](sched.md), TR-11) |
| `review_skip_paths` | list of patterns | none | a PR whose files all match is ready without a review run ([review spec](review.md), OC-17) |
| `review_screenshot_check` | string | unset | CI check whose green state on the head proves the PR body's image URLs ([review spec](review.md), OC-53) |
| `review_screenshot_hosts` | list of host or host/path-prefix | `raw.githubusercontent.com`, `github.com/user-attachments/` | hosts fanind fetches the PR body's screenshots from for the review ([review spec](review.md), OC-51) |
| `color` | palette name | derived from the name | the project's colour in every view: `blue`, `amber`, `violet`, `teal`, `rose`, `green`, `orange` or `cyan`; without it `internal/palette` derives `PALETTE[fnv1a32(name) % 8]`, or the next free colour when another project holds it (UI-4, UI-5) |

Settings, in a project file or under `defaults`:

| Key | Type | Default | Notes |
|---|---|---|---|
| `base` | string | `main` | the branch PRs aim at |
| `worker_kind` | kind name | `claude` | |
| `model` | string | none | checked against the kind's `models` |
| `review_skill` | string | `/pr-review` | |
| `review_model` | string | `sonnet` | model of the review run; under `review_kind: opencode` an opencode model (`provider/model`) |
| `review_timeout` | duration | `30m` | longest review run (OC-3) |
| `verify_timeout` | duration | `15m` | longest `verify` step, and longest wait of a heavy step for its host (AW-18, AW-19, AW-67) |
| `push_verify_timeout` | duration | `45m` | longest push guard hook: the verify tier it runs before a worker's `git push` (GD-1) |
| `permissions.allow` | list of strings | `Read`, `Glob`, `Grep`, `Bash(git status*)`, `Bash(git diff*)`, `Bash(git log*)`, `Bash(git show*)`, `Bash(ls*)`, `mcp__fanin` | Claude permission rules fanind writes into a run's settings as `permissions.allow`; a prompt none of them covers becomes an owner question, except one for `AskUserQuestion` (PM-1, PM-9, [spec](permission.md)). A project's list replaces the default, so list every entry you want. A blanket rule for `Bash`, `Edit`, `Write`, `MultiEdit` or `NotebookEdit` is refused at load |
| `review_kind` | `claude` \| `opencode` | `claude` | who reviews an opencode PR: the headless review once CI is green, or the sandbox (OC-11) |
| `arbiter` | `recommend` \| `decide` | `recommend` | how far the arbiter of a stuck review reaches: `recommend` sends its ruling to the owner question, `decide` lets it downgrade non-critical blockers to follow-ups, a task each when it has an impact (OC-28, OC-31) |
| `arbiter_model` | string | `opus` | model of the arbiter agent |
| `roles.picker.model` | string | the picker model of `worker-kinds.yaml` | picker model for this project; one of the picker kind's `models` |
| `roles.worker.model` | string | `model`, else the kind default | worker model; wins over `model`; one of the worker kind's `models` |
| `roles.reviewer.model` | string | `review_model` | review model; wins over `review_model` |
| `roles.planner.model` | string | the plan task's worker model | model of a plan run; one of the worker kind's `models` (MC-6) |
| `model_rules.shapes.<shape>` | string | none | default worker model per task shape `pr`, `analysis`, `decision`, `plan` (MC-1) |
| `model_rules.upgrade` | string | none | worker model of a task added with `--upgrade` (MC-1) |
| `model_rules.labels[]` | `{label, model}` | none | worker model of a task that carries `label`; the first listed label wins (MC-1) |
| `model_rules.paths[]` | `{glob, model}` | none | worker model of a task whose `allowed_paths` match `glob`; the first listed glob wins (MC-1) |
| `oc_merge` | `auto` \| `manual` | `auto` | a green opencode PR merges or waits for the go (OC-7) |
| `loop` | `bash` \| `fanin` | `bash` | who drives the workers: the bash orchestrator or `fanind` ([sched](sched.md)) |
| `stall_after` | duration | `15m` | no heartbeat for this long is a stall (AW-4) |
| `worker_timeout` | duration | `45m` | no heartbeat or result for this long ends the run (WD-1) |
| `worker_max_wall` | duration | `90m` | a working run this long past its start hands over to a fresh run (WD-5) |
| `unknown_status_limit` | duration | `30m` | a worker status unknown this long opens an owner question (WD-11) |
| `max_active_prs` | int ≥ 1 | `1` | most active PRs of the project; a further ordinary task waits (CH-8). Gating PRs count here but take no slot; `config validate` warns when it is not greater than `max_parallel` (CH-12) |
| `fix_lint_lines` | int ≥ 1 | `60` | most lint findings a fix nudge carries (GH-71) |
| `shared_red_min_prs` | int ≥ 0 | `2` | open PRs red on one cause key that open a branches ci hold with one fix; 0 is off (FX-3) |
| `intake.min_text_chars` | int ≥ 0 | `600` | a task text shorter than this draws an intake warning; `0` turns the length check off ([intake](intake.md#thin-task-check-scenarios-in-14-to-in-18), IN-14) |
| `default_allowed_paths` | list of scope paths | none | `allowed_paths` of an owner task queued without `allowed_paths`; validated as `--allow` is (`pathglob.Validate`); live, later tasks only ([intake](intake.md#default-scope-scenarios-in-22-to-in-23), IN-22, IN-23) |
| `intake.strict` | bool | `false` | a thin-task finding refuses the task even with `accept_warnings` (IN-15, IN-26) |
| `intake.weak_max_paths` | int ≥ 1 | `3` | the most production paths a task of a weak worker kind may name before `too_wide` ([intake](intake.md#weak-worker-kinds-scenarios-in-31-in-32), IN-31, MC-19) |
| `fix_lane_slots` | int ≥ 1 | `2` | most running fix-lane tasks; a parked one holds no slot; a further one, expedites included, waits in lane order (CH-19 to CH-22) |
| `return_slots` | int ≥ 0 | `0` | slots past `max_parallel` only gate returns use; new work never takes them; sized from `return_slot_wait_p50`/`p85` (CH-54) |
| `serial` | bool | `false` | one task at a time through its merge: a task with an open PR or a live run (asking, parked, gating, in a fix round) holds the project until it merges, is canceled or ends; only its continuation, a plan task and the fix lane start beside it, a `high` task too waits ([sched](sched-admission.md#serial-projects-ch-58-ch-59), CH-58) |
| `serial_parallel` | `off` \| `disjoint` \| `lanes` \| `optimistic` | `off` | with `serial: true`, `disjoint` lets a task whose `allowed_paths` share no path with any holder's (live run or open PR) take a further slot, up to `max_parallel` holders; a task without `allowed_paths` never counts as disjoint; a widening into another holder's paths goes to the owner, never to a replacement, unless the files are companions, which fanind adds itself ([gate](gate.md#companions-another-started-task-holds-scenarios-sc-37-sc-38), SC-37, SC-38) ([sched](sched-admission.md#disjoint-tasks-beside-the-holder-ch-60-to-ch-62), CH-60); `lanes` lets one task per lane of `lanes` hold the project, whatever the other lanes hold ([sched](sched-admission.md#one-task-per-lane-ch-64-to-ch-69), CH-64); `optimistic` lets any task, whatever its `allowed_paths`, start while fewer than `max_parallel` tasks hold the project, with the widening rule of `disjoint` ([sched](sched-admission.md#any-task-beside-the-holders-ch-91-to-ch-94), CH-91); `config validate` refuses it without `serial: true` and with `max_parallel` below 2 (rule `optimistic`, CH-94) |
| `chain.stack` | bool | `false` | a queued task whose only unfinished `after` task is `gating` with a PR starts on a branch from that PR's head, also with `serial: true` ([sched-stack](sched-stack.md#start-ch-118-ch-119), CH-118); an unknown key under `chain` is a load error; advice with `max_parallel: 1`: `return_slots: 1`; `true` is refused (`ErrChainStack`) at load, start and reload, under `defaults` and per project, until fanin also holds the PR of a stacked task back, syncs and lands stacked branches |
| `lanes` | list of `{name, paths}` | none | with `serial_parallel: lanes`, the lanes: one task per lane holds the project; a task belongs to the first lane whose `paths` cover its `allowed_paths` outside `docs/**`, `cmd/**/testdata/**` and `quality/**`, else to the one lane without `paths`, the default lane (CH-65). `config validate` refuses lanes without `serial_parallel: lanes`, that mode without `serial: true`, fewer than two lanes, a name twice, not exactly one lane without `paths`, an invalid path, `max_parallel` other than the lane count and `max_active_prs` below it (rule `lanes`, CH-67) |
| `backlog_pull` | `off` \| `fixes` | `off` | `fixes` lets a free slot within `max_parallel` that no queued task can take queue one backlog task of type `fix` or `perf` that could start at once, by the checks of a queued task; nothing is pulled while a milestone is open, the plan quota is low or unreadable, or a pulled task has not started; `off` leaves the backlog to the owner ([sched](sched-dispatch.md#backlog-pull-ch-120-to-ch-125), CH-120 to CH-125). Any other value fails `config validate` naming `backlog_pull` |
| `max_parked_prs` | int ≥ 0 | `2` | most parked PRs; at the ceiling no ordinary task starts; the owner is asked only about a parked PR without its own question (CH-8) |
| `loop_stall_after` | duration | `30m` | a project with a ready task, no worker and no event this long opens a stalled-loop owner question (WD-13) |
| `scope_shared_paths` | list of exact files | none | files any task may change without owning them, only to tighten them; no glob, directory, workflow, CI guard or secret file (`config.ErrSharedPath`) ([gate](gate.md#shared-paths-scenarios-sc-34-to-sc-36), SC-34 to SC-36) |
| `scope_companions` | list of `{when, allow}` globs | none | a file matching `allow` that another started task holds is widened into when the task owns a file matching `when`; an `allow` that can reach a workflow, CI guard, protected, `quality.guard_paths` or owner-path-list path is an error (`config.ErrCompanion`) ([gate](gate.md#companions-another-started-task-holds-scenarios-sc-37-sc-38), SC-37) |
| `scope_mode` | `enforce`, `advise` | `enforce` | `advise` makes a task's `allowed_paths` a hint for lane, order and review: a file outside refuses no push, does not turn `fanin/scope` red and raises no question, except a fixed protected path and a loosened shared path (SC-65); learn, webhook and verify-maintain tasks keep the fence; read only from fanind's config ([gate](gate.md#scope-as-a-hint-scenarios-sc-57-to-sc-64), SC-57) |
| `scope_auto_widen` | bool | `true` | fanind adds exact files outside a task's `allowed_paths` itself when `scope.CheckWiden` passes; off, every widening is a scope question ([gate](gate.md#fanind-widens-on-its-own-scenarios-sc-4-to-sc-8), SC-4, SC-5) |
| `auto_answer` | any | none | moved key: never refuses a start, marked `(no effect)` by `config effective`; taken over once into the [autonomy policy](autopilot.md#the-moved-key-auto_answer) (AU-22) |
| `auto_answer_grace` | duration | `5m` | how long such a question waits for the owner first (OA-23) |
| `lessons.window` | duration | `168h` | how far back the red gate verdicts are counted for the worker checklist ([prompt](prompt.md#lessons), RC-2) |
| `lessons.max` | 0–8 | `5` | most red causes the checklist names; `0` turns it off (RC-2, RC-5) |
| `lessons.memory_chars` | 0–16000 | `1500` | budget of the project's lessons memory in rendered characters; past it the entry with the fewest hits, then the oldest, is evicted; `0` turns the memory off ([prompt](prompt.md#lessons-memory), RC-11) |
| `lessons.lines.<cause>` | string, one line, ≤ 200 | none | the project's own rule for a cause in place of the shipped template; `<cause>` is a lesson key, never `infra` or `other` (RC-3) |
| `learn.enabled` | bool | on with `learn.allowed_paths` | `false` turns learning off; `true` without `allowed_paths` parks the learn task in the backlog and asks the owner ([learn](learn.md), LR-6) |
| `learn.threshold` | 2–100 | `10` | distinct tasks with one cause within `lessons.window` that queue a learn task (LR-1, LR-31) |
| `learn.max_open` | 1–5 | `1` | open learn tasks per project over all causes, curate tasks included ([learn](learn.md#limits), LR-25) |
| `learn.max_per_week` | 1–20 | `3` | learn tasks created per project in the last 7 days (LR-26) |
| `learn.max_tokens_per_week` | ≥ 1000000 | `20000000` | billable tokens of learn tasks in the last 7 days at which nothing more is queued (LR-27) |
| `learn.evidence` | 1–10 | `5` | newest red verdict texts the learn task carries (LR-4) |
| `learn.min_tasks` | 1–1000 | `5` | tasks that must run in the project after a learn merge before its fix is judged; fewer is `inconclusive` (LR-11) |
| `learn.min_drop` | 1–100 | `50` | fall in percent of the cause's reds per task that makes a learn fix `effective` (LR-11) |
| `learn.curate_after` | 1–100 | `5` | learn merges since the last curate task that queue the next one ([learn](learn.md#curate-task), LR-15) |
| `learn.instruction_budget` | ≥ 1 | none | characters of the Markdown files (instructions and skills) under `learn.allowed_paths` above which a curate task is queued once a learn task merged since the last one; unset means no budget trigger (LR-16) |
| `learn.allowed_paths` | scope paths | none | the learn task's `allowed_paths`; an entry that reaches a workflow directory, `scripts/check-*`, `quality.guard_paths`, `secrets/`, `Makefile`, `.golangci*`, `.claude/settings*.json`, `.claude/hooks/`, `.claude/skills/pr-review/`, `.claude/overlay/pr-review.md` or `shared/claude/` is a config error (so is `.claude/skills/`; name `.claude/skills/<skill>/`) (LR-7) |
| `budgets.fix_rounds_per_run` | integer ≥ 0 | `2` | C-BUDGET |
| `budgets.rollover_pct` | 1–100 | `75` | context use that rolls over to a fresh run |
| `budgets.max_tokens_per_run` | integer ≥ 1 | `3000000` | billable-weighted tokens ([handover](handover.md)) |
| `budgets.max_runs_per_task` | integer ≥ 1 | `3` | |
| `budgets.cold_handover_tokens` | integer ≥ 0 | `60000` | smallest last context that a gate red after a wait past the cache TTL hands over to a fresh run instead of nudging the cold session; `0` turns it off ([worker lifecycle](worker-lifecycle.md#cold-gate-wake-aw-64), AW-64) |
| `budgets.state.reported` | duration | `2m` | a reported run whose task does not reach the gate (WD-28) |
| `budgets.state.gate_read` | duration | `2m` | a gating task without a verdict or a CI wait (WD-28) |
| `budgets.state.review_start` | duration | `10m` | a head that misses only the review, with no review run (WD-28) |
| `budgets.state.ci_pending` | duration | `2h` | pending checks that run without a new verdict or a changed reading (WD-28, WD-33) |
| `budgets.state.ci_backlog` | duration | `8h` | a head whose pending check runs all wait for a runner, none running: one note that recommends waiting (WD-33) |
| `budgets.state.queued_blocked` | duration | `24h` | a queued task behind a stuck `after` task, a stuck PR that blocks it or the parked ceiling (WD-28, WD-38) |
| `budgets.state.owner_reminder` | duration | `24h` | a non-retryable `needs_owner` or `paused` task: a reminder note (WD-28) |
| `stop_requires_base` | `always` \| `overlap` | `overlap` | a run with an open PR that is behind the base may stop: `overlap` refuses only when the forge reports the PR conflicting or the base's new commits touch a file the PR changes (an unreadable answer refuses); `always` refuses every behind branch (GD-9) |
| `post_merge_fail` | `hold_merges` \| `stop_all` | `hold_merges` | what a failed `post_merge_hook` holds: merges, or merges and new workers (MG-9) |
| `post_merge_hook_timeout` | duration | `30m` | a `post_merge_hook` past this is killed and counts as failed (MG-10) |
| `hook.retry` | bool | `true` | a `post_merge_hook` a restart cut off runs once more with attempt 2; `false` keeps the unknown-state hold (MG-21, RP-26) |
| `merge.lock_wait` | duration | `1h` | a merge waits this long for the project lock, then goes to the owner (MG-2) |
| `merge.lock_lease` | duration | `10m` | lease of the merge lock, renewed while held; a dead holder frees it after this (MG-3) |
| `merge.retry_attempts` | int | `3` | retries (0–10) of an expired pre-go or merge lease and of a store error in the merge, after 1, 2, 4 min…; then the owner is asked (MG-22, RP-27) |
| `merge.conflict_runs` | int | `2` | fresh runs (0–10) of a task whose merge the forge refused as not mergeable; each merges the base into the branch, runs the CI mirror and pushes; then the owner is asked, recommending `resume` (MG-23) |
| `merge.moved_rounds` | int | `3` | consecutive merges (1–10) the forge refuses because the PR head moved after the gate (fanind's own base syncs do not count, MG-37); each drops the old verdict and gates the new head, the last asks the owner (MG-36) |
| `merge.policy` | `auto` \| `go` | `auto` | `auto` merges a green PR without the owner except a release PR (MG-13) and a guard loosening (QL-6); `go` turns every verdict that would merge on its own into a ready verdict for the owner's go (MG-12) |
| `merge.auto_paths` | list of globs | none | under `go`, a PR whose changed files all match merges without the go; each entry is checked like `allowed_paths` (rule `glob-valid`) (MG-12) |
| `merge.trailers` | list of strings | none | `Key: Value` lines (schema pattern `^[A-Za-z0-9-]+: \S.*$`) that end every squash commit body (MG-6) |
| `merge.release_freeze` | `off` \| `auto` | `off` | `auto` opens a `release` hold on the PR of the owner's go on a release PR (MG-31) |
| `merge.release_branches` | list of globs | none | head branches of release PRs besides `release-please--branches--*`; such a PR waits for the go (MG-13) |
| `merge.head_only_checks` | list of strings | none | check names that judge only the head commit; a base red on these alone opens no ci hold and does not hold a merge (MG-8) |
| `gate.github.watch_timeout` | duration | `30m` | length of one wait on pending checks, read every 30 s (GH-7) |
| `gate.github.settle` | duration | `20s` | pause before the re-read once pending checks settled |
| `gate.github.advisory_wait` | duration | `20m` | wait on a pending check outside `gate.required_checks`, then the gate goes on and notes it (GH-23) |
| `gate.github.required_wait` | duration | `15m` | longest wait on a required check that has not started on the head, then the gate ends RED `never_started` (`required check <name> never started on <sha>`) for that PR only, or asks the worker to merge the base when the head is behind it (GH-59); never ends while a workflow run of the head is queued or in progress (GH-29); required checks are `gate.required_checks` plus those the base branch's protection and rulesets require (GH-27) |
| `gate.github.max_waits` | integer ≥ 1 | `12` | pending waits before RED; see [`gate.md`](gate.md) |
| `gate.github.status_url` | URL | `https://www.githubstatus.com/api/v2/components.json` | Statuspage components endpoint polled during a forge CI outage (runs ended in `startup_failure`); unreadable keeps the merge hold (GH-56) |
| `gate.github.status_component` | string | `Actions` | component of `status_url` that must report `operational` before the failed runs are rerun once and the merge hold lifts (GH-56) |
| `gate.github.status_interval` | duration | `5m` | how often the status page is polled during a forge CI outage (GH-56) |
| `gate.github.cancel_rejected_ci` | boolean | `true` | cancel the CI runs still going on a PR head once its review is not ready and the worker was sent back to change the code; they are rerun when the same head turns out ready (GH-121 to GH-123); see [`gate.md`](gate.md#ci-fanind-stopped-scenarios-gh-121-to-gh-124) |
| `gate.gitea.poll_interval` | duration | `60s` | (GT-4) |
| `gate.gitea.noci_after_polls` | integer ≥ 1 | `5` | polls without a status before `NOCI` |
| `gate.gitea.max_polls` | integer ≥ 1 | `40` | polls of running checks before RED |
| `gate.network_outage` | duration | `2h` | longest forge network outage (refused, DNS, timeout, 5xx) the gate waits out with backoff capped at 10 min, using up no wait; then one retryable owner question with `retry gate` recommended (GH-57). Also bounds a worktree-preparation `git fetch` network outage before a spawn (SP-32) |
| `gate.rate_limit_resets` | integer ≥ 1 | `3` | guessed forge rate-limit resets in a row the gate waits out (task stays gating, reads again at the reset plus 5 s; a reset the forge named is not counted, GH-103, but such limits end the gate the same way after 6 h without a good read); a limit past them ends the gate `gate unreachable` with the count and asks once (GH-94) |
| `gate.required_checks` | list of names | none | checks a PR head must post; a missing one is pending, then RED `unposted` (GH-22) |
| `gate.full_checks` | list of names | none | GitHub: the costly checks; without them a head is [quick green](gate.md#quick-green-and-all-green-scenarios-gh-118-gh-119) at most, and a merge needs the state success of each on that head (GH-118). A name that starts with `fanin/` and a project on another forge are load errors (rule `full-checks`); `[]` turns a value of `defaults` off |
| `gate.review_parallel` | bool | `true` | GitHub: the review of a head starts with its gate turn, in parallel with CI; green needs both on the same head; `false` reviews only after green CI (GH-44 to GH-48) |
| `gate.guard_check` | `{mode, model, timeout}` | mode `off`, model `opus`, timeout `15m` | `mode` is `off`, `shadow` or `on`; nothing reads the key yet. A project key only: under `defaults` it is a load error, as is `shadow` or `on` without `gate.owner_paths_file` and without `quality.guard_paths` (`config.ErrGuardCheck`). The schema holds no `default` for it: the values of a missing key live in `internal/config/guard_check.go`, so a schema change cannot turn the check on. `config effective` prints a set block with every key filled and omits an unset one (QL-49, QL-50) |

A duration is a Go duration string with a non-zero leading number (`90s`, `15m`, `1h30m`).

## triggers.yaml

| Key | Type | Default | Notes |
|---|---|---|---|
| `webhooks.<name>.kind` | `forge` \| `alert` \| `release` | required | served at `POST /api/v1/webhooks/<name>` |
| `webhooks.<name>.project` | project | required | the task's project; for `release` the released project |
| `webhooks.<name>.secret_env` | variable name | required | holds the HMAC secret; unset refuses the start |
| `webhooks.<name>.label` | string | none | required for `forge`, refused otherwise |
| `webhooks.<name>.model` | string | none | one of the project's kind's `models` |
| `cron.<name>.project` | project | required | |
| `cron.<name>.every` | duration | required | the first run is due one interval after the entry is first armed |
| `cron.<name>.task`, `.analyze` | string | one required | owner task or owner question |
| `cron.<name>.model` | string | none | as above |
| `release.project` | project | required with `release` | the config repo; its `base` is read |
| `release.compose_glob` | git pathspec | `modules/*/docker-compose.yml` | where the compose modules live |
| `release.registry` | string | `ghcr.io` | the image is `<registry>/<owner>/<repo>` |
| `release.model` | string | `sonnet` | model of the bump task; must be a model of the target's kind |

A `release` webhook needs the `release` section (`release-known`). Every named project must exist
(`project-known`) and every model, defaults included, must be one of its kind's `models` (`model-known`).

## Runtime reload

`fanind` holds its config in a `config.Live` (`internal/config/live.go`): an atomic pointer every consumer reads
through the `config.Source` interface (`Current() Config`). A `Config` value is itself a fixed `Source`, so tests and
one-shot commands pass the value. A reload (`internal/reload`, SCENARIOS CR-1 to CR-10) is triggered by
`POST /api/v1/config/reload` ([api](api.md)) or SIGHUP ([daemon](daemon.md)) and runs one at a time:

1. `config.Load(dir)` on the same directory, with the same validator as the start. Any error (`ErrRead`, `ErrInvalid`,
   a truncated file, a missing `fanin.yaml`) is `reload.ErrConfig`: nothing is applied, no event is written (CR-2, CR-3).
2. `config.Diff(old, next)` lists every changed key with its class (table below). Restart-only keys are copied back
   from the old config (`config.KeepRestartOnly`) and reported as kept (CR-4); the reload never half-applies.
3. The consumers check the config before anyone takes it: the forge hook re-reads the `token_file` of every forge
   with a client and refuses the reload naming the path when one is unreadable or empty (CR-14; the old tokens
   stay, the new ones replace them only in `Apply`, CR-13); without a scheduler a `loop: fanin` project is refused
   naming the restart (CR-10); the forge resolver refuses a project whose forge has no client (clients are built at
   start). Then the scheduler takes it on its loop (`Scheduler.Reconfigure`, [sched](sched-reconcile.md#reconfigure-cr-5-to-cr-8-cr-11))
   or refuses it as `sched.ErrLiveTasks`. Every refusal is `reload.ErrRefused` and leaves the old config everywhere.
4. The live source is swapped whole, the forge resolver gets the new project set, and a `config_reloaded` event
   without a project is appended; its detail is the one-line summary, also the command's answer:
   `live: projects.beta.max_parallel; next run: projects.beta.model; kept until restart: listen` or `no changes`.
   A reload applied but not recorded is `reload.ErrUnrecorded` (500).

Key classes (`internal/config/diff.go`; `TestDiffClassifiesEveryProjectKey` keeps every project key classified; `TestDiffClassifiesEveryTopLevelKey` does the same
for the top-level keys and fails on a class that names no key, CR-12):

| Class | Keys | Why |
|---|---|---|
| live: in effect at the reload | `models`, `prices`, `subscription`, `local_labels`, `local_max_workers`, `placement`, `hosts` (`labels` and `max_workers` included), `worker_kinds`; a project added or removed; per project `max_parallel`, `max_active_prs`, `max_parked_prs`, `scope_mode`, `shared_red_min_prs`, `fix_lane_slots`, `return_slots`, `serial`, `serial_parallel`, `backlog_pull`, `lanes`, `chain`, `fix_lint_lines`, `budgets`, `clash_series`, `clash_gapless`, `reserve_numbers`, `merge`, `intake`, `default_allowed_paths`, `loop_stall_after`, `scope_auto_widen`, `scope_shared_paths`, `scope_companions`, `auto_answer`, `auto_answer_grace`, `lessons`, `learn`, `gate`, `quality`, `permissions`, `color`, `needs`, `needs_rules`, `host_check`, `rank` | read from the current config on every scheduler step, API call or hook call; nothing is copied at start. A lowered limit stops no worker (CR-6), a raised one starts queued tasks on the next step (CR-7) |
| next run: in effect for runs started after the reload | per project `worker_kind`, `worker_runtime`, `fallback`, `model`, the `review_*` keys, `stall_after`, `worker_timeout`, `worker_max_wall`, `unknown_status_limit`, `oc_merge`, `post_merge_*`, `pre_go_check`, `pre_go_check_host`, `pre_go_check_timeout`, `verify`, `verify_timeout`, `push_verify_timeout`, `verify_run`, `explore`, `formal_verify`, `todo_file`, `worktree_dir` (a project without `host_paths`), `roles`, `model_rules`, `instructions`, `instructions_file`, `review_checks`, `review_skip_paths`, `source_paths`, `review_screenshot_hosts`, `review_screenshot_check` | copied into the run (its prompt, worker, timers, worktree) when it starts; a live run keeps what it started with |
| restart only: kept at the old value, named in the answer | `listen`, `store`, `log`, `owner_token_env`, `queue_token_env`, `owner_confirm_token_env`, `metrics_token_env`, `notify`, `redaction`, `trusted_proxy`, `self_deploy`, `forges` (a `token_file` is the exception: its content is re-read at each reload), `picker`, `triggers`; per project `path`, `host`, `hosts`, `host_paths`, `worktree_dir` (with `host_paths`), `forge`, `base`, `loop` | they shape what is built once at start: the listener, the store, the logger, the forge clients and their tokens, the trusted proxy, the self-deploy trigger, the picker, the webhook and cron loops, each project's checkout and the scheduler's project set |

A project enters or leaves the scheduler only while it has no task past `queued` (CR-5, CR-8); the forge of a new
`loop: fanin` project must already have a client, so a new forge needs a restart. A project on a remote host
cannot get `loop: fanin` by a reload either.

## Retired keys

| Key | Hint |
|---|---|
| `lanes` (a list of lane names), `lane` | slots replace lanes: set `max_parallel`; a list of `{name, paths}` is the `lanes` of `serial_parallel: lanes` |
| `machine` | use `host` |
| `oc-merge` | use `oc_merge` |
| `review` | use `review_skill` |

## Secrets and the effective config

The config holds secret names only (`owner_token_env`, `queue_token_env`, `owner_confirm_token_env`, `metrics_token_env`,
`token_env`; upper-case variable names).
`Config.Effective(project, secrets)` resolves one project with its host, forge and worker kind; each secret
appears as `{env, set}`, where `set` comes from the `config.Secrets` lookup. `Effective.WriteYAML` prints it and
never holds a value (GT-10).

`fanin config effective [--json] <project>` prints it through `Config.Explain`: every value gets a line comment
with its origin (`projects/x.yaml:5`, `fanin.yaml:9`, `hosts.yaml:3`, `default`, `built-in`, `environment`).
`Load` records the line of every key of every file for this. Keys follow the struct order, JSON keys are sorted
and carry the origins by JSON pointer under `origins`. An unknown project is a usage error (exit 2);
`fanin config validate [DIR]` exits 1 on an invalid config (ST-4).

## schema-check

`make schema-check` (part of `make ci`) runs `go run ./internal/config/cmd/schemacheck config/examples`, which
loads each directory it is given and exits 1 on the first error.

## store_budget

`store_budget` in `fanin.yaml` (not under `store`, which is the database path) sets the budgets of the database size
alarm ([observability](observability.md#database-size-budget-scenarios-ob-27-to-ob-29), OB-28): `size_mb` (default
500), `wal_mb` (default 64) and `growth_per_day_mb` (default 50), each an integer of at least 1. Restart class.

## Timing relations

`Config.TimingViolations` (`internal/config/timing.go`) checks every relation below in one place; `fanin config
validate` prints each broken one as an error naming the project, both keys with their values and the fix, and exits
1 (CH-43, CH-44). `config.Load` does not refuse them, so a running config is never made invalid by a relation added
later; `drain_timeout` against the unit's stop timeout is also a load rule (`drain-timeout`). A key at zero is off
and breaks no relation.

| Relation | Why |
|---|---|
| `stall_after` < `worker_timeout` | a run is called stalled before it is ended |
| `worker_timeout` ≤ `worker_max_wall` | the timeout can still end a run before the hand-over to a fresh one |
| `loop_stall_after` ≥ `stall_after` | the watchdog does not ask the owner before a stalled run is detected |
| `verify_timeout` ≤ `push_verify_timeout` | one verify step fits in the push guard hook that runs all steps |
| `drain_timeout` ≥ `review_timeout` (each project) | a stop does not cut a review that was still within its limit |
| `drain_timeout` < `TimeoutStopSec` (`config.StopTimeout`, 45m) | systemd does not kill `fanind` mid-drain |

Not a key, so not checked: the lease of a background activity is its own limit plus `sched.LeaseSlack` (10m,
WD-9), derived in code, and there is no reconcile interval key.
