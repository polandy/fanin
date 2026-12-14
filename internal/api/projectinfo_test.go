package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/palette"
	"github.com/polandy/fanin/internal/store"
)

// projectInfoOf returns the snapshot's project_info entry of project.
func projectInfoOf(t *testing.T, snap wire.Snapshot, project string) wire.ProjectInfo {
	t.Helper()
	for _, p := range snap.ProjectInfo {
		if p.Name == project {
			return p
		}
	}
	t.Fatalf("project_info has no %q: %+v", project, snap.ProjectInfo)
	return wire.ProjectInfo{}
}

// see SCENARIOS UI-6: one entry per name in projects, in that order, with the config facts, pause flag and colour.
func TestUI6_ProjectInfo(t *testing.T) {
	t.Run("UI-6_one_entry_per_project_in_projects_order", func(t *testing.T) {
		e := newEnvConfig(t, func(c *Config) { c.ProjectInfo = testProjectInfo })
		fill(t, e)
		snap := snapshot(t, e)
		var names []string
		for _, p := range snap.ProjectInfo {
			names = append(names, p.Name)
		}
		if diff := cmp.Diff(snap.Projects, names); diff != "" {
			t.Errorf("project_info names (-projects +got):\n%s", diff)
		}
	})
	t.Run("UI-6_config_facts_and_derived_colour", func(t *testing.T) {
		e := newEnvConfig(t, func(c *Config) { c.ProjectInfo = testProjectInfo })
		got := projectInfoOf(t, snapshot(t, e), projAlpha)
		want := wire.ProjectInfo{Name: projAlpha, Host: hostNUC, Forge: forgeGH, WorkerKind: kindClaude,
			Runtime: rtHerdr, MaxParallel: 2, Color: palette.Derived(projAlpha), ColorSource: wire.ColorDerived}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("alpha (-want +got):\n%s", diff)
		}
	})
	t.Run("UI-6_override_colour", func(t *testing.T) {
		e := newEnvConfig(t, func(c *Config) { c.ProjectInfo = testProjectInfo })
		fill(t, e)
		got := projectInfoOf(t, snapshot(t, e), projBeta)
		if got.Color != palette.Orange || got.ColorSource != wire.ColorOverride {
			t.Errorf("beta colour = %q (%q), want %q (%q)", got.Color, got.ColorSource, palette.Orange,
				wire.ColorOverride)
		}
	})
	t.Run("UI-6_paused_while_requested_and_while_in_force_until_resumed", func(t *testing.T) {
		e := newEnvConfig(t, func(c *Config) { c.ProjectInfo = testProjectInfo })
		if projectInfoOf(t, snapshot(t, e), projAlpha).Paused {
			t.Fatal("alpha paused before any pause")
		}
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.RequestPause(ctx, projAlpha)
			return err
		})
		if !projectInfoOf(t, snapshot(t, e), projAlpha).Paused {
			t.Error("alpha not paused after the pause request")
		}
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.ConsumePause(ctx, projAlpha)
			return err
		})
		if !projectInfoOf(t, snapshot(t, e), projAlpha).Paused {
			t.Error("alpha not paused after a worker start consumed the pause")
		}
		e.tx(t, func(ctx context.Context, tx *store.Tx) error { return tx.Resume(ctx, projAlpha) })
		if projectInfoOf(t, snapshot(t, e), projAlpha).Paused {
			t.Error("alpha still paused after resume")
		}
	})
	t.Run("UI-6_unreadable_project_config_keeps_its_entry_with_an_error", func(t *testing.T) {
		e := newEnvConfig(t, func(c *Config) { c.ProjectInfo = testProjectInfo })
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.RequestPause(ctx, projGamma)
			return err
		})
		got := projectInfoOf(t, snapshot(t, e), projGamma)
		if !strings.Contains(got.Error, errProjectConfig.Error()) {
			t.Errorf("gamma error = %q, want it to name %q", got.Error, errProjectConfig)
		}
		want := wire.ProjectInfo{Name: projGamma, Paused: true, PausedSince: got.PausedSince, PauseSource: wire.PauseSourceOwner, Color: palette.Derived(projGamma),
			ColorSource: wire.ColorDerived, Error: got.Error}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("gamma (-want +got):\n%s", diff)
		}
	})
	t.Run("UI-6_without_a_resolver_name_pause_and_derived_colour", func(t *testing.T) {
		e := newEnv(t)
		want := wire.ProjectInfo{Name: projAlpha, Color: palette.Derived(projAlpha), ColorSource: wire.ColorDerived}
		if diff := cmp.Diff(want, projectInfoOf(t, snapshot(t, e), projAlpha)); diff != "" {
			t.Errorf("alpha (-want +got):\n%s", diff)
		}
	})
}

// pauseFailingSource reads like the store but cannot read the pause flags.
type pauseFailingSource struct{ Source }

func (pauseFailingSource) Pauses(context.Context) ([]store.Pause, error) { return nil, errStore }

// see SCENARIOS UI-6: an unreadable pause table fails the snapshot closed, never a snapshot that says "not paused".
func TestUI6_UnreadablePauseFlagsFailTheSnapshot(t *testing.T) {
	e := newEnv(t)
	reg := NewRegistry()
	RegisterBuiltins(reg)
	h, err := New(Config{Source: pauseFailingSource{e.st}, OwnerToken: ownerToken, Clock: clock.NewManual(t0),
		Registry: reg, Projects: fixed(configured)})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, ownerGet("/api/v1/snapshot"))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	var body wire.ErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || !strings.Contains(body.Error.Message, "pause") {
		t.Errorf("body = %s, %v; want a message about the pause flags", rec.Body.String(), err)
	}
}
