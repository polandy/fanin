# fanin

The Go daemon that replaces the bash orchestrator. It runs on a control host; each worker host runs a result
watcher. Spec: `docs/dev/concept.md`; acceptance list: `docs/dev/scenarios/` (one file per area, index in
`docs/dev/scenarios.md`; every ID has a test).
Where code goes and what a change must touch: `docs/dev/README.md`.

## Workflow

- Never commit to main. One branch `<type>/<slug>` per change, in a worktree at `../fanin-<slug>`; check
  `git branch --show-current` before each commit and push.
- Test-first: the failing test is its own `test:` commit, then the fix. Test names cite the scenario ID.
- Never push to main, never plain `--force`, never rewrite another task's branch. Catch up by merging `origin/main` in; a rebase of your own branch, pushed with `git push --force-with-lease origin <branch>` (the refspec is required), only where it pays (e.g. restoring the test-first commit order before review).
- Never push to a `wip/<task>` branch you did not create in this run, unless it is the branch your task was given.
- `make ci` is green before every push (a worker's push hook runs the verify steps `ci-lint`,
  `ci-checks` and `ci-coverage` and denies a red push). `make check-source-rules` is the fast run of the source rules;
  integration tests run only in CI, apart from the one in `scripts/source-rules.txt`.
  The review is fanind's, on each green PR head, by a fresh agent. Before the first push the author may run
  `/pr-review local diff, no PR yet`; the skill forks into its own context, so it is never an inline review.
- This repository's own PRs merge only on the owner's explicit go; the product merges green PRs by itself
  (ADR-0014). Exception: fanind merges PRs of learn and curate tasks (label `learn`) on a green gate; one that loosens
  a guard or touches CI or secrets waits for the go. Merge: squash, hand-written Conventional Commit subject
  (feat|fix|docs|chore|refactor|test|ci), no attribution lines.
- Any change to `.golangci.yml` counts as changing a quality guard and is called out in the PR description.
- Specs and ADRs ship with their code. ADRs only for a real tradeoff: `docs/dev/adr/NNNN-slug.md`
  (check the next free number on origin/main).
- Docs: `docs/user/` (install, operation, configuration) and `docs/dev/` only.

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
- A change to what the host's `fanin` sends, accepts or is called with raises `faninmcp.Protocol`; one that breaks an older host, or a guard check that needs new host code, also raises `faninmcp.MinProtocol` and is named in the PR description.

## Tests

- stdlib `testing` plus `go-cmp`; hand-written fakes; table tests with `t.Run`.
- No `time.Sleep` and no wall-clock waits: manual clock and signalled completion (`make check-no-sleeps`).
  An absence assertion needs a positive signal next to it.
- Real SQLite (`:memory:` or `t.TempDir()`), never a mocked store. Real processes only under `-tags integration`.
- Fixture paths use `t.TempDir()` or a neutral root such as `/srv/...`, never a path under `/home`: the private-data
  check scans every branch's history.
- Failure paths are required for gate, sched, store, hook, owner and every adapter.
- One test of internal/sched: `make test-sched RUN=<regex>` (no `-race`); which file does what:
  `docs/dev/spec/sched-files.md`.

## Hard limits for workers in this repo

- No `herdr`, `ssh`, `sudo`, `nixos-rebuild`, deploys, or anything under `secrets/` or `~/.ssh`.
  Integration tests use fakes on PATH.
- The bash orchestrator that fanin replaces is frozen: bug fixes there only, never fanin work.
