package sched

import (
	"context"
	"fmt"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// livenessQueries is how many queries one liveness read of project alpha runs with n queued tasks.
func livenessQueries(t *testing.T, n int) int64 {
	h := newHarness(t, testConfig())
	h.start()
	for i := range n {
		h.addTask(model.Task{ID: model.TaskID(fmt.Sprintf("q%d", i)), Title: fmt.Sprintf("queued %d", i)})
	}
	h.quiet()
	var got int64
	h.onLoop(func(ctx context.Context) {
		before := h.st.Queries()
		if _, _, err := h.s.livenessInput(ctx, h.alpha()); err != nil {
			t.Errorf("livenessInput = %v, want nil", err)
		}
		got = h.st.Queries() - before
	})
	return got
}

// see SCENARIOS SQ-36
func TestLivenessReadsProjectOnce(t *testing.T) {
	t.Run("SQ-36_a_liveness_read_runs_the_same_queries_whatever_the_task_count", func(t *testing.T) {
		few, many := livenessQueries(t, 2), livenessQueries(t, 12)
		if few != many {
			t.Errorf("queries with 2 queued tasks = %d, with 12 = %d, want the same: read the tasks and runs once, not per task", few, many)
		}
	})
}
