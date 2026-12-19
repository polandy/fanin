# Milestones

Status: implemented in `internal/milestone` (service and advancer), `internal/store` (migration 0049), the owner
question kind `milestone`, the API routes under `/api/v1/milestones` and `fanin milestone`. Decision:
[ADR-0010](../adr/0010-milestones.md). Scenarios: [MS](../scenarios/MS-milestones.md).

## Model

- A milestone is one increment of a project: ID `<project>-m<n>`, title, goal (one paragraph), state, the latest
  acceptance report, the failed acceptance rounds and the retrospective.
- States: `planned` → `active` → `accepting` → `accepted` → `closed`. `accepting` goes back to `active` on a failed
  acceptance, requested changes or a task that joins (MS-6, MS-7, MS-11). `close` ends any state.
- At most one milestone per project is open (`active`, `accepting` or `accepted`): a unique partial index, the
  store's `ErrMilestoneOpen` (MS-2).
- Every task has a `milestone` (empty for none) and a `size` `S`, `M` or `L` (1, 2 or 4 points; empty counts as M).
- The tasks fanin queues itself carry a role label: `milestone-start`, `milestone-acceptance`, `milestone-accept` and
  `milestone-release`. Role tasks are no member work: they count in no progress and no throughput.

## Opt-in

- A project uses milestones only with a `milestones` block in its project file: `acceptance` (required, the
  instructions of the acceptance run) and `release` (optional, the instructions of the release task). Without the
  block every milestone command is refused and the scheduler runs no milestone step: the project behaves as before.

## Owner touch points

Exactly two, both an owner question of kind `milestone` with a recommendation, answered like any other question
(`fanin answer`, the API, the web UI):

1. Start (MS-3): `fanin milestone propose <id>` queues a decision task that asks start or hold, with the goal, the
   task list and the forecast; recommendation start. Start activates the milestone and queues its backlog members.
   One start question per project at a time. Closing a milestone proposes the next planned one.
2. Acceptance (MS-7): a passed acceptance asks approve or request changes, with the report; recommendation
   approve. An acceptance without a verdict asks the same question with the recommendation request changes.
   Request changes takes the owner's text and queues it as a fix task of the milestone.

The release PR still waits for the owner's go like every release PR (MS-8); that is the merge gate, not a third
touch point.

## Advancer

`Service.Advance` runs on every scheduler step for each open milestone of a project with the block. It is
idempotent: each step re-reads the milestone in its transaction.

- `active`, every member task done or merged and at least one not canceled: queue the acceptance task (an analysis,
  owner task, high priority) with the project's `acceptance` instructions, the goal and the task list; move to
  `accepting` (MS-5).
- `accepting`, the acceptance task finished:
  - result `nothing`: record the report and ask the accept question.
  - result `issue`: the result text is the failures separated by `;`. Queue one fix task per failure, count a
    round, move back to `active` (MS-6).
  - no verdict: ask the accept question, recommending request changes.
  - canceled: back to `active`; the next step queues the acceptance again.
- `accepted`: with `release`, queue the release task (a PR task with the release label) and close once it is merged
  or canceled; without `release`, close at once (MS-8). The release PR never merges on a green gate.

## Placement

- `fanin task add --milestone <id>`: into a planned milestone the task waits in backlog, into an open one it is
  queued; an accepted or closed milestone takes no tasks (MS-4).
- `fanin task milestone <task> --milestone <id>|--none [--size S|M|L]` moves an open task and sets its size.
- While a milestone is open, new work of the project without a milestone goes to backlog; fix tasks and work on an
  open PR are queued (MS-9).
- A task that joins an accepting milestone reopens it: back to `active`, the open acceptance and accept tasks are
  canceled (MS-11).
- A canceled member counts as dropped and leaves the total; a replacement (`replaces`) inherits the milestone of the
  task it replaces while that milestone is unfinished (MS-10).
- Dispatch ranks milestone work after high priority and open PRs and before other work.

## Forecast

The project's throughput is the size points of its PR tasks done in the last 14 days (role tasks excluded), per
day. The forecast is the open points of the milestone divided by it; no throughput is no forecast (MS-12).

## Close and retrospective

`fanin milestone close <id> [--reason R]` cancels the open start, acceptance and accept tasks and writes the
retrospective: tasks done and dropped, CI runs per PR, fix rounds, failed acceptance rounds and the tasks that
asked the owner. It is stored on the milestone row and in the `milestone_state` close event (MS-13, ADR-0010). For a project with
`quality`, the close also counts a lesson hit for each rule that review findings named on two or more of its tasks
([quality spec](quality.md#lessons), QL-30).

## Visibility

`fanin status` and `fanin overview` list each project's planned and open milestones with progress and forecast. The
snapshot carries `milestones` (always a list); the web lanes, the phone view and the now view show a chip for the
open milestone (MS-14).
