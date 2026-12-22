package main

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/store"
)

func TestFollowUpIsNeverRefusedIN26(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	cfg := config.Config{
		Forges:      map[string]config.Forge{"gh": {Kind: config.ForgeGitHub}},
		WorkerKinds: map[string]config.WorkerKind{"claude": {}},
		Projects: []config.Project{{Name: "alpha", Forge: "gh", WorkerKind: "claude",
			Intake: config.Intake{MinTextChars: 600, Strict: true}}},
	}
	id, err := followUps{in: intake.New(cfg, st)}.QueueFollowUp(ctx, "alpha", "fix it")
	if err != nil || id == "" {
		t.Errorf("QueueFollowUp = %q, %v; want it queued", id, err)
	}
}
