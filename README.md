<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/brand/logo/fanin-lockup-horizontal-dark.svg">
    <img alt="fanin" src="docs/brand/logo/fanin-lockup-horizontal-light.svg" width="360">
  </picture>
</p>

<p align="center"><strong>Fan out to coding agents. Fan in to main.</strong></p>

<p align="center">
  <a href="https://github.com/polandy/fanin/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/polandy/fanin/actions/workflows/ci.yml/badge.svg"></a>
  <a href="LICENSE"><img alt="License: Apache-2.0" src="https://img.shields.io/badge/license-Apache--2.0-blue"></a>
  <a href="go.mod"><img alt="Go version" src="https://img.shields.io/github/go-mod/go-version/polandy/fanin"></a>
</p>

fanin runs coding agents on your projects' task lists and brings their work back to `main`. For each task it
starts one fresh worker (Claude Code or opencode) in its own [herdr](https://github.com/herdrdev/herdr) pane and
git worktree, watches it until it reports, and turns the result into one reviewable pull request. The forge's
checks and an automated review gate the PR, and fanin squash-merges it when it is green.

It is for people who run several coding agents against the same repositories and want the queue, the review gate
and the merge handled by a daemon instead of by whoever has a terminal open.

## Why fanin

- **One task, one worker, one PR.** Every task gets a fresh agent in an isolated worktree and ends as a single
  pull request you can review.
- **The forge gates, fanin merges.** Branch protection and required checks gate the PR; fanin's own review is
  one more required check (`fanin/review`). fanin squash-merges a green PR itself ([ADR-0014](docs/dev/adr/0014-fanin-merges-green-prs-itself.md); this repository's own PRs wait for the owner's go), except releases, changes that loosen a
  quality guard and projects you set to `merge.policy: go`: those wait for your `fanin go`.
- **You are asked only when it is yours to decide.** Questions come with options and a recommendation, and can be
  answered from the CLI, an agent session (MCP) or the web UI. A push note can tell you one is open.
- **No agent session has to stay open.** A daemon drives the work; state lives in SQLite, so a restart picks up
  where it stopped and adopts the workers still running.
- **Runs are bounded.** A stalled or spent worker is nudged, then replaced by a fresh one with a handover built
  from facts: the branch, the PR, its checks and the last failing step.
- **You can watch and take over.** Workers run in terminal panes, not behind a curtain.

## How it works

```mermaid
flowchart LR
    T[Task list] --> F{fanind}
    F -->|fan out| W1[Worker 1<br/>own worktree]
    F -->|fan out| W2[Worker 2<br/>own worktree]
    F -->|fan out| W3[Worker 3<br/>own worktree]
    W1 --> P1[PR]
    W2 --> P2[PR]
    W3 --> P3[PR]
    P1 --> G[CI + review<br/>gate]
    P2 --> G
    P3 --> G
    G -->|fan in| M[(main)]
```

- `fanind`, a Go daemon, holds the scheduler, a SQLite store, the HTTP API with the web UI, and adapters for
  worker runtimes and forges (GitHub through `gh`, Gitea and Forgejo through their API).
- `fanin`, the CLI, queues tasks, answers questions, gives the go and shows what runs. `fanin mcp` offers the
  same to an agent session.
- Tasks come from `fanin task add`, from the `TODO.md` checklist of a project, or from webhooks and cron entries.
- Workers report a structured result (`done_pr`, `pushed`, `blocked`, ...) through a small MCP tool; pane text is
  read only to spot dialogs and stalls. A permission prompt no allow rule covers becomes a question to you.
- A fresh review agent reviews each green PR head and posts its verdict as the `fanin/review` commit status.
- A merged PR can run a post-merge hook, for example a deploy; a failed hook holds the project's merges.

## Quick start

You need a Linux host with `git`, [`gh`](https://cli.github.com/) (logged in, or `GH_TOKEN` set),
Claude Code and [herdr](https://github.com/herdrdev/herdr), plus Go 1.26 to build. Details and the systemd unit
are in [Install](docs/user/install.md).

```sh
make build                                   # bin/fanind and bin/fanin
mkdir -p ./fanin-config/projects
cp -r config/examples/. ./fanin-config/
rm ./fanin-config/triggers.yaml ./fanin-config/projects/{alpha,beta}.yaml
```

Edit `fanin.yaml`, `forges.yaml` and `worker-kinds.yaml` for your setup and add one project file. The smallest
project that fanin drives:

```yaml
# ./fanin-config/projects/myapp.yaml: the file name is the project name
path: /path/to/myapp        # a clone whose origin is the forge repo
host: local
forge: github
loop: fanin
max_parallel: 2
max_active_prs: 3
verify:
  - {name: test, run: make test}
```

Require the checks `ci` (your CI job) and `fanin/review` on `main` in the forge's branch protection, then:

```sh
export FANIN_OWNER_TOKEN=$(openssl rand -hex 32)
bin/fanin config validate ./fanin-config     # prints "ok" with the project count
bin/fanind --config ./fanin-config &          # logs "fanind: serving"

export FANIN_CONFIG=./fanin-config FANIN_URL=http://127.0.0.1:7420 FANIN_TOKEN=$FANIN_OWNER_TOKEN
bin/fanin doctor                              # herdr, forge login, branch protection, models
bin/fanin task add --accept-warnings --project myapp --task "add a --version flag"  # a short task needs the flag
bin/fanin status                              # one line per project
bin/fanin overview                            # what is next, waiting for you, ready for go
```

Open `http://127.0.0.1:7420/ui/` for the pipeline, decisions and hosts views (on a phone: Now, Projects and Hosts). When a task asks a question,
answer it with `fanin answer <task> <option>`; when a PR waits for you, `fanin go <task>` merges it.

## Documentation

For users and operators:

- [Install](docs/user/install.md): build, directories, secrets, systemd, branch protection, upgrade
- [Configuration](docs/user/configuration.md): every config file and key, runtime reload, `fanin config validate`
- [Operation](docs/user/operation.md): the CLI, task states, holds, questions, the web UI, MCP servers, metrics
- [Pre-go check](docs/user/pre-go-check.md): show what a merge would do next to the ready PR

For contributors: the [concept](docs/dev/concept.md), the per-area [specs](docs/dev/spec/), the
[acceptance scenarios](docs/dev/scenarios.md), the [API description](docs/dev/openapi.yaml), the
[coding guidelines](docs/dev/guidelines.md), the [project guidelines](docs/dev/project-guidelines.md) for the
repositories fanin works on, and the [brand files](docs/brand/README.md).

## Contributing

You need Go (the version in `go.mod`), `make`, `shellcheck`, `actionlint` and `zizmor` (all in `nix develop`).

```sh
make ci    # gofmt, shellcheck, workflow lint, go vet, go build, go test, private-data checks
```

See [`CONTRIBUTING.md`](CONTRIBUTING.md).

## License

Apache License 2.0, see [`LICENSE`](LICENSE) and [`NOTICE`](NOTICE). The brand files in
[`docs/brand/`](docs/brand/) use the same license; the Geist fonts there stay under the SIL Open Font License.
