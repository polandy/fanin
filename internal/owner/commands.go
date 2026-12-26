package owner

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// goDetail is the log line of the owner's go.
const goDetail = "owner go: merge"

// Go releases a task that waits in gating for the owner's go and appends owner_go (see SCENARIOS OA-6).
func (s *Service) Go(ctx context.Context, id model.TaskID) error {
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error { return goTx(ctx, tx, id) })
	if err != nil {
		return fmt.Errorf("owner: go on task %q: %w", id, err)
	}
	return nil
}

// checkGo refuses a go on a task that is not in gating or whose PR just left ready for go for a conflict, and returns
// the task (see SCENARIOS CF-7).
func checkGo(ctx context.Context, tx *store.Tx, id model.TaskID) (model.Task, error) {
	task, err := tx.Task(ctx, id)
	if err != nil {
		return model.Task{}, err
	}
	if task.State != model.TaskGating {
		return model.Task{}, fmt.Errorf("%w: task %q is %s; go releases only a task in %s", ErrNotReady, id, task.State,
			model.TaskGating)
	}
	conflict, err := tx.LeftForConflict(ctx, id)
	if err != nil {
		return model.Task{}, err
	}
	if conflict {
		return model.Task{}, fmt.Errorf("%w: the PR of task %q conflicts with its base; its worker merges the base, then "+
			"fanin asks for the go of the new head", ErrNotReady, id)
	}
	return task, nil
}

// goTx is Go inside tx.
func goTx(ctx context.Context, tx *store.Tx, id model.TaskID) error {
	return goHeadTx(ctx, tx, id, "")
}

// goHeadTx is goTx whose go binds to PR head when it is set; the scheduler merges no other head on it (MG-34).
func goHeadTx(ctx context.Context, tx *store.Tx, id model.TaskID, head string) error {
	task, err := checkGo(ctx, tx, id)
	if err != nil {
		return err
	}
	ev := model.Event{Type: model.EventOwnerGo, Project: task.Project, TaskID: id, Detail: goDetail}
	if head != "" {
		ev.Attrs = model.Attrs{model.AttrHead: head}
	}
	_, err = tx.AppendEvent(ctx, ev)
	return err
}

// answerGatedGo records the Go answer to gated question q and gives the go for the PR head q was asked for; a head
// that moved since is ErrHeadMoved and records nothing, as the gate of the new head decides again (MG-34). A head that
// needs the confirm session is ErrConfirmSession and the question stays open (SCENARIOS OA-107).
func (s *Service) answerGatedGo(ctx context.Context, q model.OwnerQuestion, d Delivery) error {
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		cur, err := tx.CurrentPR(ctx, q.TaskID)
		if err != nil {
			return err
		}
		if q.Head != "" {
			for _, now := range []string{cur.Gated, cur.Verdict} {
				if now != "" && now != q.Head {
					return fmt.Errorf("%w (%w): the question was asked for head %s, the PR is now at %s; fanin gates "+
						"the new head and asks again when it is green", ErrHeadMoved, ErrNotReady, q.Head, now)
				}
			}
		}
		if _, err := checkGo(ctx, tx, q.TaskID); err != nil {
			return err
		}
		if why := sessionReason(cur, cmp.Or(q.Head, cur.Verdict)); why != "" {
			return fmt.Errorf("%w: %s; nothing was recorded and the question stays open, run `fanin go %s` and approve it "+
				"from the confirm page of the web UI in a signed-in confirm session", ErrConfirmSession, why, q.TaskID)
		}
		if err := tx.AnswerQuestion(ctx, q.ID, d.Recorded(), model.AnsweredByOwner); err != nil {
			return err
		}
		return goHeadTx(ctx, tx, q.TaskID, q.Head)
	})
	if err != nil {
		return fmt.Errorf("owner: go of gated question %q of task %q: %w", q.ID, q.TaskID, err)
	}
	return nil
}

