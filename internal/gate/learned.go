package gate

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/learn"
	"github.com/polandy/fanin/internal/model"
)

// CauseLearned is a learn task's PR whose body lacks its Learned section or Learned-Cause trailer (SCENARIOS LR-8).
const CauseLearned Cause = "learned"

// learnedGuard turns res RED when the body of the learn PR t lacks what learn.Missing names; an unreadable PR is an
// error (fail closed).
func learnedGuard(ctx context.Context, r Reader, t Target, res Result, head string) (Result, error) {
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
