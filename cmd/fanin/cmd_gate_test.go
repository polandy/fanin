package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

var gateT0 = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

// fixGateClock sets the CLI's gate clock to gateT0 for the test.
func fixGateClock(t *testing.T) {
	t.Helper()
	old := cliGateClock
	cliGateClock = clock.NewManual(gateT0)
	t.Cleanup(func() { cliGateClock = old })
}

// gating is a gating task of alpha in phase since age ago.
func gating(id string, pr int, phase model.GatePhase, word, waitsOn string, age time.Duration) wire.Task {
	return wire.Task{ID: id, Project: projAlpha, State: string(model.TaskGating), PR: pr,
		Gate: &wire.Gate{Phase: string(phase), Word: word, Sentence: word + " sentence.", WaitsOn: waitsOn,
			Since: gateT0.Add(-age), Turn: wire.GateTurn{State: string(model.GateTurnNone)}}}
}

// gateSnapshot is overviewSnapshot with tasks as its task list.
func gateSnapshot(tasks ...wire.Task) wire.Snapshot {
	snap := overviewSnapshot()
	snap.Tasks = tasks
	return snap
}

func serveWhy(t *testing.T, w wire.Why) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/tasks/a1/why" {
			http.NotFound(rw, r)
			return
		}
		if err := json.NewEncoder(rw).Encode(w); err != nil {
			t.Errorf("encode why: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}
