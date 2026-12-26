package sched

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/learn"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	routeFix   = "fixer"
	routeDay   = 24 * time.Hour
	routeClass = "real"
	routeKeyA  = "answer:stuck:retry-gate"
	routeKeyB  = "answer:stuck:other-way"
	// The query fragments of the route reads.
	qDiagnosisRows = "WHERE l.kind = ?"
	qCauseHits     = "FROM cause_hits h LEFT JOIN events e"
)

// routeRig is a scheduler on its own store with the fix project set and a captured log.
type routeRig struct {
	*learnRig
	clk *clock.Manual
	log *bytes.Buffer
}

func newRouteRig(t *testing.T, fix string) *routeRig {
	t.Helper()
	r := &routeRig{learnRig: newLearnRig(t, nil), log: &bytes.Buffer{}}
	r.clk = r.s.d.Clock.(*clock.Manual)
	r.s.d.Config = config.Config{Operator: config.Operator{FixProject: fix}, Projects: []config.Project{
		{Name: routeFix, Lessons: config.Lessons{Window: config.Duration(14 * routeDay)}}, {Name: projAlpha}}}
	r.s.d.Log = slog.New(slog.NewTextHandler(r.log, nil))
	return r
}

// answers makes n tasks of project alpha, each with one owner answer of key's cause and answer, with labels.
func (r *routeRig) answers(n int, cause, answer string, labels ...string) {
	r.t.Helper()
	r.answersBy(model.AnswererOwner, n, cause, answer, labels...)
}

// answersBy is answers with the given answerer.
func (r *routeRig) answersBy(by model.Answerer, n int, cause, answer string, labels ...string) {
	r.t.Helper()
	for i := range n {
		id := model.TaskID(fmt.Sprintf("%s-%s-%s-%d", by, cause, answer, i))
		err := r.st.Transition(r.t.Context(), func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Title: "x", Shape: model.ShapePR,
				Labels: labels}); err != nil {
				return err
			}
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventQuestionAnswered, Project: projAlpha, TaskID: id,
				Detail: "owner answer for " + cause + ": " + answer,
				Attrs: model.Attrs{model.AttrKind: routeClass, model.AttrAnsweredBy: string(by), model.AttrCause: cause,
					model.AttrAnswer: answer}})
			return err
		})
		if err != nil {
			r.t.Fatal(err)
		}
	}
}

// intervened makes n tasks of project alpha with one owner_intervened event of kind.
func (r *routeRig) intervened(n int, kind string) {
	r.t.Helper()
	for i := range n {
		id := model.TaskID(fmt.Sprintf("%s-%d", kind, i))
		err := r.st.Transition(r.t.Context(), func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Title: "x", Shape: model.ShapePR}); err != nil {
				return err
			}
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerIntervened, Project: projAlpha, TaskID: id,
				Attrs: model.Attrs{model.AttrKind: kind}})
			return err
		})
		if err != nil {
			r.t.Fatal(err)
		}
	}
}

// diagnosis seeds a diagnosis row of key in the fix project, created at the clock, in state.
func (r *routeRig) diagnosis(id model.TaskID, key string, state model.TaskState) {
	r.t.Helper()
	err := r.st.Transition(r.t.Context(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: id, Project: routeFix, Title: "d", Shape: model.ShapeAnalysis,
			Labels: []string{model.LabelLearn}}); err != nil {
			return err
		}
		if err := tx.CreateLearn(ctx, model.LearnTask{TaskID: id, Project: routeFix, Cause: model.RedCause(key),
			Count: 10, Threshold: 10, Window: 14 * routeDay, Kind: model.LearnDiagnosis}); err != nil {
			return err
		}
		if state == model.TaskQueued {
			return nil
		}
		return tx.SetTaskState(ctx, id, state, "")
	})
	if err != nil {
		r.t.Fatal(err)
	}
}

// route updates the stats and runs the route.
func (r *routeRig) route() {
	r.t.Helper()
	if _, err := r.st.UpdateStats(r.t.Context()); err != nil {
		r.t.Fatal(err)
	}
	r.s.learnRoute(r.t.Context())
}

func (r *routeRig) rows() []model.LearnRow {
	r.t.Helper()
	rows, err := r.st.DiagnosisRows(r.t.Context())
	if err != nil {
		r.t.Fatal(err)
	}
	return rows
}

