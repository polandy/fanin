## 5. Gitea gate + dry-activate (NixOS config repo)

These scenarios cover `gitea-gate.sh`, `gitea-pr.sh` and the dry-activate step.

**GT-1**
- Given: a `PUSHED <branch>` on a Gitea project.
- Then:
  - Odd or base branches are refused; an open PR for the branch is reused.
  - Otherwise a PR is opened against the base: titled by the oldest commit, the body lists every commit, plus
    the "Opened by the orchestrator" footer.
  - If the open PRs cannot be listed: an error, never a second PR.
- Source: `gitea-pr.sh`. Test: `internal/forge/gitea/write_test.go`. Mark: PARITY (fanin's footer reads "Opened by fanin.").
- fanin: a `pushed` result of a PR task on a Gitea project opens (or reuses) the branch's PR through the forge, then
  goes on as for `done_pr` (head check, gate); the worker is never nudged. A forge error asks the owner with a
  retryable cause. Tests `TestOpenPushed/GT-1_*` in `internal/sched`.

**GT-2**
- Given: PUSHED on a GitHub project.
- Then: `ERROR … is not a gitea project`.
- Source: `loop.sh:506`. Test: `internal/forge/resolver_test.go`. Mark: PARITY.

**GT-3**
- The verdicts:
  - Open, mergeable, checks green, docs-only: `GREEN docs`.
  - Any non-docs file (CLAUDE.md included): `GREEN code`.
- Source: `gitea-gate.sh`. Test: `internal/gate/gitea_test.go`. Mark: PARITY.

**GT-4**
- No status yet: PENDING "no checks", which becomes `NOCI` after 5 polls at 60 s.
- Running checks: polled until settled, RED after 40 polls.
- Source: `loop.sh:223-234`. Test: `internal/gate/gitea_test.go`, `internal/gate/helpers_test.go`, `internal/gate/wait_test.go`. Mark: PARITY (limits become config).

**GT-5**
- Then RED for each of these, all reasons together:
  - A failed check.
  - A conflict (it wins over running checks).
  - The PR is closed or merged, or aimed at another base.
- Source: `gitea-gate.sh`. Test: `internal/gate/gitea_test.go`, `internal/gate/wait_test.go`. Mark: PARITY.

**GT-6**
- Given: an MCP failure.
- Then:
  - PR unreadable: the gate dies.
  - Status or files unreadable: PENDING, never GREEN.
  - A non-numeric PR dies before any call.
- Source: `gitea-gate.sh`. Test: `internal/forge/gitea/read_test.go`, `internal/forge/resolver_test.go`, `internal/gate/gitea_test.go`, `internal/gate/github_test.go`, `internal/gate/wait_test.go`. Mark: PARITY.

**GT-7**
- Given: `GREEN docs`.
- Then: auto-merge under the merge lock and post-merge hook, as `(docs-only, auto)`.
- Source: `loop.sh:513-516`. Test: `internal/sched/merge_policy_test.go`, `internal/sched/shape_pr_test.go`. Mark: PARITY (owner decision).

**GT-8**
- Given: `GREEN code` or `NOCI`.
- Then:
  - `dry-activate.sh` fetches the base and the branch, prints the firewall-diff line, and runs
    `nixos-rebuild dry-activate` in a throwaway worktree.
  - The loop ends `ready #n (ci; dry-activate: firewall: …; would: …)`. The owner's go merges it.
- Source: `loop.sh:520-524`, `dry-activate.sh`. Test: `cmd/fanind/merge_test.go`, `internal/hook/prego_test.go`, `internal/sched/merge_bind_test.go`, `internal/sched/merge_policy_test.go`, `internal/sched/prego_test.go`, `internal/sched/shape_pr_test.go`. Mark: PARITY.
- fanin: generic `pre_go_check` (`hook.PreGo`), tests `TestPreGo/GT-8_*` in `internal/sched` and `internal/hook`.
  A failing or missing check asks the owner and never merges (FP-6). The NixOS `dry-activate` stays outside the repo.

**GT-9**
- `firewall-diff`: changes to firewall, openFirewall, iptables/nft, compose ports or `network_mode: host` are
  summarised; otherwise "no port or firewall rule changes".
- Source: `firewall-diff.sh`. Test: —. Mark: PARITY.
- fanin: not ported; the script stays outside the repo and runs as a project's `pre_go_check`.

**GT-10**
- Gitea calls go through the MCP (`python3 -I gitea_mcp.py`); the token stays in gitea-mcp.
- Source: `lib.sh gitea()`. Test: `cmd/fanin/cmd_config_test.go`, `internal/config/effective_test.go`, `internal/doctor/doctor_test.go`, `internal/forge/forge_test.go`, `internal/forge/gitea/redact_test.go`, `internal/forge/github/redact_test.go`, `internal/forge/secret_test.go`. Mark: CHANGES.
  The Go `forge/gitea` client must keep the token out of fanin's logs and config dumps.

**GT-11**
- Given: a Gitea project with `quality.mirror` (`Target.Mirror` set).
- Then: fanind fetches the PR head, runs the mirror there and uses it as the CI verdict instead of the forge's
  statuses; the `fanin/review` and `fanin/scope` statuses still count. Passed with a ready review is `GREEN`, which
  auto-merges (MG-13); a red mirror is RED, cause `ci`, with `mirror log: <end of output>`; no review is RED
  `no_review`, one that is not ready RED `review`. A project without `quality.mirror` keeps GT-3 to GT-5.
- The same head runs the mirror once; a new head runs it again.
- Source: owner decision Q-26. Test: `internal/gate/mirror_test.go`, `cmd/fanind/mirror_test.go`. Mark: CHANGES (new).

**GT-12**
- Given: the mirror of GT-11 cannot run, or the PR cannot merge.
- Then: a failed fetch or checkout, or a mirror past its timeout, is an error wrapping `ErrUnreadable`, never a
  verdict, and is not remembered. A PR that is closed, aims at another base or conflicts is RED without a mirror
  run. An unreadable PR runs none.
- Source: owner decision Q-26. Test: `internal/gate/mirror_test.go`, `cmd/fanind/mirror_test.go`. Mark: CHANGES (new).

**GT-13**
- Given: a project with `pre_go_check` and `pre_go_check_host`, and a PR waiting for the owner's go.
- Then: fanind runs the check on the host over `ssh` (no local worktree) as `<pre_go_check> '<branch>' '<head sha>'`,
  bounded by `pre_go_check_timeout` (default 30m). It records the exit code and the last lines of the output like the
  local check. An unreachable host (ssh exit 255), a timeout and a non-zero exit are three distinct errors
  (`ErrPreGoUnreachable`, `ErrPreGoTimeout`, `ErrPreGoFailed`), each asks the owner and never merges. The check must
  print `FANIN_HEAD=<sha>` of the commit it checked; a missing line or another sha than the PR head is
  `ErrPreGoStale`, the result is dropped and the owner is asked. No secret goes on the command line.
- `fanin doctor` row `pre-go-host`: ok when `ssh <host> true` answers without a prompt; FAIL with the ssh error otherwise.
- Source: owner task fanin-432. Test: `TestPreGoRemote` in `internal/hook` and `internal/sched`,
  `TestDoctorPreGoHostGT13`, `internal/config` `GT-13_*`. Mark: CHANGES (new).

**GT-14**
- Given: a project with `verify` steps (or `quality.mirror`) whose verify tier ran to an outcome on a clean worktree,
  and whose head commit later is the head of an open PR.
- Then: fanind posts one commit status per verify entry that ran on that head: context `fanin/verify/<name>`, state
  `success` or `failure`, the step's summary (`pass`, `exit 2`, the timeout) as description. It posts them at the
  next gate read or before the merge, once per head, on every forge with commit statuses. A tier run on a dirty tree
  records nothing; steps after the first failing one get no status; a busy step is no outcome. The Gitea gate does
  not count `fanin/verify/<name>` as CI (a project without a runner stays `NOCI`), but a failed one is a failed
  check, so the PR is RED `ci` and does not merge. A status that cannot be posted is an error, never a pass.
- Source: owner task fanin-865. Test: `internal/verify` `TestRecordGT14`, `cmd/fanind` `TestVerifyStatusesGT14`,
  `internal/gate` `TestGiteaVerifyEntriesGT14`. Mark: CHANGES (new).

**GT-15**
- Given: a PR about to merge on a forge that exposes its base branch's required status contexts (Gitea branch
  protection with `enable_status_check`).
