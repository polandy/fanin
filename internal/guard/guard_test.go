package guard

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/sshexec"
	"github.com/polandy/fanin/internal/verify"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	testRun     = model.RunID("a1-run-1")
	testToken   = "secret"
	testTree    = "/work/a1"
	testBase    = "main"
	testHost    = "box"
	testProject = "alpha"
)

type fakeRuns struct {
	run  model.Run
	task model.Task
}

func (f *fakeRuns) Current(_ context.Context, id model.RunID, token string) (model.Run, model.Task, error) {
	if id != f.run.ID || token != testToken {
		return model.Run{}, model.Task{}, errors.New("wrong token")
	}
	return f.run, f.task, nil
}

type fakeVerify struct {
	res   faninmcp.VerifyResult
	err   error
	calls int
	hint  string
}

func (f *fakeVerify) OwnerHint(context.Context, model.RunID, string) string { return f.hint }

func (f *fakeVerify) Run(context.Context, model.RunID, string) (faninmcp.VerifyResult, error) {
	f.calls++
	return f.res, f.err
}

// mergeCheckKey names the merge check call of fakeGit.
const mergeCheckKey = "merge-check"

// fakeGit answers git commands by their joined arguments; a missing answer is an error.
type fakeGit struct {
	mu   sync.Mutex
	out  map[string]string
	errs map[string]error
	ran  []string
}

func (f *fakeGit) Run(_ context.Context, cmd runtime.Cmd) (runtime.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := strings.Join(cmd.Argv[1:], " ")
	if cmd.Argv[0] == "bash" && len(cmd.Argv) > 3 && cmd.Argv[1] == "-c" {
		key = mergeCheckKey // the merge check passes unless a test fails it
		f.ran = append(f.ran, key)
		return runtime.Result{}, f.errs[key]
	}
	f.ran = append(f.ran, key)
	if err := f.errs[key]; err != nil {
		return runtime.Result{}, err
	}
	out, ok := f.out[key]
	if !ok {
		return runtime.Result{}, errors.New("no fake answer for git " + key)
	}
	return runtime.Result{Stdout: []byte(out)}, nil
}

// fakePRs answers the forge reads of the stop rule.
type fakePRs struct {
	pr       forge.PR
	prErr    error
	files    []string
	filesErr error
}

func (f *fakePRs) PRView(context.Context, config.Project, int) (forge.PR, error) {
	return f.pr, f.prErr
}

func (f *fakePRs) PRFiles(context.Context, config.Project, int) ([]string, error) {
	return f.files, f.filesErr
}

const (
	keyBehind    = "rev-list --count HEAD..origin/main"
	keyMergeBase = "merge-base HEAD origin/main"
	keyBaseDiff  = "diff --name-only --no-renames mb1..origin/main"
	keyUnpushed  = "rev-list --count @{u}..HEAD"
	dirtyOut     = " M a.go\n"
	stepUnit     = "unit"
)

func cleanGit() *fakeGit {
	return &fakeGit{out: map[string]string{
		"branch --show-current": "feat/x\n", "rev-parse HEAD": "abc\n", "status --porcelain": "",
		keyUnpushed: "0\n", "fetch origin main": "", keyBehind: "0\n", keyMergeBase: "mb1\n", keyBaseDiff: "b.go\n",
	}, errs: map[string]error{keyHasScript: &runtime.ExitError{Argv: []string{"git"}, Code: 128}}}
}

