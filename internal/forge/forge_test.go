package forge_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
)

const (
	repo      = "acme/widget"
	token     = "ghp_0123456789abcdefghijABCDEFGHIJ012345"
	taskIDKey = "Task-Id"
	taskID    = "t-1"
	summary   = "Adds the widget."
)

func openPR() forge.PR {
	return forge.PR{Repo: repo, Number: 42, Title: "feat: add the widget", HeadBranch: "feat/widget", HeadSHA: "abc123"}
}

func TestNewSquash(t *testing.T) {
	t.Run("MG-6_subject_is_title_and_number_body_only_trailers", func(t *testing.T) {
		got, err := forge.NewSquash(openPR(), []forge.Trailer{{Key: taskIDKey, Value: taskID}, {Key: "Run-Id", Value: "r-2"}})
		if err != nil {
			t.Fatal(err)
		}
		want := forge.MergeRequest{Repo: repo, Number: 42, Subject: "feat: add the widget (#42)",
			Body: "Task-Id: t-1\nRun-Id: r-2", HeadSHA: "abc123"}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("NewSquash (-want +got):\n%s", diff)
		}
	})
	t.Run("MG-6_body_is_the_summary_then_the_trailers", func(t *testing.T) {
		pr := openPR()
		pr.Body = "Adds the widget.\n\n## Test plan\n- [x] make ci\n"
		got, err := forge.NewSquash(pr, []forge.Trailer{{Key: taskIDKey, Value: taskID}})
		if err != nil {
			t.Fatal(err)
		}
		if want := "Adds the widget.\n\nTask-Id: t-1"; got.Body != want {
			t.Errorf("body = %q, want %q", got.Body, want)
		}
	})
	t.Run("MG-6_summary_without_trailers_is_the_body", func(t *testing.T) {
		pr := openPR()
		pr.Body = summary
		got, err := forge.NewSquash(pr, nil)
		if err != nil || got.Body != summary {
			t.Fatalf("body %q err %v", got.Body, err)
		}
	})
	t.Run("MG-6_trailer_block_of_the_PR_body_moves_to_the_end", func(t *testing.T) {
		pr := openPR()
		pr.Body = "Adds the widget.\n\nSpec-Unchanged: no spec\nRefs: #5\n"
		got, err := forge.NewSquash(pr, []forge.Trailer{{Key: taskIDKey, Value: taskID}})
		if err != nil {
			t.Fatal(err)
		}
		if want := "Adds the widget.\n\nTask-Id: t-1\nSpec-Unchanged: no spec\nRefs: #5"; got.Body != want {
			t.Errorf("body = %q, want %q", got.Body, want)
		}
	})
	t.Run("MG-6_commit_trailers_are_copied_and_duplicates_dropped", func(t *testing.T) {
		pr := openPR()
		pr.Body = "Adds the widget.\n\nSpec-Unchanged: no spec"
		commits := forge.CommitTrailers([]string{
			"feat: a\n\nbody\n\nSpec-Unchanged: no spec\nCo-Authored-By: Ann <a@b.c>",
			"fix: b\n\nspec-unchanged: no spec\nCo-Authored-By: Ann <a@b.c>",
			"fix: c",
		})
		got, err := forge.NewSquash(pr, append([]forge.Trailer{{Key: taskIDKey, Value: taskID}}, commits...))
		if err != nil {
			t.Fatal(err)
		}
		want := "Adds the widget.\n\nTask-Id: t-1\nSpec-Unchanged: no spec\nCo-Authored-By: Ann <a@b.c>"
		if got.Body != want {
			t.Errorf("body = %q, want %q", got.Body, want)
		}
	})
	t.Run("MG-6_a_commit_without_a_trailer_paragraph_has_no_trailers", func(t *testing.T) {
		if got := forge.CommitTrailers([]string{"feat: a", "fix: b\n\nplain prose: with a colon\nand more"}); len(got) != 0 {
			t.Errorf("CommitTrailers = %v, want none", got)
		}
	})
	t.Run("MG-6_no_trailers_is_an_empty_body", func(t *testing.T) {
		got, err := forge.NewSquash(openPR(), nil)
		if err != nil || got.Body != "" {
			t.Fatalf("body %q err %v", got.Body, err)
		}
	})
	t.Run("MG-6_an_empty_PR_body_leaves_the_trailers_alone", func(t *testing.T) {
		pr := openPR()
		pr.Body = "  \n- [ ] tests\n"
		got, err := forge.NewSquash(pr, []forge.Trailer{{Key: taskIDKey, Value: taskID}})
		if err != nil || got.Body != "Task-Id: t-1" {
			t.Fatalf("body %q err %v", got.Body, err)
		}
	})
	bad := []struct {
		name     string
		pr       func(*forge.PR)
		trailers []forge.Trailer
	}{
		{"MG-6_view_without_head_branch", func(p *forge.PR) { p.HeadBranch = "" }, nil},
		{"no_head_sha", func(p *forge.PR) { p.HeadSHA = "" }, nil},
		{"empty_title", func(p *forge.PR) { p.Title = " " }, nil},
		{"MG-6_title_without_a_type", func(p *forge.PR) { p.Title = "add the widget" }, nil},
		{"MG-6_title_with_an_unknown_type", func(p *forge.PR) { p.Title = "feature: add the widget" }, nil},
		{"no_number", func(p *forge.PR) { p.Number = 0 }, nil},
		{"multi_line_trailer", nil, []forge.Trailer{{Key: taskIDKey, Value: "a\nb"}}},
		{"trailer_key_with_colon", nil, []forge.Trailer{{Key: "A:B", Value: "x"}}},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			pr := openPR()
			if tc.pr != nil {
				tc.pr(&pr)
			}
			if _, err := forge.NewSquash(pr, tc.trailers); !errors.Is(err, forge.ErrInvalidRequest) {
				t.Errorf("err = %v, want ErrInvalidRequest", err)
			}
		})
	}
}

