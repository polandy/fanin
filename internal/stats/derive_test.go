package stats

import (
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

var base = time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)

const (
	kindReview = "review"
	kindFix    = "fix"
	kindSecure = "secure"
	modelBig   = "big"
	proj       = "alpha"
	tid        = model.TaskID("t1")
	run1       = model.RunID("t1-1")
	run2       = model.RunID("t1-2")
)

func at(min int) time.Time { return base.Add(time.Duration(min) * time.Minute) }

func ev(min int, typ model.EventType, mut func(*model.Event)) model.Event {
	e := model.Event{Type: typ, Project: proj, TaskID: tid, At: at(min)}
	if mut != nil {
		mut(&e)
	}
	return e
}

func state(min int, from, to model.TaskState) model.Event {
	return ev(min, model.EventTaskState, func(e *model.Event) { e.From, e.To = from, to })
}

func nudge(min int, kind string) model.Event {
	return ev(min, model.EventWorkerNudged, func(e *model.Event) {
		e.RunID, e.Attrs = run1, model.Attrs{model.AttrKind: kind}
	})
}

func question(min int, typ model.EventType, class string) model.Event {
	return ev(min, typ, func(e *model.Event) { e.Attrs = model.Attrs{model.AttrKind: class} })
}

func started(min int, run model.RunID) model.Event {
	return ev(min, model.EventRunStarted, func(e *model.Event) { e.RunID = run })
}

func merged(min int) model.Event { return ev(min, model.EventMerged, nil) }

func review(min int, verdict model.ReviewVerdict) model.Event {
	return ev(min, model.EventReviewResult, func(e *model.Event) {
		e.Attrs = model.Attrs{model.AttrVerdict: string(verdict), model.AttrRound: "1", model.AttrHead: "abc"}
	})
}

func usd(v float64) *float64 { return &v }

