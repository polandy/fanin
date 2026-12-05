// Package report records worker reports that carry the run's token (docs/dev/spec/worker-contract.md).
package report

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/polandy/fanin/internal/clock"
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
	// ErrCommitRefused is a committed report from a worker kind that opens its own PR.
	ErrCommitRefused = errors.New("report: committed refused")
	// ErrResultStands is a further result on a run that already reported; it is kept as a late result only.
	ErrResultStands = errors.New("report: the run already reported")
	// ErrUnchanged is a result identical to the run's last recorded one, or a late result already recorded for its
	// kind; nothing was written and the worker is told 200 unchanged (WD-18, WD-20).
	ErrUnchanged = errors.New("report: result unchanged")
)

// HookEvery is the least time between two recorded tool-call heartbeats of one run; the calls between are dropped.
const HookEvery = 30 * time.Second

// Guard answers the hook events that need the worktree: a command about to run, a session start and a stop.
type Guard interface {
	Command(ctx context.Context, id model.RunID, token, command string) (faninmcp.HookAnswer, error)
	Start(ctx context.Context, id model.RunID, token string) (faninmcp.HookAnswer, error)
	// Stop returns why the run may not stop yet, empty when it may.
	Stop(ctx context.Context, id model.RunID, token string) (string, error)
}

// Permissions decides a worker's permission prompt: the allowlist approves it or the owner answers (internal/permission).
type Permissions interface {
	Decide(ctx context.Context, id model.RunID, token string, h faninmcp.Hook) (faninmcp.HookAnswer, error)
}

// Service checks a report's run token and records it in the store.
type Service struct {
	st    *store.Store
	clock clock.Clock
	log   *slog.Logger
	mu    sync.Mutex
	// commits says whether a task's worker may report committed, and its kind; nil allows every worker.
	commits     func(task model.Task) (kind string, ok bool)
	guard       Guard
	permissions Permissions
	// beats is when each run's last tool-call heartbeat was recorded.
	beats map[model.RunID]time.Time
}

// New returns the service; a nil log uses slog.Default.
func New(st *store.Store, clk clock.Clock, log *slog.Logger) *Service {
	if log == nil {
		log = slog.Default()
	}
	return &Service{st: st, clock: clk, log: log, beats: map[model.RunID]time.Time{}}
}

// RefuseCommits makes Report refuse a committed result of a task when commits answers false for it; kind names the
// worker kind in the refusal. Call it before the service takes reports.
func (s *Service) RefuseCommits(commits func(task model.Task) (kind string, ok bool)) {
	s.commits = commits
}

// UseGuard sets the guard of the guard and start events and of a reported run's stop; without one they pass.
// Call it before the service takes hooks.
func (s *Service) UseGuard(g Guard) { s.guard = g }

// UsePermissions sets the service that decides permission events; without one they leave the prompt to the worker's
// dialog. Call it before the service takes hooks.
func (s *Service) UsePermissions(p Permissions) { s.permissions = p }

// FromWire turns a worker's report into a model.Result; an unknown kind wraps model.ErrUnknownValue.
func FromWire(r faninmcp.Report) (model.Result, error) {
	kind, err := model.ParseResultKind(string(r.Kind))
	if err != nil {
		return model.Result{}, fmt.Errorf("report: %w", err)
	}
	return model.Result{Kind: kind, PR: r.PR, Branch: r.Branch, Issue: r.Issue, IssueURL: r.IssueURL,
		Text: r.Text, Reason: model.BlockedReason(r.Reason), Test: r.Test}, nil
}

