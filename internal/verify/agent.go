package verify

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/skills"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/verify/featuremap"
)

const (
	gitProgram     = "git"
	killProgram    = "kill"
	killSignal     = "-TERM"
	remote         = "origin"
	worktreeDir    = ".claude/worktrees"
	worktreePrefix = "fanin-verify-"
	skillsDir      = ".claude/skills"
	featuresDir    = "features"
	helpersDir     = "helpers"
	lockPrefix     = "verify:"
	holderPrefix   = "verify-"
	sudoMarker     = "a password is required"
	// LFSSkipEnv keeps LFS files as pointers: the run drives the app, it does not need binaries.
	LFSSkipEnv = "GIT_LFS_SKIP_SMUDGE=1"
	// LockGrace is added to the run's timeout for the lease of the project lock: git, provisioning and posting.
	LockGrace = 10 * time.Minute
)

// PhaseVerify is the token usage phase of a verify run.
const PhaseVerify model.Phase = "verify"

// The descriptions of the fanin/verify status. They are generic: the findings stay in fanin's evidence.
const (
	DescriptionPass       = "pass"
	DescriptionFail       = "fail: see evidence in fanin"
	DescriptionDocsOnly   = "docs only"
	DescriptionBootstrap  = "bootstrap"
	reasonTimeoutTemplate = "the run was killed after %s without ending"
)

// The sentinels of a verify run that gives no verdict; match them with errors.Is.
var (
	// ErrUnreadable is a PR head, verdict file or evidence manifest fanin cannot read a verdict from.
	ErrUnreadable = errors.New("verify: unreadable verify run")
	// ErrHeadMoved is a PR whose head is no longer the one asked for; no run starts.
	ErrHeadMoved = errors.New("verify: the PR head moved")
	// ErrRunBusy is a project another verify run holds the lock of.
	ErrRunBusy = errors.New("verify: another verify run holds the project")
	// ErrStale is an evidence directory that already holds a verdict or manifest; a run starts on a fresh one.
	ErrStale = errors.New("verify: evidence directory is not fresh")
	// ErrSudoPassword is a run that stopped at a sudo password prompt.
	ErrSudoPassword = errors.New("verify: the run asked for a sudo password")
	// ErrBadPID is a line of pids.txt that is no PID fanin may signal.
	ErrBadPID = errors.New("verify: bad PID reported")
)

var shaPattern = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

// Forge is what a verify run reads from and posts to the forge.
type Forge interface {
	PR(ctx context.Context, repo string, number int) (forge.PR, error)
	Files(ctx context.Context, repo string, number int) ([]string, error)
	PostStatus(ctx context.Context, st forge.Status) error
}

// Events records what a verify run cost and the run itself.
type Events interface {
	RecordUsage(ctx context.Context, u model.TokenUsage) error
	RecordVerifyRun(ctx context.Context, r model.VerifyRun) error
}

// Locks is the store's project lock.
type Locks interface {
	AcquireLock(ctx context.Context, req store.LockRequest) error
	ReleaseLock(ctx context.Context, project, holder string) error
}

// Config is the project's verify_run settings; all three are required.
type Config struct {
	Skill   string
	Model   string
	Timeout time.Duration
}

// Request is the verify run of one PR head of one project.
type Request struct {
	Project string
	TaskID  model.TaskID
	RunID   model.RunID
	Repo    string
	Number  int
	// Head is the head to verify; the run starts only while it is the PR's head.
	Head string
	// Dir is the project's clone; the worktree goes below it.
	Dir string
	// Evidence is runs/<run>/evidence/, which the run writes and fanin never deletes.
	Evidence string
	// EvidenceURL is where fanin serves the evidence; the status links to it. Empty is no link.
	EvidenceURL string
}

// Result is a run's outcome.
type Result struct {
	HeadSHA string
	// Mode is Run for a driven run, Skip or Exempt for a head that got a status without one.
	Mode    featuremap.Mode
	Verdict Verdict
	Reasons []string
	// Features are the features the run was given.
	Features []string
	// FormalAreas are the formal areas the run was given.
	FormalAreas []string
	formal      []formalArea
	// FeatureResults are the per-feature results the run reported, if any; BaseSHA is the base head it fetched.
	FeatureResults []model.FeatureResult
	BaseSHA        string
	Files          []EvidenceFile
	Usage          headless.Usage
}

