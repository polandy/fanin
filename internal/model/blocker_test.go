package model_test

import (
	"slices"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS OC-73
func TestBlockingImpactsOC73(t *testing.T) {
	follow := []model.BlockerImpact{model.ImpactWrongBehaviour, model.ImpactDataLoss, model.ImpactSecurity}
	blockOnly := []model.BlockerImpact{model.ImpactWeakenedGuard, model.ImpactUntestedBehaviour, model.ImpactWrongUserDocs}
	if want := slices.Concat(follow, blockOnly); !slices.Equal(model.AllBlockingImpacts, want) {
		t.Fatalf("OC-73: AllBlockingImpacts = %v, want %v", model.AllBlockingImpacts, want)
	}
	for _, i := range follow {
		if !i.Blocks() || !i.Valid() {
			t.Errorf("OC-73: %q: Blocks %v, Valid %v; want it to block and to queue a follow-up", i, i.Blocks(), i.Valid())
		}
	}
	for _, i := range blockOnly {
		if !i.Blocks() || i.Valid() {
			t.Errorf("OC-73: %q: Blocks %v, Valid %v; want it to block and to queue no follow-up", i, i.Blocks(), i.Valid())
		}
	}
	for _, i := range []model.BlockerImpact{"", "nit", "style"} {
		if i.Blocks() {
			t.Errorf("OC-73: %q blocks, want no kind of the blocking rule", i)
		}
	}
}
