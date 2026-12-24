package github_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/github"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	compareHead = "repos/acme/widget/compare/main..."
	mergeBase   = `"merge_base_commit":{"sha":"base000"}`
	readmeFile  = "README.md"
)

var pullFilesArgv = []string{"gh", api, paginateFlag, "repos/acme/widget/pulls/42/files", jqFlag, ".[].filename"}

var pullAddedArgv = []string{"gh", api, paginateFlag, "repos/acme/widget/pulls/42/files", jqFlag,
	`.[] | select(.status == "added") | .filename`}

func headCompareArgv(head string) []string { return []string{"gh", api, compareHead + head} }

// compareDoc is a compare answer; each entry is "status:filename".
func compareDoc(entries ...string) testutil.Reply {
	files := make([]string, len(entries))
	for i, e := range entries {
		status, name, _ := strings.Cut(e, ":")
		files[i] = fmt.Sprintf(`{"filename":%q,"status":%q}`, name, status)
	}
	return testutil.Reply{Stdout: "{" + mergeBase + `,"files":[` + strings.Join(files, ",") + "]}"}
}

func manyEntries(n int) []string {
	entries := make([]string, n)
	for i := range entries {
		entries[i] = fmt.Sprintf("modified:f%03d.go", i)
	}
	return entries
}

// expectCompare records the view of the head and the compare read that follows it.
func expectCompare(t *testing.T, r *testutil.RecordingRunner, reply testutil.Reply) {
	t.Helper()
	r.Expect(viewArgv, viewWithHead(t, headSHA))
	r.Expect(headCompareArgv(headSHA), reply)
}

