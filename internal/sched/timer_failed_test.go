package sched

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// timerFailed is the event of a timer whose handler failed.
const timerFailed = model.EventType("timer_failed")

// askedText is the question the owner has not answered.
const askedText = "release when?"

// askedOptions are the options of the question.
var askedOptions = []string{"today", "tomorrow"}

// errProbe is the failure of a busy probe: an error of one task's handler, never of the store.
var errProbe = errors.New("probe exploded")

// failingBusy fails the busy probe of the tasks in fail and calls every other run silent.
type failingBusy struct {
	mu   sync.Mutex
	fail map[model.TaskID]bool
}

func (f *failingBusy) Busy(_ context.Context, run model.Run) (BusySignal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail[run.TaskID] {
		return "", errProbe
	}
	return "", nil
}

func (f *failingBusy) set(id model.TaskID, fail bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail[id] = fail
}

// failingTimer is a started harness whose task a1 has a stall timer that fails once it is due.
func failingTimer(t *testing.T) (*harness, *failingBusy, model.Run) {
	t.Helper()
	h := newHarness(t, testConfig())
	fb := &failingBusy{fail: map[model.TaskID]bool{"a1": true}}
	h.busy = fb
	h.start()
	return h, fb, h.startOwner("a1")
}

// retryIn checks that a1's stall timer is tried again want from now.
func (h *harness) retryIn(want time.Duration) {
	h.t.Helper()
	if got := h.timers("a1")[TimerStall].Sub(h.clk.Now()); got != want {
		h.t.Fatalf("the failed timer is tried again in %v, want %v", got, want)
	}
}

// failedOnce checks that a1 has exactly one timer_failed event, which names the timer and the error.
func (h *harness) failedOnce() {
	h.t.Helper()
	got := h.events("a1", timerFailed)
	if len(got) != 1 || !strings.Contains(got[0], TimerStall) || !strings.Contains(got[0], errProbe.Error()) {
		h.t.Fatalf("%s events = %q, want one naming %s and %q", timerFailed, got, TimerStall, errProbe)
	}
}

// see SCENARIOS WD-41
func TestTimerFailure(t *testing.T) {
	parallel(t)
	t.Run("WD-41_a_failing_timer_lets_a_queued_task_start", func(t *testing.T) {
		h, _, _ := failingTimer(t)
		h.clk.Advance(stallAfter)
		h.addTask(ownerTask("a2"))
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.quiet()
		h.failedOnce()
		if n := h.failures(); n != 0 {
			t.Errorf("failed steps = %d, want none: the project is not held", n)
		}
	})

	t.Run("WD-41_a_failing_timer_lets_the_due_timer_of_another_task_fire", func(t *testing.T) {
		h, _, _ := failingTimer(t)
		other := h.startOwner("a2")
		h.advance(stallAfter)
		h.until(h.runIn(other.ID, model.RunStalled))
		h.failedOnce()
	})

	t.Run("WD-41_a_repeated_failure_adds_no_event_and_waits_longer_each_time", func(t *testing.T) {
		h, _, run := failingTimer(t)
		h.advance(stallAfter)
		for _, wait := range []time.Duration{RetryAfter, 2 * RetryAfter, 4 * RetryAfter, 8 * RetryAfter} {
			h.retryIn(wait)
			h.failedOnce()
			h.advance(wait)
		}
		h.failedOnce()
		if got := h.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run = %s, want working: a failed handler ends nothing", got)
		}
	})

	t.Run("WD-41_a_handler_that_succeeds_again_ends_the_wait", func(t *testing.T) {
		h, fb, run := failingTimer(t)
		h.advance(stallAfter)
		h.advance(RetryAfter)
		h.retryIn(2 * RetryAfter)
		fb.set("a1", false)
		h.advance(2 * RetryAfter)
		h.until(h.runIn(run.ID, model.RunStalled))
		h.failedOnce()
		h.retryIn(stallAfter)
		fb.set("a1", true)
		h.progress(run)
		h.advance(stallAfter)
		h.retryIn(RetryAfter)
		if got := h.events("a1", timerFailed); len(got) != 2 {
			t.Errorf("%s events = %q, want a second one for the new failure", timerFailed, got)
		}
	})

	t.Run("WD-41_a_restart_between_two_failures_keeps_the_wait_and_the_one_event", func(t *testing.T) {
		h, _, _ := failingTimer(t)
		h.advance(stallAfter)
		h.advance(RetryAfter)
		h.restart()
		h.quiet()
		h.retryIn(2 * RetryAfter)
		h.advance(2 * RetryAfter)
		h.retryIn(4 * RetryAfter)
		h.failedOnce()
	})

	for _, tc := range []struct {
		name string
		op   string
		fail bool
	}{
		{"an_unwritable_handler", sqlDelete, false},
		{"an_unrecordable_failure", sqlInsert, true},
	} {
		t.Run("WD-41_"+tc.name+"_still_holds_the_project", func(t *testing.T) {
			h, fb, _ := failingTimer(t)
			fb.set("a1", tc.fail)
			h.unchecked.Store(true)
			h.fault(tableTimers, tc.op)
			h.clk.Advance(stallAfter)
			h.until(h.logged(stepFailed))
			h.addTask(ownerTask("a2"))
			h.onLoop(func(context.Context) {
				if !h.s.errHeld(projAlpha) {
					t.Error("project alpha is not held on a store fault")
				}
			})
			if n := len(h.runs("a2")); n != 0 {
				t.Errorf("runs of a2 = %d, want none while the project is held", n)
			}
			if got := h.events("a1", timerFailed); len(got) != 0 {
				t.Errorf("%s events = %q, want none for a store fault", timerFailed, got)
			}
			fb.set("a1", false)
			h.clearFault(tableTimers, tc.op)
			h.clk.Advance(RetryAfter)
			h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		})
	}
}

