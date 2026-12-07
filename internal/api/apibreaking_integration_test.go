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

// see SCENARIOS AC-3: the api-breaking check compares against the merge base; scripts/test-checks.sh builds the repos.
func TestAC3APIBreakingComparesAgainstMergeBase(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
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
		if strings.Contains(line, "AC-3") {
			return
		}
	}
	t.Fatalf("scripts/test-checks.sh ran no AC-3 case:\n%s", res.Stdout)
}

// see SCENARIOS AC-7: gen-check passes on the repo and fails on a spec edited without make gen; scripts/test-checks.sh runs both.
func TestAC7GenCheckFailsOnStaleClient(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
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
		if strings.Contains(line, "AC-7 gen-check rejects") {
			return
		}
	}
	t.Fatalf("scripts/test-checks.sh ran no AC-7 case:\n%s", res.Stdout)
}
