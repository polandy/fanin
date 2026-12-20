# ADR-0027: Remote worker hosts over plain ssh, delivery by fanind

Status: accepted

## Context

`loop: fanin` runs workers on the control host only (`loop-fanin-local-host`, `ErrRemoteHost`). Some projects need
a worker on another machine: more cores, another architecture, a host with the project's hardware or data. The
bash orchestrator did this with `ssh -o BatchMode=yes … bash -s` (FP-4). Constraints already decided:

- `fanind` is the single event loop and the store is its own SQLite file (concept D1, D3); every external process
  goes through `runtime.Runner`, every wait through the injected `Clock`.
- hc already starts and observes terminals on another machine with `--on <host>` (ADR-0003,
  [runtime-hc](../spec/runtime-hc.md)).
- Workers talk to `fanind` only over the worker MCP and hooks, with a per-run token (worker contract).
- Workers never approve or merge their own work, never force-push and never push to the base (GD-3, GD-6). The
  forge token lives on the control host.
- An unreadable answer is an error, never a verdict.

## Options

- **A. A host daemon (`fanind --worker` or a "result watcher") on each worker host.** It would prepare worktrees,
  write run files, run verify and report over its own API. Rejected: a second long-running process per host with
  its own lifecycle, upgrades, config and restart semantics; two places that hold run state, so a restart of either
  needs a reconciliation protocol between them; an API with its own authentication between daemons; and the host
  daemon would need git and forge credentials to deliver. Everything it would do is a short command that ssh can
  run.
- **B. A shared filesystem (NFS, sshfs) for worktrees and run directories.** `fanind` would write files and run git
  locally on a mounted tree. Rejected: git on a network filesystem is slow and its locking is unreliable across
  clients; atomic rename and fsync semantics differ per mount; a hung mount blocks `fanind`'s goroutines in
  uninterruptible I/O, where no ctx or timeout reaches; verify steps would still have to run on the host, so ssh is
  needed anyway; and an unreachable host looks like a hung read instead of a clear error.
- **C. Plain ssh from `fanind`, per command.** A host-bound `runtime.Runner` runs every remote command
  (`BatchMode=yes`, `ConnectTimeout`, exit 255 as `ErrHostUnreachable`, optional `ControlMaster`); one reverse
  tunnel per host carries the worker MCP back to `fanind`; hc runs the terminal with `--on`. Costs: a supervised
  tunnel per host, quoting of every remote argv, and a round trip per command (the control master cuts most of it).

For delivery, under C:

- **C1. The worker pushes from the host** as a local worker does. Needs a forge or git credential on the host,
  and the no-force and no-protected-branch rules then rest on the host's deny list alone.
- **C2. `fanind` delivers.** The worker calls `fanin_push`; `fanind` fetches the branch from the remote worktree
  into a control-side mirror, applies the rules itself, pushes fast-forward only and opens or reuses the PR through
  its forge client (as `OCPush` does for opencode). Costs: a mirror per project and a new worker tool.

## Decision

C with C2: plain ssh through one host runner, a reverse tunnel per host, hc `--on` for the terminal, and delivery
by `fanind` through a control-side mirror. The worker host holds no forge or git credential; its base refs are
pushed into it from the mirror. The spec is [remote-hosts](../spec/remote-hosts.md).

## Consequences

- The host needs only sshd, git, hc and the `fanin` CLI at `fanin_path`; nothing on it outlives a run, so a host
  reinstall loses no state that the store does not hold.
- Delivery rules are enforced where the credential is, on the control host, not by a deny list a worker could get
  around; the same rules can later replace the local worker's `git push` too.
- Every remote failure has one shape (`ErrHostUnreachable` or a remote exit code), and an unreachable host is an
  unknown that blocks reaping and judging instead of a verdict.
- Workers on a remote host cannot `git fetch`; they depend on `fanind` feeding `origin/<base>`. A worker that needs
  a newer base than fanind fed waits for the next feed.
- Harder: the tunnel is a moving part with its own health state; the fanin CLI on the host must match `fanind`'s
  version (`version_mismatch` starts nothing), so a deploy updates the hosts too.
- Revisit if hosts need to run headless kinds or opencode, if the per-command ssh round trip dominates spawn time
  even with `ControlMaster`, or if a host must work while the control host is down.
