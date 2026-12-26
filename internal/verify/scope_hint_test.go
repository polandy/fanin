package verify

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	hintDiff    = "internal/a/x.go\x00docs/y.md\x00"
	badRevision = "fatal: bad revision"
)

// see SCENARIOS SC-57
func TestVerifyScopeHint(t *testing.T) {
	hinted := func(t *testing.T, r *testutil.RecordingRunner, runs *fakeRuns, steps ...config.VerifyStep) *Service {
		t.Helper()
		p := project(projAlpha, config.HostLocal, steps...)
		p.Base, p.ScopeMode = baseMain, config.ScopeAdvise
		return newService(t, r, clock.NewManual(time.Time{}), runs, p)
	}
	outside := func(r *testutil.RecordingRunner) {
		r.Expect(scopeDiff, testutil.Reply{Stdout: hintDiff})
		r.Expect(scopePatch("docs/y.md"), testutil.Reply{})
	}
	t.Run("SC-57_a_path_outside_passes_and_is_named_once", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		outside(r)
		r.Expect(sh("make lint"), testutil.Reply{})
		got, err := hinted(t, r, scopedRuns("internal/a/"), lint).Run(t.Context(), "r1", testToken)
		if err != nil || got.Outcome != faninmcp.OutcomePass || len(got.Passed) != 1 {
			t.Fatalf("Run = %+v, %v, want a pass after the lint step", got, err)
		}
		if n := strings.Count(got.Text(), "docs/y.md"); n != 1 || strings.Contains(got.Text(), "internal/a/x.go") {
			t.Errorf("text %q, want docs/y.md named once and no file inside", got.Text())
		}
	})
	t.Run("SC-57_a_failed_step_still_fails_and_keeps_the_note", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		outside(r)
		r.Expect(sh("make lint"), testutil.Reply{ExitCode: 1})
		got, err := hinted(t, r, scopedRuns("internal/a/"), lint).Run(t.Context(), "r1", testToken)
		if err != nil || got.Outcome != faninmcp.OutcomeFail || got.Step == StepScope || got.Note == "" {
			t.Errorf("Run = %+v, %v, want the lint failure with the note", got, err)
		}
	})
	t.Run("SC-57_a_project_without_steps_returns_the_note_with_the_error", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		outside(r)
		got, err := hinted(t, r, scopedRuns("internal/a/")).Run(t.Context(), "r1", testToken)
		if !errors.Is(err, ErrNotConfigured) || !strings.Contains(got.Note, "docs/y.md") {
			t.Errorf("Run = %+v, %v, want ErrNotConfigured with the note", got, err)
		}
	})
	t.Run("SC-57_an_unreadable_diff_is_an_error", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(scopeDiff, testutil.Reply{Stderr: badRevision, ExitCode: 128})
		if got, err := hinted(t, r, scopedRuns("internal/a/"), lint).Run(t.Context(), "r1", testToken); err == nil {
			t.Errorf("Run = %+v, want an error", got)
		}
	})
	t.Run("SC-65_a_protected_file_outside_still_fails_and_only_it_is_named", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(scopeDiff, testutil.Reply{Stdout: hintDiff + "Makefile\x00"})
		r.Expect(scopePatch("docs/y.md", "Makefile"), testutil.Reply{})
		got, err := hinted(t, r, scopedRuns("internal/a/"), lint).Run(t.Context(), "r1", testToken)
		if err != nil || got.Outcome != faninmcp.OutcomeFail || got.Step != StepScope ||
			!strings.Contains(got.Log, "Makefile") || strings.Contains(got.Log, "docs/y.md") {
			t.Errorf("Run = %+v, %v, want fail at step %s on the Makefile alone", got, err, StepScope)
		}
	})
	t.Run("SC-61_a_learn_task_still_fails", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		outside(r)
		runs := scopedRuns("internal/a/")
		task := runs.runs["r1"]
		task.Labels = []string{model.LabelLearn}
		runs.runs["r1"] = task
		got, err := hinted(t, r, runs, lint).Run(t.Context(), "r1", testToken)
		if err != nil || got.Outcome != faninmcp.OutcomeFail || got.Step != StepScope {
			t.Errorf("Run = %+v, %v, want fail at step %s", got, err, StepScope)
		}
	})
}
