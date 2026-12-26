package sched

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// see SCENARIOS AU-31
func TestAU31SharedScopeQuestionStaysOpen(t *testing.T) {
	parallel(t)
	const shared = "scripts/scenario-open.txt"
	cfg := widenConfig()
	cfg.Projects[0].ScopeSharedPaths = []string{shared}
	r, _ := widenRig(t, cfg, nil)
	svc := r.withOwner()
	r.start()
	run := r.startScoped("a1", widenBase)
	r.askRecScope(svc, run, []string{shared}, 0)
	q := r.openScopeQuestion()
	err := svc.AutoAnswer(t.Context(), q.ID, owner.BuiltinAutonomy().Limits, shared)
	if err == nil || !strings.Contains(err.Error(), string(model.StopClassGuard)) {
		t.Fatalf("AutoAnswer = %v, want the guard refusal", err)
	}
	r.drained()
	if got := r.openScopeQuestion(); got.Answer != "" {
		t.Errorf("question answered %q, want it open", got.Answer)
	}
	if d := cmp.Diff(widenBase, r.task("a1").AllowedPaths); d != "" {
		t.Errorf("allowed_paths (-want +got):\n%s", d)
	}
}

// see SCENARIOS AU-3
func TestAU3BlockerFixStartsAFreshRun(t *testing.T) {
	parallel(t)
	cfg := mergeConfig()
	cfg.Projects[0].AutoAnswer = nil
	cfg.Projects[0].AutoAnswerGrace = config.Duration(autoGrace)
	r, _ := blockerRigCfg(t, cfg, []model.Blocker{openBlocker("B1", model.BlockerOwnerDecision)})
	r.withOwner()
	r.start()
	run := r.startPR("a1", "")
	r.report(run, donePR)
	r.until(r.taskIn("a1", model.TaskPaused))
	r.advance(autoGrace)
	r.until(func() bool { return len(r.events("a1", model.EventAutoAnswered)) == 1 })
	got := r.promptOfRun(2)
	for _, want := range []string{openBlockerFix, "B1: fix B1"} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt of run 2 lacks %q:\n%s", want, got)
		}
	}
}

// see SCENARIOS AU-3, CH-8
func TestAU3ParkedIsOfferedAfterTheGrace(t *testing.T) {
	parallel(t)
	h := autoHarness(t, true)
	task := ownerTask("a1")
	h.addTask(task)
	h.until(h.runIn(RunID("a1", 1), model.RunWorking))
	var qid string
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetTaskFixLane(ctx, "a1", false); err != nil {
			return err
		}
		if err := tx.SetTaskStateCause(ctx, "a1", model.TaskPaused, model.StopParked, "parked"); err != nil {
			return err
		}
		var err error
		qid, err = tx.AskQuestion(ctx, model.OwnerQuestion{TaskID: "a1", Project: projAlpha, Kind: model.QuestionParked,
			Cause: model.StopParked, Question: "alpha: a1 is parked", Recommended: 0,
			Options: []model.Option{{Label: model.ParkedKeep}, {Label: "Unpark a1"}}})
		return err
	})
	h.advance(autoGrace)
	h.until(func() bool {
		return !slices.ContainsFunc(h.openQuestions(), func(q model.OwnerQuestion) bool { return q.ID == qid })
	})
	got, err := h.st.Question(t.Context(), qid)
	if err != nil || got.Answer != model.ParkedKeep || got.AnsweredBy != model.AnsweredByFanin {
		t.Errorf("question = %q by %q (%v), want %q by fanin", got.Answer, got.AnsweredBy, err, model.ParkedKeep)
	}
}
