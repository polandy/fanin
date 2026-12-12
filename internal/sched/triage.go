package sched

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/triage"
)

// Triager runs one triage run; *triage.Triager is the real one (SCENARIOS TR-1).
type Triager interface {
	Triage(ctx context.Context, req triage.Request) (triage.Result, error)
}

// CIReruns reruns the failed CI runs of a head that a triage found flaky (SCENARIOS TR-3).
type CIReruns interface {
	// RerunFailed reruns the failed workflow runs of head in p's repo and returns their ids.
	RerunFailed(ctx context.Context, p config.Project, head string) ([]int64, error)
}

// The words and limits of the failure triage (SCENARIOS TR-1 to TR-6).
const (
	// TriageLead leads the status line that names a triage class; the class and the diagnosis follow.
	TriageLead = "triage "
	// TriageEvidence and TriageRecommended lead the evidence and the advice of a triage owner question.
	TriageEvidence    = "; evidence: "
	TriageRecommended = "; recommended: "
	// TriageNote is the open item a capability triage adds to the run's handover; the diagnosis follows.
	TriageNote = "Triage (capability): %s"
	// TriageUsageWhat labels the triage run's token usage.
	TriageUsageWhat = "triage"
	// TriageRerunWait is how long after a flaky rerun the gate reads the PR again.
	TriageRerunWait = time.Minute
	// TriageLostDetail is the diagnosis of a triage whose lease an earlier fanind left.
	TriageLostDetail = "the triage of an earlier fanind did not return"
	// TriageRerunRedDetail is the diagnosis of a flaky triage whose rerun went red again on head.
	TriageRerunRedDetail = "red again on head %s after the flaky rerun: %s"
	// TriageNoRerunDetail is the diagnosis of a flaky triage whose failing step fanind could not rerun.
	TriageNoRerunDetail = "%s; the flaky step was not rerun: %v"
	// triageThenResume ends the advice of a brief or environment question.
	triageThenResume = ", then resume"
)

// errNoRerun is a flaky red that fanind cannot rerun: a verify red, or no CI rerunner.
var errNoRerun = errors.New("sched: no CI rerun for this red")

// triageFix is the owner's fix a brief or environment triage recommends before the resume.
var triageFix = map[triage.Class]string{
	triage.ClassBrief:       "correct or sharpen the task text",
	triage.ClassEnvironment: "fix the tooling, secret, host or forge the evidence names",
}

// rerunOutcome is what a flaky triage's rerun did.
type rerunOutcome struct {
	ids []int64
	err error
}

// triageRed starts one triage of run before a CI or verify red ends in a failure handover, and waits for it; a
// triaged run goes on with today's path, a flaky run red again on its rerun head as capability. handled says redPR
// must not go on (SCENARIOS TR-1, TR-3).
func (s *Scheduler) triageRed(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result,
	why string) (handled bool, err error) {
	if s.d.Triage == nil || (res.Cause != gate.CauseCI && res.Cause != gate.CauseVerify) {
		return false, nil
	}
	if s.inFlight(run.TaskID, model.LeaseTriage) {
		return true, nil
	}
	evs, err := s.d.Store.Events(ctx, run.TaskID)
	if err != nil {
		return false, fmt.Errorf("sched: read the events of %s: %w", run.TaskID, err)
	}
	if last, ok := lastTriage(evs, run.ID); ok {
		if model.TriageClass(last.Attrs[model.AttrTriageClass]) == triage.ClassFlaky &&
			last.Attrs[model.AttrHead] == res.Head {
			return false, s.recordTriage(ctx, p, run, triage.ClassCapability, res.Head,
				fmt.Sprintf(TriageRerunRedDetail, res.Head, last.Detail))
		}
		return false, nil
	}
	if !triageDue(p, run, evs, res) {
		return false, nil
	}
	held, err := s.hasLease(ctx, run.TaskID, model.LeaseTriage)
	if err != nil || held {
		if err == nil {
			err = s.recordTriage(ctx, p, run, triage.ClassFailed, res.Head, TriageLostDetail)
		}
		return false, err
	}
	return true, s.startTriage(ctx, p, run, pr, res, why)
}

