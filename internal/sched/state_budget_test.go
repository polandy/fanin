package sched

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// testStateBudgets are the schema defaults of budgets.state.
var testStateBudgets = config.StateBudgets{Reported: config.Duration(2 * time.Minute),
	GateRead: config.Duration(2 * time.Minute), ReviewStart: config.Duration(10 * time.Minute),
	CIPending: config.Duration(2 * time.Hour), CIBacklog: config.Duration(8 * time.Hour), QueuedBlocked: config.Duration(24 * time.Hour),
	OwnerReminder: config.Duration(24 * time.Hour)}

const budgetTask = model.TaskID("b1")

// budgetRig drives the state budget of one scheduler on a real store and the manual clock, without its loop: the
// test feeds each new store event to the budget as the loop would and fires the due timers.
type budgetRig struct {
	h      *harness
	s      *Scheduler
	cursor int64
	// sw is the running daemon's drain switch; a restart gets a fresh one.
	sw *drain.State
}

func newBudgetRig(t *testing.T) *budgetRig {
	t.Helper()
	cfg := testConfig()
	cfg.Projects[0].Budgets.State = testStateBudgets
	h := newHarness(t, cfg)
	h.withOwner()
	r := &budgetRig{h: h}
	r.restart()
	return r
}

// restart builds a fresh scheduler on the same store and runs the budget's start pass, as Run does.
func (r *budgetRig) restart() {
	r.h.t.Helper()
	r.sw = drain.New()
	s, err := New(withRequired(r.h.t, Deps{Drain: r.sw, Config: r.h.cfg, Store: r.h.st, Clock: r.h.clk, Owner: r.h.questions, Notify: r.h.nt,
		Stats: r.h.stats, Log: slog.New(slog.DiscardHandler)}))
	if err != nil {
		r.h.t.Fatal(err)
	}
	r.s = s
	r.syncDrains()
	if err := s.armAllBudgets(r.h.t.Context()); err != nil {
		r.h.t.Fatal(err)
	}
	r.sync()
}

// syncDrains runs the step's two drain reads, as the loop does before it fires timers.
func (r *budgetRig) syncDrains() {
	r.h.t.Helper()
	if err := r.s.syncDeployDrain(r.h.t.Context()); err != nil {
		r.h.t.Fatal(err)
	}
	if err := r.s.syncDrain(r.h.t.Context()); err != nil {
		r.h.t.Fatal(err)
	}
}

// sync hands every store event since the last sync to the budget, in append order.
func (r *budgetRig) sync() {
	r.h.t.Helper()
	ctx := r.h.t.Context()
	evs, err := r.h.st.EventsAfter(ctx, r.cursor, 1000)
	if err != nil {
		r.h.t.Fatal(err)
	}
	for _, ev := range evs {
		r.cursor = ev.Seq
		if err := r.s.budgetOnEvent(ctx, ev); err != nil {
			r.h.t.Fatalf("budget on %s: %v", ev.Type, err)
		}
	}
}

// at moves the clock to d after the epoch, fires the due timers and syncs what they wrote.
func (r *budgetRig) at(d time.Duration) {
	r.h.t.Helper()
	if now := r.h.clk.Now(); epoch.Add(d).After(now) {
		r.h.clk.Advance(epoch.Add(d).Sub(now))
	}
	r.syncDrains()
	if err := r.s.fireTimers(r.h.t.Context()); err != nil {
		r.h.t.Fatal(err)
	}
	r.sync()
}

// do runs fn in one transaction and syncs the events it appended.
func (r *budgetRig) do(fn func(ctx context.Context, tx *store.Tx) error) {
	r.h.t.Helper()
	r.h.tx(fn)
	r.sync()
}

func (r *budgetRig) event(typ model.EventType, detail string, attrs model.Attrs) {
	r.h.t.Helper()
	r.do(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: projAlpha, TaskID: budgetTask, Detail: detail,
			Attrs: attrs})
		return err
	})
}

