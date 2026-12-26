package sched

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// The progress violations the harness checks after every step (SCENARIOS WD-8).
const (
	violationUnwatched = "its live run is not observed"
	violationNoTimers  = "its working run lacks its stall or timeout timer"
	violationNoGate    = "its gate wait has nothing that reads the gate"
	violationUnasked   = "it is stopped without an owner question"
	violationNoRun     = "it holds a slot without a run"
	violationNoTask    = "an open question names no open task"
	// violationNoDriver is a gap a reconciliation pass that just ran left without a repair (WD-25).
	violationNoDriver = "it has no driver after a reconcile pass"
)

// The log lines of a stall or timeout timer that only re-arms; the explicit exceptions of timerProgress.
const (
	stallSpared   = "stall spared"
	timeoutSpared = "worker timeout spared"
)

// keptReads are the rows the progress check read of st, by name, since its writes count last moved.
type keptReads struct {
	mu     sync.Mutex
	st     *store.Store
	writes uint64
	rows   map[string]any
}

// keptRead returns the rows kept as name, or reads and keeps them. The count is taken before the read, so rows a
// commit changed meanwhile are read again; a failed read keeps nothing. Leases and phases are never kept:
// Store.EndLease changes both and does not count.
func keptRead[T any](h *harness, name string, read func() (T, error)) (T, error) {
	k := &h.kept
	k.mu.Lock()
	defer k.mu.Unlock()
	if writes := h.st.WriteCount(); k.rows == nil || k.st != h.st || k.writes != writes {
		k.st, k.writes, k.rows = h.st, writes, map[string]any{}
	}
	if rows, ok := k.rows[name].(T); ok {
		return rows, nil
	}
	rows, err := read()
	if err == nil {
		k.rows[name] = rows
	}
	return rows, err
}

func (h *harness) keptQuestions(ctx context.Context) ([]model.OwnerQuestion, error) {
	return keptRead(h, "questions", func() ([]model.OwnerQuestion, error) { return h.st.OpenQuestions(ctx) })
}

// timerSnap is what the harness saw of the store at a loop wait, to judge the timers that fired since.
type timerSnap struct {
	seq       int64
	at        time.Time
	states    map[model.TaskID]model.TaskState
	leases    map[string]bool
	questions map[string]bool
	logLen    int
}

// snapTimers takes the store state the timer progress check compares from the last event seq and the phase rows, which
// hold every task and lease, and reads the open questions.
func (h *harness) snapTimers(ctx context.Context, seq int64, rows []store.PhaseRow) (timerSnap, error) {
	sn := timerSnap{seq: seq, at: h.clk.Now(), states: map[model.TaskID]model.TaskState{},
		leases: map[string]bool{}, questions: map[string]bool{}}
	sn.logLen = h.logs.size()
	for _, r := range rows {
		if !r.Task.State.Terminal() {
			sn.states[r.Task.ID] = r.Task.State
		}
		for _, l := range r.Leases {
			sn.leases[l.Token] = true
		}
	}
	qs, err := h.keptQuestions(ctx)
	if err != nil {
		return sn, err
	}
	for _, q := range qs {
		sn.questions[string(q.ID)] = true
	}
	return sn, nil
}

// timerProgress fails the test for each timer that fired since the last wait without an event other than
// reconciled, a task state change, a lease start or a question; a stall timer that only re-arms logs "stall spared".
func (h *harness) timerProgress(ctx context.Context, seq int64, rows []store.PhaseRow) {
	now, err := h.snapTimers(ctx, seq, rows)
	if err != nil {
		return
	}
	prev := h.snap
	h.snap = &now
	if prev == nil || h.unchecked.Load() || !h.s.retryAt.IsZero() || len(h.s.errHold) > 0 {
		return
	}
	logged, _ := h.logs.since(prev.logLen)
	fired := firedTimers(logged)
	if len(fired) == 0 {
		return
	}
	progressed, err := h.progressSince(ctx, prev, now)
	if err != nil || progressed {
		return
	}
	for _, t := range fired {
		if h.sparedTimer(ctx, t, logged) {
			continue
		}
		h.violated(fmt.Sprintf("timer %s fired without progress (task %s)", t.Kind, t.TaskID))
	}
}

// putOffLogged reports whether logged has the failure line of timer t itself.
func putOffLogged(t store.Timer, logged string) bool {
	for line := range strings.Lines(logged) {
		if strings.Contains(line, TimerFailedLog) && strings.Contains(line, fmt.Sprintf(" task_id=%s ", t.TaskID)) &&
			strings.Contains(line, fmt.Sprintf(" timer=%s ", t.Kind)) {
			return true
		}
	}
	return false
}

