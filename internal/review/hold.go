package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

// The log messages of a not ready answer that outlives its review call (SCENARIOS OC-85).
const (
	// HeldPosted is logged when a review ended in an error and its not ready answer is posted instead.
	HeldPosted = "review: the review failed, but a not ready answer on this head stands; posting not ready"
	// StartKept is logged when the comments a finished review started from stay on disk.
	StartKept = "review: the comments the review started from stay on disk; a later review of this head reads them again"
)

// BlockerNotReady is the ID of the blocker fanind raises for a not ready answer without a readable open blocker.
const BlockerNotReady = "fanind-not-ready"

var (
	// labelledNotReady is a line, not a quoted one, that gives the verdict not ready, also below its label.
	labelledNotReady = regexp.MustCompile("(?im)^[ \\t#*_`\\d.-]*(?:verdict|merge[- ]?readiness)" +
		"[\\s*_`:=–—-]*not[\\s-]+ready\\b")
	anyNotReady = regexp.MustCompile(`(?i)\bnot[\s*_-]+ready\b`)
)

// saysNotReady reports whether a comment gives the verdict not ready. One Parse cannot read does when it has the review
// header and the words, or a verdict line with them.
func saysNotReady(body string) bool {
	verdict, _, err := Parse(body)
	if err == nil {
		return verdict == NotReady
	}
	text := strings.Join(withoutFindings(strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")), "\n")
	return labelledNotReady.MatchString(text) || errors.Is(err, errNoVerdict) && anyNotReady.MatchString(text)
}

// started is what the first review call of a head read before its run.
type started struct {
	Head     string          `json:"head"`
	Comments []forge.Comment `json:"comments"`
}

func (t Texts) startPath(project string, number int) string {
	return filepath.Join(string(t), project, strconv.Itoa(number)+".start.json")
}

// start returns the comments PR number of project had when the first review call of head began; now when this is it.
func (t Texts) start(project string, number int, head string, now []forge.Comment) ([]forge.Comment, error) {
	if t == "" {
		return now, nil
	}
	path := t.startPath(project, number)
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("review: read the comments the review of PR #%d of project %s started from: %w", number,
			project, err)
	}
	if err == nil {
		var s started
		if err := json.Unmarshal(data, &s); err != nil {
			return nil, fmt.Errorf("%w: %s; delete it if no not ready comment on the PR's head is open: %w", ErrUnreadable,
				path, err)
		}
		if s.Head == head {
			return s.Comments, nil
		}
	}
	return now, write(path, started{Head: head, Comments: now}, project, number)
}

// recall returns the login the run posts as and what its not ready answers since the first review call of head hold
// against it. The markers of those calls are gone, so each only holds the PR back.
func (r *Reviewer) recall(ctx context.Context, req Request, head string, before []forge.Comment) (string, firstAnswer,
	error) {
	login, err := r.login(ctx, req)
	if err != nil {
		return "", firstAnswer{}, err
	}
	from, err := r.texts.start(req.Project, req.Number, head, before)
	if err != nil {
		return "", firstAnswer{}, err
	}
	stand := slices.DeleteFunc(changedBy(from, before, login), func(c forge.Comment) bool { return !readFirst(c).holds() })
	return login, holdUnmarked(ctx, req, firstAnswer{}, stand), nil
}

// post announces fanind's own blocker, posts the verdict of res on the head and then settles it.
func (r *Reviewer) post(ctx context.Context, req Request, pr forge.PR, res *Result) error {
	r.announce(ctx, req, res)
	if err := postStatus(ctx, r.forge, req.Repo, pr, *res); err != nil {
		return err
	}
	r.settle(ctx, req)
	return nil
}

// settle ends the memory of a head whose verdict is posted: from here on the ledger holds its blockers.
func (r *Reviewer) settle(ctx context.Context, req Request) {
	if r.texts == "" {
		return
	}
	if err := os.Remove(r.texts.startPath(req.Project, req.Number)); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.WarnContext(ctx, StartKept, "project", req.Project, "task_id", req.TaskID, "run_id", req.RunID, "pr", req.Number,
			"err", err)
	}
}

// hold turns res of a review that failed with cause into not ready with the blockers that stand in first.
func (r *Reviewer) hold(ctx context.Context, req Request, res Result, first firstAnswer, cause error) (Result, error) {
	blockers := first.onlyHolds().blockers
	if first.unparsed || len(blockers) == 0 {
		blockers = append(blockers, model.Blocker{ID: BlockerNotReady, Class: model.BlockerMustFix,
			Summary:    "a review comment on this head is not ready and names no readable open blocker",
			Evidence:   "the review comment " + first.url,
			Acceptance: "every finding of that comment that blocks is fixed", Status: model.BlockerOpen, InFixDiff: true})
	}
	lines := make([]string, len(blockers))
	for i, b := range blockers {
		lines[i] = "- " + blockerLine(b)
	}
	body := fmt.Sprintf("## %s: not ready\n\nThe review run failed after a not ready comment: %s\n\n### Blockers\n\n"+
		"%s\n\n%s: %s\n", CommentMark, first.url, strings.Join(lines, "\n"), VerdictLabel, NotReady)
	_, text, err := Parse(body)
	if err == nil {
		err = r.texts.keep(req.Project, req.Number, res.HeadSHA, body)
	}
	if err != nil {
		return res, errors.Join(cause, err)
	}
	slog.WarnContext(ctx, HeldPosted, append(retryAttrs(req, describe(blockers)), "comment", first.url, "err", cause)...)
	res.Verdict, res.Blockers, res.CommentURL, res.Text = NotReady, blockers, first.url, oneLine(text, TextLimit)
	res.Findings, res.Own, res.OwnMissing, res.StatusText = nil, nil, nil, blockers[0].Summary
	return res, nil
}
