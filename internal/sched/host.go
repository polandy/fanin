package sched

import (
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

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

// busyTurns is the live map of each task's worker turn.
func (s *Scheduler) busyTurns() map[model.TaskID]turnState { return s.busy }

// gatedText is the fingerprint of the PR text the last gate step of task id read (SCENARIOS GH-111).
func (s *Scheduler) gatedText(id model.TaskID) string { return s.heads.text[id] }

// descReviews is the live map of each task's seen description fingerprint (SCENARIOS OC-30).
func (s *Scheduler) descReviews() map[model.TaskID]string { return s.descReview }

// drainHeldWaits is the live map of the gate returns a drain holds back (SCENARIOS RP-42).
func (s *Scheduler) drainHeldWaits() map[model.TaskID]*slotWait { return s.drainHeld }

// gateStates is the live map of each gating task's gate episode.
func (s *Scheduler) gateStates() map[model.TaskID]gate.State { return s.gates }

// hygieneOutages is the live map of the forge outages each task's PR hygiene met (SCENARIOS PH-14).
func (s *Scheduler) hygieneOutages() map[model.TaskID]netOutage { return s.hygieneDown }

// slotWaiting is the live map of the gate returns waiting for a slot (SCENARIOS CH-10).
func (s *Scheduler) slotWaiting() map[model.TaskID]*slotWait { return s.slotWaits }

// stuckReading is the live map of the tasks whose stuck-gate read runs (SCENARIOS MG-16).
func (s *Scheduler) stuckReading() map[model.TaskID]bool { return s.stuckReads }

// watchOf is the watch of a run, nil when the loop does not watch it.
func (s *Scheduler) watchOf(id model.RunID) *watch { return s.watched[id] }

// projectList is the projects the scheduler drives.
func (s *Scheduler) projectList() []config.Project { return s.projects }

// paused says a consumed pause holds the project until it is resumed.
func (s *Scheduler) paused(project string) bool { return s.stopped[project] }

// isPicking says the task's picker or planner runs.
func (s *Scheduler) isPicking(id model.TaskID) bool {
	_, ok := s.picking[id]
	return ok
}

// watchedRuns is the live map of the runs the loop watches.
func (s *Scheduler) watchedRuns() map[model.RunID]*watch { return s.watched }

// catchingUpOn says the task's branch is being caught up with the base before its review (SCENARIOS OC-21), or its go
// is being settled off the loop (SCENARIOS MG-43).
func (s *Scheduler) catchingUpOn(id model.TaskID) bool { return s.catchingUp[id] || s.asides[id] != 0 }

// cursorOf is the project's last applied store event (SCENARIOS FP-10).
func (s *Scheduler) cursorOf(project string) int64 { return s.cursors[project] }

// eventCursor is the lowest of the project cursors (SCENARIOS FP-10).
func (s *Scheduler) eventCursor() int64 { return s.cursor }

// savedLoops is the live map of each task's loop state as last written to the store (SCENARIOS SP-18).
func (s *Scheduler) savedLoops() map[model.TaskID]store.LoopState { return s.saved }

// retryPending is the live map of the backoff sequence each pending retry waits out (SCENARIOS MG-22).
func (s *Scheduler) retryPending() map[retryKey]uint64 { return s.retries.pending }

// stoppedProjects is the live map of the projects a consumed pause holds until they are resumed.
func (s *Scheduler) stoppedProjects() map[string]bool { return s.stopped }

// dropFallback forgets the quota fallback candidate planned for the task (SCENARIOS QD-6).
func (s *Scheduler) dropFallback(id model.TaskID) { delete(s.quota.plan.fallback, id) }
