# ADR-0014: fanin merges green PRs itself

Status: accepted

## Context

Concept D4 said the forge merges: auto-merge or a merge queue on the forge, fanin only sets the intent and watches.
The code does otherwise. `Deps.Merger` (`cmd/fanind/forge.go`) squash-merges a PR, and the scheduler merges a green
PR through it ([`spec/sched-merge.md`](../spec/sched-merge.md#merge-mg-1-to-mg-6-mg-8-mg-11-mg-20-mg-22-rp-27-ln-6)). Three
things pushed that way:

- A forge's auto-merge knows only branch protection. fanin's green verdict also covers its own review
  (`fanin/review`), the pre-go check, holds from a failed post-merge hook and the owner's go.
- Projects on Gitea or without protection rules have no usable auto-merge or merge queue.
- Merges to one base must be serial and bound to the head that was judged, or a push after the verdict merges
  unreviewed code.

## Options

- **A. Forge auto-merge or merge queue (D4).** Configuration instead of code. The forge cannot see fanin's
  verdict, holds or go, and behaves differently per forge.
- **B. Owner-only merges.** Safe, but every green PR waits for a human, which defeats the daemon.
- **C. fanin merges green PRs itself.** One code path for every forge. fanin owns the merge and its failure modes.

## Decision

Option C. fanin squash-merges a PR through `Deps.Merger`, one merge per project at a time under the project lock,
bound to the head of the green verdict (`--match-head-commit`): a head that changed after the verdict is not merged.
`merge.policy` decides who triggers it: `auto` (default) merges a green PR on its own, `go` waits for the owner's
`fanin go`. Release PRs and PRs that loosen a quality guard always wait for the go. The forge's branch protection
stays a gate fanin respects, never the merger. This supersedes concept D4.

## Consequences

- One merge path and one set of holds for every forge; the post-merge hook and the failed-hook hold sit on it.
- fanin needs merge rights on the forge, and a bug in the merge path merges wrongly instead of the forge refusing.
- Bot PRs keep their own path ([ADR-0011](0011-input-modules.md)); the module sets the forge's auto-merge.
- This repository's own PRs are a separate rule: they merge only on the owner's explicit go (CLAUDE.md). The exception
  is the PR of a learn or curate task (label `learn`, [ADR-0020](0020-learning-loop.md)): fanind merges it on a green
  gate without the owner (owner decision of 2026-12-22). One that loosens a quality guard or touches CI or secrets still
  waits for the go.
- Revisit if a forge offers a merge queue that can require `fanin/review` and the owner's go as statuses.
