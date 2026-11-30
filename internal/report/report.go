// Package report records worker reports that carry the current run's token (docs/dev/spec/worker-contract.md).
package report

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// heartbeatDetail is the progress event's detail when the worker sent no text.
const heartbeatDetail = "heartbeat"

// Errors of a refused report; nothing was recorded.
var (
	// ErrToken is a missing token or one that is not the run's.
	ErrToken = errors.New("report: wrong run token")
	// ErrStaleRun is a run that is no longer its task's current run: a newer run exists or it has ended.
	ErrStaleRun = errors.New("report: not the current run")
)

// Service checks a report's run token and records it in the store.
type Service struct {
	st  *store.Store
	log *slog.Logger
}

// New returns the service; a nil log uses slog.Default.
func New(st *store.Store, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{st: st, log: log}
}

// FromWire turns a worker's report into a model.Result; an unknown kind wraps model.ErrUnknownValue.
func FromWire(r faninmcp.Report) (model.Result, error) {
	kind, err := model.ParseResultKind(string(r.Kind))
	if err != nil {
		return model.Result{}, fmt.Errorf("report: %w", err)
	}
	return model.Result{Kind: kind, PR: r.PR, Branch: r.Branch, Issue: r.Issue, IssueURL: r.IssueURL,
		Text: r.Text, Reason: model.BlockedReason(r.Reason), Test: r.Test}, nil
}

// Report stores res as the run's result and appends result_reported; pushed on a PR task whose PR is known is
// stored as done_pr for that PR (SCENARIOS GH-18).
func (s *Service) Report(ctx context.Context, id model.RunID, token string, res model.Result) error {
	return s.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		run, _, err := s.current(ctx, tx, id, token)
		if err != nil {
			return err
		}
		if res.Kind == model.ResultPushed {
			if res, err = s.pushedToPR(ctx, tx, run, res); err != nil {
				return err
			}
		}
		return tx.SetRunResult(ctx, id, res)
	})
}

// pushedToPR turns pushed into done_pr for the PR the run reported before or its task continues; else res stays.
func (s *Service) pushedToPR(ctx context.Context, tx *store.Tx, run model.Run, res model.Result) (model.Result,
	error) {
	task, err := tx.Task(ctx, run.TaskID)
	if err != nil || task.Shape != model.ShapePR {
		return res, err
	}
	pr := task.PR
	if run.Result != nil && run.Result.Kind == model.ResultDonePR && run.Result.PR > 0 {
		pr = run.Result.PR
	}
	if pr == 0 {
		return res, nil
	}
	s.log.InfoContext(ctx, "report: pushed to a known PR, recorded as done_pr", "task_id", string(run.TaskID),
		"run_id", string(run.ID), "project", task.Project, "pr", pr)
	res.Kind, res.PR = model.ResultDonePR, pr
	return res, nil
}

// Progress appends a progress event with text cut to one line of model.FieldCap characters.
func (s *Service) Progress(ctx context.Context, id model.RunID, token, text string) error {
	return s.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		run, project, err := s.current(ctx, tx, id, token)
		if err != nil {
			return err
		}
		detail := model.CapField(text)
		if detail == "" {
			detail = heartbeatDetail
		}
		_, err = tx.AppendEvent(ctx, model.Event{
			Type: model.EventProgress, Project: project, TaskID: run.TaskID, RunID: id, Detail: detail,
		})
		return err
	})
}

// UsageFromWire turns a status line's usage into a model.Usage.
func UsageFromWire(u faninmcp.Usage) model.Usage {
	return model.Usage{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, ContextPct: u.ContextPct}
}

// Usage counts u into the run's budget and appends token_usage through SetRunBudget; a repeat changes nothing
// (SCENARIOS AW-14).
func (s *Service) Usage(ctx context.Context, id model.RunID, token string, u model.Usage) error {
	if err := u.Validate(); err != nil {
		return fmt.Errorf("report: usage of run %q: %w", id, err)
	}
	return s.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		run, _, err := s.current(ctx, tx, id, token)
		if err != nil {
			return err
		}
		b, changed := run.Budget.Add(u)
		if !changed {
			return nil
		}
		if err := tx.SetRunBudget(ctx, id, b); err != nil {
			return err
		}
		in, out := b.InputTokens-run.Budget.InputTokens, b.OutputTokens-run.Budget.OutputTokens
		if in == 0 && out == 0 {
			return nil
		}
		return tx.AddWorkerTokens(ctx, id, in, out)
	})
}

// Current returns run id and its task when token is the run's and the run is its task's current one.
func (s *Service) Current(ctx context.Context, id model.RunID, token string) (model.Run, model.Task, error) {
	var (
		run  model.Run
		task model.Task
	)
	err := s.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		var err error
		if run, _, err = s.current(ctx, tx, id, token); err != nil {
			return err
		}
		task, err = tx.Task(ctx, run.TaskID)
		return err
	})
	return run, task, err
}

// current returns the run and its project when token is the run's and the run is its task's current one.
func (s *Service) current(ctx context.Context, tx *store.Tx, id model.RunID, token string) (model.Run, string, error) {
	run, err := tx.Run(ctx, id)
	if err != nil {
		return model.Run{}, "", err
	}
	task, err := tx.Task(ctx, run.TaskID)
	if err != nil {
		return model.Run{}, "", err
	}
	log := s.log.With("task_id", string(run.TaskID), "run_id", string(id), "project", task.Project)
	if token == "" || run.Token == "" || !run.Token.Equal(token) {
		log.WarnContext(ctx, "report: refused, wrong run token")
		return model.Run{}, "", fmt.Errorf("%w: run %q; send the token fanind gave this run in $%s",
			ErrToken, id, faninmcp.EnvRunToken)
	}
	latest, err := tx.LatestRun(ctx, run.TaskID)
	if err != nil {
		return model.Run{}, "", err
	}
	if latest.ID != id || run.State.Terminal() {
		log.WarnContext(ctx, "report: refused, not the current run", "current_run", string(latest.ID),
			"state", string(run.State))
		return model.Run{}, "", fmt.Errorf("%w: run %q (%s) of task %q; the current run is %q, stop this worker",
			ErrStaleRun, id, run.State, run.TaskID, latest.ID)
	}
	return run, task.Project, nil
}
