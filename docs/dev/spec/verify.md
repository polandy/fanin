# Verify run

An opt-in, per-project check that a PR head works when it runs: a fresh agent follows the project's verify skill
against the head and leaves a verdict and evidence the gate and the owner read (SCENARIOS VF-1 to VF-14). The
`verify_run` block and the doctor rows are built; the run itself is specified here and tracked in
`scripts/scenario-open.txt`. Decision: [ADR-0005](../adr/0005-verify-fresh-run.md).

Not to be confused with `verify`, the project's list of fast shell steps a worker runs with `fanin_verify`
([worker contract](worker-contract.md#verify), AW-17). `verify_run` never reads or changes that list.

## Config

```yaml
verify_run:
  skill: verify-web        # .claude/skills/verify-web/ on the base branch
  required_for: ["web/**"] # default ["**"]
  host: local              # default local; a remote host is a config error
  timeout: 30m             # default 30m
  model: opus              # default: the worker's model
```

| Key | Type | Default | Notes |
|---|---|---|---|
| `skill` | directory name | required | the skill dir under `.claude/skills/` the verify agent runs |
| `required_for` | list of globs, at least one | `["**"]` | a PR whose changed files match one of them needs a run; globs as `merge.auto_paths` (`scope.Validate`) |
| `host` | host name | `local` | must be `local`; anything else fails the load with the key, the value and the fix (rule `verify-host-local`, VF-3) |
| `timeout` | duration | `30m` | a run past it is killed and counts as `fail` |
| `model` | string | none | model of the verify agent |

An absent `verify_run` changes nothing: no status, no gate cause, no doctor row. The block is a project key only,
never under `defaults`; `unknown` keys inside it are an error (VF-2). `config effective` prints it with its defaults
filled in (VF-4). Go: `config.Project.VerifyRun` (`*config.VerifyRun`); the defaults come from `project.schema.json`.

## Doctor

| Check | Subject | How |
|---|---|---|
| `verify-skill` | project | `git ls-tree origin/<base> -- .claude/skills/<skill>` names the dir; an empty answer or an unreadable git is `FAIL` (VF-5) |
| `verify-host` | project | the host is `local` and the checkout `path` is a directory (VF-6) |

## The run

- **Fresh per head.** Each PR head gets its own agent in its own checkout of the head, started after CI is green
  (VF-7). A new head discards the old verdict; nothing carries over a push or a base merge.
- **Which PRs.** A PR needs a run when a changed file matches `required_for`. A diff that only touches docs
  (`docs/`, `*.md`) is skipped and gets `fanin/verify` success with the description `docs only`. When the diff
  cannot be read or the skill cannot map it to features, the agent runs every feature (VF-8).
  `internal/verify/featuremap` parses the skill's `features/*.md` (frontmatter `name` and `paths`, unknown keys are
  an error, VF-15) and selects by the `internal/scope` globs: docs-only skips, a skill-only diff is exempt, a code
  file no feature covers selects all (VF-16). `Unmapped` and `TouchedWithoutUpdate` serve the maintenance check
  (VF-17).
- **Bootstrap exemption.** A PR whose changed files all lie under `.claude/skills/verify-*/` is not verified: the
  skill it changes is the one that would verify it. The status is success with the description `bootstrap` (VF-9).
- **Status.** The status context is `fanin/verify`, set `pending` when the run starts, then by the verdict.
- **Gate.** `fanin/verify` is a required context for a project with `verify_run`. A missing status holds the gate
  with cause `no_verify`, a red or pending one with cause `verify` (VF-10). The review does not wait for it.
- **Result.** The agent reports `result.json` with a verdict: `pass` (status success), `fail` (the head is broken:
  status failure, the worker is nudged with the findings and the evidence path, VF-11) or `skill_broken` (the skill
  itself failed, not the head: status error, no nudge, the owner is asked, VF-12). A run killed at `timeout` or that
  ends without a result is `fail` with that reason, never a pass.

## Evidence

The run writes below `runs/<run>/evidence/`:

```
runs/<run>/evidence/
  evidence.json      manifest: verdict, head sha, features run, one entry per file (name, kind, bytes, sha256)
  <feature>/…        screenshots, logs, transcripts the skill saves
```

The manifest is written last and atomically, so a half-written directory has none. fanind serves the directory
read-only under the run's page and links it from the `fanin/verify` status (VF-13). Files outside the directory or
absent from the manifest are not served. The sweep removes it with the run directory (SW-4).

## Cleanup

The verify agent starts dev servers and browsers. fanind records each child PID when the run starts and kills the
recorded process groups when the run ends, whatever the verdict, and again at fanind start for a run it finds dead
(VF-14). It never kills by name.
