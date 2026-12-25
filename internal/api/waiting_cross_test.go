package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/store"
)

const (
	crossQuill  = "quill"
	crossFanin  = "fanin"
	crossHarbor = "harbor"
	baseBranch  = "main"
	missingTask = "gone"
)

// crossTask stores a task of project in state with its waits, past the intake check that refuses them.
func crossTask(ctx context.Context, tx *store.Tx, id model.TaskID, project string, state model.TaskState,
	after ...model.TaskID) error {
	path := map[model.TaskState][]model.TaskState{
		model.TaskRunning:    {model.TaskRunning},
		model.TaskGating:     {model.TaskRunning, model.TaskGating},
		model.TaskPostMerge:  {model.TaskRunning, model.TaskGating, model.TaskPostMerge},
		model.TaskNeedsOwner: {model.TaskRunning, model.TaskNeedsOwner},
		model.TaskPaused:     {model.TaskRunning, model.TaskPaused},
		model.TaskFailed:     {model.TaskRunning, model.TaskFailed},
	}
	task := model.Task{ID: id, Project: project, Title: string(id), Prompt: "p", Shape: model.ShapePR,
		OwnerTask: true, State: state}
	if path[state] != nil {
		task.State = ""
	}
	if err := tx.CreateTask(ctx, task); err != nil {
		return err
	}
	for _, next := range path[state] {
		if err := tx.SetTaskState(ctx, id, next, ""); err != nil {
			return err
		}
	}
	if len(after) == 0 {
		return nil
	}
	return tx.SetTaskAfterLevels(ctx, id, after, nil)
}

// The collaborators the scheduler needs to start; quill has nothing to start, so none is asked and a call panics.
type (
	idleRuntime struct{ runtime.WorkerRuntime }
	idlePicker  struct{}
)

func (idlePicker) Pick(context.Context, pick.Request) (pick.Result, error) {
	return pick.Result{}, errors.New("nothing is ready to pick")
}

// schedulerWaits runs one scheduler pass for quill over the store of e and returns the waits it publishes.
func schedulerWaits(t *testing.T, e *env) map[model.TaskID]model.Waiting {
	t.Helper()
	cfg := config.Config{Forges: map[string]config.Forge{"gh": {Kind: config.ForgeGitHub}},
		WorkerKinds: map[string]config.WorkerKind{kindClaude: {Runtime: config.RuntimeHerdr}}}
	// Only quill is scheduled, so the tasks of the other projects stay as the case stored them.
	for name, loop := range map[string]string{crossQuill: config.LoopFanin, crossFanin: config.LoopBash,
		crossHarbor: config.LoopBash} {
		cfg.Projects = append(cfg.Projects, config.Project{Name: name, Path: t.TempDir(), Host: config.HostLocal,
			Forge: "gh", Base: baseBranch, WorkerKind: kindClaude, MaxParallel: 1, MaxActivePRs: 1, Loop: loop})
	}
	// The loop calls Waiting after its step: cancelling there ends the run after exactly one pass.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s, err := sched.New(sched.Deps{Config: cfg, Store: e.st, Runtime: idleRuntime{}, Picker: idlePicker{},
		Files: sched.Files{Dir: t.TempDir()}, Clock: e.clk, Waiting: cancel})
	if err != nil {
		t.Fatalf("sched.New: %v", err)
	}
	if err := s.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("Run: %v", err)
	}
	out := map[model.TaskID]model.Waiting{}
	for _, q := range s.Queues() {
		for _, entry := range q.Entries {
			if entry.Wait != nil {
				out[entry.Task.ID] = *entry.Wait
			}
		}
	}
	return out
}

func crossEnv(t *testing.T, set ...func(*Config)) *env {
	t.Helper()
	return newEnvConfig(t, func(c *Config) {
		c.ProjectInfo = func(string) (wire.ProjectInfo, error) { return wire.ProjectInfo{MaxParallel: 1}, nil }
		for _, f := range set {
			f(c)
		}
	})
}

