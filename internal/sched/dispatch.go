package sched

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/worktree"
)

// dispatch fills the free slots of every project.
func (s *Scheduler) dispatch(ctx context.Context) error {
	for _, p := range s.projects {
		if err := s.fill(ctx, p); err != nil {
			return err
		}
	}
	return nil
}

// fill starts the project's ready tasks, owner tasks first, until no slot or no task is left.
func (s *Scheduler) fill(ctx context.Context, p config.Project) error {
	for !s.stopped[p.Name] {
		load, err := s.load(ctx, p)
		if err != nil {
			return err
		}
		slot := load.free(p.MaxParallel)
		next := s.nextTask
		if slot == 0 {
			if slot = load.free(p.MaxParallel + ciFixSlots); slot == 0 {
				return nil
			}
			next = s.ciFixTask
		}
		task, ok, err := next(ctx, p)
		if err != nil || !ok {
			return err
		}
		if err := s.begin(ctx, p, task, slot, load.taken); err != nil {
			return err
		}
	}
	return nil
}

// nextTask returns the first unblocked ready task: high, then open PR, then owner, then oldest (CH-6, CH-7). A task
// that would pile a second PR onto the project's open one waits (CH-8).
func (s *Scheduler) nextTask(ctx context.Context, p config.Project) (model.Task, bool, error) {
	ready, err := s.d.Store.Ready(ctx, p.Name)
	if err != nil {
		return model.Task{}, false, fmt.Errorf("sched: read the ready tasks of %s: %w", p.Name, err)
	}
	open, err := s.openPRs(ctx, p)
	if err != nil {
		return model.Task{}, false, err
	}
	fixes, err := s.ciFixes(ctx, p)
	if err != nil {
		return model.Task{}, false, err
	}
	slices.SortStableFunc(ready, func(a, b model.Task) int {
		return cmp.Or(boolOrder(b.Priority == model.PriorityHigh)-boolOrder(a.Priority == model.PriorityHigh),
			boolOrder(b.PR != 0)-boolOrder(a.PR != 0), boolOrder(b.OwnerTask)-boolOrder(a.OwnerTask))
	})
	for _, t := range ready {
		if _, ok := s.picking[t.ID]; ok {
			continue
		}
		if _, capped := model.PileUp(t, open); capped && !fixes[t.ID] {
			continue
		}
		_, held, err := s.d.Store.DispatchHold(ctx, p.Name, t.ID)
		if err != nil {
			return model.Task{}, false, fmt.Errorf("sched: read the holds of %s: %w", p.Name, err)
		}
		if !held {
			return t, true, nil
		}
	}
	return model.Task{}, false, nil
}

// openPRs returns the PRs the project's started, unmerged tasks hold open (SCENARIOS CH-8).
func (s *Scheduler) openPRs(ctx context.Context, p config.Project) ([]model.OpenPR, error) {
	tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
	if err != nil {
		return nil, fmt.Errorf("sched: read the tasks of %s: %w", p.Name, err)
	}
	var open []model.OpenPR
	for _, t := range tasks {
		if t.State.Terminal() || t.State == model.TaskPostMerge {
			continue
		}
		runs, err := s.d.Store.Runs(ctx, t.ID)
		if err != nil {
			return nil, fmt.Errorf("sched: read the runs of %s: %w", t.ID, err)
		}
		if o, ok := model.HeldPR(t, runs); ok {
			open = append(open, o)
		}
	}
	return open, nil
}

// pileUp returns the open PR that keeps task from starting; a ci hold's fix task is never kept (SCENARIOS CH-8).
func (s *Scheduler) pileUp(ctx context.Context, p config.Project, task model.Task) (model.OpenPR, bool, error) {
	open, err := s.openPRs(ctx, p)
	if err != nil {
		return model.OpenPR{}, false, err
	}
	fixes, err := s.ciFixes(ctx, p)
	if err != nil {
		return model.OpenPR{}, false, err
	}
	o, capped := model.PileUp(task, open)
	return o, capped && !fixes[task.ID], nil
}

// ciFixes returns the fix tasks of the project's ci holds.
func (s *Scheduler) ciFixes(ctx context.Context, p config.Project) (map[model.TaskID]bool, error) {
	holds, err := s.d.Store.Holds(ctx, p.Name)
	if err != nil {
		return nil, fmt.Errorf("sched: read the holds of %s: %w", p.Name, err)
	}
	fixes := map[model.TaskID]bool{}
	for _, h := range holds {
		if h.Kind == model.HoldCI {
			fixes[h.FixTask] = true
		}
	}
	return fixes, nil
}