// TestDeriveTask covers SCENARIOS SF-1 and SF-2.
func TestDeriveTask(t *testing.T) {
	t.Run("SF-1_merged_task_facts", func(t *testing.T) {
		in := Input{
			Task: tid,
			Events: []model.Event{
				ev(0, model.EventTaskCreated, nil),
				started(10, run1),
				state(10, model.TaskQueued, model.TaskRunning),
				state(22, model.TaskRunning, model.TaskGating),
				review(25, model.ReviewNotReady),
				nudge(26, string(model.NudgeKindReview)),
				nudge(30, string(model.NudgeKindFix)),
				nudge(31, string(model.NudgeKindFix)),
				review(40, model.ReviewReady),
				question(41, model.EventQuestionAsked, string(model.QuestionReal)),
				question(41, model.EventQuestionAsked, string(model.QuestionArtefact)),
				question(42, model.EventQuestionAnswered, string(model.QuestionArtefact)),
				question(46, model.EventQuestionAnswered, string(model.QuestionReal)),
				ev(47, model.EventGateVerdict, func(e *model.Event) {
					e.Attrs = model.Attrs{model.AttrVerdict: string(model.VerdictRed), model.AttrReason: string(model.ReasonCIRed)}
				}),
				ev(48, model.EventGateVerdict, func(e *model.Event) {
					e.Attrs = model.Attrs{model.AttrVerdict: string(model.VerdictGreen)}
				}),
				merged(50),
				state(51, model.TaskGating, model.TaskDone),
			},
			Ledger: []LedgerRow{
				{RunID: run1, Phase: model.PhaseImplementation, Model: "m", Count: model.TokenCount{Input: 1000, Output: 100}, USD: usd(0.5)},
				{RunID: run1, Phase: model.PhaseNudge, Model: "m", Count: model.TokenCount{Input: 200}, USD: usd(0.25)},
				{Phase: model.PhaseReview, Model: "m", Count: model.TokenCount{Input: 300}, USD: usd(0.125)},
			},
		}
		got, _ := Derive(in)
		want := TaskFacts{
			TaskID: tid, Project: proj, CreatedAt: at(0), FirstStartedAt: at(10), FirstGatingAt: at(22), FinishedAt: at(50),
			Outcome: OutcomeMerged, Runs: 1,
			Nudges:  map[string]int{kindReview: 1, kindFix: 2},
			Reviews: 2, FirstReview: model.ReviewNotReady,
			RealQuestions: 1, ArtefactQuestions: 1, OwnerWaitSeconds: 5 * 60, RedGates: 1,
			BillableTokens: 1000 + 500 + 200 + 300, NudgeTokens: 200, USDEq: usd(0.875),
			WorkingSeconds: 12 * 60, GatingSeconds: 29 * 60, QueuedSeconds: 10 * 60,
			Version: FactsVersion,
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("task facts (-want +got):\n%s", diff)
		}
	})
	t.Run("SF-2_outcomes", func(t *testing.T) {
		tests := []struct {
			name    string
			evs     []model.Event
			outcome Outcome
			finish  time.Time
		}{
			{"merged", []model.Event{merged(5), state(6, model.TaskGating, model.TaskDone)}, OutcomeMerged, at(5)},
			{"done without merge", []model.Event{state(5, model.TaskRunning, model.TaskDone)}, OutcomeDone, at(5)},
			{"failed task", []model.Event{state(5, model.TaskRunning, model.TaskFailed)}, OutcomeFailed, at(5)},
			{"canceled task", []model.Event{state(5, model.TaskRunning, model.TaskCanceled)}, OutcomeCanceled, at(5)},
			{"open", []model.Event{state(5, model.TaskQueued, model.TaskRunning)}, OutcomeOpen, time.Time{}},
			{"reopened after fail", []model.Event{state(5, model.TaskRunning, model.TaskFailed),
				state(6, model.TaskFailed, model.TaskQueued)}, OutcomeOpen, time.Time{}},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				got, _ := Derive(Input{Task: tid, Events: tc.evs})
				if got.Outcome != tc.outcome || !got.FinishedAt.Equal(tc.finish) {
					t.Errorf("outcome, finished = %q, %v; want %q, %v", got.Outcome, got.FinishedAt, tc.outcome, tc.finish)
				}
			})
		}
	})
	t.Run("SF-2_zero_touch", func(t *testing.T) {
		tests := []struct {
			name string
			evs  []model.Event
			want bool
		}{
			{"clean merge", []model.Event{started(1, run1), merged(5)}, true},
			{"artefact question only", []model.Event{started(1, run1),
				question(2, model.EventQuestionAsked, string(model.QuestionArtefact)), merged(5)}, true},
			{"real question", []model.Event{started(1, run1),
				question(2, model.EventQuestionAsked, string(model.QuestionReal)), merged(5)}, false},
			{"nudged", []model.Event{started(1, run1), nudge(2, string(model.NudgeKindFix)), merged(5)}, false},
			{"two runs", []model.Event{started(1, run1), started(2, run2), merged(5)}, false},
			{"not merged", []model.Event{started(1, run1), state(5, model.TaskRunning, model.TaskFailed)}, false},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				got, _ := Derive(Input{Task: tid, Events: tc.evs})
				if got.ZeroTouch != tc.want {
					t.Errorf("ZeroTouch = %v, want %v", got.ZeroTouch, tc.want)
				}
			})
		}
	})
	t.Run("SF-1_unpriced_row_makes_usd_null", func(t *testing.T) {
		got, _ := Derive(Input{Task: tid, Events: []model.Event{merged(1)}, Ledger: []LedgerRow{
			{Phase: model.PhaseReview, Model: "m", Count: model.TokenCount{Input: 1}, USD: usd(1)},
			{Phase: model.PhaseReview, Model: "x", Count: model.TokenCount{Input: 1}},
		}})
		if got.USDEq != nil {
			t.Errorf("USDEq = %v, want nil", *got.USDEq)
		}
	})
	t.Run("SF-1_same_input_same_facts", func(t *testing.T) {
		in := Input{Task: tid, Events: []model.Event{started(1, run1), nudge(2, kindFix), merged(5)}}
		a, ra := Derive(in)
		b, rb := Derive(in)
		if diff := cmp.Diff([]any{a, ra}, []any{b, rb}); diff != "" {
			t.Errorf("derive twice (-first +second):\n%s", diff)
		}
	})
}

