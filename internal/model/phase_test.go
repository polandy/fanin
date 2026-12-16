package model_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// TestRP45PhaseTable lists every allowed phase edge; the table holds exactly these (SCENARIOS RP-45).
// see SCENARIOS RP-45
func TestRP45PhaseTable(t *testing.T) {
	want := [][2]model.TaskPhase{
		{model.PhaseBacklog, model.PhaseQueued},
		{model.PhaseBacklog, model.PhaseCanceled},
		{model.PhaseQueued, model.PhaseStarting},
		{model.PhaseQueued, model.PhaseWorking},
		{model.PhaseQueued, model.PhaseGateFix},
		{model.PhaseQueued, model.PhasePaused},
		{model.PhaseQueued, model.PhaseCanceled},
		{model.PhaseQueued, model.PhaseBacklog},
		{model.PhaseStarting, model.PhaseQueued},
		{model.PhaseStarting, model.PhaseWorking},
		{model.PhaseStarting, model.PhaseGateFix},
		{model.PhaseStarting, model.PhasePaused},
		{model.PhaseStarting, model.PhaseCanceled},
		{model.PhaseStarting, model.PhaseBacklog},
		{model.PhaseWorking, model.PhaseGateFix},
		{model.PhaseWorking, model.PhaseQueued},
		{model.PhaseWorking, model.PhaseWaitingOwner},
		{model.PhaseWorking, model.PhasePaused},
		{model.PhaseWorking, model.PhaseDone},
		{model.PhaseWorking, model.PhaseFailed},
		{model.PhaseWorking, model.PhaseCanceled},
		{model.PhaseWorking, model.PhasePROpen},
		{model.PhaseWorking, model.PhaseGateWaitCI},
		{model.PhaseWorking, model.PhaseGateReview},
		{model.PhaseWorking, model.PhaseGateReady},
		{model.PhaseWorking, model.PhaseWaitingGo},
		{model.PhaseGateFix, model.PhaseWorking},
		{model.PhaseGateFix, model.PhaseQueued},
		{model.PhaseGateFix, model.PhaseWaitingOwner},
		{model.PhaseGateFix, model.PhasePaused},
		{model.PhaseGateFix, model.PhaseDone},
		{model.PhaseGateFix, model.PhaseFailed},
		{model.PhaseGateFix, model.PhaseCanceled},
		{model.PhaseGateFix, model.PhasePROpen},
		{model.PhaseGateFix, model.PhaseGateWaitCI},
		{model.PhaseGateFix, model.PhaseGateReview},
		{model.PhaseGateFix, model.PhaseGateReady},
		{model.PhaseGateFix, model.PhaseWaitingGo},
		{model.PhaseWaitingOwner, model.PhaseQueued},
		{model.PhaseWaitingOwner, model.PhaseWorking},
		{model.PhaseWaitingOwner, model.PhaseGateFix},
		{model.PhaseWaitingOwner, model.PhaseDone},
		{model.PhaseWaitingOwner, model.PhaseCanceled},
		{model.PhasePROpen, model.PhaseGateWaitCI},
		{model.PhasePROpen, model.PhaseGateReview},
		{model.PhasePROpen, model.PhaseGateReady},
		{model.PhasePROpen, model.PhaseWaitingGo},
		{model.PhasePROpen, model.PhaseMergeLocked},
		{model.PhasePROpen, model.PhaseMerging},
		{model.PhasePROpen, model.PhaseWorking},
		{model.PhasePROpen, model.PhaseGateFix},
		{model.PhasePROpen, model.PhasePostMerge},
		{model.PhasePROpen, model.PhaseDone},
		{model.PhasePROpen, model.PhaseWaitingOwner},
		{model.PhasePROpen, model.PhasePaused},
		{model.PhasePROpen, model.PhaseFailed},
		{model.PhasePROpen, model.PhaseCanceled},
		{model.PhaseGateWaitCI, model.PhasePROpen},
		{model.PhaseGateWaitCI, model.PhaseGateReview},
		{model.PhaseGateWaitCI, model.PhaseGateReady},
		{model.PhaseGateWaitCI, model.PhaseWaitingGo},
		{model.PhaseGateWaitCI, model.PhaseMergeLocked},
		{model.PhaseGateWaitCI, model.PhaseMerging},
		{model.PhaseGateWaitCI, model.PhaseWorking},
		{model.PhaseGateWaitCI, model.PhaseGateFix},
		{model.PhaseGateWaitCI, model.PhasePostMerge},
		{model.PhaseGateWaitCI, model.PhaseDone},
		{model.PhaseGateWaitCI, model.PhaseWaitingOwner},
		{model.PhaseGateWaitCI, model.PhasePaused},
		{model.PhaseGateWaitCI, model.PhaseFailed},
		{model.PhaseGateWaitCI, model.PhaseCanceled},
		{model.PhaseGateReview, model.PhasePROpen},
		{model.PhaseGateReview, model.PhaseGateWaitCI},
		{model.PhaseGateReview, model.PhaseGateReady},
		{model.PhaseGateReview, model.PhaseWaitingGo},
		{model.PhaseGateReview, model.PhaseMergeLocked},
		{model.PhaseGateReview, model.PhaseMerging},
		{model.PhaseGateReview, model.PhaseWorking},
		{model.PhaseGateReview, model.PhaseGateFix},
		{model.PhaseGateReview, model.PhasePostMerge},
		{model.PhaseGateReview, model.PhaseDone},
		{model.PhaseGateReview, model.PhaseWaitingOwner},
		{model.PhaseGateReview, model.PhasePaused},
		{model.PhaseGateReview, model.PhaseFailed},
		{model.PhaseGateReview, model.PhaseCanceled},
		{model.PhaseGateReady, model.PhasePROpen},
		{model.PhaseGateReady, model.PhaseGateWaitCI},
		{model.PhaseGateReady, model.PhaseGateReview},
		{model.PhaseGateReady, model.PhaseWaitingGo},
		{model.PhaseGateReady, model.PhaseMergeLocked},
		{model.PhaseGateReady, model.PhaseMerging},
		{model.PhaseGateReady, model.PhaseWorking},
		{model.PhaseGateReady, model.PhaseGateFix},
		{model.PhaseGateReady, model.PhasePostMerge},
		{model.PhaseGateReady, model.PhaseDone},
		{model.PhaseGateReady, model.PhaseWaitingOwner},
		{model.PhaseGateReady, model.PhasePaused},
		{model.PhaseGateReady, model.PhaseFailed},
		{model.PhaseGateReady, model.PhaseCanceled},
		{model.PhaseWaitingGo, model.PhasePROpen},
		{model.PhaseWaitingGo, model.PhaseGateWaitCI},
		{model.PhaseWaitingGo, model.PhaseGateReview},
		{model.PhaseWaitingGo, model.PhaseGateReady},
		{model.PhaseWaitingGo, model.PhaseMergeLocked},
		{model.PhaseWaitingGo, model.PhaseMerging},
		{model.PhaseWaitingGo, model.PhaseWorking},
		{model.PhaseWaitingGo, model.PhaseGateFix},
		{model.PhaseWaitingGo, model.PhasePostMerge},
		{model.PhaseWaitingGo, model.PhaseDone},
		{model.PhaseWaitingGo, model.PhaseWaitingOwner},
		{model.PhaseWaitingGo, model.PhasePaused},
		{model.PhaseWaitingGo, model.PhaseFailed},
		{model.PhaseWaitingGo, model.PhaseCanceled},
		{model.PhaseMergeLocked, model.PhasePROpen},
		{model.PhaseMergeLocked, model.PhaseGateWaitCI},
		{model.PhaseMergeLocked, model.PhaseGateReview},
		{model.PhaseMergeLocked, model.PhaseGateReady},
		{model.PhaseMergeLocked, model.PhaseWaitingGo},
		{model.PhaseMergeLocked, model.PhaseMerging},
		{model.PhaseMergeLocked, model.PhaseWorking},
		{model.PhaseMergeLocked, model.PhaseGateFix},
		{model.PhaseMergeLocked, model.PhasePostMerge},
		{model.PhaseMergeLocked, model.PhaseDone},
		{model.PhaseMergeLocked, model.PhaseWaitingOwner},
		{model.PhaseMergeLocked, model.PhasePaused},
		{model.PhaseMergeLocked, model.PhaseFailed},
		{model.PhaseMergeLocked, model.PhaseCanceled},
		{model.PhaseMerging, model.PhasePROpen},
		{model.PhaseMerging, model.PhaseGateWaitCI},
		{model.PhaseMerging, model.PhaseGateReview},
		{model.PhaseMerging, model.PhaseGateReady},
		{model.PhaseMerging, model.PhaseWaitingGo},
		{model.PhaseMerging, model.PhaseMergeLocked},
		{model.PhaseMerging, model.PhaseWorking},
		{model.PhaseMerging, model.PhaseGateFix},
		{model.PhaseMerging, model.PhasePostMerge},
		{model.PhaseMerging, model.PhaseDone},
		{model.PhaseMerging, model.PhaseWaitingOwner},
		{model.PhaseMerging, model.PhasePaused},
		{model.PhaseMerging, model.PhaseFailed},
		{model.PhaseMerging, model.PhaseCanceled},
		{model.PhaseMerging, model.PhaseMergeHook},
		{model.PhaseMergeHook, model.PhasePostMerge},
		{model.PhaseMergeHook, model.PhaseDone},
		{model.PhaseMergeHook, model.PhaseWaitingOwner},
		{model.PhaseMergeHook, model.PhasePROpen},
		{model.PhaseMergeHook, model.PhaseGateWaitCI},
		{model.PhaseMergeHook, model.PhaseGateReview},
		{model.PhaseMergeHook, model.PhaseGateReady},
		{model.PhaseMergeHook, model.PhaseWaitingGo},
		{model.PhasePostMerge, model.PhaseMergeHook},
		{model.PhasePostMerge, model.PhaseDone},
		{model.PhasePostMerge, model.PhaseWaitingOwner},
		{model.PhasePostMerge, model.PhasePROpen},
		{model.PhasePostMerge, model.PhaseGateWaitCI},
		{model.PhasePostMerge, model.PhaseGateReview},
		{model.PhasePostMerge, model.PhaseGateReady},
		{model.PhasePostMerge, model.PhaseWaitingGo},
		{model.PhasePaused, model.PhaseQueued},
		{model.PhasePaused, model.PhaseStarting},
		{model.PhasePaused, model.PhaseWorking},
		{model.PhasePaused, model.PhaseGateFix},
		{model.PhasePaused, model.PhaseCanceled},
		{model.PhaseFailed, model.PhaseQueued},
		{model.PhaseFailed, model.PhaseStarting},
		{model.PhaseFailed, model.PhaseCanceled},
	}
	var got [][2]model.TaskPhase
	for _, from := range model.AllTaskPhases {
		for _, to := range model.PhaseTransitions[from] {
			got = append(got, [2]model.TaskPhase{from, to})
		}
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("phase edges (-listed +table):\n%s", diff)
	}
	for from := range model.PhaseTransitions {
		if !slices.Contains(model.AllTaskPhases, from) {
			t.Errorf("table row %q is no phase", from)
		}
	}
	for _, from := range model.AllTaskPhases {
		for _, to := range model.AllTaskPhases {
			listed := slices.Contains(want, [2]model.TaskPhase{from, to})
			if got := model.CanTransitionPhase(from, to); got != (listed || from == to) {
				t.Errorf("CanTransitionPhase(%s, %s) = %v, want %v", from, to, got, listed || from == to)
			}
		}
	}
}

