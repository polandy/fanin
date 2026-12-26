package sched

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

// The options of a gated question.
const (
	gatedGoHint = "the go for this PR head; the PR merges, a moved head is refused"
	// gatedSessionHint is the Go option of a head whose go needs the confirm session (SCENARIOS OA-107).
	gatedSessionHint = "refused here: run fanin go, then approve it in the web UI's confirm session"
	gatedLeave       = "Leave it"
	gatedLeaveH      = "no change; the PR stays in ready for go"
	// DraftNote ends the verdict and the question of a green PR that is still a draft.
	DraftNote = "the PR is a draft; mark it ready on the forge, then fanin go"
)

// needsGo records the green verdict of a PR whose merge needs the owner's go because its diff loosens a guarded
// file, lands it in ready for go and asks the owner once; its reason guarded_path makes the go need the confirm
// session (SCENARIOS MG-15, QL-6, OA-107).
func (s *GateControl) needsGo(ctx context.Context, p config.Project, run model.Run, v model.GateVerdict,
	res gate.Result) error {
	v.Reason = model.ReasonGuardedPath
	return s.awaitGo(ctx, p, run, v, res, model.StopGuard, res.String())
}

// awaitGo lands the green PR of v in ready for go with why as the verdict summary and asks the owner once, for
// a head that holds the base (MG-43); a go standing for that head of a non-draft PR merges instead (MG-39).
func (s *GateControl) awaitGo(ctx context.Context, p config.Project, run model.Run, v model.GateVerdict,
	res gate.Result, cause model.StopCause, why string) error {
	delete(s.host.slotWaiting(), run.TaskID)
	if err := s.endEarlyGo(ctx, p, run, res); err != nil {
		return err
	}
	stands := !res.Draft && s.host.standingGo(run.TaskID, res.Head)
	if res.Draft && s.host.goAgains()[run.TaskID] {
		if err := s.host.endGo(ctx, p, run, res.Head, draftGo); err != nil {
			return err
		}
	}
	if !stands {
		delete(s.host.goAgains(), run.TaskID)
	}
	v.State, v.Head, v.Summary = model.VerdictGreen, res.Head, why
	if stands {
		s.host.bindReady(run.TaskID, res.Head)
		return s.host.ready(ctx, p, run, v)
	}
	return s.host.askCurrent(ctx, p, run, v.PR, res.Head, func(ctx context.Context) error {
		s.host.bindAsked(run.TaskID, res.Head)
		if err := s.host.ready(ctx, p, run, v); err != nil {
			return err
		}
		about := goCover{head: res.Head, findings: ownerFindings(res), session: v.Reason == model.ReasonGuardedPath}
		return s.askGated(ctx, p, run.TaskID, cause, about,
			fmt.Sprintf("PR #%d is green and waits for your go: %s", v.PR, why))
	})
}

// askGated asks the owner about task once while no gated question of it is open; its Go binds to the PR head
// of about and covers its findings. An open one for another head, whose Go would be refused, is closed and asked anew (MG-43).
func (s *GateControl) askGated(ctx context.Context, p config.Project, id model.TaskID, cause model.StopCause,
	about goCover, text string) error {
	head := about.head
	if s.d.Owner == nil {
		return nil
	}
	qs, err := s.d.Store.OpenQuestions(ctx)
	if err != nil {
		return fmt.Errorf("sched: read the open questions for the gated task %s: %w", id, err)
	}
	for _, q := range qs {
		if q.TaskID != id || q.Kind != model.QuestionGated {
			continue
		}
		if head == "" || q.Head == "" || q.Head == head {
			return nil
		}
		if err := s.closeGated(ctx, id); err != nil {
			return err
		}
		break
	}
	goHint := gatedGoHint
	if about.session {
		goHint = gatedSessionHint
	}
	q := model.OwnerQuestion{ID: rand.Text(), TaskID: id, Project: p.Name, Kind: model.QuestionGated, Cause: cause, Question: text,
		Head: head, Options: []model.Option{{Label: model.GatedGo, Description: goHint},
			{Label: gatedLeave, Description: gatedLeaveH}},
		Recommended: 0}
	if _, err := s.d.Owner.AskNote(ctx, q); err != nil {
		return fmt.Errorf("sched: ask the owner about the gated task %s: %w", id, err)
	}
	s.covers[id] = about
	return nil
}

// closeGated closes the gated questions of a task whose PR got the go or merged.
func (s *GateControl) closeGated(ctx context.Context, id model.TaskID) error {
	if s.d.Owner == nil {
		return nil
	}
	if err := s.d.Owner.CloseGated(ctx, id); err != nil {
		return fmt.Errorf("sched: close the gated question of %s: %w", id, err)
	}
	return nil
}