type rig struct {
	svc    *Service
	runs   *fakeRuns
	verify *fakeVerify
	git    *fakeGit
	prs    *fakePRs
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{runs: &fakeRuns{run: model.Run{ID: testRun}, task: model.Task{ID: "a1", Project: testProject}},
		verify: &fakeVerify{res: faninmcp.VerifyResult{Outcome: faninmcp.OutcomePass, Passed: []string{"lint"}}},
		git:    cleanGit(), prs: &fakePRs{pr: forge.PR{Mergeable: forge.MergeableYes}, files: []string{"a.go"}}}
	cfg := config.Config{Projects: []config.Project{{Name: testProject, Base: testBase}}}
	svc, err := New(Deps{Config: cfg, Runs: r.runs, Verify: r.verify, Runner: r.git, PRs: r.prs, OnHost: onHost,
		Tree: func(context.Context, config.Project, model.Task, string) (string, bool, error) {
			return testTree, true, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	r.svc = svc
	return r
}

// onHost is sched.OnTaskHost, which this package does not import.
func onHost(p config.Project, task model.Task) config.Project {
	if task.Host != "" {
		p.Host = task.Host
	}
	return p
}

// TestStopAsksTheTasksHost covers SCENARIOS LD-14: what is pushed and how to push follow the task's host.
func TestStopAsksTheTasksHost(t *testing.T) {
	const keyOrigin = "rev-list --count origin/feat/x..HEAD"
	for _, tc := range []struct{ name, project, task, asked, advice string }{
		{"LD-14_a_remote_task_of_a_local_project", config.HostLocal, testHost, keyOrigin, "call " + faninmcp.ToolPush},
		{"LD-14_a_local_task_of_a_remote_project", testHost, config.HostLocal, keyUnpushed, "push them"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			r.svc.d.Config = config.Config{Projects: []config.Project{{Name: testProject, Base: testBase, Host: tc.project}}}
			r.runs.task.PR, r.runs.task.Host = 7, tc.task
			delete(r.git.out, keyUnpushed)
			r.git.out[tc.asked] = "2\n"
			why, err := r.svc.Stop(t.Context(), testRun, testToken)
			if err != nil || !strings.Contains(why, "2 commit(s) are not pushed; "+tc.advice) {
				t.Errorf("Stop = %q %v, want 2 unpushed commits and %q", why, err, tc.advice)
			}
			if remote := tc.task != config.HostLocal; remote != strings.Contains(why, faninmcp.ToolPush) {
				t.Errorf("Stop = %q names %s, want that only for a remote task", why, faninmcp.ToolPush)
			}
		})
	}
}

// withScript makes the project track the private-data script.
func (r *rig) withScript() {
	delete(r.git.errs, keyHasScript)
	r.git.out[keyHasScript] = ""
}

func (r *rig) command(t *testing.T, cmd string) faninmcp.HookAnswer {
	t.Helper()
	ans, err := r.svc.Command(t.Context(), testRun, testToken, cmd)
	if err != nil {
		t.Fatalf("Command(%q): %v", cmd, err)
	}
	return ans
}

func TestNewRefusesMissingDeps(t *testing.T) {
	if _, err := New(Deps{}); !errors.Is(err, ErrDeps) {
		t.Errorf("New(Deps{}) = %v, want ErrDeps", err)
	}
}

func TestPushGuard(t *testing.T) {
	t.Run("GD-1_red_verify_denies_the_push_with_the_failing_tail", func(t *testing.T) {
		r := newRig(t)
		r.verify.res = faninmcp.VerifyResult{Outcome: faninmcp.OutcomeFail, Step: stepUnit, Detail: "exit 1",
			Log: "FAIL TestX"}
		ans := r.command(t, "git push -u origin feat/x")
		if !ans.Deny || !strings.Contains(ans.Reason, "verify fail at step unit") ||
			!strings.Contains(ans.Reason, "FAIL TestX") {
			t.Errorf("answer = %+v, want a denial with the failing step and its log tail", ans)
		}
	})

	t.Run("SC-57_files_outside_a_hint_let_the_push_through_and_are_named_once", func(t *testing.T) {
		for name, err := range map[string]error{"with_steps": nil, "without_steps": verify.ErrNotConfigured} {
			r := newRig(t)
			r.verify.res.Note, r.verify.err = "outside allowed_paths: README.md", err
			ans := r.command(t, "git push -u origin feat/x")
			if ans.Deny || !strings.Contains(ans.Context, "README.md") {
				t.Errorf("%s: answer = %+v, want a pass that names README.md", name, ans)
			}
			if err != nil {
				continue
			}
			if again := r.command(t, "git push -u origin feat/x"); again != (faninmcp.HookAnswer{}) {
				t.Errorf("%s: second push of the head = %+v, want no note again", name, again)
			}
		}
	})

	t.Run("GD-12_a_merge_with_conflict_markers_denies_the_push_before_verify", func(t *testing.T) {
		r := newRig(t)
		r.git.errs[mergeCheckKey] = &runtime.ExitError{Code: 1, StderrTail: "a.md:3:<<<<<<< HEAD"}
		ans := r.command(t, "git push -u origin feat/x")
		if !ans.Deny || !strings.Contains(ans.Reason, "a.md:3") || r.verify.calls != 0 {
			t.Errorf("answer = %+v, verify calls %d; want a denial naming the marker and no verify run", ans,
				r.verify.calls)
		}
	})

	t.Run("GD-12_a_merge_check_that_cannot_run_denies_the_push", func(t *testing.T) {
		r := newRig(t)
		r.git.errs[mergeCheckKey] = errors.New("boom")
		ans := r.command(t, "git push -u origin feat/x")
		if !ans.Deny || r.verify.calls != 0 {
			t.Errorf("answer = %+v; want a denial: an unreadable check is no verdict", ans)
		}
	})

	t.Run("GD-1_timeout_and_busy_deny_too", func(t *testing.T) {
		for _, o := range []faninmcp.Outcome{faninmcp.OutcomeTimeout, faninmcp.OutcomeBusy} {
			r := newRig(t)
			r.verify.res = faninmcp.VerifyResult{Outcome: o, Step: stepUnit, Detail: "d"}
			if ans := r.command(t, "git push"); !ans.Deny {
				t.Errorf("%s: answer = %+v, want a denial", o, ans)
			}
		}
	})

	t.Run("GD-1_verify_that_cannot_run_denies_the_push", func(t *testing.T) {
		r := newRig(t)
		r.verify.err = errors.New("runner broke")
		ans := r.command(t, "git push")
		if !ans.Deny || !strings.Contains(ans.Reason, "runner broke") {
			t.Errorf("answer = %+v, want a denial naming the cause", ans)
		}
	})

	t.Run("GD-1_project_without_verify_steps_lets_the_push_through", func(t *testing.T) {
		r := newRig(t)
		r.verify.err = verify.ErrNotConfigured
		if ans := r.command(t, "git push"); ans.Deny {
			t.Errorf("answer = %+v, want the push let through", ans)
		}
	})

	t.Run("GD-17_a_push_that_needs_the_go_goes_through_with_the_hint", func(t *testing.T) {
		for name, err := range map[string]error{"verified": nil, "no_verify_steps": verify.ErrNotConfigured} {
			r := newRig(t)
			r.verify.err, r.verify.hint, r.verify.res.Note = err, "Makefile needs the go", "outside: a.md"
			if ans := r.command(t, "git push"); ans != (faninmcp.HookAnswer{Context: "fanin: outside: a.md\nMakefile needs the go"}) {
				t.Errorf("%s: answer = %+v, want the scope note and the hint", name, ans)
			}
		}
	})

	t.Run("GD-1_green_head_is_verified_once_until_it_moves", func(t *testing.T) {
		r := newRig(t)
		for range 2 {
			if ans := r.command(t, "cd x && git push"); ans.Deny {
				t.Fatalf("answer = %+v, want the push let through", ans)
			}
		}
		if r.verify.calls != 1 {
			t.Fatalf("verify ran %d times for an unchanged head, want 1", r.verify.calls)
		}
		r.git.out["rev-parse HEAD"] = "def\n"
		r.command(t, "git push")
		if r.verify.calls != 2 {
			t.Errorf("verify ran %d times after the head moved, want 2", r.verify.calls)
		}
		r.git.out["status --porcelain"] = dirtyOut
		r.command(t, "git push")
		if r.verify.calls != 3 {
			t.Errorf("verify ran %d times after the tree got dirty, want 3", r.verify.calls)
		}
	})

	t.Run("GD-1_red_verify_leaves_no_marker", func(t *testing.T) {
		r := newRig(t)
		r.verify.res = faninmcp.VerifyResult{Outcome: faninmcp.OutcomeFail, Step: stepUnit}
		r.command(t, "git push")
		r.command(t, "git push")
		if r.verify.calls != 2 {
			t.Errorf("verify ran %d times, want it to run again after a red", r.verify.calls)
		}
	})

	t.Run("GD-1_unreadable_head_denies_the_push", func(t *testing.T) {
		r := newRig(t)
		r.git.errs["rev-parse HEAD"] = errors.New("not a repo")
		if ans := r.command(t, "git push"); !ans.Deny {
			t.Errorf("answer = %+v, want a denial", ans)
		}
	})

	t.Run("GD-1_other_commands_and_dry_runs_pass_without_verify", func(t *testing.T) {
		r := newRig(t)
		for _, c := range []string{"ls", "git status", "git push --dry-run", "echo git push", "git log | head"} {
			if ans := r.command(t, c); ans.Deny {
				t.Errorf("%q: answer = %+v, want it let through", c, ans)
			}
		}
		if r.verify.calls != 0 {
			t.Errorf("verify ran %d times, want 0", r.verify.calls)
		}
	})

	t.Run("GD-1_wrong_token_is_an_error", func(t *testing.T) {
		r := newRig(t)
		if _, err := r.svc.Command(t.Context(), testRun, "nope", "git push"); err == nil {
			t.Error("Command with a wrong token succeeded, want an error")
		}
	})
}

func TestCommitGuard(t *testing.T) {
	t.Run("GD-4_commit_on_the_base_branch_is_denied", func(t *testing.T) {
		r := newRig(t)
		r.git.out["branch --show-current"] = "main\n"
		for _, c := range []string{`git commit -m "fix: x"`, `git add . && git -C . commit -am "fix: x"`} {
			ans := r.command(t, c)
			if !ans.Deny || !strings.Contains(ans.Reason, "never commit on main") {
				t.Errorf("%q: answer = %+v, want a denial", c, ans)
			}
		}
	})

	t.Run("GD-4_commit_on_a_feature_branch_passes", func(t *testing.T) {
		r := newRig(t)
		if ans := r.command(t, `git commit -m "fix: x"`); ans.Deny {
			t.Errorf("answer = %+v, want it let through", ans)
		}
	})

	t.Run("GD-4_unreadable_branch_denies_the_commit", func(t *testing.T) {
		r := newRig(t)
		r.git.errs["branch --show-current"] = errors.New("boom")
		if ans := r.command(t, `git commit -m "fix: x"`); !ans.Deny {
			t.Errorf("answer = %+v, want a denial", ans)
		}
	})
}

const (
	keyHasScript = "cat-file -e HEAD:scripts/check-private-data.sh"
	keyScan      = "scripts/check-private-data.sh --staged"
	amendHint    = "git commit --amend"
	heredocBad   = "git commit -m \"$(cat <<'EOF'\nx\n\nfeat(worker): the real title\nEOF\n)\""
	heredocGood  = "git commit -m \"$(cat <<'EOF'\nfix(worker): stop it\n\nbody: text\nEOF\n)\""
)

func TestCommitSubjectGuard(t *testing.T) {
	for _, c := range []string{`git commit -m x`, `git commit -m "x"`, `git commit -am 'wip'`, `git commit --message="Fix: x"`,
		`git add . && git commit -m "update things"`, heredocBad, `git commit --amend -m "x"`} {
		t.Run("GD-7_non_conventional_subject_is_denied_"+c, func(t *testing.T) {
			r := newRig(t)
			ans := r.command(t, c)
			if !ans.Deny || !strings.Contains(ans.Reason, "Conventional Commit") || !strings.Contains(ans.Reason, amendHint) {
				t.Errorf("answer = %+v, want a denial that names the Conventional Commit form and the amend", ans)
			}
		})
	}
	for _, c := range []string{`git commit -m "fix: x"`, `git commit -am 'feat(guard)!: y' -m "body"`, heredocGood,
		`git commit --amend --no-edit`, `git commit -F msg.txt`, `git commit`, `git commit --amend -m "fix(worker): x"`} {
		t.Run("GD-7_conventional_or_unread_subject_passes_"+c, func(t *testing.T) {
			r := newRig(t)
			if ans := r.command(t, c); ans.Deny {
				t.Errorf("answer = %+v, want it let through", ans)
			}
		})
	}
}

func TestCommitPrivateDataGuard(t *testing.T) {
	const good = `git commit -m "fix: x"`
	hit := func(code int, tail string) error {
		return &runtime.ExitError{Argv: []string{"bash"}, Code: code, StderrTail: tail}
	}
	t.Run("GD-8_added_private_data_is_denied_with_the_hits", func(t *testing.T) {
		r := newRig(t)
		r.withScript()
		r.git.errs[keyScan] = hit(1, "staged:a_test.go:LEAK-1")
		ans := r.command(t, good)
		if !ans.Deny || !strings.Contains(ans.Reason, "LEAK-1") || !strings.Contains(ans.Reason, "before you push") {
			t.Errorf("answer = %+v, want a denial with the hit and the instruction to fix it before pushing", ans)
		}
	})
	t.Run("GD-8_commit_all_scans_the_tracked_changes_too", func(t *testing.T) {
		r := newRig(t)
		r.withScript()
		r.git.errs[keyScan+" --all"] = hit(1, "hit")
		if ans := r.command(t, `git commit -am "fix: x"`); !ans.Deny {
			t.Errorf("answer = %+v, want a denial", ans)
		}
	})
	t.Run("GD-8_clean_staged_lines_pass_and_the_amend_after_a_denial_passes", func(t *testing.T) {
		r := newRig(t)
		r.withScript()
		r.git.out[keyScan] = "no private data found (staged)\n"
		if ans := r.command(t, `git commit --amend -m "fix: x"`); ans.Deny {
			t.Errorf("answer = %+v, want the amend let through", ans)
		}
		if !slices.Contains(r.git.ran, keyScan) {
			t.Errorf("git calls = %q, want the staged scan to have run", r.git.ran)
		}
	})
	t.Run("GD-8_a_scan_that_cannot_run_denies", func(t *testing.T) {
		r := newRig(t)
		r.withScript()
		r.git.errs[keyScan] = hit(2, "git failed")
		if ans := r.command(t, good); !ans.Deny {
			t.Errorf("answer = %+v, want a denial (fail closed)", ans)
		}
	})
	t.Run("GD-8_a_project_without_the_script_is_not_scanned", func(t *testing.T) {
		r := newRig(t)
		if ans := r.command(t, good); ans.Deny || slices.Contains(r.git.ran, keyScan) {
			t.Errorf("answer = %+v after %q, want a pass without a scan", ans, r.git.ran)
		}
	})
	t.Run("GD-8_an_unreadable_script_lookup_denies", func(t *testing.T) {
		r := newRig(t)
		r.git.errs[keyHasScript] = errors.New("boom")
		if ans := r.command(t, good); !ans.Deny {
			t.Errorf("answer = %+v, want a denial (fail closed)", ans)
		}
	})
}

const (
	ownBranch  = "feat/x"
	whyPlain   = "plain force"
	whyForeign = "foreign branch"
	whyBase    = "base branch"
	whyScope   = "explicit"
)

func TestForcePushGuard(t *testing.T) {
	allowed := []string{
		"git push --force-with-lease origin feat/x",
		"git push --force-with-lease=feat/x:abc --force-if-includes origin feat/x",
		"git push --force-with-lease origin HEAD",
		"git push -u --force-with-lease origin HEAD:feat/x",
		"git push --force-with-lease origin refs/heads/feat/x",
		"git push origin feat/x",
	}
	for _, c := range allowed {
		t.Run("GD-6_lease_on_the_own_branch_passes_"+c, func(t *testing.T) {
			r := newRig(t)
			r.runs.task.Branch = ownBranch
			if ans := r.command(t, c); ans.Deny {
				t.Errorf("%q: answer = %+v, want it let through", c, ans)
			}
		})
	}
	denied := map[string]string{
		"git push --force-with-lease --all origin":           whyScope,
		"git push --force-with-lease --mirror origin":        whyScope,
		"git push --force-with-lease --tags origin feat/x":   whyScope,
		"git push --force-with-lease --prune origin feat/x":  whyScope,
		"git push --force-with-lease":                        whyScope,
		"git push --force-with-lease origin":                 whyScope,
		"git push --force origin feat/x":                     whyPlain,
		"git push -f origin feat/x":                          whyPlain,
		"git push -uf origin feat/x":                         whyPlain,
		"git push --force-with-lease --force origin feat/x":  whyPlain,
		"git push origin +feat/x":                            whyPlain,
		"git push --force-with-lease origin main":            whyBase,
		"git push --force-with-lease origin HEAD:main":       whyBase,
		"git push --force-with-lease origin feat/other":      whyForeign,
		"git push --force-with-lease origin feat/x feat/y":   whyForeign,
		"git push --force-with-lease origin feat/x:feat/y":   whyForeign,
		"git push --force-if-includes origin refs/heads/zzz": whyForeign,
	}
	for c, why := range denied {
		t.Run("GD-6_denied_"+why+"_"+c, func(t *testing.T) {
			r := newRig(t)
			r.runs.task.Branch = ownBranch
			ans := r.command(t, c)
			if !ans.Deny || !strings.Contains(ans.Reason, why) {
				t.Errorf("%q: answer = %+v, want a denial naming %q", c, ans, why)
			}
			if r.verify.calls != 0 {
				t.Errorf("%q: verify ran %d times, want the denial first", c, r.verify.calls)
			}
		})
	}
	ready := []struct{ cmd, task string }{
		{"git push --force-with-lease", ownBranch},
		{"git push --force-with-lease origin", ownBranch},
		{"git push --force-with-lease --all origin", ownBranch},
		{"git push --force origin feat/x", ownBranch},
		{"git push -u --force-with-lease origin", ""},
	}
	for _, c := range ready {
		t.Run("GD-6_denial_names_the_ready_to_run_command_"+c.cmd+"_task_branch_"+c.task, func(t *testing.T) {
			r := newRig(t)
			r.runs.task.Branch = c.task
			ans := r.command(t, c.cmd)
			want := "git push --force-with-lease origin " + ownBranch
			if !ans.Deny || !slices.Contains(strings.Split(ans.Reason, "\n"), want) {
				t.Errorf("%q: answer = %+v, want a denial with the line %q", c.cmd, ans, want)
			}
		})
	}
	t.Run("GD-6_own_branch_falls_back_to_the_current_branch", func(t *testing.T) {
		r := newRig(t)
		if ans := r.command(t, "git push --force-with-lease origin feat/x"); ans.Deny {
			t.Errorf("answer = %+v, want it let through", ans)
		}
		if ans := r.command(t, "git push --force-with-lease origin feat/y"); !ans.Deny {
			t.Errorf("answer = %+v, want a denial", ans)
		}
	})
	t.Run("GD-6_unreadable_branch_denies_a_lease_push", func(t *testing.T) {
		r := newRig(t)
		r.git.errs["branch --show-current"] = errors.New("boom")
		if ans := r.command(t, "git push --force-with-lease origin feat/x"); !ans.Deny {
			t.Errorf("answer = %+v, want a denial", ans)
		}
	})
}

func TestStart(t *testing.T) {
	t.Run("GD-5_session_start_injects_branch_base_and_pr", func(t *testing.T) {
		r := newRig(t)
		r.runs.task.Branch, r.runs.task.PR = "feat/x", 42
		ans, err := r.svc.Start(t.Context(), testRun, testToken)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"project alpha", "base branch main", "branch feat/x", "open PR #42"} {
			if !strings.Contains(ans.Context, want) {
				t.Errorf("context = %q, want it to hold %q", ans.Context, want)
			}
		}
	})
}

func TestStop(t *testing.T) {
	prOpen := func(r *rig) { r.runs.run.Result = &model.Result{Kind: model.ResultDonePR, PR: 7} }

	t.Run("GD-2_run_without_an_open_pr_may_stop", func(t *testing.T) {
		r := newRig(t)
		r.git.out["status --porcelain"] = dirtyOut
		reason, err := r.svc.Stop(t.Context(), testRun, testToken)
		if err != nil || reason != "" {
			t.Errorf("Stop = %q, %v, want it allowed", reason, err)
		}
	})

	t.Run("GD-2_clean_pushed_current_branch_may_stop", func(t *testing.T) {
		r := newRig(t)
		prOpen(r)
		reason, err := r.svc.Stop(t.Context(), testRun, testToken)
		if err != nil || reason != "" {
			t.Errorf("Stop = %q, %v, want it allowed", reason, err)
		}
	})

	for name, tc := range map[string]struct {
		key, out string
		err      error
		want     string
	}{
		"dirty":    {key: "status --porcelain", out: dirtyOut, want: "uncommitted changes"},
		"unpushed": {key: keyUnpushed, out: "2\n", want: "2 commit(s) are not pushed"},
		"no_upstream": {key: keyUnpushed, err: errors.New("no upstream"),
			want: "no readable upstream"},
		"fetch_failed": {key: "fetch origin main", err: errors.New("offline"), want: "offline"},
	} {
		t.Run("GD-2_"+name+"_blocks_the_stop", func(t *testing.T) {
			r := newRig(t)
			prOpen(r)
			if tc.err != nil {
				r.git.errs[tc.key] = tc.err
			} else {
				r.git.out[tc.key] = tc.out
			}
			reason, err := r.svc.Stop(t.Context(), testRun, testToken)
			if err != nil || !strings.Contains(reason, tc.want) || !strings.Contains(reason, "PR #7") {
				t.Errorf("Stop = %q, %v, want a refusal naming %q", reason, err, tc.want)
			}
		})
	}

	behind := func(r *rig) {
		prOpen(r)
		r.git.out[keyBehind] = "3\n"
	}
	refused := func(t *testing.T, r *rig, want string) {
		t.Helper()
		reason, err := r.svc.Stop(t.Context(), testRun, testToken)
		if err != nil || !strings.Contains(reason, want) || !strings.Contains(reason, "PR #7") {
			t.Errorf("Stop = %q, %v, want a refusal naming %q", reason, err, want)
		}
	}

	t.Run("GD-9_disjoint_files_may_stop_while_behind", func(t *testing.T) {
		r := newRig(t)
		behind(r)
		reason, err := r.svc.Stop(t.Context(), testRun, testToken)
		if err != nil || reason != "" {
			t.Errorf("Stop = %q, %v, want it allowed", reason, err)
		}
	})

	t.Run("GD-9_one_overlapping_file_refuses", func(t *testing.T) {
		r := newRig(t)
		behind(r)
		r.prs.files = []string{"a.go", "b.go"}
		refused(t, r, "3 commit(s) behind main")
	})

	t.Run("GD-9_conflicting_pr_refuses", func(t *testing.T) {
		r := newRig(t)
		behind(r)
		r.prs.pr.Mergeable = forge.MergeableConflicted
		refused(t, r, "3 commit(s) behind main")
	})

	t.Run("GD-9_unreadable_git_answer_refuses", func(t *testing.T) {
		for name, key := range map[string]string{"merge_base": keyMergeBase, "base_diff": keyBaseDiff} {
			t.Run(name, func(t *testing.T) {
				r := newRig(t)
				behind(r)
				r.git.errs[key] = errors.New("bad object")
				refused(t, r, "bad object")
			})
		}
	})

	t.Run("GD-9_unreadable_forge_answer_refuses", func(t *testing.T) {
		for name, set := range map[string]func(*fakePRs){
			"pr":    func(f *fakePRs) { f.prErr = errors.New("forge down") },
			"files": func(f *fakePRs) { f.filesErr = errors.New("forge down") },
		} {
			t.Run(name, func(t *testing.T) {
				r := newRig(t)
				behind(r)
				set(r.prs)
				refused(t, r, "forge down")
			})
		}
	})

	t.Run("GD-9_without_a_forge_reader_behind_refuses", func(t *testing.T) {
		r := newRig(t)
		behind(r)
		r.svc.d.PRs = nil
		refused(t, r, "3 commit(s) behind main")
	})

	t.Run("GD-9_always_refuses_while_behind", func(t *testing.T) {
		r := newRig(t)
		behind(r)
		r.svc.d.Config = config.Config{Projects: []config.Project{{Name: testProject, Base: testBase,
			StopRequiresBase: config.StopRequiresBaseAlways}}}
		refused(t, r, "3 commit(s) behind main")
	})

	t.Run("GD-2_all_unmet_conditions_are_named_at_once", func(t *testing.T) {
		r := newRig(t)
		prOpen(r)
		r.git.out["status --porcelain"] = dirtyOut
		r.git.out[keyUnpushed] = "1\n"
		reason, _ := r.svc.Stop(t.Context(), testRun, testToken)
		if n := strings.Count(reason, "\n- "); n != 2 {
			t.Errorf("reason = %q, want 2 unmet conditions", reason)
		}
	})

	t.Run("GD-2_task_pr_counts_as_open", func(t *testing.T) {
		r := newRig(t)
		r.runs.task.PR = 9
		r.git.out["status --porcelain"] = dirtyOut
		if reason, _ := r.svc.Stop(t.Context(), testRun, testToken); !strings.Contains(reason, "PR #9") {
			t.Errorf("reason = %q, want a refusal for PR #9", reason)
		}
	})
}

// TestStopRemoteRunRH40 covers a run on a worker host, whose clone has no upstream: the fed origin/<branch> tells what
// is pushed, and fanin_push is the fix.
// see SCENARIOS RH-40
func TestStopRemoteRunRH40(t *testing.T) {
	const key = "rev-list --count origin/feat/x..HEAD"
	const keyBranch = "branch --show-current"
	for name, tc := range map[string]struct {
		set  func(g *fakeGit)
		want []string
	}{
		"delivered_run_may_stop": {set: func(*fakeGit) {}},
		"undelivered_commit": {set: func(g *fakeGit) { g.out[key] = "1\n" },
			want: []string{"1 commit(s) are not pushed", "Fix this, call fanin_push"}},
		"never_delivered": {set: func(g *fakeGit) { g.errs[key] = errors.New("unknown revision") },
			want: []string{"unknown revision", "call fanin_push"}},
		"detached": {set: func(g *fakeGit) { g.out[keyBranch] = "\n" }, want: []string{"on no branch"}},
		"unreadable_branch": {set: func(g *fakeGit) { g.errs[keyBranch] = errors.New("host down") },
			want: []string{"host down"}},
		"behind_its_base": {set: func(g *fakeGit) { g.out[keyBehind], g.out[keyBaseDiff] = "3\n", "a.go\n" },
			want: []string{"3 commit(s) behind main", "run the checks and call fanin_push"}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.svc.d.Config = config.Config{Projects: []config.Project{{Name: testProject, Base: testBase, Host: testHost}}}
			r.runs.run.Result = &model.Result{Kind: model.ResultDonePR, PR: 7}
			r.git.errs[keyUnpushed] = errors.New("no upstream")
			r.git.out[key] = "0\n"
			tc.set(r.git)
			reason, err := r.svc.Stop(t.Context(), testRun, testToken)
			if err != nil || (reason == "") != (len(tc.want) == 0) {
				t.Fatalf("Stop = %q, %v, want a refusal: %t", reason, err, len(tc.want) > 0)
			}
			for _, want := range tc.want {
				if !strings.Contains(reason, want) {
					t.Errorf("reason %q lacks %q", reason, want)
				}
			}
			if strings.Contains(reason, "git push") {
				t.Errorf("reason %q names git push, which a remote run is denied", reason)
			}
		})
	}
}

