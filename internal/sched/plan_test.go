package sched

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/plan"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/store"
)

const (
	planGoal                  = "add a plan shape"
	planSchemaID model.TaskID = "p1-schema"
	planSchedID  model.TaskID = "p1-sched"
)

var errPlannerDown = errors.New("planner down")

// fakePlanner answers each Plan call with the next result of its queue; the last one repeats.
type fakePlanner struct {
	mu   sync.Mutex
	reqs []plan.Request
	res  []plan.Result
	err  error
	// during, when set, runs inside Plan.
	during func()
}

func (f *fakePlanner) Plan(_ context.Context, req plan.Request) (plan.Result, error) {
	offLoop("Planner.Plan")
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	res, err, during := plan.Result{}, f.err, f.during
	if len(f.res) > 0 {
		res = f.res[0]
		if len(f.res) > 1 {
			f.res = f.res[1:]
		}
	}
	f.mu.Unlock()
	if during != nil {
		during()
	}
	return res, err
}

func (f *fakePlanner) requests() []plan.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]plan.Request(nil), f.reqs...)
}

func testPlan(model string) plan.Plan {
	return plan.Plan{Mode: plan.ModeOptions, Summary: "two steps",
		Approaches: []plan.Approach{{Name: "a", Summary: "first"}, {Name: "b", Summary: "second"}},
		Tasks: []plan.Task{
			{Key: "schema", Title: "plan schema", Prompt: "write the schema", Model: model,
				AllowedPaths: []string{"internal/plan/**"}, Checks: []string{"make ci"}},
			{Key: "sched", Title: "plan in sched", Prompt: "wire it", AllowedPaths: []string{"internal/sched/**"},
				Checks: []string{"go test ./internal/sched"}, After: []string{"schema"}},
		}}
}

func planTask(id model.TaskID) model.Task {
	return model.Task{ID: id, Project: projAlpha, Title: planGoal, Prompt: planGoal, Shape: model.ShapePlan,
		OwnerTask: true}
}

// planHarness is a started harness with the real owner channel and pl as the planner.
func planHarness(t *testing.T, pl *fakePlanner) (*harness, *owner.Service) {
	t.Helper()
	h := newHarness(t, testConfig())
	svc := h.withOwner()
	if pl != nil {
		h.planner = pl
	}
	h.start()
	return h, svc
}

func (h *harness) answerPlan(svc *owner.Service, id model.TaskID, raw string) {
	h.t.Helper()
	if _, err := svc.Answer(h.t.Context(), id, raw, owner.Ref{}); err != nil {
		h.t.Fatal(err)
	}
}

func TestPlanAsked(t *testing.T) {
	parallel(t)
	t.Run("PL-3_the_plan_run_reads_the_repo_and_the_owner_gets_a_plan_question", func(t *testing.T) {
		pl := &fakePlanner{res: []plan.Result{{Plan: testPlan(""), Usage: headless.Usage{Input: 3, Output: 4}}}}
		h, _ := planHarness(t, pl)
		h.addTask(planTask("p1"))
		h.until(h.taskIn("p1", model.TaskNeedsOwner))

		want := []plan.Request{{Project: projAlpha, Dir: pathAlpha, Base: baseMain, Model: modelSonnet, Text: planGoal}}
		if diff := cmp.Diff(want, pl.requests()); diff != "" {
			t.Errorf("plan requests (-want +got):\n%s", diff)
		}
		qs := h.openQuestions()
		if len(qs) != 1 || qs[0].Kind != model.QuestionPlan || !qs[0].AllowText {
			t.Fatalf("open questions = %+v, want one plan question that takes text", qs)
		}
		labels := []string{qs[0].Options[0].Label, qs[0].Options[1].Label}
		if diff := cmp.Diff([]string{PlanApprove, PlanDrop}, labels); diff != "" {
			t.Errorf("options (-want +got):\n%s", diff)
		}
		if !strings.Contains(qs[0].Question, "Plan revision 1 of task p1") || len(h.runs("p1")) != 0 {
			t.Errorf("question = %q with %d runs, want revision 1 and no worker run", qs[0].Question, len(h.runs("p1")))
		}
		latest, err := h.st.LatestPlan(t.Context(), "p1")
		if err != nil || latest.Revision != 1 || latest.QuestionID != qs[0].ID {
			t.Errorf("latest plan = %+v, %v; want revision 1 bound to question %s", latest, err, qs[0].ID)
		}
		if got := h.usage("p1"); len(got) != 1 || got[0].Label != planUsageWhat || got[0].Tokens().Total() != 7 {
			t.Errorf("token_usage telemetry = %+v, want one plan usage of 7 tokens", got)
		}
	})
}

