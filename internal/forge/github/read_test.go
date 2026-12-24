package github_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/github"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// expectedContext is a required status context nobody posted.
const expectedContext = "deploy"

// notFoundStderr is the gh error of a missing PR.
const notFoundStderr = "gh: Not Found (HTTP 404)"

const (
	jqFlag       = "--jq"
	paginateFlag = "--paginate"
)

func TestPR(t *testing.T) {
	t.Run("GH-14_view_reads_head_branch_sha_mergeable_and_checks", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		got, err := c.PR(context.Background(), repo, number)
		if err != nil {
			t.Fatal(err)
		}
		want := forge.PR{
			Repo: repo, Number: number, Title: title, Body: prBody, URL: "https://github.com/acme/widget/pull/42",
			State: forge.StateOpen, Mergeable: forge.MergeableYes, HeadBranch: headBranch, HeadSHA: headSHA,
			BaseBranch: baseBranch,
			Checks: []forge.Check{
				{Name: "ci", State: forge.CheckSuccess, UpdatedAt: time.Date(2026, 11, 25, 9, 5, 0, 0, time.UTC),
					StartedAt: time.Date(2026, 11, 25, 9, 0, 0, 0, time.UTC)},
				{Name: "lint", State: forge.CheckPending, UpdatedAt: time.Date(2026, 11, 25, 9, 1, 0, 0, time.UTC),
					StartedAt: time.Date(2026, 11, 25, 9, 1, 0, 0, time.UTC)},
				{Name: reviewContext, State: forge.CheckSuccess, UpdatedAt: time.Date(2026, 11, 25, 9, 6, 0, 0, time.UTC),
					Description: reviewText},
			},
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("PR (-want +got):\n%s", diff)
		}
	})

	t.Run("MG-19_view_reads_a_draft_PR", func(t *testing.T) {
		d := prDoc()
		d["isDraft"] = true
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, d)})
		got, err := c.PR(context.Background(), repo, number)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Draft {
			t.Errorf("Draft = false, want true for isDraft true")
		}
	})

	t.Run("check_states_are_normalised", func(t *testing.T) {
		d := prDoc()
		d["statusCheckRollup"] = []any{
			checkRun("a", completed, "CANCELLED", "", doneAt),
			checkRun("b", completed, "TIMED_OUT", "", doneAt),
			checkRun("c", "QUEUED", "", "", ""),
			commitStatus("d", "ERROR", keyCreated, doneAt),
		}
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, d)})
		got, err := c.PR(context.Background(), repo, number)
		if err != nil {
			t.Fatal(err)
		}
		var states []forge.CheckState
		for _, ch := range got.Checks {
			states = append(states, ch.State)
		}
		want := []forge.CheckState{forge.CheckCancelled, forge.CheckFailure, forge.CheckPending, forge.CheckFailure}
		if diff := cmp.Diff(want, states); diff != "" {
			t.Errorf("states (-want +got):\n%s", diff)
		}
	})

	t.Run("GH-22_a_check_run_waits_for_a_runner_or_runs", func(t *testing.T) {
		d := prDoc()
		d["statusCheckRollup"] = []any{
			checkRun("q", "QUEUED", "", "2026-11-25T09:00:00Z", ""),
			checkRun("w", "WAITING", "", "", ""),
			checkRun("r", "IN_PROGRESS", "", "2026-11-25T09:01:00Z", ""),
		}
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, d)})
		got, err := c.PR(context.Background(), repo, number)
		if err != nil {
			t.Fatal(err)
		}
		var queued []bool
		for _, ch := range got.Checks {
			queued = append(queued, ch.State == forge.CheckPending && ch.Queued)
		}
		if diff := cmp.Diff([]bool{true, true, false}, queued); diff != "" {
			t.Errorf("queued (-want +got):\n%s", diff)
		}
	})

	t.Run("GH-20_an_expected_status_nobody_posted_is_pending_and_marked_expected", func(t *testing.T) {
		d := prDoc()
		d["statusCheckRollup"] = []any{commitStatus(expectedContext, "EXPECTED", "", "")}
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, d)})
		got, err := c.PR(context.Background(), repo, number)
		if err != nil {
			t.Fatal(err)
		}
		want := []forge.Check{{Name: expectedContext, State: forge.CheckPending, Expected: true}}
		if diff := cmp.Diff(want, got.Checks); diff != "" {
			t.Errorf("checks (-want +got):\n%s", diff)
		}
	})
}

