package sched

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/quota"
	"github.com/polandy/fanin/internal/store"
)

// The queries of the pull's own reads, as a query fault matches them.
const (
	backlogQuery   = "FROM tasks WHERE state = ? AND project = ?"
	milestoneQuery = "FROM milestones WHERE project = ? AND state IN"
	needQuery      = "FROM token_usage u JOIN runs r"
	pauseQuery     = "WHERE project = ? AND consumed_at IS NULL"
	pulledQuery    = "FROM tasks t WHERE t.project = ? AND t.state NOT IN (?, ?, ?, ?)"
	// pullMilestone, pullHold and pullLane name the fixtures of the refusing reasons.
	pullMilestone = "search"
	pullHold      = "post-merge hook failed"
	pullLane      = "rest"
	// pullNoInstructions is an instructions_file no checkout has, so every start is refused.
	pullNoInstructions = "docs/none.md"
)

// pullConfig is testConfig whose alpha pulls fixes into slots slots, with room for every PR.
func pullConfig(slots int) config.Config {
	cfg := testConfig()
	p := &cfg.Projects[0]
	p.BacklogPull, p.MaxParallel, p.MaxActivePRs, p.MaxParkedPRs = config.BacklogPullFixes, slots, 9, 9
	return cfg
}

// parkedFix is a backlog owner task titled as a fix.
func parkedFix(id model.TaskID) model.Task {
	t := backlogTask(id)
	t.Title = "fix: " + string(id)
	return t
}

// pulled waits until fanin pulled each task of ids from the backlog and its first run works.
func (h *harness) pulled(ids ...model.TaskID) {
	h.t.Helper()
	h.marker()
	for _, id := range ids {
		h.until(h.runIn(RunID(id, 1), model.RunWorking))
		if got := h.events(id, model.EventTaskState); len(got) == 0 || got[0] != store.BacklogPullDetail {
			h.t.Errorf("task_state events of %s = %q, want the first to be %q", id, got, store.BacklogPullDetail)
		}
	}
}

// parkedStill checks that each task of ids is in the backlog with no run, no event past its creation and no question.
func (h *harness) parkedStill(ids ...model.TaskID) {
	h.t.Helper()
	for _, id := range ids {
		evs, err := h.st.Events(h.ctx(), id)
		if err != nil {
			h.t.Fatal(err)
		}
		asked := slices.ContainsFunc(h.openQuestions(), func(q model.OwnerQuestion) bool { return q.TaskID == id })
		if got := h.task(id).State; got != model.TaskBacklog || len(h.runs(id)) != 0 || len(evs) != 1 || asked {
			h.t.Errorf("task %s is %s with %d runs, %d events, asked %t; want it parked in the backlog untouched", id,
				got, len(h.runs(id)), len(evs)-1, asked)
		}
	}
}

