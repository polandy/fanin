# ADR-0017: Restart resumption from store rows

Status: accepted

## Context

fanind may be restarted at any time: a deploy, a crash, a stop signal. Workers keep running in their terminals, and
a task may be mid-gate, mid-review or mid-merge. A restart must change no task: no second worker, no second review,
no second merge, no lost verdict.

## Options

- **A. Drain before every restart.** Nothing is cut off, but a crash cannot drain, and a long review or hook blocks
  every deploy.
- **B. Treat a restart as a fresh start and re-derive everything from the event log.** Correct in principle. The log
  does not say what was in flight (a gate read, a pre-go check, a held merge), so it re-derives too much or guesses.
- **C. Persist what the loop keeps per task and resume each task from its rows.** More state to write, and each
  resume path needs its own rule.

## Decision

Option C, with a drain as an optimisation, not a requirement. The loop writes what it keeps of a task to its
`task_loop` row (`internal/sched/restart.go`: `flushLoop`, `transition`, `loopState`): the gate state and phase
(`reading`, `checking`), the review head, held merge, standing go, ready and go heads, `merging`, and the repair
counts. The row is written in the transaction of the transition it belongs to, so state and effect land together.

`resumeLoop` restores the rows, then resumes by task state: a `running` task from its result, a `gating` task
(`resumeGating`) to its merge, held merge or gate turn, and a `post_merge` task (`resumePostMerge`) by what its hook
recorded. `dropStaleLeases` deletes the leases of the process before, except the result files of a review and a merge
for the start to act on. A merge in flight reads the PR first (`mergedBefore`), so a merged PR is recorded once and
never merged again; a hook a stop cut off counts as failed and keeps its hold (`HookCutOffLine`). A stop by ctx is
never a task failure.

## Consequences

- A restart at any moment gives each task the end it would have had without it; a green verdict keeps its row until
  the merge it starts is recorded, so a stop between the two reads the gate again.
- The forge call or the hook itself is redone, not resumed, so every step it repeats must be idempotent.
- A new piece of loop state must be added to `loopState` and `resumeLoop`, or it is lost on a restart.
- The reconcile pass ([ADR-0016](0016-activity-leases-and-the-reconcile-pass.md)) covers whatever a resume path
  misses.

Tested by the scenario prefixes RP (RP-1 to RP-7, RP-21 to RP-27), SP (SP-10, SP-11, SP-18, SP-20) and DP (DP-5).
