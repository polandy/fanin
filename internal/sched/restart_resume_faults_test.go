package sched

import (
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS BR-7
func TestBR7RestartResumeFaults(t *testing.T) {
	t.Run("BR-7_an_unreadable_event_log_is_an_error_not_a_resume", func(t *testing.T) {
		r := newLearnRig(t, nil)
		r.failQuery("FROM events e WHERE e.task_id = ?", 1)
		resumed, err := r.s.restartResume(t.Context(), learnProject(), model.Task{ID: "t1"}, model.Run{}, model.Result{})
		if resumed || !errors.Is(err, errStoreFault) {
			t.Errorf("restartResume = %v, %v; want false and the store fault", resumed, err)
		}
	})
}