func TestPlanRepaired(t *testing.T) {
	parallel(t)
	t.Run("PL-8_a_repaired_scope_path_is_an_event_on_the_plan_task", func(t *testing.T) {
		res := plan.Result{Plan: testPlan(""), Repairs: []plan.Repair{{Task: "schema", From: "docs/a.md", To: "docs/a-b.md"}}}
		h, _ := planHarness(t, &fakePlanner{res: []plan.Result{res}})
		h.addTask(planTask("p1"))
		h.until(h.taskIn("p1", model.TaskNeedsOwner))

		evs := h.events("p1", model.EventPlanPathRepaired)
		if len(evs) != 1 || !strings.Contains(evs[0], "docs/a.md") || !strings.Contains(evs[0], "docs/a-b.md") ||
			!strings.Contains(evs[0], "schema") {
			t.Errorf("plan_path_repaired events = %q, want one naming task, old and new path", evs)
		}
	})
}

func TestPlanApproved(t *testing.T) {
	parallel(t)
	t.Run("PL-4_approve_queues_the_revisions_tasks_with_scope_checks_and_order", func(t *testing.T) {
		h, svc := planHarness(t, &fakePlanner{res: []plan.Result{{Plan: testPlan(modelOpus)}}})
		h.addTask(planTask("p1"))
		h.until(h.taskIn("p1", model.TaskNeedsOwner))
		h.answerPlan(svc, "p1", PlanApprove)
		h.until(h.taskIn("p1", model.TaskDone))

		if got, want := h.lastDetail("p1"), "plan revision 1 approved: queued 2 tasks"; got != want {
			t.Errorf("plan task detail = %q, want %q", got, want)
		}
		first, second := h.task(planSchemaID), h.task(planSchedID)
		if !first.OwnerTask || first.OwnerModel != modelOpus || first.Shape != model.ShapePR {
			t.Errorf("first task = %+v, want an owner PR task on %s", first, modelOpus)
		}
		if !strings.Contains(first.Prompt, "write the schema") || !strings.Contains(first.Prompt, "- make ci") {
			t.Errorf("first prompt = %q, want the plan prompt and its checks", first.Prompt)
		}
		if diff := cmp.Diff([]string{"internal/plan/**"}, first.AllowedPaths); diff != "" {
			t.Errorf("first allowed_paths (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]model.TaskID{planSchemaID}, second.After); diff != "" {
			t.Errorf("second after (-want +got):\n%s", diff)
		}
	})

	t.Run("CH-6_a_high_plan_queues_high_tasks", func(t *testing.T) {
		h, svc := planHarness(t, &fakePlanner{res: []plan.Result{{Plan: testPlan(modelOpus)}}})
		h.addTask(highTask(planTask("p1")))
		h.until(h.taskIn("p1", model.TaskNeedsOwner))
		h.answerPlan(svc, "p1", PlanApprove)
		h.until(h.taskIn("p1", model.TaskDone))
		for _, id := range []model.TaskID{planSchemaID, planSchedID} {
			if got := h.task(id).Priority; got != model.PriorityHigh {
				t.Errorf("%s priority = %q, want the plan's %q", id, got, model.PriorityHigh)
			}
		}
	})

	t.Run("PL-4_approve_with_a_taken_task_id_queues_nothing_and_fails_the_plan", func(t *testing.T) {
		h, svc := planHarness(t, &fakePlanner{res: []plan.Result{{Plan: testPlan("")}}})
		h.addTask(model.Task{ID: planSchedID, Title: "taken", Prompt: "taken", OwnerTask: true, State: model.TaskDone})
		h.addTask(planTask("p1"))
		h.until(h.taskIn("p1", model.TaskNeedsOwner))
		h.answerPlan(svc, "p1", PlanApprove)
		h.until(h.taskIn("p1", model.TaskFailed))

		if got := h.lastDetail("p1"); !strings.HasPrefix(got, PlanFailedDetail) || !strings.Contains(got, string(planSchedID)) {
			t.Errorf("plan task detail = %q, want a plan failure naming p1-sched", got)
		}
		if _, err := h.st.Task(t.Context(), planSchemaID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("p1-schema = %v, want ErrNotFound: an approval queues all or nothing", err)
		}
	})
}

func TestPlanDropped(t *testing.T) {
	parallel(t)
	t.Run("PL-4_drop_ends_the_plan_and_queues_nothing", func(t *testing.T) {
		h, svc := planHarness(t, &fakePlanner{res: []plan.Result{{Plan: testPlan("")}}})
		h.addTask(planTask("p1"))
		h.until(h.taskIn("p1", model.TaskNeedsOwner))
		h.answerPlan(svc, "p1", "2")
		h.until(h.taskIn("p1", model.TaskDone))

		if got, want := h.lastDetail("p1"), "plan revision 1 dropped by the owner"; got != want {
			t.Errorf("plan task detail = %q, want %q", got, want)
		}
		if _, err := h.st.Task(t.Context(), planSchemaID); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("p1-schema = %v, want ErrNotFound", err)
		}
	})
}

