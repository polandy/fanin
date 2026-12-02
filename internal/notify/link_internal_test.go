package notify

import (
	"os"
	"strings"
	"testing"
)

// TestUIR00LinkMatchesRouter keeps the link constant in step with a hash form the web router accepts.
func TestUIR00LinkMatchesRouter(t *testing.T) {
	src, err := os.ReadFile("../api/web/app.js")
	if err != nil {
		t.Fatalf("read the web router: %v", err)
	}
	form := strings.TrimPrefix(taskPath, "/#")
	if !strings.Contains(string(src), "'"+form+"'") {
		t.Errorf("app.js route() lacks the hash prefix %q of the notifier link %q; the link would open the inbox", form, taskPath)
	}
}
