package milestone_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/milestone"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

const (
	projMS     = "alpha"
	projPlain  = "plain"
	kindClaude = "claude"
	acceptText = "run the e2e suite against a fresh instance"
	releaseTxt = "open the release PR"
	reportPass = "report.md: pass"
)

type env struct {
	svc *milestone.Service
	st  *store.Store
	own *owner.Service
	in  *intake.Service
	clk *clock.Manual
}

func testConfig(release string) config.Config {
	return config.Config{
		Forges:      map[string]config.Forge{"gh": {Kind: config.ForgeGitHub}},
		WorkerKinds: map[string]config.WorkerKind{kindClaude: {Runtime: config.RuntimeHerdr}},
		Projects: []config.Project{
			{Name: projMS, Forge: "gh", WorkerKind: kindClaude,
				Milestones: &config.Milestones{Acceptance: acceptText, Release: release}},
			{Name: projPlain, Forge: "gh", WorkerKind: kindClaude},
		},
	}
}

func newEnv(t *testing.T, release string) env {
	t.Helper()
	clk := clock.NewManual(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "fanin.db"), clk)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	cfg := testConfig(release)
	own := owner.New(st, owner.NoDeliverer{}, nil)
	svc := milestone.New(cfg, st, own, clk)
	own.SetMilestones(svc)
	return env{svc: svc, st: st, own: own, in: intake.New(cfg, st), clk: clk}
}

func (e env) add(t *testing.T, title string) model.Milestone {
	t.Helper()
	m, err := e.svc.Add(context.Background(), projMS, title, "deliver "+title)
	if err != nil {
		t.Fatalf("Add %q: %v", title, err)
	}
	return m
}

func (e env) queue(t *testing.T, r intake.TaskRequest) model.Task {
	t.Helper()
	if r.Project == "" {
		r.Project = projMS
	}
	task, err := e.in.Enqueue(context.Background(), r)
	if err != nil {
		t.Fatalf("Enqueue %+v: %v", r, err)
	}
	return task
}

func (e env) task(t *testing.T, id model.TaskID) model.Task {
	t.Helper()
	task, err := e.st.Task(context.Background(), id)
	if err != nil {
		t.Fatalf("Task %s: %v", id, err)
	}
	return task
}

func (e env) milestone(t *testing.T, id model.MilestoneID) model.Milestone {
	t.Helper()
	m, err := e.st.Milestone(context.Background(), id)
	if err != nil {
		t.Fatalf("Milestone %s: %v", id, err)
	}
	return m
}

// finish runs task id to done; a non-nil res is the result of its one run.
func (e env) finish(t *testing.T, id model.TaskID, res *model.Result) {
	t.Helper()
	err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetTaskState(ctx, id, model.TaskRunning, "test run"); err != nil {
			return err
		}
		if res != nil {
			run := model.RunID(string(id) + "-r1")
			if err := tx.CreateRun(ctx, model.Run{ID: run, TaskID: id, Number: 1}); err != nil {
				return err
			}
			if err := tx.SetRunResult(ctx, run, *res); err != nil {
				return err
			}
		}
		return tx.SetTaskState(ctx, id, model.TaskDone, "test done")
	})
	if err != nil {
		t.Fatalf("finish %s: %v", id, err)
	}
}

func (e env) advance(t *testing.T) {
	t.Helper()
	if err := e.svc.Advance(context.Background()); err != nil {
		t.Fatalf("Advance: %v", err)
	}
}

// role returns the tasks of milestone id with label role.
func (e env) role(t *testing.T, id model.MilestoneID, role string) []model.Task {
	t.Helper()
	tasks, err := e.st.MilestoneTasks(context.Background(), id)
	if err != nil {
		t.Fatalf("MilestoneTasks %s: %v", id, err)
	}
	var out []model.Task
	for _, task := range tasks {
		if model.MilestoneRole(task) == role {
			out = append(out, task)
		}
	}
	return out
}

func (e env) question(t *testing.T, id model.TaskID) model.OwnerQuestion {
	t.Helper()
	q, err := e.st.OpenTaskQuestion(context.Background(), id)
	if err != nil {
		t.Fatalf("OpenTaskQuestion %s: %v", id, err)
	}
	return q
}