// Verifier runs verify agents through a headless runtime and git through a runtime.Runner.
type Verifier struct {
	rt     *headless.Runtime
	runner runtime.Runner
	forge  Forge
	events Events
	locks  Locks
	cfg    Config
	formal *FormalDeps
}

// NewVerifier returns a Verifier; Verify checks cfg.
func NewVerifier(rt *headless.Runtime, runner runtime.Runner, f Forge, ev Events, l Locks, cfg Config) *Verifier {
	return &Verifier{rt: rt, runner: runner, forge: f, events: ev, locks: l, cfg: cfg}
}

// Worktree is the path of the detached worktree a verify run of PR number runs in.
func Worktree(dir string, number int) string {
	return filepath.Join(dir, worktreeDir, worktreePrefix+strconv.Itoa(number))
}

// Verify runs the project's verify skill against the PR head in a detached worktree and posts fanin/verify on that
// head: success for pass, failure for fail or a timeout, nothing for skill_broken. A docs-only or skill-only diff
// gets a success without a run. An unreadable verdict or manifest is an error that posts nothing. The worktree goes
// on every exit path; evidence is never deleted.
func (v *Verifier) Verify(ctx context.Context, req Request) (Result, error) {
	if err := v.validate(req); err != nil {
		return Result{}, err
	}
	pr, err := v.readHead(ctx, req)
	if err != nil {
		return Result{}, err
	}
	holder := holderPrefix + string(req.RunID)
	lock := store.LockRequest{Project: lockPrefix + req.Project, Holder: holder, Lease: v.cfg.Timeout + v.formalTimeout() + LockGrace}
	if err := v.locks.AcquireLock(ctx, lock); err != nil {
		if errors.Is(err, store.ErrLockHeld) {
			return Result{}, fmt.Errorf("%w: project %q: %w; verify again once it ends", ErrRunBusy, req.Project, err)
		}
		return Result{}, fmt.Errorf("verify: lock project %q: %w", req.Project, err)
	}
	res, err := v.inWorktree(ctx, req, pr)
	err = errors.Join(err, v.recordUsage(ctx, req, res.Usage))
	if rerr := v.locks.ReleaseLock(context.WithoutCancel(ctx), lock.Project, holder); rerr != nil {
		err = errors.Join(err, fmt.Errorf("verify: release lock of project %q: %w", req.Project, rerr))
	}
	if err != nil {
		return Result{}, err
	}
	return res, nil
}

func (v *Verifier) validate(req Request) error {
	switch {
	case req.Project == "" || req.RunID == "" || req.Repo == "" || req.Number <= 0 || req.Dir == "" || req.Head == "" ||
		req.Evidence == "":
		return fmt.Errorf("%w: verify of project %q run %q repo %q PR %d head %q dir %q evidence %q; pass all",
			runtime.ErrInvalidSpec, req.Project, req.RunID, req.Repo, req.Number, req.Head, req.Dir, req.Evidence)
	case v.cfg.Skill == "" || v.cfg.Model == "" || v.cfg.Timeout <= 0:
		return fmt.Errorf("%w: verify of %q has skill %q, model %q, timeout %s; set verify_run.skill, a model "+
			"and a positive verify_run.timeout", runtime.ErrInvalidSpec, req.Project, v.cfg.Skill, v.cfg.Model, v.cfg.Timeout)
	}
	return nil
}