// TestDeriveRuns covers SCENARIOS SF-3.
func TestDeriveRuns(t *testing.T) {
	t.Run("SF-3_run_facts_split_tokens_by_phase", func(t *testing.T) {
		in := Input{
			Task:   tid,
			Events: []model.Event{started(1, run1), started(2, run2)},
			Runs: []RunInfo{
				{ID: run1, Host: "h1", State: model.RunRolledOver, StartedAt: at(1), EndedAt: at(9)},
				{ID: run2, Host: "h2", State: model.RunWorking, StartedAt: at(10)},
			},
			Ledger: []LedgerRow{
				{RunID: run1, Phase: model.PhaseImplementation, Model: "small", Count: model.TokenCount{Input: 100}, USD: usd(1)},
				{RunID: run1, Phase: model.PhaseImplementation, Model: modelBig, Count: model.TokenCount{Input: 900}, USD: usd(2)},
				{RunID: run1, Phase: model.PhaseFix, Model: modelBig, Count: model.TokenCount{Input: 50}, USD: usd(0.5)},
				{RunID: run1, Phase: model.PhaseNudge, Model: modelBig, Count: model.TokenCount{Output: 10}, USD: usd(0.25)},
				{RunID: run2, Phase: model.PhaseImplementation, Model: modelBig, Count: model.TokenCount{Input: 7}},
			},
		}
		_, got := Derive(in)
		want := []RunFacts{
			{RunID: run1, TaskID: tid, Project: proj, Host: "h1", Model: modelBig, StartedAt: at(1), EndedAt: at(9),
				State: model.RunRolledOver, Implementation: 1000, Fix: 50, Nudge: 50, BillableTokens: 1100, USDEq: usd(3.75),
				Version: FactsVersion},
			{RunID: run2, TaskID: tid, Project: proj, Host: "h2", Model: modelBig, StartedAt: at(10), State: model.RunWorking,
				Implementation: 7, BillableTokens: 7, Version: FactsVersion},
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("run facts (-want +got):\n%s", diff)
		}
	})
}

func slotWait(min int) model.Event { return ev(min, model.EventSlotWaitStarted, nil) }

func queueWaiting(min int, kind model.WaitKind) model.Event {
	return ev(min, model.EventQueueWaiting, func(e *model.Event) { e.Attrs = model.Attrs{model.AttrKind: string(kind)} })
}

func runState(min int, run model.RunID, from, to model.RunState) model.Event {
	return ev(min, model.EventRunState, func(e *model.Event) {
		e.RunID, e.Detail, e.Attrs = run, string(from)+" -> "+string(to), model.Attrs{model.AttrRunState: string(to)}
	})
}

func donePR(min int) model.Event {
	return ev(min, model.EventResultReported, func(e *model.Event) { e.RunID, e.Detail = run1, string(model.ResultDonePR) })
}

