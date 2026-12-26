// Package ask turns a worker's fanin_ask call into an owner question and waits for the answer
// (docs/dev/spec/worker-contract.md, SCENARIOS AW-24 to AW-28).
package ask

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// ErrDeps is a Service built without one of its collaborators.
var ErrDeps = errors.New("ask: incomplete deps")

// Runs checks a run's token (internal/report).
type Runs interface {
	Current(ctx context.Context, id model.RunID, token string) (model.Run, model.Task, error)
}

// Questions stores a run's question and waits for its close (internal/owner).
type Questions interface {
	AskRun(ctx context.Context, q model.OwnerQuestion) (string, error)
	WaitAnswer(ctx context.Context, id string) (model.OwnerQuestion, error)
}

// Deps are the Service's collaborators; Runs and Questions are required.
type Deps struct {
	Runs      Runs
	Questions Questions
	// Config says where allowed_paths are only a hint; nil keeps them a fence everywhere (SCENARIOS SC-59).
	Config config.Source
	// Log defaults to slog.Default.
	Log *slog.Logger
}

// Service asks the owner the questions of runs.
type Service struct {
	d Deps
	// asked, when set, sees the ID of each stored question; a test seam.
	asked func(id string)
}

// New returns the service; a missing collaborator is ErrDeps.
func New(d Deps) (*Service, error) {
	if d.Runs == nil || d.Questions == nil {
		return nil, fmt.Errorf("%w: set Runs and Questions on ask.Deps", ErrDeps)
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Service{d: d}, nil
}

// Ask checks the run token, takes a scope question (WidenPaths) without a class, refuses a question without an owner-only class as routine, checks the question, stores it as the run's tool question and blocks until the owner
// answers or fanin closes it. A canceled ctx leaves the question open; asking it again waits on the same one.
func (s *Service) Ask(ctx context.Context, id model.RunID, token string, in faninmcp.Ask) (faninmcp.AskAnswer, error) {
	_, task, err := s.d.Runs.Current(ctx, id, token)
	if err != nil {
		return faninmcp.AskAnswer{}, err
	}
	scoped := len(in.WidenPaths) > 0
	p, hint := s.hinted(task)
	if hint && scoped {
		held := scope.Held(p.ScopeSharedPaths, scope.Outside(task.AllowedPaths, widenCandidates(in)))
		if len(held) == 0 && in.Class == "" {
			s.d.Log.InfoContext(ctx, "ask: scope question not needed, allowed_paths is a hint", "task_id", string(task.ID),
				"run_id", string(id), "project", task.Project)
			return faninmcp.AskAnswer{Answer: fmt.Sprintf(faninmcp.AskScopeHintFmt, strings.Join(in.WidenPaths, ", ")),
				Routine: true}, nil
		}
		in.WidenPaths, scoped = held, len(held) > 0
	}
	if in.Class == "" && !scoped {
		s.d.Log.InfoContext(ctx, "ask: routine question refused", "task_id", string(task.ID), "run_id", string(id),
			"project", task.Project)
		return faninmcp.AskAnswer{Answer: faninmcp.AskRoutineAnswer, Routine: true}, nil
	}
	if in.Class != "" && !faninmcp.IsNonRoutine(in.Class) {
		return faninmcp.AskAnswer{}, fmt.Errorf("%w: class %q; use one of %s, or leave it out and use fanin_decide",
			model.ErrInvalidQuestion, in.Class, faninmcp.NonRoutineKeys())
	}
	if scoped && !hint {
		raw := in.WidenPaths
		if in.WidenPaths = widenCandidates(in); len(in.WidenPaths) == 0 {
			return faninmcp.AskAnswer{}, fmt.Errorf("%w: widen_paths %q hold no path once braces are expanded; name "+
				"exact files or globs without nested or unbalanced braces", model.ErrInvalidQuestion, raw)
		}
		if outside := scope.Outside(task.AllowedPaths, in.WidenPaths); len(task.AllowedPaths) > 0 {
			if len(outside) == 0 {
				s.d.Log.InfoContext(ctx, "ask: scope question names only allowed paths", "task_id", string(task.ID),
					"run_id", string(id), "project", task.Project)
				return faninmcp.AskAnswer{Routine: true,
					Answer: fmt.Sprintf(faninmcp.AskScopeAllowedFmt, strings.Join(in.WidenPaths, ", "))}, nil
			}
			in.WidenPaths = outside
		}
	}
	q, err := toQuestion(task, id, in)
	if err != nil {
		return faninmcp.AskAnswer{}, err
	}
	qid, err := s.d.Questions.AskRun(ctx, q)
	if err != nil {
		return faninmcp.AskAnswer{}, err
	}
	log := s.d.Log.With("task_id", string(task.ID), "run_id", string(id), "project", task.Project)
	log.InfoContext(ctx, "ask: waiting for the owner", "question_id", qid)
	if s.asked != nil {
		s.asked(qid)
	}
	done, err := s.d.Questions.WaitAnswer(ctx, qid)
	if err != nil {
		return faninmcp.AskAnswer{}, err
	}
	log.InfoContext(ctx, "ask: answered", "question_id", qid, "answered_by", string(done.AnsweredBy))
	return answer(done), nil
}

// hinted returns the project of task and whether its allowed_paths are only a hint in it now.
func (s *Service) hinted(task model.Task) (config.Project, bool) {
	if s.d.Config == nil {
		return config.Project{}, false
	}
	p, ok := s.d.Config.Current().Project(task.Project)
	return p, ok && p.ScopeAdvises(task)
}

// toQuestion validates in against the faninmcp caps and the owner question rules and converts it.
func toQuestion(task model.Task, run model.RunID, in faninmcp.Ask) (model.OwnerQuestion, error) {
	if n := len([]rune(in.Question)); n > faninmcp.AskQuestionCap {
		return model.OwnerQuestion{}, fmt.Errorf("%w: question has %d characters; keep it to %d",
			model.ErrInvalidQuestion, n, faninmcp.AskQuestionCap)
	}
	if in.Recommended < 1 || in.Recommended > len(in.Options) {
		return model.OwnerQuestion{}, fmt.Errorf("%w: recommended %d; give the number of an option from 1 to %d",
			model.ErrInvalidQuestion, in.Recommended, len(in.Options))
	}
	opts := make([]model.Option, 0, len(in.Options))
	for i, o := range in.Options {
		if n := len([]rune(o.Label)); n > faninmcp.AskLabelCap {
			return model.OwnerQuestion{}, fmt.Errorf("%w: option %d label has %d characters; keep it to %d",
				model.ErrInvalidQuestion, i+1, n, faninmcp.AskLabelCap)
		}
		if n := len([]rune(o.Description)); n > faninmcp.AskDescriptionCap {
			return model.OwnerQuestion{}, fmt.Errorf("%w: option %d description has %d characters; keep it to %d",
				model.ErrInvalidQuestion, i+1, n, faninmcp.AskDescriptionCap)
		}
		opts = append(opts, model.Option{Label: o.Label, Description: o.Description})
	}
	q := model.OwnerQuestion{TaskID: task.ID, RunID: run, Kind: model.QuestionTool, Question: in.Question,
		Options: opts, Recommended: in.Recommended - 1, AllowText: in.AllowText, Cause: model.StopScope}
	if len(in.WidenPaths) > 0 {
		q.Kind, q.WidenPaths = model.QuestionScope, in.WidenPaths
	}
	if in.Class != "" {
		q.Cause = model.StopCause(in.Class)
	}
	if err := q.Validate(); err != nil {
		return model.OwnerQuestion{}, err
	}
	return q, nil
}

// answer maps a closed question to the tool result; an owner or fanind answer equal to a label is that option.
func answer(q model.OwnerQuestion) faninmcp.AskAnswer {
	if q.AnsweredBy == model.AnsweredByFanin && q.Answer == model.ScopeHinted {
		return faninmcp.AskAnswer{QuestionID: q.ID, Answer: q.Answer, Routine: true}
	}
	a := faninmcp.AskAnswer{QuestionID: q.ID, Answer: q.Answer, Owner: q.AnsweredBy == model.AnsweredByOwner}
	if !a.Owner && q.AnsweredBy != model.AnsweredByFanin {
		return a
	}
	i := slices.IndexFunc(q.Options, func(o model.Option) bool { return o.Label == q.Answer })
	if i < 0 {
		return a
	}
	a.Option = i + 1
	if !a.Owner {
		a.PickedByFanind = true
		if q.Kind == model.QuestionScope && q.Answer == model.ScopeWiden {
			a.Widened = strings.Join(q.WidenPaths, ", ")
		}
	}
	return a
}

// widenCandidates is the widen_paths of in plus every path or glob its text names, braces expanded, without
// duplicates.
func widenCandidates(in faninmcp.Ask) []string {
	out := slices.Clone(in.WidenPaths)
	texts := []string{in.Question}
	for _, o := range in.Options {
		texts = append(texts, o.Label, o.Description)
	}
	for _, t := range texts {
		for _, f := range strings.Fields(t) {
			f = strings.Trim(f, "`'\"“”‘’.,;:?!()<>")
			if looksLikePath(f) && !slices.Contains(out, f) {
				out = append(out, f)
			}
		}
	}
	return scope.ExpandBraces(out)
}

// looksLikePath reports whether a word is a repo-relative path or glob: a slash plus a glob star, a trailing slash
// or a dotted last segment, so "and/or" is no path.
func looksLikePath(w string) bool {
	if !strings.Contains(w, "/") || strings.Contains(w, "://") || scope.Validate([]string{w}) != nil {
		return false
	}
	last := w[strings.LastIndex(w, "/")+1:]
	return last == "" || strings.ContainsAny(last, "*.")
}
