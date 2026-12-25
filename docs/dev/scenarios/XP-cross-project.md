## Waits between projects

The design of [waits between projects](../spec/cross-project.md), from the tables of its
[concept](../mockups/cross-project/concept.md). The table rows are not scenarios yet and have no `XP-n` ID: the task
that builds a row adds its scenario, with an ID and its test, under "Scenarios".

### Decisions (concept section 4)

| Row | Decision | Test |
|---|---|---|
| D1 | The edge: `<task-id>[@level]`, no project prefix; owner and queue token may add it across projects, the planner not | `task add`: XP-1 to XP-6; the rest not built (tasks 08, 12, 16) |
| D2 | Levels merged, verified, deployed; a level that can never be met is refused | verified at `task add`: XP-3, XP-7; a chain ending archived and canceled: XP-7b; the rest not built (tasks 08, 13, 14, 16) |
| D3 | Cycles are checked over one graph of all projects wherever a wait is written | the graph and `task edit` inside one project: XP-20 to XP-22e; cancel, supersede and `--replaces`: XP-46 to XP-46c; the rest not built (tasks 08, 09) |
| D4 | The scheduler: deployed readiness, start guard, number series, no priority along a wait | not built (tasks 09, 12, 13, 14) |
| D5 | One sentence form for the level a wait shows | XP-10 to XP-14 in the scheduler, XP-19 in the API; the rest not built (tasks 14, 18) |

### When the other side goes wrong (concept section 5)

| Row | Case | Test |
|---|---|---|
| C1 | The task waited for failed: one item, not one per waiter | not built (tasks 06, 07) |
| C2 | Cancelled without a replacement: the wait is dropped | XP-40, XP-43 |
| C3 | Cancelled with its waiters (cascade), in any project | XP-41, XP-43 |
| C4 | Replaced or superseded: the wait moves and keeps its level | XP-42, XP-44 |
| C5 | Superseded by a task of a third project: refused | XP-45 |
| C6 | The task waited for asks the owner: no second question | sentence: XP-10, XP-14; the rest not built (task 25) |
| C7 | Its project is paused | sentence: XP-10, XP-14; the rest not built (task 25) |
| C8 | Merges of its project are stopped | sentence: XP-10, XP-14; the rest not built (task 25) |
| C9 | Done and archived: not archived while a level needs its events | not built (task 10) |
| C10 | Merged, the deploy does not happen: the sentence names it | not built (task 14) |
| C11 | The level deployed can no longer be reached: the owner is asked | not built (task 14) |
| C12 | Its project is removed from the config: the reload is refused | not built (tasks 17, 06) |
| C13 | The waiting task's own project is paused or held: unchanged | XP-12 |
| C14 | The task waited for is in the backlog: the owner is asked | not built (task 06) |
| C15 | No hook can ever pass for the level: refused, later asked | refused at `task add`: XP-7; the rest not built (task 06) |
| C16 | The check after its merge failed | not built (task 06) |
| C17 | A circle in old data | sentence: XP-13; the question not built (task 06) |

### Scenarios

**XP-1**
- Given: `task add --project quill --after fanin-12`.
- Then: a task of quill is queued that waits for fanin-12.
- Source: owner task fanin-1361. Test: `internal/intake/cross_project_test.go`
  (`TestXP_1_a_task_of_quill_is_queued_with_an_after_task_of_fanin`). Mark: NEW.

**XP-2**
- Given: a task of quill that waits for an open task of fanin, next to one without a wait.
- Then: only the second is ready; both are once the task of fanin is done.
- Source: owner task fanin-1361. Test: `internal/intake/cross_project_test.go`
  (`TestXP_2_it_is_not_ready_while_that_task_is_open_and_ready_when_it_is_done`). Mark: NEW.

**XP-3**
- Given: a `@verified` wait on a merged task of another project.
- Then: it starts only after that project's post-merge hook passed.
- Source: owner task fanin-1361. Test: `internal/intake/cross_project_test.go`
  (`TestXP_3_verified_across_projects_waits_for_the_hook_of_the_other_project`). Mark: NEW.

**XP-4**
- Given: a task text that names, after a trigger word, the ID of an open task of another project without the wait.
- Then: the add is refused naming the task, its project and `--after`; a title of another project is no match.
- Source: owner task fanin-1361. Test: `internal/intake/cross_project_test.go`
  (`TestXP_4_a_text_that_names_an_open_task_of_another_project_by_ID_without_the_wait_is_refused`). Mark: NEW.

