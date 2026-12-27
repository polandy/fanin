package api

import (
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// Fixtures of the WhyOf cases.
const (
	whyHoldReason = "main is red"
	whyHead       = "abc1234"
	whyTimerKind  = "nudge"
)

var whyT0 = time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)

func whyOfTask(state model.TaskState) model.Task {
	return model.Task{ID: "t1", Project: projAlpha, State: state, UpdatedAt: whyT0}
}

// TestWhyOf covers each reason code of fanin why and its precedence (SCENARIOS BR-12).
func TestWhyOf(t *testing.T) {
	later := whyT0.Add(time.Hour)
	q := &model.OwnerQuestion{Cause: model.StopOther, ID: "q1", TaskID: "t1", AskedAt: later}
	ciHold := model.Hold{ID: "h1", Project: projAlpha, Kind: model.HoldCI, Reason: whyHoldReason, CreatedAt: later}
	mergeHold := model.Hold{ID: "h2", Project: projAlpha, Kind: model.HoldMerge, CreatedAt: later}
	working := model.Run{ID: "r1", TaskID: "t1", State: model.RunWorking, StartedAt: later}
	cases := []struct {
		name  string
		in    WhyInput
		code  WhyCode
		since time.Time
		words []string
	}{
		{"BR-12_terminal_state", WhyInput{Task: whyOfTask(model.TaskDone), Question: q}, WhyTerminal, whyT0,
			[]string{"t1", string(model.TaskDone)}},
		{"BR-12_open_owner_question_beats_a_hold", WhyInput{Task: whyOfTask(model.TaskNeedsOwner), Question: q,
			Holds: []model.Hold{ciHold}}, WhyOwnerQuestion, later, []string{"q1"}},
		{"BR-12_owner_action_on_a_backlog_task", WhyInput{Task: whyOfTask(model.TaskBacklog)}, WhyOwnerAction, whyT0,
			[]string{string(model.TaskBacklog), "promotes it"}},
		{"BR-12_owner_action_on_a_paused_task", WhyInput{Task: whyOfTask(model.TaskPaused)}, WhyOwnerAction, whyT0,
			[]string{string(model.TaskPaused)}},
		{"BR-12_hold_is_named", WhyInput{Task: whyOfTask(model.TaskQueued), Holds: []model.Hold{ciHold}, Paused: true},
			WhyHold, later, []string{"h1", "ci", whyHoldReason}},
		{"BR-12_merge_hold_holds_a_gating_task", WhyInput{Task: whyOfTask(model.TaskGating), Holds: []model.Hold{mergeHold}},
			WhyHold, later, []string{"h2", string(model.HoldMerge)}},
		{"BR-12_merge_hold_does_not_hold_a_queued_task", WhyInput{Task: whyOfTask(model.TaskQueued),
			Holds: []model.Hold{mergeHold}}, WhyReady, whyT0, nil},
		{"BR-12_project_paused", WhyInput{Task: whyOfTask(model.TaskQueued), Paused: true, PausedSince: later,
			Waiting: &model.Waiting{Kind: model.WaitProjectPaused}}, WhyProjectPaused, later, []string{projAlpha, string(model.TaskPaused)}},
		{"BR-12_after_tasks_are_named", WhyInput{Task: whyOfTask(model.TaskQueued), AfterOpen: []model.TaskID{"a2", "a3"},
			Waiting: &model.Waiting{Kind: model.WaitPredecessor, Text: "waits for a2, which is running"}}, WhyAfterTasks, whyT0,
			[]string{"a2, a3", string(model.TaskRunning)}},
		{"BR-12_pr_limit_names_the_pr_and_task", WhyInput{Task: whyOfTask(model.TaskQueued),
			Waiting: &model.Waiting{Kind: model.WaitActivePR, Text: "waits on open PR #7 of a1: one open PR per project"}},
			WhyPRLimit, whyT0, []string{"#7", "a1"}},
		{"BR-12_no_free_slot", WhyInput{Task: whyOfTask(model.TaskQueued),
			Waiting: &model.Waiting{Kind: model.WaitSlotsBusy, Text: "all 2 slots busy: starts when a worker finishes"}},
			WhyNoSlot, whyT0, []string{"slots busy"}},
		{"LD-17_no_host_takes_it", WhyInput{Task: whyOfTask(model.TaskQueued),
			Waiting: &model.Waiting{Kind: model.WaitHostFull, Text: "waits: host A is full (6 of 6 workers), host B is unreachable"}},
			WhyTimer, whyT0, []string{"task t1 waits: host A is full (6 of 6 workers), host B is unreachable."}},
		{"LD-2_a_full_host_names_its_measure_and_what_starts_it", WhyInput{Task: whyOfTask(model.TaskQueued),
			Waiting: &model.Waiting{Kind: model.WaitHostFull, Text: "waits: host A is full (load 3.1 per core, limit 1.0). It starts when host A has room"}},
			WhyTimer, whyT0, []string{"task t1 waits: host A is full (load 3.1 per core, limit 1.0). It starts when host A has room."}},
		{"LD-5_a_host_without_a_reading", WhyInput{Task: whyOfTask(model.TaskQueued),
			Waiting: &model.Waiting{Kind: model.WaitHostFull, Text: "waits: host A has given no load reading for 2 min"}},
			WhyTimer, whyT0, []string{"task t1 waits: host A has given no load reading for 2 min."}},
		{"BR-12_worker_running", WhyInput{Task: whyOfTask(model.TaskRunning), Runs: []model.Run{working}}, WhyWorkerRunning,
			later, []string{"r1", string(model.RunWorking)}},
		{"BR-12_lease_in_flight_names_kind_and_since", WhyInput{Task: whyOfTask(model.TaskPostMerge),
			Leases: []LeaseInFlight{{Kind: model.LeaseMerge, TakenAt: later}}}, WhyLease, later,
			[]string{"merge", "2026-12-10T10:00:00Z"}},
		{"BR-12_gate_waits_for_ci_on_head", WhyInput{Task: whyOfTask(model.TaskGating),
			Verdict: &model.GateVerdict{State: model.VerdictPending, PR: 7, Head: "abc1234def", At: later}}, WhyGate, later,
			[]string{"CI", "#7", whyHead}},
		{"BR-12_gate_waits_for_review_on_green", WhyInput{Task: whyOfTask(model.TaskGating),
			Verdict: &model.GateVerdict{State: model.VerdictGreen, PR: 7, Head: whyHead, At: later}}, WhyGate, later,
			[]string{string(model.PhaseReview), whyHead}},
		{"BR-12_gate_waits_for_go_when_ready", WhyInput{Task: whyOfTask(model.TaskGating),
			Verdict: &model.GateVerdict{State: model.VerdictGreen, Ready: true, PR: 7, Head: whyHead, At: later}}, WhyGate,
			later, []string{"go", "#7"}},
		{"BR-12_gate_waits_for_regate_on_red", WhyInput{Task: whyOfTask(model.TaskGating),
			Verdict: &model.GateVerdict{State: model.VerdictRed, PR: 7, Head: whyHead, At: later}}, WhyGate, later,
			[]string{"re-gate", whyHead}},
		{"CF-7_a_gating_PR_that_conflicts_names_the_conflict", WhyInput{Task: whyOfTask(model.TaskGating),
			Verdict: &model.GateVerdict{State: model.VerdictPending, BaseConflict: true, PR: 7, Head: whyHead, At: later}},
			WhyGate, later, []string{"PR #7", "conflicts with its base", whyHead}},
		{"CF-7_a_worker_on_a_conflict_names_the_conflict", WhyInput{Task: whyOfTask(model.TaskRunning), Runs: []model.Run{working},
			Verdict: &model.GateVerdict{State: model.VerdictRed, BaseConflict: true, PR: 7, Head: whyHead, At: later}},
			WhyWorkerRunning, later, []string{"r1", "PR #7", "conflicts with its base", whyHead}},
		{"BR-12_gate_without_a_verdict", WhyInput{Task: whyOfTask(model.TaskGating)}, WhyGate, whyT0,
			[]string{"first gate read"}},
		{"BR-12_timer_names_the_next_fire_time", WhyInput{Task: whyOfTask(model.TaskRunning),
			Timers: []ArmedTimer{{Kind: whyTimerKind, DueAt: later.Add(time.Hour), CreatedAt: later}}}, WhyTimer, later,
			[]string{whyTimerKind, "2026-12-10T11:00:00Z"}},
		{"BR-12_ready_queued_task", WhyInput{Task: whyOfTask(model.TaskQueued)}, WhyReady, whyT0, []string{"next tick"}},
		{"WD-30_an_undriven_task_names_its_repair_before_a_watchdog_timer", WhyInput{Task: whyOfTask(model.TaskRunning),
			Undriven: &UndrivenFlag{Since: later, Repair: model.RepairTakeReport},
			Timers:   []ArmedTimer{{Kind: whyTimerKind, DueAt: later.Add(time.Hour), CreatedAt: later}}}, WhyUndriven, later,
			[]string{"no driver", "fanin task repair t1", "take the report"}},
		{"DP-25_a_queued_task_waits_for_the_deploy", WhyInput{Task: whyOfTask(model.TaskQueued), Draining: true},
			WhyHold, whyT0, []string{"deploy", "t1"}},
		{"WD-34_a_reported_run_waits_for_the_deploy", WhyInput{Task: whyOfTask(model.TaskRunning), Draining: true,
			Runs: []model.Run{{ID: "r1", State: model.RunReported}}}, WhyHold, whyT0, []string{"deploy", "r1"}},
		{"WD-35_a_verify_in_flight_is_named", WhyInput{Task: whyOfTask(model.TaskRunning), Verifying: true,
			Runs: []model.Run{{ID: "r1", State: model.RunReported}}}, WhyLease, whyT0, []string{"verify", "r1"}},
		{"WD-36_a_slot_wait_names_the_holders", WhyInput{Task: whyOfTask(model.TaskGating),
			SlotHolders: []model.TaskID{"a1", "a2"}, SlotWait: true}, WhyNoSlot, whyT0, []string{"slot", "a1, a2"}},
		{"BR-12_no_driver", WhyInput{Task: whyOfTask(model.TaskRunning)}, WhyNoDriver, whyT0,
			[]string{"no driver", string(model.TaskRunning), "bug"}},
	}
	seen := map[WhyCode]bool{}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := WhyOf(c.in)
			if got.Code != c.code || !got.Since.Equal(c.since) {
				t.Fatalf("WhyOf = %q since %v, want %q since %v (%q)", got.Code, got.Since, c.code, c.since,
					got.Sentence)
			}
			for _, w := range c.words {
				if !strings.Contains(got.Sentence, w) {
					t.Errorf("sentence %q lacks %q", got.Sentence, w)
				}
			}
			// A host wait may add a second sentence on what starts the task.
			hostWait := c.in.Waiting != nil && (c.in.Waiting.Kind == model.WaitHost || c.in.Waiting.Kind == model.WaitHostFull)
			if !hostWait && strings.Contains(strings.TrimSuffix(got.Sentence, "."), ". ") || !strings.HasSuffix(got.Sentence, ".") {
				t.Errorf("sentence %q is not one sentence ending in a period", got.Sentence)
			}
		})
		seen[c.code] = true
	}
	for _, code := range AllWhyCodes {
		if !seen[code] {
			t.Errorf("reason code %q has no case", code)
		}
	}
}