func TestGitCalls(t *testing.T) {
	for cmd, want := range map[string][]string{
		"git push origin x":                          {"push"},
		"FOO=1 git -C /w -c a=b commit -m 'x'":       {"commit"},
		"make && /usr/bin/git push; git commit -m x": {"push", "commit"},
		"git":           nil,
		"echo git push": nil,
	} {
		var got []string
		for _, c := range gitCalls(cmd) {
			got = append(got, c.sub)
		}
		if !slices.Equal(got, want) {
			t.Errorf("gitCalls(%q) subs = %v, want %v", cmd, got, want)
		}
	}
	if diff := cmp.Diff([]string{"--force"}, gitCalls("git push --force")[0].args); diff != "" {
		t.Errorf("args (-want +got):\n%s", diff)
	}
}

func TestDependencyLinkGuard(t *testing.T) {
	denied := []struct{ name, cmd string }{
		{"absolute_target", "ln -s /srv/main/node_modules node_modules"},
		{"force_flags", "ln -sfn /srv/main/node_modules " + testTree + "/node_modules"},
		{"relative_target_above_the_tree", "ln -s ../../main/node_modules node_modules"},
		{"long_flag", "ln --symbolic /srv/main/.venv .venv"},
		{"link_into_a_directory", "ln -s /srv/main/node_modules ./"},
		{"nested_package", "ln -s /srv/main/node_modules " + testTree + "/web/node_modules"},
		{"after_a_cd", "cd " + testTree + " && ln -s /srv/main/node_modules node_modules"},
		{"home_target", "ln -s ~/cache/node_modules node_modules"},
	}
	for _, tc := range denied {
		t.Run("GD-11_denies_"+tc.name, func(t *testing.T) {
			r := newRig(t)
			ans := r.command(t, tc.cmd)
			if !ans.Deny || !strings.Contains(ans.Reason, "install command") ||
				!strings.Contains(ans.Reason, "npm ci") {
				t.Errorf("answer = %+v, want a denial that names the install command", ans)
			}
		})
	}
	allowed := []struct{ name, cmd string }{
		{"a_link_inside_the_tree", "ln -s ../app/node_modules " + testTree + "/lib/node_modules"},
		{"a_link_that_is_no_dependency_dir", "ln -s /srv/main/data data"},
		{"a_hard_link", "ln /srv/main/node_modules.tgz node_modules.tgz"},
		{"an_unrelated_command", "ls -s /srv/main/node_modules"},
		{"npm_ci", "npm ci"},
	}
	for _, tc := range allowed {
		t.Run("GD-11_passes_"+tc.name, func(t *testing.T) {
			r := newRig(t)
			if ans := r.command(t, tc.cmd); ans.Deny {
				t.Errorf("answer = %+v, want no denial", ans)
			}
		})
	}
	t.Run("GD-11_a_run_without_a_worktree_is_not_checked", func(t *testing.T) {
		r := newRig(t)
		r.svc.d.Tree = func(context.Context, config.Project, model.Task, string) (string, bool, error) { return "", false, nil }
		if ans := r.command(t, "ln -s /srv/main/node_modules node_modules"); ans.Deny {
			t.Errorf("answer = %+v, want no denial", ans)
		}
	})
	t.Run("GD-11_an_unreadable_worktree_resolver_is_an_error_not_an_allow", func(t *testing.T) {
		r := newRig(t)
		errBoom := errors.New("store gone")
		r.svc.d.Tree = func(context.Context, config.Project, model.Task, string) (string, bool, error) {
			return "", false, errBoom
		}
		if _, err := r.svc.Command(t.Context(), testRun, testToken, "ln -s /srv/main/node_modules node_modules"); !errors.Is(err, errBoom) {
			t.Errorf("Command = %v, want the resolver error", err)
		}
		r.runs.run.Result = &model.Result{Kind: model.ResultDonePR, PR: 7}
		if _, err := r.svc.Stop(t.Context(), testRun, testToken); !errors.Is(err, errBoom) {
			t.Errorf("Stop = %v, want the resolver error", err)
		}
	})
	t.Run("GD-11_an_unconfigured_project_denies_fail_closed", func(t *testing.T) {
		r := newRig(t)
		r.runs.task.Project = "gone"
		if ans := r.command(t, "ln -s /srv/main/node_modules node_modules"); !ans.Deny {
			t.Errorf("answer = %+v, want a denial", ans)
		}
	})
}

