package api

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// modelHaiku is the model of the fixture's pick.
const modelHaiku = "haiku"

// titleFirst is the title of the fixture's task t1.
const titleFirst = "first"

// taskTokensFixed is the store with a fixed per-task ledger, as the ledger's USD-eq column would answer it.
type taskTokensFixed struct {
	*store.Store
	tasks []model.TaskTokens
}

func (f taskTokensFixed) TaskTokens(context.Context, int) ([]model.TaskTokens, error) {
	return f.tasks, nil
}

func usdPtr(v float64) *float64 { return &v }

func fixedTasks(t *testing.T, tasks []model.TaskTokens) wire.Snapshot {
	t.Helper()
	e := newEnv(t)
	reg := NewRegistry()
	RegisterBuiltins(reg)
	h, err := New(Config{Source: taskTokensFixed{e.st, tasks}, OwnerToken: ownerToken, Clock: clock.NewManual(t0),
		Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, ownerGet("/api/v1/snapshot"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var snap wire.Snapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return snap
}

func tokenTask(models ...model.TokenTotal) model.TaskTokens {
	return model.TaskTokens{Project: projAlpha, TaskID: "t1", Title: titleFirst, Shape: model.ShapePR, PR: 7,
		ByModel: models, Quality: model.TaskQuality{FirstReview: model.ReviewNotReady, RedCI: 1}}
}

func TestSnapshotTaskTokens(t *testing.T) {
	t.Run("OB-9_per_task_tokens_carry_the_ledgers_usd_eq_and_unpriced_flagged", func(t *testing.T) {
		snap := fixedTasks(t, []model.TaskTokens{tokenTask(
			model.TokenTotal{Model: modelHaiku, USDEq: usdPtr(47.5e-6), TokenCount: model.TokenCount{Input: 10}},
			model.TokenTotal{Model: modelOpus, TokenCount: model.TokenCount{Input: 10}})})
		if len(snap.TaskTokens) != 1 {
			t.Fatalf("task tokens = %+v, want t1 alone", snap.TaskTokens)
		}
		got := snap.TaskTokens[0]
		if got.TaskID != "t1" || got.Title != titleFirst || got.Shape != "pr" || got.USDEq != nil {
			t.Errorf("task = %+v, want t1 with no USD-eq while opus is unpriced", got)
		}
		if diff := cmp.Diff([]string{modelOpus}, got.Unpriced); diff != "" {
			t.Errorf("unpriced (-want +got):\n%s", diff)
		}
		if got.FirstReview != string(model.ReviewNotReady) || got.RedCI != 1 {
			t.Errorf("quality = %q, %d red CI; want not_ready and 1", got.FirstReview, got.RedCI)
		}
		usd := map[string]*float64{}
		for _, m := range got.Models {
			usd[m.Model] = m.USDEq
		}
		if h := usd[modelHaiku]; h == nil || math.Abs(*h-47.5e-6) > 1e-12 {
			t.Errorf("haiku usd = %v, want 47.5e-6", h)
		}
		if o, ok := usd[modelOpus]; !ok || o != nil {
			t.Errorf("opus usd = %v (present %t), want null and present", o, ok)
		}
	})

	t.Run("OB-9_a_fully_priced_task_has_its_usd_sum", func(t *testing.T) {
		snap := fixedTasks(t, []model.TaskTokens{tokenTask(
			model.TokenTotal{Model: modelHaiku, USDEq: usdPtr(47.5e-6)},
			model.TokenTotal{Model: modelOpus, USDEq: usdPtr(44e-6)})})
		got := snap.TaskTokens[0]
		if got.USDEq == nil || math.Abs(*got.USDEq-91.5e-6) > 1e-12 || len(got.Unpriced) != 0 {
			t.Errorf("task = %+v, want usd 91.5e-6 and nothing unpriced", got)
		}
	})
}

// taskTokensFailing is the store with an unreadable per-task ledger.
type taskTokensFailing struct{ *store.Store }

func (taskTokensFailing) TaskTokens(context.Context, int) ([]model.TaskTokens, error) {
	return nil, errStore
}

func TestSnapshotTaskTokensUnreadable(t *testing.T) {
	t.Run("OB-9_an_unreadable_per_task_ledger_fails_the_snapshot", func(t *testing.T) {
		e := newEnv(t)
		reg := NewRegistry()
		RegisterBuiltins(reg)
		h, err := New(Config{Source: taskTokensFailing{e.st}, OwnerToken: ownerToken, Clock: clock.NewManual(t0),
			Registry: reg})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, ownerGet("/api/v1/snapshot"))
		if rec.Code != http.StatusInternalServerError {
			t.Errorf("status = %d, want 500", rec.Code)
		}
	})
}
