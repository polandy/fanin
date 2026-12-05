// Package decide records the routine questions a worker decided itself through fanin_decide
// (docs/dev/spec/worker-contract.md, SCENARIOS OA-40, OA-41).
package decide

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

var (
	// ErrDeps is a Service built without one of its collaborators.
	ErrDeps = errors.New("decide: incomplete deps")
	// ErrHighImpact is a decision on a task with a high-impact label; only the owner decides there.
	ErrHighImpact = errors.New("decide: high-impact task")
	// ErrNotRoutine is a decision the worker did not mark routine.
	ErrNotRoutine = errors.New("decide: question is not routine")
)

// Runs checks a run's token (internal/report).
type Runs interface {
	Current(ctx context.Context, id model.RunID, token string) (model.Run, model.Task, error)
}

// Deps are the Service's collaborators; Runs and Store are required.
type Deps struct {
	Runs  Runs
	Store *store.Store
	// Log defaults to slog.Default.
	Log *slog.Logger
}

// Service records the decisions of runs.
type Service struct{ d Deps }

// New returns the service; a missing collaborator is ErrDeps.
func New(d Deps) (*Service, error) {
	if d.Runs == nil || d.Store == nil {
		return nil, fmt.Errorf("%w: set Runs and Store on decide.Deps", ErrDeps)
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Service{d: d}, nil
}

// Decide checks the run token, refuses a task with a high-impact label and a question not marked routine, and
// stores the decision as open. It opens no question and moves no task.
func (s *Service) Decide(ctx context.Context, id model.RunID, token string, in faninmcp.Decide) (faninmcp.DecideAnswer, error) {
	_, task, err := s.d.Runs.Current(ctx, id, token)
	if err != nil {
		return faninmcp.DecideAnswer{}, err
	}
	for _, l := range task.Labels {
		if slices.Contains(owner.HighImpactLabels, l) {
			return faninmcp.DecideAnswer{}, fmt.Errorf("%w: task %q carries the label %q, so every question is the owner's; %s",
				ErrHighImpact, task.ID, l, faninmcp.DecideRefusalHint)
		}
	}
	if !in.Routine {
		return faninmcp.DecideAnswer{}, fmt.Errorf("%w: routine is false; %s when: %s", ErrNotRoutine,
			faninmcp.DecideRefusalHint, faninmcp.NonRoutineText())
	}
	d, err := toDecision(task, id, in)
	if err != nil {
		return faninmcp.DecideAnswer{}, err
	}
	var did string
	if err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		var err error
		did, err = tx.AddDecision(ctx, d)
		return err
	}); err != nil {
		return faninmcp.DecideAnswer{}, fmt.Errorf("decide: record decision of task %q: %w", task.ID, err)
	}
	s.d.Log.InfoContext(ctx, "decide: worker decided", "task_id", string(task.ID), "run_id", string(id),
		"project", task.Project, "decision_id", did)
	return faninmcp.DecideAnswer{DecisionID: did}, nil
}

// toDecision applies the faninmcp caps and converts the input; model validation follows in the store.
func toDecision(task model.Task, run model.RunID, in faninmcp.Decide) (model.Decision, error) {
	if n := len([]rune(in.Question)); n > faninmcp.AskQuestionCap {
		return model.Decision{}, fmt.Errorf("%w: question has %d characters; keep it to %d",
			model.ErrInvalidDecision, n, faninmcp.AskQuestionCap)
	}
	if n := len([]rune(in.Why)); n > faninmcp.AskDescriptionCap {
		return model.Decision{}, fmt.Errorf("%w: why has %d characters; keep it to %d",
			model.ErrInvalidDecision, n, faninmcp.AskDescriptionCap)
	}
	if in.Chosen < 1 || in.Chosen > len(in.Options) {
		return model.Decision{}, fmt.Errorf("%w: chosen %d; give the number of an option from 1 to %d",
			model.ErrInvalidDecision, in.Chosen, len(in.Options))
	}
	opts := make([]model.Option, 0, len(in.Options))
	for i, o := range in.Options {
		if n := len([]rune(o.Label)); n > faninmcp.AskLabelCap {
			return model.Decision{}, fmt.Errorf("%w: option %d label has %d characters; keep it to %d",
				model.ErrInvalidDecision, i+1, n, faninmcp.AskLabelCap)
		}
		if n := len([]rune(o.Description)); n > faninmcp.AskDescriptionCap {
			return model.Decision{}, fmt.Errorf("%w: option %d description has %d characters; keep it to %d",
				model.ErrInvalidDecision, i+1, n, faninmcp.AskDescriptionCap)
		}
		opts = append(opts, model.Option{Label: o.Label, Description: o.Description})
	}
	return model.Decision{TaskID: task.ID, RunID: run, Question: in.Question, Options: opts, Chosen: in.Chosen - 1,
		Why: in.Why, Important: in.Important}, nil
}
