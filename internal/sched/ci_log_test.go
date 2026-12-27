package sched

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/triage"
)

// errLoopRead is what a held log answers the loop, which must not wait for it.
var errLoopRead = errors.New("the loop read the log itself")

// parkedLog signals entered and answers each read once release is closed; a read on the loop fails at once.
type parkedLog struct {
	fakeFailLog
	entered, release chan struct{}
}

func newParkedLog(log string, err error) *parkedLog {
	return &parkedLog{fakeFailLog: fakeFailLog{log: log, err: err}, entered: make(chan struct{}, 8),
		release: make(chan struct{})}
}

func (l *parkedLog) FailedLog(ctx context.Context, p config.Project, pr int) (string, error) {
	out, err := l.fakeFailLog.FailedLog(ctx, p, pr)
	if _, loop := loopGoroutines.Load(goroutineID()); loop {
		return "", errLoopRead
	}
	l.entered <- struct{}{}
	<-l.release
	return out, err
}

func (f *fakeFailLog) reads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.asks)
}

// bothLogs answers the failed log of a PR and of a base commit and counts the reads of each.
type bothLogs struct {
	fakeFailLog
	base fakeBaseLog
}

func (b *bothLogs) FailedLogOn(ctx context.Context, p config.Project, sha string) (string, error) {
	return b.base.FailedLogOn(ctx, p, sha)
}

func (b *bothLogs) baseReads() int {
	b.base.mu.Lock()
	defer b.base.mu.Unlock()
	return len(b.base.asks)
}

// redVerdicts counts the red gate verdicts of task id.
func (r *mergeRig) redVerdicts(id model.TaskID) int {
	r.t.Helper()
	n := 0
	for _, ev := range r.eventsOf(id, model.EventGateVerdict) {
		if v, err := model.GateVerdictOf(ev); err == nil && v.State == model.VerdictRed {
			n++
		}
	}
	return n
}

// see SCENARIOS GH-114
func TestFailedLogOffTheLoop(t *testing.T) {
	parallel(t)
	const line = "--- FAIL: TestX"

	t.Run("GH-114_a_slow_log_of_one_task_does_not_hold_the_gate_of_another", func(t *testing.T) {
		fl := newParkedLog(line, nil)
		r := prRig(t, mergeConfig())
		r.failLog = fl
		r.start()
		a1, a2 := r.startPR("a1", ""), r.startPR("a2", "")
		r.f.answerFor(holdPR(50, checkBuild))
		r.f.answerFor(holdPR(51))
		r.report(a1, model.Result{Kind: model.ResultDonePR, PR: 50})
		r.await(fl.entered)
		r.report(a2, model.Result{Kind: model.ResultDonePR, PR: 51})
		r.untilOff(r.hasEvent("a2", model.EventGateVerdict))
		if got := r.events("a1", model.EventGateVerdict); len(got) != 0 {
			t.Errorf("a1 verdicts = %q before its log was read, want none", got)
		}
		close(fl.release)
		if text := r.nudgedWith(a1, 1); !strings.Contains(text, line) {
			t.Errorf("fix nudge = %q, want %q", text, line)
		}
	})

	t.Run("GH-114_the_budget_of_a_task_stands_still_while_its_log_is_read", func(t *testing.T) {
		fl := newParkedLog(line, nil)
		cfg := mergeConfig()
		cfg.Projects[0].Budgets.State = testStateBudgets
		r := prRig(t, cfg, redPR())
		r.failLog = fl
		r.withOwner()
		r.start()
		a1 := r.startPR("a1", "")
		r.report(a1, donePR)
		r.await(fl.entered)
		r.clk.Advance(testStateBudgets.GateRead.Std() + time.Minute)
		want := r.clk.Now().Add(SlotRepoll)
		r.untilOff(func() bool {
			return r.timers("a1")[TimerStateBudget].Equal(want) || len(r.events("a1", model.EventBudgetExceeded)) > 0 ||
				r.redVerdicts("a1") > 0
		})
		if got := r.redVerdicts("a1"); got != 0 {
			t.Errorf("red verdicts = %d before the log was read, want none", got)
		}
		if got := r.events("a1", model.EventBudgetExceeded); len(got) != 0 {
			t.Errorf("budget_exceeded = %q while the log is read, want none", got)
		}
		close(fl.release)
		r.nudgedWith(a1, 1)
	})
}

