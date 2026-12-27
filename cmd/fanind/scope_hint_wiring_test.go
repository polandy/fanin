package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	hintText  = "add the widget"
	hintToken = "run-secret"
	hintShot  = ".shots/login.png"
)

// hintForge is a GitHub client whose PR changes files; it keeps the statuses posted.
type hintForge struct {
	forge.Forge
	files    []string
	patches  []forge.FilePatch
	statuses []forge.Status
	prErr    error
}

func (f *hintForge) PR(context.Context, string, int) (forge.PR, error) { return hintPR(), f.prErr }

func (f *hintForge) Files(context.Context, string, int) ([]string, error) { return f.files, nil }

func (f *hintForge) Patches(context.Context, string, int) ([]forge.FilePatch, error) {
	return f.patches, nil
}

func (f *hintForge) File(context.Context, string, string, string) ([]byte, error) {
	return nil, forge.ErrNotFound
}

func (f *hintForge) SetTitle(context.Context, string, int, string) error { return nil }

func (f *hintForge) Comments(context.Context, string, int) ([]forge.Comment, error) { return nil, nil }

func (f *hintForge) CommitChecks(context.Context, string, string) ([]forge.Check, error) {
	return nil, nil
}

func (f *hintForge) PostComment(context.Context, string, int, string) (string, error) { return "", nil }

func (f *hintForge) PostStatus(_ context.Context, st forge.Status) error {
	f.statuses = append(f.statuses, st)
	return nil
}

func hintPR() forge.PR {
	return forge.PR{Number: ghPRNumber, Title: "feat: x", State: forge.StateOpen, HeadBranch: ghHeadBranch, HeadSHA: hexHead,
		BaseBranch: baseBranch}
}

// promptRunner answers the commands of a review and keeps everything it was handed.
type promptRunner struct {
	mu   sync.Mutex
	seen strings.Builder
	// review is the answer of the sandboxed reviewer; empty is one without a verdict.
	review string
}

func (r *promptRunner) Run(_ context.Context, c runtime.Cmd) (runtime.Result, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fmt.Fprintf(&r.seen, "%s\n%s\n", strings.Join(c.Argv, " "), c.Stdin)
	out := ""
	switch {
	case strings.Join(c.Argv, " ") == ghLogin:
		out = "octo\n"
	case slices.Contains(c.Argv, gitGetURL):
		out = origin.Stdout
	case slices.Contains(c.Argv, "rev-list"):
		out = hexHead + " " + parentHead + "\n"
	case slices.Contains(c.Argv, "merge-base"):
		out = parentHead + "\n"
	case slices.Contains(c.Argv, "log"):
		out = "\x1e" + hexHead + "\n\nx.go\n"
	case slices.Contains(c.Argv, "--script"):
		out = hexHead + "\n"
	case slices.Contains(c.Argv, "--run"):
		out = ocEvents(cmp.Or(r.review, "looks fine"))
	case c.Argv[0] == kindClaude:
		out = `{"type":"result","subtype":"success","is_error":false,"result":"ok"}`
	}
	return runtime.Result{Stdout: []byte(out)}, nil
}

func (r *promptRunner) text() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.seen.String()
}

// hintSeam is fanind's forges over client in a project with scope_mode advise, and a store whose task t1 runs on internal/.
type hintSeam struct {
	forges *forges
	client *hintForge
	cfg    config.Config
	p      config.Project
	st     *store.Store
	clk    *clock.Manual
	runner *promptRunner
	task   model.Task
}