// cancelRun ends the task's latest run canceled when it is still open.
func cancelRun(ctx context.Context, tx *store.Tx, id model.TaskID, reason string) error {
	run, err := tx.LatestRun(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil || run.State.Terminal() {
		return err
	}
	return tx.SetRunState(ctx, run.ID, model.RunCanceled, reason)
}

// closeQuestions answers each open question of the task with answer, so they leave the owner's list.
func closeQuestions(ctx context.Context, tx *store.Tx, id model.TaskID, answer string) error {
	return closeQuestionsExcept(ctx, tx, id, answer)
}

// closeQuestionsExcept is closeQuestions that leaves open the questions of the kinds keep.
func closeQuestionsExcept(ctx context.Context, tx *store.Tx, id model.TaskID, answer string, keep ...model.QuestionKind) error {
	open, err := tx.OpenTaskQuestions(ctx, id)
	if err != nil {
		return err
	}
	for _, q := range open {
		if slices.Contains(keep, q.Kind) {
			continue
		}
		if err := tx.AnswerQuestion(ctx, q.ID, answer, model.AnsweredByFanin); err != nil {
			return err
		}
	}
	return nil
}

// LiftHold lifts one active hold (see SCENARIOS MG-4).
func (s *Service) LiftHold(ctx context.Context, id string) error {
	if err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		hold, _, err := holdOf(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := tx.LiftHold(ctx, id); err != nil {
			return err
		}
		return intervene(ctx, tx, hold.Project, hold.FixTask, model.InterventionHoldLift)
	}); err != nil {
		return fmt.Errorf("owner: lift hold %q: %w", id, err)
	}
	return nil
}

// Pause sets the project's pause flag; the next worker start consumes it. ok is false when it was already set
// (see SCENARIOS FP-2, CH-3).
func (s *Service) Pause(ctx context.Context, project string) (ok bool, err error) {
	err = s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		ok, err = tx.RequestPause(ctx, project)
		return err
	})
	if err != nil {
		return false, fmt.Errorf("owner: pause project %q: %w", project, err)
	}
	return ok, nil
}

// PauseFor is Pause that ends by itself after span: the scheduler resumes the project then (see SCENARIOS FP-13).
func (s *Service) PauseFor(ctx context.Context, project string, span time.Duration) (ok bool, err error) {
	err = s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		ok, err = tx.RequestPauseFor(ctx, project, span)
		return err
	})
	if err != nil {
		return false, fmt.Errorf("owner: pause project %q for %s: %w", project, span, err)
	}
	return ok, nil
}

// DeployDrain starts the deploy drain for span (see SCENARIOS DP-17): no worker starts, nothing answers or resumes by
// itself, and the scheduler lifts it at the deadline.
func (s *Service) DeployDrain(ctx context.Context, span time.Duration) (d store.DeployDrain, err error) {
	err = s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		d, err = tx.StartDeployDrain(ctx, span)
		return err
	})
	if err != nil {
		return store.DeployDrain{}, fmt.Errorf("owner: deploy drain for %s: %w", span, err)
	}
	return d, nil
}

// Resume clears the project's pause flag and lets it run workers again.
func (s *Service) Resume(ctx context.Context, project string) error {
	if err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.Resume(ctx, project)
	}); err != nil {
		return fmt.Errorf("owner: resume project %q: %w", project, err)
	}
	return nil
}

// checkFixTask reads fix inside tx and refuses a task that is not an unfinished task of project.
func checkFixTask(ctx context.Context, tx *store.Tx, project string, fix model.TaskID) error {
	task, err := tx.Task(ctx, fix)
	if err != nil {
		return err
	}
	if task.Project != project || task.State.Terminal() || task.State == model.TaskPostMerge {
		return fmt.Errorf("%w: task %q is %s in project %q; name an unfinished task of project %q", ErrBadFixTask,
			fix, task.State, task.Project, project)
	}
	return nil
}

// AddCIHold opens a ci hold by hand on project with fix as its fix task, for a red base no merge opened a hold for
// (see SCENARIOS MG-8, CH-8). The fix task must be an unfinished task of the project; a project holds one ci hold
// per fix task.
func (s *Service) AddCIHold(ctx context.Context, project string, fix model.TaskID, reason string) (string, error) {
	return s.AddCIHoldScoped(ctx, project, fix, reason, string(model.HoldScopeBase), nil)
}

