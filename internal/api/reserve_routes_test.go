package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/reserve"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const routeNumber = "0080"

// fakeReserver answers every reserve call with err or number 0080; a call without further finds it held.
type fakeReserver struct{ err error }

func (f fakeReserver) Reserve(_ context.Context, _ model.RunID, _ string, in faninmcp.Reserve) (faninmcp.ReserveAnswer, error) {
	res := faninmcp.ReserveAnswer{Series: in.Series, Number: routeNumber, Held: !in.Further, Numbers: []string{routeNumber}}
	return res, f.err
}

// TestReserveRoute covers SCENARIOS CH-52 over HTTP: the number, and each refusal with its status.
func TestReserveRoute(t *testing.T) {
	ctx := context.Background()
	in := faninmcp.Reserve{Series: `migrations/(\d{4})_`}
	serve := func(t *testing.T, r Reserver) *faninmcp.Client {
		t.Helper()
		st := storetest.Open(t, clock.NewManual(t0))
		reg := NewRegistry()
		RegisterBuiltins(reg)
		h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clock.NewManual(t0), Registry: reg,
			Projects: fixed(configured), Reserve: r})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		srv := httptest.NewServer(h)
		t.Cleanup(srv.Close)
		c, err := faninmcp.NewClient(srv.URL, "r2", runToken, nil)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	t.Run("CH-52_answers_the_number", func(t *testing.T) {
		got, err := serve(t, fakeReserver{}).Reserve(ctx, in)
		if err != nil || got.Number != routeNumber {
			t.Fatalf("Reserve = %+v, %v; want 0080", got, err)
		}
	})
	t.Run("CH-103_further_and_held_cross_the_route", func(t *testing.T) {
		c := serve(t, fakeReserver{})
		got, err := c.Reserve(ctx, in)
		if err != nil || !got.Held || len(got.Numbers) != 1 {
			t.Errorf("Reserve = %+v, %v; want held with the numbers", got, err)
		}
		got, err = c.Reserve(ctx, faninmcp.Reserve{Series: in.Series, Further: true})
		if err != nil || got.Held {
			t.Errorf("further Reserve = %+v, %v; want not held", got, err)
		}
	})
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"CH-52_off_is_400", fmt.Errorf("%w: alpha", reserve.ErrOff), http.StatusBadRequest, wire.CodeBadRequest},
		{"CH-52_unknown_series_is_400", reserve.ErrSeries, http.StatusBadRequest, wire.CodeBadRequest},
		{"CH-52_unreadable_base_is_503", reserve.ErrUnreadable, http.StatusServiceUnavailable, wire.CodeBusy},
		{"CH-52_wrong_token", report.ErrToken, http.StatusUnauthorized, wire.CodeUnauthorized},
		{"CH-52_unreadable_store_is_never_a_number", errors.New("disk I/O error"), http.StatusInternalServerError, wire.CodeInternal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := serve(t, fakeReserver{err: tc.err}).Reserve(ctx, in)
			wantWorkerError(t, err, tc.status, tc.code)
		})
	}
	t.Run("CH-52_without_the_service", func(t *testing.T) {
		_, err := serve(t, nil).Reserve(ctx, in)
		wantWorkerError(t, err, http.StatusInternalServerError, wire.CodeInternal)
	})
}
