// Package review posts a headless review's verdict as the fanin/review status on the PR head (concept D5).
package review

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// The review run's limits (SCENARIOS OC-3, OC-5); the defaults of its settings live in the config schema.
const (
	// TextLimit is the most characters of the review text a Result carries, for the worker's nudge.
	TextLimit = 1500
	// MaxTries is the first run plus one retry with CorrectionNote.
	MaxTries = 2
	// LFSSkipEnv keeps LFS files as pointers: the review reads code, not binaries.
	LFSSkipEnv = "GIT_LFS_SKIP_SMUDGE=1"
)

// The descriptions of the fanin/review status; the comment it links to carries the findings.
const (
	DescriptionReady    = "ready"
	DescriptionNotReady = "not ready: see the review comment"
)

// CorrectionNote opens the prompt addition of a retry.
const CorrectionNote = "Your previous review comment was not used"

const (
	gitProgram     = "git"
	remote         = "origin"
	worktreeDir    = ".claude/worktrees"
	worktreePrefix = "fanin-review-"
	sudoMarker     = "a password is required"
)

// AllowedTools are read-only tools plus the one write the skill needs, the verdict comment.
var AllowedTools = []string{
	"Read", "Grep", "Glob", "Bash(git diff:*)", "Bash(git log:*)", "Bash(git show:*)", "Bash(git status:*)",
	"Bash(gh pr view:*)", "Bash(gh pr diff:*)", "Bash(gh pr checks:*)", "Bash(gh pr comment:*)",
}

// The sentinels of a review that gives no verdict; match them with errors.Is.
var (
	// ErrUnreadable is a PR head or a review comment fanin cannot read a verdict from.
	ErrUnreadable = errors.New("review: unreadable review")
	// ErrNoComment is a run that posted or edited no comment on the PR.
	ErrNoComment = errors.New("review: no review comment")
	// ErrNotSettled is a head that moved since the gate read it or whose checks are not all done; no review runs.
	ErrNotSettled = errors.New("review: the head's checks are not settled")
	// ErrSudoPassword is a run that stopped at a sudo password prompt.
	ErrSudoPassword = errors.New("review: the run asked for a sudo password")
)

// ReviewPreambleDropped is logged when a review comment had text before its header and the review starts at the header.
const ReviewPreambleDropped = "review: text before the ## " + CommentMark + " header dropped"

var (
	shaPattern = regexp.MustCompile(`^[0-9a-f]{7,64}$`)
	lfsEnv     = []string{LFSSkipEnv}
)

// Forge is what a review reads from and posts to the forge.
type Forge interface {
	PR(ctx context.Context, repo string, number int) (forge.PR, error)
	Comments(ctx context.Context, repo string, number int) ([]forge.Comment, error)
	PostStatus(ctx context.Context, st forge.Status) error
	CommitChecks(ctx context.Context, repo, sha string) ([]forge.Check, error)
	Files(ctx context.Context, repo string, number int) ([]string, error)
}

// Events records what a review cost and the review worktree it creates (SCENARIOS SW-6, SW-10).
type Events interface {
	RecordUsage(ctx context.Context, u model.TokenUsage) error
	// RegisterResource records a resource before its creation; an error means it must not be created.
	RegisterResource(ctx context.Context, r model.Resource) error
	// RemoveResource removes a registered resource through the reaper and releases it; none is nil (OC-38).
	RemoveResource(ctx context.Context, project, dir string, kind model.ResourceKind, locator string) error
	// ReleaseResourceAt marks the open resource of kind at locator removed.
	ReleaseResourceAt(ctx context.Context, kind model.ResourceKind, locator string) error
}

// Config is the project's review settings (review_skill, review_model, review_timeout); all three are required.
type Config struct {
	Skill   string
	Model   string
	Timeout time.Duration
	// Render lists the project's render checks (review_checks of kind render).
	Render []RenderCheck
	// SkipPaths are the review_skip_paths patterns; a PR whose files all match gets no run (SCENARIOS OC-17).
	SkipPaths []string
}

