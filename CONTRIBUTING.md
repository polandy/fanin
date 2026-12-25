# Contributing to fanin

fanin is at the concept stage. Issues and discussion about the design in
[`docs/dev/concept.md`](docs/dev/concept.md) are welcome; code contributions make sense once the first packages
land.

## Workflow

- Never commit to `main`. Open a branch `<type>/<slug>` and a pull request; `main` is protected and only takes
  squash merges of green PRs.
- Commit subjects follow [Conventional Commits](https://www.conventionalcommits.org/) with the types `feat`,
  `fix`, `docs`, `chore`, `refactor`, `test` and `ci`. The PR title becomes the squash subject.
- Never push to `main`, use a plain `--force` or rewrite another's branch. To catch up, merge `origin/main` into your branch; rebase your own branch only where it pays (e.g. to restore the test-first commit order) and push it with `git push --force-with-lease origin <branch>` (the refspec is required). A review is only valid for the head it saw, so a rewritten head is reviewed again.
- Test first: the failing test is its own `test:` commit before the first production change (`make check-test-first`). Only two changes may skip it, with the commit trailer `Test-First: none (pure move)` (whole Go declarations moved unchanged within their package and build, other files only renamed, tests untouched or only renamed) or `Test-First: none (config only)` (only `.yml`, `.yaml`, `.toml`, `.ini` or `.json` files, no workflow, no guard file and no `*.schema.json`), in column 0 of a commit message; fanind's review proves the reason from the diff, and any other reason counts as a broken order (`docs/dev/spec/review.md`).
- Run `make ci` before every push. CI runs the same checks.
- Any change to `.golangci.yml` counts as changing a quality guard: call it out in the PR description.
- A behaviour change starts with its scenario in [`docs/dev/scenarios.md`](docs/dev/scenarios.md) and a failing
  test. The full rules are in [`docs/dev/guidelines.md`](docs/dev/guidelines.md).

## Docs

Documentation lives in `docs/user/` (install, operation, configuration) and `docs/dev/` (concept, specs, ADRs,
guidelines). `docs/brand/` holds only the logo files.

## No private data

This repository is public. Do not commit hostnames, IP addresses, LAN names, home directory paths, personal
names or email addresses. Use generic examples such as `example.com`, `/path/to/repo` and `host-a`.

`scripts/check-private-data.sh` (run by `make ci` and CI) rejects private IP ranges, home paths, LAN host names
and email addresses in the tree and in the history that can be published (`HEAD` and the `origin/*` refs; other
local branches only with `--history --all-refs`). The GitHub-hosted runner path `/home/runner/work/` is allowed. Terms that are private themselves, such as your own host
names, go one per line into `.private-terms` (gitignored) or into `FANIN_PRIVATE_TERMS`, so the check finds them
without publishing them.

## License

By contributing you agree that your contribution is licensed under the Apache License 2.0.

## Dependencies

Dependabot opens one grouped weekly PR per ecosystem (Go modules, GitHub Actions) after a 7-day cooldown. A
workflow enables auto-merge for patch and minor updates, so they merge once the checks are green. A major update
is not auto-merged: it becomes its own narrow task. Actions are pinned by commit hash with the tag as a comment;
`make workflow-lint` (actionlint, zizmor) enforces it.
