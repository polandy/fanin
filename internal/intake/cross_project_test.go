package intake

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/archive"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

const (
	xFanin  = "fanin"
	xQuill  = "quill"
	xHarbor = "harbor"
	xHook   = "check"
	xChange = "change the API"
)

type crossRig struct {
	t   *testing.T
	svc *Service
	st  *store.Store
	clk *clock.Manual
}

// newCross has fanin and quill with a post_merge_hook and harbor without one.
func newCross(t *testing.T) *crossRig {
	t.Helper()
	cfg := testConfig()
	cfg.Projects = []config.Project{
		{Name: xFanin, Forge: "gh", WorkerKind: kindClaude, PostMergeHook: xHook},
		{Name: xQuill, Forge: "gh", WorkerKind: kindClaude, PostMergeHook: xHook},
		{Name: xHarbor, Forge: "gh", WorkerKind: kindClaude},
	}
	clk := clock.NewManual(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC))
	st := storetest.Open(t, clk)
	return &crossRig{t: t, svc: New(cfg, st), st: st, clk: clk}
}

func (c *crossRig) add(r TaskRequest) model.Task {
	c.t.Helper()
	got, err := c.svc.Enqueue(context.Background(), r)
	if err != nil {
		c.t.Fatalf("Enqueue(%+v): %v", r, err)
	}
	return got
}

// refused asserts r is ErrInvalid with every part in its message and that nothing was stored.
func (c *crossRig) refused(r TaskRequest, parts ...string) {
	c.t.Helper()
	before := len(openTasks(c.t, c.st))
	_, err := c.svc.Enqueue(context.Background(), r)
	if !errors.Is(err, ErrInvalid) {
		c.t.Fatalf("Enqueue(%+v) = %v; want ErrInvalid", r, err)
	}
	for _, p := range parts {
		if !strings.Contains(err.Error(), p) {
			c.t.Errorf("error = %q; want it to hold %q", err, p)
		}
	}
	if n := len(openTasks(c.t, c.st)); n != before {
		c.t.Errorf("open tasks = %d, want %d: a refused add stores nothing", n, before)
	}
}

func (c *crossRig) tx(fn func(context.Context, *store.Tx) error) {
	c.t.Helper()
	if err := c.st.Transition(context.Background(), fn); err != nil {
		c.t.Fatalf("Transition: %v", err)
	}
}

// merge ends task id as done with a merged event.
func (c *crossRig) merge(id model.TaskID) {
	c.t.Helper()
	c.tx(func(ctx context.Context, tx *store.Tx) error {
		for _, st := range []model.TaskState{model.TaskRunning, model.TaskGating, model.TaskPostMerge} {
			if err := tx.SetTaskState(ctx, id, st, ""); err != nil {
				return err
			}
		}
		if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: xFanin, TaskID: id}); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, id, model.TaskDone, "")
	})
}

// archive moves every finished task out of the live store and asserts it moved want of them.
func (c *crossRig) archive(want int) {
	c.t.Helper()
	if _, err := c.st.UpdateStats(context.Background()); err != nil {
		c.t.Fatalf("UpdateStats: %v", err)
	}
	got, err := c.st.ArchiveTasks(context.Background(), store.ArchiveBatch{Before: c.clk.Now().Add(time.Second),
		Limit: store.ArchiveBatchTasks, Files: archive.Dir{Path: c.t.TempDir()}})
	if err != nil || got.Tasks != want {
		c.t.Fatalf("ArchiveTasks = %+v, %v; want %d archived", got, err, want)
	}
}

func (c *crossRig) ready(ids ...model.TaskID) []model.TaskID {
	c.t.Helper()
	var tasks []model.Task
	for _, id := range ids {
		task, err := c.st.Task(context.Background(), id)
		if err != nil {
			c.t.Fatalf("Task(%s): %v", id, err)
		}
		tasks = append(tasks, task)
	}
	ready, err := c.st.ReadyOf(context.Background(), tasks)
	if err != nil {
		c.t.Fatalf("ReadyOf: %v", err)
	}
	var out []model.TaskID
	for _, t := range ready {
		out = append(out, t.ID)
	}
	return out
}

