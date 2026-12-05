package sched

import (
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/pick"
)

// TestPickedModelResumed covers SCENARIOS PK-5 and MC-5: the model the picker named is stored on the task, and a
// handover run that has no pick of its own starts on it.
func TestPickedModelResumed(t *testing.T) {
	h, _ := factsHarness(t)
	h.pk.res = pick.Result{Task: flakyTask, Model: modelHaiku}
	h.start()
	h.addTask(model.Task{ID: "a1", Title: titleLoop, PR: 7})
	h.until(h.runIn(RunID("a1", 1), model.RunWorking))
	handoverTriggers[0].spend(h, h.run(RunID("a1", 1)))
	h.until(h.runIn(RunID("a1", 2), model.RunWorking))
	starts := h.rt.starts()
	if len(starts) != 2 || starts[0].Model != modelHaiku || starts[1].Model != modelHaiku {
		t.Errorf("run models = %+v, want the picked %s on both runs", starts, modelHaiku)
	}
}
