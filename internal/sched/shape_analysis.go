package sched

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
)

// The details and verdict notes of an ended analysis (SCENARIOS FP-3, GH-11, GH-12).
const (
	// AnalysisIssueDetail leads the detail of an analysis that filed an issue for the owner.
	AnalysisIssueDetail = "analysis needs-owner "
	// AnalysisFileDetail leads the detail of an analysis that ended in a stored result file; the file's name follows.
	AnalysisFileDetail = "analysis result file "
	// AnalysisNoFileDetail leads the question of an analysis that reported a file fanind did not store.
	AnalysisNoFileDetail = "analysis contract violation: reported a result file but fanind holds none for this task"
	// AnalysisViolationDetail leads the question of an analysis that put its answer into a repo or a tracker.
	AnalysisViolationDetail = "analysis contract violation: reported "
	// AnalysisPRViolationLog is the log line of an analysis that opened a PR instead of a file result.
	AnalysisPRViolationLog = "analysis contract violation: opened a PR, an analysis ends in a file result"
	// GatingDetail leads the detail of an analysis whose PR is being gated.
	GatingDetail = "gating "
	// ReadyDetail leads the gate verdict of an analysis PR that waits for the owner's go.
	ReadyDetail = model.ReadyVerdictPrefix
	// GateErrorDetail leads the detail of an analysis PR whose gate could not be read.
	GateErrorDetail = "ERROR "
	// GateCodeNote ends the verdict of a green PR that changes more than docs.
	GateCodeNote = "changes more than docs, the owner's go merges"
	// GateDocsNote ends the verdict of a green docs-only PR.
	GateDocsNote = "docs only, the owner's go merges"
	// GateUnreadNote is the verdict of a PR no gate reader can read; the owner checks it before the go.
	GateUnreadNote = model.GateUnreadNote
	// GateNoPRDetail is the question of a gating task that has neither a result nor a PR to read.
	GateNoPRDetail = "gating without a result or a PR to read"
)

// closeByHand is logged when an ended analysis's pane cannot be closed.
const closeByHand = "sched: cannot close the pane of an ended analysis; close it by hand"

// GateWaits is logged once per GitHub wait with the pending reason; the reads inside the wait log gateReadsAgain.
const GateWaits = "sched: gate waits on a pending PR"

// gateReadsAgain is the debug line of every non-final gate step that is not a new wait.
const gateReadsAgain = "sched: gate reads again"

// The states of a task's gate turn; a timer that fires while its own turn is in flight reads again after it.
type turnState int

const (
	turnIdle turnState = iota
	turnRunning
	turnAgain
)

// PRGates opens the gate of one PR of a project.
type PRGates interface {
	For(ctx context.Context, p config.Project, pr int) (gate.Reader, gate.Target, error)
}

// finishAnalysis ends a running analysis task by its reported result (SCENARIOS FP-3); other tasks are left alone.
func (s *Scheduler) finishAnalysis(ctx context.Context, p config.Project, ev model.Event) error {
	task, err := s.d.Store.Task(ctx, ev.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", ev.TaskID, err)
	}
	if task.Shape != model.ShapeAnalysis || task.State != model.TaskRunning {
		return nil
	}
	run, err := s.d.Store.Run(ctx, ev.RunID)
	if err != nil {
		return fmt.Errorf("sched: read run %s: %w", ev.RunID, err)
	}
	if run.State != model.RunReported || run.Result == nil {
		return nil
	}
	res := *run.Result
	switch res.Kind {
	case model.ResultFile:
		return s.finishFile(ctx, p, run, res)
	case model.ResultDonePR:
		s.flagViolation(p, run, res)
		return s.startGate(ctx, p, run, res.PR, nil)
	case model.ResultIssue:
		return s.blockAnalysis(ctx, p, run, fmt.Sprintf("%s%s; an analysis ends in a file result (kind %s), never in a "+
			"repo or a tracker", AnalysisViolationDetail, res.Kind, model.ResultFile))
	case model.ResultNothing:
		return s.nothingReported(ctx, p, run, res.Text)
	case model.ResultBlocked:
		return s.blocked(ctx, p, task, run, res)
	}
	return s.blockAnalysis(ctx, p, run, fmt.Sprintf("analysis reported %s; it ends with %s, %s or %s",
		res.Kind, model.ResultFile, model.ResultNothing, model.ResultBlocked))
}