// TestLR25Route: the largest recurring owner cost queues one diagnosis task in the fix project (SCENARIOS LR-25).
func TestLR25Route(t *testing.T) {
	t.Run("LR-25_ten_tasks_queue_one_diagnosis_task_in_the_fix_project", func(t *testing.T) {
		r := newRouteRig(t, routeFix)
		r.answers(10, "stuck", "retry-gate")
		r.route()
		r.route()
		rows := r.rows()
		if len(rows) != 1 {
			t.Fatalf("diagnosis rows = %+v, want one", rows)
		}
		l := rows[0]
		if l.Project != routeFix || string(l.Cause) != routeKeyA || l.Count != 10 || l.Threshold != learn.RouteThreshold ||
			l.Window != 14*routeDay || l.Kind != model.LearnDiagnosis {
			t.Errorf("row = %+v", l)
		}
		task, err := r.st.Task(t.Context(), l.TaskID)
		if err != nil {
			t.Fatal(err)
		}
		if task.Project != routeFix || task.Shape != model.ShapeAnalysis || task.OwnerModel != modelOpus ||
			task.Priority != model.PriorityHigh || task.Title != learn.DiagnoseTitle(routeKeyA) ||
			len(task.Labels) != 1 || task.Labels[0] != model.LabelLearn || !task.OwnerTask {
			t.Errorf("task = %+v", task)
		}
		for _, want := range []string{routeKeyA, "alpha 10", "owner answer for stuck: retry-gate", "fix-task"} {
			if !strings.Contains(task.Prompt, want) {
				t.Errorf("prompt lacks %q:\n%s", want, task.Prompt)
			}
		}
	})
	t.Run("LR-25_answers_of_fanin_and_the_pane_queue_none", func(t *testing.T) {
		r := newRouteRig(t, routeFix)
		r.answersBy(model.AnswererAuto, 5, "stuck", "retry-gate")
		r.answersBy(model.AnswererOrchestrator, 5, "stuck", "retry-gate")
		r.route()
		if rows := r.rows(); len(rows) != 0 {
			t.Errorf("diagnosis rows = %+v, want none", rows)
		}
	})
	t.Run("LR-25_an_owner_kind_counts_too", func(t *testing.T) {
		r := newRouteRig(t, routeFix)
		r.intervened(10, model.InterventionHoldLift)
		r.route()
		rows := r.rows()
		if len(rows) != 1 || string(rows[0].Cause) != "owner:"+model.InterventionHoldLift {
			t.Fatalf("diagnosis rows = %+v", rows)
		}
		task, err := r.st.Task(t.Context(), rows[0].TaskID)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(task.Prompt, "fanin hold lift") {
			t.Errorf("prompt lacks the owner command:\n%s", task.Prompt)
		}
	})
	t.Run("LR-25_nine_tasks_queue_none", func(t *testing.T) {
		r := newRouteRig(t, routeFix)
		r.answers(9, "stuck", "retry-gate")
		r.route()
		if rows := r.rows(); len(rows) != 0 {
			t.Errorf("diagnosis rows = %+v, want none", rows)
		}
	})
	t.Run("LR-25_priorities_and_excluded_causes_are_no_signal", func(t *testing.T) {
		r := newRouteRig(t, routeFix)
		r.answers(10, "mockup", "approve")
		r.answers(10, "learn", "add-learn-allowed-paths")
		r.intervened(10, model.InterventionTaskExpedite)
		r.intervened(10, model.InterventionHoldAdd)
		r.route()
		if rows := r.rows(); len(rows) != 0 {
			t.Errorf("diagnosis rows = %+v, want none", rows)
		}
	})
	t.Run("LR-25_answers_on_learn_tasks_count_nowhere", func(t *testing.T) {
		r := newRouteRig(t, routeFix)
		r.answers(10, "stuck", "retry-gate", model.LabelLearn)
		r.route()
		if rows := r.rows(); len(rows) != 0 {
			t.Errorf("diagnosis rows = %+v, want none", rows)
		}
	})
	t.Run("LR-25_two_eligible_keys_take_the_larger", func(t *testing.T) {
		r := newRouteRig(t, routeFix)
		r.answers(10, "stuck", "retry-gate")
		r.answers(12, "stuck", "other-way")
		r.route()
		rows := r.rows()
		if len(rows) != 1 || string(rows[0].Cause) != routeKeyB || rows[0].Count != 12 {
			t.Errorf("diagnosis rows = %+v, want one of %s", rows, routeKeyB)
		}
	})
	t.Run("LR-25_a_tie_goes_to_the_key_that_sorts_first", func(t *testing.T) {
		r := newRouteRig(t, routeFix)
		r.answers(10, "stuck", "retry-gate")
		r.answers(10, "stuck", "other-way")
		r.route()
		rows := r.rows()
		if len(rows) != 1 || string(rows[0].Cause) != routeKeyB {
			t.Errorf("diagnosis rows = %+v, want one of %s", rows, routeKeyB)
		}
	})
	t.Run("LR-25_no_fix_project_queues_nothing", func(t *testing.T) {
		r := newRouteRig(t, "")
		r.answers(10, "stuck", "retry-gate")
		r.route()
		if rows := r.rows(); len(rows) != 0 {
			t.Errorf("diagnosis rows = %+v, want none", rows)
		}
	})
	t.Run("LR-25_an_unknown_fix_project_is_logged_and_queues_nothing", func(t *testing.T) {
		r := newRouteRig(t, "gone")
		r.answers(10, "stuck", "retry-gate")
		r.route()
		if rows := r.rows(); len(rows) != 0 || !strings.Contains(r.log.String(), "gone") {
			t.Errorf("diagnosis rows = %+v, log %q", rows, r.log)
		}
	})
}

