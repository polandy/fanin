// Package review posts a headless review's verdict as the fanin/review status on the PR head (concept D5).
package review

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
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
	DescriptionReady    = "ready: verdict of the review run's own answer"
	DescriptionNotReady = "not ready: see the review comment"
	// DescriptionNotReadyPrefix leads a description that names fanind's own blocker.
	DescriptionNotReadyPrefix = "not ready: "
	// DescriptionLimit is the most characters a forge keeps of a status description.
	DescriptionLimit = 140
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
	// ErrNotSettled is a head that moved since the gate read it; no review runs.
	ErrNotSettled = errors.New("review: the head's checks are not settled")
	// ErrSudoPassword is a run that stopped at a sudo password prompt.
	ErrSudoPassword = errors.New("review: the run asked for a sudo password")
)

var shaPattern = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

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
	// VerifySkill is the project's verify_run skill; "" (no verify_run) turns the feature map check off (VF-41).
	VerifySkill string
	// ScreenshotHosts is review_screenshot_hosts, the allow-list of the PR body's screenshots; empty means
	// DefaultScreenshotHosts (SCENARIOS OC-51).
	ScreenshotHosts []string
	// ScreenshotCheck is review_screenshot_check: a check green on the head proves the PR body's image URLs (OC-53).
	ScreenshotCheck string
	// GuardPaths are quality.guard_paths; a new part that touches one gets a whole review (SCENARIOS OC-87).
	GuardPaths []string
	// OwnerPathsFile is gate.owner_paths_file, read from the base; a new part on a path it names gets a whole review.
	OwnerPathsFile string
}

// PastReview is one posted review of the task, as its review_result recorded it.
type PastReview struct {
	Head string
	Kind model.ReviewKind
	// Decisions is the DecisionsKey of the PR body at the review; empty when none was recorded. Only a review that
	// ran sets the baseline the next new-part review compares with.
	Decisions string
	// Base is the PR's base branch at the review; empty when none was recorded.
	Base string
	// MergeBase is the merge base of the head with the base at the review; empty when none was recorded.
	MergeBase string
	// Earlier is the head a fix-diff, new-part or carried review built on; a carry stands on it.
	Earlier string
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
	// History are the task's posted reviews, oldest first; they decide whether a new part may be reviewed alone.
	History []PastReview
	// Dir is the project's clone; the review's worktree goes below it.
	Dir string
	// TempDir is the run's temp directory, the review process's TMPDIR; empty inherits fanind's.
	TempDir string
	// Claim is the worker's last fanin_report, which the prompt marks as unverified; nil is none.
	Claim *model.Result
	// Ledger is the PR's blocker ledger from earlier rounds; a request with one is a delta review.
	Ledger []model.Blocker
	// Round is the number of this review among the PR's posted reviews, 1 for the first; 0 is unknown.
	Round int
	// Waivers are the owner's answered questions of the task; the review does not report what they waived as a blocker.
	Waivers []Waiver
	// Decisions are the questions the task's runs decided with fanin_decide, not overturned or void (SCENARIOS OC-68).
	Decisions []string
	// Scope is what the review judges files outside an advisory allowed_paths by; the zero value adds nothing.
	Scope     OutsideScope
	Stopped   gate.StoppedHeads // the CI fanind stopped itself, read as pending (SCENARIOS GH-123)
	KnownKeys []RuleKey         // the rule keys a finding should reuse (SCENARIOS LR-21)
	// full is set when no finished review of Since is kept, or a whole reading follows a skip or a carry: this one
	// covers the whole PR as a first one does (SCENARIOS OC-85).
	full bool
	// ownScope is set when the reading names what the run reads: the new part (OC-86) or the whole PR (OC-87).
	ownScope bool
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
	// Since is the earlier head a fix-diff or new-part review reviewed the diff from; empty for a whole review.
	Since string
	// Kind is what the review read (SCENARIOS OC-88).
	Kind model.ReviewKind
	// Fallback says why a review after a ready one read the whole PR; empty otherwise.
	Fallback string
	// Decisions is the DecisionsKey of the PR body the review saw.
	Decisions string
	// Base is the PR's base branch the review saw.
	Base string
	// MergeBase is the merge base of the head with the base the review read the PR from; empty for a run-less review.
	MergeBase string
	// Text is the canonical review on one line, cut to TextLimit characters.
	Text string
	// Findings are the findings of the comment's FindingsFence block; nil for a carried or skipped review.
	Findings []model.Finding
	// Blockers are the blockers of the comment's BlockersFence block; nil for a carried or skipped review.
	Blockers []model.Blocker
	Usage    headless.Usage
	// Description is the Fingerprint of the PR title and body the review saw.
	Description string
	// Facts are the verdicts fanind computed for the prompt and stated as facts; none for a run-less review.
	Facts []model.Fact
	// Files are the render files and fetched screenshots the review was given and named as inspected.
	Files []File
	// Screenshots are the image URLs of the PR body's screenshots section and what their fetch gave (OC-51).
	Screenshots []Screenshot
	// Own are the blockers fanind raised itself on the comment (OC-52, VF-67); OwnMissing the decisions they name.
	Own        []model.Blocker
	OwnMissing []string
	// Held is set when the review did not finish and only a not ready answer it read stands: it is no round and no later
	// review builds on it (SCENARIOS OC-85).
	Held bool
	// StatusText is the blocker summary the status describes instead of DescriptionNotReady.
	StatusText string
	// BlockerURL is the follow-up comment that carries the blocker; empty when it could not be posted.
	BlockerURL string
}