// watchGated raises each gating task of p whose latest verdict is green but not ready, with no merge, hold, timer,
// lease or owner item to wait on, for loop_stall_after: such a task would sit forever (SCENARIOS MG-16).
func (s *GateControl) watchGated(ctx context.Context, p config.Project) error {
	grace := p.LoopStallAfter.Std()
	view, err := s.host.view(ctx, p)
	if err != nil {
		return err
	}
	armed, err := s.armedTasks(ctx)
	if err != nil {
		return err
	}
	for _, t := range view.tasks {
		if t.State != model.TaskGating || s.waitsOnSomething(ctx, t.ID, armed) {
			continue
		}
		v, ok, err := s.latestVerdict(ctx, t.ID)
		if errors.Is(err, model.ErrMalformedVerdict) {
			if err := s.regateUnparsed(ctx, p, t); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if !stuckGreen(v, ok) || s.headMovedOn(t.ID, v) {
			continue
		}
		due := v.At.Add(grace)
		if now := s.d.Clock.Now(); now.Before(due) {
			s.host.wakeStallBy(due)
			continue
		}
		if err := s.recheckGreen(ctx, p, t.ID, v); err != nil {
			return err
		}
	}
	return nil
}

// stuckGreen says whether verdict v, ok false when there is none, is green but not ready.
func stuckGreen(v model.GateVerdict, ok bool) bool {
	return ok && v.State == model.VerdictGreen && !v.Ready
}

// recheckGreen reads the gate of the PR of stuck task id once off the loop before the owner is asked: its verdict
// v may be for a head that moved meanwhile (SCENARIOS MG-16).
func (s *GateControl) recheckGreen(ctx context.Context, p config.Project, id model.TaskID, v model.GateVerdict) error {
	if s.d.Gates == nil {
		return s.askStuckGreen(ctx, p, id, v, v.Head)
	}
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", id, err)
	}
	runs, err := s.d.Store.Runs(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read the runs of %s: %w", id, err)
	}
	run, pr, ok := gatedPR(task, runs)
	if !ok {
		return nil
	}
	s.host.stuckReading()[id] = true
	log := s.logFor(p.Name, id, run.ID)
	s.host.goCounted(ctx, log, func(ctx context.Context) {
		res, err := s.readStuck(ctx, p, pr)
		s.host.post(ctx, func(ctx context.Context) {
			delete(s.host.stuckReading(), id)
			if err := s.stuckRead(ctx, p, run, pr, v, res, err); err != nil {
				log.ErrorContext(ctx, "sched: stuck green check failed", "pr", pr, "err", err)
			}
		})
	})
	return nil
}

// readStuck reads the gate of PR pr of p once.
func (s *GateControl) readStuck(ctx context.Context, p config.Project, pr int) (gate.Result, error) {
	r, target, err := s.d.Gates.For(ctx, p, pr)
	if err != nil {
		return gate.Result{}, err
	}
	return gate.Read(ctx, r, target)
}

// stuckRead asks the owner about the stuck task of run only when the read res, or readErr, finds the PR green on
// the head of its verdict v and the task still waits on nothing; any other read gates the current head again.
func (s *GateControl) stuckRead(ctx context.Context, p config.Project, run model.Run, pr int, v model.GateVerdict,
	res gate.Result, readErr error) error {
	id := run.TaskID
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", id, err)
	}
	armed, err := s.armedTasks(ctx)
	if err != nil {
		return err
	}
	if task.State != model.TaskGating || s.waitsOnSomething(ctx, id, armed) {
		return nil
	}
	cur, ok, err := s.latestVerdict(ctx, id)
	if err != nil {
		return err
	}
	if !stuckGreen(cur, ok) || !cur.At.Equal(v.At) || cur.Head != v.Head {
		return nil
	}
	log := s.logFor(p.Name, id, run.ID)
	if readErr == nil && res.Verdict.IsGreen() && res.Head != "" && (v.Head == "" || res.Head == v.Head) {
		return s.askStuckGreen(ctx, p, id, v, res.Head)
	}
	log.InfoContext(ctx, "sched: stuck green verdict is stale; the gate reads the current head again", "pr", pr,
		"verdict_head", v.Head, "head", res.Head, "verdict", res.Verdict, "err", readErr)
	return s.host.gateTurn(ctx, p, run, pr)
}