// TestWhyOfMapsEveryWaitKind checks each queued-task wait kind lands on a reason code (SCENARIOS BR-12).
// TestWhyOfSharedConflictReason: series, reserve and clash reds share the reason conflict (see SCENARIOS CF-7, EA-3).
func TestWhyOfSharedConflictReason(t *testing.T) {
	v := &model.GateVerdict{State: model.VerdictRed, Reason: model.ReasonConflict, PR: 7, Head: whyHead, At: whyT0,
		Summary: "RED: the PR adds a series number the task did not reserve"}
	for _, tc := range []struct {
		name string
		in   WhyInput
		word string
	}{
		{"CF-7_a_gating_PR_red_for_a_series_number_does_not_conflict_with_its_base",
			WhyInput{Task: whyOfTask(model.TaskGating), Verdict: v}, "re-gate"},
		{"CF-7_a_worker_on_a_series_number_does_not_resolve_a_base_conflict", WhyInput{Task: whyOfTask(model.TaskRunning),
			Runs: []model.Run{{ID: "r1", TaskID: "t1", State: model.RunWorking}}, Verdict: v}, "its worker drives it"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := WhyOf(tc.in).Sentence
			if strings.Contains(got, "conflicts with its base") || !strings.Contains(got, tc.word) {
				t.Errorf("sentence = %q, want %q and no conflict with the base", got, tc.word)
			}
		})
	}
}

