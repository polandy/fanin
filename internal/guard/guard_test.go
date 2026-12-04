package guard

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/verify"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	testRun   = model.RunID("a1-run-1")
	testToken = "secret"
	testTree  = "/work/a1"
	testBase  = "main"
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
}

func (f *fakeVerify) Run(context.Context, model.RunID, string) (faninmcp.VerifyResult, error) {
	f.calls++
	return f.res, f.err
}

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

const (
	keyUnpushed = "rev-list --count @{u}..HEAD"
	dirtyOut    = " M a.go\n"
	stepUnit    = "unit"
)

func cleanGit() *fakeGit {
	return &fakeGit{out: map[string]string{
		"branch --show-current": "feat/x\n", "rev-parse HEAD": "abc\n", "status --porcelain": "",
		keyUnpushed: "0\n", "fetch origin main": "", "rev-list --count HEAD..origin/main": "0\n",
	}, errs: map[string]error{}}
}

type rig struct {
	svc    *Service
	runs   *fakeRuns
	verify *fakeVerify
	git    *fakeGit
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{runs: &fakeRuns{run: model.Run{ID: testRun}, task: model.Task{ID: "a1", Project: "alpha"}},
		verify: &fakeVerify{res: faninmcp.VerifyResult{Outcome: faninmcp.OutcomePass, Passed: []string{"lint"}}},
		git:    cleanGit()}
	cfg := config.Config{Projects: []config.Project{{Name: "alpha", Base: testBase}}}
	svc, err := New(Deps{Config: cfg, Runs: r.runs, Verify: r.verify, Runner: r.git,
		Tree: func(config.Project, model.Task, string) (string, bool) { return testTree, true }})
	if err != nil {
		t.Fatal(err)
	}
	r.svc = svc
	return r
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
		for _, c := range []string{`git commit -m x`, `git add . && git -C . commit -am "x"`} {
			ans := r.command(t, c)
			if !ans.Deny || !strings.Contains(ans.Reason, "never commit on main") {
				t.Errorf("%q: answer = %+v, want a denial", c, ans)
			}
		}
	})

	t.Run("GD-4_commit_on_a_feature_branch_passes", func(t *testing.T) {
		r := newRig(t)
		if ans := r.command(t, "git commit -m x"); ans.Deny {
			t.Errorf("answer = %+v, want it let through", ans)
		}
	})

	t.Run("GD-4_unreadable_branch_denies_the_commit", func(t *testing.T) {
		r := newRig(t)
		r.git.errs["branch --show-current"] = errors.New("boom")
		if ans := r.command(t, "git commit -m x"); !ans.Deny {
			t.Errorf("answer = %+v, want a denial", ans)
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
		"behind":       {key: "rev-list --count HEAD..origin/main", out: "3\n", want: "3 commit(s) behind main"},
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
