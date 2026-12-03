package verify_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/headless"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/verify"
	"github.com/polandy/fanin/internal/verify/featuremap"
)

const (
	vProject = "alpha"
	vRepo    = "acme/widget"
	vNumber  = 42
	vHead    = "abc123def4567890"
	vBranch  = "feat/widget"
	vSkill   = "verify-web"
	vModel   = "opus"
	vRun     = model.RunID("r-9")
	vTimeout = 30 * time.Minute
	vOKJSON  = `{"is_error":false,"result":"done","usage":` +
		`{"input_tokens":100,"output_tokens":20,"cache_creation_input_tokens":3,"cache_read_input_tokens":7}}`
	vFeatureFile = "---\nname: login\npaths: [\"web/**\"]\n---\nLog in.\n"
)

var errForge = errors.New("forge down")

// fakeRunner answers git and kill with success unless failed, and runs hooks for claude and worktree add.
type fakeRunner struct {
	t     *testing.T
	dir   string
	mu    sync.Mutex
	calls []runtime.Cmd
	// failOn maps a git subcommand or program ("kill", "fetch") to its error.
	failOn map[string]error
	claude func(cmd runtime.Cmd) (runtime.Result, error)
	// removeCtxErr is ctx.Err() seen by the worktree remove call.
	removeCtxErr error
}

func (f *fakeRunner) Run(ctx context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	f.mu.Lock()
	f.calls = append(f.calls, cmd)
	f.mu.Unlock()
	key := cmd.Argv[0]
	if key == "git" {
		key = cmd.Argv[3]
	}
	if err := f.failOn[key]; err != nil {
		return runtime.Result{}, err
	}
	switch {
	case cmd.Argv[0] == "claude":
		return f.claude(cmd)
	case key == "rev-parse":
		return runtime.Result{Stdout: []byte(filepath.Join(f.dir, "exclude") + "\n")}, nil
	case key == "worktree" && cmd.Argv[4] == "add":
		wt := cmd.Argv[len(cmd.Argv)-2]
		feat := filepath.Join(wt, ".claude", "skills", vSkill, "features")
		if err := os.MkdirAll(feat, 0o755); err != nil {
			f.t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(feat, "login.md"), []byte(vFeatureFile), 0o600); err != nil {
			f.t.Fatal(err)
		}
	case key == "worktree" && cmd.Argv[4] == "remove":
		f.removeCtxErr = ctx.Err()
		if err := os.RemoveAll(cmd.Argv[len(cmd.Argv)-1]); err != nil {
			f.t.Fatal(err)
		}
	}
	return runtime.Result{}, nil
}

func (f *fakeRunner) argvs() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out [][]string
	for _, c := range f.calls {
		out = append(out, c.Argv)
	}
	return out
}

func (f *fakeRunner) has(prefix ...string) bool {
	return slices.ContainsFunc(f.argvs(), func(a []string) bool {
		return len(a) >= len(prefix) && slices.Equal(a[:len(prefix)], prefix)
	})
}

type vForge struct {
	pr       forge.PR
	prErr    error
	files    []string
	filesErr error
	postErr  error
	statuses []forge.Status
}

func (f *vForge) PR(context.Context, string, int) (forge.PR, error) { return f.pr, f.prErr }
func (f *vForge) Files(context.Context, string, int) ([]string, error) {
	return f.files, f.filesErr
}
func (f *vForge) PostStatus(_ context.Context, st forge.Status) error {
	if f.postErr != nil {
		return f.postErr
	}
	f.statuses = append(f.statuses, st)
	return nil
}

type vEvents struct{ got []model.TokenUsage }

func (e *vEvents) RecordUsage(_ context.Context, u model.TokenUsage) error {
	e.got = append(e.got, u)
	return nil
}

type vLocks struct {
	held     error
	acquired []store.LockRequest
	released []string
}

func (l *vLocks) AcquireLock(_ context.Context, r store.LockRequest) error {
	if l.held != nil {
		return l.held
	}
	l.acquired = append(l.acquired, r)
	return nil
}

func (l *vLocks) ReleaseLock(_ context.Context, project, holder string) error {
	l.released = append(l.released, project+"/"+holder)
	return nil
}