func (r *budgetRig) questions() []model.OwnerQuestion {
	var out []model.OwnerQuestion
	for _, q := range r.h.openQuestions() {
		if q.Kind == model.QuestionBudget {
			out = append(out, q)
		}
	}
	return out
}

func (r *budgetRig) exceeded() []model.Event {
	return r.h.eventsOf(budgetTask, model.EventBudgetExceeded)
}

func (r *budgetRig) due() time.Time {
	return r.h.timers(budgetTask)[TimerStateBudget]
}

// state moves the task to each state in turn.
func (r *budgetRig) state(states ...model.TaskState) {
	r.h.t.Helper()
	for _, st := range states {
		r.do(func(ctx context.Context, tx *store.Tx) error { return tx.SetTaskState(ctx, budgetTask, st, "test") })
	}
}

// runTo creates run 1 and moves it through states.
func (r *budgetRig) runTo(states ...model.RunState) {
	r.h.t.Helper()
	id := RunID(budgetTask, 1)
	r.do(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateRun(ctx, model.Run{ID: id, TaskID: budgetTask, Number: 1, Slot: 1, Token: "t",
			Worker: model.Worker{Agent: AgentName(budgetTask, 1)}}); err != nil {
			return err
		}
		for _, st := range states {
			if err := tx.SetRunState(ctx, id, st, ""); err != nil {
				return err
			}
		}
		return nil
	})
}

// verdict appends a gate_verdict of run 1's PR.
func (r *budgetRig) verdict(v model.GateVerdict) {
	r.h.t.Helper()
	v.Gate, v.PR, v.Head, v.At = string(config.ForgeGitHub), heldPR, "abc", r.h.clk.Now()
	detail, attrs, err := v.Record()
	if err != nil {
		r.h.t.Fatal(err)
	}
	r.event(model.EventGateVerdict, detail, attrs)
}

func noReviewVerdict() model.GateVerdict {
	return model.GateVerdict{State: model.VerdictRed, Reason: model.ReasonReviewNotReady,
		Summary: "RED: " + gate.NoReviewPrefix + "abc"}
}

// budgetCases seed budgetTask into each budget phase at the epoch; progress is a real progress event of the phase.
func budgetCases() []struct {
	name     string
	limit    time.Duration
	phase    model.BudgetPhase
	seed     func(r *budgetRig)
	progress func(r *budgetRig)
	reminder bool
} {
	return []struct {
		name     string
		limit    time.Duration
		phase    model.BudgetPhase
		seed     func(r *budgetRig)
		progress func(r *budgetRig)
		reminder bool
	}{
		{name: "reported_not_gating", limit: 2 * time.Minute, phase: model.PhaseReported,
			seed: func(r *budgetRig) {
				r.state(model.TaskRunning)
				r.runTo(model.RunWorking, model.RunReported)
				r.event(model.EventResultReported, "done_pr", nil)
			},
			progress: func(r *budgetRig) { r.event(model.EventResultReported, "done_pr", nil) }},
		{name: "gate_read_pending", limit: 2 * time.Minute, phase: model.PhaseGateRead,
			seed: func(r *budgetRig) {
				r.state(model.TaskRunning)
				r.runTo(model.RunWorking, model.RunReported)
				r.state(model.TaskGating)
			},
			progress: func(r *budgetRig) { r.event(model.EventGateRetried, "gate retried by the owner", nil) }},
		{name: "green_without_review_start", limit: 10 * time.Minute, phase: model.PhaseReviewStart,
			seed: func(r *budgetRig) {
				r.state(model.TaskRunning)
				r.runTo(model.RunWorking, model.RunReported)
				r.state(model.TaskGating)
				r.verdict(noReviewVerdict())
			},
			progress: func(r *budgetRig) { r.event(model.EventReviewFailed, "review failed", nil) }},
		{name: "ci_pending_without_status_change", limit: 2 * time.Hour, phase: model.PhaseCIPending,
			seed: func(r *budgetRig) {
				r.state(model.TaskRunning)
				r.runTo(model.RunWorking, model.RunReported)
				r.state(model.TaskGating)
				r.do(func(ctx context.Context, tx *store.Tx) error {
					_, err := tx.ArmTimer(ctx, store.Timer{Project: projAlpha, TaskID: budgetTask, Kind: gate.TimerWait,
						DueAt: epoch.Add(1000 * time.Hour)})
					return err
				})
				// The gate wait arms no event: the gate_read budget fires first and finds the CI wait.
				r.at(2 * time.Minute)
			},
			progress: func(r *budgetRig) {
				r.verdict(model.GateVerdict{State: model.VerdictRed, Reason: model.ReasonCIRed, Summary: "RED: failed: ci"})
			}},
		{name: "queued_blocked_by_after", limit: 24 * time.Hour, phase: model.PhaseQueuedBlocked,
			seed: func(r *budgetRig) {
				r.do(func(ctx context.Context, tx *store.Tx) error {
					_, err := tx.RecordQueueWait(ctx, projAlpha, budgetTask, model.WaitPredecessor, "waits on a0")
					return err
				})
			},
			progress: func(r *budgetRig) {
				r.do(func(ctx context.Context, tx *store.Tx) error {
					_, err := tx.RecordQueueWait(ctx, projAlpha, budgetTask, model.WaitActivePR, "waits on PR #7")
					return err
				})
			}},
		{name: "needs_owner_not_retryable_reminds", limit: 24 * time.Hour, phase: model.PhaseOwnerWait, reminder: true,
			seed: func(r *budgetRig) {
				r.state(model.TaskRunning, model.TaskNeedsOwner)
			},
			progress: func(r *budgetRig) { r.event(model.EventQuestionAnswered, "later", nil) }},
	}
}

