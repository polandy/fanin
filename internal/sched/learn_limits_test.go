package sched

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/learn"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// qTokens is the token sum of the learn limits.
const qTokens = "SUM(f.billable_tokens)"

// redsOfTasks appends one red of cause for each of n tasks named after prefix.
func (h *harness) redsOfTasks(prefix string, n int, cause model.RedCause) {
	h.t.Helper()
	for i := range n {
		h.appendEvents(learnRedOf(h.t, model.TaskID(prefix+strconv.Itoa(i)), 40+i, cause))
	}
}

// learnTasks reads the learn tasks of project alpha.
func (h *harness) learnTasks() []model.Task {
	h.t.Helper()
	all, err := h.st.ProjectTasks(h.t.Context(), projAlpha)
	if err != nil {
		h.t.Fatal(err)
	}
	var out []model.Task
	for _, t := range all {
		if slices.Contains(t.Labels, model.LabelLearn) {
			out = append(out, t)
		}
	}
	return out
}

// skips counts the logged skips of reason.
func (h *harness) skips(reason string) int {
	return strings.Count(h.logs.String(), "reason="+reason)
}

// limitsConfig is learnConfig with threshold 10.
func limitsConfig() config.Config {
	cfg := learnConfig(testConfig())
	cfg.Projects[0].Learn.Threshold = 10
	return cfg
}

func TestLR24DistinctTasks(t *testing.T) {
	parallel(t)
	t.Run("LR-24_five_reds_of_one_task_queue_nothing", func(t *testing.T) {
		h := newHarness(t, learnConfig(testConfig()))
		for range 5 {
			h.appendEvents(learnRedOf(t, "one", 40, model.RedLint))
		}
		h.redsOfTasks("t", 3, model.RedTest)
		h.start()
		h.learnOn(h.s.projects[0], model.RedLint)
		if got := h.learnRows(model.RedLint); len(got) != 0 {
			t.Errorf("lint rows = %+v, want none for one task", got)
		}
		if got := h.learnRows(model.RedTest); len(got) != 1 {
			t.Errorf("test rows = %+v, want the one of three tasks", got)
		}
	})
	t.Run("LR-24_ten_tasks_queue_one", func(t *testing.T) {
		h := newHarness(t, limitsConfig())
		h.redsOfTasks("t", 10, model.RedLint)
		h.start()
		h.learnOn(h.s.projects[0], model.RedLint)
		h.learnOn(h.s.projects[0], model.RedLint)
		rows := h.learnRows(model.RedLint)
		if len(rows) != 1 || rows[0].Count != 10 {
			t.Errorf("rows = %+v, want one queued by 10 tasks", rows)
		}
	})
}

func TestLR25OpenCap(t *testing.T) {
	parallel(t)
	t.Run("LR-25_a_second_cause_while_one_is_open_waits_and_logs_once", func(t *testing.T) {
		h := newHarness(t, learnConfig(testConfig()))
		h.redsOfTasks("l", 3, model.RedLint)
		h.start()
		h.learnOn(h.s.projects[0], model.RedLint)
		h.redsOfTasks("t", 3, model.RedTest)
		h.learnOn(h.s.projects[0], model.RedTest)
		h.learnOn(h.s.projects[0], model.RedTest)
		if got := h.learnTasks(); len(got) != 1 {
			t.Fatalf("learn tasks = %+v, want only the first", got)
		}
		if got := h.skips("limit_open"); got != 1 {
			t.Errorf("limit_open logged %d times, want once a day:\n%s", got, h.logs.String())
		}
		h.advance(24 * time.Hour)
		h.learnOn(h.s.projects[0], model.RedTest)
		if got := h.skips("limit_open"); got != 2 {
			t.Errorf("limit_open logged %d times after a day, want twice", got)
		}
	})
	t.Run("LR-25_the_cause_with_more_tasks_wins_the_free_slot", func(t *testing.T) {
		h := newHarness(t, learnConfig(testConfig()))
		h.redsOfTasks("l", 3, model.RedLint)
		h.redsOfTasks("t", 4, model.RedTest)
		h.start()
		h.learnOn(h.s.projects[0], model.RedLint)
		if got := h.learnRows(model.RedTest); len(got) != 1 {
			t.Errorf("test rows = %+v, want one", got)
		}
		if got := h.learnRows(model.RedLint); len(got) != 0 {
			t.Errorf("lint rows = %+v, want none", got)
		}
	})
	t.Run("LR-25_a_tie_takes_the_key_that_sorts_first", func(t *testing.T) {
		h := newHarness(t, learnConfig(testConfig()))
		h.redsOfTasks("t", 3, model.RedTest)
		h.redsOfTasks("l", 3, model.RedLint)
		h.start()
		h.learnOn(h.s.projects[0], model.RedTest)
		if got := h.learnRows(model.RedLint); len(got) != 1 {
			t.Errorf("lint rows = %+v, want one", got)
		}
	})
}