// Request is the review of one PR of one project.
type Request struct {
	Project string
	TaskID  model.TaskID
	RunID   model.RunID
	Repo    string
	Number  int
	// Head is the head the gate read; the review runs only while it is the PR's head.
	Head string
	// Since is the head fanin reviewed last on this PR, "" for none; a fix on it may get an incremental review.
	Since string
	// Dir is the project's clone; the review's worktree goes below it.
	Dir string
	// Claim is the worker's last fanin_report, which the prompt marks as unverified; nil is none.
	Claim *model.Result
	// Ledger is the PR's blocker ledger from earlier rounds; a request with one is a delta review.
	Ledger []model.Blocker
	// Waivers are the owner's answered questions of the task; the review does not report what they waived as a blocker.
	Waivers []Waiver
}

// Waiver is one owner decision on the task: a question and the owner's answer.
type Waiver struct {
	Question string
	Answer   string
}

// Result is a posted verdict.
type Result struct {
	// HeadSHA is the head the review saw and the status is on.
	HeadSHA string
	Verdict Verdict
	// ReviewedHead is the ready head whose review a head that only merges the base into it carries; empty after a
	// run of its own.
	ReviewedHead string
	CommentURL   string
	// Since is the earlier head an incremental review reviewed the diff from; empty for a review of the whole PR.
	Since string
	// Text is the canonical review on one line, cut to TextLimit characters.
	Text string
	// Findings are the findings of the comment's FindingsFence block; nil for a carried or skipped review.
	Findings []model.Finding
	// Blockers are the blockers of the comment's BlockersFence block; nil for a carried or skipped review.
	Blockers []model.Blocker
	Usage    headless.Usage
	// Description is the Fingerprint of the PR title and body the review saw.
	Description string
	// Files are the render files the review was given and named as inspected.
	Files []File
}

// Reviewer runs reviews through a headless runtime and git through a runtime.Runner.
type Reviewer struct {
	rt     *headless.Runtime
	runner runtime.Runner
	forge  Forge
	events Events
	cfg    Config
}

// New returns a Reviewer; Review checks cfg.
func New(rt *headless.Runtime, runner runtime.Runner, f Forge, ev Events, cfg Config) *Reviewer {
	return &Reviewer{rt: rt, runner: runner, forge: f, events: ev, cfg: cfg}
}

// Worktree is the path of the detached worktree a review of PR number runs in.
func Worktree(dir string, number int) string {
	return filepath.Join(dir, worktreeDir, worktreePrefix+strconv.Itoa(number))
}

// Review reviews the PR head in a detached worktree and posts the verdict on that head; a PR of low-risk paths only
// is ready and a head that only merges the base into a ready head carries that review, both without a run; a fix
// in the files of a not-ready review is reviewed on its diff since. An error posts nothing.
func (r *Reviewer) Review(ctx context.Context, req Request) (Result, error) {
	if err := r.validate(req); err != nil {
		return Result{}, err
	}
	pr, err := readHead(ctx, r.forge, req.Repo, req.Number)
	if err != nil {
		return Result{}, err
	}
	if err := settled(pr, req.Head); err != nil {
		return Result{}, err
	}
	if skip, err := r.skipped(ctx, req); err != nil || skip {
		if err != nil {
			return Result{}, err
		}
		return r.skip(ctx, req, pr)
	}
	before, err := r.forge.Comments(ctx, req.Repo, req.Number)
	if err != nil {
		return Result{}, fmt.Errorf("review: comments of %s#%d before the run: %w", req.Repo, req.Number, err)
	}
	if err := r.git(ctx, req.Dir, nil, "fetch", "-q", remote, pr.HeadBranch); err != nil {
		return Result{}, err
	}
	if len(r.cfg.Render) == 0 {
		reviewed, err := r.carriedReview(ctx, req, pr)
		if err != nil {
			return Result{}, err
		}
		if reviewed != "" {
			return r.carry(ctx, req, pr, reviewed)
		}
	}
	inc, err := r.incremental(ctx, req, pr, before)
	if err != nil {
		return Result{}, err
	}
	wt := Worktree(req.Dir, req.Number)
	if err := r.registerWorktree(ctx, req, wt); err != nil {
		return Result{}, err
	}
	if err := r.addWorktree(ctx, req.Dir, wt, pr); err != nil {
		return Result{}, err
	}
	var res Result
	ev, err := r.collect(ctx, req, pr, wt)
	if err == nil {
		res, err = r.run(ctx, req, pr, wt, before, ev, inc)
	}
	if err == nil {
		err = postStatus(ctx, r.forge, req.Repo, pr, res)
	}
	err = errors.Join(err, r.releaseWorktree(ctx, req.Dir, wt), r.recordUsage(ctx, req, res.Usage))
	if err != nil {
		return Result{}, err
	}
	return res, nil
}

