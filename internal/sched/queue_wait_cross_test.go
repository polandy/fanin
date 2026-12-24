package sched

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/archive"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	projQuill  = "quill"
	projFanin  = "fanin"
	projHarbor = "harbor"
)

// crossConfig is the fanin projects quill, fanin and harbor with two slots each.
func crossConfig(t *testing.T) config.Config {
	t.Helper()
	cfg := testConfig()
	base := cfg.Projects[0]
	cfg.Projects = nil
	for _, name := range []string{projQuill, projFanin, projHarbor} {
		p := base
		p.Name, p.Path = name, t.TempDir()
		cfg.Projects = append(cfg.Projects, p)
	}
	return cfg
}

// addWaiting stores a task of project in one write with its waits, past the intake check that refuses them.
func (h *harness) addWaiting(id model.TaskID, project string, state model.TaskState, after, verified []model.TaskID) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		task := ownerTask(id)
		task.Project, task.Shape, task.State = project, model.ShapePR, state
		if err := tx.CreateTask(ctx, task); err != nil {
			return err
		}
		return tx.SetTaskAfterLevels(ctx, id, after, verified)
	})
}

// endHook records a merge of done task id and, unless end is empty, the end of its post-merge hook.
func (h *harness) endHook(id model.TaskID, project string, end model.EventType) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		for _, typ := range []model.EventType{model.EventMerged, end} {
			if typ == "" {
				continue
			}
			if _, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: project, TaskID: id}); err != nil {
				return err
			}
		}
		return nil
	})
}

// waitOf is the published wait of queued task id; ok is false when nothing holds it back.
func (h *harness) waitOf(id model.TaskID) (w model.Waiting, ok bool) {
	h.t.Helper()
	for _, q := range h.s.Queues() {
		for _, e := range q.Entries {
			if e.Task.ID != id {
				continue
			}
			if e.Wait == nil {
				return model.Waiting{}, false
			}
			return *e.Wait, true
		}
	}
	h.t.Fatalf("no queue entry of %s", id)
	return model.Waiting{}, false
}

// wantWait checks the published text and class of queued task id.
func (h *harness) wantWait(id model.TaskID, class model.WaitClass, text string) {
	h.t.Helper()
	if w, ok := h.waitOf(id); !ok || w.Text != text || w.Class != class {
		h.t.Errorf("wait of %s = %+v, %v; want %s %q", id, w, ok, class, text)
	}
}

// startIn starts an owner task of project and waits until its first run works.
func (h *harness) startIn(id model.TaskID, project string) model.Run {
	h.t.Helper()
	h.addWaiting(id, project, model.TaskQueued, nil, nil)
	h.until(h.runIn(RunID(id, 1), model.RunWorking))
	return h.run(RunID(id, 1))
}

// see SCENARIOS XP-14
func TestXP_14_a_queued_task_that_waits_for_an_open_task_of_another_project_is_not_called_canceled(t *testing.T) {
	h := newHarness(t, crossConfig(t))
	h.start()
	h.startIn("f1", projFanin)
	h.addWaiting("q1", projQuill, model.TaskQueued, []model.TaskID{"f1"}, nil)
	h.quiet()
	h.wantWait("q1", model.WaitPlanned, "waits for f1 in fanin: a worker is on it")
	if d := cmp.Diff([]string{string(model.WaitPredecessor)}, h.queueKinds("q1")); d != "" {
		t.Errorf("queue_waiting kinds of q1 (-want +got):\n%s", d)
	}
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, ID: "q-f1", TaskID: "f1",
			Project: projFanin, Question: "which?", Options: []model.Option{{Label: "a"}, {Label: "b"}}})
		return err
	})
	h.quiet()
	h.wantWait("q1", model.WaitStuck, "waits for f1 in fanin: it waits for your answer")
}

