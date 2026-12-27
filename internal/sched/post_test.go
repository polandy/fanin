package sched

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

const (
	// waitingPosts are more posts than a loop that takes one per step gets through in ReloadWait or a gate budget.
	waitingPosts = 40
	// busyStep is what one step of a busy host costs on the clock.
	busyStep = 5 * time.Second
	// postSteps ends a rig whose loop never gets where the test wants it.
	postSteps = 200
)

// postRig runs a scheduler's loop on the test goroutine of a synctest bubble: at every wait of the loop each other
// goroutine is parked, so the posts that wait at that moment are known.
type postRig struct {
	t   *testing.T
	s   *Scheduler
	st  *store.Store
	clk *clock.Manual
	// ctx is the loop's, and the one its posts wait under; cancel ends it.
	ctx    context.Context
	cancel context.CancelFunc
	// steps counts the loop's waits, one after each step; atWait runs at each, before the loop selects.
	steps  int
	atWait func(step int)
	// took is the step each post ran after, by post; the posts run in the order of their number.
	took []int
}

// newPostRig builds a rig from d on a fresh store; run starts its loop.
func newPostRig(t *testing.T, d Deps) *postRig {
	t.Helper()
	clk := clock.NewManual(epoch)
	r := &postRig{t: t, clk: clk, st: storetest.Open(t, clk)}
	if d.Config.Projects == nil {
		d.Config = testConfig()
	}
	d.Store, d.Clock, d.Log = r.st, clk, slog.New(slog.DiscardHandler)
	d.Waiting = func() {
		r.steps++
		if r.steps > postSteps {
			t.Errorf("the loop still runs after %d steps", postSteps)
			r.cancel()
		}
		if r.atWait != nil {
			r.atWait(r.steps)
		}
		synctest.Wait()
	}
	s, err := New(withRequired(t, d))
	if err != nil {
		t.Fatal(err)
	}
	r.s = s
	return r
}

// run runs the loop until it ends and checks that no post is left behind once its ctx ended.
func (r *postRig) run() {
	r.t.Helper()
	ctx, cancel := context.WithCancel(r.t.Context())
	defer cancel()
	r.ctx, r.cancel = ctx, cancel
	if err := r.s.Run(ctx); err != nil {
		r.t.Errorf("Run = %v, want nil", err)
	}
	cancel()
	synctest.Wait()
	if n := r.s.background.Load(); n != 0 {
		r.t.Errorf("background = %d after the loop ended, want 0", n)
	}
}

// park leaves n posts waiting on the loop, one behind the other; fn, when set, runs in each with its number from 1.
func (r *postRig) park(n int, fn func(i int)) {
	for range n {
		go r.s.post(r.ctx, func(context.Context) {
			r.took = append(r.took, r.steps)
			if fn != nil {
				fn(len(r.took))
			}
		})
		synctest.Wait()
	}
}

func TestPostsOfOneTurn(t *testing.T) {
	t.Run("OB-46_every_waiting_post_is_applied_before_the_next_step", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := newPostRig(t, Deps{})
			var order []int
			r.atWait = func(step int) {
				if step != 1 {
					return
				}
				for i := range waitingPosts {
					go r.s.post(r.ctx, func(context.Context) {
						order, r.took = append(order, i), append(r.took, r.steps)
						if len(order) == waitingPosts {
							r.cancel()
						}
					})
					synctest.Wait()
				}
			}
			r.run()
			if len(order) != waitingPosts {
				t.Fatalf("posts applied = %d, want %d", len(order), waitingPosts)
			}
			for i, step := range r.took {
				if step != 1 || order[i] != i {
					t.Fatalf("post %d ran as number %d after step %d, want in order and all after step 1 (steps %v)",
						order[i], i, step, r.took)
				}
			}
		})
	})

	t.Run("OB-46_past_the_bound_the_step_runs_in_between_and_the_rest_follow", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const rest = 10
			beats := 0
			r := newPostRig(t, Deps{Beat: func() { beats++ }})
			r.atWait = func(step int) {
				if step == 1 {
					r.park(2*PostsPerTurn+rest, func(i int) {
						if i == 2*PostsPerTurn+rest {
							r.cancel()
						}
					})
				}
			}
			r.run()
			perStep := map[int]int{}
			for _, step := range r.took {
				perStep[step]++
			}
			if diff := cmp.Diff(map[int]int{1: PostsPerTurn, 2: PostsPerTurn, 3: rest}, perStep); diff != "" {
				t.Errorf("posts per step (-want +got):\n%s", diff)
			}
			if want := len(r.took) + r.steps; beats != want {
				t.Errorf("WD-12: beats = %d, want one per post and per step, %d", beats, want)
			}
		})
	})

	t.Run("OB-46_a_turn_woken_by_something_else_takes_the_posts_too", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := newPostRig(t, Deps{})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			r.ctx = ctx
			r.park(waitingPosts, nil)
			r.s.takePosts(ctx, nil)
			if len(r.took) != waitingPosts {
				t.Errorf("posts applied = %d, want all %d", len(r.took), waitingPosts)
			}
		})
	})
}

