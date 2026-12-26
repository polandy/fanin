package api

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/google/go-cmp/cmp"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

var errRefused = errors.New("refused")

type fakeIntake struct {
	got      []intake.TaskRequest
	err      error
	warnings []model.IntakeWarning
	checks   []intake.TaskRequest
	checked  intake.Checked
	listed   []string
	paths    intake.PathList
}

func (f *fakeIntake) Check(_ context.Context, r intake.TaskRequest) (intake.Checked, error) {
	f.checks = append(f.checks, r)
	return f.checked, f.err
}

func (f *fakeIntake) Paths(_ context.Context, project, prefix string) (intake.PathList, error) {
	f.listed = append(f.listed, project+" "+prefix)
	return f.paths, f.err
}

func (f *fakeIntake) Enqueue(_ context.Context, r intake.TaskRequest) (model.Task, error) {
	if f.err != nil {
		return model.Task{}, f.err
	}
	f.got = append(f.got, r)
	return model.Task{ID: "alpha-1", Project: r.Project, Title: r.Task, Shape: model.ShapePR, State: model.TaskQueued,
		OwnerTask: true, After: r.After, AllowedPaths: r.AllowedPaths, Priority: r.Priority, Warnings: f.warnings}, nil
}

func (f *fakeIntake) Edit(context.Context, model.TaskID, intake.EditRequest) (intake.Edited, error) {
	return intake.Edited{}, f.err
}

func startTaskAPI(t *testing.T, in Intake) (*store.Store, *client.Client) {
	t.Helper()
	st := storetest.Open(t, clock.NewManual(t0))
	reg := NewRegistry()
	RegisterBuiltins(reg)
	h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clock.NewManual(t0), Registry: reg,
		Projects: fixed(configured), Intake: in})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return st, client.New(srv.URL, ownerToken, nil)
}

func TestPostTasksQueuesTheRequest(t *testing.T) {
	in := &fakeIntake{}
	_, c := startTaskAPI(t, in)
	got, err := c.AddTask(context.Background(), wire.TaskRequest{Project: projAlpha, Task: "x", After: []string{"t0"}})
	if err != nil || got.ID != "alpha-1" || !got.OwnerTask {
		t.Fatalf("AddTask = %+v, %v", got, err)
	}
	if len(in.got) != 1 || in.got[0].Task != "x" || len(in.got[0].After) != 1 || in.got[0].After[0] != "t0" {
		t.Errorf("intake saw %+v", in.got)
	}
}

func TestPostTasksCarriesAllowedPathsSC1(t *testing.T) {
	in := &fakeIntake{}
	_, c := startTaskAPI(t, in)
	paths := []string{"internal/scope/", "docs/**"}
	got, err := c.AddTask(context.Background(), wire.TaskRequest{Project: projAlpha, Task: "x", AllowedPaths: paths})
	if err != nil {
		t.Fatalf("AddTask: %v", err)
	}
	if len(in.got) != 1 || !slices.Equal(in.got[0].AllowedPaths, paths) || !slices.Equal(got.AllowedPaths, paths) {
		t.Errorf("intake saw %+v, answer %+v; want allowed paths %q in both", in.got, got, paths)
	}
}

func TestPostTasksCarriesThePriorityCH6(t *testing.T) {
	in := &fakeIntake{}
	_, c := startTaskAPI(t, in)
	got, err := c.AddTask(context.Background(), wire.TaskRequest{Project: projAlpha, Task: "x",
		Priority: string(model.PriorityHigh)})
	if err != nil {
		t.Fatalf("AddTask: %v", err)
	}
	if len(in.got) != 1 || in.got[0].Priority != model.PriorityHigh || got.Priority != string(model.PriorityHigh) {
		t.Errorf("intake saw %+v, answer %+v; want priority high in both", in.got, got)
	}
}

func TestPostTasksErrorsMapToStatus(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		status int
	}{
		{"invalid", intake.ErrInvalid, http.StatusBadRequest},
		{"unknown project", intake.ErrUnknownProject, http.StatusNotFound},
		{"exists", intake.ErrExists, http.StatusConflict},
		{"other", errRefused, http.StatusInternalServerError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, c := startTaskAPI(t, &fakeIntake{err: tt.err})
			_, err := c.AddTask(context.Background(), wire.TaskRequest{Project: projAlpha, Task: "x"})
			var ce *client.Error
			if !errors.As(err, &ce) || ce.Status != tt.status {
				t.Errorf("err = %v; want status %d", err, tt.status)
			}
		})
	}
}