// see SCENARIOS GH-114
func TestFailedLogReadOnce(t *testing.T) {
	parallel(t)
	for name, err := range map[string]error{"good_read": nil, "failed_read": errLogGone} {
		t.Run("GH-114_one_"+name+"_per_verdict_up_to_the_owner_question", func(t *testing.T) {
			r := failuresBase(t, modelOpus, "")
			fl := &fakeFailLog{log: usageLog, err: err}
			r.failLog = fl
			r.withOwner()
			r.start()
			q := r.repeatedRed(r.startScoped("a1", []string{testsDir}), true)
			want := usageTest
			if err != nil {
				want = NoLogLead + err.Error()
			}
			if !strings.Contains(q.Question, want) {
				t.Errorf("question = %q, want %q", q.Question, want)
			}
			if got, want := fl.reads(), r.redVerdicts("a1"); got != want {
				t.Errorf("log reads = %d, want %d: one per red verdict", got, want)
			}
		})
	}

	t.Run("GH-114_an_unreadable_log_still_nudges_with_a_digest_that_says_so", func(t *testing.T) {
		r := prRig(t, mergeConfig(), redPR())
		fl := &fakeFailLog{err: errLogGone}
		r.failLog = fl
		r.start()
		if text := r.redRound(r.startPR("a1", ""), 1); !strings.Contains(text, errLogGone.Error()) {
			t.Errorf("fix nudge = %q, want the read error", text)
		}
		if got := fl.reads(); got != 1 {
			t.Errorf("log reads = %d, want 1", got)
		}
	})

	t.Run("GH-114_the_base_log_is_read_once_for_every_failing_test_of_a_verdict", func(t *testing.T) {
		const two = "test\tRun tests\t2026-12-01T10:00:00Z --- FAIL: TestOne (0.01s)\n" +
			"test\tRun tests\t2026-12-01T10:00:00Z --- FAIL: TestTwo (0.01s)\n" +
			"test\tRun tests\t2026-12-01T10:00:00Z FAIL\tex.com/p\t0.1s\n"
		base := &fakeBaseLog{log: two}
		r := prRig(t, mergeConfig(), redPR())
		r.failLog = &fakeFailLog{log: two}
		r.mainTests = CIMainTests{CI: &fakeBaseCI{answers: []forge.BranchHead{redBase()}}, Logs: base}
		r.start()
		r.redRound(r.startPR("a1", ""), 1)
		if got := len(base.asks); got != 1 {
			t.Errorf("base log reads = %d, want 1", got)
		}
	})

	t.Run("GH-114_a_repeated_red_of_the_base_reads_its_log_once_off_the_loop", func(t *testing.T) {
		fl := &bothLogs{base: fakeBaseLog{log: usageLog}}
		r := prRig(t, mergeConfig(), buildRedPR("h1"))
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.failLog = fl
		r.start()
		r.repeatRun(r.reportSame)
		r.until(r.taskIn("a1", model.TaskPaused))
		hs := r.holds()
		if len(hs) != 1 {
			t.Fatalf("holds = %+v, want one", hs)
		}
		if got := r.task(hs[0].FixTask).Prompt; !strings.Contains(got, usageTest) {
			t.Errorf("fix prompt = %q, want %q", got, usageTest)
		}
		if got := fl.baseReads(); got != 1 {
			t.Errorf("base log reads = %d, want 1", got)
		}
	})
}

