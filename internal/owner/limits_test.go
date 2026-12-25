package owner

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

// roomy are limits no count of these tests reaches, so only the per-class ones can refuse.
var roomy = Limits{AnswersPerTask: 100, ResumesPerTask: 100}

// earlier records n self-help events of t1, as if fanin had answered before.
func (e *env) earlier(t *testing.T, typ model.EventType, attrs model.Attrs, n int) {
	t.Helper()
	e.edit(t, func(ctx context.Context, tx *store.Tx) error {
		for range n {
			if _, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: proj, TaskID: taskID, Detail: "seed",
				Attrs: attrs}); err != nil {
				return err
			}
		}
		return nil
	})
}

func answered(class model.StopClass, cause model.StopCause, option string) model.Attrs {
	return model.Attrs{model.AttrClass: string(class), model.AttrStopCause: string(cause), model.AttrOption: option}
}

// stoppedOn stops t1 in state on cause, with a task waiting on it so the question recommends resume.
func (e *env) stoppedOn(t *testing.T, state model.TaskState, cause model.StopCause) string {
	t.Helper()
	e.edit(t, func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskStateCause(ctx, taskID, state, cause, "stopped")
	})
	return e.stuckOf(t)
}

// noted wires a notifier that keeps the notes.
func (e *env) noted() *fakeNotifier {
	fn := &fakeNotifier{}
	e.svc.SetNotifier(notify.Questions{N: fn})
	return fn
}

func limitNotes(fn *fakeNotifier) []notify.Note {
	var out []notify.Note
	for _, n := range fn.got {
		if strings.HasSuffix(n.State, ":limit") {
			out = append(out, n)
		}
	}
	return out
}

