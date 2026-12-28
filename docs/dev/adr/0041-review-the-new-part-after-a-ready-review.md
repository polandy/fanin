# ADR-0041: After a ready review only the new part is reviewed

Status: accepted (owner task fanin-1885, 2026-12-27). It adds to [ADR-0002](0002-carry-review-over-base-merge.md), whose
carry of a pure base merge stays as it is. Spec: [review.md](../spec/review.md#after-a-ready-review-only-the-new-part-is-reviewed-scenarios-oc-86-to-oc-88-adr-0041).

## Context

Every head needs its own `fanin/review`. A push after a not-ready review is reviewed on its fix diff (OC-16); a head
that only merges the base into a ready head carries that review (ADR-0002). Every other push after a ready review got a
review of the whole PR.

Measured from 25 to 27 December 2026: pushes after a ready review caused about 400 whole reviews. 179 followed code
commits of the task, 104 followed merges of the base that touched shared files, 119 changed only tests or docs. Of the
first group 78 % stayed ready: 22 % found something. Such a push needs a review, but not of the whole PR again.

## Options

1. **A whole review each time.** Simple and safe, and what fanin did: each push re-reads everything the last review
   already judged, at the cost of a full run.
2. **Carry small pushes unread**, as ADR-0002 does for a base merge. Rejected: 22 % of the reviews after own commits
   found something, so a push without a run would merge those findings.
3. **Review the new part.** The run reads only what the task changed since the ready head: its own commits, when every
   merge of the base between them is clean (`git log -p --first-parent --diff-merges=off`). It judges that part
   with the same blocking rule and ledger and checks that it breaks nothing the earlier review relied on.

## Decision

Option 3, under one rule: the new part is read only when everything it builds on is recorded and proven, and anything
missing or unproven reads the whole PR. It builds on every review that ran from the newest whole review up to the
ready head, fix diffs and new parts included, and on the carried base merges among them, which record the merged
base commit as their merge base and must stand on the head just before them (a carry of an older ready head reads
the whole PR); each of them must have recorded the decisions key, the base branch and
the merge base it read the PR from, the same decisions and base branch as the PR has now, and a merge base still on
the base (a base rewritten under the same name turns base commits into PR content nobody read). A head skipped by
`review_skip_paths` since the review that ran has content of its own nobody read; a whole review after a skip or a
carry builds on no finished review, so it gets no late-finding rule. git computes the new part from the ready head to
the new one, and checks the merges from the newest whole review on, as a fix diff or carry between read none of them;
an unreadable or odd answer, a rewritten branch, a merge of a branch other than the base, a merge that is not clean, a
guarded, owner, migration or workflow path, a binary file (git counts no lines of it), more than 400 changed lines or
more than half of the PR's own diff read the whole PR. A merge is clean only by its trees and blob ids: one merge
base, no path changed on both sides since it, and each path of the merge commit as the side that changed it has it.
An earlier form asked git to re-merge with every merge attribute and driver disabled; each guard round found another
setting that settled a merge unseen, so the rule now reads nothing a clone's config can change. A file both sides
changed, such as the scenario index, thus reads the whole PR, which is accepted. So does
every third review after a whole one: a fix diff counts and does not reset the count. git runs with the submodule,
textconv, external diff and replace settings of the config pinned, so no config hides a change. The limits are
constants of `internal/review`.

The gate does not change: each head still needs its own `fanin/review` from a run or the existing carry. The blocking
rule, the guard check, the owner's go and what a not-ready review does stay as they are.

Each review records what it read (`whole`, `fix_diff`, `new_part`, `carried`, `skipped`) and the earlier head with
its `review_result` event and in its token row's label, so the statistics can compare the cost of the kinds and the
rate of findings after new-part reviews. That rate tells whether the limits need to move.

## Consequences

- A push after a ready review costs a run over its new part, not over the whole PR.
- A finding outside the new part that the earlier review missed stays missed until the next whole review, at the
  latest every third review.
- The history of the review kinds, the decisions key, the base branch and the merge base live in event attrs; a head reviewed before this change has
  no record and gets a whole review once.