func TestPRUnreadable(t *testing.T) {
	broken := func(mut func(map[string]any)) string {
		d := prDoc()
		mut(d)
		return marshal(t, d)
	}
	check := func(c map[string]any) func(map[string]any) {
		return func(d map[string]any) { d["statusCheckRollup"] = []any{c} }
	}
	cases := []struct {
		name  string
		reply testutil.Reply
		want  error
	}{
		{"GH-5_pr_not_found", testutil.Reply{ExitCode: 1, Stderr: "GraphQL: Could not resolve to a PullRequest"}, forge.ErrNotFound},
		{"GH-5_pr_network_failure", testutil.Reply{ExitCode: 1, Stderr: netStderr}, forge.ErrNetwork},
		{"GH-5_pr_view_fails", testutil.Reply{ExitCode: 4, Stderr: "gh: To get started with GitHub CLI, please run: gh auth login"}, forge.ErrAuth},
		{"GH-28_pr_graphql_error", testutil.Reply{ExitCode: 1, Stderr: "GraphQL: Something went wrong while executing your query."}, forge.ErrNetwork},
		{"GH-28_pr_graphql_error_with_request_id", testutil.Reply{ExitCode: 1, Stderr: "GraphQL: Something went wrong while executing your query on 2026-12-13T23:28:11Z. Please include `ABCD:1234:5678:9ABC:DEF0` when reporting this issue."}, forge.ErrNetwork},
		{"GH-28_pr_bad_gateway", testutil.Reply{ExitCode: 1, Stderr: "<!DOCTYPE html> 502 Bad Gateway"}, forge.ErrNetwork},
		{"GH-28_pr_service_unavailable", testutil.Reply{ExitCode: 1, Stderr: "503 Service Unavailable"}, forge.ErrNetwork},
		{"GH-28_pr_gateway_timeout", testutil.Reply{ExitCode: 1, Stderr: "504 Gateway Timeout"}, forge.ErrNetwork},
		{"GH-28_pr_request_timed_out", testutil.Reply{ExitCode: 1, Stderr: "Post \"https://api.github.com/graphql\": request timed out"}, forge.ErrNetwork},
		{"GH-28_pr_http_500", testutil.Reply{ExitCode: 1, Stderr: "HTTP 500: Internal Server Error"}, forge.ErrNetwork},
		{"GH-28_pr_bad_credentials", testutil.Reply{ExitCode: 1, Stderr: "HTTP 401: Bad credentials"}, forge.ErrAuth},
		{"GH-5_empty_json", testutil.Reply{Stdout: ""}, forge.ErrUnreadable},
		{"GH-5_broken_json", testutil.Reply{Stdout: `{"number": 42,`}, forge.ErrUnreadable},
		{"GH-5_trailing_json", testutil.Reply{Stdout: marshal(t, prDoc()) + "{}"}, forge.ErrUnreadable},
		{"GH-5_wrong_pr_number", testutil.Reply{Stdout: broken(func(d map[string]any) { d["number"] = 7 })}, forge.ErrUnreadable},
		{"GH-5_unknown_state", testutil.Reply{Stdout: broken(func(d map[string]any) { d[keyState] = "DRAFT" })}, forge.ErrUnreadable},
		{"GH-5_missing_mergeable", testutil.Reply{Stdout: broken(func(d map[string]any) { delete(d, "mergeable") })}, forge.ErrUnreadable},
		{"GH-5_unknown_mergeable", testutil.Reply{Stdout: broken(func(d map[string]any) { d["mergeable"] = "MAYBE" })}, forge.ErrUnreadable},
		{"GH-5_GH-14_missing_head_branch", testutil.Reply{Stdout: broken(func(d map[string]any) { delete(d, "headRefName") })}, forge.ErrUnreadable},
		{"GH-5_missing_head_sha", testutil.Reply{Stdout: broken(func(d map[string]any) { d["headRefOid"] = "" })}, forge.ErrUnreadable},
		{"GH-5_unknown_check_type", testutil.Reply{Stdout: broken(check(map[string]any{keyType: "Robot"}))}, forge.ErrUnreadable},
		{"GH-5_unknown_conclusion", testutil.Reply{Stdout: broken(check(checkRun("ci", completed, "MAYBE", "", doneAt)))}, forge.ErrUnreadable},
		{"GH-5_unreadable_check_time", testutil.Reply{Stdout: broken(check(checkRun("ci", completed, success, "", "yesterday")))}, forge.ErrUnreadable},
		{"GH-5_unset_check_time", testutil.Reply{Stdout: broken(check(checkRun("ci", completed, success, "", "0001-01-01T00:00:00Z")))}, forge.ErrUnreadable},
		{"GH-5_unreadable_review_time", testutil.Reply{Stdout: broken(check(commitStatus(reviewContext, success, keyStarted, "soon")))}, forge.ErrUnreadable},
		{"GH-5_missing_review_time", testutil.Reply{Stdout: broken(check(commitStatus(reviewContext, success, "", "")))}, forge.ErrUnreadable},
		{"GH-5_unknown_status_state", testutil.Reply{Stdout: broken(check(commitStatus(reviewContext, "GREEN", keyStarted, doneAt)))}, forge.ErrUnreadable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, r := newClient(t)
			r.Expect(viewArgv, tc.reply)
			got, err := c.PR(context.Background(), repo, number)
			if err == nil {
				t.Fatalf("PR = %+v, want an error", got)
			}
			if diff := cmp.Diff(forge.PR{}, got); diff != "" {
				t.Errorf("an unreadable PR carries data (-want +got):\n%s", diff)
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestListOpen(t *testing.T) {
	argv := []string{"gh", "pr", "list", flagRepo, repo, "--state", "open", flagLimit, "1000", flagJSON,
		"number,title,url,state,headRefName,headRefOid,baseRefName,isCrossRepository"}
	t.Run("lists_heads_without_checks", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: `[{"number":42,"title":"t","url":"u","state":"OPEN",` +
			`"headRefName":"feat/widget","headRefOid":"abc","baseRefName":"main"}]`})
		got, err := c.ListOpen(context.Background(), repo)
		if err != nil {
			t.Fatal(err)
		}
		want := []forge.PR{{Repo: repo, Number: 42, Title: "t", URL: "u", State: forge.StateOpen,
			HeadBranch: headBranch, HeadSHA: "abc", BaseBranch: baseBranch}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("ListOpen (-want +got):\n%s", diff)
		}
	})
	t.Run("RH-45_a_fork_pr_is_marked", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: `[{"number":42,"state":"OPEN","headRefName":"feat/widget",` +
			`"headRefOid":"abc","baseRefName":"main","isCrossRepository":true},{"number":43,"state":"OPEN",` +
			`"headRefName":"feat/widget","headRefOid":"abc","baseRefName":"main","isCrossRepository":false}]`})
		got, err := c.ListOpen(context.Background(), repo)
		if err != nil || len(got) != 2 || !got[0].Fork || got[1].Fork {
			t.Errorf("ListOpen = %+v, %v; want PR 42 from a fork and PR 43 not", got, err)
		}
	})
	t.Run("GH-14_entry_without_head_branch_is_unreadable", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: `[{"number":42,"state":"OPEN","headRefOid":"abc","baseRefName":"main"}]`})
		if got, err := c.ListOpen(context.Background(), repo); !errors.Is(err, forge.ErrUnreadable) || got != nil {
			t.Errorf("ListOpen = %v, %v; want nil, ErrUnreadable", got, err)
		}
	})
	t.Run("GH-5_object_instead_of_list_is_unreadable", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: `{}`})
		if _, err := c.ListOpen(context.Background(), repo); !errors.Is(err, forge.ErrUnreadable) {
			t.Errorf("err = %v, want ErrUnreadable", err)
		}
	})
}