// see SCENARIOS XP-19
func TestXP_19_the_api_sentence_equals_the_schedulers_for_each_state_of_the_other_projects_task(t *testing.T) {
	create := func(state model.TaskState, after ...model.TaskID) func(context.Context, *store.Tx) error {
		return func(ctx context.Context, tx *store.Tx) error {
			return crossTask(ctx, tx, "f1", crossFanin, state, after...)
		}
	}
	steps := func(fns ...func(context.Context, *store.Tx) error) func(context.Context, *store.Tx) error {
		return func(ctx context.Context, tx *store.Tx) error {
			for _, fn := range fns {
				if err := fn(ctx, tx); err != nil {
					return err
				}
			}
			return nil
		}
	}
	task := func(id model.TaskID, project string, state model.TaskState,
		after ...model.TaskID) func(context.Context, *store.Tx) error {
		return func(ctx context.Context, tx *store.Tx) error {
			return crossTask(ctx, tx, id, project, state, after...)
		}
	}
	pause := func(span time.Duration) func(context.Context, *store.Tx) error {
		return func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.RequestPause(ctx, crossFanin)
			if span > 0 {
				_, err = tx.RequestPauseFor(ctx, crossFanin, span)
			}
			return err
		}
	}
	hold := func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.SetHold(ctx, model.Hold{Project: crossFanin, Kind: model.HoldMerge, Reason: "stopped by the test"})
		return err
	}
	ask := func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AskQuestion(ctx, model.OwnerQuestion{Cause: model.StopOther, ID: "q-f1", TaskID: "f1",
			Project: crossFanin, Question: "which?", Options: []model.Option{{Label: "a"}, {Label: "b"}}})
		return err
	}
	supersede := func(ctx context.Context, tx *store.Tx) error { return tx.SetTaskSupersededBy(ctx, "f1", "f2") }
	const in = "waits for f1 in fanin: "

	for _, c := range []struct {
		name     string
		setup    func(context.Context, *store.Tx) error
		verified bool
		hook     model.EventType
		text     string
	}{
		{name: "has_a_worker", setup: create(model.TaskRunning), text: in + "a worker is on it"},
		{name: "in_checks", setup: create(model.TaskGating), text: in + "in checks"},
		{name: "gating_with_merges_stopped", setup: steps(create(model.TaskGating), hold),
			text: in + "in checks; merges of fanin are stopped"},
		{name: "merging", setup: create(model.TaskPostMerge), text: in + "it is merging"},
		{name: "needs_the_owner", setup: create(model.TaskNeedsOwner), text: in + "it waits for your answer"},
		{name: "asks", setup: steps(create(model.TaskRunning), ask), text: in + "it waits for your answer"},
		{name: "is_paused", setup: create(model.TaskPaused), text: in + "it is paused"},
		{name: "has_failed", setup: create(model.TaskFailed), text: in + "it failed"},
		{name: "cancelled", setup: create(model.TaskCanceled), text: in + "it was cancelled"},
		{name: "in_the_backlog", setup: create(model.TaskBacklog), text: in + "it is in the backlog"},
		{name: "in_the_queue", setup: create(model.TaskQueued), text: in + "in the queue"},
		{name: "project_paused", setup: steps(create(model.TaskQueued), pause(0)), text: in + "fanin is paused"},
		{name: "project_paused_with_an_end", setup: steps(create(model.TaskQueued), pause(time.Hour)),
			text: in + "fanin is paused"},
		{name: "waits_inside_its_project", setup: steps(task("f0", crossFanin, model.TaskBacklog),
			create(model.TaskQueued, "f0")), text: in + "it waits for f0"},
		{name: "waits_for_a_third_project_past_a_met_wait", setup: steps(task("h0", crossHarbor, model.TaskDone),
			task("h1", crossHarbor, model.TaskBacklog), create(model.TaskQueued, "h0", "h1")),
			text: in + "it waits for h1 in harbor"},
		{name: "waits_in_a_circle", setup: create(model.TaskQueued, "q1"),
			text: "waits in a circle: q1 -> f1 -> q1; remove one of these waits"},
		{name: "superseded", setup: steps(create(model.TaskCanceled), task("f2", crossFanin, model.TaskBacklog), supersede),
			text: in + "it is in the backlog"},
		{name: "verified_and_the_check_failed", setup: create(model.TaskDone), verified: true,
			hook: model.EventHookFailed, text: in + "merged, but its check after the merge failed"},
		{name: "verified_and_the_check_has_not_passed", setup: create(model.TaskDone), verified: true,
			text: in + "merged, its check after the merge has not passed"},
		{name: "superseded_and_verified", setup: steps(create(model.TaskCanceled),
			task("f2", crossFanin, model.TaskDone), supersede), verified: true,
			text: in + "merged, its check after the merge has not passed"},
	} {
		t.Run("XP-19_"+c.name, func(t *testing.T) {
			e := crossEnv(t)
			e.tx(t, c.setup)
			e.tx(t, func(ctx context.Context, tx *store.Tx) error {
				if err := crossTask(ctx, tx, "q1", crossQuill, model.TaskQueued); err != nil {
					return err
				}
				var verified []model.TaskID
				if c.verified {
					verified = []model.TaskID{"f1"}
				}
				if c.hook != "" {
					for _, typ := range []model.EventType{model.EventMerged, c.hook} {
						if _, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: crossFanin, TaskID: "f1"}); err != nil {
							return err
						}
					}
				}
				return tx.SetTaskAfterLevels(ctx, "q1", []model.TaskID{"f1"}, verified)
			})
			got := waitingOf(t, snapshot(t, e), "q1")
			want, ok := schedulerWaits(t, e)["q1"]
			if !ok || want.Text != c.text {
				t.Fatalf("scheduler wait of q1 = %+v, %v; want %q", want, ok, c.text)
			}
			if got == nil || got.Text != want.Text || got.WaitKind != string(want.Class) || got.Root != string(want.Root) {
				t.Errorf("api wait of q1 = %+v, want the scheduler's %+v", got, want)
			}
		})
	}
}

