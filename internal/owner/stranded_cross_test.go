package owner_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

// The tasks the tests of waits between projects name most; the project is the part before the dash.
const (
	xOld    = model.TaskID("fanin-1")
	xNew    = model.TaskID("fanin-2")
	xFanin  = model.TaskID("fanin-3")
	xOther  = model.TaskID("fanin-8")
	xQuill  = model.TaskID("quill-4")
	xHarbor = model.TaskID("harbor-7")
	xWhy    = "obsolete"
)

// crossEnv is a real store with tasks of the projects fanin, quill and harbor.
type crossEnv struct {
	t    *testing.T
	st   *store.Store
	svc  *owner.Service
	path string
}

func newCrossEnv(t *testing.T) *crossEnv {
	t.Helper()
	t.Parallel()
	path := storetest.Path(t)
	st := storetest.OpenFile(t, path, clock.NewManual(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)), nil)
	return &crossEnv{t: t, st: st, svc: owner.New(st, nil, nil), path: path}
}

func (e *crossEnv) tx(fn func(ctx context.Context, tx *store.Tx) error) {
	e.t.Helper()
	if err := e.st.Transition(context.Background(), fn); err != nil {
		e.t.Fatal(err)
	}
}

func projectOf(id model.TaskID) string {
	project, _, _ := strings.Cut(string(id), "-")
	return project
}

// add creates task id with waits; one written as <id>@verified is a verified wait.
func (e *crossEnv) add(id model.TaskID, waits ...string) {
	e.t.Helper()
	task := model.Task{ID: id, Project: projectOf(id), Title: string(id), Shape: model.ShapePR}
	for _, w := range waits {
		on, _, verified := strings.Cut(w, "@")
		task.After = append(task.After, model.TaskID(on))
		if verified {
			task.AfterVerified = append(task.AfterVerified, model.TaskID(on))
		}
	}
	e.tx(func(ctx context.Context, tx *store.Tx) error { return tx.CreateTask(ctx, task) })
}

// move walks task id through states.
func (e *crossEnv) move(id model.TaskID, states ...model.TaskState) {
	e.t.Helper()
	e.tx(func(ctx context.Context, tx *store.Tx) error {
		for _, st := range states {
			if err := tx.SetTaskState(ctx, id, st, ""); err != nil {
				return err
			}
		}
		return nil
	})
}