func (e env) answer(t *testing.T, id model.TaskID, raw, text string) {
	t.Helper()
	if _, err := e.own.AnswerText(context.Background(), id, raw, text, owner.Ref{}); err != nil {
		t.Fatalf("answer %s %q %q: %v", id, raw, text, err)
	}
}

// started returns an active milestone with n queued member tasks.
func (e env) started(t *testing.T, title string, n int) (model.Milestone, []model.Task) {
	t.Helper()
	m := e.add(t, title)
	members := make([]model.Task, 0, n)
	for i := range n {
		members = append(members, e.queue(t, intake.TaskRequest{Task: title + " part " + string(rune('a'+i)),
			Milestone: m.ID}))
	}
	start, err := e.svc.Propose(context.Background(), m.ID)
	if err != nil {
		t.Fatalf("Propose %s: %v", m.ID, err)
	}
	e.answer(t, start, "1", "")
	for i, task := range members {
		members[i] = e.task(t, task.ID)
	}
	return e.milestone(t, m.ID), members
}

// accepting returns a milestone whose members are all done and whose acceptance task is queued.
func (e env) accepting(t *testing.T) (model.Milestone, model.Task) {
	t.Helper()
	m, members := e.started(t, "search", 2)
	for _, task := range members {
		e.finish(t, task.ID, nil)
	}
	e.advance(t)
	acc := e.role(t, m.ID, model.LabelMilestoneAcceptance)
	if len(acc) != 1 {
		t.Fatalf("acceptance tasks = %d; want 1", len(acc))
	}
	return e.milestone(t, m.ID), acc[0]
}

// TestMS1AddNeedsTheMilestonesBlock checks one rule (see SCENARIOS MS-1).
func TestMS1AddNeedsTheMilestonesBlock(t *testing.T) {
	e := newEnv(t, releaseTxt)
	ctx := context.Background()
	m := e.add(t, "search")
	if m.ID != "alpha-m1" || m.State != model.MilestonePlanned || m.Goal != "deliver search" {
		t.Errorf("milestone = %+v; want alpha-m1 planned with its goal", m)
	}
	if _, err := e.svc.Add(ctx, projPlain, "x", "y"); !errors.Is(err, milestone.ErrNotEnabled) {
		t.Errorf("Add on a project without a milestones block: err = %v; want ErrNotEnabled", err)
	}
	if _, err := e.svc.Add(ctx, projMS, "x", " "); !errors.Is(err, milestone.ErrRefused) {
		t.Errorf("Add without a goal: err = %v; want ErrRefused", err)
	}
	if _, err := e.svc.Add(ctx, "nope", "x", "y"); !errors.Is(err, milestone.ErrRefused) {
		t.Errorf("Add on an unknown project: err = %v; want ErrRefused", err)
	}
	if got := e.add(t, "export"); got.ID != "alpha-m2" {
		t.Errorf("second milestone id = %s; want alpha-m2", got.ID)
	}
}

// TestMS2AtMostOneOpenMilestonePerProject checks one rule (see SCENARIOS MS-2).
func TestMS2AtMostOneOpenMilestonePerProject(t *testing.T) {
	e := newEnv(t, releaseTxt)
	ctx := context.Background()
	m1, _ := e.started(t, "search", 1)
	m2 := e.add(t, "export")
	e.queue(t, intake.TaskRequest{Task: "export csv", Milestone: m2.ID})
	if _, err := e.svc.Propose(ctx, m2.ID); !errors.Is(err, milestone.ErrRefused) {
		t.Errorf("Propose while %s is active: err = %v; want ErrRefused", m1.ID, err)
	}
	err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.SetMilestoneState(ctx, m2.ID, model.MilestoneActive, "second activation")
	})
	if !errors.Is(err, store.ErrMilestoneOpen) {
		t.Errorf("activating a second milestone: err = %v; want store.ErrMilestoneOpen", err)
	}
	if got := e.milestone(t, m2.ID).State; got != model.MilestonePlanned {
		t.Errorf("refused milestone state = %s; want planned", got)
	}
}

