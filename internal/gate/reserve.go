package gate

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	"github.com/polandy/fanin/internal/forge"
)

// CauseReserve is a PR whose new numbered file uses a number its task did not reserve (SCENARIOS CH-53).
const CauseReserve Cause = "reserve"

// numberGuards runs seriesGuard, then reserveGuard when t carries the task's reservations.
func numberGuards(ctx context.Context, r Reader, t Target, res Result, head string) (Result, error) {
	res, err := seriesGuard(ctx, r, t, res, head)
	if err != nil || res.Verdict == Red || t.Reserved == nil {
		return res, err
	}
	return reserveGuard(ctx, r, t, res, head)
}

// Reserved is what the PR's task reserved through fanin_reserve: its numbers by series pattern.
type Reserved struct {
	Task    string
	Numbers map[string][]int
}

// reserveGuard turns res RED when the PR adds a file of a series whose number its task did not reserve (CH-53).
func reserveGuard(ctx context.Context, r Reader, t Target, res Result, head string) (Result, error) {
	af, ok := r.(forge.AddedFiles)
	if !ok {
		return Result{}, fmt.Errorf("%w: forge %s of %s cannot list the files a PR adds; its reader must implement "+
			"forge.AddedFiles (a wrapper must forward it)", ErrUnreadable, t.Kind, t.Repo)
	}
	added, err := af.AddedFiles(ctx, t.Repo, t.Number)
	if err != nil {
		return Result{}, fmt.Errorf("%w: added files of %s#%d: %w", ErrUnreadable, t.Repo, t.Number, err)
	}
	var reasons []string
	for _, sr := range t.Series {
		held := t.Reserved.Numbers[sr.Pattern()]
		for _, f := range added {
			num, ok := sr.Number(f)
			if !ok {
				continue
			}
			if v, err := strconv.Atoi(num); err == nil && slices.Contains(held, v) {
				continue
			}
			reasons = append(reasons, fmt.Sprintf("%s uses number %s of series %s, which task %s did not reserve "+
				"(it holds %v); call fanin_reserve with series %s and rename the file to the number it returns",
				f, num, sr.Pattern(), t.Reserved.Task, held, sr.Pattern()))
		}
	}
	if len(reasons) == 0 {
		return res, nil
	}
	out := red(CauseReserve, reasons...)
	out.Head = head
	return out, nil
}
