package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

// unknownBase names the merge target while the gate has not read the PR yet.
const unknownBase = "its base branch"

// confirmTask is the task of a confirmation with what its sentences need.
type confirmTask struct {
	model.Task
	// OpenPR is the task's pull request, 0 without one; Base the branch it merges into.
	OpenPR int
	Base   string
	// ClosesPR says a cancel closes OpenPR; Questions that the task has an open owner question.
	ClosesPR, Questions bool
}

// waiter is an open task that waits for the task of a confirmation.
type waiter struct {
	model.Task
	// Direct marks a queued task that waits for it itself; Cascaded one a cascade cancels with it; Freed a direct one
	// that a go leaves with no unmet wait.
	Direct, Cascaded, Freed bool
}

// confirmText is what a confirmation says about approving it.
type confirmText struct {
	Title   string
	Effects []string
	Verb    string
	Danger  bool
}

// confirmWords says in words what approving c will do (SCENARIOS UT-16).
func confirmWords(c model.Confirmation, task confirmTask, deps []waiter, hasRun bool) confirmText {
	var direct, cascaded, freed int
	for _, d := range deps {
		if d.Direct {
			direct++
		}
		if d.Cascaded {
			cascaded++
		}
		if d.Freed {
			freed++
		}
	}
	if c.Action == model.ConfirmGo {
		return goWords(task, freed)
	}
	return cancelWords(c, task, direct, cascaded, hasRun)
}

func goWords(task confirmTask, freed int) confirmText {
	w := confirmText{Title: fmt.Sprintf("Merge %s?", task.ID), Verb: "Merge",
		Effects: []string{fmt.Sprintf("%s merges.", task.ID)}}
	if task.OpenPR > 0 {
		w.Title = fmt.Sprintf("Merge %s #%d?", task.Project, task.OpenPR)
		w.Verb = fmt.Sprintf("Merge #%d", task.OpenPR)
		w.Effects = []string{fmt.Sprintf("Pull request %s #%d merges into %s.", task.Project, task.OpenPR,
			cmp.Or(task.Base, unknownBase))}
	}
	switch {
	case freed == 1:
		w.Effects = append(w.Effects, "1 task that waits for it can start.")
	case freed > 1:
		w.Effects = append(w.Effects, fmt.Sprintf("%d tasks that wait for it can start.", freed))
	}
	w.Effects = append(w.Effects, "No task is cancelled or replaced.")
	return w
}

// cancelWords follows what owner.cancelTx and the PR close do.
func cancelWords(c model.Confirmation, task confirmTask, direct, cascaded int, hasRun bool) confirmText {
	w := confirmText{Title: fmt.Sprintf("Cancel %s?", task.ID), Verb: "Cancel task", Danger: true,
		Effects: []string{fmt.Sprintf("%s (%s) is cancelled.", task.ID, task.Title)}}
	if hasRun {
		w.Effects = append(w.Effects, "Its worker is stopped.")
	}
	if task.OpenPR > 0 && task.ClosesPR {
		w.Effects = append(w.Effects, fmt.Sprintf("Its pull request #%d is closed; its branch is kept.", task.OpenPR))
	}
	if task.Questions {
		w.Effects = append(w.Effects, "Its open questions are closed.")
	}
	switch {
	case c.Cascade && cascaded == 1:
		w.Title = fmt.Sprintf("Cancel %s and the 1 task that waits for it?", task.ID)
		w.Verb = "Cancel 2 tasks"
		w.Effects = append(w.Effects, "The 1 task that waits for it is cancelled too.")
	case c.Cascade && cascaded > 1:
		w.Title = fmt.Sprintf("Cancel %s and the %d tasks that wait for it?", task.ID, cascaded)
		w.Verb = fmt.Sprintf("Cancel %d tasks", cascaded+1)
		w.Effects = append(w.Effects, fmt.Sprintf("The %d tasks that wait for it are cancelled too.", cascaded))
	case c.Replacement != "":
		w.Title = fmt.Sprintf("Cancel %s and replace it with %s?", task.ID, c.Replacement)
		w.Effects = append(w.Effects, replacementEffect(c.Replacement, direct))
	case direct == 1:
		w.Effects = append(w.Effects, "The 1 task that waits for it stays in the queue and no longer waits for it.")
	case direct > 1:
		w.Effects = append(w.Effects,
			fmt.Sprintf("The %d tasks that wait for it stay in the queue and no longer wait for it.", direct))
	default:
		w.Effects = append(w.Effects, "Nothing waits for it.")
	}
	return w
}