// TestMS2TwoStartQuestionsAtOnceAreRefused checks one rule (see SCENARIOS MS-2).
func TestMS2TwoStartQuestionsAtOnceAreRefused(t *testing.T) {
	e := newEnv(t, releaseTxt)
	ctx := context.Background()
	m1, m2 := e.add(t, "search"), e.add(t, "export")
	e.queue(t, intake.TaskRequest{Task: "index", Milestone: m1.ID})
	e.queue(t, intake.TaskRequest{Task: "csv", Milestone: m2.ID})
	if _, err := e.svc.Propose(ctx, m1.ID); err != nil {
		t.Fatalf("Propose %s: %v", m1.ID, err)
	}
	if _, err := e.svc.Propose(ctx, m2.ID); !errors.Is(err, milestone.ErrRefused) {
		t.Errorf("second Propose while a start question is open: err = %v; want ErrRefused", err)
	}
}

// TestMS3StartQuestionActivatesTheMilestone checks one rule (see SCENARIOS MS-3).
func TestMS3StartQuestionActivatesTheMilestone(t *testing.T) {
	e := newEnv(t, releaseTxt)
	ctx := context.Background()
	m := e.add(t, "search")
	member := e.queue(t, intake.TaskRequest{Task: "index the docs", Milestone: m.ID, Size: model.SizeL})
	if member.State != model.TaskBacklog {
		t.Fatalf("member of a planned milestone is %s; want backlog", member.State)
	}
	if _, err := e.svc.Propose(ctx, "alpha-m9"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Propose of an unknown milestone: err = %v; want ErrNotFound", err)
	}
	start, err := e.svc.Propose(ctx, m.ID)
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	q := e.question(t, start)
	if q.Kind != model.QuestionMilestone || q.Recommended != 0 || len(q.Options) != 2 ||
		q.Options[0].Label != milestone.AnswerStart || !strings.Contains(q.Question, "index the docs") ||
		!strings.Contains(q.Question, "Recommendation: start") {
		t.Errorf("start question = %+v; want a milestone question with the task list recommending start", q)
	}
	e.answer(t, start, "1", "")
	if got := e.milestone(t, m.ID); got.State != model.MilestoneActive || got.ActivatedAt.IsZero() {
		t.Errorf("milestone = %+v; want active with ActivatedAt", got)
	}
	if got := e.task(t, member.ID).State; got != model.TaskQueued {
		t.Errorf("member state = %s; want queued", got)
	}
	if got := e.task(t, start).State; got != model.TaskDone {
		t.Errorf("start task state = %s; want done", got)
	}
}

// TestMS3HoldKeepsTheMilestonePlanned checks one rule (see SCENARIOS MS-3).
func TestMS3HoldKeepsTheMilestonePlanned(t *testing.T) {
	e := newEnv(t, releaseTxt)
	m := e.add(t, "search")
	member := e.queue(t, intake.TaskRequest{Task: "index", Milestone: m.ID})
	start, err := e.svc.Propose(context.Background(), m.ID)
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	e.answer(t, start, "2", "")
	if got := e.milestone(t, m.ID).State; got != model.MilestonePlanned {
		t.Errorf("held milestone = %s; want planned", got)
	}
	if got := e.task(t, start).State; got != model.TaskCanceled {
		t.Errorf("start task = %s; want canceled", got)
	}
	if got := e.task(t, member.ID).State; got != model.TaskBacklog {
		t.Errorf("member = %s; want backlog", got)
	}
}

