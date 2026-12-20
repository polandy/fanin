package hygiene_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/clash"
	"github.com/polandy/fanin/internal/hygiene"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	migBody  = "Adds migration 0082 for the task phase.\n"
	migFile  = "internal/store/migrations/0083_task_phase.sql"
	migDup   = "internal/store/migrations/0083_b.sql"
	migOther = "internal/store/migrations/0084_other.sql"
)

func defaultSeries(t *testing.T) []clash.Series {
	t.Helper()
	s, err := clash.ParseSeries(nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// see SCENARIOS PH-18
func TestBodyNumbers(t *testing.T) {
	for _, tc := range []struct {
		name    string
		body    string
		changed []string
		added   string
		want    string
	}{
		{"PH-18_body_0082_diff_0083_is_returned", migBody, []string{migFile}, "", "migration 0082"},
		{"PH-18_matching_migration_number_passes", "Adds migration 0083.", []string{migFile}, "", ""},
		{"PH-18_stale_file_name_is_returned", "Adds `0082_task_phase.sql`.", []string{migFile}, "", "0082_task_phase.sql"},
		{"PH-18_matching_file_name_passes", "Adds internal/store/migrations/0083_task_phase.sql.", []string{migFile}, "", ""},
		{"PH-18_stale_adr_number_is_returned", "New ADR-0014 for the gate.", []string{"docs/dev/adr/0015-gate.md"}, "", "adr 0014"},
		{"PH-18_missing_scenario_is_returned", "Adds scenarios GH-92 and GH-93.", []string{"docs/dev/scenarios/GH-github-gate.md"},
			"**GH-92**\n", "GH-93"},
		{"PH-18_present_scenarios_pass", "Adds scenarios GH-92 and UI-R34.", []string{"docs/dev/scenarios/GH-github-gate.md"},
			"**GH-92**\n**UI-R34**\n", ""},
		{"PH-18_a_line_that_adds_nothing_is_not_read", "Builds on migration 0082 (merged).", []string{migFile}, "", ""},
		{"PH-18_a_number_with_no_series_file_in_the_diff_is_not_read", "Adds migration 0082.", []string{"a.go"}, "", ""},
		{"PH-18_empty_body_passes", "", []string{migFile}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := strings.Join(hygiene.BodyNumbers(tc.body, defaultSeries(t), tc.changed, tc.added), "\n")
			if tc.want == "" && got != "" {
				t.Fatalf("BodyNumbers = %q, want none", got)
			}
			if !strings.Contains(got, tc.want) {
				t.Fatalf("BodyNumbers = %q, want it to name %q", got, tc.want)
			}
		})
	}
}

// see SCENARIOS PH-19
func TestDuplicates(t *testing.T) {
	base := []string{"internal/store/migrations/0083_a.sql"}
	for _, tc := range []struct {
		name string
		head []string
		want string
	}{
		{"PH-19_duplicate_version_after_a_main_merge_is_returned",
			[]string{base[0], migDup}, "0083"},
		{"PH-19_distinct_versions_pass", []string{base[0], migOther}, ""},
		{"PH-19_a_duplicate_already_on_main_is_not_the_branchs", []string{base[0], migDup}[:1], ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := strings.Join(hygiene.Duplicates(defaultSeries(t), tc.head, base), "\n")
			if tc.want == "" && got != "" || !strings.Contains(got, tc.want) {
				t.Fatalf("Duplicates = %q, want %q", got, tc.want)
			}
		})
	}
	t.Run("PH-19_a_duplicate_on_main_itself_is_left_alone", func(t *testing.T) {
		both := []string{base[0], migDup}
		if got := hygiene.Duplicates(defaultSeries(t), both, both); len(got) != 0 {
			t.Fatalf("Duplicates = %q, want none", got)
		}
	})
}

