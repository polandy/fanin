# ADR-0033: a started task's glob holds no file it has not changed

Status: accepted (owner approval 2026-12-24). Amends the holder rule of fanind's own scope widening.

## Context

fanind refuses to widen a task's `allowed_paths` onto a file another open task holds. A started task held whatever its
entries cover, also through a glob over a whole package or docs directory. With two or three tasks side by side most
requests for a spec page, a user doc or a neighbouring test met such a glob: in three days 110 scope questions went to
the owner, 70 of them for a path a started task covered, and the owner answered nearly all with
`Widen allowed_paths`.

## Options

- **A. A glob holds every file it covers.** No two started tasks edit one file, at the price of an owner question per
  request, answered the same way each time.
- **B. A started task holds the files it names or its branch changed.** Few questions; two started tasks can come to
  edit one file.
- **C. Never refuse for a started task.** No question, but two tasks are knowingly sent into one file.

## Decision

Option B, for a widening by exact files. The branch diff against the base is read at the time of the request, and a
diff that cannot be read refuses the widening. The diff is that of the holder's branch by name, not of `HEAD`; a
worktree that is not on that branch, or is in a merge or rebase, counts as unreadable, and so does a holder
whose run, result or PR names another branch or head than the one diffed. The diff is asked only of a holder with one run
that reported nothing or had one `done_pr` accepted; after any other report the globs hold as in option A. A serial project with `serial_parallel: disjoint` or
`optimistic` keeps option A and its own refusal, as the owner decided for both (CH-62, CH-93). The rules are in the
[gate spec](../spec/gate.md#what-a-started-task-holds-scenarios-sc-41-to-sc-45).

## Consequences

- The owner is asked where a clash is known: a named file, a changed file, or one on the owner-path list.
- Two started tasks can edit one file when the holder changes it after the widening, or has changed it without a
  commit yet. The later PR then conflicts and its worker gets the merge conflict nudge.
- A request that arrives while the holder rebases or resolves a merge goes to the owner, also when the file is free.
- Every refusal of a worker's question is an `auto_refused` event with its `rule`, so the remaining causes can be
  counted. Revisit the rule if conflict rounds between widened tasks grow.