// TestMS4MoveTaskInAndOut checks one rule (see SCENARIOS MS-4).
func TestMS4MoveTaskInAndOut(t *testing.T) {
	e := newEnv(t, releaseTxt)
	ctx := context.Background()
	planned := e.add(t, "search")
	task := e.queue(t, intake.TaskRequest{Task: "loose work"})
	to := planned.ID
	if err := e.svc.Move(ctx, task.ID, &to, model.SizeS); err != nil {
		t.Fatalf("Move into a planned milestone: %v", err)
	}
	got := e.task(t, task.ID)
	if got.Milestone != planned.ID || got.State != model.TaskBacklog || got.Size != model.SizeS {
		t.Errorf("moved task = %s %s %s; want %s backlog S", got.Milestone, got.State, got.Size, planned.ID)
	}
	none := model.MilestoneID("")
	if err := e.svc.Move(ctx, task.ID, &none, ""); err != nil {
		t.Fatalf("Move out: %v", err)
	}
	if got := e.task(t, task.ID); got.Milestone != "" {
		t.Errorf("moved-out task milestone = %q; want none", got.Milestone)
	}
	for _, tc := range []struct {
		name string
		to   *model.MilestoneID
		size model.Size
		want error
	}{
		{"nothing to change", nil, "", milestone.ErrRefused},
		{"unknown milestone", ptr(model.MilestoneID("alpha-m9")), "", milestone.ErrRefused},
		{"bad size", nil, "XL", milestone.ErrRefused},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := e.svc.Move(ctx, task.ID, tc.to, tc.size); !errors.Is(err, tc.want) {
				t.Errorf("Move: err = %v; want %v", err, tc.want)
			}
		})
	}
	plain := e.queue(t, intake.TaskRequest{Project: projPlain, Task: "plain work"})
	if err := e.svc.Move(ctx, plain.ID, &to, ""); !errors.Is(err, milestone.ErrNotEnabled) {
		t.Errorf("Move on a project without milestones: err = %v; want ErrNotEnabled", err)
	}
}

// TestMS4TaskAddWithMilestone checks one rule (see SCENARIOS MS-4).
func TestMS4TaskAddWithMilestone(t *testing.T) {
	e := newEnv(t, releaseTxt)
	ctx := context.Background()
	m, _ := e.started(t, "search", 1)
	got := e.queue(t, intake.TaskRequest{Task: "more search", Milestone: m.ID, Size: model.SizeS})
	if got.Milestone != m.ID || got.State != model.TaskQueued || got.Size != model.SizeS {
		t.Errorf("task = %s %s %s; want queued in %s, size S", got.Milestone, got.State, got.Size, m.ID)
	}
	for _, r := range []intake.TaskRequest{
		{Project: projMS, Task: "x", Milestone: "alpha-m9"},
		{Project: projPlain, Task: "x", Milestone: m.ID},
	} {
		if _, err := e.in.Enqueue(ctx, r); !errors.Is(err, intake.ErrInvalid) {
			t.Errorf("Enqueue %+v: err = %v; want ErrInvalid", r, err)
		}
	}
}

// TestMS5AllMergedQueuesTheAcceptance checks one rule (see SCENARIOS MS-5).
func TestMS5AllMergedQueuesTheAcceptance(t *testing.T) {
	e := newEnv(t, releaseTxt)
	m, members := e.started(t, "search", 2)
	e.finish(t, members[0].ID, nil)
	e.advance(t)
	if got := e.milestone(t, m.ID).State; got != model.MilestoneActive {
		t.Fatalf("with one task open the milestone is %s; want active", got)
	}
	e.finish(t, members[1].ID, nil)
	e.advance(t)
	if got := e.milestone(t, m.ID).State; got != model.MilestoneAccepting {
		t.Errorf("milestone = %s; want accepting", got)
	}
	acc := e.role(t, m.ID, model.LabelMilestoneAcceptance)
	if len(acc) != 1 || acc[0].Shape != model.ShapeAnalysis || acc[0].State != model.TaskQueued ||
		!strings.Contains(acc[0].Prompt, acceptText) {
		t.Errorf("acceptance tasks = %+v; want one queued analysis task with the acceptance instructions", acc)
	}
	e.advance(t)
	if n := len(e.role(t, m.ID, model.LabelMilestoneAcceptance)); n != 1 {
		t.Errorf("a second Advance queued %d acceptance tasks; want still 1", n)
	}
}

