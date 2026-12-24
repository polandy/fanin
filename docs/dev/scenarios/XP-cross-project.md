## Waits between projects

The design of [waits between projects](../spec/cross-project.md), from the tables of its
[concept](../mockups/cross-project/concept.md). The table rows are not scenarios yet and have no `XP-n` ID: the task
that builds a row adds its scenario, with an ID and its test, under "Scenarios".

### Decisions (concept section 4)

| Row | Decision | Test |
|---|---|---|
| D1 | The edge: `<task-id>[@level]`, no project prefix; owner and queue token may add it across projects, the planner not | not built (tasks 05, 08, 12, 16) |
| D2 | Levels merged, verified, deployed; a level that can never be met is refused | not built (tasks 05, 08, 13, 14, 16) |
| D3 | Cycles are checked over one graph of all projects wherever a wait is written | the graph and `task edit` inside one project: XP-20 to XP-22e; the rest not built (tasks 04, 08, 09) |
| D4 | The scheduler: deployed readiness, start guard, number series, no priority along a wait | not built (tasks 09, 12, 13, 14) |
| D5 | One sentence form for the level a wait shows | XP-10 to XP-14 in the scheduler; the rest not built (tasks 02, 14, 18) |

### When the other side goes wrong (concept section 5)

| Row | Case | Test |
|---|---|---|
| C1 | The task waited for failed: one item, not one per waiter | not built (tasks 06, 07) |
| C2 | Cancelled without a replacement: the wait is dropped | not built (task 04) |
| C3 | Cancelled with its waiters (cascade), in any project | not built (task 04) |
| C4 | Replaced or superseded: the wait moves and keeps its level | not built (task 04) |
| C5 | Superseded by a task of a third project: refused | not built (task 04) |
| C6 | The task waited for asks the owner: no second question | sentence: XP-10, XP-14; the rest not built (task 25) |
| C7 | Its project is paused | sentence: XP-10, XP-14; the rest not built (task 25) |
| C8 | Merges of its project are stopped | sentence: XP-10, XP-14; the rest not built (task 25) |
| C9 | Done and archived: not archived while a level needs its events | not built (task 10) |
| C10 | Merged, the deploy does not happen: the sentence names it | not built (task 14) |
| C11 | The level deployed can no longer be reached: the owner is asked | not built (task 14) |
| C12 | Its project is removed from the config: the reload is refused | not built (tasks 17, 06) |
| C13 | The waiting task's own project is paused or held: unchanged | XP-12 |
| C14 | The task waited for is in the backlog: the owner is asked | not built (task 06) |
| C15 | No hook can ever pass for the level: refused, later asked | not built (tasks 05, 06) |
| C16 | The check after its merge failed | not built (task 06) |
| C17 | A circle in old data | sentence: XP-13; the question not built (task 06) |

### Scenarios

