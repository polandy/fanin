# Scheduler files

Every production file of `internal/sched` by group. Main test is `<name>_test.go`, else the first test file that
names the file's first function. A test keeps the rows complete (SCENARIOS QL-46): a new file gets a row in the
group of the file it was split from, else of the code it serves; a removed file loses its row. The five components are described under
"Components (E13)" in [sched-reactor](sched-reactor.md).

## MergeQueue

| File | Purpose | Main test |
| --- | --- | --- |
| `merge_after.go` | Records a merge, lifts its ci hold and runs the hook | - |
| `merge_ci.go` | Judges the checks on a base head and finds active ci holds | `merge_ci_test.go` |
| `merge_decided.go` | Decides a merge anew when the head or the project config changed | `merge_decided_test.go` |
| `merge_held.go` | Held merges: passes the turn past a hold and starts them again after the lift | `merge_queue_test.go` |
| `merge_policy.go` | Applies the go merge policy and binds a go to its head | `merge_policy_test.go` |
| `merge_queue.go` | MergeQueue: serial merge, the owner's go and the CI hold | `merge_queue_test.go` |
| `merge_regate.go` | Reads the gate again under the merge lock before merging | `merge_queue_test.go` |
| `merge_serial.go` | Squash-merges one green PR at a time and cleans up | `merge_serial_test.go` |
| `merge_lock_renew.go` | Keeps the project merge lock alive while a merge holds it | `merge_serial_test.go` |
| `pre_go.go` | Records the ready verdict of a PR, after the pre-go check | `analysis_test.go` |

## GateControl

| File | Purpose | Main test |
| --- | --- | --- |
| `broken_gate.go` | Stops a project on a broken gate and lifts the hold on green | `broken_gate_test.go` |
| `ci_adopt.go` | Opens the ci hold of a red base and adopts an existing fix task | `ci_adopt_test.go` |
| `ci_hold.go` | Arms and fires the re-read timers of ci holds and lifts them | `branch_faults_test.go` |
| `gate_control.go` | GateControl: the gate turn, review and PR-shape follow-ups of gated tasks | `gate_control_test.go` |
| `gate_ungated.go` | Handles a gating task whose runs name no done_pr PR | - |
| `gated.go` | Green PRs that wait for the owner's go, asked once | `step_faults_test.go` |
| `send_back.go` | A gated PR the owner sent back: the worker gets the finding, that head never merges | `gated_back_test.go` |
| `head_retry.go` | Reads a PR head again after transient errors with doubling backoff | `gate_control_test.go` |
| `ready_conflict.go` | Sends a PR that waits for the go and conflicts with its base back to its worker | `ready_conflict_test.go` |
| `regate.go` | Reads the green gate again for a merge job | `gate_control_test.go` |
| `review.go` | Runs the fresh PR review and posts its verdict | `review_test.go` |
| `review_blockers.go` | The blocker ledger of review rounds and its policy | `review_blockers_test.go` |
| `review_nudge.go` | Skips repeated review nudges and waits for a ruling arbiter | - |
| `review_record.go` | Appends review results, findings and blocker rounds in a transaction | - |
| `review_hold.go` | Keeps a review run, a fresh one included, that met the forge rate hold from starting or counting as failed | `review_hold_test.go` |
| `review_decisions.go` | Holds a review start while the PR description misses decisions and sends the worker back once per head (AW-74) | `review_decisions_test.go` |
| `shape_pr.go` | Ends or gates a running PR task by its reported result | `shape_pr_test.go` |
| `shape_pr_read.go` | Hands the gate the head already read and counts nudges | `loopfacts_test.go` |
| `shape_pr_red.go` | Answers a red gate with a review, fix, conflict or verify nudge | - |
| `unmoved_head.go` | Answers a `done_pr` on a head that is still red, then asks the owner | `unmoved_head_test.go` |

## Timers

| File | Purpose | Main test |
| --- | --- | --- |
| `fix_waiters.go` | Moves on the tasks that waited for a merged fix task | `merge_guard_test.go` |
| `liveness.go` | Alarms when no queued task of a running project can start | `liveness_test.go` |
| `nudge.go` | Marks a run stalled and climbs the stall ladder | - |
| `nudge_record.go` | Records a sent nudge and moves its run's task | - |
| `runaway.go` | Detects runs that keep asking or blocking on the same lead | `runaway_test.go` |
| `stalled.go` | Raises projects with ready tasks but no worker and no event | `stalled_test.go` |
| `timeout.go` | Ends or hands over a run without heartbeat or result | - |
| `timer.go` | Fires due timers and rearms them in one transaction | `timer_test.go` |
| `timer_fire.go` | Helpers of firing run timers: ended runs, quota and recent activity | - |
| `timers.go` | Timers: per-run timers, nudges, stall and liveness alarms, fix waiters | `timers_test.go` |

