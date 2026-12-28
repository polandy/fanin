package review

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

// HeldPrefix starts the ID of each blocker of a held not ready.
const HeldPrefix = "fanind-held-"

// heldHashLen is how many hex digits of its hash tell one held not ready from another.
const heldHashLen = 8

// HeldNote stands between the reviewer's own ID and the summary of a held blocker.
const HeldNote = " of a review that did not finish: "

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
	lines, _ := withoutFindings(strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n"))
	text := strings.Join(lines, "\n")
	return labelledNotReady.MatchString(text) || !errors.Is(err, errNoHeader) && anyNotReady.MatchString(text)
}

// started is what the review calls of a head keep until its verdict is posted.
type started struct {
	Head string `json:"head"`
	// Comments are the PR's comments before the first call's run.
	Comments []forge.Comment `json:"comments"`
	// Held are the comments that hold the head back, each as it was when it was read.
	Held []forge.Comment `json:"held,omitempty"`
}

// startPath is the memory of head of PR number of project; each head has its own, as reviews of two may overlap.
func (t Texts) startPath(project string, number int, head string) string {
	return filepath.Join(string(t), project, strconv.Itoa(number)+"."+head+".start.json")
}

// start returns the memory of head of PR number of project; one that starts from now when this is its first call.
func (t Texts) start(project string, number int, head string, now []forge.Comment) (started, error) {
	first := started{Head: head, Comments: now}
	if t == "" {
		return first, nil
	}
	path := t.startPath(project, number, head)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return first, write(path, first, project, number)
	}
	if err != nil {
		return started{}, fmt.Errorf("review: read the comments the review of PR #%d of project %s started from: %w", number,
			project, err)
	}
	var s started
	if err := json.Unmarshal(data, &s); err != nil {
		return started{}, fmt.Errorf("%w: %s; delete it if no not ready comment on the PR's head is open: %w", ErrUnreadable,
			path, err)
	}
	return s, nil
}

// remember keeps those of comments that hold head back, before anything else can fail, be cancelled or edit them, and
// returns every comment kept for head. The marker of an earlier call is gone, so all are read as unmarked ones.
func (t Texts) remember(req Request, head string, s started, comments []forge.Comment) ([]forge.Comment, error) {
	known := len(s.Held)
	for _, c := range comments {
		if readUnmarked(c).untrusted(req, head, c.URL).holds() && !slices.Contains(s.Held, c) {
			s.Held = append(s.Held, c)
		}
	}
	if t == "" || len(s.Held) == known {
		return s.Held, nil
	}
	return s.Held, write(t.startPath(req.Project, req.Number, head), s, req.Project, req.Number)
}

// recall returns the login the run posts as and what its not ready answers since the first review call of head hold
// against it.
func (r *Reviewer) recall(ctx context.Context, req Request, head string, before []forge.Comment) (string, firstAnswer,
	error) {
	login, err := r.login(ctx, req)
	if err != nil {
		return "", firstAnswer{}, err
	}
	s, err := r.texts.start(req.Project, req.Number, head, before)
	if err != nil {
		return "", firstAnswer{}, err
	}
	held, err := r.texts.remember(req, head, s, changedBy(s.Comments, before, login))
	if err != nil {
		return "", firstAnswer{}, err
	}
	return login, holdUnmarked(ctx, req, head, firstAnswer{}, held), nil
}

// readAfter returns the PR's comments after a run on head and keeps those that login changed since last and that hold
// the head back.
func (r *Reviewer) readAfter(ctx context.Context, req Request, head string, last []forge.Comment, login string) (
	[]forge.Comment, error) {
	after, err := r.commentsAfter(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("review: comments of %s#%d after the run: %w", req.Repo, req.Number, err)
	}
	s, err := r.texts.start(req.Project, req.Number, head, last)
	if err == nil {
		_, err = r.texts.remember(req, head, s, changedBy(last, after, login))
	}
	return after, err
}

// post announces fanind's own blocker, posts the verdict of res on the head and then settles it.
func (r *Reviewer) post(ctx context.Context, req Request, pr forge.PR, res *Result) error {
	r.announce(ctx, req, res)
	if err := postStatus(ctx, r.forge, req.Repo, pr, *res); err != nil {
		return err
	}
	r.settle(ctx, req, pr.HeadSHA)
	return nil
}

// settle ends the memory of a head whose verdict is posted: from here on the ledger holds its blockers.
func (r *Reviewer) settle(ctx context.Context, req Request, head string) {
	if r.texts == "" {
		return
	}
	if err := os.Remove(r.texts.startPath(req.Project, req.Number, head)); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.WarnContext(ctx, StartKept, "project", req.Project, "task_id", req.TaskID, "run_id", req.RunID, "pr", req.Number,
			"err", err)
	}
}

