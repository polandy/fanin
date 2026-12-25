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

// triageRig is diagnosisRig with a triager that answers res or err.
func triageRig(t *testing.T, upgrade string, res triage.Result, err error) (*mergeRig, *fakeTriager) {
	t.Helper()
	return triageRigWith(t, upgrade, &fakeTriager{res: res, err: err})
}

// triageRigWith is triageRig with the given triager.
func triageRigWith(t *testing.T, upgrade string, tr *fakeTriager) (*mergeRig, *fakeTriager) {
	t.Helper()
	return triageRigLog(t, upgrade, tr, nil)
}

// triageRigLog is triageRigWith with the failed CI log reader fl.
func triageRigLog(t *testing.T, upgrade string, tr *fakeTriager, fl FailLogs) (*mergeRig, *fakeTriager) {
	t.Helper()
	return triageRigMain(t, upgrade, tr, fl, nil)
}

// triageRigMain is triageRigLog with the main-test reader mt.
func triageRigMain(t *testing.T, upgrade string, tr *fakeTriager, fl FailLogs, mt MainTests) (*mergeRig, *fakeTriager) {
	t.Helper()
	cfg := mergeConfig()
	p := &cfg.Projects[0]
	p.Budgets.FixRoundsPerRun = 4
	p.Budgets.MaxRunsPerTask = 4
	p.ModelRules = config.ModelRules{Upgrade: upgrade}
	r := prRig(t, cfg, redPR())
	r.triager = tr
	if fl != nil {
		r.failLog = fl
	}
	r.mainTests = mt
	r.start()
	return r, tr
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
	parallel(t)
	for _, class := range []triage.Class{triage.ClassBrief, triage.ClassEnvironment} {
		t.Run("TR-2_"+string(class)+"_asks_the_owner_with_the_diagnosis_and_starts_no_run", func(t *testing.T) {
			diag := "the cause of " + string(class)
			r, tr := triageRig(t, modelOpus, triage.Result{Class: class, Diagnosis: diag}, nil)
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

func TestTriageCapability(t *testing.T) {
	parallel(t)
	t.Run("TR-4_capability_rolls_over_as_today_with_the_diagnosis_in_the_handover", func(t *testing.T) {
		diag := "the fix needs a schema change the run missed"
		r, _ := triageRig(t, modelOpus, triage.Result{Class: triage.ClassCapability, Diagnosis: diag}, nil)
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
	parallel(t)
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
			r, tr := triageRig(t, "", tc.res, tc.err)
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
	r, tr := triageRig(t, "", triage.Result{Class: triage.ClassCapability, Diagnosis: "hard"}, nil)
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
	parallel(t)
	capability := triage.Result{Class: triage.ClassCapability, Diagnosis: "hard"}

	t.Run("TR-1_a_repeated_red_cause_is_triaged_before_the_breaker", func(t *testing.T) {
		r, tr := triageRig(t, "", capability, nil)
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

	t.Run("TR-5_a_triage_lease_an_earlier_fanind_left_is_failed", func(t *testing.T) {
		r, tr := triageRig(t, "", capability, nil)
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
		r, _ := triageRigWith(t, "", tr)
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
		r, _ := triageRigWith(t, "", tr)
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
		r, _ := triageRigWith(t, "", tr)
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
	parallel(t)
	for _, class := range []triage.Class{triage.ClassBrief, triage.ClassFlaky, triage.ClassCapability} {
		t.Run("TR-5_a_"+string(class)+"_triage_that_cannot_be_recorded_fails_the_step", func(t *testing.T) {
			tr := &fakeTriager{res: triage.Result{Class: class, Diagnosis: "why"},
				held: make(chan struct{}, 1), release: make(chan struct{})}
			r, _ := triageRigWith(t, "", tr)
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

// pwOwnLog is the failed job log of a Playwright run: a Fontconfig warning first, then the failing expect().
const pwOwnLog = "web\te2e\t2026-12-16T09:00:00Z Fontconfig error: No writable cache directories\n" +
	"web\te2e\t2026-12-16T09:00:01Z   1) [chromium] › tests/e2e/a.spec.ts:43:5 › board › shows the card ──────\n" +
	"web\te2e\t2026-12-16T09:00:01Z     Error: expect(locator).toBeVisible()\n" +
	"web\te2e\t2026-12-16T09:00:01Z     Expected: visible\n" +
	"web\te2e\t2026-12-16T09:00:02Z   1 failed\n"

func TestTriageReadsTheFailure(t *testing.T) {
	parallel(t)
	t.Run("TR-8_a_failing_test_of_the_task_is_its_own_failure_not_environment", func(t *testing.T) {
		r, tr := triageRigLog(t, modelOpus, &fakeTriager{res: triage.Result{Class: triage.ClassEnvironment, Diagnosis: "fontconfig"}},
			&fakeFailLog{log: pwOwnLog})
		r.twoRoundsThenRed()
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		if got := tr.requests(); len(got) != 0 {
			t.Errorf("triage runs = %d, want none for a failure the log names", len(got))
		}
		if diff := cmp.Diff([]string{string(triage.ClassCapability)}, r.triageClasses("a1")); diff != "" {
			t.Errorf("triage classes (-want +got):\n%s", diff)
		}
		got := r.events("a1", model.EventTriaged)
		if len(got) != 1 || !strings.Contains(got[0], OwnTestFailure) ||
			!strings.Contains(got[0], "Error: expect(locator).toBeVisible()") || strings.Contains(got[0], "Fontconfig") {
			t.Errorf("triaged details = %q, want the extracted expect() failure", got)
		}
	})

	t.Run("TR-9_an_unreadable_log_says_so_and_is_never_environment", func(t *testing.T) {
		r, tr := triageRigLog(t, modelOpus, &fakeTriager{res: triage.Result{Class: triage.ClassEnvironment, Diagnosis: "x"}},
			&fakeFailLog{err: errors.New("job log gone")})
		r.twoRoundsThenRed()
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		if got := tr.requests(); len(got) != 0 {
			t.Errorf("triage runs = %d, want none for an unreadable log", len(got))
		}
		if diff := cmp.Diff([]string{string(triage.ClassFailed)}, r.triageClasses("a1")); diff != "" {
			t.Errorf("triage classes (-want +got):\n%s", diff)
		}
		if got := r.events("a1", model.EventTriaged); len(got) != 1 || !strings.Contains(got[0], LogsUnreadable) {
			t.Errorf("triaged details = %q, want %q", got, LogsUnreadable)
		}
	})
}

func TestTriageRecordedDecisions(t *testing.T) {
	parallel(t)
	t.Run("TR-10_the_request_carries_the_decisions_the_worker_recorded", func(t *testing.T) {
		r, tr := triageRig(t, "", triage.Result{Class: triage.ClassCapability, Diagnosis: "d"}, nil)
		run := r.startPR("a1", "")
		decideOn(t, r.st, run)
		r.redRound(run, 1)
		r.redRound(run, 2)
		r.report(run, donePR)
		r.nudgedWith(run, 3)
		got := tr.requests()[0].Decisions
		if len(got) != 1 || !strings.Contains(got[0], "parse or read?") || !strings.Contains(got[0], "read") {
			t.Errorf("triage decisions = %q, want the recorded decision with its question and chosen option", got)
		}
	})
}

// see SCENARIOS TR-3
func TestTriageFlakyChecksMain(t *testing.T) {
	parallel(t)
	const (
		diag = "locator.click timed out"
		head = "abc1234"
		log  = "test\tRun tests\t2026-12-01T10:00:00Z --- FAIL: TestGrid (0.01s)\n" +
			"test\tRun tests\t2026-12-01T10:00:00Z FAIL\tex.com/p\t0.1s\n"
	)
	flaky := triage.Result{Class: triage.ClassFlaky, Diagnosis: diag}
	run := func(t *testing.T, mt *fakeMainTests) (*mergeRig, string) {
		r, _ := triageRigMain(t, "", &fakeTriager{res: flaky}, &fakeFailLog{log: log}, mt)
		a1 := r.startPR("a1", "")
		r.redRound(a1, 1)
		r.redRound(a1, 2)
		r.report(a1, donePR)
		return r, r.nudgedWith(a1, 3)
	}

	t.Run("TR-3_a_timeout_red_that_passes_on_main_queues_no_fix_task_and_nudges_the_worker", func(t *testing.T) {
		r, text := run(t, &fakeMainTests{res: MainTest{Head: head, Passed: true}})
		if got := r.fixTasks(); len(got) != 0 {
			t.Errorf("fix tasks = %v, want none", got)
		}
		want := fmt.Sprintf(MainGreenDetail, "ex.com/p.TestGrid", head)
		if !strings.Contains(text, want) {
			t.Errorf("fix nudge = %q, want %q", text, want)
		}
		if got := r.events("a1", model.EventTriaged); len(got) != 1 || !strings.Contains(got[0], want) {
			t.Errorf("triaged events = %v, want one naming %q", got, want)
		}
		if !contains(r.events("a1", model.EventWorkerNudged), string(prompt.NudgeFix)) {
			t.Errorf("nudges = %v, want a fix nudge", r.events("a1", model.EventWorkerNudged))
		}
	})

	t.Run("TR-3_a_timeout_red_that_fails_on_main_too_queues_the_fix_task", func(t *testing.T) {
		r, _ := run(t, &fakeMainTests{res: MainTest{Head: head}})
		if got := r.fixTasks(); len(got) != 1 {
			t.Fatalf("fix tasks = %v, want one", got)
		}
		want := fmt.Sprintf(MainRedDetail, "ex.com/p.TestGrid", head)
		if got := r.events("a1", model.EventTriaged); len(got) != 1 || !strings.Contains(got[0], want) {
			t.Errorf("triaged events = %v, want one naming %q", got, want)
		}
	})

	t.Run("TR-3_an_unreadable_main_result_queues_the_fix_task_as_before", func(t *testing.T) {
		r, _ := run(t, &fakeMainTests{err: errors.New("forge down")})
		if got := r.fixTasks(); len(got) != 1 {
			t.Fatalf("fix tasks = %v, want one", got)
		}
	})
}
