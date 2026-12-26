package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// see SCENARIOS AC-38: why answers from the facts of the cached snapshot of the same key; an event builds them again.
func TestAC38WhyUsesTheCachedFacts(t *testing.T) {
	c := newCacheEnv(t)
	gatingWith(t, c.env, projAlpha, "t1", "ready #17: GREEN code fix")
	if got := c.get(t, snapshotPath, ""); got.StatusCode != http.StatusOK {
		t.Fatalf("snapshot = %d: %s", got.StatusCode, got.Body)
	}
	built := c.src.builds.Load()
	cold := c.get(t, whyT1Path, "")
	if cold.StatusCode != http.StatusOK || c.src.builds.Load() != built {
		t.Errorf("why after the snapshot = %d with %d builds, want 200 and still %d", cold.StatusCode, c.src.builds.Load(), built)
	}
	c.tx(t, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: projAlpha, TaskID: "t1"})
		return err
	})
	after := c.get(t, whyT1Path, "")
	if after.StatusCode != http.StatusOK || c.src.builds.Load() != built+1 {
		t.Errorf("why after an event = %d with %d builds, want 200 and %d", after.StatusCode, c.src.builds.Load(), built+1)
	}
	c.get(t, whyT1Path, "")
	if got := c.src.builds.Load(); got != built+2 {
		t.Errorf("builds = %d after a second why, want %d: why stores nothing", got, built+2)
	}
}

const whyT1Path = "/api/v1/tasks/t1/why"

// brokenSource fails the reads named in it.
type brokenSource struct {
	Source
	latestOf                        model.EventType
	lastSeq, openTasks, tokenTotals bool
}

func (b *brokenSource) LatestEventsOf(ctx context.Context, typ model.EventType, ids []model.TaskID) (map[model.TaskID]model.Event, error) {
	if typ == b.latestOf {
		return nil, errStore
	}
	return b.Source.LatestEventsOf(ctx, typ, ids)
}

func (b *brokenSource) LastEventSeq(ctx context.Context) (int64, error) {
	if b.lastSeq {
		return 0, errStore
	}
	return b.Source.LastEventSeq(ctx)
}

func (b *brokenSource) OpenTasks(ctx context.Context) ([]model.Task, error) {
	if b.openTasks {
		return nil, errStore
	}
	return b.Source.OpenTasks(ctx)
}

func (b *brokenSource) TokenTotals(ctx context.Context) ([]model.TokenTotal, error) {
	if b.tokenTotals {
		return nil, errStore
	}
	return b.Source.TokenTotals(ctx)
}

// see SCENARIOS AC-37, AC-38: an event read or a facts read that fails answers 500, never a list or a reason without it.
func TestAC37AC38UnreadableEventFactsFailClosed(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		broken     brokenSource
	}{
		{"list without verdicts", tasksPath, brokenSource{latestOf: model.EventGateVerdict}},
		{"list without triages", tasksPath, brokenSource{latestOf: model.EventTriaged}},
		{"why without the last event", whyT1Path, brokenSource{lastSeq: true}},
		{"why without facts", whyT1Path, brokenSource{openTasks: true}},
		{"why without its gate", whyT1Path, brokenSource{tokenTotals: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := tc.broken
			e := newEnvConfig(t, func(cfg *Config) {
				b.Source = cfg.Source
				cfg.Source = &b
			})
			gatingWith(t, e, projAlpha, "t1", "ready #17: GREEN code fix")
			if got := e.do(t, http.MethodGet, tc.path, ownerToken, nil); got.StatusCode != http.StatusInternalServerError {
				t.Errorf("GET %s = %d %s, want 500", tc.path, got.StatusCode, got.Body)
			}
		})
	}
}
