package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/clash"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

// gitCatFile checks that the judged head is in the origin dir before its tree is read.
const gitCatFile = "cat-file"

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
	if facts, err = f.renumberFacts(ctx, p, pr, head, task, facts); err != nil {
		return scope.Verdict{}, err
	}
	return scope.PostFor(ctx, client, repo, pr, head, facts)
}

// renumberFacts adds to facts, where p reserves numbers, its series, the numbers task holds (a PR of another task
// holds none for it) and the files in the tree of the judged head (SCENARIOS CH-106, CH-108, CH-109).
func (f *forges) renumberFacts(ctx context.Context, p config.Project, pr int, head string, task model.Task,
	facts scope.Facts) (scope.Facts, error) {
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
	facts.AtHead = func(path string) (bool, error) { return f.atHead(ctx, p, dir, head, path) }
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

// atHead reports whether path is a file in the tree of head in dir, fetching head from origin when dir lacks it. An
// unreadable head is an error, never an absent file (SCENARIOS CH-108, CH-109).
func (f *forges) atHead(ctx context.Context, p config.Project, dir, head, path string) (bool, error) {
	git := func(timeout time.Duration, args ...string) (string, error) {
		res, err := f.runner.Run(ctx, runtime.Cmd{Argv: append([]string{gitProgram, "-C", dir}, args...),
			Timeout: timeout})
		return string(res.Stdout), err
	}
	if _, err := git(runtime.GitTimeout, gitCatFile, "-e", head+"^{commit}"); err != nil {
		if _, err := git(runtime.ForgeTimeout, gitFetch, "--quiet", "--no-tags", "--no-write-fetch-head", mirrorRemote,
			head); err != nil {
			return false, fmt.Errorf("fetch the head %s of %s into %s to look up %s: %w; check the origin remote",
				head, p.Name, dir, path, err)
		}
	}
	out, err := git(runtime.GitTimeout, gitLsTree, "-z", "--name-only", head, "--", path)
	if err != nil {
		return false, fmt.Errorf("look up %s in the tree of the head %s of %s: %w", path, head, p.Name, err)
	}
	return strings.TrimSpace(out) != "", nil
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
		Advisory: p.ScopeAdvises(task),
		Read:     func(path string) ([]byte, error) { return os.ReadFile(filepath.Join(home.Path, path)) },
		List:     func(dir string) ([]string, error) { return scope.ListDir(filepath.Join(home.Path, dir)) }}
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

// outsideScope is what the review of head of PR pr of task id gets on files outside a scope that is only a hint, read from the
// forge; a task with a fence gets nothing and an unreadable file list is an error (SCENARIOS SC-62).
func (f *forges) outsideScope(ctx context.Context, st *store.Store, p config.Project, id model.TaskID, files scope.Files,
	repo string, pr int, head string) (review.OutsideScope, error) {
	if p.ScopeMode != config.ScopeAdvise {
		return review.OutsideScope{}, nil
	}
	if st == nil {
		return review.OutsideScope{}, fmt.Errorf("fanind: no store to read task %s for the review of PR #%d; pass the "+
			"daemon's store to the reviewer", id, pr)
	}
	task, err := st.Task(ctx, id)
	if err != nil {
		return review.OutsideScope{}, fmt.Errorf("fanind: task %s for the review of PR #%d: %w", id, pr, err)
	}
	if !p.ScopeAdvises(task) {
		return review.OutsideScope{}, nil
	}
	facts, err := f.scopeFacts(ctx, p, task)
	if err != nil {
		return review.OutsideScope{}, fmt.Errorf("fanind: scope of %s for the review of PR #%d: %w", id, pr, err)
	}
	if facts, err = f.renumberFacts(ctx, p, pr, head, task, facts); err != nil {
		return review.OutsideScope{}, fmt.Errorf("fanind: scope of %s for the review of PR #%d: %w", id, pr, err)
	}
	area, err := scope.AreaOf(ctx, files, repo, pr, facts)
	if err != nil {
		return review.OutsideScope{}, fmt.Errorf("fanind: files outside the scope of %s for the review of PR #%d: %w",
			id, pr, err)
	}
	return review.OutsideScope{Files: area.Outside, Task: task.Prompt}, nil
}