func TestFiles(t *testing.T) {
	argv := []string{"gh", api, paginateFlag, "repos/acme/widget/pulls/42/files", jqFlag, ".[].filename"}
	t.Run("one_path_per_line", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: "go.mod\ninternal/forge/forge.go\n"})
		got, err := c.Files(context.Background(), repo, number)
		if diff := cmp.Diff([]string{"go.mod", "internal/forge/forge.go"}, got); err != nil || diff != "" {
			t.Errorf("Files err %v (-want +got):\n%s", err, diff)
		}
	})
	t.Run("no_files_is_an_empty_list", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{})
		if got, err := c.Files(context.Background(), repo, number); err != nil || got == nil || len(got) != 0 {
			t.Errorf("Files = %#v, %v; want an empty list", got, err)
		}
	})
	t.Run("GH-5_empty_line_is_unreadable", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: "go.mod\n\n"})
		if _, err := c.Files(context.Background(), repo, number); !errors.Is(err, forge.ErrUnreadable) {
			t.Errorf("err = %v, want ErrUnreadable", err)
		}
	})
	t.Run("not_found", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{ExitCode: 1, Stderr: notFoundStderr})
		if _, err := c.Files(context.Background(), repo, number); !errors.Is(err, forge.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})
}

func TestAddedFiles(t *testing.T) {
	argv := []string{"gh", api, paginateFlag, "repos/acme/widget/pulls/42/files", jqFlag,
		`.[] | select(.status == "added") | .filename`}
	t.Run("CH-33_only_added_paths", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: "docs/dev/adr/0010-x.md\n"})
		got, err := c.AddedFiles(context.Background(), repo, number)
		if diff := cmp.Diff([]string{"docs/dev/adr/0010-x.md"}, got); err != nil || diff != "" {
			t.Errorf("AddedFiles err %v (-want +got):\n%s", err, diff)
		}
	})
	t.Run("empty_line_is_unreadable", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: "a.go\n\n"})
		if _, err := c.AddedFiles(context.Background(), repo, number); !errors.Is(err, forge.ErrUnreadable) {
			t.Errorf("err = %v, want ErrUnreadable", err)
		}
	})
}