func TestConventionalTitle(t *testing.T) {
	for title, want := range map[string]bool{
		"feat: add the widget": true, "fix(sched): x": true, "refactor!: x": true, "ci(forge)!: x": true,
		"build(deps): x": true, "perf: x": true, "style: x": true, "revert: x": true,
		"add the widget": false, "feature: x": false, "feat:x": false, "feat: ": false, "Feat: x": false,
	} {
		t.Run(title, func(t *testing.T) {
			if got := forge.ConventionalTitle(title); got != want {
				t.Errorf("ConventionalTitle(%q) = %t, want %t", title, got, want)
			}
		})
	}
}

func TestSquashSummary(t *testing.T) {
	long := strings.Repeat("line\n", forge.SummaryMaxLines+5)
	cases := []struct{ name, body, want string }{
		{"MG-6_plain_prose_is_kept", "Adds the widget.\r\n\r\nIt fixes #3.  \n", "Adds the widget.\n\nIt fixes #3."},
		{"MG-6_summary_heading_is_dropped_its_text_kept", "## Summary\n\n- adds the widget\n- drops the gadget\n",
			"- adds the widget\n- drops the gadget"},
		{"MG-6_checklists_are_dropped", "Adds the widget.\n- [ ] docs\n- [x] tests\n* [X] lint\n", summary},
		{"MG-6_setup_and_test_sections_are_dropped",
			"Adds the widget.\n\n## Test plan\nrun it\n\n### Setup\nexport X=1\n\n## Why\nUsers asked.\n",
			"Adds the widget.\n\nUsers asked."},
		{"MG-6_code_blocks_and_comments_are_dropped",
			"Adds the widget.\n<!-- template\nhint -->\n```sh\nmake ci\n```\nDone.\n", "Adds the widget.\nDone."},
		{"MG-6_attribution_lines_are_dropped",
			"Adds the widget.\n\n🤖 Generated with [Claude Code](https://claude.com/claude-code)\nCo-Authored-By: Bot <b@x>\n",
			summary},
		{"MG-6_empty_body_is_empty", "", ""},
		{"MG-6_a_body_of_only_a_checklist_is_empty", "## Checklist\n- [ ] x\n", ""},
		{"MG-6_a_long_body_is_cut_at_the_line_limit", long,
			strings.TrimSuffix(strings.Repeat("line\n", forge.SummaryMaxLines), "\n")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := forge.SquashSummary(tc.body); got != tc.want {
				t.Errorf("SquashSummary(%q) = %q, want %q", tc.body, got, tc.want)
			}
		})
	}
}

func TestRedact(t *testing.T) {
	cases := []struct{ name, in string }{
		{"classic_token", "bad credentials for " + token},
		{"fine_grained_token", "token github_pat_11ABCDEFG0123456789_abcdefghijklmnopqrstuvwxyz rejected"},
		{"authorization_header", "Authorization: token s3cr3tvalue"},
		{"url_credentials", "fetch https://x-access-token:s3cr3tvalue@example.com/acme/widget.git"},
		{"query_token", "GET /x?access_token=s3cr3tvalue&page=2"},
	}
	for _, tc := range cases {
		t.Run("GT-10_"+tc.name, func(t *testing.T) {
			got := forge.Redact(tc.in)
			for _, secret := range []string{token, "s3cr3tvalue", "github_pat_11ABCDEFG"} {
				if strings.Contains(got, secret) {
					t.Errorf("Redact(%q) = %q still holds %q", tc.in, got, secret)
				}
			}
			if !strings.Contains(got, forge.Redacted) {
				t.Errorf("Redact(%q) = %q has no %s marker", tc.in, got, forge.Redacted)
			}
		})
	}
	t.Run("plain_text_is_unchanged", func(t *testing.T) {
		in := "HTTP 404: Not Found (https://api.github.com/repos/acme/widget)"
		if got := forge.Redact(in); got != in {
			t.Errorf("Redact = %q, want %q", got, in)
		}
	})
}

func TestRedactError(t *testing.T) {
	t.Run("GT-10_text_redacted_chain_kept", func(t *testing.T) {
		err := forge.RedactError(fmt.Errorf("%w: %s", forge.ErrNetwork, token))
		if strings.Contains(err.Error(), token) || !errors.Is(err, forge.ErrNetwork) {
			t.Errorf("err = %q, Is(ErrNetwork) = %v", err, errors.Is(err, forge.ErrNetwork))
		}
	})
	t.Run("nil_stays_nil", func(t *testing.T) {
		if err := forge.RedactError(nil); err != nil {
			t.Errorf("RedactError(nil) = %v", err)
		}
	})
}
