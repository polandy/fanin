# ADR-0020: A recurring red cause becomes a learn task through the normal gate

Status: accepted

## Context

Every red gate verdict carries a cause key (`red_cause`, RC-1), and the worker prompt already names the top causes
as a checklist (RC-2 to RC-5). A checklist only reminds; the same cause keeps coming back (the fanin repo saw
`review`, `conflict` and `coverage` reds by the dozen). A human would, after the third identical red, land a durable
fix: a lint rule, a verify step, a test, a clearer project instruction. The owner wants fanin to do that by itself,
without owner interaction on the happy path, and to stay safe: fanin never edits rules, skills or guards outside the
normal gate.

Constraints already decided: every change lands as a PR through the gate and review (ADR-0014 auto-merge); guarded
paths and workflows are out of a worker's reach (QL-6, SC-12); a verdict text is untrusted and never reaches a
prompt through the checklist (RC-4); questions are only for owner-only classes (ADR-0018).

## Options

- **A. fanind edits the project's instruction files itself** (append a line to `CLAUDE.md` when a cause recurs).
  Cheap, but it bypasses the gate and review, writes prose where a check would hold, and cannot touch tooling.
- **B. A learn task through the normal gate.** When one cause key of a project reaches a threshold inside the
  lessons window, fanind queues one ordinary PR task with the evidence and a narrow `allowed_paths`. The worker
  finds the root cause and lands the smallest durable prevention; the gate, the review and auto-merge apply as to
  any task. It costs a worker run per recurring cause and needs evidence handling, since verdict text enters a task.
- **C. A full statistics-driven experiment loop** (signals across ten measures, hypothesis blocks, measured
  keep/adjust/revert; `docs/dev/mockups/learning/concept.md`). It needs stats dimensions, markers and a verdict
  machine that do not exist, and about ten times the present task volume for its statistics, as the
  [learning loop concept](../concepts/learning-loop.md#designs-compared) found later from measured history.

## Decision

Option B. It was first taken as a building block of C; since 2026-12-22 the
[learning loop concept](../concepts/learning-loop.md) extends B instead, and C is not planned. The trigger is the
red-cause count per project and cause; the change is an ordinary PR task whose scope comes from
`learn.allowed_paths`; the proof is the cause count before and after the merge, kept with the learn task. Learning is
on by default for a project that names `learn.allowed_paths`, and a learn PR merges on green like any other.

Safety rests on four existing mechanisms plus two new ones:

- scope: the task's `allowed_paths` are `learn.allowed_paths`, and config refuses an entry that covers a workflow
  directory, a CI guard path, a `quality.guard_paths` entry or `secrets/`, so a learn PR that touches one is red by
  `fanin/scope` before review;
- the guard (QL-6) and the review, as for every PR;
- the template tells the worker to report `blocked` instead of loosening a guard, CI, coverage ratchet, branch
  protection or touching secrets; that is the only owner path;
- evidence is data: fenced, capped, passed through the forge secret redaction, and an excerpt that still looks like a
  secret is dropped;
- new: the `learned` gate check: a learn PR whose body lacks the `## Learned` section with its `Expected effect:` line
  and the `Learned-Cause: <cause>` trailer is red, so the squash commit always carries the provenance trailer;
- new: one learn task per project and cause at a time, and none while the last one merged within the window.

## Consequences

- fanin fixes its most frequent red causes without the owner; each fix is a reviewed PR with a trailer that names the
  cause, and `fanin stats learn` and the Stats view show the cause count before and after.
- Verdict text now reaches a task prompt, as fenced and redacted data. RC-4 still holds for the checklist.
- A project without `learn.allowed_paths` learns nothing unless it sets `learn.enabled: true`; then the learn task
  waits in the backlog and one owner question names the missing config.
- The count is a proxy: a merge resets it, and a cause that stays below the threshold for a window counts as
  prevented. The verdict on a merged fix (LR-11 to LR-13) measures more than this proxy; the learning loop concept
  gives it a sample floor.
