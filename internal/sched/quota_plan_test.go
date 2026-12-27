package sched

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/quota"
)

// The usage block of the quota-aware tests: 10M tokens per 5 hours, 100M per week, 3M per run.
const (
	planFiveHour = 10_000_000
	planWeekly   = 100_000_000
	planNeed     = 3_000_000
	planRecheck  = 10 * time.Minute
	planReset    = 2 * time.Hour
)

var errUsageDown = errors.New("usage endpoint down")

// fakeUsage answers each kind's reading or error and counts the reads.
type fakeUsage struct {
	mu       sync.Mutex
	readings map[string]quota.Reading
	errs     map[string]error
	reads    int
	// started gets a signal at each read and hold keeps the read open until it is closed, when set.
	started, hold chan struct{}
}

func newFakeUsage() *fakeUsage {
	return &fakeUsage{readings: map[string]quota.Reading{}, errs: map[string]error{}}
}

func (f *fakeUsage) Read(_ context.Context, kind string, _ config.Usage) (quota.Reading, error) {
	offLoop("Usage.Read")
	if f.hold != nil {
		f.started <- struct{}{}
		<-f.hold
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if err := f.errs[kind]; err != nil {
		return quota.Reading{}, err
	}
	r, ok := f.readings[kind]
	if !ok {
		return quota.Reading{}, quota.ErrUsageUnknown
	}
	return r, nil
}

func (f *fakeUsage) set(kind string, r quota.Reading, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readings[kind], f.errs[kind] = r, err
}

func (f *fakeUsage) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

// reading is a five_hour and a weekly window at the given use, resetting at the given times, plus scoped windows.
func reading(five float64, fiveReset time.Time, weekly float64, weeklyReset time.Time, scoped ...quota.Window) quota.Reading {
	return quota.Reading{Windows: append([]quota.Window{
		{Name: quota.WindowFiveHour, UsedPct: five, ResetsAt: fiveReset},
		{Name: quota.WindowWeekly, UsedPct: weekly, ResetsAt: weeklyReset}}, scoped...)}
}

// usageConfig is testConfig with a usage block on the claude kind and the given fallback list on alpha.
func usageConfig(fallback ...config.QuotaCandidate) config.Config {
	cfg := testConfig()
	k := cfg.WorkerKinds[kindCC]
	k.Usage = &config.Usage{Command: []string{"claude-usage"}, FiveHourTokens: planFiveHour, WeeklyTokens: planWeekly,
		NeedTokens: planNeed, WarnPct: config.DefaultUsageWarnPct, Recheck: config.Duration(planRecheck)}
	cfg.WorkerKinds[kindCC] = k
	cfg.Projects[0].QuotaFallback = fallback
	return cfg
}

func usageHarness(t *testing.T, cfg config.Config) (*harness, *fakeUsage) {
	t.Helper()
	h := newHarness(t, cfg)
	u := newFakeUsage()
	h.usageReader = u
	return h, u
}

// planned waits for n model_quota_planned events of a1 and returns them.
func (h *harness) planned(id model.TaskID, n int) []string {
	h.t.Helper()
	h.until(func() bool { return len(h.events(id, model.EventModelQuotaPlanned)) >= n })
	return h.events(id, model.EventModelQuotaPlanned)
}

// assertHeld checks that a held task is still queued with no run and no failure.
func (h *harness) assertHeld(id model.TaskID) {
	h.t.Helper()
	if got := h.runs(id); len(got) != 0 {
		h.t.Errorf("runs of %s = %d, want none during the planned wait", id, len(got))
	}
	if got := h.task(id).State; got != model.TaskQueued {
		h.t.Errorf("task %s = %s, want queued", id, got)
	}
}

func TestQuotaPlanUnknown(t *testing.T) {
	parallel(t)
	t.Run("QD-4_an_unreadable_usage_holds_dispatch_and_reads_again_after_recheck", func(t *testing.T) {
		h, u := usageHarness(t, usageConfig())
		u.set(kindCC, quota.Reading{}, errUsageDown)
		h.start()
		h.addTask(ownerTask("a1"))
		want := []string{quota.DescribeUnknown(kindCC, h.clk.Now().Add(planRecheck))}
		if got := h.planned("a1", 1); !cmp.Equal(got, want) {
			t.Errorf("model_quota_planned = %q, want %q", got, want)
		}
		h.quiet()
		h.assertHeld("a1")
		waits, err := h.st.QueueWaits(t.Context(), projAlpha)
		if err != nil {
			t.Fatal(err)
		}
		if got := waits["a1"]; got != model.WaitModelQuota {
			t.Errorf("wait kind = %q, want %q", got, model.WaitModelQuota)
		}
		if got := model.WaitModelQuota.Class(); got != model.WaitPlanned {
			t.Errorf("wait class = %q, want planned", got)
		}

		now := h.clk.Now()
		u.set(kindCC, reading(10, now.Add(planReset), 10, now.Add(7*24*time.Hour)), nil)
		h.clk.Advance(planRecheck)
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		if got := h.events("a1", model.EventModelQuotaPlanned); len(got) != 1 {
			t.Errorf("model_quota_planned = %q, want only the first", got)
		}
	})
}

func TestQuotaPlanReading(t *testing.T) {
	parallel(t)
	t.Run("QD-4_a_step_during_the_usage_read_passes_the_task_over_until_the_answer", func(t *testing.T) {
		h, u := usageHarness(t, usageConfig())
		now := h.clk.Now()
		u.set(kindCC, reading(10, now.Add(planReset), 10, now.Add(7*24*time.Hour)), nil)
		u.started, u.hold = make(chan struct{}, 1), make(chan struct{})
		release := sync.OnceFunc(func() { close(u.hold) })
		h.start()
		t.Cleanup(release)
		h.addTask(ownerTask("a1"))
		<-u.started
		h.quiet()
		var skips bool
		h.onLoop(func(context.Context) { skips = h.s.quotaSkips("a1") })
		if !skips {
			t.Error("quotaSkips(a1) = false, want true while its usage is being read")
		}
		h.assertHeld("a1")
		release()
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		if got := u.count(); got != 1 {
			t.Errorf("usage reads = %d, want 1", got)
		}
	})
}

func TestQuotaPlanRunway(t *testing.T) {
	parallel(t)
	t.Run("QD-5_a_short_runway_waits_for_the_reset_without_a_spent_run", func(t *testing.T) {
		h, u := usageHarness(t, usageConfig())
		now := h.clk.Now()
		reset := now.Add(planReset)
		u.set(kindCC, reading(90, reset, 10, now.Add(7*24*time.Hour)), nil)
		h.start()
		h.addTask(ownerTask("a1"))
		short := quota.Shortfall{Window: quota.WindowFiveHour, Runway: planFiveHour / 10, Need: planNeed, Until: reset}
		want := []string{short.Describe(kindCC)}
		if got := h.planned("a1", 1); !cmp.Equal(got, want) {
			t.Errorf("model_quota_planned = %q, want %q", got, want)
		}
		h.advance(time.Hour)
		h.assertHeld("a1")
		if got := h.events("a1", model.EventModelQuotaPlanned); len(got) != 1 {
			t.Errorf("model_quota_planned = %q, want one per wait", got)
		}

		u.set(kindCC, reading(0, reset.Add(5*time.Hour), 12, now.Add(7*24*time.Hour)), nil)
		h.clk.Advance(reset.Sub(h.clk.Now()))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
	})

	t.Run("QD-5_a_short_window_whose_reset_is_past_waits_for_the_next_reading", func(t *testing.T) {
		h, u := usageHarness(t, usageConfig())
		now := h.clk.Now()
		u.set(kindCC, reading(95, now.Add(-time.Minute), 10, now.Add(7*24*time.Hour)), nil)
		h.start()
		h.addTask(ownerTask("a1"))
		h.planned("a1", 1)
		h.quiet()
		h.assertHeld("a1")
		u.set(kindCC, reading(0, now.Add(planReset), 10, now.Add(7*24*time.Hour)), nil)
		h.clk.Advance(quota.ReadEvery)
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
	})

	t.Run("QD-9_a_kind_without_a_usage_block_reads_nothing", func(t *testing.T) {
		h, u := usageHarness(t, testConfig())
		h.start()
		h.startOwner("a1")
		if got := u.count(); got != 0 {
			t.Errorf("usage reads = %d, want none", got)
		}
		if got := h.events("a1", model.EventModelQuotaPlanned); len(got) != 0 {
			t.Errorf("model_quota_planned = %q, want none", got)
		}
	})
}

func TestQuotaPlanFallback(t *testing.T) {
	parallel(t)
	full := func(mdl string, reset time.Time) quota.Window {
		return quota.Window{Name: quota.WindowWeekly, UsedPct: 99, Model: mdl, ResetsAt: reset}
	}

	t.Run("QD-6_the_first_listed_candidate_with_runway_starts_the_run", func(t *testing.T) {
		cfg := usageConfig(config.QuotaCandidate{Kind: kindCC, Model: modelHaiku},
			config.QuotaCandidate{Kind: kindCC, Model: modelSonnet})
		cfg.Projects[0].Model = modelOpus
		h, u := usageHarness(t, cfg)
		now := h.clk.Now()
		week := now.Add(7 * 24 * time.Hour)
		u.set(kindCC, reading(10, now.Add(planReset), 10, week, full(modelOpus, week), full(modelHaiku, week)), nil)
		h.start()
		run := h.startOwner("a1")
		starts := h.rt.starts()
		if len(starts) != 1 || starts[0].Model != modelSonnet {
			t.Fatalf("started specs = %+v, want one sonnet run", starts)
		}
		if got := h.task("a1"); got.ChosenModel != modelSonnet || got.ModelRule != RuleQuotaFallback {
			t.Errorf("model choice = %q by %q, want sonnet by %s", got.ChosenModel, got.ModelRule, RuleQuotaFallback)
		}
		want := []string{quotaFallbackDetail(kindCC, modelOpus, config.QuotaCandidate{Kind: kindCC, Model: modelSonnet},
			whyShort(quota.WindowWeekly))}
		if got := h.events("a1", model.EventModelQuotaFallback); !cmp.Equal(got, want) {
			t.Errorf("model_quota_fallback = %q, want %q", got, want)
		}
		if run.ID != RunID("a1", 1) {
			t.Errorf("run = %s, want the first", run.ID)
		}
	})

	// No candidate means no downgrade (see SCENARIOS QD-7).
	for _, tc := range []struct {
		name     string
		fallback []config.QuotaCandidate
	}{
		{"QD-7_an_empty_fallback_list_never_downgrades", nil},
		{"QD-7_no_candidate_with_runway_waits", []config.QuotaCandidate{{Kind: kindCC, Model: modelHaiku}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := usageConfig(tc.fallback...)
			cfg.Projects[0].Model = modelOpus
			h, u := usageHarness(t, cfg)
			now := h.clk.Now()
			week := now.Add(7 * 24 * time.Hour)
			u.set(kindCC, reading(10, now.Add(planReset), 10, week, full(modelOpus, week), full(modelHaiku, week)), nil)
			h.start()
			h.addTask(ownerTask("a1"))
			h.planned("a1", 1)
			h.quiet()
			h.assertHeld("a1")
			if got := h.rt.starts(); len(got) != 0 {
				t.Errorf("started specs = %+v, want none", got)
			}
			if got := h.events("a1", model.EventModelQuotaFallback); len(got) != 0 {
				t.Errorf("model_quota_fallback = %q, want none", got)
			}
		})
	}

	t.Run("QD-6_an_unknown_candidate_is_skipped", func(t *testing.T) {
		cfg := usageConfig(config.QuotaCandidate{Kind: kindCC + "-b", Model: modelSonnet})
		cfg.WorkerKinds[kindCC+"-b"] = cfg.WorkerKinds[kindCC]
		cfg.Projects[0].Model = modelOpus
		h, u := usageHarness(t, cfg)
		now := h.clk.Now()
		week := now.Add(7 * 24 * time.Hour)
		u.set(kindCC, reading(10, now.Add(planReset), 10, week, full(modelOpus, week)), nil)
		u.set(kindCC+"-b", quota.Reading{}, errUsageDown)
		h.start()
		h.addTask(ownerTask("a1"))
		h.planned("a1", 1)
		h.quiet()
		h.assertHeld("a1")
	})
}

func TestQuotaPlanWarning(t *testing.T) {
	parallel(t)
	t.Run("QD-8_a_window_past_warn_pct_warns_once_per_window", func(t *testing.T) {
		cfg := usageConfig()
		k := cfg.WorkerKinds[kindCC]
		k.Usage.NeedTokens = 1
		cfg.WorkerKinds[kindCC] = k
		cfg.Projects[0].MaxParallel = 3
		h, u := usageHarness(t, cfg)
		now := h.clk.Now()
		reset := now.Add(planReset)
		week := now.Add(7 * 24 * time.Hour)
		r := reading(85, reset, 10, week)
		u.set(kindCC, r, nil)
		h.nt.begin = make(chan struct{})
		h.start()
		h.startOwner("a1")
		want := []string{quota.DescribeWarning(kindCC, r.Windows[0])}
		if got := h.events("a1", model.EventModelQuotaWarning); !cmp.Equal(got, want) {
			t.Errorf("model_quota_warning = %q, want %q", got, want)
		}
		h.quiet()
		begin := sync.OnceFunc(func() { close(h.nt.begin) })
		h.untilOff(func() bool {
			defer begin() // after a first check: a sent note wakes no loop step
			return len(h.nt.sent()) == 1
		})
		if got := h.stats.QuotaWarnings(); got != 1 {
			t.Errorf("warnings counted = %d, want 1", got)
		}

		h.clk.Advance(quota.ReadEvery)
		h.startOwner("a2")
		if got := h.events("a2", model.EventModelQuotaWarning); len(got) != 0 {
			t.Errorf("model_quota_warning of the same window = %q, want none", got)
		}

		u.set(kindCC, reading(85, reset.Add(5*time.Hour), 10, week), nil)
		h.clk.Advance(reset.Sub(h.clk.Now()))
		h.startOwner("a3")
		h.untilOff(func() bool { return len(h.nt.sent()) == 2 })
		if got := h.stats.QuotaWarnings(); got != 2 {
			t.Errorf("warnings counted = %d, want 2", got)
		}
	})
}

// usageRunner answers a usage command with fixed output or error and keeps the command it ran.
type usageRunner struct {
	out []byte
	err error
	cmd runtime.Cmd
}

func (r *usageRunner) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	r.cmd = cmd
	return runtime.Result{Stdout: r.out}, r.err
}

