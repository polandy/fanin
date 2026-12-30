package sched

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// attrs is the attrs of each event of type typ on task id, oldest first.
func (h *harness) eventsOf(id model.TaskID, typ model.EventType) []model.Event {
	h.t.Helper()
	evs, err := h.st.Events(h.t.Context(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	var out []model.Event
	for _, ev := range evs {
		if ev.Type == typ {
			out = append(out, ev)
		}
	}
	return out
}

func (h *harness) attrs(id model.TaskID, typ model.EventType) []model.Attrs {
	h.t.Helper()
	evs, err := h.st.Events(h.t.Context(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	var out []model.Attrs
	for _, ev := range evs {
		if ev.Type == typ {
			out = append(out, ev.Attrs)
		}
	}
	return out
}

// attrsWith waits until task id has an event of type typ whose attrs carry key=value and returns all its attrs.
func (h *harness) attrsWith(id model.TaskID, typ model.EventType, key, value string) []model.Attrs {
	h.t.Helper()
	h.until(func() bool {
		for _, a := range h.attrs(id, typ) {
			if a[key] == value {
				return true
			}
		}
		return false
	})
	return h.attrs(id, typ)
}

func TestGateVerdictAttrs(t *testing.T) {
	parallel(t)
	green := model.Attrs{model.AttrVerdict: string(model.VerdictGreen)}
	for _, tc := range []struct {
		name   string
		pr     forge.PR
		reason model.GateReason
		cause  model.RedCause
		nudge  model.NudgeKind
	}{
		{"EA-3_RC-1_red_CI_is_a_red_verdict_with_reason_ci_red_and_a_fix_nudge", redPR(), model.ReasonCIRed,
			model.RedOther, model.NudgeKindFix},
		{"EA-3_RC-1_a_conflict_is_a_red_verdict_with_reason_conflict_and_a_conflict_nudge", conflictPR(),
			model.ReasonConflict, model.RedConflict, model.NudgeKindConflict},
		{"EA-3_RC-1_a_red_review_is_a_red_verdict_with_reason_review_not_ready_and_a_review_nudge", reviewRedPR(),
			model.ReasonReviewNotReady, model.RedReview, model.NudgeKindReview},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := prRig(t, mergeConfig(), tc.pr)
			r.start()
			run := r.startPR("a1", "")
			r.redRound(run, 1)
			want := model.Attrs{model.AttrVerdict: string(model.VerdictRed), model.AttrReason: string(tc.reason),
				model.AttrRedCause: string(tc.cause)}
			wantAttrsSubset(t, want, r.attrs("a1", model.EventGateVerdict))
			wantNudge := []model.Attrs{{model.AttrKind: string(tc.nudge)}}
			if diff := cmp.Diff(wantNudge, r.attrs("a1", model.EventWorkerNudged)); diff != "" {
				t.Errorf("worker_nudged attrs (-want +got):\n%s", diff)
			}
		})
	}

	t.Run("EA-3_a_green_PR_is_a_green_verdict_without_a_reason", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		wantAttrsSubset(t, green, r.attrs("a1", model.EventGateVerdict))
	})
}

func TestReviewResultAttrs(t *testing.T) {
	parallel(t)
	t.Run("EA-4_a_posted_review_is_a_review_result_with_verdict_round_and_head", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), noReviewPR(headPushed), greenAt(headPushed))
		rv.verdict = model.ReviewNotReady
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		want := []model.Attrs{
			{model.AttrVerdict: string(model.ReviewNotReady), model.AttrRound: "1", model.AttrHead: headFirst},
			{model.AttrVerdict: string(model.ReviewNotReady), model.AttrRound: "2", model.AttrHead: headPushed},
		}
		if diff := cmp.Diff(want, r.attrs("a1", model.EventReviewResult)); diff != "" {
			t.Errorf("review_result attrs (-want +got):\n%s", diff)
		}
	})

	t.Run("OC-88_a_posted_review_records_what_it_read", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
		rv.reading = ReviewReading{Kind: model.ReviewNewPart, Earlier: headPushed, Decisions: "k1", Base: baseMain,
			MergeBase: headPushed}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		want := []model.Attrs{{model.AttrVerdict: string(model.ReviewReady), model.AttrRound: "1",
			model.AttrHead: headFirst, model.AttrReviewKind: string(model.ReviewNewPart),
			model.AttrEarlierHead: headPushed, model.AttrDecisionsKey: "k1", model.AttrBaseBranch: baseMain,
			model.AttrMergeBase: headPushed}}
		if diff := cmp.Diff(want, r.attrs("a1", model.EventReviewResult)); diff != "" {
			t.Errorf("review_result attrs (-want +got):\n%s", diff)
		}
	})

	t.Run("OC-88_a_whole_review_after_a_ready_one_records_why", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headFirst))
		rv.reading = ReviewReading{Kind: model.ReviewWhole, Decisions: "k1", Fallback: "over half of the PR"}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		want := []model.Attrs{{model.AttrVerdict: string(model.ReviewReady), model.AttrRound: "1",
			model.AttrHead: headFirst, model.AttrReviewKind: string(model.ReviewWhole), model.AttrDecisionsKey: "k1",
			model.AttrFallback: "over half of the PR"}}
		if diff := cmp.Diff(want, r.attrs("a1", model.EventReviewResult)); diff != "" {
			t.Errorf("review_result attrs (-want +got):\n%s", diff)
		}
	})

	t.Run("EA-4_a_failed_review_is_a_review_result_failed", func(t *testing.T) {
		r, rv := reviewRig(t, mergeConfig(), noReviewPR(headFirst), forge.PR{}, greenAt(headFirst))
		rv.errs = []error{errReview}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		failures := r.failures()
		r.until(func() bool { return failures() == 1 })
		wantFailed := model.Attrs{model.AttrVerdict: string(model.ReviewFailed), model.AttrRound: "1",
			model.AttrHead: headFirst}
		if diff := cmp.Diff([]model.Attrs{wantFailed}, r.attrs("a1", model.EventReviewResult)); diff != "" {
			t.Errorf("review_result attrs after the failed run (-want +got):\n%s", diff)
		}
		r.advance(gate.RetryInterval)
		r.until(r.taskIn("a1", model.TaskDone))
		wantReady := model.Attrs{model.AttrVerdict: string(model.ReviewReady), model.AttrRound: "2",
			model.AttrHead: headFirst}
		if diff := cmp.Diff([]model.Attrs{wantFailed, wantReady}, r.attrs("a1", model.EventReviewResult)); diff != "" {
			t.Errorf("review_result attrs (-want +got):\n%s", diff)
		}
	})
}