// Report stores res as the run's result and appends result_reported; a timed-out or handed-over run keeps it as a
// late result (WD-10); pushed on a PR task whose PR is known is stored as done_pr for that PR (GH-18). A further
// result on a reported run is a late result only and fails with ErrResultStands (WD-15). A result identical to the
// run's recorded one, or a late result of a kind already recorded, writes nothing and fails with ErrUnchanged (WD-18, WD-20).
func (s *Service) Report(ctx context.Context, id model.RunID, token string, res model.Result) error {
	var stands error
	res = res.Normalize()
	err := s.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		run, _, err := s.current(ctx, tx, id, token)
		if errors.Is(err, ErrStaleRun) {
			if late, lerr := s.late(ctx, tx, id); lerr != nil || late {
				if lerr != nil {
					return lerr
				}
				if same, err := sameResult(ctx, tx, id, res); err != nil || same {
					return unchanged(err, id)
				}
				return tx.SetLateResult(ctx, id, res)
			}
		}
		if err != nil {
			return err
		}
		held, err := s.resultHeld(ctx, tx, run)
		if err != nil {
			return err
		}
		if held {
			if run.Result.Normalize() == res {
				return unchanged(nil, id)
			}
			stands = fmt.Errorf("%w: run %q (task %q) already reported %s; the first result stands and your %s is "+
				"kept as a late result, stop this worker", ErrResultStands, id, run.TaskID, run.Result.Kind, res.Kind)
			return s.lateOfReported(ctx, tx, run, res)
		}
		if res.Kind == model.ResultCommitted && s.commits != nil {
			if err := s.refuseCommit(ctx, tx, run); err != nil {
				return err
			}
		}
		if res.Kind == model.ResultPushed {
			if res, err = s.pushedToPR(ctx, tx, run, res); err != nil {
				return err
			}
		}
		return tx.SetRunResult(ctx, id, res)
	})
	if errors.Is(err, store.ErrLateRecorded) {
		return fmt.Errorf("%w: run %q already has a late result of kind %s", ErrUnchanged, id, res.Kind)
	}
	if err != nil {
		return err
	}
	return stands
}

// sameResult reports whether run id's stored result equals res.
func sameResult(ctx context.Context, tx *store.Tx, id model.RunID, res model.Result) (bool, error) {
	run, err := tx.Run(ctx, id)
	if err != nil {
		return false, err
	}
	return run.Result != nil && run.Result.Normalize() == res, nil
}

// unchanged is err when set, else ErrUnchanged for run id.
func unchanged(err error, id model.RunID) error {
	if err != nil {
		return err
	}
	return fmt.Errorf("%w: run %q already recorded this result", ErrUnchanged, id)
}

// refuseCommit fails for a run whose worker kind opens its own PR; the worker sees the message.
func (s *Service) refuseCommit(ctx context.Context, tx *store.Tx, run model.Run) error {
	task, err := tx.Task(ctx, run.TaskID)
	if err != nil {
		return err
	}
	kind, ok := s.commits(task)
	if ok {
		return nil
	}
	s.log.WarnContext(ctx, "report: committed refused", "task_id", string(run.TaskID), "run_id", string(run.ID),
		"project", task.Project, "kind", kind)
	return fmt.Errorf("%w: a %s worker does not commit without a PR; keep working, wait for your verify, push the "+
		"branch, open the PR and report %s with its number", ErrCommitRefused, kind, model.ResultDonePR)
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

// Hook records one signal of the worker's agent hooks (SCENARIOS AW-21, AW-22): a tool call is a heartbeat, at most
// one per HookEvery; a stop without a result is refused once, then recorded; a session end is recorded.
func (s *Service) Hook(ctx context.Context, id model.RunID, token string, h faninmcp.Hook) (faninmcp.HookAnswer,
	error) {
	if !slices.Contains(faninmcp.HookEvents, h.Event) {
		return faninmcp.HookAnswer{}, fmt.Errorf("report: hook event %q of run %q: %w; send one of %v", h.Event, id,
			model.ErrUnknownValue, faninmcp.HookEvents)
	}
	if h.Event == faninmcp.HookPermission {
		if s.permissions == nil {
			_, _, err := s.Current(ctx, id, token)
			return faninmcp.HookAnswer{}, err
		}
		return s.permissions.Decide(ctx, id, token, h)
	}
	if s.guard != nil {
		switch h.Event {
		case faninmcp.HookGuard:
			return s.guard.Command(ctx, id, token, h.Command)
		case faninmcp.HookStart:
			return s.guard.Start(ctx, id, token)
		case faninmcp.HookStop:
			if ans, ok, err := s.stopGuard(ctx, id, token, h); ok || err != nil {
				return ans, err
			}
		}
	}
	if h.Event == faninmcp.HookGuard || h.Event == faninmcp.HookStart {
		_, _, err := s.Current(ctx, id, token)
		return faninmcp.HookAnswer{}, err
	}
	now := s.clock.Now()
	if h.Event == faninmcp.HookTool && s.beatSince(id, now) {
		_, _, err := s.Current(ctx, id, token)
		return faninmcp.HookAnswer{}, err
	}
	var ans faninmcp.HookAnswer
	err := s.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		run, project, err := s.current(ctx, tx, id, token)
		if err != nil {
			return err
		}
		ev := model.Event{Type: model.EventWorkerStopped, Project: project, TaskID: run.TaskID, RunID: id}
		switch {
		case h.Event == faninmcp.HookTool:
			ev.Type, ev.Detail = model.EventProgress, model.ProgressHook
		case h.Event == faninmcp.HookEnd:
			ev.Detail = model.CapField(model.StopSessionEnd + h.Reason)
		case run.Result != nil:
			ev.Detail = model.StopReported
		case !h.Active:
			ev.Type, ev.Detail = model.EventProgress, model.ProgressStopRefused
			ans = faninmcp.HookAnswer{Block: true, Reason: faninmcp.NoResultReason}
		default:
			ev.Detail = model.StopNoResult
		}
		_, err = tx.AppendEvent(ctx, ev)
		return err
	})
	if err != nil {
		return faninmcp.HookAnswer{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch h.Event {
	case faninmcp.HookTool:
		s.beats[id] = now
	case faninmcp.HookEnd:
		delete(s.beats, id)
	}
	return ans, nil
}

// stopGuard refuses the stop of a reported run the guard says is not done, once: a stop that follows a refused one
// (h.Active) goes through. ok is false when the stop is not refused here.
func (s *Service) stopGuard(ctx context.Context, id model.RunID, token string, h faninmcp.Hook) (faninmcp.HookAnswer,
	bool, error) {
	run, task, err := s.Current(ctx, id, token)
	if err != nil || run.Result == nil || h.Active {
		return faninmcp.HookAnswer{}, false, err
	}
	reason, err := s.guard.Stop(ctx, id, token)
	if err != nil || reason == "" {
		return faninmcp.HookAnswer{}, false, err
	}
	err = s.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: task.Project, TaskID: task.ID,
			RunID: id, Detail: model.ProgressStopRefused})
		return err
	})
	return faninmcp.HookAnswer{Block: true, Reason: reason}, true, err
}

