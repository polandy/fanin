package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/triage"
)

// diagVague is the diagnosis of the fake triager that answers a brief.
const diagVague = "vague"

// fakeTriager answers every triage with res or err and records the requests.
type fakeTriager struct {
	mu   sync.Mutex
	res  triage.Result
	err  error
	reqs []triage.Request
	// held, when set, is signalled on a call, which then waits for release.
	held, release chan struct{}
}

func (f *fakeTriager) Triage(_ context.Context, req triage.Request) (triage.Result, error) {
	offLoop("Triager.Triage")
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	held, release := f.held, f.release
	f.mu.Unlock()
	if held != nil {
		held <- struct{}{}
		<-release
	}
	return f.res, f.err
}

func (f *fakeTriager) requests() []triage.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.reqs)
}

// fakeCIRerun records the heads whose failed runs it reran and answers err.
type fakeCIRerun struct {
	mu    sync.Mutex
	heads []string
	err   error
}

func (f *fakeCIRerun) RerunFailed(_ context.Context, _ config.Project, head string) ([]int64, error) {
	offLoop("CIReruns.RerunFailed")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.heads = append(f.heads, head)
	return []int64{7}, f.err
}

func (f *fakeCIRerun) reruns() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.heads)
}

// triageRig is diagnosisRig with a triager that answers res or err and a CI rerunner.
func triageRig(t *testing.T, upgrade string, res triage.Result, err error) (*mergeRig, *fakeTriager, *fakeCIRerun) {
	t.Helper()
	return triageRigWith(t, upgrade, &fakeTriager{res: res, err: err}, &fakeCIRerun{})
}

// triageRigWith is triageRig with the given triager and rerunner; a nil rerunner leaves Deps.CIRerun unset.
func triageRigWith(t *testing.T, upgrade string, tr *fakeTriager, rr *fakeCIRerun) (*mergeRig, *fakeTriager,
	*fakeCIRerun) {
	t.Helper()
	cfg := mergeConfig()
	p := &cfg.Projects[0]
	p.Budgets.FixRoundsPerRun = 4
	p.Budgets.MaxRunsPerTask = 4
	p.ModelRules = config.ModelRules{Upgrade: upgrade}
	r := prRig(t, cfg, redPR())
	r.triager = tr
	if rr != nil {
		r.ciRerun = rr
	}
	r.start()
	return r, tr, rr
}