func waits(project string, on model.TaskID, verified bool) TaskRequest {
	r := TaskRequest{Project: project, Task: "write the page", After: []model.TaskID{on}}
	if verified {
		r.AfterVerified = r.After
	}
	return r
}

// see SCENARIOS XP-1
func TestXP_1_a_task_of_quill_is_queued_with_an_after_task_of_fanin(t *testing.T) {
	c := newCross(t)
	dep := c.add(TaskRequest{Project: xFanin, Task: xChange})
	got := c.add(waits(xQuill, dep.ID, false))
	if got.Project != xQuill || !slices.Equal(got.After, []model.TaskID{dep.ID}) {
		t.Errorf("task = %s after %v; want a quill task after %s", got.Project, got.After, dep.ID)
	}
}

// see SCENARIOS XP-2
func TestXP_2_it_is_not_ready_while_that_task_is_open_and_ready_when_it_is_done(t *testing.T) {
	c := newCross(t)
	dep := c.add(TaskRequest{Project: xFanin, Task: xChange})
	waiter := c.add(waits(xQuill, dep.ID, false))
	free := c.add(TaskRequest{Project: xQuill, Task: "no wait"})
	if got := c.ready(waiter.ID, free.ID); !slices.Equal(got, []model.TaskID{free.ID}) {
		t.Errorf("ready = %v while %s is open; want only %s", got, dep.ID, free.ID)
	}
	c.merge(dep.ID)
	if got := c.ready(waiter.ID, free.ID); !slices.Equal(got, []model.TaskID{waiter.ID, free.ID}) {
		t.Errorf("ready = %v after %s is done; want both", got, dep.ID)
	}
}

// see SCENARIOS XP-3
func TestXP_3_verified_across_projects_waits_for_the_hook_of_the_other_project(t *testing.T) {
	c := newCross(t)
	dep := c.add(TaskRequest{Project: xFanin, Task: xChange})
	waiter := c.add(waits(xQuill, dep.ID, true))
	free := c.add(TaskRequest{Project: xQuill, Task: "no wait"})
	c.merge(dep.ID)
	if got := c.ready(waiter.ID, free.ID); !slices.Equal(got, []model.TaskID{free.ID}) {
		t.Errorf("ready = %v before the hook; want only %s", got, free.ID)
	}
	c.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventHookFinished, Project: xFanin, TaskID: dep.ID})
		return err
	})
	if got := c.ready(waiter.ID, free.ID); !slices.Equal(got, []model.TaskID{waiter.ID, free.ID}) {
		t.Errorf("ready = %v after the hook passed; want both", got)
	}
}

// see SCENARIOS XP-4
func TestXP_4_a_text_that_names_an_open_task_of_another_project_by_ID_without_the_wait_is_refused(t *testing.T) {
	c := newCross(t)
	dep := c.add(TaskRequest{Project: xFanin, Task: "feat(api): new route"})
	text := "use the route\n\nNeeds " + string(dep.ID) + " on main."
	c.refused(TaskRequest{Project: xQuill, Task: text},
		"the text needs task "+string(dep.ID)+" (project "+xFanin+")", "--after "+string(dep.ID))
	c.add(TaskRequest{Project: xQuill, Task: text, After: []model.TaskID{dep.ID}})
	c.refused(TaskRequest{Project: xQuill, Task: text, After: []model.TaskID{dep.ID}, AfterStarted: []model.TaskID{dep.ID}},
		"the text needs task "+string(dep.ID)+" (project "+xFanin+")", "@started", "--after "+string(dep.ID))
	// Another project's title is no match: only the ID is.
	c.add(TaskRequest{Project: xQuill, Task: "show it\n\nNeeds feat(api): new route on main."})
	c.merge(dep.ID)
	c.add(TaskRequest{Project: xQuill, Task: text})
}

