package sched

import (
	"context"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

// launch writes the run's files and starts its worker in the background; a failure fails the run (SP-8). A
// start that needs what the reaper is removing waits for that removal (SCENARIOS SW-26).
func (s *Scheduler) launch(ctx context.Context, p config.Project, task model.Task, run model.Run,
	spec runtime.RunSpec) {
	spec.RunID, spec.Agent = run.ID, run.Worker.Agent
	if s.waitsForReaper(p, task, run, spec) {
		return
	}
	if err := s.register(ctx, p, run, spec); err != nil {
		s.spawnFailed(ctx, p, run, err)
		return
	}
	env, err := s.maintainEnv(task, run)
	if err != nil {
		s.spawnFailed(ctx, p, run, err)
		return
	}
	run.PermissionMode = spec.PermissionMode // the settings' hooks follow the mode claude starts in (PM-20)
	paths, err := s.d.Files.Prepare(ctx, p, run, env)
	if err != nil {
		s.spawnFailed(ctx, p, run, err)
		return
	}
	spec.MCPConfig, spec.Settings, spec.OpencodeConfig = paths.MCPConfig, paths.Settings, paths.OpencodeConfig
	log := s.logFor(p.Name, run.TaskID, run.ID)
	log.InfoContext(ctx, "sched: spawning", "agent", spec.Agent, "slot", run.Slot, "model", spec.Model,
		"worktree", spec.Worktree)
	sctx, cancel := context.WithCancel(ctx)
	s.spawning[run.ID] = cancel
	s.trackTemp(p, run.ID)
	s.goCounted(ctx, log, func(ctx context.Context) {
		defer cancel()
		err := s.prepareStacked(sctx, p, run, &spec)
		if err == nil {
			s.removeLegacySkills(sctx, log, spec)
			spec.SkillDir, err = s.provisionSkills(sctx, task, spec)
		}
		if err == nil {
			err = s.maintainSetup(sctx, p, task, spec)
		}
		if err == nil {
			spec.TempDir, err = s.makeTemp(sctx, p, spec)
		}
		if err == nil && spec.Endpoint != nil {
			err = s.d.Files.CarryRules(sctx, p, run.ID, spec.Worktree)
		}
		if err != nil {
			s.post(ctx, func(ctx context.Context) { s.started(ctx, p, run, runtime.RunHandle{}, err) })
			return
		}
		begun := s.readStartHead(sctx, p, run, spec)
		h, err := s.d.Runtime.Start(sctx, spec)
		s.post(ctx, func(ctx context.Context) {
			s.heads.begun[run.ID] = begun
			s.started(ctx, p, run, h, err)
		})
	})
}
