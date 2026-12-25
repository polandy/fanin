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
	"github.com/polandy/fanin/internal/skills"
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
	claudeBin    = "claude"
	killBin      = "kill"
	vFeature     = "login"
	vTask        = "t-1"
	vBase        = "b45e0000b45e0000b45e0000b45e0000b45e0000"
	vShot        = "login/shot.png"
	vKindShot    = "screenshot"
	vKindTerm    = "terminal"
	gitBin       = "git"
	vPassJSON    = `{"verdict":"pass","reasons":["x"]}`
	sigTerm      = "-TERM"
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
	if key == gitBin {
		key = cmd.Argv[1]
		if key == "-C" {
			key = cmd.Argv[3]
		}
	}
	if key == "rev-parse" && slices.Contains(cmd.Argv, "--verify") {
		key = "rev-parse-base"
	}
	if err := f.failOn[key]; err != nil {
		return runtime.Result{}, err
	}
	switch {
	case cmd.Argv[0] == claudeBin:
		return f.claude(cmd)
	case key == "rev-parse-base":
		return runtime.Result{Stdout: []byte(vBase + "\n")}, nil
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

type vEvents struct {
	got    []model.TokenUsage
	rows   []model.VerifyRun
	rowErr error
}

func (e *vEvents) RecordVerifyRun(_ context.Context, r model.VerifyRun) error {
	if e.rowErr != nil {
		return e.rowErr
	}
	e.rows = append(e.rows, r)
	return nil
}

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
	r.req = verify.Request{Project: vProject, TaskID: vTask, RunID: vRun, Repo: vRepo, Number: vNumber, Head: vHead,
		Dir: filepath.Join(dir, "repo"), Evidence: filepath.Join(dir, "runs", string(vRun), "evidence"),
		EvidenceURL: "https://fanin.example/runs/r-9/evidence"}
	r.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
		r.writeRun(`{"verdict":"pass","reasons":["login works"]}`, r.manifest(entry{vShot, vKindShot, vFeature}))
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

func (r *rig) wt() string { return verify.Worktree(r.req.Dir, vNumber) }

func (r *rig) assertWorktreeGone() {
	r.t.Helper()
	if !r.runner.has(gitBin, "-C", r.req.Dir, "worktree", "add") {
		r.t.Fatalf("no worktree was added: %q", r.runner.argvs())
	}
	if !r.runner.has(gitBin, "-C", r.req.Dir, "worktree", "remove", "--force", r.wt()) {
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

// see SCENARIOS VF-7: a fresh run posts pass on the head.
func TestVF7FreshRunPostsPassOnTheHead(t *testing.T) {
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
		if a[0] == claudeBin {
			claude = a
		}
	}
	wantClaude := []string{claudeBin, "-p", "--output-format", "json", "--model", vModel,
		"--permission-mode", headless.PermissionAcceptEdits, "--add-dir", r.req.Evidence, "--add-dir", skills.Dir(r.wt()),
		"--allowedTools", strings.Join(verify.Tools(vSkill, r.wt()), ","),
		"--disallowedTools", strings.Join(verify.DeniedTools, ",")}
	if diff := cmp.Diff(wantClaude, claude); diff != "" {
		t.Errorf("claude argv (-want +got):\n%s", diff)
	}
	if !r.runner.has(gitBin, "-C", r.req.Dir, "fetch", "-q", "origin", vBranch, "main") ||
		!r.runner.has(gitBin, "-C", r.req.Dir, "worktree", "add", "-q", "--detach", r.wt(), vHead) {
		t.Errorf("fetch and detached add missing: %q", argv)
	}
	if _, err := os.Stat(filepath.Join(r.wt(), ".claude")); err == nil {
		t.Error("worktree should be gone with its provisioned skill")
	}
}

func TestVerifyAllowedToolsAreNarrow(t *testing.T) {
	for _, tool := range verify.Tools(vSkill, "/wt") {
		if tool == "Bash" || strings.Contains(tool, "sudo") || strings.Contains(tool, "gh pr merge") {
			t.Errorf("Tools has broad entry %q", tool)
		}
	}
	for _, ban := range []string{"Bash(rm:*)", "Bash(gh:*)", "Bash(sudo:*)", "Bash(kill:*)", "Bash(git push:*)",
		"Bash(git commit:*)"} {
		if !slices.Contains(verify.DeniedTools, ban) {
			t.Errorf("DeniedTools = %q, want it to hold %q", verify.DeniedTools, ban)
		}
	}
}

// see SCENARIOS VF-45
func TestVerifyRunMayRunItsSkillHelpers(t *testing.T) {
	t.Run("VF-45_the_skill's_helper_scripts_are_allowed_by_bash_and_directly", func(t *testing.T) {
		tools := verify.Tools(vSkill, "/wt")
		for _, want := range []string{"Bash(bash .claude/skills/verify-web/*)", "Bash(.claude/skills/verify-web/*)",
			"Bash(./.claude/skills/verify-web/*)", "Bash(bash /wt/.claude/skills/verify-web/*)",
			"Bash(/wt/.claude/skills/verify-web/*)"} {
			if !slices.Contains(tools, want) {
				t.Errorf("Tools = %q, want it to hold %q", tools, want)
			}
		}
		for _, base := range verify.AllowedTools {
			if !slices.Contains(tools, base) {
				t.Errorf("Tools lacks the base rule %q", base)
			}
		}
	})
}

// see SCENARIOS VF-46
func TestVerifyPermissionDenialIsFaninsError(t *testing.T) {
	const helper = "bash .claude/skills/verify-web/scripts/start.sh"
	denied := `{"is_error":false,"result":"helper blocked","permission_denials":[{"tool_name":"Bash",` +
		`"tool_input":{"command":"` + helper + `"}}]}`
	approval := `{"is_error":false,"result":"` + helper + `: This command requires approval"}`
	brokenWhy := `{"verdict":"skill_broken","reasons":["` + helper + `: This command requires approval"]}`
	brokenPlain := `{"verdict":"skill_broken","reasons":["start.sh failed"]}`
	cases := []struct {
		name, verdict, answer string
	}{
		{"VF-46_skill_broken_with_requires_approval_in_its_reasons", brokenWhy, vOKJSON},
		{"VF-46_skill_broken_with_a_permission_denial_in_the_answer", brokenPlain, denied},
		{"VF-46_no_verdict_and_requires_approval_in_the_answer", "", approval},
		{"VF-46_an_error_answer_that_names_requires_approval", "",
			`{"is_error":true,"result":"` + helper + `: This command requires approval"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			r.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
				r.writeRun(c.verdict, "")
				return runtime.Result{Stdout: []byte(c.answer)}, nil
			}
			res, err := r.verify()
			if !errors.Is(err, verify.ErrPermissionDenied) {
				t.Fatalf("err = %v, want ErrPermissionDenied", err)
			}
			if res.Verdict == verify.VerdictSkillBroken {
				t.Errorf("verdict = %q, a denial must not blame the skill", res.Verdict)
			}
			if !strings.Contains(err.Error(), "fanin") || !strings.Contains(err.Error(), "start.sh") {
				t.Errorf("err = %v, want it to name fanin's config and the denied call", err)
			}
			r.assertNoStatus()
			r.assertWorktreeGone()
		})
	}
	t.Run("VF-46_a_run_that_passed_despite_a_denial_keeps_its_verdict", func(t *testing.T) {
		r := newRig(t)
		r.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
			r.writeRun(vPassJSON, r.manifest(entry{vShot, vKindShot, vFeature}))
			return runtime.Result{Stdout: []byte(denied)}, nil
		}
		res, err := r.verify()
		if err != nil || res.Verdict != verify.VerdictPass {
			t.Fatalf("verify = %+v, %v; want pass", res, err)
		}
	})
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
	for _, want := range []string{"/" + vSkill, vHead, vFeature, r.req.Evidence, verify.VerdictFile, verify.ManifestFile, verify.PidsFile, "never list pids.txt, verify.json or evidence.json"} {
		if !strings.Contains(stdin, want) {
			t.Errorf("prompt lacks %q:\n%s", want, stdin)
		}
	}
}

func TestVerifyDocsOnlyIsSkippedWithoutARun(t *testing.T) {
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
	if r.runner.has(claudeBin) {
		t.Error("claude ran for a docs-only diff")
	}
	r.assertWorktreeGone()
}

// see SCENARIOS VF-9: a bootstrap diff is exempt without a run.
func TestVF9BootstrapDiffIsExemptWithoutARun(t *testing.T) {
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
	if r.runner.has(claudeBin) {
		t.Error("claude ran for a bootstrap diff")
	}
}

func TestVerifyFailPostsGenericFailure(t *testing.T) {
	r := newRig(t)
	r.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
		r.writeRun(`{"verdict":"fail","reasons":["login button dead at /srv/work/x token=abc123"]}`,
			r.manifest(entry{"login/t.txt", vKindTerm, vFeature}))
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
	good := func(r *rig) string { return r.manifest(entry{vShot, vKindShot, vFeature}) }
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
		{"missing manifest", vPassJSON, true, good},
		{"pass without evidence", vPassJSON, false, func(r *rig) string { return r.manifest() }},
		{"manifest not json", vPassJSON, false, func(*rig) string { return "{" }},
		{"manifest other head", vPassJSON, false, func(r *rig) string {
			return strings.Replace(good(r), vHead, "0000000", 1)
		}},
		{"unknown kind", vPassJSON, false, func(r *rig) string {
			return r.manifest(entry{"a.png", "video", vFeature})
		}},
		{"unselected feature", vPassJSON, false, func(r *rig) string {
			return r.manifest(entry{"a.png", vKindShot, "checkout"})
		}},
		{"traversal", vPassJSON, false, func(r *rig) string {
			return strings.Replace(good(r), vShot, "../shot.png", 1)
		}},
		{"hash mismatch", vPassJSON, false, func(r *rig) string {
			m := good(r)
			r.write(vShot, "tampered!!!!!!!!!!!!!!!!!!!")
			return m
		}},
		{"listed file absent", vPassJSON, false, func(r *rig) string {
			m := good(r)
			if err := os.Remove(filepath.Join(r.req.Evidence, vShot)); err != nil {
				t.Fatal(err)
			}
			return m
		}},
		{"pass listing only fanin files", vPassJSON, false, func(r *rig) string {
			return r.manifest(entry{verify.PidsFile, vKindTerm, vFeature})
		}},
		{"reserved name behind a traversal", vPassJSON, false, func(r *rig) string {
			return strings.Replace(good(r), vShot, "../pids.txt", 1)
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

// see SCENARIOS VF-52
func TestVF52_ManifestListingFaninsOwnFilesKeepsThePassVerdict(t *testing.T) {
	r := newRig(t)
	r.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
		man := r.manifest(entry{vShot, vKindShot, vFeature}, entry{verify.PidsFile, vKindTerm, vFeature},
			entry{verify.VerdictFile, vKindTerm, vFeature}, entry{verify.ManifestFile, vKindTerm, vFeature})
		r.writeRun(vPassJSON, man)
		r.write(verify.PidsFile, "")
		return runtime.Result{Stdout: []byte(vOKJSON)}, nil
	}
	res, err := r.verify()
	if err != nil || res.Verdict != verify.VerdictPass {
		t.Fatalf("verify = %+v, %v; want pass", res, err)
	}
	if len(res.Files) != 1 || res.Files[0].Name != vShot {
		t.Errorf("files = %+v, want only %q", res.Files, vShot)
	}
}

// see SCENARIOS VF-52
func TestVF52_OutsidePathErrorSaysSoAndStaysUnreadable(t *testing.T) {
	r := newRig(t)
	r.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
		r.writeRun(vPassJSON, r.manifest(entry{vShot, vKindShot, vFeature}, entry{"../x", vKindShot, vFeature}))
		return runtime.Result{Stdout: []byte(vOKJSON)}, nil
	}
	_, err := r.verify()
	if !errors.Is(err, verify.ErrUnreadable) || !strings.Contains(err.Error(), "outside the evidence directory") {
		t.Fatalf("err = %v, want ErrUnreadable saying the path is outside the evidence directory", err)
	}
}

func TestVerifyStaleVerdictFromAnEarlierTryIsRefused(t *testing.T) {
	r := newRig(t)
	r.writeRun(`{"verdict":"pass","reasons":["old"]}`, "")
	_, err := r.verify()
	if !errors.Is(err, verify.ErrStale) {
		t.Fatalf("err = %v, want ErrStale", err)
	}
	if r.runner.has(claudeBin) {
		t.Error("claude ran over stale files")
	}
	r.assertNoStatus()
	r.assertLockFreed()
}

func TestWorktreeRemovedWhenContextIsCancelled(t *testing.T) {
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

func TestWorktreeRemovedOnEveryError(t *testing.T) {
	cases := []struct {
		name  string
		setup func(r *rig)
		want  error
	}{
		{"provision fails", func(r *rig) {
			if err := os.MkdirAll(filepath.Dir(r.wt()), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(skills.Dir(r.wt()), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}, skills.ErrProvision},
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
	// the skill dir is absent in the worktree: name another skill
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
	for _, name := range []string{vShot, "verify.json", "evidence.json"} {
		if _, err := os.Stat(filepath.Join(r.req.Evidence, name)); err != nil {
			t.Errorf("evidence %s gone after a failed run: %v", name, err)
		}
	}
	// and when the manifest was unreadable
	r = newRig(t)
	r.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
		r.writeRun(vPassJSON, r.manifest(entry{vShot, vKindShot, vFeature}))
		r.write("evidence.json", "{")
		return runtime.Result{Stdout: []byte(vOKJSON)}, nil
	}
	if _, err := r.verify(); !errors.Is(err, verify.ErrUnreadable) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(r.req.Evidence, vShot)); err != nil {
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
	if !r.runner.has(killBin, sigTerm, "--", "-4242") {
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
		{"two pids", "4242\n4343\n", [][]string{{killBin, sigTerm, "--", "-4242"}, {killBin, sigTerm, "--", "-4343"}}, false},
		{"duplicates once", "4242\n4242\n", [][]string{{killBin, sigTerm, "--", "-4242"}}, false},
		{"init refused", "1\n", nil, true},
		{"zero refused", "0\n", nil, true},
		{"negative refused", "-5\n", nil, true},
		{"name refused", "node\n", nil, true},
		{"own pid refused", fmt.Sprintf("%d\n", os.Getpid()), nil, true},
		{"valid kept next to a bad line", "4242\nnode\n", [][]string{{killBin, sigTerm, "--", "-4242"}}, true},
		{"none", "", nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			r.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
				r.writeRun(vPassJSON, r.manifest(entry{vShot, vKindShot, vFeature}))
				r.write("pids.txt", c.pids)
				return runtime.Result{Stdout: []byte(vOKJSON)}, nil
			}
			_, err := r.verify()
			if c.bad != errors.Is(err, verify.ErrBadPID) {
				t.Errorf("err = %v, want ErrBadPID=%v", err, c.bad)
			}
			var kills [][]string
			for _, a := range r.runner.argvs() {
				if a[0] == killBin || a[0] == "pkill" || a[0] == "killall" {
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
	r.runner.failOn[killBin] = &runtime.ExitError{Argv: []string{killBin}, Code: 1}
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
	if !errors.Is(err, verify.ErrRunBusy) || !errors.Is(err, store.ErrLockHeld) {
		t.Fatalf("err = %v, want ErrRunBusy and ErrLockHeld", err)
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

// see SCENARIOS VF-61: a head the clone cannot fetch or check out, or one that moved, is an error and never a verdict.
func TestVF61AHeadThatCannotBeCheckedOutIsNoVerdict(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(r *rig)
		want  error
		locks bool
	}{
		{"VF-61_the_fetch_of_the_head_fails", func(r *rig) { r.runner.failOn["fetch"] = errForge }, errForge, true},
		{"VF-61_the_gated_sha_is_not_in_the_clone", func(r *rig) { r.runner.failOn["worktree"] = errForge }, errForge, true},
		{"VF-61_the_head_moved_past_the_gated_sha", func(r *rig) { r.forge.pr.HeadSHA = "fed987cba6543210" },
			verify.ErrHeadMoved, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			c.setup(r)
			if _, err := r.verify(); !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			if r.runner.has(claudeBin) {
				t.Errorf("the verify agent ran: %q", r.runner.argvs())
			}
			r.assertNoStatus()
			if c.locks {
				r.assertLockFreed()
			}
			if got := r.events.rows; len(got) != 0 {
				t.Errorf("verify runs recorded = %+v, want none", got)
			}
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
	want := []model.TokenUsage{{Project: vProject, TaskID: vTask, RunID: vRun, Model: vModel, Phase: verify.PhaseVerify,
		Label: "verify of acme/widget#42", TokenCount: model.TokenCount{Input: 100, CacheCreation: 3, CacheRead: 7, Output: 20}}}
	if diff := cmp.Diff(want, r.events.got); diff != "" {
		t.Errorf("usage (-want +got):\n%s", diff)
	}
}

func TestVerifyPostedTextPassesTheRedactionFilter(t *testing.T) {
	r := newRig(t)
	r.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
		r.writeRun(`{"verdict":"fail","reasons":["token=ghp_aaaaaaaaaaaaaaaaaaaaaaaa at /srv/work/secret"]}`,
			r.manifest(entry{"login/t.txt", vKindTerm, vFeature}))
		return runtime.Result{Stdout: []byte(vOKJSON)}, nil
	}
	if _, err := r.verify(); err != nil {
		t.Fatal(err)
	}
	d := r.forge.statuses[0].Description
	if d != forge.DefaultScrubber().Scrub(forge.Redact(d)) || strings.Contains(d, "ghp_") || strings.Contains(d, "/srv/work") {
		t.Errorf("description %q is not filtered", d)
	}
}

// see SCENARIOS VF-39: the forge gets the generic status line and the evidence link, never a reason or file.
func TestVF39ForgeNeverReceivesEvidence(t *testing.T) {
	const reason = "checkout button dead after the cart empties"
	r := newRig(t)
	r.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
		r.writeRun(`{"verdict":"fail","reasons":["`+reason+`"]}`, r.manifest(entry{"login/shot.png", "screenshot", vFeature}))
		return runtime.Result{Stdout: []byte(vOKJSON)}, nil
	}
	if _, err := r.verify(); err != nil {
		t.Fatal(err)
	}
	want := []forge.Status{{Repo: vRepo, SHA: vHead, Context: gate.VerifyContext, State: forge.StatusFailure,
		Description: verify.DescriptionFail, TargetURL: r.req.EvidenceURL}}
	if diff := cmp.Diff(want, r.forge.statuses); diff != "" {
		t.Errorf("statuses (-want +got):\n%s", diff)
	}
	for _, st := range r.forge.statuses {
		for _, leak := range []string{reason, "shot.png", vFeature, "evidence of"} {
			if strings.Contains(st.Description+st.TargetURL, leak) {
				t.Errorf("status %+v leaks %q to the forge", st, leak)
			}
		}
	}
}

// see SCENARIOS VF-56
func TestVF56_RefusedCallOutsideTheAllowlistIsRetriedOnce(t *testing.T) {
	const mistake = "echo $EVIDENCE_DIR"
	refused := func(cmd string) string {
		return `{"is_error":false,"result":"blocked","permission_denials":[{"tool_name":"Bash",` +
			`"tool_input":{"command":"` + cmd + `"}}]}`
	}
	t.Run("VF-56_refused_echo_then_pass_ends_green_after_one_retry", func(t *testing.T) {
		r := newRig(t)
		var prompts []string
		r.runner.claude = func(c runtime.Cmd) (runtime.Result, error) {
			prompts = append(prompts, string(c.Stdin))
			if len(prompts) == 1 {
				r.writeRun(`{"verdict":"skill_broken","reasons":["blocked"]}`, "")
				return runtime.Result{Stdout: []byte(refused(mistake))}, nil
			}
			r.writeRun(vPassJSON, r.manifest(entry{vShot, vKindShot, vFeature}))
			return runtime.Result{Stdout: []byte(vOKJSON)}, nil
		}
		res, err := r.verify()
		if err != nil || res.Verdict != verify.VerdictPass {
			t.Fatalf("verify = %+v, %v; want pass", res, err)
		}
		if len(prompts) != 2 {
			t.Fatalf("claude ran %d times, want 2", len(prompts))
		}
		if !strings.Contains(prompts[1], "do not call "+mistake+"; it is refused") {
			t.Errorf("retry prompt does not name the refused call:\n%s", prompts[1])
		}
		if strings.Contains(prompts[0], "do not call") {
			t.Errorf("first prompt names a refused call:\n%s", prompts[0])
		}
	})
	t.Run("VF-56_a_pipe_into_a_tool_outside_the_list_is_the_runs_mistake", func(t *testing.T) {
		r := newRig(t)
		runs := 0
		r.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
			runs++
			if runs == 1 {
				r.writeRun("", "")
				return runtime.Result{Stdout: []byte(refused("bash .claude/skills/verify-web/helpers/start.sh 2>&1 | tail -20"))}, nil
			}
			r.writeRun(vPassJSON, r.manifest(entry{vShot, vKindShot, vFeature}))
			return runtime.Result{Stdout: []byte(vOKJSON)}, nil
		}
		if res, err := r.verify(); err != nil || res.Verdict != verify.VerdictPass || runs != 2 {
			t.Fatalf("verify = %+v, %v after %d runs; want pass after 2", res, err, runs)
		}
	})
	t.Run("VF-56_a_second_refusal_is_the_config_error", func(t *testing.T) {
		r := newRig(t)
		runs := 0
		r.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
			runs++
			r.writeRun(`{"verdict":"skill_broken","reasons":["blocked"]}`, "")
			return runtime.Result{Stdout: []byte(refused(mistake))}, nil
		}
		if _, err := r.verify(); !errors.Is(err, verify.ErrPermissionDenied) || runs != 2 {
			t.Fatalf("err = %v after %d runs, want ErrPermissionDenied after 2", err, runs)
		}
		r.assertNoStatus()
	})
	for _, c := range []struct{ name, cmd string }{
		{"a_skill_helper", "bash .claude/skills/verify-web/helpers/start.sh"},
		{"an_allowed_tools_entry", "make test"},
	} {
		t.Run("VF-56_refused_"+c.name+"_stays_a_config_error_at_once", func(t *testing.T) {
			r := newRig(t)
			runs := 0
			r.runner.claude = func(runtime.Cmd) (runtime.Result, error) {
				runs++
				r.writeRun(`{"verdict":"skill_broken","reasons":["blocked"]}`, "")
				return runtime.Result{Stdout: []byte(refused(c.cmd))}, nil
			}
			if _, err := r.verify(); !errors.Is(err, verify.ErrPermissionDenied) || runs != 1 {
				t.Fatalf("err = %v after %d runs, want ErrPermissionDenied after 1", err, runs)
			}
		})
	}
}

// see SCENARIOS VF-56
func TestVF56_PromptNamesTheAllowedCallsFromVerifyTools(t *testing.T) {
	r := newRig(t)
	var stdin string
	inner := r.runner.claude
	r.runner.claude = func(c runtime.Cmd) (runtime.Result, error) {
		stdin = string(c.Stdin)
		return inner(c)
	}
	if _, err := r.verify(); err != nil {
		t.Fatal(err)
	}
	for _, tool := range verify.Tools(vSkill, r.wt()) {
		if !strings.Contains(stdin, tool) {
			t.Errorf("prompt lacks the allowed call %q:\n%s", tool, stdin)
		}
	}
	for _, want := range []string{"one command per call", "Read", "never echo"} {
		if !strings.Contains(stdin, want) {
			t.Errorf("prompt lacks %q:\n%s", want, stdin)
		}
	}
}

// see SCENARIOS SP-39
func TestVerifyRunsInTheRunsTempDir(t *testing.T) {
	r := newRig(t)
	r.req.TempDir = "/srv/tmp/fanin-run-1000/a1-run-1"
	pass := r.runner.claude
	var env []string
	r.runner.claude = func(cmd runtime.Cmd) (runtime.Result, error) {
		env = cmd.Env
		return pass(cmd)
	}
	if _, err := r.verify(); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	want := []string{verify.LFSSkipEnv, verify.EvidenceEnv + "=" + r.req.Evidence, "TMPDIR=" + r.req.TempDir,
		"CLAUDE_CODE_TMPDIR=" + r.req.TempDir}
	if diff := cmp.Diff(want, env); diff != "" {
		t.Errorf("claude env (-want +got):\n%s", diff)
	}
}