## Reconciler

| File | Purpose | Main test |
| --- | --- | --- |
| `driver.go` | Names what drives an open task, or nothing | `queue_wait_cross_test.go` |
| `lease.go` | Takes and ends the store leases of background activities | `lease_test.go` |
| `progress.go` | The reconcile pass that repairs open tasks without a driver | `progress_test.go` |
| `reconcile_defer.go` | Defers a reconcile pass while store events are unread | `reconcile_defer_test.go` |
| `reconciler.go` | Reconciler: reconcile pass, restart, resume, stuck questions and leases | `reconciler_test.go` |
| `repairs.go` | Counts repeated repairs and decides to repair, wait or escalate | `invariant_test.go` |
| `restart.go` | Restores loop state and resumes open tasks by their stored phase | `restart_test.go` |
| `restart_hook.go` | Ends a merged task whose post-merge hook a stop interrupted | `branch_faults_test.go` |
| `restart_result.go` | Takes again results and head reads that a stop cut off | `restartfacts_test.go` |
| `resume.go` | Observes live runs again after a start and requeues unstarted ones | `resume_test.go` |
| `stuck.go` | Asks the owner about stopped or stranded tasks, closing stale questions | `stuck_test.go` |

## Admission

| File | Purpose | Main test |
| --- | --- | --- |
| `admission.go` | Admission: the dispatch component with slots, fix lane, pileup and holds | `admission_test.go` |
| `backlog_pull.go` | Queues one parked fix from the backlog for a free slot that no queued task takes | `backlog_pull_test.go` |
| `busy.go` | Says why a run without a heartbeat is still busy | `busy_test.go` |
| `dispatch.go` | Fills the free slots of every project with ready tasks | `dispatch_test.go` |
| `dispatch_hold.go` | The holds and pending pause that keep a fresh worker from a task | `admission_test.go` |
| `dispatch_offer.go` | Dispatch over every project; while the load can hold a start, one start at a time by the offer order | `load_hold_test.go` |
| `dispatch_spawn.go` | Writes the next run of a task and builds its run spec | - |
| `owner_wait.go` | Says whether a holder waits for the owner, from its state, verdict and open go question | `owner_wait_test.go` |
| `parked.go` | Watches parked PRs and asks or closes the park questions | `branch_faults_test.go` |
| `parked_wait.go` | Names what a parked fix-lane task waits for | `parked_once_test.go` |
| `pickfallback.go` | Records a model pick made because the todo did not parse | `admission_test.go` |
| `pileup.go` | Counts open PRs and records why each one is parked | `pileup_test.go` |
| `place.go` | Asks the placement for the host of a start, before its pick and before its run, and lets the load keeper see it | `place_test.go`, `place_watch_test.go` |
| `place_fit.go` | Says whether a host has the needed labels, passed the project's `host_check` and serves the kind's endpoint | `place_fit_test.go`, `place_endpoint_test.go` |
| `place_spread.go` | Finds the allowed hosts of a new task and chooses one by load, else by live workers | `place_spread_test.go`, `place_fit_test.go` |
| `place_why.go` | Words why no host takes a ready task | `place_fit_test.go`, `place_endpoint_test.go` |
| `slot_wait.go` | Makes a gate return wait for a free slot | `branch_faults_test.go` |
| `slots.go` | Counts the slots that live runs and pickers hold | `admission_test.go` |
| `stack.go` | Starts a chained task on the PR branch of its gating predecessor: the ready pick, the relation, the prompt rules | `stack_test.go` |
| `start_picked.go` | The tasks a pick may choose, and the start of the picked one | - |

## Reactor