**XP-5**
- Given: an after ID that no task has.
- Then: the add is refused and nothing is stored.
- Source: owner task fanin-1361. Test: `internal/intake/cross_project_test.go`
  (`TestXP_5_an_unknown_after_ID_is_refused_and_nothing_is_stored`). Mark: NEW.

**XP-6**
- Given: a plan with an after on a task of another project.
- Then: the plan is refused and nothing is queued.
- Source: owner task fanin-1361. Test: `internal/sched/plan_cross_test.go`
  (`TestXP_6_an_approved_plan_still_refuses_another_project`). Mark: NEW.

**XP-7**
- Given: `@verified` on a task of a project without `post_merge_hook`, on an analysis or plan task, or on an archived task, from the same project or another.
- Then: the add is refused and names the plain ID to write; the plain wait is accepted.
- Source: owner task fanin-1361. Test: `internal/intake/cross_project_test.go`
  (`TestXP_7_verified_is_refused_when_it_can_never_be_met`). Mark: NEW.

**XP-7b**
- Given: a wait on an archived canceled task, or on one whose `superseded_by` chain ends in such a task.
- Then: the add is refused at every level and says to drop the wait; a chain that ends in a done task is accepted.
- Source: review of owner task fanin-1361. Test: `internal/intake/cross_project_test.go`
  (`TestXP_7b_a_wait_that_ends_in_an_archived_canceled_task_is_refused`). Mark: NEW.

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

**XP-19**
- Given: a queued task that waits for a task of another project, in each state that task can have.
- Then: the snapshot's `waiting` has the text, class and root the scheduler publishes for the same store.
- Source: owner task fanin-1358. Test: `internal/api/waiting_cross_test.go`
  (`TestXP_19_the_api_sentence_equals_the_schedulers_for_each_state_of_the_other_projects_task`,
  `TestXP_19_a_plain_waiter_keeps_the_hook_outcome_of_a_verified_one`). Mark: NEW.

**XP-19a**
- Given: the waiting task's project has all workers busy.
- Then: a task that waits for another project names that wait; a task without a wait names the busy workers.
- Source: owner task fanin-1358. Test: `internal/api/waiting_cross_test.go`
  (`TestXP_19a_the_waiting_projects_busy_workers_do_not_show_for_a_wait_on_another_project`). Mark: NEW.

**XP-19b**
- Given: a task the snapshot does not hold, waited for directly or by the other project's task, cannot be read.
- Then: the request fails with the store's error.
- Source: owner task fanin-1358. Test: `internal/api/waiting_cross_test.go`
  (`TestXP_19b_an_unreadable_archived_task_fails_the_request_with_the_store_error`). Mark: NEW.

**XP-19c**
- Given: a wait on a task that does not exist, next to a wait on another project's task, or a chain without an end
  behind that other task.
- Then: the request answers, the other wait is explained as usual, and a task with such a chain behind it reads as in
  the queue.
- Source: owner task fanin-1358. Test: `internal/api/waiting_cross_test.go`
  (`TestXP_19c_a_wait_without_an_end_leaves_the_other_waits_explained`,
  `TestXP_19c_a_wait_without_an_end_behind_the_other_projects_task_does_not_fail_the_snapshot`). Mark: NEW.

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

**XP-40**
- Given: a queued task of another project waits for a task that is cancelled without a replacement.
- Then: its wait is dropped, its other waits keep their level, and its activity says `fanin dropped the wait for <id>:
  it was cancelled without a replacement`; the release is one decision of fanind and no question. Several waits
  dropped at once are named together.
- Source: owner task fanin-1360. Test: `internal/owner/cancel_cross_test.go`
  (`TestXP_40_a_cancel_without_a_replacement_drops_the_wait_of_a_task_of_another_project`,
  `TestXP_40_two_waits_dropped_at_once_are_named_together`). Mark: NEW.

**XP-41**
- Given: a cancel with cascade of a task that a task of another project waits for, which a task of a third project
  waits for.
- Then: all three are canceled; a task that waits for none of them stays queued.
- Source: owner task fanin-1360. Test: `internal/owner/cancel_cross_test.go`
  (`TestXP_41_a_cascade_cancels_the_waiter_of_another_project`). Mark: NEW.

**XP-42**
- Given: a cancel with a replacement; tasks of two other projects wait for the task, one at the level verified.
- Then: both wait for the replacement, each at its level, and their activity says `fanin moved the wait from <old> to
  <new>: <old> was replaced`.
- Source: owner task fanin-1360. Test: `internal/owner/cancel_cross_test.go`
  (`TestXP_42_a_replacement_takes_over_the_wait_of_another_project_with_its_level`). Mark: NEW.

