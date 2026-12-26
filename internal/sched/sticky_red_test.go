package sched

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/triage"
)

// fixedHeadPR is greenPR on a new head, as a fix commit pushes it.
func fixedHeadPR() forge.PR {
	pr := greenPR()
	pr.HeadSHA = "def456"
	return pr
}

// lastVerdict is the latest gate verdict of task id.
func (r *mergeRig) lastVerdict(id model.TaskID) model.GateVerdict {
	r.t.Helper()
	evs := r.eventsOf(id, model.EventGateVerdict)
	if len(evs) == 0 {
		r.t.Fatalf("task %s has no gate verdict", id)
	}
	v, err := model.GateVerdictOf(evs[len(evs)-1])
	if err != nil {
		r.t.Fatal(err)
	}
	return v
}

// greenOnRedHead reports run again while the forge answers a green attempt on the head that was red, and waits for
// the n-th nudge that the sticky red sends.
func (r *mergeRig) greenOnRedHead(run model.Run, n int) string {
	r.t.Helper()
	r.until(r.runIn(run.ID, model.RunWorking))
	r.f.answer(greenPR())
	r.report(run, donePR)
	text := r.nudgedWith(run, n)
	r.noMerge()
	return text
}

// mergesOnNewHead reports run on a new head with green checks and waits until the task merged.
func (r *mergeRig) mergesOnNewHead(run model.Run) {
	r.t.Helper()
	r.until(r.runIn(run.ID, model.RunWorking))
	r.f.answer(fixedHeadPR())
	r.report(run, donePR)
	r.until(r.taskIn(run.TaskID, model.TaskDone))
	if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
		r.t.Errorf("merges (-want +got):\n%s", diff)
	}
}

func TestStickyRed(t *testing.T) {
	parallel(t)
	t.Run("GH-83_a_green_attempt_on_a_head_that_was_red_keeps_the_gate_red_and_never_merges", func(t *testing.T) {
		r := prRig(t, mergeConfig(), redPR())
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.greenOnRedHead(run, 2)
		v := r.lastVerdict("a1")
		if v.State != model.VerdictRed || v.Head != greenPR().HeadSHA || !slices.Equal(v.Red, []string{"ci"}) {
			t.Errorf("last verdict = %+v, want red on %s naming ci", v, greenPR().HeadSHA)
		}
		if !strings.Contains(v.Summary, StickyRedNote) {
			t.Errorf("last verdict summary = %q, want %q", v.Summary, StickyRedNote)
		}
		if got := r.task("a1").State; got == model.TaskDone {
			t.Errorf("task state = %s, want it not merged", got)
		}
	})

	t.Run("GH-83_a_new_head_after_the_red_turns_the_gate_green_and_merges", func(t *testing.T) {
		r := prRig(t, mergeConfig(), redPR())
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.greenOnRedHead(run, 2)
		r.mergesOnNewHead(run)
	})

	t.Run("GH-83_a_review_red_on_the_head_does_not_stick", func(t *testing.T) {
		review := greenPR()
		review.Checks[1].State = forge.CheckFailure
		r := prRig(t, mergeConfig(), review)
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.f.answer(greenPR())
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
	})
}

// descriptionRedPR is greenPR with the description check red: a failure only a body edit clears.
func descriptionRedPR() forge.PR {
	pr := greenPR()
	pr.Checks = append(pr.Checks, forge.Check{Name: "spec trailers", State: forge.CheckFailure, UpdatedAt: epoch})
	return pr
}

// descriptionGreenPR is descriptionRedPR on the same head after the body edit re-ran the check green.
func descriptionGreenPR() forge.PR {
	pr := descriptionRedPR()
	pr.Checks[len(pr.Checks)-1].State = forge.CheckSuccess
	return pr
}

