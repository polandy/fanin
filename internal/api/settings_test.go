package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

func newSettingsEnv(t *testing.T) (*env, *client.Client) {
	t.Helper()
	e := newEnvConfig(t, func(c *Config) {
		c.QueueToken = queueToken
		c.Owner = owner.New(c.Source.(*store.Store), owner.NoDeliverer{}, nil)
	})
	return e, client.New(e.srv.URL, ownerToken, nil)
}

var builtinWire = wire.Autonomy{Policy: "autopilot", Limits: wire.AutonomyLimits{AnswersPerTask: 4,
	ResumesPerTask: 2, NewTasksPerRun: 10, MergesPerRun: 30}}

func settingsOf(t *testing.T, c *client.Client, project string) wire.ProjectAutonomy {
	t.Helper()
	got, err := c.Settings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range got.Projects {
		if p.Project == project {
			return p
		}
	}
	t.Fatalf("no project %s in %+v", project, got.Projects)
	return wire.ProjectAutonomy{}
}

func apiStatus(t *testing.T, err error) int {
	t.Helper()
	var ce *client.Error
	if !errors.As(err, &ce) {
		t.Fatalf("error = %v, want a *client.Error", err)
	}
	return ce.Status
}

func TestSettingsRoutes(t *testing.T) {
	ctx := context.Background()
	t.Run("AU-23_the_value_per_project_says_whether_it_has_its_own", func(t *testing.T) {
		_, c := newSettingsEnv(t)
		got, err := c.Settings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff(builtinWire, got.Global); d != "" || len(got.Projects) != len(configured) {
			t.Errorf("projects %d, global (-want +got):\n%s", len(got.Projects), d)
		}
		ask, merges := "ask", 7
		if _, err := c.SetAutonomy(ctx, "", wire.AutonomyRequest{Policy: &ask}); err != nil {
			t.Fatal(err)
		}
		if _, err := c.SetAutonomy(ctx, projAlpha, wire.AutonomyRequest{
			Limits: &wire.AutonomyLimitsChange{MergesPerRun: &merges}}); err != nil {
			t.Fatal(err)
		}
		alpha, gamma := settingsOf(t, c, projAlpha), settingsOf(t, c, projGamma)
		if !alpha.Own || alpha.Policy != ask || alpha.Limits.MergesPerRun != merges {
			t.Errorf("alpha = %+v", alpha)
		}
		if gamma.Own || gamma.Policy != ask || gamma.Limits.MergesPerRun != 30 {
			t.Errorf("gamma = %+v", gamma)
		}
		if _, err := c.ClearProjectAutonomy(ctx, projAlpha); err != nil {
			t.Fatal(err)
		}
		if got := settingsOf(t, c, projAlpha); got.Own || got.Limits.MergesPerRun != 30 {
			t.Errorf("alpha after clear = %+v", got)
		}
	})
	zero, sometimes, ask := 0, "sometimes", "ask"
	for _, tc := range []struct {
		name, project string
		req           wire.AutonomyRequest
		status        int
	}{
		{"an_unknown_policy", projAlpha, wire.AutonomyRequest{Policy: &sometimes}, http.StatusBadRequest},
		{"a_limit_of_zero", "", wire.AutonomyRequest{Policy: &ask,
			Limits: &wire.AutonomyLimitsChange{AnswersPerTask: &zero}}, http.StatusBadRequest},
		{"nothing_named", "", wire.AutonomyRequest{}, http.StatusBadRequest},
		{"an_unknown_project", nope, wire.AutonomyRequest{Policy: &ask}, http.StatusNotFound},
		{"the_global_scope_as_a_project", "global", wire.AutonomyRequest{Policy: &ask}, http.StatusNotFound},
	} {
		t.Run("AU-23_"+tc.name+"_changes_nothing", func(t *testing.T) {
			e, c := newSettingsEnv(t)
			_, err := c.SetAutonomy(ctx, tc.project, tc.req)
			if got := apiStatus(t, err); got != tc.status {
				t.Errorf("status = %d (%v), want %d", got, err, tc.status)
			}
			rows, err := e.st.OwnerSettings(ctx)
			if err != nil || len(rows) != 0 {
				t.Errorf("rows = %v, %v; want none", rows, err)
			}
		})
	}
	t.Run("AU-23_an_unknown_key_is_refused", func(t *testing.T) {
		e, _ := newSettingsEnv(t)
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, e.srv.URL+"/api/v1/settings/autonomy",
			strings.NewReader(`{"policy":"ask","limits":{"merge_per_run":3}}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+ownerToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		rows, err := e.st.OwnerSettings(ctx)
		if resp.StatusCode != http.StatusBadRequest || err != nil || len(rows) != 0 {
			t.Errorf("status = %d, rows %v (%v); want 400 and none", resp.StatusCode, rows, err)
		}
	})
	t.Run("AU-24_the_queue_token_changes_nothing", func(t *testing.T) {
		e, _ := newSettingsEnv(t)
		q := client.New(e.srv.URL, queueToken, nil)
		_, errGlobal := q.SetAutonomy(ctx, "", wire.AutonomyRequest{Policy: &ask})
		_, errProject := q.SetAutonomy(ctx, projAlpha, wire.AutonomyRequest{Policy: &ask})
		_, errClear := q.ClearProjectAutonomy(ctx, projAlpha)
		for _, err := range []error{errGlobal, errProject, errClear} {
			if got := apiStatus(t, err); got != http.StatusUnauthorized {
				t.Errorf("status = %d (%v), want 401", got, err)
			}
		}
		rows, err := e.st.OwnerSettings(ctx)
		if err != nil || len(rows) != 0 {
			t.Errorf("rows = %v, %v; want none", rows, err)
		}
	})
	t.Run("AU-25_an_unreadable_setting_gives_no_values", func(t *testing.T) {
		e, c := newSettingsEnv(t)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetOwnerSetting(ctx, store.OwnerSetting{Scope: projGamma, Key: "autonomy.policy", Value: "x"})
		})
		got, err := c.Settings(ctx)
		if status := apiStatus(t, err); status != http.StatusInternalServerError ||
			!strings.Contains(err.Error(), "autonomy.policy") {
			t.Errorf("Settings = %+v, %v; want a 500 naming the key", got, err)
		}
	})
}
