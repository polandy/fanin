// Package permission decides a worker's permission prompts: its project's allowlist approves the routine ones, every
// other prompt becomes an owner question (docs/dev/spec/permission.md, SCENARIOS PM-3, PM-4).
package permission

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/polandy/fanin/internal/allowrule"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// ErrDeps is a Service built without one of its collaborators.
var ErrDeps = errors.New("permission: incomplete deps")

// ErrRequest is a permission event that names no tool.
var ErrRequest = errors.New("permission: invalid request")

// The labels of the owner's two options.
const (
	LabelAllow = "Allow"
	LabelDeny  = "Deny"
	// recommended is the index of LabelDeny: an unreviewed prompt is refused unless the owner says otherwise.
	recommended = 1
	// inputCap is the longest command or path a question shows in full, in characters.
	inputCap = 4000
	// toolAskUserQuestion is claude's question tool, whose dialog is relayed as its own owner question.
	toolAskUserQuestion = "AskUserQuestion"
)

// DeniedReason is what a denied worker is told.
const DeniedReason = "fanin: the owner denied this permission; go on without it or ask with fanin_ask"

// Runs checks a run's token (internal/report).
type Runs interface {
	Current(ctx context.Context, id model.RunID, token string) (model.Run, model.Task, error)
}

// Questions stores a run's question and waits for its close (internal/owner).
type Questions interface {
	AskRun(ctx context.Context, q model.OwnerQuestion) (string, error)
	WaitAnswer(ctx context.Context, id string) (model.OwnerQuestion, error)
}

// Deps are the Service's collaborators; all but Log are required.
type Deps struct {
	// Allow returns the allowlist of a project, false when the project is not configured.
	Allow     func(project string) ([]string, bool)
	Runs      Runs
	Questions Questions
	Store     *store.Store
	// Log defaults to slog.Default.
	Log *slog.Logger
}

// Service answers the permission prompts of runs.
type Service struct {
	d Deps
	// asked, when set, sees the ID of each stored question; a test seam.
	asked func(id string)
}

// New returns the service; a missing collaborator is ErrDeps.
func New(d Deps) (*Service, error) {
	if d.Allow == nil || d.Runs == nil || d.Questions == nil || d.Store == nil {
		return nil, fmt.Errorf("%w: set Allow, Runs, Questions and Store on permission.Deps", ErrDeps)
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Service{d: d}, nil
}

// Decide answers one permission prompt of a run. A call its project's allowlist covers is approved and recorded; any
// other becomes one owner question and Decide waits for the answer. A question closed without an owner answer
// returns no verdict, which leaves the prompt to the worker's dialog. So does the question tool, at once and unasked.
func (s *Service) Decide(ctx context.Context, id model.RunID, token string, h faninmcp.Hook) (faninmcp.HookAnswer, error) {
	_, task, err := s.d.Runs.Current(ctx, id, token)
	if err != nil {
		return faninmcp.HookAnswer{}, err
	}
	if h.Tool == "" {
		return faninmcp.HookAnswer{}, fmt.Errorf("%w: the permission event of run %q names no tool; the hook input has no tool_name",
			ErrRequest, id)
	}
	log := s.d.Log.With("task_id", string(task.ID), "run_id", string(id), "project", task.Project)
	if h.Tool == toolAskUserQuestion {
		log.InfoContext(ctx, "permission: no verdict, the question dialog is relayed on its own", "tool", h.Tool)
		return faninmcp.HookAnswer{}, nil
	}
	call := describe(h.Tool, h.Input)
	if s.allowed(task.Project, h, log) {
		err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventPermissionApproved, Project: task.Project,
				TaskID: task.ID, RunID: id, Detail: model.CapField(call)})
			return err
		})
		if err != nil {
			return faninmcp.HookAnswer{}, fmt.Errorf("permission: record the approval of %s for run %q: %w", call, id, err)
		}
		log.InfoContext(ctx, "permission: approved by the allowlist", "tool", h.Tool)
		return faninmcp.HookAnswer{Allow: true}, nil
	}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventPermissionAsked, Project: task.Project,
			TaskID: task.ID, RunID: id, Detail: model.CapField(call)})
		return err
	})
	if err != nil {
		return faninmcp.HookAnswer{}, fmt.Errorf("permission: record the dialog for %s of run %q: %w", call, id, err)
	}
	q := model.OwnerQuestion{TaskID: task.ID, RunID: id, Kind: model.QuestionPermission, Question: question(task, h),
		Cause: model.StopGuard, Options: []model.Option{
			{Label: LabelAllow, Description: "the worker runs it this once"},
			{Label: LabelDeny, Description: "the worker is refused and goes on without it"},
		}, Recommended: recommended}
	if err := q.Validate(); err != nil {
		return faninmcp.HookAnswer{}, err
	}
	qid, err := s.d.Questions.AskRun(ctx, q)
	if err != nil {
		return faninmcp.HookAnswer{}, err
	}
	log.InfoContext(ctx, "permission: waiting for the owner", "question_id", qid, "tool", h.Tool)
	if s.asked != nil {
		s.asked(qid)
	}
	done, err := s.d.Questions.WaitAnswer(ctx, qid)
	if err != nil {
		return faninmcp.HookAnswer{}, err
	}
	switch {
	case done.AnsweredBy != model.AnsweredByOwner:
		return faninmcp.HookAnswer{}, nil
	case done.Answer == LabelAllow:
		return faninmcp.HookAnswer{Allow: true}, nil
	}
	return faninmcp.HookAnswer{Deny: true, Reason: DeniedReason}, nil
}

// allowed reports whether the fixed scratch forms or an entry of the project's allowlist approve the call; an unknown project or an entry
// that does not parse approves nothing.
func (s *Service) allowed(project string, h faninmcp.Hook, log *slog.Logger) bool {
	if allowrule.Scratch(h.Tool, h.Input) {
		return true
	}
	entries, ok := s.d.Allow(project)
	if !ok {
		log.Warn("permission: project is not configured; asking the owner")
		return false
	}
	for _, entry := range entries {
		r, err := allowrule.Parse(entry)
		if err != nil {
			log.Warn("permission: skipped an allowlist entry", "error", err)
			continue
		}
		if r.Match(h.Tool, h.Input) {
			return true
		}
	}
	return false
}

// describe is the tool and its command or path, as the event and the question name the call.
func describe(tool, input string) string {
	if input == "" {
		return tool
	}
	return tool + ": " + input
}

// question states the prompt on its own: the project, the task and the exact call.
func question(task model.Task, h faninmcp.Hook) string {
	input, note := h.Input, ""
	if r := []rune(input); len(r) > inputCap {
		input, note = string(r[:inputCap]), fmt.Sprintf(" (cut after %d of %d characters)", inputCap, len(r))
	}
	return fmt.Sprintf("Project %s, task %s: the worker asks for permission to run %s%s. Allow it once?",
		task.Project, task.ID, describe(h.Tool, input), note)
}
