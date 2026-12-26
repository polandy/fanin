package reserve

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	proj      = "alpha"
	testToken = "run-secret"
	first     = "0079"
	second    = "0080"
	migs      = `migrations/(\d{4})_`
	adrs      = `adr/(\d{4})-`
)

// fakeBase lists the files of a project's base branch; err fails the read.
type fakeBase struct {
	files []string
	err   error
	calls int
}

func (f *fakeBase) BaseFiles(context.Context, config.Project) ([]string, error) {
	f.calls++
	return f.files, f.err
}

type env struct {
	st   *store.Store
	svc  *Service
	base *fakeBase
}

func newEnv(t *testing.T, p config.Project, tasks ...string) env {
	t.Helper()
	ctx := context.Background()
	clk := clock.NewManual(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC))
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "fanin.db"), clk)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		for _, id := range tasks {
			tid := model.TaskID(id)
			if err := tx.CreateTask(ctx, model.Task{ID: tid, Project: proj, Title: "build", Shape: model.ShapePR}); err != nil {
				return err
			}
			if err := tx.SetTaskState(ctx, tid, model.TaskRunning, ""); err != nil {
				return err
			}
			if err := tx.CreateRun(ctx, model.Run{ID: runOf(id), TaskID: tid, Number: 1, Token: testToken}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	p.Name = proj
	base := &fakeBase{files: []string{"internal/store/migrations/0078_lessons.sql", "docs/dev/adr/0031-x.md", "go.mod"}}
	svc, err := New(Deps{Runs: report.New(st, clk, nil), Store: st, Config: config.Config{Projects: []config.Project{p}},
		Base: base})
	if err != nil {
		t.Fatal(err)
	}
	return env{st: st, svc: svc, base: base}
}

func runOf(task string) model.RunID { return model.RunID("r-" + task) }

func on() config.Project { return config.Project{ReserveNumbers: true} }

// see SCENARIOS CH-48, CH-50, CH-52
func TestReserve(t *testing.T) {
	ctx := context.Background()
	t.Run("CH-48_next_number_above_main_and_the_reservations", func(t *testing.T) {
		e := newEnv(t, on(), "a", "b")
		got, err := e.svc.Reserve(ctx, runOf("a"), testToken, faninmcp.Reserve{Series: migs})
		if err != nil {
			t.Fatalf("Reserve: %v", err)
		}
		if diff := cmp.Diff(faninmcp.ReserveAnswer{Series: migs, Number: first, Numbers: []string{first}}, got); diff != "" {
			t.Errorf("answer (-want +got):\n%s", diff)
		}
		got, err = e.svc.Reserve(ctx, runOf("b"), testToken, faninmcp.Reserve{Series: "internal/store/migrations/0079_x.sql"})
		if err != nil || got.Number != second || got.Series != migs {
			t.Errorf("Reserve by path = %+v, %v; want 0080 of %s", got, err, migs)
		}
		got, err = e.svc.Reserve(ctx, runOf("b"), testToken, faninmcp.Reserve{Series: adrs})
		if err != nil || got.Number != "0032" {
			t.Errorf("Reserve adr = %+v, %v; want 0032", got, err)
		}
	})
	t.Run("CH-50_reservation_after_cancel_takes_the_released_number", func(t *testing.T) {
		e := newEnv(t, on(), "a", "b")
		if _, err := e.svc.Reserve(ctx, runOf("a"), testToken, faninmcp.Reserve{Series: migs}); err != nil {
			t.Fatal(err)
		}
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "a", model.TaskCanceled, "")
		}); err != nil {
			t.Fatal(err)
		}
		got, err := e.svc.Reserve(ctx, runOf("b"), testToken, faninmcp.Reserve{Series: migs})
		if err != nil || got.Number != first {
			t.Errorf("Reserve after cancel = %+v, %v; want the released 0079", got, err)
		}
	})
	t.Run("CH-52_failure_paths", func(t *testing.T) {
		cases := []struct {
			name   string
			p      config.Project
			run    model.RunID
			token  string
			series string
			base   error
			want   error
		}{
			{"project_reserves_no_numbers", config.Project{}, runOf("a"), testToken, migs, nil, ErrOff},
			{"unknown_series", on(), runOf("a"), testToken, `docs/(\d+)`, nil, ErrSeries},
			{"bad_token", on(), runOf("a"), "wrong", migs, nil, report.ErrToken},
			{"unreadable_base_is_an_error_never_a_number", on(), runOf("a"), testToken, migs,
				errors.New("git ls-tree: exit 128"), ErrUnreadable},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				e := newEnv(t, tc.p, "a")
				e.base.err = tc.base
				_, err := e.svc.Reserve(ctx, tc.run, tc.token, faninmcp.Reserve{Series: tc.series})
				if !errors.Is(err, tc.want) {
					t.Fatalf("Reserve = %v, want %v", err, tc.want)
				}
				got, err := e.st.Reservations(ctx, "a")
				if err != nil || len(got) != 0 {
					t.Errorf("reservations after a refusal = %v, %v; want none", got, err)
				}
			})
		}
	})
	t.Run("CH-102_a_second_call_answers_the_held_number", func(t *testing.T) {
		e := newEnv(t, on(), "a")
		for i := range 2 {
			got, err := e.svc.Reserve(ctx, runOf("a"), testToken, faninmcp.Reserve{Series: migs})
			if err != nil || got.Number != first {
				t.Fatalf("call %d: Reserve = %+v, %v; want 0079", i+1, got, err)
			}
		}
		wantHeld(t, e, "a", 79)
	})
	t.Run("CH-102_a_second_run_of_the_task_gets_the_same_number", func(t *testing.T) {
		e := newEnv(t, on(), "a")
		if _, err := e.svc.Reserve(ctx, runOf("a"), testToken, faninmcp.Reserve{Series: migs}); err != nil {
			t.Fatal(err)
		}
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateRun(ctx, model.Run{ID: "r-a-2", TaskID: "a", Number: 2, Token: testToken})
		}); err != nil {
			t.Fatal(err)
		}
		got, err := e.svc.Reserve(ctx, "r-a-2", testToken, faninmcp.Reserve{Series: migs})
		want := faninmcp.ReserveAnswer{Series: migs, Number: first, Held: true, Numbers: []string{first}}
		if diff := cmp.Diff(want, got); err != nil || diff != "" {
			t.Errorf("Reserve in run 2: %v, answer (-want +got):\n%s", err, diff)
		}
		wantHeld(t, e, "a", 79)
	})
	t.Run("CH-103_further_reserves_one_more_number", func(t *testing.T) {
		e := newEnv(t, on(), "a")
		if _, err := e.svc.Reserve(ctx, runOf("a"), testToken, faninmcp.Reserve{Series: migs}); err != nil {
			t.Fatal(err)
		}
		got, err := e.svc.Reserve(ctx, runOf("a"), testToken, faninmcp.Reserve{Series: migs, Further: true})
		want := faninmcp.ReserveAnswer{Series: migs, Number: second, Numbers: []string{first, second}}
		if diff := cmp.Diff(want, got); err != nil || diff != "" {
			t.Errorf("further: %v, answer (-want +got):\n%s", err, diff)
		}
		wantHeld(t, e, "a", 79, 80)
		got, err = e.svc.Reserve(ctx, runOf("a"), testToken, faninmcp.Reserve{Series: migs})
		if err != nil || got.Number != first || !got.Held {
			t.Errorf("call after further = %+v, %v; want the lowest held 0079", got, err)
		}
	})
	t.Run("CH-104_a_held_number_on_the_base_is_not_answered_again", func(t *testing.T) {
		e := newEnv(t, on(), "a")
		if _, err := e.svc.Reserve(ctx, runOf("a"), testToken, faninmcp.Reserve{Series: migs}); err != nil {
			t.Fatal(err)
		}
		e.base.files = append(e.base.files, "internal/store/migrations/0079_x.sql")
		got, err := e.svc.Reserve(ctx, runOf("a"), testToken, faninmcp.Reserve{Series: migs})
		want := faninmcp.ReserveAnswer{Series: migs, Number: second, Numbers: []string{first, second}}
		if diff := cmp.Diff(want, got); err != nil || diff != "" {
			t.Errorf("Reserve: %v, answer (-want +got):\n%s", err, diff)
		}
	})
	t.Run("CH-105_another_tasks_number_is_never_answered", func(t *testing.T) {
		e := newEnv(t, on(), "a", "b")
		if _, err := e.svc.Reserve(ctx, runOf("a"), testToken, faninmcp.Reserve{Series: migs}); err != nil {
			t.Fatal(err)
		}
		got, err := e.svc.Reserve(ctx, runOf("b"), testToken, faninmcp.Reserve{Series: migs})
		want := faninmcp.ReserveAnswer{Series: migs, Number: second, Numbers: []string{second}}
		if diff := cmp.Diff(want, got); err != nil || diff != "" {
			t.Errorf("Reserve of b: %v, answer (-want +got):\n%s", err, diff)
		}
	})
}

func wantHeld(t *testing.T, e env, task model.TaskID, want ...int) {
	t.Helper()
	got, err := e.st.Reservations(context.Background(), task)
	if err != nil {
		t.Fatalf("Reservations: %v", err)
	}
	if diff := cmp.Diff(want, got[migs]); diff != "" {
		t.Errorf("held by %s (-want +got):\n%s", task, diff)
	}
}