- Then: fanind compares the contexts (exact or glob) with the head's statuses. A context without a successful status
  stops the merge before any merge call with `forge.ErrChecksMissing`; the task goes to `needs_owner` with a question
  that names the missing contexts and offers `retry gate` once they are posted. An unreadable protection is an error
  and never merges. fanind never force-merges and never changes branch protection.
- Source: owner task fanin-865. Test: `cmd/fanind` `TestMergeRequiredContextsGT15`, `internal/forge/gitea`
  `TestRequiredContextsGT15`, `internal/sched` `TestMergeFails/GT-15_*`. Mark: CHANGES (new).

**GT-16**
- Given: Gitea refuses a merge with HTTP 405 (`Not all required status checks successful`).
- Then: the refusal is `forge.ErrMergePolicy`. fanind reads the required contexts and the head's statuses again; when
  some are missing it is `forge.ErrChecksMissing` naming them, and the owner question of GT-15 follows at once.
  Without a missing context the refusal keeps the base-policy path (one re-gate, then the owner).
- Source: owner task fanin-865. Test: `internal/forge/gitea` `TestMerge405GT16`, `cmd/fanind`
  `TestMerge405NamesContextsGT16`. Mark: CHANGES (new).

**GT-17**
- Given: a project with unposted verify outcomes (GT-14) and a gate read whose PR read, made to post them, fails with
  a transient error (`forge.ErrNetwork`: transport failure, HTTP 5xx, gh's `GraphQL: Something went wrong while
  executing your query`; one matcher, `networkMarkers` in `internal/forge/github`).
- Then: the read is repeated on the injected clock after each of `github.MergeRetryDelays` (10 s, 30 s, 60 s) and the
  statuses are posted on the first success. After the last retry the error names the retries and goes to
  `needs_owner` once, as a retryable question. A permanent error (`forge.ErrAuth`, `forge.ErrNotFound`, anything
  unclassified) is not retried and asks at once.
- Source: owner task fanin-1061 (2026-12-17). Test: `cmd/fanind` `TestVerifyStatusReadRetryGT17`. Mark: CHANGES (new).
