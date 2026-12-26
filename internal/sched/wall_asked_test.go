package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// askedRig is a wallRig whose run asks the owner through the owner service.
type askedRig struct {
	wallRig
	svc *owner.Service
}

// asks puts a tool question of the run to the owner and returns its ID.
func (r *askedRig) asks(text string) string {
	r.t.Helper()
	id, err := r.svc.AskRun(r.t.Context(), model.OwnerQuestion{Cause: model.StopOther, TaskID: r.run.TaskID,
		RunID: r.run.ID, Kind: model.QuestionTool, Question: text,
		Options: []model.Option{{Label: askedOptions[0]}, {Label: askedOptions[1]}}})
	if err != nil {
		r.t.Fatal(err)
	}
	r.quiet()
	return id
}

// dialog puts a dialog of the run's pane to the owner and returns its ID.
func (r *askedRig) dialog() string {
	r.t.Helper()
	id, err := r.svc.AskDialog(r.t.Context(), owner.Dialog{TaskID: r.run.TaskID, RunID: r.run.ID, Text: askedText,
		Options: askedOptions})
	if err != nil {
		r.t.Fatal(err)
	}
	r.quiet()
	return id
}

// answer answers question id with its first option and lets the worker work on.
func (r *askedRig) answer(id string) {
	r.t.Helper()
	if _, err := r.svc.Answer(r.t.Context(), r.run.TaskID, "1", owner.Ref{QuestionID: id}); err != nil {
		r.t.Fatal(err)
	}
	r.quiet()
	r.working()
}

// restart restarts fanind after down; the owner service moves to the new store.
func (r *askedRig) restart(down time.Duration) {
	r.t.Helper()
	r.newProcess(down)
	r.svc = r.questions.(*owner.Service)
}

// see SCENARIOS WD-43
func TestWallAskedCredit(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name string
		do   func(r *askedRig)
		// end is when the run reaches its wall, from epoch.
		end time.Duration
	}{
		{"a_question_answered_after_5h_moves_the_limit_by_5h", func(r *askedRig) {
			r.work()
			r.to(10 * time.Minute)
			q := r.asks(askedText)
			r.to(time.Hour)
			r.alive(r.run)
			r.to(10*time.Minute + 5*time.Hour)
			r.answer(q)
		}, wallMax + 5*time.Hour},
		{"overlapping_questions_wait_until_the_last_answer", func(r *askedRig) {
			r.work()
			r.to(10 * time.Minute)
			q1 := r.asks(askedText)
			r.to(30 * time.Minute)
			q2 := r.dialog()
			r.to(time.Hour)
			r.answer(q1)
			r.to(2 * time.Hour)
			r.answer(q2)
		}, wallMax + 110*time.Minute},
		{"a_question_over_a_drain_counts_once", func(r *askedRig) {
			r.work()
			r.to(20 * time.Minute)
			q := r.asks(askedText)
			r.to(40 * time.Minute)
			r.beginHold()
			r.to(50 * time.Minute)
			r.answer(q)
			r.to(70 * time.Minute)
			r.cancelDrain()
		}, wallMax + 50*time.Minute},
		{"a_restart_while_the_question_is_open_keeps_the_credit", func(r *askedRig) {
			r.work()
			r.to(10 * time.Minute)
			q := r.asks(askedText)
			r.to(time.Hour)
			r.restart(5 * time.Minute)
			r.beat(r.run, model.ProgressHook) // the hook beat of the ask the worker repeats after the restart
			r.to(2 * time.Hour)
			r.alive(r.run)
			r.answer(q)
		}, wallMax + 110*time.Minute},
		{"a_question_the_worker_worked_through_credits_nothing", func(r *askedRig) {
			r.work()
			r.to(10 * time.Minute)
			q := r.asks(askedText)
			r.to(20 * time.Minute)
			r.progress(r.run)
			r.to(time.Hour)
			r.answer(q)
		}, wallMax},
		{"a_stall_spared_progress_is_no_work", func(r *askedRig) {
			r.work()
			r.to(10 * time.Minute)
			q := r.asks(askedText)
			r.to(20 * time.Minute)
			r.beat(r.run, model.ProgressStallSparedPrefix+string(BusyToolCall))
			r.to(time.Hour)
			r.answer(q)
		}, wallMax + 50*time.Minute},
		{"fanind_s_unknown_status_question_credits_nothing", func(r *askedRig) {
			r.work()
			r.to(10 * time.Minute)
			id, err := r.svc.AskRun(r.t.Context(), model.OwnerQuestion{Cause: model.StopWorker, TaskID: "a1",
				RunID: r.run.ID, Kind: model.QuestionTool, Question: "status unknown",
				Options: []model.Option{{Label: askedOptions[0]}, {Label: askedOptions[1]}}})
			if err != nil {
				r.t.Fatal(err)
			}
			r.quiet()
			r.to(time.Hour)
			r.answer(id)
		}, wallMax},
	} {
		t.Run("WD-43_"+tc.name, func(t *testing.T) {
			r := newAskedRig(t, 3)
			tc.do(r)
			r.to(tc.end - time.Second)
			r.alive(r.run)
			r.to(tc.end)
			r.until(r.runIn(RunID("a1", 2), model.RunWorking))
			want := fmt.Sprintf(wallFormat, epoch.Add(tc.end).Sub(r.run.StartedAt), wallMax)
			if got := r.events("a1", model.EventRunState); !slices.Contains(got, RolledOverDetail+want) {
				t.Errorf("run details = %q, want %q", got, RolledOverDetail+want)
			}
		})
	}

	t.Run("WD-43_a_question_of_an_earlier_run_credits_nothing", func(t *testing.T) {
		r := newAskedRig(t, 3)
		r.work()
		r.to(10 * time.Minute)
		q := r.asks(askedText)
		r.to(40 * time.Minute)
		r.answer(q)
		first := wallMax + 30*time.Minute
		r.to(first)
		second := RunID("a1", 2)
		r.until(r.runIn(second, model.RunWorking))
		r.run = r.harness.run(second)
		r.working()
		r.to(first + wallMax - time.Second)
		r.alive(r.run)
		r.to(first + wallMax)
		r.until(r.runIn(RunID("a1", 3), model.RunWorking))
	})

	t.Run("WD-43_a_question_just_before_the_limit_looks_again_after_SlotRepoll", func(t *testing.T) {
		r := newAskedRig(t, 3)
		r.work()
		r.to(wallMax - time.Second)
		r.asks(askedText)
		r.to(wallMax)
		if due, want := r.timers("a1")[TimerTimeout], epoch.Add(wallMax+SlotRepoll); !due.Equal(want) {
			t.Errorf("timeout due %v, want %v", due, want)
		}
		r.alive(r.run)
	})
}

