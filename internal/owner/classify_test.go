package owner

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// classCase is one row of the class table of the autopilot spec: a stop and how fanin knows its class.
type classCase struct {
	name string
	kind model.QuestionKind
	// cause is the stop's cause; rec is the recommended option.
	cause model.StopCause
	rec   string
	// state is the task's state; empty means needs_owner.
	state  model.TaskState
	labels []string
	paths  []string
	want   model.StopClass
}

var guardGlobs = []string{"quality/**"}

// ownerOnlyCases are the rows of the owner-only table: one per class key and detector.
var ownerOnlyCases = []classCase{
	{name: "deploy_cause", kind: model.QuestionTool, cause: model.StopDeploy, rec: "yes", want: model.StopClassDeploy},
	{name: "deploy_label", kind: model.QuestionStuck, cause: model.StopTransient, rec: StuckResume, labels: []string{"deploy"}, want: model.StopClassDeploy},
	{name: "release_cause", kind: model.QuestionTool, cause: model.StopRelease, rec: "yes", want: model.StopClassRelease},
	{name: "release_label", kind: model.QuestionStuck, cause: model.StopTransient, rec: StuckResume, labels: []string{"release"}, want: model.StopClassRelease},
	{name: "release_pr_go", kind: model.QuestionGated, cause: model.StopRelease, rec: model.GatedGo, want: model.StopClassRelease},
	{name: "milestone_release", kind: model.QuestionMilestone, cause: model.StopRelease, rec: "Release", want: model.StopClassRelease},
	{name: "delete_cause", kind: model.QuestionTool, cause: model.StopDelete, rec: "yes", want: model.StopClassDelete},
	{name: "deletion_label", kind: model.QuestionStuck, cause: model.StopTransient, rec: StuckResume, labels: []string{"deletion"}, want: model.StopClassDelete},
	{name: "secret_cause", kind: model.QuestionStuck, cause: model.StopSecret, rec: StuckResume, want: model.StopClassSecret},
	{name: "secrets_label", kind: model.QuestionStuck, cause: model.StopTransient, rec: StuckResume, labels: []string{"secrets"}, want: model.StopClassSecret},
	{name: "irreversible_cause", kind: model.QuestionTool, cause: model.StopIrreversible, rec: "yes", want: model.StopClassIrreversible},
	{name: "guard_cause", kind: model.QuestionTool, cause: model.StopGuard, rec: "yes", want: model.StopClassGuard},
	{name: "guard_path_scope", kind: model.QuestionScope, cause: model.StopScope, rec: model.ScopeWiden, paths: []string{"quality/baseline.json"}, want: model.StopClassGuard},
	{name: "workflow_scope", kind: model.QuestionScope, cause: model.StopScope, rec: model.ScopeWiden, paths: []string{".github/workflows/ci.yml"}, want: model.StopClassGuard},
	{name: "glob_scope", kind: model.QuestionScope, cause: model.StopScope, rec: model.ScopeWiden, paths: []string{"internal/gate/*.go"}, want: model.StopClassGuard},
	{name: "directory_scope", kind: model.QuestionScope, cause: model.StopScope, rec: model.ScopeWiden, paths: []string{"internal/gate/"}, want: model.StopClassGuard},
	{name: "scope_without_paths", kind: model.QuestionScope, cause: model.StopScope, rec: model.ScopeWiden, want: model.StopClassGuard},
	{name: "permission", kind: model.QuestionPermission, cause: model.StopOther, rec: "allow", want: model.StopClassGuard},
	{name: "lift_ci_hold", kind: model.QuestionStuck, cause: model.StopTransient, rec: StuckLiftCIHold, want: model.StopClassGuard},
	{name: "mark_done", kind: model.QuestionStuck, cause: model.StopTransient, rec: StuckMarkDone, want: model.StopClassGuard},
	{name: "accept_blocker", kind: model.QuestionBlocker, cause: model.StopBlocker, rec: model.BlockerAccept, want: model.StopClassGuard},
	{name: "guard_pr_go", kind: model.QuestionGated, cause: model.StopGuard, rec: model.GatedGo, want: model.StopClassGuard},
	{name: "rework_cause", kind: model.QuestionTool, cause: model.StopRework, rec: "yes", want: model.StopClassRework},
	{name: "cancel", kind: model.QuestionStuck, cause: model.StopTransient, rec: StuckCancel, want: model.StopClassRework},
	{name: "release_wait", kind: model.QuestionStuck, cause: model.StopTransient, rec: StuckRelease, want: model.StopClassRework},
	{name: "release_dependents", kind: model.QuestionStuck, cause: model.StopTransient, rec: StuckReleaseDependents, want: model.StopClassRework},
	{name: "project_cause", kind: model.QuestionTool, cause: model.StopProject, rec: "yes", want: model.StopClassProject},
	{name: "stalled", kind: model.QuestionStalled, cause: model.StopOther, rec: "yes", want: model.StopClassProject},
	{name: "mockup", kind: model.QuestionMockup, cause: model.StopApproval, rec: "approve", want: model.StopClassApproval},
	{name: "plan", kind: model.QuestionPlan, cause: model.StopOther, rec: "approve", want: model.StopClassApproval},
	{name: "milestone_start", kind: model.QuestionMilestone, cause: model.StopApproval, rec: "start", want: model.StopClassApproval},
	{name: "high_impact_label", kind: model.QuestionStuck, cause: model.StopTransient, rec: StuckResume, labels: []string{"high-impact"}, want: model.StopClassHighImpact},
	{name: "other_cause", kind: model.QuestionStuck, cause: model.StopOther, rec: StuckResume, want: model.StopClassOther},
	{name: "tool_question_no_row", kind: model.QuestionTool, cause: model.StopWorker, rec: "yes", want: model.StopClassOther},
	{name: "learn", kind: model.QuestionLearn, cause: model.StopOther, rec: "ok", want: model.StopClassOther},
	{name: "budget_question", kind: model.QuestionBudget, cause: model.StopOther, rec: "ok", want: model.StopClassOther},
	{name: "adopt_branch", kind: model.QuestionStuck, cause: model.StopOther, rec: StuckAdoptPrefix + "b", want: model.StopClassOther},
	{name: "failed_on_budget", kind: model.QuestionStuck, cause: model.StopBudget, rec: StuckResume, state: model.TaskFailed, want: model.StopClassOther},
	{name: "stuck_on_a_queued_task", kind: model.QuestionStuck, cause: model.StopTransient, rec: StuckResume, state: model.TaskQueued, want: model.StopClassOther},
}