func newHintSeam(t *testing.T, files ...string) hintSeam {
	t.Helper()
	cfg, err := config.Load(faninConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(cfg.Projects, func(p config.Project) bool { return p.Name == projectBeta })
	cfg.Projects[i].ScopeMode, cfg.Projects[i].Path = config.ScopeAdvise, t.TempDir()
	s := hintSeam{client: &hintForge{files: files}, cfg: cfg, p: cfg.Projects[i], clk: clock.NewManual(t0),
		runner: &promptRunner{}}
	s.st = storetest.Open(t, s.clk)
	if s.forges, err = newForges(cfg, s.runner, func(string) string { return "" }, os.ReadFile, s.clk,
		slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	if s.forges.res, err = forge.NewResolver(map[string]forge.Named{"f": {Kind: forge.KindGitHub, Client: s.client}},
		map[string]string{projectBeta: "f"}); err != nil {
		t.Fatal(err)
	}
	s.task = model.Task{ID: reviewRun.TaskID, Project: projectBeta, Title: "x", Prompt: hintText, Shape: model.ShapePR,
		AllowedPaths: []string{"internal/", adrOld}}
	if err := s.st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, s.task); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, s.task.ID, model.TaskRunning, ""); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: reviewRun.ID, TaskID: s.task.ID, Number: 1, Token: hintToken})
	}); err != nil {
		t.Fatal(err)
	}
	return s
}

// renumbered makes the PR of s also move the task's ADR to the number the task holds (SCENARIOS CH-106).
func (s *hintSeam) renumbered() {
	s.p.ReserveNumbers, s.p.ClashSeries = true, []string{adrSeries}
	s.client.files = append(s.client.files, adrNew)
	s.client.patches = []forge.FilePatch{{Path: adrNew, From: adrOld}}
	s.forges.reservations = fakeReservations{task: s.task.ID, numbers: map[string][]int{adrSeries: {28}}}
}

// promptSkipsRenumbered checks that the prompt names the file outside but not the renumbered ADR.
func (s hintSeam) promptSkipsRenumbered(t *testing.T, err error) {
	t.Helper()
	s.promptNames(t, err)
	if got := s.runner.text(); strings.Contains(got, `"`+adrNew+`"`) {
		t.Errorf("prompt names the renumbered %s as outside (Review err %v):\n%s", adrNew, err, got)
	}
}

// promptNames checks that the reviewer's prompt names the file outside and the task text.
func (s hintSeam) promptNames(t *testing.T, err error) {
	t.Helper()
	if got := s.runner.text(); !strings.Contains(got, `"`+outsideFile+`"`) || !strings.Contains(got, hintText) {
		t.Errorf("prompt misses %s or the task text (Review err %v):\n%s", outsideFile, err, got)
	}
}