// ciFixSlots is how many slots past max_parallel a ci hold's fix task may take (see SCENARIOS MG-8).
const ciFixSlots = 1

// ciFixTask returns the ready fix task of the project's ci hold that no picker holds and no other hold blocks.
func (s *Scheduler) ciFixTask(ctx context.Context, p config.Project) (model.Task, bool, error) {
	fixes, err := s.ciFixes(ctx, p)
	if err != nil {
		return model.Task{}, false, err
	}
	if len(fixes) == 0 {
		return model.Task{}, false, nil
	}
	ready, err := s.d.Store.Ready(ctx, p.Name)
	if err != nil {
		return model.Task{}, false, fmt.Errorf("sched: read the ready tasks of %s: %w", p.Name, err)
	}
	for _, t := range ready {
		if _, ok := s.picking[t.ID]; ok || !fixes[t.ID] {
			continue
		}
		_, held, err := s.d.Store.DispatchHold(ctx, p.Name, t.ID)
		if err != nil {
			return model.Task{}, false, fmt.Errorf("sched: read the holds of %s: %w", p.Name, err)
		}
		if !held {
			return t, true, nil
		}
	}
	return model.Task{}, false, nil
}

func boolOrder(b bool) int {
	if b {
		return 1
	}
	return 0
}

// begin runs a plan task's planner (PL-3), spawns an owner task at once, and runs the picker first for any other
// task (SCENARIOS PK-6) under a lease; a pick that outlives it spawns with no hint (SCENARIOS WD-9).
func (s *Scheduler) begin(ctx context.Context, p config.Project, task model.Task, slot int, taken []string) error {
	if task.Shape == model.ShapePlan {
		return s.beginPlan(ctx, p, task, slot)
	}
	if cont, err := s.continuation(ctx, p, task); err != nil || cont.ok {
		if err != nil {
			return err
		}
		return s.spawnRun(ctx, p, task, slot, cont.last.Hint, "", cont.last.Branch, cont.handover)
	}
	if task.OwnerTask {
		return s.spawn(ctx, p, task, slot, task.Prompt, "")
	}
	l, actx, err := s.takeLease(ctx, p, task.ID, model.LeasePick, "", func(ctx context.Context) error {
		s.picked(ctx, p, task.ID, slot, pick.Result{}, ErrLeaseExpired)
		return nil
	})
	if err != nil {
		return err
	}
	paused, err := s.consumePause(ctx, p)
	if err != nil || paused {
		s.endLease(ctx, l)
		return err
	}
	s.picking[task.ID] = reservation{project: p.Name, slot: slot}
	req := pick.Request{Project: p.Name, Forge: pick.Forge(s.d.Config.Forges[p.Forge].Kind), Dir: p.Path,
		BaseBranch: p.Base, Model: p.Roles.Picker.Model, InProgress: taken}
	log := s.logFor(p.Name, task.ID, "")
	safego.Go(actx, log, func(ctx context.Context) {
		res, err := s.d.Picker.Pick(ctx, req)
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || !s.endLease(ctx, l) {
				return
			}
			s.picked(ctx, p, task.ID, slot, res, err)
		})
	})
	return nil
}

// picked spawns the picked task, ends the task idle on NOTHING (PK-3), and spawns with no hint on a failed
// pick, so the worker chooses its own task (PK-4).
func (s *Scheduler) picked(ctx context.Context, p config.Project, id model.TaskID, slot int, res pick.Result,
	perr error) {
	delete(s.picking, id)
	if ctx.Err() != nil {
		return
	}
	log := s.logFor(p.Name, id, "")
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		s.fail(ctx, fmt.Errorf("sched: read task %s after its pick: %w", id, err))
		return
	}
	if task.State != model.TaskQueued {
		return
	}
	if h, held, err := s.d.Store.DispatchHold(ctx, p.Name, id); err != nil {
		s.fail(ctx, fmt.Errorf("sched: read the holds of %s before a spawn: %w", p.Name, err))
		return
	} else if held {
		log.InfoContext(ctx, "sched: "+heldDetail(h))
		return
	}
	if o, capped, err := s.pileUp(ctx, p, task); err != nil {
		s.fail(ctx, fmt.Errorf("sched: read the open PRs of %s before a spawn: %w", p.Name, err))
		return
	} else if capped {
		log.InfoContext(ctx, "sched: "+o.Reason())
		return
	}
	if err := s.recordUsage(ctx, p, id, model.PhasePick, pickUsageWhat, p.Roles.Picker.Model, res.Usage); err != nil {
		s.fail(ctx, err)
		return
	}
	var hint, mdl string
	switch {
	case perr != nil:
		log.WarnContext(ctx, "sched: pick failed, the worker chooses its own task", "err", perr)
	case res.Idle:
		log.InfoContext(ctx, "sched: picker found nothing, no worker started", "reason", res.Reason)
		s.end(ctx, task, IdleDetail+res.Reason, false)
		return
	default:
		hint, mdl = res.Task, res.Model
	}
	if err := s.spawn(ctx, p, task, slot, hint, mdl); err != nil {
		s.fail(ctx, err)
	}
}