// TestDeriveTimes: see SCENARIOS SF-29, SF-30. It covers working, gating, slot-wait, queued and PR open seconds per task.
func TestDeriveTimes(t *testing.T) {
	type times struct {
		Working, Gating, Wait, Queued, PROpen int64
		Waits                                 int
	}
	gateReturn := []model.Event{
		ev(0, model.EventTaskCreated, nil),
		started(5, run1),
		state(5, model.TaskQueued, model.TaskRunning),
		donePR(15),
		state(15, model.TaskRunning, model.TaskGating),
	}
	tests := []struct {
		name string
		evs  []model.Event
		want times
	}{
		{"SF-30_never_waits_is_zero", append(slices.Clone(gateReturn), merged(30), state(31, model.TaskGating, model.TaskDone)),
			times{Working: 600, Gating: 16 * 60, Queued: 300, PROpen: 15 * 60}},
		{"SF-30_wait_ends_at_the_return", append(slices.Clone(gateReturn), slotWait(20),
			state(28, model.TaskGating, model.TaskRunning), state(30, model.TaskRunning, model.TaskGating), merged(40)),
			times{Working: 12 * 60, Gating: 13 * 60, Wait: 8 * 60, Queued: 300, PROpen: 25 * 60, Waits: 1}},
		{"SF-29_repeated_event_after_a_restart_counts_once", append(slices.Clone(gateReturn), slotWait(20), slotWait(24),
			state(28, model.TaskGating, model.TaskRunning)),
			times{Working: 600, Gating: 13 * 60, Wait: 8 * 60, Queued: 300, Waits: 1}},
		{"SF-30_wait_ends_by_park", append(slices.Clone(gateReturn), slotWait(20),
			state(26, model.TaskGating, model.TaskNeedsOwner)),
			times{Working: 600, Gating: 11 * 60, Wait: 6 * 60, Queued: 300, Waits: 1}},
		{"SF-30_wait_ends_by_cancel", append(slices.Clone(gateReturn), slotWait(20),
			state(22, model.TaskGating, model.TaskCanceled)),
			times{Working: 600, Gating: 7 * 60, Wait: 2 * 60, Queued: 300, Waits: 1}},
		{"SF-30_two_waits_add_up", append(slices.Clone(gateReturn), slotWait(20),
			state(22, model.TaskGating, model.TaskRunning), state(24, model.TaskRunning, model.TaskGating), slotWait(25),
			state(27, model.TaskGating, model.TaskRunning)),
			times{Working: 12 * 60, Gating: 10 * 60, Wait: 4 * 60, Queued: 300, Waits: 2}},
		{"SF-30_wait_still_open_counts_nothing_yet", append(slices.Clone(gateReturn), slotWait(20)),
			times{Working: 600, Queued: 300, Waits: 1}},
		{"SF-30_event_outside_gating_is_ignored", []model.Event{ev(0, model.EventTaskCreated, nil), slotWait(1),
			started(2, run1), state(2, model.TaskQueued, model.TaskRunning), state(3, model.TaskRunning, model.TaskDone)},
			times{Working: 60, Queued: 120}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := Derive(Input{Task: tid, Events: tc.evs})
			got := times{f.WorkingSeconds, f.GatingSeconds, f.ReturnSlotWaitSeconds, f.QueuedSeconds, f.PROpenSeconds, f.SlotWaits}
			if d := cmp.Diff(tc.want, got); d != "" {
				t.Errorf("times (-want +got):\n%s", d)
			}
		})
	}
}

// TestDeriveQueuedByKind: see SCENARIOS SF-31. It covers queued seconds split by the recorded dominant wait kind.
func TestDeriveQueuedByKind(t *testing.T) {
	tests := []struct {
		name string
		evs  []model.Event
		want map[string]int64
	}{
		{"SF-31_kind_changes_while_queued", []model.Event{ev(0, model.EventTaskCreated, nil),
			queueWaiting(0, model.WaitSlotsBusy), queueWaiting(4, model.WaitPredecessor), queueWaiting(5, model.WaitPredecessor),
			started(9, run1), state(9, model.TaskQueued, model.TaskRunning)},
			map[string]int64{string(model.WaitSlotsBusy): 240, string(model.WaitPredecessor): 300}},
		{"SF-31_kind_carries_over_a_requeue", []model.Event{ev(0, model.EventTaskCreated, nil),
			queueWaiting(0, model.WaitSlotsBusy), state(2, model.TaskQueued, model.TaskRunning),
			state(10, model.TaskRunning, model.TaskQueued), state(13, model.TaskQueued, model.TaskRunning)},
			map[string]int64{string(model.WaitSlotsBusy): 300}},
		{"SF-31_no_record_no_kind", []model.Event{ev(0, model.EventTaskCreated, nil),
			state(2, model.TaskQueued, model.TaskRunning)}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := Derive(Input{Task: tid, Events: tc.evs})
			if d := cmp.Diff(tc.want, f.QueuedByKind); d != "" {
				t.Errorf("queued by kind (-want +got):\n%s", d)
			}
		})
	}
}

