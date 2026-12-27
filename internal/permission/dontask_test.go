package permission

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/pkg/faninmcp"
)

var errWriteFault = errors.New("write fault")

// newModeEnv is newEnv with a run started in mode; fail, once set, fails every later store write.
func newModeEnv(t *testing.T, mode model.PermissionMode, fail *atomic.Bool, allow ...string) *env {
	t.Helper()
	clk := clock.NewManual(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC))
	path := storetest.Path(t)
	st := storetest.OpenFile(t, path, clk, func(int, string) error {
		if fail != nil && fail.Load() {
			return errWriteFault
		}
		return nil
	})
	if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: taskID, Project: proj, Title: "build", Shape: model.ShapePR}); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, taskID, model.TaskRunning, ""); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: runID, TaskID: taskID, Number: 1, Token: testToken, PermissionMode: mode})
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	return openEnv(t, st, clk, path, allow...)
}

func (e *env) run(t *testing.T) model.Run {
	t.Helper()
	r, err := e.st.Run(context.Background(), runID)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (e *env) questions(t *testing.T) []model.OwnerQuestion {
	t.Helper()
	qs, err := e.st.TaskQuestions(context.Background(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	return qs
}

func TestDecideDontAsk(t *testing.T) {
	ctx := context.Background()
	t.Run("PM-15_uncovered_call_is_denied_at_once_without_a_question_and_counted", func(t *testing.T) {
		e := newModeEnv(t, model.PermissionDontAsk, nil, "Bash(git status*)")
		for n := 1; n <= 2; n++ {
			a, err := e.svc.Decide(ctx, runID, testToken, bash("make deploy"))
			if err != nil || !a.Deny || a.Allow {
				t.Fatalf("Decide = %+v, %v; want Deny", a, err)
			}
			if !strings.Contains(a.Reason, string(model.PermissionDontAsk)) || !strings.Contains(a.Reason, formNone) {
				t.Errorf("reason %q names neither the mode nor the form to use", a.Reason)
			}
			if got := e.run(t).PermissionDenials; got != n {
				t.Errorf("after %d calls: run's denial counter = %d; want %d", n, got, n)
			}
			if qs := e.questions(t); len(qs) != 0 {
				t.Errorf("questions = %+v; want none", qs)
			}
		}
		if evs := e.events(t, model.EventPermissionAsked); len(evs) != 0 {
			t.Errorf("permission_asked events = %+v; want none", evs)
		}
		if task, err := e.st.Task(ctx, taskID); err != nil || task.State != model.TaskRunning {
			t.Errorf("task = %v, %v; want it still running", task.State, err)
		}
	})
	t.Run("PM-15_the_reason_names_the_form_to_use", func(t *testing.T) {
		e := newModeEnv(t, model.PermissionDontAsk, nil)
		for cmd, form := range map[string]string{"tee out.txt": formFiles, "rm -rf build": formMove} {
			a, err := e.svc.Decide(ctx, runID, testToken, bash(cmd))
			if err != nil || !a.Deny || !strings.Contains(a.Reason, form) {
				t.Errorf("Decide(%q) = %+v, %v; want Deny pointing to %q", cmd, a, err, form)
			}
		}
	})
	t.Run("PM-15_covered_call_is_approved_as_before_and_not_counted", func(t *testing.T) {
		e := newModeEnv(t, model.PermissionDontAsk, nil, "Bash(git status*)")
		a, err := e.svc.Decide(ctx, runID, testToken, bash("git status -s"))
		if err != nil || !a.Allow || a.Deny {
			t.Fatalf("Decide = %+v, %v; want Allow", a, err)
		}
		if got := e.run(t).PermissionDenials; got != 0 {
			t.Errorf("denial counter = %d; want 0", got)
		}
		if evs := e.events(t, model.EventPermissionApproved); len(evs) != 1 {
			t.Errorf("permission_approved events = %+v; want one", evs)
		}
	})
	t.Run("PM-15_the_question_tool_still_gets_no_verdict", func(t *testing.T) {
		e := newModeEnv(t, model.PermissionDontAsk, nil)
		a, err := e.svc.Decide(ctx, runID, testToken, faninmcp.Hook{Event: faninmcp.HookPermission, Tool: toolAskUserQuestion})
		if err != nil || a.Allow || a.Deny {
			t.Fatalf("Decide = %+v, %v; want no verdict", a, err)
		}
		if got := e.run(t).PermissionDenials; got != 0 {
			t.Errorf("denial counter = %d; want 0", got)
		}
	})
	t.Run("PM-15_auto_run_still_asks_the_owner", func(t *testing.T) {
		e := newModeEnv(t, model.PermissionAuto, nil)
		ch := e.decideAsync(t, bash("rm -rf build"))
		q := e.waitQuestion(t)
		if q.Kind != model.QuestionPermission {
			t.Errorf("question = %+v; want a permission question", q)
		}
		if got := e.run(t).PermissionDenials; got != 0 {
			t.Errorf("denial counter = %d; want 0", got)
		}
		if _, err := e.owner.Answer(ctx, taskID, "2", owner.Ref{QuestionID: q.ID}); err != nil {
			t.Fatal(err)
		}
		if r := <-ch; r.err != nil || !r.a.Deny {
			t.Fatalf("Decide = %+v, %v; want the owner's deny", r.a, r.err)
		}
	})
	t.Run("PM-15_an_unwritable_counter_is_an_error_not_a_verdict", func(t *testing.T) {
		var fail atomic.Bool
		e := newModeEnv(t, model.PermissionDontAsk, &fail)
		fail.Store(true)
		a, err := e.svc.Decide(ctx, runID, testToken, bash("rm -rf build"))
		if !errors.Is(err, errWriteFault) || a.Allow || a.Deny {
			t.Fatalf("Decide = %+v, %v; want the write fault and no verdict", a, err)
		}
	})
}
