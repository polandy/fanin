package client_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
)

const (
	token        = "owner-secret"
	projectAlpha = "alpha"
)

func start(t *testing.T) (*store.Store, *httptest.Server) {
	t.Helper()
	clk := clock.NewManual(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC))
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "fanin.db"), clk)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	reg := api.NewRegistry()
	api.RegisterBuiltins(reg)
	reg.Add(api.Route{Pattern: "POST /api/v1/test/echo", Handler: func(*api.Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			api.WriteJSON(w, http.StatusOK, map[string]string{"ok": "yes"})
		})
	}})
	h, err := api.New(api.Config{Source: st, OwnerToken: token, Clock: clk, Registry: reg})
	if err != nil {
		t.Fatalf("api.New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return st, srv
}

func TestClientHealthAndSnapshot(t *testing.T) {
	st, srv := start(t)
	ctx := context.Background()
	err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: "t1", Project: projectAlpha, Title: "first", Shape: model.ShapePR})
	})
	if err != nil {
		t.Fatalf("Transition: %v", err)
	}
	c := client.New(srv.URL, token, srv.Client())
	h, err := c.Health(ctx)
	if err != nil || h.Status != wire.StatusOK {
		t.Fatalf("Health = %+v, %v; want ok", h, err)
	}
	snap, err := c.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(snap.Tasks) != 1 || snap.Tasks[0].ID != "t1" {
		t.Errorf("Snapshot tasks = %+v, want t1", snap.Tasks)
	}
}

func TestClientPostSendsTheToken(t *testing.T) {
	_, srv := start(t)
	var out map[string]string
	if err := client.New(srv.URL, token, srv.Client()).Post(context.Background(), "/api/v1/test/echo", nil, &out); err != nil {
		t.Fatalf("Post with the token: %v", err)
	}
	err := client.New(srv.URL, "wrong", srv.Client()).Post(context.Background(), "/api/v1/test/echo", nil, &out)
	var apiErr *client.Error
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusUnauthorized || apiErr.Code != wire.CodeUnauthorized {
		t.Errorf("Post with a wrong token = %v, want *client.Error 401 %s", err, wire.CodeUnauthorized)
	}
}

func TestClientEventsStreamsStoreWrites(t *testing.T) {
	st, srv := start(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan wire.Event)
	ready := make(chan struct{})
	errc := make(chan error, 1)
	c := client.New(srv.URL, token, srv.Client())
	safego.Go(ctx, slog.Default(), func(ctx context.Context) {
		errc <- c.Events(ctx, 0, func() { close(ready) }, func(ev wire.Event) error {
			got <- ev
			return nil
		})
	})
	<-ready
	err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: "t1", Project: projectAlpha, Title: "first", Shape: model.ShapePR})
	})
	if err != nil {
		t.Fatalf("Transition: %v", err)
	}
	if ev := <-got; ev.TaskID != "t1" || ev.Type != string(model.EventTaskCreated) {
		t.Errorf("event = %+v, want t1 task_created", ev)
	}
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Errorf("Events after cancel = %v, want context.Canceled", err)
	}
}

// UI-R09: a replay longer than a page continues at the page event's cursor; the caller sees every event once.
func TestUIR09ClientEventsFollowsThePages(t *testing.T) {
	st, srv := start(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	const total = wire.EventPageSize + 5
	err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		for i := range total {
			id := model.TaskID("t" + strconv.Itoa(i))
			if err := tx.CreateTask(ctx, model.Task{ID: id, Project: projectAlpha, Title: "x", Shape: model.ShapePR}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Transition: %v", err)
	}
	var seqs []int64
	stop := errors.New("stop")
	err = client.New(srv.URL, token, srv.Client()).Events(ctx, 0, nil, func(ev wire.Event) error {
		seqs = append(seqs, ev.Seq)
		if len(seqs) == total {
			return stop
		}
		return nil
	})
	if !errors.Is(err, stop) || len(seqs) != total {
		t.Fatalf("Events = %v after %d events, want all %d across the page", err, len(seqs), total)
	}
	for i := 1; i < len(seqs); i++ {
		if seqs[i] != seqs[i-1]+1 {
			t.Fatalf("seq %d follows %d; the page boundary lost or repeated an event", seqs[i], seqs[i-1])
		}
	}
}

// see SCENARIOS AC-19: the client skips a heartbeat event, whether or not its empty data line carries a space, and goes on.
func TestAC19ClientSkipsHeartbeats(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: " + wire.HeartbeatType + "\ndata:\n\nevent: " + wire.HeartbeatType + "\ndata: \n\n" +
			"id: 7\nevent: task_created\ndata: {\"seq\":7,\"type\":\"task_created\",\"task_id\":\"t1\"}\n\n"))
	}))
	t.Cleanup(srv.Close)
	stop := errors.New("stop")
	var got []wire.Event
	err := client.New(srv.URL, token, srv.Client()).Events(context.Background(), 0, nil, func(ev wire.Event) error {
		got = append(got, ev)
		return stop
	})
	if !errors.Is(err, stop) || len(got) != 1 || got[0].Seq != 7 {
		t.Errorf("Events = %v with %+v, want only the task_created event", err, got)
	}
}

// see SCENARIOS UT-6
func TestUT6RequestGoAndCancelKeepOriginAPI(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		got = append(got, string(b))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"id":"cf-1","action":"go","task":"a1"}`))
	}))
	t.Cleanup(srv.Close)
	c := client.New(srv.URL, token, nil)
	if _, err := c.RequestGo(context.Background(), "a1"); err != nil {
		t.Fatalf("RequestGo: %v", err)
	}
	if _, err := c.RequestCancel(context.Background(), "a1", "a2", "why", true); err != nil {
		t.Fatalf("RequestCancel: %v", err)
	}
	want := []string{`{"origin":"api"}`, `{"reason":"why","replacement":"a2","cascade":true,"origin":"api"}`}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("bodies (-want +got):\n%s", d)
	}
}
