package sched

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS SP-41
func TestStartFreshFaults(t *testing.T) {
	parallel(t)
	seed := func(t *testing.T) (*harness, *queryFault, model.Run) {
		h, q := queryFaulted(t, testConfig())
		h.start()
		h.addTask(continuing(0))
		h.until(h.runIn(RunID(goneTask, 1), model.RunWorking))
		return h, q, h.run(RunID(goneTask, 1))
	}
	p := func(h *harness) config.Project { return alphaProject(h.t, h.cfg) }

	t.Run("SP-41_an_unreadable_task_keeps_the_branch", func(t *testing.T) {
		h, q, run := seed(t)
		handled := true
		h.onLoop(func(ctx context.Context) {
			q.set("FROM tasks WHERE id", 0)
			handled = h.s.startFresh(ctx, p(h), run)
			q.set("", 0)
		})
		if got := h.task(goneTask).Branch; handled || got != goneBranch {
			t.Errorf("startFresh = %v with branch %q, want false with %q", handled, got, goneBranch)
		}
	})

	t.Run("SP-41_an_unreadable_run_keeps_the_branch", func(t *testing.T) {
		h, q, run := seed(t)
		handled := true
		h.onLoop(func(ctx context.Context) {
			q.set("FROM runs WHERE id", 0)
			handled = h.s.startFresh(ctx, p(h), run)
			q.set("", 0)
		})
		if got := h.task(goneTask).Branch; handled || got != goneBranch {
			t.Errorf("startFresh = %v with branch %q, want false with %q", handled, got, goneBranch)
		}
	})

	t.Run("SP-41_a_run_that_ended_meanwhile_changes_nothing", func(t *testing.T) {
		h, _, run := seed(t)
		h.sql(`UPDATE runs SET state = 'canceled' WHERE task_id = 'a1'`)
		handled := true
		h.onLoop(func(ctx context.Context) { handled = h.s.startFresh(ctx, p(h), run) })
		if got := h.task(goneTask).Branch; handled || got != goneBranch {
			t.Errorf("startFresh = %v with branch %q, want false with %q", handled, got, goneBranch)
		}
		if slices.ContainsFunc(h.events(goneTask, model.EventRunState), func(d string) bool {
			return strings.HasPrefix(d, goneDetail)
		}) {
			t.Error("the ended run got a missing-branch event, want none")
		}
	})

	t.Run("SP-41_a_failed_release_or_write_keeps_the_branch", func(t *testing.T) {
		for name, trigger := range map[string]string{
			"release": `CREATE TRIGGER broken BEFORE UPDATE OF released_at ON resources BEGIN SELECT RAISE(ABORT, 'broken'); END`,
			"write":   `CREATE TRIGGER broken BEFORE UPDATE OF branch ON tasks BEGIN SELECT RAISE(ABORT, 'broken'); END`,
		} {
			t.Run(name, func(t *testing.T) {
				h, _, run := seed(t)
				h.sql(trigger)
				handled := true
				h.onLoop(func(ctx context.Context) { handled = h.s.startFresh(ctx, p(h), run) })
				if got := h.task(goneTask).Branch; handled || got != goneBranch {
					t.Errorf("startFresh = %v with branch %q, want false with %q", handled, got, goneBranch)
				}
				if got := h.run(run.ID).State; got != model.RunWorking {
					t.Errorf("run = %s, want it untouched", got)
				}
			})
		}
	})
}

// see SCENARIOS SP-41
func TestStartsFresh(t *testing.T) {
	gone := model.Event{Type: model.EventRunState, RunID: "r1", Detail: goneDetail + goneBranch}
	worked := model.Run{ID: "r2", Worker: model.Worker{Pane: "p"}}
	for name, tc := range map[string]struct {
		runs []model.Run
		evs  []model.Event
		want bool
	}{
		"SP-41_the_last_run_missed_the_branch":  {[]model.Run{{ID: "r1"}}, []model.Event{gone}, true},
		"SP-41_a_later_start_failed_too":        {[]model.Run{{ID: "r1"}, {ID: "r2"}}, []model.Event{gone}, true},
		"SP-41_a_worker_started_since":          {[]model.Run{{ID: "r1"}, worked}, []model.Event{gone}, false},
		"SP-41_a_failed_start_of_another_cause": {[]model.Run{{ID: "r1"}}, nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := startsFresh(tc.runs, tc.evs); got != tc.want {
				t.Errorf("startsFresh = %v, want %v", got, tc.want)
			}
		})
	}
}
