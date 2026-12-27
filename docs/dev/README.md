# Developer guide: where code goes and what a change must touch

## Specs

Also: [concept](concept.md), [scenarios](scenarios.md), [guidelines](guidelines.md),
[project guidelines](project-guidelines.md), [design concept](design-concept.md) and [decisions](adr/).

- [agent-ui](spec/agent-ui.md): Planned requirements for the agent UI
- [api](spec/api.md): HTTP API and event stream
- [assistant](spec/assistant.md): The assistant, planned
- [autopilot](spec/autopilot.md): Stop causes and classes; the rest of autopilot is unbuilt
- [config](spec/config.md): Config directory, schemas and reload
- [cross-project](spec/cross-project.md): Waits of one project's task on another's
- [daemon](spec/daemon.md): fanind start-up and status
- [explore](spec/explore.md): Scheduled exploration runs, planned apart from the config block
- [forge](spec/forge.md): The seam to GitHub and Gitea
- [formal](spec/formal.md): Formal verification, mostly design
- [gate](spec/gate.md): How a PR head turns green, pending or red
- [guard](spec/guard.md): What the push guard hook refuses
- [guard-check](spec/guard-check.md): The second check of guarded PRs (prompt and parser built, nothing calls it)
- [handover](spec/handover.md): Follow-up run after a spent budget
- [hc-program-status](spec/hc-program-status.md): Spike record on the hc program status
- [headless-picker](spec/headless-picker.md): Headless runs and the next-task picker
- [intake](spec/intake.md): How every source becomes a queued task
- [kept-host](spec/kept-host.md): The host a task keeps; choosing between hosts is unbuilt
- [learn](spec/learn.md): Recurring red causes become learn tasks
- [milestone](spec/milestone.md): Goal, task set, acceptance and release
- [model](spec/model.md): Domain types, states and events
- [modules](spec/modules.md): Input modules, planned
- [notify](spec/notify.md): Push notes to the owner
- [observability](spec/observability.md): Logs, metrics, overview and doctor
- [operator-run](spec/operator-run.md): Operator runs, planned
- [owner-mcp](spec/owner-mcp.md): The owner's MCP server
- [owner](spec/owner.md): Questions, answers, go, holds and pauses
- [permission](spec/permission.md): Allowlist for a worker's permission prompts
- [placement](spec/placement.md): Load-aware placement, judging the load is unbuilt
- [plan](spec/plan.md): A goal becomes queued tasks
- [prompt](spec/prompt.md): Worker prompts and nudges
- [quality](spec/quality.md): The quality ladder of a project
- [remote-hosts](spec/remote-hosts.md): Workers on other hosts
- [render](spec/render.md): Markdown status log per project
- [review](spec/review.md): Headless review verdict on a PR head
- [runner-timeout](spec/runner-timeout.md): Time limits of external processes
- [runtime-hc](spec/runtime-hc.md): Worker runtime adapter for hc
- [runtime-herdr](spec/runtime-herdr.md): Worker runtime interface and herdr adapter
- [sched-admission](spec/sched-admission.md): Slots, lanes, task choice and budgets
- [sched-dispatch](spec/sched-dispatch.md): Spawn, model quota and clashes
- [sched-files](spec/sched-files.md): Every production file of the scheduler
- [sched-gate](spec/sched-gate.md): PR tasks, review run and broken gate
- [sched-merge](spec/sched-merge.md): Merge queue, go and release hold
- [sched-phases](spec/sched-phases.md): Persisted loop state and resume by phase
- [sched-reactor](spec/sched-reactor.md): The reactor, its components and dependencies
- [sched-reconcile](spec/sched-reconcile.md): Resume, stuck tasks, repairs and resource reaper
- [sched-restart](spec/sched-restart.md): Restart, drain, leases and limits
- [sched-stack](spec/sched-stack.md): A task that starts on the PR branch of its gating predecessor
- [sched-tasks](spec/sched-tasks.md): Analysis, plan and learn task kinds
- [sched-timers](spec/sched-timers.md): Watchdog timers, dialogs and nudges
- [sched](spec/sched.md): Scheduler overview and index
- [shadow](spec/shadow.md): Importer of the bash orchestrator's state
- [stats](spec/stats.md): Fact tables behind the stats
- [store](spec/store.md): SQLite store and migrations
- [sweep](spec/sweep.md): Removal of worktrees, branches and run directories
- [tui](spec/tui.md): Terminal client, specified and not built
- [ui](spec/ui.md): Web UI
- [verify](spec/verify.md): Run a PR head to check it works
- [web-splash](spec/web-splash.md): Start splash of the web UI
- [worker-contract](spec/worker-contract.md): What a worker reports, asks and may do
- [worker-lifecycle](spec/worker-lifecycle.md): Nudges and cold handover of an idle worker