**XP-43**
- Given: the effects of a cancel are asked for, without a replacement, with one and with cascade.
- Then: one line counts and names the tasks it reaches, for a cascade all of them; a task of another project is
  followed by its project. Without a waiter there is no line, and nothing changes.
- Source: owner task fanin-1360. Test: `internal/owner/cancel_cross_test.go`
  (`TestXP_43_the_effect_lines_name_the_other_project`). Mark: NEW.

**XP-44**
- Given: a failed task that a task of another project waits for at the level verified is superseded.
- Then: the wait ends at the replacement with its level, and the activity of the waiting task says so.
- Source: owner task fanin-1360. Test: `internal/owner/supersede_cross_test.go`
  (`TestXP_44_a_supersede_moves_the_wait_of_another_project`). Mark: NEW.

**XP-45**
- Given: a cancel or a supersede names a replacement of another project.
- Then: it is refused with `replacement "<id>" belongs to project <a>, not <b>` and nothing changes, also when a task
  of that project waits.
- Source: owner task fanin-1360. Test: `internal/owner/supersede_cross_test.go`
  (`TestXP_45_a_replacement_of_another_project_is_refused`). Mark: NEW.

**XP-46**
- Given: the replacement waits, through tasks of two other projects, for the task it is to replace.
- Then: the cancel and the supersede are refused with the path of the circle, and nothing changes.
- Source: owner task fanin-1360. Test: `internal/owner/supersede_cross_test.go`
  (`TestXP_46_a_replacement_that_would_close_a_circle_through_another_project_is_refused_with_the_path`). Mark: NEW.

**XP-46a**
- Given: as XP-46, but the task between them is in the backlog.
- Then: both are refused with the path.
- Source: owner task fanin-1360. Test: `internal/owner/supersede_cross_test.go`
  (`TestXP_46a_a_replacement_that_closes_a_circle_through_a_backlog_task_is_refused`). Mark: NEW.

**XP-46b**
- Given: `task add --replaces` of a task whose new replacement would wait for it through a task of another project.
- Then: the add is refused with the path and stores no task; without that wait it is stored.
- Source: owner task fanin-1360. Test: `internal/owner/supersede_cross_test.go`
  (`TestXP_46b_task_add_replaces_is_refused_the_same_way_and_stores_no_task`). Mark: NEW.

**XP-46c**
- Given: the replacement waits for a task of another project that is on an older circle; the replacement is not on it.
- Then: the cancel and the supersede are done.
- Source: review of owner task fanin-1360. Test: `internal/owner/supersede_cross_test.go`
  (`TestXP_46c_a_circle_that_only_lies_behind_the_replacement_refuses_nothing`). Mark: NEW.

**XP-47**
- Given: tasks of two other projects have a stuck question on a failed task, which is superseded.
- Then: the question closes in the other project too; it stays on a task that still waits for another failed one.
- Source: owner task fanin-1360. Test: `internal/owner/stranded_cross_test.go`
  (`TestXP_47_stale_stuck_questions_close_in_the_other_project`). Mark: NEW.

**XP-48**
- Given: the wait list or the state of a waiting task of another project cannot be read.
- Then: the cancel, with and without cascade, fails and names that task. The task to cancel is still open and its
  other waiters keep their waits.
- Source: owner task fanin-1360. Test: `internal/owner/stranded_cross_test.go`
  (`TestXP_48_an_unreadable_waiter_in_the_other_project_fails_the_cancel_and_changes_nothing`). Mark: NEW.

**XP-49**
- Given: a failed task that a task of another project waits for, which a task of a third project waits for.
- Then: its stuck question offers `release dependents` with the one direct waiter, and its `cancel` counts both. The
  release drops the wait of the direct waiter only. When a waiter cannot be read, the answer fails and names it, no wait
  is dropped and the question stays open.
- Source: review of owner task fanin-1360. Test: `internal/owner/stranded_cross_test.go`
  (`TestXP_49_the_stuck_question_of_a_failed_task_counts_and_releases_the_waiters_of_other_projects`,
  `TestXP_49_an_unreadable_waiter_of_another_project_releases_nothing`). Mark: NEW.

**XP-50**
- Given: a task of quill waits `<id>@started` for a task of another project, an analysis included.
- Then: it is accepted, waits with the text `after <id> in <project> (waits for its start)`, and starts once that task
  has started.
- Source: owner task fanin-1705. Test: `internal/sched/after_started_test.go`, `internal/intake/after_started_test.go`,
  `internal/model/after_level_test.go`. Mark: NEW.