// triageDue reports whether red res would end run in a failure handover: the diagnosis run's fix rounds are used,
// the next fix round spends the budget, or the red cause repeats (AW-39, GH-33).
func triageDue(p config.Project, run model.Run, evs []model.Event, res gate.Result) bool {
	if run.Budget.FixRounds >= DiagnosisAfterFixRounds || run.Budget.FixRounds+1 > p.Budgets.FixRoundsPerRun {
		return true
	}
	key := redCause(res)
	return res.Cause == gate.CauseCI && key != "" && sameAsLastRed(evs, key, res.Head)
}

// triagedRed is evs without the red verdict run got on head before its triage of that head: the breaker that runs
// after the triage compares the red with the one before it, as it would have without the triage (GH-33, TR-4).
func triagedRed(evs []model.Event, run model.RunID, head string) []model.Event {
	last, ok := lastTriage(evs, run)
	if !ok || last.Attrs[model.AttrHead] != head {
		return evs
	}
	return slices.DeleteFunc(slices.Clone(evs), func(ev model.Event) bool {
		if ev.Type != model.EventGateVerdict || ev.RunID != run {
			return false
		}
		v, err := model.ParseGateVerdict(ev.Detail, ev.At)
		return err == nil && v.State == model.VerdictRed && v.Head == head
	})
}

// lastTriage is the latest triaged event of run id among evs.
func lastTriage(evs []model.Event, id model.RunID) (model.Event, bool) {
	for _, ev := range slices.Backward(evs) {
		if ev.Type == model.EventTriaged && ev.RunID == id {
			return ev, true
		}
	}
	return model.Event{}, false
}

// startTriage runs the triage of run off the loop under a lease; a flaky CI red is rerun there too.
func (s *Scheduler) startTriage(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result,
	why string) error {
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	req := triage.Request{Project: p.Name, Dir: p.Path, Model: p.Roles.Picker.Model, Task: task.Prompt, Red: why,
		Evidence: res.RedKey}
	l, actx, err := s.takeLease(ctx, p, run.TaskID, model.LeaseTriage, string(run.ID), func(ctx context.Context) error {
		return s.triaged(ctx, p, run, pr, res, triage.Result{}, ErrLeaseExpired, rerunOutcome{})
	})
	if err != nil {
		return err
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.goCounted(actx, log, func(ctx context.Context) {
		tr, terr := s.d.Triage.Triage(ctx, req)
		rr := rerunOutcome{err: errNoRerun}
		if terr == nil && tr.Class == triage.ClassFlaky && res.Cause == gate.CauseCI && s.d.CIRerun != nil {
			rr.ids, rr.err = s.d.CIRerun.RerunFailed(ctx, p, res.Head)
		}
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || !s.endLease(ctx, l) {
				return
			}
			if err := s.triaged(ctx, p, run, pr, res, tr, terr, rr); err != nil {
				s.failWith(ctx, log, fmt.Errorf("sched: apply the triage of %s: %w", run.ID, err))
			}
		})
	})
	return nil
}

