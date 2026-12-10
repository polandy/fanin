//go:build integration && linux

package gen_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
)

// see SCENARIOS AC-11: gen-check passes on the repo and fails on a spec edited without make gen; scripts/test-checks.sh runs both.
func TestAC11GenCheckFailsOnStaleClient(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	res, err := exec.Runner{}.Run(context.Background(), runtime.Cmd{
		Argv: []string{"scripts/test-checks.sh"}, Dir: root, Timeout: runtime.ToolTimeout,
	})
	if err != nil {
		t.Fatalf("scripts/test-checks.sh failed: %v\n%s%s", err, res.Stdout, res.Stderr)
	}
	for _, line := range strings.Split(string(res.Stdout), "\n") {
		if strings.Contains(line, "AC-11 gen-check rejects") {
			return
		}
	}
	t.Fatalf("scripts/test-checks.sh ran no AC-11 case:\n%s", res.Stdout)
}
