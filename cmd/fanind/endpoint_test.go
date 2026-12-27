package main

import (
	"errors"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
)

// see SCENARIOS MC-17: the key check comes after the wrapper directory check, so reaching it proves the wiring.
func TestRealWorkersWireTheEndpointWrapper(t *testing.T) {
	dir := t.TempDir()
	rt, _ := realWorkers(config.Config{Store: filepath.Join(dir, "fanin.db")}, clock.NewManual(time.Unix(0, 0)),
		slog.New(slog.DiscardHandler), nil, nil)
	_, err := rt.Start(t.Context(), runtime.RunSpec{Project: "p", Worktree: dir, Agent: "p-1", Prompt: "x", MCPConfig: "m",
		Endpoint: &runtime.Endpoint{BaseURL: "http://127.0.0.1:1", Model: "m", ConfigDir: dir,
			KeyFile: filepath.Join(dir, "absent")}})
	if !errors.Is(err, runtime.ErrEndpointKey) {
		t.Errorf("Start = %v, want ErrEndpointKey", err)
	}
}