func TestComments(t *testing.T) {
	argv := []string{"gh", api, paginateFlag, "repos/acme/widget/issues/42/comments", jqFlag,
		".[] | {id, body, html_url} | @json"}
	t.Run("OC-3_one_comment_per_line", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: `{"id":7,"body":"first","html_url":"https://github.com/c/7"}` + "\n" +
			`{"id":9,"body":"## PR quality review\nok","html_url":"https://github.com/c/9"}` + "\n"})
		got, err := c.Comments(context.Background(), repo, number)
		want := []forge.Comment{
			{ID: 7, Body: "first", URL: "https://github.com/c/7"},
			{ID: 9, Body: "## PR quality review\nok", URL: "https://github.com/c/9"},
		}
		if diff := cmp.Diff(want, got); err != nil || diff != "" {
			t.Errorf("Comments err %v (-want +got):\n%s", err, diff)
		}
	})
	t.Run("no_comments_is_an_empty_list", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{})
		if got, err := c.Comments(context.Background(), repo, number); err != nil || got == nil || len(got) != 0 {
			t.Errorf("Comments = %#v, %v; want an empty list", got, err)
		}
	})
	for name, line := range map[string]string{
		"GH-5_broken_json_is_unreadable": `{"id":7,`,
		"GH-5_missing_id_is_unreadable":  `{"body":"x","html_url":"u"}`,
		"GH-5_missing_url_is_unreadable": `{"id":7,"body":"x"}`,
		"GH-5_empty_line_is_unreadable":  "",
	} {
		t.Run(name, func(t *testing.T) {
			c, r := newClient(t)
			r.Expect(argv, testutil.Reply{Stdout: line + "\n"})
			if _, err := c.Comments(context.Background(), repo, number); !errors.Is(err, forge.ErrUnreadable) {
				t.Errorf("err = %v, want ErrUnreadable", err)
			}
		})
	}
	t.Run("not_found", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{ExitCode: 1, Stderr: notFoundStderr})
		if _, err := c.Comments(context.Background(), repo, number); !errors.Is(err, forge.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})
}

