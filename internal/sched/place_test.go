package sched

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	gocmp "github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hostload"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/plan"
	"github.com/polandy/fanin/internal/store"
)

// titlePicked is the title of a task the picker chooses.
const titlePicked = "picked"

// errUnitPlace is the failure of a placer.
var errUnitPlace = errors.New("reading lost")

// placeAsk is one question a fakePlacer got; Kept is the host the task must stay on.
type placeAsk struct {
	Task  model.TaskID
	Kept  string
	Class hostload.Class
}

// bookedStart is one start a fakePlacer booked.
type bookedStart struct {
	Host string
	Run  model.RunID
	At   time.Time
}

// fakePlacer records its questions and answers the kept host, else the project's, unless answer is set. answer runs
// under the lock and gets the number of questions about the task so far, this one included.
type fakePlacer struct {
	mu     sync.Mutex
	answer func(n int, task model.Task, p config.Project) (Placement, error)
	asks   []placeAsk
	starts []bookedStart
}

func (f *fakePlacer) Place(_ context.Context, task model.Task, p config.Project, class hostload.Class) (Placement, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asks = append(f.asks, placeAsk{Task: task.ID, Kept: task.Host, Class: class})
	if f.answer == nil {
		return Placement{Host: cmp.Or(task.Host, hostName(p))}, nil
	}
	n := 0
	for _, a := range f.asks {
		if a.Task == task.ID {
			n++
		}
	}
	return f.answer(n, task, p)
}

func (f *fakePlacer) Started(host string, run model.RunID, at time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, bookedStart{Host: host, Run: run, At: at})
}

func (f *fakePlacer) asked(id model.TaskID) []placeAsk {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []placeAsk
	for _, a := range f.asks {
		if a.Task == id {
			out = append(out, a)
		}
	}
	return out
}

func (f *fakePlacer) booked() []bookedStart {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]bookedStart(nil), f.starts...)
}

// noHost is the answer that names no host because the one candidate is full.
func noHost(host string) Placement {
	return Placement{Candidates: []Candidate{{Host: host, Reason: PlaceReason{Kind: PlaceFull}}}}
}

// refusing answers no host for the tasks of ids, and the project's host for every other.
func refusing(ids ...model.TaskID) func(int, model.Task, config.Project) (Placement, error) {
	return func(_ int, task model.Task, p config.Project) (Placement, error) {
		for _, id := range ids {
			if task.ID == id {
				return noHost(hostName(p)), nil
			}
		}
		return Placement{Host: hostName(p)}, nil
	}
}

// placeHarness is a harness on cfg whose scheduler asks pl.
func placeHarness(t *testing.T, cfg config.Config, pl *fakePlacer) *harness {
	t.Helper()
	h := newHarness(t, cfg)
	h.placer = pl
	return h
}

// see SCENARIOS LD-1
func TestLD1OffAnswersTheProjectsHost(t *testing.T) {
	s, err := New(requiredDeps(t, testConfig()))
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ kept, project, want string }{
		"a_local_project":            {want: config.HostLocal},
		"a_project_on_a_worker_host": {project: hostFar, want: hostFar},
		"a_kept_host":                {kept: hostFar, project: hostNext, want: hostFar},
	} {
		t.Run("LD-1_"+name, func(t *testing.T) {
			got, err := s.d.Placer.Place(t.Context(), model.Task{ID: "a1", Host: tc.kept}, config.Project{Name: projAlpha, Host: tc.project},
				hostload.ClassOrdinary)
			if err != nil {
				t.Fatal(err)
			}
			want := Placement{Host: tc.want, Candidates: []Candidate{{Host: tc.want}}}
			if diff := gocmp.Diff(want, got); diff != "" {
				t.Errorf("answer (-want +got):\n%s", diff)
			}
		})
	}
	s.d.Placer.Started(config.HostLocal, "a1-run-1", epoch)
}