type rig struct {
	t      *testing.T
	runner *fakeRunner
	forge  *vForge
	events *vEvents
	locks  *vLocks
	req    verify.Request
	v      *verify.Verifier
}

func newRig(t *testing.T) *rig {
	t.Helper()
	dir := t.TempDir()
	r := &rig{t: t, forge: &vForge{
		pr:    forge.PR{Number: vNumber, State: forge.StateOpen, HeadSHA: vHead, HeadBranch: vBranch, BaseBranch: "main"},
		files: []string{"web/app.js"},
	}, events: &vEvents{}, locks: &vLocks{}}
	r.runner = &fakeRunner{t: t, dir: dir, failOn: map[string]error{}}
	r.req = verify.Request{Project: vProject, TaskID: "t-1", RunID: vRun, Repo: vRepo, Number: vNumber, Head: vHead,
		Dir: filepath.Join(dir, "repo"), Evidence: filepath.Join(dir, "runs", string(vRun), "evidence"),
		EvidenceURL: "https://fanin.example/runs/r-9/evidence"}
	r.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
		r.writeRun(`{"verdict":"pass","reasons":["login works"]}`, r.manifest(entry{"login/shot.png", "screenshot", "login"}))
		return runtime.Result{Stdout: []byte(vOKJSON)}, nil
	}
	r.v = verify.NewVerifier(headless.New(r.runner), r.runner, r.forge, r.events, r.locks,
		verify.Config{Skill: vSkill, Model: vModel, Timeout: vTimeout})
	return r
}

func (r *rig) verify() (verify.Result, error) {
	r.t.Helper()
	return r.v.Verify(context.Background(), r.req)
}

type entry struct{ name, kind, feature string }

// manifest writes the entries' files into the evidence dir and returns the evidence.json text for them.
func (r *rig) manifest(es ...entry) string {
	type file struct {
		Name    string `json:"name"`
		Kind    string `json:"kind"`
		Feature string `json:"feature"`
		Bytes   int64  `json:"bytes"`
		SHA256  string `json:"sha256"`
	}
	var files []file
	for _, e := range es {
		data := []byte("evidence of " + e.name)
		p := filepath.Join(r.req.Evidence, e.name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o600); err != nil {
			r.t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		files = append(files, file{e.name, e.kind, e.feature, int64(len(data)), hex.EncodeToString(sum[:])})
	}
	out, err := json.Marshal(map[string]any{"head": vHead, "files": files})
	if err != nil {
		r.t.Fatal(err)
	}
	return string(out)
}

func (r *rig) writeRun(verdict, manifest string) {
	r.t.Helper()
	if err := os.MkdirAll(r.req.Evidence, 0o755); err != nil {
		r.t.Fatal(err)
	}
	if verdict != "" {
		r.write("verify.json", verdict)
	}
	if manifest != "" {
		r.write("evidence.json", manifest)
	}
}

func (r *rig) write(name, text string) {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.req.Evidence, name), []byte(text), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) wt() string { return verify.VerifyWorktree(r.req.Dir, vNumber) }

func (r *rig) assertWorktreeGone() {
	r.t.Helper()
	if !r.runner.has("git", "-C", r.req.Dir, "worktree", "add") {
		r.t.Fatalf("no worktree was added: %q", r.runner.argvs())
	}
	if !r.runner.has("git", "-C", r.req.Dir, "worktree", "remove", "--force", r.wt()) {
		r.t.Errorf("worktree %s not removed: %q", r.wt(), r.runner.argvs())
	}
	if _, err := os.Stat(r.wt()); !errors.Is(err, os.ErrNotExist) {
		r.t.Errorf("worktree dir still exists: %v", err)
	}
}

func (r *rig) assertNoStatus() {
	r.t.Helper()
	if len(r.forge.statuses) != 0 {
		r.t.Errorf("statuses = %+v, want none", r.forge.statuses)
	}
}

func (r *rig) assertLockFreed() {
	r.t.Helper()
	if len(r.locks.acquired) != 1 || len(r.locks.released) != 1 {
		r.t.Errorf("lock acquired %v released %v, want once each", r.locks.acquired, r.locks.released)
	}
}