// Reviewer runs reviews through a headless runtime and git through a runtime.Runner.
type Reviewer struct {
	rt     *headless.Runtime
	runner runtime.Runner
	forge  Forge
	events Events
	cfg    Config
	http   HTTPDoer
	clock  clock.Clock
	texts  Texts
}

// New returns a Reviewer; Review checks cfg.
func New(rt *headless.Runtime, runner runtime.Runner, f Forge, ev Events, cfg Config, opts ...Option) *Reviewer {
	r := &Reviewer{rt: rt, runner: runner, forge: f, events: ev, cfg: cfg, http: NewScreenshotClient()}
	for _, o := range opts {
		o(r)
	}
	return r
}

// Worktree is the path of the detached worktree a review of PR number runs in.
func Worktree(dir string, number int) string {
	return filepath.Join(dir, worktreeDir, worktreePrefix+strconv.Itoa(number))
}

// Review reviews the PR head in a detached worktree and posts the verdict on that head; a PR of low-risk paths only
// is ready and a head that only merges the base into a ready head carries that review, both without a run; a fix
// in the files of a not-ready review is reviewed on its diff since, and a head after a ready review on its new part
// unless a fallback reads the whole PR. An error posts nothing; a run that fails while a not ready answer stands is
// not ready and no error (SCENARIOS OC-85).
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
	if err := r.fetch(ctx, req.Dir, pr); err != nil {
		return Result{}, err
	}
	if len(r.cfg.Render) == 0 {
		reviewed, merged, err := r.carriedReview(ctx, req, pr)
		if err != nil {
			return Result{}, err
		}
		if reviewed != "" {
			return r.carry(ctx, req, pr, reviewed, merged)
		}
	}
	rd, err := r.reading(ctx, req, pr)
	if err != nil {
		return Result{}, err
	}
	req, rd = r.scope(req, pr.HeadSHA, rd)
	wt := Worktree(req.Dir, req.Number)
	if err := r.registerWorktree(ctx, req, wt); err != nil {
		return Result{}, err
	}
	if err := r.addWorktree(ctx, req.Dir, wt, pr); err != nil {
		return Result{}, err
	}
	var res Result
	ev, err := r.prepare(ctx, req, pr, wt)
	if err == nil {
		res, err = r.run(ctx, req, pr, wt, before, ev, rd)
	}
	if err == nil {
		err = r.post(ctx, req, pr, &res)
	}
	err = errors.Join(err, r.releaseWorktree(ctx, req.Dir, wt), r.recordUsage(ctx, req, rd.kind, res.Usage))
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
	if err := validateScreenshotHosts(req.Project, r.cfg.ScreenshotHosts); err != nil {
		return err
	}
	return validateRender(req.Project, r.cfg.Render)
}

func (r *Reviewer) git(ctx context.Context, dir string, env []string, args ...string) error {
	argv := append([]string{gitProgram, "-C", dir}, args...)
	if _, err := r.runner.Run(ctx, runtime.Cmd{Argv: argv, Env: env, Timeout: runtime.GitLimit(args...)}); err != nil {
		return fmt.Errorf("review: %s: %w", strings.Join(argv, " "), err)
	}
	return nil
}
