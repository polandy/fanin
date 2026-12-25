package owner

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func ptr[T any](v T) *T { return &v }

// builtin is what a project without any setting has.
var builtin = Autonomy{Policy: PolicyAutopilot, Limits: Limits{AnswersPerTask: 4, ResumesPerTask: 2,
	NewTasksPerRun: 10, MergesPerRun: 30}}

func (e *env) autonomy(t *testing.T, scope string) (Autonomy, bool) {
	t.Helper()
	a, own, err := e.svc.Autonomy(context.Background(), scope)
	if err != nil {
		t.Fatal(err)
	}
	return a, own
}

func (e *env) set(t *testing.T, scope string, c AutonomyChange) {
	t.Helper()
	if err := e.svc.SetAutonomy(context.Background(), scope, c); err != nil {
		t.Fatal(err)
	}
}

func (e *env) settingRows(t *testing.T) []store.OwnerSetting {
	t.Helper()
	rows, err := e.st.OwnerSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func (e *env) corrupt(t *testing.T, scope, key, value string) {
	t.Helper()
	e.edit(t, func(ctx context.Context, tx *store.Tx) error {
		return tx.SetOwnerSetting(ctx, store.OwnerSetting{Scope: scope, Key: key, Value: value})
	})
}

func TestAutonomyValue(t *testing.T) {
	t.Run("AU-23_without_a_row_a_project_has_the_built_in_value", func(t *testing.T) {
		e := newEnv(t)
		a, own := e.autonomy(t, proj)
		if d := cmp.Diff(builtin, a); d != "" || own {
			t.Errorf("own = %v, autonomy (-want +got):\n%s", own, d)
		}
	})
	t.Run("AU-23_a_project_row_wins_over_the_global_row_key_by_key", func(t *testing.T) {
		e := newEnv(t)
		e.set(t, store.OwnerScopeGlobal, AutonomyChange{Policy: ptr(PolicyAsk), MergesPerRun: ptr(7),
			ResumesPerTask: ptr(3)})
		e.set(t, proj, AutonomyChange{MergesPerRun: ptr(1)})
		want := builtin
		want.Policy, want.Limits.MergesPerRun, want.Limits.ResumesPerTask = PolicyAsk, 1, 3
		a, own := e.autonomy(t, proj)
		if d := cmp.Diff(want, a); d != "" || !own {
			t.Errorf("own = %v, autonomy (-want +got):\n%s", own, d)
		}
		want.Limits.MergesPerRun = 7
		a, own = e.autonomy(t, "beta")
		if d := cmp.Diff(want, a); d != "" || own {
			t.Errorf("beta: own = %v, autonomy (-want +got):\n%s", own, d)
		}
	})
	t.Run("AU-23_a_cleared_project_follows_the_global_value_again", func(t *testing.T) {
		e := newEnv(t)
		e.set(t, store.OwnerScopeGlobal, AutonomyChange{Policy: ptr(PolicyAsk)})
		e.set(t, proj, AutonomyChange{Policy: ptr(PolicyAutopilot)})
		cleared, err := e.svc.ClearProjectAutonomy(context.Background(), proj)
		if err != nil || !cleared {
			t.Fatalf("ClearProjectAutonomy = %v, %v; want cleared", cleared, err)
		}
		if a, own := e.autonomy(t, proj); a.Policy != PolicyAsk || own {
			t.Errorf("after clear = %q own %v, want the global ask", a.Policy, own)
		}
		want := []string{"alpha: policy ask -> autopilot"}
		got := e.events(t, model.EventAutonomySet)
		if len(got) != 3 || !strings.HasPrefix(got[1], want[0]) || got[2] != "alpha: policy autopilot -> ask" {
			t.Errorf("autonomy_set events = %q", got)
		}
		if cleared, err := e.svc.ClearProjectAutonomy(context.Background(), proj); err != nil || cleared {
			t.Errorf("second clear = %v, %v; want nothing to clear", cleared, err)
		}
		if got := e.events(t, model.EventAutonomySet); len(got) != 3 {
			t.Errorf("events after a clear of nothing = %q, want 3", got)
		}
	})
	t.Run("AU-23_the_change_is_logged_with_the_actor", func(t *testing.T) {
		e := newEnv(t)
		ctx := model.WithActor(context.Background(), model.ActorOwner)
		if err := e.svc.SetAutonomy(ctx, store.OwnerScopeGlobal, AutonomyChange{Policy: ptr(PolicyAsk),
			MergesPerRun: ptr(5)}); err != nil {
			t.Fatal(err)
		}
		evs, err := e.st.EventsAfter(context.Background(), 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		last := evs[len(evs)-1]
		want := "global: policy autopilot -> ask, merges_per_run 30 -> 5"
		if last.Type != model.EventAutonomySet || last.Detail != want || last.Actor != model.ActorOwner ||
			last.Project != "" {
			t.Errorf("event = %s %q actor %q project %q, want %q", last.Type, last.Detail, last.Actor, last.Project, want)
		}
	})
}

func TestAutonomyRefused(t *testing.T) {
	for _, tc := range []struct {
		name   string
		scope  string
		change AutonomyChange
	}{
		{"AU-23_an_unknown_policy", proj, AutonomyChange{Policy: ptr(Policy("sometimes"))}},
		{"AU-23_a_limit_of_zero", proj, AutonomyChange{AnswersPerTask: ptr(0)}},
		{"AU-23_a_negative_limit_next_to_a_valid_value", proj,
			AutonomyChange{Policy: ptr(PolicyAsk), MergesPerRun: ptr(-1)}},
		{"AU-23_a_zero_resumes_limit", proj, AutonomyChange{ResumesPerTask: ptr(0)}},
		{"AU-23_a_zero_new_tasks_limit", proj, AutonomyChange{NewTasksPerRun: ptr(0)}},
		{"AU-23_a_change_that_names_nothing", proj, AutonomyChange{}},
		{"AU-23_an_empty_scope", "", AutonomyChange{Policy: ptr(PolicyAsk)}},
	} {
		t.Run(tc.name+"_changes_nothing", func(t *testing.T) {
			e := newEnv(t)
			if err := e.svc.SetAutonomy(context.Background(), tc.scope, tc.change); !errors.Is(err, ErrInvalidSetting) {
				t.Errorf("SetAutonomy = %v, want ErrInvalidSetting", err)
			}
			if rows, evs := e.settingRows(t), e.events(t, model.EventAutonomySet); len(rows) != 0 || len(evs) != 0 {
				t.Errorf("rows %v, events %v; want none", rows, evs)
			}
		})
	}
	t.Run("AU-23_the_global_value_is_never_cleared", func(t *testing.T) {
		e := newEnv(t)
		e.set(t, store.OwnerScopeGlobal, AutonomyChange{Policy: ptr(PolicyAsk)})
		if _, err := e.svc.ClearProjectAutonomy(context.Background(), store.OwnerScopeGlobal); !errors.Is(err, ErrInvalidSetting) {
			t.Errorf("clear global = %v, want ErrInvalidSetting", err)
		}
		if got := len(e.settingRows(t)); got != 1 {
			t.Errorf("rows = %d, want 1", got)
		}
	})
}

func TestAutonomyUnreadable(t *testing.T) {
	for _, tc := range []struct{ name, scope, key, value string }{
		{"a_policy_of_a_project", proj, "autonomy.policy", "sometimes"},
		{"a_global_limit_that_is_no_number", store.OwnerScopeGlobal, "autonomy.merges_per_run", "many"},
		{"a_global_limit_below_one", store.OwnerScopeGlobal, "autonomy.answers_per_task", "0"},
	} {
		t.Run("AU-25_"+tc.name+"_is_an_error_naming_scope_and_key", func(t *testing.T) {
			e := newEnv(t)
			e.corrupt(t, tc.scope, tc.key, tc.value)
			a, _, err := e.svc.Autonomy(context.Background(), proj)
			if !errors.Is(err, ErrUnreadableSetting) || !strings.Contains(err.Error(), tc.scope) ||
				!strings.Contains(err.Error(), tc.key) {
				t.Errorf("Autonomy = %+v, %v; want ErrUnreadableSetting naming %s %s", a, err, tc.scope, tc.key)
			}
			if a != (Autonomy{}) {
				t.Errorf("value = %+v, want none", a)
			}
		})
	}
	t.Run("AU-25_autoanswer_leaves_the_question_open", func(t *testing.T) {
		e := newEnv(t)
		e.to(t, "token budget spent", model.TaskPaused)
		qid := e.stuckOf(t)
		e.corrupt(t, proj, "autonomy.policy", "sometimes")
		if err := e.svc.AutoAnswer(context.Background(), qid, BuiltinAutonomy().Limits); !errors.Is(err, ErrUnreadableSetting) {
			t.Fatalf("AutoAnswer = %v, want ErrUnreadableSetting", err)
		}
		if got := e.state(t); got != model.TaskPaused {
			t.Errorf("task = %s, want it paused", got)
		}
		if got := len(e.openOf(t, taskID)); got != 1 {
			t.Errorf("open questions = %d, want 1", got)
		}
		e.set(t, proj, AutonomyChange{Policy: ptr(PolicyAutopilot)})
		if err := e.svc.AutoAnswer(context.Background(), qid, BuiltinAutonomy().Limits); err != nil {
			t.Errorf("AutoAnswer after the setting reads again = %v", err)
		}
	})
}