// see SCENARIOS XP-19a
func TestXP_19a_the_waiting_projects_busy_workers_do_not_show_for_a_wait_on_another_project(t *testing.T) {
	e := crossEnv(t)
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		if err := crossTask(ctx, tx, "f1", crossFanin, model.TaskBacklog); err != nil {
			return err
		}
		if err := crossTask(ctx, tx, "q0", crossQuill, model.TaskRunning); err != nil {
			return err
		}
		if err := tx.CreateRun(ctx, model.Run{ID: "q0-1", TaskID: "q0", Number: 1, Slot: 1,
			State: model.RunWorking, Branch: "feat/q0"}); err != nil {
			return err
		}
		if err := crossTask(ctx, tx, "q1", crossQuill, model.TaskQueued, "f1"); err != nil {
			return err
		}
		return crossTask(ctx, tx, "q2", crossQuill, model.TaskQueued)
	})
	snap := snapshot(t, e)
	if w := waitingOf(t, snap, "q2"); w == nil || w.Kind != string(model.WaitSlotsBusy) {
		t.Fatalf("q2 waiting = %+v, want slots_busy", w)
	}
	const text = "waits for f1 in fanin: it is in the backlog"
	if w := waitingOf(t, snap, "q1"); w == nil || w.Text != text || w.Root != "f1" {
		t.Errorf("q1 waiting = %+v, want root f1, text %q", w, text)
	}
}

var errArchiveUnreadable = errors.New("tombstone unreadable")

// brokenRef fails the read of one archived task.
type brokenRef struct {
	Source
	id model.TaskID
}

func (b brokenRef) TaskRef(_ context.Context, id model.TaskID) (model.Task, error) {
	if id == b.id {
		return model.Task{}, errArchiveUnreadable
	}
	return model.Task{}, store.ErrNotFound
}

// see SCENARIOS XP-19b
func TestXP_19b_an_unreadable_archived_task_fails_the_request_with_the_store_error(t *testing.T) {
	for _, c := range []struct {
		name string
		f1   model.TaskState
	}{
		{name: "the_task_waited_for", f1: model.TaskDone},
		{name: "the_wait_of_the_task_waited_for", f1: model.TaskQueued},
	} {
		t.Run("XP-19b_"+c.name, func(t *testing.T) {
			// f0 is the task q1 waits for when f1 is done, and the one f1 waits for when it is queued.
			waited, after := model.TaskID("f1"), []model.TaskID(nil)
			if c.f1 == model.TaskQueued {
				waited, after = "f0", []model.TaskID{"f0"}
			}
			e := crossEnv(t, func(cfg *Config) { cfg.Source = brokenRef{Source: cfg.Source, id: waited} })
			e.tx(t, func(ctx context.Context, tx *store.Tx) error {
				if err := crossTask(ctx, tx, "f0", crossFanin, model.TaskDone); err != nil {
					return err
				}
				if err := crossTask(ctx, tx, "f1", crossFanin, c.f1, after...); err != nil {
					return err
				}
				return crossTask(ctx, tx, "q1", crossQuill, model.TaskQueued, "f1")
			})
			// Past the done window a done task is no longer in the snapshot, so it has to be read.
			e.clk.Advance(30 * 24 * time.Hour)
			resp := e.do(t, http.MethodGet, "/api/v1/snapshot", ownerToken, nil)
			if resp.StatusCode != http.StatusInternalServerError ||
				!strings.Contains(string(resp.Body), errArchiveUnreadable.Error()) {
				t.Errorf("snapshot = %d %s, want 500 naming %q", resp.StatusCode, resp.Body, errArchiveUnreadable)
			}
		})
	}
}

