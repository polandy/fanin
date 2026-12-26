package sched

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

const statusEvery = 5 * time.Minute

// startupFailed is the run state of a head whose one workflow run ended in startup_failure.
var startupFailed = forge.RunState{StartupFailed: []int64{7}}

// fakeOutages answers the forge status from a queue (the last answer repeats) and records the reruns.
type fakeOutages struct {
	mu       sync.Mutex
	statuses []forge.Health
	errs     []error
	reads    int
	reruns   []string
	// onRerun, when set, runs at each rerun, as the forge starting the runs again would.
	onRerun func()
}

func (f *fakeOutages) Health(context.Context, config.Project) (forge.Health, error) {
	offLoop("Outages.Health")
	f.mu.Lock()
	defer f.mu.Unlock()
	i := min(f.reads, max(len(f.statuses), len(f.errs))-1)
	f.reads++
	var st forge.Health
	var err error
	if i < len(f.statuses) {
		st = f.statuses[i]
	}
	if i < len(f.errs) {
		err = f.errs[i]
	}
	return st, err
}

func (f *fakeOutages) Rerun(_ context.Context, _ config.Project, head string) ([]int64, error) {
	offLoop("Outages.Rerun")
	f.mu.Lock()
	f.reruns = append(f.reruns, head)
	hook := f.onRerun
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	return startupFailed.StartupFailed, nil
}

func (f *fakeOutages) rerunsDone() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.reruns...)
}

func (f *fakeOutages) statusReads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

// outageRig is a PR rig whose head's required check never starts because its run ended in startup_failure.
func outageRig(t *testing.T, o *fakeOutages) *mergeRig {
	t.Helper()
	cfg := brokenGateConfig()
	cfg.Projects[0].Gate.GitHub.StatusInterval = config.Duration(statusEvery)
	r := prRig(t, cfg, unpostedPR())
	r.f.setRuns(startupFailed)
	r.outages = o
	r.withOwner()
	r.start()
	run := r.startPR("a1", "")
	r.report(run, donePR)
	r.until(func() bool { return len(r.holds()) == 1 })
	return r
}