| File | Purpose | Main test |
| --- | --- | --- |
| `attrs.go` | Reason and cause attributes of nudges and red gate verdicts | `attrs_test.go` |
| `budget_hold.go` | Says when a state budget stands still (a drain, a verify, a slot wait) and records the verify hold | `state_budget_hold_test.go` |
| `deploy_drain.go` | Reads the deploy drain and ends it at its deadline | `deploy_drain_test.go` |
| `deps.go` | The scheduler's collaborators and the package errors | - |
| `deps_check.go` | Checks required dependencies and fills optional ones with no-ops | `deps_check_test.go` |
| `drain.go` | Refuses new background work while fanind drains | `drain_test.go` |
| `drain_wall.go` | The quota, drain and answer time a run's `worker_max_wall` leaves out | `wall_test.go`, `wall_asked_test.go` |
| `events.go` | Reads new store events after each project's cursor and applies them | `events_test.go` |
| `event_cursors.go` | Stores the project event cursors that moved since the last write | `events_test.go` |
| `host.go` | The loop state accessors the components reach the scheduler through | `merge_queue_test.go` |
| `live_runs.go` | Cancels a task's live runs so it never has two | - |
| `lookup.go` | Looks up projects, worker handles and the scheduler's own timer kinds | `admission_test.go` |
| `loop_compare.go` | Compares stored loop states to find those that changed | - |
| `loop_state.go` | Writes changed loop state in the transaction of its transition | `restart_fail_test.go` |
| `milestones.go` | Advances the projects' open milestones | - |
| `note_send.go` | Sends a note and records whether it was delivered | `analysis_file_test.go` |
| `phase.go` | Derives a task's phase from its state, loop state and leases | `phase_test.go` |
| `post.go` | Hands functions to the loop goroutine and counts background work; takes the waiting ones in one turn | `post_test.go` |
| `reconfigure.go` | Swaps in a new config on the loop, or refuses it | `reconfigure_test.go` |
| `restart_phase.go` | What a restart does next for each stored task phase | - |
| `retention.go` | Prunes old telemetry and events and maintains the storage | - |
| `sched.go` | Scheduler, the reactor: construction and the run loop | `admission_test.go` |
| `start_now.go` | Starts start now tasks ahead of the ordinary dispatch | `admission_test.go` |
| `step.go` | One loop step: read events, fire timers, fill slots | `step_test.go` |
| `suppressed.go` | Raises the event-rate alarm of a suppressed event type | `suppressed_test.go` |
| `timer_order.go` | Sorts due timers into a fixed firing order | `timer_order_test.go` |
| `timings.go` | Observes loop step, CI wait and merge durations | `timings_test.go` |
| `view.go` | One read of a project's tasks and runs shared by a step | `admission_test.go` |
| `wake.go` | Wakes the loop at the next timer, reconcile pass or retry | `wake_test.go` |

## Watching a run

| File | Purpose | Main test |
| --- | --- | --- |
| `activity.go` | The newest sign of work of a run, and progress for spared stalls | - |
| `after_scan.go` | After the silent-stop scan: secure unpushed commits, resume or ask | - |
| `auto_resume.go` | Resumes a task once by itself after an unreachable worker | `auto_resume_test.go` |
| `budget.go` | Checks run budgets and hands over or pauses a spent run | `budget_test.go` |
| `nudge_failed.go` | Fails, requeues or hands over a run whose nudge was lost | - |
| `observe.go` | Watches a worker's status and backs off when observation fails | `observe_test.go` |
| `stall_resume.go` | Reads a stalled run's worktree before an automatic resume | `stall_resume_test.go` |
| `state_budget.go` | Decides the budget phase of a task in its state | `state_budget_test.go` |
| `state_budget_ask.go` | Records an exceeded state budget and notes it to the owner | `state_budget_test.go` |
| `state_budget_chain.go` | Resolves what a blocked queued task waits on and whom its change concerns, for its state budget | `state_budget_chain_test.go` |
| `state_budget_pass.go` | Arms state budgets again as progress events arrive | `blocker_accept_test.go` |
| `unsent.go` | Presses Enter on fanin text left in a worker's input box | `unsent_test.go` |
| `wall_stop.go` | Saves a paused run's work before asking the stuck question | `wall_stop_test.go` |
| `watch.go` | Tracks each live run's worker, its start and failed spawns | `base_watch_test.go` |

## Spawn

