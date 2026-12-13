project=fanin
<!-- slot:description -->Quality review of a fanin pull request (docs and spec sync, CLAUDE.md rules, implementation, tests against scenario IDs, local CI, branch freshness). Posts the verdict as a PR comment. Use when asked to review a PR by number or branch, or "local diff, no PR yet" to review git diff origin/main...HEAD without posting.<!-- /slot -->
<!-- slot:freshness -->
- `git fetch origin && git rev-list --count HEAD..origin/main`. If behind, `git merge origin/main` and push normally (a rebase with `--force-with-lease` is the author's choice, never the reviewer's; never a plain `--force`). A rewritten head (the reviewed one no longer an ancestor) needs a fresh review. After a merge, re-run sections 1-5 (including 3a).
<!-- /slot -->
<!-- slot:ci -->
- `gh pr checks <PR>`; read failures with `gh run view --log-failed`, fix them on the branch, run `make ci`, commit with a Conventional Commit (feat|fix|docs|chore|refactor|test|ci), push.
<!-- /slot -->
<!-- slot:tests -->
- Every new behaviour has a table test with `t.Run`; a bug fix has a test that fails without it; `test:` commit comes before the fix.
- Test names cite the scenario ID (`TestGate/GH-2_...`) and every scenario the PR covers exists in `docs/dev/scenarios/` (`make scenario-check`).
- Failure paths are covered for gate, sched, store, hook, owner and every adapter.
- No `time.Sleep` or wall-clock waits; an absence assertion has a positive signal next to it.
- Real SQLite, never a mocked store; real processes only under `-tags integration`.
- Run `make ci` (it mirrors CI). A red step is a fix, never "flaky" and never re-run to get green: find the root cause.
<!-- /slot -->
<!-- slot:impl -->
Flag new violations of the rules in `CLAUDE.md` section Code:

- errors not wrapped with `%w`, string-matched errors, `_ = f()` on an error that matters, messages that do not name key, value and fix;
- an unreadable gate, forge, herdr or store answer turned into a verdict instead of an error (fail closed);
- `ctx` not first or stored in a struct, goroutines outside `safego.Go`;
- magic strings or numbers (statuses, verdicts, event types, limits) that are not constants;
- external processes outside `runtime.Runner`, time outside the injected `Clock`, non-atomic file writes;
- config without `KnownFields(true)` or JSON Schema validation;
- an exported symbol without a doc comment, comments that are long or narrate the change;
- `slog` without `task_id`/`run_id`/`project`, or logging a token;
- dead code left for later;
- `go.mod` changed without `go mod tidy && go mod vendor`.

The repo is public: flag any private data (hostnames, IPs, absolute home paths, names, emails, secrets).
<!-- /slot -->
<!-- slot:adrs -->
- Does the PR make a real tradeoff that needs a new ADR (`docs/dev/adr/NNNN-slug.md`, next free number on origin/main)?
- Does it contradict an existing ADR? Then the ADR needs a status update or the PR must change.
<!-- /slot -->
<!-- slot:docs -->
- Doc comments on exported symbols match the behaviour.
- A behaviour change starts in a spec under `docs/dev/` (`concept.md`, `scenarios.md`); the spec ships with the code.
- User-facing config, flags and operation changes appear in `docs/user/`. Docs must not describe behaviour the PR removed.
- Docs live only in `docs/user/` and `docs/dev/`.
- A finished roadmap item is removed from its todo file in the same PR.
<!-- /slot -->
<!-- slot:context -->
- `gh pr view <PR> --json title,body,baseRefName,headRefName,mergeStateStatus,statusCheckRollup` and `gh pr diff <PR>`.
- Work in the PR's worktree (`../fanin-<slug>`) so you can build and test.
- Read the PR description, linked ADRs and specs first: the review checks the code against its stated intent.
- `CLAUDE.md` and `docs/dev/guidelines.md` are the standard. If they disagree with this skill, the files win. Never read or search `vendor/`.
<!-- /slot -->
<!-- slot:ui -->
Trigger: the diff touches `internal/api/web/` (`*.js`, `*.css`, `index.html`, `manifest.webmanifest`, icons), `internal/api/testdata/render/`, `scripts/render/` or on-screen copy. Else the verdict says "UI: not touched" and this section ends.

Binding sources (no standalone design-system doc exists; the concept is spread over these):

- `docs/dev/spec/ui.md`: views, "Type scale and target sizes" (tokens, targets), "Wording, times, theme and install", "Focus, dialogs and names", "Live view", "Render check".
- `docs/dev/mockups/<view>/concept.md` and the approved mockups `docs/dev/mockups/*.html`; `docs/dev/adr/0008-*` and `0009-*`; `docs/dev/scenarios/UI.md`.

Read only the sections that match the change (`grep -n '^#'`, then that range). Check:

- Tokens: colours, spacing, radii, type and target sizes come from the custom properties in `style.css` (`--fs-*`, `--sp-*`, `--r-*`, `--target*`, colour tokens, both dark sets), not one-off hex/px values.
- Reuse: existing components and patterns (chips, pills, drawer, confirmation, `timeEl`) instead of look-alikes.
- Interaction: 44 px targets (52 px main action), no layout shift after an action, focus and keys as specified, loading/empty/error states with cause and next step.
- Wording and tone: the spec's wording rules, no daemon jargon.
- Responsive: phone (390 px, no overflow at 320 px) and desktop, judged from the PR's render screenshots (`scripts/ci-ui.sh`), not from the code alone.

A deviation that no ADR or approved mockup covers is a blocker. A deliberate new pattern must update `docs/dev/spec/ui.md` (and the mockup concept) in the same PR. The verdict names the sections checked. If a needed concept section does not exist, say so, check consistency against the existing UI and the sources above, and do not block on it.

Deterministic checks that exist: the browser tests and render shots (`make ui-unit`, `scripts/ci-ui.sh`). No lint flags raw colour or px values: check those by reading the diff.
<!-- /slot -->