func TestLR26WeekCap(t *testing.T) {
	parallel(t)
	h := newHarness(t, learnConfig(testConfig()))
	for i := range 3 {
		h.addTask(model.Task{ID: model.TaskID("old" + strconv.Itoa(i)), State: model.TaskDone,
			Labels: []string{model.LabelLearn}})
	}
	h.redsOfTasks("l", 3, model.RedLint)
	h.start()
	h.learnOn(h.s.projects[0], model.RedLint)
	if got := h.learnRows(model.RedLint); len(got) != 0 || h.skips("limit_week") != 1 {
		t.Fatalf("rows = %+v, limit_week %d; want the fourth of the week refused", got, h.skips("limit_week"))
	}
	h.advance(7*24*time.Hour + time.Second)
	h.redsOfTasks("m", 3, model.RedLint)
	h.learnOn(h.s.projects[0], model.RedLint)
	if got := h.learnRows(model.RedLint); len(got) != 1 {
		t.Errorf("rows after a week = %+v, want one", got)
	}
}

// spentOn creates a learn task with a run that ended now and billed tokens.
func (r *learnRig) spentOn(id model.TaskID, tokens int64) {
	r.t.Helper()
	err := r.st.Transition(r.t.Context(), func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Title: learn.Title(model.RedLint), Shape: model.ShapePR,
			State: model.TaskDone, Labels: []string{model.LabelLearn}})
	})
	if err != nil {
		r.t.Fatal(err)
	}
	r.sql(`INSERT INTO run_facts (run_id, task_id, project, host, model, started_at, ended_at, state,
		implementation_tokens, fix_tokens, nudge_tokens, billable_tokens, facts_version)
		VALUES ('run-` + string(id) + `', '` + string(id) + `', 'alpha', 'h', 'm', 1, ` +
		strconv.FormatInt(epoch.UnixNano(), 10) + `, 'succeeded', 0, 0, 0, ` + strconv.FormatInt(tokens, 10) + `, 1)`)
	r.s.d.Clock.(interface{ Advance(time.Duration) }).Advance(time.Minute)
}

func TestLR27TokenCap(t *testing.T) {
	t.Run("LR-27_a_sum_over_the_budget_is_refused", func(t *testing.T) {
		r := newLearnRig(t, nil)
		r.spentOn("spent", 1001)
		r.reds(3, model.RedLint)
		p := learnProject()
		p.Learn.MaxTokensPerWeek = 1000
		if err := r.s.learn(t.Context(), p, model.RedLint); err != nil {
			t.Fatal(err)
		}
		if got := r.rows(); len(got) != 0 {
			t.Fatalf("rows = %+v, want none over the budget", got)
		}
		p.Learn.MaxTokensPerWeek = 2000
		if err := r.s.learn(t.Context(), p, model.RedLint); err != nil {
			t.Fatal(err)
		}
		if got := r.rows(); len(got) != 1 {
			t.Errorf("rows = %+v, want one inside the budget", got)
		}
	})
	t.Run("LR-27_an_unreadable_sum_is_refused_with_an_error", func(t *testing.T) {
		r := newLearnRig(t, nil)
		r.reds(3, model.RedLint)
		r.failQuery(qTokens, 1)
		if err := r.s.learn(t.Context(), learnProject(), model.RedLint); !errors.Is(err, errStoreFault) {
			t.Errorf("learn = %v, want the store fault", err)
		}
		r.failQuery("", 0)
		if got := r.rows(); len(got) != 0 {
			t.Errorf("rows = %+v, want none", got)
		}
	})
}

