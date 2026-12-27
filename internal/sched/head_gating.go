package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/hygiene"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// carriedGate reports whether the gate of run's gating task started while run was still at work, so run may push heads
// nobody checked the scope of. It compares the events, so it holds after run's done_pr and a restart (SCENARIOS GH-105).
// A gate start on fanind's own base merge, which names the head before, leaves the gate carried (MG-56).
func (s *Scheduler) carriedGate(ctx context.Context, run model.Run) (bool, error) {
	cur, err := s.d.Store.Run(ctx, run.ID)
	if err != nil {
		return false, fmt.Errorf("sched: read run %s: %w", run.ID, err)
	}
	if atWork(cur) || cur.State != model.RunReported {
		return atWork(cur), nil
	}
	states, err := s.d.Store.TaskEventsOfType(ctx, run.TaskID, model.EventRunState)
	if err != nil {
		return false, fmt.Errorf("sched: read when run %s reported: %w", run.ID, err)
	}
	starts, err := s.d.Store.TaskEventsOfType(ctx, run.TaskID, model.EventGateStarted)
	if err != nil {
		return false, fmt.Errorf("sched: read the gate starts of %s: %w", run.TaskID, err)
	}
	var reported, started int64
	for _, ev := range states {
		if ev.RunID == run.ID && ev.Attrs[model.AttrRunState] == string(model.RunReported) {
			reported = ev.Seq
		}
	}
	for _, ev := range starts {
		if ev.Attrs[model.AttrFrom] == "" {
			started = ev.Seq
		}
	}
	return started < reported, nil
}

// gatingHead takes a new head of gating run's PR: it is gated at once, or on a carried gate the task goes back to
// running, where the caller sends the head through hygiene and scope first; taken is false then (SCENARIOS GH-105).
// On a carried gate a head that may be fanind's own base merge is judged first, and gated in place when it is (MG-56).
func (s *Scheduler) gatingHead(ctx context.Context, p config.Project, run model.Run, pr int,
	head forge.PR, judged *judgedHead) (taken bool, err error) {
	id := run.TaskID
	if _, held := s.held[id]; held || s.busy[id] != turnIdle || s.inFlight(id, model.LeaseMerge) {
		return true, nil
	}
	carried, err := s.carriedGate(ctx, run)
	if err != nil {
		return true, err
	}
	if !carried {
		return true, s.regateHead(ctx, p, run, pr, head, nil)
	}
	if s.catchingUpOn(id) {
		return true, nil // the head may be a base merge fanind is still making; a later read takes it
	}
	from := s.heads.gated[id]
	if judged == nil || judged.from != from {
		own, err := s.ownMergesOf(ctx, id)
		if err != nil {
			return true, err
		}
		if slices.Contains(own, head.HeadSHA) {
			if s.d.Drain.On() {
				return true, nil // hygiene may push, so a read after the drain takes the head
			}
			s.judgeHead(ctx, p, run, pr, head, own)
			return true, nil
		}
	} else if judged.own {
		return true, s.regateHead(ctx, p, run, pr, head, model.Attrs{model.AttrFrom: from})
	}
	return false, s.leaveGate(ctx, p, run, head.HeadSHA)
}

// leaveGate ends the gate wait of run's task and moves the task back to running for the new head sha.
func (s *Scheduler) leaveGate(ctx context.Context, p config.Project, run model.Run, sha string) error {
	waits, err := s.gateWaits(ctx, run.TaskID)
	if err != nil {
		return err
	}
	if err := s.endReviews(ctx, p, run.TaskID, sha); err != nil {
		return err
	}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := disarm(ctx, tx, waits); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, run.TaskID, model.TaskRunning, HeadDetail)
	})
	if err != nil {
		return fmt.Errorf("sched: take task %s back for its new head: %w", run.TaskID, err)
	}
	delete(s.gates, run.TaskID)
	return nil
}

// gateStarted appends the gate_started event of a gate turn on sha.
func gateStarted(ctx context.Context, tx *store.Tx, p config.Project, run model.Run, pr int, sha string,
	attrs model.Attrs) error {
	_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateStarted, Project: p.Name, TaskID: run.TaskID,
		RunID: run.ID, Detail: headAt(pr, sha), Attrs: attrs})
	return err
}

// gateWaits is the armed gate timers of task id.
func (s *Scheduler) gateWaits(ctx context.Context, id model.TaskID) ([]store.Timer, error) {
	timers, err := s.taskTimers(ctx, id)
	if err != nil {
		return nil, err
	}
	var waits []store.Timer
	for _, t := range timers {
		if gateTimer(t.Kind) {
			waits = append(waits, t)
		}
	}
	return waits, nil
}

