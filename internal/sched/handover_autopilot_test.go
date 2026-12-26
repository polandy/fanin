package sched

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
)

// see SCENARIOS AU-3
func TestAU3UndecidedHandover(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		cause model.StopCause
		want  int
	}{
		{model.StopUndecided, 1},
		{model.StopWorker, 0},
	} {
		t.Run(string(tc.cause), func(t *testing.T) {
			h := autoHarness(t, true)
			h.stuckOn(ownerTask("a1"), model.TaskNeedsOwner, tc.cause, false)
			h.advance(autoGrace)
			h.until(h.runIn(RunID("a1", 2), model.RunWorking))
			got := h.startSpec(AgentName("a1", 2)).Prompt
			if !strings.Contains(got, "Run 1 of this task ended") {
				t.Fatalf("next prompt lacks the handover:\n%s", got)
			}
			if n := strings.Count(got, openUndecided); n != tc.want {
				t.Errorf("undecided note appears %d times, want %d:\n%s", n, tc.want, got)
			}
			// The answer resumed run 1, so the handover of run 2 does not repeat the note.
			var later prompt.Handover
			var err error
			h.onLoop(func(ctx context.Context) { later, err = h.s.handover(ctx, h.run(RunID("a1", 2)), "budget") })
			if err != nil || slices.Contains(later.Open, openUndecided) {
				t.Errorf("handover of run 2 = %q (%v), want no undecided note", later.Open, err)
			}
		})
	}
}
