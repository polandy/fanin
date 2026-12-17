package owner

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// startNow reports whether task id carries the owner's start now.
func (e *env) startNow(t *testing.T, id model.TaskID) bool {
	t.Helper()
	ids, err := e.st.StartNowTasks(context.Background(), proj)
	if err != nil {
		t.Fatal(err)
	}
	return ids[id]
}

// expeditedAttrs returns the attrs of each task_expedited event, oldest first.
func (e *env) expeditedAttrs(t *testing.T) []model.Attrs {
	t.Helper()
	evs, err := e.st.EventsAfter(context.Background(), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var out []model.Attrs
	for _, ev := range evs {
		if ev.Type == model.EventTaskExpedited {
			out = append(out, ev.Attrs)
		}
	}
	return out
}

func TestExpediteStartNow(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-95_start_now_marks_the_task_logs_it_and_counts_an_intervention", func(t *testing.T) {
		e := newEnv(t)
		e.laneTask(t, nextID, laneText, false)
		if _, err := e.svc.ExpediteMatched(ctx, nextID, whyLane, model.ExpediteOpts{Now: true}); err != nil {
			t.Fatal(err)
		}
		if got := e.task(t, nextID); !got.FixLane || !e.startNow(t, nextID) {
			t.Errorf("task = lane %v start now %v, want both", got.FixLane, e.startNow(t, nextID))
		}
		want := []string{model.ExpediteDetail + whyLane + model.ExpediteNowSuffix}
		if d := cmp.Diff(want, e.events(t, model.EventTaskExpedited)); d != "" {
			t.Errorf("task_expedited events (-want +got):\n%s", d)
		}
		if d := cmp.Diff([]model.Attrs{{model.AttrStartNow: model.AttrTrue}}, e.expeditedAttrs(t)); d != "" {
			t.Errorf("task_expedited attrs (-want +got):\n%s", d)
		}
		if got := e.interventions(t); !cmp.Equal(got, []string{model.InterventionTaskExpedite + " " + string(nextID)}) {
			t.Errorf("interventions = %v, want one expedite", got)
		}
	})
	t.Run("OA-95_without_start_now_the_task_waits_in_lane_order", func(t *testing.T) {
		e := newEnv(t)
		e.laneTask(t, nextID, laneText, false)
		if err := e.svc.Expedite(ctx, nextID, whyLane); err != nil {
			t.Fatal(err)
		}
		if e.startNow(t, nextID) {
			t.Error("start now is set, want it only on request")
		}
		if d := cmp.Diff([]model.Attrs{nil}, e.expeditedAttrs(t)); d != "" {
			t.Errorf("task_expedited attrs (-want +got):\n%s", d)
		}
	})
	t.Run("OA-95_a_lane_task_that_waits_takes_start_now_without_a_duplicate_check", func(t *testing.T) {
		e := newEnv(t)
		e.laneTask(t, laneID, laneText, true)
		e.laneTask(t, nextID, laneText, true)
		m, err := e.svc.ExpediteMatched(ctx, nextID, whyLane, model.ExpediteOpts{Now: true})
		if err != nil {
			t.Fatal(err)
		}
		if m.Task != "" {
			t.Errorf("match = %+v, want none for a task already in the lane", m)
		}
		if got := e.task(t, nextID); !e.startNow(t, nextID) || got.DuplicateOf != "" {
			t.Errorf("task = start now %v duplicate of %q, want start now and no duplicate", e.startNow(t, nextID),
				got.DuplicateOf)
		}
	})
	t.Run("OA-95_a_duplicate_match_sets_no_start_now_until_forced", func(t *testing.T) {
		const dupText = "fix pkg/x/x_test.go"
		e := newEnv(t)
		e.laneTask(t, laneID, dupText, true)
		e.laneTask(t, nextID, dupText, false)
		m, err := e.svc.ExpediteMatched(ctx, nextID, whyLane, model.ExpediteOpts{Now: true})
		if err != nil {
			t.Fatal(err)
		}
		if m.Task != laneID || e.startNow(t, nextID) {
			t.Fatalf("match = %+v start now %v, want the match on %s and no start now", m, e.startNow(t, nextID), laneID)
		}
		if _, err := e.svc.ExpediteMatched(ctx, nextID, whyLane, model.ExpediteOpts{Now: true, Force: true}); err != nil {
			t.Fatal(err)
		}
		if !e.startNow(t, nextID) {
			t.Error("forced start now is not set")
		}
	})
	t.Run("OA-95_a_started_task_drops_start_now", func(t *testing.T) {
		e := newEnv(t)
		e.laneTask(t, nextID, laneText, false)
		if _, err := e.svc.ExpediteMatched(ctx, nextID, whyLane, model.ExpediteOpts{Now: true}); err != nil {
			t.Fatal(err)
		}
		e.setState(t, nextID, model.TaskRunning)
		if e.startNow(t, nextID) {
			t.Error("a running task keeps start now, want it cleared once it left queued")
		}
	})
}