// TestMS6FailedAcceptanceQueuesFixTasks checks one rule (see SCENARIOS MS-6).
func TestMS6FailedAcceptanceQueuesFixTasks(t *testing.T) {
	e := newEnv(t, releaseTxt)
	m, acc := e.accepting(t)
	e.finish(t, acc.ID, &model.Result{Kind: model.ResultIssue, Issue: 42,
		Text: "search returns nothing for umlauts; - the export button is hidden on a phone"})
	e.advance(t)
	got := e.milestone(t, m.ID)
	if got.State != model.MilestoneActive || got.Rounds != 1 || !strings.Contains(got.Report, "#42") {
		t.Errorf("milestone = %+v; want active, round 1, the issue as its report", got)
	}
	tasks, err := e.st.MilestoneTasks(context.Background(), m.ID)
	if err != nil {
		t.Fatalf("MilestoneTasks: %v", err)
	}
	var fixes []string
	for _, task := range tasks {
		if model.MilestoneRole(task) == "" && task.State == model.TaskQueued {
			fixes = append(fixes, task.Title)
			if task.Size != model.SizeS || task.Priority != model.PriorityHigh {
				t.Errorf("fix task %s: size %s priority %v; want S and high", task.ID, task.Size, task.Priority)
			}
		}
	}
	want := []string{"search returns nothing for umlauts", "the export button is hidden on a phone"}
	if diff := cmp.Diff(want, fixes); diff != "" {
		t.Errorf("fix tasks (-want +got):\n%s", diff)
	}
	for _, task := range tasks {
		if model.MilestoneRole(task) == "" && task.State == model.TaskQueued {
			e.finish(t, task.ID, nil)
		}
	}
	e.advance(t)
	if n := len(e.role(t, m.ID, model.LabelMilestoneAcceptance)); n != 2 {
		t.Errorf("after the fixes merged: %d acceptance tasks; want a second run", n)
	}
}

// TestMS6AcceptanceWithoutVerdictAsksForChanges checks one rule (see SCENARIOS MS-6).
func TestMS6AcceptanceWithoutVerdictAsksForChanges(t *testing.T) {
	e := newEnv(t, releaseTxt)
	m, acc := e.accepting(t)
	e.finish(t, acc.ID, &model.Result{Kind: model.ResultDonePR, PR: 7})
	e.advance(t)
	accept := e.role(t, m.ID, model.LabelMilestoneAccept)
	if len(accept) != 1 {
		t.Fatalf("accept tasks = %d; want 1", len(accept))
	}
	if q := e.question(t, accept[0].ID); q.Recommended != 1 {
		t.Errorf("no-verdict question recommends option %d; want 1 (request changes)", q.Recommended)
	}
	if got := e.milestone(t, m.ID).State; got != model.MilestoneAccepting {
		t.Errorf("milestone = %s; want still accepting", got)
	}
}

// TestMS7PassedAcceptanceAsksTheOwner checks one rule (see SCENARIOS MS-7).
func TestMS7PassedAcceptanceAsksTheOwner(t *testing.T) {
	e := newEnv(t, releaseTxt)
	m, acc := e.accepting(t)
	e.finish(t, acc.ID, &model.Result{Kind: model.ResultNothing, Text: "docs/dev/reports/m1.md: 14 of 14 pass"})
	e.advance(t)
	accept := e.role(t, m.ID, model.LabelMilestoneAccept)
	if len(accept) != 1 {
		t.Fatalf("accept tasks = %d; want 1", len(accept))
	}
	q := e.question(t, accept[0].ID)
	if q.Kind != model.QuestionMilestone || q.Recommended != 0 || q.Options[0].Label != milestone.AnswerApprove ||
		!strings.Contains(q.Question, "14 of 14 pass") {
		t.Errorf("accept question = %+v; want approve recommended with the report", q)
	}
	e.advance(t)
	if n := len(e.role(t, m.ID, model.LabelMilestoneAccept)); n != 1 {
		t.Errorf("a second Advance asked %d accept questions; want still 1", n)
	}
	if _, err := e.own.AnswerText(context.Background(), accept[0].ID, "2", "", owner.Ref{}); err == nil {
		t.Errorf("request changes without text: err = nil; want a refusal")
	}
	e.answer(t, accept[0].ID, "1", "")
	if got := e.milestone(t, m.ID).State; got != model.MilestoneAccepted {
		t.Errorf("milestone = %s; want accepted", got)
	}
}