func TestNudgeKinds(t *testing.T) {
	parallel(t)
	t.Run("EA-6_every_shipped_nudge_has_a_kind", func(t *testing.T) {
		for _, name := range prompt.Nudges {
			if _, err := nudgeKind(name); err != nil {
				t.Errorf("nudge %s: %v", name, err)
			}
		}
		if _, err := nudgeKind("nudge-unknown"); err == nil {
			t.Error("an unknown nudge has a kind, want an error")
		}
	})

	t.Run("EA-6_a_stall_nudge_carries_kind_stall", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, quietStall("hangs"))
		h.nudged(run.Worker.Agent, 1)
		want := []model.Attrs{{model.AttrKind: string(model.NudgeKindStall)}}
		if diff := cmp.Diff(want, h.attrsWith("a1", model.EventWorkerNudged, model.AttrKind, "stall")); diff != "" {
			t.Errorf("worker_nudged attrs (-want +got):\n%s", diff)
		}
	})
}

func TestRunStateAttrs(t *testing.T) {
	parallel(t)
	t.Run("EA-6_a_quiet_stall_and_a_missing_heartbeat_carry_their_stall_reason", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, quietStall("hangs"))
		h.attrsWith("a1", model.EventRunState, model.AttrReason, string(model.StallQuiet))
	})

	t.Run("AW-8_an_unsent_input_stall_carries_reason_unsent_input_and_gets_the_stall_nudge", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventStalled, Reason: runtime.StallUnsentInput, Tail: "hangs"})
		h.nudged(run.Worker.Agent, 1)
		h.attrsWith("a1", model.EventRunState, model.AttrReason, string(model.StallUnsentInput))
	})

	t.Run("EA-6_the_stall_timer_carries_reason_no_heartbeat", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.advance(stallAfter)
		h.nudged(run.Worker.Agent, 1)
		h.attrsWith("a1", model.EventRunState, model.AttrReason, string(model.StallNoHeartbeat))
	})

	for _, tc := range []struct {
		budget model.Budget
		reason model.RolloverReason
	}{
		{model.Budget{BillableTokens: 3_000_000}, model.RolloverTokenBudget},
		{model.Budget{ContextPct: 80, Compactions: CompactionsPerRun}, model.RolloverContextFull},
		{model.Budget{FixRounds: 3}, model.RolloverFixBudget},
	} {
		t.Run("EA-6_a_rollover_carries_reason_"+string(tc.reason), func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.start()
			run := h.startOwner("a1")
			h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetRunBranch(ctx, run.ID, branchA1) })
			h.spend(run.ID, tc.budget)
			h.attrsWith("a1", model.EventRunState, model.AttrReason, string(tc.reason))
		})
	}

	t.Run("EA-6_a_stall_rollover_carries_reason_stall", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, quietStall("hangs"))
		h.nudged(run.Worker.Agent, 1)
		h.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		h.send(run.Worker.Agent, quietStall("still hangs"))
		h.attrsWith("a1", model.EventRunState, model.AttrReason, string(model.RolloverStall))
	})
}

