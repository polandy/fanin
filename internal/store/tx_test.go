package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS OB-7
func TestTaskRoundTripAndStateEvents(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	in := task("t1")
	in.Prompt, in.OwnerTask, in.After = "do it", true, []model.TaskID{"t0"}
	in.OwnerModel, in.ProjectModel, in.PickedModel = "o", "p", "k"
	in.AllowedPaths = []string{"internal/scope/", "docs/**"}
	in.Branch, in.PR = "feat/old", 41
	in.Priority = model.PriorityHigh
	in.Labels, in.Upgrade = []string{"risky", "docs"}, true
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, in) })
	clk.Advance(time.Minute)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.SetTaskState(ctx, "t1", model.TaskRunning, "")
	})

	got, err := s.Task(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	want := in
	want.State, want.CreatedAt, want.UpdatedAt = model.TaskRunning, t0, t0.Add(time.Minute)
	want.Revision, want.Rank = model.FirstRevision+1, model.RankGap
	want.StateSince = t0.Add(time.Minute)
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("task (-want +got):\n%s", d)
	}
	evs, err := s.Events(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	wantEvs := []model.Event{
		{Seq: 1, Type: model.EventTaskCreated, Project: project, TaskID: "t1", At: t0, Detail: "title t1"},
		{Seq: 2, Type: model.EventTaskState, Project: project, TaskID: "t1", At: t0.Add(time.Minute),
			Detail: "queued -> running", From: model.TaskQueued, To: model.TaskRunning},
	}
	if d := cmp.Diff(wantEvs, evs); d != "" {
		t.Errorf("events (-want +got):\n%s", d)
	}
}

// see SCENARIOS OB-7
func TestTaskStateEventNeedsBothStates(t *testing.T) {
	for _, c := range []struct {
		name     string
		from, to model.TaskState
	}{
		{"no from", "", model.TaskRunning},
		{"no to", model.TaskQueued, ""},
		{"unknown to", model.TaskQueued, "sleeping"},
	} {
		t.Run("OB-7_"+c.name, func(t *testing.T) {
			s, _ := newStore(t)
			err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
				_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskState, Project: project, TaskID: "t1",
					From: c.from, To: c.to})
				return err
			})
			if !errors.Is(err, ErrInvalid) {
				t.Errorf("AppendEvent(task_state %q -> %q) = %v, want ErrInvalid", c.from, c.to, err)
			}
		})
	}
	t.Run("OB-7_another_event_carries_no_states", func(t *testing.T) {
		s, _ := newStore(t)
		err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventNotified, Project: project, TaskID: "t1",
				From: model.TaskQueued, To: model.TaskRunning})
			return err
		})
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("AppendEvent(notified with states) = %v, want ErrInvalid", err)
		}
	})
}

func TestTransitionRollsBackEventAndTaskTogether(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	createTasks(t, s, "t1")
	boom := errors.New("boom")
	err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
		if err := tx.SetTaskState(ctx, "t1", model.TaskRunning, ""); err != nil {
			return err
		}
		if err := tx.CreateTask(ctx, task("t2")); err != nil {
			return err
		}
		if inTx, err := tx.Task(ctx, "t1"); err != nil || inTx.State != model.TaskRunning {
			t.Errorf("inside the transaction: %v %v, want running", inTx.State, err)
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Transition: %v, want boom", err)
	}
	got, err := s.Task(ctx, "t1")
	if err != nil || got.State != model.TaskQueued {
		t.Errorf("t1 after rollback: %v %v, want queued", got.State, err)
	}
	if _, err := s.Task(ctx, "t2"); !errors.Is(err, ErrNotFound) {
		t.Errorf("t2 after rollback: %v, want ErrNotFound", err)
	}
	if d := cmp.Diff([]model.EventType{model.EventTaskCreated}, eventTypes(t, s, "t1")); d != "" {
		t.Errorf("events after rollback (-want +got):\n%s", d)
	}
}