func TestPostTasksWithoutIntakeIs500(t *testing.T) {
	_, c := startTaskAPI(t, nil)
	_, err := c.AddTask(context.Background(), wire.TaskRequest{Project: projAlpha, Task: "x"})
	var ce *client.Error
	if !errors.As(err, &ce) || ce.Status != http.StatusInternalServerError {
		t.Errorf("err = %v; want 500", err)
	}
}

func TestGetTasksListsOpenTasksOfAProject(t *testing.T) {
	st, c := startTaskAPI(t, nil)
	err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		for _, tk := range []model.Task{
			{ID: "a1", Project: projAlpha, Title: "one", Shape: model.ShapePR},
			{ID: "b1", Project: projBeta, Title: "two", Shape: model.ShapePR},
		} {
			if err := tx.CreateTask(ctx, tk); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	all, err := c.Tasks(context.Background(), "")
	if err != nil || len(all.Tasks) != 2 {
		t.Fatalf("Tasks(all) = %+v, %v; want 2", all, err)
	}
	one, err := c.Tasks(context.Background(), projAlpha)
	if err != nil || len(one.Tasks) != 1 || one.Tasks[0].ID != "a1" {
		t.Errorf("Tasks(alpha) = %+v, %v; want a1", one, err)
	}
}

func TestPostTasksReturnsTheWarnings(t *testing.T) {
	t.Run("IN-16_post_returns_the_structured_warnings", func(t *testing.T) {
		warn := []model.IntakeWarning{{Code: intake.WarnNoScope, Message: "no allowed_paths; name them"}}
		in := &fakeIntake{warnings: warn}
		_, c := startTaskAPI(t, in)
		got, err := c.AddTask(context.Background(), wire.TaskRequest{Project: projAlpha, Task: "x"})
		if err != nil {
			t.Fatalf("AddTask: %v", err)
		}
		want := []wire.IntakeWarning{{Code: intake.WarnNoScope, Message: "no allowed_paths; name them"}}
		if d := cmp.Diff(want, got.Warnings); d != "" {
			t.Errorf("IN-16 warnings (-want +got):\n%s", d)
		}
		if len(in.got) != 1 || !in.got[0].Check {
			t.Errorf("intake saw %+v; want the thin-task check on for the API", in.got)
		}
	})
}

func TestStoredWarningsReachTheTaskViewAndTheBoard(t *testing.T) {
	t.Run("IN-18_task_view_and_board_carry_the_warnings", func(t *testing.T) {
		st, c := startTaskAPI(t, &fakeIntake{})
		ctx := context.Background()
		err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			for _, id := range []model.TaskID{"w1", "w2", "w3"} {
				task := model.Task{ID: id, Project: projAlpha, Title: string(id), Prompt: "p", Shape: model.ShapePR,
					State: model.TaskQueued, OwnerTask: true}
				if id == "w1" {
					task.Warnings = []model.IntakeWarning{{Code: intake.WarnNoTests, Message: "no tests line"}}
				}
				if id == "w3" {
					task.Warnings = []model.IntakeWarning{{Code: intake.WarnDefaultScope, Message: "default scope"}}
				}
				if err := tx.CreateTask(ctx, task); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("Transition: %v", err)
		}
		d, err := c.Task(ctx, "w1")
		if err != nil || len(d.Task.Warnings) != 1 || d.Task.Warnings[0].Code != intake.WarnNoTests {
			t.Errorf("task view = %+v, %v; want the stored warning", d.Task.Warnings, err)
		}
		snap, err := c.Snapshot(ctx)
		if err != nil {
			t.Fatalf("Snapshot: %v", err)
		}
		for _, b := range snap.Board {
			if b.Project == projAlpha && b.IntakeWarned != 1 {
				t.Errorf("IN-18 board %s IntakeWarned = %d; want 1", b.Project, b.IntakeWarned)
			}
		}
	})
}

func TestPostTasksAfterLevelCH64(t *testing.T) {
	in := &fakeIntake{}
	_, c := startTaskAPI(t, in)
	ctx := context.Background()
	if _, err := c.AddTask(ctx, wire.TaskRequest{Project: projAlpha, Task: "x", After: []string{"t0", "t1@verified"}}); err != nil {
		t.Fatalf("AddTask: %v", err)
	}
	if len(in.got) != 1 || !slices.Equal(in.got[0].After, []model.TaskID{"t0", "t1"}) ||
		!slices.Equal(in.got[0].AfterVerified, []model.TaskID{"t1"}) {
		t.Errorf("CH-64: intake saw %+v; want after [t0 t1] with t1 verified", in.got)
	}
	if _, err := c.AddTask(ctx, wire.TaskRequest{Project: projAlpha, Task: "x", After: []string{"t1@deployed"}}); err == nil {
		t.Error("CH-64: AddTask with an unknown level = nil; want a bad request")
	}
	if _, err := c.EditTask(ctx, "alpha-1", wire.EditTaskRequest{After: &[]string{"t1@deployed"}}); err == nil {
		t.Error("CH-64: EditTask with an unknown level = nil; want a bad request")
	}
	if _, err := c.EditTask(ctx, "alpha-1", wire.EditTaskRequest{After: &[]string{"t1@verified"}}); err != nil {
		t.Errorf("CH-64: EditTask with a verified level = %v; want it accepted", err)
	}
}

// see SCENARIOS CH-99
func TestTasksAfterStartedCH99(t *testing.T) {
	in := &fakeIntake{}
	_, c := startTaskAPI(t, in)
	ctx := context.Background()
	if _, err := c.AddTask(ctx, wire.TaskRequest{Project: projAlpha, Task: "x", After: []string{"t0", "t1@started"}}); err != nil {
		t.Fatalf("AddTask: %v", err)
	}
	if len(in.got) != 1 || !slices.Equal(in.got[0].After, []model.TaskID{"t0", "t1"}) ||
		!slices.Equal(in.got[0].AfterStarted, []model.TaskID{"t1"}) {
		t.Errorf("CH-99: intake saw %+v; want after [t0 t1] with t1 at the started level", in.got)
	}
	_, err := c.AddTask(ctx, wire.TaskRequest{Project: projAlpha, Task: "x", After: []string{"A@begun"}})
	if err == nil || !strings.Contains(err.Error(), "use started, merged or verified") || len(in.got) != 1 {
		t.Errorf("CH-99: AddTask(A@begun) = %v, %d requests; want a refusal with the three levels", err, len(in.got))
	}
	if _, err := c.EditTask(ctx, "alpha-1", wire.EditTaskRequest{After: &[]string{"t1@started"}}); err != nil {
		t.Errorf("CH-99: EditTask with the started level = %v; want it accepted", err)
	}
}

func TestPostTasksDryRunAndAcceptIN27(t *testing.T) {
	ctx := context.Background()
	t.Run("IN-27_dry_run_answers_the_check_and_queues_nothing", func(t *testing.T) {
		in := &fakeIntake{checked: intake.Checked{Lane: "ui", Warnings: []model.IntakeWarning{{Code: intake.WarnNoTests, Message: "m"}}}}
		e := newEnvConfig(t, func(c *Config) { c.Intake = in })
		body := strings.NewReader(`{"project":"` + projAlpha + `","task":"x","dry_run":true}`)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.srv.URL+"/api/v1/tasks", body)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+ownerToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		var got wire.TaskCheck
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("answer %d, %v; want 200 and a TaskCheck", resp.StatusCode, err)
		}
		want := wire.TaskCheck{Lane: "ui", Warnings: []wire.IntakeWarning{{Code: intake.WarnNoTests, Message: "m"}}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("answer (-want +got):\n%s", diff)
		}
		if len(in.checks) != 1 || len(in.got) != 0 {
			t.Errorf("checks %d, adds %d; want one check and no add", len(in.checks), len(in.got))
		}
	})
	t.Run("IN-26_accept_warnings_reaches_intake", func(t *testing.T) {
		in := &fakeIntake{}
		_, c := startTaskAPI(t, in)
		if _, err := c.AddTask(ctx, wire.TaskRequest{Project: projAlpha, Task: "x", AcceptWarnings: true}); err != nil {
			t.Fatalf("AddTask: %v", err)
		}
		if len(in.got) != 1 || !in.got[0].AcceptWarnings || !in.got[0].Check {
			t.Errorf("request = %+v; want accept_warnings and the check on", in.got)
		}
	})
}