func TestPlanRevised(t *testing.T) {
	parallel(t)
	t.Run("PL-4_a_text_answer_reruns_the_planner_with_the_feedback_as_revision_2", func(t *testing.T) {
		second := testPlan("")
		second.Summary = "one step"
		second.Tasks = second.Tasks[:1]
		pl := &fakePlanner{res: []plan.Result{{Plan: testPlan("")}, {Plan: second}}}
		h, svc := planHarness(t, pl)
		h.addTask(planTask("p1"))
		h.until(h.taskIn("p1", model.TaskNeedsOwner))
		first, err := h.st.LatestPlan(t.Context(), "p1")
		if err != nil {
			t.Fatal(err)
		}
		h.answerPlan(svc, "p1", "merge the two steps")
		h.until(func() bool {
			latest, err := h.st.LatestPlan(t.Context(), "p1")
			return err == nil && latest.Revision == 2 && h.task("p1").State == model.TaskNeedsOwner
		})

		reqs := pl.requests()
		if len(reqs) != 2 || reqs[1].Feedback != "merge the two steps" || reqs[1].Previous != first.JSON {
			t.Fatalf("plan requests = %+v, want a second run with the feedback and revision 1", reqs)
		}
		latest, err := h.st.LatestPlan(t.Context(), "p1")
		if err != nil || latest.Feedback != "merge the two steps" {
			t.Errorf("latest plan = %+v, %v; want revision 2 with its feedback", latest, err)
		}
		if qs := h.openQuestions(); len(qs) != 1 || !strings.Contains(qs[0].Question, "Plan revision 2") {
			t.Errorf("open questions = %+v, want the revision 2 question", qs)
		}
	})
}

