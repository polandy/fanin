package sched

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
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

func cancelTask(id model.TaskID) chainStep {
	return func(r *mergeRig, svc *owner.Service) {
		if err := svc.Cancel(r.t.Context(), id, "not now"); err != nil {
			r.t.Fatal(err)
		}
	}
}

// answerStuck answers task id's stuck question with raw.
func answerStuck(id model.TaskID, raw string) chainStep {
	return func(r *mergeRig, svc *owner.Service) { answer(r.t, svc, id, r.stuckQuestion(id), raw) }
}

// runChain runs steps on a fresh rig, restarting the scheduler on the same store after each step when restart is
// set, and returns the end state.
func runChain(t *testing.T, prs []forge.PR, steps []chainStep, restart bool) chainEnd {
	t.Helper()
	r := prRig(t, mergeConfig(), prs...)
	svc := r.withOwner()
	r.start()
	for _, step := range steps {
		step(r, svc)
		r.quiet()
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

// see SCENARIOS SP-18, WD-8
func TestChainRestart(t *testing.T) {
	blocked := model.Result{Kind: model.ResultBlocked, Text: "no access to the repo"}
	chains := []struct {
		name  string
		prs   []forge.PR
		steps []chainStep
	}{
		{name: "SP-18_a_green_PR_merges",
			steps: []chainStep{addOwner("a1"), reportAs("a1", 1, donePR), untilTask("a1", model.TaskDone)}},
		{name: "SP-18_a_red_review_is_fixed_and_merges", prs: []forge.PR{reviewRedPR(), greenPR()},
			steps: []chainStep{addOwner("a1"), reportAs("a1", 1, donePR), untilRun(RunID("a1", 1), model.RunWorking),
				reportAs("a1", 1, donePR), untilTask("a1", model.TaskDone)}},
		{name: "SP-18_a_dependent_task_starts_after_its_dependency_merged",
			steps: []chainStep{addOwner("a1"), addOwner("a2", "a1"), reportAs("a1", 1, donePR),
				untilRun(RunID("a2", 1), model.RunWorking), reportAs("a2", 1, donePR), untilTask("a2", model.TaskDone)}},
		{name: "SP-18_an_analysis_merges_on_the_go",
			steps: []chainStep{addAnalysis("a1"), reportAs("a1", 1, donePR), untilTask("a1", model.TaskGating),
				goFor("a1"), untilTask("a1", model.TaskDone)}},
		{name: "SP-18_a_blocked_analysis_asks_the_owner_and_is_resumed",
			steps: []chainStep{addAnalysis("a1"), reportAs("a1", 1, blocked), untilTask("a1", model.TaskNeedsOwner),
				answerStuck("a1", "1"), untilRun(RunID("a1", 2), model.RunWorking), reportAs("a1", 2, donePR),
				untilTask("a1", model.TaskGating)}},
		{name: "SP-18_a_cancelled_task_ends_its_run",
			steps: []chainStep{addOwner("a1"), cancelTask("a1"), untilTask("a1", model.TaskCanceled)}},
	}
	for _, c := range chains {
		t.Run(c.name, func(t *testing.T) {
			want := runChain(t, c.prs, c.steps, false)
			got := runChain(t, c.prs, c.steps, true)
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("end state with a restart after each step (-uninterrupted +restarted):\n%s", diff)
			}
		})
	}
}
