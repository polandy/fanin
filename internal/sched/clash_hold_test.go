package sched

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"strings"
)

// pausedOnClash is lateRig on a one-run budget: a2's reported run hits the clash, the task pauses, the owner resumes.
func pausedOnClash(t *testing.T, fc *fakeClashes) (*mergeRig, model.Run, string) {
	t.Helper()
	cfg := mergeConfig()
	cfg.Projects[0].Budgets.MaxRunsPerTask = 1
	r := newMergeRig(t, cfg)
	r.clashes = fc
	r.start()
	first, second := r.startAnalysis("a1"), r.startAnalysis("a2")
	r.report(second, model.Result{Kind: model.ResultDonePR, PR: prSecond})
	r.until(r.hasEvent("a2", model.EventGateVerdict))
	fc.set(prNumber, adrEarly)
	fc.set(prSecond, adrLater)
	r.report(first, model.Result{Kind: model.ResultDonePR, PR: prNumber})
	r.until(r.taskIn("a2", model.TaskPaused))
	r.resumeTask("a2")
	prompt := r.handedOver()
	r.until(r.runIn(RunID("a2", 2), model.RunWorking))
	return r, r.run(RunID("a2", 2)), prompt
}

func TestClashResumedHold(t *testing.T) {
	parallel(t)
	t.Run("CH-46_a_resumed_clash_paused_task_gets_the_note_in_its_prompt", func(t *testing.T) {
		_, _, got := pausedOnClash(t, newFakeClashes())
		if !strings.Contains(got, "#42") || !strings.Contains(got, "0008") {
			t.Errorf("resumed prompt = %q, want the clash note naming #42 and 0008", got)
		}
	})
	t.Run("CH-46_a_done_pr_with_the_clashing_file_unchanged_is_nudged_and_not_gated", func(t *testing.T) {
		r, run, _ := pausedOnClash(t, newFakeClashes())
		gates := len(r.events("a2", model.EventGateVerdict))
		nudges := len(r.events("a2", model.EventWorkerNudged))
		r.report(run, model.Result{Kind: model.ResultDonePR, PR: prSecond})
		r.until(func() bool { return len(r.events("a2", model.EventWorkerNudged)) == nudges+1 })
		got := r.events("a2", model.EventWorkerNudged)
		if got[len(got)-1] != string(prompt.NudgeClash) {
			t.Errorf("last nudge = %q, want %s", got[len(got)-1], prompt.NudgeClash)
		}
		if n := len(r.events("a2", model.EventGateVerdict)); n != gates {
			t.Errorf("gate verdicts = %d, want %d: no gate for a clashing PR", n, gates)
		}
	})
	t.Run("CH-46_a_done_pr_after_the_renumber_is_gated", func(t *testing.T) {
		fc := newFakeClashes()
		r, run, _ := pausedOnClash(t, fc)
		fc.set(prSecond, "docs/dev/adr/0008-later.md")
		gates := len(r.events("a2", model.EventGateVerdict))
		r.report(run, model.Result{Kind: model.ResultDonePR, PR: prSecond})
		r.until(func() bool { return len(r.events("a2", model.EventGateVerdict)) > gates })
	})
	t.Run("CH-46_an_unreadable_listing_lets_the_gate_go_on", func(t *testing.T) {
		fc := newFakeClashes()
		r, run, _ := pausedOnClash(t, fc)
		fc.mu.Lock()
		fc.fail = errors.New("forge down")
		fc.mu.Unlock()
		gates := len(r.events("a2", model.EventGateVerdict))
		r.report(run, model.Result{Kind: model.ResultDonePR, PR: prSecond})
		r.until(r.logged("clash hold check failed"))
		r.until(func() bool { return len(r.events("a2", model.EventGateVerdict)) > gates })
	})
	t.Run("CH-46_the_clash_nudges_end_in_a_handover", func(t *testing.T) {
		r, run, _ := pausedOnClash(t, newFakeClashes())
		for i := 0; i < ClashNudges; i++ {
			nudges := len(r.events("a2", model.EventWorkerNudged))
			r.report(run, model.Result{Kind: model.ResultDonePR, PR: prSecond})
			r.until(func() bool {
				return len(r.events("a2", model.EventWorkerNudged)) > nudges || r.taskIn("a2", model.TaskPaused)()
			})
			run = r.run(run.ID)
			if r.taskIn("a2", model.TaskPaused)() {
				break
			}
		}
		r.report(run, model.Result{Kind: model.ResultDonePR, PR: prSecond})
		r.until(r.taskIn("a2", model.TaskPaused))
	})
}

func TestClashNoteOf(t *testing.T) {
	note := model.Event{Type: model.EventClashDetected, Detail: "42/43/x", Attrs: model.Attrs{model.AttrNote: "renumber"}}
	over := model.Event{Type: model.EventClashDetected, Detail: ClashResumedDetail + "x"}
	if got := clashNoteOf([]model.Event{note, over}); got != "renumber" {
		t.Errorf("note = %q, want the clash note past the resume event", got)
	}
	if got := clashNoteOf(nil); got != "" {
		t.Errorf("note = %q, want none", got)
	}
}

func TestClashTellSeen(t *testing.T) {
	parallel(t)
	t.Run("CH-34_a_clash_already_told_is_not_told_again_unless_forced", func(t *testing.T) {
		r, _, _ := pausedOnClash(t, newFakeClashes(adrBase))
		fc := r.clashes.(*fakeClashes)
		fc.set(prNumber, adrEarly)
		fc.set(prSecond, adrLater)
		notes, err := r.s.clashRead(t.Context(), r.alpha(), prSecond)
		if err != nil || len(notes) == 0 {
			t.Fatalf("clashRead = %v, %v, want the clash", notes, err)
		}
		nudges := len(r.events("a2", model.EventWorkerNudged))
		r.onLoop(func(ctx context.Context) { err = r.s.clashTell(ctx, r.alpha(), notes, false) })
		r.quiet()
		if err != nil || len(r.events("a2", model.EventWorkerNudged)) != nudges {
			t.Errorf("err = %v, nudges = %d, want no new nudge for a seen clash", err, len(r.events("a2", model.EventWorkerNudged)))
		}
	})
}