// TestGuardDeniesOnUnreachableVerifyRH20 covers RH-20: a verify tier that could not reach its host denies the push.
func TestGuardDeniesOnUnreachableVerifyRH20(t *testing.T) {
	r := newRig(t)
	r.verify.err = fmt.Errorf("%w: host builder: ssh could not connect", sshexec.ErrHostUnreachable)
	ans := r.command(t, "git push")
	if !ans.Deny || !strings.Contains(ans.Reason, "ssh could not connect") {
		t.Errorf("answer = %+v, want a denial naming the unreachable host", ans)
	}
}

const (
	orderProject  = "fanin"
	giteaProject  = "quill"
	orderHead     = "feedfacefeedface"
	orderSource   = "internal/x/x.go"
	orderTest     = "internal/x/x_test.go"
	orderDocs     = "docs/dev/x.md"
	orderBadge    = "assets/badge.svg"
	lowRiskPaths  = "assets/**"
	readFailure   = "boom"
	sourceSHA     = "1111111111111111"
	secondSHA     = "2222222222222222"
	thirdSHA      = "3333333333333333"
	pushOwn       = "git push -u origin feat/x"
	keyVerifyHead = "rev-parse --verify --end-of-options HEAD^{commit}"
	keyVerifyOwn  = "rev-parse --verify --end-of-options feat/x^{commit}"
)

