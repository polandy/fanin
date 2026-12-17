package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

const errSection = "section unreadable"

// finishTask creates task id in alpha and walks it to done.
func finishTask(t *testing.T, e *env, id string, after ...model.TaskID) {
	t.Helper()
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: model.TaskID(id), Project: projAlpha, Title: id, Shape: model.ShapePR, After: after}); err != nil {
			return err
		}
		for _, st := range []model.TaskState{model.TaskRunning, model.TaskGating, model.TaskDone} {
			if err := tx.SetTaskState(ctx, model.TaskID(id), st, ""); err != nil {
				return err
			}
		}
		return nil
	})
}

// snapshotAt reads the snapshot at path.
func snapshotAt(t *testing.T, e *env, path string) (wire.Snapshot, int) {
	t.Helper()
	resp := e.do(t, http.MethodGet, path, ownerToken, nil)
	var snap wire.Snapshot
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(resp.Body, &snap); err != nil {
			t.Fatalf("decode: %v", err)
		}
	}
	return snap, resp.StatusCode
}

// AC-6: only done tasks finished inside done_since count, and the snapshot says how many it left out.
func TestAC6SnapshotDoneWindow(t *testing.T) {
	t.Run("AC-6_done_tasks_before_the_window_are_left_out_and_counted", func(t *testing.T) {
		e := newEnv(t)
		finishTask(t, e, "old1")
		finishTask(t, e, "old2")
		e.clk.Advance(DefaultDoneSince + time.Hour)
		finishTask(t, e, "ac6-new")
		snap := snapshot(t, e)
		if snap.DoneOmitted != 2 {
			t.Errorf("done_omitted = %d, want 2: the two tasks done before the window", snap.DoneOmitted)
		}
		if len(snap.MergedToday) != 1 || snap.MergedToday[0].ID != "ac6-new" {
			t.Errorf("merged_today = %+v, want only ac6-new", snap.MergedToday)
		}
	})
	t.Run("AC-6_done_since_widens_the_window", func(t *testing.T) {
		e := newEnv(t)
		finishTask(t, e, "ac6-ancient")
		e.clk.Advance(48 * time.Hour)
		if snap, code := snapshotAt(t, e, "/api/v1/snapshot?done_since=72h"); code != http.StatusOK || snap.DoneOmitted != 0 {
			t.Errorf("done_since=72h: status %d, done_omitted %d; want 200 and 0", code, snap.DoneOmitted)
		}
		if snap, code := snapshotAt(t, e, "/api/v1/snapshot?done_since=24h"); code != http.StatusOK || snap.DoneOmitted != 1 {
			t.Errorf("done_since=24h: status %d, done_omitted %d; want 200 and 1", code, snap.DoneOmitted)
		}
	})
	t.Run("AC-6_a_bad_done_since_is_a_400", func(t *testing.T) {
		e := newEnv(t)
		for _, v := range []string{"ac6-bad", "-1h", "0s"} {
			if resp := e.do(t, http.MethodGet, "/api/v1/snapshot?done_since="+v, ownerToken, nil); resp.StatusCode != http.StatusBadRequest {
				t.Errorf("done_since=%s: status %d, want 400", v, resp.StatusCode)
			}
		}
	})
	t.Run("AC-6_a_wait_on_a_task_done_before_the_window_is_met", func(t *testing.T) {
		e := newEnv(t)
		finishTask(t, e, "ac6-ancient")
		e.clk.Advance(DefaultDoneSince + time.Hour)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "ac6-waiter", Project: projAlpha, Title: "waits on an old task", Shape: model.ShapePR, After: []model.TaskID{"ac6-ancient"}})
		})
		for _, tk := range snapshot(t, e).Tasks {
			if tk.ID == "ac6-waiter" && tk.Waiting != nil {
				t.Errorf("next waits (%+v) on old, which is done: the window must not hide it", tk.Waiting)
			}
		}
	})
}

// AC-6 (store): the newest DoneLimit done tasks inside the window come back oldest first, the rest are counted.
func TestAC6StoreDoneSinceLimit(t *testing.T) {
	e := newEnv(t)
	for i := range 5 {
		finishTask(t, e, fmt.Sprintf("d%d", i))
		e.clk.Advance(time.Minute)
	}
	got, omitted, err := e.st.DoneSince(context.Background(), t0, 3)
	if err != nil {
		t.Fatalf("DoneSince: %v", err)
	}
	ids := []model.TaskID{}
	for _, d := range got {
		ids = append(ids, d.ID)
	}
	if len(ids) != 3 || ids[0] != "d2" || ids[2] != "d4" || omitted != 2 {
		t.Errorf("DoneSince = %v omitted %d, want d2..d4 and 2 omitted", ids, omitted)
	}
}

// AC-7: the queries of a snapshot do not grow with the open tasks.
func TestAC7SnapshotQueryCount(t *testing.T) {
	count := func(open int) int64 {
		e := newEnv(t)
		for i := range open {
			id := model.TaskID(fmt.Sprintf("t%d", i))
			e.tx(t, func(ctx context.Context, tx *store.Tx) error {
				if err := tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Title: string(id), Shape: model.ShapePR}); err != nil {
					return err
				}
				if err := tx.SetTaskState(ctx, id, model.TaskRunning, ""); err != nil {
					return err
				}
				return tx.CreateRun(ctx, model.Run{ID: model.RunID(string(id) + "-1"), TaskID: id, Number: 1, Slot: i + 1, State: model.RunWorking})
			})
		}
		before := e.st.Queries()
		snapshot(t, e)
		return e.st.Queries() - before
	}
	t.Run("AC-7_1_and_50_open_tasks_run_the_same_queries", func(t *testing.T) {
		one, fifty := count(1), count(50)
		if one == 0 || one != fifty {
			t.Errorf("snapshot queries = %d for 1 open task, %d for 50; want the same non-zero number", one, fifty)
		}
	})
}

