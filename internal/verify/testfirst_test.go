package verify

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	tfSource = "Makefile"
	tfTest   = "tests/t.sh"
	tfBranch = "feat/x"
)

var (
	tfLog       = []string{gitProgram, "-C", testTree, "log", "--reverse", "--first-parent", "--diff-merges=off", "--name-only", "--format=\x1e%H", "origin/main.." + HeadRef}
	tfTrailers  = []string{gitProgram, "-C", testTree, "--no-replace-objects", "log", "-z", "--reverse", "--first-parent", "--no-merges", "--format=%H%n%B", "origin/main.." + HeadRef}
	tfBranchArg = []string{gitProgram, "-C", testTree, gitRevParse, "--abbrev-ref", HeadRef}
	tfPushedArg = []string{gitProgram, "-C", testTree, gitRevParse, "--verify", "--quiet", "origin/" + tfBranch}
)

func tfReader(ctx context.Context, r runtime.Runner, p config.Project, dir string) (model.Fact, error) {
	return review.TestFirst(ctx, r, dir, p.Base, HeadRef)
}

func tfCommits(commits ...[]string) testutil.Reply {
	var b strings.Builder
	for i, files := range commits {
		b.WriteString("\x1e" + strings.Repeat(string(rune('a'+i)), 16) + "\n\n" + strings.Join(files, "\n") + "\n")
	}
	return testutil.Reply{Stdout: b.String()}
}

func tfService(t *testing.T, r runtime.Runner, runs *fakeRuns, buf *bytes.Buffer, steps ...config.VerifyStep) *Service {
	t.Helper()
	p := project(projAlpha, config.HostLocal, steps...)
	p.Base = baseMain
	s := newService(t, r, clock.NewManual(time.Time{}), runs, p)
	s.d.Log, s.d.TestFirst = slog.New(slog.NewTextHandler(buf, nil)), tfReader
	return s
}

func tfRuns() *fakeRuns { return runsOf(map[model.RunID]string{"r1": projAlpha}) }

