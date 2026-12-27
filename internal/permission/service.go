// Package permission decides a worker's permission prompts: its project's allowlist approves the routine ones, every
// other prompt becomes an owner question (docs/dev/spec/permission.md, SCENARIOS PM-3, PM-4).
package permission

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/allowrule"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/safego"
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
	// toolBash is claude's shell tool.
	toolBash = "Bash"
)

// DeniedReason is what a denied worker is told.
const DeniedReason = "fanin: the owner denied this permission; go on without it or ask with fanin_ask"

// PromptTimeout is how long a prompt no rule decides waits for the owner before it is denied by rule (PM-10).
const PromptTimeout = 2 * time.Minute

// TimeoutAnswer starts fanin's answer to a permission question past its deadline.
const TimeoutAnswer = "denied by rule"

// timeoutDetail is the detail of the task's move back to running after a denial by rule.
const timeoutDetail = "permission denied by rule after the deadline"

// timeoutReason is what a worker denied by the deadline is told; %s is the form to use instead.
var timeoutReason = "fanin: denied by rule: no rule allows this call and no owner answered within " +
	PromptTimeout.String() + "; nobody is asked further; instead, %s."

// The forms a denied worker is pointed to, by tool and command.
const (
	formMove = "use a single literal `rm [-f] <path>...`, `rm -r[f] <path>...` or `mv [-n|-f] <path> <path>` with " +
		"every path inside your worktree or scratch directory and nothing before or after it"
	formFiles = "write or change the file with the Write or Edit tool"
	formNone  = "go on without it and note it in the PR"
)

// fileWriters are the Bash commands whose prompt is pointed to the Write or Edit tool.
var fileWriters = []string{"tee", "touch", "truncate", "cp", "install", "dd"}

// inPlaceEditors write files when given -i.
var inPlaceEditors = []string{"sed", "perl"}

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
	Clock     clock.Clock
	// Places names the directories of a run's move and delete forms and the host that resolves and lists its paths;
	// nil allows no form.
	Places func(ctx context.Context, run model.Run, task model.Task, cwd string) (allowrule.Places, allowrule.Host, error)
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
	if d.Allow == nil || d.Runs == nil || d.Questions == nil || d.Store == nil || d.Clock == nil {
		return nil, fmt.Errorf("%w: set Allow, Runs, Questions, Store and Clock on permission.Deps", ErrDeps)
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Service{d: d}, nil
}

// Decide answers one permission prompt of a run. A call its project's allowlist or a fixed form covers is approved
// and recorded; any other becomes one owner question and Decide waits for the answer until PromptTimeout after the
// question was asked, then denies it by rule. A question closed otherwise without an owner answer returns no verdict,
// which leaves the prompt to the worker's dialog. So does the question tool, at once and unasked.
func (s *Service) Decide(ctx context.Context, id model.RunID, token string, h faninmcp.Hook) (faninmcp.HookAnswer, error) {
	run, task, err := s.d.Runs.Current(ctx, id, token)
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
	if s.leftToClaude(task.Project, h, log) {
		return faninmcp.HookAnswer{}, nil
	}
	call := describe(h.Tool, h.Input)
	listed := s.allowed(task.Project, h, log)
	if listed || s.moves(ctx, run, task, h, log) {
		err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventPermissionApproved, Project: task.Project,
				TaskID: task.ID, RunID: id, Detail: model.CapField(call)})
			return err
		})
		if err != nil {
			return faninmcp.HookAnswer{}, fmt.Errorf("permission: record the approval of %s for run %q: %w", call, id, err)
		}
		by := "a move or delete form"
		if listed {
			by = "the allowlist"
		}
		log.InfoContext(ctx, "permission: approved", "tool", h.Tool, "by", by)
		return faninmcp.HookAnswer{Allow: true}, nil
	}
	mode, err := s.runMode(ctx, id)
	if err != nil {
		return denyUnreadMode(ctx, h, err, log), nil
	}
	if mode == model.PermissionDontAsk {
		return s.denyUnasked(ctx, run, task, h, log)
	}
	if h.Event == faninmcp.HookUnasked {
		return faninmcp.HookAnswer{}, nil
	}
	denied, err := s.deniedByRule(ctx, id, task.ID, question(task, h))
	if err != nil {
		return faninmcp.HookAnswer{}, err
	}
	if denied {
		log.InfoContext(ctx, "permission: the same call was denied by rule before", "tool", h.Tool)
		return faninmcp.HookAnswer{Deny: true, Reason: fmt.Sprintf(timeoutReason, formFor(h))}, nil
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
	stored, err := s.d.Store.Question(ctx, qid)
	if err != nil {
		return faninmcp.HookAnswer{}, fmt.Errorf("permission: read question %q of run %q: %w", qid, id, err)
	}
	log.InfoContext(ctx, "permission: waiting for the owner", "question_id", qid, "tool", h.Tool)
	done, err := s.wait(ctx, task.ID, qid, stored.AskedAt.Add(PromptTimeout), commandKind(h))
	if err != nil {
		return faninmcp.HookAnswer{}, err
	}
	switch {
	case done.AnsweredBy == model.AnsweredByFanin && strings.HasPrefix(done.Answer, TimeoutAnswer):
		log.InfoContext(ctx, "permission: denied by rule after the deadline", "question_id", qid, "tool", h.Tool)
		return faninmcp.HookAnswer{Deny: true, Reason: fmt.Sprintf(timeoutReason, formFor(h))}, nil
	case done.AnsweredBy != model.AnsweredByOwner:
		return faninmcp.HookAnswer{}, nil
	case done.Answer == LabelAllow:
		return faninmcp.HookAnswer{Allow: true}, nil
	}
	return faninmcp.HookAnswer{Deny: true, Reason: DeniedReason}, nil
}

