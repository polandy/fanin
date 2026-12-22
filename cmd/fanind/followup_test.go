package main

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/storetest"
)

func TestFollowUpIsNeverRefusedIN26(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t, clock.NewManual(t0))
	cfg := config.Config{
		Forges:      map[string]config.Forge{"gh": {Kind: config.ForgeGitHub}},
		WorkerKinds: map[string]config.WorkerKind{"claude": {}},
		Projects: []config.Project{{Name: project, Forge: "gh", WorkerKind: "claude",
			Intake: config.Intake{MinTextChars: 600, Strict: true}}},
	}
	id, err := followUps{in: intake.New(cfg, st)}.QueueFollowUp(ctx, project, "fix it")
	if err != nil || id == "" {
		t.Errorf("QueueFollowUp = %q, %v; want it queued", id, err)
	}
}