func TestTransitionRejectsWhatTheModelForbids(t *testing.T) {
	s, _ := newStore(t)
	createTasks(t, s, "t1")
	tests := []struct {
		name string
		fn   func(ctx context.Context, tx *Tx) error
		want error
	}{
		{"task transition", func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "t1", model.TaskDone, "")
		}, model.ErrTransition},
		{caseNoTask, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "nope", model.TaskRunning, "")
		}, ErrNotFound},
		{"duplicate task", func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, task("t1")) }, nil},
		{"task without project", func(ctx context.Context, tx *Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "x", Shape: model.ShapePR})
		}, ErrInvalid},
		{"unknown shape", func(ctx context.Context, tx *Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "x", Project: project, Shape: "blob"})
		}, model.ErrUnknownValue},
		{"unknown state", func(ctx context.Context, tx *Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "x", Project: project, Shape: model.ShapePR, State: unknownValue})
		}, model.ErrUnknownValue},
		{"CH-6_unknown_priority", func(ctx context.Context, tx *Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "x", Project: project, Shape: model.ShapePR, Priority: unknownValue})
		}, model.ErrUnknownValue},
		{"unknown event", func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: unknownValue, Project: project})
			return err
		}, model.ErrUnknownValue},
		{"event without project", func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress})
			return err
		}, ErrInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := s.Transition(context.Background(), tt.fn)
			if err == nil {
				t.Fatal("Transition succeeded, want an error")
			}
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("Transition: %v, want %v", err, tt.want)
			}
		})
	}
	if d := cmp.Diff([]model.EventType{model.EventTaskCreated}, eventTypes(t, s, "t1")); d != "" {
		t.Errorf("events after refused transitions (-want +got):\n%s", d)
	}
}

func TestRunLifecycle(t *testing.T) {
	s, clk := newStore(t)
	ctx := context.Background()
	createTasks(t, s, "t1")
	run := model.Run{ID: "r1", TaskID: "t1", Number: 1, Slot: 2, Branch: "feat/x", Token: "secret"}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateRun(ctx, run) })
	budget := model.Budget{FixRounds: 1, ReviewNudges: 2, Stalls: 3, InputTokens: 4, OutputTokens: 5, TotalTokens: 9,
		ContextPct: 40, SeenInput: 2, SeenOutput: 3}
	result := model.Result{Kind: model.ResultDonePR, PR: 7, Text: "  done\n now "}
	clk.Advance(time.Hour)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for _, to := range []model.RunState{model.RunWorking, model.RunReported} {
			if err := tx.SetRunState(ctx, "r1", to, ""); err != nil {
				return err
			}
		}
		if err := tx.SetRunBudget(ctx, "r1", budget); err != nil {
			return err
		}
		if err := tx.SetRunResult(ctx, "r1", result); err != nil {
			return err
		}
		return tx.SetRunState(ctx, "r1", model.RunSucceeded, "merged")
	})
	runs, err := s.Runs(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	norm := result.Normalize()
	want := []model.Run{{
		ID: "r1", TaskID: "t1", Number: 1, Slot: 2, Branch: "feat/x", Token: "secret", Budget: budget,
		State: model.RunSucceeded, Result: &norm, ReportedPR: 7, StartedAt: t0, EndedAt: t0.Add(time.Hour),
	}}
	if d := cmp.Diff(want, runs); d != "" {
		t.Errorf("runs (-want +got):\n%s", d)
	}
	wantTypes := []model.EventType{
		model.EventTaskCreated, model.EventRunStarted, model.EventRunState, model.EventRunState,
		model.EventResultReported, model.EventRunState,
	}
	if d := cmp.Diff(wantTypes, eventTypes(t, s, "t1")); d != "" {
		t.Errorf("events (-want +got):\n%s", d)
	}
}

func TestRunLadderColumns(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	createTasks(t, s, "t1")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t1", Number: 1, Hint: "fix the parser"})
	})
	budget := model.Budget{Stalls: 1, FooterWaits: 3, ContinueNudges: 1, SecureNudges: 1}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.SetRunCounts(ctx, "r1", budget); err != nil {
			return err
		}
		return tx.SetRunBranch(ctx, "r1", "feat/parser")
	})
	run, err := s.Run(ctx, "r1")
	if err != nil {
		t.Fatal(err)
	}
	got := []any{run.Budget, run.Hint, run.Branch}
	want := []any{budget, "fix the parser", "feat/parser"}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("run (-want +got):\n%s", d)
	}
	wantTypes := []model.EventType{model.EventTaskCreated, model.EventRunStarted}
	if d := cmp.Diff(wantTypes, eventTypes(t, s, "t1")); d != "" {
		t.Errorf("events (-want +got):\n%s; the scheduler's counts append none", d)
	}
}

