package hygiene

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/config"
)

const (
	rulePattern = `^feat: .+ \(#\d+\)$`
	goodTitle   = "feat: add the widget (#42)"
	refsKey     = "Refs:"
)

// TestCheck covers SCENARIOS PH-10 to PH-11: the configured title pattern and commit trailers.
func TestCheck(t *testing.T) {
	p := config.Project{Name: "alpha", PRTitlePattern: rulePattern, CommitTrailers: []string{"Spec", "Refs"}}
	both := []string{"feat: one\n\nSpec: PH-10", "fix: two\n\nRefs: #7"}
	for _, tc := range []struct {
		name    string
		p       config.Project
		title   string
		commits []string
		want    []string
	}{
		{"PH-11_good_title_and_trailers", p, goodTitle, both, nil},
		{"PH-10_bad_title_names_pattern_and_title", p, "feat: add the widget", both,
			[]string{rulePattern, "feat: add the widget"}},
		{"PH-10_missing_trailer_is_named", p, goodTitle, []string{"feat: one\n\nSpec: PH-10"}, []string{refsKey}},
		{"PH-10_trailer_key_is_case_insensitive", p, goodTitle, []string{"a\n\nspec: x\nrefs: y"}, nil},
		{"PH-10_a_subject_line_is_no_trailer", p, goodTitle, []string{"Spec: x", "Refs: y"}, []string{"Spec:", refsKey}},
		{"PH-11_no_rules_no_violations", config.Project{}, "anything", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := strings.Join(Check(tc.p, tc.title, tc.commits), "\n")
			if len(tc.want) == 0 && got != "" {
				t.Fatalf("Check = %q, want none", got)
			}
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("Check = %q, lacks %q", got, w)
				}
			}
		})
	}
}

func TestDescribe(t *testing.T) {
	t.Run("PH-13_names_both_rules_for_the_worker_prompt", func(t *testing.T) {
		got := Describe(config.Project{PRTitlePattern: rulePattern, CommitTrailers: []string{"Spec", "Refs"}})
		for _, w := range []string{rulePattern, "Spec:", refsKey} {
			if !strings.Contains(got, w) {
				t.Errorf("Describe = %q, lacks %q", got, w)
			}
		}
	})
	t.Run("PH-13_no_rules_is_empty", func(t *testing.T) {
		if got := Describe(config.Project{}); got != "" {
			t.Errorf("Describe = %q, want empty", got)
		}
	})
}