// triaged applies a finished triage of run: brief and environment ask the owner, flaky reads the gate again after
// the rerun, capability and a failed triage take today's path (SCENARIOS TR-2 to TR-5).
func (s *Scheduler) triaged(ctx context.Context, p config.Project, run model.Run, pr int, res gate.Result,
	tr triage.Result, terr error, rr rerunOutcome) error {
	if err := s.recordUsage(ctx, p, run.TaskID, model.PhaseFix, TriageUsageWhat,
		cmp.Or(p.Roles.Picker.Model, s.d.Config.Picker.Model), tr.Usage); err != nil {
		return err
	}
	cur, ok, err := s.liveRun(ctx, run.TaskID, run.ID)
	if err != nil {
		return err
	}
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	if !ok || cur.State != model.RunReported || task.State != model.TaskGating {
		s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: triage returned after the run moved on",
			"run_state", cur.State, "task_state", task.State)
		return nil
	}
	class, diag := triageClass(tr, terr, rr)
	switch class {
	case triage.ClassBrief, triage.ClassEnvironment:
		detail := TriageLead + string(class) + ": " + diag + TriageEvidence + cmp.Or(res.RedKey, res.String()) +
			TriageRecommended + triageFix[class] + triageThenResume
		return s.askOwnerAttrs(ctx, p, cur, model.Attrs{model.AttrResume: model.AttrTrue},
			func(ctx context.Context, tx *store.Tx) (string, error) {
				_, err := tx.AppendEvent(ctx, triageEvent(p, cur, class, res.Head, diag))
				return BlockedDetail + cur.Worker.Agent + ": " + detail, err
			})
	case triage.ClassFlaky:
		return s.rerunGate(ctx, p, cur, res.Head, diag)
	}
	if err := s.recordTriage(ctx, p, cur, class, res.Head, diag); err != nil {
		return err
	}
	return s.redPR(ctx, p, cur, pr, res)
}

// triageClass is the class and diagnosis a triage gave: a failed run or an unknown class is failed, a flaky red
// that was not rerun is capability.
func triageClass(tr triage.Result, terr error, rr rerunOutcome) (triage.Class, string) {
	switch {
	case terr != nil:
		return triage.ClassFailed, terr.Error()
	case !slices.Contains(triage.Classes, tr.Class):
		return triage.ClassFailed, fmt.Sprintf("%v: class %q: %s", triage.ErrBadTriage, tr.Class, tr.Diagnosis)
	case tr.Class == triage.ClassFlaky && rr.err != nil:
		return triage.ClassCapability, fmt.Sprintf(TriageNoRerunDetail, tr.Diagnosis, rr.err)
	}
	return tr.Class, tr.Diagnosis
}

// rerunGate records the flaky triage of run on head and reads the gate again once the rerun has started.
func (s *Scheduler) rerunGate(ctx context.Context, p config.Project, run model.Run, head, diag string) error {
	due := s.d.Clock.Now().Add(TriageRerunWait)
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if _, err := tx.AppendEvent(ctx, triageEvent(p, run, triage.ClassFlaky, head, diag)); err != nil {
			return err
		}
		_, err := tx.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: run.TaskID, Kind: gate.TimerRetry, DueAt: due})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: record the flaky rerun of %s: %w", run.TaskID, err)
	}
	s.gates[run.TaskID] = gate.State{}
	return nil
}

// recordTriage appends the triaged event of run.
func (s *Scheduler) recordTriage(ctx context.Context, p config.Project, run model.Run, class triage.Class, head,
	diag string) error {
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, triageEvent(p, run, class, head, diag))
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: record the triage of %s: %w", run.ID, err)
	}
	s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: "+TriageLead+string(class), "diagnosis", diag)
	return nil
}

// triageEvent is the triaged event of run with class, the red head and the diagnosis.
func triageEvent(p config.Project, run model.Run, class triage.Class, head, diag string) model.Event {
	attrs := model.Attrs{model.AttrTriageClass: string(class)}
	if head != "" {
		attrs[model.AttrHead] = head
	}
	return model.Event{Type: model.EventTriaged, Project: p.Name, TaskID: run.TaskID, RunID: run.ID,
		Detail: model.CapField(diag), Attrs: attrs}
}

// capabilityTriage is the diagnosis of run's latest triage when its class is capability.
func (s *Scheduler) capabilityTriage(ctx context.Context, run model.Run) (string, bool, error) {
	evs, err := s.d.Store.Events(ctx, run.TaskID)
	if err != nil {
		return "", false, fmt.Errorf("sched: read the events of %s: %w", run.TaskID, err)
	}
	last, ok := lastTriage(evs, run.ID)
	if !ok || model.TriageClass(last.Attrs[model.AttrTriageClass]) != triage.ClassCapability {
		return "", false, nil
	}
	return last.Detail, true, nil
}