// see SCENARIOS WD-41
func TestTimerFailureUnit(t *testing.T) {
	t.Run("WD-41_the_wait_stops_growing_at_its_limit", func(t *testing.T) {
		h, _, _ := failingTimer(t)
		h.unchecked.Store(true)
		h.advance(stallAfter)
		var got time.Duration
		for range 10 {
			due := h.timers("a1")[TimerStall]
			got = due.Sub(h.clk.Now())
			h.advance(got)
		}
		if want := 30 * time.Minute; got != want {
			t.Errorf("the tenth wait = %v, want the limit %v", got, want)
		}
	})
	t.Run("WD-41_a_failing_timer_without_a_task_holds_its_project", func(t *testing.T) {
		st := openStore(t)
		armAt(t, st, "", TimerBaseWatch, epoch)
		tm, host := newUnitTimers(t, Deps{Store: st})
		host.fireErr = errProbe
		if err := tm.fireTimers(t.Context()); err != nil || len(host.heldErr) != 1 || !errors.Is(host.heldErr[0], errProbe) {
			t.Errorf("fireTimers = %v with %v held, want the probe error held", err, host.heldErr)
		}
	})
}

// ask is how a case puts its question to the owner; it returns once a1 is needs_owner.
type ask func(h *harness, svc *owner.Service, run model.Run)

func askTool(h *harness, svc *owner.Service, run model.Run) {
	h.t.Helper()
	if _, err := svc.AskRun(h.t.Context(), model.OwnerQuestion{Cause: model.StopOther, TaskID: "a1", RunID: run.ID,
		Kind: model.QuestionTool, Question: askedText, Options: []model.Option{{Label: askedOptions[0]}, {Label: askedOptions[1]}}}); err != nil {
		h.t.Fatal(err)
	}
}

// askToolWorkOn asks a tool question the worker works through, so it moves no worker_max_wall (SCENARIOS WD-43).
func askToolWorkOn(h *harness, svc *owner.Service, run model.Run) {
	h.t.Helper()
	askTool(h, svc, run)
	h.advance(time.Minute)
	h.beat(run, model.ProgressHook)
}

func askDialog(h *harness, svc *owner.Service, run model.Run) {
	h.t.Helper()
	if _, err := svc.AskDialog(h.t.Context(), owner.Dialog{TaskID: "a1", RunID: run.ID, Text: askedText,
		Options: askedOptions}); err != nil {
		h.t.Fatal(err)
	}
}

