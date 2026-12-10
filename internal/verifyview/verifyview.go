// Package verifyview builds the read views of the verify tier: the feature map with coverage, a task's verify
// result, a feature's history and the board summary (docs/dev/spec/verify.md, "Read views").
package verifyview

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// Sentinels of the views, matched with errors.Is.
var (
	// ErrUnknownProject is a project that is not configured.
	ErrUnknownProject = errors.New("verifyview: unknown project")
	// ErrNoTask is a task the store does not know.
	ErrNoTask = errors.New("verifyview: unknown task")
	// ErrNoFeature is a feature name that neither the map nor a recorded run knows.
	ErrNoFeature = errors.New("verifyview: unknown feature")
	// ErrSkill is a skill whose feature map cannot be read on the ref: no feature file, or an invalid one.
	ErrSkill = errors.New("verifyview: verify skill unreadable")
)

const (
	skillsDir    = ".claude/skills"
	featuresDir  = "features"
	originRemote = "origin/"
	gitProgram   = "git"
	// maxRuns is how many recent runs of a project a view reads.
	maxRuns = model.VerifyRunsMax
	// summaryRuns is how many recent runs the board summary reads.
	summaryRuns = 50
	// HistoryDefault is the history length without a limit.
	HistoryDefault = 20
)

// Reader is the part of the store the views read.
type Reader interface {
	Task(ctx context.Context, id model.TaskID) (model.Task, error)
	VerifyRunsByProject(ctx context.Context, project string, limit int) ([]model.VerifyRun, error)
	VerifyRunsByTask(ctx context.Context, task model.TaskID, limit int) ([]model.VerifyRun, error)
	VerifyRunsByFeature(ctx context.Context, project, feature string, limit int) ([]model.VerifyRun, error)
}

// Deps are the Service's collaborators; all are required.
type Deps struct {
	Config config.Source
	Runner runtime.Runner
	Reader Reader
}

// Service builds the views. Git runs only through Deps.Runner.
type Service struct {
	d  Deps
	mu sync.Mutex
	// trees caches the file list of each project's base branch by the commit it was read at.
	trees map[string]tree
}

type tree struct {
	sha   string
	files []string
}

// New returns a Service; every dependency is required.
func New(d Deps) (*Service, error) {
	if d.Config == nil || d.Runner == nil || d.Reader == nil {
		return nil, errors.New("verifyview: Deps.Config, Runner and Reader are required; wire them in fanind")
	}
	return &Service{d: d, trees: map[string]tree{}}, nil
}

// target is a project with its verify_run block; vr is nil for a project without one.
type target struct {
	p  config.Project
	vr *config.VerifyRun
}

func (s *Service) target(name string) (target, error) {
	cfg := s.d.Config.Current()
	p, ok := cfg.Project(name)
	if !ok {
		return target{}, fmt.Errorf("%w %q; configured: %s", ErrUnknownProject, name, strings.Join(cfg.ProjectNames(), ", "))
	}
	return target{p: p, vr: p.VerifyRun}, nil
}

func (t target) featureDir() string { return path.Join(skillsDir, t.vr.Skill, featuresDir) }

func (t target) baseRef() string { return originRemote + t.p.Base }

// git runs `git args` in the project's checkout.
func (s *Service) git(ctx context.Context, t target, args ...string) ([]byte, error) {
	res, err := s.d.Runner.Run(ctx, runtime.Cmd{Argv: append([]string{gitProgram}, args...), Dir: t.p.Path,
		Timeout: runtime.GitLimit(args...)})
	if err != nil {
		return nil, fmt.Errorf("verifyview: git %s in %s: %w; fetch origin there and retry", strings.Join(args, " "), t.p.Path, err)
	}
	return res.Stdout, nil
}

func (s *Service) revParse(ctx context.Context, t target, ref string) (string, error) {
	out, err := s.git(ctx, t, "rev-parse", "--verify", ref)
	if err != nil {
		return "", err
	}
	sha := strings.TrimSpace(string(out))
	if sha == "" {
		return "", fmt.Errorf("verifyview: git rev-parse %s in %s answered nothing; fetch origin there and retry", ref, t.p.Path)
	}
	return sha, nil
}

// files lists the files of ref; with cache, the answer of the last call for the same commit is reused.
func (s *Service) files(ctx context.Context, t target, ref string, cache bool) ([]string, error) {
	if cache {
		s.mu.Lock()
		c, ok := s.trees[t.p.Name]
		s.mu.Unlock()
		if ok && c.sha == ref {
			return c.files, nil
		}
	}
	out, err := s.git(ctx, t, "ls-tree", "-r", "--name-only", ref)
	if err != nil {
		return nil, err
	}
	files := strings.Fields(string(out))
	if cache {
		s.mu.Lock()
		s.trees[t.p.Name] = tree{sha: ref, files: files}
		s.mu.Unlock()
	}
	return files, nil
}

// Summary is the project's board summary, nil for a project without verify_run or one the config no longer has
// (the board still lists it). It reads the store only.
func (s *Service) Summary(ctx context.Context, project string) (*wire.BoardVerify, error) {
	t, err := s.target(project)
	if errors.Is(err, ErrUnknownProject) || (err == nil && t.vr == nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := s.d.Reader.VerifyRunsByProject(ctx, project, summaryRuns)
	if err != nil {
		return nil, fmt.Errorf("verifyview: read the verify runs of %s: %w", project, err)
	}
	out := &wire.BoardVerify{}
	for _, r := range lastResults(rows) {
		if r.Verdict == string(model.FeatureFail) {
			out.Failing++
		}
	}
	if len(rows) > 0 {
		out.Last = runInfo(rows[0])
	}
	return out, nil
}

func runInfo(r model.VerifyRun) *wire.VerifyRunInfo {
	return &wire.VerifyRunInfo{Run: string(r.RunID), Task: string(r.TaskID), PR: r.PR, Head: r.Head,
		Verdict: string(r.Verdict), At: r.CreatedAt}
}

// lastResults is the newest driven (pass or fail) result of each feature in rows, which are newest first.
func lastResults(rows []model.VerifyRun) map[string]wire.VerifyResult {
	out := map[string]wire.VerifyResult{}
	for _, r := range rows {
		for _, f := range r.Features {
			if _, seen := out[f.Name]; seen || f.Verdict == model.FeatureSkipped {
				continue
			}
			out[f.Name] = wire.VerifyResult{Verdict: string(f.Verdict), Head: r.Head, Run: string(r.RunID), At: r.CreatedAt}
		}
	}
	return out
}

func isNotFound(err error) bool { return errors.Is(err, store.ErrNotFound) }