// AW-14: the scheduler's counts, written from a budget read earlier, never undo the usage the worker sent since.
func TestSetRunCountsKeepsUsage(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	createTasks(t, s, "t1")
	usage := model.Budget{InputTokens: 4, OutputTokens: 5, TotalTokens: 9, ContextPct: 40, SeenInput: 2, SeenOutput: 3}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		if err := tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t1", Number: 1}); err != nil {
			return err
		}
		if err := tx.SetRunBudget(ctx, "r1", usage); err != nil {
			return err
		}
		return tx.SetRunCounts(ctx, "r1", model.Budget{FixRounds: 1, Stalls: 2})
	})
	run, err := s.Run(ctx, "r1")
	if err != nil {
		t.Fatal(err)
	}
	want := usage
	want.FixRounds, want.Stalls = 1, 2
	if d := cmp.Diff(want, run.Budget); d != "" {
		t.Errorf("budget (-want +got):\n%s", d)
	}
}

func TestRunFailures(t *testing.T) {
	s, _ := newStore(t)
	createTasks(t, s, "t1")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t1", Number: 1})
	})
	tests := []struct {
		name string
		fn   func(ctx context.Context, tx *Tx) error
		want error
	}{
		{"no number", func(ctx context.Context, tx *Tx) error {
			return tx.CreateRun(ctx, model.Run{ID: "r2", TaskID: "t1"})
		}, ErrInvalid},
		{"unknown state", func(ctx context.Context, tx *Tx) error {
			return tx.CreateRun(ctx, model.Run{ID: "r2", TaskID: "t1", Number: 2, State: unknownValue})
		}, model.ErrUnknownValue},
		{caseNoTask, func(ctx context.Context, tx *Tx) error {
			return tx.CreateRun(ctx, model.Run{ID: "r2", TaskID: "nope", Number: 1})
		}, ErrNotFound},
		{"duplicate number", func(ctx context.Context, tx *Tx) error {
			return tx.CreateRun(ctx, model.Run{ID: "r2", TaskID: "t1", Number: 1})
		}, nil},
		{"run transition", func(ctx context.Context, tx *Tx) error {
			return tx.SetRunState(ctx, "r1", model.RunSucceeded, "")
		}, model.ErrTransition},
		{"missing run", func(ctx context.Context, tx *Tx) error {
			return tx.SetRunState(ctx, "nope", model.RunWorking, "")
		}, ErrNotFound},
		{"invalid result", func(ctx context.Context, tx *Tx) error {
			return tx.SetRunResult(ctx, "r1", model.Result{Kind: model.ResultDonePR})
		}, model.ErrInvalidResult},
		{"result of missing run", func(ctx context.Context, tx *Tx) error {
			return tx.SetRunResult(ctx, "nope", model.Result{Kind: model.ResultDonePR, PR: 1})
		}, ErrNotFound},
		{"budget of missing run", func(ctx context.Context, tx *Tx) error {
			return tx.SetRunBudget(ctx, "nope", model.Budget{})
		}, ErrNotFound},
		{"counts of missing run", func(ctx context.Context, tx *Tx) error {
			return tx.SetRunCounts(ctx, "nope", model.Budget{})
		}, ErrNotFound},
		{"PR of missing task", func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskPR(ctx, "nope", 7)
		}, ErrNotFound},
		{"branch of missing run", func(ctx context.Context, tx *Tx) error {
			return tx.SetRunBranch(ctx, "nope", "feat/x")
		}, ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := s.Transition(context.Background(), tt.fn)
			if err == nil {
				t.Fatal("Transition succeeded, want an error")
			}
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("Transition: %v, want %v", err, tt.want)
			}
		})
	}
}