// see SCENARIOS WD-28
func TestStateBudget(t *testing.T) {
	parallel(t)
	for _, c := range budgetCases() {
		t.Run("WD-28_"+c.name+"_exactly_one_alarm_at_the_budget_none_later", func(t *testing.T) {
			r := newBudgetRig(t)
			r.h.addTask(ownerTask(budgetTask))
			r.sync()
			c.seed(r)
			if got, want := r.due(), epoch.Add(c.limit); !got.Equal(want) {
				t.Fatalf("state_budget due = %v, want %v", got, want)
			}
			r.at(c.limit - time.Second)
			if n := len(r.exceeded()); n != 0 {
				t.Fatalf("budget_exceeded before the budget = %d, want 0", n)
			}
			r.at(c.limit)
			ev := r.exceeded()
			if len(ev) != 1 || ev[0].Attrs[model.AttrBudgetPhase] != string(c.phase) {
				t.Fatalf("budget_exceeded = %+v, want one of phase %s", ev, c.phase)
			}
			if c.reminder {
				if n := len(r.questions()); n != 0 {
					t.Errorf("budget questions = %d, want none: an owner wait gets a reminder", n)
				}
				notes := r.h.nt.sent()
				if len(notes) != 1 || notes[0].TaskID != budgetTask {
					t.Errorf("notes = %+v, want one reminder of %s", notes, budgetTask)
				}
			} else {
				qs := r.questions()
				if len(qs) != 1 || !strings.Contains(qs[0].Question, string(c.phase)) ||
					strings.EqualFold(qs[0].Options[qs[0].Recommended].Label, "resume") {
					t.Fatalf("budget questions = %+v, want one naming %s that never recommends resume", qs, c.phase)
				}
			}
			if !r.due().IsZero() {
				t.Errorf("state_budget still armed at %v after it ran over", r.due())
			}
			r.at(10 * c.limit)
			if n, q := len(r.exceeded()), len(r.questions()); n != 1 || (!c.reminder && q != 1) {
				t.Errorf("after more waiting: %d budget_exceeded, %d questions; want still one of each", n, q)
			}
			if r.h.stats.StateBudgetExceeded(c.phase) != 1 {
				t.Errorf("fanin_state_budget_exceeded_total{phase=%s} = %d, want 1", c.phase,
					r.h.stats.StateBudgetExceeded(c.phase))
			}
		})

		t.Run("WD-28_"+c.name+"_a_progress_event_before_the_budget_moves_it", func(t *testing.T) {
			r := newBudgetRig(t)
			r.h.addTask(ownerTask(budgetTask))
			r.sync()
			c.seed(r)
			r.at(c.limit - time.Second)
			c.progress(r)
			r.at(c.limit)
			if n := len(r.exceeded()); n != 0 {
				t.Fatalf("budget_exceeded = %d at the old budget, want 0: progress came a second before", n)
			}
			if got, want := r.due(), epoch.Add(2*c.limit-time.Second); !got.Equal(want) {
				t.Errorf("state_budget due = %v, want %v", got, want)
			}
		})

		t.Run("WD-28_"+c.name+"_a_restart_keeps_the_deadline", func(t *testing.T) {
			r := newBudgetRig(t)
			r.h.addTask(ownerTask(budgetTask))
			r.sync()
			c.seed(r)
			r.at(c.limit / 2)
			r.restart()
			if got, want := r.due(), epoch.Add(c.limit); !got.Equal(want) {
				t.Fatalf("state_budget due after a restart = %v, want %v", got, want)
			}
			r.at(c.limit)
			if n := len(r.exceeded()); n != 1 {
				t.Fatalf("budget_exceeded = %d, want 1", n)
			}
			r.restart()
			r.at(3 * c.limit)
			if n := len(r.exceeded()); n != 1 {
				t.Errorf("budget_exceeded after a second restart = %d, want still 1", n)
			}
		})
	}

	t.Run("WD-28_a_held_go_wait_asks_nothing_and_has_no_budget", func(t *testing.T) {
		r := newBudgetRig(t)
		r.h.addTask(ownerTask(budgetTask))
		r.sync()
		r.state(model.TaskRunning)
		r.runTo(model.RunWorking, model.RunReported)
		r.state(model.TaskGating)
		r.verdict(model.GateVerdict{State: model.VerdictGreen, Ready: true, Summary: "GREEN; waits for the go"})
		if !r.due().IsZero() {
			t.Errorf("state_budget armed at %v for a task waiting for the go", r.due())
		}
		r.at(72 * time.Hour)
		if n, q := len(r.exceeded()), len(r.questions()); n != 0 || q != 0 {
			t.Errorf("go wait: %d budget_exceeded, %d questions; want none", n, q)
		}
		if got := r.h.task(budgetTask).StateSince; !got.Equal(epoch) {
			t.Errorf("state_since = %v, want %v: the age stays readable", got, epoch)
		}
	})

	t.Run("WD-28_reconciled_is_no_progress", func(t *testing.T) {
		r := newBudgetRig(t)
		r.h.addTask(ownerTask(budgetTask))
		r.sync()
		r.state(model.TaskRunning, model.TaskNeedsOwner)
		r.at(time.Hour)
		r.event(model.EventReconciled, "no question: asked again", nil)
		if got, want := r.due(), epoch.Add(24*time.Hour); !got.Equal(want) {
			t.Errorf("state_budget due after reconciled = %v, want %v", got, want)
		}
	})

	t.Run("WD-28_a_timer_that_fires_before_the_budget_is_armed_again_at_the_budget", func(t *testing.T) {
		r := newBudgetRig(t)
		r.h.addTask(ownerTask(budgetTask))
		r.sync()
		r.state(model.TaskRunning, model.TaskNeedsOwner)
		armed, err := r.h.st.ArmedTimers(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(armed, func(tm store.Timer) bool { return tm.Kind == TimerStateBudget })
		if i < 0 {
			t.Fatalf("armed timers = %+v, want a state_budget", armed)
		}
		if err := r.s.fireStateBudget(t.Context(), r.h.cfg.Projects[0], armed[i]); err != nil {
			t.Fatal(err)
		}
		if got, want := r.due(), epoch.Add(24*time.Hour); !got.Equal(want) {
			t.Errorf("state_budget due after an early fire = %v, want %v", got, want)
		}
		if n := len(r.exceeded()); n != 0 {
			t.Errorf("budget_exceeded = %d, want 0 before the budget", n)
		}
	})

	t.Run("WD-28_a_retryable_stop_has_no_budget", func(t *testing.T) {
		r := newBudgetRig(t)
		r.h.addTask(ownerTask(budgetTask))
		r.sync()
		r.state(model.TaskRunning)
		r.do(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskStateCause(ctx, budgetTask, model.TaskNeedsOwner, model.StopTransient, "rate limited")
		})
		if !r.due().IsZero() {
			t.Errorf("state_budget armed at %v for a retryable stop", r.due())
		}
	})

	t.Run("WD-28_progress_closes_the_open_budget_question", func(t *testing.T) {
		r := newBudgetRig(t)
		r.h.addTask(ownerTask(budgetTask))
		r.sync()
		r.do(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.RecordQueueWait(ctx, projAlpha, budgetTask, model.WaitPredecessor, "waits on a0")
			return err
		})
		r.at(24 * time.Hour)
		if n := len(r.questions()); n != 1 {
			t.Fatalf("budget questions = %d, want 1", n)
		}
		r.state(model.TaskRunning)
		if n := len(r.questions()); n != 0 {
			t.Errorf("budget questions after the task started = %d, want 0", n)
		}
	})
}