// see SCENARIOS GH-114
func TestFailedLogMissingOnTheLoop(t *testing.T) {
	parallel(t)
	red := gate.Result{Verdict: gate.Red, Cause: gate.CauseCI, Head: "h1", Failed: []string{checkBuild}}

	t.Run("GH-114_a_red_whose_log_was_not_read_fails_the_step_instead_of_judging", func(t *testing.T) {
		r, run := redOnce(t, func(r *mergeRig) { r.failLog = &fakeFailLog{log: usageLog} })
		r.quiet()
		before := r.redVerdicts("a1")
		var err error
		task := r.task("a1")
		r.onLoop(func(ctx context.Context) {
			r.s.logs.keep(nil)
			err = r.s.gatedPR(ctx, r.alpha(), run, task, model.GateVerdict{PR: prNumber, Head: "h1"}, red, nil, nil)
			if got := r.s.ciDigest(ctx, r.alpha(), run, prNumber).Unreadable; got != ErrLogNotRead.Error() {
				t.Errorf("digest reason = %q, want %q", got, ErrLogNotRead)
			}
		})
		if !errors.Is(err, ErrLogNotRead) {
			t.Errorf("gatedPR = %v, want ErrLogNotRead", err)
		}
		if got := r.redVerdicts("a1"); got != before {
			t.Errorf("red verdicts = %d, want still %d", got, before)
		}
	})

	t.Run("GH-114_a_repeated_red_whose_base_was_not_read_fails_the_step", func(t *testing.T) {
		r := prRig(t, mergeConfig(), buildRedPR("h1"))
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{greenBase()}}
		r.start()
		_, run2 := r.repeatRun(func(model.Run) {})
		r.quiet()
		var err error
		r.onLoop(func(ctx context.Context) {
			r.s.logs.keep(nil)
			_, _, err = r.s.repeatRed(ctx, r.alpha(), run2, prNumber, red)
		})
		if !errors.Is(err, ErrLogNotRead) {
			t.Errorf("repeatRed = %v, want ErrLogNotRead", err)
		}
	})

	t.Run("GH-114_a_base_run_that_has_not_concluded_asks_the_owner_as_before", func(t *testing.T) {
		r := prRig(t, mergeConfig(), buildRedPR("h1"))
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.failLog = &pendingThenLog{pending: 1}
		r.withOwner()
		r.start()
		r.repeatRun(r.reportSame)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		want := "set the ci hold of " + projAlpha + ": " + forge.ErrRunPending.Error()
		if got := r.lastDetail("a1"); !strings.Contains(got, want) {
			t.Errorf("task detail = %q, want %q", got, want)
		}
		if got := r.holds(); len(got) != 0 {
			t.Errorf("holds = %+v, want none", got)
		}
	})
}

// see SCENARIOS GH-114
func TestFailedLogOfARedRegate(t *testing.T) {
	t.Run("GH-114_a_red_under_the_merge_lock_reads_its_log_once_off_the_loop", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].SharedRedMinPRs = 2
		r := prRig(t, cfg)
		fl := &fakeFailLog{log: usageLog}
		r.failLog = fl
		release := r.blockHook()
		r.start()
		a1, a2 := r.startPR("a1", ""), r.startPR("a2", "")
		r.f.answerFor(holdPR(50))
		r.f.answerFor(holdPR(51))
		r.report(a1, model.Result{Kind: model.ResultDonePR, PR: 50})
		r.await(r.hr.in)
		r.report(a2, model.Result{Kind: model.ResultDonePR, PR: 51})
		r.await(r.waits)
		r.f.answerFor(holdPR(51, checkBuild))
		release()
		if text := r.nudgedWith(a2, 1); !strings.Contains(text, usageAssert) {
			t.Errorf("fix nudge = %q, want %q", text, usageAssert)
		}
		if got := r.events("a2", model.EventSharedRedUnreadable); len(got) != 0 {
			t.Errorf("shared_red_unreadable = %q, want none: the log was read", got)
		}
		if got := fl.reads(); got != 1 {
			t.Errorf("log reads = %d, want 1", got)
		}
	})
}

// see SCENARIOS GH-114
func TestFailedLogAfterARestart(t *testing.T) {
	parallel(t)
	t.Run("GH-114_the_question_of_a_second_report_reads_the_log_off_the_loop", func(t *testing.T) {
		fl := &fakeFailLog{log: usageLog}
		r, run := redOnce(t, asksOwner, func(r *mergeRig) { r.failLog = fl })
		r.unmovedRound(run, 2)
		r.quiet()
		r.stop()
		r.reopen()
		r.withOwner()
		r.start()
		before := fl.reads()
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.stuckQuestion("a1").Question; !strings.Contains(got, usageTest) {
			t.Errorf("question = %q, want %q", got, usageTest)
		}
		if got := fl.reads() - before; got != 1 {
			t.Errorf("log reads after the restart = %d, want 1", got)
		}
	})

	t.Run("GH-114_a_task_that_waits_for_its_log_is_driven", func(t *testing.T) {
		fl := &heldFailLog{hold: newStepHold()}
		r := prRig(t, mergeConfig(), buildRedPR("h1"))
		r.failLog = fl
		r.withOwner()
		r.start()
		run, a2 := r.startPR("a1", ""), r.startPR("a2", "")
		r.redRound(run, 1)
		r.unmovedRound(run, 2)
		r.quiet()
		r.stop()
		r.reopen()
		r.withOwner()
		r.start()
		r.lateKept(a2)
		fl.armed.Store(true)
		r.report(run, donePR)
		r.await(fl.hold.entered)
		for range 2 * UndrivenPasses {
			r.advance(ReconcileEvery)
		}
		if got := r.events("a2", model.EventUndriven); len(got) != 1 {
			t.Errorf("a2 undriven = %q, want one: the passes ran", got)
		}
		if got := r.events("a1", model.EventUndriven); len(got) != 0 {
			t.Errorf("a1 undriven = %q while its log is read, want none", got)
		}
		close(fl.hold.release)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
	})

	t.Run("GH-114_a_resumed_run_waits_for_the_log_and_carries_it", func(t *testing.T) {
		r, _ := failuresRig(t, modelOpus, usageLog)
		q := r.repeatedRed(r.startScoped("a1", []string{testsDir}), true)
		r.quiet()
		r.stop()
		r.reopen()
		svc := r.withOwner()
		r.start()
		answer(t, svc, "a1", q, strconv.Itoa(q.Recommended+1))
		r.until(r.runIn(RunID("a1", 3), model.RunWorking))
		if got := r.startSpec(AgentName("a1", 3)).Prompt; !strings.Contains(got, usageAssert) {
			t.Errorf("resumed prompt lacks %q:\n%s", usageAssert, got)
		}
	})
}