// see SCENARIOS XP-19c
func TestXP_19c_a_wait_without_an_end_leaves_the_other_waits_explained(t *testing.T) {
	e := crossEnv(t)
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		if err := crossTask(ctx, tx, "f1", crossFanin, model.TaskBacklog); err != nil {
			return err
		}
		if err := crossTask(ctx, tx, "q1", crossQuill, model.TaskQueued, missingTask); err != nil {
			return err
		}
		return crossTask(ctx, tx, "q2", crossQuill, model.TaskQueued, "f1")
	})
	snap := snapshot(t, e)
	const text = "waits for f1 in fanin: it is in the backlog"
	if w := waitingOf(t, snap, "q2"); w == nil || w.Text != text {
		t.Errorf("q2 waiting = %+v, want text %q", w, text)
	}
	if w := waitingOf(t, snap, "q1"); w == nil || w.Root != missingTask {
		t.Errorf("q1 waiting = %+v, want the wait on gone", w)
	}
}

// see SCENARIOS XP-19
func TestXP_19_a_plain_waiter_keeps_the_hook_outcome_of_a_verified_one(t *testing.T) {
	e := crossEnv(t)
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		if err := crossTask(ctx, tx, "f1", crossFanin, model.TaskDone); err != nil {
			return err
		}
		for _, typ := range []model.EventType{model.EventMerged, model.EventHookFailed} {
			if _, err := tx.AppendEvent(ctx, model.Event{Type: typ, Project: crossFanin, TaskID: "f1"}); err != nil {
				return err
			}
		}
		// q0 holds quill's only slot, so the pass starts nothing although q2's wait is met.
		if err := crossTask(ctx, tx, "q0", crossQuill, model.TaskRunning); err != nil {
			return err
		}
		if err := tx.CreateRun(ctx, model.Run{ID: "q0-1", TaskID: "q0", Number: 1, Slot: 1,
			State: model.RunWorking, Branch: "feat/q0"}); err != nil {
			return err
		}
		if err := crossTask(ctx, tx, "q1", crossQuill, model.TaskQueued); err != nil {
			return err
		}
		if err := tx.SetTaskAfterLevels(ctx, "q1", []model.TaskID{"f1"}, []model.TaskID{"f1"}); err != nil {
			return err
		}
		return crossTask(ctx, tx, "q2", crossQuill, model.TaskQueued, "f1")
	})
	got := waitingOf(t, snapshot(t, e), "q1")
	want := schedulerWaits(t, e)["q1"]
	const text = "waits for f1 in fanin: merged, but its check after the merge failed"
	if want.Text != text || got == nil || got.Text != text {
		t.Errorf("q1 waiting = %+v, scheduler %+v; want text %q", got, want, text)
	}
}

// see SCENARIOS XP-19c
func TestXP_19c_a_wait_without_an_end_behind_the_other_projects_task_does_not_fail_the_snapshot(t *testing.T) {
	for _, c := range []struct {
		name string
		loop bool
	}{
		{name: "a_missing_task"},
		{name: "a_supersede_loop", loop: true},
	} {
		t.Run("XP-19c_"+c.name, func(t *testing.T) {
			e := crossEnv(t)
			e.tx(t, func(ctx context.Context, tx *store.Tx) error {
				if c.loop {
					for _, id := range []model.TaskID{missingTask, "f0"} {
						if err := crossTask(ctx, tx, id, crossFanin, model.TaskCanceled); err != nil {
							return err
						}
					}
					if err := tx.SetTaskSupersededBy(ctx, missingTask, "f0"); err != nil {
						return err
					}
					if err := tx.SetTaskSupersededBy(ctx, "f0", missingTask); err != nil {
						return err
					}
				}
				if err := crossTask(ctx, tx, "f1", crossFanin, model.TaskQueued, missingTask); err != nil {
					return err
				}
				return crossTask(ctx, tx, "q1", crossQuill, model.TaskQueued, "f1")
			})
			const text = "waits for f1 in fanin: in the queue"
			if w := waitingOf(t, snapshot(t, e), "q1"); w == nil || w.Text != text || w.Root != "f1" {
				t.Errorf("q1 waiting = %+v, want root f1, text %q", w, text)
			}
		})
	}
}
