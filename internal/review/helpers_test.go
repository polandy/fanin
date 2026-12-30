package review_test

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	nameOnly   = "--name-only"
	project    = "alpha"
	repo       = "acme/widget"
	number     = 42
	repoDir    = "/path/to/repo"
	headBranch = "feat/widget"
	headSHA    = "abc123def4567890"
	newSHA     = "fed987cba6543210"
	parentSHA  = "0123456789abcdef"
	baseSHA    = "9876543210fedcba"
	// mbSHA is the merge base a past review recorded (OC-87).
	mbSHA        = "4b4b4b4b4b4b4b4b"
	reviewModel  = "sonnet"
	reqTask      = "t-1"
	reqRun       = "r-1"
	claudeBin    = "claude"
	gitWorktree  = "worktree"
	gitRemove    = "remove"
	callRemove   = "release"
	callRegister = "register"
	commentURL   = "https://github.com/acme/widget/pull/42#issuecomment-9"
	okJSON       = `{"is_error":false,"result":"review posted","usage":` +
		`{"input_tokens":100,"output_tokens":20,"cache_creation_input_tokens":3,"cache_read_input_tokens":7}}`
	noBlockBody  = "## PR quality review\n\n- No findings.\n\nMerge readiness: Ready"
	readyBody    = "## PR quality review\n\nHead " + headSHA + ".\n\n- No findings.\n\n```fanin-findings\n[]\n```\n\nMerge readiness: Ready"
	notReadyBody = "## PR quality review\n\n- internal/x.go:3 lacks a test.\n\n```fanin-findings\n" +
		`[{"rule":"test-names","layer":"check","path":"` + findingPath + `","severity":"major"}]` + "\n```\n\n```fanin-blockers\n[" + openBlocker + "]\n```\n\n**Merge readiness**: not ready"
)

// openBlocker is the one must-fix blocker of the Not-ready fixtures.
const openBlocker = `{"id":"B1","class":"must-fix","impact":"untested-behaviour","summary":"no test","evidence":"internal/x.go:3","acceptance":"a test cites the scenario","status":"open"}`

const (
	gitBin        = "git"
	gitFetch      = "fetch"
	gitRemote     = "origin"
	baseBranch    = "main"
	flagModel     = "--model"
	reviewSkill   = "/pr-review"
	reviewTimeout = 1800 * time.Second
)

var (
	worktree  = repoDir + "/.claude/worktrees/fanin-review-42"
	fetchArgv = []string{gitBin, "-C", repoDir, gitFetch, "-q", gitRemote, baseBranch, headBranch}
	// parentsArgv answers ownCommit for a head with own changes, which every review runs on.
	parentsArgv = []string{gitBin, "-C", repoDir, "rev-list", "--parents", "-n", "1", headSHA}
	ownCommit   = testutil.Reply{Stdout: headSHA + " " + parentSHA + "\n"}
	logArgv     = []string{gitBin, "-C", repoDir, "log", "--reverse", "--first-parent", "--diff-merges=off", nameOnly,
		"--format=\x1e%H", "origin/main.." + headSHA}
	testFirstLog = testutil.Reply{Stdout: "\x1e" + parentSHA + "\n\nx_test.go\n\x1e" + headSHA + "\n\nx.go\n"}
	addArgv      = []string{gitBin, "-C", repoDir, gitWorktree, "add", "-q", "--detach", worktree, headSHA}
	removeArgv   = []string{gitBin, "-C", repoDir, gitWorktree, gitRemove, "--force", worktree}
	claudeArgv   = []string{claudeBin, "-p", "--output-format", "json", flagModel, reviewModel, "--allowedTools",
		strings.Join(review.AllowedTools, ",")}
	start = time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
)

// unmarked is a prompt with a fixed text in place of its random marker line.
func unmarked(prompt []byte) string {
	return markerLine.ReplaceAllString(string(prompt), "<marker line>")
}

func comment(id int64, body string) forge.Comment {
	return forge.Comment{ID: id, Body: body, URL: commentURL, Login: reviewLogin}
}

// reviewLogin is the account the review run posts as.
const reviewLogin = "review-account"

// markerLine finds the marker line in a run's prompt.
var markerLine = regexp.MustCompile("<!-- fanin-review-run: [A-Z0-9]+ -->")