// TestMS7RequestedChangesReopenTheMilestone checks one rule (see SCENARIOS MS-7).
func TestMS7RequestedChangesReopenTheMilestone(t *testing.T) {
	e := newEnv(t, releaseTxt)
	m, acc := e.accepting(t)
	e.finish(t, acc.ID, &model.Result{Kind: model.ResultNothing, Text: "report.md: all pass"})
	e.advance(t)
	accept := e.role(t, m.ID, model.LabelMilestoneAccept)[0]
	e.answer(t, accept.ID, "2", "rename the search box label")
	got := e.milestone(t, m.ID)
	if got.State != model.MilestoneActive || got.Rounds != 1 {
		t.Errorf("milestone = %s round %d; want active round 1", got.State, got.Rounds)
	}
	open := 0
	tasks, err := e.st.MilestoneTasks(context.Background(), m.ID)
	if err != nil {
		t.Fatalf("MilestoneTasks: %v", err)
	}
	for _, task := range tasks {
		if model.MilestoneRole(task) == "" && task.State == model.TaskQueued && task.Title == "rename the search box label" {
			open++
		}
	}
	if open != 1 {
		t.Errorf("queued change tasks = %d; want 1", open)
	}
}

// TestMS8ReleaseTaskAfterTheApproval checks one rule (see SCENARIOS MS-8).
func TestMS8ReleaseTaskAfterTheApproval(t *testing.T) {
	e := newEnv(t, releaseTxt)
	m, acc := e.accepting(t)
	e.finish(t, acc.ID, &model.Result{Kind: model.ResultNothing, Text: reportPass})
	e.advance(t)
	e.answer(t, e.role(t, m.ID, model.LabelMilestoneAccept)[0].ID, "1", "")
	e.advance(t)
	rel := e.role(t, m.ID, model.LabelMilestoneRelease)
	if len(rel) != 1 || rel[0].Shape != model.ShapePR || !strings.Contains(rel[0].Prompt, releaseTxt) {
		t.Fatalf("release tasks = %+v; want one PR task with the release instructions", rel)
	}
	e.advance(t)
	if n := len(e.role(t, m.ID, model.LabelMilestoneRelease)); n != 1 {
		t.Errorf("a second Advance queued %d release tasks; want still 1", n)
	}
	if got := e.milestone(t, m.ID).State; got != model.MilestoneAccepted {
		t.Errorf("milestone with an open release = %s; want accepted", got)
	}
	e.finish(t, rel[0].ID, nil)
	e.advance(t)
	if got := e.milestone(t, m.ID); got.State != model.MilestoneClosed || got.Retro == "" {
		t.Errorf("milestone = %s, retro %q; want closed with a retro", got.State, got.Retro)
	}
}

// TestMS8NoReleaseConfigClosesAfterTheApproval checks one rule (see SCENARIOS MS-8).
func TestMS8NoReleaseConfigClosesAfterTheApproval(t *testing.T) {
	e := newEnv(t, "")
	m, acc := e.accepting(t)
	e.finish(t, acc.ID, &model.Result{Kind: model.ResultNothing, Text: reportPass})
	e.advance(t)
	e.answer(t, e.role(t, m.ID, model.LabelMilestoneAccept)[0].ID, "1", "")
	e.advance(t)
	if got := e.milestone(t, m.ID).State; got != model.MilestoneClosed {
		t.Errorf("milestone = %s; want closed", got)
	}
	if n := len(e.role(t, m.ID, model.LabelMilestoneRelease)); n != 0 {
		t.Errorf("release tasks = %d; want none", n)
	}
}

// TestMS9UnassignedWorkWaitsWhileAMilestoneIsOpen checks one rule (see SCENARIOS MS-9).
func TestMS9UnassignedWorkWaitsWhileAMilestoneIsOpen(t *testing.T) {
	e := newEnv(t, releaseTxt)
	if got := e.queue(t, intake.TaskRequest{Task: "before"}); got.State != model.TaskQueued {
		t.Errorf("work without an open milestone = %s; want queued", got.State)
	}
	_, members := e.started(t, "search", 1)
	for _, tc := range []struct {
		name string
		r    intake.TaskRequest
		want model.TaskState
	}{
		{"new work goes to the backlog", intake.TaskRequest{Task: "unrelated"}, model.TaskBacklog},
		{"a fix stays in the fix lane", intake.TaskRequest{Task: "fix it", FixFor: string(members[0].ID)},
			model.TaskQueued},
		{"a project without milestones is unchanged", intake.TaskRequest{Project: projPlain, Task: "plain"},
			model.TaskQueued},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := e.queue(t, tc.r); got.State != tc.want || got.Milestone != "" {
				t.Errorf("task = %s in %q; want %s without a milestone", got.State, got.Milestone, tc.want)
			}
		})
	}
}

