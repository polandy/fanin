package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

const (
	ownerFinding = "the rate limit guard got looser; add the failure test"
	backHead     = "head2"
)

// gatedBackRig is a guard-loosening PR task a1 whose green PR waits for the go with its gated question open.
func gatedBackRig(t *testing.T, cfg config.Config) (*mergeRig, model.Run, *owner.Service) {
	t.Helper()
	r := prRig(t, cfg)
	svc := r.withOwner()
	r.f.files = []string{guardedMakefile}
	r.f.patches = []forge.FilePatch{{Path: guardedMakefile, Patch: looseningPatch}}
	r.gates = &fakeGates{forge: r.f, guard: []string{guardedMakefile}}
	r.start()
	run := r.startPR("a1", "")
	r.withContext(run.ID, bigContext)
	r.report(run, donePR)
	r.until(func() bool { return len(r.gatedQuestions()) == 1 })
	return r, run, svc
}

// sendBack answers the open gated question of a1 with Send it back and ownerFinding.
func (r *mergeRig) sendBack(svc *owner.Service) {
	r.t.Helper()
	if _, err := svc.AnswerText(r.ctx(), "a1", "3", ownerFinding, owner.Ref{}); err != nil {
		r.t.Fatal(err)
	}
}

// see SCENARIOS MG-51
func TestGatedSendBackResumesWorker(t *testing.T) {
	parallel(t)
	t.Run("MG-51_the_gated_question_offers_send_it_back_as_a_free_text_option", func(t *testing.T) {
		r, _, _ := gatedBackRig(t, mergeConfig())
		q := r.gatedQuestions()[0]
		if len(q.Options) != 3 || q.Options[2].Label != model.GatedSendBack || !q.Options[2].FreeText ||
			q.Options[0].Label != model.GatedGo || q.Recommended != 0 {
			t.Errorf("options = %+v, want Go (recommended), Leave it and a free-text %q", q.Options, model.GatedSendBack)
		}
	})
	t.Run("MG-51_send_it_back_resumes_the_worker_with_the_owner_finding_and_merges_nothing", func(t *testing.T) {
		r, run, svc := gatedBackRig(t, mergeConfig())
		r.sendBack(svc)
		text := r.backAtWork(run, 1)
		if !strings.Contains(text, ownerFinding) || !strings.Contains(text, OwnerFindingLead) {
			t.Errorf("nudge = %q, want the owner's finding %q", text, ownerFinding)
		}
		r.noMerge()
		if n := len(r.gatedQuestions()); n != 0 {
			t.Errorf("open gated questions = %d, want none", n)
		}
		if n := len(r.events("a1", model.EventOwnerGo)); n != 0 {
			t.Errorf("owner_go events = %d, want none: sending back is no go", n)
		}
	})
	t.Run("MG-51_the_new_head_is_gated_in_the_normal_way_and_asks_again", func(t *testing.T) {
		r, run, svc := gatedBackRig(t, mergeConfig())
		r.sendBack(svc)
		r.backAtWork(run, 1)
		r.f.answer(headed(greenPR(), backHead))
		r.report(run, donePR)
		r.until(func() bool { qs := r.gatedQuestions(); return len(qs) == 1 && qs[0].Head == backHead })
		r.noMerge()
	})
	t.Run("MG-51_a_cold_worker_is_handed_over_to_a_fresh_run_with_the_owner_finding", func(t *testing.T) {
		r, run, svc := gatedBackRig(t, coldConfig())
		r.noBackground()
		r.advance(pastTTL)
		r.sendBack(svc)
		fresh := RunID("a1", 2)
		r.until(r.runIn(fresh, model.RunWorking))
		if got := r.run(run.ID).State; got != model.RunRolledOver {
			t.Errorf("run 1 = %s, want rolled_over", got)
		}
		starts := r.rt.starts()
		if got := starts[len(starts)-1].Prompt; !strings.Contains(got, ownerFinding) {
			t.Errorf("fresh run prompt = %q, want the owner's finding", got)
		}
		r.noMerge()
	})
}

