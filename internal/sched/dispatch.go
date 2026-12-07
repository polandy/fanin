package sched

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hygiene"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/pick"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/worktree"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// dispatch fills the free slots of every project a failed step does not hold (SCENARIOS FP-12).
func (s *Scheduler) dispatch(ctx context.Context) error {
	for _, p := range s.projects {
		if s.errHeld(p.Name) {
			continue
		}
		if err := s.fill(ctx, p); err != nil {
			if ctx.Err() != nil {
				return err
			}
			s.holdProject(ctx, p.Name, s.logFor(p.Name, "", ""), err)
		}
	}
	return s.checkLiveness(ctx)
}

// fill starts the project's ready tasks, owner tasks first, until no slot or no task is left.
func (s *Scheduler) fill(ctx context.Context, p config.Project) error {
	if err := s.watchFixPark(ctx, p); err != nil {
		return err
	}
	for !s.stopped[p.Name] {
		load, err := s.load(ctx, p)
		if err != nil {
			return err
		}
		if err := s.reserveReturns(ctx, p, &load); err != nil {
			return err
		}
		slot := load.free(p.MaxParallel)
		next := s.nextTask
		if slot == 0 {
			next = s.fixLaneTask
			if slot = load.free(p.MaxParallel + laneSlots(p)); slot == 0 {
				if slot = load.free(p.MaxParallel + laneSlots(p) + holdFixExtraSlots); slot == 0 {
					return nil
				}
				next = s.holdFixTask
			}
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

// nextTask returns the first unblocked ready task: high, then open PR, then milestone work (MS-4), then owner, then
// one that overlaps no active PR, then oldest (CH-6, CH-7, CH-25). A task
// the PR limits refuse waits; the fix lane and a continued PR pass them (CH-8).
func (s *Scheduler) nextTask(ctx context.Context, p config.Project) (model.Task, bool, error) {
	ready, err := s.d.Store.Ready(ctx, p.Name)
	if err != nil {
		return model.Task{}, false, fmt.Errorf("sched: read the ready tasks of %s: %w", p.Name, err)
	}
	open, err := s.openPRs(ctx, p)
	if err != nil {
		return model.Task{}, false, err
	}
	fixes, err := s.fixLane(ctx, p)
	if err != nil {
		return model.Task{}, false, err
	}
	laneBusy, err := s.laneBusyCheck(ctx, p, fixes)
	if err != nil {
		return model.Task{}, false, err
	}
	overlap := s.overlapping(ctx, p, ready, open, fixes)
	slices.SortStableFunc(ready, func(a, b model.Task) int {
		return cmp.Or(boolOrder(b.Priority == model.PriorityHigh)-boolOrder(a.Priority == model.PriorityHigh),
			boolOrder(b.PR != 0)-boolOrder(a.PR != 0), boolOrder(b.Milestone != "")-boolOrder(a.Milestone != ""),
			boolOrder(b.OwnerTask)-boolOrder(a.OwnerTask),
			boolOrder(overlap[a.ID])-boolOrder(overlap[b.ID]), laneOrder(a, b))
	})
	var ceiling model.TaskID
	for _, t := range ready {
		if _, ok := s.picking[t.ID]; ok {
			continue
		}
		if adm := model.Admit(t, open, limits(p), fixes[t.ID]); !adm.Admit {
			if adm.Ceiling && ceiling == "" {
				ceiling = t.ID
			}
			continue
		}
		if fixes[t.ID] {
			busy, err := laneBusy(ctx, t.ID)
			if err != nil {
				return model.Task{}, false, err
			}
			if busy {
				continue
			}
		}
		_, held, err := s.dispatchHold(ctx, p, t)
		if err != nil {
			return model.Task{}, false, fmt.Errorf("sched: read the holds of %s: %w", p.Name, err)
		}
		if !held {
			return t, true, nil
		}
	}
	return model.Task{}, false, s.watchParked(ctx, p, open, ceiling, true)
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
		if lead, ok, err := s.runaway(ctx, task.ID); err != nil || ok {
			if err != nil {
				return err
			}
			return s.parkRunaway(ctx, p, cont.last, lead)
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
		BaseBranch: p.Base, Model: p.Roles.Picker.Model, TodoFile: p.TodoFile, InProgress: taken}
	log := s.logFor(p.Name, task.ID, "")
	s.goCounted(actx, log, func(ctx context.Context) {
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
	if h, held, err := s.dispatchHold(ctx, p, task); err != nil {
		s.fail(ctx, fmt.Errorf("sched: read the holds of %s before a spawn: %w", p.Name, err))
		return
	} else if held {
		log.InfoContext(ctx, "sched: "+heldDetail(h), "hold", h.ID, "reason", h.Reason)
		return
	}
	if adm, err := s.admit(ctx, p, task); err != nil {
		s.fail(ctx, fmt.Errorf("sched: read the open PRs of %s before a spawn: %w", p.Name, err))
		return
	} else if !adm.Admit {
		log.InfoContext(ctx, "sched: "+adm.Reason())
		return
	}
	if err := s.recordUsage(ctx, p, id, model.PhasePick, pickUsageWhat, p.Roles.Picker.Model, res.Usage); err != nil {
		s.fail(ctx, err)
		return
	}
	if res.Fallback {
		if err := s.recordPickFallback(ctx, p, id, perr); err != nil {
			s.fail(ctx, err)
			return
		}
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
	spec, choice, err := s.spec(p, task, hint, picked, doc)
	if err != nil {
		log.ErrorContext(ctx, "sched: task refused", "err", err)
		s.end(ctx, task, err.Error(), true)
		return nil //nolint:nilerr // a refused task is ended failed, not a failed step
	}
	var run model.Run
	var superseded []model.Run
	paused := false
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if paused, err = tx.ConsumePause(ctx, p.Name); err != nil || paused {
			return err
		}
		if superseded, err = endLiveRuns(ctx, tx, task.ID); err != nil {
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
		if err := tx.SetTaskModelChoice(ctx, task.ID, choice.Model, choice.Rule); err != nil {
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
	for _, old := range superseded {
		if stop := s.spawning[old.ID]; stop != nil {
			stop()
		}
		if old.Worker.Pane != "" {
			s.closePane(ctx, p, old)
		}
	}
	s.launch(ctx, p, task, run, spec)
	return nil
}

// SupersededDetail is the run_state detail of a live run a newer run of its task replaces.
const SupersededDetail = "superseded by a new run of the task"

// endLiveRuns cancels every live run of task and returns them, so a task never has two live runs (SCENARIOS SP-31).
func endLiveRuns(ctx context.Context, tx *store.Tx, task model.TaskID) ([]model.Run, error) {
	runs, err := tx.Runs(ctx, task)
	if err != nil {
		return nil, err
	}
	var ended []model.Run
	for _, r := range runs {
		if r.State.Terminal() {
			continue
		}
		if err := tx.SetRunState(ctx, r.ID, model.RunCanceled, SupersededDetail); err != nil {
			return nil, err
		}
		ended = append(ended, r)
	}
	return ended, nil
}

// spec builds the run spec of task without the run's ID, agent and MCP config; a follow-up run's prompt ends
// with its handover.
func (s *Scheduler) spec(p config.Project, task model.Task, hint, picked, handover string) (runtime.RunSpec,
	config.ModelChoice, error) {
	kind := cmp.Or(task.WorkerKind, p.WorkerKind)
	if wk, ok := s.d.Config.WorkerKinds[kind]; !ok || wk.Runtime != config.RuntimeHerdr {
		return runtime.RunSpec{}, config.ModelChoice{}, fmt.Errorf("%w: task %s: worker kind %q has runtime %q; workers run on %s",
			ErrWorkerKind, task.ID, kind, wk.Runtime, config.RuntimeHerdr)
	}
	forgeKind := s.d.Config.Forges[p.Forge].Kind
	if kind == intake.KindOpencode && (forgeKind != config.ForgeGitHub || task.Shape != model.ShapePR) {
		return runtime.RunSpec{}, config.ModelChoice{}, fmt.Errorf("%w: task %s: opencode runs %s tasks of GitHub projects only; project %s "+
			"has forge kind %q and the task is %s; use a Claude worker", ErrWorkerKind, task.ID, model.ShapePR, p.Name,
			forgeKind, task.Shape)
	}
	wp := p
	wp.WorkerKind, wp.Model = kind, cmp.Or(task.ProjectModel, p.Model)
	choice, err := s.chooseModel(wp, task, picked)
	if err != nil {
		return runtime.RunSpec{}, config.ModelChoice{}, fmt.Errorf("sched: task %s: %w", task.ID, err)
	}
	spec := runtime.RunSpec{TaskID: task.ID, Project: p.Name, Worktree: p.Path, Title: task.Title, Model: choice.Model,
		Base: p.Base, Runtime: p.WorkerRuntime}
	if kind == intake.KindOpencode {
		spec.Kind = runtime.KindOpencode
	}
	if tree, ok := treeOf(p, task, hint); ok {
		spec.Worktree, spec.Branch, spec.Adopt = tree.Path, tree.Branch, tree.Adopt
	}
	rules, err := p.LoadInstructions()
	if err != nil {
		return runtime.RunSpec{}, config.ModelChoice{}, fmt.Errorf("sched: task %s: %w", task.ID, err)
	}
	vars := prompt.Vars{Repo: p.Path, Base: p.Base, Hint: hint, Worktree: spec.Worktree, Branch: spec.Branch, PR: task.PR,
		Instructions: rules, PRRules: hygiene.Describe(p), Handover: handover, NonRoutine: faninmcp.NonRoutineText()}
	if p.Quality != nil {
		vars.Mirror = p.Quality.Mirror
	}
	if name := promptName(kind, task.Shape, forgeKind); name == prompt.Worker {
		spec.Prompt, err = prompt.RenderWorker(prompt.Facts{Explicit: task.OwnerTask,
			Continue: task.Branch != "" || handover != ""}, vars)
	} else {
		spec.Prompt, err = prompt.Render(name, vars)
	}
	if err != nil {
		return runtime.RunSpec{}, config.ModelChoice{}, fmt.Errorf("sched: task %s: %w", task.ID, err)
	}
	return spec, choice, nil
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