// see SCENARIOS LD-1
func TestPlacementIsAskedBeforeAndAfterThePick(t *testing.T) {
	parallel(t)
	t.Run("LD-1_a_picked_task_is_placed_twice_and_its_start_is_booked_once", func(t *testing.T) {
		pl := &fakePlacer{}
		h := placeHarness(t, testConfig(), pl)
		before := make(chan int, 1)
		h.pk.during = func() { before <- len(pl.asked("a1")) }
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titlePicked})
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		if n := <-before; n != 1 {
			t.Errorf("questions before the pick = %d, want 1", n)
		}
		ask := placeAsk{Task: "a1", Class: hostload.ClassOrdinary}
		if diff := gocmp.Diff([]placeAsk{ask, ask}, pl.asked("a1")); diff != "" {
			t.Errorf("questions (-want +got):\n%s", diff)
		}
		want := []bookedStart{{Host: config.HostLocal, Run: RunID("a1", 1), At: h.clk.Now()}}
		if diff := gocmp.Diff(want, pl.booked()); diff != "" {
			t.Errorf("booked starts (-want +got):\n%s", diff)
		}
	})

	t.Run("LD-1_the_answer_after_the_pick_binds", func(t *testing.T) {
		pl := &fakePlacer{answer: func(n int, _ model.Task, p config.Project) (Placement, error) {
			if n == 2 {
				return noHost(hostName(p)), nil
			}
			return Placement{Host: hostName(p)}, nil
		}}
		h := placeHarness(t, testConfig(), pl)
		h.start()
		h.addTask(model.Task{ID: "a1", Title: titlePicked})
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		if n := h.pk.calls(); n != 2 {
			t.Errorf("picks = %d, want 2: the first one met a host without room", n)
		}
		if asks, starts := len(pl.asked("a1")), len(pl.booked()); asks != 4 || starts != 1 {
			t.Errorf("%d questions and %d booked starts, want 4 and 1", asks, starts)
		}
	})

	t.Run("LD-1_two_projects_that_pick_at_once_share_the_last_room", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[1].Loop = config.LoopFanin
		pl := &fakePlacer{}
		pl.answer = func(_ int, _ model.Task, p config.Project) (Placement, error) {
			if len(pl.starts) > 0 {
				return noHost(hostName(p)), nil
			}
			return Placement{Host: hostName(p)}, nil
		}
		h := placeHarness(t, cfg, pl)
		var both sync.WaitGroup
		both.Add(2)
		h.pk.during = func() { both.Done(); both.Wait() }
		h.addTask(model.Task{ID: "a1", Title: titlePicked})
		h.addTask(inProject(model.Task{ID: "b1", Title: titlePicked}, projBash))
		h.start()
		h.until(func() bool { return len(pl.asked("a1")) >= 2 && len(pl.asked("b1")) >= 2 })
		h.quiet()
		if runs := len(h.runs("a1")) + len(h.runs("b1")); runs != 1 || len(pl.booked()) != 1 {
			t.Errorf("%d runs and %d booked starts, want one of each: the host had room for one", runs, len(pl.booked()))
		}
	})
}