// see SCENARIOS WD-28: the loop records the queue wait behind a live predecessor and arms no budget for it.
func TestStateBudgetLoop(t *testing.T) {
	parallel(t)
	t.Run("WD-28_the_loop_asks_nothing_about_a_task_queued_behind_a_live_predecessor", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].Budgets.State = testStateBudgets
		cfg.Projects[0].LoopStallAfter = config.Duration(1000 * time.Hour)
		h := newHarness(t, cfg)
		h.withOwner()
		h.seedOpenPR("a1", model.TaskGating)
		waiter := ownerTask("a2")
		waiter.After = []model.TaskID{"a1"}
		h.addTask(waiter)
		h.start()
		h.until(func() bool { return len(h.eventsOf("a2", model.EventQueueWaiting)) > 0 })
		h.advance(72 * time.Hour)
		if n := len(h.eventsOf("a2", model.EventBudgetExceeded)); n != 0 {
			t.Errorf("budget_exceeded of a2 = %d, want none: a1 drives the chain", n)
		}
		if due := h.timers("a2")[TimerStateBudget]; !due.IsZero() {
			t.Errorf("state_budget of a2 armed at %v, want none", due)
		}
	})
}

// closeFault fails the next fails CloseBudget calls.
type closeFault struct {
	Questions
	fails int
}