## Code map

- `cmd/fanin`: The fanin CLI
- `cmd/fanind`: The daemon: config, store, HTTP API, wiring
- `cmd/scenariocheck`: Fails on a scenario ID without test or mark
- `internal/allowrule`: Entries of a permission allowlist
- `internal/api`: Owner-facing HTTP API, event stream and web UI
- `internal/apimcp`: Read-only MCP server
- `internal/arbiter`: Rules on blockers of a review that does not converge
- `internal/archive`: Compressed task archive, per project and month
- `internal/ask`: A worker's fanin_ask becomes an owner question
- `internal/atomicfile`: Replaces a file in one step
- `internal/clash`: Files two open PRs add that cannot both merge
- `internal/cleanup`: Removes what a merged PR leaves behind
- `internal/cli`: Exit codes and output helpers
- `internal/clock`: The only place that touches wall-clock time
- `internal/config`: Loads and validates the config directory
- `internal/coveragefloor`: Tests of the coverage floor script
- `internal/dbsize`: Samples the database size, warns over budget
- `internal/decide`: Records questions a worker decided itself
- `internal/deploy`: Record of the self-deploy step
- `internal/deps`: Pins shared dependencies
- `internal/digest`: Summarises the log of failed CI jobs
- `internal/doctor`: Checks that every component fanin depends on answers
- `internal/drain`: Stops new work, lets running work end
- `internal/eventrate`: Warns when one event type floods the log
- `internal/fleet`: Hosts view of the snapshot
- `internal/forge`: Seam to a code forge
- `internal/gate`: Reads a PR: green, pending or red
- `internal/guard`: Worker rules checked by Claude Code hooks
- `internal/guardcheck`: Asks a fresh agent whether a guarded change loosens anything
- `internal/hook`: Post-merge hook under a merge hold
- `internal/hosthealth`: Health probe of each remote worker host
- `internal/hostload`: Reads the load of the host it runs on
- `internal/hosttunnel`: SSH reverse tunnel per remote host
- `internal/hygiene`: PR title and branch freshness, repaired without judgement
- `internal/intake`: Turns every task source into a queued task
- `internal/learn`: Lessons memory of a project
- `internal/ledger`: One review round of a PR's blocker ledger
- `internal/lesson`: Hot and cold lessons, check tasks
- `internal/loosen`: Does a diff loosen a quality check
- `internal/mergecheck`: Fails a merge commit that drops files or keeps markers
- `internal/metrics`: Prometheus metrics
- `internal/milestone`: Increments with goal, tasks, acceptance and release
- `internal/mirror`: Bare mirror of a remote project
- `internal/model`: Domain types and state machines
- `internal/notify`: Push notes to the owner
- `internal/owner`: Questions, answers, go, holds and pauses
- `internal/ownermcp`: The owner's MCP server
- `internal/palette`: Colour of each project
- `internal/pathglob`: Repo-relative path globs
- `internal/permission`: Decides a worker's permission prompts
- `internal/pick`: Picks the next task with a headless run
- `internal/plan`: Reads the answer of a plan run
- `internal/prclose`: Closes PRs of tasks ended without a merge
- `internal/primages`: Hosts a worker's PR images
- `internal/prompt`: Renders worker prompts and nudges
- `internal/queuemcp`: Queue-tier MCP server with one tool
- `internal/reload`: Swaps the daemon's config at runtime
- `internal/render`: Markdown status log from the store
- `internal/report`: Records worker reports
- `internal/reserve`: Numbers of numbered series, one per task
- `internal/resultwatch`: Watches a run directory for result.json
- `internal/review`: Posts the review verdict on a PR head
- `internal/runtail`: Live pane tail of a run
- `internal/runtime`: Seam for every external process
- `internal/safego`: Goroutines that cannot panic the process down
- `internal/scenariocheck`: Scenario IDs and repo-file checks
- `internal/sched`: The event loop that fills slots with workers
- `internal/scope`: Checks a task's allowed_paths
- `internal/selfdeploy`: Triggers the daemon's own deploy
- `internal/shadow`: Mirrors the bash orchestrator's state
- `internal/skills`: Claude skills handed to runs
- `internal/store`: SQLite state: tasks, runs, events, holds, questions
- `internal/storetest`: Cheap migrated test stores and fault injection
- `internal/sweep`: Front end to the resource reaper
- `internal/testutil`: Script fakes for tools on PATH
- `internal/timingfix`: Tells a loosened test timing from a fix
- `internal/triage`: Asks why a run's fix rounds failed
- `internal/tui`: Terminal client
- `internal/upgrade`: Integration tests of the upgrade script
- `internal/verify`: Fast verify tier for a run's worktree
- `internal/verifyinit`: Queues the setup task for a verify skill
- `internal/verifymaintain`: Queues verify-maintain tasks
- `internal/verifyview`: Read views of the verify tier
- `internal/version`: Build version
- `internal/watchdog`: Feeds the service manager's watchdog
- `internal/worktree`: Names and creates run worktrees and branches
- `pkg/faninmcp`: Worker contract: report types, client and MCP tools