func TestFiles(t *testing.T) {
	ctx := context.Background()
	three := compareDoc("modified:go.mod", "added:internal/forge/forge.go", "removed:old.go")

	t.Run("SC-41_files_come_from_the_merge_base_of_base_and_head", func(t *testing.T) {
		c, r := newClient(t)
		expectCompare(t, r, three)
		got, err := c.Files(ctx, repo, number)
		if diff := cmp.Diff([]string{"go.mod", "internal/forge/forge.go", "old.go"}, got); err != nil || diff != "" {
			t.Errorf("Files err %v (-want +got):\n%s", err, diff)
		}
	})

	t.Run("SC-41_after_a_force_push_the_list_is_of_the_new_head", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		t.Cleanup(r.Done)
		c := github.New(r, clock.NewManual(start), nil, github.WithReadCache(time.Minute))
		expectCompare(t, r, compareDoc("modified:a.go"))
		for range 2 { // the second read is served from the kept answer
			got, err := c.Files(ctx, repo, number)
			if diff := cmp.Diff([]string{"a.go"}, got); err != nil || diff != "" {
				t.Fatalf("Files err %v (-want +got):\n%s", err, diff)
			}
		}
		r.Expect([]string{"gh", "pr", verbList, flagRepo, repo, flagState, stateOpen, flagLimit, "1000", flagJSON,
			listFields}, testutil.Reply{Stdout: marshal(t, []any{map[string]any{
			"number": number, "title": title, "url": prURL, keyState: "OPEN", "headRefName": headBranch,
			"headRefOid": newHead, "baseRefName": baseBranch,
		}})})
		r.Expect(viewArgv, viewWithHead(t, newHead))
		r.Expect(headCompareArgv(newHead), compareDoc("modified:b.go"))
		if _, err := c.ListOpen(ctx, repo); err != nil {
			t.Fatal(err)
		}
		got, err := c.Files(ctx, repo, number)
		if diff := cmp.Diff([]string{"b.go"}, got); err != nil || diff != "" {
			t.Errorf("Files on the new head err %v (-want +got):\n%s", err, diff)
		}
	})

	t.Run("SC-41_files_of_the_base_are_not_listed", func(t *testing.T) {
		c, r := newClient(t)
		expectCompare(t, r, compareDoc("modified:own.go", "added:own_test.go"))
		got, err := c.Files(ctx, repo, number)
		if diff := cmp.Diff([]string{"own.go", "own_test.go"}, got); err != nil || diff != "" {
			t.Errorf("Files err %v (-want +got):\n%s", err, diff)
		}
	})

	t.Run("SC-41_a_rename_counts_with_its_new_name", func(t *testing.T) {
		c, r := newClient(t)
		expectCompare(t, r, testutil.Reply{Stdout: "{" + mergeBase +
			`,"files":[{"filename":"new.go","previous_filename":"old.go","status":"renamed"}]}`})
		got, err := c.Files(ctx, repo, number)
		if diff := cmp.Diff([]string{"new.go"}, got); err != nil || diff != "" {
			t.Errorf("Files err %v (-want +got):\n%s", err, diff)
		}
	})

	t.Run("SC-41_no_files_is_an_empty_list", func(t *testing.T) {
		c, r := newClient(t)
		expectCompare(t, r, compareDoc())
		if got, err := c.Files(ctx, repo, number); err != nil || got == nil || len(got) != 0 {
			t.Errorf("Files = %#v, %v; want an empty list", got, err)
		}
	})

	t.Run("SC-41_299_files_are_taken_from_the_compare_answer", func(t *testing.T) {
		c, r := newClient(t)
		expectCompare(t, r, compareDoc(manyEntries(299)...))
		if got, err := c.Files(ctx, repo, number); err != nil || len(got) != 299 {
			t.Errorf("Files = %d names, %v; want 299", len(got), err)
		}
	})

	t.Run("SC-41_300_files_fall_back_to_the_pull_request_list", func(t *testing.T) {
		r := testutil.NewRecordingRunner(t)
		t.Cleanup(r.Done)
		var buf strings.Builder
		c := github.New(r, clock.NewManual(start), slog.New(slog.NewTextHandler(&buf, nil)))
		expectCompare(t, r, compareDoc(manyEntries(300)...))
		var paged strings.Builder
		for i := range 310 {
			fmt.Fprintf(&paged, "f%03d.go\n", i)
		}
		r.Expect(pullFilesArgv, testutil.Reply{Stdout: paged.String()})
		got, err := c.Files(ctx, repo, number)
		if err != nil || len(got) != 310 || got[309] != "f309.go" {
			t.Errorf("Files = %d names, %v; want the 310 of the pull request list", len(got), err)
		}
		if n := strings.Count(buf.String(), "compare answer may be cut"); n != 1 ||
			!strings.Contains(buf.String(), "repo="+repo) || !strings.Contains(buf.String(), "pr=42") {
			t.Errorf("log = %q, want one line naming repo and PR", buf.String())
		}
	})

	t.Run("SC-41_an_empty_line_of_the_fallback_is_unreadable", func(t *testing.T) {
		c, r := newClient(t)
		expectCompare(t, r, compareDoc(manyEntries(300)...))
		r.Expect(pullFilesArgv, testutil.Reply{Stdout: "go.mod\n\n"})
		if got, err := c.Files(ctx, repo, number); !errors.Is(err, forge.ErrUnreadable) || got != nil {
			t.Errorf("Files = %v, %v; want ErrUnreadable", got, err)
		}
	})

	t.Run("SC-41_a_failed_fallback_is_an_error", func(t *testing.T) {
		c, r := newClient(t)
		expectCompare(t, r, compareDoc(manyEntries(300)...))
		r.Expect(pullFilesArgv, testutil.Reply{ExitCode: 1, Stderr: netStderr})
		if got, err := c.Files(ctx, repo, number); !errors.Is(err, forge.ErrNetwork) || got != nil {
			t.Errorf("Files = %v, %v; want ErrNetwork", got, err)
		}
	})

	for name, answer := range map[string]string{
		"SC-41_an_answer_without_files_is_unreadable":            "{" + mergeBase + "}",
		"SC-41_an_answer_without_merge_base_is_unreadable":       `{"files":[]}`,
		"SC-41_a_merge_base_without_an_id_is_unreadable":         `{"merge_base_commit":{},"files":[]}`,
		"SC-41_an_empty_filename_is_unreadable":                  "{" + mergeBase + `,"files":[{"status":"added"}]}`,
		"GH-5_an_answer_that_cannot_be_decoded_is_unreadable":    `{"files":`,
		"GH-5_an_empty_answer_is_unreadable_not_an_empty_change": "",
	} {
		t.Run(name, func(t *testing.T) {
			c, r := newClient(t)
			expectCompare(t, r, testutil.Reply{Stdout: answer})
			if got, err := c.Files(ctx, repo, number); !errors.Is(err, forge.ErrUnreadable) || got != nil {
				t.Errorf("Files = %v, %v; want ErrUnreadable", got, err)
			}
		})
	}

	t.Run("SC-41_a_failed_compare_is_an_error_not_an_empty_list", func(t *testing.T) {
		c, r := newClient(t)
		expectCompare(t, r, testutil.Reply{ExitCode: 1, Stderr: notFoundStderr})
		if got, err := c.Files(ctx, repo, number); !errors.Is(err, forge.ErrNotFound) || got != nil {
			t.Errorf("Files = %v, %v; want ErrNotFound and no fallback read", got, err)
		}
	})

	t.Run("SC-41_a_failed_pr_read_is_an_error", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{ExitCode: 1, Stderr: netStderr})
		if got, err := c.Files(ctx, repo, number); !errors.Is(err, forge.ErrNetwork) || got != nil {
			t.Errorf("Files = %v, %v; want ErrNetwork", got, err)
		}
	})

	t.Run("SC-41_a_rate_limit_is_passed_on", func(t *testing.T) {
		c, r := newClient(t)
		expectCompare(t, r, testutil.Reply{ExitCode: 1, Stderr: fmt.Sprintf(
			"gh: API rate limit exceeded (HTTP 403)\nx-ratelimit-remaining: 0\nx-ratelimit-reset: %d",
			start.Add(time.Hour/2).Unix())})
		var limited *forge.RateLimitedError
		if _, err := c.Files(ctx, repo, number); !errors.As(err, &limited) {
			t.Errorf("err = %v, want a *forge.RateLimitedError", err)
		}
	})
}