// see SCENARIOS CH-120
func TestBacklogPull(t *testing.T) {
	parallel(t)
	t.Run("CH-120_each_free_slot_pulls_one_fix_and_no_more", func(t *testing.T) {
		h := newHarness(t, pullConfig(2))
		h.addTogether(parkedFix("f1"), parkedFix("f2"), parkedFix("f3"))
		h.start()
		h.pulled("f1", "f2")
		h.quiet()
		h.parkedStill("f3")
	})
	t.Run("CH-120_one_free_slot_pulls_the_fix_that_is_first_in_the_pick_order", func(t *testing.T) {
		h := newHarness(t, pullConfig(1))
		h.addTogether(parkedFix("f1"), highTask(parkedFix("f2")))
		h.start()
		h.pulled("f2")
		h.quiet()
		h.parkedStill("f1")
	})
	t.Run("CH-120_a_queued_task_that_can_start_goes_before_a_parked_fix_of_higher_priority", func(t *testing.T) {
		h := newHarness(t, pullConfig(1))
		h.addTogether(ownerTask("a1"), highTask(parkedFix("f1")))
		h.start()
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		h.quiet()
		h.parkedStill("f1")
		h.cancelTask("a1")
		h.pulled("f1")
	})
	t.Run("CH-120_a_queued_task_that_cannot_start_does_not_stop_the_pull", func(t *testing.T) {
		h := newHarness(t, pullConfig(1))
		waits := ownerTask("a1")
		waits.After = []model.TaskID{"b1"}
		h.addTogether(backlogTask("b1"), waits, parkedFix("f1"))
		h.start()
		h.pulled("f1")
		h.assertQueued("a1")
	})
	t.Run("CH-120_a_reserve_gap_scan_in_flight_pulls_nothing_and_the_step_after_it_pulls", func(t *testing.T) {
		cfg := pullConfig(1)
		cfg.Projects[0].ReserveNumbers = true
		h := newHarness(t, cfg)
		h.clashes = newFakeClashes()
		h.start()
		h.quiet()
		fix := parkedFix("f1")
		fix.Project, fix.Shape = projAlpha, model.ShapePR
		var during model.Task
		var err error
		h.onLoop(func(ctx context.Context) {
			p := h.alpha()
			if _, err = h.s.gapHeld(ctx, p); err != nil {
				return
			}
			if err = h.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				return tx.CreateTask(ctx, fix)
			}); err != nil {
				return
			}
			h.s.gaps.scans[p.Name]++
			if err = h.s.fillGapped(ctx, p); err == nil {
				during, err = h.st.Task(ctx, "f1")
			}
			h.s.gaps.scans[p.Name]--
		})
		if err != nil {
			t.Fatal(err)
		}
		if during.State != model.TaskBacklog {
			t.Errorf("f1 behind a gap scan in flight is %s, want it still in the backlog", during.State)
		}
		h.pulled("f1")
	})
	for _, mode := range []string{"", config.BacklogPullOff} {
		t.Run(fmt.Sprintf("CH-120_backlog_pull_%q_pulls_nothing", mode), func(t *testing.T) {
			cfg := pullConfig(2)
			cfg.Projects[0].BacklogPull = mode
			h := newHarness(t, cfg)
			h.addTogether(parkedFix("f1"), ownerTask("a1"))
			h.start()
			h.until(h.runIn(RunID("a1", 1), model.RunWorking))
			h.quiet()
			h.parkedStill("f1")
		})
	}
}