// ineffectivePair merges a fix and its follow-up of lint, both judged ineffective.
func (h *harness) ineffectivePair() {
	h.t.Helper()
	h.learnRow("fix", model.RedLint, model.LearnFix, "")
	h.clk.Advance(time.Hour)
	h.learnRow("follow", model.RedLint, model.LearnFollowUp, "fix")
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetLearnVerdict(ctx, "fix", model.VerdictIneffective, 0); err != nil {
			return err
		}
		return tx.SetLearnVerdict(ctx, "follow", model.VerdictIneffective, 0)
	})
}

// TestLR28Breaker: see SCENARIOS LR-28.
func TestLR28Breaker(t *testing.T) {
	parallel(t)
	h := newHarness(t, learnConfig(testConfig()))
	h.ineffectivePair()
	h.clk.Advance(8 * 24 * time.Hour)
	h.redsOfTasks("t", 3, model.RedTest)
	h.start()
	h.learnOn(h.s.projects[0], model.RedTest)
	h.learnOn(h.s.projects[0], model.RedTest)
	if got := h.learnRows(model.RedTest); len(got) != 0 || h.skips("breaker") != 1 {
		t.Fatalf("rows = %+v, breaker %d; want nothing queued", got, h.skips("breaker"))
	}
	notes := h.nt.sent()
	if len(notes) != 1 || notes[0].Key == "" || notes[0].State == "" {
		t.Fatalf("notes = %+v, want one with key and state", notes)
	}
	h.advance(3 * 7 * 24 * time.Hour)
	h.redsOfTasks("u", 3, model.RedTest)
	h.learnOn(h.s.projects[0], model.RedTest)
	if got := h.learnRows(model.RedTest); len(got) != 1 {
		t.Errorf("rows after 4 windows = %+v, want one", got)
	}
}

func TestLR28TheRevertIsQueuedWhileTheBreakerIsOpen(t *testing.T) {
	parallel(t)
	h := newHarness(t, evalConfig())
	h.learnRow("older", model.RedTest, model.LearnFix, "")
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.SetLearnVerdict(ctx, "older", model.VerdictIneffective, 0)
	})
	h.start()
	h.fixHistory("follow", model.LearnFollowUp, "", 12, 10)
	h.evaluate()
	rows := h.learnRows(model.RedLint)
	if len(rows) != 2 || rows[1].Kind != model.LearnRevert {
		t.Errorf("lint rows = %+v, want the revert queued", rows)
	}
}

// TestLR29LearnTasksExcluded: see SCENARIOS LR-29.
func TestLR29LearnTasksExcluded(t *testing.T) {
	parallel(t)
	h := newHarness(t, limitsConfig())
	for i := range 10 {
		labels := []string{model.LabelLearn}
		if i%2 == 0 {
			labels = append(labels, learn.LabelCurate)
		}
		h.addTask(model.Task{ID: model.TaskID("t" + strconv.Itoa(i)), State: model.TaskDone, Labels: labels})
	}
	h.redsOfTasks("t", 10, model.RedLint)
	h.redsOfTasks("x", 10, model.RedTest)
	h.start()
	p := h.s.projects[0]
	p.Learn.MaxPerWeek = 20
	h.learnOn(p, model.RedLint)
	if got := h.learnRows(model.RedLint); len(got) != 0 {
		t.Errorf("lint rows = %+v, want none for learn tasks", got)
	}
	if got := h.learnRows(model.RedTest); len(got) != 1 {
		t.Errorf("test rows = %+v, want one for ordinary tasks", got)
	}
}

// TestLR30Priority: see SCENARIOS LR-30.
func TestLR30Priority(t *testing.T) {
	parallel(t)
	h := newHarness(t, learnConfig(testConfig()))
	h.lintReds(3)
	h.start()
	h.learnOn(h.s.projects[0], model.RedLint)
	got := h.learnTasks()
	if len(got) != 1 || got[0].Priority != model.PriorityHigh {
		t.Errorf("learn tasks = %+v, want one of priority high", got)
	}
}