// orderCommit is one commit of a fake history.
type orderCommit struct {
	sha   string
	files []string
}

func orderLog(commits ...orderCommit) string {
	var b strings.Builder
	for _, c := range commits {
		b.WriteString("\x1e" + c.sha + "\n\n" + strings.Join(c.files, "\n") + "\n")
	}
	return b.String()
}

// orderRig is a rig of a GitHub project whose branch holds commits; tree is its worktree.
type orderRig struct {
	*rig
	tree string
}

func newOrderRig(t *testing.T, commits ...orderCommit) orderRig {
	t.Helper()
	r := orderRig{rig: newRig(t), tree: t.TempDir()}
	r.runs.task.Project, r.runs.task.Branch = orderProject, ownBranch
	r.svc.d.Tree = func(context.Context, config.Project, model.Task, string) (string, bool, error) {
		return r.tree, true, nil
	}
	r.configure(nil)
	r.git.out[keyVerifyHead], r.git.out[keyVerifyOwn] = orderHead+"\n", orderHead+"\n"
	r.git.out[r.logKey()] = orderLog(commits...)
	r.git.out[r.messagesKey()] = ""
	for _, c := range commits {
		r.git.out[r.packagesKey(c.sha)] = "package x\n"
		r.git.out[r.showKey(c.sha)] = "diff --git a/x.go b/x.go\n@@ -1 +1 @@\n-a := 1\n+a := 2\n"
	}
	return r
}