## What a change must touch

| Change | Files | Copy from | Regenerate | Caught by |
|---|---|---|---|---|
| Event type | own file `internal/model/event_<topic>.go` that registers in `init`; `attrSchema` in `internal/model/attrs.go` when it has attributes; `scripts/render/stream-types.json` (by hand, from the snapshot's stream section); `docs/dev/spec/model.md` | `internal/model/event_note.go` | `go test ./internal/api -update` | `TestEventClassesSQ25`, `TestAC19SnapshotNamesTheStream`, `TestSnapshotGolden` |
| Migration | `internal/store/migrations/NNNN_slug.sql` with the number from `fanin_reserve`; a reader or writer in `internal/store`; `docs/dev/spec/store.md` | `internal/store/migrations/0114_question_cause.sql`, `internal/store/stop_cause_test.go` | | `TestMigrationsAreSequential` |
| API route | `docs/dev/openapi.yaml` first, then `make gen`; a route file in `internal/api`; `internal/api/api.go`; `internal/api/wire`; `internal/api/client`; wiring in `cmd/fanind`; `internal/api/renderfixture`; `docs/dev/spec/api.md`; `docs/user/api.md` | `internal/api/deploy_main_route.go`, `internal/api/deploy_main_test.go` | `make gen` | `make gen-check`, `make api-breaking`, `TestOpenAPIDocumentsEveryRoute`, `TestOpenAPISchemasMatchWire` |
| Snapshot field | `docs/dev/openapi.yaml` and `make gen`; `internal/api/wire/wire.go`; the section function in `internal/api/snapshot_sections.go`; `internal/api/testdata/snapshot.golden.json`; `docs/dev/spec/ui.md` | `internal/api/gate_view.go` | `go test ./internal/api -update` | `TestSnapshotGolden` |
| Web view | a `.js` and `.css` file in `internal/api/web`; `app.js`; `index.html`; `internal/api/renderfixture`; `scripts/render/<view>.test.js` and its name in the script `test:ui` of `scripts/render/package.json` (a file missing there never runs); `ROUTES` in `scripts/render/overflow.test.js`; `scripts/render/a11y.test.js`; `docs/dev/design-concept.md`; `docs/dev/spec/ui.md` | `internal/api/web/deploy.js`, `scripts/render/deploy.test.js` | | CI job `render` (`make ci-ui`) |
| Config key | `config/schema`; the struct and validation in `internal/config`; the reload class in `internal/config/diff.go`; `docs/dev/spec/config.md`; `docs/user/configuration.md` | `internal/config/remotehost.go`, `internal/config/remotehost_test.go` | `go test ./cmd/fanin -update` | `TestConfigEffective`, `make schema-check` |
| Scenario ID | [Adding a scenario](scenarios.md#adding-a-scenario); closed open marks with `go run ./cmd/scenariocheck -prune` | | | `make scenario-check`, `make check-ratchet` |
| CLI command | [CLI](cli.md) | | `go test ./cmd/fanin -update` | `TestCLISurfaceGolden` |
| MCP tool | [MCP conventions](mcp-conventions.md) | | owner tool: `go test ./internal/ownermcp -update`; worker tool (`pkg/faninmcp`): `go test ./pkg/faninmcp -update` and raise `faninmcp.Protocol` | `TestToolSchemasGolden` |

## Rules that turn a PR red

- Tests open stores through `internal/storetest`.
- Task and run states are constants of `internal/model`, in tests too.
- `goconst` also reads test files.
- A moved function over the `gocognit` limit counts as new.
- In `internal/sched` tests, `noBackground()` comes before the clock moves while a background read can be in flight.
- The push hook does not run the race tests, so run `make test-sched test-rest` for them.

Convention, checked by nothing: lines have at most 120 columns.