| File | Purpose | Main test |
| --- | --- | --- |
| `adopt_head.go` | Records the PR's head as the run's and task's branch | - |
| `adopt_tree.go` | Moves a spawn to the clean worktree that already has its branch | `worktree_test.go` |
| `agentname.go` | The agent name of a task's run, shortened when herdr would refuse it | `agentname_test.go` |
| `basefeed.go` | Makes the base and branches current in a remote project's clone | `basefeed_test.go` |
| `edit_guard.go` | Refuses a spawn when the task was edited since it was read | - |
| `files.go` | Writes a run's MCP config and settings and marks closed workers | `files_test.go` |
| `files_rules.go` | Adds the repository's deny and ask rules to the settings of an endpoint run (MC-23) | `files_rules_test.go` |
| `host_gate.go` | Holds spawns, handovers and nudges while a worker host is down | `host_gate_test.go` |
| `maintainenv.go` | Runs a project's maintain setup command in a run's worktree | `maintainenv_test.go` |
| `modelchoice.go` | Applies the project's model rules to a task | - |
| `skills_remote.go` | A worker host's runner and files for remote runs | - |
| `spawn_network.go` | Retries a spawn that failed on a network outage with backoff | `spawn_network_test.go` |
| `treepath.go` | Resolves a task's worktree path, preferring the registered one | `treepath_test.go` |

## Handover

| File | Purpose | Main test |
| --- | --- | --- |
| `branch_missing.go` | Starts a queued task afresh when origin lacks its continued branch | `branch_missing_test.go` |
| `branchwork.go` | Saves a spent run's work and reads its branch for the handover | `branchwork_test.go` |
| `branchwork_base.go` | Reads the merge base of a worktree's branch and the base branch | `branchwork_base_argv_test.go` |
| `continuation.go` | Reads whether a queued task continues its last run | `eventsguard_test.go` |
| `handover.go` | Hands a spent run over to a fresh one and launches a run | `handover_facts_test.go` |
| `run_skills.go` | Provisions the skills a run's labels call for and clears old in-worktree copies | - |
| `handover_facts.go` | Saves uncommitted work and reads branch facts for the handover | `handover_facts_test.go` |
| `handover_answers.go` | Lists the owner's answers to earlier worker questions for the handover | `handover_answers_test.go` |
| `handover_opts.go` | Options of a handover: upgrade model, open items and counters | - |
| `handover_launch.go` | Writes a run's files in its start mode and starts its worker in the background | `dispatch_spawn_permission_test.go` |
| `keep_work.go` | Marks a stuck question to resume when there is work to keep | `keep_work_test.go` |
| `salvage.go` | Pushes the work of a cancelled task's worktree to wip and holds its replacement until then | `replace_keep_test.go` |

## Results

| File | Purpose | Main test |
| --- | --- | --- |
| `analysis_file.go` | Ends an analysis that reported a result file once fanind holds it | `analysis_file_test.go` |
| `deliver.go` | Accepts a worker's push of its run and reads the worktree head | `deliver_test.go` |
| `deliver_branch.go` | Delivers a fanin_push branch to origin and opens its PR | `deliver_branch_test.go` |
| `deliver_lfs.go` | Brings the Git LFS objects of a remote branch's new commits to origin before its push | `deliver_lfs_test.go` |
| `deliver_text.go` | Sets the text a fanin_push gives on the open PR and keeps fanind's own lines | `deliver_text_test.go` |
| `late_pr.go` | Takes a PR reported after its task moved to needs_owner | `loopfacts_test.go` |
| `late_result.go` | Decides whether a late result is dropped, adopted or kept | `late_result_test.go` |
| `nothing_subject.go` | Checks whether a nothing reason is off the task's subject | - |
| `open_pushed.go` | Opens the PR of a branch a Gitea worker pushed | `open_pushed_test.go` |
| `pushed_report.go` | Nudges a pushed report without a PR, else blocks it | - |
| `report_push.go` | Tracks the head origin should have after a worker's push | `report_push_test.go` |
| `shape_analysis.go` | Ends analysis tasks by their result and declares the gate states | - |
| `shape_blocked.go` | Applies the policy of a blocked result's reason class | `analysis_test.go` |
| `verify_red.go` | Records the suspect test of a red outside the diff and nudges, parks or pauses the task | `fix_wait_test.go` |
| `shape_head.go` | Checks whether a reported PR's head may be gated for the run | - |
| `shape_oc.go` | Delivers an opencode branch as a PR with its body | `shape_oc_test.go` |
| `shape_plan.go` | Runs the planner for plan tasks and follows their revisions | - |
| `shape_pushed.go` | Sends a worker that opens its own PR back after pushing | - |
| `stored_result.go` | Takes a stored result that no result event delivered | `stored_result_test.go` |
| `unpushed.go` | Lists the commits of a branch that no remote has | `unpushed_test.go` |