func TestGateReasonGuardedPath(t *testing.T) {
	t.Run("QL-6_an_owner_cause_is_a_guarded_path_reason", func(t *testing.T) {
		got, err := gateReason(gate.CauseOwner)
		if err != nil || got != model.ReasonGuardedPath {
			t.Fatalf("gateReason = %q, %v; want %q", got, err, model.ReasonGuardedPath)
		}
	})
	t.Run("QL-6_an_unknown_cause_has_no_reason", func(t *testing.T) {
		if _, err := gateReason(gate.Cause("nope")); !errors.Is(err, ErrNoGateReason) {
			t.Fatalf("err = %v, want ErrNoGateReason", err)
		}
	})
}

const looseningPatch = "@@ -1 +1 @@\n-\tgo vet ./...\n"

func TestReadyVerdictAttrs(t *testing.T) {
	parallel(t)
	t.Run("EA-7_a_ready_verdict_carries_ready_pr_and_summary", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.f.files = []string{guardedMakefile}
		r.f.patches = []forge.FilePatch{{Path: guardedMakefile, Patch: looseningPatch}}
		r.gates = &fakeGates{forge: r.f, guard: []string{guardedMakefile}}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.hasEvent("a1", model.EventGateVerdict))
		v := r.greenVerdictOf("a1")
		want := model.Attrs{model.AttrVerdict: string(model.VerdictGreen), model.AttrReady: model.AttrTrue,
			model.AttrPR: strconv.Itoa(v.PR)}
		wantAttrsSubset(t, want, r.attrs("a1", model.EventGateVerdict))
		if got := r.eventsOf("a1", model.EventGateVerdict); len(got) != 1 || got[0].Detail != v.Summary {
			t.Errorf("gate_verdict events = %+v; want one whose detail is the summary %q", got, v.Summary)
		}
	})
}

// wantAttrsSubset fails unless got is one event whose attrs hold every key of want; a gate_verdict carries more
// (gate, repo, head) than a test names (SCENARIOS EA-15).
func wantAttrsSubset(t *testing.T, want model.Attrs, got []model.Attrs) {
	t.Helper()
	if len(got) != 1 {
		t.Fatalf("gate_verdict attrs = %v; want one event", got)
	}
	for k, v := range want {
		if got[0][k] != v {
			t.Errorf("gate_verdict attr %q = %q, want %q (all: %v)", k, got[0][k], v, got[0])
		}
	}
}

func TestGateReasonReserve(t *testing.T) {
	t.Run("CH-53_a_reserve_cause_is_a_conflict_reason", func(t *testing.T) {
		got, err := gateReason(gate.CauseReserve)
		if err != nil || got != model.ReasonConflict {
			t.Fatalf("gateReason = %q, %v; want %q", got, err, model.ReasonConflict)
		}
	})
}