func (r orderRig) configure(skip []string) {
	r.svc.d.Config = config.Config{
		Forges: map[string]config.Forge{"hub": {Kind: config.ForgeGitHub}, "tea": {Kind: config.ForgeGitea}},
		Projects: []config.Project{{Name: orderProject, Base: testBase, Forge: "hub", ReviewSkipPaths: skip},
			{Name: giteaProject, Base: testBase, Forge: "tea"}, {Name: testProject, Base: testBase, Forge: "gone"}}}
}

func (r orderRig) logKey() string {
	return "-C " + r.tree + " log --reverse --first-parent --diff-merges=off --name-only --format=\x1e%H origin/main.." +
		orderHead
}

func (r orderRig) messagesKey() string {
	return "-C " + r.tree + " --no-replace-objects log -z --reverse --first-parent --no-merges --format=%H%n%B origin/main.." + orderHead
}

func (r orderRig) filesKey() string {
	return "-C " + r.tree + " diff --name-only -z origin/main..." + orderHead
}

func (r orderRig) packagesKey(sha string) string {
	return "-C " + r.tree + " grep --no-line-number --no-column --color=never -h -E -e ^package[[:space:]] " + sha +
		" -- :(glob)internal/x/*.go :(exclude,glob)internal/x/*_test.go"
}

