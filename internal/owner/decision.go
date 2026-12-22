package owner

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

var (
	// ErrDecisionResolved is a confirm or overturn of a decision that is already confirmed or overturned.
	ErrDecisionResolved = errors.New("owner: decision already resolved")
	// ErrNoFollowUps is an overturn after the run ended on a daemon that cannot queue a follow-up task.
	ErrNoFollowUps = errors.New("owner: no follow-up queue")
)

// SpecUpdate is the part of every overturn that moves the spec to the corrected behaviour (SCENARIOS OA-65).
const SpecUpdate = "Update the spec or concept document of the affected feature to the corrected behaviour in the same PR."

// overturnPrompt is what a running worker is told when the owner overturns one of its decisions.
const overturnPrompt = "The owner overturned your decision %q (you took %q). Correction: %s\nRework what depends on it " +
	"and carry on. " + SpecUpdate

// followUpText is the task text of a follow-up that carries an overturn.
const followUpText = "Follow-up to task %s: the owner overturned the worker's decision %q (it took %q). Correction: %s\n" +
	SpecUpdate

// FollowUps queues a follow-up task on a project; the daemon's intake service is behind it.
type FollowUps interface {
	QueueFollowUp(ctx context.Context, project, text string) (model.TaskID, error)
}

// SetFollowUps sets the queue an overturn after the run's end uses; call it before serving.
func (s *Service) SetFollowUps(f FollowUps) { s.followUps = f }

// Decisions lists the worker decisions, or only the ones a merge or task end still settles, oldest first
// (SCENARIOS OA-42).
func (s *Service) Decisions(ctx context.Context, openOnly bool) ([]model.Decision, error) {
	return s.store.Decisions(ctx, openOnly)
}

// DecisionsPage reads one page of the decisions log, newest first.
func (s *Service) DecisionsPage(ctx context.Context, q store.DecisionQuery) (store.DecisionPage, error) {
	return s.store.DecisionsPage(ctx, q)
}

// TaskDecisions lists every decision of task, oldest first. A pending one carries the task's PR, and SpecMissing
// is set while the review holds the PR for a decision the spec lacks.
func (s *Service) TaskDecisions(ctx context.Context, task model.TaskID) ([]model.Decision, error) {
	ds, err := s.store.AllTaskDecisions(ctx, task)
	if err != nil || len(ds) == 0 {
		return ds, err
	}
	t, err := s.store.Task(ctx, task)
	if err != nil {
		return nil, fmt.Errorf("owner: read task %q of its decisions: %w", task, err)
	}
	missing := false
	if t.PR > 0 {
		ledger, _, err := s.store.BlockerLedger(ctx, t.Project, t.PR)
		if err != nil {
			return nil, fmt.Errorf("owner: read the blockers of task %q: %w", task, err)
		}
		missing = slices.ContainsFunc(ledger, func(b model.Blocker) bool { return b.ID == model.BlockerDecisionSpec && b.Open() })
	}
	for i := range ds {
		if ds[i].State != model.DecisionPending {
			continue
		}
		ds[i].PR, ds[i].SpecMissing = t.PR, missing
	}
	return ds, nil
}

// ConfirmDecision marks the pending decision id confirmed before its merge; a resolved one is ErrDecisionResolved
// (SCENARIOS OA-42).
func (s *Service) ConfirmDecision(ctx context.Context, id string) error {
	s.answering.Lock()
	defer s.answering.Unlock()
	if _, err := s.reviewableDecision(ctx, id, model.DecisionConfirmed); err != nil {
		return err
	}
	if err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.ResolveDecision(ctx, id, model.DecisionConfirmed, "", "")
	}); err != nil {
		return fmt.Errorf("owner: confirm decision %q: %w", id, err)
	}
	return nil
}

// DecisionOutcome is what a batch confirm did with one decision.
type DecisionOutcome string

// The outcomes of one decision in ConfirmDecisions.
const (
	DecisionConfirmedNow    DecisionOutcome = "confirmed"
	DecisionAlreadyResolved DecisionOutcome = "resolved"
	DecisionUnknown         DecisionOutcome = "not_found"
	DecisionFailed          DecisionOutcome = "error"
)

// DecisionResult is the outcome of one id of a batch confirm; Err is set unless it was confirmed.
type DecisionResult struct {
	ID      string
	Outcome DecisionOutcome
	Err     error
}