// see SCENARIOS XP-14
func TestXP_14_the_facts_of_the_other_project_reach_the_sentence(t *testing.T) {
	const pauseSpan = time.Hour
	pause := func(span time.Duration) func(context.Context, *store.Tx) error {
		return func(ctx context.Context, tx *store.Tx) error {
			var err error
			if span > 0 {
				_, err = tx.RequestPauseFor(ctx, projFanin, span)
			} else {
				_, err = tx.RequestPause(ctx, projFanin)
			}
			return err
		}
	}
	for _, c := range []struct {
		name  string
		setup func(h *harness)
		class model.WaitClass
		text  string
	}{
		{"the_project_is_paused", func(h *harness) {
			h.addWaiting("f1", projFanin, model.TaskQueued, nil, nil)
			h.tx(pause(0))
		}, model.WaitStuck, "waits for f1 in fanin: fanin is paused"},
		{"the_project_is_paused_with_an_end", func(h *harness) {
			h.addWaiting("f1", projFanin, model.TaskQueued, nil, nil)
			h.tx(pause(pauseSpan))
		}, model.WaitPlanned, "waits for f1 in fanin: fanin is paused"},
		{"in_the_backlog", func(h *harness) {
			h.addWaiting("f1", projFanin, model.TaskBacklog, nil, nil)
		}, model.WaitStuck, "waits for f1 in fanin: it is in the backlog"},
		{"it_was_canceled", func(h *harness) {
			h.addWaiting("f1", projFanin, model.TaskCanceled, nil, nil)
		}, model.WaitStuck, "waits for f1 in fanin: it was cancelled"},
		{"waits_inside_its_project", func(h *harness) {
			h.addWaiting("f0", projFanin, model.TaskBacklog, nil, nil)
			h.addWaiting("f1", projFanin, model.TaskQueued, []model.TaskID{"f0"}, nil)
		}, model.WaitPlanned, "waits for f1 in fanin: it waits for f0"},
		{"waits_for_a_third_project_past_a_met_wait", func(h *harness) {
			h.addWaiting("h0", projHarbor, model.TaskDone, nil, nil)
			h.addWaiting("h1", projHarbor, model.TaskBacklog, nil, nil)
			h.addWaiting("f1", projFanin, model.TaskQueued, []model.TaskID{"h0", "h1"}, nil)
		}, model.WaitPlanned, "waits for f1 in fanin: it waits for h1 in harbor"},
		{"gating_with_a_merge_hold", func(h *harness) {
			h.addWaiting("f1", projFanin, model.TaskBacklog, nil, nil)
			h.sql(`UPDATE tasks SET state = 'gating' WHERE id = 'f1'`)
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.SetHold(ctx, model.Hold{Project: projFanin, Kind: model.HoldMerge, Reason: "merges stopped by the test"})
				return err
			})
		}, model.WaitStuck, "waits for f1 in fanin: in checks; merges of fanin are stopped"},
		{"it_was_superseded", func(h *harness) {
			h.addWaiting("f1", projFanin, model.TaskCanceled, nil, nil)
			h.addWaiting("f2", projFanin, model.TaskBacklog, nil, nil)
			h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetTaskSupersededBy(ctx, "f1", "f2") })
		}, model.WaitStuck, "waits for f1 in fanin: it is in the backlog"},
	} {
		t.Run("XP-14_"+c.name, func(t *testing.T) {
			h := newHarness(t, crossConfig(t))
			c.setup(h)
			h.addWaiting("q1", projQuill, model.TaskQueued, []model.TaskID{"f1"}, nil)
			h.start()
			h.quiet()
			h.wantWait("q1", c.class, c.text)
		})
	}
}

// see SCENARIOS XP-15
func TestXP_15_a_wait_on_another_projects_open_task_counts_as_driven(t *testing.T) {
	h := newHarness(t, crossConfig(t))
	h.start()
	h.startIn("f1", projFanin)
	h.addWaiting("q1", projQuill, model.TaskQueued, []model.TaskID{"f1"}, nil)
	idle := h.startIn("h1", projHarbor)
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.SetRunState(ctx, idle.ID, model.RunReported, "")
	})
	h.quiet()
	for range UndrivenPasses {
		h.advance(ReconcileEvery)
	}
	if got := h.events("h1", model.EventUndriven); len(got) != 1 {
		t.Fatalf("undriven events of h1 = %v, want one", got)
	}
	if got := h.events("q1", model.EventUndriven); len(got) != 0 {
		t.Errorf("undriven events of q1 = %v, want none", got)
	}
	h.onLoop(func(ctx context.Context) {
		pr, err := h.s.readProgress(ctx)
		if err != nil {
			t.Error(err)
			return
		}
		i := slices.IndexFunc(pr.tasks, func(task model.Task) bool { return task.ID == "q1" })
		if i < 0 {
			t.Error("q1 is not open")
			return
		}
		if got := driverOf(h.s.driverInputOf(pr.tasks[i], pr, false)); got != model.DriverDependency {
			t.Errorf("driver of q1 = %q, want %q", got, model.DriverDependency)
		}
	})
}

