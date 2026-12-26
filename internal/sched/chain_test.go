package sched

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// chainStep is one step of a scenario chain; it returns once the loop settled in the state the step leads to.
type chainStep func(r *mergeRig, svc *owner.Service)

// chainEnd is what a chain leaves in the store and the forge.
type chainEnd struct {
	Tasks     map[model.TaskID]model.TaskState
	Runs      map[model.RunID]model.RunState
	Questions []model.QuestionKind
	Merges    []string
}

func addOwner(id model.TaskID, after ...model.TaskID) chainStep {
	return func(r *mergeRig, _ *owner.Service) {
		task := ownerTask(id)
		task.After = after
		r.addTask(task)
		if len(after) == 0 {
			r.until(r.runIn(RunID(id, 1), model.RunWorking))
		}
	}
}

func addAnalysis(id model.TaskID) chainStep {
	return func(r *mergeRig, _ *owner.Service) { r.startAnalysis(id) }
}

// reportAs reports res for the n-th run of task id once it works, and waits until the loop took it.
func reportAs(id model.TaskID, n int, res model.Result) chainStep {
	return func(r *mergeRig, _ *owner.Service) {
		r.until(r.runIn(RunID(id, n), model.RunWorking))
		r.report(r.run(RunID(id, n)), res)
		r.until(func() bool { return r.run(RunID(id, n)).State != model.RunWorking })
	}
}

func untilTask(id model.TaskID, state model.TaskState) chainStep {
	return func(r *mergeRig, _ *owner.Service) { r.until(r.taskIn(id, state)) }
}

func untilRun(id model.RunID, states ...model.RunState) chainStep {
	return func(r *mergeRig, _ *owner.Service) { r.until(r.runIn(id, states...)) }
}

func goFor(id model.TaskID) chainStep {
	return func(r *mergeRig, _ *owner.Service) { r.goMerge(id) }
}

// prIs makes pr what every later forge read returns: the PR's state, not a count of reads, which a restart changes.
func prIs(pr forge.PR) chainStep {
	return func(r *mergeRig, _ *owner.Service) {
		r.f.mu.Lock()
		defer r.f.mu.Unlock()
		r.f.prs, r.f.reads = []forge.PR{pr}, 0
	}
}

func cancelTask(id model.TaskID) chainStep {
	return func(r *mergeRig, svc *owner.Service) {
		if err := svc.Cancel(r.t.Context(), id, "", "not now"); err != nil {
			r.t.Fatal(err)
		}
	}
}

// then runs the steps one after the other as one step, so no restart falls between them.
func then(steps ...chainStep) chainStep {
	return func(r *mergeRig, svc *owner.Service) {
		for _, step := range steps {
			step(r, svc)
		}
	}
}

// tick advances the clock by d, so the timers due by then fire.
func tick(d time.Duration) chainStep {
	return func(r *mergeRig, _ *owner.Service) { r.advance(d) }
}

// untilEvents waits until task id has n events of type typ.
func untilEvents(id model.TaskID, typ model.EventType, n int) chainStep {
	return func(r *mergeRig, _ *owner.Service) { r.until(func() bool { return len(r.events(id, typ)) >= n }) }
}

// holdMerges sets a merge hold on the project.
func holdMerges(r *mergeRig, _ *owner.Service) {
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldMerge, Reason: "deploy"})
		return err
	})
}

// liftHolds lifts every hold of the project as the owner.
func liftHolds(r *mergeRig, svc *owner.Service) {
	for _, h := range r.holds() {
		if err := svc.LiftHold(r.t.Context(), h.ID); err != nil {
			r.t.Fatal(err)
		}
	}
}

// resumeRun answers task id's stuck question with resume and waits until run n works.
func resumeRun(id model.TaskID, n int) chainStep {
	return func(r *mergeRig, svc *owner.Service) {
		answer(r.t, svc, id, r.stuckQuestion(id), "1")
		r.until(r.runIn(RunID(id, n), model.RunWorking))
	}
}

// chain is a scenario chain: the forge's PRs, a change of the config and the rig, and its steps.
type chain struct {
	name  string
	prs   []forge.PR
	cfg   func(*config.Config)
	rig   func(*mergeRig)
	steps []chainStep
}

// runChain runs c on a fresh rig, with a restart on the same store after each step if restart is set.
func runChain(t *testing.T, c chain, restart bool) chainEnd {
	t.Helper()
	cfg := mergeConfig()
	if c.cfg != nil {
		c.cfg(&cfg)
	}
	r := prRig(t, cfg, c.prs...)
	if c.rig != nil {
		c.rig(r)
	}
	steps := c.steps
	svc := r.withOwner()
	r.start()
	for _, step := range steps {
		step(r, svc)
		r.noBackground() // a PR head read holds no lease, so calm alone misses it
		r.until(func() bool { return r.noSpawn() && r.calm() })
		if restart {
			r.stop()
			r.reopen()
			svc = r.withOwner()
			r.start()
		}
	}
	r.quiet()
	end := chainEnd{Tasks: map[model.TaskID]model.TaskState{}, Runs: map[model.RunID]model.RunState{},
		Merges: r.log.all()}
	tasks, err := r.st.ProjectTasks(t.Context(), projAlpha)
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range tasks {
		end.Tasks[task.ID] = task.State
		for _, run := range r.runs(task.ID) {
			end.Runs[run.ID] = run.State
		}
	}
	for _, q := range r.openQuestions() {
		end.Questions = append(end.Questions, q.Kind)
	}
	return end
}