func TestCommandUsage(t *testing.T) {
	u := config.Usage{Command: []string{"claude-usage", "--json"}}
	t.Run("QD-2_the_usage_command_output_is_the_reading", func(t *testing.T) {
		r := &usageRunner{out: []byte(`{"windows":[{"name":"five_hour","used_pct":5,"resets_at":"2026-11-01T12:00:00Z"},` +
			`{"name":"weekly","used_pct":6,"resets_at":"2026-11-05T12:00:00Z"}]}`)}
		got, err := CommandUsage{Runner: r}.Read(t.Context(), kindCC, u)
		if err != nil || len(got.Windows) != 2 {
			t.Fatalf("Read = %+v, %v; want two windows", got, err)
		}
		if !cmp.Equal(r.cmd.Argv, u.Command) || r.cmd.Timeout != quota.ReadTimeout {
			t.Errorf("ran %v with timeout %v, want %v with %v", r.cmd.Argv, r.cmd.Timeout, u.Command, quota.ReadTimeout)
		}
	})
	for _, tc := range []struct {
		name string
		r    *usageRunner
	}{
		{"QD-2_a_failed_usage_command_is_unknown", &usageRunner{err: errUsageDown}},
		{"QD-2_bad_usage_output_is_unknown", &usageRunner{out: []byte("plenty")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := (CommandUsage{Runner: tc.r}).Read(t.Context(), kindCC, u); !errors.Is(err, quota.ErrUsageUnknown) {
				t.Errorf("Read = %v, want ErrUsageUnknown", err)
			}
		})
	}
}

