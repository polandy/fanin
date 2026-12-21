package prclose_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/prclose"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

const project = "alpha"

var proj = config.Project{Name: project}

// closeCall is one recorded ClosePR call.
type closeCall struct {
	PR      int
	Comment string
}

// fakeForge lists a fixed set of open PRs and records the close calls.
type fakeForge struct {
	open     []forge.PR
	closed   []closeCall
	closeErr error
	listErr  error
	lists    int
}

func (f *fakeForge) ListOpen(context.Context, config.Project) ([]forge.PR, error) {
	f.lists++
	return f.open, f.listErr
}

func (f *fakeForge) ClosePR(_ context.Context, _ config.Project, n int, comment string) error {
	if f.closeErr != nil {
		return f.closeErr
	}
	f.closed = append(f.closed, closeCall{PR: n, Comment: comment})
	return nil
}

type env struct {
	st  *store.Store
	svc *owner.Service
	f   *fakeForge
	c   *prclose.Closer
}

func newEnv(t *testing.T, prs ...forge.PR) *env {
	t.Helper()
	st := storetest.Open(t, clock.NewManual(time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)))
	f := &fakeForge{open: prs}
	c := prclose.New(st, f, nil)
	svc := owner.New(st, owner.NoDeliverer{}, nil)
	svc.SetEnded(func(ctx context.Context, _ string) { c.AfterEnd(ctx, proj) })
	return &env{st: st, svc: svc, f: f, c: c}
}

