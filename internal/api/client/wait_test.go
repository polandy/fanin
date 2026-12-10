package client_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/safego"
)

// signalClock is a manual clock that reports each armed backoff on armed.
type signalClock struct {
	*clock.Manual
	armed chan time.Duration
}

func (s *signalClock) After(d time.Duration) <-chan time.Time {
	ch := s.Manual.After(d)
	s.armed <- d
	return ch
}

func newSignalClock() *signalClock {
	return &signalClock{Manual: clock.NewManual(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)),
		armed: make(chan time.Duration, 1)}
}

// waitServer answers GET /api/v1/wait with the scripted steps in order and records each query.
type waitServer struct {
	mu      sync.Mutex
	queries []string
	steps   []func(http.ResponseWriter)
}

func (s *waitServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	n := len(s.queries)
	s.queries = append(s.queries, r.URL.RawQuery)
	s.mu.Unlock()
	s.steps[min(n, len(s.steps)-1)](w)
}

func (s *waitServer) recorded() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.queries...)
}

// dropMidWait sends the headers and then drops the connection, as fanind does when it restarts.
func dropMidWait(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	w.(http.Flusher).Flush()
	panic(http.ErrAbortHandler)
}

func answer(ev wire.Event) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) { api.WriteJSON(w, http.StatusOK, ev) }
}

func status(code int) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		api.WriteJSON(w, code, wire.ErrorBody{Error: wire.Error{Code: "unauthorized", Message: "bad token"}})
	}
}

func startWait(t *testing.T, ctx context.Context, srv *httptest.Server, clk clock.Clock) <-chan waitResult {
	t.Helper()
	res := make(chan waitResult, 1)
	c := client.New(srv.URL, token, srv.Client())
	safego.Go(ctx, slog.Default(), func(ctx context.Context) {
		ev, err := c.WaitReconnect(ctx, clk, true, 7)
		res <- waitResult{ev, err}
	})
	return res
}

type waitResult struct {
	ev  wire.Event
	err error
}

func TestWaitReconnect(t *testing.T) {
	const cursor = "after=7&owner=true"
	t.Run("WA-8_a_dropped_connection_reconnects_with_the_same_cursor", func(t *testing.T) {
		want := wire.Event{Seq: 8, Type: "question_asked", Project: projectAlpha, TaskID: "a1"}
		fake := &waitServer{steps: []func(http.ResponseWriter){dropMidWait, answer(want)}}
		srv := httptest.NewServer(fake)
		t.Cleanup(srv.Close)
		clk := newSignalClock()
		res := startWait(t, context.Background(), srv, clk)
		clk.Advance(<-clk.armed)
		got := <-res
		if got.err != nil {
			t.Fatalf("WaitReconnect: %v", got.err)
		}
		if diff := cmp.Diff(want, got.ev); diff != "" {
			t.Errorf("event (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]string{cursor, cursor}, fake.recorded()); diff != "" {
			t.Errorf("requests (-want +got):\n%s", diff)
		}
	})
	t.Run("WA-8_401_fails_at_once", func(t *testing.T) {
		fake := &waitServer{steps: []func(http.ResponseWriter){status(http.StatusUnauthorized)}}
		srv := httptest.NewServer(fake)
		t.Cleanup(srv.Close)
		got := <-startWait(t, context.Background(), srv, newSignalClock())
		var apiErr *client.Error
		if !errors.As(got.err, &apiErr) || apiErr.Status != http.StatusUnauthorized {
			t.Errorf("err = %v, want the 401", got.err)
		}
		if n := len(fake.recorded()); n != 1 {
			t.Errorf("requests = %d, want 1", n)
		}
	})
	t.Run("WA-8_a_cancel_during_the_backoff_returns_the_context_error", func(t *testing.T) {
		fake := &waitServer{steps: []func(http.ResponseWriter){dropMidWait}}
		srv := httptest.NewServer(fake)
		t.Cleanup(srv.Close)
		ctx, cancel := context.WithCancel(context.Background())
		clk := newSignalClock()
		res := startWait(t, ctx, srv, clk)
		<-clk.armed
		cancel()
		if got := <-res; !errors.Is(got.err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", got.err)
		}
		if n := len(fake.recorded()); n != 1 {
			t.Errorf("requests = %d, want 1", n)
		}
	})
}