// heldMain is a main check that holds its first call.
type heldMain struct {
	fakeMainTests
	hold *stepHold
}

func (m *heldMain) TestsOnMain(ctx context.Context, p config.Project, tests []string) (map[string]MainTest, error) {
	m.hold.first()
	return m.fakeMainTests.TestsOnMain(ctx, p, tests)
}

// see SCENARIOS GH-114
func TestFailedLogOvertaken(t *testing.T) {
	parallel(t)
	t.Run("GH-114_a_main_check_a_newer_verdict_overtook_reads_the_gate_again", func(t *testing.T) {
		mt := &heldMain{hold: newStepHold()}
		cfg := mergeConfig()
		cfg.Projects[0].SourcePaths = []string{"internal/**"}
		r := prRig(t, cfg, redPR())
		r.failLog = &fakeFailLog{log: flakyUILog}
		r.f.files = []string{"scripts/ci.sh"}
		r.mainTests = mt
		r.start()
		a1 := r.startPR("a1", "")
		r.report(a1, donePR)
		r.await(mt.hold.entered)
		// the held read starts inside the step that records the red, so count only once that step has settled
		r.onLoop(func(context.Context) { r.s.logs.renew("a1", prNumber) })
		before := r.redVerdicts("a1")
		if before != 1 {
			t.Fatalf("red verdicts while the main check is held = %d, want 1", before)
		}
		close(mt.hold.release)
		if text := r.nudgedWith(a1, 1); !strings.Contains(text, flakyUITest) {
			t.Errorf("fix nudge = %q, want %q", text, flakyUITest)
		}
		if got := r.redVerdicts("a1"); got != before+1 {
			t.Errorf("red verdicts = %d, want %d: the gate was read again", got, before+1)
		}
	})

	t.Run("GH-114_a_triage_a_newer_verdict_overtook_reads_the_gate_again", func(t *testing.T) {
		tr := &fakeTriager{res: triage.Result{Class: triage.ClassCapability, Diagnosis: diagVague},
			held: make(chan struct{}, 8), release: make(chan struct{})}
		r, _ := triageRigLog(t, modelOpus, tr, &fakeFailLog{log: flakyUILog})
		r.twoRoundsThenRed()
		r.await(tr.held)
		r.onLoop(func(context.Context) { r.s.logs.renew("a1", prNumber) })
		close(tr.release)
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		if got := len(tr.requests()); got != 2 {
			t.Errorf("triage runs = %d, want 2: the overtaken one judges nothing", got)
		}
	})
}

// see SCENARIOS GH-115
func TestSlowLogsReachTheBudget(t *testing.T) {
	parallel(t)
	t.Run("GH-115_reads_that_outlast_every_gate_lease_still_reach_budget_exceeded", func(t *testing.T) {
		fl := newParkedLog(usageLog, nil)
		cfg := mergeConfig()
		cfg.Projects[0].Budgets.State = testStateBudgets
		r := prRig(t, cfg, redPR())
		r.failLog = fl
		r.withOwner()
		r.start()
		a1 := r.startPR("a1", "")
		r.report(a1, donePR)
		r.await(fl.entered)
		exceeded := func() int { return len(r.events("a1", model.EventBudgetExceeded)) }
		step := func(d time.Duration) {
			for range int(d / SlotRepoll) {
				r.clk.Advance(SlotRepoll)
				r.onLoop(func(context.Context) {})
			}
		}
		step(LeaseSlack - SlotRepoll)
		if got := exceeded(); got != 0 {
			t.Errorf("budget_exceeded = %d within one gate lease, want none", got)
		}
		step(LeaseSlack)
		if got := fl.reads(); got < 2 {
			t.Errorf("log reads = %d, want a second turn that reads too", got)
		}
		if got := exceeded(); got != 1 {
			t.Errorf("budget_exceeded = %d after two gate leases, want 1", got)
		}
		close(fl.release)
		r.nudgedWith(a1, 1)
	})
}

