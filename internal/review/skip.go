package review

import (
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

// SkipText is the fanin/review description and Result.Text of a PR that touches only review_skip_paths (OC-17).
const SkipText = "ready: only low-risk paths changed (review_skip_paths), no review run"

// treeSuffix ends a pattern that matches everything below its directory.
const treeSuffix = "/**"

// LowRisk reports whether files is non-empty and each file matches one of patterns: `dir/**` is everything below
// dir, a pattern without a slash matches the file name, any other the whole path (path.Match).
func LowRisk(patterns, files []string) bool {
	if len(files) == 0 {
		return false
	}
	for _, f := range files {
		if !matchAny(patterns, f) {
			return false
		}
	}
	return true
}

func matchAny(patterns []string, file string) bool {
	for _, p := range patterns {
		name := file
		switch {
		case strings.HasSuffix(p, treeSuffix):
			if strings.HasPrefix(file, strings.TrimSuffix(p, treeSuffix)+"/") {
				return true
			}
			continue
		case !strings.Contains(p, "/"):
			name = path.Base(file)
		}
		if ok, err := path.Match(p, name); err == nil && ok {
			return true
		}
	}
	return false
}

// validateSkip refuses a pattern path.Match cannot read, so a typo never reviews or skips by accident.
func validateSkip(project string, patterns []string) error {
	for i, p := range patterns {
		if _, err := path.Match(strings.TrimSuffix(p, treeSuffix), ""); err != nil {
			return fmt.Errorf("%w: project %s review_skip_paths[%d] %q is no path pattern: %w; fix or drop it",
				runtime.ErrInvalidSpec, project, i, p, err)
		}
	}
	return nil
}

// skipped reports whether every file of the PR matches the project's review_skip_paths.
func (r *Reviewer) skipped(ctx context.Context, req Request) (bool, error) {
	if len(r.cfg.SkipPaths) == 0 {
		return false, nil
	}
	files, err := r.forge.Files(ctx, req.Repo, req.Number)
	if err != nil {
		return false, fmt.Errorf("review: files of %s#%d for review_skip_paths: %w", req.Repo, req.Number, err)
	}
	return LowRisk(r.cfg.SkipPaths, files), nil
}

// skip posts fanin/review ready on the PR head without a run.
func (r *Reviewer) skip(ctx context.Context, req Request, pr forge.PR) (Result, error) {
	st := forge.Status{Repo: req.Repo, SHA: pr.HeadSHA, Context: gate.ReviewContext, State: forge.StatusSuccess,
		Description: SkipText}
	if err := r.forge.PostStatus(ctx, st); err != nil {
		return Result{}, fmt.Errorf("review: post %s on %s@%s: %w", gate.ReviewContext, req.Repo, pr.HeadSHA, err)
	}
	return Result{HeadSHA: pr.HeadSHA, Verdict: Ready, Text: SkipText, Kind: model.ReviewSkipped,
		Decisions: DecisionsKey(pr.Body), Base: pr.BaseBranch}, nil
}