// see SCENARIOS XP-5
func TestXP_5_an_unknown_after_ID_is_refused_and_nothing_is_stored(t *testing.T) {
	c := newCross(t)
	c.refused(waits(xQuill, "fanin-99", false), `after "fanin-99" is no task`)
}

// see SCENARIOS XP-7
func TestXP_7_verified_is_refused_when_it_can_never_be_met(t *testing.T) {
	c := newCross(t)
	noHook := c.add(TaskRequest{Project: xHarbor, Task: "tidy"})
	analysis := c.add(TaskRequest{Project: xFanin, Analyze: "which step is slow?"})
	planTask := c.add(TaskRequest{Project: xFanin, Plan: "split the store"})
	old := c.add(TaskRequest{Project: xFanin, Task: "old change"})
	c.merge(old.ID)
	c.archive(1)

	cases := []struct {
		name, same, why string
		on              model.TaskID
	}{
		{"no_post_merge_hook", xHarbor, "project harbor has no post_merge_hook, so nothing is checked after its merge", noHook.ID},
		{"analysis", xFanin, string(analysis.ID) + " ends without a merge", analysis.ID},
		{"plan", xFanin, string(planTask.ID) + " ends without a merge", planTask.ID},
		{"archived", xFanin, string(old.ID) + " is archived and its check result is no longer kept", old.ID},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &crossRig{t: t, svc: c.svc, st: c.st, clk: c.clk}
			want := `after "` + string(tc.on) + `@verified": ` + tc.why + ". Write " + string(tc.on) + "."
			for _, project := range []string{tc.same, xQuill} {
				c.refused(waits(project, tc.on, true), want)
				c.add(waits(project, tc.on, false))
			}
		})
	}
}

// see SCENARIOS XP-7b
func TestXP_7b_a_wait_that_ends_in_an_archived_canceled_task_is_refused(t *testing.T) {
	c := newCross(t)
	alone := c.add(TaskRequest{Project: xFanin, Task: "dropped change"})
	first := c.add(TaskRequest{Project: xFanin, Task: "first try"})
	second := c.add(TaskRequest{Project: xFanin, Task: "second try"})
	replaced := c.add(TaskRequest{Project: xFanin, Task: "replaced change"})
	done := c.add(TaskRequest{Project: xFanin, Task: "the replacement"})
	c.merge(done.ID)
	c.tx(func(ctx context.Context, tx *store.Tx) error {
		for _, id := range []model.TaskID{alone.ID, first.ID, second.ID, replaced.ID} {
			if err := tx.SetTaskState(ctx, id, model.TaskCanceled, ""); err != nil {
				return err
			}
		}
		if err := tx.SetTaskSupersededBy(ctx, first.ID, second.ID); err != nil {
			return err
		}
		return tx.SetTaskSupersededBy(ctx, replaced.ID, done.ID)
	})
	c.archive(5)

	for name, tc := range map[string]struct{ on, end model.TaskID }{
		"no replacement":          {alone.ID, alone.ID},
		"replacement is canceled": {first.ID, second.ID},
	} {
		t.Run(name, func(t *testing.T) {
			c := &crossRig{t: t, svc: c.svc, st: c.st, clk: c.clk}
			want := string(tc.end) + " was canceled, has no replacement and is archived, so this wait is never met. " +
				"Drop " + string(tc.on) + " from after."
			for _, project := range []string{xFanin, xQuill} {
				for _, verified := range []bool{false, true} {
					c.refused(waits(project, tc.on, verified), want)
				}
			}
		})
	}
	// The positive signal: a canceled task with a done replacement is waited for.
	got := c.add(waits(xQuill, replaced.ID, false))
	if ready := c.ready(got.ID); !slices.Equal(ready, []model.TaskID{got.ID}) {
		t.Errorf("ready = %v; want %s", ready, got.ID)
	}
}
