# Remote worker hosts spec

Status: `loop: fanin` runs on remote hosts; what is not built is in [Not yet](#not-yet).
Its scenarios are RH-1 to RH-48 in [`scenarios/RH-remote-hosts.md`](../scenarios/RH-remote-hosts.md),
RH-11, RH-12 and RH-21 are tested in `internal/sched`, RH-13 to RH-15 in `internal/hosttunnel` and `cmd/fanind`, RH-16 in `internal/runtime/hc`, RH-22 in `internal/sched`, `internal/api` and `cmd/fanind`, RH-23 and RH-25 in `internal/sched` and `cmd/fanind`, RH-28 in `internal/hosthealth`, `cmd/fanin` and `cmd/fanind`, RH-30 in `internal/fleet`, `internal/api` and `cmd/fanin`, RH-31 in `internal/sched`, RH-3 in `internal/runtime/sshexec`, `internal/config`, `internal/hosttunnel`, `internal/hosthealth` and `cmd/fanind`, RH-24 in `internal/sched` and the forge clients, RH-29 in `internal/doctor` and `cmd/fanind`, RH-32 to RH-34 in `internal/config`, RH-35 to RH-37 in `pkg/faninmcp`, `internal/sched` and `internal/api`, RH-47 and RH-48 in `internal/sched`, RH-26 and RH-27 in `internal/sched`, `internal/cleanup` and `cmd/fanind`; the rest stay open until the code PRs add their tests. [ADR-0027](../adr/0027-remote-hosts-over-ssh.md) is the decision:
plain ssh from `fanind`, no daemon on the host, no shared filesystem, delivery by `fanind`. Roadmap: concept.md,
[Worker runtime step 11](../concept.md#worker-runtime-adr-0003).

A `loop: fanin` project whose home (the first of `hosts`, [config](config.md#project-settings)) is not `local` runs its Claude workers on that host. `fanind` stays on the
control host and is the only process that talks to the forge, holds the store and decides. The worker host runs
the hc terminal, the worktree and the worker's own `fanin` CLI (MCP server and hooks), nothing that lives longer
than a run. A project whose host lacks the keys below is refused at load (`remote-host-keys`); `ErrRemoteHost`
([sched: Limits](sched-restart.md#limits)) is the scheduler's own guard for a host `fanind` did not wire at its start.

## Host runner (RH-1 to RH-4)

`internal/runtime/sshexec` gives one `runtime.Runner` per host. Every remote command of every package (worktree, run
files, verify, guard, delivery, reaper, health) goes through it; no package builds an ssh argv of its own. It
runs:

    ssh -o BatchMode=yes -o ConnectTimeout=<s> [-o ControlMaster=auto -o ControlPath=<sock> -o ControlPersist=<d>] <address> -- <quoted argv>

- `BatchMode=yes`: no password or host-key prompt ever blocks a call; an unknown host key fails the call.
- `ConnectTimeout` is `SSHConnectTimeout` (15 s, the pre-go check's value, `hook.SSHConnectTimeoutSeconds`). The
  call's own `Cmd.Timeout` bounds the whole command as for a local one.
- The argv is shell-quoted element by element into one remote command line, so a path with spaces, quotes or
  backslashes reaches the remote program as one argument. `sshexec.Quote` single-quotes each element and writes each
  quote and backslash outside the quotes (`'\''`, `'\\'`), which sh, bash, zsh and fish, the login shells a host may
  run the line in, read alike; fish would take a backslash inside single quotes as an escape. A `Cmd.Dir` becomes `cd <dir> &&` in front; `Cmd.Env` becomes
  `env K=V ...`. `Cmd.Stdin` is passed through.
- Exit 255 is ssh's own failure (connect, auth, host key, a dropped connection): the runner returns
  `sshexec.ErrHostUnreachable` wrapping the `*runtime.ExitError`, naming the host, the address and the fix (check the
  host's ssh access). Any other exit code is the remote program's and is returned as a plain `*runtime.ExitError`,
  as a local run would.
- `control_master: true` reuses one connection per host: the socket is `<state>/ssh/<host>.sock` (directory 0700),
  `ControlPersist` is `SSHControlPersist` (10 min). A stale socket is ssh's to replace; the runner never deletes it.
  The tunnel probe and the health probe share it; the tunnel itself keeps a connection of its own, and so does git over ssh
  (`GIT_SSH_COMMAND`).
- A remote program that is missing (exit 127) is `runtime.ErrProgramMissing`, naming the host and `fanin_path`.

## hosts.yaml (RH-5, RH-6)

`hosts.<name>.address` stays the ssh destination (the key that fleet and the bash loop read today; it is not
renamed). A host that takes `loop: fanin` workers adds:

| Key | Type | Default | Notes |
|---|---|---|---|
| `fanin_path` | absolute path | required for a worker host | the `fanin` CLI on the host; the MCP server and hooks of every run there |
| `workdir` | absolute path | required for a worker host | run directories (`<workdir>/runs/<run>/`) and the run's skills; created 0700 if missing |
| `tunnel_port` | 1024 to 65535 | required for a worker host | the host's loopback port of the reverse tunnel to `fanind` |
| `mirror_dir` | relative path | `mirrors/<host>` | the control-side mirrors, under `fanind`'s state dir; absolute or `..` is refused |
| `control_master` | bool | `false` | one shared ssh connection per host (see Host runner) |

- A worker host is one that a `loop: fanin` project lists in `host` or `hosts`; `fanind` keeps a tunnel to and probes
  each one, though a task's first start goes to the home. Such a host without `fanin_path`, `workdir`
  or `tunnel_port` is a load error (rule `remote-host-keys`), naming the host, the project and the missing key. A
  host only `loop: bash` projects or `observe: true` use needs none of them.
- Two `loop: fanin` projects may not share a clone path or a worktree path unless both list only one and the same
  host (rule `remote-host-path`): a clone or worktree there would have two projects. A path never names its host: that
  is the owning task's ([kept host](kept-host.md#a-path-names-no-host)).
- A worker host added by a reload needs a restart of `fanind`: runners, run files and tunnels are wired at start.
- Two worker hosts may share `mirror_dir` only if no project lists both (rule `mirror-dir`): one mirror per project, at
  `<state>/<mirror_dir>/<project>.git` (a bare repo).
- `fanin_path`, `workdir`, `tunnel_port`, `mirror_dir` and `control_master` are restart-only keys like `host` ([config: Runtime reload](config.md#runtime-reload)); a reload
  that changes them is named in the answer and kept at the old value.

## Worktree on the host (RH-7 to RH-10)

The project's `path` is the clone on the host; `worktree_dir` (else the clone's parent) is on the host too. The
worktree name, branch and slug rules are those of [sched: Spawn](sched-dispatch.md#spawn); only the transport changes:
`worktree.Maker` takes the host runner instead of the local one, so `git worktree list --porcelain`,
`git worktree add`, `remove` and `branch -D` run over ssh. The per-checkout lock stays in `fanind`'s memory,
keyed by `<host>:<path>`.

The host holds no forge credential and no git credential, and the remote clone has no fetchable `origin`
(its `remote.origin.url` is unset). Its base refs come from the mirror:

1. `fanind` keeps `<mirror>` fresh with its own `git fetch origin` (the control host's credential), on the same
   occasions a local project fetches.
2. Before each spawn, before each fix nudge and when it reads a new base head, `fanind` runs, on the control host,
   `git -C <mirror> push --quiet <address>:<path> +refs/remotes/origin/<base>:refs/remotes/origin/<base>` with
   `GIT_SSH_COMMAND` set to the host runner's ssh options. A task with `branch` (SP-17) also gets
   `refs/remotes/origin/<branch>` the same way, before `Prepare` adopts it.
   The feed is `mirror.Feeder.Feed` (`sched.BaseFeed`), called by the scheduler before `Prepare` of a remote project. In
   order: `git init -q <path>` on the host (idempotent: it creates a missing clone and proves the host answers); a
   missing mirror is cloned bare from the origin URL (`git clone --bare`), and one without a URL is `ErrNoMirror`
   naming the clone command; `git -C <mirror> fetch --quiet origin +refs/heads/<b>:refs/remotes/origin/<b>`; then
   the push, with `+` so a rewritten base follows. No config key names the origin URL yet, so the owner clones the mirror
   once ([install](../../user/install.md#remote-worker-hosts)); after a feed `fanind` sets the mirror's fetch refspec, so a
   plain `git fetch origin <base>` in it updates `refs/remotes/origin/<base>`. Only plain branch names are fed: a name that starts with `refs/`,
   `+` or `-`, or holds `:`, whitespace, `..` or a glob character is `ErrRefused` before any command runs, so no
   refspec can write `refs/heads` and a checked-out branch is never touched. Every failure wraps `mirror.ErrFeed`
   (with `ErrHostUnreachable` when the host is down), names the host and the fix, and fails the spawn before any
   worktree is prepared. When the fetch fails for another cause than the network, the feed asks origin for each
   `branch` (`git ls-remote --exit-code`); one origin says it lacks makes the error `worktree.ErrBranchMissing` too, so
   the task starts fresh as SP-41 says. A network error of that question is wrapped, so the spawn is retried (SP-32);
   any other failure to ask leaves the fetch error. A remote project with no `BaseFeed` is `ErrNoBaseFeed`.
   The forge repo of a remote project is read from the mirror's `origin` (`git -C <mirror> remote get-url origin`),
   not from the host's clone, which has none.
3. `Prepare` then runs `git worktree add -b <branch> <path> origin/<base>` on the host with no `git fetch`
   (the fed ref is the fetch). A missing clone is created first with `git init -q <path>` over ssh.
4. The remote run's prompt says that fanind feeds `origin/<base>`: `git fetch` fails there by design, and
   `git merge origin/<base>` works on the fed ref.

`worktree.NewHosted(local, hosts)` is that Maker: a project whose `host` is not `local` runs every git argv of
`Prepare`, `Release`, `Remove`, `RemoveDetached` and `DeleteBranch` through `hosts(host)`, never the local runner. On a remote
host:

- `Prepare`, `Release` and the adopt check run no `git fetch` and no `git ls-remote`; they read the fed
  `refs/remotes/origin/<ref>` with `git show-ref`. A missing base is `worktree.ErrBaseMissing`, a missing adopted
  branch `ErrBranchMissing`; both name the mirror feed as the fix.
- A reused worktree keeps its dependency links (SP-33's `RepairLinks` is a local-filesystem step and is not run).
- A leftover directory is deleted with `rm -rf` and checked with `test ! -e`, both on the host.
- An `ErrHostUnreachable` from any step stays in the error chain (`errors.Is`); a host that cannot be reached is
  never read as "not listed", "branch missing" or "removed".
- A host with no runner (an unknown name) is `ErrGit` naming the host.

A spawn step that fails with `ErrHostUnreachable` (the feed, the worktree, the run files) is a network-class failure:
the run ends failed and the task waits behind `spawn_retry` exactly as SP-32 does for a failed fetch. Any other
failed feed or git step is `ErrGit`. git reports a dropped ssh in the feed push as its own exit 128, so a failed push
asks the host runner for `true`, and an unreachable answer makes the failure `ErrHostUnreachable`.

### Control side of a remote project (RH-38)

What `fanind` reads of a remote project outside a run's worktree it reads in the mirror, which stands in for the local
checkout: the review, its facts and worktree, the clash check's and intake's file lists, the scope check's repo files
(`origin/<base>`, with `git show` and `git ls-tree`) and the pre-go check. Without a mirror directory each is an error
before its first command.

The mirror is bare, so the runs that read files (picker, plan, triage, arbiter) do not run in it. Each gets its own
detached worktree at `<mirror>/fanin-base/run-*` (`baseTrees`, `cmd/fanind/remotecontrol.go`): `fanind` fetches
`origin/<base>`, checks it out, runs the call there and removes the tree. A tree of its own keeps the files still under a
running call when the base moves. The plan's scope paths are checked against `origin/<base>`, never against the mirror's
`refs/heads/<base>`, which stays at the clone. A failed fetch or checkout is an error before the call; a tree that could
not be removed is logged, and the first call after the next start removes it.

### fanind's git work in a remote worktree (RH-39)

`fanind`'s own git work of a run (save and push leftovers, PR hygiene, the merge check, unpushed commits, the cleanup)
goes through one runner (`hostGit`, `cmd/fanind/remotehosts.go`). It takes the directory from the command (`Dir`, else the
first absolute path in the argv) and runs the command on the host of the task that owns that worktree; a command in the
clone gets its host from the caller, and a remote project's path without either is an error
([kept host](kept-host.md#a-path-names-no-host)). The commands that need `origin` go through the mirror, as the host has none:

- `push … origin <src>:refs/heads/<branch>` fetches `<src>` from the worktree into the mirror, brings its
  [Git LFS objects](#git-lfs-objects-rh-47-rh-48) along, pushes it to `origin` without force and feeds the branch back (`BranchDelivery.PushTree`). Any other push is an error.
- `fetch origin [<branch>…]` feeds the base and the named branches, or the worktree's own one when none is named.
- `ls-remote` and `remote prune` run on the mirror.
- The diff of a scope holder's branch must move no ref, so it uses no feed: `hostGit.OriginOf` names the mirror and
  `sched` fetches and diffs there ([gate](gate.md#what-a-started-task-holds-scenarios-sc-41-to-sc-45), SC-49).

The Stop hook ([worker contract](worker-contract.md)) counts a remote run's unpushed commits as `origin/<branch>..HEAD`,
the ref the feed back keeps current, and names `fanin_push` as the fix (RH-40): the clone has no remote, so no branch
there has an upstream.

## Run files (RH-11, RH-12)

`RunFiles.Prepare` for a remote run writes `mcp.json` and `settings.json` into `<workdir>/runs/<run>/` on the host
(`sched.Files.Remotes` holds each worker host's runner, `fanin_path`, `workdir` and `tunnel_port`). A project whose host
has no entry is `ErrNoRemoteHost`; `Prepare` fails closed.

- The run directory is created first by one remote `sh -c 'umask 077; mkdir -p'`. Each file is written remote-atomic
  (`sshexec.WriteFile`): `umask 077`, the content on stdin into `<file>.tmp.<rand>`, `chmod 0600`, then `mv -f` onto the
  name, in one remote `sh -c`. A reader never sees a half file; a failed write leaves at most the tmp file, which the
  reaper removes with the run directory. A failed ssh call fails `Prepare` and leaves no local run directory.
- A remote run is Claude-only (RH-17), so no opencode config is written; `RunPaths.OpencodeConfig` is empty.
- The MCP server's `command` is the host's `fanin_path`; `FANIN_URL` (`faninmcp.EnvURL`) is
  `http://127.0.0.1:<tunnel_port>`. Hooks and the status line use the same command and the remote `mcp.json` path, so
  no command line carries the run token.
- The settings' deny list is the usual one plus `Bash(git push *)`, `Bash(gh *)` and `Bash(git remote *)` (RH-21); a
  local run's list is unchanged. The remote prompt gets a note (`sched.RemotePromptNote`) that `git push` and `gh` are
  denied, `git fetch` fails by design and the worker calls `fanin_push` (`sched.PushToolName`) with its branch name when the branch is ready.
- The control host keeps a local `runs/<run>/` directory holding a 0600 copy of `mcp.json`, written after the host
  accepted the files: `Files.Live` and the `worker.closed` marker (`Files.Closed`) work on it as for a local run.
  `result.json` lives in the remote directory; `resultwatch` reads it through a `ReadFunc` (`sshexec.Runner.ReadFile`),
  and a read that fails, such as `ErrHostUnreachable`, is `resultwatch.ErrUnreadable`, never a missing or finished
  result. The [reaper](#reaper-rh-26-rh-27) removes `result.json` with the run directory.
- `Files.CopySkills` copies a provisioned skills directory to `<worktree>-skills` on the host as a tar stream on the host
  runner's stdin (`mkdir -p` and `tar -x` in one remote `sh -c`) and returns the remote directory.

## Reverse tunnel (RH-13 to RH-15)

`internal/hosttunnel` keeps one tunnel per worker host (a host that a `loop: fanin` project names and that has a
`tunnel_port`; two projects on one host share it), each on its own `safego.Go` goroutine:

    ssh -N -o BatchMode=yes -o ConnectTimeout=<s> -o ExitOnForwardFailure=yes -o ServerAliveInterval=15 -o ServerAliveCountMax=3 -R 127.0.0.1:<tunnel_port>:<listen> <address>

- `<listen>` is the address `fanind` is bound to; an unspecified address (`:7420`, `0.0.0.0`) becomes `127.0.0.1`
  (`::` becomes `::1`). The remote side binds loopback only, so nothing else on the host's network reaches
  `fanind`. Every call over it still carries the run token.
- The process runs through `runtime.Streamer`, as the hc event streams do: a long-lived process without a timeout,
  killed with its process group when the supervisor stops. The streamer reports no exit code, so the restart log
  names the end, not the code.
- `ExitOnForwardFailure=yes`: a port taken on the host ends the tunnel at once instead of a tunnel that forwards
  nothing.
- When the process ends for any reason (or cannot start), it is started again after `TunnelBackoffMin` (5 s),
  doubling up to `TunnelBackoffMax` (5 min), on the injected `Clock`; a tunnel that stayed up for
  `TunnelBackoffMax` resets the backoff. Each restart logs `tunnel restarted` with the host, the cause and the next
  wait.
- `State(host)` is `up` or `down`, with the cause and the time of the last change. A tunnel is `down` from the start
  until its first probe answers, during its backoff and after a probe that failed; it is `up` once a probe answered.
  A failed probe leaves the process running. Each change logs `hosttunnel: tunnel state` with the host and the
  state; no token is logged.
- The probe confirms the tunnel end to end: one ssh call through the host runner runs
  `curl -fsS -o /dev/null --max-time 10 http://127.0.0.1:<tunnel_port>/api/v1/health` on the host, `fanind`'s
  unauthenticated health route. It runs `TunnelProbeFirst` (5 s) after each start, then every `HostProbeEvery`.
  The health state of Health (`host-probe`, `tunnel_down`) builds on it.
- The tunnel never spends a worker slot and never ends a run. A stop of `fanind` stops the tunnels after the drain
  (remote workers call `fanin_verify` and report through the tunnel while `fanind` drains), before the API shuts
  down, and waits until every ssh process has ended; a worker's calls during the gap are refused connections,
  which the worker MCP already retries.

## Runtime (RH-16, RH-17)

A remote run is an hc run: `hc run ... --on <host>` as [runtime-hc: Terminals](runtime-hc.md#terminals-and-runhandle)
states, with `--cwd` the remote worktree. hc's machine name is the hosts.yaml name. Observe, Prompt, Screen and
Stop use the terminal's `<host>/<t>` address. hc names a machine that is down `unreachable` or `machine_offline`:
a status read then is `runtime.ErrStatusUnknown`, never a finished or gone run, and a remote `RunSpec` with a path under
the control host's run directory is `ErrInvalidSpec` ([runtime-hc: Terminals](runtime-hc.md#terminals-and-runhandle)). The launch line's `--mcp-config` and `--settings` are the remote
paths of Run files.

Remote runs are hc-only and Claude-only: the scheduler refuses a remote spec of another runtime or kind with
`ErrWorkerKind` before any ssh call, behind the load rules below. The headless kinds (picker, review) keep running on the control host
against the control-side mirror, as today.

## Verify and the push guard (RH-18 to RH-20)

`fanin_verify` and the push guard's tier ([guard](guard.md), [worker contract: Verify](worker-contract.md#verify))
run each `verify` step as `sh -c <run>` in the remote worktree over the host runner, with `FANIN_PROJECT` set and
`verify_timeout` as the limit. The scope check's `git diff`, its file reads and the head read run there too.
`verify.Deps.Hosts` supplies the host's runner; a remote project without one is `ErrNoHostRunner`, an error.
A remote read that fails for any reason but a missing path is an error, never "not exist" (fail closed).

- The heavy lease (`verify.Leases`) stays keyed by the project's `host`, so two heavy steps never run on one remote
  host at once, and a heavy step on one host never waits for another.
- A step whose ssh fails (`ErrHostUnreachable`, a timeout of the connection, a missing `sh`) is an error (HTTP 500),
  never `fail` or `pass`; a `timeout` is only a step that ran past `verify_timeout` and was killed on the host.
  The kill is `kill` of the remote process group over the same runner; a kill that cannot reach the host leaves
  the outcome an error.

## Delivery: fanin_push (RH-21 to RH-25, RH-35 to RH-37)

A remote run cannot push: the host has no credential, and its settings deny `Bash(git push *)`,
`Bash(gh *)` and `Bash(git remote *)` on top of the usual deny list. Instead the worker calls the worker MCP tool
`fanin_push` (`faninmcp.ToolPush`), and `fanind` delivers. A local run may call it too; only a remote run needs it.

The tool takes `branch` (required: the run's own branch) and `title` and `body` (optional: the text of the PR; for
a first push, empty takes the defaults of step 8; for an open PR see [PR text](#pr-text-of-an-open-pr-rh-43-to-rh-46)). It has no other argument, so a force flag is an invalid
argument, never a forced push. It posts `faninmcp.Push` to `POST /api/v1/runs/{id}/push` with the run token and
answers `faninmcp.PushAnswer`; the route (`internal/api/push_route.go`) hands the body to `sched.Pusher`:

1. The run token is checked first (`report.ErrToken`, 401 `unauthorized`) and the run must be its task's current,
   live run (`report.ErrStaleRun`, 409 `conflict`); a refused call reaches no Deliverer (RH-35).
2. A remote run's branch is registered at its start: the branch `fanind` prepared its worktree on.
   The branch must be exactly the run's registered branch: another branch, a refspec (`a:b`), a forced one (`+a`)
   or a full ref is `faninmcp.ErrPushRefused` (403 `forbidden`) naming the given and the run's branch and the
   fix. The run's own branch is refused the same way when it is the project's base, `main` or `master`, and so is a
   remote run without a branch or a run of an unconfigured project. The Deliverer only ever gets the registered
   branch (RH-36).

   A local run's branch is otherwise stored only with its result, so a push of a local run without one reads the
   branch checked out in the run's own worktree (`sched.WorktreeOf`). When it is exactly the named branch and not the
   base, `main` or `master`, `sched.Pusher` stores it as the run's branch and delivers it. A detached head, an
   unreadable or missing worktree, or another checked-out branch is refused, naming the named and the found branch
   and telling the worker to push with `git push` and report `done_pr`. The worker's word alone never registers a
   branch (RH-36).
3. `sched.Pusher` hands a `sched.PushRequest` (project, task, run, branch, title, body) to the `sched.Deliverer`.
   A Deliverer's `faninmcp.ErrPushRefused` (step 6) stays a 403 `forbidden` refusal. Any other Deliverer error, or an
   answer without a PR number or URL, is `faninmcp.ErrPushNotDelivered` (502 `delivery_failed`) with its cause; none
   is ever a success (RH-37). `fanind` wires `sched.BranchDelivery`
   (`cmd/fanind/push.go`); `sched.NoDeliverer`, which refuses every push with that error, is the fail-closed stand-in
   for a fanind that runs without forges.

Before the delivery, `sched.Pusher` runs step 4; the Deliverer then does the rest (step 6 is not
built yet; `sched.BranchDelivery` runs 5, 7, 8 and 9):

4. Runs the push guard's tier first (`sched.PushGuard`, `cmd/fanind/push.go`), as for a local `git push` (RH-22):
   the [test-first order](guard.md#test-first-order-before-a-push-gd-13-to-gd-16) and the merge check, on the worker
   host for a remote run, then `verify`, which checks the scope first, also in a project
   without steps. A project without verify steps passes. A broken order, one that cannot be computed, a host that cannot be reached and anything else but `pass` is `faninmcp.ErrPushRefused` (403
   `forbidden`) with the outcome, as is a run without a readable worktree or a tier that cannot run; nothing is
   fetched or pushed. The tier checks the worktree while the delivery pushes the branch, so the worktree must have the
   run's branch checked out at the same commit before and after the tier (read on the host for a remote run); a
   detached head, another branch or a commit made meanwhile refuses the push. The push counts as a verify run in the
   drain (RP-20, DP-6): it is listed in `drain.verifying` until it ends, and one that starts in a drain is 503
   `draining`. A second push of the same head runs the tier again: the guard hook's memory of passed heads is
   not shared.

   The one MCP call lasts as long as the tier: every step has its own `verify_timeout`, so the whole can take far
   longer than one, and `fanind` and the `fanin` client set no limit of their own. Claude Code ends a call to a stdio MCP server after 30 minutes without an answer, so every run's settings env sets
   `CLAUDE_CODE_MCP_TOOL_IDLE_TIMEOUT=0`, which turns that limit off (`sched.EnvMCPIdle`). `verify_timeout` still
   bounds every step and every wait for the host lease. A connection that drops cancels the check, and nothing is
   pushed.
5. Fetches the run's branch from the remote worktree into the mirror:
   `git -C <mirror> fetch -q <address>:<worktree> +refs/heads/<branch>:refs/fanin/remote/<branch>`
   through the local runner, with `GIT_SSH_COMMAND` set to the host runner's ssh options (`BatchMode=yes` and
   sshexec's `ConnectTimeout`). The mirror ref is `refs/fanin/remote/<branch>`, keyed by branch, not
   `refs/fanin/<run>/<branch>`: a task's later runs keep its branch, and the `+` lets the fetched ref follow the
   worktree. `<worktree>` is the task's registered worktree
   (`sched.WorktreeOf`), `<address>` the host's in hosts.yaml. git reads the worktree over ssh; no command of this step runs on
   the host runner and nothing (no credential, token or key) is written to the host. A local run's branch is already
   in the project checkout: its `refs/heads/<branch>` is pushed from `<path>`. The pushed head is
   `git rev-parse --verify <ref>^{commit}`; a host that is not an ssh host in hosts.yaml, a task without a worktree,
   a remote project without a mirror, a failed fetch or a ref without a commit is `sched.ErrPushFetch`.
6. Refuses a branch the forge reports as protected (`forge.BranchProtection`, the branch's `protected` flag), before
   the fetch of step 5: `faninmcp.ErrPushRefused` (403 `forbidden`). A branch the forge does not have yet is not
   protected there; the forge still refuses a push its rules forbid. An unreadable answer is an error and nothing is
   pushed (RH-24).
7. Brings the branch's new [Git LFS objects](#git-lfs-objects-rh-47-rh-48) to `origin`, then
   `git -C <mirror> push -q origin refs/fanin/remote/<branch>:refs/heads/<branch>` with no `+` and no
   `--force`, with the control host's git credential: the forge refuses a non-fast-forward, and `fanind` answers
   `sched.ErrPushRejected` telling the worker it must not rewrite its branch; it pushes once, never retries or
   forces, and opens no PR. Either way `refs/remotes/origin/<branch>` and the base are then fed back to the host
   (RH-39), so pushed commits count as pushed there and a rejected worker can merge `origin/<branch>`. A failed feed back
   is an error naming the host; calling `fanin_push` again is safe, as the push and the PR are found done.
8. Reuses the PR if one is open for the branch (`ListOpen`) and sets the given text on it (next section), else opens it with the worker's `title` and `body`, or
   the branch's last subject and `sched.PushPRBody` (naming the task, the run and `fanin_push`) where they are empty,
   through the forge client ([forge](forge.md)). The push of step 7 and this step are one shared step with
   `OCPush.Deliver` (`prStep` in `internal/sched/deliver_branch.go`), which runs it with the opencode subject and body.
9. Answers `{pushed: <sha>, pr: <n>, url: <PR URL>, opened: <bool>, updated: <bool>, note: <text>}`; `note` names the files outside an advisory scope (SC-57) and those that need the owner's go, and is left out without any (GD-17, [guard](guard.md#files-that-need-the-owners-go-gd-17)); the URL is the forge's PR link (`forge.PRURL`). The worker then reports `done_pr` as usual.

A run's later fix pushes call `fanin_push` again; step 8 then reuses the PR. A fetch, push or forge call that
fails is an error answer naming the step, never a reported PR.

### Git LFS objects (RH-47, RH-48)

A fetch from the worktree carries only the pointer files of Git LFS, and the forge refuses a push whose objects it does
not have. So before the mirror pushes a remote branch, in `fanin_push` and in `BranchDelivery.PushTree`, `fanind` moves
the objects of its new commits (`internal/sched/deliver_lfs.go`):

1. `git rev-list --objects --filter=blob:limit=1024 --filter=object:type=blob refs/fanin/remote/<branch> --not
   --remotes=origin` in the mirror lists the small files of the commits `origin` lacks, and one `git cat-file --batch`
   reads them when there are any. A pointer is a file that starts with the version line of git-lfs and names a sha256.
   Without a pointer the step ends here: a push without LFS is recognised by reading the mirror alone, needs no git-lfs
   and asks the host nothing.
2. `git lfs version` must succeed on the control host, else `sched.ErrNoLFS`.
3. Each object is read from the clone's own store on the host, `<git common dir>/lfs/objects`, by `cat` through the host
   runner. Its sha256 is compared with its name and it is written to the mirror's `lfs/objects`, where it stays; an
   object already there with the right content is not read again. An `lfs.storage` set on the host is not read.
4. An object missing on the host is skipped when `origin`'s history already has the pointer (`git log
   --find-object=<blob> --remotes=origin`), so a revert to an older file can still be pushed. Any other missing object,
   and one whose content does not match its name, is `sched.ErrLFSObject`.
5. With all objects in the mirror, one `git lfs push --object-id origin <oid>...` uploads them with the control host's
   credential. A failure is `sched.ErrLFSUpload`.

Any failure stops the push before the ref moves; the error names the object or the tool and what to do next. Objects
uploaded before a ref push that is then refused do no harm: the next push finds them at `origin`. The host gets no
credential, environment or stdin. A local run's push leaves its objects to git-lfs's own hook in the checkout.

### PR text of an open PR (RH-43 to RH-46)

A worker without `gh` corrects the PR text (a dead link, a missing section, a changed decision list) with
`fanin_push`:

- With a non-blank `body`, the push of a branch whose PR is open replaces the PR's body, and its title when `title` is
  given, in one call of the forge client (`forge.PRText`, GitHub and Gitea). The answer has `updated: true`. Without a
  body the PR stays as it is; a title alone changes nothing (RH-43).
- The push of an unmoved head is a no-op for git, so a text-only fix needs no commit. It runs the same checks as every
  push (step 4), and the review runs again because the PR text changed ([review](review.md), OC-30).
- fanind's own lines in the live body stay: the line of `sched.PushPRBody`, the opencode line (`sched.OCBuiltBy`) and
  the Gitea footer (`forge.Footer`). Those the new body lacks go to its top, each once, because the gate and the squash
  read the end of a body as its trailers and the rest by section. All other text is replaced (RH-44).
- The PR must be the run's own: its head is the run's registered branch in the project's repository. A fork's PR with
  the same branch name (`forge.PR.Fork`) is neither reused nor changed (RH-45).
- A live body that cannot be read, or an update the forge refuses, is `faninmcp.ErrPushNotDelivered` with its cause and
  names the PR; the branch is pushed by then and a second call is safe (RH-43).
- The tool description, the remote prompt note, the fix step of the worker prompt, the fix, review and hygiene nudges,
  the description hint and the refusal of a `done_pr` with missing decisions all name this way (RH-46).

The change that gives RH-23 and RH-25 their tests also takes them out of the shared, tighten-only
`scripts/scenario-open.txt` and lowers `scenario_open` in `quality/baseline.json` (112 → 110); both files count
as inside that task's allowed_paths.

## Reaper (RH-26, RH-27)

The resource reaper ([sched: Resource reaper](sched-reconcile.md#resource-reaper-sw-6-to-sw-11)) and the run-end reaper
treat a remote resource the same way as a local one, with the host runner for the removal: `worktree.Maker.Remove`,
branch delete, `rm -rf <workdir>/runs/<run>` and `Runtime.Stop` (hc `kill`/`rm` with `--on` addressing). A dirty
worktree and one with unpushed commits stay, as on `local`. The merge cleanup (MG-7) also deletes the mirror's
`refs/fanin/remote/<branch>` ref of the merged branch, in the mirror of the task's host, also when an earlier step of
the cleanup failed: origin had the branch.

**Which host.** Never the project's first host by default:

| Resource | Host |
|---|---|
| `worktree`, `local_branch` | the task's kept host ([kept host](kept-host.md)) |
| `run_dir`, `pane` | the run's own, `runs.host`: the task lets go of its host with its last branch, days before its run directories are due |
| `review_worktree` | always the control host, whatever worker host is down |

A run written before `runs.host` was kept from its creation, whose worker never started, goes with the task's host while
the task keeps one, else it counts as local. A `run_dir` or `pane` row that names no run of its task, in a project with
a worker host, is kept with an error: its host is unknown.

**The run directory's path** is built from the host's `workdir` and the run ID alone, never from the row's locator. It
must be a direct child of `<workdir>/runs/`: an empty run ID, one with a `/`, `.` or `..`, and a `workdir` that is not
absolute are `ErrRunDirPath` before any command runs. After the `rm`, `test ! -e` must confirm that it is gone. The
control host's copy (`runs/<run>/`) goes after the host's directory, so a removal that fails half way keeps the row
and the copy, and a later pass does the whole removal again (SW-27).

**While the host is not `up`** (see Health), nothing on it is reaped and nothing is judged: no resource counts as
removed or gone, no worktree as clean or dirty, no branch as pushed (`Worktrees.Release` refuses with
`ErrHostUnreachable`), and no `resource_kept` event is written. The resource keeps `last_error` `unreachable`
(`model.ResourceUnreachable`), does not take a try of the `ReapPerPass` budget, and is tried again at the first pass
after the host is `up`, before the rows that failed there on their own. Also:

- `last_error` is written once per outage. fanind remembers the error the row had before, so a worktree reported
  `dirty` is not reported again after the outage; after a restart of `fanind` it is reported once more.
- A removal that ends in `ErrHostUnreachable` although the last probe said `up` counts as the host being down for the
  rest of the pass: the row is `unreachable`, takes no try, and the host is not asked again before the next pass.
- The run-end reaper ends the run of an ended task at once, but closes its terminal only when the host is `up`.
- The merge cleanup removes nothing on such a host (`sched.Remover.Hosts`): it fails with `ErrHostUnreachable`, is
  logged, and the row stays for the reaper. The branch on the forge and the mirror's ref still go.
- A tracked run temp directory (SW-22) waits for the host too. The sweep's listing still asks every host.

## Health (RH-28 to RH-31)

`fanind` probes every worker host every `HostProbeEvery` (30 s, on the injected clock) with one ssh call:
`<fanin_path> host-probe --url http://127.0.0.1:<tunnel_port> [--disk <path>]...`, which prints
`{version, protocol, tunnel, os, arch, cores, disks}` (`protocol`:
`faninmcp.Protocol` of the host's build; `tunnel`:
`ok` when `GET /api/v1/health` answered through the tunnel). The host state, in this order of precedence:

| State | When |
|---|---|
| `unreachable` | the probe's ssh failed (`ErrHostUnreachable`, the connect timeout), the command failed (a `fanin` without `host-probe`), or its answer is unreadable |
| `version_mismatch` | the host's `fanin` prints no protocol number, or one outside `MinProtocol` to `Protocol` of `fanind`'s build (RH-41) |
| `tunnel_down` | the probe ran but the tunnel did not answer, or the tunnel process has ended and is in its backoff |
| `up` | none of the above |

The gate asks whether both sides speak the same protocol, not whether they are the same build
([ADR-0032](../adr/0032-host-protocol-number.md)). Two constants in `pkg/faninmcp/protocol.go` name it:

- `Protocol` is the number of the interface between the host's `fanin` and `fanind`: the subcommands `host-probe`,
  `worker-hook`, `worker-mcp`, `worker-usage` and `report`, their arguments and flags, the hook signals, the env names
  in mcp.json, the MCP tools and their arguments, the bodies and answers of `/api/v1/runs/{id}/...`, result.json and
  the host-probe answer. It rises by one with every change of that interface, compatible or not.
- `MinProtocol` is the oldest number `fanind` still serves. It rises only when a change breaks an older host, or when
  a guard check needs new code in the host's binary (a new hook signal, a new input the hook extracts, a new answer
  field the hook must act on).

A number above `Protocol` is refused too: `fanind` decodes worker bodies strictly, so a newer host may send a field it
refuses. A missing number (below 1) has its own cause; both causes name the fix, to install `fanind`'s build at
`fanin_path`. A `protocol` that is not a JSON integer and an empty `version` are unreadable answers. Local workers use
the same interface and get no check: a live run cannot be refused.

An `up` host whose build differs from `fanind`'s carries the note `other build <host version>` (RH-42): a dev build is
`dev+<commit>` and equals only its own commit, one without a commit equals nothing. Versions are commit ids with no
order, so the note does not say older. A change of the note alone appends no event; it is logged once at info level.

- The state is kept in memory, set at start to `unreachable` until the first probe answers, and each change
  appends one `host_state` event (a daemon event; attrs `host`, `host_was`, `host_state`; detail old and new state
  and the cause). The in-memory state changes first; an event that cannot be written is tried again after the next
  probe. The first probe runs 5 s after the start, so the tunnel can come up before it.
- The tunnel supervisor's own last probe does not count: `host-probe` asks through the same tunnel and is newer.
  `fanin host-probe` exits 0 with `tunnel: down` and an `error` when the tunnel does not answer.
- `fanin doctor` adds a `remote-host` row per worker host ([Doctor](#doctor-rh-29)).
- `GET /api/v1/snapshot` `hosts` ([api: Host](api.md#host)) and `fanin status` show each host's state; a host that
  is not `up` carries the cause, an `up` one of another build the note. There is no `/api/v1/fleet` route: `snapshot.hosts` is the fleet view.
- Dispatch starts nothing on a host that is not `up`: no spawn, no handover's fresh run, no fix run. The reason is
  `host <name> <state>` (the dispatcher's admission reason, WD-13). A queued task waits; no stuck budget is spent.
  It is the queue wait kind `host` (planned) and raises no stalled loop. A task whose host goes down during its
  model pick stays queued.
- A handover or nudge that falls due for a live run on such a host is kept, the newest one per run, and runs once the
  host is `up`; one `host_held` event per run and state records it. It is dropped when the run ended or the task
  left `running` and `gating`. It is kept in memory: after a restart the gate and the run timers bring it up again.
- A host no probe covers counts as `unreachable`: a start is never a guess.
- The live runs of a host that is not `up` show status `unknown` (WD-11's unknown stretch: an unknown never ends a
  run, the stall and worker timers are spared, the owner is asked only after `unknown_status_limit`). A run's
  status is read again when the host is `up`, with a fresh stall window. Until then no observation is retried, and
  `snapshot.hosts` lists these runs as workers with status `unknown`, whatever `hc` answered; `fanin status` names
  them on the host's line. The run stores its host (`runs.host`) when it is created, so a run
  whose worker never started names it too; a local run's stays empty.

### The platform in the probe answer

`os`, `arch` and `cores` are what the host's own `fanin host-probe` says of itself (`runtime.GOOS`, `GOARCH` and
`NumCPU`); they change no host state. The health monitor keeps them per host as its platform, from the first answer
on; the placement reads them there ([placement](placement.md#the-probe-answer)). A version mismatch answer keeps
nothing: that build is not one `fanind` serves.

- `--disk` (repeatable) names a filesystem to measure: the host's `workdir` and the worktree dir of each of its
  `loop: fanin` projects that list the host (`worktree_dir`, else the checkout's parent). A path that does not exist
  yet is measured at its nearest existing parent.
- A `fanin` that refuses an unknown flag would turn the whole probe into an unreadable answer. `fanind` sends `--disk`
  only when the host's last answer carried a protocol number it serves; the first probe of a host and every probe
  after a failed one send `--url` alone. So an older host stays `up` without disks, and a new one has them from the
  second probe.
- A failed probe (ssh, or an unreadable answer) forgets the last answer, so the next probe sends `--url` alone: a
  host set back to an older `fanin` is `up` again after one failed probe, and loses its platform then too.
- An answer whose `os`, `arch` or `cores` is not what the probe is leaves the host without a platform; the monitor
  logs it. A `version_mismatch` host has none.

## Doctor (RH-29)

`fanin doctor` runs these from the control host, over the host runner (no control socket).

- `remote-host`, one row per worker host (subject the host), lists every failure with its fix: ssh without a prompt;
  `<fanin_path> host-probe` answering with a protocol number in range (RH-41) and `tunnel: ok`; `workdir` a writable
  directory; `hc machine ls` listing the host; a `claude` login (`claude auth status`, judged by its exit code
  alone, so nothing of the account is read, printed or logged); and the bare mirror of every `loop: fanin` project
  that lists the host (the fix is its `git clone --bare` line). After a failed ssh nothing else is asked.
- The health rows follow, for each host a `loop: fanin` project lists (subject the host unless noted), over the host runner:
  `host-ssh` (`true` over BatchMode ssh within `CallTimeout`); `host-hc` (`hc machine ls --json` lists the host and does
  not give it `online: false`; an entry without `online` is known, not judged); `host-fanin` (`<fanin_path> host-probe`
  runs, answers with a build, and the build equals that of the `fanin` that runs doctor (`hosthealth.BuildVersion`, fanind's own unless the daemon was not restarted after an install); another build is FAIL naming both and
  the install fix); `host-tools` (`git` and `claude` found by `command -v` in the ssh shell); `host-clone` (per project,
  subject `<host>/<project>`: `git -C <path on the host> rev-parse --verify refs/remotes/origin/<base>`); `host-tunnel`
  (the probe's `tunnel` field, `ok` or FAIL with `tunnel_port`; doctor runs in the CLI and cannot read the daemon's tunnel
  state, so it asks the host); `host-disk` (`df -Pk <workdir>` shows at least `doctor.HostDiskMinFree`, 5 GiB, available).
  After a failed `host-ssh` the other rows except `host-hc` are `skip` and say `skipped: host-ssh failed`; `host-tunnel` is
  `skip` when the probe did not run or answer (a failed `host-fanin` of that kind; a build mismatch still judges the tunnel). These rows add to the `remote-host` row, which keeps the protocol range, `workdir`,
  login and mirror checks.
- `hc` covers every host of an hc project; with several hosts its subject is `<project>/<host>`.
- `host-toolchain`, one row per project and host (subject `<project>/<host>`): `sh -c <host_check>` with a 60 s
  limit, in the host's `workdir`, or on `local` in the project's `path`. A pass shows the first output line; a
  failure names the project, the host and the first output line; an ssh failure, a timeout or an unreadable result
  fails the row. A project without `host_check` gets a `skip` row. `fanind` runs the same command itself and starts tasks
  only where it passed ([placement](placement.md#the-host-check)).
- `host-label`, one row per host that states labels (observe-only hosts left out): a warning, never a failure, when `docker` is stated and
  `docker info` does not exit 0, or `browser` is stated and none of `chromium`, `chromium-browser` or
  `google-chrome` is on PATH, or the host could not be asked. Other labels have no check (`skip`).

## Refused at load (RH-32 to RH-34)

A project with a remote worker host in `host` or `hosts` follows these rules for all its hosts. It is refused by the validator (`config.ErrInvalid`), naming the
project, the host and the fix:

- `worker_runtime: herdr` (or unset, since herdr is the default): rule `remote-runtime-hc`; set `worker_runtime: hc`.
- An opencode `worker_kind` or `fallback`: rule `remote-no-opencode`; the sandbox wrapper is local only. A Claude kind
  with an [`endpoint`](config.md#worker-kindsyaml) is accepted.
- `verify_run` on a project whose first host is a worker host: rule `verify-run-home-local`; put `local` first in
  `hosts`. The verify run stays on the control host and uses the project's clone there, while the tasks run on any
  listed host ([verify](verify.md#the-run-and-worker-hosts), RH-34, VF-61).

## Unknown, never a verdict

Fail closed. Each of these is an error, never an outcome, a judgement or a state change of a task:

- `ErrHostUnreachable` (ssh exit 255, the connect timeout) and an unreadable remote answer, on any call.
- A verify step or scope diff that could not run over ssh: error, never `fail` or `pass`; the push guard denies.
- A feed push, delivery fetch, delivery push or forge call that failed: error, never a PR or `done_pr`.
- An unreachable host for the reaper: no resource is removed, gone, clean, dirty or pushed.
- An unreachable host or a down tunnel for observation: the run's status is `unknown`; it never ends a run and
  never counts as stalled or idle.
- A probe that cannot be read: the host is `unreachable`, never `up`.

## Limits

| Name | Value | Use |
|---|---|---|
| `SSHConnectTimeout` | 15 s | every ssh call and the tunnel |
| `SSHControlPersist` | 10 min | `control_master: true` |
| `TunnelBackoffMin` / `TunnelBackoffMax` | 5 s / 5 min | tunnel restart |
| `TunnelProbeFirst` | 5 s | first tunnel probe after a start |
| `HostProbeEvery` | 30 s | health probe |

## Not yet

- The base feed before a fix nudge: a live worker gets the new base with its next push.
- Reading a remote run's `result.json` when its report never arrived.
- Reads of a learn curate task and of the formal coverage in a remote project's mirror; `quality.mirror` runs there.
- A key for the origin URL, so that `fanind` clones a missing mirror itself.
- Remote headless runs (picker, review on the host) and opencode on a remote host.
- Explore runs on a remote host keep their own spec ([explore](explore.md#where-it-runs)).
- Moving a live run between hosts; a host change takes effect for new runs only.
