package runtime_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/polandy/fanin/internal/runtime"
)

func TestCuts(t *testing.T) {
	box := strings.Repeat("─", 10) // 3 bytes each
	for n := 0; n <= len(box)+1; n++ {
		t.Run("head", func(t *testing.T) {
			got := runtime.CutHead(box, n)
			if !utf8.ValidString(got) || len(got) > n || !strings.HasPrefix(box, got) {
				t.Errorf("Head(%d) = %q", n, got)
			}
		})
		t.Run("tail", func(t *testing.T) {
			got := runtime.CutTail(box, n)
			if !utf8.ValidString(got) || len(got) > n || !strings.HasSuffix(box, got) {
				t.Errorf("Tail(%d) = %q", n, got)
			}
		})
	}
	if got := runtime.CutHead("a\xffb", 10); got != "ab" {
		t.Errorf("invalid byte kept: %q", got)
	}
	if got := runtime.CutHead("abc", -1); got != "" {
		t.Errorf("negative max: %q", got)
	}
	if got := runtime.CutTail("abc", -1); got != "" {
		t.Errorf("negative max: %q", got)
	}
}
