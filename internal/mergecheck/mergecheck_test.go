package mergecheck_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/mergecheck"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

func TestCheck(t *testing.T) {
	argv := mergecheck.Argv("/w", mergecheck.Markers, "HEAD")
	for _, tc := range []struct {
		name  string
		reply testutil.Reply
		want  error
		text  string
	}{
		{"PH-17_a_clean_tree_passes", testutil.Reply{}, nil, ""},
		{"PH-17_a_finding_is_ErrBadMerge_with_the_report", testutil.Reply{ExitCode: 1, Stderr: "a.md:3:<<<<<<< HEAD"},
			mergecheck.ErrBadMerge, "a.md:3"},
		{"PH-17_any_other_exit_is_ErrRun", testutil.Reply{ExitCode: 2, Stderr: "not a work tree"},
			mergecheck.ErrRun, "not a work tree"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := testutil.NewRecordingRunner(t)
			r.Expect(argv, tc.reply)
			err := mergecheck.Check(t.Context(), r, "/w", mergecheck.Markers)
			r.Done()
			if !errors.Is(err, tc.want) || (tc.text != "" && !strings.Contains(err.Error(), tc.text)) {
				t.Errorf("Check = %v, want %v naming %q", err, tc.want, tc.text)
			}
		})
	}
}