// readHead reads the PR and refuses a head fanin cannot pass to git safely or that is not the requested one.
func (v *Verifier) readHead(ctx context.Context, req Request) (forge.PR, error) {
	pr, err := v.forge.PR(ctx, req.Repo, req.Number)
	if err != nil {
		return forge.PR{}, fmt.Errorf("verify: read %s#%d: %w", req.Repo, req.Number, err)
	}
	switch {
	case pr.State != forge.StateOpen:
		return forge.PR{}, fmt.Errorf("%w: %s#%d is %s; only an open PR is verified", forge.ErrNotOpen, req.Repo,
			req.Number, pr.State)
	case !shaPattern.MatchString(pr.HeadSHA):
		return forge.PR{}, fmt.Errorf("%w: %s#%d head SHA %q is no hex SHA; re-read the PR", ErrUnreadable, req.Repo,
			req.Number, pr.HeadSHA)
	case pr.HeadBranch == "" || strings.HasPrefix(pr.HeadBranch, "-"):
		return forge.PR{}, fmt.Errorf("%w: %s#%d head branch %q; re-read the PR", ErrUnreadable, req.Repo,
			req.Number, pr.HeadBranch)
	case pr.HeadSHA != req.Head:
		return forge.PR{}, fmt.Errorf("%w: %s#%d is at %s, not %s; verify the new head", ErrHeadMoved, req.Repo,
			req.Number, pr.HeadSHA, req.Head)
	}
	return pr, nil
}

// inWorktree fetches, checks the head out detached, drives it and removes the worktree on every exit.
func (v *Verifier) inWorktree(ctx context.Context, req Request, pr forge.PR) (Result, error) {
	if err := v.git(ctx, req.Dir, nil, "fetch", "-q", remote, pr.HeadBranch, pr.BaseBranch); err != nil {
		return Result{}, err
	}
	base, err := v.baseSHA(ctx, req.Dir, pr.BaseBranch)
	if err != nil {
		return Result{}, err
	}
	wt := Worktree(req.Dir, req.Number)
	if err := v.git(ctx, req.Dir, []string{LFSSkipEnv}, "worktree", "add", "-q", "--detach", wt, pr.HeadSHA); err != nil {
		return Result{}, fmt.Errorf("%w; a stale worktree goes with git -C %s worktree remove --force %s", err, req.Dir, wt)
	}
	res, err := v.drive(ctx, req, pr, wt, base)
	// Removal runs even when ctx is cancelled, so a shutdown leaves no worktree behind.
	return res, errors.Join(err, v.removeTree(context.WithoutCancel(ctx), req.Dir, wt))
}

func (v *Verifier) git(ctx context.Context, dir string, env []string, args ...string) error {
	argv := append([]string{gitProgram, "-C", dir}, args...)
	if _, err := v.runner.Run(ctx, runtime.Cmd{Argv: argv, Env: env, Timeout: runtime.GitLimit(args...)}); err != nil {
		return fmt.Errorf("verify: %s: %w", strings.Join(argv, " "), err)
	}
	return nil
}

// drive provisions the skill, selects the features and either posts a no-run success or runs the agent.
func (v *Verifier) drive(ctx context.Context, req Request, pr forge.PR, wt, base string) (Result, error) {
	res := Result{HeadSHA: pr.HeadSHA, BaseSHA: base}
	if _, err := skills.Provision(wt, skills.CreateVerify); err != nil {
		return res, err
	}
	dir := filepath.Join(skillsDir, v.cfg.Skill, featuresDir)
	feats, err := featuremap.Load(os.DirFS(filepath.Join(wt, dir)), dir)
	if err != nil {
		return res, fmt.Errorf("verify: feature map of skill %q: %w", v.cfg.Skill, err)
	}
	files, err := v.forge.Files(ctx, req.Repo, req.Number)
	if err != nil {
		return res, fmt.Errorf("verify: files of %s#%d: %w", req.Repo, req.Number, err)
	}
	sel := featuremap.Select(files, feats)
	res.Mode, res.Verdict = sel.Mode, VerdictPass
	switch sel.Mode {
	case featuremap.Skip:
		return res, v.finish(ctx, req, pr, res, "", forge.StatusSuccess, DescriptionDocsOnly)
	case featuremap.Exempt:
		return res, v.finish(ctx, req, pr, res, "", forge.StatusSuccess, DescriptionBootstrap)
	}
	for _, f := range sel.Features {
		res.Features = append(res.Features, f.Name)
	}
	if res.formal, err = v.selectFormal(ctx, req, pr, files); err != nil {
		return res, err
	}
	for _, a := range res.formal {
		res.FormalAreas = append(res.FormalAreas, a.name)
	}
	return v.agent(ctx, req, pr, wt, res)
}

