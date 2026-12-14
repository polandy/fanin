//go:build integration && linux

package gen_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
)

func runGenCheck(t *testing.T, root string, args ...string) (runtime.Result, error) {
	t.Helper()
	return exec.Runner{}.Run(context.Background(), runtime.Cmd{
		Argv: append([]string{"scripts/check-gen.sh"}, args...), Dir: root, Timeout: runtime.ToolTimeout,
	})
}

// see SCENARIOS AC-11: gen-check passes on the repo and fails on a spec edited without make gen.
func TestAC11GenCheckFailsOnStaleClient(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if res, err := runGenCheck(t, root); err != nil {
		t.Fatalf("gen-check on the repo tree: %v\n%s%s", err, res.Stdout, res.Stderr)
	}
	spec, err := os.ReadFile(filepath.Join(root, "docs", "dev", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	probe := "  /api/v1/gen-probe:\n    get:\n      operationId: getGenProbe\n      x-fanin-auth: public\n      responses:\n        \"200\": {description: ok}\n"
	edited := strings.Replace(string(spec), "  /api/v1/health:", probe+"  /api/v1/health:", 1)
	if edited == string(spec) {
		t.Fatal("openapi.yaml has no /api/v1/health path to edit; update this test")
	}
	path := filepath.Join(t.TempDir(), "spec-edited.yaml")
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	if res, err := runGenCheck(t, root, path); err == nil {
		t.Fatalf("gen-check passed on a spec edited without make gen:\n%s", res.Stdout)
	}
}