// see SCENARIOS CH-121
func TestBacklogPullTitles(t *testing.T) {
	parallel(t)
	typed := func(title string) func(*model.Task) { return func(t *model.Task) { t.Title = title } }
	rows := []struct {
		name string
		set  func(*model.Task)
		pull bool
	}{
		{"a_fix", typed("fix: a crash"), true},
		{"a_fix_with_a_scope", typed("fix(sched): a crash"), true},
		{"a_fix_behind_a_heading_mark", typed("# fix(sched): a crash"), true},
		{"a_perf", typed("perf: a faster read"), true},
		{"a_perf_with_a_scope", typed("perf(store): a faster read"), true},
		{"a_feature", typed("feat: a new view"), false},
		{"a_refactoring", typed("refactor(sched): split a file"), false},
		{"docs", typed("docs: a typo"), false},
		{"an_untyped_title", typed("fix the crash"), false},
		{"a_type_in_capitals", typed("Fix: a crash"), false},
		{"a_breaking_fix", typed("fix!: a crash"), false},
		{"a_type_that_only_starts_with_fix", typed("fixup: a crash"), false},
		{"a_fix_named_later_in_the_title", typed("chore: fix: a crash"), false},
		{"a_plan", func(t *model.Task) { t.Shape = model.ShapePlan }, false},
		{"an_analysis", func(t *model.Task) { t.Shape = model.ShapeAnalysis }, false},
		{"a_learn_task", func(t *model.Task) { t.Labels = []string{model.LabelLearn} }, false},
		{"a_task_of_a_planned_milestone", func(t *model.Task) { t.Milestone = "m" }, false},
	}
	var tasks []model.Task
	var pull, stay []model.TaskID
	for i, r := range rows {
		task := parkedFix(model.TaskID(fmt.Sprintf("t%02d", i)))
		r.set(&task)
		if tasks = append(tasks, task); r.pull {
			pull = append(pull, task.ID)
		} else {
			stay = append(stay, task.ID)
		}
	}
	h := newHarness(t, pullConfig(len(pull)+1))
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		m, err := tx.CreateMilestone(ctx, model.Milestone{Project: projAlpha, Title: pullMilestone, Goal: pullMilestone})
		for i := range tasks {
			if tasks[i].Milestone != "" {
				tasks[i].Milestone = m.ID
			}
		}
		for _, task := range tasks {
			task.Project, task.Shape = projAlpha, cmp.Or(task.Shape, model.ShapePR)
			if err == nil {
				err = tx.CreateTask(ctx, task)
			}
		}
		return err
	})
	h.start()
	h.pulled(pull...)
	h.quiet()
	for i, r := range rows {
		t.Run(fmt.Sprintf("CH-121_%s_pulled_%t", r.name, r.pull), func(t *testing.T) {
			if !r.pull {
				(&harness{t: t, st: h.st}).parkedStill(tasks[i].ID)
			} else if got := h.task(tasks[i].ID).State; got != model.TaskRunning {
				t.Errorf("task %q is %s, want it pulled and running", tasks[i].Title, got)
			}
		})
	}
	if len(stay)+len(pull) != len(rows) {
		t.Fatalf("rows = %d, pulled %d and parked %d", len(rows), len(pull), len(stay))
	}
}

// pullCheck is one reason that keeps parked fix f1 in the backlog while a slot is free.
type pullCheck struct {
	name string
	cfg  func(p *config.Project)
	// setup runs before the start and adds what refuses f1; it returns what lifts the reason, if anything does.
	setup func(h *harness, f1 model.Task) (lift func())
	// runs is the task that works beside the parked f1: the positive signal of the step that refused it.
	runs model.TaskID
}