// agent runs claude on the head and posts the verdict it left. Whatever happens, it kills the process groups the
// run reported.
func (v *Verifier) agent(ctx context.Context, req Request, pr forge.PR, wt string, res Result) (_ Result, err error) {
	for _, name := range []string{VerdictFile, ManifestFile} {
		if _, serr := os.Stat(filepath.Join(req.Evidence, name)); serr == nil {
			return res, fmt.Errorf("%w: %s holds a %s already; give each run its own directory", ErrStale, req.Evidence, name)
		}
	}
	if err := os.MkdirAll(req.Evidence, 0o755); err != nil {
		return res, fmt.Errorf("verify: evidence dir %s: %w; make it writable", req.Evidence, err)
	}
	defer func() { err = errors.Join(err, v.cleanup(ctx, req.Evidence)) }()
	var refused []string
	var usage headless.Usage
	for {
		res, mistakes, err := v.attempt(ctx, req, pr, wt, res, refused)
		usage = addUsage(usage, res.Usage)
		res.Usage = usage
		if len(mistakes) == 0 || len(refused) > 0 {
			return res, err
		}
		// The first refusal of a call outside fanin's rules is the run's mistake: run again once, naming it.
		refused = mistakes
		for _, name := range []string{VerdictFile, ManifestFile} {
			if rerr := os.Remove(filepath.Join(req.Evidence, name)); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
				return res, fmt.Errorf("verify: clear %s before the retry: %w", name, rerr)
			}
		}
	}
}

// attempt is one claude run and the verdict it left. mistakes are the calls the run made outside the rules and were
// refused, set only when the run ended without a verdict for that reason and no error is raised yet.
func (v *Verifier) attempt(ctx context.Context, req Request, pr forge.PR, wt string, res Result, refused []string) (_ Result, mistakes []string, err error) {
	out, err := v.rt.Run(ctx, headless.Spec{Model: v.cfg.Model, Prompt: v.prompt(req, pr, wt, res, refused), Dir: wt,
		AllowedTools: Tools(v.cfg.Skill, wt), DisallowedTools: DeniedTools, AddDirs: []string{req.Evidence, skills.Dir(wt)},
		PermissionMode: headless.PermissionAcceptEdits, Timeout: v.runTimeout(res),
		Env: []string{LFSSkipEnv, EvidenceEnv + "=" + req.Evidence}})
	switch {
	case errors.Is(err, headless.ErrTimeout):
		res.Verdict = VerdictFail
		res.Reasons = []string{v.timeoutReason(res)}
		return res, nil, v.finish(ctx, req, pr, res, req.Evidence, forge.StatusFailure, DescriptionFail)
	case err != nil:
		return res, nil, runError(req, err)
	}
	res.Usage = out.Usage
	d, err := readVerdict(req.Evidence, res.Features)
	if denied := deniedCalls(out, d.Reasons); denied != "" && (err != nil || d.Verdict == VerdictSkillBroken) {
		if calls := runMistakes(out, v.cfg.Skill, wt); len(calls) > 0 && len(refused) == 0 {
			return res, calls, nil
		}
		return res, nil, permissionError(req, denied, err)
	}
	if err != nil {
		return res, nil, err
	}
	if res.Files, err = readManifest(slog.Default().With("project", req.Repo), req.Evidence, pr.HeadSHA, res.Features, d.Verdict); err != nil {
		return res, nil, err
	}
	res.Verdict, res.Reasons, res.FeatureResults = d.Verdict, d.Reasons, d.Features
	failDesc := DescriptionFail
	if len(res.formal) > 0 && d.Verdict != VerdictSkillBroken {
		var desc string
		if res, desc, err = v.applyFormal(ctx, req, pr, res, d.Formal); err != nil {
			return res, nil, err
		}
		if desc != "" && d.Verdict != VerdictFail {
			failDesc = truncate(desc)
		}
	}
	switch res.Verdict {
	case VerdictPass:
		return res, nil, v.finish(ctx, req, pr, res, req.Evidence, forge.StatusSuccess, DescriptionPass)
	case VerdictFail:
		return res, nil, v.finish(ctx, req, pr, res, req.Evidence, forge.StatusFailure, failDesc)
	}
	return res, nil, v.record(ctx, req, pr, res, req.Evidence)
}