func (c *closeFault) CloseBudget(ctx context.Context, id model.TaskID) error {
	if c.fails > 0 {
		c.fails--
		return errors.New("store unreadable")
	}
	return c.Questions.CloseBudget(ctx, id)
}

// see SCENARIOS WD-28
func TestStateBudgetFaults(t *testing.T) {
	parallel(t)
	setup := func(t *testing.T) (*budgetRig, *closeFault) {
		r := newBudgetRig(t)
		f := &closeFault{Questions: r.h.questions}
		r.h.questions = f
		r.restart()
		r.h.addTask(ownerTask(budgetTask))
		r.sync()
		r.do(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.RecordQueueWait(ctx, projAlpha, budgetTask, model.WaitPredecessor, "waits on a0")
			return err
		})
		r.at(24 * time.Hour)
		if n := len(r.questions()); n != 1 {
			t.Fatalf("budget questions = %d, want 1", n)
		}
		return r, f
	}

	t.Run("WD-28_a_failed_arm_never_fails_the_event_and_the_next_timer_pass_arms_it", func(t *testing.T) {
		r, f := setup(t)
		f.fails = 1
		r.state(model.TaskRunning)
		if n := len(r.questions()); n != 1 {
			t.Fatalf("budget questions = %d, want the unclosed one", n)
		}
		r.at(25 * time.Hour)
		if n := len(r.questions()); n != 0 {
			t.Errorf("budget questions after the timer pass = %d, want 0", n)
		}
	})

	t.Run("WD-28_an_owed_budget_that_fails_again_fails_the_timer_pass_and_stays_owed", func(t *testing.T) {
		r, f := setup(t)
		f.fails = 2
		r.state(model.TaskRunning)
		if err := r.s.fireTimers(t.Context()); err == nil {
			t.Fatal("fireTimers = nil, want the owed arm's error")
		}
		r.at(25 * time.Hour)
		if n := len(r.questions()); n != 0 {
			t.Errorf("budget questions after the next pass = %d, want 0", n)
		}
	})
}