// sparedTimer lists the explicit exceptions of timerProgress: a timer that only looks again.
func (h *harness) sparedTimer(ctx context.Context, t store.Timer, logged string) bool {
	if h.staleTimer(ctx, t) {
		return true
	}
	switch {
	case putOffLogged(t, logged):
		// A repeated failure only waits longer (SCENARIOS WD-41).
		return true
	case strings.Contains(logged, QuotaTimerHeld):
		// A held run's timers wait for the reset (SCENARIOS GH-65).
		return true
	case t.Kind == TimerStall:
		return strings.Contains(logged, stallSpared)
	case t.Kind == TimerTimeout:
		return strings.Contains(logged, timeoutSpared)
	case t.Kind == TimerAwait, t.Kind == TimerStateBudget:
		// A state budget only watches; its alarm is a budget_exceeded (SCENARIOS WD-28).
		return true
	case t.Kind == TimerCIHold:
		// The timer starts a base read whose end is the progress.
		return h.s.d.BaseCI == nil || len(h.s.ciReading) > 0
	case t.Kind == TimerBotHold:
		// The timer only looks at the bot PRs again (SCENARIOS MG-38).
		return true
	case t.Kind == TimerForgeOutage:
		// The timer starts a status read whose end is the progress (SCENARIOS GH-56).
		return h.s.d.Outages == nil || len(h.s.outageReading) > 0
	case t.Kind == TimerHeadRetry:
		// The timer starts a head read whose end is the progress (SCENARIOS GH-104).
		return h.s.heads.polls[t.TaskID]
	case gateTimer(t.Kind):
		// A read in flight reads again when it ends; a merge in flight reads nothing (SCENARIOS MG-11).
		merging, err := h.s.hasLease(ctx, t.TaskID, model.LeaseMerge)
		return err != nil || merging || h.s.busy[t.TaskID] == turnAgain
	}
	return false
}

// staleTimer reports whether the timer's task or run has ended or reported, or its ci hold is gone: firing only
// disarms it.
func (h *harness) staleTimer(ctx context.Context, t store.Timer) bool {
	if t.Kind == TimerCIHold {
		p, ok := h.s.project(t.Project)
		if !ok {
			return true
		}
		_, active, err := h.s.activeCIHold(ctx, p.Name, t.TaskID)
		return err != nil || !active
	}
	if gateTimer(t.Kind) {
		return false
	}
	task, err := h.st.Task(ctx, t.TaskID)
	if err != nil {
		return true
	}
	runs, err := h.st.Runs(ctx, t.TaskID)
	if err != nil {
		return true
	}
	return len(runs) == 0 || task.State.Terminal() || runs[len(runs)-1].State.Terminal() ||
		runs[len(runs)-1].State == model.RunReported
}

// firedTimers lists the timers the loop handled in the log lines of a step.
func firedTimers(logged string) []store.Timer {
	var out []store.Timer
	for _, line := range strings.Split(logged, "\n") {
		if !strings.Contains(line, TimerFiredLog) {
			continue
		}
		var t store.Timer
		for _, f := range strings.Fields(line) {
			switch k, v, _ := strings.Cut(f, "="); k {
			case "project":
				t.Project = v
			case "task_id":
				t.TaskID = model.TaskID(v)
			case "timer":
				t.Kind = v
			}
		}
		out = append(out, t)
	}
	return out
}

// progressSince reports whether the store moved between two snapshots in a way that counts as progress.
func (h *harness) progressSince(ctx context.Context, prev *timerSnap, now timerSnap) (bool, error) {
	evs, err := h.st.EventsAfter(ctx, prev.seq, 1<<20)
	if err != nil {
		return false, err
	}
	for _, ev := range evs {
		if ev.Seq > now.seq {
			break
		}
		if ev.Type != model.EventReconciled && (ev.Type != model.EventNotified || ev.Detail != markerDetail) {
			return true, nil
		}
	}
	for id, st := range now.states {
		if old, ok := prev.states[id]; ok && old != st {
			return true, nil
		}
	}
	for tok := range now.leases {
		if !prev.leases[tok] {
			return true, nil
		}
	}
	for id := range now.questions {
		if !prev.questions[id] {
			return true, nil
		}
	}
	return false, nil
}

