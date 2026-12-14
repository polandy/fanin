package learn

import (
	"errors"
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

const claudeMD = "CLAUDE.md"

func curate() Curate {
	return Curate{Project: projAlpha, AllowedPaths: []string{claudeMD, ".claude/skills/", "scripts/lint/"},
		CurateAfter: 5, Budget: 20000, Chars: 24310,
		Merges: []model.LearnRow{
			{LearnTask: model.LearnTask{TaskID: "alpha-7", Cause: model.RedLint, Kind: model.LearnFix,
				MergeCommit: "abc1234", Verdict: model.VerdictEffective}, PR: 31},
			{LearnTask: model.LearnTask{TaskID: "alpha-9", Cause: model.RedCoverage, Kind: model.LearnFix,
				MergeCommit: "bcd2345", Verdict: model.VerdictIneffective}, PR: 33},
			{LearnTask: model.LearnTask{TaskID: "alpha-12", Cause: model.RedCoverage, Kind: model.LearnFollowUp}},
		},
		Lessons: []model.LearnEntry{
			{ID: 4, Cause: model.RedTest, Rule: "Run the whole suite before pushing.", Why: "A red test elsewhere fails CI.",
				TaskID: "alpha-3", PR: 20, Hits: 3},
			{ID: 9, Cause: model.RedLint, Rule: "Name repeated literals as constants.", TaskID: "alpha-5", Hits: 1,
				Check: "make lint"},
		}}
}

// TestLR18CurateGolden: see SCENARIOS LR-18; the curate text lists the learn merges and the lessons and states the
// rules for merging, replacing and removing learned lines.
func TestLR18CurateGolden(t *testing.T) {
	goldenCheck(t, "curate.golden", CurateText(curate()))
}

// TestLR18CurateTextEdges: see SCENARIOS LR-18; no budget, no lessons and no allowed paths read as such.
func TestLR18CurateTextEdges(t *testing.T) {
	c := curate()
	c.Budget, c.Lessons, c.AllowedPaths = 0, nil, nil
	text := CurateText(c)
	for _, want := range []string{"No learn.instruction_budget is set", "- none stored",
		"the paths learn.allowed_paths names", "unknown (merged outside fanin)", "not judged yet"} {
		if !contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	c.Lessons = []model.LearnEntry{{ID: 1, Cause: model.RedLint, Rule: "Never paste " + fakeToken, TaskID: "a"}}
	if text := CurateText(c); contains(text, fakeToken) {
		t.Errorf("text carries the token:\n%s", text)
	}
}

// TestLR16InstructionChars: see SCENARIOS LR-16; the budget counts the characters of the Markdown files under the
// allowed paths only.
func TestLR16InstructionChars(t *testing.T) {
	fsys := fstest.MapFS{
		claudeMD:                          {Data: []byte("äbc\n")},
		"AGENTS.md":                       {Data: []byte("not allowed")},
		".claude/skills/a/SKILL.md":       {Data: []byte("12345")},
		".claude/skills/a/helper.sh":      {Data: []byte("not markdown")},
		"scripts/lint/rules.md":           {Data: []byte("xy")},
		"scripts/lint/check.go":           {Data: []byte("package lint")},
		"docs/dev/spec/learn.md":          {Data: []byte("outside")},
		".claude/skills/b/nested/deep.md": {Data: []byte("z")},
	}
	got, err := InstructionChars(fsys, []string{claudeMD, ".claude/skills/", "scripts/lint/**", "missing/"})
	if err != nil {
		t.Fatalf("InstructionChars: %v", err)
	}
	if want := 4 + 5 + 2 + 1; got != want {
		t.Errorf("InstructionChars = %d, want %d", got, want)
	}
	t.Run("LR-16_an_unreadable_tree_is_an_error", func(t *testing.T) {
		if _, err := InstructionChars(brokenFS{}, []string{claudeMD}); err == nil {
			t.Error("InstructionChars over a broken tree = nil error, want one")
		}
	})
}

type brokenFS struct{}

var errBroken = errors.New("broken disk")

func (brokenFS) Open(string) (fs.File, error) { return nil, errBroken }

// TestLR15CurateDue: see SCENARIOS LR-15, LR-16; either trigger trips, and the budget only with a new learn merge.
func TestLR15CurateDue(t *testing.T) {
	tests := []struct {
		name                         string
		merges, after, chars, budget int
		want                         bool
	}{
		{"LR-15_below_curate_after", 4, 5, 0, 0, false},
		{"LR-15_at_curate_after", 5, 5, 0, 0, true},
		{"LR-16_over_the_budget", 1, 5, 20001, 20000, true},
		{"LR-16_at_the_budget", 1, 5, 20000, 20000, false},
		{"LR-16_over_the_budget_without_a_new_merge", 0, 5, 30000, 20000, false},
		{"LR-16_no_budget_set", 1, 5, 30000, 0, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := CurateDue(tc.merges, tc.after, tc.chars, tc.budget); got != tc.want {
				t.Errorf("CurateDue(%d, %d, %d, %d) = %v, want %v", tc.merges, tc.after, tc.chars, tc.budget, got,
					tc.want)
			}
		})
	}
}

// TestLR19Folded: see SCENARIOS LR-19; the ids of the "## Folded lessons" section of a curate PR body.
func TestLR19Folded(t *testing.T) {
	body := "## Summary\n- lesson 3 is not folded here\n\n## Folded lessons\n- lesson 4: now a lint rule\n" +
		"* 9: covered by CLAUDE.md\n- #12 merged into 4\n- no id here\n\n## Removed rules\n- lesson 5: gone\n"
	if diff := cmp.Diff([]int64{4, 9, 12}, Folded(body)); diff != "" {
		t.Errorf("Folded (-want +got):\n%s", diff)
	}
	if got := Folded("## Summary\nnothing\n"); len(got) != 0 {
		t.Errorf("Folded without the section = %v, want none", got)
	}
}

// TestLR18CurateTextFences: see SCENARIOS LR-18; no merges read as none and a lesson holding a fence gets a longer one.
func TestLR18CurateTextFences(t *testing.T) {
	c := curate()
	c.Merges = nil
	c.Lessons = []model.LearnEntry{{ID: 1, Cause: model.RedLint, Rule: "Close the ``` fence.", TaskID: "a"}}
	text := CurateText(c)
	if !contains(text, "```text\n- none\n```") || !contains(text, "````\n- lesson 1:") {
		t.Errorf("text lacks the empty merge list or the longer fence:\n%s", text)
	}
}

// TestLR16Root: see SCENARIOS LR-16; the walk starts at the directory before the first wildcard.
func TestLR16Root(t *testing.T) {
	for in, want := range map[string]string{"*.md": ".", "docs/*.md": "docs", "a/b/": "a/b", "CLAUDE.md": "CLAUDE.md",
		"/": "."} {
		if got := root(in); got != want {
			t.Errorf("root(%q) = %q, want %q", in, got, want)
		}
	}
}