// see SCENARIOS PH-18, PH-19
func TestTidyNumbers(t *testing.T) {
	ctx := context.Background()
	remoteBase := "origin/" + base
	script := func(r *testutil.RecordingRunner, headTree, diff, patch string) {
		r.Expect(git(checkout, "worktree", "list", "--porcelain"), listing())
		r.Expect(git(tree, "fetch", "origin", base, branch), testutil.Reply{})
		r.Expect(git(tree, "rev-list", "--count", remoteHd+".."+remoteBase), testutil.Reply{Stdout: "0\n"})
		r.Expect(git(checkout, "worktree", "list", "--porcelain"), listing())
		r.Expect(git(tree, "ls-tree", "-r", "--name-only", remoteHd), testutil.Reply{Stdout: headTree})
		r.Expect(git(tree, "ls-tree", "-r", "--name-only", remoteBase), testutil.Reply{Stdout: migOther + "\n"})
		if diff != "" {
			r.Expect(git(tree, "diff", "--name-only", "--no-renames", remoteBase+"..."+remoteHd), testutil.Reply{Stdout: diff})
			r.Expect(git(tree, "diff", "-U0", "--no-renames", remoteBase+"..."+remoteHd), testutil.Reply{Stdout: patch})
		}
	}
	run := func(r *testutil.RecordingRunner, body string) (hygiene.Report, error) {
		req := request(goodTitle)
		req.Head.Body = body
		return hygiene.Tidy{Titles: &fakeTitles{}, Runner: r, NumberCheck: true}.Run(ctx, req)
	}

	t.Run("PH-18_a_stale_body_number_becomes_a_violation", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		script(r, migOther+"\n"+migFile+"\n", migFile+"\n", "+++ b/x\n+create table x;\n")
		rep, err := run(r, migBody)
		r.Done()
		if err != nil || !strings.Contains(strings.Join(rep.Violations, "\n"), "migration 0082") {
			t.Fatalf("Run = %+v, %v; want the 0082 mismatch", rep, err)
		}
	})

	t.Run("PH-18_a_matching_body_has_no_violation", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		script(r, migOther+"\n"+migFile+"\n", migFile+"\n", "+create table x;\n")
		rep, err := run(r, "Adds migration 0083.")
		r.Done()
		if err != nil || len(rep.Violations) != 0 {
			t.Fatalf("Run = %+v, %v; want no violation", rep, err)
		}
	})

	t.Run("PH-19_a_duplicate_version_at_the_head_becomes_a_violation", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		script(r, migOther+"\ninternal/store/migrations/0084_mine.sql\n", "", "")
		rep, err := run(r, "")
		r.Done()
		if err != nil || !strings.Contains(strings.Join(rep.Violations, "\n"), "0084") {
			t.Fatalf("Run = %+v, %v; want the 0084 duplicate", rep, err)
		}
	})

	t.Run("PH-19_an_unreadable_tree_is_an_error_never_a_pass", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(git(checkout, "worktree", "list", "--porcelain"), listing())
		r.Expect(git(tree, "fetch", "origin", base, branch), testutil.Reply{})
		r.Expect(git(tree, "rev-list", "--count", remoteHd+".."+remoteBase), testutil.Reply{Stdout: "0\n"})
		r.Expect(git(checkout, "worktree", "list", "--porcelain"), listing())
		r.Expect(git(tree, "ls-tree", "-r", "--name-only", remoteHd), testutil.Reply{Err: errBoom})
		_, err := run(r, migBody)
		r.Done()
		if !errors.Is(err, hygiene.ErrGit) {
			t.Fatalf("Run error = %v, want ErrGit", err)
		}
	})

	t.Run("PH-18_an_unreadable_diff_is_an_error_never_a_pass", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		script(r, migFile+"\n", "", "")
		r.Expect(git(tree, "diff", "--name-only", "--no-renames", remoteBase+"..."+remoteHd), testutil.Reply{Err: errBoom})
		_, err := run(r, migBody)
		r.Done()
		if !errors.Is(err, hygiene.ErrGit) {
			t.Fatalf("Run error = %v, want ErrGit", err)
		}
	})

	t.Run("PH-18_a_branch_without_a_worktree_is_left_alone", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		r.Expect(git(checkout, "worktree", "list", "--porcelain"), testutil.Reply{Stdout: "worktree " + checkout + "\nbranch refs/heads/main\n"})
		r.Expect(git(checkout, "worktree", "list", "--porcelain"), testutil.Reply{Stdout: "worktree " + checkout + "\nbranch refs/heads/main\n"})
		rep, err := run(r, migBody)
		r.Done()
		if err != nil || len(rep.Violations) != 0 {
			t.Fatalf("Run = %+v, %v; want nothing", rep, err)
		}
	})
}