// TestRP45PhaseStates: each phase belongs to exactly one state, each state has a phase, and every edge stays in its
// state or follows a state change the task table allows (SCENARIOS RP-45).
// see SCENARIOS RP-45
func TestRP45PhaseStates(t *testing.T) {
	covered := map[model.TaskState]bool{}
	for _, p := range model.AllTaskPhases {
		st := p.State()
		if _, err := model.ParseTaskState(string(st)); err != nil {
			t.Errorf("phase %q has no state: %v", p, err)
		}
		covered[st] = true
		if got, err := model.ParseTaskPhase(string(p)); err != nil || got != p {
			t.Errorf("ParseTaskPhase(%q) = %q, %v", p, got, err)
		}
		for _, to := range model.PhaseTransitions[p] {
			if to == p {
				t.Errorf("edge %s -> %s is no change", p, to)
			}
			if st != to.State() && st.CanTransition(to.State()) != nil {
				t.Errorf("edge %s -> %s crosses %s -> %s, which the task table refuses", p, to, st, to.State())
			}
		}
	}
	for _, st := range model.AllTaskStates {
		if !covered[st] {
			t.Errorf("state %q has no phase", st)
		}
	}
	if got := model.TaskPhase("bogus").State(); got != "" {
		t.Errorf("unknown phase state = %q, want none", got)
	}
	if _, err := model.ParseTaskPhase("bogus"); !errors.Is(err, model.ErrUnknownValue) {
		t.Errorf("ParseTaskPhase(bogus) = %v, want ErrUnknownValue", err)
	}
	if err := model.PhaseTransitionError(model.PhaseDone, model.PhaseQueued); !errors.Is(err, model.ErrTransition) {
		t.Errorf("PhaseTransitionError = %v, want ErrTransition", err)
	}
	for _, p := range []model.TaskPhase{model.PhaseDone, model.PhaseCanceled} {
		if len(model.PhaseTransitions[p]) != 0 {
			t.Errorf("phase %s is terminal, has edges %v", p, model.PhaseTransitions[p])
		}
	}
}