// IdleDetail leads the detail of a task the picker found nothing for.
const IdleDetail = "idle: "

// spawn writes the run row, then starts the worker in the background; a failed spawn is a failed run (SP-8).
func (s *Scheduler) spawn(ctx context.Context, p config.Project, task model.Task, slot int, hint, picked string) error {
	return s.spawnRun(ctx, p, task, slot, hint, picked, "", prompt.Handover{})
}

// spawnRun is spawn for a run on branch whose prompt ends with ho, if it has a reason.
func (s *Scheduler) spawnRun(ctx context.Context, p config.Project, task model.Task, slot int, hint, picked,
	branch string, ho prompt.Handover) error {
	log := s.logFor(p.Name, task.ID, "")
	var doc string
	if ho.Reason != "" {
		if tree, ok := treeOf(p, task, hint); ok {
			ho.Worktree, ho.Branch = tree.Path, cmp.Or(ho.Branch, tree.Branch)
		}
		doc = ho.Markdown()
	}
	spec, err := s.spec(p, task, hint, picked, doc)
	if err != nil {
		log.ErrorContext(ctx, "sched: task refused", "err", err)
		s.end(ctx, task, err.Error(), true)
		return nil //nolint:nilerr // a refused task is ended failed, not a failed step
	}
	var run model.Run
	paused := false
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if paused, err = tx.ConsumePause(ctx, p.Name); err != nil || paused {
			return err
		}
		n, err := nextRunNumber(ctx, tx, task.ID)
		if err != nil {
			return err
		}
		run = model.Run{ID: RunID(task.ID, n), TaskID: task.ID, Number: n, Slot: slot, Hint: hint, Branch: branch,
			Token: model.Token(rand.Text()), Worker: model.Worker{Agent: AgentName(task.ID, n)}}
		if err := tx.SetTaskState(ctx, task.ID, model.TaskRunning, fmt.Sprintf("slot %d", slot)); err != nil {
			return err
		}
		if err := tx.CloseTaskQuestions(ctx, task.ID, model.QuestionStuck, StuckStartedAnswer); err != nil {
			return err
		}
		return tx.CreateRun(ctx, run)
	})
	if err != nil {
		return fmt.Errorf("sched: spawn task %s: %w", task.ID, err)
	}
	if paused {
		s.stopped[p.Name] = true
		log.InfoContext(ctx, "sched: paused before the next worker")
		return nil
	}
	s.launch(ctx, p, run, spec)
	return nil
}

// spec builds the run spec of task without the run's ID, agent and MCP config; a follow-up run's prompt ends
// with its handover.
func (s *Scheduler) spec(p config.Project, task model.Task, hint, picked, handover string) (runtime.RunSpec,
	error) {
	kind := cmp.Or(task.WorkerKind, p.WorkerKind)
	if wk, ok := s.d.Config.WorkerKinds[kind]; !ok || wk.Runtime != config.RuntimeHerdr {
		return runtime.RunSpec{}, fmt.Errorf("%w: task %s: worker kind %q has runtime %q; workers run on %s",
			ErrWorkerKind, task.ID, kind, wk.Runtime, config.RuntimeHerdr)
	}
	forgeKind := s.d.Config.Forges[p.Forge].Kind
	if kind == intake.KindOpencode && (forgeKind != config.ForgeGitHub || task.Shape != model.ShapePR) {
		return runtime.RunSpec{}, fmt.Errorf("%w: task %s: opencode runs %s tasks of GitHub projects only; project %s "+
			"has forge kind %q and the task is %s; use a Claude worker", ErrWorkerKind, task.ID, model.ShapePR, p.Name,
			forgeKind, task.Shape)
	}
	wp := p
	wp.WorkerKind, wp.Model = kind, cmp.Or(task.ProjectModel, p.Model)
	mdl, err := s.d.Config.WorkerModel(wp, task.OwnerModel, picked)
	if err != nil {
		return runtime.RunSpec{}, fmt.Errorf("sched: task %s: %w", task.ID, err)
	}
	spec := runtime.RunSpec{TaskID: task.ID, Project: p.Name, Worktree: p.Path, Title: task.Title, Model: mdl,
		Base: p.Base, Runtime: p.WorkerRuntime}
	if kind == intake.KindOpencode {
		spec.Kind = runtime.KindOpencode
	}
	if tree, ok := treeOf(p, task, hint); ok {
		spec.Worktree, spec.Branch, spec.Adopt = tree.Path, tree.Branch, tree.Adopt
	}
	rules, err := p.LoadInstructions()
	if err != nil {
		return runtime.RunSpec{}, fmt.Errorf("sched: task %s: %w", task.ID, err)
	}
	spec.Prompt, err = prompt.Render(promptName(kind, task.Shape, forgeKind), prompt.Vars{Repo: p.Path, Base: p.Base,
		Hint: hint, Worktree: spec.Worktree, Branch: spec.Branch, Instructions: rules, Handover: handover})
	if err != nil {
		return runtime.RunSpec{}, fmt.Errorf("sched: task %s: %w", task.ID, err)
	}
	return spec, nil
}

