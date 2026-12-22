package sched

import (
	"cmp"
	"context"
	"crypto/rand"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hygiene"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// handoverDoc is the handover a follow-up run's prompt ends with, "" for a run without a handover reason.
func (s *Admission) handoverDoc(ctx context.Context, p config.Project, task model.Task, hint string,
	ho prompt.Handover) (string, error) {
	if ho.Reason == "" {
		return "", nil
	}
	tree, ok, err := s.host.treeFor(ctx, p, task, hint)
	if err != nil {
		return "", err
	}
	if ok {
		ho.Worktree, ho.Branch = tree.Path, cmp.Or(ho.Branch, tree.Branch)
	}
	return ho.Markdown(), nil
}

// hostName is the host p's runs are stored under.
func hostName(p config.Project) string { return cmp.Or(p.Host, config.HostLocal) }

// writeRun creates task's next run in slot, sets the task running and closes its stuck questions.
func writeRun(ctx context.Context, tx *store.Tx, p config.Project, task model.Task, slot int, hint, branch string,
	choice config.ModelChoice) (model.Run, error) {
	n, err := nextRunNumber(ctx, tx, task.ID)
	if err != nil {
		return model.Run{}, err
	}
	run := model.Run{ID: RunID(task.ID, n), TaskID: task.ID, Number: n, Slot: slot, Hint: hint, Branch: branch,
		Token: model.Token(rand.Text()), Worker: model.Worker{Host: hostName(p), Agent: AgentName(task.ID, n)}}
	if err := tx.SetTaskState(ctx, task.ID, model.TaskRunning, fmt.Sprintf("slot %d", slot)); err != nil {
		return model.Run{}, err
	}
	if task.FixLane {
		if err := tx.TakeLaneSlot(ctx, task.Project, model.LaneFix, task.ID); err != nil {
			return model.Run{}, err
		}
	}
	if err := tx.CloseTaskQuestions(ctx, task.ID, model.QuestionStuck, StuckStartedAnswer); err != nil {
		return model.Run{}, err
	}
	if err := tx.SetTaskModelChoice(ctx, task.ID, choice.Model, choice.Rule); err != nil {
		return model.Run{}, err
	}
	return run, tx.CreateRun(ctx, run)
}

// spec builds the run spec of task without the run's ID, agent and MCP config; a follow-up run's prompt ends
// with its handover.
func (s *Admission) spec(ctx context.Context, p config.Project, task model.Task, hint, picked, handover string) (runtime.RunSpec,
	config.ModelChoice, error) {
	kind, fb := s.host.fallbackOf(task.ID, cmp.Or(task.WorkerKind, p.WorkerKind))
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
	choice, err := s.host.modelFor(wp, task, picked, fb)
	if err != nil {
		return runtime.RunSpec{}, config.ModelChoice{}, fmt.Errorf("sched: task %s: %w", task.ID, err)
	}
	spec := runtime.RunSpec{TaskID: task.ID, Project: p.Name, Worktree: p.Path, Title: task.Title, Model: choice.Model,
		Base: p.Base, Runtime: p.WorkerRuntime}
	if kind == intake.KindOpencode {
		spec.Kind = runtime.KindOpencode
	}
	tree, ok, err := s.host.treeFor(ctx, p, task, hint)
	if err != nil {
		return runtime.RunSpec{}, config.ModelChoice{}, err
	}
	if ok {
		spec.Worktree, spec.Branch, spec.Adopt = tree.Path, tree.Branch, tree.Adopt
	}
	rules, err := p.LoadInstructions()
	if err != nil {
		return runtime.RunSpec{}, config.ModelChoice{}, fmt.Errorf("sched: task %s: %w", task.ID, err)
	}
	vars := prompt.Vars{Repo: p.Path, Base: p.Base, Hint: hint, Worktree: spec.Worktree, Branch: spec.Branch, PR: task.PR,
		Instructions: rules, PRRules: hygiene.Describe(p), Handover: handover, NonRoutine: faninmcp.NonRoutineText(),
		RedCauses: s.host.taskRedCauses(ctx, p, task), Memory: s.host.taskMemory(ctx, p, task)}
	if p.Quality != nil {
		vars.Mirror = p.Quality.Mirror
	}
	if vars.OwnerAnswers, err = s.host.ownerAnswers(ctx, task.ID); err != nil {
		return runtime.RunSpec{}, config.ModelChoice{}, fmt.Errorf("sched: task %s: %w", task.ID, err)
	}
	if vars.OwnerNotes, err = s.host.ownerNotes(ctx, task.ID); err != nil {
		return runtime.RunSpec{}, config.ModelChoice{}, fmt.Errorf("sched: task %s: read the owner's notes: %w", task.ID, err)
	}
	if err = s.host.promptExtras(ctx, p, &vars); err != nil {
		return runtime.RunSpec{}, config.ModelChoice{}, fmt.Errorf("sched: task %s: %w", task.ID, err)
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
	spec.Prompt = withRemoteNote(p, spec.Prompt)
	return spec, choice, nil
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