// uncheckedHead drops the final gate answer res for a head that a carried gate did not start on and reads the PR for
// headSeen; the gate timer reads the gate again should that head be gone (SCENARIOS GH-105).
func (s *Scheduler) uncheckedHead(ctx context.Context, p config.Project, run model.Run, pr int,
	res gate.Result) (bool, error) {
	gated := s.heads.gated[run.TaskID]
	if gated == "" || res.Head == "" || res.Head == gated || res.Cause == gate.CauseClosed {
		return false, nil
	}
	carried, err := s.carriedGate(ctx, run)
	if err != nil || !carried {
		return false, err
	}
	if err := s.armRegate(ctx, p, run.TaskID, s.d.Clock.Now().Add(gate.RetryInterval)); err != nil {
		return false, err
	}
	s.readHead(ctx, p, run.TaskID, run, pr)
	return true, nil
}

// checkedHead is the only head a merge of run's carried gate may bind to, "" for any other gate.
func (s *Scheduler) checkedHead(ctx context.Context, run model.Run) (string, error) {
	carried, err := s.carriedGate(ctx, run)
	if err != nil || !carried {
		return "", err
	}
	return s.heads.gated[run.TaskID], nil
}

// gateScopeRed reads the head of PR pr in the background and gates it with fanin/scope red, so the worker gets
// the red check. Any other head than asked, the one the owner left as is, has its own scope checked first (SCENARIOS SC-6).
func (s *Scheduler) gateScopeRed(ctx context.Context, p config.Project, run model.Run, pr int, asked string) error {
	if s.d.Gates == nil {
		return s.startGate(ctx, p, run, pr, nil)
	}
	ref := "#" + strconv.Itoa(pr)
	r, target, err := s.d.Gates.For(ctx, p, pr)
	if err != nil {
		return s.askOwnerErr(ctx, p, run, model.StopGate, err, GateErrorDetail+ref+": "+err.Error())
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.headStep(ctx, log, p, run.TaskID, func(ctx context.Context) {
		head, err := r.PR(ctx, target.Repo, target.Number)
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || s.gone(ctx, run.TaskID) {
				return
			}
			switch {
			case err == nil && (asked == "" || head.HeadSHA != asked):
				err = s.headTurn(ctx, p, run, pr, head)
			case err == nil:
				err = s.startGate(ctx, p, run, pr, withScope(head, forge.StatusFailure, s.d.Clock.Now()))
			default:
				err = s.askOwnerErr(ctx, p, run, model.StopGate, err, GateErrorDetail+ref+": "+err.Error())
			}
			if err != nil {
				s.fail(ctx, fmt.Errorf("sched: gate %s of %s with the scope left as is: %w", ref, run.TaskID, err))
			}
		})
	})
	return nil
}

// BaseMergedDetail is the detail of a base_merged event: the base and the head it was merged into.
const BaseMergedDetail = "%s merged into %s"

// judgedHead is the judgement of a new head on a carried gate: own says that it adds only base merges fanind made to
// from, that hygiene found nothing on it and that fanin/scope is green on it.
type judgedHead struct {
	from string
	own  bool
}

// noteOwnMerge stores that fanind merged the base into head of run's task as commit. A merge the forge did not name is
// not stored: nobody could tell it from one somebody else pushed, so its head counts as a push. It runs off the loop;
// the branch is updated already, so a store error is only logged.
func (s *Scheduler) noteOwnMerge(ctx context.Context, p config.Project, run model.Run, head, commit string) {
	if commit == "" {
		return
	}
	attrs := model.Attrs{model.AttrFrom: head, model.AttrHead: commit}
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventBaseMerged, Project: p.Name, TaskID: run.TaskID,
			RunID: run.ID, Detail: fmt.Sprintf(BaseMergedDetail, p.Base, head), Attrs: attrs})
		return err
	})
	if err != nil {
		s.logFor(p.Name, run.TaskID, run.ID).ErrorContext(ctx, "sched: own base merge not recorded; after a restart its "+
			"head counts as a push", "head", head, "commit", commit, "err", err)
	}
}

// noteTidied stores the base merge a repair of head pushed, also when a later step of the repair failed; one without a
// commit is a merge the worker had made.
func (s *Scheduler) noteTidied(ctx context.Context, p config.Project, run model.Run, head string, rep hygiene.Report) {
	s.noteOwnMerge(ctx, p, run, head, rep.Commit)
}

// ownMergesOf reads the commits of the base merges fanind made of task id, also those from before a restart. A go never
// crosses a head on them: it asks s.made alone (SCENARIOS MG-43).
func (s *Scheduler) ownMergesOf(ctx context.Context, id model.TaskID) ([]string, error) {
	evs, err := s.d.Store.TaskEventsOfType(ctx, id, model.EventBaseMerged)
	if err != nil {
		return nil, fmt.Errorf("sched: read the own base merges of %s: %w", id, err)
	}
	own := slices.Clone(s.made[id])
	for _, ev := range evs {
		own = append(own, ev.Attrs[model.AttrHead])
	}
	return own, nil
}

