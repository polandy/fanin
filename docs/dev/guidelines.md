# fanin coding guidelines

These rules are consolidated from the owner's repos: skipper-cd (Go, the template for everything Go), Stella,
glissando, framehive, honeycomb, JIT-Pack, and the bash orchestrator itself. "All" means every repo that has the
rule; a repo without the rule never contradicts it unless it is listed under Conflicts.

## 1. Shared rules (adopted as is)

### Spec first

- A behaviour change starts in a spec under `docs/dev/`. The acceptance list is [`scenarios.md`](scenarios.md), and every
  scenario ID gets a test.
- An ADR (`docs/dev/adr/NNNN-slug.md`) is written only for a real tradeoff.
- The spec or ADR ships in the same PR as its code. Never merge a spec-only PR ahead of the code.

### Tests

- **Test-first.** A bug fix or a new scenario starts with the failing test. That test is **its own `test:`
  commit**, before the fix.
- **Deterministic.** No `time.Sleep` and no wall-clock or polling waits in tests.
  - Time comes from an injected clock, and completion from a signal (a channel, a fake's callback).
  - A loop that a test advances concurrently arms a computed due time with `Clock.At(due)`, not
    `After(due.Sub(Now()))`: an `Advance` between the two reads moves the deadline, and the wake never fires.
  - A new write the scheduler makes on every pass or timer joins `internal/sched/idle_pass_test.go` (SCENARIOS
    SQ-27, SQ-28): an idle pass writes nothing, and a periodic write goes on its allow-list with its count.
  - An absence assertion needs a positive signal next to it ("X happened, and Y did not"). Prove the test can
    fail.
  - A wait on a signal from a real daemon (integration tests) ends before the go test timeout, on a context
    with its deadline from `t.Deadline()`, and fails with the daemon's log, its state and all goroutines
    (`await` in `cmd/fanind/analysis_integration_test.go`). A hang must name its cause in the CI log.
- **Failure paths are required** for safety-critical code: gate, merge, lock, hold, store, owner answers, and
  every external call. "Unreadable" must never turn into a verdict (SCENARIOS FP-6).

### Errors and strings

- **No magic strings or numbers.** Status words, verdicts, event types, config keys and limits are named
  constants or config, defined once in the package that owns them. No constants grab-bag package.
- **No silently dropped errors.** Never write `_ = f()` on an error that matters. Log it at minimum; better,
  return it wrapped.
- Error messages are actionable: they name the key, the bad value and what to set.

### Comments

- Doc comments on every exported symbol (enforced by revive).
- Comments are short and say what, plus one why, about the code as it is now, never its history. Point to a spec
  or ADR with `// see ADR-0007` or `// see SCENARIOS MG-4`.

### Git

- Never push to main, never plain `--force`, never rewrite another task's branch. Catch up by merging `origin/main` in; a rebase of your own branch, pushed with `git push --force-with-lease origin <branch>` (the refspec is required), only where it pays (e.g. restoring the test-first commit order before review).
- Never push to a `wip/<task>` branch you did not create in this run, unless it is the branch your task was given.
- Test first: the failing test is its own `test:` commit, before the first commit that changes production Go code under `cmd/`, `internal/` or `pkg/`. `scripts/check-test-first.sh` (`make check-test-first`, in `ci-checks`) walks `origin/main..HEAD`, ignores merge commits, and fails naming the first offending commit. A Go file counts as test code when its directory name or package clause ends in `test` or `testutil`, a `_test.go` file of another directory imports the package at that commit, and no other `.go` file imports it at that commit or at HEAD. Exempt: docs-only and ci-only branches, `chore(deps)` commits, release branches, and a pure move with the line `Test-First: none (pure move)` in column 0 of a commit message, which fanind proves (`docs/dev/spec/review.md`, OC-74); no other reason counts. The push guard proves commit by commit: it exempts only a commit whose own message has that line and whose own diff is proved, and no `chore(deps)` or `ci` commit (`docs/dev/spec/guard.md`, GD-16).
- Squash merge with a hand-written Conventional Commit subject and body; main stays linear.
- No attribution lines in commits or PR bodies.
- A branch is `<type>/<slug>` in its own worktree. Check `git branch --show-current` before every commit and push.
- The local CI mirror is green before every push.
- The review of a PR is done by a fresh agent, never by its author: fanind reviews each green head. The author may run `/pr-review local diff, no PR yet` before the first push; the skill runs forked.
- What makes a review not ready is the [blocking rule](spec/review.md#the-blocking-rule-scenarios-oc-73) (SCENARIOS OC-73); it wins over any stricter text here. A minor finding is fixed only in a fix round a blocker needs anyway, else dropped. Only a real defect outside the PR gets its own task: wrong behaviour for users, loss of data or a security hole (SCENARIOS OC-23, OC-28).

### Docs

- Docs live in `docs/user/` (install, operation, configuration) and `docs/dev/` (specs, ADRs, architecture,
  reviews, runbooks). The only other folder is `docs/brand/` with the logo files.
- `docs/user` never links into `docs/dev`.

### Persistence and config

- Every file write (rendered `state/*.md`, config dumps) is atomic: write a temp file, then rename.
- Unknown config keys are rejected, never ignored.

### Dependencies

- Pinned exactly. Run `go mod tidy` after every change. Each new dependency is justified in the PR body.

## 2. Go specifics (from skipper-cd, adjusted for fanin)

### Toolchain and layout

- **Toolchain.** Use the Go version from `go.mod`, matched by `flake.nix` (`go_1_26` today); `nix develop` is the
  only supported shell.
- **Module.** `github.com/polandy/fanin`. Binaries live in `cmd/fanind` (the daemon) and `cmd/fanin` (the CLI, the
  owner's MCP server, the TUI later).
- **Packages.** Code lives under `internal/` per [`concept.md`](concept.md):
  - config, store, model, sched, intake, runtime (herdr, headless, opencode adapters), forge (github, gitea), gate,
    hook, owner, prompt, render, metrics, api (HTTP + SSE).
  - The only `pkg/` is `pkg/faninmcp` (the worker MCP contract).
  - Package names are nouns; no `util` or `common`.
- **Vendoring.** Commit `vendor/` as skipper does (offline nix builds, `vendorHash = null`). `make vendor-check`
  fails on drift. Never edit vendor code or search in it.

### Import layering

`golangci-lint` enforces these import boundaries with depguard (`.golangci.yml`, test files exempt); a violation message names the allowed imports.

The layers, bottom to top; a package imports only from the layers below it (and the leaves):

| Layer | Packages |
|---|---|
| base | `model`, `clock`, `safego`, `atomicfile` (and the other leaves below) |
| store | `store` |
| adapters | `runtime/...`, `forge/...` |
| domain services | `gate`, `review`, `owner`, `report`, `intake`, `scope` |
| scheduler | `sched` |
| edges | `api`, `notify`, `cli`, `cmd/...` |

- Foundation packages `model`, `clock`, `safego`, `atomicfile`, `palette`, `forge` (the package itself, not `forge/github` or `forge/gitea`), `version`, `digest`, `prompt` and `pathglob` import no other fanin package.
- `store` imports only `model` and `clock` (plus the SQLite driver).
  A pure function the store needs at write time (derivation, rollup) lives in `internal/model`; the store's allow list
  does not grow (QL-21).
- `runtime` and its adapters (`runtime/...`) import only `clock`, `model`, `safego` and `atomicfile` (and each other): nothing else from fanin.
- A domain service imports no edge (`api`, `notify`, `cli`) and not `sched` (QL-35). It declares the port it needs
  and `cmd/fanind` wires the edge into it: `owner.Notifier` is the question port, `notify.Questions` adapts the push
  channel to it.
- `config` does not depend on the forge layer, not even through `scope` (QL-36): the path globs it validates
  (`pathglob.Validate`, `pathglob.Match`, `pathglob.WorkflowDirs`, `pathglob.CIGuardPaths`) live in the leaf
  `internal/pathglob`, which `scope` re-exports.
- `sched` is the top of the stack: only code under `cmd/` imports it.
- `pkg/faninmcp` imports nothing from `internal/`.

A change to `.golangci.yml` changes a quality guard: the PR description calls it out.

### Errors

- Wrap with `fmt.Errorf("…: %w", err)`; `%v` never carries an error.
- Sentinels (`gate.ErrUnreadable`, `store.ErrLockHeld`, `forge.ErrNetwork`) are defined in the owning package and
  matched with `errors.Is`.
- Typed errors (`*runtime.ExitError{StderrTail}`) are matched with `errors.As`. Never match on error strings.
- No `panic` outside `main` and init-time programmer errors.

### Context and goroutines

- `ctx context.Context` is the first parameter of anything that blocks or calls out, and is never stored in a
  struct.
- The root context comes from `signal.NotifyContext` in `main`. A failure caused by shutdown (`ctx.Err() != nil`)
  is never recorded as a task failure.
- Every goroutine starts through a `safego.Go` helper that recovers and logs panics. A long-lived loop of `cmd/fanind` starts through `loops.Go`, which turns a panic into a stop of fanind (FP-17 to FP-19).
- Shared state is guarded by the store (one writer, transactions), not by ad-hoc mutexes across packages.

### Logging

- `log/slog` only, JSON in production and text in dev, selected by config.
- Every line about a task carries `task_id`, `run_id` and `project`.
- Tokens and credentials are never logged. Forge clients redact them, and tests assert it.

### Time and seams

- `type Clock interface{ Now() time.Time; After(d) <-chan time.Time }` is injected everywhere; tests use a manual
  clock.
- Timers that must outlive a restart are `timers` rows in the store, not `time.After`.
- Every external process (herdr, gh, git, claude, opencode, ssh, nixos-rebuild) goes through a `runtime.Runner`
  interface. Tests use a recording fake that asserts the exact argv, as skipper's `recordingRunner` does.
- Real processes run only in `internal/runtime/exec` and in tests tagged `integration`.

### Store

- SQLite through `modernc.org/sqlite` (pure Go, no cgo, so nix builds stay simple), in WAL mode, with migrations
  embedded and numbered.
- Tests use a real `:memory:` or `t.TempDir()` database, never a mocked store.
- Every state transition is one transaction that also appends its `events` row.

### Config

- YAML via `gopkg.in/yaml.v3` with `KnownFields(true)`, validated against the JSON Schema in
  `config/schema/*.json` (embedded) at load.
- A bad config refuses to start and names the file, the path and the rule.
- Retired keys are listed in `internal/config/keys.go` with a hint.

### Tests

- Stdlib `testing` only, with `go-cmp` allowed for diffs. No testify and no mock generators; fakes are written by
  hand next to the code (`fake_test.go`, shared fakes in `internal/<pkg>/testutil`).
- Table-driven tests with `t.Run(name, …)`. Test names cite their scenario: `TestGate/GH-2_review_older_than_head`.
- `go test -race` in the mirror, plus a plain `-count=1 -shuffle=on` pass.
- Coverage: no global gate. Each gated package has its own floor in `quality/coverage.txt` (`<pkg> <percent>`
  lines): gate, sched, store, hook, permission, report, owner, review and watchdog. A floor is the value `make
  coverage` measured, truncated to one decimal. A package below its floor fails; one more than 1.0 point above it
  prints a hint to raise the floor (no failure). Floors only rise: a PR may raise a line, never lower one, and a new
  gated package starts at its measured value.

### Lint

- golangci-lint v2, pinned in the flake. It runs the default set (errcheck, govet, ineffassign, staticcheck,
  unused) plus errorlint, revive (exported doc comments), gocritic, misspell, nilerr, bodyclose, goconst and sloglint.
- sloglint: key-value arguments only (no `slog.String(...)` attrs), snake_case keys, a static message, and the
  `...Context` variant where a `ctx` is in scope. `issues.new-from-merge-base: origin/main` limits it to lines
  that differ from `origin/main`, so the 18 findings in existing code do not fail the build; fix them when you touch
  the line. CI checks out full history, so the merge base exists; locally run `git fetch origin` first.
  `scripts/test-checks.sh` proves a mixed-style call fails (fixtures in `scripts/testdata/sloglint/`).
- lll: a line has at most 120 columns, a tab counts as one; `_test.go` is exempt and only changed lines count (`new-from-merge-base`). Split a long line or a full file; fixtures in `scripts/testdata/lll/` (scenario QL-57).
- gocognit: `min-complexity: 20` on production code (`_test.go` is excluded: table tests would swamp the count). The
  existing offenders carry no `//nolint`; their count is `lint.gocognit` in `quality/baseline.json`, measured over the
  whole tree by `scripts/ratchet-measure.sh`. `scripts/check-ratchet.sh` fails when the count rises, and `make lint`
  flags a new or touched function over the limit. To lower the baseline, split an offender into smaller functions,
  run `scripts/ratchet-measure.sh`, and put the new `lint.gocognit` number into `quality/baseline.json` in the same
  PR; the ratchet also fails a lower count left in the baseline (scenarios QL-32 to QL-34).
- Seam rules (CLAUDE.md Code). Each rule names its seam in the finding; test files and the owning packages are exempt:
  - forbidigo `exec.Command`/`exec.CommandContext`: processes start through `runtime.Runner` (owner: `internal/runtime/exec`).
  - forbidigo `time.Now|Since|Until|After|NewTimer|NewTicker|Tick`: time comes from the injected `clock.Clock`
    (owner: `internal/clock`; `scripts/check-no-sleeps.sh` also covers Sleep and AfterFunc).
  - forbidigo `os.WriteFile|os.Create`: files are written atomically through `internal/atomicfile`
    (owners: `internal/atomicfile`, `internal/testutil`, `internal/storetest`).
  - `scripts/check-go-statements.sh` (`make check-go-statements`, in `ci-checks`): a `go` statement outside
    `internal/safego` fails; start goroutines with `safego.Go`. forbidigo cannot see `go` statements. Test files are exempt;
    `scripts/test-checks.sh` has the fixtures.
  - containedctx: no `context.Context` in a struct field. revive `context-as-argument`: `ctx` is the first parameter (test helpers exempt).
- errcheck runs with `check-blank: true`, so `_ = f()` on an error is a finding. Named exclusions only:
  `(*os.File).Close`, `os.Remove`, `(*database/sql.Rows).Close`, `(*database/sql.Tx).Rollback`, `(io.Closer).Close`,
  `http.ResponseWriter.Write`, and the `Write`/`WriteString` of `bytes.Buffer`, `strings.Builder` and `hash.Hash`.
  The existing blank assignments are limited by `new-from-merge-base`; fix them when you touch the line.
- gosec stays off as in skipper; `govulncheck` covers dependencies.
- Format with `gofmt` (no gofumpt).

### HTTP

- The API and SSE use `net/http` with the 1.22+ mux patterns; there are no web frameworks.
- The UI is static files in `embed.FS`, vanilla JS, with no build step (see [`concept.md`](concept.md), owner UI).
- Command endpoints require the owner token. Tests cover a webhook that is refused on them.

### Go style

- Use `any`, not `interface{}`.
- Keep files small and cut by feature. 400 lines is a hard limit for a non-test `.go` file (`scripts/check-file-size.sh`); the exception list is empty and `check-ratchet` keeps it from growing. Split by moving one concept into its own file in the same package; never join lines to fit.

## 3. Conflicts and recommendations

| # | Conflict | Recommendation for fanin |
|---|---|---|
| 1 | Worktree location: `.claude/worktrees/` (skipper-cd, JIT-Pack) vs `../<repo>-<slug>` (Stella, glissando, framehive, honeycomb) | `../fanin-<slug>`: the majority choice, and it keeps `.claude/` free of checkouts that test globs would pick up |
| 2 | Attribution: banned (glissando, framehive, honeycomb) vs silent | Banned. It matches the current owner instruction |
| 3 | Failing test as its own commit (honeycomb) vs "each commit passes tests" (glissando, JIT-Pack) | The failing test is its own `test:` commit (owner's step-0 list). Only the PR head and the squash must be green; the mirror runs on the head |
| 4 | Commit types: the strict 7 (skipper) vs also `build`/`perf`/`revert` (Stella) vs `build` only from Dependabot | All Conventional Commit types (feat, fix, docs, chore, refactor, test, ci, build, perf, style, revert); hygiene never rewrites a valid title |
| 5 | Who merges: agents never (honeycomb) vs per-PR grant (skipper, framehive, glissando) | Per-PR grant from the owner for the fanin repo itself. Note that this differs from fanin's runtime rules: GitHub projects auto-merge on green |
| 6 | Open-PR limit: 1 (JIT-Pack), 1 per session (glissando), 2 (Stella) | One open feature PR per worker; the orchestrator's slot count bounds the total |
| 7 | Spec-only PRs and "ADR before" (framehive, honeycomb) vs same PR / ADR only for a tradeoff (skipper, JIT-Pack) | Specs and ADRs ship with their code. Exception: step-0 style design docs in `docs/dev/` may land alone because they are inputs, not decisions on code |
| 8 | File size: 300 / 350 / 400 / 800 with a ratchet / none | Hard limit of 400 lines per non-test `.go` file, checked by `scripts/check-file-size.sh` with an empty exception list that `check-ratchet` keeps from growing |
| 9 | Coverage: 95/90 (honeycomb), 75/90 (JIT-Pack), ≥90 + mutation (framehive), none (skipper, glissando) | No global gate; per-package floors in `quality/coverage.txt` (measured values), enforced in the mirror. Mutation testing is not adopted for now |
| 10 | Docs: `docs/user` + `docs/dev` (5 repos) vs flat `docs/` + `dev-docs/` (JIT-Pack); ADR naming `NNNN-slug` vs `ADR-NNN_Title` vs a decision log | `docs/user` + `docs/dev`, ADRs at `docs/dev/adr/NNNN-slug.md` (owner global rule) |
| 11 | Trailers judged per commit (framehive) vs per PR (honeycomb) | No spec trailers. The PR body names the scenario IDs it covers; a check fails on an unknown ID |
| 12 | Mocks: none (glissando, JIT-Pack) vs framework mocks allowed (honeycomb PHP) | Hand-written fakes only |
| 13 | Prettier: banned (honeycomb) vs used | Not relevant (vanilla JS UI); run `prettier --check` on `web/` only if the UI grows past one file per view |
| 14 | Doc comments required vs no rule (glissando) | Required on exported symbols (revive) |
| 15 | `go test ./...` (skipper's CLAUDE.md) vs never (JIT-Pack, skipper's own Makefile) | `go test ./cmd/... ./internal/... ./pkg/...`, so `vendor/` and `web/` stay out; the Makefile owns the list |
| 16 | Stale docs inside a repo (skipper's local-ci.md names go_1_25; framehive's changelog rule) | The Go version lives in `go.mod` and `flake.nix` only; docs never repeat it. No CHANGELOG by hand: release notes come from the squash subjects |

## 4. Draft `CLAUDE.md` for the fanin repo

`AGENTS.md` is a symlink to this file.

```markdown
# fanin

The Go daemon that replaces the bash orchestrator. It runs on a control host; each worker host runs a result
watcher. Spec: `docs/dev/concept.md`; acceptance list: `docs/dev/scenarios/` (one file per area, index in
`docs/dev/scenarios.md`; every ID has a test).

## Workflow

- Never commit to main. One branch `<type>/<slug>` per change, in a worktree at `../fanin-<slug>`; check
  `git branch --show-current` before each commit and push.
- Test-first: the failing test is its own `test:` commit, then the fix. Test names cite the scenario ID.
- Never push to main, never plain `--force`, never rewrite another task's branch. Catch up by merging `origin/main` in; a rebase of your own branch, pushed with `git push --force-with-lease origin <branch>` (the refspec is required), only where it pays (e.g. restoring the test-first commit order before review).
- Never push to a `wip/<task>` branch you did not create in this run, unless it is the branch your task was given.
- `make ci` (inside `nix develop`) is green before every push. A PR that touches `internal/api/web` also needs `make ci-ui` (browser tests, Docker) green. The review is fanind's (a fresh forked agent); `/pr-review local diff, no PR yet` is optional before the first push.
- Merge only on the owner's explicit go for that PR. Exception: fanind merges PRs of learn and curate tasks (label
  `learn`) on a green gate; one that loosens a guard or touches CI or secrets waits for the go (ADR-0014).
  Squash, hand-written Conventional Commit subject
  (feat|fix|docs|chore|refactor|test|ci|build|perf|style|revert), no attribution lines.
- Specs and ADRs ship with their code. ADRs only for a real tradeoff: `docs/dev/adr/NNNN-slug.md`
  (check the next free number on origin/main).
- Docs: `docs/user/` (install, operation, configuration) and `docs/dev/` only.
- Append-only lists (`docs/dev/scenarios.md`, `scripts/scenario-open.txt`, `scripts/scenario-exceptions.txt`) use `merge=union` in `.gitattributes`, so parallel PRs that each add a line don't conflict; `make union-lists-check` fails on a duplicated entry. Add a file there only if nothing but appending matters.

## Code

- Layout: `cmd/fanind`, `cmd/fanin`, `internal/<pkg>`, `pkg/faninmcp`. `vendor/` is committed: never edit or search
  it; after a dependency change run `go mod tidy && go mod vendor`.
- Errors: wrap with `%w`; sentinels in the owning package, matched with `errors.Is`/`errors.As`, never by string.
  No `_ = f()` on an error that matters. Messages name the key, the value and the fix.
- An unreadable gate, forge, herdr or store answer is an error, never a verdict. Fail closed.
- `ctx` first, never in a struct; goroutines only through `safego.Go`.
- No magic strings or numbers: statuses, verdicts, event types and limits are constants in the owning package or
  config. Use `slog` with `task_id`/`run_id`/`project`; never log tokens.
- Doc comments on every exported symbol; comments short, about the code as it is now.
- External processes only through `runtime.Runner`; time only through the injected `Clock`; file writes are atomic.
- Config: YAML, `KnownFields(true)`, validated against the embedded JSON Schema; unknown keys are an error.

## Tests

- stdlib `testing` plus `go-cmp`; hand-written fakes; table tests with `t.Run`.
- No `time.Sleep` and no wall-clock waits: manual clock and signalled completion (`make check-no-sleeps`).
  An absence assertion needs a positive signal next to it.
- Real SQLite (`:memory:` or `t.TempDir()`), never a mocked store. Real processes only under `-tags integration`.
- Fixture paths use `t.TempDir()` or a neutral root such as `/srv/...`, never a path under `/home`: the private-data
  check scans every branch's history.
- Failure paths are required for gate, sched, store, hook, owner and every adapter.

## Hard limits for workers in this repo

- No `herdr`, `ssh`, `sudo`, `nixos-rebuild`, deploys, or anything under `secrets/` or `~/.ssh`.
  Integration tests use fakes on PATH.
- The bash orchestrator that fanin replaces is frozen: bug fixes there only, never fanin work.
```

## 5. CI mirror for the fanin repo

`make ci` runs inside `nix develop`. GitHub CI runs the same checks as separate jobs, each with its own signal:
`lint` (`make ci-lint`), `checks` (`make ci-checks`), `test` (`make ci-test`, run as the four parts `test-sched`, `test-rest`, `test-shuffle-sched` and `test-shuffle-rest`, each its own job under 20 minutes; `test` itself only gates on all four, so the required check name stays), `coverage` (`make ci-coverage`),
`integration` and `flake` (`nix flake check`), next to `render`. `make ci` is `fast` (fmt-check, vet, lint) followed by
the other groups, so lint, the most common red check, fails first; run `make fast` for that stage alone, before a push.

`make ci` runs on Linux and macOS; GitHub CI covers Linux only. A script or test that needs a tool macOS lacks or has in
another form takes it from the dev shell in `flake.nix`, never from the system: `setsid` comes from `util-linux` there, and
`script-test` names it when it is missing. After a change to process or signal handling in `scripts/`, run
`make script-test` on macOS too.

### Quick and costly jobs, the full set

The jobs fall into two groups (ADR-0039, stage 1). The quick ones, `lint` and `checks`, run in every run. The costly
ones are `test` (with its four parts), `coverage`, `integration`, `flake` and `render`: together they take most of the
runner minutes of a run, each part of `test` about ten minutes. The `plan` job (`scripts/ci-full.sh plan`) decides
whether a run starts the costly jobs. Only a `pull_request` run can leave them out ("runs light"), and only by the
repository variable `FULL_AT_TURN`:

| `FULL_AT_TURN` | `pull_request` run |
|---|---|
| unset, empty or any other value (a fork sees no variables) | every run is full |
| `release` | the release PR runs light, every other PR runs full |
| `true` | every PR runs light, the release PR too; the costly jobs run on `fanin/full` and `fanin/train` |

A PR counts as the release PR only when its head branch is exactly `release-please--branches--main` and its author is
`release-please[bot]`; another branch (one with the release prefix too) or another author runs full. A push to
`fanin/train`, `fanin/full` or `main`, a `merge_group` run and any other event always run the costly jobs. A plan job
that fails or answers nothing starts them too, because each costly job runs unless the answer is exactly `false`.
Pushes to `fanin/full` and `fanin/train` have one run per ref: a newer push cancels the older run, as a newer push of a
pull request does.

The summary job `full set` runs under `always()`, needs every quick and every costly job and calls
`scripts/ci-full.sh verdict` with `toJSON(needs)`. It is green only when each of them succeeded in this run, or when
the `reuse` job proved the tree (below). A skipped, failed, cancelled or missing job, or needs it cannot read, make it
red. GitHub reports a skipped job as success, so `full set` never relies on a skip: a light pull request run shows a
red `full set`, and only a run with the costly jobs turns it green. The quick jobs run on `fanin/full` and
`fanin/train` too: a quick job skipped there would become the newest check of its name on the commit and hide a red or
unfinished one of the pull request run, so `full set` proves them on that very commit. An automatic merge (the
Dependabot workflow's `gh pr merge --auto`) waits for the required checks, so it cannot pass a red `full set` either.
A new job joins `quick_jobs` or `costly_jobs` in the script and the `needs` of `full set`; `internal/scenariocheck`
fails while a job is in neither group.

Switching on takes three steps in this order, each after the one before has landed:

1. merge this workflow (with the variable unset every run is full, so the merge changes nothing);
2. make `full set` a required check in the branch protection of `main`;
3. set `FULL_AT_TURN`, first to `release`, then to `true` once fanind pushes each PR to `fanin/full` or `fanin/train`
   at its merge turn. At `release` the release PR shows a red `full set` until its head is pushed to `fanin/full`;
   until fanind does that push, it is pushed by hand, and without it the release PR does not merge.

Setting the variable before `full set` is required would let a light PR merge on skipped costly checks, which GitHub
counts as success.

### Reuse on main

A push to `main`, and only a push to `main` (the job's `if`), first runs the `reuse` job (`scripts/ci-reuse.sh <owner/repo> <commit>`), because a squash merge
usually yields a tree that already passed. The other jobs are skipped, and the run is green, only when one source
commit has the pushed commit's tree hash and, on it, the newest GitHub Actions check run of each of `lint`, `checks`,
`test`, `coverage`, `integration`, `flake`, `render` and `full set` is completed with success. A source is:

- the head of the one merged pull request into `main` whose merge commit is the pushed commit;
- the commit at `fanin/train` (read through the git refs API), the commit the merge turn tested.

A source that cannot be read, has another tree or a red, pending, skipped or missing check proves nothing, and without
a proving source the run is a full run; the script's one line names the reason for each source. The script never
waits or retries. The other jobs run under `!cancelled()` (`test` and `full set` under `always()`), so a `reuse` job
that is skipped or fails also means a full run. A reused run does not run the identical tree a second time: what
changes outside the tree (the tools the Nix cache serves, time, the network) is next exercised by the next pull request
run. A new CI job needs the same `needs` and `if`, and a new required check joins the list in the script.

CodeQL is not a general PR check: `.github/workflows/codeql.yml` runs on push to `main`, weekly (Monday 04:17 UTC) and on
manual dispatch. It runs on `pull_request` only when the PR changes that workflow file (`paths` filter), so a change to
it is tested before merge and the PR queue stays free otherwise. It needs GitHub's default code-scanning setup switched
off (Settings > Code security): while it is on, the workflow's uploads are rejected and its runs go red. No check in
the repo lists `CodeQL` as required (`gate.required_checks` names the CI jobs only).

```make
GO_PKGS := ./cmd/... ./internal/... ./pkg/...

ci: fast ci-checks ci-test ci-coverage   # the groups hold: check-source-rules (first in ci-checks) check-no-sleeps check-file-size vendor-check test test-shuffle test-crash coverage check-ratchet vuln schema-check scenario-check

check-source-rules: ; scripts/check-source-rules.sh   # the rules of scripts/source-rules.txt
fmt-check:       ; test -z "$$(gofmt -l cmd internal pkg)"
vet:             ; go vet $(GO_PKGS)
check-no-sleeps: ; ! grep -rnE 'time\.Sleep|time\.After\(' --include='*_test.go' cmd internal pkg
check-file-size: ; scripts/check-file-size.sh 400 scripts/file-size-exceptions.txt
vendor-check:    ; go mod tidy && go mod vendor && git diff --exit-code -- go.mod go.sum vendor
test:            ; go test -race -coverprofile=cover.out $(GO_PKGS)
test-shuffle:    ; scripts/check-test-time.sh 120 75 go test -race -count=1 -shuffle=on -timeout=120s $(SHUFFLE_PKGS)   # then SHARDED_PKGS in shards
test-crash:      ; go test -count=1 -timeout=120s -run '^TestCrashOrder$$' ./internal/sched -sched.part=$$k/4   # k = 0..3, through scripts/run-parallel.sh
check-test-shards: ; for p in $(SHARDED_PKGS); do scripts/test-shards.sh check $$p $(SHUFFLE_SHARDS); done
coverage:        ; scripts/check-coverage.sh cover.out quality/coverage.txt
lint:            ; golangci-lint config verify && golangci-lint run
vuln:            ; govulncheck $(GO_PKGS)
schema-check:    ; go run ./internal/config/cmd/schemacheck config/examples   # every example config validates
scenario-check:  ; go run ./cmd/scenariocheck -strict   # every ID has a test, an exception or an open mark; no unknown IDs
api-breaking:    ; scripts/check-api-breaking.sh "" docs/dev/openapi.yaml   # oasdiff, pinned in the flake
```

Notes on the targets:

- **Order.** The cheap static checks run first, so a failure shows within seconds.
- **Source rules.** `check-source-rules` runs the tests listed in `scripts/source-rules.txt`, a selection of those
  that judge the tree itself (migration numbers, layering, some golden files). They also stay in the test jobs. A
  break of a listed rule is red in `ci-checks` and in a worker's push hook; an unlisted one only in the test jobs. A new rule test joins with one line in `scripts/source-rules.txt`: `<package> <TestName>`, plus
  `integration` for a test behind that tag. A listed test that is missing or skipped is red (QL-45).
- **Race-run speed.** `test` and `test-shuffle` turn `checkptr` off for `modernc.org/...` and the race
  instrumentation off for `modernc.org/sqlite/lib` and `modernc.org/memory` only (`RACE_GCFLAGS`); our own code
  keeps both, and a race in it still fails the run. Every `malloc` of the vendored SQLite goes through one
  process-wide mutex in `modernc.org/libc`, so a package's SQLite work runs one call at a time however many tests
  run in parallel; instrumenting the transpiled C made each call under that lock several times slower (`sched`
  took up to 80s on a CI runner, ~40s with that and the indexes below). A query whose `ORDER BY` has no index
  sorts its rows in a temp B-tree, one `malloc` per row under that lock, so the scheduler's per-step reads walk an
  index instead (SQ-21). `modernc.org/libc` stays instrumented: it synchronises goroutines itself, and without its
  happens-before edges the detector reported false races in `encoding/json`'s type cache. `store` tests seed each
  fresh database from one migrated template file instead of migrating per test; every
  other package opens its test stores from such a template through `storetest` (`Open`, `OpenFile`, `Path`,
  `CopyTo`), without fsync. `storetest` copies the template in the kernel, because the race detector checks a Go
  buffer of its size (850 kB) on each read and write: 3 ms per store instead of 0.5 ms. The test files that still
  call `store.Open` are a baseline that only shrinks (SQ-44).
  Migrating per subtest took `intake` past its 2m timeout under `-race -shuffle=on` on a loaded runner, with no
  goroutine blocked: a package timeout with only a migration running is slowness, not a hang. Budget:
  every package at most half its run's timeout on a CI runner; the liveness property runs six fixed seeds. The
  store fault sweeps of `sched` (WD-8) fail every store call of a step, one fresh rig each, only without `-race`
  (the `coverage` run); under `-race` a sweep visits two fault points per case, and the result, step and timer
  sweeps every fourth case (`faultStride`, `racedOut`). The sweeps of a report or a timer count
  store calls from a parked loop that has read every stored event, so the harness adds no write of its own to the
  swept step.
- **Coverage-run speed.** Sharding (below) splits `sched` by top-level test, but `TestCrashOrder` alone was two
  thirds of its CPU, all in one shard: it replayed every write index of 4 seeds, and `FuzzSchedOrder` repeated the
  32 seeds `TestRandomOrder` runs. Under cover
  the crash replay takes part 0 of 4 of the write indexes and the fuzz corpus the first 4 seeds; both cover the
  same statements as the full size. `make test-crash` (in `ci-test`) replays every index without `-race` or cover,
  one part per `go test` under `SHUFFLE_TIMEOUT`. The heavy top-level tests of `sched` (the crash, random-order and
  fault-sweep drivers) call `parallel(t)`, so they overlap instead of running one after another. The harness
  reopens the store file on each restart on purpose: a restart is what the crash tests model. A replay gives its
  write hook to the first open, so it opens the store once before its start. The tests of `sched` run with a GC
  percent of 400: the crash replay spent 7% of its CPU in the collector, for 200 MB less memory.
- **Sharded shuffle run.** A CI runner varies 1.5 to 2x in speed for the same code, and a host shared with
  other workers (load average 30 on 16 cores) up to 5x; `sched` and `owner` ran within 10% of the 120s timeout on a
  slow one, and four shards timed out on the shared host (task fanin-901).
  `store` reached the 120s on a CI runner and `api` 95s of it (task fanin-1234). `test-shuffle` runs every package but `SHARDED_PKGS` (`sched`, `owner`, `cmd/fanin`, `store`,
  `api`) in one `go test`, then each of those in `SHUFFLE_SHARDS` (8) separate `go test -run` invocations, each
  with its own 120s `SHUFFLE_TIMEOUT` and time warning. `scripts/test-shards.sh regex` takes every n-th top-level
  test of the sorted `go test -list` output, so a new test lands in a shard without an edit. `check-test-shards`
  (in `ci-checks`) fails unless the shards run every top-level test exactly once. The timeout stays 120s
  per `go test` invocation, so each shard has its own 120s and a sharded package may take up to 8x120s in total.
  That is a deliberate loosening of the per-package budget: 120s still catches one hung or slow shard, and
  shuffle never mixes tests across shards. The owner accepted this on 2026-12-09 (PR 501).
- **Sharded coverage run.** The unsharded `sched` coverage run took 253 to 265s of its 300s `COVERAGE_TIMEOUT` and
  timed out once a merge added tests (task fanin-901). `coverage` and `coverage-stable` run `COVERAGE_SHARDED`
  (`internal/sched`) through `scripts/cover-sharded.sh` in `COVERAGE_SHARDS` (4) `go test -run` shards, each under its
  own `COVERAGE_TIMEOUT`, and `scripts/merge-coverage.sh` merges the profiles (a block is covered when any shard
  covered it), so the floor and the stable-coverage check still see the whole package.
- **Shards side by side.** The tests of `owner` and `cmd/fanin` are serial, so one `go test` uses about one core and a
  four-core CI runner idled while the shards ran in a row; the tests of `sched` overlap within a shard, so it gains
  less. The shards of `test-shuffle-*`, the parts of `test-crash` and the shards of `cover-sharded.sh` run through
  `scripts/run-parallel.sh <jobs>`, `SHARD_JOBS` at once: three when `CI` is set (the fourth core stays free for the
  Go tool chain and the race runtime), one everywhere else, because a local host is shared with other workers and
  shards timed out there under load. `SHARD_JOBS=3 make ...` turns it on by hand. `test-crash` keeps one part at a
  time (`CRASH_JOBS`): a part fills all four cores by itself, and with three at once each took 113 to 115s, past the
  time warning, with no gain in total. Packages still run one after the other; flags, regex and timeout per shard are
  unchanged. One `go test -run '^$'` compiles the package before the fan-out, and a compile error ends the target
  there.
  - `test-shuffle-sched` sets its own `SHARD_JOBS` to 1 (a command line `SHARD_JOBS` still wins): a `sched` shard
    costs about 140 CPU seconds under `-race` and its tests overlap, so three side by side on four cores took each
    close to the 120s, and a CI run was red with every running test at most 1s old (task fanin-1841).
  - Output: each shard's output is buffered and printed whole, in shard order, under its `shard i/N of pkg` line. A
    red shard does not stop the others; the target fails at the end and names the failed shards.
  - Interrupt: INT, TERM or HUP ends every running shard with its children (TERM, then KILL after 2s). The helper
    finds them by parent pid and keeps them in the caller's process group, because fanind ends a verify run with a
    KILL to that group, which shards in groups of their own would survive. The recipes `exec` the helper, and each
    `cover-sharded.sh` run is a recipe line of its own, so a signal to `make` reaches it.
  - When a shard passes the time warning only because it shares the runner, give its target its own lower number of
    shards at once; never raise the timeout.
- **Test-time warning.** `test-shuffle`, `coverage` and `integration` run through `scripts/check-test-time.sh`,
  which prints a GitHub `::warning` (and a job-summary line) for each package past 75% of the run's timeout
  (`SHUFFLE_TIMEOUT` 120s, `COVERAGE_TIMEOUT` 300s, `INTEGRATION_TIMEOUT` 120s). It never fails the job: a
  timing threshold would be a flaky check. A package that warns gets its tests made cheaper before it turns red.
- **`check-no-sleeps`.** It allows `time.After` only inside the clock package (an exclusion in the script).
- **`scenario-check`.** `cmd/scenariocheck` is blocking. It reads the `**XX-n**` IDs of `scenarios/*.md` and looks for
  them in `*_test.go` files: test names (`TestX/GH-2_...`, `t.Run("GH-2_...")`) and `see SCENARIOS GH-2` comments.
  An ID with none of these fails, and so does a test that cites an ID the list does not define.
- **Open scenarios.** A scenario that cannot have a test yet goes into `scripts/scenario-open.txt` as
  `ID<TAB>reason` (comment lines start with `#`). The check accepts it and lists it as open. An open line with no
  reason, for an undefined ID, for an ID that has a test, or for an ID that is also an exception fails, so the
  line is removed in the PR that adds the test. `scripts/scenario-exceptions.txt` has the same format for retired
  or out-of-repo behaviour that never gets a test here.
  `scripts/scenario-open.txt` and `quality/baseline.json` are shared paths (`scope_shared_paths`,
  [gate](spec/gate.md#shared-paths-scenarios-sc-34-to-sc-36)): a task tightens them without owning them. After a
  merge of `origin/main` that conflicts in them or leaves a stale count, recompute them with
  `go run ./cmd/scenariocheck -prune`, then compare the other numbers with `scripts/ratchet-measure.sh`.
- **Integration.** `make integration` runs the `-tags integration` tests, only in the packages that have a
  `//go:build integration` test file (the others run under `-race` in `test` and, when gated, in `coverage`);
  GitHub CI runs it as its own step. One tagged file brings in its package's whole suite, so a package with a slow
  suite keeps its tagged tests in a package of their own (`internal/sched/realgit`). Packages run one after the
  other (`-p 1`): the per-package timeout is a wall clock, and a package starves under the CPU of parallel ones. An
  integration test runs only the script cases it asserts on, never the whole `scripts/test-checks.sh`, which is `ci-checks`' own step: `internal/api` runs
  `scripts/test-api-breaking.sh` alone (AC-3).
  `internal/testutil/fakebin` builds a per-test PATH of script fakes (`herdr`, `gh`, `claude`, `git`): each logs
  its argv and working directory and answers only scripted argv (`On`); any other argv exits 97 and fails the
  test. A fake marks its record done once it is whole, so `Calls` skips a call that is still logging or was
  killed by a cancelled context. The real `internal/runtime/exec` runner drives them, as the bash tests do today.