// closeAnalysis ends the run succeeded and the task done with detail, then closes the pane.
func (s *Scheduler) closeAnalysis(ctx context.Context, p config.Project, run model.Run, detail string) error {
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunState(ctx, run.ID, model.RunSucceeded, detail); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, run.TaskID, model.TaskDone, detail)
	})
	if err != nil {
		return fmt.Errorf("sched: end analysis %s: %w", run.TaskID, err)
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	log.InfoContext(ctx, "sched: analysis ended", "agent", run.Worker.Agent, "detail", detail)
	s.unwatch(run.ID)
	h := handle(p.Name, run)
	s.closing[run.ID] = true
	s.goCounted(ctx, log, func(ctx context.Context) {
		err := s.d.Runtime.Stop(ctx, h)
		s.post(ctx, func(ctx context.Context) {
			delete(s.closing, run.ID)
			if ctx.Err() != nil {
				return
			}
			if err := s.markClosed(ctx, run, err); err != nil {
				log.ErrorContext(ctx, closeByHand, "agent", h.Agent, "pane", h.Pane, "err", err)
			}
		})
	})
	return nil
}

// blockAnalysis moves the task to needs_owner and notifies the owner; the pane stays open.
func (s *Scheduler) blockAnalysis(ctx context.Context, p config.Project, run model.Run, why string) error {
	return s.askOwner(ctx, p, run, BlockedDetail+run.Worker.Agent+": "+why)
}

// askOwner moves the task to needs_owner with detail; without an owner channel it sends detail as a note, else the
// stuck question's note carries it (OA-16). A failed note is recorded and never undoes the move.
// The question is not retryable: a retry would end the same way.
func (s *Scheduler) askOwner(ctx context.Context, p config.Project, run model.Run, detail string) error {
	return s.askOwnerWith(ctx, p, run, fixedDetail(detail))
}

// askOwnerWith is askOwner whose detail build writes first in the move's transaction.
func (s *Scheduler) askOwnerWith(ctx context.Context, p config.Project, run model.Run, build detailTx) error {
	return s.askOwnerRetry(ctx, p, run, false, build)
}

// note sends n and records notified or notify_failed.
func (s *Scheduler) note(ctx context.Context, log *slog.Logger, run model.Run, n notify.Note) {
	ev := model.Event{Type: model.EventNotified, Project: n.Project, TaskID: n.TaskID, RunID: run.ID, Detail: n.Text}
	if err := s.d.Notify.Notify(ctx, n); err != nil {
		ev.Type = model.EventNotifyFailed
		ev.Detail = fmt.Sprintf("note on %s failed: %v", n.TaskID, err)
		log.ErrorContext(ctx, "sched: note failed", "err", err)
	}
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, ev)
		return err
	})
	if err != nil && ctx.Err() == nil {
		log.ErrorContext(ctx, "sched: note event not recorded", "err", err)
	}
}

// gateTurn reads the gate once in the background; gated applies the answer on the loop.
func (s *Scheduler) gateTurn(ctx context.Context, p config.Project, run model.Run, pr int) error {
	return s.gateRead(ctx, p, run, pr, nil)
}

