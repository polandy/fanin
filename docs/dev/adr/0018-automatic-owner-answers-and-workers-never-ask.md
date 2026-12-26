# ADR-0018: Automatic owner answers and "workers never ask"

Status: accepted, amended by [ADR-0029](0029-autopilot-is-the-default.md)

## Context

Every question that waits for the owner stops a task. Most questions are routine: the forge hiccuped, a task paused
on a transient read error, a decision any reviewer would take the same way. Some are not: a secret, a deletion, a
release, a prod deploy. Two askers exist: fanin itself (a stuck task) and the worker.

## Options

- **A. Ask the owner everything.** Safe, and the owner becomes the bottleneck of every transient failure.
- **B. Let the model decide what to ask.** Cheap to build. The boundary is in a prompt, so a worker can talk itself
  into a destructive step.
- **C. Fixed rules in code: fanin answers only routine stuck questions, and a worker asks only for listed classes.**
  Costs a list to maintain and some questions that wait that could have been answered.

## Decision

Option C, in two parts.

**fanin answers its own routine questions** (`internal/owner/auto.go`). `Service.AutoAnswer` answers an open `stuck`
question with its recommended option as `fanin`, only when the option is `resume` or `retry gate` (`autoOptions`),
the question is retryable, the task is `paused` or `needs_owner`, has no high priority and none of
`HighImpactLabels`, and fewer than `AutoAnswerLimit` (2) of its questions were answered that way. Anything else is
`ErrAutoRefused` and stays open. The project switch is the stored [autonomy policy](../spec/autopilot.md#owner-settings), which replaced the
`auto_answer` config key; the answer comes after `auto_answer_grace`, the scheduler calls
it each step and does not offer a refused question again until a restart.

**A worker never asks about a routine choice.** It records the choice with `fanin_decide` and works on, for the owner
to review. `fanin_ask` stays for the owner-only classes (`secret`, `delete`, `release`, `deploy`, `irreversible`)
and for a scope widening; any other question is refused and opens nothing (`faninmcp.NonRoutineClasses`, the worker
prompt `parts/worker-ask.md`).

## Consequences

- A transient failure clears itself after the grace, at most twice per task, and every answer is an
  `auto_answered` event the owner can read.
- A worker never waits on a question the owner would answer with its own recommendation; the cost is a decision the
  owner reviews after the fact, and `important` marks the ones to read first.
- The owner-only classes are a closed list: a new kind of irreversible step needs a new class in code.
- Auto answers are bounded: a task that keeps failing reaches the owner on its third question.

Tested by the scenario prefixes OA (OA-23 to OA-26, OA-50) and AW (AW-24 to AW-28).