// checkProgress checks the progress invariant (WD-8) on the loop goroutine before it blocks, on settled steps only.
// It reads the last event and the phase rows once for all its checks.
func (h *harness) checkProgress(loop context.Context) {
	if h.beforeCheck != nil {
		h.beforeCheck()
	}
	ctx := context.WithoutCancel(loop) // see harness.ctx
	seq, err := h.st.LastEventSeq(ctx)
	if err == nil && loop.Err() == nil {
		if rows, ok := h.checkPhases(ctx); ok {
			h.timerProgress(ctx, seq, rows)
		}
	}
	h.passed, h.passAt = !h.s.reconcileAt.Equal(h.passAt), h.s.reconcileAt
	if h.unchecked.Load() || loop.Err() != nil || !h.s.retryAt.IsZero() || len(h.s.errHold) > 0 {
		return
	}
	if err != nil || seq != h.s.cursor {
		return
	}
	pr, err := h.s.readProgress(ctx)
	if err != nil {
		return
	}
	questions, err := h.keptQuestions(ctx)
	if err != nil {
		return
	}
	fixes := map[model.TaskID]bool{}
	for _, p := range h.s.projects {
		holds, err := keptRead(h, "holds of "+p.Name, func() ([]model.Hold, error) { return h.st.Holds(ctx, p.Name) })
		if err != nil {
			return
		}
		for _, hd := range holds {
			fixes[hd.FixTask] = true
		}
	}
	if after, err := h.st.LastEventSeq(ctx); err != nil || after != seq {
		return
	}
	asked := map[model.TaskID]bool{}
	for _, q := range questions {
		asked[q.TaskID] = true
	}
	open := map[model.TaskID]bool{}
	for _, t := range pr.tasks {
		open[t.ID] = true
		if _, ok := h.s.project(t.Project); !ok {
			continue
		}
		for _, v := range h.violations(t, pr.runs[t.ID], pr, asked[t.ID]) {
			h.violated(fmt.Sprintf("task %s (%s): %s", t.ID, t.State, v))
		}
	}
	for _, q := range questions {
		if q.TaskID != "" && !open[q.TaskID] && !fixes[q.TaskID] {
			h.violated(fmt.Sprintf("question %s of task %s: %s", q.ID, q.TaskID, violationNoTask))
		}
	}
}

// checkPhases asserts that every task's stored phase is the one DerivePhase gives for its stored rows (SCENARIOS
// RP-48), and returns the rows; an unreadable store is left to the progress checks and not ok.
func (h *harness) checkPhases(ctx context.Context) (rows []store.PhaseRow, ok bool) {
	h.rawMu.RLock()
	rows, err := h.st.PhaseRows(ctx)
	h.rawMu.RUnlock()
	if err != nil {
		return nil, false
	}
	h.phaseMu.Lock()
	if h.phasesSeen == nil {
		h.phasesSeen = map[model.TaskPhase]int{}
	}
	for _, r := range rows {
		h.phasesSeen[r.Phase]++
	}
	h.phaseMu.Unlock()
	for _, r := range rows {
		if want := DerivePhase(r.Task, r.Loop, r.Leases); r.Phase != want {
			h.violated(fmt.Sprintf("task %s (%s): stored phase %q, derived %q", r.Task.ID, r.Task.State, r.Phase, want))
		}
	}
	return rows, true
}

// violations lists what keeps task t from progress after a step.
func (h *harness) violations(t model.Task, runs []model.Run, pr progress, asked bool) []string {
	g := h.s.gapsOf(t, runs, pr.timers[t.ID], asked, pr.leased[t.ID])
	var out []string
	if g.unwatched {
		out = append(out, violationUnwatched)
	}
	if len(g.missing) > 0 {
		out = append(out, violationNoTimers)
	}
	if g.noGate {
		out = append(out, violationNoGate)
	}
	if g.unasked && h.s.d.Owner != nil && slices.Contains(stopStates, t.State) {
		out = append(out, violationUnasked)
	}
	if _, picking := h.s.picking[t.ID]; t.State == model.TaskRunning && g.run.ID == "" && !picking {
		out = append(out, violationNoRun)
	}
	drivers := map[string]bool{ReconcileNoRun: g.noRun, ReconcilePostMerge: g.postMerge, ReconcileMergeError: g.mergeErr}
	for _, reason := range slices.Sorted(maps.Keys(drivers)) {
		if h.passed && drivers[reason] && h.s.stepOf(t.ID, reason) == repairNow {
			out = append(out, violationNoDriver)
			break
		}
	}
	return out
}

// violated fails the test once per distinct violation.
func (h *harness) violated(v string) {
	if h.seen[v] {
		return
	}
	h.seen[v] = true
	if h.onViolation != nil {
		h.onViolation(v)
		return
	}
	h.t.Errorf("progress invariant after a step at %s: %s", h.clk.Now().Format("15:04:05"), v)
}