// beatSince reports whether run's last tool-call heartbeat was recorded less than HookEvery before now.
func (s *Service) beatSince(id model.RunID, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	last, ok := s.beats[id]
	return ok && now.Sub(last) < HookEvery
}

// UsageFromWire turns a status line's usage into a model.Usage.
func UsageFromWire(u faninmcp.Usage) model.Usage {
	m := model.Usage{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, ContextPct: u.ContextPct,
		TranscriptUnread: u.TranscriptUnread != ""}
	if tr := u.Transcript; tr != nil {
		m.Transcript = &model.Transcript{Session: tr.Session, Groups: make([]model.TranscriptGroup, 0, len(tr.Groups))}
		for _, g := range tr.Groups {
			m.Transcript.Groups = append(m.Transcript.Groups, model.TranscriptGroup{Model: g.Model,
				Subagent: g.Subagent, Calls: g.Calls, LateCalls: g.LateCalls, TokenCount: model.TokenCount{
					Input: g.Input, CacheCreation: g.CacheCreation, CacheRead: g.CacheRead, Output: g.Output}})
		}
	}
	return m
}

// Usage counts u into the run's budget and appends token_usage through SetRunBudget; a repeat changes nothing
// (SCENARIOS AW-14). The ledger books the transcript's calls when u carries them, one missing reading when the
// worker could not read its transcript, and the status-line tokens as uncached otherwise (SCENARIOS OB-8).
func (s *Service) Usage(ctx context.Context, id model.RunID, token string, u model.Usage) error {
	if err := u.Validate(); err != nil {
		return fmt.Errorf("report: usage of run %q: %w", id, err)
	}
	return s.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		run, _, err := s.current(ctx, tx, id, token)
		if err != nil {
			return err
		}
		b, _ := run.Budget.Add(u)
		if err := s.book(ctx, tx, id, u, run.Budget, &b); err != nil {
			return err
		}
		if b == run.Budget {
			return nil
		}
		return tx.SetRunBudget(ctx, id, b)
	})
}

// book books the tokens of u on the ledger; a transcript's cache split replaces the estimated billable figure in b
// (SCENARIOS AW-38).
func (s *Service) book(ctx context.Context, tx *store.Tx, id model.RunID, u model.Usage, was model.Budget,
	b *model.Budget) error {
	switch {
	case u.Transcript != nil:
		booked, err := tx.AddTranscript(ctx, id, *u.Transcript)
		if err != nil {
			return err
		}
		b.BillableTokens = was.BillableTokens + booked.Billable()
		return nil
	case u.TranscriptUnread:
		return tx.AddUnreadTranscript(ctx, id)
	}
	in, out := b.InputTokens-was.InputTokens, b.OutputTokens-was.OutputTokens
	if in == 0 && out == 0 {
		return nil
	}
	return tx.AddWorkerTokens(ctx, id, in, out)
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
