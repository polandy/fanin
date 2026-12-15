package gate

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/forge"
)

// The causes of a required check that never started while no run of the head was active (SCENARIOS GH-59).
const (
	// CauseNeverStarted is such a head, current with its base; it holds only its PR.
	CauseNeverStarted Cause = "never_started"
	// CauseBehind is such a head that lacks base commits, a branch older than a CI change: it catches up with its base.
	CauseBehind Cause = "behind"
)

// behindBase turns the never-started RED res into CauseBehind when its head lacks base commits (SCENARIOS GH-59); an
// unreadable compare is an error wrapping ErrUnreadable.
func (w *Watcher) behindBase(ctx context.Context, res Result) (Result, error) {
	t := w.target
	bs, ok := w.reader.(forge.BaseSync)
	if !ok {
		return Result{}, fmt.Errorf("%w: forge %s of %s cannot compare head %s with %s; its reader must implement "+
			"forge.BaseSync", ErrUnreadable, t.Kind, t.Repo, res.Head, t.Base)
	}
	diff, err := bs.BaseAhead(ctx, t.Repo, t.Base, res.Head)
	if err != nil {
		return Result{}, fmt.Errorf("%w: compare %s of %s with %s: %w", ErrUnreadable, res.Head, t.Repo, t.Base, err)
	}
	if diff.Commits == 0 {
		return res, nil
	}
	noun := "commits"
	if diff.Commits == 1 {
		noun = "commit"
	}
	out := red(CauseBehind, fmt.Sprintf("%s; the head is %d %s behind %s: merge %s into the branch and push",
		strings.Join(res.Reasons, "; "), diff.Commits, noun, t.Base, t.Base))
	out.Head, out.Behind = res.Head, diff.Commits
	return out, nil
}