func askStuck(h *harness, svc *owner.Service, _ model.Run) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskStateCause(ctx, "a1", model.TaskNeedsOwner, model.StopWorker, "blocked: release when?")
	})
	if _, err := svc.AskStuck(h.t.Context(), "a1", model.StopWorker); err != nil {
		h.t.Fatal(err)
	}
}

// see SCENARIOS WD-40
func TestTimeoutWhileOwnerAsked(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name    string
		maxRuns int
		state   runtime.RunEvent
		ask     ask
		// after is when the timer ends the run; answer is the option that starts the next run.
		after  time.Duration
		answer string
	}{
		{"wall_with_a_tool_question_on_the_last_run", 1, runtime.RunEvent{Type: runtime.RunEventWorking}, askToolWorkOn, wallMax, owner.StuckRedirect},
		{"wall_with_a_tool_question_and_runs_left", 3, runtime.RunEvent{Type: runtime.RunEventWorking}, askToolWorkOn, wallMax, owner.StuckRedirect},
		{"timeout_with_a_tool_question_and_runs_left", 3, idle(), askTool, workerTimeout, owner.StuckRedirect},
		{"timeout_with_a_dialog_question", 1, idle(), askDialog, workerTimeout, owner.StuckRedirect},
		{"wall_with_a_stuck_question", 1, runtime.RunEvent{Type: runtime.RunEventWorking}, askStuck, wallMax, owner.StuckResume},
	} {
		t.Run("WD-40_"+tc.name, func(t *testing.T) {
			cfg := wallConfig()
			cfg.Projects[0].Budgets.MaxRunsPerTask = tc.maxRuns
			h := newHarness(t, cfg)
			svc := h.withOwner()
			h.start()
			run := h.startOwner("a1")
			h.send(run.Worker.Agent, tc.state)
			tc.ask(h, svc, run)
			h.until(h.taskIn("a1", model.TaskNeedsOwner))
			h.advance(workerTimeout)
			h.advance(tc.after - workerTimeout)
			h.until(h.runIn(run.ID, model.RunTimedOut))
			h.quiet()

			if got := h.task("a1").State; got != model.TaskNeedsOwner {
				t.Errorf("task = %s, want %s", got, model.TaskNeedsOwner)
			}
			if got := h.timers("a1"); len(got) != 0 {
				t.Errorf("timers = %v, want none", got)
			}
			if n := len(h.runs("a1")); n != 1 {
				t.Errorf("runs = %d, want no fresh run before the answer", n)
			}
			if n := h.failures(); n != 0 || len(h.events("a1", timerFailed)) != 0 {
				t.Errorf("%d failed steps, events %q; want no forbidden transition tried", n, h.events("a1", timerFailed))
			}
			qs := h.openQuestions()
			if len(qs) != 1 || !strings.Contains(qs[0].Question, askedText) {
				t.Fatalf("open questions = %+v, want the one the task waits on", qs)
			}
			n := 0
			for i, l := range labels(qs[0]) {
				if l == tc.answer {
					n = i + 1
				}
			}
			if n == 0 {
				t.Fatalf("options = %q, want %q", labels(qs[0]), tc.answer)
			}
			if _, err := svc.AnswerText(h.t.Context(), "a1", string(rune('0'+n)), "after the audit", owner.Ref{}); err != nil {
				t.Fatalf("answer: %v", err)
			}
			h.until(h.runIn(RunID("a1", 2), model.RunWorking))
			if got := h.startSpec(AgentName("a1", 2)).Prompt; !strings.Contains(got, "after the audit") {
				t.Errorf("next prompt lacks the answer:\n%s", got)
			}
		})
	}

	t.Run("WD-40_a_question_with_options_keeps_them_in_its_text", func(t *testing.T) {
		h := newHarness(t, wallConfig())
		svc := h.withOwner()
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, idle())
		askTool(h, svc, run)
		h.advance(workerTimeout)
		h.until(h.runIn(run.ID, model.RunTimedOut))
		q := h.stuckQuestion("a1")
		if !strings.Contains(q.Question, strings.Join(askedOptions, ", ")) {
			t.Errorf("question = %q, want the options it had", q.Question)
		}
		if diff := cmp.Diff([]string{owner.StuckCancel, owner.StuckRedirect}, labels(q)); diff != "" {
			t.Errorf("options (-want +got):\n%s", diff)
		}
		if got := q.Options[q.Recommended].Label; got != owner.StuckRedirect {
			t.Errorf("recommended = %q, want %q", got, owner.StuckRedirect)
		}
	})
}

