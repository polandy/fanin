package model_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/internal/model"
)

// docA is a plain file a push was refused on.
const docA = "docs/a.md"

func TestResultNormalize(t *testing.T) {
	t.Run("AW-2_long_blocked_question_is_one_line_cut_to_400", func(t *testing.T) {
		long := strings.Repeat("why ü?\n\tthen ", 200)
		r := model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: long}.Normalize()
		if strings.ContainsAny(r.Text, "\n\r\t") {
			t.Errorf("text has line breaks or tabs: %q", r.Text)
		}
		if n := utf8.RuneCountInString(r.Text); n != model.FieldCap {
			t.Errorf("text has %d chars, want %d", n, model.FieldCap)
		}
		if !strings.HasPrefix(r.Text, "why ü? then why ü?") {
			t.Errorf("whitespace runs not joined to one space: %q", r.Text[:30])
		}
		if !utf8.ValidString(r.Text) {
			t.Error("cut split a multi-byte char")
		}
	})
	t.Run("short_text_kept", func(t *testing.T) {
		in := model.Result{Kind: model.ResultNothing, Text: "  no open task \n"}
		if got := in.Normalize(); got.Text != "no open task" {
			t.Errorf("got %q", got.Text)
		}
	})
	t.Run("SC-9_widen_paths_trimmed_and_blanks_dropped", func(t *testing.T) {
		in := model.Result{Kind: model.ResultBlocked, WidenPaths: []string{" docs/a.md\n", "", "  "}}
		if d := cmp.Diff([]string{docA}, in.Normalize().WidenPaths); d != "" {
			t.Errorf("widen paths (-want +got):\n%s", d)
		}
	})
	t.Run("branch_capped_too", func(t *testing.T) {
		in := model.Result{Kind: model.ResultPushed, Branch: "feat/x\n" + strings.Repeat("b", 500)}
		got := in.Normalize()
		if strings.Contains(got.Branch, "\n") || utf8.RuneCountInString(got.Branch) != model.FieldCap {
			t.Errorf("branch not capped to one line of %d: %q", model.FieldCap, got.Branch)
		}
	})
}

func TestResultValidate(t *testing.T) {
	tests := []struct {
		name string
		in   model.Result
		ok   bool
	}{
		{"done_pr", model.Result{Kind: model.ResultDonePR, PR: 7}, true},
		{"done_pr_without_number", model.Result{Kind: model.ResultDonePR}, false},
		{"pushed", model.Result{Kind: model.ResultPushed, Branch: "feat/x"}, true},
		{"pushed_without_branch", model.Result{Kind: model.ResultPushed}, false},
		{"committed", model.Result{Kind: model.ResultCommitted, Branch: "feat/x"}, true},
		{"committed_without_branch", model.Result{Kind: model.ResultCommitted}, false},
		{"issue", model.Result{Kind: model.ResultIssue, Issue: 3}, true},
		{"issue_without_number", model.Result{Kind: model.ResultIssue}, false},
		{"issue_with_url", model.Result{Kind: model.ResultIssue, Issue: 3, IssueURL: "https://f.example/o/r/issues/3"}, true},
		{"issue_url_not_http", model.Result{Kind: model.ResultIssue, Issue: 3, IssueURL: "file:///etc/passwd"}, false},
		{"issue_url_relative", model.Result{Kind: model.ResultIssue, Issue: 3, IssueURL: "issues/3"}, false},
		{"issue_url_with_space", model.Result{Kind: model.ResultIssue, Issue: 3, IssueURL: "https://f.example/a b"}, false},
		{"issue_url_too_long", model.Result{Kind: model.ResultIssue, Issue: 3,
			IssueURL: "https://f.example/" + strings.Repeat("a", model.FieldCap)}, false},
		{"nothing", model.Result{Kind: model.ResultNothing, Text: "queue empty"}, true},
		{"nothing_without_reason", model.Result{Kind: model.ResultNothing}, false},
		{"blocked", model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: "which DB?"}, true},
		{"blocked_without_question", model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision,
			Text: " \n "}, false},
		{"BR-1_blocked_without_reason", model.Result{Kind: model.ResultBlocked, Text: "which DB?"}, false},
		{"BR-1_blocked_unknown_reason", model.Result{Kind: model.ResultBlocked, Reason: "tired", Text: "x"}, false},
		{"BR-1_needs_secret", model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsSecret, Text: "x"}, true},
		{"BR-1_env_broken", model.Result{Kind: model.ResultBlocked, Reason: model.ReasonEnvBroken, Text: "x"}, true},
		{"BR-1_verify_red_with_test", model.Result{Kind: model.ResultBlocked, Reason: model.ReasonVerifyRedOutsideDiff,
			Test: "internal/a/a_test.go:12", Text: "red on main too"}, true},
		{"BR-1_verify_red_without_test", model.Result{Kind: model.ResultBlocked,
			Reason: model.ReasonVerifyRedOutsideDiff, Text: "red on main too"}, false},
		{"BR-1_reason_on_another_kind", model.Result{Kind: model.ResultNothing, Reason: model.ReasonEnvBroken,
			Text: "x"}, false},
		{"BR-1_test_on_another_reason", model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsSecret,
			Test: "a_test.go", Text: "x"}, false},
		{"BR-18_needs_decision_may_name_a_test", model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision,
			Test: "a_test.go", Text: "x"}, true},
		{"SC-9_blocked_with_widen_paths", model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision,
			Text: "push refused", WidenPaths: []string{docA}}, true},
		{"SC-9_widen_paths_on_another_kind", model.Result{Kind: model.ResultNothing, Text: "x",
			WidenPaths: []string{docA}}, false},
		{"SC-9_too_many_widen_paths", model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision,
			Text: "x", WidenPaths: make([]string, model.MaxWidenPaths+1)}, false},
		{"unknown_kind", model.Result{Kind: "done"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.in.Validate()
			if tt.ok && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !tt.ok && !errors.Is(err, model.ErrInvalidResult) {
				t.Fatalf("err = %v, want ErrInvalidResult", err)
			}
		})
	}
}

