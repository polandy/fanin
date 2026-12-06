package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/storetest"
)

// fakeReap counts the reaper passes asked for.
type fakeReap struct{ n int }

func (f *fakeReap) Request() { f.n++ }

func newReapServer(t *testing.T, r Reaper) *httptest.Server {
	t.Helper()
	st := storetest.Open(t, clock.NewManual(t0))
	reg := NewRegistry()
	RegisterBuiltins(reg)
	h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clock.NewManual(t0), Registry: reg,
		Projects: fixed(configured), Reap: r})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

// see SCENARIOS SW-16
func TestReapRoute(t *testing.T) {
	t.Run("SW-16_post_reap_asks_for_one_reaper_pass", func(t *testing.T) {
		f := &fakeReap{}
		srv := newReapServer(t, f)
		var ack wire.Ack
		if code := ownerCall(t, srv, http.MethodPost, "/api/v1/reap", "", &ack); code != http.StatusOK ||
			ack.Status != wire.StatusOK {
			t.Fatalf("reap = %d %+v", code, ack)
		}
		if f.n != 1 {
			t.Errorf("passes asked for = %d, want 1", f.n)
		}
	})
	t.Run("SW-16_without_a_reaper_the_route_answers_500", func(t *testing.T) {
		srv := newReapServer(t, nil)
		var e struct{ Error wire.Error }
		if code := ownerCall(t, srv, http.MethodPost, "/api/v1/reap", "", &e); code != http.StatusInternalServerError ||
			e.Error.Code != wire.CodeInternal {
			t.Errorf("reap = %d %+v, want 500 %s", code, e.Error, wire.CodeInternal)
		}
	})
}
