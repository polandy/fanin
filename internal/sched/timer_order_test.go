package sched

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/store"
)

// see SCENARIOS RP-10
func TestInFiringOrder(t *testing.T) {
	later := epoch.Add(time.Minute)
	timers := []store.Timer{
		{ID: "a", TaskID: "t2", Kind: TimerStall, DueAt: epoch, CreatedAt: epoch},
		{ID: "b", TaskID: "t1", Kind: TimerStall, DueAt: later, CreatedAt: epoch},
		{ID: "c", TaskID: "t1", Kind: TimerStall, DueAt: epoch, CreatedAt: epoch},
		{ID: "d", TaskID: "t1", Kind: TimerTimeout, DueAt: epoch, CreatedAt: epoch},
		{ID: "e", TaskID: "t3", Kind: TimerStall, DueAt: epoch, CreatedAt: epoch.Add(-time.Second)},
	}
	var got []string
	for _, tm := range inFiringOrder(timers) {
		got = append(got, tm.ID)
	}
	if d := cmp.Diff([]string{"e", "c", "d", "a", "b"}, got); d != "" {
		t.Errorf("RP-10 timers due together fire by arming time, project, task and kind (-want +got):\n%s", d)
	}
}
