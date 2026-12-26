package verify

import (
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// baseRange is the diff range of the fake branch.
const baseRange = "origin/main...HEAD"

var ownerDiff = []string{gitProgram, "-c", "core.quotePath=false", gitDiff, "-M", "--src-prefix=a/",
	"--dst-prefix=b/", baseRange}

const (
	hintMakefile = "diff --git a/Makefile b/Makefile\nindex 1..2 100644\n--- a/Makefile\n+++ b/Makefile\n@@ -1 +1 @@\n" +
		"-\tgo vet ./...\n+# nothing\n"
	hintGo = "diff --git a/a.go b/a.go\nindex 1..2 100644\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-a\n+b\n"
)

// see SCENARIOS GD-17
func TestOwnerHintGD16(t *testing.T) {
	hint := func(t *testing.T, runs *fakeRuns, reply testutil.Reply) string {
		t.Helper()
		r := testutil.NewRecordingRunner(t)
		r.Expect(ownerDiff, reply)
		defer r.Done()
		return scopedService(t, r, runs).OwnerHint(t.Context(), "r1", testToken)
	}
	t.Run("GD-17_a_task_without_allowed_paths_hears_which_file_needs_the_go", func(t *testing.T) {
		got := hint(t, scopedRuns(), testutil.Reply{Stdout: hintGo + hintMakefile})
		for _, want := range []string{"Makefile", "owner's go", "PR of their own"} {
			if !strings.Contains(got, want) {
				t.Errorf("hint = %q, want it to hold %q", got, want)
			}
		}
		if strings.Contains(got, "a.go") {
			t.Errorf("hint = %q names a file that needs no go", got)
		}
	})
	t.Run("GD-17_no_protected_file_no_hint", func(t *testing.T) {
		for _, out := range []string{hintGo, ""} {
			if got := hint(t, scopedRuns("a.go"), testutil.Reply{Stdout: out}); got != "" {
				t.Errorf("hint = %q, want none", got)
			}
		}
	})
	t.Run("GD-17_an_unreadable_diff_is_said_not_silent", func(t *testing.T) {
		for name, reply := range map[string]testutil.Reply{gitProgram: {Err: errors.New("no origin/main")}, gitDiff: {Stdout: "junk"}} {
			if got := hint(t, scopedRuns(), reply); !strings.Contains(got, "cannot tell") {
				t.Errorf("%s: hint = %q, want it to say so", name, got)
			}
		}
	})
	t.Run("GD-17_a_run_that_cannot_be_resolved_is_said", func(t *testing.T) {
		s := scopedService(t, testutil.NewRecordingRunner(t), scopedRuns())
		if got := s.OwnerHint(t.Context(), "r1", "wrong"); !strings.Contains(got, "cannot tell") {
			t.Errorf("hint = %q, want it to say so", got)
		}
		gone := scopedService(t, testutil.NewRecordingRunner(t), runsOf(map[model.RunID]string{"r1": "gone"}))
		if got := gone.OwnerHint(t.Context(), "r1", testToken); !strings.Contains(got, "not configured") {
			t.Errorf("hint = %q, want it to name the missing project", got)
		}
	})
	t.Run("GD-17_the_diff_is_read_on_the_project's_host", func(t *testing.T) {
		s := scopedService(t, testutil.NewRecordingRunner(t), scopedRuns())
		s.d.Hosts = nil
		p := project(projAlpha, "box")
		s.d.Config = config.Config{Projects: []config.Project{p}}
		if got := s.OwnerHint(t.Context(), "r1", testToken); !strings.Contains(got, "cannot tell") {
			t.Errorf("hint = %q, want it to say the host cannot be read", got)
		}
	})
}