// ConfirmDecisions confirms exactly the decisions in ids, one transaction each, and returns one result per id in
// request order: a resolved or unknown id or a failed write is that item's outcome, never the batch's failure, and
// a decision recorded after the owner's list is never touched. An empty list is ErrInvalidAnswer (SCENARIOS OA-56).
func (s *Service) ConfirmDecisions(ctx context.Context, ids []string) ([]DecisionResult, error) {
	if len(ids) == 0 {
		return nil, fmt.Errorf("%w: no decision ids to confirm; pass the ids of the decisions the owner saw", ErrInvalidAnswer)
	}
	out := make([]DecisionResult, 0, len(ids))
	for _, id := range ids {
		err := s.ConfirmDecision(ctx, id)
		r := DecisionResult{ID: id, Outcome: DecisionConfirmedNow, Err: err}
		switch {
		case err == nil:
		case errors.Is(err, ErrDecisionResolved):
			r.Outcome = DecisionAlreadyResolved
		case errors.Is(err, store.ErrNotFound):
			r.Outcome = DecisionUnknown
		default:
			r.Outcome = DecisionFailed
			s.log.ErrorContext(ctx, "owner: batch confirm of a decision failed", "decision_id", id, "err", err)
		}
		out = append(out, r)
	}
	return out, nil
}

// Overturn is where an overturned decision's correction went.
type Overturn struct {
	// FollowUp is the queued task; empty when the correction went to the running worker.
	FollowUp model.TaskID
}

// OverturnDecision marks the pending or confirmed decision id overturned with the owner's correction text. While a
// pending decision's run is live the correction goes to its worker, else (and always for a confirmed one) a
// follow-up task is queued on the project and linked; a failed delivery or queue records nothing. An overturned or
// void decision is ErrDecisionResolved (SCENARIOS OA-43, OA-44, OA-96).
func (s *Service) OverturnDecision(ctx context.Context, id, text string) (Overturn, error) {
	s.answering.Lock()
	defer s.answering.Unlock()
	text = strings.TrimSpace(text)
	d, err := s.reviewableDecision(ctx, id, model.DecisionOverturned)
	if err != nil {
		return Overturn{}, err
	}
	if text == "" {
		return Overturn{}, fmt.Errorf("%w: empty correction for decision %q; pass --text with what to do instead",
			ErrInvalidAnswer, id)
	}
	task, err := s.store.Task(ctx, d.TaskID)
	if err != nil {
		return Overturn{}, fmt.Errorf("owner: overturn decision %q: %w", id, err)
	}
	chosen := d.Options[d.Chosen].Label
	run, live, err := s.liveRun(ctx, d.TaskID)
	if err != nil {
		return Overturn{}, fmt.Errorf("owner: overturn decision %q: %w", id, err)
	}
	live = live && d.State != model.DecisionConfirmed
	var out Overturn
	if live {
		q := model.OwnerQuestion{TaskID: d.TaskID, RunID: run.ID, Project: d.Project, Kind: model.QuestionTranscript,
			Cause: model.StopPane}
		msg := fmt.Sprintf(overturnPrompt, d.Question, chosen, text)
		if err := s.deliver.Deliver(ctx, Delivery{Question: q, Mode: DeliverPrompt, Text: msg}); err != nil {
			return Overturn{}, fmt.Errorf("%w: correction of decision %q to run %s: %w", ErrDelivery, id, run.ID, err)
		}
	} else {
		if s.followUps == nil {
			return Overturn{}, fmt.Errorf("%w: decision %q of ended task %q; fanind runs without an intake",
				ErrNoFollowUps, id, d.TaskID)
		}
		if out.FollowUp, err = s.followUps.QueueFollowUp(ctx, task.Project,
			fmt.Sprintf(followUpText, d.TaskID, d.Question, chosen, text)); err != nil {
			return Overturn{}, fmt.Errorf("owner: overturn decision %q: queue the follow-up: %w", id, err)
		}
	}
	if err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.ResolveDecision(ctx, id, model.DecisionOverturned, text, out.FollowUp)
	}); err != nil {
		return Overturn{}, fmt.Errorf("owner: overturn decision %q: %w", id, err)
	}
	return out, nil
}

// reviewableDecision reads decision id; one the owner cannot move to state is ErrDecisionResolved.
func (s *Service) reviewableDecision(ctx context.Context, id string, to model.DecisionState) (model.Decision, error) {
	d, err := s.store.Decision(ctx, id)
	if err != nil {
		return model.Decision{}, fmt.Errorf("owner: decision %q: %w", id, err)
	}
	from := []model.DecisionState{model.DecisionPending, model.DecisionOpen}
	if to == model.DecisionOverturned {
		from = append(from, model.DecisionConfirmed)
	}
	if !slices.Contains(from, d.State) {
		return model.Decision{}, fmt.Errorf("%w: decision %q is %s; %s takes a decision that is %v",
			ErrDecisionResolved, id, d.State, to, from)
	}
	return d, nil
}

// liveRun returns the task's run that is not over and has a worker, if any.
func (s *Service) liveRun(ctx context.Context, task model.TaskID) (model.Run, bool, error) {
	runs, err := s.store.Runs(ctx, task)
	if err != nil {
		return model.Run{}, false, err
	}
	for i := len(runs) - 1; i >= 0; i-- {
		if r := runs[i]; !r.State.Terminal() && r.Worker.Agent != "" {
			return r, true, nil
		}
	}
	return model.Run{}, false, nil
}
