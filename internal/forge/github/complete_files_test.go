package github_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/github"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

var _ forge.CompleteFiles = (*github.Client)(nil)

var (
	countArgv    = []string{"gh", api, "repos/acme/widget/pulls/42", jqFlag, ".changed_files"}
	completeArgv = []string{"gh", api, paginateFlag, pullFilesArgv[3], jqFlag,
		".[] | {filename, status, previous_filename} | @json"}
)

// see SCENARIOS QL-64
func TestCompleteFilesQL64(t *testing.T) {
	const (
		added   = `{"filename":"ü.go","status":"added","previous_filename":null}` + "\n"
		renamed = `{"filename":"moved.go","status":"renamed","previous_filename":"Makefile"}` + "\n"
	)
	read := func(t *testing.T, count, list testutil.Reply) ([]forge.FileChange, error) {
		t.Helper()
		c, r := newClient(t)
		r.Expect(countArgv, count)
		if count.ExitCode == 0 && count.Stdout != "x\n" {
			r.Expect(completeArgv, list)
		}
		return c.CompleteFiles(context.Background(), repo, number)
	}
	t.Run("QL-64_lists_every_path_and_the_old_path_of_a_rename", func(t *testing.T) {
		got, err := read(t, testutil.Reply{Stdout: "2\n"}, testutil.Reply{Stdout: added + renamed})
		want := []forge.FileChange{{Path: "ü.go", Status: forge.StatusAdded}, {Path: "moved.go", From: "Makefile", Status: "renamed"}}
		if diff := cmp.Diff(want, got); err != nil || diff != "" {
			t.Errorf("CompleteFiles err %v (-want +got):\n%s", err, diff)
		}
	})
	fail := testutil.Reply{ExitCode: 1, Stderr: netStderr}
	for name, tc := range map[string]struct {
		count, list testutil.Reply
		want        error
	}{
		"a_cut_list":                    {testutil.Reply{Stdout: "3\n"}, testutil.Reply{Stdout: added + renamed}, forge.ErrUnreadable},
		"a_count_that_is_no_number":     {testutil.Reply{Stdout: "x\n"}, testutil.Reply{}, forge.ErrUnreadable},
		"a_count_that_cannot_be_read":   {fail, testutil.Reply{}, forge.ErrNetwork},
		"a_list_that_cannot_be_read":    {testutil.Reply{Stdout: "1\n"}, fail, forge.ErrNetwork},
		"prose":                         {testutil.Reply{Stdout: "1\n"}, testutil.Reply{Stdout: "oops\n"}, forge.ErrUnreadable},
		"an_empty_path":                 {testutil.Reply{Stdout: "1\n"}, testutil.Reply{Stdout: `{"filename":"","status":"added"}` + "\n"}, forge.ErrUnreadable},
		"a_rename_without_its_old_path": {testutil.Reply{Stdout: "1\n"}, testutil.Reply{Stdout: `{"filename":"b","status":"renamed"}` + "\n"}, forge.ErrUnreadable},
	} {
		t.Run("QL-64_"+name+"_is_an_error", func(t *testing.T) {
			if got, err := read(t, tc.count, tc.list); !errors.Is(err, tc.want) || got != nil {
				t.Errorf("CompleteFiles = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

// see SCENARIOS QL-64
func TestPatchesTooLargeQL64(t *testing.T) {
	for name, stderr := range map[string]string{
		"files": "could not find pull request diff: HTTP 406: Sorry, the diff exceeded the maximum number of files (300).",
		"lines": "HTTP 406: Sorry, the diff exceeded the maximum number of lines (20000)\nPullRequest.diff too_large",
	} {
		t.Run("QL-64_a_diff_refused_for_its_size_is_too_large_"+name, func(t *testing.T) {
			c, r := newClient(t)
			r.Expect([]string{"gh", "pr", "diff", "42", flagRepo, repo}, testutil.Reply{ExitCode: 1, Stderr: stderr})
			if _, err := c.Patches(context.Background(), repo, number); !errors.Is(err, forge.ErrTooLarge) {
				t.Errorf("err = %v, want ErrTooLarge", err)
			}
		})
	}
}
