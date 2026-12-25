package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/polandy/fanin/internal/clash"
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
	if facts, err = f.renumberFacts(ctx, p, pr, task, facts); err != nil {
		return scope.Verdict{}, err
	}
	return scope.PostFor(ctx, client, repo, pr, head, facts)
}

// renumberFacts adds to facts, where p reserves numbers, its series, the numbers task holds (a PR of another task
// holds none for it) and the files of origin's base ref, never of the checkout (SCENARIOS CH-95, CH-97, CH-98).
func (f *forges) renumberFacts(ctx context.Context, p config.Project, pr int, task model.Task, facts scope.Facts) (
	scope.Facts, error) {
	if !p.ReserveNumbers || f.reservations == nil {
		return facts, nil
	}
	series, err := clash.ParseSeries(p.ClashSeries)
	if err != nil {
		return scope.Facts{}, fmt.Errorf("scope: project %s clash_series: %w", p.Name, err)
	}
	dir, err := f.originDir(p)
	if err != nil {
		return scope.Facts{}, err
	}
	facts.Series = series
	base := baseTree{runner: f.runner, dir: dir, ref: "refs/remotes/origin/" + p.Base}
	facts.OnBase = func(path string) (bool, error) {
		if _, err := base.blobs(ctx, path); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return false, nil
			}
			return false, fmt.Errorf("look up %s on origin/%s of %s: %w", path, p.Base, p.Name, err)
		}
		return true, nil
	}
	facts.Reserved = func() (map[string][]int, error) {
		holder, numbers, err := f.reservations.PRReservations(ctx, p.Name, pr)
		if err != nil {
			return nil, fmt.Errorf("read the reserved numbers of %s PR #%d: %w", p.Name, pr, err)
		}
		if holder != task.ID {
			return nil, nil
		}
		return numbers, nil
	}
	return facts, nil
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
