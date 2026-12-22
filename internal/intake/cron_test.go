package intake

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

const (
	cronName  = "nightly"
	cronEvery = 24 * time.Hour
)

var cronStart = time.Date(2026, 11, 25, 3, 0, 0, 0, time.UTC)

// waitClock is a manual clock that reports every After call, so a test advances it only once Run waits.
type waitClock struct {
	*clock.Manual
	waits chan time.Duration
}

func (c *waitClock) After(d time.Duration) <-chan time.Time {
	ch := c.Manual.After(d)
	c.waits <- d
	return ch
}

func cronConfig() config.Config {
	cfg := testConfig()
	cfg.Triggers.Cron = map[string]config.Cron{
		cronName: {Project: projGH, Every: config.Duration(cronEvery), Task: "update the dependencies", Model: modelSonnet},
	}
	return cfg
}

func newCron(t *testing.T, cfg config.Config) (*Cron, *clock.Manual, *store.Store) {
	t.Helper()
	clk := clock.NewManual(cronStart)
	st := storetest.Open(t, clk)
	return &Cron{Config: cfg, Store: st, Intake: New(cfg, st), Clock: clk}, clk, st
}

func taskIDs(t *testing.T, st *store.Store) []model.TaskID {
	t.Helper()
	var ids []model.TaskID
	for _, tk := range openTasks(t, st) {
		ids = append(ids, tk.ID)
	}
	return ids
}

func armedDues(t *testing.T, st *store.Store) []time.Time {
	t.Helper()
	tms, err := st.ArmedTimers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var dues []time.Time
	for _, tm := range tms {
		dues = append(dues, tm.DueAt)
	}
	return dues
}

func cronID(due time.Time) model.TaskID {
	return CronTaskID(projGH, cronName, due)
}

func fire(t *testing.T, c *Cron) {
	t.Helper()
	if err := c.Fire(context.Background()); err != nil {
		t.Fatalf("Fire: %v", err)
	}
}