// hold turns res of a review that failed with cause into not ready with the blockers that stand in first, plus
// fanind's own feature map blocker of ev (VF-67), each with the IDs heldIDs gives.
func (r *Reviewer) hold(ctx context.Context, req Request, res Result, first firstAnswer, cause error,
	ev evidence) (Result, error) {
	first.blockers = reopened(first.blockers, req.Ledger)
	blockers := first.onlyHolds().blockers
	if first.unparsed || len(blockers) == 0 {
		blockers = append(blockers, noBlockerNamed(first.url))
	}
	var own []model.Blocker
	if ev.invalidMap != nil {
		blockers, own = withOwn(blockers, ev.invalidMap.blocker())
	}
	blockers = heldIDs(blockers, req.Ledger, res.HeadSHA, first.url, first.text)
	if len(own) > 0 {
		at := len(blockers) - 1
		if !slices.ContainsFunc(req.Ledger, func(l model.Blocker) bool { return l.ID == own[0].ID }) {
			blockers[at] = own[0]
		}
		own = blockers[at:]
	}
	lines := make([]string, len(blockers))
	for i, b := range blockers {
		lines[i] = "- " + blockerLine(b)
	}
	body := fmt.Sprintf("## %s: not ready\n\nThe review run failed after a not ready comment: %s\n\n### Blockers\n\n"+
		"%s\n\n%s: %s\n", CommentMark, first.url, strings.Join(lines, "\n"), VerdictLabel, NotReady)
	_, text, err := Parse(body)
	if err == nil {
		err = r.texts.keep(req.Project, req.Number, kept{Head: res.HeadSHA, Body: body, Held: true})
	}
	if err != nil {
		return res, errors.Join(cause, err)
	}
	slog.WarnContext(ctx, HeldPosted, append(retryAttrs(req, describe(blockers)), "comment", first.url, "err", cause)...)
	res.Verdict, res.Blockers, res.CommentURL, res.Text = NotReady, blockers, first.url, oneLine(text, TextLimit)
	res.Findings, res.Own, res.OwnMissing, res.StatusText = nil, own, nil, blockers[0].Summary
	if len(own) > 0 {
		res.StatusText = own[0].Summary
	}
	res.Held = true
	return res, nil
}

// withOwn returns blockers with fanind's own blocker in place of the entry of its ID, last, and own alone. own takes
// the class of that entry when it is stronger: the unreadable round never downgrades anything.
func withOwn(blockers []model.Blocker, own model.Blocker) ([]model.Blocker, []model.Blocker) {
	out := slices.DeleteFunc(slices.Clone(blockers), func(b model.Blocker) bool {
		if b.ID == own.ID && stronger(b.Class, own.Class) {
			own.Class = b.Class
		}
		return b.ID == own.ID
	})
	return append(out, own), []model.Blocker{own}
}

// stronger reports whether class a settles harder than class b.
func stronger(a, b model.BlockerClass) bool {
	return slices.Index(classStrength, a) > slices.Index(classStrength, b)
}

// keeps reports whether the ledger blocker l may stand for the held blocker b under its ID: l stands or a review
// opens it again, and its class is no weaker than b's, as the ledger takes only the status of a known blocker.
func keeps(l, b model.Blocker) bool {
	return (stands(l) || reopens(l)) && !stronger(b.Class, l.Class)
}

// noBlockerNamed is the must-fix that stands for the not ready comment at url that names no readable open blocker.
func noBlockerNamed(url string) model.Blocker {
	return model.Blocker{Class: model.BlockerMustFix,
		Summary:    "a review comment on this head is not ready and names no readable open blocker",
		Evidence:   "the review comment " + url,
		Acceptance: "every finding of that comment that blocks is fixed", Status: model.BlockerOpen, InFixDiff: true}
}

// heldIDs gives each blocker of a held not ready on head an ID of its own, so that nothing the owner accepted before
// covers it. One whose ledger blocker keeps it keeps its ID (see keeps); an accepted one, a follow-up or a weaker class
// there would settle or weaken it. So does one that coveredIDs renamed. text is what the comment says when it names no
// readable blocker that tells its objection from another.
func heldIDs(blockers, ledger []model.Blocker, head, url, text string) []model.Blocker {
	objection := fmt.Sprintf("%s\n%s\n%+v\n%s", head, url, blockers, text)
	out := slices.Clone(blockers)
	for i, b := range out {
		at := slices.IndexFunc(ledger, func(l model.Blocker) bool { return l.ID == b.ID })
		if at >= 0 && keeps(ledger[at], b) || at < 0 && strings.HasPrefix(b.ID, HeldPrefix) {
			continue
		}
		out[i].ID = freeID(ledger, objection, i+1)
		out[i].Summary = strings.TrimSpace(b.ID + HeldNote + b.Summary)
	}
	return out
}

// freeID returns the ID of the n-th blocker of objection. It is never one that ledger holds as accepted, done or a
// follow-up: that would settle a new objection before anyone read it.
func freeID(ledger []model.Blocker, objection string, n int) string {
	for try := 0; ; try++ {
		sum := sha256.Sum256(fmt.Appendf(nil, "%d\n%s", try, objection))
		id := HeldPrefix + hex.EncodeToString(sum[:])[:heldHashLen] + "-" + strconv.Itoa(n)
		if !slices.ContainsFunc(ledger, func(l model.Blocker) bool { return l.ID == id && !stands(l) }) {
			return id
		}
	}
}

// coveredIDs gives those blockers of an untrusted comment whose ID the ledger knows the IDs heldIDs gives: the ledger
// would keep an accepted one accepted, a follow-up a follow-up and a weaker class weaker. One new to the ledger keeps
// its ID.
func coveredIDs(blockers, ledger []model.Blocker, head, url string) []model.Blocker {
	out := heldIDs(blockers, ledger, head, url, "")
	for i, b := range blockers {
		if !slices.ContainsFunc(ledger, func(l model.Blocker) bool { return l.ID == b.ID }) {
			out[i] = b
		}
	}
	return out
}

// reopens reports whether the ledger blocker l is done and stands again once a review lists it as open.
func reopens(l model.Blocker) bool {
	return l.Status == model.BlockerDone && l.Class != model.BlockerFollowUp
}

// reopened gives each open follow-up whose ID is a done blocker of ledger the class it has there, as it opens that one
// again.
func reopened(blockers, ledger []model.Blocker) []model.Blocker {
	out := slices.Clone(blockers)
	for i, b := range out {
		at := slices.IndexFunc(ledger, func(l model.Blocker) bool { return l.ID == b.ID && reopens(l) })
		if at >= 0 && b.Open() && b.Class == model.BlockerFollowUp {
			out[i].Class = ledger[at].Class
		}
	}
	return out
}