## Gate reads

| File | Purpose | Main test |
| --- | --- | --- |
| `catchup.go` | Merges the base into a behind branch before its review | - |
| `ci.go` | Keeps the gate's last PR read so its checks are stored | `ci_test.go` |
| `cold_wait.go` | Hands a run over on a gate red when its cache is cold | `cold_wait_test.go` |
| `gate_phase.go` | Records what each gate read saw and the phase it gives | `gate_phase_test.go` |
| `gate_refuse.go` | Asks the owner when a gating task has no stored PR | - |
| `head_carry.go` | Keeps a fresh run at work on a head it did not push and tracks the steps of a head's turn | `head_carry_test.go` |
| `head_gate.go` | Tracks PR heads and gates again when a push moves one | `head_gate_test.go` |
| `head_gating.go` | Sends a head pushed on a carried gate through hygiene and scope before any gate or merge; records fanind's own base merges and gates one in place once hygiene and scope passed on it | `head_gating_test.go`, `merge_turn_keep_test.go` |
| `forge_outage.go` | Waits out a forge network failure of a review, verify or catch-up without counting an attempt | `forge_outage_test.go` |
| `hygiene.go` | Repairs title and behind-base state of a reported PR head | `hygiene_test.go` |
| `hygiene_tree.go` | Defers PR hygiene while a worker works in the worktree, else asks the owner once | `hygiene_tree_test.go` |
| `hygiene_outage.go` | Keeps a task gating when PR hygiene meets a forge network failure | - |
| `ci_cancel.go` | Cancels the CI runs of a head its review sent back and reruns them when that head turns out ready | `ci_cancel_test.go`, `ci_cancel_heads_test.go`, `ci_cancel_faults_test.go` |
| `outage.go` | Holds merges on a forge CI outage and polls its status | `outage_test.go` |
| `quality.go` | Records review verdicts and red CI runs in the quality record | - |
| `rate_hold.go` | Holds a forge account's calls after a rate limit | `rate_hold_test.go` |
| `forge_defer.go` | Defers a step that failed on a forge rate limit and starts it again | `forge_defer_test.go`, `rate_limit_test.go` |
| `reader_forward.go` | Forwards optional forge calls, failing closed when one is missing | `reader_forward_test.go` |
| `token_scope.go` | Warns when the forge token lacks the workflow scope | `token_scope_test.go` |

## Review

| File | Purpose | Main test |
| --- | --- | --- |
| `arbiter.go` | A fresh agent rules on the blockers of a stuck or disputed review | `arbiter_test.go` |
| `blocker_accept.go` | Ends a blocker park when the owner answered the blocker question | `blocker_accept_test.go` |
| `go_review.go` | Starts the verify or review a go's re-gate found missing | `go_review_test.go` |
| `review_fresh.go` | Rechecks review facts and holds tasks while a fresh review runs | `review_fresh_test.go` |
| `review_pause.go` | Pauses a run on a review verdict after saving its work | `review_pause_test.go` |
| `review_result.go` | Writes the review result file that survives a restart | `gate_control_test.go` |

## Red CI