// see SCENARIOS SC-58, SC-62, SC-63
func TestDaemonScopeHint(t *testing.T) {
	t.Run("SC-58_the_status_is_green_with_the_number_of_files_outside", func(t *testing.T) {
		s := newHintSeam(t, "internal/new.go", outsideFile)
		v, err := s.forges.PostScope(t.Context(), s.p, ghPRNumber, hexHead, s.task)
		if err != nil || v.State != forge.StatusSuccess || len(s.client.statuses) != 1 {
			t.Fatalf("PostScope = %+v, %v, posted %+v; want one success", v, err, s.client.statuses)
		}
		if got := s.client.statuses[0]; got.State != forge.StatusSuccess ||
			got.Description != fmt.Sprintf(scope.DescriptionAdvised, 1) {
			t.Errorf("status = %+v, want success with one file outside", got)
		}
	})
	t.Run("SC-62_the_claude_review_prompt_names_the_files", func(t *testing.T) {
		s := newHintSeam(t, outsideFile)
		rv := newReviews(s.forges, s.runner, &endedClock{Clock: s.clk}, slog.New(slog.DiscardHandler), s.st, nil)
		_, err := rv.Review(t.Context(), s.p, reviewRun, ghPRNumber, hexHead, "")
		s.promptNames(t, err)
	})
	t.Run("SC-62_the_opencode_review_prompt_names_the_files", func(t *testing.T) {
		s := newHintSeam(t, outsideFile)
		s.p.ReviewModel = ocModel
		err := ocReviews{st: s.st, forges: s.forges, runner: s.runner}.Review(t.Context(), s.p,
			sched.OCPR{Repo: ghRepo, Number: ghPRNumber, TaskID: s.task.ID})
		s.promptNames(t, err)
	})
	t.Run("SC-62_the_claude_review_prompt_skips_a_renumbered_series_file", func(t *testing.T) {
		s := newHintSeam(t, outsideFile)
		s.renumbered()
		rv := newReviews(s.forges, s.runner, &endedClock{Clock: s.clk}, slog.New(slog.DiscardHandler), s.st, nil)
		_, err := rv.Review(t.Context(), s.p, reviewRun, ghPRNumber, hexHead, "")
		s.promptSkipsRenumbered(t, err)
	})
	t.Run("SC-62_the_opencode_review_prompt_skips_a_renumbered_series_file", func(t *testing.T) {
		s := newHintSeam(t, outsideFile)
		s.renumbered()
		s.p.ReviewModel = ocModel
		err := ocReviews{st: s.st, forges: s.forges, runner: s.runner}.Review(t.Context(), s.p,
			sched.OCPR{Repo: ghRepo, Number: ghPRNumber, TaskID: s.task.ID})
		s.promptSkipsRenumbered(t, err)
	})
	t.Run("SC-62_an_unreadable_head_stops_the_opencode_review", func(t *testing.T) {
		s := newHintSeam(t, outsideFile)
		s.client.prErr = forge.ErrNotFound
		err := ocReviews{st: s.st, forges: s.forges, runner: s.runner}.Review(t.Context(), s.p,
			sched.OCPR{Repo: ghRepo, Number: ghPRNumber, TaskID: s.task.ID})
		if got := s.runner.text(); !errors.Is(err, forge.ErrNotFound) || got != "" {
			t.Errorf("Review = %v after the commands %q; want the read error before any command", err, got)
		}
	})
	t.Run("SC-62_a_series_that_cannot_be_read_is_an_error", func(t *testing.T) {
		s := newHintSeam(t, outsideFile)
		s.renumbered()
		s.p.ClashSeries = []string{"no-group"}
		if got, err := s.forges.outsideScope(t.Context(), s.st, s.p, s.task.ID, s.client, ghRepo, ghPRNumber, hexHead); err == nil {
			t.Errorf("outsideScope = %+v, nil; want an error", got)
		}
	})
	t.Run("SC-62_a_review_without_a_store_is_an_error", func(t *testing.T) {
		s := newHintSeam(t, outsideFile)
		if got, err := s.forges.outsideScope(t.Context(), nil, s.p, s.task.ID, s.client, ghRepo, ghPRNumber, hexHead); err == nil {
			t.Errorf("outsideScope = %+v, nil; want an error", got)
		}
	})
	t.Run("SC-63_the_hygiene_names_a_file_checked_in_by_accident", func(t *testing.T) {
		s := newHintSeam(t, hintShot)
		rep, err := s.forges.Tidy(t.Context(), s.p, s.task, hintPR())
		if err != nil || !strings.Contains(strings.Join(rep.Violations, "\n"), hintShot) {
			t.Errorf("Tidy = %+v, %v; want a violation naming %s", rep, err, hintShot)
		}
	})
}

// cancelOnAsk ends a call that waits for the owner, so a question that should not exist fails the test at once.
type cancelOnAsk struct{ cancel context.CancelFunc }

func (c cancelOnAsk) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "waiting for the owner") {
		c.cancel()
	}
	return len(p), nil
}

// see SCENARIOS SC-59
func TestDaemonAskScopeHint(t *testing.T) {
	s := newHintSeam(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	log := slog.New(slog.NewTextHandler(cancelOnAsk{cancel}, nil))
	w, err := workerServices(s.cfg, report.New(s.st, s.clk, log), owner.New(s.st, nil, log), s.st, s.forges, s.runner,
		&fakePushVerify{}, nil, log)
	if err != nil {
		t.Fatal(err)
	}
	a, err := w.ask.Ask(ctx, reviewRun.ID, hintToken, faninmcp.Ask{Question: "may I change it?", Recommended: 1,
		Options:    []faninmcp.AskOption{{Label: model.ScopeWiden}, {Label: model.ScopeLeave}},
		WidenPaths: []string{outsideFile}})
	if want := fmt.Sprintf(faninmcp.AskScopeHintFmt, outsideFile); err != nil || !a.Routine || a.Answer != want {
		t.Errorf("Ask = %+v, %v; want the routine answer %q", a, err, want)
	}
	if qs, err := s.st.TaskQuestions(t.Context(), s.task.ID); err != nil || len(qs) != 0 {
		t.Errorf("questions = %+v, %v; want none", qs, err)
	}
}