// routineCases are the rows of the routine table, each with the options fanin may pick.
var routineCases = []struct {
	classCase
	answers []string
}{
	{classCase{name: "transient_resume", kind: model.QuestionStuck, cause: model.StopTransient, rec: StuckResume, want: model.StopClassTransient}, []string{StuckResume, StuckRetryGate}},
	{classCase{name: "transient_retry_gate", kind: model.QuestionStuck, cause: model.StopTransient, rec: StuckRetryGate, want: model.StopClassTransient}, []string{StuckResume, StuckRetryGate}},
	{classCase{name: "budget", kind: model.QuestionStuck, cause: model.StopBudget, rec: StuckResume, state: model.TaskPaused, want: model.StopClassBudget}, []string{StuckResume}},
	{classCase{name: "worker", kind: model.QuestionStuck, cause: model.StopWorker, rec: StuckResume, want: model.StopClassWorker}, []string{StuckResume}},
	{classCase{name: "undecided", kind: model.QuestionStuck, cause: model.StopUndecided, rec: StuckResume, want: model.StopClassUndecided}, []string{StuckResume}},
	{classCase{name: "env", kind: model.QuestionStuck, cause: model.StopEnv, rec: StuckResume, want: model.StopClassEnv}, []string{StuckResume}},
	{classCase{name: "own_red", kind: model.QuestionStuck, cause: model.StopOwnRed, rec: StuckResume, want: model.StopClassOwnRed}, []string{StuckResume}},
	{classCase{name: "gate", kind: model.QuestionStuck, cause: model.StopGate, rec: StuckRetryGate, want: model.StopClassGate}, []string{StuckRetryGate}},
	{classCase{name: "scope", kind: model.QuestionScope, cause: model.StopScope, rec: model.ScopeWiden, paths: []string{"internal/gate/gate.go"}, want: model.StopClassScope}, []string{model.ScopeWiden}},
	{classCase{name: "blocker", kind: model.QuestionBlocker, cause: model.StopBlocker, rec: model.BlockerFix, want: model.StopClassBlocker}, []string{model.BlockerFix}},
	{classCase{name: "parked", kind: model.QuestionParked, cause: model.StopParked, rec: model.ParkedKeep, want: model.StopClassParked}, []string{model.ParkedKeep}},
	{classCase{name: "pane_dialog", kind: model.QuestionDialog, cause: model.StopPane, rec: "1", want: model.StopClassPane}, nil},
	{classCase{name: "pane_transcript", kind: model.QuestionTranscript, cause: model.StopPane, rec: "1", want: model.StopClassPane}, nil},
	{classCase{name: "failed_worker", kind: model.QuestionStuck, cause: model.StopWorker, rec: StuckResume, state: model.TaskFailed, want: model.StopClassFailed}, []string{StuckResume}},
	{classCase{name: "failed_transient", kind: model.QuestionStuck, cause: model.StopTransient, rec: StuckResume, state: model.TaskFailed, want: model.StopClassFailed}, []string{StuckResume}},
}

