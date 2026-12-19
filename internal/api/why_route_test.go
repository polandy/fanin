package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// whyEnv serves the routes over a fresh store whose logs land in the returned sink.
func whyEnv(t *testing.T) (*env, *syncBuf) {
	t.Helper()
	logs := &syncBuf{}
	e := newEnvConfig(t, func(c *Config) { c.Logger = slog.New(slog.NewTextHandler(logs, nil)) })
	return e, logs
}

// whyTask stores task id of alpha in state.
func whyTask(t *testing.T, e *env, id model.TaskID, state model.TaskState) {
	t.Helper()
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Title: "why", Shape: model.ShapePR}); err != nil {
			return err
		}
		if state == model.TaskQueued {
			return nil
		}
		return tx.SetTaskState(ctx, id, state, "test")
	})
}

// TestWhyRoute answers GET /api/v1/tasks/{id}/why from the store (SCENARIOS ST-7).
func TestWhyRoute(t *testing.T) {
	ctx := context.Background()
	t.Run("ST-7_paused_project_is_the_reason", func(t *testing.T) {
		e, _ := whyEnv(t)
		whyTask(t, e, "w1", model.TaskQueued)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.RequestPause(ctx, projAlpha)
			return err
		})
		got, err := client.New(e.srv.URL, ownerToken, nil).Why(ctx, "w1")
		if err != nil {
			t.Fatalf("Why: %v", err)
		}
		if got.ReasonCode != string(WhyProjectPaused) || !strings.Contains(got.Sentence, projAlpha) ||
			got.Since.IsZero() {
			t.Errorf("why = %+v, want %q naming %s with a since", got, WhyProjectPaused, projAlpha)
		}
	})
	t.Run("ST-7_armed_timer_is_read_from_the_store", func(t *testing.T) {
		e, _ := whyEnv(t)
		whyTask(t, e, "w1", model.TaskRunning)
		due := t0.Add(time.Hour)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.ArmTimer(ctx, store.Timer{Project: projAlpha, TaskID: "w1", Kind: whyTimerKind, DueAt: due})
			return err
		})
		got, err := client.New(e.srv.URL, ownerToken, nil).Why(ctx, "w1")
		if err != nil {
			t.Fatalf("Why: %v", err)
		}
		if got.ReasonCode != string(WhyTimer) || !strings.Contains(got.Sentence, due.Format(time.RFC3339)) {
			t.Errorf("why = %+v, want %q naming %s", got, WhyTimer, due.Format(time.RFC3339))
		}
	})
	t.Run("ST-7_unknown_task_is_404", func(t *testing.T) {
		e, _ := whyEnv(t)
		_, err := client.New(e.srv.URL, ownerToken, nil).Why(ctx, "nope")
		var apiErr *client.Error
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusNotFound {
			t.Errorf("err = %v, want a 404", err)
		}
	})
	t.Run("ST-7_store_error_is_500_never_a_guessed_reason", func(t *testing.T) {
		e, _ := whyEnv(t)
		whyTask(t, e, "w1", model.TaskQueued)
		_, err := serveSource(t, failingSource{Source: e.st}).Why(ctx, "w1")
		var apiErr *client.Error
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusInternalServerError {
			t.Errorf("err = %v, want a 500", err)
		}
	})
}

// TestWhyNoDriverIsLogged: a task nothing drives answers no_driver and logs it as a bug (SCENARIOS BR-13).
func TestWhyNoDriverIsLogged(t *testing.T) {
	t.Run("BR-13_no_driver_is_logged", func(t *testing.T) {
		e, logs := whyEnv(t)
		whyTask(t, e, "w1", model.TaskRunning)
		got, err := client.New(e.srv.URL, ownerToken, nil).Why(context.Background(), "w1")
		if err != nil {
			t.Fatalf("Why: %v", err)
		}
		if got.ReasonCode != string(WhyNoDriver) {
			t.Errorf("reason = %q, want %q", got.ReasonCode, WhyNoDriver)
		}
		if l := logs.String(); !strings.Contains(l, "level=ERROR") || !strings.Contains(l, "task_id=w1") ||
			!strings.Contains(l, whyNoDriverLog) {
			t.Errorf("log = %q, want an error naming task w1", l)
		}
	})
}

// TestWhyRouteVerifiedAfter: a verified after edge keeps naming the merged predecessor until its hook passed (CH-67).
func TestWhyRouteVerifiedAfter(t *testing.T) {
	cases := []struct {
		name     string
		verified bool
		hook     model.EventType
		reason   WhyCode
		words    string
	}{
		{"CH-67_a_failed_hook_names_the_predecessor_and_the_failure", true, model.EventHookFailed, WhyAfterTasks, "post-merge hook failed"},
		{"CH-67_a_missing_hook_end_is_not_a_pass", true, "", WhyAfterTasks, "has not passed"},
		{"CH-67_a_passed_hook_frees_the_dependent", true, model.EventHookFinished, WhyReady, ""},
		{"CH-68_plain_after_ignores_a_failed_hook", false, model.EventHookFailed, WhyReady, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e, _ := whyEnv(t)
			e.tx(t, func(ctx context.Context, tx *store.Tx) error {
				dep := model.Task{ID: "w2", Project: projAlpha, Title: "dep", Shape: model.ShapePR, After: []model.TaskID{"w1"}}
				if c.verified {
					dep.AfterVerified = []model.TaskID{"w1"}
				}
				for _, tk := range []model.Task{{ID: "w1", Project: projAlpha, Title: "pred", Shape: model.ShapePR}, dep} {
					if err := tx.CreateTask(ctx, tk); err != nil {
						return err
					}
				}
				for _, st := range []model.TaskState{model.TaskRunning, model.TaskGating, model.TaskPostMerge} {
					if err := tx.SetTaskState(ctx, "w1", st, "test"); err != nil {
						return err
					}
				}
				for _, typ := range []model.EventType{model.EventMerged, c.hook} {
					if typ == "" {
						continue
					}
					if _, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: projAlpha, TaskID: "w1"}); err != nil {
						return err
					}
				}
				return tx.SetTaskState(ctx, "w1", model.TaskDone, "test")
			})
			got, err := client.New(e.srv.URL, ownerToken, nil).Why(context.Background(), "w2")
			if err != nil {
				t.Fatalf("Why: %v", err)
			}
			if got.ReasonCode != string(c.reason) || !strings.Contains(got.Sentence, c.words) {
				t.Errorf("why = %+v; want %q containing %q", got, c.reason, c.words)
			}
		})
	}
}