func TestVerifyFreshRunPostsPassOnTheHead(t *testing.T) { // VF-7
	r := newRig(t)
	res, err := r.verify()
	if err != nil {
		t.Fatal(err)
	}
	want := []forge.Status{{Repo: vRepo, SHA: vHead, Context: gate.VerifyContext, State: forge.StatusSuccess,
		Description: "pass", TargetURL: r.req.EvidenceURL}}
	if diff := cmp.Diff(want, r.forge.statuses); diff != "" {
		t.Errorf("statuses (-want +got):\n%s", diff)
	}
	if res.Verdict != verify.VerdictPass || res.HeadSHA != vHead || len(res.Files) != 1 {
		t.Errorf("result = %+v", res)
	}
	r.assertWorktreeGone()
	r.assertLockFreed()
	if got := r.locks.acquired[0]; got.Project != "verify:"+vProject || got.Lease < vTimeout {
		t.Errorf("lock = %+v, want project verify:%s with a lease past the timeout", got, vProject)
	}
	argv := r.runner.argvs()
	var claude []string
	for _, a := range argv {
		if a[0] == "claude" {
			claude = a
		}
	}
	wantClaude := []string{"claude", "-p", "--output-format", "json", "--model", vModel, "--allowedTools",
		strings.Join(verify.AllowedTools, ",")}
	if diff := cmp.Diff(wantClaude, claude); diff != "" {
		t.Errorf("claude argv (-want +got):\n%s", diff)
	}
	if !r.runner.has("git", "-C", r.req.Dir, "fetch", "-q", "origin", vBranch) ||
		!r.runner.has("git", "-C", r.req.Dir, "worktree", "add", "-q", "--detach", r.wt(), vHead) {
		t.Errorf("fetch and detached add missing: %q", argv)
	}
	if _, err := os.Stat(filepath.Join(r.wt(), ".claude")); err == nil {
		t.Error("worktree should be gone with its provisioned skill")
	}
}

func TestVerifyAllowedToolsAreNarrow(t *testing.T) {
	for _, tool := range verify.AllowedTools {
		if tool == "Bash" || strings.Contains(tool, "sudo") || strings.Contains(tool, "gh pr merge") {
			t.Errorf("AllowedTools has broad entry %q", tool)
		}
	}
}

func TestVerifyPromptNamesSkillFeaturesAndEvidence(t *testing.T) {
	r := newRig(t)
	var stdin string
	inner := r.runner.claude
	r.runner.claude = func(c runtime.Cmd) (runtime.Result, error) {
		stdin = string(c.Stdin)
		if c.Dir != r.wt() || c.Timeout != vTimeout {
			t.Errorf("claude dir %q timeout %s, want %q %s", c.Dir, c.Timeout, r.wt(), vTimeout)
		}
		return inner(c)
	}
	if _, err := r.verify(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"/" + vSkill, vHead, "login", r.req.Evidence, "verify.json", "evidence.json", "pids.txt"} {
		if !strings.Contains(stdin, want) {
			t.Errorf("prompt lacks %q:\n%s", want, stdin)
		}
	}
}

func TestVerifyDocsOnlyIsSkippedWithoutARun(t *testing.T) { // VF-8
	r := newRig(t)
	r.forge.files = []string{"docs/a.md", "README.md"}
	res, err := r.verify()
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != featuremap.Skip || res.Verdict != verify.VerdictPass {
		t.Errorf("result = %+v", res)
	}
	if len(r.forge.statuses) != 1 || r.forge.statuses[0].State != forge.StatusSuccess ||
		r.forge.statuses[0].Description != "docs only" || r.forge.statuses[0].Context != gate.VerifyContext {
		t.Errorf("statuses = %+v", r.forge.statuses)
	}
	if r.runner.has("claude") {
		t.Error("claude ran for a docs-only diff")
	}
	r.assertWorktreeGone()
}

func TestVerifyBootstrapDiffIsExemptWithoutARun(t *testing.T) { // VF-9
	r := newRig(t)
	r.forge.files = []string{".claude/skills/verify-web/SKILL.md"}
	res, err := r.verify()
	if err != nil {
		t.Fatal(err)
	}
	if res.Mode != featuremap.Exempt {
		t.Errorf("mode = %q", res.Mode)
	}
	if len(r.forge.statuses) != 1 || r.forge.statuses[0].Description != "bootstrap" ||
		r.forge.statuses[0].State != forge.StatusSuccess {
		t.Errorf("statuses = %+v", r.forge.statuses)
	}
	if r.runner.has("claude") {
		t.Error("claude ran for a bootstrap diff")
	}
}

