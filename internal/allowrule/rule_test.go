package allowrule

import (
	"errors"
	"testing"
)

const (
	toolRead = "Read"
	toolBash = "Bash"
	toolEdit = "Edit"

	ruleGitStatus = "Bash(git status*)"
	ruleEditWork  = "Edit(/work/**)"
)

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		name, in string
		want     Rule
		err      bool
	}{
		{"PM-1_tool_only", toolRead, Rule{Tool: toolRead}, false},
		{"PM-1_tool_with_pattern", ruleGitStatus, Rule{Tool: toolBash, Spec: "git status*", Specific: true}, false},
		{"PM-1_mcp_tool", "mcp__fanin__fanin_progress", Rule{Tool: "mcp__fanin__fanin_progress"}, false},
		{"PM-1_empty", "", Rule{}, true},
		{"PM-1_empty_parens", "Bash()", Rule{}, true},
		{"PM-1_unclosed", "Bash(git status", Rule{}, true},
		{"PM-1_lowercase_tool", "bash", Rule{}, true},
		{"PM-1_blanket_bash", toolBash, Rule{}, true},
		{"PM-1_blanket_bash_star", "Bash(*)", Rule{}, true},
		{"PM-1_blanket_bash_prefix_star", "Bash(:*)", Rule{}, true},
		{"PM-1_blanket_edit_star", "Edit(*)", Rule{}, true},
		{"PM-1_space_in_tool", "Bash (ls)", Rule{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(tc.in)
			if tc.err {
				if !errors.Is(err, ErrRule) {
					t.Fatalf("Parse(%q) error = %v, want ErrRule", tc.in, err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("Parse(%q) = %+v, %v; want %+v", tc.in, got, err, tc.want)
			}
		})
	}
}

func TestMatch(t *testing.T) {
	for _, tc := range []struct {
		name, rule, tool, input string
		want                    bool
	}{
		{"PM-3_tool_rule_matches_any_input", toolRead, toolRead, "/etc/passwd", true},
		{"PM-3_other_tool", toolRead, "Write", "x", false},
		{"PM-3_prefix_pattern", ruleGitStatus, toolBash, "git status -s", true},
		{"PM-3_exact_pattern_no_match", "Bash(git status)", toolBash, "git status -s", false},
		{"PM-3_path_glob", ruleEditWork, toolEdit, "/work/a/b.go", true},
		{"PM-3_path_glob_outside", ruleEditWork, toolEdit, "/other/b.go", false},
		{"PM-5_chain_is_never_approved", ruleGitStatus, toolBash, "git status; rm -rf /", false},
		{"PM-5_pipe_is_never_approved", "Bash(git log*)", toolBash, "git log | sh", false},
		{"PM-5_substitution_is_never_approved", "Bash(echo*)", toolBash, "echo $(id)", false},
		{"PM-5_redirect_is_never_approved", "Bash(echo*)", toolBash, "echo x > /etc/y", false},
		{"PM-5_newline_is_never_approved", ruleGitStatus, toolBash, "git status\nrm x", false},
		{"PM-5_path_dotdot_is_never_approved", ruleEditWork, toolEdit, "/work/../etc/x", false},
		{"PM-5_bash_dotdot_segment_is_never_approved", "Bash(unzip -d /tmp/s/*)", toolBash, "unzip -d /tmp/s/../etc", false},
		{"PM-5_specific_rule_without_input", ruleGitStatus, toolBash, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := Parse(tc.rule)
			if err != nil {
				t.Fatal(err)
			}
			if got := r.Match(tc.tool, tc.input); got != tc.want {
				t.Errorf("%s.Match(%q, %q) = %v, want %v", tc.rule, tc.tool, tc.input, got, tc.want)
			}
		})
	}
}