func TestCron(t *testing.T) {
	ctx := context.Background()

	t.Run("IN-4_once_per_due_across_two_dues", func(t *testing.T) {
		c, clk, st := newCron(t, cronConfig())
		if err := c.Arm(ctx); err != nil {
			t.Fatal(err)
		}
		fire(t, c)
		if ids := taskIDs(t, st); len(ids) != 0 {
			t.Fatalf("tasks before the first due: %v", ids)
		}
		first, second := cronStart.Add(cronEvery), cronStart.Add(2*cronEvery)
		clk.Advance(cronEvery)
		fire(t, c)
		fire(t, c)
		if d := cmp.Diff([]model.TaskID{cronID(first)}, taskIDs(t, st)); d != "" {
			t.Errorf("after the first due (-want +got):\n%s", d)
		}
		if d := cmp.Diff([]time.Time{second}, armedDues(t, st)); d != "" {
			t.Errorf("armed (-want +got):\n%s", d)
		}
		clk.Advance(cronEvery)
		fire(t, c)
		if d := cmp.Diff([]model.TaskID{cronID(first), cronID(second)}, taskIDs(t, st)); d != "" {
			t.Errorf("after the second due (-want +got):\n%s", d)
		}
		tk, err := st.Task(ctx, cronID(second))
		if err != nil || tk.Shape != model.ShapePR || tk.OwnerModel != modelSonnet || !tk.OwnerTask {
			t.Errorf("task = %+v, %v", tk, err)
		}
	})

	t.Run("IN-4_restart_rearms_nothing_twice", func(t *testing.T) {
		c, _, st := newCron(t, cronConfig())
		for range 2 {
			if err := c.Arm(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if got := armedDues(t, st); len(got) != 1 {
			t.Errorf("armed %v after two arms, want one timer", got)
		}
	})

	t.Run("IN-4_refire_after_a_crash_adds_nothing", func(t *testing.T) {
		c, clk, st := newCron(t, cronConfig())
		if err := c.Arm(ctx); err != nil {
			t.Fatal(err)
		}
		clk.Advance(cronEvery)
		due := cronStart.Add(cronEvery)
		if _, err := c.Intake.Enqueue(ctx, TaskRequest{ID: cronID(due), Project: projGH, Task: "x"}); err != nil {
			t.Fatal(err)
		}
		fire(t, c)
		if d := cmp.Diff([]model.TaskID{cronID(due)}, taskIDs(t, st)); d != "" {
			t.Errorf("tasks (-want +got):\n%s", d)
		}
		if d := cmp.Diff([]time.Time{due.Add(cronEvery)}, armedDues(t, st)); d != "" {
			t.Errorf("armed (-want +got):\n%s", d)
		}
	})

	t.Run("IN-4_missed_dues_fire_once", func(t *testing.T) {
		c, clk, st := newCron(t, cronConfig())
		if err := c.Arm(ctx); err != nil {
			t.Fatal(err)
		}
		clk.Advance(3*cronEvery + time.Hour)
		fire(t, c)
		if ids := taskIDs(t, st); len(ids) != 1 {
			t.Errorf("tasks after three missed dues: %v; want one", ids)
		}
		if d := cmp.Diff([]time.Time{cronStart.Add(4 * cronEvery)}, armedDues(t, st)); d != "" {
			t.Errorf("armed (-want +got):\n%s", d)
		}
	})

	t.Run("IN-4_removed_entry_is_disarmed", func(t *testing.T) {
		c, _, st := newCron(t, cronConfig())
		if err := c.Arm(ctx); err != nil {
			t.Fatal(err)
		}
		c.Config = testConfig()
		if err := c.Arm(ctx); err != nil {
			t.Fatal(err)
		}
		if got := armedDues(t, st); len(got) != 0 {
			t.Errorf("armed %v after the entry was removed, want none", got)
		}
	})

	t.Run("IN-4_run_fires_when_due", func(t *testing.T) {
		c, clk, st := newCron(t, cronConfig())
		wc := &waitClock{Manual: clk, waits: make(chan time.Duration, 1)}
		done := make(chan model.TaskID, 1)
		c.Clock = wc
		c.Intake = signalEnqueuer{Enqueuer: c.Intake, done: done}
		runCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		safego.Go(runCtx, slog.New(slog.DiscardHandler), c.Run)
		if d := <-wc.waits; d != cronEvery {
			t.Errorf("Run waits %s, want %s", d, cronEvery)
		}
		clk.Advance(cronEvery)
		if id := <-done; id != cronID(cronStart.Add(cronEvery)) {
			t.Errorf("enqueued %s", id)
		}
		<-wc.waits
		if ids := taskIDs(t, st); len(ids) != 1 {
			t.Errorf("tasks = %v; want one", ids)
		}
	})
}

const cronPrecheck = "test -f /var/run/ready"

func precheckConfig(grace time.Duration) config.Config {
	cfg := cronConfig()
	e := cfg.Triggers.Cron[cronName]
	e.Precheck = cronPrecheck
	e.Grace = config.Duration(grace)
	cfg.Triggers.Cron[cronName] = e
	return cfg
}

func precheckArgv() []string { return []string{"sh", "-c", cronPrecheck} }

func cronEvents(t *testing.T, st *store.Store, typ model.EventType) []model.Event {
	t.Helper()
	evs, err := st.EventsFiltered(context.Background(), store.EventsQuery{Type: typ, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func TestCronPrecheck(t *testing.T) {
	ctx := context.Background()
	due := cronStart.Add(cronEvery)

	setup := func(t *testing.T, cfg config.Config, reply testutil.Reply) (*Cron, *clock.Manual, *store.Store, *testutil.RecordingRunner) {
		t.Helper()
		c, clk, st := newCron(t, cfg)
		rec := testutil.NewRecordingRunner(t)
		rec.Expect(precheckArgv(), reply)
		c.Runner = runtime.Timed(rec, clk, slog.New(slog.DiscardHandler))
		if err := c.Arm(ctx); err != nil {
			t.Fatal(err)
		}
		clk.Advance(cronEvery)
		return c, clk, st, rec
	}

	t.Run("IN-19_precheck_passes_queues_the_task", func(t *testing.T) {
		c, _, st, rec := setup(t, precheckConfig(0), testutil.Reply{})
		fire(t, c)
		rec.Done()
		if d := cmp.Diff([]model.TaskID{cronID(due)}, taskIDs(t, st)); d != "" {
			t.Errorf("tasks (-want +got):\n%s", d)
		}
		if evs := cronEvents(t, st, model.EventSkippedPrecheck); len(evs) != 0 {
			t.Errorf("skipped_precheck events = %v, want none", evs)
		}
	})

	t.Run("IN-19_precheck_that_cannot_start_keeps_the_timer", func(t *testing.T) {
		c, _, st, _ := setup(t, precheckConfig(0), testutil.Reply{Err: errors.New("sh: not found")})
		if err := c.Fire(ctx); err == nil {
			t.Fatal("Fire = nil, want the start failure")
		}
		if ids := taskIDs(t, st); len(ids) != 0 {
			t.Errorf("tasks = %v, want none", ids)
		}
		if d := cmp.Diff([]time.Time{due}, armedDues(t, st)); d != "" {
			t.Errorf("armed (-want +got):\n%s", d)
		}
		if evs := cronEvents(t, st, model.EventSkippedPrecheck); len(evs) != 0 {
			t.Errorf("skipped_precheck events = %v, want none", evs)
		}
	})

	t.Run("IN-20_precheck_fails_skips_and_rearms", func(t *testing.T) {
		c, _, st, rec := setup(t, precheckConfig(0), testutil.Reply{ExitCode: 3})
		fire(t, c)
		rec.Done()
		if ids := taskIDs(t, st); len(ids) != 0 {
			t.Errorf("tasks = %v, want none", ids)
		}
		evs := cronEvents(t, st, model.EventSkippedPrecheck)
		if len(evs) != 1 || evs[0].Project != projGH || !strings.Contains(evs[0].Detail, cronName) ||
			!strings.Contains(evs[0].Detail, "code 3") {
			t.Errorf("skipped_precheck events = %+v, want one naming %s and code 3", evs, cronName)
		}
		if d := cmp.Diff([]time.Time{due.Add(cronEvery)}, armedDues(t, st)); d != "" {
			t.Errorf("armed (-want +got):\n%s", d)
		}
	})

	t.Run("IN-20_precheck_timeout_counts_as_a_skip", func(t *testing.T) {
		c, clk, st, rec := setup(t, precheckConfig(0), testutil.Reply{Hang: true})
		done := make(chan error, 1)
		safego.Go(ctx, slog.New(slog.DiscardHandler), func(ctx context.Context) { done <- c.Fire(ctx) })
		<-rec.Hung()
		clk.Advance(PrecheckTimeout)
		if err := <-done; err != nil {
			t.Fatalf("Fire: %v", err)
		}
		if ids := taskIDs(t, st); len(ids) != 0 {
			t.Errorf("tasks = %v, want none", ids)
		}
		evs := cronEvents(t, st, model.EventSkippedPrecheck)
		if len(evs) != 1 || !strings.Contains(evs[0].Detail, "timed out") {
			t.Errorf("skipped_precheck events = %+v, want one that says timed out", evs)
		}
		if d := cmp.Diff([]time.Time{due.Add(cronEvery)}, armedDues(t, st)); d != "" {
			t.Errorf("armed (-want +got):\n%s", d)
		}
	})
}

func TestCronGrace(t *testing.T) {
	ctx := context.Background()
	due := cronStart.Add(cronEvery)
	grace := 2 * time.Hour

	arm := func(t *testing.T, cfg config.Config, late time.Duration) (*Cron, *store.Store) {
		t.Helper()
		c, clk, st := newCron(t, cfg)
		if err := c.Arm(ctx); err != nil {
			t.Fatal(err)
		}
		clk.Advance(cronEvery + late)
		return c, st
	}

	t.Run("IN-21_missed_inside_grace_fires_once", func(t *testing.T) {
		cfg := cronConfig()
		e := cfg.Triggers.Cron[cronName]
		e.Grace = config.Duration(grace)
		cfg.Triggers.Cron[cronName] = e
		c, st := arm(t, cfg, grace)
		fire(t, c)
		if d := cmp.Diff([]model.TaskID{cronID(due)}, taskIDs(t, st)); d != "" {
			t.Errorf("tasks (-want +got):\n%s", d)
		}
		if evs := cronEvents(t, st, model.EventCronMissed); len(evs) != 0 {
			t.Errorf("cron_missed events = %v, want none", evs)
		}
	})

	t.Run("IN-21_missed_outside_grace_is_logged_not_fired", func(t *testing.T) {
		cfg := cronConfig()
		e := cfg.Triggers.Cron[cronName]
		e.Grace = config.Duration(grace)
		cfg.Triggers.Cron[cronName] = e
		c, st := arm(t, cfg, grace+time.Minute)
		fire(t, c)
		fire(t, c)
		if ids := taskIDs(t, st); len(ids) != 0 {
			t.Errorf("tasks = %v, want none", ids)
		}
		evs := cronEvents(t, st, model.EventCronMissed)
		if len(evs) != 1 || evs[0].Project != projGH || !strings.Contains(evs[0].Detail, cronName) {
			t.Errorf("cron_missed events = %+v, want one naming %s", evs, cronName)
		}
		if d := cmp.Diff([]time.Time{due.Add(cronEvery)}, armedDues(t, st)); d != "" {
			t.Errorf("armed (-want +got):\n%s", d)
		}
	})

	t.Run("IN-21_without_grace_a_missed_date_fires", func(t *testing.T) {
		c, st := arm(t, cronConfig(), 5*time.Hour)
		fire(t, c)
		if d := cmp.Diff([]model.TaskID{cronID(due)}, taskIDs(t, st)); d != "" {
			t.Errorf("tasks (-want +got):\n%s", d)
		}
	})

	t.Run("IN-21_missed_outside_grace_skips_the_precheck", func(t *testing.T) {
		cfg := precheckConfig(grace)
		c, st := arm(t, cfg, 3*grace)
		c.Runner = testutil.NewRecordingRunner(t)
		fire(t, c)
		if evs := cronEvents(t, st, model.EventCronMissed); len(evs) != 1 {
			t.Errorf("cron_missed events = %d, want one", len(evs))
		}
	})
}

func TestCronIsNeverRefusedIN26(t *testing.T) {
	t.Run("IN-26_a_thin_cron_task_is_queued", func(t *testing.T) {
		cfg := cronConfig()
		cfg.Projects[0].Intake = config.Intake{MinTextChars: thinMin, Strict: true}
		c, clk, st := newCron(t, cfg)
		if err := c.Arm(context.Background()); err != nil {
			t.Fatalf("Arm: %v", err)
		}
		clk.Advance(cronEvery)
		fire(t, c)
		if ids := taskIDs(t, st); len(ids) != 1 {
			t.Errorf("tasks = %v; want one", ids)
		}
	})
}
