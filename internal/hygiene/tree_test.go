package hygiene_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/hygiene"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// mergeSHA is the MERGE_HEAD a merge in progress answers.
const mergeSHA = "abc\n"

// see SCENARIOS PH-21 to PH-24
func TestTidyTreeInUse(t *testing.T) {
	behind := func(r *testutil.RecordingRunner) {
		r.Expect(git(checkout, "worktree", "list", "--porcelain"), listing())
		r.Expect(git(tree, "fetch", "origin", base, branch), testutil.Reply{})
		r.Expect(git(tree, "rev-list", "--count", remoteHd+".."+remoteBr), testutil.Reply{Stdout: "1\n"})
	}
	mergeRefused := func(r *testutil.RecordingRunner, code int) {
		expectClean(r, tree)
		r.Expect(git(tree, "rev-parse", "HEAD"), testutil.Reply{Stdout: origHead})
		r.Expect(git(tree, "merge", "--no-edit", remoteHd), testutil.Reply{ExitCode: code, Stderr: "refused"})
	}
	merging := testutil.Reply{Stdout: mergeSHA}
	// Every case ends with the last scripted call: a merge, abort or reset after it is an unscripted call.
	for _, tc := range []struct {
		name   string
		script func(r *testutil.RecordingRunner)
		want   hygiene.InUse
	}{
		{"PH-21_changed_files_stop_hygiene_before_any_merge", func(r *testutil.RecordingRunner) {
			r.Expect(statusOf(tree), testutil.Reply{Stdout: " M a.go\nR  old.go -> new.go\nUU docs/b.md\n"})
			r.Expect(mergeHeadOf(tree), testutil.Reply{ExitCode: 1})
		}, hygiene.InUse{Dir: tree, Files: []string{source, "old.go -> new.go", "docs/b.md"}}},
		{"PH-23_a_merge_in_progress_with_no_changed_file_is_never_aborted", func(r *testutil.RecordingRunner) {
			r.Expect(statusOf(tree), testutil.Reply{})
			r.Expect(mergeHeadOf(tree), merging)
		}, hygiene.InUse{Dir: tree, Merging: true}},
		{"PH-23_a_merge_the_worker_began_after_the_check_is_never_aborted", func(r *testutil.RecordingRunner) {
			mergeRefused(r, 128)
			r.Expect(statusOf(tree), testutil.Reply{Stdout: "M  a.go\n"})
			r.Expect(mergeHeadOf(tree), merging)
		}, hygiene.InUse{Dir: tree, Files: []string{source}, Merging: true}},
		{"PH-21_a_file_the_worker_changed_after_the_check_is_the_tree_in_use", func(r *testutil.RecordingRunner) {
			mergeRefused(r, 1)
			r.Expect(mergeHeadOf(tree), testutil.Reply{ExitCode: 1})
			r.Expect(statusOf(tree), testutil.Reply{Stdout: " M a.go\n"})
			r.Expect(mergeHeadOf(tree), testutil.Reply{ExitCode: 1})
		}, hygiene.InUse{Dir: tree, Files: []string{source}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := testutil.NewRecordingRunner(t)
			behind(r)
			tc.script(r)
			rep, err := hygiene.Tidy{Titles: &fakeTitles{}, Runner: r, NumberCheck: true}.Run(context.Background(),
				request(goodTitle))
			r.Done()
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(hygiene.Report{InUse: &tc.want}, rep); diff != "" {
				t.Errorf("report (-want +got):\n%s", diff)
			}
		})
	}

	clean := testutil.Reply{}
	for _, tc := range []struct {
		name         string
		status, head testutil.Reply
	}{
		{"PH-24_a_failed_status_is_an_error_never_clean", testutil.Reply{ExitCode: 128, Stderr: "index file corrupt"}, clean},
		{"PH-24_a_status_line_it_cannot_parse_is_an_error", testutil.Reply{Stdout: "??\n"}, clean},
		{"PH-24_a_failed_merge_head_read_is_an_error", clean, testutil.Reply{ExitCode: 128, Stderr: "not a git repository"}},
		{"PH-24_a_merge_head_read_that_cannot_run_is_an_error", clean, testutil.Reply{Err: errBoom}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := testutil.NewRecordingRunner(t)
			behind(r)
			r.Expect(statusOf(tree), tc.status)
			if cmp.Equal(tc.status, clean) {
				r.Expect(mergeHeadOf(tree), tc.head)
			}
			rep, err := hygiene.Tidy{Titles: &fakeTitles{}, Runner: r}.Run(context.Background(), request(goodTitle))
			r.Done()
			if !errors.Is(err, hygiene.ErrStatus) || rep.InUse != nil || rep.Merged {
				t.Fatalf("Run = %+v, %v; want ErrStatus", rep, err)
			}
		})
	}

	t.Run("PH-24_an_unreadable_merge_head_after_a_failed_merge_aborts_nothing", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		behind(r)
		mergeRefused(r, 1)
		r.Expect(mergeHeadOf(tree), testutil.Reply{ExitCode: 128})
		_, err := hygiene.Tidy{Titles: &fakeTitles{}, Runner: r}.Run(context.Background(), request(goodTitle))
		r.Done()
		if !errors.Is(err, hygiene.ErrStatus) {
			t.Fatalf("err = %v, want ErrStatus", err)
		}
	})
	t.Run("PH-24_an_unreadable_status_after_a_refused_merge_is_an_error", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		behind(r)
		mergeRefused(r, 128)
		r.Expect(statusOf(tree), testutil.Reply{ExitCode: 128})
		_, err := hygiene.Tidy{Titles: &fakeTitles{}, Runner: r}.Run(context.Background(), request(goodTitle))
		r.Done()
		if !errors.Is(err, hygiene.ErrStatus) || !slices.Contains(r.Calls()[len(r.Calls())-1].Argv, "status") {
			t.Fatalf("err = %v, want ErrStatus from the status read", err)
		}
	})
}
