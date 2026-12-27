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
3. **Review the new part.** The run reads only what the task changed since the ready head: its own commits and, for a
   merge of the base, what the merge resolved by hand (`git log -p --first-parent --remerge-diff`). It judges that part
   with the same blocking rule and ledger and checks that it breaks nothing the earlier review relied on.

## Decision

Option 3. The new part is computed by git from the ready head to the new one; whatever makes it uncertain or risky
reads the whole PR instead: an unreadable or odd git answer, a rewritten branch, a merge of a branch other than the
base, a guarded, owner, migration or workflow path (also one a merge left conflicted and resolved by hand, which may
show in no diff), a binary file (git counts no lines of it), more than 400 changed lines or more than half of the PR's
own diff, decisions added or removed in the PR body, a head skipped by `review_skip_paths` since the review that ran
(unlike a carried base merge it has content of its own), a base branch other than the one the review read, and every
third review in a row. git runs with the submodule, textconv, external diff and replace settings of the config pinned,
so no config hides a change. The limits are constants of
`internal/review`.

The gate does not change: each head still needs its own `fanin/review` from a run or the existing carry. The blocking
rule, the guard check, the owner's go and what a not-ready review does stay as they are.

Each review records what it read (`whole`, `fix_diff`, `new_part`, `carried`, `skipped`) and the earlier head with
its `review_result` event and in its token row's label, so the statistics can compare the cost of the kinds and the
rate of findings after new-part reviews. That rate tells whether the limits need to move.

## Consequences

- A push after a ready review costs a run over its new part, not over the whole PR.
- A finding outside the new part that the earlier review missed stays missed until the next whole review, at the
  latest every third review.
- The history of the review kinds and the decisions key live in event attrs; a head reviewed before this change has
  no record and gets a whole review once.
