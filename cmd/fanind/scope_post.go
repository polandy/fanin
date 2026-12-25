package main

import (
	"context"
	"os"
	"path/filepath"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
)

// PostScope posts fanin/scope on head of PR pr of p from the task's allowed paths and prompt (SCENARIOS SC-2, SC-21).
func (f *forges) PostScope(ctx context.Context, p config.Project, pr int, head string, task model.Task) (
	scope.Verdict, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return scope.Verdict{}, err
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return scope.Verdict{}, err
	}
	facts, err := f.scopeFacts(ctx, p, task)
	if err != nil {
		return scope.Verdict{}, err
	}
	return scope.PostFor(ctx, client, repo, pr, head, facts)
}

// scopeFacts are what the scope of task is judged by; the files are those of the clone here, whatever host p is bound
// to, or of origin's base where the home is remote.
func (f *forges) scopeFacts(ctx context.Context, p config.Project, task model.Task) (scope.Facts, error) {
	var guard []string
	if p.Quality != nil {
		guard = p.Quality.GuardPaths
	}
	home := f.home(p)
	facts := scope.Facts{Allowed: task.AllowedPaths, Text: task.Prompt, Guard: guard, Shared: p.ScopeSharedPaths,
		Read: func(path string) ([]byte, error) { return os.ReadFile(filepath.Join(home.Path, path)) },
		List: func(dir string) ([]string, error) { return scope.ListDir(filepath.Join(home.Path, dir)) }}
	if isRemote(home) {
		dir, err := f.originDir(p)
		if err != nil {
			return scope.Facts{}, err
		}
		base := baseTree{runner: f.runner, dir: dir, ref: "refs/remotes/origin/" + p.Base}
		facts.Read = func(path string) ([]byte, error) { return base.Read(ctx, path) }
		facts.List = func(dir string) ([]string, error) { return base.List(ctx, dir) }
	}
	return facts, nil
}