func TestLR30NoStartPassOnASoftFullHost(t *testing.T) {
	ranks := map[string]model.ProjectRank{"learner": model.RankNormal, "high": model.RankNormal}
	h, j := holdHarness(t, ranks)
	j.read(1.2, 500)
	queued := ownerTask("l1")
	queued.Priority, queued.Labels = model.PriorityHigh, []string{model.LabelLearn}
	h.addTask(inProject(queued, "learner"))
	h.start()
	h.until(func() bool { return len(h.waitsOf("l1", model.WaitHostFull)) > 0 })
	high := ownerTask("h1")
	high.Priority = model.PriorityHigh
	h.addTask(inProject(high, "high"))
	h.until(h.runIn(RunID("h1", 1), model.RunWorking))
	h.quiet()
	if len(h.runs("l1")) != 0 {
		t.Error("the learn task passed a soft-full host")
	}
}

func TestLR29InterventionsCountTasks(t *testing.T) {
	parallel(t)
	cause := model.RedCause(model.InterventionHoldAdd)
	h := newHarness(t, learnConfig(testConfig()))
	for range 3 {
		h.appendEvents(interventionOf("same", model.InterventionHoldAdd))
		h.appendEvents(interventionOf("", model.InterventionHoldAdd))
	}
	h.redsOfTasks("t", 3, model.RedTest)
	h.start()
	h.learnOn(h.s.projects[0], model.RedTest)
	if got := h.learnRows(cause); len(got) != 0 {
		t.Errorf("rows = %+v, want none for one task and task-less interventions", got)
	}
	if got := h.learnRows(model.RedTest); len(got) != 1 {
		t.Errorf("test rows = %+v, want one", got)
	}
}

func TestLR26FollowUpAndCurateKeepTheLimits(t *testing.T) {
	t.Run("LR-26_a_follow_up_over_the_week_cap_waits_unjudged", func(t *testing.T) {
		h := newHarness(t, evalConfig())
		h.doneTasks("b", 10)
		h.lintRedsOf("old", 6)
		h.learnRow("fix", model.RedLint, model.LearnFix, "")
		h.clk.Advance(evalWindow)
		h.doneTasks("a", 10)
		h.lintRedsOf("new", 12)
		for i := range 3 {
			h.addTask(model.Task{ID: model.TaskID("new" + strconv.Itoa(i)), State: model.TaskDone,
				Labels: []string{model.LabelLearn}})
		}
		h.start()
		h.evaluate()
		if got := h.learnRows(model.RedLint); len(got) != 1 || got[0].Verdict != "" {
			t.Errorf("rows = %+v, want the fix unjudged and no follow-up", got)
		}
		if got := h.skips("limit_week"); got != 1 {
			t.Errorf("limit_week logged %d times, want once:\n%s", got, h.logs.String())
		}
	})
	t.Run("LR-25_curate_waits_for_a_free_slot", func(t *testing.T) {
		r := newLearnRig(t, nil)
		r.merged("fix", model.RedLint)
		if err := r.st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "busy", Project: projAlpha, Title: learn.Title(model.RedLint), Shape: model.ShapePR,
				Labels: []string{model.LabelLearn}})
		}); err != nil {
			t.Fatal(err)
		}
		if err := r.s.curate(t.Context(), curateProject(1)); err != nil {
			t.Fatal(err)
		}
		if got := r.curates(); len(got) != 0 {
			t.Errorf("curate tasks = %+v, want none while a learn task is open", got)
		}
		p := curateProject(1)
		p.Learn.MaxOpen = 2
		if err := r.s.curate(t.Context(), p); err != nil {
			t.Fatal(err)
		}
		if got := r.curates(); len(got) != 1 || got[0].Priority != model.PriorityHigh {
			t.Errorf("curate tasks = %+v, want one of priority high", got)
		}
	})
}