func replacementEffect(by model.TaskID, direct int) string {
	switch direct {
	case 0:
		return fmt.Sprintf("%s takes its place. Nothing waits for it.", by)
	case 1:
		return fmt.Sprintf("%s takes its place: the 1 task that waits for it waits for %s instead.", by, by)
	}
	return fmt.Sprintf("%s takes its place: the %d tasks that wait for it wait for %s instead.", by, direct, by)
}

// confirmFacts is one read of what the sentences of several confirmations share.
type confirmFacts struct {
	open      map[model.TaskID]model.Task
	ordered   []model.Task
	waiters   map[model.TaskID][]model.TaskID
	questions []model.OwnerQuestion
	// read holds the tasks outside open that a wait names.
	read map[model.TaskID]model.Task
}

// confirmationDTOs is the wire form of cs; a failed read is an error, never a confirmation without its effects.
func (s *Server) confirmationDTOs(ctx context.Context, cs []model.Confirmation) ([]wire.Confirmation, error) {
	out := make([]wire.Confirmation, 0, len(cs))
	if len(cs) == 0 {
		return out, nil
	}
	f, err := s.readConfirmFacts(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range cs {
		dto, err := s.confirmationDTO(ctx, f, c)
		if err != nil {
			return nil, fmt.Errorf("effects of confirmation %s of task %q: %w", c.ID, c.Task, err)
		}
		out = append(out, dto)
	}
	return out, nil
}

// readConfirmFacts reads the open tasks and who waits for whom, a superseded task standing for its replacement.
func (s *Server) readConfirmFacts(ctx context.Context) (confirmFacts, error) {
	src := s.Source()
	f := confirmFacts{open: map[model.TaskID]model.Task{}, read: map[model.TaskID]model.Task{}}
	var err error
	if f.ordered, err = src.OpenTasks(ctx); err != nil {
		return f, fmt.Errorf("read the open tasks: %w", err)
	}
	if f.questions, err = src.OpenQuestions(ctx); err != nil {
		return f, fmt.Errorf("read questions: %w", err)
	}
	for _, t := range f.ordered {
		f.open[t.ID] = t
	}
	f.waiters, err = s.waitGraph(ctx, f)
	return f, err
}

// end is the task a wait on id ends in.
func (s *Server) end(ctx context.Context, f confirmFacts, id model.TaskID) (model.Task, error) {
	return model.ResolveAfter(id, func(id model.TaskID) (model.Task, error) {
		if t, ok := f.open[id]; ok {
			return t, nil
		}
		if t, ok := f.read[id]; ok {
			return t, nil
		}
		t, err := s.Source().TaskRef(ctx, id)
		if err == nil {
			f.read[id] = t
		}
		return t, err
	})
}

// waitGraph lists, per task, the open tasks that wait for it.
func (s *Server) waitGraph(ctx context.Context, f confirmFacts) (map[model.TaskID][]model.TaskID, error) {
	waiters := map[model.TaskID][]model.TaskID{}
	for _, t := range f.ordered {
		for _, a := range t.After {
			end, err := s.end(ctx, f, a)
			// A broken chain ends in no task, so it waits for none of the confirmed ones.
			if unresolved(err) {
				s.Logger().WarnContext(ctx, "api: confirmation dependents skip a broken wait", "task_id", t.ID, "err", err)
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("wait of task %q on %q: %w", t.ID, a, err)
			}
			if !slices.Contains(waiters[end.ID], t.ID) {
				waiters[end.ID] = append(waiters[end.ID], t.ID)
			}
		}
	}
	return waiters, nil
}

// freed reports whether a go of id leaves w without an unmet wait: its waits on id are at the merged level and every
// other one is already met.
func (s *Server) freed(ctx context.Context, f confirmFacts, w model.Task, id model.TaskID) (bool, error) {
	for _, a := range w.After {
		end, err := s.end(ctx, f, a)
		if unresolved(err) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("wait of task %q on %q: %w", w.ID, a, err)
		}
		switch {
		case end.ID == id:
			if w.LevelOf(a) != model.AfterMerged {
				return false, nil
			}
		case end.State != model.TaskDone:
			return false, nil
		case w.NeedsVerified(a):
			hooks, err := s.hookOutcomes(ctx, []model.TaskID{end.ID})
			if err != nil {
				return false, err
			}
			if hooks[end.ID] != model.HookPassed {
				return false, nil
			}
		}
	}
	return true, nil
}

