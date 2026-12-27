## Config reload

A config change takes effect without a restart: `fanin config reload` (owner API) or SIGHUP loads the directory
with the same validator, swaps the config atomically and records what changed ([spec](spec/config.md#runtime-reload)).

**CR-1**
- Given: a running fanind and a changed config directory that loads.
- Then: the reload applies every live key at once and every next-run key to the runs started after it, and appends a
  `config_reloaded` event (no project) whose detail lists the changed keys by class; the ack carries the same text.
- Source: owner order 2026-12-03. Test: `internal/reload/reload_test.go`, `internal/config/live_test.go`,
  `internal/config/diff_test.go`, `internal/store/daemon_event_test.go`. Mark: CHANGES (new).

**CR-2**
- Given: a reload of a directory that breaks the schema or a reference.
- Then: the reload is refused with the validator's error (`config.ErrInvalid`, 400), nothing is applied and no event
  is written; fanind keeps running with the old config.
- Source: owner order 2026-12-03. Test: `internal/reload/reload_test.go`, `internal/api/config_route_test.go`. Mark: CHANGES (new).

**CR-3**
- Given: a reload while a file is half written (truncated YAML) or `fanin.yaml` is missing.
- Then: the reload is refused like CR-2 (`config.ErrInvalid` or `config.ErrRead`); the old config stays.
- Source: owner order 2026-12-03. Test: `internal/reload/reload_test.go`. Mark: CHANGES (new).

**CR-4**
- Given: a reload that changes a restart-only key (`listen`, `store`, `forges`, a project's `path`, ...) next to live keys.
- Then: the live keys are applied, the restart-only keys keep their old value, and the ack and the event name them as
  kept until the next start.
- Source: owner order 2026-12-03. Test: `internal/reload/reload_test.go`, `internal/config/diff_test.go`. Mark: CHANGES (new).

**CR-5**
- Given: a reload that drops a `loop: fanin` project.
- Then: with a task of it running, gating or waiting on the owner (or a picker in flight) the reload is refused
  (`sched.ErrLiveTasks`, 409) and nothing changes; without, the project leaves the scheduler and its queued tasks stay
  queued in the store.
- Source: owner order 2026-12-03. Test: `internal/sched/reconfigure_test.go`, `internal/reload/reload_test.go`. Mark: CHANGES (new).

**CR-6**
- Given: a reload that lowers `max_parallel` under running workers.
- Then: no running worker is stopped; no new worker starts until the live runs are below the new limit.
- Source: owner order 2026-12-03. Test: `internal/sched/reconfigure_test.go`. Mark: CHANGES (new).

**CR-7**
- Given: a reload that raises `max_parallel` while a task is queued.
- Then: the scheduler starts the queued task in its next step.
- Source: owner order 2026-12-03. Test: `internal/sched/reconfigure_test.go`. Mark: CHANGES (new).

**CR-8**
- Given: a reload that adds a `loop: fanin` project.
- Then: the scheduler drives it from the next step (cursor at the last event, its ci holds armed) and the intake accepts
  its tasks; a project on a remote host, or one with live tasks from an earlier fanind, is refused with the reason.
- Source: owner order 2026-12-03. Test: `internal/sched/reconfigure_test.go`, `cmd/fanind/reload_test.go`. Mark: CHANGES (new).

**CR-9**
- Given: `fanin config reload` against a running fanind, or a SIGHUP to it.
- Then: both run the same reload; the CLI prints the ack's detail, a refusal exits 1 with the reason, and SIGHUP logs the
  result.
- Source: owner order 2026-12-03. Test: `cmd/fanin/cmd_config_test.go`, `cmd/fanind/reload_test.go`,
  `internal/api/config_route_test.go`. Mark: CHANGES (new).

**CR-10**
- Given: a fanind started without a `loop: fanin` project (no scheduler) and a reload that adds one.
- Then: the reload is refused and names the restart; the rest of the config stays as it was.
- Source: owner order 2026-12-03. Test: `internal/reload/reload_test.go`. Mark: CHANGES (new).

**CR-11**
- Given: a reload while the scheduler loop takes no posts (a step blocked on a slow call).
- Then: `Reconfigure` waits at most `ReloadWait` (30 s, on the injected clock) for the loop to take the config, then
  refuses it as `ErrLoopBusy` ("scheduler busy, reload not applied"); the live config, the scheduler and the
  hooks are unchanged, and `fanin config reload` reports the refusal (409, as CR-9). Once the loop took the config,
  the caller waits for its answer.
- Source: owner task fanin-692 (2026-12-07). Test: `internal/sched/reconfigure_test.go`,
  `internal/reload/reload_test.go`. Mark: CHANGES (new).

**CR-12**
- Given: the keys of `fanin.yaml` and the reload class of each top-level key (`internal/config/diff.go`).
- Then: every key except `defaults` has a class and every class names a key, so a new top-level key cannot be
  added unclassified and a removed key leaves no stale class; the completeness test fails naming a key without a
  class and a class without a key.
- Source: owner task fanin-504 (arch review E28). Test: `internal/config/diff_test.go`. Mark: CHANGES (new).

**CR-13**
- Given: a forge with `token_file` (an absolute path) instead of `token_env`; the file's content, trimmed, is the
  token.
- Then: a reload re-reads the file of each unchanged forge and the forge clients use the new token from then on,
  without a restart; `token_env` keeps being read once at start (the environment of a running process cannot
  change).
- Source: owner task fanin-504. Test: `internal/config/forgetoken_test.go`, `internal/forge/secretreplace_test.go`,
  `cmd/fanind/forgetokenfile_test.go`. Mark: CHANGES (new).

**CR-14**
- Given: a `token_file` that is missing, unreadable or empty.
- Then: at start fanind refuses to run naming the path; on reload the reload is refused (`ErrRefused`, 409) naming
  the path, and the running config and the running token stay as they were.
- Source: owner task fanin-504. Test: `internal/config/forgetoken_test.go`, `cmd/fanind/forgetokenfile_test.go`.
  Mark: CHANGES (new).

**CR-15**
- Given: a forge in `forges.yaml`.
- Then: it names exactly one of `token_env` and `token_file`; neither, both or a relative `token_file` is a config
  error.
- Source: owner task fanin-504. Test: `internal/config/forgetoken_test.go`. Mark: CHANGES (new).

**CR-16**
- Given: a project with `loop: fanin` whose `host` is not `local` and lacks a worker key in hosts.yaml.
- Then: `fanin config validate`, a start and a reload refuse the config (`ErrInvalid`) naming the project and the key
  `/host`, with rule `remote-host-keys` and the missing key; the running config stays. A `loop: fanin` project on `local`
  or on a host with all keys, or a `loop: bash` project on a remote host, passes.
- Source: owner task fanin-858 (arch review E44). Test: `internal/config/config_test.go`,
  `internal/reload/reload_test.go`. Mark: CHANGES (new).

**CR-17**
- Given: a reload behind a line of finished background results, on a loop whose steps take seconds.
- Then: the loop takes the line and the reload in one turn (OB-46), well within `ReloadWait`. When the reload removes a
  project whose task ended in the same turn, the stored events are applied first: the ended run's observer stops and
  its timers are disarmed.
- Source: owner task fanin-1798 (2026-12-26: `scheduler busy, reload not applied` for an hour). Test:
  `internal/sched/post_test.go` (`TestReloadBehindWaitingPosts`). Mark: NEW.
