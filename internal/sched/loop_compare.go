package sched

import (
	"bytes"
	"slices"

	"github.com/polandy/fanin/internal/store"
)

func sameLoop(a, b store.LoopState) bool {
	return bytes.Equal(a.Gate, b.Gate) && a.Phase == b.Phase && a.ReviewHead == b.ReviewHead && a.Held == b.Held &&
		a.GoStands == b.GoStands && a.Merging == b.Merging && a.ReadyHead == b.ReadyHead && a.GoHead == b.GoHead &&
		a.AskedHead == b.AskedHead && a.GatedHead == b.GatedHead &&
		a.ReviewFailHead == b.ReviewFailHead && a.ReviewFails == b.ReviewFails &&
		slices.EqualFunc(a.Repairs, b.Repairs, store.Repair.Equal)
}

func emptyLoop(l store.LoopState) bool {
	return sameLoop(l, store.LoopState{})
}
