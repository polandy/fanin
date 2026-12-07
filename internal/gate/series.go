package gate

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/clash"
	"github.com/polandy/fanin/internal/forge"
)

// seriesGuard turns res RED when the PR adds a series number the base added since the branch point, before CI ends
// (SCENARIOS MG-30).
func seriesGuard(ctx context.Context, r Reader, t Target, res Result, head string) (Result, error) {
	bs, ok := r.(forge.BaseSync)
	af, ok2 := r.(forge.AddedFiles)
	if !ok || !ok2 {
		return Result{}, fmt.Errorf("%w: forge %s of %s cannot compare a head with %s; "+
			"its reader must implement forge.BaseSync and forge.AddedFiles (a wrapper must forward them)",
			ErrUnreadable, t.Kind, t.Repo, t.Base)
	}
	diff, err := bs.BaseAhead(ctx, t.Repo, t.Base, head)
	if err != nil {
		return Result{}, fmt.Errorf("%w: compare %s of %s with %s: %w", ErrUnreadable, head, t.Repo, t.Base, err)
	}
	if diff.Commits == 0 || len(diff.Added) == 0 {
		return res, nil
	}
	added, err := af.AddedFiles(ctx, t.Repo, t.Number)
	if err != nil {
		return Result{}, fmt.Errorf("%w: added files of %s#%d: %w", ErrUnreadable, t.Repo, t.Number, err)
	}
	clashes := clash.Detect(t.Series, []clash.Entry{{Added: diff.Added}, {PR: t.Number, Added: added}})
	if len(clashes) == 0 {
		return res, nil
	}
	reasons := make([]string, 0, len(clashes))
	for _, c := range clashes {
		reasons = append(reasons, fmt.Sprintf("%s takes %s, which %s already has as %s; renumber %s after merging %s",
			c.YieldPath, c.Slot, t.Base, c.KeepPath, c.YieldPath, t.Base))
	}
	out := red(CauseSeries, reasons...)
	out.Head = head
	return out, nil
}