// panicLogValue is what panicLog panics with.
const panicLogValue = "log reader broke"

// panicLog is a log reader that panics on every read, of a PR and of a base commit, while armed.
type panicLog struct {
	bothLogs
	armed atomic.Bool
}

func (l *panicLog) FailedLog(ctx context.Context, p config.Project, pr int) (string, error) {
	out, err := l.bothLogs.FailedLog(ctx, p, pr)
	if l.armed.Load() {
		panic(panicLogValue)
	}
	return out, err
}

func (l *panicLog) FailedLogOn(ctx context.Context, p config.Project, sha string) (string, error) {
	out, err := l.bothLogs.FailedLogOn(ctx, p, sha)
	if l.armed.Load() {
		panic(panicLogValue)
	}
	return out, err
}

// panicErrors counts the error lines of the log that name the panic of a panicLog.
func (r *mergeRig) panicErrors() int {
	n := 0
	for line := range strings.Lines(r.logs.String()) {
		if strings.Contains(line, "level=ERROR") && strings.Contains(line, panicLogValue) {
			n++
		}
	}
	return n
}

// see SCENARIOS GH-116
func TestPanickingLogIsUnreadable(t *testing.T) {
	parallel(t)
	once := func(t *testing.T, r *mergeRig, reads, errs int) {
		t.Helper()
		if reads != 1 {
			t.Errorf("log reads = %d, want 1: a panicking read is not tried again", reads)
		}
		if errs != 1 {
			t.Errorf("error lines naming the panic = %d, want 1:\n%s", errs, r.logs.String())
		}
	}

	t.Run("GH-116_a_queued_task_starts_with_a_digest_that_says_so", func(t *testing.T) {
		fl := &panicLog{bothLogs: bothLogs{fakeFailLog: fakeFailLog{log: usageLog}}}
		r := failuresBase(t, modelOpus, "")
		r.failLog = fl
		r.withOwner()
		r.start()
		q := r.repeatedRed(r.startScoped("a1", []string{testsDir}), true)
		r.quiet()
		r.stop()
		r.reopen()
		svc := r.withOwner()
		r.start()
		before, errs := fl.reads(), r.panicErrors()
		fl.armed.Store(true)
		answer(t, svc, "a1", q, strconv.Itoa(q.Recommended+1))
		r.until(r.runIn(RunID("a1", 3), model.RunWorking))
		if got := r.startSpec(AgentName("a1", 3)).Prompt; !strings.Contains(got, panicLogValue) {
			t.Errorf("resumed prompt lacks %q:\n%s", panicLogValue, got)
		}
		once(t, r, fl.reads()-before, r.panicErrors()-errs)
	})

	t.Run("GH-116_a_second_report_asks_the_owner_with_a_digest_that_says_so", func(t *testing.T) {
		fl := &panicLog{}
		r, run := redOnce(t, asksOwner, func(r *mergeRig) { r.failLog = fl })
		r.unmovedRound(run, 2)
		r.quiet()
		r.onLoop(func(context.Context) { r.s.logs.keep(nil) }) // as after a restart, so the question reads the log
		before := fl.reads()
		fl.armed.Store(true)
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.stuckQuestion("a1").Question; !strings.Contains(got, panicLogValue) {
			t.Errorf("question = %q, want %q", got, panicLogValue)
		}
		once(t, r, fl.reads()-before, r.panicErrors())
	})

	t.Run("GH-116_a_gate_turn_keeps_its_red", func(t *testing.T) {
		fl := &panicLog{}
		fl.armed.Store(true)
		r := prRig(t, mergeConfig(), redPR())
		r.failLog = fl
		r.start()
		if text := r.redRound(r.startPR("a1", ""), 1); !strings.Contains(text, panicLogValue) {
			t.Errorf("fix nudge = %q, want %q", text, panicLogValue)
		}
		if got := r.redVerdicts("a1"); got != 1 {
			t.Errorf("red verdicts = %d, want 1", got)
		}
		r.noMerge()
		once(t, r, fl.reads(), r.panicErrors())
	})

	t.Run("GH-116_a_red_under_the_merge_lock_stays_red", func(t *testing.T) {
		fl := &panicLog{}
		fl.armed.Store(true)
		r := prRig(t, mergeConfig())
		r.failLog = fl
		release := r.blockHook()
		r.start()
		a1, a2 := r.startPR("a1", ""), r.startPR("a2", "")
		r.f.answerFor(holdPR(50))
		r.f.answerFor(holdPR(51))
		r.report(a1, model.Result{Kind: model.ResultDonePR, PR: 50})
		r.await(r.hr.in)
		r.report(a2, model.Result{Kind: model.ResultDonePR, PR: 51})
		r.await(r.waits)
		r.f.answerFor(holdPR(51, checkBuild))
		release()
		if text := r.nudgedWith(a2, 1); !strings.Contains(text, panicLogValue) {
			t.Errorf("fix nudge = %q, want %q", text, panicLogValue)
		}
		if got := r.events("a2", model.EventMerged); len(got) != 0 {
			t.Errorf("a2 merged = %q, want none", got)
		}
		once(t, r, fl.reads(), r.panicErrors())
	})

	t.Run("GH-116_a_base_log_opens_the_ci_hold_with_a_digest_that_says_so", func(t *testing.T) {
		fl := &panicLog{}
		r := prRig(t, mergeConfig(), buildRedPR("h1"))
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.failLog = fl
		r.start()
		r.repeatRun(func(run model.Run) {
			r.quiet()
			fl.armed.Store(true)
			r.reportSame(run)
		})
		r.until(r.taskIn("a1", model.TaskPaused))
		hs := r.holds()
		if len(hs) != 1 {
			t.Fatalf("holds = %+v, want one", hs)
		}
		if got := r.task(hs[0].FixTask).Prompt; !strings.Contains(got, panicLogValue) {
			t.Errorf("fix prompt = %q, want %q", got, panicLogValue)
		}
		if got := fl.baseReads(); got != 1 {
			t.Errorf("base log reads = %d, want 1", got)
		}
	})

	t.Run("GH-116_a_main_check_leaves_the_result_on_main_unknown", func(t *testing.T) {
		base := &panicLog{}
		base.armed.Store(true)
		r := prRig(t, mergeConfig(), redPR())
		r.failLog = &fakeFailLog{log: usageLog}
		r.mainTests = CIMainTests{CI: &fakeBaseCI{answers: []forge.BranchHead{redBase()}}, Logs: base}
		r.start()
		if text := r.redRound(r.startPR("a1", ""), 1); !strings.Contains(text, usageAssert) {
			t.Errorf("fix nudge = %q, want %q", text, usageAssert)
		}
		once(t, r, base.baseReads(), r.panicErrors())
	})
}

