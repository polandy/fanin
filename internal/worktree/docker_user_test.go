package worktree

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// docker run commands that mount the checkout run as the caller, so no root-owned file lands in a worktree.
func TestCIScriptsRunContainersAsTheCaller(t *testing.T) {
	t.Run("SW-19_ci-ui_passes_--user_to_docker_run", func(t *testing.T) {
		b, err := os.ReadFile(filepath.Join("..", "..", "scripts", "ci-ui.sh"))
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "docker run") && !strings.Contains(line, `--user "$(id -u):$(id -g)"`) {
				t.Errorf("scripts/ci-ui.sh: %q has no --user; add --user \"$(id -u):$(id -g)\"", line)
			}
		}
	})
}