// noSpawn reports whether no run is starting: a stop inside a spawn keeps its slot for the owner (SP-11).
func (r *mergeRig) noSpawn() bool {
	r.t.Helper()
	tasks, err := r.st.ProjectTasks(r.t.Context(), projAlpha)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, task := range tasks {
		for _, run := range r.runs(task.ID) {
			if run.State == model.RunStarting {
				return false
			}
		}
	}
	return true
}

// see SCENARIOS SP-18, WD-8
func TestChainRestart(t *testing.T) {
	parallel(t)
	blocked := model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: "the repo is not readable"}
	chains := []chain{
		{name: "SP-18_a_green_PR_merges",
			steps: []chainStep{addOwner("a1"), reportAs("a1", 1, donePR), untilTask("a1", model.TaskDone)}},
		{name: "SP-18_a_red_review_is_fixed_and_merges", prs: []forge.PR{reviewRedPR()},
			steps: []chainStep{addOwner("a1"), reportAs("a1", 1, donePR), untilRun(RunID("a1", 1), model.RunWorking),
				prIs(greenPR()), reportAs("a1", 1, donePR), untilTask("a1", model.TaskDone)}},
		{name: "SP-18_a_dependent_task_starts_after_its_dependency_merged",
			steps: []chainStep{addOwner("a1"), addOwner("a2", "a1"), reportAs("a1", 1, donePR),
				untilRun(RunID("a2", 1), model.RunWorking), reportAs("a2", 1, donePR), untilTask("a2", model.TaskDone)}},
		{name: "SP-18_an_analysis_merges_on_the_go",
			steps: []chainStep{addAnalysis("a1"), reportAs("a1", 1, donePR), untilTask("a1", model.TaskGating),
				goFor("a1"), untilTask("a1", model.TaskDone)}},
		{name: "SP-18_a_blocked_analysis_asks_the_owner_and_is_resumed",
			steps: []chainStep{addAnalysis("a1"), reportAs("a1", 1, blocked), untilTask("a1", model.TaskNeedsOwner),
				resumeRun("a1", 2), reportAs("a1", 2, donePR),
				untilTask("a1", model.TaskGating)}},
		{name: "SP-18_a_cancelled_task_ends_its_run",
			steps: []chainStep{addOwner("a1"), cancelTask("a1"), untilTask("a1", model.TaskCanceled)}},
		{name: "SP-18_a_pending_gate_waits_on_and_merges_once_green", prs: []forge.PR{pendingPR()},
			cfg: func(cfg *config.Config) { cfg.Projects[0].Gate = gateConfig().Projects[0].Gate },
			steps: []chainStep{addOwner("a1"), reportAs("a1", 1, donePR), tick(gate.WatchInterval),
				tick(gate.WatchInterval), prIs(greenPR()), tick(gate.WatchInterval), untilTask("a1", model.TaskDone)}},
		{name: "SP-18_a_held_merge_stays_held_and_merges_once_on_the_lift",
			steps: []chainStep{holdMerges, addOwner("a1"),
				then(reportAs("a1", 1, donePR), untilEvents("a1", model.EventMergeHeld, 1)), tick(time.Minute),
				liftHolds, untilTask("a1", model.TaskDone)}},
		{name: "SP-18_a_capped_review_goes_to_the_owner_on_the_third_failure", prs: []forge.PR{noReviewPR(headFirst)},
			rig: func(r *mergeRig) {
				r.reviewer = &fakeReviewer{f: r.f, errs: []error{errReview, errReview, errReview}}
			},
			steps: []chainStep{addOwner("a1"),
				then(reportAs("a1", 1, donePR), untilEvents("a1", model.EventReviewFailed, 1)),
				then(tick(gate.RetryInterval), untilEvents("a1", model.EventReviewFailed, 2)),
				then(tick(gate.RetryInterval), untilEvents("a1", model.EventReviewFailed, 3)),
				tick(gate.RetryInterval)}},
	}
	for _, c := range chains {
		t.Run(c.name, func(t *testing.T) {
			want := runChain(t, c, false)
			got := runChain(t, c, true)
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("end state with a restart after each step (-uninterrupted +restarted):\n%s", diff)
			}
		})
	}
}

// see SCENARIOS SP-18
func TestSettled(t *testing.T) {
	parallel(t)
	t.Run("SP-18_not_settled_between_the_gate_lease_and_the_merge_lease", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		var mu sync.Mutex
		var seen []bool
		r.logs.on = func(line string) {
			if strings.Contains(line, "sched: gate verdict") {
				calm := r.calm()
				mu.Lock()
				seen = append(seen, calm)
				mu.Unlock()
			}
		}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		mu.Lock()
		defer mu.Unlock()
		if diff := cmp.Diff([]bool{false}, seen); diff != "" {
			t.Errorf("calm while the loop applies the gate verdict and starts the merge (-want +got):\n%s", diff)
		}
	})
}