// newAskedRig is an askedRig of wallConfig with maxRuns runs per task and a drain switch.
func newAskedRig(t *testing.T, maxRuns int) *askedRig {
	t.Helper()
	cfg := wallConfig()
	cfg.Projects[0].Budgets.MaxRunsPerTask = maxRuns
	r := &askedRig{wallRig: wallRig{harness: newHarness(t, cfg)}}
	r.drainSw = drain.New()
	r.unchecked.Store(true)
	r.svc = r.withOwner()
	r.start()
	return r
}

// taskEventsQuery is the read of one type of a task's events.
const taskEventsQuery = "FROM events e WHERE e.task_id"

// see SCENARIOS WD-43
func TestWallAskedCreditFaults(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name, match string
		// skip passes the drain reads, which run the same query first.
		skip int
	}{
		{"questions", "FROM " + tableQuestions + " WHERE task_id", 0},
		{"progress", taskEventsQuery, 3},
	} {
		t.Run("WD-43_unreadable_"+tc.name+"_are_an_error_not_a_spent_wall", func(t *testing.T) {
			h, q := queryFaulted(t, wallConfig())
			svc := h.withOwner()
			h.start()
			run := h.startOwner("a1")
			askTool(h, svc, run)
			h.quiet()
			h.clk.Advance(2 * wallMax)
			err := h.failedOn(q, tc.match, tc.skip, func(ctx context.Context) error {
				_, _, err := h.s.wallCredit(ctx, run)
				return err
			})
			if !errors.Is(err, errStoreFault) || !strings.Contains(err.Error(), "read the "+tc.name) {
				t.Errorf("wallCredit = %v, want the store fault of the %s read", err, tc.name)
			}
		})
	}
}

// see SCENARIOS WD-43
func TestWallAskedKinds(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		kind  model.QuestionKind
		cause model.StopCause
		want  time.Duration
	}{
		{model.QuestionTool, model.StopOther, 30 * time.Minute},
		{model.QuestionScope, model.StopScope, 30 * time.Minute},
		{model.QuestionDialog, model.StopOther, 30 * time.Minute},
		{model.QuestionTranscript, model.StopOther, 30 * time.Minute},
		{model.QuestionPermission, model.StopOther, 30 * time.Minute},
		{model.QuestionTool, model.StopWorker, 0},
		{model.QuestionStuck, model.StopWorker, 0},
	} {
		t.Run(fmt.Sprintf("WD-43_a_%s_question_of_cause_%s_credits_%s", tc.kind, tc.cause, tc.want), func(t *testing.T) {
			r := newAskedRig(t, 3)
			r.work()
			r.to(10 * time.Minute)
			var id string
			r.tx(func(ctx context.Context, tx *store.Tx) error {
				var err error
				id, err = tx.AskQuestion(ctx, model.OwnerQuestion{TaskID: "a1", RunID: r.run.ID, Kind: tc.kind,
					Cause: tc.cause, Question: askedText, WidenPaths: widenFor(tc.kind), Options: optionsFor(tc.kind)})
				return err
			})
			r.to(40 * time.Minute)
			r.tx(func(ctx context.Context, tx *store.Tx) error {
				err := tx.AnswerQuestion(ctx, id, askedOptions[0], model.AnsweredByOwner)
				if errors.Is(err, store.ErrNotFound) {
					return nil // fanind closed it already, as it does a stuck question of a working task
				}
				return err
			})
			var got time.Duration
			var err error
			r.onLoop(func(ctx context.Context) { got, _, err = r.s.wallCredit(ctx, r.run) })
			if err != nil || got != tc.want {
				t.Errorf("wallCredit = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

// optionsFor is the options a question of kind needs.
func optionsFor(kind model.QuestionKind) []model.Option {
	if kind == model.QuestionScope {
		return []model.Option{{Label: model.ScopeWiden}, {Label: model.ScopeLeave}}
	}
	return []model.Option{{Label: askedOptions[0]}, {Label: askedOptions[1]}}
}

// widenFor is the widen_paths a question of kind needs.
func widenFor(kind model.QuestionKind) []string {
	if kind == model.QuestionScope {
		return []string{guardedMakefile}
	}
	return nil
}