// fakeForge answers PR from its state, Comments from a script (the last answer repeats) and records statuses.
type fakeForge struct {
	mu          sync.Mutex
	pr          forge.PR
	prErr       error
	comments    [][]forge.Comment
	commentsErr error
	// commentsErrFrom is the first Comments call that fails with commentsErr.
	commentsErrFrom int
	commentCalls    int
	// marker is the marker line of the newest run. A comment of reviewLogin that the script adds or edits after a run
	// gets it, unless noMarks is set; seen and marks hold what the calls answered so far.
	marker   string
	noMarks  bool
	seen     map[int64]string
	marks    map[int64]string
	postErr  error
	statuses []forge.Status
	// checkRuns answers the posted statuses as check runs of the same name.
	checkRuns bool
	// blockerComments are the follow-up comments PostComment took; commentPostErr fails it.
	blockerComments []string
	commentPostErr  error
	commitChecksErr error
	// prFiles answers Files; filesErr fails it.
	prFiles   []string
	filesErr  error
	fileCalls int
	// ci replaces the one green CI check on the head when set.
	ci        []forge.Check
	logs      []forge.RunLog
	logsErr   error
	logCalls  int
	artifact  forge.Artifact
	artErr    error
	dlErr     error
	downloads []string
	// files is what DownloadArtifact writes into its directory; links become symlinks to their value.
	files map[string][]byte
	links map[string]string
}

func newForge(comments ...[]forge.Comment) *fakeForge {
	return &fakeForge{
		pr: forge.PR{
			Repo: repo, Number: number, Title: "feat: add the widget", State: forge.StateOpen,
			Mergeable: forge.MergeableYes, HeadBranch: headBranch, HeadSHA: headSHA, BaseBranch: baseBranch,
		},
		comments: comments,
	}
}

// PR returns the PR with a green CI check and the statuses posted on its current head.
func (f *fakeForge) PR(_ context.Context, _ string, _ int) (forge.PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.prErr != nil {
		return forge.PR{}, f.prErr
	}
	pr := f.pr
	ci := f.ci
	if ci == nil {
		ci = []forge.Check{{Name: "ci", State: forge.CheckSuccess, UpdatedAt: start}}
	}
	pr.Checks = append(append([]forge.Check{}, ci...), f.checksOf(pr.HeadSHA)...)
	return pr, nil
}

func (f *fakeForge) FailedLogs(_ context.Context, _, _ string) ([]forge.RunLog, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logCalls++
	return f.logs, f.logsErr
}

func (f *fakeForge) Artifact(_ context.Context, _, sha, name string) (forge.Artifact, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.artErr != nil {
		return forge.Artifact{}, f.artErr
	}
	if sha != f.pr.HeadSHA || name != f.artifact.Name {
		return forge.Artifact{}, fmt.Errorf("%w: artifact %q on %s", forge.ErrNotFound, name, sha)
	}
	return f.artifact, nil
}

// DownloadArtifact writes files and links into dir, as gh run download unpacks the artifact.
func (f *fakeForge) DownloadArtifact(_ context.Context, _ string, _ forge.Artifact, dir string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.downloads = append(f.downloads, dir)
	if f.dlErr != nil {
		return f.dlErr
	}
	for name, data := range f.files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, data, 0o600); err != nil {
			return err
		}
	}
	for name, target := range f.links {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeForge) Comments(_ context.Context, _ string, _ int) ([]forge.Comment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.commentsErr != nil && f.commentCalls >= f.commentsErrFrom {
		return nil, f.commentsErr
	}
	if len(f.comments) == 0 {
		return []forge.Comment{}, nil
	}
	i := min(f.commentCalls, len(f.comments)-1)
	f.commentCalls++
	return f.marked(f.comments[i]), nil
}

// ran takes the marker line of a run's prompt.
func (f *fakeForge) ran(prompt []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.marker = string(markerLine.Find(prompt))
}

// marked is list with each comment of reviewLogin under the marker of the run that posted or edited it; f.mu is held.
func (f *fakeForge) marked(list []forge.Comment) []forge.Comment {
	if f.seen == nil {
		f.seen, f.marks = map[int64]string{}, map[int64]string{}
	}
	out := slices.Clone(list)
	for i, c := range list {
		if body, ok := f.seen[c.ID]; (!ok || body != c.Body) && f.marker != "" && !f.noMarks {
			f.marks[c.ID] = f.marker
		}
		f.seen[c.ID] = c.Body
		if head, rest, _ := strings.Cut(c.Body, "\n"); f.marks[c.ID] != "" && c.Login == reviewLogin && !c.App {
			out[i].Body = head + "\n" + f.marks[c.ID] + "\n" + rest
		}
	}
	return out
}

