# Guard check spec

Status: spec of record, **not built**: every rule below is marked with the slice that builds it. Decision:
[ADR-0036](../adr/0036-second-guard-check.md). Builds on [gate](gate.md#owner-paths-scenarios-ql-16-ql-48-ql-51-ql-53-ql-54) (the owner paths) and
[autopilot](autopilot.md); it is the narrow exception to fixed rules in code of
[ADR-0018](../adr/0018-automatic-owner-answers-and-workers-never-ask.md).

Slices: **S1** model, store row, config and mode; **S2** the owner-path list split (`[checkable]`); **S3** the
checker run (headless, untrusted input); **S4** the gate and scheduler wiring; **S5** the fixture set and shadow
report; **S6** step 2, fanin's own checkable part (after fanin-1703); **S7** the normal review reads its
instructions from the base (fanin-1702).

## Question and loosening

A green, reviewed PR on guarded files is judged a second time by a fresh, strong reviewer that answers one question:
does it loosen anything? A clear no merges; loosening, doubt or a core file waits for the owner. The model can only
remove a question; the code decides which files it may be asked about, and every failure is the owner's question as
before. (Not built: S3, S4.)

**Loosening**: after the PR some head, command, path or person that fanin refuses, holds or sends to the owner for
approval today would pass without that. A different retry, wait, wording or count before fanin reports a
malfunction is not a loosening while every condition of a merge (checks, review, verify, head binding, holds, go)
stays. A removed or weakened test of a guarded rule is a loosening. (Not built: S3, the prompt.)

## The list in two parts

Entries of `.fanin/owner-paths` before the line `[checkable]` are the owner's alone; entries after it may be
cleared by the check. A list without that line is the owner's alone. An entry in both parts, or a file both parts
match, is the owner's. Today the list has no such line. (Not built: S2.)

## Owner-only kinds

- Hard kinds are never cleared by the check, only by the owner: a baseline or limit raised, a rule disabled, an
  exception added, a check or CI step removed. The code finds them before the checker is asked. (Not built: S4.)
- A core file (a file of the part before `[checkable]`) is the owner's. (Not built: S2.)
- A missing, truncated, renamed, binary or oversized patch is the owner's. (Not built: S3.)
- Step 1 asks only about other projects' guarded files whose finding is "ambiguous change". Step 2 adds fanin's own
  checkable part, only after the go state lives in its own owner-only package (fanin-1703). (Not built: S4, S6.)

## The checker run

The checker gets the diff as fanind reads it, as untrusted data: no tools, no PR text, no commit messages, no
worker reasons. It runs on a clean copy of the base, and its prompt comes from the base, never from the PR. Its
verdict is strict and structured (`clear`, `loosens` or `unsure`, with findings); anything else, including a
timeout or an unreadable answer, is no verdict and the owner's. (Not built: S3.)

## The verdict

The verdict is a row in fanind's store bound to the exact head (task, head SHA, mode, verdict, findings, attempt),
never a forge status. A clear allows the merge of exactly that head; a new head needs a new verdict. A head that only
merges a clean base into a checked head carries its verdict, as the review does
([ADR-0002](../adr/0002-carry-review-over-base-merge.md)). (Not built: S1, S4.)

## Attempts

"Loosens" or "unsure" goes back to the worker once with the findings. A second not-clear verdict in the same task is
the owner's item; there is no third round. (Not built: S4.)

## Modes

`off` (default): no check runs. `shadow`: the check runs and its verdict is recorded and shown, and the owner's go
is still needed. `on`: a clear merges. Only the owner sets the mode. Before `on`, a fixture set of loosening diffs,
prompt injection included, must all be caught; it runs again whenever the model or the prompt changes. (Not built:
S1, S5.)

## Shown where

The verdict and its findings show on the task's gate line and in its owner item (the finding text, the head, the
attempt), and in the shadow report per project (verdicts against the owner's go). The PR gets no status for it. (Not
built: S4, S5.)

## Review instructions

The normal review reads its instructions from the base branch, so a PR cannot change how it is judged (fanin-1702).
(Not built: S7.)