// TestDeriveSlotSpans: see SCENARIOS SF-32. It covers a run holds a slot only while model.HoldsSlot says so.
func TestDeriveSlotSpans(t *testing.T) {
	tests := []struct {
		name    string
		fixLane bool
		evs     []model.Event
		runs    []RunInfo
		want    map[model.RunID][]SlotSpan
	}{
		{"SF-32_gating_and_owner_waiting_hold_nothing", false, []model.Event{
			ev(0, model.EventTaskCreated, nil), state(1, model.TaskQueued, model.TaskRunning), started(1, run1),
			runState(2, run1, model.RunStarting, model.RunWorking), state(10, model.TaskRunning, model.TaskGating),
			state(20, model.TaskGating, model.TaskRunning), state(25, model.TaskRunning, model.TaskNeedsOwner),
			state(40, model.TaskNeedsOwner, model.TaskRunning), runState(45, run1, model.RunWorking, model.RunSucceeded),
			state(46, model.TaskRunning, model.TaskGating)},
			[]RunInfo{{ID: run1, StartedAt: at(1), EndedAt: at(45)}},
			map[model.RunID][]SlotSpan{run1: {
				{Class: ClassFresh, Start: at(1), End: at(10)},
				{Class: ClassGateReturn, Start: at(20), End: at(25)},
				{Class: ClassGateReturn, Start: at(40), End: at(45)},
			}}},
		{"SF-32_rolled_over_run_hands_the_slot_to_the_next", false, []model.Event{
			state(1, model.TaskQueued, model.TaskRunning), started(1, run1), started(30, run2),
			runState(31, run1, model.RunWorking, model.RunRolledOver)},
			[]RunInfo{{ID: run1, StartedAt: at(1), EndedAt: at(31)}, {ID: run2, StartedAt: at(30)}},
			map[model.RunID][]SlotSpan{
				run1: {{Class: ClassFresh, Start: at(1), End: at(30)}},
				run2: {{Class: ClassFresh, Start: at(30)}},
			}},
		{"SF-32_fix_lane_task", true, []model.Event{
			state(1, model.TaskQueued, model.TaskRunning), started(1, run1), state(5, model.TaskRunning, model.TaskGating)},
			[]RunInfo{{ID: run1, StartedAt: at(1)}},
			map[model.RunID][]SlotSpan{run1: {{Class: ClassFixLane, Start: at(1), End: at(5)}}}},
		{"SF-32_open_span_closes_at_the_run_end", false, []model.Event{
			state(1, model.TaskQueued, model.TaskRunning), started(1, run1)},
			[]RunInfo{{ID: run1, StartedAt: at(1), EndedAt: at(9)}},
			map[model.RunID][]SlotSpan{run1: {{Class: ClassFresh, Start: at(1), End: at(9)}}}},
		{"SF-32_legacy_run_state_detail_is_read", false, []model.Event{
			state(1, model.TaskQueued, model.TaskRunning), started(1, run1),
			ev(7, model.EventRunState, func(e *model.Event) { e.RunID, e.Detail = run1, "working -> failed" })},
			[]RunInfo{{ID: run1, StartedAt: at(1), EndedAt: at(8)}},
			map[model.RunID][]SlotSpan{run1: {{Class: ClassFresh, Start: at(1), End: at(7)}}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, runs := Derive(Input{Task: tid, Events: tc.evs, Runs: tc.runs, FixLane: tc.fixLane})
			got := map[model.RunID][]SlotSpan{}
			for _, r := range runs {
				if len(r.Spans) > 0 {
					got[r.RunID] = r.Spans
				}
			}
			if d := cmp.Diff(tc.want, got); d != "" {
				t.Errorf("spans (-want +got):\n%s", d)
			}
		})
	}
}

func TestQuestionWaits(t *testing.T) {
	t.Run("OB-22_waits_of_real_questions_only_in_sequence_order", func(t *testing.T) {
		got := QuestionWaits([]model.Event{
			question(0, model.EventQuestionAsked, string(model.QuestionReal)),
			question(1, model.EventQuestionAsked, string(model.QuestionArtefact)),
			question(2, model.EventQuestionAnswered, string(model.QuestionArtefact)),
			question(10, model.EventQuestionAnswered, string(model.QuestionReal)),
			question(11, model.EventQuestionAsked, string(model.QuestionReal)),
		})
		if diff := cmp.Diff([]time.Duration{10 * time.Minute}, got); diff != "" {
			t.Errorf("waits (-want +got):\n%s", diff)
		}
	})
	t.Run("OB-22_an_answer_without_a_question_books_nothing", func(t *testing.T) {
		if got := QuestionWaits([]model.Event{question(3, model.EventQuestionAnswered, string(model.QuestionReal))}); len(got) != 0 {
			t.Errorf("waits = %v, want none", got)
		}
	})
}