func (e *env) refusals(t *testing.T) []model.Event {
	t.Helper()
	evs, err := e.st.Events(context.Background(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	var out []model.Event
	for _, ev := range evs {
		if ev.Type == model.EventAutoRefused {
			out = append(out, ev)
		}
	}
	return out
}

// assertLimit refuses qid at limit: question open and naming it, one auto_refused, one high-priority note.
func (e *env) assertLimit(t *testing.T, fn *fakeNotifier, qid string, l Limits, limit model.SelfHelpLimit, text string) {
	t.Helper()
	before := e.state(t)
	if err := e.svc.AutoAnswer(context.Background(), qid, l); !errors.Is(err, ErrAutoRefused) {
		t.Fatalf("AutoAnswer = %v, want ErrAutoRefused", err)
	}
	q, err := e.st.Question(context.Background(), qid)
	if err != nil || !q.AnsweredAt.IsZero() || !strings.HasSuffix(q.Question, text) {
		t.Errorf("question = %q answered %v (%v), want it open and ending in %q", q.Question, q.AnsweredAt, err, text)
	}
	if got := e.state(t); got != before {
		t.Errorf("task = %s, want it still %s", got, before)
	}
	evs := e.refusals(t)
	if len(evs) != 1 || evs[0].Attrs[model.AttrLimit] != string(limit) || evs[0].Attrs[model.AttrQuestion] != qid ||
		evs[0].Attrs[model.AttrClass] == "" || evs[0].RunID != q.RunID {
		t.Errorf("auto_refused = %+v, want one of limit %s naming %s", evs, limit, qid)
	}
	notes := limitNotes(fn)
	if len(notes) != 1 || notes[0].Priority != notify.PriorityHigh || notes[0].State != notify.QuestionState(qid)+":limit" ||
		notes[0].Text != q.Question {
		t.Errorf("limit notes = %+v, want one of high priority with the question's text", notes)
	}
}

// see SCENARIOS AU-8
func TestAU8AnswersPerTask(t *testing.T) {
	e := newEnv(t)
	fn := e.noted()
	e.earlier(t, model.EventAutoAnswered, nil, 4)
	e.to(t, "", model.TaskPaused)
	e.assertLimit(t, fn, e.stuckOf(t), BuiltinAutonomy().Limits, model.LimitAnswersPerTask,
		"fanin answered this task 4 times; the next one is yours")
}

// see SCENARIOS AU-9
func TestAU9ResumesPerTask(t *testing.T) {
	e := newEnv(t)
	fn := e.noted()
	e.earlier(t, model.EventAutoResumed, nil, 2)
	e.to(t, "", model.TaskPaused)
	e.assertLimit(t, fn, e.stuckOf(t), BuiltinAutonomy().Limits, model.LimitResumesPerTask,
		"fanin resumed this task 2 times; the next one is yours")
	if got := e.events(t, model.EventTaskResumed); len(got) != 0 {
		t.Errorf("task_resumed = %v, want no run started", got)
	}
}

// see SCENARIOS AU-9
func TestAU9ARetryGateStartsNoRun(t *testing.T) {
	e := newEnv(t)
	e.earlier(t, model.EventAutoResumed, nil, 2)
	e.reportPR(t)
	qid := e.waitOwner(t)
	if err := e.svc.AutoAnswer(context.Background(), qid, BuiltinAutonomy().Limits); err != nil {
		t.Fatalf("AutoAnswer = %v, want the gate retried past the resume limit", err)
	}
}

// see SCENARIOS AU-10
func TestAU10SameCause(t *testing.T) {
	for _, tc := range []struct {
		name  string
		typ   model.EventType
		attrs model.Attrs
	}{
		{"after_an_auto_answered_resume", model.EventAutoAnswered,
			answered(model.StopClassWorker, model.StopWorker, StuckResume)},
		{"after_an_auto_resumed", model.EventAutoResumed, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			fn := e.noted()
			e.earlier(t, tc.typ, tc.attrs, 1)
			e.dependent(t)
			qid := e.stoppedOn(t, model.TaskPaused, model.StopWorker)
			e.assertLimit(t, fn, qid, BuiltinAutonomy().Limits, model.LimitSameCause,
				"a resume led to the same stop; the next one is yours")
		})
	}
	t.Run("a_different_cause_is_answered_and_recorded", func(t *testing.T) {
		e := newEnv(t)
		e.earlier(t, model.EventAutoAnswered, answered(model.StopClassWorker, model.StopWorker, StuckResume), 1)
		e.to(t, "", model.TaskPaused)
		qid := e.stuckOf(t)
		if err := e.svc.AutoAnswer(context.Background(), qid, BuiltinAutonomy().Limits); err != nil {
			t.Fatal(err)
		}
		evs, err := e.st.Events(context.Background(), taskID)
		if err != nil {
			t.Fatal(err)
		}
		var last model.Event
		for _, ev := range evs {
			if ev.Type == model.EventAutoAnswered {
				last = ev
			}
		}
		want := answered(model.StopClassTransient, model.StopTransient, StuckResume)
		for k, v := range want {
			if last.Attrs[k] != v {
				t.Errorf("auto_answered %s = %q, want %q", k, last.Attrs[k], v)
			}
		}
	})
}

// see SCENARIOS AU-8
func TestAU8PerClassLimits(t *testing.T) {
	paused := func(cause model.StopCause) func(*testing.T, *env) string {
		return func(t *testing.T, e *env) string {
			e.dependent(t)
			return e.stoppedOn(t, model.TaskPaused, cause)
		}
	}
	for _, tc := range []struct {
		class model.StopClass
		cause model.StopCause
		limit int
		ask   func(*testing.T, *env) string
	}{
		{model.StopClassTransient, model.StopTransient, 2, paused(model.StopTransient)},
		{model.StopClassBudget, model.StopBudget, 1, paused(model.StopBudget)},
		{model.StopClassWorker, model.StopWorker, 1, paused(model.StopWorker)},
		{model.StopClassUndecided, model.StopUndecided, 1, paused(model.StopUndecided)},
		{model.StopClassEnv, model.StopEnv, 1, paused(model.StopEnv)},
		{model.StopClassOwnRed, model.StopOwnRed, 1, paused(model.StopOwnRed)},
		{model.StopClassGate, model.StopGate, 2, func(t *testing.T, e *env) string {
			e.reportPR(t)
			e.edit(t, func(ctx context.Context, tx *store.Tx) error {
				return tx.SetTaskStateCause(ctx, taskID, model.TaskNeedsOwner, model.StopGate, "gate")
			})
			return e.stuckOf(t)
		}},
		{model.StopClassFailed, model.StopWorker, 1, func(t *testing.T, e *env) string {
			e.dependent(t)
			return e.stoppedOn(t, model.TaskFailed, model.StopWorker)
		}},
	} {
		// A retry gate starts no run, so it never trips same_cause.
		seeded := answered(tc.class, tc.cause, StuckRetryGate)
		t.Run(string(tc.class)+"_below_the_limit_is_answered", func(t *testing.T) {
			e := newEnv(t)
			e.earlier(t, model.EventAutoAnswered, seeded, tc.limit-1)
			if err := e.svc.AutoAnswer(context.Background(), tc.ask(t, e), roomy); err != nil {
				t.Fatal(err)
			}
		})
		t.Run(string(tc.class)+"_at_the_limit_is_refused", func(t *testing.T) {
			e := newEnv(t)
			fn := e.noted()
			e.earlier(t, model.EventAutoAnswered, seeded, tc.limit)
			e.assertLimit(t, fn, tc.ask(t, e), roomy, model.LimitClass,
				"fanin answered this kind of stop "+[]string{"", "1 time", "2 times"}[tc.limit]+"; the next one is yours")
		})
	}
	// A parked question has no command, so AutoAnswer never reaches its row.
	t.Run("parked_at_the_row", func(t *testing.T) {
		at := limitHit(roomy, selfHelp{class: 1}, model.StopClassParked, model.StopParked, model.ParkedKeep)
		below := limitHit(roomy, selfHelp{}, model.StopClassParked, model.StopParked, model.ParkedKeep)
		if at.limit != model.LimitClass || below.limit != "" {
			t.Errorf("limitHit = %q at and %q below, want class and none", at.limit, below.limit)
		}
	})
}

// see SCENARIOS AU-7
func TestAU7CountsSurviveRestart(t *testing.T) {
	e := newEnv(t)
	fn := e.noted()
	e.earlier(t, model.EventAutoResumed, nil, 2)
	e.to(t, "", model.TaskPaused)
	qid := e.stuckOf(t)
	e.svc = New(e.st, e.del, nil)
	e.svc.SetNotifier(notify.Questions{N: fn})
	e.assertLimit(t, fn, qid, BuiltinAutonomy().Limits, model.LimitResumesPerTask, "the next one is yours")
	e.svc = New(e.st, e.del, nil)
	e.svc.SetNotifier(notify.Questions{N: fn})
	e.assertLimit(t, fn, qid, BuiltinAutonomy().Limits, model.LimitResumesPerTask, "the next one is yours")
}

// see SCENARIOS AU-7
func TestAU7UnreadableEvents(t *testing.T) {
	for _, typ := range []model.EventType{model.EventAutoAnswered, model.EventAutoResumed, model.EventAutoRefused} {
		t.Run(string(typ), func(t *testing.T) {
			ctx := context.Background()
			path := storetest.Path(t)
			st := storetest.OpenFile(t, path, clock.NewManual(time.Unix(0, 0)), nil)
			e := &env{st: st, svc: New(st, &fakeDeliverer{}, nil), retryable: true}
			e.edit(t, func(ctx context.Context, tx *store.Tx) error {
				if err := tx.CreateTask(ctx, model.Task{ID: taskID, Project: proj, Title: titleNext,
					Shape: model.ShapePR}); err != nil {
					return err
				}
				return tx.SetTaskState(ctx, taskID, model.TaskRunning, "")
			})
			e.to(t, "", model.TaskPaused)
			qid := e.stuckOf(t)
			e.earlier(t, typ, nil, 1)
			db, err := sql.Open("sqlite", "file:"+path)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := db.Close(); err != nil {
					t.Errorf("Close: %v", err)
				}
			})
			if _, err := db.ExecContext(ctx, `UPDATE events SET attrs = '{broken' WHERE detail = 'seed'`); err != nil {
				t.Fatal(err)
			}
			before, err := st.Question(ctx, qid)
			if err != nil {
				t.Fatal(err)
			}
			// auto_refused is read only on the way to a refusal.
			l := BuiltinAutonomy().Limits
			if typ == model.EventAutoRefused {
				l.AnswersPerTask = 0
			}
			err = e.svc.AutoAnswer(ctx, qid, l)
			if !errors.Is(err, model.ErrInvalidAttrs) || errors.Is(err, ErrAutoRefused) {
				t.Errorf("AutoAnswer = %v, want the unreadable events", err)
			}
			q, err := st.Question(ctx, qid)
			if err != nil || !q.AnsweredAt.IsZero() || q.Question != before.Question {
				t.Errorf("question = %+v (%v), want it unchanged", q, err)
			}
		})
	}
}