func (r orderRig) showKey(sha string) string {
	return "-C " + r.tree + " show --first-parent --format= --unified=0 --no-color --no-ext-diff --no-textconv " + sha +
		" -- :(literal)" + orderSource
}

// wantRefused asserts a denial before the verify tier whose reason holds each of parts.
func (r orderRig) wantRefused(t *testing.T, ans faninmcp.HookAnswer, parts ...string) {
	t.Helper()
	if !ans.Deny || r.verify.calls != 0 {
		t.Fatalf("answer = %+v, verify calls %d; want a denial before verify", ans, r.verify.calls)
	}
	for _, p := range parts {
		if !strings.Contains(ans.Reason, p) {
			t.Errorf("reason lacks %q:\n%s", p, ans.Reason)
		}
	}
}

// wantPassed asserts a push that went on to the verify tier; logged says whether the history was read.
func (r orderRig) wantPassed(t *testing.T, ans faninmcp.HookAnswer, logged bool) {
	t.Helper()
	if ans.Deny || r.verify.calls != 1 {
		t.Errorf("answer = %+v, verify calls %d; want the push let through after verify", ans, r.verify.calls)
	}
	if got := slices.Contains(r.git.ran, r.logKey()); got != logged {
		t.Errorf("history read = %t, want %t; ran %q", got, logged, r.git.ran)
	}
}

func TestPushOrderBroken(t *testing.T) {
	source := orderCommit{sourceSHA, []string{orderSource, orderDocs}}
	tests := []struct {
		name    string
		commits []orderCommit
		cmd     string
	}{
		{"source_first", []orderCommit{source, {secondSHA, []string{orderTest}}}, pushOwn},
		{"no_test_at_all", []orderCommit{source}, pushOwn},
		{"test_and_source_in_one_commit", []orderCommit{{sourceSHA, []string{orderSource, orderTest}}}, pushOwn},
		{"names_the_source_commit_after_docs", []orderCommit{{secondSHA, []string{orderDocs}}, source}, pushOwn},
		{"commits_added_to_a_broken_history", []orderCommit{source, {secondSHA, []string{orderTest}},
			{thirdSHA, []string{orderSource}}}, pushOwn},
		{"push_without_refspec", []orderCommit{source}, "git push 2>&1 | tail -5"},
		{"push_with_a_remote_and_a_redirect", []orderCommit{source}, "git push origin 2>&1"},
		{"head_refspec", []orderCommit{source}, "git push origin HEAD"},
		{"head_to_the_own_branch", []orderCommit{source}, "git push origin HEAD:refs/heads/feat/x"},
		{"the_own_branch_with_all_tags", []orderCommit{source}, "git push --tags origin feat/x"},
		{"a_lease_push", []orderCommit{source}, "git push --force-with-lease origin feat/x"},
		{"a_branch_from_the_shell", []orderCommit{source}, `git push -u origin "$(git branch --show-current)"`},
	}
	for _, tt := range tests {
		t.Run("GD-13_a_push_whose_first_source_change_has_no_test_only_commit_before_it_is_refused_"+tt.name,
			func(t *testing.T) {
				r := newOrderRig(t, tt.commits...)
				r.wantRefused(t, r.command(t, tt.cmd), sourceSHA[:12], orderSource, "test-first order is broken",
					"put the failing tests in a commit of their own before it", "--force-with-lease origin feat/x")
			})
	}
	t.Run("GD-13_a_long_file_list_is_cut", func(t *testing.T) {
		files := []string{orderSource}
		for range 40 {
			files = append(files, orderDocs)
		}
		r := newOrderRig(t, orderCommit{sourceSHA, files})
		r.wantRefused(t, r.command(t, pushOwn), orderSource, "(+11 more files)")
	})
	t.Run("GD-13_a_push_with_a_test_only_commit_first_passes", func(t *testing.T) {
		r := newOrderRig(t, orderCommit{sourceSHA, []string{orderTest}}, orderCommit{secondSHA, []string{orderSource}})
		r.wantPassed(t, r.command(t, pushOwn), true)
	})
}