// see SCENARIOS WD-28
func TestStateBudgetWithoutOwner(t *testing.T) {
	parallel(t)
	t.Run("WD-28_without_an_owner_channel_the_alarm_is_a_note", func(t *testing.T) {
		r := newBudgetRig(t)
		r.h.questions = nil
		r.restart()
		r.h.addTask(ownerTask(budgetTask))
		r.sync()
		r.state(model.TaskRunning)
		r.runTo(model.RunWorking, model.RunReported)
		r.event(model.EventResultReported, "done_pr", nil)
		r.at(2 * time.Minute)
		if n := len(r.exceeded()); n != 1 {
			t.Fatalf("budget_exceeded = %d, want 1", n)
		}
		if notes := r.h.nt.sent(); len(notes) != 1 || !strings.Contains(notes[0].Text, string(model.PhaseReported)) {
			t.Errorf("notes = %+v, want one naming %s", notes, model.PhaseReported)
		}
		r.state(model.TaskGating)
		if n := len(r.h.eventsOf(budgetTask, model.EventBudgetExceeded)); n != 1 {
			t.Errorf("budget_exceeded = %d, want still 1", n)
		}
	})
}

// see SCENARIOS WD-28: an unreadable store is an error of the budget, never a verdict.
func TestStateBudgetUnreadableStore(t *testing.T) {
	cfg := testConfig()
	cfg.Projects[0].Budgets.State = testStateBudgets
	clk := clock.NewManual(epoch)
	s, err := New(withRequired(t, Deps{Config: cfg, Store: closedStore(t, clk), Clock: clk, Log: slog.New(slog.DiscardHandler)}))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	p := cfg.Projects[0]
	t.Run("WD-28_arm_fire_and_start_pass_fail", func(t *testing.T) {
		if err := s.armStateBudget(ctx, p, budgetTask); err == nil {
			t.Error("armStateBudget = nil, want an error")
		}
		if err := s.fireStateBudget(ctx, p, store.Timer{Project: projAlpha, TaskID: budgetTask, Kind: TimerStateBudget}); err == nil {
			t.Error("fireStateBudget = nil, want an error")
		}
		if err := s.armAllBudgets(ctx); err == nil {
			t.Error("armAllBudgets = nil, want an error")
		}
		if err := s.payBudgets(ctx); err == nil {
			t.Error("payBudgets = nil, want an error")
		}
	})
	t.Run("WD-28_a_failed_arm_on_an_event_is_owed_not_an_error", func(t *testing.T) {
		ev := model.Event{Type: model.EventTaskState, Project: projAlpha, TaskID: budgetTask}
		if err := s.budgetOnEvent(ctx, ev); err != nil {
			t.Errorf("budgetOnEvent = %v, want nil", err)
		}
		if !s.budgets.owed[budgetTask] {
			t.Error("task not owed after a failed arm")
		}
		s.budgets.started = true
		if err := s.payBudgets(ctx); err == nil || !s.budgets.owed[budgetTask] {
			t.Errorf("payBudgets = %v, owed = %v; want an error and the task still owed", err, s.budgets.owed)
		}
	})
	t.Run("WD-28_a_project_without_budgets_reads_nothing", func(t *testing.T) {
		bare := testConfig()
		s2, err := New(withRequired(t, Deps{Config: bare, Store: closedStore(t, clk), Clock: clk, Log: slog.New(slog.DiscardHandler)}))
		if err != nil {
			t.Fatal(err)
		}
		ev := model.Event{Type: model.EventTaskState, Project: projAlpha, TaskID: budgetTask}
		if err := s2.budgetOnEvent(ctx, ev); err != nil || len(s2.budgets.owed) != 0 {
			t.Errorf("budgetOnEvent = %v, owed %v; want nil and nothing owed", err, s2.budgets.owed)
		}
	})
}