// see SCENARIOS LD-1
func TestATaskWithoutAHostLetsTheNextOneStart(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name       string
		held, next model.TaskID
		class      hostload.Class
		setup      func(h *harness)
	}{
		{"fill", "a1", "a2", hostload.ClassOrdinary, func(h *harness) {
			h.addTask(model.Task{ID: "a1", Title: titlePicked})
			h.addTask(ownerTask("a2"))
		}},
		{"start_now", "a1", "a2", hostload.ClassStartNow, func(h *harness) {
			h.addTask(ownerTask("a1"))
			h.addTask(ownerTask("a2"))
			h.startNow("a1")
			h.startNow("a2")
		}},
		{"the_fix_lanes_own_slots", "f1", "f2", hostload.ClassPriority, func(h *harness) {
			h.cfg.Projects[0].MaxParallel = 1
			first := ownerTask("a1") // takes the one ordinary slot
			first.Priority = model.PriorityHigh
			h.addTask(first)
			h.laneTask("f1")
			h.laneTask("f2")
		}},
		{"the_lane_of_a_paused_project", "f1", "f2", hostload.ClassPriority, func(h *harness) {
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.RequestPause(ctx, projAlpha)
				return err
			})
			h.addTask(ownerTask("a1")) // its start consumes the request, so the project is paused
			h.laneTask("f1")
			h.laneTask("f2")
		}},
	} {
		t.Run("LD-1_"+tc.name, func(t *testing.T) {
			pl := &fakePlacer{answer: refusing(tc.held)}
			h := placeHarness(t, testConfig(), pl)
			tc.setup(h)
			h.start()
			h.until(h.runIn(RunID(tc.next, 1), model.RunWorking))
			h.quiet()
			if runs, picks := len(h.runs(tc.held)), h.pk.calls(); runs != 0 || picks != 0 {
				t.Errorf("%s has %d runs and %d picks, want none: it has no host", tc.held, runs, picks)
			}
			if got := h.task(tc.held); got.State != model.TaskQueued || got.Host != "" {
				t.Errorf("%s is %s on host %q, want queued without a host", tc.held, got.State, got.Host)
			}
			asks := pl.asked(tc.held)
			if len(asks) == 0 || asks[0].Class != tc.class {
				t.Errorf("questions about %s = %v, want class %s", tc.held, asks, tc.class)
			}
		})
	}

	t.Run("LD-1_the_fix_task_of_a_ci_hold", func(t *testing.T) {
		pl := &fakePlacer{answer: refusing("f9")}
		h := placeHarness(t, testConfig(), pl)
		h.setHold(model.HoldCI, "f9")
		h.addTask(ownerTask("f9"))
		h.start()
		h.quiet()
		var ok bool
		var err error
		h.onLoop(func(ctx context.Context) { _, ok, err = h.s.holdFixTask(ctx, h.alpha()) })
		if ok || err != nil || len(pl.asked("f9")) == 0 {
			t.Errorf("holdFixTask = %v, %v after %d questions; want no task: it has no host", ok, err, len(pl.asked("f9")))
		}
		pl.mu.Lock()
		pl.answer = nil
		pl.mu.Unlock()
		h.onLoop(func(ctx context.Context) { _, ok, err = h.s.holdFixTask(ctx, h.alpha()) })
		if err != nil {
			t.Fatal(err)
		}
		h.quiet()
		if !ok && len(h.runs("f9")) == 0 {
			t.Error("f9 is not offered once it has a host, so the refusal above shows nothing")
		}
	})
}

// see SCENARIOS LD-1
func TestPlacementClass(t *testing.T) {
	parallel(t)
	t.Run("LD-1_a_high_task_is_a_priority_start", func(t *testing.T) {
		pl := &fakePlacer{}
		h := placeHarness(t, testConfig(), pl)
		task := ownerTask("a1")
		task.Priority = model.PriorityHigh
		h.addTask(task)
		h.start()
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		ask := placeAsk{Task: "a1", Class: hostload.ClassPriority}
		if diff := gocmp.Diff([]placeAsk{ask, ask}, pl.asked("a1")); diff != "" {
			t.Errorf("questions (-want +got):\n%s", diff)
		}
	})
	t.Run("LD-1_a_plan_task_starts_no_run_and_is_not_placed", func(t *testing.T) {
		pl := &fakePlacer{answer: refusing("p1")}
		h := placeHarness(t, testConfig(), pl)
		h.withOwner()
		h.planner = &fakePlanner{res: []plan.Result{{Plan: testPlan("")}}}
		h.start()
		h.addTask(planTask("p1"))
		h.until(h.taskIn("p1", model.TaskNeedsOwner))
		if asks := pl.asked("p1"); len(asks) != 0 {
			t.Errorf("questions = %v, want none", asks)
		}
	})
}