func TestLR28AMergedRevertSendsOneNote(t *testing.T) {
	r := newLearnRig(t, nil)
	nt := &fakeNotifier{}
	r.s.d.Notify = nt
	if err := r.st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
		const revert, plain = model.TaskID("rev"), model.TaskID("plain")
		for id, kind := range map[model.TaskID]model.LearnKind{revert: model.LearnRevert, plain: model.LearnFix} {
			if err := tx.CreateTask(ctx, model.Task{ID: id, Project: projAlpha, Title: learn.Title(model.RedLint), Shape: model.ShapePR,
				State: model.TaskPostMerge, Labels: []string{model.LabelLearn}}); err != nil {
				return err
			}
			if err := tx.CreateLearn(ctx, model.LearnTask{TaskID: id, Project: projAlpha, Cause: model.RedLint,
				Window: evalWindow, Kind: kind}); err != nil {
				return err
			}
			if err := tx.MarkLearnMerged(ctx, id, "c-"+string(id)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	p := learnProject()
	p.Lessons.MemoryChars = 0
	r.s.learnFrom(t.Context(), mergeJob{p: p, run: model.Run{TaskID: "plain"}})
	r.s.learnFrom(t.Context(), mergeJob{p: p, run: model.Run{TaskID: "rev"}})
	notes := nt.sent()
	if len(notes) != 1 || notes[0].TaskID != "rev" || notes[0].Key == "" || notes[0].State == "" {
		t.Errorf("notes = %+v, want one for the merged revert", notes)
	}
}

// TestLR9BeforeCountsReds: the row keeps the cause's reds, the task text the tasks (SCENARIOS LR-9).
func TestLR9BeforeCountsReds(t *testing.T) {
	parallel(t)
	h := newHarness(t, learnConfig(testConfig()))
	h.redsOfTasks("l", 3, model.RedLint)
	h.appendEvents(learnRedOf(t, "l0", 40, model.RedLint))
	h.start()
	h.learnOn(h.s.projects[0], model.RedLint)
	rows, tasks := h.learnRows(model.RedLint), h.learnTasks()
	if len(rows) != 1 || rows[0].Count != 4 {
		t.Errorf("rows = %+v, want one counting 4 reds", rows)
	}
	if len(tasks) != 1 || !strings.Contains(tasks[0].Prompt, "in 3 tasks") {
		t.Errorf("learn tasks = %+v, want a text naming 3 tasks", tasks)
	}
}

// TestLR28TheFixBeingJudgedOpensTheBreaker: its verdict is recorded and no follow-up queued (SCENARIOS LR-28).
func TestLR28TheFixBeingJudgedOpensTheBreaker(t *testing.T) {
	parallel(t)
	h := newHarness(t, evalConfig())
	h.learnRow("older", model.RedTest, model.LearnFix, "")
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.SetLearnVerdict(ctx, "older", model.VerdictIneffective, 0)
	})
	h.start()
	h.fixHistory("fix", model.LearnFix, "", 12, 10)
	h.evaluate()
	if v, _ := h.verdictOf("fix"); v != model.VerdictIneffective {
		t.Errorf("verdict = %q, want ineffective", v)
	}
	if got := h.learnRows(model.RedLint); len(got) != 1 {
		t.Errorf("lint rows = %+v, want no follow-up", got)
	}
	if got := h.skips("breaker"); got != 1 {
		t.Errorf("breaker logged %d times, want once:\n%s", got, h.logs.String())
	}
}

// TestLR30ALearnPRYieldsAClash: a learn task's high priority keeps no contested slot (SCENARIOS LR-30).
func TestLR30ALearnPRYieldsAClash(t *testing.T) {
	parallel(t)
	fc := newFakeClashes()
	fc.set(10, adrEarly)
	fc.set(20, adrLater)
	h := newHarness(t, mergeConfig())
	h.clashes = fc
	h.seedPR("c1", model.TaskGating, model.PriorityNormal, 10)
	h.seedPR("c2", model.TaskGating, model.PriorityHigh, 20)
	h.sql(`UPDATE tasks SET labels = '["learn"]' WHERE id = 'c2'`)
	h.start()
	notes, err := h.s.clashRead(t.Context(), h.alpha(), 10)
	if err != nil {
		t.Fatalf("clashRead = %v", err)
	}
	if len(notes) != 1 || notes[0].c.Keep.Task != "c1" {
		t.Errorf("clash notes = %+v, want one kept by the older c1", notes)
	}
}