// see SCENARIOS WD-28
func TestPhaseOf(t *testing.T) {
	at := func(m int) time.Time { return epoch.Add(time.Duration(m) * time.Minute) }
	task := func(st model.TaskState) model.Task { return model.Task{State: st, StateSince: at(0)} }
	cases := []struct {
		name  string
		f     budgetFacts
		phase model.BudgetPhase
		since time.Time
	}{
		{"WD-28_a_working_run_has_no_budget", budgetFacts{task: task(model.TaskRunning), run: model.RunWorking}, "", time.Time{}},
		{"WD-28_no_state_since_falls_back_to_created", budgetFacts{task: model.Task{State: model.TaskNeedsOwner, CreatedAt: at(5)}},
			model.PhaseOwnerWait, at(5)},
		{"WD-28_a_lease_drives_a_gating_task", budgetFacts{task: task(model.TaskGating), leased: true}, "", time.Time{}},
		{"WD-28_a_red_ci_verdict_without_wait_has_no_budget", budgetFacts{task: task(model.TaskGating), hasVerdict: true,
			verdict: model.GateVerdict{State: model.VerdictRed, Reason: model.ReasonCIRed, At: at(1)}}, "", time.Time{}},
		{"WD-28_an_old_verdict_leaves_the_gate_read", budgetFacts{task: task(model.TaskGating), retriedAt: at(3), hasVerdict: true,
			verdict: model.GateVerdict{State: model.VerdictGreen, Ready: true, At: at(2)}}, model.PhaseGateRead, at(3)},
		{"WD-28_a_retryable_pause_has_no_budget", budgetFacts{task: task(model.TaskPaused), retryable: true}, "", time.Time{}},
		{"WD-28_a_queued_task_waiting_on_slots_has_no_budget", budgetFacts{task: task(model.TaskQueued), wait: model.WaitSlotsBusy}, "", time.Time{}},
		{"WD-28_a_wait_behind_a_live_predecessor_has_no_budget", budgetFacts{task: task(model.TaskQueued),
			wait: model.WaitPredecessor, livePred: true}, "", time.Time{}},
		{"WD-28_a_wait_behind_a_live_holder_has_no_budget", budgetFacts{task: task(model.TaskQueued),
			wait: model.WaitActivePR, livePred: true}, "", time.Time{}},
		{"WD-38_a_wait_behind_a_dead_holder_counts_from_its_state_change", budgetFacts{task: task(model.TaskQueued),
			wait: model.WaitActivePR, waitAt: at(2), predAt: at(7)}, model.PhaseQueuedBlocked, at(7)},
		{"WD-28_the_parked_ceiling_keeps_the_clock_running", budgetFacts{task: task(model.TaskQueued),
			wait: model.WaitParkedCeiling, livePred: true}, model.PhaseQueuedBlocked, at(0)},
		{"WD-28_a_dead_predecessor_counts_from_its_state_change", budgetFacts{task: task(model.TaskQueued),
			wait: model.WaitPredecessor, waitAt: at(2), predAt: at(7)}, model.PhaseQueuedBlocked, at(7)},
		{"WD-28_a_paused_answer_moves_the_owner_wait", budgetFacts{task: task(model.TaskPaused), answeredAt: at(9)}, model.PhaseOwnerWait, at(9)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			phase, since := phaseOf(c.f)
			if phase != c.phase || !since.Equal(c.since) {
				t.Errorf("phaseOf = %q, %v; want %q, %v", phase, since, c.phase, c.since)
			}
		})
	}
	if stateBudget(testConfig().Projects[0], "other") != 0 {
		t.Error("an unknown phase has a budget")
	}
}

