package runtime

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

// see SCENARIOS SP-39: a run's TMPDIR comes after the inherited one, and the last one wins in a child.
func TestTempEnvWinsOverTheInheritedTMPDIR(t *testing.T) {
	const dir = "/srv/tmp/fanin-run-1000/a1-run-1"
	c := Cmd{Env: ClaudeTempEnv(dir)}
	want := []string{"TMPDIR=/srv/tmp", "TMPDIR=" + dir, "CLAUDE_CODE_TMPDIR=" + dir}
	if diff := cmp.Diff(want, c.Environ([]string{"TMPDIR=/srv/tmp"}, nil)); diff != "" {
		t.Errorf("child environment (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"TMPDIR=" + dir}, TempEnv(dir)); diff != "" {
		t.Errorf("TempEnv (-want +got):\n%s", diff)
	}
	if len(TempEnv("")) != 0 || len(ClaudeTempEnv("")) != 0 {
		t.Error("an empty directory still sets a variable")
	}
}