func TestPlanFailed(t *testing.T) {
	parallel(t)
	t.Run("PL-2_a_failed_plan_run_fails_the_task_and_tells_the_owner", func(t *testing.T) {
		h, _ := planHarness(t, &fakePlanner{err: errPlannerDown})
		h.addTask(planTask("p1"))
		h.until(h.taskIn("p1", model.TaskFailed))
		h.stuckQuestion("p1")
		h.until(func() bool { return len(h.nt.sent()) == 2 })

		if got := h.lastDetail("p1"); !strings.HasPrefix(got, PlanFailedDetail) || !strings.Contains(got, errPlannerDown.Error()) {
			t.Errorf("detail = %q, want a plan failure with the planner's error", got)
		}
		if qs := h.openQuestions(); len(qs) != 1 || qs[0].Kind != model.QuestionStuck {
			t.Errorf("open questions = %+v, want the stuck question only (OA-13)", qs)
		}
	})

	t.Run("AU-1_the_move_into_failed_names_its_cause", func(t *testing.T) {
		h, _ := planHarness(t, &fakePlanner{err: errPlannerDown})
		h.addTask(planTask("p1"))
		h.until(h.taskIn("p1", model.TaskFailed))

		events, err := h.st.Events(t.Context(), "p1")
		if err != nil {
			t.Fatal(err)
		}
		var causes []model.StopCause
		for _, ev := range events {
			if c, ok, err := model.StopCauseOf(ev.Attrs); ev.Type == model.EventTaskState && (ok || err != nil) {
				causes = append(causes, c)
			}
		}
		if diff := cmp.Diff([]model.StopCause{model.StopOther}, causes); diff != "" {
			t.Errorf("recorded stop causes (-want +got):\n%s", diff)
		}
	})

	t.Run("PL-2_a_plan_task_the_config_refuses_fails_before_the_owner_sees_it", func(t *testing.T) {
		h, _ := planHarness(t, &fakePlanner{res: []plan.Result{{Plan: testPlan("gpt")}}})
		h.addTask(planTask("p1"))
		h.until(h.taskIn("p1", model.TaskFailed))

		if got := h.lastDetail("p1"); !strings.Contains(got, `plan task "schema"`) {
			t.Errorf("detail = %q, want the refused plan task named", got)
		}
		h.stuckQuestion("p1")
		if qs := h.openQuestions(); len(qs) != 1 || qs[0].Kind != model.QuestionStuck {
			t.Errorf("open questions = %+v, want the stuck question only (OA-13)", qs)
		}
	})

	t.Run("PL-2_a_plan_task_on_a_model_its_worker_lacks_fails_before_a_run", func(t *testing.T) {
		pl := &fakePlanner{res: []plan.Result{{Plan: testPlan("")}}}
		h, _ := planHarness(t, pl)
		task := planTask("p1")
		task.OwnerModel = "gpt"
		h.addTask(task)
		h.until(h.taskIn("p1", model.TaskFailed))

		if got := h.lastDetail("p1"); !strings.HasPrefix(got, PlanFailedDetail) || len(pl.requests()) != 0 {
			t.Errorf("detail = %q after %d runs, want a plan failure and no run", got, len(pl.requests()))
		}
	})

	t.Run("PL-2_no_planner_fails_closed", func(t *testing.T) {
		h, _ := planHarness(t, nil)
		h.addTask(planTask("p1"))
		h.until(h.taskIn("p1", model.TaskFailed))

		if got := h.lastDetail("p1"); !strings.Contains(got, ErrNoPlanner.Error()) || len(h.runs("p1")) != 0 {
			t.Errorf("detail = %q with %d runs, want %v and no run", got, len(h.runs("p1")), ErrNoPlanner)
		}
	})

	t.Run("PL-3_a_plan_task_canceled_during_its_run_asks_nothing", func(t *testing.T) {
		pl := &fakePlanner{res: []plan.Result{{Plan: testPlan("")}}}
		h, _ := planHarness(t, pl)
		pl.during = func() {
			if err := h.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
				return tx.SetTaskState(ctx, "p1", model.TaskCanceled, "canceled by the owner")
			}); err != nil {
				t.Error(err)
			}
		}
		h.addTask(planTask("p1"))
		h.until(h.logged(planLeftDetail))

		if qs := h.openQuestions(); len(qs) != 0 {
			t.Errorf("open questions = %+v, want none", qs)
		}
		if _, err := h.st.LatestPlan(t.Context(), "p1"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("latest plan = %v, want ErrNotFound", err)
		}
	})
}

func TestPlanRequeued(t *testing.T) {
	parallel(t)
	t.Run("PL-3_a_requeued_plan_task_with_an_open_question_waits_for_it_again", func(t *testing.T) {
		pl := &fakePlanner{res: []plan.Result{{Plan: testPlan("")}}}
		h, _ := planHarness(t, pl)
		h.addTask(planTask("p1"))
		h.until(h.taskIn("p1", model.TaskNeedsOwner))
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "p1", model.TaskQueued, "requeued by hand")
		})
		h.until(func() bool { return strings.HasPrefix(h.lastDetail("p1"), "plan revision 1 waits") })

		if got := h.task("p1").State; got != model.TaskNeedsOwner || len(pl.requests()) != 1 {
			t.Errorf("state = %s after %d plan runs, want needs_owner and no second run", got, len(pl.requests()))
		}
	})

	t.Run("PL-4_an_approved_revision_that_no_longer_decodes_fails_the_plan", func(t *testing.T) {
		h, svc := planHarness(t, &fakePlanner{res: []plan.Result{{Plan: testPlan("")}}})
		h.addTask(planTask("p1"))
		h.until(h.taskIn("p1", model.TaskNeedsOwner))
		latest, err := h.st.LatestPlan(t.Context(), "p1")
		if err != nil {
			t.Fatal(err)
		}
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.AddPlan(ctx, store.Plan{TaskID: "p1", Revision: 2, JSON: `{"mode":"x"}`, QuestionID: latest.QuestionID})
		})
		h.answerPlan(svc, "p1", PlanApprove)
		h.until(h.taskIn("p1", model.TaskFailed))

		if got := h.lastDetail("p1"); !strings.Contains(got, "plan revision 2 not queued") {
			t.Errorf("detail = %q, want revision 2 not queued", got)
		}
	})
}