func TestAddedFiles(t *testing.T) {
	ctx := context.Background()

	t.Run("SC-41_added_files_are_those_with_status_added", func(t *testing.T) {
		c, r := newClient(t)
		expectCompare(t, r, compareDoc("added:docs/dev/adr/0010-x.md", "modified:"+readmeFile, "renamed:new.go",
			"added:b.go"))
		got, err := c.AddedFiles(ctx, repo, number)
		if diff := cmp.Diff([]string{"docs/dev/adr/0010-x.md", "b.go"}, got); err != nil || diff != "" {
			t.Errorf("AddedFiles err %v (-want +got):\n%s", err, diff)
		}
	})

	t.Run("CH-33_300_files_take_the_added_of_the_pull_request_list", func(t *testing.T) {
		c, r := newClient(t)
		expectCompare(t, r, compareDoc(manyEntries(300)...))
		r.Expect(pullAddedArgv, testutil.Reply{Stdout: "late.go\n"})
		got, err := c.AddedFiles(ctx, repo, number)
		if diff := cmp.Diff([]string{"late.go"}, got); err != nil || diff != "" {
			t.Errorf("AddedFiles err %v (-want +got):\n%s", err, diff)
		}
	})

	t.Run("SC-41_an_empty_added_filename_is_unreadable", func(t *testing.T) {
		c, r := newClient(t)
		expectCompare(t, r, compareDoc("added:"))
		if _, err := c.AddedFiles(ctx, repo, number); !errors.Is(err, forge.ErrUnreadable) {
			t.Errorf("err = %v, want ErrUnreadable", err)
		}
	})
}