func (e *env) create(t *testing.T, tasks ...model.Task) {
	t.Helper()
	if err := e.st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
		for _, task := range tasks {
			task.Project, task.Shape = project, model.ShapePR
			if err := tx.CreateTask(ctx, task); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func pr(n int, branch string) forge.PR {
	return forge.PR{Number: n, HeadBranch: branch, State: forge.StateOpen}
}

func (e *env) wantClosed(t *testing.T, want ...int) []closeCall {
	t.Helper()
	var got []int
	for _, c := range e.f.closed {
		got = append(got, c.PR)
	}
	if d := cmp.Diff(want, got); d != "" {
		t.Fatalf("closed PRs (-want +got):\n%s", d)
	}
	return e.f.closed
}

func wantText(t *testing.T, comment string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(comment, p) {
			t.Errorf("comment %q lacks %q", comment, p)
		}
	}
}

func TestCloseOnEnd(t *testing.T) {
	t.Run("PC-1_a_cancel_with_a_replacement_closes_the_pr_and_names_both", func(t *testing.T) {
		e := newEnv(t, pr(851, "fix/587-x"), pr(900, "fix/other"))
		e.create(t, model.Task{ID: "fanin-587", Title: "a", PR: 851, Branch: "fix/587-x"},
			model.Task{ID: "fanin-851", Title: "b"}, model.Task{ID: "fanin-9", Title: "c", PR: 900})
		if err := e.svc.Cancel(t.Context(), "fanin-587", "fanin-851", "replaced by a rewrite"); err != nil {
			t.Fatal(err)
		}
		calls := e.wantClosed(t, 851)
		wantText(t, calls[0].Comment, prclose.CommentHead, "fanin-587", string(model.TaskCanceled), "replaced by a rewrite",
			"Replaced by task fanin-851", "fix/587-x is kept")
	})
	t.Run("PC-2_a_superseded_task_closes_its_pr", func(t *testing.T) {
		e := newEnv(t, pr(840, "fix/489-x"))
		e.create(t, model.Task{ID: "fanin-489", Title: "a", PR: 840}, model.Task{ID: "fanin-840", Title: "b"})
		e.svc.SetEnded(nil)
		if err := e.svc.Cancel(t.Context(), "fanin-489", "", "fanind took over"); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Supersede(t.Context(), "fanin-489", "fanin-840", "fanind took over"); err != nil {
			t.Fatal(err)
		}
		if _, err := e.c.Sweep(t.Context(), proj, true); err != nil {
			t.Fatal(err)
		}
		calls := e.wantClosed(t, 840)
		wantText(t, calls[0].Comment, "fanin-489", "Replaced by task fanin-840")
	})
	t.Run("PC-3_a_duplicate_close_names_the_reason_and_no_replacement", func(t *testing.T) {
		e := newEnv(t, pr(598, "fix/598-x"))
		e.create(t, model.Task{ID: "fanin-598", Title: "a", PR: 598})
		if err := e.svc.Cancel(t.Context(), "fanin-598", "", "duplicate of fanin-599"); err != nil {
			t.Fatal(err)
		}
		calls := e.wantClosed(t, 598)
		wantText(t, calls[0].Comment, "duplicate of fanin-599")
		if strings.Contains(calls[0].Comment, "Replaced by") {
			t.Errorf("comment %q names a replacement, want none", calls[0].Comment)
		}
	})
	t.Run("PC-5_a_replacement_that_adopts_the_pr_keeps_it_open", func(t *testing.T) {
		for name, repl := range map[string]model.Task{
			"by_number": {ID: "fanin-2", Title: "b", PR: 7},
			"by_branch": {ID: "fanin-2", Title: "b", Branch: "fix/1-x"},
		} {
			t.Run(name, func(t *testing.T) {
				e := newEnv(t, pr(7, "fix/1-x"))
				e.create(t, model.Task{ID: "fanin-1", Title: "a", PR: 7, Branch: "fix/1-x"}, repl)
				if err := e.svc.Cancel(t.Context(), "fanin-1", "fanin-2", "adopted"); err != nil {
					t.Fatal(err)
				}
				e.wantClosed(t)
			})
		}
	})
	t.Run("PC-1_a_close_the_forge_refuses_is_logged_and_the_cancel_stands", func(t *testing.T) {
		e := newEnv(t, pr(5, "fix/5-x"))
		e.f.closeErr = forge.ErrInvalidRequest
		e.create(t, model.Task{ID: "fanin-5", Title: "a", PR: 5})
		if err := e.svc.Cancel(t.Context(), "fanin-5", "", "stop"); err != nil {
			t.Fatalf("Cancel = %v, want nil: the close is the sweep's to retry", err)
		}
		fs, err := e.c.Sweep(t.Context(), proj, true)
		if !errors.Is(err, forge.ErrInvalidRequest) || len(fs) != 1 || fs[0].Closed {
			t.Errorf("Sweep = %+v, %v; want one open finding and ErrInvalidRequest", fs, err)
		}
	})
}

func TestSweep(t *testing.T) {
	t.Run("PC-4_the_sweep_reports_without_closing_and_then_closes", func(t *testing.T) {
		e := newEnv(t, pr(10, "fix/a"), pr(11, "fix/live"), pr(12, "feat/human"))
		e.create(t, model.Task{ID: "t1", Title: "a", PR: 10}, model.Task{ID: "t2", Title: "b", Branch: "fix/live"})
		e.svc.SetEnded(nil)
		if err := e.svc.Cancel(t.Context(), "t1", "", "old"); err != nil {
			t.Fatal(err)
		}
		fs, err := e.c.Sweep(t.Context(), proj, false)
		if err != nil || len(fs) != 1 || fs[0].PR != 10 || fs[0].Closed {
			t.Fatalf("report = %+v, %v; want PR 10 not closed", fs, err)
		}
		e.wantClosed(t)
		if fs, err = e.c.Sweep(t.Context(), proj, true); err != nil || len(fs) != 1 || !fs[0].Closed {
			t.Fatalf("close = %+v, %v; want PR 10 closed", fs, err)
		}
		e.wantClosed(t, 10)
	})
	t.Run("PC-4_the_run_loop_sweeps_at_once_and_after_each_interval", func(t *testing.T) {
		e := newEnv(t, pr(10, "fix/a"))
		e.create(t, model.Task{ID: "t1", Title: "a", PR: 10})
		e.svc.SetEnded(nil)
		if err := e.svc.Cancel(t.Context(), "t1", "", "old"); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		clk := &stepClock{done: cancel}
		finished := make(chan struct{})
		go func() {
			e.c.Run(ctx, clk, func() []config.Project { return []config.Project{proj} })
			close(finished)
		}()
		<-finished
		e.wantClosed(t, 10)
	})
	t.Run("PC-4_no_ended_task_means_no_forge_call", func(t *testing.T) {
		e := newEnv(t, pr(10, "fix/a"))
		e.create(t, model.Task{ID: "t1", Title: "a", PR: 10})
		fs, err := e.c.Sweep(t.Context(), proj, true)
		if err != nil || len(fs) != 0 || e.f.lists != 0 {
			t.Errorf("Sweep = %+v, %v with %d list calls; want none: no task ended", fs, err, e.f.lists)
		}
		e.wantClosed(t)
	})
	t.Run("PC-4_an_unreadable_forge_is_an_error_not_a_verdict", func(t *testing.T) {
		e := newEnv(t)
		e.create(t, model.Task{ID: "t1", Title: "a", PR: 3})
		e.svc.SetEnded(nil)
		if err := e.svc.Cancel(t.Context(), "t1", "", "old"); err != nil {
			t.Fatal(err)
		}
		e.f.listErr = forge.ErrUnreadable
		if _, err := e.c.Sweep(t.Context(), proj, true); !errors.Is(err, forge.ErrUnreadable) {
			t.Errorf("Sweep = %v, want ErrUnreadable", err)
		}
	})
}

// stepClock ends the loop at its first wait: After cancels the context and never fires.
type stepClock struct{ done func() }

func (c *stepClock) Now() time.Time { return time.Time{} }
func (c *stepClock) After(time.Duration) <-chan time.Time {
	c.done()
	return nil
}
func (c *stepClock) At(time.Time) <-chan time.Time { return nil }
