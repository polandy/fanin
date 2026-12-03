package permission

import (
	"errors"
	"testing"
)

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		name, in string
		want     Rule
		err      bool
	}{
		{"PM-1_tool_only", "Read", Rule{Tool: "Read"}, false},
		{"PM-1_tool_with_pattern", "Bash(git status*)", Rule{Tool: "Bash", Spec: "git status*", Specific: true}, false},
		{"PM-1_mcp_tool", "mcp__fanin__fanin_progress", Rule{Tool: "mcp__fanin__fanin_progress"}, false},
		{"PM-1_empty", "", Rule{}, true},
		{"PM-1_empty_parens", "Bash()", Rule{}, true},
		{"PM-1_unclosed", "Bash(git status", Rule{}, true},
		{"PM-1_lowercase_tool", "bash", Rule{}, true},
		{"PM-1_blanket_bash", "Bash", Rule{}, true},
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
		{"PM-3_tool_rule_matches_any_input", "Read", "Read", "/etc/passwd", true},
		{"PM-3_other_tool", "Read", "Write", "x", false},
		{"PM-3_prefix_pattern", "Bash(git status*)", "Bash", "git status -s", true},
		{"PM-3_exact_pattern_no_match", "Bash(git status)", "Bash", "git status -s", false},
		{"PM-3_path_glob", "Edit(/work/**)", "Edit", "/work/a/b.go", true},
		{"PM-3_path_glob_outside", "Edit(/work/**)", "Edit", "/other/b.go", false},
		{"PM-5_chain_is_never_approved", "Bash(git status*)", "Bash", "git status; rm -rf /", false},
		{"PM-5_pipe_is_never_approved", "Bash(git log*)", "Bash", "git log | sh", false},
		{"PM-5_substitution_is_never_approved", "Bash(echo*)", "Bash", "echo $(id)", false},
		{"PM-5_redirect_is_never_approved", "Bash(echo*)", "Bash", "echo x > /etc/y", false},
		{"PM-5_newline_is_never_approved", "Bash(git status*)", "Bash", "git status\nrm x", false},
		{"PM-5_path_dotdot_is_never_approved", "Edit(/work/**)", "Edit", "/work/../etc/x", false},
		{"PM-5_specific_rule_without_input", "Bash(git status*)", "Bash", "", false},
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