func TestVerifyFailPostsGenericFailure(t *testing.T) {
	r := newRig(t)
	r.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
		r.writeRun(`{"verdict":"fail","reasons":["login button dead at /home/andy/x token=abc123"]}`,
			r.manifest(entry{"login/t.txt", "terminal", "login"}))
		return runtime.Result{Stdout: []byte(vOKJSON)}, nil
	}
	res, err := r.verify()
	if err != nil {
		t.Fatal(err)
	}
	if res.Verdict != verify.VerdictFail || len(res.Reasons) != 1 {
		t.Errorf("result = %+v", res)
	}
	if len(r.forge.statuses) != 1 || r.forge.statuses[0].State != forge.StatusFailure ||
		r.forge.statuses[0].Description != "fail: see evidence in fanin" {
		t.Errorf("statuses = %+v", r.forge.statuses)
	}
}

func TestVerifySkillBrokenPostsNoStatus(t *testing.T) {
	r := newRig(t)
	r.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
		r.writeRun(`{"verdict":"skill_broken","reasons":["launch step missing"]}`, r.manifest())
		return runtime.Result{Stdout: []byte(vOKJSON)}, nil
	}
	res, err := r.verify()
	if err != nil {
		t.Fatal(err)
	}
	if res.Verdict != verify.VerdictSkillBroken {
		t.Errorf("verdict = %q", res.Verdict)
	}
	r.assertNoStatus()
	r.assertWorktreeGone()
}

func TestVerifyUnreadableVerdictPostsNothing(t *testing.T) {
	good := func(r *rig) string { return r.manifest(entry{"login/shot.png", "screenshot", "login"}) }
	cases := []struct {
		name    string
		verdict string
		omitMan bool
		man     func(r *rig) string
	}{
		{"missing verify.json", "", false, good},
		{"not json", `pass`, false, good},
		{"unknown field", `{"verdict":"pass","reasons":["x"],"extra":1}`, false, good},
		{"unknown verdict", `{"verdict":"maybe","reasons":["x"]}`, false, good},
		{"fail without reasons", `{"verdict":"fail","reasons":[]}`, false, good},
		{"trailing data", `{"verdict":"pass","reasons":["x"]} {}`, false, good},
		{"missing manifest", `{"verdict":"pass","reasons":["x"]}`, true, good},
		{"pass without evidence", `{"verdict":"pass","reasons":["x"]}`, false, func(r *rig) string { return r.manifest() }},
		{"manifest not json", `{"verdict":"pass","reasons":["x"]}`, false, func(*rig) string { return "{" }},
		{"manifest other head", `{"verdict":"pass","reasons":["x"]}`, false, func(r *rig) string {
			return strings.Replace(good(r), vHead, "0000000", 1)
		}},
		{"unknown kind", `{"verdict":"pass","reasons":["x"]}`, false, func(r *rig) string {
			return r.manifest(entry{"a.png", "video", "login"})
		}},
		{"unselected feature", `{"verdict":"pass","reasons":["x"]}`, false, func(r *rig) string {
			return r.manifest(entry{"a.png", "screenshot", "checkout"})
		}},
		{"traversal", `{"verdict":"pass","reasons":["x"]}`, false, func(r *rig) string {
			return strings.Replace(good(r), "login/shot.png", "../shot.png", 1)
		}},
		{"hash mismatch", `{"verdict":"pass","reasons":["x"]}`, false, func(r *rig) string {
			m := good(r)
			r.write("login/shot.png", "tampered!!!!!!!!!!!!!!!!!!!")
			return m
		}},
		{"listed file absent", `{"verdict":"pass","reasons":["x"]}`, false, func(r *rig) string {
			m := good(r)
			if err := os.Remove(filepath.Join(r.req.Evidence, "login/shot.png")); err != nil {
				t.Fatal(err)
			}
			return m
		}},
		{"manifest names itself", `{"verdict":"pass","reasons":["x"]}`, false, func(r *rig) string {
			return strings.Replace(good(r), "login/shot.png", "verify.json", 1)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			r.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
				man := c.man(r)
				if c.omitMan {
					man = ""
				}
				r.writeRun(c.verdict, man)
				return runtime.Result{Stdout: []byte(vOKJSON)}, nil
			}
			res, err := r.verify()
			if !errors.Is(err, verify.ErrUnreadable) {
				t.Fatalf("err = %v, want ErrUnreadable", err)
			}
			if res.Verdict != "" {
				t.Errorf("verdict = %q, want none", res.Verdict)
			}
			r.assertNoStatus()
			r.assertWorktreeGone()
			r.assertLockFreed()
		})
	}
}

