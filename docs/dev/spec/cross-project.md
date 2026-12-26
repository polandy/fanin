# Waits between projects

Status: spec, partly built. A task of one project may wait for a task of another project. The design is the
[concept](../mockups/cross-project/concept.md) (sections 4, 5 and 8) with its
[mockup](../mockups/cross-project/index.html); the decision on the level `deployed` is
[ADR-0031](../adr/0031-deployed-level-for-waits.md).

"(not built, task 05)" names the task of this set that builds a rule. The task that builds it removes the mark.
The numbers are those of the slices in
section 9a of the concept. The concept also names files that are not in the repository; its `mockup.html` is
`index.html` here. A rule marked "holds today" needs no change. The cases are listed in
[`scenarios/XP-cross-project.md`](../scenarios/XP-cross-project.md) as plain rows; a task adds the `XP-n` scenario of
what it builds together with its test.

Words: a **wait** is one after entry (task A starts only when task B has reached a level). The **level** says how far
B must have come: merged, verified ("merged and checked" in the UI) or deployed. **The project fanin deploys** is
`self_deploy.project` of `fanin.yaml`. No text this design adds about a wait says "chain",
"edge", "dependency" or "predecessor".

## The edge

- An after entry is `<task-id>`, `<task-id>@merged`, `<task-id>@verified`, `<task-id>@started` (hold today) or `<task-id>@deployed`
  (not built, task 12). There is no project prefix: task IDs are unique over all projects, so the ID names the project.
- Storage is `tasks.after_ids`, a JSON list of entries, with no migration (holds today). `@deployed` is one more
  suffix; `Task.AfterDeployed` and `Task.LevelOf(id)` sit beside `AfterVerified`, and deployed implies verified
  (not built, task 12).
- `task add` accepts an after task of another project, on the CLI, the web API and the owner and queue MCP
  (XP-1). `task edit` does too; the queue token may edit only the tasks it queued itself
  (not built, task 08).
- A planner's plan still waits only on its own project (holds today); the planner prompt says that the owner can make
  the whole plan wait for a task of another project (not built). The owner puts such a wait on the plan task.
- A chain file stays one project's chain; a wait on another project is added to a line with `task edit`
  (not built, task 08).
- Workers cannot queue tasks, so they add no such wait (holds today). The waits fanind adds itself (reserve wait,
  fix wait, auto widen) stay within one project (holds today).
- A plain wait is the level merged, whatever the project (holds today). A plain wait from another project on a task of
  the project fanin deploys is accepted with a notice (not built, task 16):
  `note: quill-4 starts when fanin-12 is merged; fanind may not run it yet. Write fanin-12@deployed to wait for the deploy.`
  The web picker preselects "Deployed" for that project (not built, task 22).
- The text check (IN-6) also refuses a text that names, after a trigger word, the ID of an open task of another
  project without a wait that ends with its merge (a `@started` wait does not count, IN-30). Titles stay a match within one project (XP-4). It runs for every task `intake.Queue` creates, not
  for `task edit`.

## Levels

