## 47. Milestones

**MS-1**
- A project opts in with a `milestones` block (`acceptance` required, `release` optional). `fanin milestone add
  --project P --title T --goal G` files a planned milestone `<project>-m<n>`; on a project without the block, or
  without a title or goal, the add is refused (409) and nothing is written.
- Source: —. Test: `internal/milestone/milestone_test.go`, `internal/api/milestone_routes_test.go`. Mark: CHANGES
  (milestones).

**MS-2**
- At most one milestone per project is open (active, accepting or accepted); the store refuses a second
  (`ErrMilestoneOpen`, a unique partial index). Only one start question per project is open at a time; a second
  propose is refused (409).
- Source: —. Test: `internal/milestone/milestone_test.go`, `internal/api/milestone_routes_test.go`. Mark: CHANGES
  (milestones).

**MS-3**
- Start is an owner touch point: `fanin milestone propose <id>` asks a milestone question with the goal, the task
  list and the forecast, recommending start. Start activates the milestone and queues its backlog members; hold keeps
  it planned.
- Source: —. Test: `internal/milestone/milestone_test.go`, `internal/api/milestone_routes_test.go`. Mark: CHANGES
  (milestones).

**MS-4**
- `fanin task add --milestone <id>` and `fanin task milestone <task> --milestone <id>|--none
  [--size S|M|L]` put a task into or out of a milestone: into a planned one it waits in backlog, into an open one it
  is queued. Dispatch ranks milestone work after high priority and open PRs, before other work.
- Source: —. Test: `internal/milestone/milestone_test.go`, `internal/api/milestone_routes_test.go`,
  `internal/sched/priority_test.go`. Mark: CHANGES (milestones).

**MS-5**
- When every member task of an active milestone is merged or done, the milestone moves to accepting and fanin queues
  one acceptance task that runs the project's `acceptance` instructions against the goal.
- Source: —. Test: `internal/milestone/milestone_test.go`. Mark: CHANGES (milestones).

**MS-6**
- A failed acceptance (verdict issue) queues one fix task per failure, the result text split on `;`, into the same
  milestone, and the milestone returns to active. An acceptance without a verdict asks the owner, recommending
  request changes.
- Source: —. Test: `internal/milestone/milestone_test.go`. Mark: CHANGES (milestones).

**MS-7**
- Acceptance is the second owner touch point: a passed acceptance asks the owner, recommending approve, with the
  report. Approve marks the milestone accepted; request changes queues the owner's text as a fix task and reopens it.
- Source: —. Test: `internal/milestone/milestone_test.go`. Mark: CHANGES (milestones).

**MS-8**
- After the approval fanin queues a release task from the project's `release` instructions; its PR never merges on
  a green gate and waits for the owner's go. Without a `release` the milestone closes right after the approval.
- Source: —. Test: `internal/milestone/milestone_test.go`, `internal/sched/merge_release_test.go`. Mark: CHANGES
  (milestones).

**MS-9**
- While a milestone is open, new work without a milestone goes to backlog; fix tasks (`--fix-for`), work on an open PR
  and every task of a project without milestones are queued as before.
- Source: —. Test: `internal/milestone/milestone_test.go`. Mark: CHANGES (milestones).

**MS-10**
- A canceled member counts as dropped and leaves the total; a replacement inherits the milestone. A milestone whose
  members are all canceled never moves to accepting.
- Source: —. Test: `internal/milestone/milestone_test.go`. Mark: CHANGES (milestones).

**MS-11**
- A task that joins an accepting milestone (a fix, or a move) reopens it: the milestone returns to active and the
  open acceptance and accept tasks are canceled; the acceptance runs again once the new work is merged.
- Source: —. Test: `internal/milestone/milestone_test.go`. Mark: CHANGES (milestones).

**MS-12**
- Each task has a size class S, M or L (1, 2, 4 points; M by default). The forecast is the open points divided by the
  points of the project's merged PR tasks per day over the last 14 days; no throughput means no forecast.
- Source: —. Test: `internal/milestone/milestone_test.go`. Mark: CHANGES (milestones).

**MS-13**
- `fanin milestone close <id> [--reason R]` closes a milestone and cancels its open acceptance and accept tasks. It
  writes a retrospective (tasks done and dropped, CI runs per PR, fix rounds, blockers) onto the milestone row and
  its close event; then the next planned milestone of the project is proposed.
- Source: —. Test: `internal/milestone/milestone_test.go`, `internal/api/milestone_routes_test.go`. Mark: CHANGES
  (milestones).

**MS-14**
- `fanin status` and `fanin overview` list a project's planned and open milestones with progress and forecast; the
  snapshot carries `milestones` (always a list), the API serves `/api/v1/milestones`, and the web lanes show a
  chip for the open milestone.
- Source: —. Test: `internal/api/milestone_routes_test.go`, `cmd/fanin/cmd_milestone_test.go`. Mark: CHANGES
  (milestones).
