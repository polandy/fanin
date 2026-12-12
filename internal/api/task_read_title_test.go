package api

import (
	"testing"

	"github.com/polandy/fanin/internal/intake"
)

// TestWholeTitleUI_R10 keeps the detail's whole title for both cut styles (SCENARIOS UI-R10).
func TestWholeTitleUI_R10(t *testing.T) {
	const line = "Implement the long running thing with many words and more words after the cut point here"
	const prompt = line + "\nsecond line"
	cases := []struct{ name, title, want string }{
		{"new cut with ellipsis", "Implement the long running thing with many words and more" + intake.TitleEllipsis, line},
		{"old cut without ellipsis", "Implement the long running thing with many words and mo", line},
		{"custom title", "My own title", "My own title"},
		{"whole line", line, line},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := wholeTitle(c.title, prompt); got != c.want {
				t.Fatalf("wholeTitle = %q, want %q", got, c.want)
			}
		})
	}
}