func TestPushOrderNotNeeded(t *testing.T) {
	broken := orderCommit{sourceSHA, []string{orderSource}}
	for name, commits := range map[string][]orderCommit{
		"a_docs_only_push_passes":  {{sourceSHA, []string{orderDocs}}},
		"a_tests_only_push_passes": {{sourceSHA, []string{orderTest}}},
		"a_merge_from_the_base_does_not_break_the_order": {{sourceSHA, nil}, {secondSHA, []string{orderTest}},
			{thirdSHA, []string{orderSource}}},
		"a_branch_without_commits_passes": nil,
	} {
		t.Run("GD-14_"+name, func(t *testing.T) {
			r := newOrderRig(t, commits...)
			r.wantPassed(t, r.command(t, pushOwn), true)
		})
	}
	t.Run("GD-14_a_push_of_low_risk_paths_only_passes", func(t *testing.T) {
		r := newOrderRig(t, orderCommit{sourceSHA, []string{orderBadge}})
		r.configure([]string{lowRiskPaths})
		r.git.out[r.filesKey()] = orderBadge + "\x00"
		r.wantPassed(t, r.command(t, pushOwn), true)
	})
	t.Run("GD-14_one_file_outside_the_low_risk_paths_is_refused", func(t *testing.T) {
		r := newOrderRig(t, broken)
		r.configure([]string{lowRiskPaths})
		r.git.out[r.filesKey()] = orderBadge + "\x00" + orderSource + "\x00"
		r.wantRefused(t, r.command(t, pushOwn), sourceSHA[:12])
	})
	t.Run("GD-14_a_project_whose_review_reports_no_order_is_not_checked", func(t *testing.T) {
		r := newOrderRig(t, broken)
		r.runs.task.Project = giteaProject
		r.wantPassed(t, r.command(t, pushOwn), false)
	})
	for _, cmd := range []string{"git push origin HEAD:assets/pr-7-x", "git push origin --delete feat/x",
		"git push origin :feat/x", "git push origin v1.2.3", "git push --tags", "git push origin --tags 2>&1"} {
		t.Run("GD-14_a_push_that_sends_no_task_branch_is_not_checked_"+cmd, func(t *testing.T) {
			r := newOrderRig(t, broken)
			r.wantPassed(t, r.command(t, cmd), false)
		})
	}
}

// pureMove makes the only commit of r a rename of orderSource with a pure move trailer.
func (r orderRig) pureMove() (diffKey string) {
	const from, content = "internal/x/w.go", "package x\n\nfunc A() {}\n"
	r.git.out[r.messagesKey()] = sourceSHA + "\nrefactor: x\n\nTest-First: none (pure move)\n\x00"
	diffKey = "-C " + r.tree + " --no-replace-objects diff --no-color --no-ext-diff --no-textconv --no-relative --submodule=short --diff-algorithm=myers " +
		"--src-prefix=a/ --dst-prefix=b/ --find-renames --unified=0 --inter-hunk-context=0 " + sourceSHA +
		"^ " + sourceSHA
	r.git.out[diffKey] = "diff --git a/" + from + " b/" + orderSource + "\nsimilarity index 100%\nrename from " + from +
		"\nrename to " + orderSource + "\n"
	r.git.out["-C "+r.tree+" --no-replace-objects cat-file blob "+sourceSHA+"^:"+from] = content
	r.git.out["-C "+r.tree+" --no-replace-objects cat-file blob "+sourceSHA+":"+orderSource] = content
	return diffKey
}

// TestPushOrderPureMove covers SCENARIOS GD-16: only a commit proved to be a pure move is left out of the order.
func TestPushOrderPureMove(t *testing.T) {
	source := orderCommit{sourceSHA, []string{orderSource}}
	t.Run("GD-16_a_proved_pure_move_goes_on_to_verify", func(t *testing.T) {
		r := newOrderRig(t, source)
		r.pureMove()
		r.wantPassed(t, r.command(t, pushOwn), true)
	})
	t.Run("GD-16_an_unproved_commit_beside_it_is_refused", func(t *testing.T) {
		r := newOrderRig(t, source, orderCommit{secondSHA, []string{orderSource}})
		r.pureMove()
		r.wantRefused(t, r.command(t, pushOwn), secondSHA[:12], "Test-First: none (pure move)")
	})
	t.Run("GD-16_a_free_reason_is_refused_with_the_cause", func(t *testing.T) {
		r := newOrderRig(t, source)
		r.git.out[r.messagesKey()] = sourceSHA + "\nrefactor: x\n\nTest-First: none (pure refactor)\n\x00"
		r.wantRefused(t, r.command(t, pushOwn), sourceSHA[:12], `reason "pure refactor" is not accepted`)
	})
	for _, subject := range []string{"chore(deps): bump x", "ci: cache"} {
		t.Run("GD-16_a_code_change_is_refused_as_"+subject, func(t *testing.T) {
			r := newOrderRig(t, source)
			r.git.out[r.messagesKey()] = sourceSHA + "\n" + subject + "\n\x00"
			r.wantRefused(t, r.command(t, pushOwn), sourceSHA[:12], orderSource)
		})
	}
	t.Run("GD-16_an_unreadable_diff_is_refused_with_the_cause", func(t *testing.T) {
		r := newOrderRig(t, source)
		r.git.errs[r.pureMove()] = errors.New(readFailure)
		r.wantRefused(t, r.command(t, pushOwn), "cannot check the test-first order", readFailure)
	})
}

func TestPushOrderUnreadable(t *testing.T) {
	broken := orderCommit{sourceSHA, []string{orderSource}}
	boom := errors.New(readFailure)
	tests := []struct {
		name string
		set  func(orderRig)
		want string
	}{
		{"history", func(r orderRig) { r.git.errs[r.logKey()] = boom }, readFailure},
		{"pushed_head", func(r orderRig) { r.git.errs[keyVerifyOwn] = boom }, readFailure},
		{"messages", func(r orderRig) { r.git.errs[r.messagesKey()] = boom }, readFailure},
		{"diff_of_a_commit", func(r orderRig) { r.git.errs[r.showKey(sourceSHA)] = boom }, readFailure},
		{"current_branch", func(r orderRig) {
			r.runs.task.Branch = ""
			r.git.errs["branch --show-current"] = boom
		}, readFailure},
		{"low_risk_files", func(r orderRig) {
			r.configure([]string{lowRiskPaths})
			r.git.errs[r.filesKey()] = boom
		}, readFailure},
		{"low_risk_pattern", func(r orderRig) { r.configure([]string{"[a"}) }, "review_skip_paths[0]"},
		{"forge", func(r orderRig) { r.runs.task.Project = testProject }, `forge "gone"`},
	}
	for _, tt := range tests {
		t.Run("GD-15_an_order_that_cannot_be_computed_refuses_the_push_with_the_cause_"+tt.name, func(t *testing.T) {
			r := newOrderRig(t, broken)
			tt.set(r)
			r.wantRefused(t, r.command(t, pushOwn), "cannot check the test-first order", tt.want)
		})
	}
}