func (e *crossEnv) task(id model.TaskID) model.Task {
	e.t.Helper()
	task, err := e.st.Task(context.Background(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return task
}

func (e *crossEnv) wantState(id model.TaskID, want model.TaskState) {
	e.t.Helper()
	if got := e.task(id).State; got != want {
		e.t.Errorf("state of %s = %s, want %s", id, got, want)
	}
}

func (e *crossEnv) wantAfter(id model.TaskID, want ...model.TaskID) {
	e.t.Helper()
	if d := cmp.Diff(append([]model.TaskID{}, want...), append([]model.TaskID{}, e.task(id).After...)); d != "" {
		e.t.Errorf("after of %s (-want +got):\n%s", id, d)
	}
}

// wantLast checks the newest event of type typ of task id: fanind is its actor and detail its text.
func (e *crossEnv) wantLast(id model.TaskID, typ model.EventType, detail string) {
	e.t.Helper()
	evs, err := e.st.Events(context.Background(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	var last model.Event
	for _, ev := range evs {
		if ev.Type == typ {
			last = ev
		}
	}
	if last.Detail != detail || last.Actor != model.ActorFanind {
		e.t.Errorf("last %s of %s = %q by %q, want %q by %q", typ, id, last.Detail, last.Actor, detail, model.ActorFanind)
	}
}

func (e *crossEnv) exec(query string, args ...any) {
	e.t.Helper()
	db, err := sql.Open("sqlite", e.path)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			e.t.Error(err)
		}
	}()
	if _, err := db.ExecContext(context.Background(), query, args...); err != nil {
		e.t.Fatal(err)
	}
}

func (e *crossEnv) isAsked(id model.TaskID) bool {
	e.t.Helper()
	qs, err := e.st.OpenQuestions(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	for _, q := range qs {
		if q.TaskID == id {
			return true
		}
	}
	return false
}

// see SCENARIOS XP-47
func TestXP_47_stale_stuck_questions_close_in_the_other_project(t *testing.T) {
	ctx := context.Background()
	e := newCrossEnv(t)
	e.add(xOld)
	e.add(xNew)
	e.add(xOther)
	e.add(xQuill, string(xOld))
	e.add(xHarbor, string(xOld), string(xOther))
	for _, id := range []model.TaskID{xOld, xOther} {
		e.move(id, model.TaskRunning, model.TaskFailed)
	}
	for _, id := range []model.TaskID{xQuill, xHarbor} {
		if asked, err := e.svc.AskStuck(ctx, id, model.StopOther); err != nil || !asked {
			t.Fatalf("AskStuck(%s) = %v, %v; want it asked", id, asked, err)
		}
	}
	if err := e.svc.Supersede(ctx, xOld, xNew, ""); err != nil {
		t.Fatal(err)
	}
	if e.isAsked(xQuill) {
		t.Errorf("%s still has its stuck question, want it closed: its wait moved to %s", xQuill, xNew)
	}
	if !e.isAsked(xHarbor) {
		t.Errorf("%s has no stuck question, want it kept: it still waits for the failed %s", xHarbor, xOther)
	}
}

// see SCENARIOS XP-48
func TestXP_48_an_unreadable_waiter_in_the_other_project_fails_the_cancel_and_changes_nothing(t *testing.T) {
	for name, set := range map[string]string{"wait_list": `after_ids = '["x'`, "state": `state = 'lost'`} {
		t.Run(name, func(t *testing.T) {
			e := newCrossEnv(t)
			e.add(xOld)
			e.add(xFanin, string(xOld))
			e.add(xQuill, string(xOld))
			e.exec(`UPDATE tasks SET `+set+` WHERE id = ?`, string(xQuill))
			for _, cascade := range []bool{false, true} {
				err := e.svc.CancelWith(context.Background(), xOld, "", xWhy, cascade)
				if err == nil || !strings.Contains(err.Error(), string(xQuill)) {
					t.Errorf("cancel (cascade %v) = %v, want an error that names %s", cascade, err, xQuill)
				}
				if effects, err := e.svc.CancelEffects(context.Background(), xOld, "", cascade); err == nil {
					t.Errorf("effects (cascade %v) = %q, want an error", cascade, effects)
				}
			}
			e.wantState(xOld, model.TaskQueued)
			e.wantState(xFanin, model.TaskQueued)
			e.wantAfter(xFanin, xOld)
		})
	}
}

// see SCENARIOS XP-49
func TestXP_49_the_stuck_question_of_a_failed_task_counts_and_releases_the_waiters_of_other_projects(t *testing.T) {
	ctx := context.Background()
	e := newCrossEnv(t)
	e.add(xOld)
	e.add(xQuill, string(xOld))
	e.add(xHarbor, string(xQuill))
	e.move(xOld, model.TaskRunning, model.TaskFailed)
	if asked, err := e.svc.AskStuck(ctx, xOld, model.StopOther); err != nil || !asked {
		t.Fatalf("AskStuck = %v, %v; want it asked", asked, err)
	}
	qs, err := e.st.OpenQuestions(ctx)
	if err != nil || len(qs) != 1 {
		t.Fatalf("open questions = %+v, %v; want one", qs, err)
	}
	got := map[string]string{}
	for _, o := range qs[0].Options {
		got[o.Label] = o.Description
	}
	want := map[string]string{owner.StuckResume: owner.DescResume,
		owner.StuckReleaseDependents: fmt.Sprintf(owner.DescReleaseDependents, 1),
		owner.StuckCancel:            fmt.Sprintf(owner.DescCancel, 2)}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("options (-want +got):\n%s", d)
	}
	if _, err := e.svc.Answer(ctx, xOld, "2", owner.Ref{QuestionID: qs[0].ID}); err != nil {
		t.Fatal(err)
	}
	e.wantAfter(xQuill)
	e.wantAfter(xHarbor, xQuill)
	e.wantState(xOld, model.TaskFailed)
}

// see SCENARIOS XP-49
func TestXP_49_an_unreadable_waiter_of_another_project_releases_nothing(t *testing.T) {
	ctx := context.Background()
	e := newCrossEnv(t)
	e.add(xOld)
	e.add(xFanin, string(xOld))
	e.add(xQuill, string(xOld))
	e.move(xOld, model.TaskRunning, model.TaskFailed)
	if asked, err := e.svc.AskStuck(ctx, xOld, model.StopOther); err != nil || !asked {
		t.Fatalf("AskStuck = %v, %v; want it asked", asked, err)
	}
	e.exec(`UPDATE tasks SET state = 'lost' WHERE id = ?`, string(xQuill))
	_, err := e.svc.Answer(ctx, xOld, "2", owner.Ref{})
	if err == nil || !strings.Contains(err.Error(), string(xQuill)) {
		t.Errorf("answer = %v, want an error that names %s", err, xQuill)
	}
	e.wantAfter(xFanin, xOld)
	if !e.isAsked(xOld) {
		t.Errorf("%s has no open question, want it kept", xOld)
	}
}