func pullChecks() []pullCheck {
	holds := func(id model.TaskID, set func(*model.Task)) func(*harness, model.Task) func() {
		return func(h *harness, f1 model.Task) func() {
			holder := ownerTask(id)
			set(&f1)
			h.addTogether(holder, f1)
			return func() { h.cancelTask(id) }
		}
	}
	pr := func(state model.TaskState) func(*harness, model.Task) func() {
		return func(h *harness, f1 model.Task) func() {
			h.seedOpenPR("a1", state)
			h.addTask(f1)
			return func() { h.sql(`UPDATE tasks SET state = 'done' WHERE id = 'a1'`) }
		}
	}
	usage := func(r quota.Reading, err error) func(*harness, model.Task) func() {
		return func(h *harness, f1 model.Task) func() {
			u := newFakeUsage()
			u.set(kindCC, r, err)
			h.usageReader = u
			h.addTask(f1)
			return func() {
				u.set(kindCC, reading(0, epoch.Add(planReset), 0, epoch.Add(7*24*time.Hour)), nil)
				h.clk.Advance(quota.ReadEvery)
			}
		}
	}
	milestone := func(to ...model.MilestoneState) func(*harness, model.Task) func() {
		return func(h *harness, f1 model.Task) func() {
			var id model.MilestoneID
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				m, err := tx.CreateMilestone(ctx, model.Milestone{Project: projAlpha, Title: pullMilestone, Goal: pullMilestone})
				for _, st := range to {
					if err == nil {
						err = tx.SetMilestoneState(ctx, m.ID, st, "")
					}
				}
				id = m.ID
				return err
			})
			h.addTask(f1)
			return func() {
				h.tx(func(ctx context.Context, tx *store.Tx) error {
					return tx.SetMilestoneState(ctx, id, model.MilestoneClosed, "")
				})
			}
		}
	}
	metered := func(p *config.Project) {}
	return []pullCheck{
		{name: "an_after_that_is_not_met", runs: "f2", setup: func(h *harness, f1 model.Task) func() {
			f1.After = []model.TaskID{"b1"}
			h.addTogether(backlogTask("b1"), f1, parkedFix("f2"))
			return nil
		}},
		{name: "a_stop_hold", setup: func(h *harness, f1 model.Task) func() {
			h.addTask(f1)
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldStop, Reason: pullHold})
				return err
			})
			return h.liftHolds
		}},
		{name: "a_pending_pause", setup: func(h *harness, f1 model.Task) func() {
			h.addTask(f1)
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.RequestPause(ctx, projAlpha)
				return err
			})
			return func() { h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.Resume(ctx, projAlpha) }) }
		}},
		{name: "a_deploy_drain", setup: func(h *harness, f1 model.Task) func() {
			h.addTask(f1)
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.StartDeployDrain(ctx, time.Hour)
				return err
			})
			return func() { h.clk.Advance(time.Hour) }
		}},
		{name: "a_file_that_a_holder_reserves", runs: "a1", cfg: func(p *config.Project) {
			p.Serial, p.SerialParallel = true, config.SerialParallelDisjoint
		}, setup: func(h *harness, f1 model.Task) func() {
			holder := ownerTask("a1")
			holder.AllowedPaths, f1.AllowedPaths = []string{webPaths}, []string{"web/app.ts"}
			h.addTogether(holder, f1)
			return func() { h.cancelTask("a1") }
		}},
		{name: "the_active_PR_limit", cfg: func(p *config.Project) { p.MaxActivePRs = 1 }, setup: pr(model.TaskGating)},
		{name: "the_parked_PR_limit", cfg: func(p *config.Project) { p.MaxParkedPRs = 1 }, setup: pr(model.TaskPaused)},
		{name: "a_serial_project_that_a_task_holds", runs: "a1", cfg: func(p *config.Project) { p.Serial = true },
			setup: holds("a1", func(*model.Task) {})},
		{name: "a_busy_lane", runs: "a1", cfg: func(p *config.Project) {
			p.Serial, p.SerialParallel = true, config.SerialParallelLanes
			p.Lanes = []config.Lane{{Name: "ui", Paths: []string{webPaths}}, {Name: pullLane}}
		}, setup: func(h *harness, f1 model.Task) func() {
			h.addTask(inLane("a1", "ui"))
			f1.Lane = "ui"
			h.addTask(f1)
			return func() { h.cancelTask("a1") }
		}},
		{name: "a_plan_quota_that_is_low", cfg: metered,
			setup: usage(reading(90, epoch.Add(planReset), 10, epoch.Add(7*24*time.Hour)), nil)},
		{name: "a_plan_quota_that_cannot_be_read", cfg: metered, setup: usage(quota.Reading{}, errUsageDown)},
		{name: "no_worker_host_with_room", setup: func(h *harness, f1 model.Task) func() {
			var room atomic.Bool
			h.placer = &fakePlacer{answer: func(_ int, _ model.Task, p config.Project) (Placement, error) {
				if !room.Load() {
					return Placement{}, nil
				}
				return Placement{Host: hostName(p)}, nil
			}}
			h.addTask(f1)
			return func() { room.Store(true) }
		}},
		{name: "an_activated_milestone", setup: milestone(model.MilestoneActive)},
		{name: "a_milestone_in_acceptance", setup: milestone(model.MilestoneActive, model.MilestoneAccepting)},
	}
}