// gateRead is gateTurn whose first PR read is head when it is set. A read in flight reads again once it ends; one
// that outlives its lease is read again (SCENARIOS WD-9).
func (s *Scheduler) gateRead(ctx context.Context, p config.Project, run model.Run, pr int, head *forge.PR) error {
	ref := "#" + strconv.Itoa(pr)
	if s.inFlight(run.TaskID, model.LeaseGate) {
		s.busy[run.TaskID] = turnAgain
		return nil
	}
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	if s.d.Gates == nil {
		return s.verdict(ctx, p, run, model.GateVerdict{Gate: model.GateNone, State: model.VerdictPending, Ready: true,
			PR: pr, Summary: GateUnreadNote})
	}
	r, target, err := s.d.Gates.For(ctx, p, pr)
	if err != nil {
		return s.askOwnerErr(ctx, p, run, err, GateErrorDetail+ref+": "+err.Error())
	}
	if head != nil {
		r = &headReader{Reader: r, head: head}
	}
	tap := &ciTap{Reader: r}
	w := gate.NewWatcher(tap, s.d.Clock, p.Gate, p.Name, run.TaskID, target)
	st := s.gates[run.TaskID]
	l, actx, err := s.takeLease(ctx, p, run.TaskID, model.LeaseGate, ref, func(ctx context.Context) error {
		delete(s.busy, run.TaskID)
		return s.gateAgain(ctx, p, run, pr)
	})
	if err != nil {
		s.gates[run.TaskID] = st
		return err
	}
	s.busy[run.TaskID] = turnRunning
	delete(s.mergeErr, run.TaskID)
	log := s.logFor(p.Name, run.TaskID, run.ID)
	scopes := !s.scopeChecked[run.TaskID]
	s.scopeChecked[run.TaskID] = true
	s.goCounted(actx, log, func(ctx context.Context) {
		if scopes {
			s.checkTokenScope(ctx, p, run, r, target)
		}
		step, err := w.Turn(ctx, storeTimers{s.d.Store}, st)
		var files []string
		var filesErr error
		if err == nil && step.Final && step.Err == nil && needsFiles(p, task, step.Result.Verdict) {
			files, filesErr = tap.Files(ctx, target.Repo, target.Number)
		}
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || !s.endLease(ctx, l) {
				return
			}
			again := s.busy[run.TaskID] == turnAgain
			delete(s.busy, run.TaskID)
			if s.gone(ctx, run.TaskID) {
				return
			}
			s.recordCI(ctx, p, run, tap)
			if err == nil {
				step.Result = tap.stampRed(step)
				err = s.gated(ctx, p, run, task, target, step, files, filesErr)
			}
			if err == nil && !step.Final && tap.ok {
				err = s.reviewEarly(ctx, p, run, target, tap.pr)
			}
			if err == nil && again {
				err = s.readAgain(ctx, p, run, pr, step.Final)
			}
			if err != nil {
				// A failed step keeps the wait so the reconciler reads the gate again.
				if _, waits := s.gates[run.TaskID]; !waits {
					s.gates[run.TaskID] = st
				}
				s.fail(ctx, fmt.Errorf("sched: gate %s of task %s: %w", ref, run.TaskID, err))
			}
		})
	})
	return nil
}

// readAgain serves a gate read asked for while run's was in flight: the newest run's when a fresh run superseded run,
// else run's own unless its step was final.
func (s *Scheduler) readAgain(ctx context.Context, p config.Project, run model.Run, pr int, final bool) error {
	runs, err := s.d.Store.Runs(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read the runs of %s: %w", run.TaskID, err)
	}
	if next, npr, ok := gatedPR(runs); ok && next.ID != run.ID {
		return s.gateAgain(ctx, p, next, npr)
	}
	if final {
		return nil
	}
	return s.gateTurn(ctx, p, run, pr)
}

// gateAgain reads the gate of pr again while the task still gates and its own merge is not in flight.
func (s *Scheduler) gateAgain(ctx context.Context, p config.Project, run model.Run, pr int) error {
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	if task.State != model.TaskGating || s.inFlight(run.TaskID, model.LeaseMerge) {
		return nil
	}
	return s.gateTurn(ctx, p, run, pr)
}

