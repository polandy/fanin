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

// writeRun creates task's next run in slot on host, which the task keeps from its first run on (LD-14), sets the task
// running and closes its stuck questions.
func writeRun(ctx context.Context, tx *store.Tx, task model.Task, host string, slot int, hint, branch string,
	choice config.ModelChoice, mode model.PermissionMode) (model.Run, error) {
	n, err := nextRunNumber(ctx, tx, task.ID)
	if err != nil {
		return model.Run{}, err
	}
	run := model.Run{ID: RunID(task.ID, n), TaskID: task.ID, Number: n, Slot: slot, Hint: hint, Branch: branch,
		Token: model.Token(rand.Text()), Worker: newWorker(host, AgentName(task.ID, n)), PermissionMode: mode}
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
	if err := tx.PlaceTask(ctx, task.ID, host); err != nil {
		return model.Run{}, err
	}
	return run, tx.CreateRun(ctx, run)
}

// runPermission is the permission mode of a run of kind k; an opencode run takes none (SCENARIOS PM-18).
func runPermission(k config.WorkerKind, opencode bool) model.PermissionMode {
	if opencode {
		return ""
	}
	return k.Permission()
}

// newWorker is the worker of a run created on host: a run whose start fails still names the host its files are on
// (SCENARIOS RH-26).
func newWorker(host, agent string) model.Worker {
	return model.Worker{Host: remoteHost(config.Project{Host: host}), Agent: agent}
}

// spec builds the run spec of task without the run's ID, agent and MCP config; a follow-up run's prompt ends
// with its handover.
func (s *Admission) spec(ctx context.Context, p config.Project, task model.Task, hint, picked, handover string) (runtime.RunSpec,
	config.ModelChoice, error) {
	kind, fb := s.host.fallbackOf(task.ID, cmp.Or(task.WorkerKind, p.WorkerKind))
	wk, ok := s.d.Config.WorkerKinds[kind]
	if !ok || wk.Runtime != config.RuntimeHerdr {
		return runtime.RunSpec{}, config.ModelChoice{}, fmt.Errorf("%w: task %s: worker kind %q has runtime %q; workers run on %s",
			ErrWorkerKind, task.ID, kind, wk.Runtime, config.RuntimeHerdr)
	}
	if err := checkRemoteKind(p, task.ID, kind); err != nil {
		return runtime.RunSpec{}, config.ModelChoice{}, err
	}
	if why := s.d.offEndpoint(p, kind, hostName(p)); why.Kind != "" {
		return runtime.RunSpec{}, config.ModelChoice{}, fmt.Errorf("%w: task %s: %s", ErrWorkerKind, task.ID, why.Text)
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
		Base: p.Base, Runtime: p.WorkerRuntime, Host: remoteHost(p),
		Endpoint:       endpointOf(s.d.Config, kind, choice.Model),
		PermissionMode: runPermission(wk, kind == intake.KindOpencode)}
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
	// fanind reads the file itself, in its own clone, whatever host the task is on (LD-21).
	rules, err := p.OnHost(config.HostLocal).LoadInstructions()
	if err != nil {
		return runtime.RunSpec{}, config.ModelChoice{}, fmt.Errorf("sched: task %s: %w", task.ID, err)
	}
	vars := prompt.Vars{Repo: p.Path, Base: p.Base, Hint: hint, Worktree: spec.Worktree, Branch: spec.Branch, PR: task.PR,
		Instructions: rules, PRRules: hygiene.Describe(p), Handover: handover, NonRoutine: faninmcp.NonRoutineText(), ScopeHint: p.ScopeAdvises(task),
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

// checkRemoteKind refuses every worker on a remote host but Claude in hc (RH-17).
func checkRemoteKind(p config.Project, task model.TaskID, kind string) error {
	if !isRemote(p) || (p.WorkerRuntime == config.WorkerRuntimeHC && kind != intake.KindOpencode) {
		return nil
	}
	return fmt.Errorf("%w: task %s: worker kind %q on runtime %q on remote host %s; a remote host runs Claude workers with "+
		"worker_runtime: %s only", ErrWorkerKind, task, kind, p.WorkerRuntime, p.Host, config.WorkerRuntimeHC)
}

// remoteHost is the worker host of p, empty for a local project.
func remoteHost(p config.Project) string {
	if isRemote(p) {
		return p.Host
	}
	return ""
}

// RunID is the ID of the task's run number n.
func RunID(task model.TaskID, n int) model.RunID {
	return model.RunID(fmt.Sprintf("%s-run-%d", task, n))
}

// endpointOf is the server a run of kind on the model alias talks to, nil for a kind without an endpoint. An alias the
// endpoint does not name leaves the model empty, which the start refuses (SCENARIOS MC-18, MC-24).
func endpointOf(cfg config.Config, kind, alias string) *runtime.Endpoint {
	e := cfg.WorkerKinds[kind].Endpoint
	if e == nil {
		return nil
	}
	r := &runtime.Endpoint{BaseURL: e.BaseURL, Model: e.Models[alias], ConfigDir: e.ConfigDir, KeyFile: e.KeyFile}
	if e.Host != config.HostLocal {
		r.Host = e.Host
	}
	return r
}

// pickerEndpoint is endpointOf for the picker kind on p's picker model; the triage runs on it too.
func pickerEndpoint(cfg config.Config, p config.Project) *runtime.Endpoint {
	return endpointOf(cfg, cfg.Picker.Kind, cmp.Or(p.Roles.Picker.Model, cfg.Picker.Model))
}
