package owner

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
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

const (
	recYes    = "yes"
	titleNext = "next"
)

// ownerOnlyCases are the rows of the owner-only table: one per class key and detector.
var ownerOnlyCases = []classCase{
	{name: "AU-2_deploy_cause", kind: model.QuestionTool, cause: model.StopDeploy, rec: recYes, want: model.StopClassDeploy},
	{name: "AU-2_deploy_label", kind: model.QuestionStuck, cause: model.StopTransient, rec: StuckResume, labels: []string{"deploy"}, want: model.StopClassDeploy},
	{name: "AU-2_release_cause", kind: model.QuestionTool, cause: model.StopRelease, rec: recYes, want: model.StopClassRelease},
	{name: "AU-2_release_label", kind: model.QuestionStuck, cause: model.StopTransient, rec: StuckResume, labels: []string{"release"}, want: model.StopClassRelease},
	{name: "AU-2_release_pr_go", kind: model.QuestionGated, cause: model.StopRelease, rec: model.GatedGo, want: model.StopClassRelease},
	{name: "AU-2_milestone_release", kind: model.QuestionMilestone, cause: model.StopRelease, rec: "Release", want: model.StopClassRelease},
	{name: "AU-2_delete_cause", kind: model.QuestionTool, cause: model.StopDelete, rec: recYes, want: model.StopClassDelete},
	{name: "AU-2_deletion_label", kind: model.QuestionStuck, cause: model.StopTransient, rec: StuckResume, labels: []string{"deletion"}, want: model.StopClassDelete},
	{name: "AU-2_secret_cause", kind: model.QuestionStuck, cause: model.StopSecret, rec: StuckResume, want: model.StopClassSecret},
	{name: "AU-2_secrets_label", kind: model.QuestionStuck, cause: model.StopTransient, rec: StuckResume, labels: []string{"secrets"}, want: model.StopClassSecret},
	{name: "AU-2_irreversible_cause", kind: model.QuestionTool, cause: model.StopIrreversible, rec: recYes, want: model.StopClassIrreversible},
	{name: "AU-2_guard_cause", kind: model.QuestionTool, cause: model.StopGuard, rec: recYes, want: model.StopClassGuard},
	{name: "AU-31_guard_path_scope", kind: model.QuestionScope, cause: model.StopScope, rec: model.ScopeWiden, paths: []string{"quality/baseline.json"}, want: model.StopClassGuard},
	{name: "AU-31_workflow_scope", kind: model.QuestionScope, cause: model.StopScope, rec: model.ScopeWiden, paths: []string{".github/workflows/ci.yml"}, want: model.StopClassGuard},
	{name: "AU-31_glob_scope", kind: model.QuestionScope, cause: model.StopScope, rec: model.ScopeWiden, paths: []string{"internal/gate/*.go"}, want: model.StopClassGuard},
	{name: "AU-31_directory_scope", kind: model.QuestionScope, cause: model.StopScope, rec: model.ScopeWiden, paths: []string{"internal/gate/"}, want: model.StopClassGuard},
	{name: "AU-31_scope_without_paths", kind: model.QuestionScope, cause: model.StopScope, rec: model.ScopeWiden, want: model.StopClassGuard},
	{name: "AU-2_permission", kind: model.QuestionPermission, cause: model.StopOther, rec: "allow", want: model.StopClassGuard},
	{name: "AU-2_lift_ci_hold", kind: model.QuestionStuck, cause: model.StopTransient, rec: StuckLiftCIHold, want: model.StopClassGuard},
	{name: "AU-2_mark_done", kind: model.QuestionStuck, cause: model.StopTransient, rec: StuckMarkDone, want: model.StopClassGuard},
	{name: "AU-32_accept_blocker", kind: model.QuestionBlocker, cause: model.StopBlocker, rec: model.BlockerAccept, want: model.StopClassGuard},
	{name: "AU-2_guard_pr_go", kind: model.QuestionGated, cause: model.StopGuard, rec: model.GatedGo, want: model.StopClassGuard},
	{name: "AU-2_rework_cause", kind: model.QuestionTool, cause: model.StopRework, rec: recYes, want: model.StopClassRework},
	{name: "AU-2_cancel", kind: model.QuestionStuck, cause: model.StopTransient, rec: StuckCancel, want: model.StopClassRework},
	{name: "AU-2_release_wait", kind: model.QuestionStuck, cause: model.StopTransient, rec: StuckRelease, want: model.StopClassRework},
	{name: "AU-2_release_dependents", kind: model.QuestionStuck, cause: model.StopTransient, rec: StuckReleaseDependents, want: model.StopClassRework},
	{name: "AU-2_project_cause", kind: model.QuestionTool, cause: model.StopProject, rec: recYes, want: model.StopClassProject},
	{name: "AU-2_stalled", kind: model.QuestionStalled, cause: model.StopOther, rec: recYes, want: model.StopClassProject},
	{name: "AU-2_mockup", kind: model.QuestionMockup, cause: model.StopApproval, rec: "approve", want: model.StopClassApproval},
	{name: "AU-2_plan", kind: model.QuestionPlan, cause: model.StopOther, rec: "approve", want: model.StopClassApproval},
	{name: "AU-2_milestone_start", kind: model.QuestionMilestone, cause: model.StopApproval, rec: "start", want: model.StopClassApproval},
	{name: "AU-29_high_impact_label", kind: model.QuestionStuck, cause: model.StopTransient, rec: StuckResume, labels: []string{"high-impact"}, want: model.StopClassHighImpact},
	{name: "AU-2_other_cause", kind: model.QuestionStuck, cause: model.StopOther, rec: StuckResume, want: model.StopClassOther},
	{name: "AU-2_tool_question_no_row", kind: model.QuestionTool, cause: model.StopWorker, rec: recYes, want: model.StopClassOther},
	{name: "AU-2_learn", kind: model.QuestionLearn, cause: model.StopOther, rec: "ok", want: model.StopClassOther},
	{name: "AU-2_budget_question", kind: model.QuestionBudget, cause: model.StopOther, rec: "ok", want: model.StopClassOther},
	{name: "AU-2_adopt_branch", kind: model.QuestionStuck, cause: model.StopOther, rec: StuckAdoptPrefix + "b", want: model.StopClassOther},
	{name: "AU-33_failed_on_budget", kind: model.QuestionStuck, cause: model.StopBudget, rec: StuckResume, state: model.TaskFailed, want: model.StopClassOther},
	{name: "AU-2_stuck_on_a_queued_task", kind: model.QuestionStuck, cause: model.StopTransient, rec: StuckResume, state: model.TaskQueued, want: model.StopClassOther},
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
	// The store takes a scope question only with the widen option.
	if c.kind == model.QuestionScope && c.rec != model.ScopeWiden {
		q.Options[0].Label = model.ScopeWiden
	}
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
		t.Run(c.name, func(t *testing.T) {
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
		if err := tx.CreateTask(ctx, model.Task{ID: nextID, Project: proj, Title: titleNext, Shape: model.ShapePR,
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

// see SCENARIOS AU-2, AU-31, AU-32
func TestAutoAnswerOwnerOnly(t *testing.T) {
	for _, c := range ownerOnlyCases {
		// The store refuses a scope question without paths, so only Classify covers that row.
		if c.kind == model.QuestionScope && len(c.paths) == 0 {
			continue
		}
		t.Run(c.name+"_is_refused_with_every_limit_unused", func(t *testing.T) {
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

func TestAutoAnswerUnrecordedRefusal(t *testing.T) {
	t.Run("AU-2_a_refusal_that_cannot_be_recorded_is_an_error_not_a_refusal", func(t *testing.T) {
		ctx := context.Background()
		path := filepath.Join(t.TempDir(), "fanin.db")
		st, err := store.Open(ctx, path, clock.NewManual(time.Unix(0, 0)))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := st.Close(); err != nil {
				t.Errorf("Close: %v", err)
			}
		})
		e := &env{st: st, svc: New(st, &fakeDeliverer{}, nil)}
		e.edit(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: taskID, Project: proj, Title: titleNext, Shape: model.ShapePR})
		})
		q := classCase{kind: model.QuestionStalled, cause: model.StopOther, rec: recYes}.question(taskID)
		id, err := e.svc.AskNote(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", "file:"+path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := db.Close(); err != nil {
				t.Errorf("Close: %v", err)
			}
		})
		if _, err := db.ExecContext(ctx, `CREATE TRIGGER refusal_fault BEFORE INSERT ON events
			BEGIN SELECT RAISE(ABORT, 'injected fault'); END`); err != nil {
			t.Fatal(err)
		}
		err = e.svc.AutoAnswer(ctx, id)
		if err == nil || errors.Is(err, ErrAutoRefused) || !strings.Contains(err.Error(), "injected fault") {
			t.Errorf("AutoAnswer = %v, want the store's error", err)
		}
	})
}