// see SCENARIOS MG-52
func TestSentBackHeadNeverMerges(t *testing.T) {
	parallel(t)
	t.Run("MG-52_a_done_pr_on_the_head_the_owner_sent_back_goes_to_the_owner_and_merges_nothing", func(t *testing.T) {
		r, run, svc := gatedBackRig(t, mergeConfig())
		r.sendBack(svc)
		r.backAtWork(run, 1)
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		r.noMerge()
		if n := len(r.gatedQuestions()); n != 0 {
			t.Errorf("open gated questions = %d, want none for the sent back head", n)
		}
		if err := svc.Go(r.ctx(), "a1"); err == nil {
			t.Error("Go on the sent back head = nil, want it refused")
		}
	})
	t.Run("MG-52_a_send_back_the_loop_left_alone_applies_at_the_next_gate_turn_on_that_head", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.f.files = []string{guardedMakefile}
		r.f.patches = []forge.FilePatch{{Path: guardedMakefile, Patch: looseningPatch}}
		r.gates = &fakeGates{forge: r.f, guard: []string{guardedMakefile}}
		r.start()
		run := r.startPR("a1", "")
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerSentBack, Project: projAlpha, TaskID: "a1",
				Detail: ownerFinding, Attrs: model.Attrs{model.AttrHead: greenPR().HeadSHA}})
			return err
		})
		r.quiet()
		if n := len(r.rt.sent(run.Worker.Agent)); n != 0 {
			t.Fatalf("nudges = %d, want none while the task runs", n)
		}
		r.report(run, donePR)
		text := r.backAtWork(run, 1)
		if !strings.Contains(text, ownerFinding) {
			t.Errorf("nudge = %q, want the owner's finding", text)
		}
		r.noMerge()
		if n := len(r.gatedQuestions()); n != 0 {
			t.Errorf("open gated questions = %d, want none for the sent back head", n)
		}
	})
	t.Run("MG-52_a_deferred_send_back_on_a_head_that_turned_red_still_gives_the_worker_the_owner_finding", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerSentBack, Project: projAlpha, TaskID: "a1",
				Detail: ownerFinding, Attrs: model.Attrs{model.AttrHead: redPR().HeadSHA}})
			return err
		})
		r.quiet()
		r.f.answer(redPR())
		r.report(run, donePR)
		text := r.backAtWork(run, 1)
		if !strings.Contains(text, ownerFinding) || !strings.Contains(text, SentBackRedLead) {
			t.Errorf("nudge = %q, want the owner's finding %q and the red after %q", text, ownerFinding, SentBackRedLead)
		}
		r.noMerge()
	})
	t.Run("MG-52_a_deferred_send_back_on_a_head_that_conflicts_with_its_base_still_gives_the_worker_the_owner_finding", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerSentBack, Project: projAlpha, TaskID: "a1",
				Detail: ownerFinding, Attrs: model.Attrs{model.AttrHead: conflictPR().HeadSHA}})
			return err
		})
		r.quiet()
		r.f.answer(conflictPR())
		r.report(run, donePR)
		text := r.backAtWork(run, 1)
		if !strings.Contains(text, ownerFinding) || !strings.Contains(text, SentBackRedLead) {
			t.Errorf("nudge = %q, want the owner's finding %q and the red after %q", text, ownerFinding, SentBackRedLead)
		}
		r.noMerge()
	})
	t.Run("MG-52_a_deferred_send_back_on_a_pr_merged_elsewhere_settles_the_task_and_nudges_no_worker", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.ciFixes = &fakeCIFixes{merged: map[int]bool{prNumber: true}}
		r.start()
		run := r.startPR("a1", "")
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerSentBack, Project: projAlpha, TaskID: "a1",
				Detail: ownerFinding, Attrs: model.Attrs{model.AttrHead: mergedPR().HeadSHA}})
			return err
		})
		r.quiet()
		r.f.answer(mergedPR())
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.lastDetail("a1"); !strings.HasPrefix(got, MergedOutsideDetail) {
			t.Errorf("task detail = %q, want %q...", got, MergedOutsideDetail)
		}
		if n := len(r.rt.sent(run.Worker.Agent)); n != 0 {
			t.Errorf("nudges = %d, want none for a PR merged elsewhere", n)
		}
	})
	t.Run("MG-52_a_delivered_send_back_on_a_head_reported_red_again_takes_the_red_path", func(t *testing.T) {
		r, run, svc := gatedBackRig(t, mergeConfig())
		r.sendBack(svc)
		r.backAtWork(run, 1)
		r.f.answer(redPR())
		r.report(run, donePR)
		text := r.backAtWork(run, 2)
		if strings.Contains(text, ownerFinding) {
			t.Errorf("nudge = %q, want the red nudge without the delivered finding", text)
		}
		r.noMerge()
	})
}
