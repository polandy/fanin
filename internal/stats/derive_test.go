package stats

import (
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