// extPlan is testPlan whose first task also waits on the existing task ext.
func extPlan(ext string) plan.Plan {
	pl := testPlan("")
	pl.Tasks[0].After = []string{ext}
	return pl
}

func TestPlanExternalAfter(t *testing.T) {
	parallel(t)
	open := model.Task{ID: "x1", Title: "open", Prompt: "open", OwnerTask: true, State: model.TaskBacklog}

	t.Run("PL-7_approve_queues_the_edge_on_an_open_existing_task", func(t *testing.T) {
		h, svc := planHarness(t, &fakePlanner{res: []plan.Result{{Plan: extPlan("x1")}}})
		h.addTask(open)
		h.addTask(planTask("p1"))
		h.until(h.taskIn("p1", model.TaskNeedsOwner))
		if qs := h.openQuestions(); len(qs) != 1 || !strings.Contains(qs[0].Question, "waits on existing tasks: x1") {
			t.Fatalf("open questions = %+v, want the external edge listed", qs)
		}
		h.answerPlan(svc, "p1", PlanApprove)
		h.until(h.taskIn("p1", model.TaskDone))
		if diff := cmp.Diff([]model.TaskID{"x1"}, h.task(planSchemaID).After); diff != "" {
			t.Errorf("p1-schema after (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff([]model.TaskID{planSchemaID}, h.task(planSchedID).After); diff != "" {
			t.Errorf("p1-sched after (-want +got):\n%s", diff)
		}
	})

	t.Run("PL-7_an_edge_on_a_done_task_is_dropped_and_noted", func(t *testing.T) {
		done := model.Task{ID: "x1", Title: "d", Prompt: "d", OwnerTask: true, State: model.TaskDone}
		h, svc := planHarness(t, &fakePlanner{res: []plan.Result{{Plan: extPlan("x1")}}})
		h.addTask(done)
		h.addTask(planTask("p1"))
		h.until(h.taskIn("p1", model.TaskNeedsOwner))
		qs := h.openQuestions()
		if len(qs) != 1 || !strings.Contains(qs[0].Question, `"x1" is done`) {
			t.Fatalf("open questions = %+v, want a note that x1 is done and dropped", qs)
		}
		h.answerPlan(svc, "p1", PlanApprove)
		h.until(h.taskIn("p1", model.TaskDone))
		if got := h.task(planSchemaID).After; len(got) != 0 {
			t.Errorf("p1-schema after = %v, want the done edge dropped", got)
		}
		if diff := cmp.Diff([]model.TaskID{planSchemaID}, h.task(planSchedID).After); diff != "" {
			t.Errorf("p1-sched after (-want +got):\n%s", diff)
		}
	})

	refused := map[string]model.Task{
		"unknown_id": {},
		"other_project": {ID: "x1", Project: projBash, Title: "o", Prompt: "o", OwnerTask: true,
			State: model.TaskBacklog},
		"failed_task":   {ID: "x1", Title: "f", Prompt: "f", OwnerTask: true, State: model.TaskFailed},
		"canceled_task": {ID: "x1", Title: "c", Prompt: "c", OwnerTask: true, State: model.TaskCanceled},
	}
	for name, ext := range refused {
		t.Run("PL-7_"+name+"_fails_the_plan_naming_the_entry", func(t *testing.T) {
			h, _ := planHarness(t, &fakePlanner{res: []plan.Result{{Plan: extPlan("x1")}}})
			if ext.ID != "" {
				h.addTask(ext)
			}
			h.addTask(planTask("p1"))
			h.until(h.taskIn("p1", model.TaskFailed))
			if got := h.lastDetail("p1"); !strings.HasPrefix(got, PlanFailedDetail) || !strings.Contains(got, `"x1"`) {
				t.Errorf("detail = %q, want a plan failure naming x1", got)
			}
			h.stuckQuestion("p1")
		})
	}

	t.Run("PL-7_approve_after_the_external_task_was_canceled_refuses_and_queues_nothing", func(t *testing.T) {
		h, svc := planHarness(t, &fakePlanner{res: []plan.Result{{Plan: extPlan("x1")}}})
		h.addTask(open)
		h.addTask(planTask("p1"))
		h.until(h.taskIn("p1", model.TaskNeedsOwner))
		h.cancelTask("x1")
		h.answerPlan(svc, "p1", PlanApprove)
		h.until(h.taskIn("p1", model.TaskFailed))

		if got := h.lastDetail("p1"); !strings.Contains(got, `"x1"`) || !strings.Contains(got, string(model.TaskCanceled)) {
			t.Errorf("detail = %q, want the canceled entry x1 named", got)
		}
		for _, id := range []model.TaskID{planSchemaID, planSchedID} {
			if _, err := h.st.Task(t.Context(), id); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("%s = %v, want ErrNotFound: nothing queued halfway", id, err)
			}
		}
	})
}

