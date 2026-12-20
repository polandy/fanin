package gate

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/forge"
)

// readGitea reads a Gitea PR and its files. Unreadable statuses or files are PENDING, never GREEN; an unreadable
// PR is an error (see SCENARIOS GT-6). The head is empty when the PR was not read.
func readGitea(ctx context.Context, r Reader, t Target) (Result, string, error) {
	pr, err := r.PR(ctx, t.Repo, t.Number)
	if errors.Is(err, forge.ErrChecksUnreadable) {
		return pending(WaitChecksUnreadable), "", nil
	}
	if err != nil {
		return Result{}, "", fmt.Errorf("%w: PR %s#%d: %w", ErrUnreadable, t.Repo, t.Number, err)
	}
	res := Gitea(pr, t)
	if res.Verdict != Green {
		return res, pr.HeadSHA, nil
	}
	files, err := r.Files(ctx, t.Repo, t.Number)
	if err != nil {
		return pending(WaitFilesUnreadable), pr.HeadSHA, nil //nolint:nilerr // unreadable files are PENDING (SCENARIOS GT-6)
	}
	if DocsOnly(files) {
		res = green(GreenDocs, pr.Title, pr.HeadSHA)
	} else {
		res = green(GreenCode, pr.Title, pr.HeadSHA)
	}
	res.Draft = pr.Draft
	return res, pr.HeadSHA, nil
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
	var verify, clash *forge.Check
	checks := make([]forge.Check, 0, len(pr.Checks))
	for i, c := range pr.Checks {
		switch {
		case c.Name == ClashContext:
			clash = newest(clash, &pr.Checks[i])
		case c.Name != VerifyContext:
			checks = append(checks, c)
		case !c.Expected && (verify == nil || c.UpdatedAt.After(verify.UpdatedAt)):
			verify = &pr.Checks[i]
		}
	}
	bad, queued, running := sortChecks(checks, t.Now)
	missing := notStarted(checks, slices.DeleteFunc(slices.Clone(t.Required), func(n string) bool { return n == VerifyContext }))
	if len(bad) > 0 {
		reasons = append(reasons, "failed: "+strings.Join(bad, ", "))
	}
	cause, also, reasons := withClash(cause, reasons, clash)
	switch {
	case len(reasons) > 0:
		res := red(cause, reasons...)
		res.Also = also
		return clashHead(res, pr.HeadSHA)
	case queued.Count+running.Count > 0:
		return waitFor(queued, running, missing, pendingNames(checks))
	case len(missing) > 0 && hasCI(checks):
		res := pending(WaitRequired)
		res.Unposted = missing
		return res
	case !hasCI(checks):
		return pending(WaitNoChecks)
	case pr.Mergeable != forge.MergeableYes:
		return pending(WaitMergeable)
	case t.VerifyRequired && verifyReason(verify, pr.HeadSHA) != "":
		res := red(verifyCause(verify), verifyReason(verify, pr.HeadSHA))
		res.Head = pr.HeadSHA
		return res
	}
	res := green(Green, pr.Title, pr.HeadSHA)
	res.Draft = pr.Draft
	return res
}