func (c classCase) question(id model.TaskID) model.OwnerQuestion {
	q := model.OwnerQuestion{TaskID: id, Project: proj, Kind: c.kind, Cause: c.cause, Question: "alpha: go on?",
		Options: []model.Option{{Label: "leave it"}, {Label: c.rec}}, Recommended: 1, WidenPaths: c.paths}
	if c.kind == model.QuestionDialog || c.kind == model.QuestionTranscript {
		q.RunID = runID
	}
	return q
}

func (c classCase) task() model.Task {
	state := c.state
	if state == "" {
		state = model.TaskNeedsOwner
	}
	return model.Task{ID: taskID, Project: proj, State: state, Labels: c.labels}
}

func TestClassifyOwnerOnly(t *testing.T) {
	for _, c := range ownerOnlyCases {
		t.Run("AU-2_"+c.name, func(t *testing.T) {
			got := Classify(c.question(taskID), c.task(), ClassProject{GuardPaths: guardGlobs})
			if d := cmp.Diff(Classification{Class: c.want}, got); d != "" {
				t.Errorf("Classify (-want +got):\n%s", d)
			}
		})
	}
}

func TestClassifyRoutine(t *testing.T) {
	for _, c := range routineCases {
		t.Run("AU-4_"+c.name, func(t *testing.T) {
			got := Classify(c.question(taskID), c.task(), ClassProject{GuardPaths: guardGlobs})
			if d := cmp.Diff(Classification{Class: c.want, Routine: true, Answers: c.answers}, got); d != "" {
				t.Errorf("Classify (-want +got):\n%s", d)
			}
		})
	}
	t.Run("AU-29_a_high_impact_label_makes_every_routine_stop_the_owners", func(t *testing.T) {
		for _, c := range routineCases {
			for _, label := range HighImpactLabels {
				task := c.task()
				task.Labels = []string{label}
				if got := Classify(c.question(taskID), task, ClassProject{}); got.Routine {
					t.Errorf("%s with label %s: Classify = %+v, want owner-only", c.name, label, got)
				}
			}
		}
	})
}

// seedStop stores the stop of c on a new task t2 and returns the question's ID.
func (e *env) seedStop(t *testing.T, c classCase) string {
	t.Helper()
	e.edit(t, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: nextID, Project: proj, Title: "next", Shape: model.ShapePR,
			Labels: c.labels}); err != nil {
			return err
		}
		state := c.task().State
		if state == model.TaskQueued {
			return nil
		}
		if err := tx.SetTaskState(ctx, nextID, model.TaskRunning, ""); err != nil {
			return err
		}
		return tx.SetTaskStateCause(ctx, nextID, state, model.StopOther, "")
	})
	q := c.question(nextID)
	q.RunID = ""
	if c.kind == model.QuestionDialog || c.kind == model.QuestionTranscript {
		q.RunID = runID
		q.TaskID = taskID
	}
	id, err := e.svc.AskNote(context.Background(), q)
	if err != nil {
		t.Fatalf("AskNote: %v", err)
	}
	return id
}

