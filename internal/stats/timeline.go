package stats

import (
	"time"

	"github.com/polandy/fanin/internal/model"
)

// timeline follows one task's state and runs through its events (SCENARIOS SF-30 to SF-32): the time in running and
// gating, the waits of gate returns for a slot, the queued time by wait kind and the spans its runs hold a slot.
// Only closed stretches count, so the same events always give the same numbers.
type timeline struct {
	fixLane  bool
	state    model.TaskState
	stateAt  time.Time
	waitAt   time.Time
	kind     string
	kindAt   time.Time
	latest   model.RunID
	runState map[model.RunID]model.RunState
	runClass map[model.RunID]SlotClass
	openRun  model.RunID
	open     *SlotSpan
	spans    map[model.RunID][]SlotSpan
}

func newTimeline(fixLane bool) *timeline {
	return &timeline{fixLane: fixLane, runState: map[model.RunID]model.RunState{},
		runClass: map[model.RunID]SlotClass{}, spans: map[model.RunID][]SlotSpan{}}
}

func seconds(from, to time.Time) int64 {
	if from.IsZero() || !to.After(from) {
		return 0
	}
	return int64(to.Sub(from) / time.Second)
}

// created puts a new task in the queue.
func (tl *timeline) created(time.Time) {}

func (tl *timeline) taskState(*TaskFacts, model.Event) {}

func (tl *timeline) slotWait(*TaskFacts, time.Time) {}

func (tl *timeline) queueWaiting(*TaskFacts, model.Event) {}

func (tl *timeline) runStarted(model.Event) {}

func (tl *timeline) runMoved(*TaskFacts, model.Event) {}

func (tl *timeline) finish([]RunInfo) {}