// waited is the end of a WaitAnswer call.
type waited struct {
	q   model.OwnerQuestion
	err error
}

// wait waits for question id to close; at deadline it closes the question as denied by rule, unless the owner
// answered first.
func (s *Service) wait(ctx context.Context, task model.TaskID, id string, deadline time.Time,
	kind string) (model.OwnerQuestion, error) {
	timer := s.d.Clock.At(deadline)
	if s.asked != nil {
		s.asked(id)
	}
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	got := make(chan waited, 1)
	safego.Go(wctx, s.d.Log, func(ctx context.Context) {
		q, err := s.d.Questions.WaitAnswer(ctx, id)
		got <- waited{q, err}
	})
	select {
	case w := <-got:
		return w.q, w.err
	case <-timer:
		if err := s.expire(ctx, task, id, kind); err != nil {
			return model.OwnerQuestion{}, err
		}
	}
	w := <-got
	return w.q, w.err
}

// expire closes the open question id of task as denied by rule and moves the task from needs_owner back to its
// run once no other question of it is open; a question already closed stays as it is.
func (s *Service) expire(ctx context.Context, task model.TaskID, id, kind string) error {
	answer := TimeoutAnswer
	if kind != "" {
		answer += ": " + kind
	}
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		err := tx.AnswerQuestion(ctx, id, answer, model.AnsweredByFanin)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		t, err := tx.Task(ctx, task)
		if err != nil {
			return err
		}
		open, err := tx.OpenTaskQuestions(ctx, task)
		if err != nil || t.State != model.TaskNeedsOwner || len(open) > 0 {
			return err
		}
		return tx.SetTaskStateAt(ctx, task, t.Revision, model.TaskRunning, timeoutDetail)
	})
	if err != nil {
		return fmt.Errorf("permission: deny question %q by rule after its deadline: %w", id, err)
	}
	return nil
}

// deniedByRule reports whether run asked text before and fanin denied it by rule, as after a restart past its
// deadline (PM-11).
func (s *Service) deniedByRule(ctx context.Context, run model.RunID, task model.TaskID, text string) (bool, error) {
	qs, err := s.d.Store.TaskQuestions(ctx, task)
	if err != nil {
		return false, fmt.Errorf("permission: read the questions of run %q: %w", run, err)
	}
	return slices.ContainsFunc(qs, func(q model.OwnerQuestion) bool {
		return q.RunID == run && q.Kind == model.QuestionPermission && q.Question == text &&
			q.AnsweredBy == model.AnsweredByFanin && strings.HasPrefix(q.Answer, TimeoutAnswer)
	}), nil
}

// Resume denies the open permission questions past their deadline at start-up and arms the deadline of the others,
// all from their stored asked-at time (PM-11).
func (s *Service) Resume(ctx context.Context) error {
	open, err := s.d.Store.OpenQuestions(ctx)
	if err != nil {
		return fmt.Errorf("permission: read the open questions at start-up: %w", err)
	}
	now := s.d.Clock.Now()
	for _, q := range open {
		if q.Kind != model.QuestionPermission {
			continue
		}
		deadline := q.AskedAt.Add(PromptTimeout)
		if !now.Before(deadline) {
			if err := s.expire(ctx, q.TaskID, q.ID, ""); err != nil {
				return err
			}
			continue
		}
		timer, id, task := s.d.Clock.At(deadline), q.ID, q.TaskID
		safego.Go(ctx, s.d.Log, func(ctx context.Context) {
			select {
			case <-ctx.Done():
			case <-timer:
				if err := s.expire(ctx, task, id, ""); err != nil {
					s.d.Log.ErrorContext(ctx, "permission: deny by rule after a restart", "question_id", id, "error", err)
				}
			}
		})
	}
	return nil
}

// moves reports whether a move or delete form inside the run's directories approves the call; directories that
// cannot be named approve nothing.
func (s *Service) moves(ctx context.Context, run model.Run, task model.Task, h faninmcp.Hook, log *slog.Logger) bool {
	if s.d.Places == nil || h.Tool != toolBash || !allowrule.IsMove(h.Input) {
		return false
	}
	pl, host, err := s.d.Places(ctx, run, task, h.Cwd)
	if err != nil {
		log.WarnContext(ctx, "permission: the run's directories are unknown; no move form applies", "error", err)
		return false
	}
	return allowrule.Moves(ctx, h.Tool, h.Input, pl, host)
}

// commandKind is the tool and, for Bash, the command's first word, redacted: what a denial by rule records.
func commandKind(h faninmcp.Hook) string {
	word, _, _ := strings.Cut(strings.TrimSpace(h.Input), " ")
	if h.Tool != toolBash || word == "" {
		return h.Tool
	}
	return model.CapField(forge.Redact(h.Tool + " " + word))
}

// formFor is the form a worker denied by rule is pointed to, by tool and command.
func formFor(h faninmcp.Hook) string {
	if h.Tool != toolBash {
		return formNone
	}
	words := strings.Fields(h.Input)
	switch {
	case allowrule.IsMove(h.Input) || len(words) > 0 && (words[0] == "rmdir" || words[0] == "unlink"):
		return formMove
	case strings.Contains(h.Input, ">"), len(words) > 0 && slices.Contains(fileWriters, words[0]),
		len(words) > 1 && slices.Contains(inPlaceEditors, words[0]) && slices.ContainsFunc(words[1:],
			func(w string) bool { return strings.HasPrefix(w, "-i") }):
		return formFiles
	}
	return formNone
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