// refusedClasses returns the class attr of every auto_refused event.
func (e *env) refusedClasses(t *testing.T) []string {
	t.Helper()
	evs, err := e.st.EventsAfter(context.Background(), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, ev := range evs {
		if ev.Type == model.EventAutoRefused {
			out = append(out, ev.Attrs[model.AttrClass])
		}
	}
	return out
}

// assertRefused asserts that AutoAnswer refuses the question, leaves it open, runs nothing and records the class.
func (e *env) assertRefused(t *testing.T, id string, class model.StopClass) {
	t.Helper()
	before, err := e.st.Question(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	state := e.task(t, before.TaskID).State
	if err := e.svc.AutoAnswer(context.Background(), id); !errors.Is(err, ErrAutoRefused) {
		t.Fatalf("AutoAnswer = %v, want ErrAutoRefused", err)
	}
	q, err := e.st.Question(context.Background(), id)
	if err != nil || !q.AnsweredAt.IsZero() {
		t.Errorf("question = %+v (%v), want it still open", q, err)
	}
	if got := e.task(t, q.TaskID).State; got != state {
		t.Errorf("task = %s, want it still %s", got, state)
	}
	if got := e.events(t, model.EventAutoAnswered); len(got) != 0 {
		t.Errorf("auto_answered events = %v, want none", got)
	}
	if d := cmp.Diff([]string{string(class)}, e.refusedClasses(t)); d != "" {
		t.Errorf("auto_refused classes (-want +got):\n%s", d)
	}
}

func TestAutoAnswerOwnerOnly(t *testing.T) {
	ids := map[string]string{"guard_path_scope": "AU-31", "workflow_scope": "AU-31", "glob_scope": "AU-31",
		"directory_scope": "AU-31", "scope_without_paths": "AU-31", "accept_blocker": "AU-32",
		"high_impact_label": "AU-29", "failed_on_budget": "AU-33"}
	for _, c := range ownerOnlyCases {
		id := ids[c.name]
		if id == "" {
			id = "AU-2"
		}
		t.Run(id+"_"+c.name+"_is_refused_with_every_limit_unused", func(t *testing.T) {
			e := newEnv(t)
			e.svc.SetGuardPaths(func(string) []string { return guardGlobs })
			e.assertRefused(t, e.seedStop(t, c), c.want)
		})
	}
	t.Run("AU-33_a_failed_task_with_another_cause_waits", func(t *testing.T) {
		for _, cause := range []model.StopCause{model.StopBudget, model.StopEnv, model.StopOwnRed, model.StopGate, model.StopOther} {
			e := newEnv(t)
			qid := e.seedStop(t, classCase{kind: model.QuestionStuck, cause: cause, rec: StuckResume, state: model.TaskFailed})
			e.assertRefused(t, qid, model.StopClassOther)
		}
	})
}

func TestAutoAnswerOtherRecommendation(t *testing.T) {
	for _, tc := range []struct {
		c     classCase
		class model.StopClass
	}{
		{classCase{name: "budget_retry_gate", kind: model.QuestionStuck, cause: model.StopBudget, rec: StuckRetryGate, state: model.TaskPaused}, model.StopClassBudget},
		{classCase{name: "gate_resume", kind: model.QuestionStuck, cause: model.StopGate, rec: StuckResume}, model.StopClassGate},
		{classCase{name: "scope_leave", kind: model.QuestionScope, cause: model.StopScope, rec: model.ScopeLeave, paths: []string{"internal/gate/gate.go"}}, model.StopClassScope},
		{classCase{name: "blocker_other", kind: model.QuestionBlocker, cause: model.StopBlocker, rec: "Ask me later"}, model.StopClassBlocker},
		{classCase{name: "pane", kind: model.QuestionDialog, cause: model.StopPane, rec: "1"}, model.StopClassPane},
		{classCase{name: "blocker_fix_runs_no_command_yet", kind: model.QuestionBlocker, cause: model.StopBlocker, rec: model.BlockerFix}, model.StopClassBlocker},
	} {
		t.Run("AU-4_"+tc.c.name+"_is_refused", func(t *testing.T) {
			e := newEnv(t)
			e.assertRefused(t, e.seedStop(t, tc.c), tc.class)
		})
	}
}