// WorktreeOf is the worktree path of a run of task with hint, false for a run without one (fanin_verify, AW-20).
func WorktreeOf(p config.Project, task model.Task, hint string) (string, bool) {
	tree, ok := treeOf(p, task, hint)
	return tree.Path, ok
}

// treeOf names the worktree of a run of task, from its hint, else its title; an opencode run has none, as it works
// in a sandbox clone (SCENARIOS SP-12).
func treeOf(p config.Project, task model.Task, hint string) (worktree.Tree, bool) {
	if cmp.Or(task.WorkerKind, p.WorkerKind) == intake.KindOpencode {
		return worktree.Tree{}, false
	}
	tree := worktree.For(p, string(task.ID), task.Shape != model.ShapePR, cmp.Or(hint, task.Title))
	if task.Branch != "" {
		tree.Branch, tree.Adopt = task.Branch, true
	}
	return tree, true
}

// promptName picks the worker template by worker kind, task shape and forge.
func promptName(kind string, shape model.Shape, forge string) prompt.Name {
	gitea := forge == config.ForgeGitea
	switch {
	case kind == intake.KindOpencode:
		return prompt.WorkerOC
	case shape != model.ShapePR && gitea:
		return prompt.WorkerGiteaAnalyze
	case shape != model.ShapePR:
		return prompt.WorkerAnalyze
	case gitea:
		return prompt.WorkerGitea
	}
	return prompt.Worker
}

// RunID is the ID of the task's run number n.
func RunID(task model.TaskID, n int) model.RunID {
	return model.RunID(fmt.Sprintf("%s-run-%d", task, n))
}

// nextRunNumber is one past the task's latest run, so a failed run's number is never reused (SP-8).
func nextRunNumber(ctx context.Context, tx *store.Tx, task model.TaskID) (int, error) {
	latest, err := tx.LatestRun(ctx, task)
	if errors.Is(err, store.ErrNotFound) {
		return 1, nil
	}
	if err != nil {
		return 0, err
	}
	return latest.Number + 1, nil
}

// consumePause clears a pending pause before the project's next worker and stops the project (FP-2).
func (s *Scheduler) consumePause(ctx context.Context, p config.Project) (bool, error) {
	paused := false
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		var err error
		paused, err = tx.ConsumePause(ctx, p.Name)
		return err
	})
	if err != nil {
		return false, fmt.Errorf("sched: consume the pause of %s: %w", p.Name, err)
	}
	if paused {
		s.stopped[p.Name] = true
		s.logFor(p.Name, "", "").InfoContext(ctx, "sched: paused before the next worker")
	}
	return paused, nil
}

// heldDetail is the log line of a task hold h keeps from a fresh worker.
func heldDetail(h model.Hold) string {
	if h.Kind == model.HoldStop {
		return StopHeldDetail
	}
	return CIHeldDetail
}

// hookHold is the kind of hold p's post-merge hook keeps and what it stops, for the failed detail (SCENARIOS MG-9).
func hookHold(p config.Project) (model.HoldKind, string) {
	if p.PostMergeFail == config.PostMergeFailStopAll {
		return model.HoldStop, "merging and new workers"
	}
	return model.HoldMerge, "merging"
}