// AddCIHoldScoped is AddCIHold whose hold has scope, base or branches, and the open PRs prs a branches hold covers;
// "" is base and an unknown scope is model.ErrUnknownValue (see SCENARIOS FX-2).
func (s *Service) AddCIHoldScoped(ctx context.Context, project string, fix model.TaskID, reason, scope string,
	prs []int) (string, error) {
	if scope == "" {
		scope = string(model.HoldScopeBase)
	}
	sc, err := model.ParseHoldScope(scope)
	if err != nil {
		return "", fmt.Errorf("owner: add ci hold on project %q: %w", project, err)
	}
	var id string
	err = s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := checkFixTask(ctx, tx, project, fix); err != nil {
			return err
		}
		holds, err := tx.Holds(ctx, project)
		if err != nil {
			return err
		}
		for _, h := range holds {
			if h.Kind == model.HoldCI && h.FixTask == fix {
				return fmt.Errorf("%w: task %q is already the fix task of ci hold %s; lift it with fanin hold lift %s",
					ErrBadFixTask, fix, h.ID, h.ID)
			}
		}
		if id, err = tx.SetHold(ctx, model.Hold{Project: project, Kind: model.HoldCI, Reason: reason, FixTask: fix,
			Scope: sc, PRs: prs}); err != nil {
			return err
		}
		return intervene(ctx, tx, project, fix, model.InterventionHoldAdd)
	})
	if err != nil {
		return "", fmt.Errorf("owner: add ci hold on project %q: %w", project, err)
	}
	return id, nil
}

// AddReleaseHold opens a release hold on project: every merge of the project but PR pr's waits until pr is merged
// or closed or the hold is lifted; workers keep running. A project holds one release hold per PR (see SCENARIOS MG-31).
func (s *Service) AddReleaseHold(ctx context.Context, project string, pr int, reason string) (string, error) {
	if pr <= 0 {
		return "", fmt.Errorf("owner: add release hold on project %q: %w: PR %d; name the release PR with --pr <n>",
			project, ErrBadReleasePR, pr)
	}
	var id string
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		holds, err := tx.Holds(ctx, project)
		if err != nil {
			return err
		}
		for _, h := range holds {
			if h.Kind == model.HoldRelease && h.PR == pr {
				return fmt.Errorf("%w: release hold %s already waits for #%d; lift it with fanin hold lift %s",
					ErrBadReleasePR, h.ID, pr, h.ID)
			}
		}
		if id, err = tx.SetHold(ctx, model.Hold{Project: project, Kind: model.HoldRelease, Reason: reason,
			PR: pr}); err != nil {
			return err
		}
		return intervene(ctx, tx, project, "", model.InterventionHoldAdd)
	})
	if err != nil {
		return "", fmt.Errorf("owner: add release hold on project %q: %w", project, err)
	}
	return id, nil
}

// SetCIHoldFix points the active ci hold id at fix, an existing unfinished task of the hold's project, instead of
// the fix task it has; another ci hold of the project must not already name fix (see SCENARIOS MG-8).
func (s *Service) SetCIHoldFix(ctx context.Context, id string, fix model.TaskID) error {
	err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		holds, err := tx.AllHolds(ctx)
		if err != nil {
			return err
		}
		var hold model.Hold
		for _, h := range holds {
			if h.ID == id {
				hold = h
			}
		}
		if hold.ID == "" {
			return fmt.Errorf("%w: no active hold %q; list the holds with fanin status", store.ErrNotFound, id)
		}
		if hold.Kind != model.HoldCI {
			return fmt.Errorf("%w: hold %s is a %s hold; only a ci hold has a fix task", ErrBadFixTask, id, hold.Kind)
		}
		if err := checkFixTask(ctx, tx, hold.Project, fix); err != nil {
			return err
		}
		for _, h := range holds {
			if h.ID != id && h.Project == hold.Project && h.Kind == model.HoldCI && h.FixTask == fix {
				return fmt.Errorf("%w: task %q is already the fix task of ci hold %s", ErrBadFixTask, fix, h.ID)
			}
		}
		if err := tx.SetHoldFix(ctx, id, fix); err != nil {
			return err
		}
		return intervene(ctx, tx, hold.Project, fix, model.InterventionHoldFix)
	})
	if err != nil {
		return fmt.Errorf("owner: set the fix task of hold %q: %w", id, err)
	}
	return nil
}
