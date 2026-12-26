package sched

import (
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
)

// outageBound is the network outage the gate waits out in these tests.
const outageBound = 2 * time.Hour

// outageConfig is mergeConfig with alpha's gate waiting on pending checks and out a network outage of outageBound.
func outageConfig() config.Config {
	cfg := mergeConfig()
	cfg.Projects[0].Gate = config.Gate{GitHub: config.GitHubGate{WatchTimeout: config.Duration(30 * time.Minute),
		Settle: config.Duration(20 * time.Second), MaxWaits: 12}, NetworkOutage: config.Duration(outageBound)}
	return cfg
}

// fail answers every later PR read with err.
func (f *fakeForge) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prs, f.errs, f.reads = nil, []error{err}, 0
}

// gatingOn reports a PR whose checks still run, waits for the gate's first wait, then fails every read with err.
func (r *mergeRig) gatingOn(err error) {
	r.t.Helper()
	r.f.answer(pendingPR())
	r.report(r.startPR("a1", ""), donePR)
	r.until(r.logged(GateWaits))
	r.f.fail(err)
	r.advance(gate.WatchInterval)
}

// nextRetry waits for a gate_retry timer due after now and moves the clock to it; it reports false when the task
// left gating instead.
func (r *mergeRig) nextRetry() bool {
	r.t.Helper()
	return r.nextTimer(gate.TimerRetry)
}

// nextTimer waits for a timer of kind due after now and moves the clock to it; it reports false when the task left
// gating instead.
func (r *mergeRig) nextTimer(kind string) bool {
	r.t.Helper()
	due, ok := r.armed(kind)
	if ok {
		r.advance(due.Sub(r.clk.Now()))
	}
	return ok
}

// armed waits for a timer of kind due after now and returns its due time; it reports false when the task left
// gating instead.
func (r *mergeRig) armed(kind string) (time.Time, bool) {
	r.t.Helper()
	var due time.Time
	gating := true
	r.until(func() bool {
		d, ok := r.timers("a1")[kind]
		due, gating = d, r.task("a1").State == model.TaskGating
		return !gating || ok && d.After(r.clk.Now())
	})
	return due, gating
}

// see SCENARIOS GH-57
func TestForgeNetworkOutage(t *testing.T) {
	parallel(t)
	t.Run("GH-57_network_failures_keep_the_task_gating_and_reach_the_real_verdict", func(t *testing.T) {
		r := prRig(t, outageConfig())
		r.withOwner()
		r.start()
		r.gatingOn(forge.ErrNetwork)
		for range gate.MaxReadErrors + 3 {
			if !r.nextRetry() {
				t.Fatalf("task state = %s during the outage, want %s", r.task("a1").State, model.TaskGating)
			}
		}
		due, ok := r.armed(gate.TimerRetry)
		if !ok {
			t.Fatalf("task state = %s before the forge answered, want %s", r.task("a1").State, model.TaskGating)
		}
		r.f.answer(greenPR())
		r.advance(due.Sub(r.clk.Now()))
		if !r.nextTimer(gate.TimerSettle) {
			t.Fatalf("task state = %s before the settle re-read, want %s", r.task("a1").State, model.TaskGating)
		}
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
		if n := r.questionsOf("a1"); n != 0 {
			t.Errorf("open questions of a1 = %d, want none after a short outage", n)
		}
		if got := r.events("a1", model.EventTaskState); strings.Contains(strings.Join(got, "\n"), GateErrorDetail) {
			t.Errorf("task states = %q, want no gate error", got)
		}
	})

	t.Run("GH-57_an_outage_past_the_bound_asks_once_with_retry_gate_recommended", func(t *testing.T) {
		r := prRig(t, outageConfig())
		r.withOwner()
		r.start()
		r.gatingOn(forge.ErrNetwork)
		began := r.clk.Now()
		for range 100 {
			if !r.nextRetry() {
				break
			}
		}
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.clk.Now().Sub(began); got != outageBound {
			t.Errorf("asked %s into the outage, want at the %s bound", got, outageBound)
		}
		q := r.stuckQuestion("a1")
		if got := q.Options[q.Recommended].Label; got != owner.StuckRetryGate || q.Cause != model.StopTransient {
			t.Errorf("recommended %q retryable %v, want %q and retryable", got, (q.Cause == model.StopTransient), owner.StuckRetryGate)
		}
		if got := r.lastDetail("a1"); !strings.Contains(got, gate.ErrUnreachable.Error()) ||
			!strings.Contains(got, forge.ErrNetwork.Error()) {
			t.Errorf("task detail = %q, want gate unreachable with the network cause", got)
		}
		r.advance(outageBound)
		if n := r.questionsOf("a1"); n != 1 {
			t.Errorf("open questions of a1 = %d, want exactly one", n)
		}
		r.noMerge()
	})

	t.Run("GH-57_an_auth_error_still_asks_at_once", func(t *testing.T) {
		r := prRig(t, outageConfig())
		r.withOwner()
		r.start()
		r.gatingOn(forge.ErrAuth)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := r.f.prReads(); got != 1 {
			t.Errorf("PR reads after the auth error = %d, want 1", got)
		}
		if _, ok := r.timers("a1")[gate.TimerRetry]; ok {
			t.Errorf("a gate_retry timer is armed, want none after an auth error")
		}
		q := r.stuckQuestion("a1")
		if (q.Cause == model.StopTransient) || !strings.Contains(q.Question, forge.ErrAuth.Error()) {
			t.Errorf("question %q retryable %v, want the auth cause and not retryable", q.Question, (q.Cause == model.StopTransient))
		}
		r.noMerge()
	})
}
