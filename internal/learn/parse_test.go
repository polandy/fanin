package learn_test

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/learn"
	"github.com/polandy/fanin/internal/model"
)

// Shared rules and tasks of the learn tests.
const (
	ruleWrap     = "Wrap errors with %w."
	ruleWrapText = "Wrap errors."
	ruleRunAll   = "Run every package."
	taskOne      = "t-1"
)

const fullBody = `Adds the thing.

## Lessons

- cause: lint
  rule: Wrap errors with %w.
  why: errorlint flags %v on an error.
  check: golangci-lint run
  trigger: non-wrapping format verb for fmt.Errorf
  bad: fmt.Errorf("read: %v", err)
  good:
    if err != nil {
        return fmt.Errorf("read: %w", err)
    }

## Test plan

- cause: test
  rule: not part of the section
  check: none
`

// TestParse is the parser table: valid, malformed, oversized and unknown cause keys (SCENARIOS RC-8).
func TestParse(t *testing.T) {
	long := strings.Repeat("x", learn.MaxField+1)
	tests := []struct {
		name      string
		body      string
		want      []learn.Lesson
		malformed int
	}{
		{"RC-8_a_full_entry_keeps_every_field", fullBody, []learn.Lesson{{Cause: model.RedLint,
			Rule: ruleWrap, Why: "errorlint flags %v on an error.", Check: "golangci-lint run",
			Trigger: "non-wrapping format verb for fmt.Errorf", Bad: `fmt.Errorf("read: %v", err)`,
			Good: "if err != nil {\n    return fmt.Errorf(\"read: %w\", err)\n}"}}, 0},
		{"RC-8_without_examples_is_valid_and_check_none_is_empty",
			"## Lessons\n- cause: coverage\n  rule: Cover each branch.\n  why: The ratchet.\n  check: none\n",
			[]learn.Lesson{{Cause: model.RedCoverage, Rule: "Cover each branch.", Why: "The ratchet."}}, 0},
		{"RC-8_crlf_and_star_items_parse", "## lessons\r\n* cause: scope\r\n  rule: Stay in scope.\r\n  check: make scope\r\n",
			[]learn.Lesson{{Cause: model.RedScope, Rule: "Stay in scope.", Check: "make scope"}}, 0},
		{"RC-12_no_section_is_nothing", "Just a body.\n\n- cause: lint\n  rule: r\n  check: none\n", nil, 0},
		{"RC-12_an_empty_body_is_nothing", "", nil, 0},
		{"RC-8_unknown_cause_key", "## Lessons\n- cause: flaky\n  rule: r\n  check: none\n", nil, 1},
		{"RC-8_infra_is_no_lesson_cause", "## Lessons\n- cause: infra\n  rule: r\n  check: none\n", nil, 1},
		{"RC-8_missing_rule", "## Lessons\n- cause: lint\n  check: none\n", nil, 1},
		{"RC-8_missing_check", "## Lessons\n- cause: lint\n  rule: r\n", nil, 1},
		{"RC-8_missing_cause", "## Lessons\n- rule: r\n  check: none\n", nil, 1},
		{"RC-8_unknown_field", "## Lessons\n- cause: lint\n  rule: r\n  check: none\n  owner: me\n", nil, 1},
		{"RC-8_duplicate_field", "## Lessons\n- cause: lint\n  rule: r\n  rule: s\n  check: none\n", nil, 1},
		{"RC-8_a_second_line_of_a_one_line_field", "## Lessons\n- cause: lint\n  rule: r\n  more text\n  check: none\n", nil, 1},
		{"RC-8_oversized_rule", "## Lessons\n- cause: lint\n  rule: " + long + "\n  check: none\n", nil, 1},
		{"RC-8_oversized_check", "## Lessons\n- cause: lint\n  rule: r\n  check: " + long + "\n", nil, 1},
		{"RC-8_oversized_examples_are_cut_to_three_lines_of_the_field_cap",
			"## Lessons\n- cause: lint\n  rule: r\n  check: none\n  bad:\n    a\n    b\n    c\n    d\n  good: " + long + "\n",
			[]learn.Lesson{{Cause: model.RedLint, Rule: "r", Bad: "a\nb\nc",
				Good: strings.Repeat("x", learn.MaxField-3) + "..."}}, 0},
		{"RC-8_past_three_entries_are_dropped", "## Lessons\n" + strings.Repeat("- cause: lint\n  rule: r\n  check: none\n", 5),
			[]learn.Lesson{{Cause: model.RedLint, Rule: "r"}, {Cause: model.RedLint, Rule: "r"},
				{Cause: model.RedLint, Rule: "r"}}, 2},
		{"RC-8_a_bad_entry_does_not_spoil_the_next",
			"## Lessons\nprose before\n- cause: nope\n  rule: r\n  check: none\n- cause: e2e\n  rule: Run e2e.\n  check: make e2e\n",
			[]learn.Lesson{{Cause: model.RedE2E, Rule: "Run e2e.", Check: "make e2e"}}, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, malformed := learn.Parse(tc.body)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("lessons (-want +got):\n%s", diff)
			}
			if malformed != tc.malformed {
				t.Errorf("malformed = %d, want %d", malformed, tc.malformed)
			}
		})
	}
}