// TestMS10CanceledMemberIsDropped checks one rule (see SCENARIOS MS-10).
func TestMS10CanceledMemberIsDropped(t *testing.T) {
	e := newEnv(t, releaseTxt)
	ctx := context.Background()
	m, members := e.started(t, "search", 3)
	if err := e.own.Cancel(ctx, members[0].ID, "", "not needed"); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if err := e.own.Cancel(ctx, members[1].ID, "", "too big"); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	repl := e.queue(t, intake.TaskRequest{Task: "smaller variant", Replaces: string(members[1].ID)})
	if got := e.task(t, repl.ID); got.Milestone != m.ID || got.State != model.TaskQueued {
		t.Errorf("replacement = %q %s; want queued in %s", got.Milestone, got.State, m.ID)
	}
	views, err := e.svc.List(ctx, projMS)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if p := views[0].Progress; p.Dropped != 2 || p.Total != 2 || p.Done != 0 {
		t.Errorf("progress = %+v; want 2 dropped, 0 of 2 done", p)
	}
	e.finish(t, members[2].ID, nil)
	e.finish(t, repl.ID, nil)
	e.advance(t)
	if got := e.milestone(t, m.ID).State; got != model.MilestoneAccepting {
		t.Errorf("milestone = %s; want accepting once the rest merged", got)
	}
}

// TestMS10AllMembersCanceledNeverAccepts checks one rule (see SCENARIOS MS-10).
func TestMS10AllMembersCanceledNeverAccepts(t *testing.T) {
	e := newEnv(t, releaseTxt)
	m, members := e.started(t, "search", 1)
	if err := e.own.Cancel(context.Background(), members[0].ID, "", "dropped"); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	e.advance(t)
	if got := e.milestone(t, m.ID).State; got != model.MilestoneActive {
		t.Errorf("milestone without a done task = %s; want active", got)
	}
}

// TestMS11FixDuringAcceptanceReopensTheMilestone checks one rule (see SCENARIOS MS-11).
func TestMS11FixDuringAcceptanceReopensTheMilestone(t *testing.T) {
	e := newEnv(t, releaseTxt)
	m, acc := e.accepting(t)
	fix := e.queue(t, intake.TaskRequest{Task: "fix a late bug", Milestone: m.ID})
	if got := e.milestone(t, m.ID).State; got != model.MilestoneActive {
		t.Errorf("milestone = %s; want active", got)
	}
	if got := e.task(t, acc.ID).State; got != model.TaskCanceled {
		t.Errorf("acceptance task = %s; want canceled", got)
	}
	e.finish(t, fix.ID, nil)
	e.advance(t)
	if n := len(e.role(t, m.ID, model.LabelMilestoneAcceptance)); n != 2 {
		t.Errorf("acceptance tasks = %d; want a new run after the fix", n)
	}
}

// TestMS11MoveDuringTheAcceptQuestionCancelsIt checks one rule (see SCENARIOS MS-11).
func TestMS11MoveDuringTheAcceptQuestionCancelsIt(t *testing.T) {
	e := newEnv(t, releaseTxt)
	m, acc := e.accepting(t)
	e.finish(t, acc.ID, &model.Result{Kind: model.ResultNothing, Text: reportPass})
	e.advance(t)
	accept := e.role(t, m.ID, model.LabelMilestoneAccept)[0]
	loose := e.queue(t, intake.TaskRequest{Task: "late", FixFor: string(acc.ID)})
	to := m.ID
	if err := e.svc.Move(context.Background(), loose.ID, &to, ""); err != nil {
		t.Fatalf("Move: %v", err)
	}
	if got := e.task(t, accept.ID).State; got != model.TaskCanceled {
		t.Errorf("accept task = %s; want canceled", got)
	}
	if got := e.milestone(t, m.ID).State; got != model.MilestoneActive {
		t.Errorf("milestone = %s; want active", got)
	}
}

