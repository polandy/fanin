package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/sched"
)

var reviewRun = model.Run{ID: "t1-1", TaskID: "t1"}

// reviewHead is the head the gate read for the review.
const reviewHead = "abc1234"

// reviewSeam builds fanind's reviewer over the forges of dir on a recording runner.
func reviewSeam(t *testing.T, dir string, env map[string]string) (*reviews, config.Config, *testutil.RecordingRunner) {
	t.Helper()
	f, cfg, r, err := forgeSeam(t, dir, env)
	if err != nil {
		t.Fatal(err)
	}
	return newReviews(f, r, clock.NewManual(t0), slog.New(slog.DiscardHandler), nil, nil), cfg, r
}

// see SCENARIOS OC-3
func TestDaemonReviewer(t *testing.T) {
	t.Run("OC-3_schedDeps_passes_the_reviewer", func(t *testing.T) {
		cfg, err := config.Load(faninConfig(t))
		if err != nil {
			t.Fatal(err)
		}
		d := deps{getenv: func(string) string { return "" }, clock: clock.NewManual(t0),
			runner: testutil.NewRecordingRunner(t),
			workers: func(config.Config, *slog.Logger) (runtime.WorkerRuntime, sched.Picker) {
				return idleWorkers{}, idleWorkers{}
			}}
		sd, err := schedDeps(cfg, nil, nil, slog.New(slog.DiscardHandler), d)
		if err != nil {
			t.Fatal(err)
		}
		rv, ok := sd.Reviewer.(*reviews)
		if !ok {
			t.Fatalf("Reviewer = %T, want *reviews", sd.Reviewer)
		}
		if want := review.Texts(filepath.Join(cfg.StateDir(), reviewTextsDir)); rv.forges.texts != want {
			t.Errorf("review texts in %q, want %q", rv.forges.texts, want)
		}
	})

	t.Run("OC-3_a_review_reads_the_PR_of_the_origin_repo_and_an_unreadable_PR_posts_nothing", func(t *testing.T) {
		rv, cfg, r := reviewSeam(t, faninConfig(t), nil)
		r.Expect(originArgv, origin)
		r.Expect(viewArgv, testutil.Reply{ExitCode: 1, Stderr: ghBadGateway})
		if _, err := rv.Review(t.Context(), betaOf(t, cfg), reviewRun, ghPRNumber, reviewHead, ""); err == nil {
			t.Error("Review = nil, want the unreadable PR")
		}
	})

	t.Run("OC-3_a_project_without_review_model_is_an_error_before_any_forge_call", func(t *testing.T) {
		rv, cfg, r := reviewSeam(t, faninConfig(t), nil)
		r.Expect(originArgv, origin)
		p := betaOf(t, cfg)
		p.ReviewModel = ""
		if _, err := rv.Review(t.Context(), p, reviewRun, ghPRNumber, reviewHead, ""); !errors.Is(err, runtime.ErrInvalidSpec) {
			t.Errorf("Review = %v, want ErrInvalidSpec", err)
		}
	})

	t.Run("OC-3_an_unreadable_origin_is_an_error", func(t *testing.T) {
		rv, cfg, r := reviewSeam(t, faninConfig(t), nil)
		r.Expect(originArgv, testutil.Reply{ExitCode: 128, Stderr: notARepo})
		if _, err := rv.Review(t.Context(), betaOf(t, cfg), reviewRun, ghPRNumber, reviewHead, ""); err == nil {
			t.Error("Review = nil, want the unreadable origin")
		}
	})

	t.Run("OC-3_a_gitea_project_is_not_reviewed_and_runs_nothing", func(t *testing.T) {
		dir := faninConfig(t)
		forges := "forges:\n  github:\n    kind: github\n    token_env: GH_TOKEN\n" +
			"  forgejo:\n    kind: gitea\n    url: https://git.example.com\n    token_env: TEST_GITEA_TOKEN\n"
		if err := os.WriteFile(filepath.Join(dir, "forges.yaml"), []byte(forges), 0o600); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, "projects", projectBeta+".yaml")
		body, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		body = []byte(strings.Replace(string(body), "forge: github", "forge: forgejo", 1))
		if err := os.WriteFile(file, body, 0o600); err != nil {
			t.Fatal(err)
		}
		rv, cfg, _ := reviewSeam(t, dir, map[string]string{"TEST_GITEA_TOKEN": "x"})
		if _, err := rv.Review(t.Context(), betaOf(t, cfg), reviewRun, ghPRNumber, reviewHead, ""); !errors.Is(err, forge.ErrInvalidRequest) {
			t.Errorf("Review = %v, want ErrInvalidRequest", err)
		}
	})

	t.Run("OC-10_render_checks_reach_the_review_config_and_a_bad_one_runs_nothing", func(t *testing.T) {
		const shots = "shots"
		p := config.Project{ReviewSkill: "/pr-review", ReviewModel: "sonnet", ReviewTimeout: config.Duration(time.Minute),
			ReviewChecks: []config.ReviewCheck{{Kind: config.ReviewCheckRender, Artifact: shots, Widths: []int{1280, 390},
				MaxFiles: 4, MaxBytes: 1000}}, ReviewScreenshotHosts: []string{"img.example"}}
		got, err := reviewConfig(p)
		if err != nil {
			t.Fatal(err)
		}
		want := review.Config{Skill: "/pr-review", Model: "sonnet", Timeout: time.Minute, Render: []review.RenderCheck{
			{Artifact: shots, Widths: []int{1280, 390}, MaxFiles: 4, MaxBytes: 1000}}, ScreenshotHosts: []string{"img.example"}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("config (-want +got):\n%s", diff)
		}
		p.ReviewChecks[0].Kind = "lint"
		if _, err := reviewConfig(p); !errors.Is(err, runtime.ErrInvalidSpec) {
			t.Errorf("unknown kind: err = %v, want ErrInvalidSpec", err)
		}
		rv, cfg, r := reviewSeam(t, faninConfig(t), nil)
		r.Expect(originArgv, origin)
		beta := betaOf(t, cfg)
		beta.ReviewChecks = []config.ReviewCheck{{Kind: config.ReviewCheckRender, Artifact: shots}}
		if _, err := rv.Review(t.Context(), beta, reviewRun, ghPRNumber, reviewHead, ""); !errors.Is(err, runtime.ErrInvalidSpec) {
			t.Errorf("Review = %v, want ErrInvalidSpec", err)
		}
	})
}

