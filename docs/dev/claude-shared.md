# Shared skills and worker settings

The `pr-review` skill and the worker `settings.json` exist in every repo (seven copies, 83-170 lines, drifting).
They now come from one source, with a small per-project overlay, and each repo's CI mirror checks for drift.

## Layout

| Path | Holds | Owner |
|---|---|---|
| `shared/claude/<name>.base.md` | a skill with `{{project}}` and named slots, each with a generic default | fanin (canonical) |
| `shared/claude/settings.base.json` | the common worker settings | fanin (canonical) |
| `.claude/overlay/<name>.md` | `project=<name>` and the project's slot texts | each repo |
| `.claude/overlay/settings.json` | project settings, merged into the base | each repo (optional) |
| `.claude/skills/<name>/SKILL.md`, `.claude/settings.json` | rendered output, committed | generated |

A slot is `<!-- slot:NAME -->default<!-- /slot -->` (inline or as a block) in the source and the same markers with
the project text in the overlay. A slot the overlay leaves out keeps the default; an overlay slot the source lacks
is an error. Settings merge by key; arrays are concatenated without duplicates. `settings.json` is rendered only
when the overlay has one.

The blocking rule in section 7 of `pr-review.base.md` is `prompt.BlockingRule` word for word (SCENARIOS OC-73): change
the const and the base together, a test in `internal/review` compares them. No slot may add a blocking rule of its own.

The markers live only in the source and overlay: the rendered skill has no HTML comment (`make skills-check`).

## Workflow

- Change the shared text in `shared/claude/` in fanin, a project's text in its overlay. Never edit the rendered files.
- `scripts/claude-shared.sh write shared/claude .claude/overlay .claude` renders; `make claude-shared-check`
  (part of `make ci`) fails when a rendered file differs from source plus overlay.
- A project repo copies `scripts/claude-shared.sh` and `shared/claude/` from fanin, adds its overlay and a
  `claude-shared-check` target to its CI mirror. Setting `CLAUDE_SHARED_UPSTREAM` to a fanin checkout makes the
  check also fail when the copied source differs from fanin's.

## Rollout

fanin is converted here (its rendered skill is byte-identical to the old one). The other repos
(framehive, honeycomb, Stella, glissando, JIT-Pack, skipper-cd, wapiti) convert in their own PRs: move the
project-specific parts of the old `pr-review` into an overlay, delete the rest, render, and add the check.