func TestWhyOfMapsEveryWaitKind(t *testing.T) {
	for _, k := range model.AllWaitKinds {
		t.Run("BR-12_"+string(k), func(t *testing.T) {
			got := WhyOf(WhyInput{Task: whyOfTask(model.TaskQueued), Waiting: &model.Waiting{Kind: k, Text: "waits"}})
			if got.Code == WhyReady || got.Code == WhyNoDriver || got.Code == "" {
				t.Errorf("wait kind %q gives %q; map it to the reason that holds the task", k, got.Code)
			}
		})
	}
}

// TestWhyOfBacklogPull: fanin why names the backlog pull on a parked fix and on a pulled task (SCENARIOS CH-125).
func TestWhyOfBacklogPull(t *testing.T) {
	cases := []struct {
		name          string
		in            WhyInput
		code          WhyCode
		pulls, pulled bool
	}{
		{"CH-125_a_parked_fix_the_pull_may_take_names_the_pull", WhyInput{Task: whyOfTask(model.TaskBacklog),
			Pullable: true}, WhyOwnerAction, true, false},
		{"CH-125_a_parked_task_the_pull_leaves_names_only_the_promote", WhyInput{Task: whyOfTask(model.TaskBacklog)},
			WhyOwnerAction, false, false},
		{"CH-125_a_pulled_task_that_is_ready_says_it_was_pulled", WhyInput{Task: whyOfTask(model.TaskQueued),
			Pulled: true}, WhyReady, false, true},
		{"CH-125_a_pulled_task_that_waits_says_it_was_pulled", WhyInput{Task: whyOfTask(model.TaskQueued), Pulled: true,
			Paused: true}, WhyProjectPaused, false, true},
		{"CH-125_a_promoted_task_names_no_pull", WhyInput{Task: whyOfTask(model.TaskQueued)}, WhyReady, false, false},
		{"CH-125_a_pulled_task_that_runs_names_no_pull", WhyInput{Task: whyOfTask(model.TaskRunning), Pulled: true,
			Runs: []model.Run{{ID: "r1", TaskID: "t1", State: model.RunWorking, StartedAt: whyT0}}}, WhyWorkerRunning,
			false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := WhyOf(c.in)
			if got.Code != c.code || !strings.Contains(got.Sentence, "t1") {
				t.Errorf("why = %+v, want code %q naming t1", got, c.code)
			}
			if strings.Contains(got.Sentence, whyPullable) != c.pulls || strings.Contains(got.Sentence, whyPulled) != c.pulled {
				t.Errorf("sentence = %q; names the coming pull: want %t, names the done pull: want %t", got.Sentence,
					c.pulls, c.pulled)
			}
			if c.pulls && !strings.Contains(got.Sentence, "promotes it") {
				t.Errorf("sentence = %q, want the owner's promote beside the pull", got.Sentence)
			}
		})
	}
}
