# ADR-0037: A project can treat allowed_paths as a hint

Status: accepted (owner decision 2026-12-25).

## Context

`allowed_paths` is a fence: a push with a file outside is refused, `fanin/scope` turns red, and fanind widens the list or
asks the owner. Of 541 scope questions the fence was right in 4 %. The others cost a stopped worker and an owner answer
for a file the task needed. What must not change without the owner is protected elsewhere: owner paths and guard paths are
checked at the gate against the real diff.

## Options

- **A. Keep the fence, widen more by rule.** Every rule so far (ADR-0033, companions, implied files) cut some questions
  and left the rest.
- **B. Make the list a hint per project.** No question at all; an unrelated file is found by the review, not refused
  before the push.
- **C. Drop the list.** Lanes, `disjoint` admission and overlap ordering lose their input.

## Decision

Option B, as `scope_mode: advise`; the default stays `enforce`. The floor is the protected paths at the gate, the review
and CI, which no mode weakens. The review gets the names of the files outside as data and judges them against the task
text. PR hygiene catches files checked in by accident. A learn task and a webhook task keep the fence, without automatic
widening: their text does not come from the owner. Only fanind's own config sets the mode, never a file of the project's
repository. The rules are in the [gate spec](../spec/gate.md#scope-as-a-hint-scenarios-sc-57-to-sc-64).

## Consequences

- A task can change a file another open task expects to own. Both PRs stay open and the later one gets the merge conflict
  nudge.
- An unrelated file is found one step later, by the review, and costs a fix round instead of a question.
- The widening code stays for `enforce` and the fenced tasks. Remove it once no project uses `enforce`.