// sectionFailSource fails the read named by fail with errSection.
type sectionFailSource struct {
	Source
	fail string
}

func (f sectionFailSource) err(name string) error {
	if f.fail == name {
		return errors.New(errSection)
	}
	return nil
}

func (f sectionFailSource) DoneSince(ctx context.Context, since time.Time, limit int) ([]model.Task, int, error) {
	if err := f.err("DoneSince"); err != nil {
		return nil, 0, err
	}
	return f.Source.DoneSince(ctx, since, limit)
}

func (f sectionFailSource) RunsOf(ctx context.Context, ids []model.TaskID) (map[model.TaskID][]model.Run, error) {
	if err := f.err("RunsOf"); err != nil {
		return nil, err
	}
	return f.Source.RunsOf(ctx, ids)
}

func (f sectionFailSource) LatestVerdictsOf(ctx context.Context, ids []model.TaskID) (map[model.TaskID]model.Event, error) {
	if err := f.err("LatestVerdictsOf"); err != nil {
		return nil, err
	}
	return f.Source.LatestVerdictsOf(ctx, ids)
}

func (f sectionFailSource) TokenTotals(ctx context.Context) ([]model.TokenTotal, error) {
	if err := f.err("TokenTotals"); err != nil {
		return nil, err
	}
	return f.Source.TokenTotals(ctx)
}

// sectionFailDecisions fails the bounded decision read.
type sectionFailDecisions struct{ DecisionReview }

func (sectionFailDecisions) RecentDecisions(context.Context, int) ([]model.Decision, int, error) {
	return nil, 0, errors.New(errSection)
}

// AC-8: a store error in any section fails the whole snapshot; there is no partial 200.
func TestAC8SnapshotFailsWhole(t *testing.T) {
	for _, name := range []string{"DoneSince", "RunsOf", "LatestVerdictsOf", "TokenTotals", "RecentDecisions"} {
		t.Run("AC-8_"+name, func(t *testing.T) {
			e := newEnvConfig(t, func(c *Config) {
				c.Source = sectionFailSource{Source: c.Source, fail: name}
				if name == "RecentDecisions" {
					c.Decisions = sectionFailDecisions{}
				}
			})
			seedTasks(t, e, "t1")
			resp := e.do(t, http.MethodGet, "/api/v1/snapshot", ownerToken, nil)
			if resp.StatusCode != http.StatusInternalServerError || !strings.Contains(string(resp.Body), errSection) {
				t.Errorf("snapshot = %d %s; want 500 naming %q", resp.StatusCode, resp.Body, errSection)
			}
			if strings.Contains(string(resp.Body), `"tasks"`) {
				t.Errorf("snapshot body %s holds a partial snapshot", resp.Body)
			}
		})
	}
}

// AC-9: the snapshot lists the newest DecisionLimit decisions and every open one, with the total count.
func TestAC9SnapshotDecisionCap(t *testing.T) {
	t.Run("AC-9_newest_decisions_plus_every_open_one", func(t *testing.T) {
		var svc *owner.Service
		e := newEnvConfig(t, func(c *Config) {
			svc = owner.New(c.Source.(*store.Store), &recordingDeliverer{}, nil)
			c.Decisions = svc
		})
		total := DecisionLimit + 10
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: projAlpha, Title: "t1", Shape: model.ShapePR}); err != nil {
				return err
			}
			for i := range total {
				id, err := tx.AddDecision(ctx, model.Decision{TaskID: "t1", RunID: "r1", Project: projAlpha, Question: fmt.Sprintf("q%d", i),
					Options: []model.Option{{Label: "a"}, {Label: "b"}}, Chosen: 1, Why: "w"})
				if err != nil {
					return err
				}
				if i > 0 {
					// the oldest stays open; the others are confirmed
					if err := tx.ResolveDecision(ctx, id, model.DecisionConfirmed, "", ""); err != nil {
						return err
					}
				}
			}
			return nil
		})
		snap := snapshot(t, e)
		if snap.WorkerDecisionsTotal != total {
			t.Errorf("worker_decisions_total = %d, want %d", snap.WorkerDecisionsTotal, total)
		}
		if len(snap.WorkerDecisions) != DecisionLimit+1 {
			t.Errorf("worker_decisions = %d, want %d: the newest %d plus the one old open decision", len(snap.WorkerDecisions), DecisionLimit+1, DecisionLimit)
		}
		if len(snap.WorkerDecisions) == 0 || snap.WorkerDecisions[0].Question != "q0" || snap.WorkerDecisions[0].State != string(model.DecisionPending) {
			t.Errorf("first decision = %+v, want the open q0", snap.WorkerDecisions)
		}
	})
}

// UI-R26: the snapshot carries no task text; the task read keeps it.
func TestUIR26SnapshotDropsPrompts(t *testing.T) {
	e := newEnv(t)
	e.tx(t, func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: "t1", Project: projAlpha, Title: "t1", Shape: model.ShapePR, Prompt: "the whole text"})
	})
	snap := snapshot(t, e)
	if len(snap.Tasks) != 1 || snap.Tasks[0].Prompt != "" {
		t.Errorf("snapshot tasks = %+v, want one task with an empty prompt", snap.Tasks)
	}
	resp := e.do(t, http.MethodGet, "/api/v1/tasks/t1", ownerToken, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(resp.Body), "the whole text") {
		t.Errorf("GET /tasks/t1 = %d %s; want 200 with the prompt", resp.StatusCode, resp.Body)
	}
}
