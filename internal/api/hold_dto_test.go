package api

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

func TestHoldDTOScope(t *testing.T) {
	t.Run("FX-2_snapshot_holds_show_the_scope_and_the_PR_list", func(t *testing.T) {
		got := holdDTO(model.Hold{ID: "h1", Project: projAlpha, Kind: model.HoldCI, FixTask: "f1",
			Scope: model.HoldScopeBranches, PRs: []int{12, 15}})
		want := wire.Hold{ID: "h1", Project: projAlpha, Kind: "ci", FixTask: "f1", Scope: "branches", PRs: []int{12, 15}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("holdDTO (-want +got):\n%s", diff)
		}
	})
	t.Run("FX-2_a_hold_read_without_a_scope_shows_base", func(t *testing.T) {
		if got := holdDTO(model.Hold{ID: "h1", Kind: model.HoldMerge}).Scope; got != "base" {
			t.Errorf("scope = %q, want base", got)
		}
	})
}