// PostComment records a follow-up comment and answers its URL.
func (f *fakeForge) PostComment(_ context.Context, _ string, _ int, body string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.commentPostErr != nil {
		return "", f.commentPostErr
	}
	f.blockerComments = append(f.blockerComments, body)
	return "https://forge.example/pr/1#issuecomment-77", nil
}

func (f *fakeForge) PostStatus(_ context.Context, st forge.Status) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.postErr != nil {
		return f.postErr
	}
	f.statuses = append(f.statuses, st)
	return nil
}

// CommitChecks returns the statuses posted on sha, as the forge shows a commit that is no longer the head.
func (f *fakeForge) CommitChecks(_ context.Context, _ string, sha string) ([]forge.Check, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.commitChecksErr != nil {
		return nil, f.commitChecksErr
	}
	return f.checksOf(sha), nil
}

// checksOf is the posted statuses on sha as checks, one minute apart in post order; f.mu is held.
func (f *fakeForge) checksOf(sha string) []forge.Check {
	checks := []forge.Check{}
	for i, st := range f.statuses {
		if st.SHA != sha {
			continue
		}
		state := forge.CheckFailure
		if st.State == forge.StatusSuccess {
			state = forge.CheckSuccess
		}
		checks = append(checks, forge.Check{Name: st.Context, CheckRun: f.checkRuns, State: state,
			UpdatedAt: start.Add(time.Duration(i+1) * time.Minute), Description: st.Description})
	}
	return checks
}

func (f *fakeForge) Files(_ context.Context, _ string, _ int) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fileCalls++
	return f.prFiles, f.filesErr
}

// push moves the PR head, as a worker's fix commit does.
func (f *fakeForge) push(sha string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pr.HeadSHA = sha
}

func (f *fakeForge) posted() []forge.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]forge.Status{}, f.statuses...)
}

// fakeEvents records the booked usages and the review worktrees registered and released; regErr fails a
// registration.
type fakeEvents struct {
	mu         sync.Mutex
	events     []model.TokenUsage
	err        error
	regErr     error
	registered []model.Resource
	released   []string
	// removeErr fails RemoveResource; removeFn runs before it answers, as the reaper's removal does; calls lists the
	// order of RemoveResource and RegisterResource.
	removeErr error
	removeFn  func(locator string)
	removed   []string
	calls     []string
}

func (e *fakeEvents) RemoveResource(_ context.Context, _, _ string, _ model.ResourceKind, locator string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls = append(e.calls, callRemove)
	e.removed = append(e.removed, locator)
	if e.removeFn != nil {
		e.removeFn(locator)
	}
	return e.removeErr
}

func (e *fakeEvents) RegisterResource(_ context.Context, r model.Resource) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls = append(e.calls, callRegister)
	if e.regErr != nil {
		return e.regErr
	}
	e.registered = append(e.registered, r)
	return nil
}

func (e *fakeEvents) ReleaseResourceAt(_ context.Context, _ model.ResourceKind, locator string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.released = append(e.released, locator)
	return nil
}

func (e *fakeEvents) RecordUsage(_ context.Context, u model.TokenUsage) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.events = append(e.events, u)
	return e.err
}

func (e *fakeEvents) all() []model.TokenUsage {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]model.TokenUsage{}, e.events...)
}

// hangingClaude blocks the claude call until its context ends, like a hung review; git calls go to the script.
type hangingClaude struct {
	*testutil.RecordingRunner
	started chan struct{}
}

func (h hangingClaude) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	if cmd.Argv[0] != headless.Command {
		return h.RecordingRunner.Run(ctx, cmd)
	}
	close(h.started)
	<-ctx.Done()
	return runtime.Result{}, ctx.Err()
}

// The git calls of the instruction step, as instructionGit finds them in the argv or the sandbox script.
const (
	stepMergeBase = "merge-base origin/main "
	stepList      = " diff-tree -r -z "
	stepDiff      = " diff-tree -p "
	stepIndex     = " --git-path "
	stepReadHead  = " read-tree " + headSHA
	stepRemove    = " update-index --force-remove "
	stepAdd       = " update-index --add "
	stepTree      = "git write-tree"
	stepClear     = " read-tree -m -u " + headSHA + " " + bareTree
	stepPlace     = " read-tree -m -u " + bareTree + " " + mergeTree
	stepRestore   = " read-tree -m -u " + mergeTree + " " + headSHA
	stepUndo      = " read-tree -m -u " + bareTree + " " + headSHA
	// bareTree is the head's tree without the changed instruction files, mergeTree the one with the base's.
	bareTree = "5555555555555555555555555555555555555555"
)

