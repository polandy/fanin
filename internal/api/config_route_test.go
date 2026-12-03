package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/reload"
)

// fixed is a Config function that always answers v.
func fixed[T any](v T) func() T { return func() T { return v } }

const pathReload = "/api/v1/config/reload"

// fakeReloader answers one reload.
type fakeReloader struct {
	detail string
	err    error
	calls  int
}

func (f *fakeReloader) Reload(context.Context) (string, error) {
	f.calls++
	return f.detail, f.err
}

// TestConfigReloadRoute covers SCENARIOS CR-9 and CR-2: POST /api/v1/config/reload runs the reload and maps its
// refusals; without a reloader it answers 500 and reloads nothing.
func TestConfigReloadRoute(t *testing.T) {
	t.Run("CR-9_a_reload_answers_the_detail", func(t *testing.T) {
		rl := &fakeReloader{detail: "live: projects.alpha.max_parallel"}
		e := newEnvConfig(t, func(c *Config) { c.Reload = rl })
		ack, err := client.New(e.srv.URL, ownerToken, nil).ConfigReload(context.Background())
		if err != nil || ack.Detail != rl.detail || rl.calls != 1 {
			t.Fatalf("ConfigReload = %+v, %v, calls %d; want the detail once", ack, err, rl.calls)
		}
	})

	t.Run("CR-9_without_a_reloader_the_route_answers_500", func(t *testing.T) {
		e := newEnvConfig(t, func(*Config) {})
		if resp := e.do(t, http.MethodPost, pathReload, ownerToken, nil); resp.StatusCode != http.StatusInternalServerError {
			t.Errorf("POST %s = %d, want 500", pathReload, resp.StatusCode)
		}
	})

	t.Run("CR-9_the_route_needs_the_owner_token", func(t *testing.T) {
		rl := &fakeReloader{}
		e := newEnvConfig(t, func(c *Config) { c.Reload = rl })
		if resp := e.do(t, http.MethodPost, pathReload, "", nil); resp.StatusCode != http.StatusUnauthorized || rl.calls != 0 {
			t.Errorf("POST without token = %d, calls %d; want 401 and none", resp.StatusCode, rl.calls)
		}
	})

	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"CR-2_an_invalid_config_is_400", fmt.Errorf("%w: %w", reload.ErrConfig, config.ErrInvalid), http.StatusBadRequest},
		{"CR-5_a_refused_reload_is_409", fmt.Errorf("%w: live tasks", reload.ErrRefused), http.StatusConflict},
		{"CR-1_an_unrecorded_reload_is_500", fmt.Errorf("%w: store closed", reload.ErrUnrecorded), http.StatusInternalServerError},
		{"an_unknown_error_is_500", errors.New("boom"), http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnvConfig(t, func(c *Config) { c.Reload = &fakeReloader{err: tc.err} })
			_, err := client.New(e.srv.URL, ownerToken, nil).ConfigReload(context.Background())
			var ce *client.Error
			if !errors.As(err, &ce) || ce.Status != tc.want {
				t.Errorf("ConfigReload err = %v, want status %d", err, tc.want)
			}
		})
	}
}
