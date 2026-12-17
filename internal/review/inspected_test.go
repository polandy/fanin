package review

import (
	"errors"
	"strings"
	"testing"
)

const (
	inspA = "a-1.png"
	inspB = "b-2.png"
)

func TestUninspectedLabelPlacement(t *testing.T) {
	files := []File{{Name: inspA, Path: ".fanin-render/x/a-1.png"}, {Name: inspB, Path: ".fanin-render/x/b-2.png"}}
	tests := []struct {
		name    string
		body    string
		missing []string
	}{
		{"OC-10_label_at_line_start", "text\nInspected: a-1.png, b-2.png\n", nil},
		{"OC-10_label_mid_line_after_a_sentence", "Tokens, states, responsive. Inspected: a-1.png, b-2.png\nmore", nil},
		{"OC-10_label_in_bold", "Fine. **Inspected:** `a-1.png`, `b-2.png`.", nil},
		{"OC-10_label_in_any_case", "see inspected: a-1.png b-2.png", nil},
		{"OC-10_missing_file_still_reported", "Done. Inspected: a-1.png", []string{inspB}},
		{"OC-10_file_in_prose_without_label_not_counted", "I opened a-1.png and b-2.png.", []string{inspA, inspB}},
		{"OC-10_names_on_the_next_line_not_counted", "Inspected:\na-1.png, b-2.png", []string{inspA, inspB}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := uninspected(tc.body, files)
			if tc.missing == nil {
				if err != nil {
					t.Fatalf("err = %v, want nil", err)
				}
				return
			}
			var ue unreadableError
			if !errors.As(err, &ue) {
				t.Fatalf("err = %v, want unreadable", err)
			}
			if !strings.Contains(ue.reason, strings.Join(tc.missing, ", ")) {
				t.Errorf("reason %q does not name %v", ue.reason, tc.missing)
			}
			if !strings.Contains(ue.reason, "line of its own") {
				t.Errorf("reason %q does not ask for a line of its own", ue.reason)
			}
		})
	}
}
