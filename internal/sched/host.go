package sched

import "github.com/polandy/fanin/internal/model"

// gatedHead is the head the task's last gate turn ran on, "" before one.
func (s *Scheduler) gatedHead(id model.TaskID) string { return s.heads.gated[id] }

// setClosing marks the run whose worker close is in flight, or clears the mark.
func (s *Scheduler) setClosing(id model.RunID, on bool) {
	if on {
		s.closing[id] = true
		return
	}
	delete(s.closing, id)
}

// heldMerges is the live map of the merges a hold paused, by task.
func (s *Scheduler) heldMerges() map[model.TaskID]mergeJob { return s.held }
