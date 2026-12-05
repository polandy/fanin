package gate

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/forge"
)

// readGitea reads a Gitea PR and its files. Unreadable statuses or files are PENDING, never GREEN; an unreadable
// PR is an error (see SCENARIOS GT-6).
func readGitea(ctx context.Context, r Reader, t Target) (Result, error) {
	pr, err := r.PR(ctx, t.Repo, t.Number)
	if errors.Is(err, forge.ErrChecksUnreadable) {
		return pending(WaitChecksUnreadable), nil
	}
	if err != nil {
		return Result{}, fmt.Errorf("%w: PR %s#%d: %w", ErrUnreadable, t.Repo, t.Number, err)
	}
	res := Gitea(pr, t)
	if res.Verdict != Green {
		return res, nil
	}
	files, err := r.Files(ctx, t.Repo, t.Number)
	if err != nil {
		return pending(WaitFilesUnreadable), nil //nolint:nilerr // unreadable files are PENDING (SCENARIOS GT-6)
	}
	if DocsOnly(files) {
		res = green(GreenDocs, pr.Title, pr.HeadSHA)
	} else {
		res = green(GreenCode, pr.Title, pr.HeadSHA)
	}
	res.Draft = pr.Draft
	return res, nil
}

// Gitea returns the verdict of a Gitea PR aimed at t.Base, all RED reasons together (see SCENARIOS GT-3 to GT-5).
// GREEN here means checks passed; the caller sorts it into GREEN docs or GREEN code by the files.
func Gitea(pr forge.PR, t Target) Result {
	base := t.Base
	var reasons []string
	cause := CauseCI
	if pr.Mergeable == forge.MergeableConflicted {
		cause = CauseConflict
	}
	if pr.State != forge.StateOpen || pr.BaseBranch != base {
		cause = CauseClosed
	}
	if pr.State != forge.StateOpen {
		reasons = append(reasons, fmt.Sprintf("PR is %s, not %s", pr.State, forge.StateOpen))
	}
	if pr.BaseBranch != base {
		reasons = append(reasons, fmt.Sprintf("PR aims at %s, not %s", pr.BaseBranch, base))
	}
	if pr.Mergeable == forge.MergeableConflicted {
		reasons = append(reasons, string(forge.MergeableConflicted))
	}
	bad, queued, running := sortChecks(pr.Checks, t.Now)
	missing := notStarted(pr.Checks, t.Required)
	if len(bad) > 0 {
		reasons = append(reasons, "failed: "+strings.Join(bad, ", "))
	}
	switch {
	case len(reasons) > 0:
		return red(cause, reasons...)
	case queued.Count+running.Count > 0:
		return waitFor(queued, running, missing, pendingNames(pr.Checks))
	case len(missing) > 0 && hasCI(pr.Checks):
		res := pending(WaitRequired)
		res.Unposted = missing
		return res
	case !hasCI(pr.Checks):
		res := pending(WaitNoChecks)
		res.Head = pr.HeadSHA
		return res
	case pr.Mergeable != forge.MergeableYes:
		return pending(WaitMergeable)
	}
	res := green(Green, pr.Title, pr.HeadSHA)
	res.Draft = pr.Draft
	return res
}