func TestSuspectKey(t *testing.T) {
	tests := map[string]string{
		"tests/e2e/a.spec.ts:43":        "tests/e2e/a.spec.ts",
		"\ttests/e2e/a.spec.ts\n":       "tests/e2e/a.spec.ts",
		"internal/a/a_test.go:TestFoo":  "internal/a/a_test.go:TestFoo",
		"internal/a/a_test.go:12:TestX": "internal/a/a_test.go:12:TestX",
	}
	for in, want := range tests {
		if got := model.SuspectKey(in); got != want {
			t.Errorf("SuspectKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCapField(t *testing.T) {
	tests := map[string]string{
		"":               "",
		"a\r\nb":         "a b",
		"  a  \t b  ":    "a b",
		"one line stays": "one line stays",
	}
	for in, want := range tests {
		if got := model.CapField(in); got != want {
			t.Errorf("CapField(%q) = %q, want %q", in, got, want)
		}
	}
	if diff := cmp.Diff(strings.Repeat("x", model.FieldCap), model.CapField(strings.Repeat("x", 1000))); diff != "" {
		t.Errorf("cap (-want +got):\n%s", diff)
	}
}

func TestResultSame(t *testing.T) {
	a := model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: "x",
		WidenPaths: []string{docA}}
	b := a
	b.WidenPaths = []string{"docs/b.md"}
	if !a.Same(a) {
		t.Error("a result is not the same as itself")
	}
	if a.Same(b) {
		t.Error("SC-9 results with other widen paths are the same")
	}
}

// htmlName is a valid result file name.
const htmlName = "a.html"

func TestResultFile(t *testing.T) {
	big := strings.Repeat("x", model.MaxResultFileBytes+1)
	for _, c := range []struct {
		name string
		res  model.Result
		ok   bool
	}{
		{"html", model.Result{Kind: model.ResultFile, File: htmlName, Content: "<p>"}, true},
		{"markdown", model.Result{Kind: model.ResultFile, File: "a.md", Content: "# a"}, true},
		{"unknown_extension", model.Result{Kind: model.ResultFile, File: "a.pdf", Content: "x"}, false},
		{"no_name", model.Result{Kind: model.ResultFile, Content: "x"}, false},
		{"too_big", model.Result{Kind: model.ResultFile, File: htmlName, Content: big}, false},
		{"file_on_another_kind", model.Result{Kind: model.ResultNothing, Text: "x", File: htmlName}, false},
	} {
		t.Run("AF-1_"+c.name, func(t *testing.T) {
			if err := c.res.Normalize().Validate(); (err == nil) != c.ok {
				t.Errorf("Validate = %v, want ok=%v", err, c.ok)
			}
		})
	}
}

func TestResultAttachments(t *testing.T) {
	att := func(name string, size int) model.Attachment {
		return model.Attachment{Name: name, Data: make([]byte, size)}
	}
	many := make([]model.Attachment, model.MaxAttachments+1)
	for i := range many {
		many[i] = att(fmt.Sprintf("p%d.png", i), 1)
	}
	pr := func(a ...model.Attachment) model.Result {
		return model.Result{Kind: model.ResultDonePR, PR: 1, Attachments: a}
	}
	for _, c := range []struct {
		name string
		res  model.Result
		ok   bool
	}{
		{"html_and_png", pr(att("mock.html", 3), att("shot.png", 3)), true},
		{"on_pushed", model.Result{Kind: model.ResultPushed, Branch: "b", Attachments: []model.Attachment{att("a.html", 1)}}, true},
		{"too_big", pr(att("mock.html", model.MaxResultFileBytes+1)), false},
		{"too_many", pr(many...), false},
		{"unknown_extension", pr(att("a.pdf", 1)), false},
		{"path_in_name", pr(att("../a.html", 1)), false},
		{"duplicate", pr(att("a.html", 1), att("a.html", 1)), false},
		{"on_nothing", model.Result{Kind: model.ResultNothing, Text: "x", Attachments: []model.Attachment{att("a.html", 1)}}, false},
	} {
		t.Run("AF-5_"+c.name, func(t *testing.T) {
			if err := c.res.Normalize().Validate(); (err == nil) != c.ok {
				t.Errorf("Validate = %v, want ok=%v", err, c.ok)
			}
		})
	}
}