// TestMS12ForecastFromThroughput checks one rule (see SCENARIOS MS-12).
func TestMS12ForecastFromThroughput(t *testing.T) {
	e := newEnv(t, releaseTxt)
	ctx := context.Background()
	for _, size := range []model.Size{model.SizeL, model.SizeL, model.SizeM, model.SizeM, model.SizeS, model.SizeS} {
		e.finish(t, e.queue(t, intake.TaskRequest{Task: "past " + string(size), Size: size}).ID, nil)
	}
	rate, err := e.svc.Throughput(ctx, projMS)
	if err != nil {
		t.Fatalf("Throughput: %v", err)
	}
	if want := 14.0 / milestone.ThroughputDays; rate != want {
		t.Errorf("throughput = %v; want %v points a day", rate, want)
	}
	m := e.add(t, "search")
	e.queue(t, intake.TaskRequest{Task: "a", Milestone: m.ID, Size: model.SizeL})
	e.queue(t, intake.TaskRequest{Task: "b", Milestone: m.ID})
	_, tasks, err := e.svc.Show(ctx, m.ID)
	if err != nil {
		t.Fatalf("Show: %v", err)
	}
	views, err := e.svc.List(ctx, projMS)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if p := views[0].Progress; p.PointsLeft != 6 || p.ForecastDays != 6 || len(tasks) != 2 {
		t.Errorf("progress = %+v of %d tasks; want 6 points, 6 days", p, len(tasks))
	}
	e.clk.Advance(milestone.ThroughputDays*24*time.Hour + time.Hour)
	if rate, err := e.svc.Throughput(ctx, projMS); err != nil || rate != 0 {
		t.Errorf("throughput after the window = %v, %v; want 0", rate, err)
	}
	if got := milestone.ForecastText(-1); got != "no forecast" {
		t.Errorf("ForecastText(-1) = %q", got)
	}
}

// TestMS13CloseWritesTheRetroAndProposesTheNext checks one rule (see SCENARIOS MS-13).
func TestMS13CloseWritesTheRetroAndProposesTheNext(t *testing.T) {
	e := newEnv(t, releaseTxt)
	ctx := context.Background()
	m, members := e.started(t, "search", 2)
	e.finish(t, members[0].ID, nil)
	next := e.add(t, "export")
	e.queue(t, intake.TaskRequest{Task: "csv", Milestone: next.ID})
	if err := e.svc.Close(ctx, m.ID, "scope moved"); err != nil {
		t.Fatalf("Close: %v", err)
	}
	got := e.milestone(t, m.ID)
	for _, want := range []string{"1 of 2 tasks done", "CI runs per PR", "fix rounds", "blockers"} {
		if !strings.Contains(got.Retro, want) {
			t.Errorf("retro %q lacks %q", got.Retro, want)
		}
	}
	if got.State != model.MilestoneClosed || got.ClosedAt.IsZero() {
		t.Errorf("milestone = %s closed at %v; want closed", got.State, got.ClosedAt)
	}
	if n := len(e.role(t, next.ID, model.LabelMilestoneStart)); n != 1 {
		t.Errorf("start questions of the next milestone = %d; want 1", n)
	}
	if err := e.svc.Close(ctx, m.ID, ""); !errors.Is(err, milestone.ErrRefused) {
		t.Errorf("second Close: err = %v; want ErrRefused", err)
	}
	evs, err := e.st.EventsAfter(ctx, 0, 1000)
	if err != nil {
		t.Fatalf("EventsAfter: %v", err)
	}
	found := false
	for _, ev := range evs {
		if ev.Type == model.EventMilestoneState && strings.Contains(ev.Detail, "retro "+string(m.ID)) {
			found = true
		}
	}
	if !found {
		t.Errorf("no milestone_state event carries the retro")
	}
}

// TestMS13CloseCancelsTheOpenAcceptance checks one rule (see SCENARIOS MS-13).
func TestMS13CloseCancelsTheOpenAcceptance(t *testing.T) {
	e := newEnv(t, releaseTxt)
	m, acc := e.accepting(t)
	if err := e.svc.Close(context.Background(), m.ID, ""); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := e.task(t, acc.ID).State; got != model.TaskCanceled {
		t.Errorf("acceptance task = %s; want canceled", got)
	}
}

func ptr[T any](v T) *T { return &v }