// askStuckGreen logs stuck task id and asks the owner once about its green verdict v, the go bound to head.
func (s *GateControl) askStuckGreen(ctx context.Context, p config.Project, id model.TaskID, v model.GateVerdict,
	head string) error {
	s.logFor(p.Name, id, "").ErrorContext(ctx, "sched: gating task is green but neither merges nor waits for the owner",
		"pr", v.PR, "head", head)
	text := fmt.Sprintf("Task %s: PR #%d is green but neither merges nor waits for your go: no merge runs and "+
		"nothing is held. Read fanind's log, or run fanin go and approve it in the confirm session to merge it.", id, v.PR)
	if head != "" {
		text = fmt.Sprintf("Task %s: PR #%d is green at head %s but neither merges nor waits for your go: no merge "+
			"runs and nothing is held. Read fanind's log, or run fanin go and approve it in the "+
			"confirm session to merge that head.", id, v.PR, head)
	}
	return s.askGated(ctx, p, id, model.StopOther, goCover{head: head, session: true}, text)
}

// armedTasks are the tasks with an armed timer.
func (s *GateControl) armedTasks(ctx context.Context) (map[model.TaskID]bool, error) {
	timers, err := s.d.Store.ArmedTimers(ctx)
	if err != nil {
		return nil, fmt.Errorf("sched: read the armed timers: %w", err)
	}
	armed := map[model.TaskID]bool{}
	for _, t := range timers {
		armed[t.TaskID] = true
	}
	return armed, nil
}

// regateUnparsed reads the gate again for gating task t whose latest verdict cannot be parsed; the new verdict
// replaces it (SCENARIOS GH-51).
func (s *GateControl) regateUnparsed(ctx context.Context, p config.Project, t model.Task) error {
	runs, err := s.d.Store.Runs(ctx, t.ID)
	if err != nil {
		return fmt.Errorf("sched: read the runs of %s: %w", t.ID, err)
	}
	run, pr, ok := gatedPR(t, runs)
	if !ok {
		return nil
	}
	s.logFor(p.Name, t.ID, run.ID).WarnContext(ctx, "sched: gate verdict unparsed, reading the gate again", "pr", pr)
	return s.host.gateTurn(ctx, p, run, pr)
}

// waitsOnSomething is movesOnItsOwn; an unreadable lease counts as a wait.
func (s *GateControl) waitsOnSomething(ctx context.Context, id model.TaskID, armed map[model.TaskID]bool) bool {
	moves, err := s.movesOnItsOwn(ctx, id, armed)
	return moves || err != nil
}

// movesOnItsOwn says whether gating task id has a worker turn, held merge, lease, gate wait, timer or slot wait that will
// move it on its own, or a stuck green check or a catch-up in flight.
func (s *GateControl) movesOnItsOwn(ctx context.Context, id model.TaskID, armed map[model.TaskID]bool) (bool, error) {
	if s.host.busyTurns()[id] != turnIdle || armed[id] || s.host.slotWaiting()[id] != nil || s.host.stuckReading()[id] ||
		s.host.catchingUpOn(id) {
		return true, nil
	}
	if _, gating := s.host.gateStates()[id]; gating {
		return true, nil
	}
	if _, held := s.host.heldMerges()[id]; held {
		return true, nil
	}
	for _, k := range []model.LeaseKind{model.LeaseMerge, model.LeasePreGo, model.LeaseVerify, model.LeaseReview} {
		if has, err := s.host.hasLease(ctx, id, k); err != nil || has {
			return has, err
		}
	}
	return false, nil
}

// headMovedOn says whether the PR head of task id is no longer the one v is for: v is stale and the gate of the
// newer head, not v, decides what waits.
func (s *GateControl) headMovedOn(id model.TaskID, v model.GateVerdict) bool {
	cur := s.host.gatedHead(id)
	return cur != "" && v.Head != "" && cur != v.Head
}

// latestVerdict returns the newest gate verdict of task id; ok is false when it has none.
func (s *GateControl) latestVerdict(ctx context.Context, id model.TaskID) (v model.GateVerdict, ok bool, err error) {
	f, err := s.d.Store.DecisionFacts(ctx, id)
	if err != nil {
		return v, false, fmt.Errorf("sched: read the facts of %s: %w", id, err)
	}
	if !f.HasVerdict() {
		return v, false, nil
	}
	v, err = model.GateVerdictParts(f.VerdictDetail, f.VerdictAttrs, f.VerdictAt)
	if err != nil {
		return v, false, fmt.Errorf("sched: read the gate verdict of %s: %w", id, err)
	}
	return v, true, nil
}

// retryFixHeld starts again the held merge of task id, the fix task a ci hold now names, with a re-gate: its own
// hold no longer holds it (SCENARIOS MG-14).
func (s *GateControl) retryFixHeld(ctx context.Context, id model.TaskID) error {
	if j, ok := s.host.heldMerges()[id]; ok {
		return s.host.startMerge(ctx, j.p, id, true)
	}
	return nil
}