func TestCorruptRowsAreErrors(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name, sql string
		read      func(s *Store) error
	}{
		{"task state", `UPDATE tasks SET state = 'nap'`, func(s *Store) error { return second(s.OpenTasks(ctx)) }},
		{"task shape", `UPDATE tasks SET shape = 'blob'`, func(s *Store) error { return second(s.Task(ctx, "t1")) }},
		{"task after", `UPDATE tasks SET after_ids = '{'`, func(s *Store) error { return second(s.Task(ctx, "t1")) }},
		{"task priority", `UPDATE tasks SET priority = 'urgent'`, func(s *Store) error { return second(s.Task(ctx, "t1")) }},
		{"run state", `UPDATE runs SET state = 'nap'`, func(s *Store) error { return second(s.Run(ctx, "r1")) }},
		{"run result", `UPDATE runs SET result = '{'`, func(s *Store) error { return second(s.Runs(ctx, "t1")) }},
		{"event type", `UPDATE event_types SET name = 'nap' WHERE name = 'task_created'`, func(s *Store) error { return second(s.Events(ctx, "t1")) }},
		// SQ-45: an id that its dictionary does not hold.
		{"event type id", `UPDATE events SET type_id = 9999`, func(s *Store) error { return second(s.Events(ctx, "t1")) }},
		{"event project id", `UPDATE events SET project_id = 9999`, func(s *Store) error { return second(s.Events(ctx, "t1")) }},
		{"event run number", `UPDATE events SET run_no = 99`, func(s *Store) error { return second(s.Events(ctx, "t1")) }},
		{"event kept run id", `UPDATE events SET run_no = -1`, func(s *Store) error { return second(s.Events(ctx, "t1")) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, _ := newStore(t)
			createTasks(t, s, "t1")
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				return tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t1", Number: 1})
			})
			if _, err := s.db.ExecContext(ctx, tt.sql); err != nil {
				t.Fatal(err)
			}
			if err := tt.read(s); !errors.Is(err, ErrCorrupt) {
				t.Errorf("read: %v, want ErrCorrupt", err)
			}
		})
	}
}

func TestTxRunReads(t *testing.T) {
	s, _ := newStore(t)
	createTasks(t, s, "t1", "t2")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for _, r := range []model.Run{{ID: "r2", TaskID: "t1", Number: 2}, {ID: "r1", TaskID: "t1", Number: 1}} {
			if err := tx.CreateRun(ctx, r); err != nil {
				return err
			}
		}
		return nil
	})
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		r, err := tx.Run(ctx, "r1")
		if err != nil || r.Number != 1 {
			t.Errorf("Run(r1) = %+v, %v; want number 1", r, err)
		}
		latest, err := tx.LatestRun(ctx, "t1")
		if err != nil || latest.ID != "r2" {
			t.Errorf("LatestRun(t1) = %+v, %v; want r2", latest, err)
		}
		if _, err := tx.Run(ctx, "nope"); !errors.Is(err, ErrNotFound) {
			t.Errorf("Run(nope) = %v, want ErrNotFound", err)
		}
		if _, err := tx.LatestRun(ctx, "t2"); !errors.Is(err, ErrNotFound) {
			t.Errorf("LatestRun(t2) = %v, want ErrNotFound", err)
		}
		return nil
	})
}

func TestRunWorker(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	createTasks(t, s, "t1")
	w := model.Worker{Host: "h1", Agent: "t1-1", Runtime: "hc"}
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t1", Number: 1, Worker: w})
	})
	got, err := s.Run(ctx, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if d := cmp.Diff(w, got.Worker); d != "" {
		t.Errorf("worker after CreateRun (-want +got):\n%s", d)
	}
	w.Workspace, w.Tab, w.Pane = "ws", "tab", "pane"
	mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetRunWorker(ctx, "r1", w) })
	if got, err = s.Run(ctx, "r1"); err != nil {
		t.Fatal(err)
	}
	if d := cmp.Diff(w, got.Worker); d != "" {
		t.Errorf("worker after SetRunWorker (-want +got):\n%s", d)
	}
	err = s.Transition(ctx, func(ctx context.Context, tx *Tx) error { return tx.SetRunWorker(ctx, "nope", w) })
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("SetRunWorker of a missing run: %v, want %v", err, ErrNotFound)
	}
}