// see SCENARIOS XP-16
func TestXP_16_an_unreadable_task_of_the_other_project_fails_the_pass_and_records_no_wait_reason(t *testing.T) {
	const taskQuery = "FROM tasks WHERE id"
	for _, c := range []struct {
		name  string
		match string
		skip  int
		want  string
	}{
		{"the_task", taskQuery, 0, "read task f1, which q1 waits for"},
		{"its_own_wait", taskQuery, 3, "read the waits of task f1"},
		{"the_project_of_its_own_wait", taskQuery, 4, "read the waits of task f1"},
		{"the_pauses", "FROM project_pauses", 0, "read the pauses"},
		{"the_holds", "FROM holds", 0, "read the merge holds of fanin"},
		{"the_hooks", "FROM events", 0, "hook outcomes"},
	} {
		t.Run("XP-16_"+c.name, func(t *testing.T) {
			h, q := queryFaulted(t, crossConfig(t))
			h.start()
			h.addWaiting("h1", projHarbor, model.TaskBacklog, nil, nil)
			h.addWaiting("f1", projFanin, model.TaskQueued, []model.TaskID{"h1"}, nil)
			h.addWaiting("f2", projFanin, model.TaskBacklog, nil, nil)
			h.sql(`UPDATE tasks SET state = 'gating' WHERE id = 'f2'`)
			h.addWaiting("f3", projFanin, model.TaskDone, nil, nil)
			var err error
			h.onLoop(func(ctx context.Context) {
				p, _ := h.s.project(projQuill)
				q1 := ownerTask("q1")
				q1.Project, q1.State = projQuill, model.TaskQueued
				q1.After, q1.AfterVerified = []model.TaskID{"f1", "f2", "f3"}, []model.TaskID{"f3"}
				in := model.LivenessInput{Tasks: []model.Task{q1}}
				q.set(c.match, c.skip)
				err = h.s.recordQueueWaits(ctx, p, in, model.Liveness{})
				q.set("", 0)
			})
			if !errors.Is(err, errStoreFault) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("recordQueueWaits = %v, want the store fault with %q", err, c.want)
			}
			kinds, err := h.st.QueueWaits(t.Context(), projQuill)
			if err != nil || len(kinds) != 0 {
				t.Errorf("stored wait kinds = %v, %v; want none", kinds, err)
			}
		})
	}
}

// see SCENARIOS SP-31, SF-31
func TestSP_31_unreadable_slots_fail_the_wait_pass_and_record_no_wait_reason(t *testing.T) {
	h, q := queryFaulted(t, crossConfig(t))
	h.start()
	q1 := ownerTask("q1")
	q1.Project, q1.State = projQuill, model.TaskQueued
	in := model.LivenessInput{Tasks: []model.Task{q1}}
	// failedOn counts a store write first, so the pass reads the slots again instead of keeping the last ones.
	err := h.failedOn(q, "SELECT r.slot, r.state, t.state FROM runs", 0, func(ctx context.Context) error {
		p, _ := h.s.project(projQuill)
		return h.s.recordQueueWaits(ctx, p, in, model.Liveness{})
	})
	if want := "read the slots of the ended tasks of " + projQuill; !errors.Is(err, errStoreFault) || !strings.Contains(err.Error(), want) {
		t.Fatalf("recordQueueWaits = %v, want the store fault with %q", err, want)
	}
	kinds, err := h.st.QueueWaits(t.Context(), projQuill)
	if err != nil || len(kinds) != 0 {
		t.Errorf("stored wait kinds = %v, %v; want none", kinds, err)
	}
}

