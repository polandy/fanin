## Waits between projects

The design of [waits between projects](../spec/cross-project.md), from the tables of its
[concept](../mockups/cross-project/concept.md). The rows below are not scenarios yet and have no `XP-n` ID: the task
that builds a row adds its scenario, with an ID and its test, under this heading.

### Decisions (concept section 4)

| Row | Decision | Test |
|---|---|---|
| D1 | The edge: `<task-id>[@level]`, no project prefix; owner and queue token may add it across projects, the planner not | not built (tasks 05, 08, 12, 16) |
| D2 | Levels merged, verified, deployed; a level that can never be met is refused | not built (tasks 05, 08, 13, 14, 16) |
| D3 | Cycles are checked over one graph of all projects wherever a wait is written | not built (tasks 03, 04, 08, 09) |
| D4 | The scheduler: deployed readiness, start guard, number series, no priority along a wait | not built (tasks 09, 12, 13, 14) |
| D5 | One sentence form for the level a wait shows | not built (tasks 01, 02, 14, 18) |

### When the other side goes wrong (concept section 5)

| Row | Case | Test |
|---|---|---|
| C1 | The task waited for failed: one item, not one per waiter | not built (tasks 06, 07) |
| C2 | Cancelled without a replacement: the wait is dropped | not built (task 04) |
| C3 | Cancelled with its waiters (cascade), in any project | not built (task 04) |
| C4 | Replaced or superseded: the wait moves and keeps its level | not built (task 04) |
| C5 | Superseded by a task of a third project: refused | not built (task 04) |
| C6 | The task waited for asks the owner: no second question | not built (tasks 01, 25) |
| C7 | Its project is paused | not built (tasks 01, 25) |
| C8 | Merges of its project are stopped | not built (tasks 01, 25) |
| C9 | Done and archived: not archived while a level needs its events | not built (task 10) |
| C10 | Merged, the deploy does not happen: the sentence names it | not built (task 14) |
| C11 | The level deployed can no longer be reached: the owner is asked | not built (task 14) |
| C12 | Its project is removed from the config: the reload is refused | not built (tasks 17, 06) |
| C13 | The waiting task's own project is paused or held: unchanged | not built (task 01) |
| C14 | The task waited for is in the backlog: the owner is asked | not built (task 06) |
| C15 | No hook can ever pass for the level: refused, later asked | not built (tasks 05, 06) |
| C16 | The check after its merge failed | not built (task 06) |
| C17 | A circle in old data | not built (tasks 01, 06) |