func TestVerifyStaleVerdictFromAnEarlierTryIsRefused(t *testing.T) {
	r := newRig(t)
	r.writeRun(`{"verdict":"pass","reasons":["old"]}`, "")
	_, err := r.verify()
	if !errors.Is(err, verify.ErrStale) {
		t.Fatalf("err = %v, want ErrStale", err)
	}
	if r.runner.has("claude") {
		t.Error("claude ran over stale files")
	}
	r.assertNoStatus()
	r.assertLockFreed()
}

func TestVerifyWorktreeRemovedWhenContextIsCancelled(t *testing.T) {
	r := newRig(t)
	ctx, cancel := context.WithCancel(context.Background())
	r.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
		cancel()
		return runtime.Result{}, ctx.Err()
	}
	if _, err := r.v.Verify(ctx, r.req); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if r.runner.removeCtxErr != nil {
		t.Errorf("worktree remove ran with a done context: %v", r.runner.removeCtxErr)
	}
	r.assertWorktreeGone()
	r.assertNoStatus()
	r.assertLockFreed()
}

func TestVerifyWorktreeRemovedOnEveryError(t *testing.T) {
	cases := []struct {
		name  string
		setup func(r *rig)
		want  error
	}{
		{"provision fails", func(r *rig) { r.runner.failOn["rev-parse"] = errForge }, errForge},
		{"files unreadable", func(r *rig) { r.forge.filesErr = errForge }, errForge},
		{"forge post fails", func(r *rig) { r.forge.postErr = errForge }, errForge},
		{"claude fails", func(r *rig) {
			r.runner.claude = func(runtime.Cmd) (runtime.Result, error) { return runtime.Result{}, errForge }
		}, errForge},
		{"claude answers no json", func(r *rig) {
			r.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
				return runtime.Result{Stdout: []byte("oops")}, nil
			}
		}, runtime.ErrOddAnswer},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			c.setup(r)
			if _, err := r.verify(); !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			r.assertWorktreeGone()
			r.assertLockFreed()
		})
	}
}

func TestVerifyFeatureMapUnreadableIsAnError(t *testing.T) {
	r := newRig(t)
	r.runner.failOn["rev-parse"] = nil
	r.forge.files = []string{"web/app.js"}
	inner := r.runner
	_ = inner
	r.req.Dir = filepath.Join(t.TempDir(), "repo")
	// the skill dir is absent: use a config naming another skill
	r.v = verify.NewVerifier(headless.New(r.runner), r.runner, r.forge, r.events, r.locks,
		verify.Config{Skill: "verify-missing", Model: vModel, Timeout: vTimeout})
	if _, err := r.verify(); !errors.Is(err, featuremap.ErrUnreadable) {
		t.Fatalf("err = %v, want featuremap.ErrUnreadable", err)
	}
	r.assertWorktreeGone()
	r.assertNoStatus()
}

func TestVerifyEvidenceSurvivesAFailedRun(t *testing.T) {
	r := newRig(t)
	r.forge.postErr = errForge
	if _, err := r.verify(); err == nil {
		t.Fatal("want the post error")
	}
	for _, name := range []string{"login/shot.png", "verify.json", "evidence.json"} {
		if _, err := os.Stat(filepath.Join(r.req.Evidence, name)); err != nil {
			t.Errorf("evidence %s gone after a failed run: %v", name, err)
		}
	}
	// and when the manifest was unreadable
	r = newRig(t)
	r.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
		r.writeRun(`{"verdict":"pass","reasons":["x"]}`, r.manifest(entry{"login/shot.png", "screenshot", "login"}))
		r.write("evidence.json", "{")
		return runtime.Result{Stdout: []byte(vOKJSON)}, nil
	}
	if _, err := r.verify(); !errors.Is(err, verify.ErrUnreadable) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(r.req.Evidence, "login/shot.png")); err != nil {
		t.Errorf("screenshot gone: %v", err)
	}
}