// outageSteps lists the step attr of every forge_outage event of task.
func (r *mergeRig) outageSteps(id model.TaskID) []model.OutageStep {
	r.t.Helper()
	evs, err := r.st.Events(r.t.Context(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	var steps []model.OutageStep
	for _, ev := range evs {
		if ev.Type == model.EventForgeOutage {
			steps = append(steps, model.OutageStep(ev.Attrs[model.AttrOutageStep]))
		}
	}
	return steps
}

// outageStepsAre reports whether the forge_outage steps of a1 are want.
func (r *mergeRig) outageStepsAre(want ...model.OutageStep) func() bool {
	return func() bool { return cmp.Equal(want, r.outageSteps("a1")) }
}

// see SCENARIOS GH-56
func TestForgeOutage(t *testing.T) {
	parallel(t)
	degraded := forge.Health{Text: "Actions: major_outage"}
	operational := forge.Health{Operational: true, Text: "Actions: operational"}

	t.Run("GH-56_a_startup_failure_after_operational_and_one_rerun_is_a_broken_gate", func(t *testing.T) {
		o := &fakeOutages{statuses: []forge.Health{operational}}
		r := outageRig(t, o)
		r.advance(statusEvery)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if diff := cmp.Diff([]string{greenPR().HeadSHA}, o.rerunsDone()); diff != "" {
			t.Errorf("reruns (-want +got):\n%s", diff)
		}
		hs := r.holds()
		if len(hs) != 1 || hs[0].Kind != model.HoldStop {
			t.Fatalf("holds = %+v, want one %s hold for the owner", hs, model.HoldStop)
		}
		want := []model.OutageStep{model.OutageHeld, model.OutageRerun, model.OutageLifted, model.OutagePersisted}
		if diff := cmp.Diff(want, r.outageSteps("a1")); diff != "" {
			t.Errorf("outage steps (-want +got):\n%s", diff)
		}
	})

	t.Run("GH-56_an_unreadable_status_keeps_the_merge_hold_and_polls_again", func(t *testing.T) {
		o := &fakeOutages{errs: []error{forge.ErrNetwork}}
		r := outageRig(t, o)
		r.advance(statusEvery)
		r.until(r.outageStepsAre(model.OutageHeld, model.OutageDegraded))
		r.advance(statusEvery)
		r.until(r.outageStepsAre(model.OutageHeld, model.OutageDegraded, model.OutageDegraded))
		if n := o.statusReads(); n != 2 {
			t.Errorf("status reads = %d, want 2", n)
		}
		if hs := r.holds(); len(hs) != 1 || hs[0].Kind != model.HoldMerge {
			t.Fatalf("holds = %+v, want the merge hold", hs)
		}
		if n := len(o.rerunsDone()); n != 0 {
			t.Errorf("reruns = %d, want none before the forge reports operational", n)
		}
		if !r.taskIn("a1", model.TaskGating)() {
			t.Errorf("a1 left gating: %s", r.lastDetail("a1"))
		}
	})

	t.Run("GH-56_an_outage_holds_merges_only_then_reruns_once_and_lifts_by_itself", func(t *testing.T) {
		o := &fakeOutages{statuses: []forge.Health{degraded, operational}}
		var r *mergeRig
		o.onRerun = func() {
			r.f.setRuns(forge.RunState{})
			r.f.answer(greenPR())
		}
		r = outageRig(t, o)
		hs := r.holds()
		if hs[0].Kind != model.HoldMerge {
			t.Fatalf("holds = %+v, want one %s hold", hs, model.HoldMerge)
		}
		if n := r.questionsOf("a1"); n != 0 {
			t.Errorf("open questions of a1 = %d, want none during an outage", n)
		}
		r.addTask(ownerTask("a2"))
		r.until(r.runIn(RunID("a2", 1), model.RunWorking))

		r.advance(statusEvery)
		r.until(r.outageStepsAre(model.OutageHeld, model.OutageDegraded))
		if n := len(o.rerunsDone()); n != 0 {
			t.Fatalf("reruns = %d while the forge is degraded, want none", n)
		}
		r.advance(statusEvery)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{greenPR().HeadSHA}, o.rerunsDone()); diff != "" {
			t.Errorf("reruns (-want +got):\n%s", diff)
		}
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want the outage hold lifted", hs)
		}
		want := []model.OutageStep{model.OutageHeld, model.OutageDegraded, model.OutageRerun, model.OutageLifted}
		if diff := cmp.Diff(want, r.outageSteps("a1")); diff != "" {
			t.Errorf("outage steps (-want +got):\n%s", diff)
		}
	})

	t.Run("GH-56_a_task_cancelled_during_an_outage_leaves_no_merge_hold", func(t *testing.T) {
		o := &fakeOutages{statuses: []forge.Health{degraded}}
		r := outageRig(t, o)
		r.cancelTask("a1")
		r.until(r.taskIn("a1", model.TaskCanceled))
		r.advance(ReconcileEvery)
		r.advance(statusEvery)
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v after the cancel, want the outage hold lifted", hs)
		}
		if n := o.statusReads(); n != 0 {
			t.Errorf("status reads = %d after the cancel, want none", n)
		}
	})

	t.Run("GH-56_two_tasks_in_one_outage_share_one_merge_hold", func(t *testing.T) {
		o := &fakeOutages{statuses: []forge.Health{degraded}}
		r := outageRig(t, o)
		second := unpostedPR()
		second.Number, second.HeadSHA, second.HeadBranch = prNumber+1, "def456", "fix/a2"
		r.f.answerFor(second)
		run := r.startPR("a2", "")
		r.report(run, model.Result{Kind: model.ResultDonePR, PR: second.Number})
		// Each loop step of a2's head read and gate read waits on the clock: advance it per step until the hold shows.
		r.until(func() bool {
			if cmp.Equal([]model.OutageStep{model.OutageHeld}, r.outageSteps("a2")) {
				return true
			}
			r.clk.Advance(time.Minute)
			return false
		})
		if diff := cmp.Diff([]model.OutageStep{model.OutageHeld}, r.outageSteps("a2")); diff != "" {
			t.Fatalf("outage steps of a2 (-want +got):\n%s", diff)
		}
		if hs := r.holds(); len(hs) != 1 || hs[0].Kind != model.HoldMerge {
			t.Fatalf("holds = %+v, want the one outage merge hold", hs)
		}
	})

	t.Run("GH-56_an_analysis_PR_in_an_outage_holds_merges_only", func(t *testing.T) {
		cfg := brokenGateConfig()
		cfg.Projects[0].Gate.GitHub.StatusInterval = config.Duration(statusEvery)
		r := prRig(t, cfg, unpostedPR())
		r.f.setRuns(startupFailed)
		r.outages = &fakeOutages{statuses: []forge.Health{degraded}}
		r.withOwner()
		r.start()
		run := r.startAnalysis("a1")
		r.report(run, donePR)
		r.until(r.outageStepsAre(model.OutageHeld))
		if hs := r.holds(); len(hs) != 1 || hs[0].Kind != model.HoldMerge {
			t.Fatalf("holds = %+v, want one %s hold", hs, model.HoldMerge)
		}
	})

	t.Run("GH-56_without_a_status_reader_a_startup_failure_is_a_broken_gate", func(t *testing.T) {
		r := prRig(t, brokenGateConfig(), unpostedPR())
		r.f.setRuns(startupFailed)
		r.withOwner()
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if hs := r.holds(); len(hs) != 1 || hs[0].Kind != model.HoldStop {
			t.Fatalf("holds = %+v, want one %s hold", hs, model.HoldStop)
		}
	})
}