// triageClasses lists the triage_class attr of each triaged event of task id.
func (r *mergeRig) triageClasses(id model.TaskID) []string {
	r.t.Helper()
	evs, err := r.st.Events(r.t.Context(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, ev := range evs {
		if ev.Type == model.EventTriaged {
			out = append(out, ev.Attrs[model.AttrTriageClass])
		}
	}
	return out
}

// lastTaskState is the latest task_state event of task id.
func (r *mergeRig) lastTaskState(id model.TaskID) model.Event {
	r.t.Helper()
	evs, err := r.st.Events(r.t.Context(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, ev := range slices.Backward(evs) {
		if ev.Type == model.EventTaskState {
			return ev
		}
	}
	r.t.Fatalf("task %s has no task_state event", id)
	return model.Event{}
}

// twoRoundsThenRed runs two red fix rounds and reports the PR a third time.
func (r *mergeRig) twoRoundsThenRed() model.Run {
	r.t.Helper()
	run := r.startPR("a1", "")
	r.redRound(run, 1)
	r.redRound(run, 2)
	r.report(run, donePR)
	return run
}

func TestTriageOwnerClasses(t *testing.T) {
	for _, class := range []triage.Class{triage.ClassBrief, triage.ClassEnvironment} {
		t.Run("TR-2_"+string(class)+"_asks_the_owner_with_the_diagnosis_and_starts_no_run", func(t *testing.T) {
			diag := "the cause of " + string(class)
			r, tr, _ := triageRig(t, modelOpus, triage.Result{Class: class, Diagnosis: diag}, nil)
			run := r.twoRoundsThenRed()
			r.until(r.taskIn("a1", model.TaskNeedsOwner))
			reqs := tr.requests()
			if len(reqs) != 1 {
				t.Fatalf("triage runs = %d, want 1", len(reqs))
			}
			if reqs[0].Dir != pathAlpha || reqs[0].Task != promptA1 || !strings.Contains(reqs[0].Red, "#42") {
				t.Errorf("triage request = %+v, want the project dir, the task text and the red", reqs[0])
			}
			if runs := r.runs("a1"); len(runs) != 1 {
				t.Errorf("runs = %d, want no new run", len(runs))
			}
			want := []string{string(prompt.NudgeFix), string(prompt.NudgeFix)}
			if diff := cmp.Diff(want, r.events("a1", model.EventWorkerNudged)); diff != "" {
				t.Errorf("nudges (-want +got):\n%s", diff)
			}
			ev := r.lastTaskState("a1")
			for _, s := range []string{TriageLead + string(class) + ": " + diag, TriageEvidence, TriageRecommended} {
				if !strings.Contains(ev.Detail, s) {
					t.Errorf("needs_owner detail lacks %q: %s", s, ev.Detail)
				}
			}
			if ev.Attrs[model.AttrResume] != model.AttrTrue {
				t.Errorf("task_state attrs = %v, want resume recommended", ev.Attrs)
			}
			if diff := cmp.Diff([]string{string(class)}, r.triageClasses("a1")); diff != "" {
				t.Errorf("triage classes (-want +got):\n%s", diff)
			}
			if got := r.events("a1", model.EventTriaged); len(got) != 1 || !strings.Contains(got[0], diag) {
				t.Errorf("triaged details = %q, want the diagnosis", got)
			}
			if got := r.run(run.ID).State; got == model.RunRolledOver {
				t.Errorf("run 1 state = %s, want it kept", got)
			}
		})
	}
}

func TestTriageFlaky(t *testing.T) {
	flaky := triage.Result{Class: triage.ClassFlaky, Diagnosis: "TestX races on a timer"}

	t.Run("TR-3_flaky_reruns_the_failed_CI_once_and_a_green_rerun_merges", func(t *testing.T) {
		r, tr, rr := triageRig(t, modelOpus, flaky, nil)
		r.twoRoundsThenRed()
		r.until(func() bool { return len(r.triageClasses("a1")) == 1 })
		r.f.answer(greenPR())
		r.advance(TriageRerunWait)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{redPR().HeadSHA}, rr.reruns()); diff != "" {
			t.Errorf("reruns (-want +got):\n%s", diff)
		}
		if n := len(tr.requests()); n != 1 {
			t.Errorf("triage runs = %d, want 1", n)
		}
		want := []string{string(prompt.NudgeFix), string(prompt.NudgeFix)}
		if diff := cmp.Diff(want, r.events("a1", model.EventWorkerNudged)); diff != "" {
			t.Errorf("nudges (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{string(triage.ClassFlaky)}, r.triageClasses("a1")); diff != "" {
			t.Errorf("triage classes (-want +got):\n%s", diff)
		}
	})

	t.Run("TR-3_flaky_then_red_again_on_the_head_is_capability", func(t *testing.T) {
		r, tr, rr := triageRig(t, "", flaky, nil)
		run := r.twoRoundsThenRed()
		r.until(func() bool { return len(r.triageClasses("a1")) == 1 })
		r.advance(TriageRerunWait)
		r.nudgedWith(run, 3)
		if n := len(tr.requests()); n != 1 {
			t.Errorf("triage runs = %d, want 1", n)
		}
		if n := len(rr.reruns()); n != 1 {
			t.Errorf("reruns = %d, want 1", n)
		}
		want := []string{string(triage.ClassFlaky), string(triage.ClassCapability)}
		if diff := cmp.Diff(want, r.triageClasses("a1")); diff != "" {
			t.Errorf("triage classes (-want +got):\n%s", diff)
		}
	})

	t.Run("TR-3_a_refused_rerun_is_capability", func(t *testing.T) {
		r, _, rr := triageRig(t, "", flaky, nil)
		rr.err = errors.New("gh down")
		run := r.twoRoundsThenRed()
		r.nudgedWith(run, 3)
		want := []string{string(triage.ClassCapability)}
		if diff := cmp.Diff(want, r.triageClasses("a1")); diff != "" {
			t.Errorf("triage classes (-want +got):\n%s", diff)
		}
	})
}

func TestTriageCapability(t *testing.T) {
	t.Run("TR-4_capability_rolls_over_as_today_with_the_diagnosis_in_the_handover", func(t *testing.T) {
		diag := "the fix needs a schema change the run missed"
		r, _, _ := triageRig(t, modelOpus, triage.Result{Class: triage.ClassCapability, Diagnosis: diag}, nil)
		run := r.twoRoundsThenRed()
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		spec := r.startSpec(AgentName("a1", 2))
		if spec.Model != modelOpus {
			t.Errorf("run 2 model = %q, want the upgrade %q", spec.Model, modelOpus)
		}
		if note := fmt.Sprintf(TriageNote, diag); !strings.Contains(spec.Prompt, note) {
			t.Errorf("handover lacks %q:\n%s", note, spec.Prompt)
		}
		if got := r.run(run.ID).State; got != model.RunRolledOver {
			t.Errorf("run 1 state = %s, want %s", got, model.RunRolledOver)
		}
		rolled := slices.IndexFunc(r.events("a1", model.EventRunState), func(d string) bool {
			return strings.HasPrefix(d, RolledOverDetail+TriageLead+string(triage.ClassCapability))
		})
		if rolled < 0 {
			t.Errorf("run states = %q, want a rollover naming the class", r.events("a1", model.EventRunState))
		}
		if diff := cmp.Diff([]string{string(triage.ClassCapability)}, r.triageClasses("a1")); diff != "" {
			t.Errorf("triage classes (-want +got):\n%s", diff)
		}
	})
}

func TestTriageFailClosed(t *testing.T) {
	for _, tc := range []struct {
		name string
		res  triage.Result
		err  error
	}{
		{"unreadable", triage.Result{}, fmt.Errorf("%w: junk", triage.ErrBadTriage)},
		{"timeout", triage.Result{}, fmt.Errorf("%w: %w", triage.ErrBadTriage, headless.ErrTimeout)},
		{"failed_run", triage.Result{}, errors.New("claude exited 1")},
		{"unknown_class", triage.Result{Class: "luck", Diagnosis: "bad day"}, nil},
	} {
		t.Run("TR-5_"+tc.name+"_falls_back_to_todays_path", func(t *testing.T) {
			r, tr, rr := triageRig(t, "", tc.res, tc.err)
			run := r.twoRoundsThenRed()
			r.nudgedWith(run, 3)
			want := []string{string(prompt.NudgeFix), string(prompt.NudgeFix), string(prompt.NudgeFix)}
			if diff := cmp.Diff(want, r.events("a1", model.EventWorkerNudged)); diff != "" {
				t.Errorf("nudges (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff([]string{string(triage.ClassFailed)}, r.triageClasses("a1")); diff != "" {
				t.Errorf("triage classes (-want +got):\n%s", diff)
			}
			if n := len(tr.requests()); n != 1 {
				t.Errorf("triage runs = %d, want 1", n)
			}
			if n := len(rr.reruns()); n != 0 {
				t.Errorf("reruns = %d, want none", n)
			}
			if got := r.task("a1").State; got == model.TaskNeedsOwner {
				t.Errorf("task state = %s, want no owner question", got)
			}
		})
	}

	t.Run("TR-5_without_a_triager_the_third_red_is_a_fix_nudge", func(t *testing.T) {
		r := diagnosisRig(t, "")
		run := r.twoRoundsThenRed()
		r.nudgedWith(run, 3)
		if got := r.triageClasses("a1"); len(got) != 0 {
			t.Errorf("triage classes = %v, want none", got)
		}
	})
}

// see SCENARIOS TR-1
func TestTriageOncePerRun(t *testing.T) {
	r, tr, _ := triageRig(t, "", triage.Result{Class: triage.ClassCapability, Diagnosis: "hard"}, nil)
	run := r.twoRoundsThenRed()
	r.nudgedWith(run, 3)
	r.until(r.runIn(run.ID, model.RunWorking))
	r.f.answer(causePR("TestOther", 4))
	r.report(run, donePR)
	r.nudgedWith(run, 4)
	if n := len(tr.requests()); n != 1 {
		t.Errorf("triage runs = %d, want 1 per run", n)
	}
}

func TestTriageEdges(t *testing.T) {
	capability := triage.Result{Class: triage.ClassCapability, Diagnosis: "hard"}

	t.Run("TR-1_a_repeated_red_cause_is_triaged_before_the_breaker", func(t *testing.T) {
		r, tr, _ := triageRig(t, "", capability, nil)
		run := r.startPR("a1", "")
		r.causeRound(run, 1, "TestX")
		r.f.answer(causePR("TestX", 2))
		r.report(run, donePR)
		r.until(func() bool { return len(r.triageClasses("a1")) == 1 })
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if n := len(tr.requests()); n != 1 {
			t.Errorf("triage runs = %d, want 1", n)
		}
		if got := r.events("a1", model.EventBreakerOpened); len(got) != 1 {
			t.Errorf("breaker_opened = %q, want the breaker after the triage", got)
		}
	})

	t.Run("TR-3_flaky_without_a_CI_rerunner_is_capability", func(t *testing.T) {
		r, _, _ := triageRigWith(t, "", &fakeTriager{res: triage.Result{Class: triage.ClassFlaky, Diagnosis: "race"}}, nil)
		run := r.twoRoundsThenRed()
		r.nudgedWith(run, 3)
		if diff := cmp.Diff([]string{string(triage.ClassCapability)}, r.triageClasses("a1")); diff != "" {
			t.Errorf("triage classes (-want +got):\n%s", diff)
		}
	})

	t.Run("TR-5_a_triage_lease_an_earlier_fanind_left_is_failed", func(t *testing.T) {
		r, tr, _ := triageRig(t, "", capability, nil)
		run := r.startPR("a1", "")
		r.redRound(run, 1)
		r.redRound(run, 2)
		if _, err := r.st.TakeLease(t.Context(), store.LeaseRequest{Project: projAlpha, TaskID: "a1",
			Kind: model.LeaseTriage, Term: time.Hour}); err != nil {
			t.Fatal(err)
		}
		r.report(run, donePR)
		r.nudgedWith(run, 3)
		if diff := cmp.Diff([]string{string(triage.ClassFailed)}, r.triageClasses("a1")); diff != "" {
			t.Errorf("triage classes (-want +got):\n%s", diff)
		}
		if got := r.events("a1", model.EventTriaged); len(got) != 1 || got[0] != TriageLostDetail {
			t.Errorf("triaged details = %q, want %q", got, TriageLostDetail)
		}
		if n := len(tr.requests()); n != 0 {
			t.Errorf("triage runs = %d, want none", n)
		}
	})

	t.Run("TR-1_a_triage_that_returns_after_the_task_ended_changes_nothing", func(t *testing.T) {
		tr := &fakeTriager{res: triage.Result{Class: triage.ClassBrief, Diagnosis: diagVague},
			held: make(chan struct{}, 1), release: make(chan struct{})}
		r, _, _ := triageRigWith(t, "", tr, &fakeCIRerun{})
		r.twoRoundsThenRed()
		r.await(tr.held)
		r.cancelTask("a1")
		r.until(r.taskIn("a1", model.TaskCanceled))
		close(tr.release)
		r.until(func() bool {
			held, err := r.st.HasLease(t.Context(), "a1", model.LeaseTriage)
			return err == nil && !held
		})
		r.quiet()
		if got := r.triageClasses("a1"); len(got) != 0 {
			t.Errorf("triage classes = %v, want none after the cancel", got)
		}
		if got := r.task("a1").State; got != model.TaskCanceled {
			t.Errorf("task state = %s, want %s", got, model.TaskCanceled)
		}
	})

	t.Run("TR-5_a_triage_past_its_lease_is_failed_and_its_late_answer_dropped", func(t *testing.T) {
		tr := &fakeTriager{res: triage.Result{Class: triage.ClassBrief, Diagnosis: diagVague},
			held: make(chan struct{}, 1), release: make(chan struct{})}
		r, _, _ := triageRigWith(t, "", tr, &fakeCIRerun{})
		run := r.twoRoundsThenRed()
		r.await(tr.held)
		r.advance(triage.DefaultTimeout + LeaseSlack + time.Minute)
		r.nudgedWith(run, 3)
		close(tr.release)
		r.noBackground() // the late answer has come back and was dropped
		if diff := cmp.Diff([]string{string(triage.ClassFailed)}, r.triageClasses("a1")); diff != "" {
			t.Errorf("triage classes (-want +got):\n%s", diff)
		}
		if got := r.task("a1").State; got == model.TaskNeedsOwner {
			t.Errorf("task state = %s, want the late brief answer dropped", got)
		}
	})

	t.Run("TR-5_a_triage_whose_lease_ended_in_the_store_drops_its_answer", func(t *testing.T) {
		tr := &fakeTriager{res: triage.Result{Class: triage.ClassBrief, Diagnosis: diagVague},
			held: make(chan struct{}, 1), release: make(chan struct{})}
		r, _, _ := triageRigWith(t, "", tr, &fakeCIRerun{})
		r.twoRoundsThenRed()
		r.await(tr.held)
		ls, err := r.st.Leases(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range ls {
			if l.Kind != model.LeaseTriage {
				continue
			}
			if ended, err := r.st.EndLease(t.Context(), l); err != nil || !ended {
				t.Fatalf("EndLease = %v, %v; want true", ended, err)
			}
		}
		close(tr.release)
		r.until(r.logged(LeaseStaleLog))
		if got := r.triageClasses("a1"); len(got) != 0 {
			t.Errorf("triage classes = %v, want none after the lease ended", got)
		}
	})
}

func TestTriageUnwritable(t *testing.T) {
	for _, class := range []triage.Class{triage.ClassBrief, triage.ClassFlaky, triage.ClassCapability} {
		t.Run("TR-5_a_"+string(class)+"_triage_that_cannot_be_recorded_fails_the_step", func(t *testing.T) {
			tr := &fakeTriager{res: triage.Result{Class: class, Diagnosis: "why"},
				held: make(chan struct{}, 1), release: make(chan struct{})}
			r, _, _ := triageRigWith(t, "", tr, &fakeCIRerun{})
			r.twoRoundsThenRed()
			r.await(tr.held)
			r.fault("events", "INSERT")
			close(tr.release)
			r.until(r.logged("apply the triage of " + string(RunID("a1", 1))))
			r.clearFault("events", "INSERT")
			if got := r.triageClasses("a1"); len(got) != 0 {
				t.Errorf("triage classes = %v, want none recorded", got)
			}
		})
	}
}
