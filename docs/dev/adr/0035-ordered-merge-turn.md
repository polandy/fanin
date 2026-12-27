# ADR-0035: An ordered merge turn that lasts through the catch-up CI

Status: accepted, amended by [ADR-0039](0039-full-ci-at-the-merge-turn-and-merge-train.md). Amends [ADR-0015](0015-serial-merge-under-a-project-lock.md).

## Context

The project lock of ADR-0015 is held for one merge attempt. A green PR whose head is behind the base is not merged:
its branch is updated and the lock is freed while CI runs on the new head. Meanwhile the next green PR took the lock,
was behind too and was updated as well. Whichever merged first put all others behind again, so their fresh CI result
was thrown away and the round began anew. In 12 hours of 2026-12-22 this cost 2,210 runner minutes, as much as the
final CI rounds themselves. The order was whoever got the lock, and a restart lost it.

## Options

- **A. Hold the project lock through the catch-up CI.** Serial, but the lock is a lease of a running merge with a
  renewal. Holding it for a CI round blocks the base watch and makes a crashed holder expensive.
- **B. Merge a head that is behind when the forge would allow it.** Cheap, but it gives up MG-29: two PRs each green
  on its own head can break the base together.
- **C. A merge queue that tests several PRs stacked on each other.** The best throughput, but it needs temporary
  branches, a bisect when a stack is red, and reviews and goes bound to heads that do not exist yet.
- **D. A stored line per project in front of the lock.** One PR has the turn until it merges or gives it up; the others
  wait untouched.

## Decision

Option D. The table `merge_turns` keeps one row per gating task in line: its position, since when it has the turn, and
whether it is parked. Only the PR with the turn starts a merge, so of the PRs in line only it is updated. A PR that waits for the owner's go is
not in line: its catch-up before the question (MG-43) stays as it is, since the go must name a current head. It keeps the turn through
its catch-up CI and review. The lock, the re-gate and the stale-head check of ADR-0015 stay as they are below the line;
a head that is behind is still never merged.

A task leaves the line in the transaction that moves it out of `gating` (a trigger), so no path can forget it. A turn
that cannot be used passes on: nothing moves the PR any more, a hold stops it but not a waiting PR, or it took longer
than `MergeTurnLimit` while another PR waits. The exact rules are in the
[merge queue spec](../spec/sched-merge.md#merge-line-mg-44-to-mg-50).

## Consequences

- A PR in line is caught up once per merge. `fanin_green_discarded_total` counts the exceptions and stays at zero normally.
- An up-to-date green PR waits for the catch-up of the first one instead of overtaking it. The throughput is one CI
  round per merge while PRs are waiting, as it was before at best.
- The order survives a restart.
- A PR can wait long after its verdict, so the line entry stores the approved head, project config and go, and nothing
  changes it during the wait. When the head or the config differs at the turn, the go ends and the gate decides anew (MG-50).
- Revisit option C if one CI round per merge becomes the bottleneck.

Tested by SCENARIOS MG-44 to MG-50.