// gated applies one gate step on target: a head without a review gets fanin's review, a PR task goes on in gatedPR,
// a green analysis PR waits for the owner's go, any other final answer goes to the owner.
func (s *Scheduler) gated(ctx context.Context, p config.Project, run model.Run, task model.Task, target gate.Target,
	step gate.Step, files []string, filesErr error) error {
	pr := target.Number
	ref := "#" + strconv.Itoa(pr)
	if skip, err := s.staleGate(ctx, run); err != nil || skip {
		return err
	}
	if !step.Final {
		prev := s.gates[run.TaskID]
		s.gates[run.TaskID] = step.State
		log := s.logFor(p.Name, run.TaskID, run.ID)
		if step.Timer.Kind == gate.TimerWait && step.State.Waits != prev.Waits {
			log.InfoContext(ctx, GateWaits, "pr", ref, "wait", step.Result.Wait, "waits", step.State.Waits,
				"until", step.State.WaitEnds, "pending", step.Result.Pending)
		} else {
			log.DebugContext(ctx, gateReadsAgain, "pr", ref, "wait", step.Result.Wait, "pending", step.Result.Pending,
				"timer", step.Timer.Kind, "due", step.Timer.DueAt)
		}
		return nil
	}
	delete(s.gates, run.TaskID)
	s.clashScan(ctx, p, run, pr, step.Err == nil)
	switch {
	case step.Err == nil && s.verifiable(run.TaskID, step.Result):
		return s.catchUpThen(ctx, p, run, task, pr, step.Result.Head, model.LeaseVerify, s.verify)
	case step.Err == nil && s.reviewable(run.TaskID, step.Result):
		return s.catchUpThenReview(ctx, p, run, task, pr, step.Result.Head)
	case step.Err != nil:
		return s.askOwner(ctx, p, run, GateErrorDetail+ref+": "+step.Err.Error())
	case task.Shape == model.ShapePR:
		return s.gatedPR(ctx, p, run, task, greenVerdict(target, step.Result), step.Result, files, filesErr)
	case step.Result.Cause == gate.CauseUnposted:
		return s.gateBroken(ctx, p, run, pr, strings.Join(step.Result.Reasons, "; "))
	case step.Result.Cause == gate.CauseOutage:
		return s.forgeOutage(ctx, p, run, pr, step.Result)
	case !step.Result.Verdict.IsGreen():
		return s.blockAnalysis(ctx, p, run, ref+" "+step.Result.String())
	}
	docs := step.Result.Verdict == gate.GreenDocs ||
		(step.Result.Verdict == gate.Green && filesErr == nil && gate.DocsOnly(files))
	note := GateCodeNote
	if docs {
		note = GateDocsNote
	}
	if filesErr != nil {
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: PR files unreadable; counted as code",
			"pr", ref, "err", filesErr)
	}
	s.bindReady(run.TaskID, step.Result.Head)
	v := greenVerdict(target, step.Result)
	v.Summary = step.Result.String() + "; " + note
	return s.ready(ctx, p, run, v)
}

// verdict records v, stamped now, as the task's gate verdict; the task stays gating (SCENARIOS UI-11).
func (s *Scheduler) verdict(ctx context.Context, p config.Project, run model.Run, v model.GateVerdict) error {
	v.At = s.d.Clock.Now()
	detail, err := v.Detail()
	if err != nil {
		return fmt.Errorf("sched: %w", err)
	}
	attrs := verdictAttrs(v)
	return s.recordVerdict(ctx, p, run, v, detail, attrs)
}

// recordVerdict appends the gate_verdict event of v with its attrs and logs the verdict.
func (s *Scheduler) recordVerdict(ctx context.Context, p config.Project, run model.Run, v model.GateVerdict,
	detail string, attrs model.Attrs) error {
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: p.Name, TaskID: run.TaskID,
			RunID: run.ID, Detail: detail, Attrs: attrs})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: record the gate verdict of %s: %w", run.TaskID, err)
	}
	s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: gate verdict",
		"verdict", v.Line())
	return nil
}

// fireGate disarms a due gate timer and reads the gate again while the task is still gating; a task whose own
// merge is in flight reads nothing (SCENARIOS MG-11), the merge's end decides.
func (s *Scheduler) fireGate(ctx context.Context, p config.Project, t store.Timer, task model.Task,
	runs []model.Run) error {
	if err := s.rearm(ctx, t, time.Time{}, nil); err != nil {
		return err
	}
	if task.State != model.TaskGating || len(runs) == 0 {
		return nil
	}
	if merging, err := s.hasLease(ctx, task.ID, model.LeaseMerge); err != nil || merging {
		return err
	}
	if s.busy[task.ID] != turnIdle {
		s.busy[task.ID] = turnAgain
		return nil
	}
	run, pr, ok := gatedPR(runs)
	if !ok {
		return s.ungated(ctx, p, task, runs)
	}
	return s.gateTurn(ctx, p, run, pr)
}

// gatedPR is the latest run of a gating task and the PR the newest done_pr result of its runs names.
func gatedPR(runs []model.Run) (model.Run, int, bool) {
	for i := len(runs) - 1; i >= 0; i-- {
		if r := runs[i].Result; r != nil && r.Kind == model.ResultDonePR && r.PR > 0 {
			return runs[len(runs)-1], r.PR, true
		}
	}
	return model.Run{}, 0, false
}

// storeTimers arms each gate timer in its own transaction.
type storeTimers struct{ st *store.Store }

func (t storeTimers) ArmTimer(ctx context.Context, timer store.Timer) (string, error) {
	var id string
	err := t.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		var err error
		id, err = tx.ArmTimer(ctx, timer)
		return err
	})
	return id, err
}