// see SCENARIOS CH-122
func TestBacklogPullChecks(t *testing.T) {
	parallel(t)
	for _, c := range pullChecks() {
		t.Run("CH-122_a_fix_stays_parked_behind_"+c.name, func(t *testing.T) {
			cfg := pullConfig(2)
			if strings.Contains(c.name, "quota") {
				cfg = usageConfig()
				cfg.Projects[0].BacklogPull, cfg.Projects[0].MaxActivePRs = config.BacklogPullFixes, 9
			}
			if c.cfg != nil {
				c.cfg(&cfg.Projects[0])
			}
			h := newHarness(t, cfg)
			lift := c.setup(h, parkedFix("f1"))
			h.start()
			if c.runs != "" {
				h.until(h.runIn(RunID(c.runs, 1), model.RunWorking))
			}
			h.noBackground()
			h.quiet()
			h.parkedStill("f1")
			if lift != nil {
				lift()
				h.pulled("f1")
			}
		})
	}
	t.Run("CH-122_a_milestone_that_is_only_planned_does_not_stop_the_pull", func(t *testing.T) {
		h := newHarness(t, pullConfig(1))
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.CreateMilestone(ctx, model.Milestone{Project: projAlpha, Title: pullMilestone, Goal: pullMilestone})
			return err
		})
		h.addTask(parkedFix("f1"))
		h.start()
		h.pulled("f1")
	})
	t.Run("CH-122_a_quota_that_cannot_be_read_is_logged_with_its_cause", func(t *testing.T) {
		cfg := usageConfig()
		cfg.Projects[0].BacklogPull = config.BacklogPullFixes
		h, u := usageHarness(t, cfg)
		u.set(kindCC, quota.Reading{}, errUsageDown)
		h.addTask(parkedFix("f1"))
		h.start()
		h.until(h.logged(QuotaUsageUnread))
		if got := h.logs.String(); !strings.Contains(got, errUsageDown.Error()) {
			t.Errorf("log = %q, want the cause %q", got, errUsageDown)
		}
		h.quiet()
		h.parkedStill("f1")
	})
	t.Run("CH-122_a_quota_that_is_still_being_read_pulls_nothing", func(t *testing.T) {
		h, u := usageHarness(t, usageConfig())
		u.set(kindCC, reading(0, epoch.Add(planReset), 0, epoch.Add(7*24*time.Hour)), nil)
		h.addTask(parkedFix("f1"))
		h.start()
		h.onLoop(func(ctx context.Context) {
			for _, when := range []string{"starts the read", "finds the read busy"} {
				if room, err := h.s.pullRunway(ctx, h.alpha(), h.task("f1")); room || err != nil {
					t.Errorf("pullRunway that %s = %t, %v, want no room", when, room, err)
				}
			}
		})
		h.noBackground()
		h.onLoop(func(ctx context.Context) {
			if room, err := h.s.pullRunway(ctx, h.alpha(), h.task("f1")); !room || err != nil {
				t.Errorf("pullRunway after the read = %t, %v, want room", room, err)
			}
		})
		if got := u.count(); got != 1 {
			t.Errorf("usage reads = %d, want 1", got)
		}
	})
}

// unreadView is a host whose project view cannot be read.
type unreadView struct{ admissionHost }

func (unreadView) view(context.Context, config.Project) (projectView, error) {
	return projectView{}, errStoreFault
}