// WD-17: the same result stored again on an ended run appends no second result_reported.
func TestSetRunResultOncePerTransition(t *testing.T) {
	for _, state := range []model.RunState{model.RunFailed, model.RunCanceled, model.RunTimedOut} {
		t.Run("WD-17_ended_run_"+string(state), func(t *testing.T) {
			s, _ := newStore(t)
			createTasks(t, s, "t1")
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				return tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t1", Number: 1})
			})
			res := model.Result{Kind: model.ResultDonePR, PR: 7}
			for i := 0; i < 5; i++ {
				mustTx(t, s, func(ctx context.Context, tx *Tx) error {
					if err := tx.SetRunResult(ctx, "r1", res); err != nil {
						return err
					}
					if i > 0 {
						return nil
					}
					for _, to := range []model.RunState{model.RunWorking, state} {
						if err := tx.SetRunState(ctx, "r1", to, ""); err != nil {
							return err
						}
					}
					return nil
				})
			}
			n := 0
			for _, typ := range eventTypes(t, s, "t1") {
				if typ == model.EventResultReported {
					n++
				}
			}
			if n != 1 {
				t.Errorf("result_reported events = %d, want 1", n)
			}
		})
	}
}

// WD-20: a second late_result of a run and kind is ErrLateRecorded and leaves the first result and event.
func TestSetLateResultOncePerKind(t *testing.T) {
	s, _ := newStore(t)
	createTasks(t, s, "t1")
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		return tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t1", Number: 1})
	})
	late := func(res model.Result) error {
		return s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error {
			return tx.SetLateResult(ctx, "r1", res)
		})
	}
	if err := late(model.Result{Kind: model.ResultDonePR, PR: 7}); err != nil {
		t.Fatalf("first SetLateResult = %v", err)
	}
	if err := late(model.Result{Kind: model.ResultDonePR, PR: 8}); !errors.Is(err, ErrLateRecorded) {
		t.Fatalf("second SetLateResult = %v, want ErrLateRecorded", err)
	}
	if err := late(model.Result{Kind: model.ResultNothing, Text: "x"}); err != nil {
		t.Fatalf("a late result of another kind = %v, want it kept", err)
	}
	n := 0
	for _, typ := range eventTypes(t, s, "t1") {
		if typ == model.EventLateResult {
			n++
		}
	}
	if n != 2 {
		t.Errorf("late_result events = %d, want 2", n)
	}
}

// TestTaskEndEndsOpenRuns covers SCENARIOS WD-22: a task that enters done or canceled ends each open run canceled.
func TestTaskEndEndsOpenRuns(t *testing.T) {
	for _, to := range []model.TaskState{model.TaskDone, model.TaskCanceled} {
		t.Run("WD-22_"+string(to), func(t *testing.T) {
			s, _ := newStore(t)
			ctx := context.Background()
			createTasks(t, s, "t1")
			mustTx(t, s, func(ctx context.Context, tx *Tx) error {
				for _, r := range []model.Run{
					{ID: "r1", TaskID: "t1", Number: 1, State: model.RunTimedOut},
					{ID: "r2", TaskID: "t1", Number: 2, State: model.RunReported},
					{ID: "r3", TaskID: "t1", Number: 3, State: model.RunWorking},
				} {
					if err := tx.CreateRun(ctx, r); err != nil {
						return err
					}
				}
				if err := tx.SetTaskState(ctx, "t1", model.TaskRunning, ""); err != nil {
					return err
				}
				return tx.SetTaskState(ctx, "t1", to, "ended")
			})
			runs, err := s.Runs(ctx, "t1")
			if err != nil {
				t.Fatal(err)
			}
			want := []model.RunState{model.RunTimedOut, model.RunCanceled, model.RunCanceled}
			var got []model.RunState
			for _, r := range runs {
				got = append(got, r.State)
			}
			if d := cmp.Diff(want, got); d != "" {
				t.Errorf("run states (-want +got):\n%s", d)
			}
		})
	}
}