// TestVerifyTestFirstVF63 covers SCENARIOS VF-63: a broken test-first order of an unpushed branch fails before any step.
func TestVerifyTestFirstVF63(t *testing.T) {
	ctx := context.Background()
	t.Run("VF-63_source_and_test_in_one_commit_fails_before_any_step", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(tfLog, tfCommits([]string{tfSource, tfTest}))
		r.Expect(tfTrailers, testutil.Reply{})
		r.Expect(tfBranchArg, testutil.Reply{Stdout: tfBranch + "\n"})
		r.Expect(tfPushedArg, testutil.Reply{ExitCode: 1})
		runs := tfRuns()
		got, err := tfService(t, r, runs, &bytes.Buffer{}, lint).Run(ctx, "r1", testToken)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if diff := cmp.Diff([]model.Attrs{{model.AttrVerifyStep: StepTestFirst}, {model.AttrVerifyOutcome: "fail"}}, runs.attrs); diff != "" {
			t.Errorf("progress attrs (-want +got):\n%s", diff)
		}
		if got.Outcome != faninmcp.OutcomeFail || got.Step != StepTestFirst {
			t.Fatalf("result = %+v, want fail at step %s", got, StepTestFirst)
		}
		for _, want := range []string{"together", "Reorder the commits before you push"} {
			if !strings.Contains(got.Text(), want) {
				t.Errorf("text %q lacks %q", got.Text(), want)
			}
		}
		r.Done()
		if n := len(r.Calls()); n != 4 {
			t.Errorf("%d commands ran, want the four git reads and no step", n)
		}
	})
	t.Run("VF-63_test_before_source_passes_and_the_steps_run", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(tfLog, tfCommits([]string{tfTest}, []string{tfSource}))
		r.Expect(sh("make lint"), testutil.Reply{})
		got, err := tfService(t, r, tfRuns(), &bytes.Buffer{}, lint).Run(ctx, "r1", testToken)
		if err != nil || got.Outcome != faninmcp.OutcomePass || len(got.Passed) != 1 {
			t.Fatalf("Run = %+v, %v, want pass with the step", got, err)
		}
		r.Done()
	})
	t.Run("VF-63_docs_only_and_no_commit_pass", func(t *testing.T) {
		for _, log := range []testutil.Reply{tfCommits([]string{"docs/a.md"}), {}} {
			r := testutil.NewRecordingRunner(t)
			r.Expect(tfLog, log)
			r.Expect(sh("make lint"), testutil.Reply{})
			got, err := tfService(t, r, tfRuns(), &bytes.Buffer{}, lint).Run(ctx, "r1", testToken)
			if err != nil || got.Outcome != faninmcp.OutcomePass {
				t.Fatalf("Run = %+v, %v, want pass", got, err)
			}
			r.Done()
		}
	})
	t.Run("VF-63_a_broken_order_on_a_pushed_branch_passes_with_a_warning", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(tfLog, tfCommits([]string{tfSource}))
		r.Expect(tfTrailers, testutil.Reply{})
		r.Expect(tfBranchArg, testutil.Reply{Stdout: tfBranch + "\n"})
		r.Expect(tfPushedArg, testutil.Reply{Stdout: "abc\n"})
		r.Expect(sh("make lint"), testutil.Reply{})
		var buf bytes.Buffer
		got, err := tfService(t, r, tfRuns(), &buf, lint).Run(ctx, "r1", testToken)
		if err != nil || got.Outcome != faninmcp.OutcomePass {
			t.Fatalf("Run = %+v, %v, want pass", got, err)
		}
		r.Done()
		if !strings.Contains(buf.String(), "test-first order is broken") {
			t.Errorf("log %q lacks the warning", buf.String())
		}
	})
	t.Run("VF-63_an_unreadable_history_is_an_error_and_records_no_outcome", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(tfLog, testutil.Reply{ExitCode: 128})
		runs := tfRuns()
		if _, err := tfService(t, r, runs, &bytes.Buffer{}, lint).Run(ctx, "r1", testToken); err == nil {
			t.Fatal("Run = nil error, want one")
		}
		r.Done()
		if len(runs.notes) != 0 {
			t.Errorf("notes = %v, want none", runs.notes)
		}
	})
	t.Run("VF-63_a_drain_refuses_the_run_before_the_history_is_read", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		ds := drain.New()
		if _, err := ds.BeginVerify("other"); err != nil {
			t.Fatal(err)
		}
		ds.Start()
		s := tfService(t, r, tfRuns(), &bytes.Buffer{}, lint)
		s.d.InFlight = ds
		if _, err := s.Run(ctx, "r1", testToken); !errors.Is(err, drain.ErrDraining) {
			t.Fatalf("Run = %v, want drain.ErrDraining", err)
		}
		if n := len(r.Calls()); n != 0 {
			t.Errorf("%d commands ran in the drain, want none", n)
		}
	})
	t.Run("VF-63_a_service_without_the_reader_does_not_check_the_order", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(sh("make lint"), testutil.Reply{})
		s := tfService(t, r, tfRuns(), &bytes.Buffer{}, lint)
		s.d.TestFirst = nil
		got, err := s.Run(ctx, "r1", testToken)
		if err != nil || got.Outcome != faninmcp.OutcomePass {
			t.Fatalf("Run = %+v, %v, want pass", got, err)
		}
		r.Done()
	})
	t.Run("VF-63_WithTestFirst_adds_the_check_to_a_service_without_it", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(tfLog, tfCommits([]string{tfSource, tfTest}))
		r.Expect(tfTrailers, testutil.Reply{})
		r.Expect(tfBranchArg, testutil.Reply{Stdout: tfBranch + "\n"})
		r.Expect(tfPushedArg, testutil.Reply{ExitCode: 1})
		s := tfService(t, r, tfRuns(), &bytes.Buffer{}, lint)
		s.d.TestFirst = nil
		got, err := s.WithTestFirst(tfReader).Run(ctx, "r1", testToken)
		if err != nil || got.Step != StepTestFirst {
			t.Fatalf("Run = %+v, %v, want fail at %s", got, err, StepTestFirst)
		}
		r.Done()
	})
	t.Run("VF-63_a_project_without_steps_is_checked_then_not_configured", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(tfLog, tfCommits([]string{tfSource, tfTest}))
		r.Expect(tfTrailers, testutil.Reply{})
		r.Expect(tfBranchArg, testutil.Reply{Stdout: tfBranch + "\n"})
		r.Expect(tfPushedArg, testutil.Reply{ExitCode: 1})
		got, err := tfService(t, r, tfRuns(), &bytes.Buffer{}).Run(ctx, "r1", testToken)
		if err != nil || got.Step != StepTestFirst {
			t.Fatalf("Run = %+v, %v, want fail at %s", got, err, StepTestFirst)
		}
		r.Done()
	})
}
