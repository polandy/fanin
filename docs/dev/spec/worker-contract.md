# Worker contract

Status: implemented in `pkg/faninmcp` (types, client, MCP tools), `cmd/fanin/cmd_workermcp.go` (stdio server),
`internal/api/report_routes.go`, `internal/api/verify_route.go` and `internal/api/ask_route.go` (routes),
`internal/report` (token check, store writes), `internal/verify` (`fanin_verify`), `internal/ask` (`fanin_ask`), `internal/primages` and `internal/api/primages_route.go` (`fanin_pr_images`), `internal/sched/deliver.go` and `internal/api/push_route.go` (`fanin_push`) and `internal/resultwatch` (the `result.json` fallback). Direction: [concept](../concept.md), D2 and C-REPORT.

## Design

- A worker reports its result with the MCP tool `fanin_report` and its heartbeat with `fanin_progress`. Both come
  from `fanin worker-mcp`, a stdio MCP server of the official Go SDK, which forwards each call to fanind.
- A worker runs the project's fast checks with `fanin_verify` (see [Verify](#verify)): fanind runs them and answers
  once, so the worker does not poll a background shell turn by turn.
- A worker asks the owner a decision with `fanin_ask` (see [Ask](#ask)): fanind stores it as an owner question and
  answers with the owner's answer, so no pane text is read and no key is typed. Pane dialog detection stays for
  dialogs the agent raises by itself; each question of such a dialog reaches the owner in turn and fanin submits the
  answered dialog (SCENARIOS HC-26, OA-105).
- A worker hosts the images of its PR body with `fanin_pr_images` (see [PR images](#pr-images)): fanind pushes them
  to the PR's assets branch with its own forge login, so the worker never pushes a branch for them.
- A worker on a remote host delivers its branch with `fanin_push` (`branch`, optional `title` and `body`): fanind
  checks that it is the run's own branch and pushes it without force (see [remote hosts: Delivery](remote-hosts.md#delivery-fanin_push-rh-21-to-rh-25-rh-35-to-rh-37)).
  A local run may use it too. fanind runs the push guard's tier before it delivers; a tier that is not green answers
  403 with the outcome and nothing is pushed. With a `body` it also sets the text of the PR that is already open, the
  way to correct a PR text without `gh` (see [PR text](remote-hosts.md#pr-text-of-an-open-pr-rh-43-to-rh-46)).
- A worker without MCP writes `result.json` into its run directory; `resultwatch.Watch` picks it up.
- A report counts only with the token of the task's current run (SCENARIOS AW-1): the run with the highest
  number, in a state that is not terminal. The check and the write run in one store transaction.
- A Claude worker's status line sends its context usage (SCENARIOS AW-14, see [Usage](#usage)).
- `pkg/faninmcp` is the only package under `pkg/`: a worker-side tool may import it without pulling in the daemon.

## Environment

fanind sets these for every run; `fanin worker-mcp` refuses to start without them (usage error naming the variable).

| Variable | Value |
|---|---|
| `FANIN_URL` | the daemon's base URL (also `--url`) |
| `FANIN_RUN_ID` | the run's ID |
| `FANIN_RUN_TOKEN` | the run's report token; never logged, never in the snapshot |

The `env` of every Claude run's `settings.json` sets `CLAUDE_CODE_MCP_TOOL_IDLE_TIMEOUT=0` (`sched.EnvMCPIdle`): Claude
Code otherwise ends a `fanin_push` call, which answers only after its checks, after 30 minutes (see
[remote hosts: Delivery](remote-hosts.md#delivery-fanin_push-rh-21-to-rh-25-rh-35-to-rh-37), SCENARIOS RH-22).

## What reaches a child

Every process fanind starts goes through `runtime/exec` (headless picker, plan, review, verify, hooks, hc, herdr,
git, gh), and gets `runtime.ChildEnv`: only the `runtime.ChildEnvAllow` names of fanind's environment (`PATH`,
`HOME`, `USER`, `LOGNAME`, `SHELL`, `LANG`, `LC_*`, `TZ`, `TERM`, `TMPDIR`, `XDG_*`, `SSL_CERT_FILE`,
`SSL_CERT_DIR`, `GIT_*` but `GIT_ASKPASS`), then the command's own `Env` (SCENARIOS SP-22). The secrets list is
built once at fanind's start: `owner_token_env`, every forge's `token_env`, every webhook's `secret_env`,
`notify.webhook_header_env`, `notify.ntfy_token_env` and `GH_TOKEN` (SP-25). A name on it is stripped even from
the command's own `Env`, unless the command's `Secrets` lets it through for that call (SP-23); only
`internal/forge` sets `Secrets`: a GitHub forge's gh calls get its token as `GH_TOKEN` (SP-24). A worker that hc or
herdr starts therefore never inherits the owner token or a forge token from fanind.

### The run's temp directory

Each run has one temp directory, `<temp>/fanin-run-<uid>/<run id>` (`internal/runtime/runtmp`, `RootPrefix`), on the host its
process runs on; it and the root have mode 0700 (SCENARIOS SP-39). `<temp>` is fanind's own temp directory (`TMPDIR`, else
`/tmp`) on its host and `/tmp` on a remote one, where a short script over the host's runner makes it. fanind makes it
before the process starts; a directory it cannot make, or a path that is a symlink, a file or another user's, stops
that start with an error that names the path.

fanind and the herdr and hc servers must see the same `<temp>`. The servers run outside fanind's unit, so the shipped
unit sets `ReadWritePaths=/tmp` and no `PrivateTmp`: a private `/tmp` would hold directories no worker can see. `fanin
doctor` fails its `unit-tmp` row for a unit that still has one (SCENARIOS SP-40).

| Process | Gets |
|---|---|
| a claude worker | `TMPDIR` and `CLAUDE_CODE_TMPDIR`, set in its pane ([herdr](runtime-herdr.md), [hc](runtime-hc.md)) |
| a review and a verify run of the PR | both, in the command's `Env`, which wins over the inherited `TMPDIR` |
| the steps of `fanin_verify` and of the push guard | `TMPDIR` alone, the sub-directory `verify` of the run's directory, the same one for each call of the run |
| an opencode worker and its review | nothing: they run as the sandbox user, who cannot enter the directory |

`CLAUDE_CODE_TMPDIR` is Claude Code's variable for its own temp files: it appends `claude-<uid>/`, so the session's
scratchpad lies in the run's directory too. The reaper removes the directory when the run has ended for good
([run temp directories](sched-reconcile.md#run-temp-directories-sw-22-sw-23)).

## Report fields

| Field | Type | Rule |
|---|---|---|
| `kind` | string | required; one of `done_pr`, `pushed`, `committed`, `issue`, `nothing`, `blocked`, `file` |
| `pr` | integer | required for `done_pr` (SCENARIOS GH-14) |
| `branch` | string | required for `pushed` and `committed`; one line, at most 400 characters; `committed` is for opencode workers only: any other kind gets a 400 telling it to keep working, push, open the PR and report `done_pr` (OC-18) |
| `issue` | integer | required for `issue` |
| `issue_url` | string | optional; absolute `http(s)` with a host, no whitespace, at most 400 characters; never cut, refused instead |
| `file` | string | required for `file`, refused on any other kind; the path of the result file, `.html` or `.md`; the MCP tool reads it and sends its base name in `file` and its body in `content` (at most 2 MiB, `model.MaxResultFileBytes`); fanind stores the body with the task, not in the run's result (SCENARIOS AF-1) |
| `content` | string | the body of `file`; `result.json` carries it inline, the MCP tool fills it from the path |
| `attachments` | array | `done_pr`, `pushed` and `committed` only: up to 10 objects `{file, content}` of `.html`, `.png`, `.jpg`, `.gif` or `.webp` files, at most 2 MiB each (`model.MaxAttachments`, `model.MaxResultFileBytes`); the MCP tool reads each `file` path and sends its base name with the bytes in `content` (base64); fanind stores them with the task and serves them read-only (SCENARIOS AF-5); the report route takes a body of `api.MaxReportBodyBytes`, the pr-images route `api.MaxPRImagesBodyBytes`, every other route 1 MiB |
| `text` | string | required for `nothing` and `blocked`; one line, at most 400 characters (SCENARIOS AW-2) |
| `reason` | string | required for `blocked`, refused on any other kind; one of `verify_red_outside_diff`, `needs_secret`, `needs_decision`, `env_broken` (SCENARIOS BR-1) |
| `test` | string | required for `verify_red_outside_diff`, optional for `needs_decision`, refused otherwise; the red test's repo path, `:<line>` optional; capped like `text` |
| `widen_paths` | string array | optional on `blocked`, refused otherwise; at most 20 (`model.MaxWidenPaths`); the exact files outside `allowed_paths` a push was refused on, each capped like `text`; fanind weighs them with its widening rule (SCENARIOS SC-9) |

- `verify_red_outside_diff` is for a check that is also red on the base, or red for a cause no file of the repository
  explains. A check that is red on the head and green on the base is the worker's own, also when the failing test is
  not in its diff: the worker fixes it when the file is inside `allowed_paths`, else asks a scope question for exactly
  that file. A worker that reports it anyway is checked by fanind and, once, sent back with `nudge-own-red`
  ([own red](sched-tasks.md#blocked-reasons-br-1-to-br-8), SCENARIOS BR-18).
- `branch` and `text` are normalised before they are stored: every whitespace run becomes one space, then they are
  cut to `faninmcp.TextCap` (400, equal to `model.FieldCap`). A cap never refuses a report.
- Each report is one `result_reported` event whose detail is the kind; `issue`, `nothing` and `blocked` arrive as
  their own events like the others (SCENARIOS FP-3). A later report of the same run replaces the result;
  `pushed` on a PR task whose PR is known (an earlier `done_pr` of the run, or the task's `pr`) is stored as
  `done_pr` for that PR (SCENARIOS GH-18).
- A `fanin_report` with the token of a run that fanind timed out or handed over (`timed_out`, `rolled_over`) is not
  refused: the result is stored on that run and appended as `late_result` (detail: the kind), never as
  `result_reported`, so the scheduler does not take it as the run's report (SCENARIOS WD-10). The
  [reconciliation pass](sched-reconcile.md#reconciliation-wd-8) decides on it. A wrong token, and a run that failed, was
  canceled or succeeded, stay refused; progress, usage and hooks of an ended run stay refused too.
- A different report of a `reported` run is kept as `late_result` too (WD-15), its PR as the event's `pr` attr,
  and the run's result stands. It is never dropped: when the run is sent back to work (a scope widening, SC-19) a
  late `done_pr` becomes its result, and the [reconciliation pass](sched-reconcile.md#reconciliation-wd-8) adopts it or
  asks the owner once when nothing else moves the task (SC-20).
- A report is normalised (kind as a trimmed lower-case word, text fields cut to one line, the PR as its number) and
  compared with the run's last recorded result. While the result is held (the run is `reported` or its task is
  `gating`) or the run is timed out or handed over, an identical report is 200 `{"status":"unchanged"}`: no event,
  no state change (SCENARIOS WD-18). A live run sent back to work reports as before. `late_result` is written at
  most once per run and kind, enforced by a unique index on `events (run_id, detail)` for that type; the
  violation is taken as already recorded and is 200 `unchanged` too (WD-20). A different result is handled as
  before (WD-15, WD-19). A store error while checking is a 5xx, never `unchanged` (WD-21).
- `done_pr` is a one-time report: report it once, when the PR exists; later pushes to it need no report (the red-PR
  nudges ask only for a push, GH-60). A live run that already reported `done_pr` for PR #n and reports #n again
  gets 200 `{"status":"unchanged"}` whatever its `text`, with no event (AW-54); another PR number is handled as
  before (AW-55).
- A report with the run's token that is not stored leaves one `progress` event with the attr `report_dropped` per run of an
  open task (SCENARIOS SC-54): a refused `committed`, a report of an ended run, or a `done_pr` for the known PR that names a
  branch the stored result does not. A repeat that names nothing new leaves none, nor
  does a malformed report (400) that names neither a PR nor a branch. A note that cannot be written is the
  answer's error, so the worker reports again. A scope widening reads it ([gate](gate.md#what-a-started-task-holds-scenarios-sc-41-to-sc-45)).
- A `done_pr` of a current run is checked against its PR description (SCENARIOS AW-66), with the rule the review uses ([decisions reach the spec](review.md#decisions-reach-the-spec-scenarios-oc-52)).
  While items are missing the report is a 400 that lists them and ends with `edit the PR description with gh pr edit, or
  call fanin_push with your branch and the whole new body, then report done_pr again`; no result is recorded and the run stays working. A PR head is refused at most once per run: the
  refusal is a `progress` event with the attr `description_refused` (the head, or `true` without one), so it survives a
  restart, and the next `done_pr` on that head is accepted for the review to decide. A new head, or a decision recorded
  after a `done_pr` was accepted, is checked again, also on a run that holds its result. A refusal the event write budget would drop is not made. A PR or file list
  that fails, is rate limited or takes over 20 seconds accepts the report with a warning, and a project without
  `loop: fanin` is not checked. A `result.json` has no answer channel: its refusal is only logged, the file stays and
  the next feed is accepted. `pushed` stored as `done_pr` and every other kind are not checked.
- `fanin_push` names the same missing items (SCENARIOS AW-73): once the PR is opened or reused, the answer carries
  `missing` with the list and the instruction of the refusal, and its text adds it after the note. The push is
  never refused for it. A description that cannot be read or takes over 20 seconds adds nothing and logs a warning. A `fanin` below `faninmcp.Protocol` 10 shows no missing items (the field is ignored); no older host is broken.
- Before a review run starts on a head, fanind computes the same list (SCENARIOS AW-74). When items are missing and the
  head was not sent back yet, the worker gets them as `nudge-decisions` and no review starts; it starts on the next gate
  turn once the description is corrected or the head moves. The nudge counts as a review nudge and records the head
  (`worker_nudged` attr `head`), so a head is sent back once, also after a restart. A gone worker, a spent review
  nudge budget, an unreadable or slow description or an already sent-back head starts the review as before.
- A worker that does answer review blockers in the `text` of a `done_pr` (one line per blocker, led by the blocker's ID: `<id>: done in <sha>` or `<id>: disputed: <reason>`) is read by the next review (OC-24); the review nudge no longer asks for it.
- `fanin_progress` takes an optional `text`, capped the same way, and appends a `progress` event (detail
  `heartbeat` when empty).

## Tool examples

```json
{"name": "fanin_report", "arguments": {"kind": "done_pr", "pr": 42}}
{"name": "fanin_report", "arguments": {"kind": "blocked", "reason": "needs_decision", "text": "Which database should the cache use?"}}
{"name": "fanin_report", "arguments": {"kind": "blocked", "reason": "verify_red_outside_diff", "test": "tests/e2e/login.spec.ts:43", "text": "red on main too"}}
{"name": "fanin_progress", "arguments": {"text": "tests running"}}
{"name": "fanin_verify", "arguments": {}}
{"name": "fanin_reserve", "arguments": {"series": "migrations/(\\d{4})_"}}
{"name": "fanin_pr_images", "arguments": {"pr": 42, "files": ["shots/board.png", "shots/board-dark.png"]}}
{"name": "fanin_push", "arguments": {"branch": "feat/42-cache", "title": "feat(cache): add the cache", "body": "..."}}
{"name": "fanin_ask", "arguments": {"question": "Which database should the cache use?", "options": [{"label": "redis", "description": "new service"}, {"label": "sqlite"}], "recommended": 2, "allow_text": true}}
```

`pkg/faninmcp/testdata/tools.golden.json` pins the tool schemas (`go test ./pkg/faninmcp -update`). A daemon
refusal is a tool result with `IsError` and the status, code and message; a connection failure names the daemon
URL, `$FANIN_URL` and the `result.json` fallback.

## Routes

| Route | Body | Answer |
|---|---|---|
| `POST /api/v1/runs/{id}/report` | a report as above | `wire.Ack` |
| `POST /api/v1/runs/{id}/progress` | `{"text": "..."}` | `wire.Ack` |
| `POST /api/v1/runs/{id}/usage` | `{"input_tokens": n, "output_tokens": n, "context_pct": n}` | `wire.Ack` |
| `POST /api/v1/runs/{id}/verify` | `{}` | `faninmcp.VerifyResult`, once the steps end |
| `POST /api/v1/runs/{id}/hook` | `{"event": "tool"\|"stop"\|"end", "active": bool, "reason": "..."}` | `faninmcp.HookAnswer` `{"block": bool, "reason": "..."}` |
| `POST /api/v1/runs/{id}/ask` | `faninmcp.Ask` | `faninmcp.AskAnswer`, once the question is closed |
| `POST /api/v1/runs/{id}/reserve` | `faninmcp.Reserve` `{"series": "...", "further": false}` | `faninmcp.ReserveAnswer` `{"series": "...", "number": "0080", "held": true, "numbers": ["0080"]}` |
| `POST /api/v1/runs/{id}/pr-images` | `faninmcp.PRImagesUpload` `{"pr": 42, "images": [{"name": "a.png", "content": "<base64>"}]}` | `faninmcp.PRImagesAnswer` `{"branch": "...", "commit": "...", "images": [{"name": "a.png", "url": "..."}]}` |
| `POST /api/v1/runs/{id}/push` | `faninmcp.Push` `{"branch": "...", "title": "...", "body": "..."}` | `faninmcp.PushAnswer` `{"pushed": "<sha>", "pr": 42, "url": "...", "opened": true, "updated": false, "note": "..."}`; `note` only when files are outside an advisory scope (SC-57) or need the owner's go (GD-17) |

- Auth is the run token as `Authorization: Bearer <token>` (`api.AuthRun`), not the owner token. Webhook headers
  are a 403 and the body cap is 1 MiB, as on every command route, except the report route (`api.MaxReportBodyBytes`)
  and the pr-images route (`api.MaxPRImagesBodyBytes`: ten 2 MiB images as base64 plus 1 MiB).
- Unknown fields and trailing data are a 400.

| Case | Status |
|---|---|
| no or empty bearer, or a token that is not the run's (also the owner token) | 401 `unauthorized` |
| a report identical to the run's recorded result, or a late result of a kind already recorded | 200 `unchanged` |
| a run that is not its task's current run, or has ended; a report of a timed-out or handed-over run is kept as a late result instead (see below) | 409 `conflict` |
| an unknown run | 404 `not_found` |
| a body that is not one report, an unknown kind or hook event, a blocked report without a known reason, a missing required field, a bad `issue_url`, a negative token count or a `context_pct` outside 0 to 100 | 400 `bad_request` |
| a body over the route's cap (1 MiB on most routes) | 413 `too_large` |
| verify: a project without `verify` steps, or a run without a worktree (opencode) | 409 `conflict` |
| verify, push: fanind drains for a restart, or holds new verify runs before it does (SCENARIOS RP-20, RP-53) | 503 `draining` |
| ask: a question that breaks a rule of [Ask](#ask) | 400 `bad_request` |
| reserve: a project without `reserve_numbers`, or a series it does not have ([Reserve](#reserve)) | 400 `bad_request` |
| reserve: the base branch could not be fetched or listed | 503 `busy` |
| pr-images: an image refused by [PR images](#pr-images), no `pr`, or a project whose forge hosts no images | 400 `bad_request` |
| pr-images: a PR whose head is not the run's branch | 409 `conflict` |
| pr-images: the PR's head could not be read, or the forge refused the push (the message carries its cause) | 503 `busy` |
| push: a branch that is not the run's own, or the run's own when it is the base, `main` or `master` | 403 `forbidden` |
| push: the delivery failed or answered no PR (the message carries its cause) | 502 `delivery_failed` |
| an unreadable store, a verify step that cannot be started, fanind stopping while a question waits, or no report, verify or ask service configured | 500 `internal` |

A refused token or stale run is logged at Warn with `task_id`, `run_id` and `project`, never with a token.

## Verify

`fanin_verify` takes no arguments. fanind runs the project's `verify` steps (see [config](config.md)) in order
in the run's worktree, each with `sh -c`, `FANIN_PROJECT` and the run's own `TMPDIR` set and `verify_timeout` as its
limit, and answers once
(SCENARIOS AW-17):

| Field | Value |
|---|---|
| `outcome` | `pass`, `fail` (a step exited non-zero), `timeout` (a step ran past `verify_timeout` and was killed) or `busy` (the host lease stayed taken) |
| `passed` | the steps that passed, in order |
| `step` | the step that failed, timed out or found the lease busy |
| `detail` | `exit <code>`, the time limit, or the lease wait with the run's place in the host's queue |
| `log` | the end of that step's stdout then stderr: the last 60 lines, at most 6000 bytes of them |
| `note` | the changed files outside `allowed_paths` where they are only a hint; never changes `outcome` (SCENARIOS SC-57) |

- A project with `quality.mirror` has that one command as its whole tier, a single step named `mirror`; its `verify`
  steps then do not run (SCENARIOS QL-4, [quality](quality.md)). The push guard hook runs the same tier.
- Before the steps, a task with `allowed_paths` gets the scope check (SCENARIOS GD-10, [guard](guard.md)): a path
  outside the scope is `fail` at step `scope`, with the paths in `log`, and no step runs. In a project with `scope_mode: advise` the check passes and `note` names the
  paths; `fanin_push` answers the same `note`, and the push guard hook adds it to the session
  ([gate](gate.md#scope-as-a-hint-scenarios-sc-57-to-sc-64), SCENARIOS SC-57). An older host does not show the note.
- After the scope check and before the first step, `fanin_verify` (the tool only, not the push hook or `fanin_push`,
  which keep their own checks) computes the test-first order of the worktree's commits above `origin/<base>` with
  the review's own function (`review.TestFirst`, SCENARIOS VF-63, [review](review.md)), also for a project without
  steps and on a remote host. fanind wires it as `verify.Deps.TestFirst`, which is optional: nil leaves the check out,
  and the push paths' verifier has none: `git push` and `fanin_push` hold up exactly what GD-13 to GD-16 say, through
  `guard.Order`. The check states no order
  where the review states none: a project that is not on a GitHub forge, and a change of `review_skip_paths` only
  (GD-14). A broken order is `fail` at step `test-first`, `detail` the fact's reason, `log` that reason and the
  advice to reorder the commits (the failing test is its own commit before the source change), and no step runs.
  It fails only while no commit of the branch is pushed (`origin/<branch>` does not exist). On a pushed branch the
  call logs a warning and goes on: the review decides there, and an owner waiver stays valid. `test first`,
  `not applicable` and no commit above the base go on to the steps. A history that cannot be read is an error.
  With steps configured, a run a drain refuses (RP-53) is refused before the history is read: a refused run runs
  no git command.
- The first step that does not pass ends the call; later steps do not run. The tool shows the worker one line
  (`verify fail at step test (exit 2); passed before: lint`) plus the log, nothing else.
- A step marked `heavy` takes its host's lease first (`verify.Leases`, in memory, keyed by the project's `host`),
  so two workers never run a heavy step on one host at once. A second heavy step waits up to `verify_timeout` for
  it, then answers `busy` (SCENARIOS AW-19). Light steps and other hosts never wait.
- The lease goes to the runs in the order they first asked (SCENARIOS AW-67). A run answered `busy` keeps its
  place for `verify.KeepPlace` (10m): its next call, from `fanin_verify` or the push guard, waits at that place.
  While it is away the lease passes it by, so it holds up nobody; after `KeepPlace` its place is gone and a later
  call queues last. A canceled wait gives its place up. `detail` names the place (`place 2 of 5 in the queue`).
- A step that passed is not run again for the same commit (`verify.Passed`, in memory, SCENARIOS AW-68): the push
  guard after `fanin_verify`, a call after `busy`, a call after one that was cut. A pass holds for the project, host,
  worktree path, head commit, commit of the fetched base branch (`refs/remotes/origin/<base>`), step name and exact
  command, and for one state of the ignored files. It is stored only when the tree was clean (no uncommitted or
  untracked change, whatever `status.showUntrackedFiles` says) with the same head and base before and after the step, and no tracked file was written while
  the step ran; only a pass is stored, and a fail or timeout forgets it. Two fingerprints carry this, each one
  `sha256sum` over `stat` data, read before and after every step that runs:
  - tracked files (path, size, inode, mtime, ctime): it must be the same before and after the step, so a file
    changed during the step and put back before its end stores no pass (the ctime moved);
  - ignored files (path, size, mtime, ctime), which `git status` does not list: the pass is stored with their
    state after the step, so the step's own build output belongs to it, and is reused only while that state is
    unchanged. An ignored file added, removed or changed later runs the step.

  Which steps are reused is decided when the call starts; a step that runs again and writes ignored output costs
  the steps after it nothing, and its own earlier neighbours run again at the next call. An unreadable head, state,
  base or fingerprint (no `git`, GNU `stat`, `xargs` or `sha256sum` on the host, a command that failed in part)
  means no reuse: the step runs. Not seen by either check, as in a run of the step by the push guard itself: an
  untracked or ignored file that exists only while the step runs. A reused step takes no lease, is listed in
  `passed` and counts as passed for the head's verify statuses. The token check, the scope check and the push guard's own checks (branch,
  merge and force rules) run on every call; nothing but a step's command is ever skipped. A restart of fanind
  forgets every pass; the store keeps one head per worktree and at most `verify.PassedMax` (1024) passes.
- A step that runs is not cut when its caller hangs up (the push hook's timeout, an interrupted tool call): it runs
  to its end or to `verify_timeout`, its pass is stored, and the call ends with an error without starting a further
  step (SCENARIOS AW-69). The next call on that commit reuses what passed. A wait for the lease does end with its
  caller. Only fanind's stop, after the drain, and the end of the run kill a running step: a `fanin_verify` tier
  whose run has ended is cancelled and its step killed on its host (SCENARIOS VF-64, [verify](verify.md#the-fast-tier-of-an-ended-run)).
- Before each step it runs or waits for, and with the outcome (a step reused at the start of the call sends none), fanind appends a `progress` event (`verify: <step>`, `verify: pass`), so
  a run waiting on a long step is not stalled. Keep `verify_timeout` below `stall_after`.
- Refused before any command runs (SCENARIOS AW-20): a wrong token or stale run as for reports; a project without
  `verify` steps or a run without a worktree is 409, and the tool tells the worker to run the checks itself. A step
  that cannot be started at all is a 500, never a verdict.
- While fanind drains for a restart no step starts and the call answers 503 `draining`. The worker's `fanin_verify` and
  `fanin_push` wait and send again every 30 s, for up to an hour, and answer once fanind is back (SCENARIOS AW-75). A
  drain refuses new verify runs first and waits for those in flight while other work goes on (SCENARIOS RP-53,
  [restart](sched-restart.md)). The push guard hook's tier is refused and waited for the same way: the push is denied
  with the drain's text (SCENARIOS RP-56).
- The full end-to-end suite stays with the forge CI; `verify` is the fast tier only.

## Decide

A worker never stops for a question it can answer with its own recommendation, in any project (SCENARIOS OA-40, OA-45): every design, UI, wording, scope-detail or implementation choice, and also a choice that leaves the task's scope, contradicts its spec, needs costly rework, changes an API or schema incompatibly or has no clear recommendation. It takes its recommendation, records it with `fanin_decide` and works on. Such a weighty decision is flagged `important`, so `fanin overview`, `fanin decision list` and the web UI list it first for the owner's review (SCENARIOS OA-46).

`fanin_ask` stays for five owner-only classes, one list (`faninmcp.NonRoutineClasses`, each with a key) shared by the worker prompts, both tool descriptions and the refusal text: `secret` (a secret or credential), `delete` (deleting data), `release`, `deploy` (a prod deploy), `irreversible` (an irreversible step outside the worker's worktree). A `fanin_ask` with `widen_paths` (repo-relative paths or globs, through `scope.Validate`) is a scope question: it needs no class, and its option named `Widen allowed_paths` widens the task by those paths when the owner picks it (SCENARIOS SC-3). fanind builds its `widen_paths` from the `widen_paths` argument plus every path or glob (a word with a slash and a glob star, a trailing slash or a dotted last segment) the question and option text name, minus what the task's `allowed_paths` already covers; when nothing is left it opens no question and answers that the paths are already allowed (SC-25). A `fanin_ask` without one of these keys in `class` and without `widen_paths` is routine: the tool answers with the instruction to use `fanin_decide`, opens no question and moves no task; an unknown key is 400.

A planner and a reviewer have no `fanin_decide`; their prompts carry the same rule: a routine choice is decided, not asked, and the decision is named in the plan's summary or risks, or in the verdict comment.

| Field | Value |
|---|---|
| `question`, `options`, `chosen` | as for `fanin_ask`; `chosen` is the taken option counted from 1 |
| `why` | one line on why the worker took it |
| `routine` | true confirms none of the owner-only classes applies; false is refused with the class list |
| `important` | optional; true flags a decision the owner reviews first (scope, spec, costly rework, API or schema, no clear recommendation) |

- `internal/decide` checks the run token, refuses a task with a label in `owner.HighImpactLabels` (409, "ask the owner with fanin_ask instead") and a call not marked routine (400), validates and stores the decision as `pending` and logs `worker_decided` (no owner attention: `fanin wait --owner`, the notifications and the overview skip it, OA-99). A refusal records nothing (SCENARIOS OA-41).
- It never blocks: no question is opened and the task keeps its state. The answer is `decision_id`.
- No owner reviews it: the merge of the task's PR confirms it, the task's end without a merge voids it (OA-96, OA-97,
  see [owner](owner.md#worker-decisions)). The owner can still overturn one, which becomes a follow-up task once
  confirmed.
- A decision lives in the project's docs, not in a decision log (SCENARIOS OA-64): the worker writes the chosen
  behaviour into the spec or concept document of the affected feature in the same PR, as normal spec text; an
  architecture decision that needs a rationale gets an ADR in the repo's ADR folder, which the spec links. The PR
  description's `## Decisions (self)` section names every recorded decision, one item each, and links the spec section
  it changed, or says `no spec impact: <reason>`; the review blocks a recorded decision without its item and an item
  without that change or reason ([review](review.md), OC-52, OC-68). The tool's answer repeats the
  rule (`faninmcp.DecisionSpecRule`).
- An owner answer to `fanin_ask` that decides behaviour goes into the spec the same way; the tool result after the
  owner's answer says so (`faninmcp.SpecHint`, OA-66).

## Reserve

A worker of a project with `reserve_numbers: true` takes every number of the project's numbered series
(migrations, ADRs) from `fanin_reserve`, never from its checkout (SCENARIOS CH-48, CH-52). The argument `series` is
the pattern the prompt lists or a path of a file of the series; the answer names the number, zero-padded like the
series on the base. Calling again, also in a later run of the task, returns the lowest number above the base that
the task already holds, with `held: true` (CH-102); `further: true` reserves one more, for a second file of the series
(CH-103). The answer lists in `numbers` all the task holds in the series. A host whose `fanin` predates `further`
(protocol below 5) is still served but cannot send it, so its tasks get one number of a series until it is updated.
The gate checks that every new numbered file of the PR uses
a number its task reserved (CH-53); see [sched](sched-dispatch.md#reserved-numbers-ch-48-to-ch-53).

## PR images

A worker whose PR body needs images (screenshots, rendered crops, e.g. for a repo whose `check-pr` wants a rendered
image) never pushes an assets branch itself: the push guard denies any branch but its own (SCENARIOS AF-6 to AF-10).

- `fanin_pr_images` takes `pr` (the task's PR) and `files`: 1 to 10 paths (`faninmcp.MaxPRImages`), relative to the
  worktree or absolute. The worker MCP server's working directory is the run's worktree (the agent starts its MCP
  servers there; `fanin worker-mcp` reads it at start) and the only root: a path whose real path, symlinks
  resolved, lies outside it is refused, so is a missing file or a directory. Only `.png`, `.jpg` and `.jpeg` files
  whose bytes are that format, not empty and at most 2 MiB each (`faninmcp.MaxPRImageBytes`), each base name once.
  The server refuses a bad file itself and sends nothing; fanind checks the upload again (`faninmcp.CheckPRImages`).
- fanind (`internal/primages`) checks the run token, reads the PR's head branch on the forge and refuses a PR
  whose head is not the run's branch. It then pushes every image in one commit to `assets/pr-<n>-<slug>`: the slug
  is the last segment of the run's branch in lower-case letters, digits and dashes, at most 60 characters
  (`images` when nothing is left). The images sit at the branch root under their base names; a later call adds to
  the branch, and a file of the same name replaces the older one.
- On GitHub the push uses the git data API through gh with the forge's token (blobs, a tree on the tip's tree, a
  commit whose parent is the tip or none for a new branch, then a fast-forward ref update or a new ref). The URLs
  pin that commit, `https://raw.githubusercontent.com/<owner>/<repo>/<commit>/<name>`, so a later push or the
  raw host's cache never changes an image an older PR body shows. The review fetches them like any PR body image
  (`review_screenshot_hosts` allows `raw.githubusercontent.com` by default, [review](review.md)).
- A Gitea or Forgejo forge hosts no images (`forge.ErrNoAssets`): the call is refused with 400 and the worker
  leaves the image out or links it another way.
- Any failed forge step is a tool error carrying the forge's cause, never URLs.
- The tool answers one Markdown image line per file; the worker puts them into the PR body.
- fanin never deletes an assets branch: the cleanup after a merge deletes the PR's head branch only, so a merged or
  closed PR keeps its images. No repo convention deletes them; an owner who wants them gone deletes them by hand.

## Ask

`fanin_ask` asks the owner one question and blocks until it is closed (SCENARIOS AW-24):

| Field | Value |
|---|---|
| `question` | the decision, at most 2000 characters (`faninmcp.AskQuestionCap`); fanind prefixes no project |
| `options` | 2 to 4 (`model.MaxOptions`) options, each a distinct `label` of at most 120 characters and an optional `description` of at most 400 |
| `recommended` | the recommended option, counted from 1 |
| `allow_text` | true lets the owner answer in free text (SCENARIOS AW-25) |

- `internal/ask` checks the run token like a report, validates the question (a refusal is 400 and stores nothing,
  SCENARIOS AW-28), then `owner.Service.AskRun` stores it as a `tool` question of the run: the task moves to
  `needs_owner` and the owner gets a note, as for every question ([owner](owner.md)). `WaitAnswer` then waits on
  the store until the question is closed.
- The answer is `faninmcp.AskAnswer`: `question_id`, `answer`, `option` (the picked option counted from 1, 0 for
  free text) and `owner` (true for an owner answer). An answer fanind gave itself that equals an option's label
  (a widening, [gate](gate.md#fanind-widens-on-its-own-scenarios-sc-4-to-sc-8)) carries `option`,
  `picked_by_fanind` and, for a widening, `widened` (the question's `widen_paths`, comma-separated), with `owner` false, so it never
  counts as an owner answer (SCENARIOS SC-56). The tool shows `the owner picked option 2: wait`, `the owner
  answered: <text>`, `fanind picked option 1: Widen allowed_paths; allowed_paths now covers: <paths>`, or `fanin closed the question without an owner answer: <why>; decide yourself, or report
  blocked with reason needs_decision`.
- In a project with `scope_mode: advise` a scope question opens none: the answer says that the list is a hint and to go on
  (`faninmcp.AskScopeHintFmt`). If it names a file that stays held (a protected path or a shared path, `scope.Held`), it is asked
  with those files alone (SCENARIOS SC-65). With an owner-only `class` the question is asked without the other `widen_paths`. A scope question
  closed because the mode changed answers `model.ScopeHinted`, shown as it is, without the advice to report blocked
  (SCENARIOS SC-59, SC-60). The worker prompt carries `prompt.ScopeHintBlock`.
- An older daemon sends no `picked_by_fanind`, so its fanind answer reads as a close; an older host ignores the new
  fields and shows the same.
- fanin closes a question without a pick when the run asks another one (`superseded by a newer question`),
  when the pane answer closes it (`answered in the pane`, SCENARIOS AW-26), or when the run ends (`worker ended:
  run <id> is <state>`, SCENARIOS AW-27). An owner answer to it afterwards is `owner.ErrStaleAnswer`.
- A dropped connection or a fanind restart leaves the question open; the same question asked again by the run
  waits on it instead of asking twice. An open question of the run spares it from the stall check.

## Approval is the owner's

The run's `settings.json` carries the project's `permissions.allow` (PM-2, [spec](permission.md)) and `permissions.deny`: `Bash(fanin answer *)`, `Bash(fanin task *)`,
`Bash(fanin autonomy *)`, `Bash(fanin away *)`, `Bash(gh pr merge *)`, `Bash(gh api *statuses*)` and the owner MCP tool `mcp__fanin-owner__fanin_answer`. The run's
`opencode.json` denies the same commands as bash patterns and every tool of the `fanin-owner` server. The worker's
MCP config env holds only the daemon URL, run ID and run token; the forge credential that posts `fanin/review` and
`fanin/scope` stays in fanind's own environment (SCENARIOS SP-13). The opencode launcher must load `opencode.json`
(`RunSpec.OpencodeConfig`); the sandbox has no network and no forge credential either way.

## Usage

fanind starts each Claude worker with `--settings <run directory>/settings.json`. Its `statusLine` runs
`fanin worker-usage <run directory>/mcp.json`, which reads the three variables above from the MCP config's `fanin`
server. The token never appears on a command line, where any local user could read it from `ps`. The worker's own
status line is replaced by fanin's.

- `fanin worker-usage` reads Claude Code's status-line JSON from stdin. It takes `context_window.total_input_tokens`
  (cache reads and writes included), `total_output_tokens` and `used_percentage`, rounded. A null share is
  computed from the input tokens and `context_window_size`. Before the first response there is no context and
  nothing is sent.
- It posts the usage to `POST /api/v1/runs/{id}/usage` with a 5 s timeout and prints `fanin <run> · context <n>%`.
  A refused post, an unreadable MCP config or unreadable input exits non-zero, and Claude Code then shows no status line.
- The counts are the tokens in the context after the latest response, not a session total. `report.Service.Usage`
  adds each new response's counts to the run's `input_tokens`, `output_tokens` and `total_tokens` and stores the
  share as `context_pct` (`model.Budget.Add`). An update whose counts equal the last counted one (`seen_input`,
  `seen_output`) only moves the share; it comes from a mode change or a refresh, not a new response.
- A changed budget is written through `Tx.SetRunBudget`, which queues the budget check of
  `max_tokens_per_run` and `rollover_pct` ([handover](handover.md)). An unchanged one writes nothing.
- The total counts tokens processed, like the SPEC's accounting: each response's whole context counts again.
  `max_tokens_per_run` checks `billable_tokens` instead: the part of the context the last response already had
  counts as cache reads (0.1), the rest as input (1), output as 5; a transcript reading replaces this estimate with
  its booked cache split (AW-38).
  Claude Code cancels an in-flight status-line command when the next update comes, so a skipped response is not
  counted. The total runs a little low, and the limit fires late, never early.
- opencode workers have no status line; their budget stays at zero tokens.

## Hooks

The run's `settings.json` installs Claude Code command hooks, each `fanin worker-hook <signal>
<run directory>/mcp.json` with a 10 s timeout and no matcher, except the guard and the permission hook (a day) (SCENARIOS AW-21 to AW-23, GD-1 to
GD-8):

| Claude hook | Signal | fanind records |
|---|---|---|
| `PreToolUse`, `PostToolUse` | `tool` | `progress` `hook`, at most once per 30 s per run (`report.HookEvery`, in memory) |
| `Stop` | `stop` | `worker_stopped` `stop: reported` or `stop: no result`; without a result and not `stop_hook_active`: `progress` `hook: stop refused, no result` and a block |
| `PreToolUse` on `Bash` | `guard` | nothing for a command that passes, except a push with files that need the owner's go, which adds a context note (GD-17); a denial for a `git push` whose verify is not green (`verify.Service` in the run's worktree; timeout `push_verify_timeout`) for a `git commit` on the base branch, for a `git commit -m` whose subject is not a Conventional Commit title (GD-7) and for a `git commit` whose added lines match `scripts/check-private-data.sh --staged` (GD-8); both denials point to `git commit --amend` before the push |
| `PermissionRequest` | `permission` | `permission_approved` for a call the allowlist covers, else a `permission` owner question (none for `AskUserQuestion`, which gets no verdict and no event, PM-9); the hook waits (timeout one day) and prints `hookSpecificOutput.decision` allow or deny (PM-4, [spec](permission.md)) |
| `PreToolUse`, only in a `dontAsk` run | `unasked` | nothing for a call Claude decides itself; `permission_approved` and an allow for a scratch or move form; `permission_denied` and a deny with the form to use for a call of a tool that needs a rule which no allowlist entry covers (PM-20, [spec](permission.md#permission-mode-dontask)) |
| `SessionStart` | `start` | nothing; the answer is additional context: task, base branch, branch, open PR |
| `SessionEnd` | `end` | `worker_stopped` `session end: <reason>` |

- `fanin worker-hook` reads the hook JSON from stdin (at most 1 MiB) and posts it with a 5 s timeout. It prints
  nothing except a refused stop's `{"decision":"block","reason":...}`, so a heartbeat costs no tokens.
- Every failure (fanind unreachable, a refused token, unreadable input, wrong arguments) exits 1, never 2: Claude
  Code treats exit 2 as a block of the tool call or the stop. A failure is no verdict; the stall timer decides.
- The guard prints `hookSpecificOutput` with `permissionDecision: deny` and the reason; a fanind it cannot reach is a
  denial, not exit 1 (fail closed). It reads words, not shell syntax: it finds `git push` and `git commit` in
  `&&`, `;` and `|` chains, with global options such as `-C`, and is a guard rail, not a sandbox. The verified head
  (HEAD plus `git status --porcelain`) is kept per run in memory; a daemon restart verifies once more.
- A stop with a result and an open PR is refused once, before the `stop: reported` record, when the worktree is
  dirty, has unpushed commits or no upstream (a remote run: commits `origin/<branch>` lacks, RH-40), is behind `origin/<base>` (under `stop_requires_base: overlap` only when the PR conflicts or shares a file with the base's new commits, GD-9) or a git or forge answer cannot be read; the refusal
  records `progress` `hook: stop refused, no result`. The review of fanind is not a
  condition: it runs after the worker ends.
- A stop is refused only once: the stop after a block carries `stop_hook_active` and is let through, so a worker
  that cannot report still ends.
- A hook heartbeat marks the run as hooked in the scheduler: its quiet pane is no longer a stall. Idle detection,
  the silent-stop ladder and `stalled:bg-shell` stay pane-driven, since the pane read carries the tail and the
  background footer. After a fanind restart a run counts as hooked again with its next heartbeat. A run without
  hooks (opencode, or a hook that cannot run) falls back to the pane fingerprint.
- Spike (Claude Code 2.1.310, `claude -p`): every tool call fired `PreToolUse` and `PostToolUse`; a blocked `Stop`
  made the model continue and the next `Stop` came with `stop_hook_active`; `SessionEnd` fired on a normal end,
  on SIGINT, SIGTERM and SIGHUP, and even on an argument error. SIGKILL fires nothing; that case is the stall
  timer's.

## result.json

The fallback file is `result.json` in the run directory: one JSON object with the report fields plus the run token.
`pkg/faninmcp/testdata/result.schema.json` is its JSON Schema. A worker writes it atomically (temp file, rename).

```json
{"token": "<value of $FANIN_RUN_TOKEN>", "kind": "nothing", "text": "the bug is already fixed on main"}
{"token": "<value of $FANIN_RUN_TOKEN>", "kind": "blocked", "reason": "env_broken", "text": "go is missing"}
```

- `resultwatch.Watch(ctx, clock, dir, every)` reads the file now and then every `every` (default 5 s) on the
  injected clock, until it appears or ctx ends.
- `fanin report <kind> --dir <run dir>` (`cmd/fanin/cmd_report.go`) writes it with `internal/atomicfile` after the
  same per-kind check as the routes (`model.Result.Validate`; `--reason`, `--test` and repeated `--widen-path` for `blocked`); invalid is exit 2 and no file. Without `--dir` it
  sends the report like `fanin_report` does. The old bash path reads it first:
  [old-path-result](../runbooks/old-path-result.md).
- A file that exists but cannot be read or parsed (half written, not one object, an unknown field, no token, no
  kind) is `resultwatch.ErrUnreadable`, never a result.
- The parsed file goes through the same token check as the routes.
- fanind runs one `resultwatch.Feeder` (`cmd/fanind/resultwatch.go`): every 5 s it reads the `result.json` of each
  run of an open task that is neither ended nor `reported`, and hands it to `report.Service.Report`, the path of
  `fanin_report`. The scheduler sees it as any `result_reported`. A stored result (or one kept as a late result)
  deletes the file, so a run sent back to work does not report it again. A refused file (unreadable, unknown kind,
  wrong token, a store error) stays for the worker to fix and is logged once per run until its error changes
  (SCENARIOS AW-42).

## Open

- GH-14: the check that the PR's head is the run's branch belongs to the gate.
- Whether a `progress` event moves a `stalled` run back to `working`, and how `stall_after` reads heartbeats
  (SCENARIOS AW-4), is decided with the await loop.
- Caps beyond the 400-character field cap (a number of reports per run, a rate) are not set; the 1 MiB body cap
  is the only bound so far.