| File | Purpose | Main test |
| --- | --- | --- |
| `base_watch.go` | Re-reads the base branch on a timer to notice it turning red | `base_watch_test.go` |
| `breaker.go` | The cause key of failed checks, for the red-cause breaker | `breaker_test.go` |
| `ci_log.go` | Reads the failed CI log of a verdict once, off the loop, and keeps its digest | `ci_log_test.go` |
| `ci_green.go` | Lifts a ci hold on a green base head, never an older one | `ci_green_test.go` |
| `ci_renew.go` | Gives a ci hold its own fix task when the adopted one ended or turned red | `ci_renew_test.go` |
| `ci_hold_set.go` | Opens a ci hold with its fix task in one transaction | `lane_dedupe_test.go` |
| `diagnosis.go` | Hands a red run once to a fresh run on the upgrade model | `diagnosis_test.go` |
| `effort.go` | The effort step a nudge adds to its prompt | `effort_test.go` |
| `env_broken.go` | Compares env_broken causes and requeues once after a daemon restart | - |
| `fix_block.go` | Marks red open PRs and records fix lane events | `fix_block_test.go` |
| `fix_wait.go` | Parks a task behind the open fix task of its red key | `fix_wait_test.go` |
| `hints.go` | Digests failed CI logs for fix nudges and fix tasks | `base_watch_test.go` |
| `hold_park.go` | Parks a red PR behind the project's ci hold naming its checks | `hold_park_test.go` |
| `main_tests.go` | Reads which tests pass on the base branch head | `main_tests_test.go` |
| `nondeterministic_red.go` | Parks a CI red of tests that passed elsewhere behind a fix | `nondeterministic_red_test.go` |
| `own_red.go` | Sends a worker back to fix a red its own PR caused | `own_red_test.go` |
| `red_failures.go` | Asks the owner about a repeated red with its CI log digest | `red_failures_test.go` |
| `repeat_red.go` | Handles a red that an earlier run already got on that head | `repeat_red_test.go` |
| `shared_red.go` | Opens a branches ci hold when open PRs share one red cause | `shared_red_test.go` |
| `sticky_red.go` | Keeps a head red once CI was red on it | `sticky_red_test.go` |
| `triage.go` | Runs one triage before a red ends in a failure handover | `triage_test.go` |

## Merge

| File | Purpose | Main test |
| --- | --- | --- |
| `base_sync.go` | Backstops before a merge: clash and a head behind the base | - |
| `bot_hold.go` | Switches a project's bot PR auto-merge according to its holds | `bot_hold_test.go` |
| `carry_go.go` | Carries the owner's go across fanind's own pure base merges or ends it | `go_carry_test.go` |
| `gate_blocked.go` | Stops a merge while the worker's blocked report stands | `merge_guard_test.go` |
| `go_current.go` | Catches a PR up with the base before its go is asked | `go_carry_test.go` |
| `merge_admit.go` | Records the admission of a fix lane merge past a ci hold | - |
| `merge_conflict.go` | Answers an unmergeable PR with a conflict run or the owner | `merge_conflict_test.go` |
| `merge_diff.go` | Adds the diff size of a merged PR to its merged event | `merge_diff_test.go` |
| `merge_job.go` | One merge attempt of a gating task after the owner's go | `carry_go_test.go` |
| `merge_retry.go` | Retries a pre-go check or merge that ended in store errors | `merge_retry_test.go` |
| `mockup.go` | Asks the owner to approve a run's mockup before the merge | `mockup_test.go` |
| `moved_rounds.go` | Counts merges refused for a moved head and asks the owner | `moved_rounds_test.go` |
| `own_sync.go` | Remembers a requested base sync and whether the head followed | `own_sync_test.go` |
| `own_repo.go` | fanind's own bare repos: judges a merge commit, predicts a squash tree, pushes fanind's own refs | `own_repo_test.go`, `branchwork_test.go`, `realgit/` |
| `pure_merge.go` | Checks that a merge commit holds only a clean merge of the base | `pure_merge_test.go` |
| `release_hold.go` | Arms hold timers and lifts release holds whose PR is merged or closed | `release_hold_test.go` |

## Clash and lanes

| File | Purpose | Main test |
| --- | --- | --- |
| `clash.go` | Clash checks between open PRs and the wait texts of gapless series | `clash_test.go` |
| `clash_hold.go` | Holds a report while its branch still carries a recorded clash | `clash_hold_test.go` |
| `clash_red.go` | Answers a clash red with a clash nudge instead of a fix round | `clash_red_test.go` |
| `clash_wait.go` | Parks the yielding task of a gapless series and resumes it | `clash_test.go` |
| `lane_dup.go` | Settles duplicates of a fix lane task and tells its worker | `lane_dedupe_test.go` |
| `lane_invariant.go` | Checks the waits-for graph for cycles and stale lane slots | `lane_invariant_test.go` |
| `overlap.go` | Reads changed files of active PRs for the overlap ranking | `overlap_test.go` |
| `reserve.go` | Sets lessons, shared paths and numbered series on prompt variables | `reserve_test.go` |
| `reserve_wait.go` | Parks a task behind holders of lower numbers of a gapless series | `reserve_wait_test.go` |
| `reserve_gap.go` | Sends a worker to merge its base when its branch lacks the number below its own | `reserve_gap_test.go` |

## Scope