// see SCENARIOS WD-41
func TestTimerFailureUnrecorded(t *testing.T) {
	parallel(t)
	h, q := queryFaulted(t, testConfig())
	h.start()
	h.startOwner("a1")
	tm := store.Timer{ID: "tm1", Project: projAlpha, TaskID: "a1", Kind: TimerStall, DueAt: h.clk.Now()}
	for name, match := range map[string]string{"events": "FROM events e WHERE", "timers": "FROM " + tableTimers} {
		t.Run("WD-41_unreadable_"+name+"_are_an_error_that_keeps_the_cause", func(t *testing.T) {
			err := h.failedOn(q, match, 0, func(ctx context.Context) error { return h.s.putOff(ctx, tm, errProbe) })
			if !errors.Is(err, errProbe) || !errors.Is(err, errStoreFault) {
				t.Errorf("putOff = %v, want the probe error and the store fault", err)
			}
		})
	}
}

// see SCENARIOS WD-40
func TestTimeoutWhileOwnerAskedFaults(t *testing.T) {
	parallel(t)
	asked := func(t *testing.T, ask ask) (*harness, *queryFault, model.Run) {
		h, q := queryFaulted(t, wallConfig())
		svc := h.withOwner()
		h.start()
		run := h.startOwner("a1")
		h.send(run.Worker.Agent, idle())
		ask(h, svc, run)
		return h, q, run
	}
	kept := func(t *testing.T, h *harness, run model.Run) {
		t.Helper()
		if got := h.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run = %s, want working", got)
		}
		if qs := h.openQuestions(); len(qs) != 1 || qs[0].Kind == model.QuestionStuck {
			t.Errorf("open questions = %+v, want the one it had", qs)
		}
	}
	for name, match := range map[string]string{"timers": "FROM " + tableTimers, "task": "FROM tasks", "questions": "FROM " + tableQuestions} {
		t.Run("WD-40_unreadable_"+name+"_end_nothing", func(t *testing.T) {
			h, q, run := asked(t, askTool)
			task := h.task("a1")
			err := h.failedOn(q, match, 0, func(ctx context.Context) error {
				return h.s.endAsked(ctx, h.alpha(), task, run, timeoutReason)
			})
			if !errors.Is(err, errStoreFault) {
				t.Errorf("endAsked = %v, want %v", err, errStoreFault)
			}
			kept(t, h, run)
		})
	}
	for _, tc := range []struct {
		name  string
		fault func(h *harness)
		ask   ask
	}{
		{"run_state", func(h *harness) { h.fault("runs", sqlUpdate) }, askTool},
		{"new_question", func(h *harness) { h.fault(tableQuestions, sqlInsert) }, askTool},
		{"closed_question", func(h *harness) { h.fault(tableQuestions, sqlUpdate) }, askDialog},
	} {
		t.Run("WD-40_unwritable_"+tc.name+"_ends_nothing", func(t *testing.T) {
			h, _, run := asked(t, tc.ask)
			tc.fault(h)
			task := h.task("a1")
			var err error
			h.onLoop(func(ctx context.Context) { err = h.s.endAsked(ctx, h.alpha(), task, run, timeoutReason) })
			if !store.IsFault(err) {
				t.Errorf("endAsked = %v, want a store fault", err)
			}
			kept(t, h, run)
		})
	}
	t.Run("WD-40_an_answer_that_came_first_keeps_the_run", func(t *testing.T) {
		h := newHarness(t, wallConfig())
		h.start()
		run := h.startOwner("a1")
		task := h.task("a1")
		task.State = model.TaskNeedsOwner
		var err error
		h.onLoop(func(ctx context.Context) { err = h.s.endAsked(ctx, h.alpha(), task, run, timeoutReason) })
		if err != nil || h.run(run.ID).State != model.RunWorking || len(h.timers("a1")) == 0 {
			t.Errorf("endAsked = %v, run %s, timers %v; want the run and its timers kept", err, h.run(run.ID).State, h.timers("a1"))
		}
	})
}