// see SCENARIOS CR-17
func TestReloadBehindWaitingPosts(t *testing.T) {
	t.Run("CR-17_a_reload_behind_a_full_line_of_posts_is_taken", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := newPostRig(t, Deps{})
			next := testConfig()
			next.Projects[0].MaxParallel = 7
			res := make(chan error, 1)
			r.atWait = func(step int) {
				if step == 1 {
					r.park(waitingPosts, nil)
					go func() { res <- r.s.Reconfigure(t.Context(), next) }()
					return
				}
				r.clk.Advance(busyStep)
				synctest.Wait()
				if len(res) == 1 {
					r.cancel()
				}
			}
			r.run()
			if err := <-res; err != nil {
				t.Fatalf("Reconfigure = %v, want the config taken", err)
			}
			if p, _ := r.s.project(projAlpha); p.MaxParallel != 7 {
				t.Errorf("max_parallel = %d, want the new config's 7", p.MaxParallel)
			}
		})
	})

	t.Run("CR-17_a_project_whose_task_ended_in_the_same_turn_leaves_nothing_behind", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.start()
		run := h.startOwner("a1")
		cfg := testConfig()
		cfg.Projects = cfg.Projects[1:]
		h.onLoop(func(ctx context.Context) {
			if err := h.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				if err := tx.SetRunState(ctx, run.ID, model.RunCanceled, "test"); err != nil {
					return err
				}
				return tx.SetTaskState(ctx, "a1", model.TaskCanceled, "test")
			}); err != nil {
				t.Error(err)
			}
			if err := h.s.reconfigure(ctx, cfg); err != nil {
				t.Errorf("reconfigure = %v, want the idle project to leave", err)
			}
		})
		if h.scheduled(projAlpha) {
			t.Fatal("alpha is still scheduled")
		}
		watched := 0
		h.onLoop(func(context.Context) { watched = len(h.s.watched) })
		if watched != 0 {
			t.Errorf("watched runs = %d, want the ended run's observer stopped", watched)
		}
		if left := h.timers("a1"); len(left) != 0 {
			t.Errorf("armed timers = %v, want none of the ended task", left)
		}
	})
}

// see SCENARIOS WD-44
func TestReportedRunBehindWaitingPosts(t *testing.T) {
	t.Run("WD-44_a_reported_run_reaches_its_gate_before_its_budget", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			cfg := testConfig()
			cfg.Projects[0].Budgets.State = testStateBudgets
			r := newPostRig(t, Deps{Config: cfg, Gates: &fakeGates{forge: &fakeForge{prs: []forge.PR{greenPR()}}}})
			run := RunID(budgetTask, 1)
			tx := func(fn func(ctx context.Context, tx *store.Tx) error) {
				if err := r.st.Transition(t.Context(), fn); err != nil {
					t.Fatal(err)
				}
			}
			task := ownerTask(budgetTask)
			task.Project, task.Shape = projAlpha, model.ShapePR
			tx(func(ctx context.Context, tx *store.Tx) error {
				return errors.Join(tx.CreateTask(ctx, task),
					tx.SetTaskState(ctx, budgetTask, model.TaskRunning, "test"),
					tx.CreateRun(ctx, model.Run{ID: run, TaskID: budgetTask, Number: 1, Slot: 1, Token: "t",
						Worker: model.Worker{Agent: AgentName(budgetTask, 1), Pane: "%1"}}),
					tx.SetRunState(ctx, run, model.RunWorking, ""))
			})
			gated := func() bool {
				got, err := r.st.Task(t.Context(), budgetTask)
				if err != nil {
					t.Fatal(err)
				}
				return got.State != model.TaskRunning
			}
			var reported time.Time
			r.atWait = func(step int) {
				if step == 1 {
					r.park(waitingPosts, nil)
					tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetRunResult(ctx, run, donePR) })
					reported = r.clk.Now()
					return
				}
				r.clk.Advance(busyStep)
				if gated() {
					r.cancel()
				}
			}
			r.run()
			if took := r.clk.Now().Sub(reported); took >= testStateBudgets.Reported.Std() {
				t.Errorf("the gate started %s after the report, want it within the %s budget", took,
					testStateBudgets.Reported.Std())
			}
			evs, err := r.st.TaskEventsOfType(t.Context(), budgetTask, model.EventBudgetExceeded)
			if err != nil {
				t.Fatal(err)
			}
			if len(evs) != 0 {
				t.Errorf("budget_exceeded = %v, want none", evs)
			}
		})
	})
}

// see SCENARIOS OB-46
func TestPostsAndTheEndOfTheLoop(t *testing.T) {
	const last = 3
	t.Run("OB-46_no_post_runs_once_ctx_ended", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := newPostRig(t, Deps{})
			r.atWait = func(step int) {
				if step == 1 {
					r.park(waitingPosts, func(i int) {
						if i == last {
							r.cancel()
						}
					})
				}
			}
			r.run()
			if len(r.took) != last {
				t.Errorf("posts applied = %d, want none after post %d ended ctx", len(r.took), last)
			}
		})
	})

	t.Run("OB-46_RP-17_a_stop_ends_the_line_and_the_idle_loop", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			sw := drain.New()
			r := newPostRig(t, Deps{Drain: sw})
			r.atWait = func(step int) {
				if step == 1 {
					r.park(waitingPosts, func(i int) {
						if i == last {
							sw.Stop()
						}
					})
				}
			}
			r.run()
			if len(r.took) != last {
				t.Errorf("posts applied = %d, want none after post %d asked for the stop", len(r.took), last)
			}
		})
	})

	t.Run("OB-46_RP-16_a_drain_begins_before_the_next_post_and_the_rest_follow", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			sw := drain.New()
			r := newPostRig(t, Deps{Drain: sw})
			begun := map[int]bool{}
			r.atWait = func(step int) {
				if step == 1 {
					r.park(waitingPosts, func(i int) {
						begun[i] = r.s.drainStart == nil
						switch i {
						case last:
							sw.Start()
						case waitingPosts:
							r.cancel()
						}
					})
				}
			}
			r.run()
			if len(r.took) != waitingPosts {
				t.Fatalf("posts applied = %d, want all %d", len(r.took), waitingPosts)
			}
			if begun[last] || !begun[last+1] {
				t.Errorf("drain begun at post %d = %t, at post %d = %t; want it begun between them", last, begun[last],
					last+1, begun[last+1])
			}
		})
	})
}
