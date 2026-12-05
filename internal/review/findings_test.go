package review_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/review"
)

func block(json string) string { return "```" + review.FindingsFence + "\n" + json + "\n```" }

func commentWith(json string) string {
	return "## PR quality review\n\n- x.go:3 lacks a test.\n\n" + block(json) + "\n\n```fanin-blockers\n[" + openBlocker + "]\n```\n\nMerge readiness: Not ready"
}

// findingPath is the path of the sample finding.
const findingPath = "internal/x.go"

// wantFinding is what oneFinding parses to.
var wantFinding = model.Finding{Rule: "test-names", Layer: model.LayerCheck, Path: findingPath,
	Severity: model.SeverityMajor}

const oneFinding = `[{"rule":"test-names","layer":"check","path":"` + findingPath + `","severity":"major"}]`

// see SCENARIOS QL-12
func TestParseFindings(t *testing.T) {
	two := `[{"rule":"test-names","layer":"check","path":"` + findingPath + `","severity":"major"},` +
		`{"rule":"new-key","layer":"human","path":"docs/dev/a.md","severity":"minor"}]`
	tests := []struct {
		name string
		body string
		want []model.Finding
	}{
		{"QL-12_one_finding", commentWith(oneFinding), []model.Finding{wantFinding}},
		{"QL-12_two_findings", commentWith(two), []model.Finding{
			wantFinding,
			{Rule: "new-key", Layer: model.LayerHuman, Path: "docs/dev/a.md", Severity: model.SeverityMinor}}},
		{"QL-12_empty_list_is_no_findings", commentWith(`[]`), nil},
		{"QL-12_crlf", strings.ReplaceAll(commentWith(oneFinding), "\n", "\r\n"), []model.Finding{wantFinding}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := review.ParseFindings(tc.body)
			if err != nil {
				t.Fatalf("ParseFindings: %v", err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("findings (-want +got):\n%s", diff)
			}
		})
	}
}

// see SCENARIOS QL-13
func TestParseFindingsUnreadable(t *testing.T) {
	tests := map[string]string{
		"QL-13_missing_block":     "## PR quality review\n- fine\nMerge readiness: Ready",
		"QL-13_unclosed_block":    "## PR quality review\n```" + review.FindingsFence + "\n[]\nMerge readiness: Ready",
		"QL-13_two_blocks":        commentWith(`[]`) + "\n" + block(`[]`),
		"QL-13_not_json":          commentWith(`rule: x`),
		"QL-13_truncated_json":    commentWith(`[{"rule":"a","layer":"check"`),
		"QL-13_not_a_list":        commentWith(`{"rule":"a"}`),
		"QL-13_empty_block":       commentWith(``),
		"QL-13_unknown_key":       commentWith(`[{"rule":"a","layer":"check","path":"x.go","severity":"major","why":"y"}]`),
		"QL-13_missing_rule":      commentWith(`[{"layer":"check","path":"x.go","severity":"major"}]`),
		"QL-13_missing_path":      commentWith(`[{"rule":"a","layer":"check","severity":"major"}]`),
		"QL-13_unknown_layer":     commentWith(`[{"rule":"a","layer":"magic","path":"x.go","severity":"major"}]`),
		"QL-13_missing_layer":     commentWith(`[{"rule":"a","path":"x.go","severity":"major"}]`),
		"QL-13_unknown_severity":  commentWith(`[{"rule":"a","layer":"check","path":"x.go","severity":"loud"}]`),
		"QL-13_missing_severity":  commentWith(`[{"rule":"a","layer":"check","path":"x.go"}]`),
		"QL-13_trailing_garbage":  commentWith(`[] []`),
		"QL-13_null_entry":        commentWith(`[null]`),
		"QL-13_blank_rule":        commentWith(`[{"rule":" ","layer":"check","path":"x.go","severity":"major"}]`),
		"QL-13_wrong_fence_label": "## PR quality review\n```json\n[]\n```\nMerge readiness: Ready",
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := review.ParseFindings(body)
			if !errors.Is(err, review.ErrUnreadable) {
				t.Errorf("ParseFindings = %v, %v; want ErrUnreadable", got, err)
			}
		})
	}
}
