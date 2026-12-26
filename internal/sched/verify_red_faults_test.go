package sched

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS BR-2, WD-8: an unreadable nudge count is an error, before any suspect test is recorded.
func TestBR2UnreadableNudgeCountRecordsNothing(t *testing.T) {
	r, q, run := headFaulted(t)
	var err error
	r.onLoop(func(ctx context.Context) {
		q.set("FROM task_loop WHERE task_id", 0)
		err = r.s.verifyRed(ctx, r.alpha(), r.task(run.TaskID), run, verifyRed("12"))
		q.set("", 0)
	})
	if !errors.Is(err, errStoreFault) {
		t.Fatalf("verifyRed = %v, want the store fault", err)
	}
	if got := r.events("a1", model.EventSuspectTest); len(got) != 0 {
		t.Errorf("suspect_test events = %v, want none", got)
	}
}
