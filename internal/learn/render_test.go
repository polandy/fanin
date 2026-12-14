package learn_test

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/learn"
	"github.com/polandy/fanin/internal/model"
)

// TestSection lists the memory most-hit first, every field shown and an entry without examples read as rule and
// why (SCENARIOS RC-12).
func TestSection(t *testing.T) {
	if got := learn.Section(nil); got != "" {
		t.Errorf("Section(nil) = %q, want none", got)
	}
	list := []model.LearnEntry{
		{ID: 1, Cause: model.RedLint, Rule: "Old free text.", Why: "Because.", TaskID: taskOne, Hits: 1, LastHit: t0},
		{ID: 2, Cause: model.RedTest, Rule: ruleRunAll, TaskID: "t-2", PR: 4, Hits: 3, LastHit: t0},
	}
	want := learn.Heading + "\n" +
		"- [test] Run every package. (3 hits; source PR #4, task t-2)\n" +
		"- [lint] Old free text. (1 hit; source task t-1)\n" +
		"  why: Because.\n" +
		learn.Advice + "\n"
	if got := learn.Section(list); got != want {
		t.Errorf("Section =\n%s\nwant\n%s", got, want)
	}
}

// TestEvidence puts the stored lessons of one cause, fenced and redacted, into a learn task's evidence
// (SCENARIOS RC-14).
func TestEvidence(t *testing.T) {
	secret := "ghp_" + strings.Repeat("b", 30)
	list := []model.LearnEntry{
		{ID: 1, Cause: model.RedLint, Rule: ruleWrapText, Bad: "```\nfmt.Errorf(\"%v\")", TaskID: taskOne, PR: 2, Hits: 2},
		{ID: 2, Cause: model.RedLint, Rule: "Never paste " + secret + ".", TaskID: "t-3", Hits: 1},
		{ID: 3, Cause: model.RedTest, Rule: ruleRunAll, TaskID: "t-2", Hits: 5},
	}
	got := learn.Evidence(list, model.RedLint)
	for _, want := range []string{"Stored lessons of cause lint", "\n````\n", ruleWrapText, forge.Redacted} {
		if !strings.Contains(got, want) {
			t.Errorf("evidence lacks %q:\n%s", want, got)
		}
	}
	for _, banned := range []string{secret, ruleRunAll} {
		if strings.Contains(got, banned) {
			t.Errorf("evidence carries %q:\n%s", banned, got)
		}
	}
	if !strings.HasSuffix(got, "````\n") {
		t.Errorf("evidence is not closed by its fence:\n%s", got)
	}
	if got := learn.Evidence(list, model.RedE2E); got != "" {
		t.Errorf("evidence of a cause without lessons = %q, want none", got)
	}
}
