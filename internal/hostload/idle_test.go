package hostload

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

var idleT0 = time.Unix(1_800_000_000, 0)

// The root tasks of the waits in the idle tests.
const (
	rootT1 = "t-1"
	rootB  = "b-1"
)

func waitingOn(kind model.WaitKind, root model.TaskID) *model.Waiting {
	return &model.Waiting{Kind: kind, Root: root}
}

func idleTask(id string, project string, queuedMin int, w *model.Waiting) IdleTask {
	return IdleTask{ID: model.TaskID(id), Project: project, Queued: idleT0.Add(time.Duration(queuedMin) * time.Minute), Wait: w}
}

// see SCENARIOS LD-22: a host with free places and waiting work is idle with the key of its first task's wait.
func TestLD22IdleNamesTheKey(t *testing.T) {
	root := waitingOn(model.WaitPredecessor, "a-1")
	h := IdleHost{MaxWorkers: 4, Slots: 1, Open: true, Projects: [][]IdleTask{{
		idleTask("a-2", "a", 0, root), idleTask("a-3", "a", 1, root), idleTask("a-4", "a", 2, nil)}}}
	c, ok := Idle(h)
	if !ok {
		t.Fatal("Idle = false, want true")
	}
	want := IdleCause{Free: 3, Waiting: 3, Key: IdleKey{Kind: model.WaitPredecessor, Root: "a-1"}, Behind: 2,
		First: h.Projects[0][0]}
	if d := cmp.Diff(want, c); d != "" {
		t.Errorf("cause (-want +got):\n%s", d)
	}
}

// see SCENARIOS LD-23: the key with more waiting tasks wins across projects; a tie goes to the longer wait, then the
// lower task ID.
func TestLD23TheBiggestCauseWins(t *testing.T) {
	paused := &model.Waiting{Kind: model.WaitProjectPaused, Short: "project paused"}
	pr := waitingOn(model.WaitActivePR, rootB)
	cases := []struct {
		name     string
		projects [][]IdleTask
		want     IdleKey
		behind   int
	}{
		{"more tasks", [][]IdleTask{
			{idleTask("a-1", "a", 0, paused)},
			{idleTask("b-2", "b", 5, pr), idleTask("b-3", "b", 6, pr)},
		}, IdleKey{Kind: model.WaitActivePR, Root: rootB}, 2},
		{"tie goes to the longer wait", [][]IdleTask{
			{idleTask("a-1", "a", 3, paused)},
			{idleTask("b-2", "b", 1, pr)},
		}, IdleKey{Kind: model.WaitActivePR, Root: rootB}, 1},
		{"tie on the wait goes to the task id", [][]IdleTask{
			{idleTask("b-2", "b", 1, pr)},
			{idleTask("a-1", "a", 1, paused)},
		}, IdleKey{Kind: model.WaitProjectPaused}, 1},
		{"a later task's key is no candidate", [][]IdleTask{
			{idleTask("a-1", "a", 0, paused), idleTask("a-2", "a", 0, nil), idleTask("a-3", "a", 0, nil)},
			{},
		}, IdleKey{Kind: model.WaitProjectPaused}, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := Idle(IdleHost{MaxWorkers: 2, Open: true, Projects: c.projects})
			if !ok || got.Key != c.want || got.Behind != c.behind {
				t.Errorf("Idle = %+v, %v; want key %+v behind %d", got, ok, c.want, c.behind)
			}
		})
	}
}

// see SCENARIOS LD-24: a closed host, one at max_workers and one without waiting work are not idle.
func TestLD24NoFreePlacesNoIdle(t *testing.T) {
	work := [][]IdleTask{{idleTask("a-1", "a", 0, nil)}}
	cases := []struct {
		name string
		h    IdleHost
		free int
	}{
		{"closed", IdleHost{MaxWorkers: 4, Open: false, Projects: work}, 0},
		{"at max_workers", IdleHost{MaxWorkers: 2, Slots: 2, Open: true, Projects: work}, 0},
		{"over max_workers", IdleHost{MaxWorkers: 2, Slots: 3, Open: true, Projects: work}, 0},
		{"no work", IdleHost{MaxWorkers: 2, Open: true, Projects: [][]IdleTask{{}}}, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := Idle(c.h)
			if ok || got.Free != c.free {
				t.Errorf("Idle = %+v, %v; want not idle with %d free", got, ok, c.free)
			}
		})
	}
}

// see SCENARIOS LD-28: a task without a wait has the kind ready.
func TestLD28NoWaitIsReady(t *testing.T) {
	c, ok := Idle(IdleHost{MaxWorkers: 1, Open: true, Projects: [][]IdleTask{{idleTask("a-1", "a", 0, nil)}}})
	if !ok || c.Key != (IdleKey{Kind: model.WaitReady}) || c.Wait().Kind != model.WaitReady {
		t.Errorf("Idle = %+v, %v; want the kind ready", c, ok)
	}
}