func (r *Reviewer) validate(req Request) error {
	switch {
	case req.Project == "" || req.Repo == "" || req.Number <= 0 || req.Dir == "" || req.Head == "":
		return fmt.Errorf("%w: review of project %q repo %q PR %d head %q dir %q; pass all five",
			runtime.ErrInvalidSpec, req.Project, req.Repo, req.Number, req.Head, req.Dir)
	case r.cfg.Skill == "" || r.cfg.Model == "" || r.cfg.Timeout <= 0:
		return fmt.Errorf("%w: review of %q has skill %q, model %q, timeout %s; set review_skill, review_model "+
			"and a positive review_timeout", runtime.ErrInvalidSpec, req.Project, r.cfg.Skill, r.cfg.Model, r.cfg.Timeout)
	}
	if err := validateSkip(req.Project, r.cfg.SkipPaths); err != nil {
		return err
	}
	return validateRender(req.Project, r.cfg.Render)
}

// prReader reads a PR.
type prReader interface {
	PR(ctx context.Context, repo string, number int) (forge.PR, error)
}

// readHead reads the PR and refuses a head fanin cannot pass to git safely.
func readHead(ctx context.Context, f prReader, repo string, number int) (forge.PR, error) {
	pr, err := f.PR(ctx, repo, number)
	if err != nil {
		return forge.PR{}, fmt.Errorf("review: read %s#%d: %w", repo, number, err)
	}
	switch {
	case pr.State != forge.StateOpen:
		return forge.PR{}, fmt.Errorf("%w: %s#%d is %s; only an open PR is reviewed", forge.ErrNotOpen, repo,
			number, pr.State)
	case !shaPattern.MatchString(pr.HeadSHA):
		return forge.PR{}, fmt.Errorf("%w: %s#%d head SHA %q is no hex SHA; re-read the PR", ErrUnreadable,
			repo, number, pr.HeadSHA)
	case pr.HeadBranch == "" || strings.HasPrefix(pr.HeadBranch, "-"):
		return forge.PR{}, fmt.Errorf("%w: %s#%d head branch %q; re-read the PR", ErrUnreadable, repo,
			number, pr.HeadBranch)
	}
	return pr, nil
}

func (r *Reviewer) git(ctx context.Context, dir string, env []string, args ...string) error {
	argv := append([]string{gitProgram, "-C", dir}, args...)
	if _, err := r.runner.Run(ctx, runtime.Cmd{Argv: argv, Env: env, Timeout: runtime.GitLimit(args...)}); err != nil {
		return fmt.Errorf("review: %s: %w", strings.Join(argv, " "), err)
	}
	return nil
}

// run runs the skill and reads its comment, once more with CorrectionNote when there is no comment or it has no
// verdict.
func (r *Reviewer) run(ctx context.Context, req Request, pr forge.PR, wt string, before []forge.Comment,
	ev evidence, inc *earlier) (Result, error) {
	res := Result{HeadSHA: pr.HeadSHA, Files: ev.files, Description: Fingerprint(pr)}
	base := Prompt(r.cfg.Skill, pr) + ev.text
	if inc != nil {
		res.Since, base = inc.head, base+incrementalNote(inc, pr.HeadSHA)
	}
	base += deltaNote(req.Ledger, req.Since, pr.HeadSHA)
	prompt := base
	for try := 1; ; try++ {
		out, err := r.rt.Run(ctx, headless.Spec{
			Model: r.cfg.Model, Prompt: prompt, Dir: wt, AllowedTools: AllowedTools, Timeout: r.cfg.Timeout, Env: lfsEnv,
		})
		if err != nil {
			return res, runError(req, err)
		}
		res.Usage = addUsage(res.Usage, out.Usage)
		after, err := r.forge.Comments(ctx, req.Repo, req.Number)
		if err != nil {
			return res, fmt.Errorf("review: comments of %s#%d after the run: %w", req.Repo, req.Number, err)
		}
		c, ok := changed(before, after)
		if !ok && try == MaxTries {
			return res, fmt.Errorf("%w: %s %d on %s posted or edited no comment in %d tries; check that gh is "+
				"authenticated for the review run", ErrNoComment, r.cfg.Skill, req.Number, req.Repo, try)
		}
		if !ok {
			prompt = base + noCommentCorrection()
			continue
		}
		verdict, text, err := Parse(c.Body)
		if err == nil {
			if pre := Preamble(c.Body); pre != "" {
				slog.WarnContext(ctx, ReviewPreambleDropped, "task_id", req.TaskID, "run_id", req.RunID,
					"pr", req.Number, "dropped", oneLine(pre, TextLimit))
			}
			res.Findings, err = ParseFindings(c.Body)
		}
		if err == nil {
			res.Blockers, err = readBlockers(c.Body, verdict, req.Ledger)
		}
		if err == nil {
			err = uninspected(c.Body, ev.files)
		}
		if err == nil {
			res.Verdict, res.CommentURL, res.Text = verdict, c.URL, oneLine(text, TextLimit)
			return res, nil
		}
		var ue unreadableError
		if try == MaxTries || !errors.As(err, &ue) {
			return res, fmt.Errorf("review of %s#%d after %d tries: %w", req.Repo, req.Number, try, err)
		}
		prompt = base + correction(ue.reason)
	}
}