**XP-10**
- Given: a queued task that waits for a task of another project, in each state that task can have.
- Then: the reason is `waits for <id> in <project>: <state>` with the state and class of the spec's table
  ([Sentences](../spec/cross-project.md#sentences)); the short form is `after <id> (<project>)`.
- Source: owner task fanin-1357. Test: `internal/model/waiting_cross_test.go`
  (`TestXP_10_each_state_of_the_other_projects_task_gives_its_sentence_and_class`). Mark: NEW.

**XP-11**
- Given: a chain inside one project that ends in a wait on another project's task, which waits for a task of a third
  project, which waits too.
- Then: the sentence names the other project's task and the one task it waits for, and no task behind that.
- Source: owner task fanin-1357. Test: `internal/model/waiting_cross_test.go`
  (`TestXP_11_one_further_hop_is_named_a_second_is_not`). Mark: NEW.

**XP-12**
- Given: the waiting task's project is paused and its workers are busy; the other project is not paused.
- Then: the other project's task is `in the queue`. A task of the paused project without a wait names the pause.
- Source: owner task fanin-1357. Test: `internal/model/waiting_cross_test.go`
  (`TestXP_12_the_waiting_projects_pause_is_not_applied_to_the_other_projects_task`). Mark: NEW.

**XP-13**
- Given: waits that lead back to a task already walked, inside one project or through another one.
- Then: the reason is stuck: `waits in a circle: a -> b -> a; remove one of these waits`.
- Source: owner task fanin-1357. Test: `internal/model/waiting_cross_test.go`
  (`TestXP_13_a_circle_is_named_with_its_path`). Mark: NEW.

**XP-14**
- Given: a stored wait of a queued task on an open task of another project.
- Then: the liveness pass publishes and records the reason with that task's real state, read from the store: its worker,
  question, pause, holds, own wait and replacement. It is never `canceled` for an open task.
- Source: owner task fanin-1357. Test: `internal/sched/queue_wait_cross_test.go`
  (`TestXP_14_a_queued_task_that_waits_for_an_open_task_of_another_project_is_not_called_canceled`). Mark: NEW.

**XP-15**
- Given: a queued task whose only open wait is on another project's open task, next to a task nothing drives.
- Then: its driver is the wait (`dependency`) and only the other task is flagged `undriven`.
- Source: owner task fanin-1357. Test: `internal/sched/queue_wait_cross_test.go`
  (`TestXP_15_a_wait_on_another_projects_open_task_counts_as_driven`). Mark: NEW.

**XP-16**
- Given: the task of the other project, its own wait, the pauses, its project's holds or a hook outcome cannot be read.
- Then: the pass fails with an error that names what it read, and no wait reason is recorded.
- Source: owner task fanin-1357. Test: `internal/sched/queue_wait_cross_test.go`
  (`TestXP_16_an_unreadable_task_of_the_other_project_fails_the_pass_and_records_no_wait_reason`). Mark: NEW.

**XP-17**
- Given: verified waits on done tasks, in the same project and in another one.
- Then: a passed hook is no reason, so the next open wait is explained; a failed one is stuck.
- Source: owner task fanin-1357. Test: `internal/sched/queue_wait_cross_test.go`
  (`TestXP_17_a_passed_verified_wait_is_no_reason_a_failed_one_is_stuck`). Mark: NEW.

**XP-18**
- Given: a plain wait on a done task of another project, or on a done and archived task of the same project.
- Then: it is no reason: the next open wait is explained, and a task without another wait starts.
- Source: owner task fanin-1357. Test: `internal/sched/queue_wait_cross_test.go`
  (`TestXP_18_a_done_task_of_another_project_under_a_plain_wait_is_no_reason`,
  `TestXP_18_an_archived_done_task_of_the_same_project_is_no_reason`). Mark: NEW.

**XP-20**
- Given: waits that lead from a task through tasks of three projects back to it.
- Then: the graph gives the circle as a path that starts and ends with the same task. A circle through a given task comes
  before one that only lies behind it.
- Source: owner task fanin-1359. Test: `internal/model/wait_graph_test.go`
  (`TestXP_20_a_circle_through_three_projects_is_found_with_its_path`). Mark: NEW.

**XP-21**
- Given: a chain of waits over projects without a circle.
- Then: no circle is reported, until a planned wait closes one; the planned change leaves the graph itself unchanged.
- Source: owner task fanin-1359. Test: `internal/model/wait_graph_test.go`
  (`TestXP_21_a_chain_without_a_circle_gives_nil`). Mark: NEW.

**XP-22**
- Given: a wait on a superseded task.
- Then: the search goes on at the end of its replacements and the path names that end. A loop of replacements is itself a
  circle, and a circle behind more than 64 replacements is still found.
- Source: owner task fanin-1359. Test: `internal/model/wait_graph_test.go`
  (`TestXP_22_a_wait_on_a_superseded_task_is_followed_to_its_replacement`,
  `TestXP_22_a_circle_behind_more_than_64_replacements_is_not_missed`). Mark: NEW.

**XP-22a**
- Given: B in the backlog waits for OLD, NEW waits for B, and OLD is to be replaced by NEW.
- Then: the planned replacement closes the circle NEW -> B -> NEW, which the stored IDs do not show.
- Source: owner task fanin-1359. Test: `internal/model/wait_graph_test.go`
  (`TestXP_22a_a_planned_replace_closes_a_circle_that_the_raw_ids_do_not_show`). Mark: NEW.

**XP-22b**
- Given: tasks of two projects with waits, in the backlog, queued, running, gating, failed, done and canceled.
- Then: the read holds the waits of all but the done and the canceled ones.
- Source: owner task fanin-1359. Test: `internal/store/open_waits_test.go`
  (`TestXP_22b_open_waits_holds_the_waits_of_open_tasks_of_two_projects_and_none_of_final_ones`). Mark: NEW.

**XP-22c**
- Given: an archived canceled task with a replacement, a chain of live replacements behind it, and a retried task that
  still names one.
- Then: the replacements of the archived and the live tasks are read; the retried task stands for itself.
- Source: owner task fanin-1359. Test: `internal/store/open_waits_test.go`
  (`TestXP_22c_replaced_is_read_for_an_archived_task`). Mark: NEW.

**XP-22d**
- Given: an open task of any project whose stored wait list is malformed, or a table that cannot be read.
- Then: the read fails, names the task or the read, and gives no graph.
- Source: owner task fanin-1359. Test: `internal/store/open_waits_test.go`
  (`TestXP_22d_a_malformed_after_ids_of_any_open_task_fails_open_waits_and_names_the_task`,
  `TestXP_22d_an_unreadable_table_fails_open_waits`). Mark: NEW.

**XP-22e**
- Given: `task edit` of a task inside one project.
- Then: a wait on a superseded task whose replacement waits for the edited task is refused with the path. A circle that
  does not contain the edited task refuses nothing.
- Source: owner task fanin-1359. Test: `internal/intake/edit_test.go`
  (`TestEdit/XP-22e_an_edit_checks_the_graph_of_open_waits`). Mark: NEW.