func TestPatches(t *testing.T) {
	argv := []string{"gh", "pr", "diff", "42", flagRepo, repo}
	t.Run("QL-6_splits_the_pr_diff_per_file", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: "diff --git a/Makefile b/Makefile\nindex 1..2 100644\n--- a/Makefile\n+++ b/Makefile\n@@ -1 +1 @@\n-a\n+b\n"})
		got, err := c.Patches(context.Background(), repo, number)
		want := []forge.FilePatch{{Path: "Makefile", Patch: "@@ -1 +1 @@\n-a\n+b\n"}}
		if diff := cmp.Diff(want, got); err != nil || diff != "" {
			t.Errorf("Patches err %v (-want +got):\n%s", err, diff)
		}
	})
	t.Run("QL-6_prose_is_unreadable", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: "oops\n"})
		if _, err := c.Patches(context.Background(), repo, number); !errors.Is(err, forge.ErrUnreadable) {
			t.Errorf("err = %v, want ErrUnreadable", err)
		}
	})
	t.Run("QL-6_not_found", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{ExitCode: 1, Stderr: notFoundStderr})
		if _, err := c.Patches(context.Background(), repo, number); !errors.Is(err, forge.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})
}

func TestCommits(t *testing.T) {
	argv := []string{"gh", "pr", verbView, "42", flagRepo, repo, flagJSON, "commits"}
	t.Run("MG-6_reads_headline_and_body_of_each_commit", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: marshal(t, map[string]any{"commits": []any{
			map[string]any{"messageHeadline": "feat: a", "messageBody": ""},
			map[string]any{"messageHeadline": "fix: b", "messageBody": "Spec-Unchanged: no spec\n"},
		}})})
		got, err := c.Commits(context.Background(), repo, number)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"feat: a", "fix: b\n\nSpec-Unchanged: no spec"}; !slices.Equal(got, want) {
			t.Errorf("Commits = %q, want %q", got, want)
		}
	})
	t.Run("MG-6_an_unreadable_answer_is_an_error", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: notJSON})
		if _, err := c.Commits(context.Background(), repo, number); !errors.Is(err, forge.ErrUnreadable) {
			t.Errorf("Commits = %v, want ErrUnreadable", err)
		}
	})
}

// TestPRLatestRunPerCheck (see SCENARIOS GH-26): the rollup reaches the caller with one run per workflow and check.
func TestPRLatestRunPerCheck(t *testing.T) {
	older, newer := "2026-11-25T09:00:00Z", "2026-11-25T09:10:00Z"
	inWorkflow := func(name string, run map[string]any) map[string]any {
		run["workflowName"] = name
		return run
	}
	tests := []struct {
		name   string
		rollup []any
		want   []forge.CheckState
	}{
		{"GH-26_an_older_cancelled_and_a_newer_success_is_green", []any{
			checkRun("title", completed, "CANCELLED", older, older),
			checkRun("title", completed, success, newer, newer)}, []forge.CheckState{forge.CheckSuccess}},
		{"GH-26_a_newer_cancelled_after_an_older_success_stays_cancelled", []any{
			checkRun("title", completed, success, older, older),
			checkRun("title", completed, "CANCELLED", newer, newer)}, []forge.CheckState{forge.CheckCancelled}},
		{"GH-26_a_lone_cancelled_check_is_cancelled", []any{
			checkRun("title", completed, "CANCELLED", older, older)}, []forge.CheckState{forge.CheckCancelled}},
		{"GH-26_the_same_name_in_two_workflows_is_two_checks", []any{
			inWorkflow("a", checkRun("lint", completed, "CANCELLED", older, older)),
			inWorkflow("b", checkRun("lint", completed, success, newer, newer))},
			[]forge.CheckState{forge.CheckCancelled, forge.CheckSuccess}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := prDoc()
			d["statusCheckRollup"] = tt.rollup
			c, r := newClient(t)
			r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, d)})
			got, err := c.PR(context.Background(), repo, number)
			if err != nil {
				t.Fatal(err)
			}
			states := []forge.CheckState{}
			for _, ch := range got.Checks {
				states = append(states, ch.State)
			}
			if diff := cmp.Diff(tt.want, states); diff != "" {
				t.Errorf("states (-want +got):\n%s", diff)
			}
		})
	}
}