// see SCENARIOS OC-50
func TestDaemonAccept(t *testing.T) {
	t.Run("OC-50_an_unreadable_origin_is_an_error_and_posts_nothing", func(t *testing.T) {
		rv, cfg, r := reviewSeam(t, faninConfig(t), nil)
		r.Expect(originArgv, testutil.Reply{ExitCode: 128, Stderr: notARepo})
		if err := rv.Accept(t.Context(), betaOf(t, cfg), ghPRNumber, reviewHead); err == nil {
			t.Error("Accept = nil, want the unreadable origin")
		}
	})
	acceptArgv := []string{"gh", "api", "--method", "POST", "repos/acme/beta/statuses/" + reviewHead, "-f",
		"state=success", "-f", "context=fanin/review", "-f", "description=" + review.AcceptText}
	t.Run("OC-50_a_refused_status_post_is_an_error_naming_the_head", func(t *testing.T) {
		rv, cfg, r := reviewSeam(t, faninConfig(t), nil)
		r.Expect(originArgv, origin)
		r.Expect(acceptArgv, testutil.Reply{ExitCode: 1, Stderr: ghBadGateway})
		err := rv.Accept(t.Context(), betaOf(t, cfg), ghPRNumber, reviewHead)
		if err == nil || !strings.Contains(err.Error(), reviewHead) {
			t.Errorf("Accept = %v, want an error naming the head %s", err, reviewHead)
		}
	})
	t.Run("OC-50_posts_fanin_review_success_on_the_head", func(t *testing.T) {
		rv, cfg, r := reviewSeam(t, faninConfig(t), nil)
		r.Expect(originArgv, origin)
		r.Expect(acceptArgv, testutil.Reply{})
		if err := rv.Accept(t.Context(), betaOf(t, cfg), ghPRNumber, reviewHead); err != nil {
			t.Errorf("Accept = %v, want nil", err)
		}
	})
}

// fakeRelease records the resources the reaper's removal is asked to release.
type fakeRelease struct {
	kind    model.ResourceKind
	locator string
	err     error
}

func (f *fakeRelease) Release(_ context.Context, _ config.Project, kind model.ResourceKind, locator string) error {
	f.kind, f.locator = kind, locator
	return f.err
}

// see SCENARIOS RP-22
func TestClearThroughReaperRP22(t *testing.T) {
	p := config.Project{Name: project, Path: "/srv/alpha"}
	t.Run("RP-22_clear_releases_the_review_worktree_through_the_reaper_removal", func(t *testing.T) {
		rv, _, _ := reviewSeam(t, faninConfig(t), nil)
		f := &fakeRelease{}
		rv.rm = f
		if err := rv.Clear(t.Context(), p, 42); err != nil {
			t.Fatalf("Clear: %v", err)
		}
		if f.kind != model.ResourceReviewWorktree || f.locator != review.Worktree(p.Path, 42) {
			t.Errorf("released %s %s, want the review worktree of PR 42", f.kind, f.locator)
		}
	})
	t.Run("RP-22_a_failed_release_is_an_error", func(t *testing.T) {
		rv, _, _ := reviewSeam(t, faninConfig(t), nil)
		f := &fakeRelease{err: errors.New("busy")}
		rv.rm = f
		if err := rv.Clear(t.Context(), p, 42); !errors.Is(err, f.err) {
			t.Errorf("Clear = %v, want the release error", err)
		}
	})
}