func runError(req Request, err error) error {
	if strings.Contains(err.Error(), approvalMarker) {
		return permissionError(req, err.Error(), nil)
	}
	var exit *runtime.ExitError
	if errors.As(err, &exit) && strings.Contains(exit.StderrTail, sudoMarker) {
		return fmt.Errorf("%w: verify of %s#%d: verify runs have no password; remove the sudo call from the verify "+
			"skill: %w", ErrSudoPassword, req.Repo, req.Number, err)
	}
	return fmt.Errorf("verify of %s#%d: %w", req.Repo, req.Number, err)
}

// post sets fanin/verify on the head; the text goes through the redaction filter.
func (v *Verifier) post(ctx context.Context, req Request, pr forge.PR, state forge.StatusState, desc string) error {
	st := forge.Status{Repo: req.Repo, SHA: pr.HeadSHA, Context: gate.VerifyContext, State: state,
		Description: forge.DefaultScrubber().Scrub(forge.Redact(desc)), TargetURL: req.EvidenceURL}
	if err := v.forge.PostStatus(ctx, st); err != nil {
		return fmt.Errorf("verify: post %s on %s#%d: %w", gate.VerifyContext, req.Repo, req.Number, err)
	}
	return nil
}

// cleanup kills the process group of each PID the run reported in pids.txt, nothing else, and keeps the evidence.
// A group that is already gone (kill exits non-zero) is fine.
func (v *Verifier) cleanup(ctx context.Context, evidence string) error {
	pids, err := readPids(evidence, os.Getpid())
	ctx = context.WithoutCancel(ctx)
	for _, pid := range pids {
		_, kerr := v.runner.Run(ctx, runtime.Cmd{Argv: []string{killProgram, killSignal, "--", "-" + strconv.Itoa(pid)},
			Timeout: runtime.GitTimeout})
		var exit *runtime.ExitError
		if kerr != nil && !errors.As(kerr, &exit) {
			err = errors.Join(err, fmt.Errorf("verify: kill process group %d: %w", pid, kerr))
		}
	}
	return err
}

// recordUsage books the run's tokens in the ledger as counts only. A run whose answer had no usage reading is
// booked as a missing reading.
func (v *Verifier) recordUsage(ctx context.Context, req Request, u headless.Usage) error {
	if u.Total() == 0 && !u.Missing {
		return nil
	}
	rec := model.TokenUsage{Project: req.Project, TaskID: req.TaskID, RunID: req.RunID, Model: v.cfg.Model,
		Phase: PhaseVerify, Label: fmt.Sprintf("verify of %s#%d", req.Repo, req.Number),
		TokenCount: model.TokenCount{Input: int64(u.Input), CacheCreation: int64(u.CacheCreation),
			CacheRead: int64(u.CacheRead), Output: int64(u.Output)}}
	if u.Missing {
		rec.Missing = 1
	}
	if err := v.events.RecordUsage(context.WithoutCancel(ctx), rec); err != nil {
		return fmt.Errorf("verify: record the usage of %s#%d: %w", req.Repo, req.Number, err)
	}
	return nil
}

// runTimeout is the bound of the agent run: verify_run.timeout, plus formal_verify.timeout when areas are selected.
func (v *Verifier) runTimeout(res Result) time.Duration {
	if len(res.formal) > 0 {
		return v.cfg.Timeout + v.formalTimeout()
	}
	return v.cfg.Timeout
}

func (v *Verifier) timeoutReason(res Result) string {
	if len(res.formal) == 0 {
		return fmt.Sprintf(reasonTimeoutTemplate, v.cfg.Timeout)
	}
	return fmt.Sprintf("the run was killed after %s (verify_run.timeout %s plus formal_verify.timeout %s) without ending",
		v.runTimeout(res), v.cfg.Timeout, v.formalTimeout())
}
