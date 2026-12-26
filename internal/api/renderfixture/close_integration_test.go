//go:build integration && linux

package renderfixture

import (
	"bufio"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// see SCENARIOS SW-24: a stopped fixture command leaves nothing in its temp directory.
func TestSW24_TheCommandClosesTheFixtureOnASignal(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "serve")
	if out, err := osexec.CommandContext(t.Context(), "go", "build", "-tags", "render", "-o", bin, "./serve").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		t.Run("SW-24_"+sig.String(), func(t *testing.T) {
			tmp := t.TempDir()
			cmd := osexec.CommandContext(t.Context(), bin, "-addr", "127.0.0.1:0", "-generate")
			cmd.Env = append(os.Environ(), "TMPDIR="+tmp)
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			line, err := bufio.NewReader(out).ReadString('\n')
			if err != nil || !strings.HasPrefix(line, "listening on") {
				t.Fatalf("first line %q, %v; want the address", line, err)
			}
			if ents, err := os.ReadDir(tmp); err != nil || len(ents) != 2 {
				t.Errorf("while serving: %v, %v; want the two directories", ents, err)
			}
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Wait(); err != nil {
				t.Errorf("exit after %s: %v", sig, err)
			}
			if ents, err := os.ReadDir(tmp); err != nil || len(ents) != 0 {
				t.Errorf("after %s: %v, %v; want nothing left", sig, ents, err)
			}
		})
	}
}