// see SCENARIOS OC-63
func TestDaemonFacts(t *testing.T) {
	t.Run("OC-63_the_facts_of_the_current_head_come_from_the_project_checkout", func(t *testing.T) {
		rv, cfg, r := reviewSeam(t, faninConfig(t), nil)
		p := betaOf(t, cfg)
		view := strings.Replace(ghView("SUCCESS"), `"headRefOid":"abc123"`, `"headRefOid":"`+reviewHead+`"`, 1)
		r.Expect(originArgv, origin)
		r.Expect(viewArgv, testutil.Reply{Stdout: view})
		r.Expect([]string{gitProgram, "-C", p.Path, "fetch", "-q", "origin", baseBranch, ghHeadBranch}, testutil.Reply{})
		r.Expect([]string{gitProgram, "-C", p.Path, "log", "--reverse", "--first-parent", "--diff-merges=off", nameOnlyFlag, "--format=\x1e%H",
			"origin/main.." + reviewHead}, testutil.Reply{Stdout: "\x1e1111111\n\nx_test.go\n\x1e2222222\n\nx.go\n"})
		head, facts, err := rv.Facts(t.Context(), p, ghPRNumber)
		if err != nil {
			t.Fatalf("Facts: %v", err)
		}
		if head != reviewHead || len(facts) != 1 || facts[0].Name != model.FactTestFirst || !facts[0].Pass {
			t.Errorf("Facts = %q, %+v; want head %s and a passing %s", head, facts, reviewHead, model.FactTestFirst)
		}
	})
	t.Run("OC-63_an_unreadable_PR_is_an_error", func(t *testing.T) {
		rv, cfg, r := reviewSeam(t, faninConfig(t), nil)
		r.Expect(originArgv, origin)
		r.Expect(viewArgv, testutil.Reply{ExitCode: 1, Stderr: ghBadGateway})
		if _, _, err := rv.Facts(t.Context(), betaOf(t, cfg), ghPRNumber); err == nil {
			t.Error("Facts = nil error, want the unreadable PR")
		}
	})
	t.Run("OC-63_an_unreadable_origin_is_an_error", func(t *testing.T) {
		rv, cfg, r := reviewSeam(t, faninConfig(t), nil)
		r.Expect(originArgv, testutil.Reply{ExitCode: 128, Stderr: notARepo})
		if _, _, err := rv.Facts(t.Context(), betaOf(t, cfg), ghPRNumber); err == nil {
			t.Error("Facts = nil error, want the unreadable origin")
		}
	})
	t.Run("OC-63_a_bad_review_check_is_an_error", func(t *testing.T) {
		rv, cfg, r := reviewSeam(t, faninConfig(t), nil)
		r.Expect(originArgv, origin)
		p := betaOf(t, cfg)
		p.ReviewChecks = []config.ReviewCheck{{Kind: "lint"}}
		if _, _, err := rv.Facts(t.Context(), p, ghPRNumber); !errors.Is(err, runtime.ErrInvalidSpec) {
			t.Errorf("Facts = %v, want ErrInvalidSpec", err)
		}
	})
	t.Run("OC-63_a_gitea_project_has_no_facts", func(t *testing.T) {
		dir := faninConfig(t)
		forges := "forges:\n  github:\n    kind: github\n    token_env: GH_TOKEN\n" +
			"  forgejo:\n    kind: gitea\n    url: https://git.example.com\n    token_env: TEST_GITEA_TOKEN\n"
		if err := os.WriteFile(filepath.Join(dir, "forges.yaml"), []byte(forges), 0o600); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, "projects", projectBeta+".yaml")
		body, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		body = []byte(strings.Replace(string(body), "forge: github", "forge: forgejo", 1))
		if err := os.WriteFile(file, body, 0o600); err != nil {
			t.Fatal(err)
		}
		rv, cfg, _ := reviewSeam(t, dir, map[string]string{"TEST_GITEA_TOKEN": "x"})
		if _, _, err := rv.Facts(t.Context(), betaOf(t, cfg), ghPRNumber); !errors.Is(err, forge.ErrInvalidRequest) {
			t.Errorf("Facts = %v, want ErrInvalidRequest", err)
		}
	})
	t.Run("OC-63_an_unknown_project_is_an_error", func(t *testing.T) {
		rv, _, _ := reviewSeam(t, faninConfig(t), nil)
		if _, _, err := rv.Facts(t.Context(), config.Project{Name: unknownProject}, ghPRNumber); err == nil {
			t.Error("Facts = nil error, want the unknown project")
		}
	})
}

// The flag and project of the facts tests.
const (
	nameOnlyFlag   = "--name-only"
	unknownProject = "no-such-project"
)