var errPlanTerminated = errors.New("plan run exited with code 143")

// see SCENARIOS PL-6
func TestPlanStopRequeues(t *testing.T) {
	parallel(t)
	stopRun := func(h *harness, pl *fakePlanner) {
		pl.err = errPlanTerminated
		pl.during = func() { h.drainSw.Stop() }
	}

	t.Run("PL-6_a_stop_during_a_plan_run_requeues_the_task_and_asks_nothing", func(t *testing.T) {
		pl := &fakePlanner{}
		h := newHarness(t, testConfig())
		h.drainSw = drain.New()
		h.withOwner()
		h.planner = pl
		stopRun(h, pl)
		h.start()
		h.addTask(planTask("p1"))
		if err := h.loopEnded(); err != nil {
			t.Fatalf("Run after the stop = %v, want nil", err)
		}

		if got := h.task("p1").State; got != model.TaskQueued {
			t.Errorf("state = %s, want queued", got)
		}
		if qs := h.openQuestions(); len(qs) != 0 {
			t.Errorf("open questions = %+v, want none", qs)
		}
		evs := h.events("p1", model.EventPlanRequeued)
		if len(evs) != 1 || !strings.Contains(evs[0], "revision 1") {
			t.Errorf("plan_requeued events = %q, want one naming revision 1", evs)
		}
	})

	t.Run("PL-6_a_stop_during_a_revision_run_keeps_the_owner_answer_for_the_next_run", func(t *testing.T) {
		pl := &fakePlanner{res: []plan.Result{{Plan: testPlan("")}}}
		h := newHarness(t, testConfig())
		h.drainSw = drain.New()
		svc := h.withOwner()
		h.planner = pl
		h.start()
		h.addTask(planTask("p1"))
		h.until(h.taskIn("p1", model.TaskNeedsOwner))
		stopRun(h, pl)
		h.answerPlan(svc, "p1", "merge the two steps")
		if err := h.loopEnded(); err != nil {
			t.Fatalf("Run after the stop = %v, want nil", err)
		}

		if got := h.task("p1").State; got != model.TaskQueued {
			t.Errorf("state = %s, want queued", got)
		}
		if qs := h.openQuestions(); len(qs) != 0 {
			t.Errorf("open questions = %+v, want none", qs)
		}
		if latest, err := h.st.LatestPlan(t.Context(), "p1"); err != nil || latest.Revision != 1 {
			t.Errorf("latest plan = %+v, %v; want revision 1 kept", latest, err)
		}
		if evs := h.events("p1", model.EventPlanRequeued); len(evs) != 1 || !strings.Contains(evs[0], "revision 2") {
			t.Errorf("plan_requeued events = %q, want one naming revision 2", evs)
		}
	})

	t.Run("PL-6_a_plain_failure_without_a_stop_still_fails_the_task", func(t *testing.T) {
		h, _ := planHarness(t, &fakePlanner{err: errPlanTerminated})
		h.addTask(planTask("p1"))
		h.until(h.taskIn("p1", model.TaskFailed))

		if evs := h.events("p1", model.EventPlanRequeued); len(evs) != 0 {
			t.Errorf("plan_requeued events = %q, want none", evs)
		}
	})

	t.Run("PL-6_a_refused_requeue_write_fails_the_task_as_before", func(t *testing.T) {
		pl := &fakePlanner{}
		h := newHarness(t, testConfig())
		h.drainSw = drain.New()
		h.withOwner()
		h.planner = pl
		stopRun(h, pl)
		h.sql(`CREATE TRIGGER fault_requeue BEFORE INSERT ON events WHEN NEW.type_id = (SELECT id FROM event_types WHERE name = 'plan_requeued')
			BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
		h.start()
		h.addTask(planTask("p1"))
		if err := h.loopEnded(); err != nil {
			t.Fatalf("Run after the stop = %v, want nil", err)
		}

		if got := h.task("p1").State; got != model.TaskFailed {
			t.Errorf("state = %s, want failed", got)
		}
		if !h.logged("cannot requeue")() {
			t.Errorf("log = %q, want the requeue failure", h.logs.String())
		}
	})
}