// judgeHead judges off the loop whether head only adds own merges to the gated head of gating run's task and passes
// hygiene and scope; headVerdict takes the answer. The task counts as catching up meanwhile, since hygiene works in its
// worktree (SCENARIOS MG-56).
func (s *Scheduler) judgeHead(ctx context.Context, p config.Project, run model.Run, pr int, head forge.PR,
	own []string) {
	id := run.TaskID
	if s.heads.polls[id] {
		s.heads.again[id] = true
		return
	}
	from := s.heads.gated[id]
	log := s.logFor(p.Name, id, run.ID)
	s.heads.polls[id], s.catchingUp[id] = true, true
	s.goCounted(ctx, log, func(ctx context.Context) {
		var rep hygiene.Report
		err := s.ownHead(ctx, p, from, head.HeadSHA, own)
		if err == nil {
			rep, err = s.ownHygiene(ctx, p, run, head)
		}
		if err == nil && !rep.Merged {
			err = s.ownScope(ctx, p, run, pr, head.HeadSHA)
		}
		if err != nil && ctx.Err() == nil {
			log.WarnContext(ctx, "sched: new head is not taken as fanind's own base merge", "pr", pr, "from", from,
				"head", head.HeadSHA, "err", err)
		}
		s.post(ctx, func(ctx context.Context) {
			delete(s.catchingUp, id)
			s.headVerdict(ctx, p, run, pr, head, rep, from, err)
		})
	})
}

// headVerdict hands the judgement of head to headJudged, which looks at the task anew: own when judgeErr is nil. When
// hygiene pushed another base merge, the PR is read again instead and that head judged; a go may cross that merge only
// when hygiene ended without an error, as in hygieneHead.
func (s *Scheduler) headVerdict(ctx context.Context, p config.Project, run model.Run, pr int, head forge.PR,
	rep hygiene.Report, from string, judgeErr error) {
	id := run.TaskID
	delete(s.heads.polls, id)
	again := s.heads.again[id] || rep.Merged
	delete(s.heads.again, id)
	if ctx.Err() != nil {
		return
	}
	if again {
		defer s.readHead(ctx, p, id, run, pr)
	}
	if rep.Merged {
		if judgeErr == nil {
			s.madeMerge(id, rep.Commit)
		}
		return
	}
	if rep.Title != "" {
		head.Title = rep.Title
	}
	judged := judgedHead{from: from, own: judgeErr == nil}
	if judged.own {
		head = *withScope(head, forge.StatusSuccess, s.d.Clock.Now())
	}
	if err := s.headJudged(ctx, p, id, pr, head, &judged); err != nil {
		s.fail(ctx, fmt.Errorf("sched: gate the judged head of #%d of %s: %w", pr, id, err))
	}
}

// ownHead walks from head back to from; nil means every commit between is a pure base merge fanind made.
func (s *Scheduler) ownHead(ctx context.Context, p config.Project, from, head string, own []string) error {
	pm, ok := s.d.Branches.(PureMerges)
	if !ok {
		return errors.New("the branch work cannot check a merge")
	}
	cur := head
	for range own {
		if !slices.Contains(own, cur) {
			break
		}
		parent, err := pm.PureMerge(ctx, p, cur)
		if err != nil {
			return err
		}
		if parent == from {
			return nil
		}
		cur = parent
	}
	return fmt.Errorf("fanind did not make commit %s on %s", cur, from)
}

// ownHygiene runs PR hygiene on head, an own merge, as hygieneHead does on any other head; an error says that head must
// leave the gate and take that way. rep.Merged says, also next to an error, that hygiene pushed a newer head to judge.
func (s *Scheduler) ownHygiene(ctx context.Context, p config.Project, run model.Run, head forge.PR) (hygiene.Report,
	error) {
	if s.d.Hygiene == nil {
		return hygiene.Report{}, nil
	}
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return hygiene.Report{}, fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	rep, err := s.d.Hygiene.Tidy(ctx, OnTaskHost(p, task), task, head)
	s.noteTidied(ctx, p, run, head.HeadSHA, rep)
	switch {
	case err != nil:
		return rep, fmt.Errorf("sched: tidy the head %s: %w", head.HeadSHA, err)
	case rep.Merged:
		return rep, nil
	case rep.InUse != nil:
		return rep, fmt.Errorf("hygiene did not check %s: the worktree %s is in use", head.HeadSHA, rep.InUse.Dir)
	case len(rep.Violations) > 0:
		return rep, fmt.Errorf("%s breaks a PR rule: %s", head.HeadSHA, strings.Join(rep.Violations, " "))
	}
	return rep, nil
}

// ownScope posts fanin/scope on head and is nil only when it is green; the files the scope implies are recorded as on
// any other head (SCENARIOS SC-24).
func (s *Scheduler) ownScope(ctx context.Context, p config.Project, run model.Run, pr int, head string) error {
	if s.d.Scopes == nil {
		return nil
	}
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	verdict, err := s.d.Scopes.PostScope(ctx, p, pr, head, task)
	if err != nil {
		return fmt.Errorf("sched: post the scope of %s: %w", head, err)
	}
	if verdict.State != forge.StatusSuccess {
		return fmt.Errorf("the scope of %s is %s", head, verdict.State)
	}
	return s.recordImplied(ctx, run, verdict.Implied)
}