func TestVerifyTimeoutIsAFailWithReason(t *testing.T) {
	r := newRig(t)
	r.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
		r.write0()
		return runtime.Result{}, runtime.ErrTimeout
	}
	res, err := r.verify()
	if err != nil {
		t.Fatal(err)
	}
	if res.Verdict != verify.VerdictFail || len(res.Reasons) != 1 || !strings.Contains(res.Reasons[0], vTimeout.String()) {
		t.Errorf("result = %+v", res)
	}
	if len(r.forge.statuses) != 1 || r.forge.statuses[0].State != forge.StatusFailure {
		t.Errorf("statuses = %+v", r.forge.statuses)
	}
	if !r.runner.has("kill", "-TERM", "--", "-4242") {
		t.Errorf("reported pid group not killed: %q", r.runner.argvs())
	}
	r.assertWorktreeGone()
}

// write0 reports one started process the way the skill does.
func (r *rig) write0() {
	r.t.Helper()
	r.writeRun("", "")
	r.write("pids.txt", "4242\n")
}

func TestVerifyKillsOnlyReportedPids(t *testing.T) {
	cases := []struct {
		name string
		pids string
		want [][]string
		bad  bool
	}{
		{"two pids", "4242\n4343\n", [][]string{{"kill", "-TERM", "--", "-4242"}, {"kill", "-TERM", "--", "-4343"}}, false},
		{"duplicates once", "4242\n4242\n", [][]string{{"kill", "-TERM", "--", "-4242"}}, false},
		{"init refused", "1\n", nil, true},
		{"zero refused", "0\n", nil, true},
		{"negative refused", "-5\n", nil, true},
		{"name refused", "node\n", nil, true},
		{"own pid refused", fmt.Sprintf("%d\n", os.Getpid()), nil, true},
		{"valid kept next to a bad line", "4242\nnode\n", [][]string{{"kill", "-TERM", "--", "-4242"}}, true},
		{"none", "", nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			r.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
				r.writeRun(`{"verdict":"pass","reasons":["x"]}`, r.manifest(entry{"login/shot.png", "screenshot", "login"}))
				r.write("pids.txt", c.pids)
				return runtime.Result{Stdout: []byte(vOKJSON)}, nil
			}
			_, err := r.verify()
			if c.bad != errors.Is(err, verify.ErrBadPID) {
				t.Errorf("err = %v, want ErrBadPID=%v", err, c.bad)
			}
			var kills [][]string
			for _, a := range r.runner.argvs() {
				if a[0] == "kill" || a[0] == "pkill" || a[0] == "killall" {
					kills = append(kills, a)
				}
			}
			if diff := cmp.Diff(c.want, kills); diff != "" {
				t.Errorf("kills (-want +got):\n%s", diff)
			}
			r.assertWorktreeGone()
		})
	}
}

func TestVerifyGonePidIsNoError(t *testing.T) {
	r := newRig(t)
	r.runner.failOn["kill"] = &runtime.ExitError{Argv: []string{"kill"}, Code: 1}
	inner := r.runner.claude
	r.runner.claude = func(c runtime.Cmd) (runtime.Result, error) {
		res, err := inner(c)
		r.write("pids.txt", "4242\n")
		return res, err
	}
	if _, err := r.verify(); err != nil {
		t.Fatalf("err = %v, want none for a process that already ended", err)
	}
}

func TestVerifyForgePostFailureIsAnError(t *testing.T) {
	r := newRig(t)
	r.forge.postErr = errForge
	if _, err := r.verify(); !errors.Is(err, errForge) {
		t.Fatalf("err = %v", err)
	}
	if len(r.events.got) != 1 {
		t.Errorf("usage not booked after a post failure: %+v", r.events.got)
	}
}

