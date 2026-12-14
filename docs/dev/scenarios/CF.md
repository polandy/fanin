## 6. Conflicts

These scenarios cover a PR that conflicts with main.

**CF-1**
- Given: the gate says `CONFLICTING`.
- Then: one conflict nudge ("merge origin/main"), taken from the CI budget, then a re-gate and a merge.
- Source: `loop.sh:105,237-266`. Test: `internal/prompt/handover_test.go`, `internal/sched/shape_pr_test.go`. Mark: PARITY.

**CF-2**
- Given: the PR still conflicts after that nudge.
- Then: before anything pauses, the PR is read again (GitHub reports `UNKNOWN` or a stale `CONFLICTING` while it
  recomputes) and the branch is checked for already holding the base head. A conflict that is gone, or a branch that
  holds the base, is gated again (CF-5, CF-6). A confirmed conflict sends the conflict nudge again, taken from the CI
  budget, never a pause for the owner; the spent budget ends the run as for any red check.
- Source: owner addition 2026-12-05. Test: `internal/sched/shape_pr_test.go`. Mark: CHANGES (was `loop.sh:237-266`,
  `loop.sh#27`: paused).

**CF-5**
- Given: the gate says `CONFLICTING` again after the nudge, but reading the PR again no longer does.
- Then: the task is not paused; the gate runs again after `ReviewRepoll`, with no second nudge.
- Source: owner addition 2026-12-05. Test: `internal/sched/shape_pr_test.go`. Mark: CHANGES (new).

**CF-6**
- Given: the forge still says `CONFLICTING`, but `origin/<branch>` already holds `origin/<base>`.
- Then: the conflict is stale: not paused, not nudged; the gate runs again after `ReviewRepoll`. A branch without a
  worktree (an opencode sandbox) has no such check and counts as confirmed.
- Source: owner addition 2026-12-05. Test: `internal/sched/shape_pr_test.go`, `internal/sched/branchwork_test.go`.
  Mark: CHANGES (new).

**CF-3**
- Given: finish.sh finds the PR conflicting (main moved after the gate).
- Then: it is treated as `RED mergeable=CONFLICTING`, with the conflict nudge, and then merged.
- Source: `loop.sh:347-350`. Test: `internal/sched/shape_pr_test.go`. Mark: PARITY.

**CF-4**
- The worker merges `origin/main` into its branch; it never rebases or force-pushes. A rewritten opencode branch
  is refused ("it is never forced").
- Source: `prompts/`, `oc-pr.sh`. Test: `internal/sched/oc_push_test.go`. Mark: PARITY.
