package api

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/polandy/fanin/internal/api/client"
)

const pathStatsRebuild = "/api/v1/stats/rebuild"

// fakeStats answers one rebuild.
type fakeStats struct {
	detail string
	err    error
	calls  int
}

func (f *fakeStats) RebuildStats(context.Context) (string, error) {
	f.calls++
	return f.detail, f.err
}

// TestStatsRebuildRoute covers SCENARIOS SF-7.
func TestStatsRebuildRoute(t *testing.T) {
	t.Run("SF-7_a_rebuild_answers_the_detail", func(t *testing.T) {
		st := &fakeStats{detail: "rebuilt 3 tasks, 4 runs"}
		e := newEnvConfig(t, func(c *Config) { c.Stats = st })
		ack, err := client.New(e.srv.URL, ownerToken, nil).StatsRebuild(context.Background())
		if err != nil || ack.Detail != st.detail || st.calls != 1 {
			t.Fatalf("StatsRebuild = %+v, %v, calls %d; want the detail once", ack, err, st.calls)
		}
	})
	t.Run("SF-7_without_the_service_the_route_answers_500", func(t *testing.T) {
		e := newEnvConfig(t, func(*Config) {})
		if resp := e.do(t, http.MethodPost, pathStatsRebuild, ownerToken, nil); resp.StatusCode != http.StatusInternalServerError {
			t.Errorf("POST %s = %d, want 500", pathStatsRebuild, resp.StatusCode)
		}
	})
	t.Run("SF-7_the_route_needs_the_owner_token", func(t *testing.T) {
		st := &fakeStats{}
		e := newEnvConfig(t, func(c *Config) { c.Stats = st })
		if resp := e.do(t, http.MethodPost, pathStatsRebuild, "", nil); resp.StatusCode != http.StatusUnauthorized || st.calls != 0 {
			t.Errorf("POST without token = %d, calls %d; want 401 and none", resp.StatusCode, st.calls)
		}
	})
	t.Run("SF-7_a_failed_rebuild_is_500_with_the_cause", func(t *testing.T) {
		e := newEnvConfig(t, func(c *Config) { c.Stats = &fakeStats{err: errors.New("store closed")} })
		_, err := client.New(e.srv.URL, ownerToken, nil).StatsRebuild(context.Background())
		var ce *client.Error
		if !errors.As(err, &ce) || ce.Status != http.StatusInternalServerError {
			t.Errorf("StatsRebuild err = %v, want status 500", err)
		}
	})
}