// see SCENARIOS LD-1
func TestPlacementErrors(t *testing.T) {
	parallel(t)
	t.Run("LD-1_an_error_without_a_host_fails_the_step_and_starts_nothing", func(t *testing.T) {
		pl := &fakePlacer{answer: func(int, model.Task, config.Project) (Placement, error) {
			return Placement{}, errUnitPlace
		}}
		h := placeHarness(t, testConfig(), pl)
		h.addTask(ownerTask("a1"))
		h.start()
		h.until(h.logged(errUnitPlace.Error()))
		if log := h.logs.String(); !strings.Contains(log, "place task a1 of project "+projAlpha) {
			t.Errorf("log names neither the task nor the project:\n%s", log)
		}
		if runs := h.runs("a1"); len(runs) != 0 {
			t.Errorf("a1 has %d runs, want none", len(runs))
		}
	})
	t.Run("LD-1_an_error_beside_a_host_is_logged_and_the_start_proceeds", func(t *testing.T) {
		pl := &fakePlacer{answer: func(_ int, _ model.Task, p config.Project) (Placement, error) {
			return Placement{Host: hostName(p)}, errUnitPlace
		}}
		h := placeHarness(t, testConfig(), pl)
		h.addTask(ownerTask("a1"))
		h.start()
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		for line := range strings.Lines(h.logs.String()) {
			if strings.Contains(line, errUnitPlace.Error()) {
				if !strings.Contains(line, "task_id=a1") || !strings.Contains(line, "project="+projAlpha) {
					t.Errorf("log line %q lacks the task_id or the project", line)
				}
				return
			}
		}
		t.Error("the error is not logged")
	})
}

// see SCENARIOS LD-1, LD-14
func TestTheRunStartsOnTheAnswersHost(t *testing.T) {
	parallel(t)
	t.Run("LD-14_the_task_the_run_and_the_worker_are_on_the_placed_host", func(t *testing.T) {
		pl := &fakePlacer{answer: func(int, model.Task, config.Project) (Placement, error) {
			return Placement{Host: hostFar}, nil
		}}
		h, _ := remoteHarness(t, config.WorkerRuntimeHC)
		h.placer, h.far = pl, nil // without h.far the harness leaves alpha on the configured host
		h.cfg.Projects[0].Host = config.HostLocal
		h.start()
		run := h.startOwner("a1")
		if spec, task := h.startSpec(AgentName("a1", 1)).Host, h.task("a1").Host; spec != hostFar || task != hostFar || run.Worker.Host != hostFar {
			t.Errorf("worker on %q, task on %q, run on %q; want %q for all", spec, task, run.Worker.Host, hostFar)
		}
		if got := pl.booked(); len(got) != 1 || got[0].Host != hostFar {
			t.Errorf("booked starts = %v, want one on %s", got, hostFar)
		}
	})
	t.Run("LD-14_the_question_names_the_kept_host_and_an_answer_elsewhere_is_an_error", func(t *testing.T) {
		pl := &fakePlacer{}
		h, _ := remoteHarness(t, config.WorkerRuntimeHC)
		h.placer = pl
		h.start()
		run := h.startOwner("a1")
		pl.mu.Lock()
		pl.answer = func(int, model.Task, config.Project) (Placement, error) {
			return Placement{Host: config.HostLocal}, nil
		}
		pl.mu.Unlock()
		h.requeue(run)
		h.until(h.logged(ErrPlacedElsewhere.Error()))
		asks := pl.asked("a1")
		if got := asks[len(asks)-1].Kept; got != hostFar {
			t.Errorf("kept host in the question = %q, want %q", got, hostFar)
		}
		if runs := h.runs("a1"); len(runs) != 1 {
			t.Errorf("a1 has %d runs, want the first one only", len(runs))
		}
	})
	t.Run("LD-14_a_handover_stays_on_its_host_unasked_and_books_its_start", func(t *testing.T) {
		pl := &fakePlacer{}
		h := placeHarness(t, testConfig(), pl)
		h.start()
		run := h.startOwner("a1")
		asks := len(pl.asked("a1"))
		h.spend(run.ID, model.Budget{BillableTokens: 3_000_000})
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		if got := len(pl.asked("a1")); got != asks {
			t.Errorf("questions = %d after the handover, want %d", got, asks)
		}
		got := pl.booked()
		if len(got) != 2 || got[1].Run != RunID("a1", 2) || got[1].Host != config.HostLocal {
			t.Errorf("booked starts = %v, want the second run on %s too", got, config.HostLocal)
		}
	})
}
