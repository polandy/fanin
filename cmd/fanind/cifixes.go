package main

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/github"
	"github.com/polandy/fanin/internal/sched"
)

// workflowDirs hold the CI job definitions; a file there counts only by the path of the failed run (SCENARIOS MG-8).
var workflowDirs = []string{forge.WorkflowDir, ".gitea/workflows/"}

// runWorkflows is what a forge offers that knows which workflow file a CI run ran.
type runWorkflows interface {
	// RunWorkflow returns the repo path of the workflow file of run id; a run without one is forge.ErrUnreadable.
	RunWorkflow(ctx context.Context, repo string, id int64) (string, error)
}

var _ runWorkflows = (*github.Client)(nil)

// minFixName is the shortest file name, without its extension, that can name a failing check.
const minFixName = 4

// genericNames are file names too common to tie a file to a check whose name holds the same word.
var genericNames = []string{"action", "build", "check", "checks", "common", "config", "coverage", "deploy", "docs",
	"index", "integration", "lint", "main", "package", "release", "server", "setup", "test", "tests", "unit", "utils",
	"verify"}

// RedJobs names the workflow file of each failing check of red from its run, each run read once. A check without a run
// or on a forge without run paths has none; err joins the reads that failed (SCENARIOS MG-8).
func (f *forges) RedJobs(ctx context.Context, p config.Project, red []forge.Check) ([]sched.RedJob, error) {
	jobs := make([]sched.RedJob, len(red))
	for i, c := range red {
		jobs[i].Check = c.Name
	}
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return jobs, err
	}
	rw, ok := client.(runWorkflows)
	if !ok {
		return jobs, nil
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return jobs, err
	}
	var errs []error
	paths := map[int64]string{}
	for i, c := range red {
		if c.RunID == 0 {
			continue
		}
		file, seen := paths[c.RunID]
		if !seen {
			if file, err = rw.RunWorkflow(ctx, repo, c.RunID); err != nil {
				errs = append(errs, fmt.Errorf("read the workflow of run %d of check %q: %w", c.RunID, c.Name, err))
			}
			paths[c.RunID] = file
		}
		jobs[i].Workflow = file
	}
	return jobs, errors.Join(errs...)
}

// FixesRed reports whether open PR pr of p has only successful, skipped or pending checks (pending ones still
// gate) and its diff touches every failing job of red (SCENARIOS MG-8).
func (f *forges) FixesRed(ctx context.Context, p config.Project, pr int, red []sched.RedJob) (bool, error) {
	client, repo, view, err := f.prOf(ctx, p, pr)
	if err != nil {
		return false, err
	}
	if view.State != forge.StateOpen || len(view.Checks) == 0 || len(red) == 0 {
		return false, nil
	}
	for _, c := range view.Checks {
		switch c.State {
		case forge.CheckSuccess, forge.CheckSkipped, forge.CheckPending:
		default:
			return false, nil
		}
	}
	changes, err := changesOf(ctx, client, repo, pr)
	if err != nil {
		return false, err
	}
	for _, job := range red {
		if !slices.ContainsFunc(changes, func(c forge.FileChange) bool { return touchesJob(c, job) }) {
			return false, nil
		}
	}
	return true, nil
}

// Broken reports whether PR pr of p can no longer be the fix as it is: a failed check, or closed unmerged
// (SCENARIOS MG-8).
func (f *forges) Broken(ctx context.Context, p config.Project, pr int) (bool, error) {
	_, _, view, err := f.prOf(ctx, p, pr)
	if err != nil {
		return false, err
	}
	switch view.State {
	case forge.StateClosed:
		return true, nil
	case forge.StateMerged:
		return false, nil
	}
	return slices.ContainsFunc(view.Checks, func(c forge.Check) bool { return c.State == forge.CheckFailure }), nil
}

// prOf reads PR pr of p with the client and repo it came from.
func (f *forges) prOf(ctx context.Context, p config.Project, pr int) (forge.Forge, string, forge.PR, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return nil, "", forge.PR{}, err
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return nil, "", forge.PR{}, err
	}
	view, err := client.PR(ctx, repo, pr)
	return client, repo, view, err
}

// changesOf lists the files of PR pr with the old path of a renamed one; a list the forge cut has the new paths only.
func changesOf(ctx context.Context, client forge.Forge, repo string, pr int) ([]forge.FileChange, error) {
	if cf, ok := client.(forge.CompleteFiles); ok {
		changes, err := cf.CompleteFiles(ctx, repo, pr)
		if !errors.Is(err, forge.ErrUnreadable) {
			return changes, err
		}
	}
	files, err := client.Files(ctx, repo, pr)
	if err != nil {
		return nil, err
	}
	changes := make([]forge.FileChange, len(files))
	for i, name := range files {
		changes[i].Path = name
	}
	return changes, nil
}

// touchesJob reports whether change c touches failing job: its workflow file, also one c renames, or a file outside
// the workflow directories whose name is a whole word of the check's name.
func touchesJob(c forge.FileChange, job sched.RedJob) bool {
	if job.Workflow != "" && (c.Path == job.Workflow || c.From == job.Workflow) {
		return true
	}
	if slices.ContainsFunc(workflowDirs, func(d string) bool { return strings.HasPrefix(c.Path, d) }) {
		return false
	}
	name := strings.ToLower(strings.TrimSuffix(path.Base(c.Path), path.Ext(c.Path)))
	return len(name) >= minFixName && !slices.Contains(genericNames, name) && holdsWord(strings.ToLower(job.Check), name)
}

// holdsWord reports whether word stands in s with no letter or digit next to it.
func holdsWord(s, word string) bool {
	inWord := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	for from := 0; ; {
		i := strings.Index(s[from:], word)
		if i < 0 {
			return false
		}
		at := from + i
		before, _ := utf8.DecodeLastRuneInString(s[:at])
		after, _ := utf8.DecodeRuneInString(s[at+len(word):])
		if !inWord(before) && !inWord(after) {
			return true
		}
		from = at + len(word)
	}
}