// see SCENARIOS XP-17
func TestXP_17_a_passed_verified_wait_is_no_reason_a_failed_one_is_stuck(t *testing.T) {
	for _, c := range []struct {
		name    string
		project string
		text    string
	}{
		{"same_project", projQuill, "waits for d1, which is merged, but its post-merge hook failed, so it is not verified"},
		{"other_project", projFanin, "waits for d1 in fanin: merged, but its check after the merge failed"},
	} {
		t.Run("XP-17_"+c.name, func(t *testing.T) {
			h := newHarness(t, crossConfig(t))
			h.addWaiting("d1", c.project, model.TaskDone, nil, nil)
			h.addWaiting("d2", c.project, model.TaskDone, nil, nil)
			h.endHook("d1", c.project, model.EventHookFailed)
			h.endHook("d2", c.project, model.EventHookFinished)
			h.addWaiting("h1", projHarbor, model.TaskBacklog, nil, nil)
			h.addWaiting("q1", projQuill, model.TaskQueued, []model.TaskID{"d1"}, []model.TaskID{"d1"})
			h.addWaiting("q2", projQuill, model.TaskQueued, []model.TaskID{"d2", "h1"}, []model.TaskID{"d2"})
			h.start()
			h.quiet()
			h.wantWait("q1", model.WaitStuck, c.text)
			h.wantWait("q2", model.WaitStuck, "waits for h1 in harbor: it is in the backlog")
		})
	}
}

// see SCENARIOS XP-18
func TestXP_18_a_done_task_of_another_project_under_a_plain_wait_is_no_reason(t *testing.T) {
	h := newHarness(t, crossConfig(t))
	h.addWaiting("f1", projFanin, model.TaskDone, nil, nil)
	h.addWaiting("h1", projHarbor, model.TaskBacklog, nil, nil)
	h.addWaiting("q1", projQuill, model.TaskQueued, []model.TaskID{"f1", "h1"}, nil)
	h.addWaiting("q2", projQuill, model.TaskQueued, []model.TaskID{"f1"}, nil)
	h.start()
	h.until(h.runIn(RunID("q2", 1), model.RunWorking))
	h.quiet()
	h.wantWait("q1", model.WaitStuck, "waits for h1 in harbor: it is in the backlog")
	if got := h.queueKinds("q2"); len(got) != 0 {
		t.Errorf("queue_waiting kinds of q2 = %v, want none", got)
	}
}

// see SCENARIOS XP-18
func TestXP_18_an_archived_done_task_of_the_same_project_is_no_reason(t *testing.T) {
	h := newHarness(t, crossConfig(t))
	h.addWaiting("q0", projQuill, model.TaskQueued, nil, nil)
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		for _, st := range []model.TaskState{model.TaskRunning, model.TaskGating, model.TaskDone} {
			if err := tx.SetTaskState(ctx, "q0", st, ""); err != nil {
				return err
			}
		}
		return nil
	})
	if _, err := h.st.UpdateStats(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, err := h.st.ArchiveTasks(t.Context(), store.ArchiveBatch{Before: h.clk.Now().Add(time.Second),
		Limit: store.ArchiveBatchTasks, Files: archive.Dir{Path: archive.DirOf(h.path)}})
	if err != nil || got.Tasks != 1 || h.live("q0") {
		t.Fatalf("ArchiveTasks = %+v, %v; want q0 archived", got, err)
	}
	h.addWaiting("h1", projHarbor, model.TaskBacklog, nil, nil)
	h.addWaiting("q1", projQuill, model.TaskQueued, []model.TaskID{"q0", "h1"}, nil)
	h.start()
	h.quiet()
	h.wantWait("q1", model.WaitStuck, "waits for h1 in harbor: it is in the backlog")
}

// see SCENARIOS SF-31
func TestSF_31_unreadable_slots_fail_the_pass_and_record_no_wait_reason(t *testing.T) {
	h, q := queryFaulted(t, crossConfig(t))
	h.start()
	p, _ := h.s.project(projQuill)
	q1 := ownerTask("q1")
	q1.Project, q1.State = projQuill, model.TaskQueued
	in := model.LivenessInput{Tasks: []model.Task{q1}}
	err := h.failedOn(q, "FROM runs r JOIN tasks t", 0, func(ctx context.Context) error {
		return h.s.recordQueueWaits(ctx, p, in, model.Liveness{})
	})
	if !errors.Is(err, errStoreFault) || !strings.Contains(err.Error(), "read the live slots of the ended tasks") {
		t.Fatalf("recordQueueWaits = %v, want the store fault of the slot read", err)
	}
	kinds, err := h.st.QueueWaits(t.Context(), projQuill)
	if err != nil || len(kinds) != 0 {
		t.Errorf("stored wait kinds = %v, %v; want none", kinds, err)
	}
}
