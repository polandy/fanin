//go:build integration && linux

package api_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
)

// see SCENARIOS AC-3: the api-breaking check compares against the merge base; scripts/test-api-breaking.sh builds the repos.
func TestAC3APIBreakingComparesAgainstMergeBase(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	res, err := exec.Runner{}.Run(context.Background(), runtime.Cmd{
		Argv: []string{"scripts/test-api-breaking.sh"}, Dir: root, Timeout: runtime.ToolTimeout,
	})
	if err != nil {
		t.Fatalf("scripts/test-api-breaking.sh failed: %v\n%s%s", err, res.Stdout, res.Stderr)
	}
	for _, line := range strings.Split(string(res.Stdout), "\n") {
		if strings.Contains(line, "AC-3") {
			return
		}
	}
	t.Fatalf("scripts/test-api-breaking.sh ran no AC-3 case:\n%s", res.Stdout)
}