func TestVerifySudoPromptIsAnError(t *testing.T) {
	r := newRig(t)
	r.runner.claude = func(c runtime.Cmd) (runtime.Result, error) {
		return runtime.Result{}, &runtime.ExitError{Argv: c.Argv, Code: 1, StderrTail: "sudo: a password is required"}
	}
	if _, err := r.verify(); !errors.Is(err, verify.ErrSudoPassword) {
		t.Fatalf("err = %v, want ErrSudoPassword", err)
	}
	r.assertNoStatus()
	r.assertWorktreeGone()
}

func TestVerifyLockBusyRunsNothing(t *testing.T) {
	r := newRig(t)
	r.locks.held = &store.LockHeldError{Project: "verify:" + vProject, Holder: "verify-r-1"}
	_, err := r.verify()
	if !errors.Is(err, verify.ErrBusy) || !errors.Is(err, store.ErrLockHeld) {
		t.Fatalf("err = %v, want ErrBusy and ErrLockHeld", err)
	}
	if len(r.runner.argvs()) != 0 {
		t.Errorf("commands ran with the lock held: %q", r.runner.argvs())
	}
	r.assertNoStatus()
}

func TestVerifyRefusesAnUnreadableHead(t *testing.T) {
	cases := []struct {
		name  string
		setup func(r *rig)
		want  error
	}{
		{"pr unreadable", func(r *rig) { r.forge.prErr = errForge }, errForge},
		{"closed", func(r *rig) { r.forge.pr.State = forge.StateClosed }, forge.ErrNotOpen},
		{"bad sha", func(r *rig) { r.forge.pr.HeadSHA = "--oops" }, verify.ErrUnreadable},
		{"bad branch", func(r *rig) { r.forge.pr.HeadBranch = "-x" }, verify.ErrUnreadable},
		{"head moved", func(r *rig) { r.forge.pr.HeadSHA = "fed987cba6543210" }, verify.ErrHeadMoved},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			c.setup(r)
			if _, err := r.verify(); !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			if len(r.runner.argvs()) != 0 {
				t.Errorf("commands ran: %q", r.runner.argvs())
			}
			r.assertNoStatus()
		})
	}
}

func TestVerifyRejectsInvalidRequestAndConfig(t *testing.T) {
	r := newRig(t)
	r.req.Evidence = ""
	if _, err := r.verify(); !errors.Is(err, runtime.ErrInvalidSpec) {
		t.Errorf("empty evidence: err = %v", err)
	}
	r = newRig(t)
	r.v = verify.NewVerifier(headless.New(r.runner), r.runner, r.forge, r.events, r.locks, verify.Config{Skill: vSkill})
	if _, err := r.verify(); !errors.Is(err, runtime.ErrInvalidSpec) {
		t.Errorf("empty config: err = %v", err)
	}
}

func TestVerifyBooksTokenUsage(t *testing.T) {
	r := newRig(t)
	if _, err := r.verify(); err != nil {
		t.Fatal(err)
	}
	want := []model.TokenUsage{{Project: vProject, TaskID: "t-1", RunID: vRun, Model: vModel, Phase: model.PhaseVerify,
		Label: "verify of acme/widget#42", TokenCount: model.TokenCount{Input: 100, CacheCreation: 3, CacheRead: 7, Output: 20}}}
	if diff := cmp.Diff(want, r.events.got); diff != "" {
		t.Errorf("usage (-want +got):\n%s", diff)
	}
}

func TestVerifyPostedTextPassesTheRedactionFilter(t *testing.T) {
	r := newRig(t)
	r.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
		r.writeRun(`{"verdict":"fail","reasons":["token=ghp_aaaaaaaaaaaaaaaaaaaaaaaa at /home/andy/secret"]}`,
			r.manifest(entry{"login/t.txt", "terminal", "login"}))
		return runtime.Result{Stdout: []byte(vOKJSON)}, nil
	}
	if _, err := r.verify(); err != nil {
		t.Fatal(err)
	}
	d := r.forge.statuses[0].Description
	if d != forge.DefaultScrubber().Scrub(forge.Redact(d)) || strings.Contains(d, "ghp_") || strings.Contains(d, "/home") {
		t.Errorf("description %q is not filtered", d)
	}
}
