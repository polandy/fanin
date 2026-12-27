package gate

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/learn"
	"github.com/polandy/fanin/internal/model"
)

// CauseLearned is a learn task's PR whose body lacks its Learned section or Learned-Cause trailer (SCENARIOS LR-8).
const CauseLearned Cause = "learned"

// CauseLearnModifiesCode is a learn PR that modifies, renames or deletes a file that is not Markdown (SCENARIOS LR-24).
const CauseLearnModifiesCode Cause = "learn_modifies_code"

// learnedGuard turns res RED when the body of the learn PR t lacks what learn.Missing names, or when a PR labelled
// learn edits code; an unreadable PR or file list is an error (fail closed).
func learnedGuard(ctx context.Context, r Reader, t Target, res Result, head string) (Result, error) {
	if t.Learned != "" {
		out, err := learnedBody(ctx, r, t, res, head)
		if err != nil || out.Verdict == Red {
			return out, err
		}
	}
	if t.LearnPR {
		return learnCodeGuard(ctx, r, t, res, head)
	}
	return res, nil
}

// learnCodeGuard turns res RED naming each file of the PR that is not added and not Markdown, by old and new path.
func learnCodeGuard(ctx context.Context, r Reader, t Target, res Result, head string) (Result, error) {
	cf, ok := r.(forge.CompleteFiles)
	if !ok {
		return Result{}, fmt.Errorf("%w: the forge of %s cannot list the files of a learn PR with their status",
			ErrUnreadable, t.Repo)
	}
	changes, err := cf.CompleteFiles(ctx, t.Repo, t.Number)
	if err != nil {
		return Result{}, fmt.Errorf("%w: files of %s#%d for the learn check: %w", ErrUnreadable, t.Repo, t.Number, err)
	}
	var bad []string
	for _, c := range changes {
		if c.Status == forge.StatusAdded || c.Status == forge.StatusCopied {
			continue
		}
		for _, p := range []string{c.From, c.Path} {
			if p != "" && !strings.HasSuffix(p, ".md") && !slices.Contains(bad, p) {
				bad = append(bad, p)
			}
		}
	}
	if len(bad) == 0 {
		return res, nil
	}
	out := red(CauseLearnModifiesCode, "this learn PR edits, renames or deletes "+strings.Join(bad, ", ")+
		"; a learn PR adds new files and edits only Markdown, so revert those files and add a new check file instead")
	out.Head = head
	return out, nil
}

// learnedBody is the body check of the learn PR t.
func learnedBody(ctx context.Context, r Reader, t Target, res Result, head string) (Result, error) {
	pr, err := r.PR(ctx, t.Repo, t.Number)
	if err != nil {
		return Result{}, fmt.Errorf("%w: PR %s#%d body for the learned check: %w", ErrUnreadable, t.Repo, t.Number, err)
	}
	missing := learn.Missing(pr.Body, model.RedCause(t.Learned))
	if len(missing) == 0 {
		return res, nil
	}
	out := red(CauseLearned, "the body of this learn PR lacks "+strings.Join(missing, ", ")+
		"; edit the PR description to add them")
	out.Head = head
	return out, nil
}