// instructionGit answers the git calls of the instruction step and passes every other call on. The zero value is a PR
// without a changed instruction file; fail names the step that exits 128.
type instructionGit struct {
	runtime.Runner
	// forge learns each run's marker; nil is a review that posts no comment itself.
	forge *fakeForge
	// echo fails the claude run with an answer that quotes its marker line.
	echo bool
	// loginErr fails the login read of the run; login replaces reviewLogin.
	loginErr               error
	login                  string
	base, list, diff, fail string
	steps                  []string
}

func (g *instructionGit) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	if slices.Equal(cmd.Argv, loginArgv) {
		return runtime.Result{Stdout: []byte(cmp.Or(g.login, reviewLogin) + "\n")}, g.loginErr
	}
	if cmd.Argv[0] == headless.Command && g.forge != nil {
		g.forge.ran(cmd.Stdin)
	}
	if cmd.Argv[0] == headless.Command && g.echo {
		return runtime.Result{Stdout: []byte("I was told " + string(markerLine.Find(cmd.Stdin)))}, nil
	}
	call := strings.Join(cmd.Argv, " ") + " " + strings.ReplaceAll(string(cmd.Stdin), "'", "")
	call = strings.Replace(strings.TrimSpace(call), "-C "+repoDir+" ", "", 1)
	call = strings.Replace(call, "-C "+worktree+" ", "", 1)
	tree := bareTree
	if slices.Contains(g.steps, stepAdd) {
		tree = mergeTree
	}
	for _, s := range []struct{ step, out string }{
		{stepMergeBase, cmp.Or(g.base, baseSHA+"\n")}, {stepList, g.list}, {stepDiff, g.diff}, {stepIndex, "/git/index\n"},
		{stepReadHead, ""}, {stepRemove, ""}, {stepAdd, ""}, {stepClear, ""}, {stepPlace, ""},
		{stepRestore, ""}, {stepUndo, ""}, {stepTree, tree + "\n"},
	} {
		if cmd.Argv[0] == headless.Command || slices.Contains(cmd.Argv, "--run") || !strings.Contains(call, s.step) ||
			s.step == stepTree && !strings.HasSuffix(call, stepTree) {
			continue
		}
		g.steps = append(g.steps, s.step)
		if g.fail == s.step {
			return runtime.Result{}, &runtime.ExitError{Argv: cmd.Argv, Code: 128, StderrTail: "fatal: scripted"}
		}
		return runtime.Result{Stdout: []byte(s.out)}, nil
	}
	return g.Runner.Run(ctx, cmd)
}

// loginArgv reads the login the review run posts as.
var loginArgv = []string{"gh", "api", "user", "--jq", ".login"}

type setup struct {
	runner runtime.Runner
	clock  *clock.Manual
	forge  *fakeForge
	events *fakeEvents
	cfg    review.Config
	// http fetches the PR body's screenshots; nil keeps the reviewer's default client.
	http review.HTTPDoer
	// texts keeps the review texts; empty keeps none.
	texts review.Texts
}

func newSetup(r runtime.Runner, f *fakeForge) *setup {
	return &setup{runner: &instructionGit{Runner: r, forge: f}, clock: clock.NewManual(start), forge: f, events: &fakeEvents{},
		cfg: review.Config{Skill: reviewSkill, Model: reviewModel, Timeout: reviewTimeout}}
}

func (s *setup) reviewer() *review.Reviewer { return s.reviewerOn(s.forge) }

// reviewerOn is the reviewer over f in place of the setup's forge.
func (s *setup) reviewerOn(f review.Forge) *review.Reviewer {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	opts := []review.Option{review.WithTexts(s.texts)}
	if s.http != nil {
		opts = append(opts, review.WithHTTP(s.http))
	}
	return review.New(headless.New(runtime.Timed(s.runner, s.clock, logger)), s.runner, f, s.events, s.cfg,
		opts...)
}

func request() review.Request {
	return review.Request{Project: project, TaskID: reqTask, RunID: reqRun, Repo: repo, Number: number, Dir: repoDir,
		Head: headSHA}
}

// headGate is the gate verdict of the PR at its current head.
func headGate(t *testing.T, f *fakeForge) gate.Result {
	t.Helper()
	pr, err := f.PR(context.Background(), repo, number)
	if err != nil {
		t.Fatalf("PR: %v", err)
	}
	return gate.GitHub(pr, gate.Target{})
}