| File | Purpose | Main test |
| --- | --- | --- |
| `scope.go` | Posts fanin/scope on a head and records implied files | `scope_test.go` |
| `scope_companion.go` | Reads companion facts and a branch's changed files, then weighs a widening again | `scope_companion_test.go` |
| `scope_hint.go` | Goes on with files outside a scope that is only a hint and closes its open questions | `scope_hint_test.go`, `scope_hint_floor_test.go` |
| `scope_holder.go` | Reads what the branches of the other started tasks changed, once their PRs are proven on them | `scope_holder_test.go` |
| `scope_replace.go` | Replaces a task for requested files its run already changed | `scope_replace_test.go` |
| `scope_resume.go` | Adopts late results of a reported run, resuming its task | `scope_resume_test.go` |
| `scope_shared.go` | Leaves tightened shared paths out of the files outside scope | `scope_shared_test.go` |
| `scope_widen.go` | Weighs requests to widen a task's allowed paths | `scope_widen_test.go` |

## Owner

| File | Purpose | Main test |
| --- | --- | --- |
| `ask_retryable.go` | Asks the owner after a failed read, marking a transient cause | `ask_retryable_test.go` |
| `auto_answer.go` | Answers stuck questions after their grace period where the policy allows | `auto_answer_test.go` |
| `owner.go` | Delivers owner answers into the question's run | `owner_test.go` |
| `pause_expiry.go` | Resumes projects whose pause reached its deadline | `pause_expiry_test.go` |
| `pause_lane.go` | Consumes pauses and lets a paused project run one fix lane task | `pause_lane_test.go` |

## Quota and queue view

| File | Purpose | Main test |
| --- | --- | --- |
| `queue_view.go` | Publishes each project's queue and the usage board for the API | `queue_view_test.go` |
| `queue_wait.go` | Records why each queued task is waiting | `queue_wait_test.go` |
| `quota.go` | Holds runs and nudges while the model quota is exhausted | `quota_test.go` |
| `quota_plan.go` | Reads each worker kind's usage windows by command | `quota_plan_test.go` |
| `usage.go` | Books a headless run's tokens in the ledger | - |
| `usage_view.go` | Keeps the last usage reading of each kind for stats | `usage_view_test.go` |

## End of a task

| File | Purpose | Main test |
| --- | --- | --- |
| `cancel.go` | Drops loop state and closes panes of cancelled or resumed tasks | `cancel_test.go` |
| `reap.go` | Closes live workers of ended runs and tasks | `reap_test.go` |
| `reap_pass.go` | Runs one reaper pass off the loop: claims, checks again, growing pauses | `reap_pass_test.go` |
| `reaper.go` | Registers run resources and removes them through the worktree maker, on the host each is on | `reaper_test.go`, `reaper_remote_test.go` |
| `remover.go` | Removes one registered resource outside the reaper's pass | `remover_test.go` |
| `run_temp.go` | Creates, lists and removes the temp directories of runs | `run_temp_test.go` |
| `sweep_trees.go` | Removes worktree directories of done or canceled tasks | `sweep_trees_test.go` |
| `task_host.go` | Answers which host a task and a worktree are on | `task_host_test.go` |
| `sweep_wip.go` | Deletes the wip branches of ended tasks | `sweep_wip_test.go` |

## Learning

| File | Purpose | Main test |
| --- | --- | --- |
| `learn.go` | The lessons memory block of prompts and lessons from merged PRs | `learn_test.go` |
| `learn_count.go` | Picks the cause the learn trigger queues and loads its evidence | `learn_limits_test.go` |
| `learn_curate.go` | Queues curate tasks and folds the lessons they drop | `learn_curate_test.go` |
| `learn_eval.go` | Judges merged learn fixes and lessons once their window passed | `learn_eval_test.go` |
| `learn_limit.go` | Checks the learn limits and the breaker and sends their notes | `learn_limits_test.go` |
| `learn_task.go` | Evaluates the learn trigger after red verdicts and owner interventions | `learn_task_test.go` |
| `lesson.go` | The hot prose lessons block of a worker prompt | `lesson_test.go` |
| `lesson_eval.go` | Judges merged check tasks and queues one follow-up if ineffective | `lesson_eval_test.go` |
| `lessons.go` | The checklist of a project's red causes for worker prompts | `lessons_test.go` |

## Verify

| File | Purpose | Main test |
| --- | --- | --- |
| `verify.go` | Runs the PR verify skill and posts its verdict | `verify_test.go` |