func TestQuotaPlanFault(t *testing.T) {
	parallel(t)
	t.Run("QD-5_an_unwritable_model_quota_planned_fails_the_step_and_starts_nothing", func(t *testing.T) {
		h, u := usageHarness(t, usageConfig())
		u.set(kindCC, quota.Reading{}, errUsageDown)
		h.start()
		h.addTask(ownerTask("a1"))
		h.planned("a1", 1)
		h.fault("events", "INSERT")
		now := h.clk.Now()
		u.set(kindCC, reading(95, now.Add(planReset), 10, now.Add(7*24*time.Hour)), nil)
		h.clk.Advance(planRecheck)
		h.until(h.logged("record the quota warning"))
		h.clearFault("events", "INSERT")
		h.advance(RetryAfter)
		h.planned("a1", 2)
		h.assertHeld("a1")
	})
}

func TestQuotaPlanWake(t *testing.T) {
	parallel(t)
	t.Run("QD-5_a_planned_wait_that_ended_during_its_step_wakes_the_loop_once", func(t *testing.T) {
		h, _ := usageHarness(t, usageConfig())
		h.start()
		var first, second time.Time
		var now time.Time
		h.onLoop(func(context.Context) {
			now = h.clk.Now()
			h.s.quota.plan.waits["a1"] = plannedWait{project: projAlpha, until: now.Add(-time.Minute)}
			first, second = h.s.nextQuotaWake(), h.s.nextQuotaWake()
		})
		if !first.Equal(now) {
			t.Errorf("wake of an ended wait = %v, want now (%v)", first, now)
		}
		if !second.IsZero() {
			t.Errorf("second wake = %v, want none: the wait woke the loop already", second)
		}
	})
}
