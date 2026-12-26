# ADR-0037: A project can treat allowed_paths as a hint

Status: accepted (owner decision 2026-12-25).

## Context

`allowed_paths` is a fence: a push with a file outside is refused, `fanin/scope` turns red, and fanind widens the list or
asks the owner. Of 541 scope questions the fence was right in 4 %. The others cost a stopped worker and an owner answer
for a file the task needed. Part of what must not change without the owner is protected elsewhere: the owner paths and guard
paths a project lists are checked at the gate against the real diff. The fixed protected paths (`scope.Protected`: workflows and
forge directories, `Makefile`, `.golangci*`, check, ci and verify scripts, `.claude/`, secret-like files) are not: for a project
that does not list them, the fence is their only protection.

## Options

- **A. Keep the fence, widen more by rule.** Every rule so far (ADR-0033, companions, implied files) cut some questions
  and left the rest.
- **B. Make the list a hint per project.** No question at all; an unrelated file is found by the review, not refused
  before the push.
- **C. Drop the list.** Lanes, `disjoint` admission and overlap ordering lose their input.

## Decision

Option B, as `scope_mode: advise`; the default stays `enforce`. The floor has two parts:

- At the gate, as in every mode: the owner paths and `quality.guard_paths` a project lists, the review and CI.
- In `fanin/scope`, `fanin_verify` and the push guard, as under `enforce`: a fixed protected path outside `allowed_paths` and a
  loosened `scope_shared_paths` file are refused and asked about (`scope.Held`). The gate checks the fixed
  protected paths in every project as well ([spec](../spec/gate.md#fixed-protected-paths-scenarios-ql-60-to-ql-64-sc-66)).

A file only in `quality.guard_paths` is not held by the scope: the gate holds it when the change loosens it. The review gets the names of the files outside as data and judges them against the task
text. PR hygiene catches files checked in by accident. A learn, a webhook and a verify-maintain task keep the
fence, without automatic widening: their text does not come from the owner. Only fanind's own config sets the mode, never a file of the project's
repository. The rules are in the [gate spec](../spec/gate.md#scope-as-a-hint-scenarios-sc-57-to-sc-64).

## Consequences

- A task can change a file another open task expects to own. Both PRs stay open and the later one gets the merge conflict
  nudge.
- An unrelated file is found one step later, by the review, and costs a fix round instead of a question.
- The widening code stays for `enforce` and the fenced tasks. Remove it once no project uses `enforce`.