// changed returns the newest comment that the run posted or edited.
func changed(before, after []forge.Comment) (forge.Comment, bool) {
	seen := make(map[int64]string, len(before))
	for _, c := range before {
		seen[c.ID] = c.Body
	}
	for i := len(after) - 1; i >= 0; i-- {
		if body, ok := seen[after[i].ID]; !ok || body != after[i].Body {
			return after[i], true
		}
	}
	return forge.Comment{}, false
}

func runError(req Request, err error) error {
	var exit *runtime.ExitError
	if errors.As(err, &exit) && strings.Contains(exit.StderrTail, sudoMarker) {
		return fmt.Errorf("%w: review of %s#%d: reviews run without a password; remove the sudo call from the "+
			"review skill or give it a NOPASSWD sudoers line: %w", ErrSudoPassword, req.Repo, req.Number, err)
	}
	return fmt.Errorf("review of %s#%d: %w", req.Repo, req.Number, err)
}

// routineRule keeps a reviewer from asking the owner about a routine choice.
var routineRule = "Ask the owner nothing about a routine choice (design, UI, wording, scope detail, implementation): " +
	"decide it with your own recommendation and state the decision and why in the verdict comment. Only a question where " +
	faninmcp.NonRoutineText() + " is the owner's.\n"

// Prompt is the review run's prompt: the skill with the PR number, then fanin's rules for the run.
func Prompt(skill string, pr forge.PR) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %d\n\n", skill, pr.Number)
	fmt.Fprintf(&b, "fanin rules for this run: review only. The current directory is head %s of branch %s, "+
		"checked out detached.\n", pr.HeadSHA, pr.HeadBranch)
	fmt.Fprintf(&b, "Post the verdict comment as the skill says: first line `## %s`, last line `%s: %s` or `%s: %s`.\n",
		CommentMark, VerdictLabel, Ready, VerdictLabel, NotReady)
	b.WriteString(descriptionNote(pr))
	b.WriteString(findingsInstruction)
	b.WriteString(blockersInstruction)
	b.WriteString("For the skill's sections: skip the fix step (report findings, fix none), do not run make ci, " +
		"skip the CI status and branch freshness sections.\n")
	b.WriteString(routineRule)
	fmt.Fprintf(&b, "Change nothing: no commits, no pushes, no merge of %s into the branch, no CI re-runs, "+
		"no other worktrees.\n", pr.BaseBranch)
	return b.String()
}

// Fingerprint names the title and body of pr, so a later read tells whether the description changed (OC-30).
func Fingerprint(pr forge.PR) string {
	sum := sha256.Sum256([]byte(pr.Title + "\x00" + pr.Body))
	return hex.EncodeToString(sum[:])
}

// descriptionNote gives the run the PR title and body as read now and the class of a blocker that rests on them.
func descriptionNote(pr forge.PR) string {
	return fmt.Sprintf("The PR title and body as of this review (read live; judge these, not an earlier copy):\n"+
		"Title: %s\nBody:\n%s\n"+
		"A blocker that rests only on this title or body text has class `%s`: the worker edits the description, "+
		"the owner is not asked.\n", pr.Title, pr.Body, model.BlockerDescription)
}
