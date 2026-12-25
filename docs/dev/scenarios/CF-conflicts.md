## Conflicts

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

**CF-7**
- Given: a green PR waits in ready for go (MG-15), and its base moves so that the PR conflicts with it.
- Then: fanind sees it with the head read it makes of the PR after each merge it did in the project and on each
  reconcile pass (GH-39). A `CONFLICTING` is read again (CF-5; the forge client's PR view cache may answer this read)
  and the branch is checked for already holding the base (CF-6). A confirmed one takes the task out of ready for go and
  closes the `gated` question in one transaction, then the worker gets one conflict nudge from the fix budget (CF-2,
  CF-3), or a fresh run gets it. The new head is gated and reviewed as usual and the owner is asked once for that head.
- `UNKNOWN`, an unreadable forge and a conflict the second read does not confirm change nothing and are logged; the next
  read decides. A PR that is only behind its base keeps its question and its head.
- A go recorded before the conflict but not yet acted on merges nothing: `go_ended` names the reason (`the PR conflicts
  with its base`). A later go is refused with the same reason until the nudge is sent, then because the task is
  `running`. Without a free slot for the nudge, also over a restart, the question is closed already and the nudge
  follows once a slot is free. A stop of fanind right after that transaction loses nothing: the restart reads the gate
  again and the nudge follows.
- `fanin why` says that the PR conflicts with its base, while the task gates and while its worker resolves it.
  A series, reserve or clash red shares the reason `conflict` (EA-3) but is not named so and ends no go.
- Source: owner task fanin-1630 (a waiting PR conflicted for over an hour, its question still offered `Go`). Test:
  `internal/sched/ready_conflict_test.go`, `internal/owner/gated_go_test.go`, `internal/store/loopfacts_test.go`,
  `internal/api/why_test.go`. Mark: NEW.

**CF-4**
- The worker merges `origin/main` into its branch; it never rebases or force-pushes. A rewritten opencode branch
  is refused ("it is never forced").
- Source: `prompts/`, `oc-pr.sh`. Test: `internal/sched/oc_push_test.go`. Mark: PARITY.