| Level | Met when | Offered for | State |
|---|---|---|---|
| `started` | the task at the end of the `superseded_by` chain has started once; the wait is then dropped ([intake](intake.md#cli), CH-95) | every task of every project | holds today |
| `merged` (plain) | the task at the end of the `superseded_by` chain is done | every project | holds today |
| `verified` | and its post-merge hook passed after its newest merge | every project with a `post_merge_hook`, for tasks that end with a merge | holds today |
| `deployed` | and the running fanind has recorded, after the task's newest merge, that it contains it | tasks of the project fanin deploys | not built, tasks 13 and 14 |

- **A level that can never be met is refused at add and edit, with the way out** (`Write <id>.`): `@verified` on a
  project without `post_merge_hook`, on a task that ends without a merge (an analysis) or on an archived task. This
  also holds inside one project (`task add`: XP-7; `task edit` not built, task 08). `task add` also refuses, at every
  level, a wait that ends in an archived canceled task without a replacement (XP-7b).
- `@started` is the weakest level: any task can meet it, so only the archived canceled end above refuses it (XP-50). Its
  waiting text is `after fanin-12 in fanin (waits for its start)`.
- `@deployed` is refused until it can be met (not built, task 12). Then it is refused for a task of a project fanin does
  not deploy, without `self_deploy`, and for a deployed project without `post_merge_hook` (not built, task 16):
  `after "harbor-3@deployed": fanin deploys only project fanin (self_deploy.project). For harbor write harbor-3@verified (its post-merge hook passed) or harbor-3 (merged).`
- **The event.** fanind appends `task_deployed` (attr `head`: the commit it runs, 12 characters; compared with
  `deploy.Same`) when an open wait names the task at `deployed`, the task is done, its post-merge hook passed, the
  deploy record is readable and has a deployed commit, the task is not in the record's `pending` list, and the running
  commit is the recorded one. The self-deploy loop does this first in its tick, before an idle tick returns
  (not built, task 13).
- The wait is met when the newest `task_deployed` of the task is newer than its newest `merged` and names the commit
  fanind runs now (not built, task 14). Unreadable record, unknown running commit or a hook that failed or never ran:
  no event, the wait stays and the sentence says which.
- The level holds at the moment the waiting task starts, not forever. A rolled-back deploy records no commit; on another
  build old events count for nothing. A task that has started is not touched (not built, task 14).
- Every read-change-write of the deploy record holds a file lock, so a merge recorded while a deploy is finishing
  is not lost (not built, task 11).
- `fanin doctor` warns when `self_deploy` is set and the record names no deployed commit (not built, task 20).

## Cycles

- One graph over all projects: every task that is not final (backlog included) and has a wait, plus the
  `superseded_by` of every failed or canceled task, live or archived; one read (`Tx.OpenWaits`), one pure type
  (`model.WaitGraph`). The links are not limited to tasks a stored wait names, because a planned wait may name another
  one. A task that was retried stands for itself, as it does for readiness (XP-22b, XP-22c). A wait list that cannot
  be read fails the read and names the task (XP-22d).
- A planned change is applied to a copy before the check: new waits of a task, or "old is replaced by new" (a
  replacement can close a circle the raw IDs do not show) (XP-22a).
- `WaitGraph.Circle` gives the path of the first circle reachable from the given tasks; one through a given task comes
  before one that only lies behind it (XP-20). Each hop goes to the end of the replacements, at most 64 at once; from
  the 64th the search walks on, so a longer chain hides no circle. A loop of replacements is a circle (XP-22).
- `task edit` refuses only a circle that contains the edited task, and a cancel, a supersede and `--replaces` only one
  that contains the replacement; one that was there before and lies behind it blocks neither (XP-22e, XP-46c).
- The check runs wherever a wait is written: `task edit` (built inside one project; for a wait on another project
  not built, task 08), a cancel with a replacement, a supersede and `task add --replaces` (XP-46 to XP-46b)
  and the three places where fanind adds a wait itself (not built, task 09). `task add` without a replacement cannot close a circle.
- Where fanind would close a circle with its own wait, it does not add the wait: the task goes on and a log line names
  the path (not built, task 09).
- Reading the graph and writing the wait happen in one store transition, so of two parallel edits that would close a
  circle exactly one is refused (not built, task 08).
- A circle that exists anyway is shown, not waited out; the owner question about it is not built (task 06):
  `waits in a circle: quill-4 -> fanin-12 -> quill-4; remove one of these waits`.

## Scheduler

- Readiness reads a task of another project at the levels merged and verified (holds today); the deployed check is new
  (not built, task 14).
- A merge, a passed hook and a `task_deployed` are store changes, so they wake the loop and the dispatch pass of every
  project; there is no new wake. After a restart the state is the event log and the record file, never memory
  (not built, task 13).
- No operation takes two project locks: starting the waiting task reads the other project and writes its own (holds
  today).
- The start guard compares the deployed level too, so a change from merged to deployed is seen (not built, task 12).
- No order between projects: a met wait makes the task ready, and its own project's order, workers and limits decide
  when it starts (holds today).
- A fix-lane task with an open wait stays queued and holds no lane slot; a serial project counts a started task with
  waits as a holder as today (holds today).
- A task counts as a member of a reserved number series only by waits within its own project (not built, task 09).
- Stacking on the branch of the task waited for stays within one project: another project's branch is another
  repository (not built, open task fanin-1193, not a task of this set; its rule reads "the only unfinished after task
  is in the same project").
- A waiting high task does not raise the priority of the task it waits for. The row of that task says how many tasks of
  other projects wait (not built, task 21).
- A done task that an open task still waits for is not archived (not built, task 10).

## When the other side goes wrong

A is the waiting task (project quill), B the task it waits for (project fanin). "Told" means a push or an Inbox item;
everything is also in both tasks' activity. No case creates a new kind of question.

| # | Case | What happens | Who is told | State |
|---|---|---|---|---|
| C1 | B failed | A stays queued, stuck. A asks only when B has no open question of its own, so many waiters are one item; this also holds inside one project and at every start of fanind. Retry or replacement of B frees A | the owner, once, on B; the cost names quill | not built, tasks 06 and 07 |
| C2 | B cancelled, no replacement | A drops the wait, recorded as fanind's decision; the approval names A and its project before the owner confirms | nobody after the fact | built; the approval does not show the line yet (UT-16) |
| C3 | B cancelled with its waiters (cascade) | A is cancelled too, in any project; the approval names each with its project | the owner, on the approval | built; the approval does not show the line yet (UT-16) |
| C4 | B replaced or superseded | the wait moves to the replacement and keeps its level; the replacement must be of B's project | nobody | built |
| C5 | B superseded by a task of a third project | refused: `replacement "atlas-3" belongs to project atlas, not fanin`. Old data with such a chain is followed, and the level is checked against the end's project | the caller | holds today for the refusal |
| C6 | B asks the owner | A waits, stuck, with no question of its own; B's item counts A | the owner, on B | sentence built; the rest not built, task 25 |
| C7 | B's project paused | A waits, stuck; a pause with an end time is planned | the owner, on the pause | sentence built; the rest not built, task 25 |
| C8 | Merges of B's project stopped | A waits; the stop's cost counts A | as the stop | sentence built; the rest not built, task 25 |
| C9 | B done and archived | the tombstone answers for merged; for verified and deployed B is not archived while A is open | nobody | not built, task 10 |
| C10 | B merged, the deploy does not happen | A's sentence names the deploy state | the owner, through the deploy alarm | not built, task 14 |
| C11 | `self_deploy` removed or moved, record and running commit differ with no deploy in flight, or the record unreadable | stuck; the question offers "wait for merged and checked instead" (recommended), "remove the wait", "cancel". fanin does not lower the level itself | the owner | not built, task 14 |
| C12 | B's project removed from the config | a reload is refused: `409: project fanin: quill-4 (quill) waits for fanin-12; remove the wait or finish it first`. After a restart with such a config A is stuck: remove the wait or cancel | the caller of the reload, else the owner | not built, tasks 17 and 06 |
| C13 | A's own project paused or held | unchanged: the wait is named first; when met, A's own reason shows | nobody | holds today |
| C14 | B in the backlog | stuck: "Leave it; I will queue it", "Remove the wait", "Cancel" | the owner | not built, task 06 |
| C15 | A waits at verified or deployed and B ended without a hook | refused at add (XP-7) and edit where known then; later stuck: "Wait for merged instead" (recommended), "Remove the wait", "Cancel" | the owner | add built; not built, tasks 08 and 06 |
| C16 | B merged, its check after the merge failed | stuck; A asks nothing while the failed hook has an open item of its own, else as C15 | the owner | not built, task 06 |
| C17 | B is on a circle (old data) | stuck: "Remove the wait", "Cancel" | the owner | sentence built; the question not built, task 06 |

- The stuck question of a queued task covers the reasons backlog, hook failed, no hook, project gone and circle
  (not built, task 06) and "cannot be deployed" (not built, task 14). Each has fixed options and a recommendation;
  `task release` accepts them all. It is the existing question class.
- No wait is silently endless: each state is planned with a driver (fanin, a worker, the deploy loop), or stuck and
  somebody's item.
- A failed, cancelled, retried or finished task reaches its waiters in every project at that moment, and the 24-hour
  budget of a queued wait is armed with the waiting task's project limits (not built, task 07).

## Sentences

The scheduler and the API's snapshot build one sentence for a wait on a task of another project (`model.NewForeignTask`,
`model.WaitingOf`; XP-10, XP-14, XP-19), which the web UI, the TUI and the CLI print unchanged:

`waits for <task> in <project>: <state>`, inside one project `waits for <task>: <state>`; in a narrow row
`after <task> (<project>)`. The form inside one project is not built; there the text stays `waits for <task>, which ...`.

| State of the task waited for | `<state>` | Class | Whose | State |
|---|---|---|---|---|
| queued, nothing holds it | `in the queue` | planned | fanin | built |
| in the backlog | `it is in the backlog` | stuck | you | built |
| queued, with a wait of its own | `it waits for <task> [in <project>]` | planned | fanin | built |
| queued, its project paused | `<project> is paused` | stuck; planned when the pause has an end | you; fanin when the pause has an end | built |
| working | `a worker is on it` | planned | worker | built |
| in checks, merging | `in checks`, `it is merging` | planned | fanin | built |
| in checks, merges stopped | `in checks; merges of <project> are stopped` | stuck | fanin or you, as the stop | built |
| asks the owner | `it waits for your answer` | stuck | you | built |
| paused task | `it is paused` | stuck | you | built |
| failed | `it failed` | stuck | you | built |
| cancelled, not replaced | `it was cancelled` | stuck | you | built |
| done, level verified, hook failed | `merged, but its check after the merge failed` | stuck | you | built |
| done, level verified, hook not passed yet | `merged, its check after the merge has not passed` | stuck | you | built |
| done, level verified or deployed, no merge or no hook | `done, but it has no check after a merge, so "merged and checked" cannot be reached` | stuck | you | not built, task 06 |
| done, level deployed, pending | `merged, not deployed yet` | planned | fanin | not built, task 14 |
| done, level deployed, deploy in flight | `merged, the deploy is being finished` | planned | fanin | not built, task 14 |
| done, level deployed, last deploy failed | `merged, not deployed: the last deploy failed, fanin tries again at <time>` | planned | fanin | not built, task 14 |
| done, level deployed, commits differ, no deploy | `merged; fanind runs <a>, the deploy record says <b>` | stuck | you | not built, task 14 |
| done, level deployed, project no longer deployed | `merged; fanin no longer deploys <project>, so "deployed" cannot be reached` | stuck | you | not built, task 14 |
| project not in the config | `<project> is no longer set up in fanin` | stuck | you | not built, task 06 |
| the walk returns to a seen task | `waits in a circle: a -> b -> a; remove one of these waits` | stuck | you | built |

The walk along waits stops at the first task of another project and names at most one further hop, so another
project's facts are never applied to the waiting task (XP-11), nor the waiting project's to the other task (XP-12).

- When several states hold, the first of these shows: backlog, cancelled, failed, paused or done; an open question;
  the task's own wait; the pause of its project; the queue. The pause counts only for a queued task, because a pause
  stops new workers and not the running ones.
- A wait of the other task is planned: only one hop is read, so the state of the task behind it is not known here.
- A task that was replaced keeps the ID the wait names; the project and the state are those of the task at the end of
  its `superseded_by` chain. The further hop is named by the ID at the end of its chain, so a circle is found.
- A check that has not passed is stuck, as inside one project: the hook outcome does not say whether a check is still
  running or can never come, and no wait may be silently endless.
- Merges count as stopped when an active hold of the project stops the merge of that task (`Store.MergeHold`).
- The scheduler reads a task of another project with `Store.TaskRef`; a task, pause, hold or hook it cannot read fails
  the pass and records no reason, and is never shown as cancelled (XP-16). A met wait is no reason at all: a done
  task at the plain level, also an archived one of the same project (XP-18), a passed hook at the verified level, in
  the same project too (XP-17).

## API

No new route and no schema change for the edge. `POST /api/v1/tasks` and `PATCH /api/v1/tasks/{id}` keep their shape
(`after: ["fanin-12@deployed"]`).

| Where | Change | State |
|---|---|---|
| `model.Waiting`, `wire.Waiting` | `root_project` (empty inside one project), `level` | `model.Waiting.RootProject` built; the rest not built, task 15 |
| wait kind | `other_project` for a wait on another project's task; stored as text | not built, task 19 |
| `wire.Task` (snapshot and detail) | `waits[]`: `{task, project, title, level, met, text}`; `after` stays | not built, task 15 |
| `GET /api/v1/tasks/{id}` | `waited_by[]`: `{task, project, title, level}` | not built, task 15 |
| inbox items | `blocks` counts every project; `blocks_projects[]` | not built, task 25 |
| confirmation effects | each effect task carries its project | the lines are built (`owner.CancelEffects`, XP-43); no route carries them yet (UT-16) |
| errors | 400 with the sentences of "The edge", "Levels" and "Cycles"; 409 for the refused reload | `task add` built (XP-5, XP-7); not built, tasks 08, 16 and 17 |

- `fanin why` adds one line per wait and "tasks that wait for <id>"; `task list` and `status` show
  `after <id>@<level> (<project>)` (not built, task 18).
- Statistics: queue time under `other_project` (not built, task 19).
- A downgrade with a stored `@deployed` entry fails the task read with "unknown level"; `docs/user/operation.md` says
  to edit those waits first (not built, task 16).

The web UI draws this in the frame of the approved UI target; the places are in the mockup:

- Task page: "Waits for (n)" and, in "n tasks wait for this one", each task's project and level (not built, task 21).
- Add, change and remove a wait on the page of a queued task, with Undo, and one confirmation when the change lets the
  task start (not built, task 22).
- "Add a task" has "Starts after" instead of the free ID field (not built, task 23).
- Work, Next: a folded list "Waits between projects (n)", a list and not a graph (not built, task 24).
- Inbox: an item's cost counts all projects (not built, task 25).
- A changing label moves nothing below it: the wait line and the state pills have reserved sizes (not built, tasks 21
  and 24).