// TestLR26RouteLimits: one open diagnosis, two a week and a cooldown per key, each logged once a day (SCENARIOS LR-26).
func TestLR26RouteLimits(t *testing.T) {
	t.Run("LR-26_a_second_key_while_one_is_open_logs_limit_open", func(t *testing.T) {
		r := newRouteRig(t, routeFix)
		r.diagnosis("open-1", routeKeyA, model.TaskQueued)
		r.answers(10, "stuck", "other-way")
		r.route()
		if rows := r.rows(); len(rows) != 1 || !strings.Contains(r.log.String(), learn.SkipOpen) {
			t.Errorf("diagnosis rows = %+v, log %q", rows, r.log)
		}
	})
	t.Run("LR-26_the_third_task_of_a_week_logs_limit_week", func(t *testing.T) {
		r := newRouteRig(t, routeFix)
		r.diagnosis("old-1", "owner:hold_fix", model.TaskCanceled)
		r.diagnosis("old-2", "owner:task_resume", model.TaskCanceled)
		r.clk.Advance(routeDay)
		r.answers(10, "stuck", "retry-gate")
		r.route()
		if rows := r.rows(); len(rows) != 2 || !strings.Contains(r.log.String(), learn.SkipWeek) {
			t.Errorf("diagnosis rows = %+v, log %q", rows, r.log)
		}
		r.clk.Advance(7 * routeDay)
		r.route()
		if rows := r.rows(); len(rows) != 3 {
			t.Errorf("diagnosis rows = %+v, want the third after the week", rows)
		}
	})
	t.Run("LR-26_a_key_that_ended_yesterday_logs_cooldown_once_a_day", func(t *testing.T) {
		r := newRouteRig(t, routeFix)
		r.diagnosis("done-1", routeKeyA, model.TaskCanceled)
		r.clk.Advance(routeDay)
		r.answers(10, "stuck", "retry-gate")
		r.route()
		r.route()
		if got := strings.Count(r.log.String(), learn.SkipCooldown); got != 1 {
			t.Errorf("cooldown logged %d times, want once:\n%s", got, r.log)
		}
		r.clk.Advance(routeDay)
		r.route()
		if got := strings.Count(r.log.String(), learn.SkipCooldown); got != 2 {
			t.Errorf("cooldown logged %d times, want twice after a day:\n%s", got, r.log)
		}
		if rows := r.rows(); len(rows) != 1 {
			t.Errorf("diagnosis rows = %+v, want the old one only", rows)
		}
	})
}

// TestLR25RouteFaults: an unreadable count or row queues nothing and the next event evaluates again (SCENARIOS LR-25).
func TestLR25RouteFaults(t *testing.T) {
	for _, tc := range []struct {
		name, frag string
		nth        int
	}{
		{"LR-25_unreadable_counts", qCauseHits, 1},
		{"LR-25_unreadable_projects", qCauseHits, 2},
		{"LR-25_unreadable_events", qCauseHits, 3},
		{"LR-25_unreadable_diagnosis_rows", qDiagnosisRows, 1},
		{"LR-25_unreadable_rows_in_the_transaction", qDiagnosisRows, 2},
		{"LR-25_unreadable_task_count", qNextTaskID, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRouteRig(t, routeFix)
			r.answers(10, "stuck", "retry-gate")
			r.failQuery(tc.frag, tc.nth)
			r.route()
			r.failQuery("", 0)
			if rows := r.rows(); len(rows) != 0 || !strings.Contains(r.log.String(), "no diagnosis task queued") {
				t.Errorf("diagnosis rows = %+v, log %q", rows, r.log)
			}
			r.route()
			if rows := r.rows(); len(rows) != 1 {
				t.Errorf("diagnosis rows = %+v, want one on the next event", rows)
			}
		})
	}
}