var _ forge.FileReader = (*github.Client)(nil)

func TestFile(t *testing.T) {
	argv := []string{"gh", api, "-H", "Accept: application/vnd.github.raw+json",
		"repos/" + repo + "/contents/.fanin/owner-paths?ref=" + baseBranch}
	t.Run("QL-16_reads_the_file_at_the_ref", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{Stdout: "internal/gate/\n"})
		got, err := c.File(context.Background(), repo, baseBranch, ".fanin/owner-paths")
		if err != nil || string(got) != "internal/gate/\n" {
			t.Errorf("File = %q, %v", got, err)
		}
	})
	t.Run("QL-16_a_missing_file_is_ErrNotFound", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(argv, testutil.Reply{ExitCode: 1, Stderr: notFoundStderr})
		if _, err := c.File(context.Background(), repo, baseBranch, ".fanin/owner-paths"); !errors.Is(err, forge.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})
	t.Run("QL-16_a_bad_request_is_ErrInvalidRequest", func(t *testing.T) {
		c, _ := newClient(t)
		if _, err := c.File(context.Background(), repo, "", "a"); !errors.Is(err, forge.ErrInvalidRequest) {
			t.Errorf("err = %v, want ErrInvalidRequest", err)
		}
	})
}

// TestPRRunID (see SCENARIOS GH-102): the run id comes from the details url of a check run.
func TestPRRunID(t *testing.T) {
	const at = "2026-11-25T09:00:00Z"
	inRun := func(name, conclusion, url string) map[string]any {
		run := checkRun(name, completed, conclusion, at, at)
		run["workflowName"], run["detailsUrl"] = "ci", url
		return run
	}
	read := func(t *testing.T, rollup ...any) []forge.Check {
		t.Helper()
		d := prDoc()
		d["statusCheckRollup"] = rollup
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, d)})
		got, err := c.PR(context.Background(), repo, number)
		if err != nil {
			t.Fatal(err)
		}
		return got.Checks
	}
	t.Run("GH-102_the_run_id_is_read_from_the_url_and_is_zero_for_a_foreign_url", func(t *testing.T) {
		got := []int64{}
		for _, ch := range read(t,
			inRun("a", success, "https://github.com/acme/widget/actions/runs/123/job/456"),
			inRun("b", success, "https://ci.example.com/build/7"),
			inRun("c", success, "")) {
			got = append(got, ch.RunID)
		}
		if diff := cmp.Diff([]int64{123, 0, 0}, got); diff != "" {
			t.Errorf("run ids (-want +got):\n%s", diff)
		}
	})
	t.Run("GH-102_an_unfinished_check_run_carries_its_run_id", func(t *testing.T) {
		run := checkRun("a", "IN_PROGRESS", "", at, "")
		run["detailsUrl"] = "https://github.com/acme/widget/actions/runs/123/job/456"
		if got := read(t, run); len(got) != 1 || got[0].RunID != 123 {
			t.Errorf("checks = %#v, want one pending check of run 123", got)
		}
	})
	t.Run("GH-102_the_cancelled_unexpanded_matrix_check_of_the_older_run_is_not_listed", func(t *testing.T) {
		got := []string{}
		for _, ch := range read(t,
			inRun("${{ matrix.suite }} (${{ matrix.engine }})", "CANCELLED",
				"https://github.com/acme/widget/actions/runs/1/job/10"),
			inRun("e2e (chromium)", success, "https://github.com/acme/widget/actions/runs/2/job/20")) {
			got = append(got, ch.Name)
		}
		if diff := cmp.Diff([]string{"e2e (chromium)"}, got); diff != "" {
			t.Errorf("checks (-want +got):\n%s", diff)
		}
	})
}
