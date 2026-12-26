package main

import (
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/sched"
)

const (
	ocBetaBranch = "oc/fix-beta"
	ocModel      = "cloud/model-x"
	ocHead       = "0123456789abcdef0123456789abcdef01234567"
)

var (
	betaDir   = "/path/to/" + projectBeta
	betaPR    = sched.OCPR{Repo: ghRepo, Number: ghPRNumber}
	ocFetch   = []string{gitBin, "-C", betaDir, gitFetch, "-q", gitOrigin, baseBranch, ghHeadBranch}
	ocBase    = []string{gitBin, "-C", betaDir, "merge-base", "origin/main", ocHead}
	ocFiles   = []string{gitBin, "-C", betaDir, "diff-tree", "-r", "-z", "--no-renames", "--raw", parentHead, ocHead}
	ocDiff    = []string{gitBin, "-C", betaDir, "diff", "origin/main..." + ocHead}
	ocState   = []string{"sudo", "-n", "-u", review.DefaultOCUser, review.DefaultOCSandbox, projectBeta, "--script"}
	ocRunArgv = []string{"timeout", "1800", "sudo", "-n", "-u", review.DefaultOCUser, review.DefaultOCSandbox,
		projectBeta, "--run", "--model", ocModel, "--title", "review PR 7"}
)

// ocSeam builds fanind's opencode delivery and sandbox review over the forges of a fanin config.
func ocSeam(t *testing.T) (ocDelivery, ocReviews, config.Project, *testutil.RecordingRunner) {
	t.Helper()
	f, cfg, r, err := forgeSeam(t, faninConfig(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	p := betaOf(t, cfg)
	p.ReviewKind, p.ReviewModel = config.ReviewKindOpencode, ocModel
	return ocDelivery{forges: f, cfg: cfg.Forges, runner: r}, ocReviews{forges: f, runner: r}, p, r
}

// ocEvents is opencode's JSON event line with text.
func ocEvents(text string) string {
	return `{"type":"text","part":{"text":"` + text + `"}}` + "\n"
}

// see SCENARIOS OC-12
func TestDaemonOpencode(t *testing.T) {
	t.Run("OC-12_schedDeps_passes_the_opencode_delivery_and_review", func(t *testing.T) {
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
		if _, ok := sd.OCDeliver.(ocDelivery); !ok {
			t.Errorf("OCDeliver = %T, want ocDelivery", sd.OCDeliver)
		}
		if _, ok := sd.OCReview.(ocReviews); !ok {
			t.Errorf("OCReview = %T, want ocReviews", sd.OCReview)
		}
	})

	t.Run("OC-12_a_checkout_without_the_aiagent_remote_is_an_error_naming_the_fix", func(t *testing.T) {
		d, _, p, r := ocSeam(t)
		r.Expect([]string{gitBin, "-C", betaDir, gitRemote, gitGetURL, sched.OCRemote},
			testutil.Reply{ExitCode: 2, Stderr: "error: No such remote 'aiagent'"})
		_, err := d.Deliver(t.Context(), p, ocBetaBranch)
		if !errors.Is(err, sched.ErrOCRemote) || !strings.Contains(err.Error(), "git remote add") {
			t.Errorf("Deliver = %v, want ErrOCRemote with the git remote add fix", err)
		}
	})

	t.Run("OC-12_an_unreadable_PR_is_a_review_error_and_posts_nothing", func(t *testing.T) {
		_, rv, p, r := ocSeam(t)
		r.Expect(viewArgv, testutil.Reply{ExitCode: 1, Stderr: ghBadGateway})
		if err := rv.Review(t.Context(), p, betaPR); err == nil {
			t.Error("Review = nil, want the unreadable PR")
		}
	})

	t.Run("OC-12_an_unreadable_verdict_after_the_retry_is_an_error_and_posts_nothing", func(t *testing.T) {
		_, rv, p, r := ocSeam(t)
		r.Expect(viewArgv, testutil.Reply{Stdout: strings.Replace(ghView("SUCCESS"), `"abc123"`, `"`+ocHead+`"`, 1)})
		r.Expect(ocFetch, testutil.Reply{})
		r.Expect(ocBase, testutil.Reply{Stdout: parentHead + "\n"})
		r.Expect(ocFiles, testutil.Reply{})
		r.Expect(ocDiff, testutil.Reply{Stdout: "d\n"})
		r.Expect(ocState, testutil.Reply{Stdout: ocHead + "\n"})
		for range review.MaxTries {
			r.Expect(ocRunArgv, testutil.Reply{Stdout: ocEvents("looks fine")})
			r.Expect(ocState, testutil.Reply{Stdout: ocHead + "\n"})
		}
		if err := rv.Review(t.Context(), p, betaPR); !errors.Is(err, review.ErrUnreadable) {
			t.Errorf("Review = %v, want ErrUnreadable", err)
		}
	})
}
