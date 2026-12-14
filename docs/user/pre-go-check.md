# Pre-go check

A project can set `pre_go_check` (see [Configuration](configuration.md)): a command that fanind runs on a PR
before it asks for your go. Its output ends the `ready` line, so the question you answer shows what the merge
would do. fanin ships no check; you write one for your project (for example a dry run of a deploy, or a summary
of firewall, port and `network_mode: host` changes in the diff).

## When it runs

The check runs when a PR that waits for the owner's go (`ready #<n>`) has passed the gate, and only then. A PR
that merges without the owner does not run it. A go that arrives while the check runs merges after the check ends
with exit 0, never before.

## What fanind does

1. `git fetch origin <base> <branch>` in the project's checkout.
2. `git worktree add --force --detach <state dir>/prego/<project>-<pr> FETCH_HEAD`: a throwaway worktree of the PR's head.
3. `sh -c <pre_go_check>` with the worktree as working directory.
4. `git worktree remove --force` of the worktree, whatever the check did.

## Interface

Environment, on top of fanind's own:

| Variable | Value |
| --- | --- |
| `FANIN_PROJECT` | project name |
| `FANIN_PR` | PR number |
| `FANIN_BASE` | base branch name, e.g. `main` |
| `FANIN_BRANCH` | the PR's head branch |
| `FANIN_BASE_REF` | `origin/<base>`, fetched just before; diff against it, e.g. `git diff "$FANIN_BASE_REF"...HEAD` |

Exit codes:

- `0`: the check ran; its stdout goes on the ready line.
- anything else: the check failed. The task goes to `needs_owner` with a question that names the PR and the last
  line of stderr (else stdout). The PR is not merged and no go is asked for; fix the check or the PR, then
  answer. A fetch or worktree failure, a missing `PreGo` runner or an unknown branch is treated the same way: an
  unreadable check is never an all-clear.

Output: stdout only. Non-empty lines are trimmed and joined with `; `, and the result is cut at 600 characters.
Keep it to one or two short lines, for example:

```
dry-activate: firewall: no port or firewall rule changes
would: restart nginx
```

gives

```
ready #42: GREEN code <title>; <gate note>; dry-activate: firewall: no port or firewall rule changes; would: restart nginx
```

An empty output leaves the ready line as it is. A check is killed after `pre_go_check_timeout` (default 30m) and
counts as failed.

## On another host

Some checks only run on one machine, for example a system activation dry run on the target host. Set
`pre_go_check_host` to an ssh destination (a name from your `~/.ssh/config` or `user@host`) and fanind runs the check
there instead of in a local worktree:

```
ssh -o BatchMode=yes -o ConnectTimeout=15 <host> <pre_go_check> '<branch>' '<head sha>'
```

The check gets the PR's branch and its head SHA as arguments and no environment from fanind; it fetches the branch
itself. Log in with a key or agent: ssh never asks for a password (`BatchMode`), and no secret is put on the command
line. The check must print `FANIN_HEAD=<sha>` with the commit it checked; fanind drops that line from the ready line.

Four causes, each asks you and never merges:

| Cause | Meaning | Fix |
| --- | --- | --- |
| unreachable | ssh exited 255: no connection or login | fix the host or key; `fanin doctor` row `pre-go-host` probes it |
| timeout | past `pre_go_check_timeout` | speed up the check or raise the timeout |
| failed | any other non-zero exit; the question has the exit code and the last 3 lines | fix the check or the PR |
| stale | no `FANIN_HEAD=` line, or another sha than the PR head | check out the given SHA, not the branch tip |

Do not let the check itself exit 255, ssh uses that code for a connection error.
