// Package verifyinit queues the one-time setup task that writes a project's verify skill
// (docs/dev/spec/verify.md, "Setup run").
package verifyinit

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/intake"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/skills"
	"github.com/polandy/fanin/internal/store"
)

const (
	skillsRel   = ".claude/skills"
	skillPrefix = "verify-"
	originRef   = "origin/"
	// AllowedPaths is the scope of the setup task: the verify skills and nothing else.
	AllowedPaths = skillsRel + "/" + skillPrefix + "*/**"
)

// The refusals; each error names its fix.
var (
	// ErrNoVerifyRun is a project without a verify_run block.
	ErrNoVerifyRun = errors.New("verifyinit: project has no verify_run")
	// ErrSkillMismatch is an --app whose skill dir is not the one verify_run.skill names.
	ErrSkillMismatch = errors.New("verifyinit: app does not match verify_run.skill")
	// ErrSkillExists is a skill dir that is already on the base branch.
	ErrSkillExists = errors.New("verifyinit: skill dir already on base")
	// ErrPaused is a paused project.
	ErrPaused = errors.New("verifyinit: project is paused")
)

// Intake queues a task request; *intake.Service is the real one.
type Intake interface {
	Enqueue(ctx context.Context, r intake.TaskRequest) (model.Task, error)
}

// Deps are the Service's collaborators.
type Deps struct {
	Config config.Source
	Store  *store.Store
	Runner runtime.Runner
	Intake Intake
}

// Service queues setup tasks.
type Service struct{ d Deps }

// New returns a Service; every dependency is required.
func New(d Deps) (*Service, error) {
	if d.Store == nil || d.Runner == nil || d.Intake == nil {
		return nil, errors.New("verifyinit: Deps.Store, Runner and Intake are required; wire them in fanind")
	}
	return &Service{d: d}, nil
}

// Init queues the setup task of project for app; an empty app is the verify_run.skill without "verify-". A refusal
// queues nothing (SCENARIOS VF-21, VF-22).
func (s *Service) Init(ctx context.Context, project, app string) (model.Task, error) {
	cfg := s.d.Config.Current()
	p, ok := cfg.Project(project)
	if !ok {
		return model.Task{}, fmt.Errorf("%w: %q; configured: %s", intake.ErrUnknownProject, project,
			strings.Join(cfg.ProjectNames(), ", "))
	}
	if p.VerifyRun == nil {
		return model.Task{}, fmt.Errorf("%w %s; add a verify_run block with skill: verify-<app> to its project file", ErrNoVerifyRun, p.Name)
	}
	skill := p.VerifyRun.Skill
	if app == "" {
		app = strings.TrimPrefix(skill, skillPrefix)
	} else if skillPrefix+app != skill {
		return model.Task{}, fmt.Errorf("%w: --app %q means %s%s but project %s runs %q; set verify_run.skill: %s%s or drop --app",
			ErrSkillMismatch, app, skillPrefix, app, p.Name, skill, skillPrefix, app)
	}
	if err := s.checkReady(ctx, p, skill); err != nil {
		return model.Task{}, err
	}
	return s.d.Intake.Enqueue(ctx, intake.TaskRequest{
		Project: p.Name, Task: prompt(p.Name, app), AllowedPaths: []string{AllowedPaths},
		Labels: []string{model.LabelVerifyInit},
	})
}

// checkReady refuses a paused project and a skill dir already on the base branch; an unreadable pause or git is an
// error, never a verdict.
func (s *Service) checkReady(ctx context.Context, p config.Project, skill string) error {
	paused, err := s.d.Store.PausedProjects(ctx)
	if err != nil {
		return fmt.Errorf("verifyinit: read the pauses: %w", err)
	}
	for _, name := range paused {
		if name == p.Name {
			return fmt.Errorf("%w: %s; run `fanin resume %s` first", ErrPaused, p.Name, p.Name)
		}
	}
	rel, ref := skillsRel+"/"+skill, originRef+p.Base
	res, err := s.d.Runner.Run(ctx, runtime.Cmd{
		Argv: []string{"git", "ls-tree", "--name-only", ref, "--", rel}, Dir: p.Path, Timeout: runtime.GitTimeout,
	})
	if err != nil {
		return fmt.Errorf("verifyinit: read %s on %s: %w; fix git in %s (fetch origin) and retry", rel, ref, err, p.Path)
	}
	if strings.TrimSpace(string(res.Stdout)) != "" {
		return fmt.Errorf("%w: %s is on %s; edit it in a normal PR or delete it there, then run verify init again",
			ErrSkillExists, rel, ref)
	}
	return nil
}

func prompt(project, app string) string {
	dir := skillsRel + "/" + skillPrefix + app + "/"
	return fmt.Sprintf(`chore(verify): add the %s%s skill for %s

Set up the verify skill of project %s, once.

1. Run the skill %s: it is provisioned in this worktree under %s/%s/ (never commit that directory).
2. Generate %s as it describes.
3. Prove it with one real end-to-end run of the app, following the new skill.
4. Attach the evidence summary of that run to the PR body.

Scope: only %s. Do not touch app code, tests, config or docs outside it; the PR changes nothing else.`,
		skillPrefix, app, project, project, skills.CreateVerification, skillsRel, skills.CreateVerification, dir, dir)
}
