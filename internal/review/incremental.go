package review

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
)

// EarlierLimit is the most characters of the earlier review an incremental review's prompt carries.
const EarlierLimit = 8000

// earlier is the not-ready review of the head fanin reviewed last, whose findings a fix push may be reviewed against.
type earlier struct {
	head string
	body string
}

// incremental returns the earlier review when only the diff since it needs a review (SCENARIOS OC-16): fanin's
// review of req.Since was not ready, req.Since is an ancestor of the head, and every file the diff since changes is
// named in that review's comment. Otherwise it returns nil and the whole PR is reviewed. The head is fetched.
func (r *Reviewer) incremental(ctx context.Context, req Request, pr forge.PR, before []forge.Comment) (*earlier,
	error) {
	since := req.Since
	if since == "" || since == pr.HeadSHA || !shaPattern.MatchString(since) {
		return nil, nil
	}
	review, err := r.newestReview(ctx, req.Repo, since)
	if err != nil || review == nil || review.State != forge.CheckFailure {
		return nil, err
	}
	body, ok := notReadyComment(before)
	if !ok {
		return nil, nil
	}
	if _, ancestor, err := r.gitAsk(ctx, req.Dir, "merge-base", "--is-ancestor", since, pr.HeadSHA); err != nil ||
		!ancestor {
		return nil, err
	}
	out, err := r.gitOut(ctx, req.Dir, "diff", "--name-only", since, pr.HeadSHA)
	if err != nil {
		return nil, err
	}
	files := strings.Fields(out)
	if len(files) == 0 {
		return nil, nil
	}
	for _, f := range files {
		if !names(body, f) {
			return nil, nil
		}
	}
	return &earlier{head: since, body: body}, nil
}

// notReadyComment returns the body of the newest review comment, when its verdict is not ready.
func notReadyComment(comments []forge.Comment) (string, bool) {
	body, v, ok := lastVerdict(comments)
	return body, ok && v == NotReady
}

// lastVerdict returns the body and verdict of the newest comment that parses as a review; ok is false for none.
func lastVerdict(comments []forge.Comment) (string, Verdict, bool) {
	for i := len(comments) - 1; i >= 0; i-- {
		if v, _, err := Parse(comments[i].Body); err == nil {
			return comments[i].Body, v, true
		}
	}
	return "", "", false
}

// names reports whether body names file as a whole path, not as the tail or head of a longer one.
func names(body, file string) bool {
	for i := 0; ; {
		j := strings.Index(body[i:], file)
		if j < 0 {
			return false
		}
		start, end := i+j, i+j+len(file)
		if (start == 0 || !pathChar(body[start-1])) && (end == len(body) || !pathChar(body[end]) ||
			(body[end] == '.' && (end+1 == len(body) || !pathChar(body[end+1])))) {
			return true
		}
		i = start + 1
	}
}

// pathChar reports whether c can be part of a path.
func pathChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("._-/", c) >= 0
}

// incrementalNote tells the run to review the diff since the earlier review against its findings.
func incrementalNote(e *earlier, head string) string {
	return fmt.Sprintf("\nIncremental review: fanin reviewed head %s as not ready, and this push changes only files "+
		"that review named. Review only `git diff %s..%s`: check that each earlier blocking finding below is fixed and "+
		"that the change adds no new one. An unfixed minor finding does not block. The verdict covers the PR at this head.\nEarlier review of %s:\n%s\n",
		e.head, e.head, head, e.head, cut(e.body, EarlierLimit))
}

// newestReview returns the newest fanin/review status on sha, or nil when there is none.
func (r *Reviewer) newestReview(ctx context.Context, repo, sha string) (*forge.Check, error) {
	checks, err := r.forge.CommitChecks(ctx, repo, sha)
	if err != nil {
		return nil, fmt.Errorf("review: checks of %s@%s: %w", repo, sha, err)
	}
	var newest *forge.Check
	for i, c := range checks {
		if c.Name == gate.ReviewContext && (newest == nil || c.UpdatedAt.After(newest.UpdatedAt)) {
			newest = &checks[i]
		}
	}
	return newest, nil
}

// cut cuts s to limit characters.
func cut(s string, limit int) string {
	if r := []rune(s); len(r) > limit {
		return string(r[:limit])
	}
	return s
}