// gatingBudgetRig seeds budgetTask into a gating task whose gate_read budget runs from the epoch.
func gatingBudgetRig(t *testing.T) *budgetRig {
	t.Helper()
	r := newBudgetRig(t)
	r.h.addTask(ownerTask(budgetTask))
	r.sync()
	r.state(model.TaskRunning)
	r.runTo(model.RunWorking, model.RunReported)
	r.state(model.TaskGating)
	return r
}

// see SCENARIOS WD-28
func TestStateBudgetGatePending(t *testing.T) {
	parallel(t)
	t.Run("WD-28_a_gate_waiting_on_pending_checks_between_two_reads_raises_no_gate_read_question", func(t *testing.T) {
		r := gatingBudgetRig(t)
		// The gate turn disarmed its timer and reads again; the last read left a pending wait until +30m.
		r.s.gates[budgetTask] = gate.State{Waits: 1, WaitEnds: epoch.Add(30 * time.Minute)}
		r.at(5 * time.Minute)
		if n, q := len(r.exceeded()), len(r.questions()); n != 0 || q != 0 {
			t.Errorf("after 5m of a pending wait: %d budget_exceeded, %d questions; want none", n, q)
		}
		if n := len(r.h.nt.sent()); n != 0 {
			t.Errorf("notes = %+v, want none", r.h.nt.sent())
		}
		task, err := r.h.st.Task(t.Context(), budgetTask)
		if err != nil || task.State != model.TaskGating {
			t.Errorf("task = %v, %v; want still gating", task.State, err)
		}
	})

	t.Run("WD-28_a_gate_read_that_never_gives_a_verdict_still_raises_the_question", func(t *testing.T) {
		r := gatingBudgetRig(t)
		r.s.gates[budgetTask] = gate.State{}
		r.at(2 * time.Minute)
		qs := r.questions()
		if len(qs) != 1 || !strings.Contains(qs[0].Question, string(model.PhaseGateRead)) {
			t.Errorf("budget questions = %+v, want one naming %s", qs, model.PhaseGateRead)
		}
	})
}

// see SCENARIOS WD-28: work after a refused stop is not time in reported; the budget counts from the move into it.
func TestStateBudgetReportedCountsFromTheMove(t *testing.T) {
	parallel(t)
	t.Run("WD-28_refused_stop_then_report_does_not_exceed", func(t *testing.T) {
		r := newBudgetRig(t)
		r.h.addTask(ownerTask(budgetTask))
		r.sync()
		r.state(model.TaskRunning)
		r.runTo(model.RunWorking, model.RunReported)
		r.event(model.EventResultReported, "done_pr", nil)
		r.do(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunState(ctx, RunID(budgetTask, 1), model.RunWorking, "stop refused")
		})
		r.at(20 * time.Minute) // progress while working: not in reported, no budget
		r.do(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunState(ctx, RunID(budgetTask, 1), model.RunReported, "")
		})
		r.at(20*time.Minute + 5*time.Second)
		if n := len(r.exceeded()); n != 0 {
			t.Fatalf("budget_exceeded = %d, want 0: %+v", n, r.exceeded())
		}
		r.at(20*time.Minute + 2*time.Minute + 5*time.Second)
		if n := len(r.exceeded()); n != 1 {
			t.Fatalf("budget_exceeded = %d, want 1 once reported outlasts the budget", n)
		}
	})
}