// plainLog is a log reader that does not report to the guard itself.
type plainLog struct {
	mu sync.Mutex
	n  int
}

func (l *plainLog) FailedLog(context.Context, config.Project, int) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.n++
	return "", nil
}

func (l *plainLog) FailedLogOn(ctx context.Context, p config.Project, _ string) (string, error) {
	return l.FailedLog(ctx, p, 0)
}

// see SCENARIOS GH-114
func TestLoopGuardLogs(t *testing.T) {
	t.Run("GH-114_the_guard_reports_every_log_read_on_the_loop", func(t *testing.T) {
		probe := &guardProbe{}
		fl := guardLogs(&plainLog{})
		id := goroutineID()
		loopGoroutines.Store(id, probe)
		_, err := fl.FailedLog(t.Context(), config.Project{}, 1)
		_, baseErr := fl.(BaseFailLogs).FailedLogOn(t.Context(), config.Project{}, "h1")
		loopGoroutines.Delete(id)
		if err != nil || baseErr != nil {
			t.Fatal(err, baseErr)
		}
		if len(probe.errs) != 2 || !strings.Contains(probe.errs[0], callFailedLog) || !strings.Contains(probe.errs[1], callFailedLogOn) {
			t.Errorf("guard reports = %q, want one for each log read on the loop", probe.errs)
		}
		for call := range knownInline {
			if slices.Contains([]string{callFailedLog, callFailedLogOn}, call) {
				t.Errorf("%s is a known inline call, want no log read on the loop", call)
			}
		}
	})
}