// TestLR25RouteEvents: the owner_intervened and answered events run the route; LR-10 queues nothing in the project
// the owner stepped in once a fix project is set (SCENARIOS LR-25).
func TestLR25RouteEvents(t *testing.T) {
	t.Run("LR-25_an_answered_event_runs_the_route", func(t *testing.T) {
		cfg := learnConfig(testConfig())
		cfg.Operator.FixProject = projBash
		cfg.Projects[1].Lessons.Window = config.Duration(14 * routeDay)
		h := newHarness(t, cfg)
		h.start()
		for i := range 10 {
			id := model.TaskID(fmt.Sprintf("a%d", i))
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				if err := tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Title: "x", Shape: model.ShapePR}); err != nil {
					return err
				}
				_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventQuestionAnswered, Project: projAlpha, TaskID: id,
					Attrs: model.Attrs{model.AttrCause: "stuck", model.AttrAnswer: "retry-gate",
						model.AttrAnsweredBy: string(model.AnswererOwner)}})
				return err
			})
		}
		if _, err := h.st.UpdateStats(t.Context()); err != nil {
			t.Fatal(err)
		}
		h.onLoop(func(ctx context.Context) {
			ev := model.Event{Type: model.EventQuestionAnswered, Project: projAlpha, TaskID: "a9",
				Attrs: model.Attrs{model.AttrCause: "stuck", model.AttrAnswer: "retry-gate",
					model.AttrAnsweredBy: string(model.AnswererOwner)}}
			if err := h.s.onStoreEvent(ctx, ev); err != nil {
				t.Error(err)
			}
		})
		rows, err := h.st.DiagnosisRows(t.Context())
		if err != nil || len(rows) != 1 || rows[0].Project != projBash {
			t.Errorf("diagnosis rows = %+v, %v", rows, err)
		}
	})
	t.Run("LR-25_an_answer_without_an_option_does_not_run_the_route", func(t *testing.T) {
		cfg := learnConfig(testConfig())
		cfg.Operator.FixProject = projBash
		cfg.Projects[1].Lessons.Window = config.Duration(14 * routeDay)
		h := newHarness(t, cfg)
		h.start()
		h.onLoop(func(ctx context.Context) {
			ev := model.Event{Type: model.EventQuestionAnswered, Project: projAlpha, TaskID: "a9"}
			if err := h.s.onStoreEvent(ctx, ev); err != nil {
				t.Error(err)
			}
		})
		if got := h.logs.String(); strings.Contains(got, "diagnosis") {
			t.Errorf("log = %q, want no route run", got)
		}
	})
	t.Run("LR-25_an_owner_intervened_event_runs_the_route_and_no_learn_task_in_the_project", func(t *testing.T) {
		cfg := learnConfig(testConfig())
		cfg.Operator.FixProject = projBash
		cfg.Projects[1].Lessons.Window = config.Duration(14 * routeDay)
		h := newHarness(t, cfg)
		h.interventions(10, model.InterventionTaskResume)
		if _, err := h.st.UpdateStats(t.Context()); err != nil {
			t.Fatal(err)
		}
		h.start()
		h.onLoop(func(ctx context.Context) {
			if err := h.s.onStoreEvent(ctx, interventionOf("w1", model.InterventionTaskResume)); err != nil {
				t.Error(err)
			}
		})
		if got := h.learnRows(model.RedCause(model.InterventionTaskResume)); len(got) != 0 {
			t.Errorf("learn rows of the project = %v, want none", got)
		}
		rows, err := h.st.DiagnosisRows(t.Context())
		if err != nil || len(rows) != 1 || rows[0].Project != projBash {
			t.Errorf("diagnosis rows = %+v, %v", rows, err)
		}
	})
}

// see SCENARIOS BR-7
func TestBR7RestartResumeFaults(t *testing.T) {
	t.Run("BR-7_an_unreadable_event_log_is_an_error_not_a_resume", func(t *testing.T) {
		r := newLearnRig(t, nil)
		r.failQuery("FROM events e WHERE e.task_id = ?", 1)
		resumed, err := r.s.restartResume(t.Context(), learnProject(), model.Task{ID: "t1"}, model.Run{}, model.Result{})
		if resumed || !errors.Is(err, errStoreFault) {
			t.Errorf("restartResume = %v, %v; want false and the store fault", resumed, err)
		}
	})
}
