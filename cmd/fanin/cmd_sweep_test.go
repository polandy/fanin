package main

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/cli"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// stuckTree is the worktree the sweep tests leave stuck.
const stuckTree = "/r/alpha-fix"

// stuckConfig is doctorConfig with a worktree resource of alpha whose removal failed.
func stuckConfig(t *testing.T) string {
	t.Helper()
	dir := doctorConfig(t)
	st, err := store.Open(context.Background(), filepath.Join(dir, "fanin.db"), clock.NewManual(time.Unix(0, 0)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := st.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := st.RegisterResource(t.Context(), model.Resource{Kind: model.ResourceWorktree, Locator: stuckTree,
		Project: projAlpha, TaskID: "a1"}); err != nil {
		t.Fatal(err)
	}
	open, err := st.OpenResources(t.Context(), projAlpha)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.MarkResource(ctx, open[0].ID, "unable to prune")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return dir
}

// reapCount counts the passes the daemon was asked for.
type reapCount struct{ n int }

func (r *reapCount) Request() { r.n++ }

// see SCENARIOS SW-14, SW-16
func TestSweepCommand(t *testing.T) {
	t.Run("SW-14_fanin_sweep_shows_a_resource_with_last_error", func(t *testing.T) {
		code, out, errOut := runArgs(t, defaultRegistry, nil, flagConfig, stuckConfig(t), "sweep")
		if code != cli.ExitOK || errOut != "" {
			t.Fatalf("sweep = %d %q\n%s", code, errOut, out)
		}
		for _, w := range []string{"KIND", "ERROR", projAlpha, "worktree", stuckTree, "a1", "unable to prune"} {
			if !strings.Contains(out, w) {
				t.Errorf("list lacks %q:\n%s", w, out)
			}
		}
	})
	t.Run("SW-14_nothing_stuck_says_so", func(t *testing.T) {
		code, out, _ := runArgs(t, defaultRegistry, nil, flagConfig, doctorConfig(t), "sweep")
		if code != cli.ExitOK || !strings.Contains(out, "nothing is stuck") {
			t.Errorf("sweep = %d %q, want the nothing-stuck line", code, out)
		}
	})
	t.Run("SW-14_without_the_config_directory_is_a_usage_error", func(t *testing.T) {
		if code, _, _ := runArgs(t, defaultRegistry, nil, "sweep"); code != cli.ExitUsage {
			t.Errorf("exit = %d, want usage", code)
		}
	})
	t.Run("SW-16_now_asks_the_daemon_for_one_reaper_pass", func(t *testing.T) {
		clk := clock.NewManual(statusT0)
		st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "fanin.db"), clk)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		reg := api.NewRegistry()
		api.RegisterBuiltins(reg)
		rc := &reapCount{}
		h, err := api.New(api.Config{Source: st, OwnerToken: statusToken, Clock: clk, Registry: reg,
			Projects: fixed([]string{projAlpha}), Reap: rc})
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(h)
		t.Cleanup(srv.Close)
		env := map[string]string{envURL: srv.URL, envToken: statusToken}
		code, out, errOut := runArgs(t, defaultRegistry, env, "sweep", "--now")
		if code != cli.ExitOK || rc.n != 1 {
			t.Fatalf("sweep --now = %d %q %q, passes %d, want 1", code, out, errOut, rc.n)
		}
	})
	t.Run("SW-16_now_without_a_daemon_is_an_error", func(t *testing.T) {
		if code, _, _ := runArgs(t, defaultRegistry, nil, "sweep", "--now"); code == cli.ExitOK {
			t.Error("sweep --now without a daemon exited 0")
		}
	})
}