func TestStickyRedDescriptionOnly(t *testing.T) {
	parallel(t)
	t.Run("GH-93_a_red_on_the_description_check_only_goes_green_on_the_same_head_after_a_body_edit", func(t *testing.T) {
		r := prRig(t, mergeConfig(), descriptionRedPR())
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.until(r.runIn(run.ID, model.RunWorking))
		r.f.answer(descriptionGreenPR())
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
	})

	t.Run("GH-93_a_red_on_a_code_check_and_the_description_check_stays_red_on_the_same_head", func(t *testing.T) {
		both := descriptionRedPR()
		both.Checks[0].State = forge.CheckFailure
		r := prRig(t, mergeConfig(), both)
		r.start()
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.greenOnRedHead(run, 2)
	})
}

func TestTriageFlakyNeverReruns(t *testing.T) {
	parallel(t)
	const diag = "TestX races on a timer"
	flaky := triage.Result{Class: triage.ClassFlaky, Diagnosis: diag}

	t.Run("TR-3_flaky_queues_a_fix_lane_task_tells_the_worker_and_never_reruns", func(t *testing.T) {
		r, tr := triageRig(t, "", flaky, nil)
		run := r.twoRoundsThenRed()
		text := r.nudgedWith(run, 3)
		fixes := r.fixTasks()
		if len(fixes) != 1 {
			t.Fatalf("fix tasks = %d, want 1", len(fixes))
		}
		fix := fixes[0]
		if !fix.FixLane || fix.Priority != model.PriorityHigh {
			t.Errorf("fix task = %+v, want a high-priority fix lane task", fix)
		}
		for _, s := range []string{string(run.ID), redPR().HeadSHA, diag, "ci"} {
			if !strings.Contains(fix.Prompt, s) {
				t.Errorf("fix task text lacks %q:\n%s", s, fix.Prompt)
			}
		}
		if !strings.Contains(text, string(fix.ID)) {
			t.Errorf("nudge 3 does not name the fix task %s:\n%s", fix.ID, text)
		}
		if n := len(tr.requests()); n != 1 {
			t.Errorf("triage runs = %d, want 1", n)
		}
		if diff := cmp.Diff([]string{string(triage.ClassFlaky)}, r.triageClasses("a1")); diff != "" {
			t.Errorf("triage classes (-want +got):\n%s", diff)
		}
	})

	t.Run("TR-3_red_then_a_green_attempt_on_the_same_head_stays_red_and_a_new_head_merges", func(t *testing.T) {
		r, _ := triageRig(t, "", flaky, nil)
		run := r.twoRoundsThenRed()
		r.nudgedWith(run, 3)
		r.greenOnRedHead(run, 4)
		if got := r.log.all(); len(got) != 0 {
			t.Errorf("merges = %v, want none on the red head", got)
		}
		if n := len(r.fixTasks()); n != 1 {
			t.Errorf("fix tasks = %d, want the one queued", n)
		}
		if want := []string{string(prompt.NudgeFix)}; !slices.Contains(r.events("a1", model.EventWorkerNudged), want[0]) {
			t.Errorf("nudges = %q, want fix nudges", r.events("a1", model.EventWorkerNudged))
		}
		r.mergesOnNewHead(run)
	})
}

// A green read of a head without an earlier CI red is returned unchanged, read directly so the branch never depends on timers.
func TestStickyRedNoEarlierRed(t *testing.T) {
	parallel(t)
	t.Run("GH-83_a_green_read_of_a_head_without_a_red_stays_green", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.seedOpenPR("a1", model.TaskRunning)
		s := &Scheduler{d: Deps{Store: h.st}}
		in := gate.Result{Verdict: gate.Green, Head: greenPR().HeadSHA}
		got, err := s.stickyRed(t.Context(), "a1", in)
		if err != nil || got.Verdict != gate.Green {
			t.Errorf("stickyRed = %+v, %v, want the green read unchanged", got, err)
		}
	})

	t.Run("GH-83_an_unreadable_event_log_is_an_error_never_a_green", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.seedOpenPR("a1", model.TaskRunning)
		s := &Scheduler{d: Deps{Store: h.st}}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		in := gate.Result{Verdict: gate.Green, Head: greenPR().HeadSHA}
		if _, err := s.stickyRed(ctx, "a1", in); err == nil {
			t.Error("stickyRed on an unreadable event log = nil, want an error")
		}
	})
}