// waitersOf is the open tasks that wait for id directly or through others, oldest first.
func (f confirmFacts) waitersOf(id model.TaskID) []waiter {
	// cascadeTx cancels queued tasks only, and goes on only from those it cancels.
	queued := func(w model.TaskID) bool { return f.open[w].State == model.TaskQueued }
	walk := func(through func(model.TaskID) bool) map[model.TaskID]bool {
		seen := map[model.TaskID]bool{}
		for next := []model.TaskID{id}; len(next) > 0; next = next[1:] {
			for _, w := range f.waiters[next[0]] {
				if w != id && !seen[w] && through(w) {
					seen[w] = true
					next = append(next, w)
				}
			}
		}
		return seen
	}
	all, cascaded := walk(func(model.TaskID) bool { return true }), walk(queued)
	var out []waiter
	for _, t := range f.ordered {
		if all[t.ID] {
			out = append(out, waiter{Task: t, Cascaded: cascaded[t.ID],
				Direct: queued(t.ID) && slices.Contains(f.waiters[id], t.ID)})
		}
	}
	return out
}

func (s *Server) confirmationDTO(ctx context.Context, f confirmFacts, c model.Confirmation) (wire.Confirmation, error) {
	src := s.Source()
	t, ok := f.open[c.Task]
	if !ok {
		var err error
		if t, err = src.TaskRef(ctx, c.Task); err != nil {
			return wire.Confirmation{}, fmt.Errorf("read the task: %w", err)
		}
	}
	task := confirmTask{Task: t, Questions: slices.ContainsFunc(f.questions,
		func(q model.OwnerQuestion) bool { return q.TaskID == c.Task })}
	runs, err := src.Runs(ctx, c.Task)
	if err != nil {
		return wire.Confirmation{}, fmt.Errorf("read the runs: %w", err)
	}
	hasRun := len(runs) > 0 && !runs[len(runs)-1].State.Terminal()
	if task.OpenPR, err = s.confirmPR(ctx, t); err != nil {
		return wire.Confirmation{}, err
	}
	if task.OpenPR > 0 {
		gates, err := src.GateRecordsOf(ctx, []model.TaskID{c.Task})
		if err != nil {
			return wire.Confirmation{}, fmt.Errorf("read the gate record: %w", err)
		}
		task.Base = gates[c.Task].Reading.BaseBranch
		task.ClosesPR = (s.cfg.ClosesPRs == nil || s.cfg.ClosesPRs(t.Project)) && !f.sharesPR(t, task.OpenPR, runs)
	}
	deps := f.waitersOf(c.Task)
	for i, d := range deps {
		if c.Action != model.ConfirmGo || !d.Direct {
			continue
		}
		if deps[i].Freed, err = s.freed(ctx, f, d.Task, c.Task); err != nil {
			return wire.Confirmation{}, err
		}
	}
	w := confirmWords(c, task, deps, hasRun)
	dto := wire.Confirmation{ID: c.ID, Action: string(c.Action), Task: string(c.Task), ExpiresAt: c.ExpiresAt,
		RequestedAt: c.RequestedAt, RequestedBy: string(c.RequestedBy), Status: string(c.Status),
		Reason: c.Reason, Replacement: string(c.Replacement), Cascade: c.Cascade, Project: t.Project,
		TaskTitle: t.Title, PR: task.OpenPR, Title: w.Title, Effects: w.Effects, Verb: w.Verb, Danger: w.Danger,
		Dependents: make([]wire.ConfirmationDependent, 0, len(deps))}
	for _, d := range deps {
		dto.Dependents = append(dto.Dependents,
			wire.ConfirmationDependent{ID: string(d.ID), Title: d.Title, Project: d.Project})
	}
	return dto, nil
}

// confirmPR is the PR of the newest gate verdict of t, else the one the task was queued with; 0 without one.
func (s *Server) confirmPR(ctx context.Context, t model.Task) (int, error) {
	verdicts, err := s.Source().LatestVerdictsOf(ctx, []model.TaskID{t.ID})
	if err != nil {
		return 0, fmt.Errorf("read the gate verdict: %w", err)
	}
	e, ok := verdicts[t.ID]
	if !ok {
		return t.PR, nil
	}
	v, err := model.GateVerdictOf(e)
	if errors.Is(err, model.ErrInvalidAttrs) {
		s.logUnparsed(ctx, e, err)
		return t.PR, nil
	}
	if err != nil {
		return 0, fmt.Errorf("parse the gate verdict: %w", err)
	}
	return cmp.Or(v.PR, t.PR), nil
}

// sharesPR reports whether another open task holds pr or a branch of t, which keeps the PR open (SCENARIOS PC-1).
func (f confirmFacts) sharesPR(t model.Task, pr int, runs []model.Run) bool {
	return slices.ContainsFunc(f.ordered, func(o model.Task) bool {
		return o.ID != t.ID && o.Project == t.Project && !o.Superseded() && (o.PR == pr || (o.Branch != "" &&
			(o.Branch == t.Branch || slices.ContainsFunc(runs, func(r model.Run) bool { return r.Branch == o.Branch }))))
	})
}
