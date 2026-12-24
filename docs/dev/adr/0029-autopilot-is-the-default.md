# ADR-0029: Autopilot is the default, decided by a class table in code

Status: accepted. Extends [ADR-0018](0018-automatic-owner-answers-and-workers-never-ask.md).

## Context

Owner decision of 2026-12-14: fanin needs the owner as little as possible. ADR-0018 lets fanin answer only a `resume`
or `retry gate` question with a transient cause, so most routine stops wait. Every stop now has a cause
(`model.StopCause`), so code can tell routine stops from the owner's.

## Options

- **A. Widen the conditions one by one** in `autoRefusal`. No single place says what is the owner's.
- **B. Let a model classify the stop.** Covers free text, but a boundary in a prompt can be talked across (ADR-0018).
- **C. One closed class table in code.** `owner.Classify` is a pure function; what no routine row names is the
  owner's. A new kind of stop waits until a row names it.

## Decision

Option C. Handling a routine stop is the default of every project, not a mode. The table and its two lists are in the
[autopilot spec](../spec/autopilot.md#classes); `AutoAnswer` reads it.

## Consequences

- A new stop cause or option is safe by default and costs a row to automate.
- A high priority no longer keeps a task's questions for the owner; the `high-impact` label does.
- A routine class is answered only once the scheduler offers its stops and fanin has a command for them.