// see SCENARIOS CH-123
func TestBacklogPullFaults(t *testing.T) {
	parallel(t)
	for name, query := range map[string]string{string(model.TaskBacklog): backlogQuery, "milestone": milestoneQuery,
		"pause": pauseQuery, "pulled_task": pulledQuery} {
		t.Run("CH-123_an_unreadable_"+name+"_read_pulls_nothing_and_is_logged_with_its_cause", func(t *testing.T) {
			h, q := queryFaulted(t, pullConfig(1))
			h.addTask(parkedFix("f1"))
			after := "" // the pull reads the pause and its pulled tasks right after the milestone
			if query == pauseQuery || query == pulledQuery {
				after = milestoneQuery
			}
			q.setAfter(after, query, 0)
			h.start()
			h.until(h.logged(BacklogPullUnread))
			if got := h.logs.String(); !strings.Contains(got, errStoreFault.Error()) {
				t.Errorf("log = %q, want the cause %q", got, errStoreFault)
			}
			h.parkedStill("f1")
			q.set("", 0)
			h.pulled("f1")
		})
	}
	t.Run("CH-123_an_unreadable_quota_need_pulls_nothing_and_is_logged_with_its_cause", func(t *testing.T) {
		cfg := usageConfig()
		cfg.Projects[0].BacklogPull = config.BacklogPullFixes
		h, q := queryFaulted(t, cfg)
		u := newFakeUsage()
		u.set(kindCC, reading(0, epoch.Add(planReset), 0, epoch.Add(7*24*time.Hour)), nil)
		h.usageReader = u
		h.addTask(parkedFix("f1"))
		q.set(needQuery, 0)
		h.start()
		h.until(h.logged(BacklogPullUnread))
		if got := h.logs.String(); !strings.Contains(got, errStoreFault.Error()) {
			t.Errorf("log = %q, want the cause %q", got, errStoreFault)
		}
		h.parkedStill("f1")
		q.set("", 0)
		h.pulled("f1")
	})
	t.Run("CH-123_a_task_dropped_between_the_read_and_the_move_is_not_queued", func(t *testing.T) {
		h := newHarness(t, pullConfig(1))
		var dropped atomic.Bool
		h.storeOpts = append(h.storeOpts, store.WithReadHook(func(query string) error {
			if !strings.Contains(query, milestoneQuery) || dropped.Swap(true) {
				return nil
			}
			db, err := h.rawDB()
			if err == nil {
				_, err = db.ExecContext(t.Context(), `UPDATE tasks SET state = 'canceled', phase = 'canceled' WHERE id = 'f1'`)
			}
			return err
		}))
		h.reopen()
		h.unchecked.Store(true)
		h.addTogether(parkedFix("f1"), parkedFix("f2"))
		h.start()
		h.pulled("f2")
		if got := h.task("f1").State; got != model.TaskCanceled || len(h.events("f1", model.EventTaskState)) != 0 {
			t.Errorf("f1 is %s with task_state events %q, want it canceled and never queued", got,
				h.events("f1", model.EventTaskState))
		}
	})
	for name, change := range map[string]string{
		"retitled_to_a_feature":          `UPDATE tasks SET title = 'feat: f1' WHERE id = 'f1'`,
		"moved_into_a_planned_milestone": `UPDATE tasks SET milestone = (SELECT id FROM milestones) WHERE id = 'f1'`,
		"behind_a_milestone_activated":   `UPDATE milestones SET state = 'active'`,
	} {
		t.Run("CH-123_a_task_"+name+"_between_the_probe_and_the_move_is_not_queued", func(t *testing.T) {
			h := newHarness(t, pullConfig(1))
			var changed atomic.Bool
			h.placer = &fakePlacer{answer: func(_ int, task model.Task, p config.Project) (Placement, error) {
				if task.ID != "f1" || changed.Swap(true) {
					return Placement{Host: hostName(p)}, nil
				}
				db, err := h.rawDB()
				if err == nil {
					_, err = db.ExecContext(t.Context(), change)
				}
				return Placement{Host: hostName(p)}, err
			}}
			h.unchecked.Store(true)
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.CreateMilestone(ctx, model.Milestone{Project: projAlpha, Title: pullMilestone, Goal: pullMilestone})
				return err
			})
			h.addTask(parkedFix("f1"))
			h.start()
			h.until(changed.Load)
			h.quiet()
			h.parkedStill("f1")
		})
	}
	for _, slots := range []int{1, 2} {
		left := func(h *harness, ids ...model.TaskID) (n int) {
			for _, id := range ids {
				if h.task(id).State != model.TaskBacklog {
					n++
				}
			}
			return n
		}
		t.Run(fmt.Sprintf("CH-123_a_refused_start_holds_the_next_pull_with_%d_slots", slots), func(t *testing.T) {
			cfg := pullConfig(slots)
			cfg.Projects[0].Path, cfg.Projects[0].InstructionsFile = t.TempDir(), pullNoInstructions
			h := newHarness(t, cfg)
			h.addTogether(parkedFix("f1"), parkedFix("f2"), parkedFix("f3"), parkedFix("f4"))
			h.start()
			h.until(h.taskIn("f1", model.TaskFailed))
			h.quiet()
			if got := left(h, "f1", "f2", "f3", "f4"); got != 1 {
				t.Errorf("%d tasks left the backlog behind a refused start, want only f1", got)
			}
		})
		t.Run(fmt.Sprintf("CH-123_a_refused_start_of_a_fix_that_ran_before_holds_the_next_pull_with_%d_slots", slots), func(t *testing.T) {
			cfg := pullConfig(slots)
			cfg.Projects[0].Path, cfg.Projects[0].InstructionsFile = t.TempDir(), pullNoInstructions
			h := newHarness(t, cfg)
			ids := []model.TaskID{"f1", "f2", "f3", "f4"}
			for _, id := range ids {
				h.addTask(parkedFix(id))
				h.tx(func(ctx context.Context, tx *store.Tx) error {
					run := RunID(id, 1)
					for _, to := range []model.TaskState{model.TaskQueued, model.TaskRunning} {
						if err := tx.SetTaskState(ctx, id, to, "promoted and started"); err != nil {
							return err
						}
					}
					if err := tx.CreateRun(ctx, model.Run{ID: run, TaskID: id, Number: 1, Slot: 1, Token: "t",
						State: model.RunStarting}); err != nil {
						return err
					}
					for _, to := range []model.RunState{model.RunWorking, model.RunFailed} {
						if err := tx.SetRunState(ctx, run, to, ""); err != nil {
							return err
						}
					}
					for _, to := range []model.TaskState{model.TaskQueued, model.TaskBacklog} {
						if err := tx.SetTaskState(ctx, id, to, "queued again and parked"); err != nil {
							return err
						}
					}
					return nil
				})
			}
			h.start()
			h.until(h.taskIn("f1", model.TaskFailed))
			h.quiet()
			if got := left(h, ids...); got != 1 {
				t.Errorf("%d tasks left the backlog behind a refused start, want only f1", got)
			}
		})
		t.Run(fmt.Sprintf("CH-123_a_start_that_met_a_network_outage_holds_the_next_pull_with_%d_slots", slots), func(t *testing.T) {
			cfg := pullConfig(slots)
			cfg.Projects[0].Gate.NetworkOutage = config.Duration(2 * time.Hour)
			h := newHarness(t, cfg)
			for range slots {
				h.wt.errs = append(h.wt.errs, errDNS)
			}
			ids := []model.TaskID{"f1", "f2", "f3", "f4", "f5", "f6", "f7", "f8"}
			for _, id := range ids {
				h.addTask(parkedFix(id))
			}
			h.start()
			for _, id := range ids[:slots] {
				h.until(func() bool {
					_, ok := h.timers(id)[TimerSpawnRetry]
					return ok && h.task(id).State == model.TaskQueued
				})
			}
			h.quiet()
			if got := left(h, ids...); got != slots {
				t.Errorf("%d tasks left the backlog behind %d failed starts, want one per slot", got, slots)
			}
		})
	}
	for _, slots := range []int{1, 2} {
		t.Run(fmt.Sprintf("CH-123_a_setup_that_fails_holds_the_next_pull_with_%d_slots", slots), func(t *testing.T) {
			cfg := pullConfig(slots)
			cfg.Projects[0].VerifyRun = setupConfig().Projects[0].VerifyRun
			h := newHarness(t, cfg)
			h.skills, h.installer = &fakeSkills{}, &fakeInstaller{err: errInstall}
			ids := []model.TaskID{"f1", "f2", "f3", "f4"}
			for _, id := range ids {
				fix := parkedFix(id)
				fix.Labels = []string{model.LabelVerifyMaintain}
				h.addTask(fix)
			}
			h.start()
			for _, id := range ids[:slots] {
				h.until(h.taskIn(id, model.TaskPaused))
			}
			h.quiet()
			h.parkedStill(ids[slots:]...)
		})
	}
	t.Run("CH-123_a_failed_move_leaves_the_task_in_the_backlog_and_the_next_step_tries_again", func(t *testing.T) {
		h := newHarness(t, pullConfig(1))
		h.addTask(parkedFix("f1"))
		h.sql(`CREATE TRIGGER fault_pull BEFORE UPDATE OF state ON tasks WHEN NEW.state = 'queued'
			BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
		h.start()
		h.until(h.logged(BacklogPullFailed))
		h.parkedStill("f1")
		h.sql(`DROP TRIGGER fault_pull`)
		h.pulled("f1")
	})
	t.Run("CH-123_a_host_that_cannot_answer_pulls_nothing", func(t *testing.T) {
		cfg := usageConfig()
		h, u := usageHarness(t, cfg)
		u.set(kindCC, reading(0, epoch.Add(planReset), 0, epoch.Add(7*24*time.Hour)), nil)
		h.addTask(parkedFix("f1"))
		h.start()
		h.onLoop(func(ctx context.Context) {
			p := h.alpha()
			p.BacklogPull = config.BacklogPullFixes
			noQuota, noView := h.s.Admission, h.s.Admission
			noQuota.host, noView.host = struct{ admissionHost }{h.s}, unreadView{h.s}
			if id, err := noQuota.pullable(ctx, p); id != "" || err != nil {
				t.Errorf("pullable on a host without the quota answer = %q, %v, want nothing", id, err)
			}
			if id, err := noView.pullable(ctx, p); id != "" || !errors.Is(err, errStoreFault) {
				t.Errorf("pullable on an unreadable view = %q, %v, want %v", id, err, errStoreFault)
			}
			wrong := h.task("f1")
			wrong.OwnerModel = "no-such-model"
			if room, err := h.s.pullRunway(ctx, p, wrong); room || err != nil {
				t.Errorf("pullRunway with a refused model = %t, %v, want no room", room, err)
			}
		})
		h.parkedStill("f1")
	})
	t.Run("CH-123_a_restart_between_the_move_and_the_start_leaves_an_ordinary_queued_task", func(t *testing.T) {
		h := newHarness(t, pullConfig(1))
		h.addTogether(parkedFix("f1"), parkedFix("f2"))
		if moved, err := h.st.PullBacklog(t.Context(), "f1", PullsTask); err != nil || !moved {
			t.Fatalf("PullBacklog = %t, %v, want moved", moved, err)
		}
		h.start()
		h.pulled("f1")
		h.quiet()
		h.parkedStill("f2")
	})
	t.Run("CH-123_a_pulled_task_that_has_not_started_holds_the_next_pull", func(t *testing.T) {
		h := newHarness(t, pullConfig(2))
		var room atomic.Bool
		h.placer = &fakePlacer{answer: func(n int, task model.Task, p config.Project) (Placement, error) {
			if task.ID == "f1" && n > 1 && !room.Load() {
				return Placement{}, nil
			}
			return Placement{Host: hostName(p)}, nil
		}}
		h.addTogether(parkedFix("f1"), parkedFix("f2"))
		h.start()
		h.until(func() bool { return h.task("f1").State == model.TaskQueued })
		h.quiet()
		h.assertQueued("f1")
		h.parkedStill("f2")
		room.Store(true)
		h.pulled("f1", "f2")
	})
}
