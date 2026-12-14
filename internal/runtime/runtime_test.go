package runtime_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/polandy/fanin/internal/runtime"
)

const tail = "nope"

func TestExitErrorMatchedWithErrorsAs(t *testing.T) {
	err := fmt.Errorf("run gh: %w", &runtime.ExitError{Argv: []string{"gh", "pr"}, Code: 3, StderrTail: tail})
	var ee *runtime.ExitError
	if !errors.As(err, &ee) {
		t.Fatal("errors.As did not match *ExitError")
	}
	if ee.Code != 3 || ee.StderrTail != tail {
		t.Errorf("got code=%d tail=%q", ee.Code, ee.StderrTail)
	}
	for _, want := range []string{"gh pr", "3", tail} {
		if !strings.Contains(ee.Error(), want) {
			t.Errorf("Error() = %q, missing %q", ee.Error(), want)
		}
	}
}

func TestTail(t *testing.T) {
	long := strings.Repeat("x", runtime.StderrTailLimit+10)
	if got := runtime.Tail([]byte(long)); len(got) != runtime.StderrTailLimit {
		t.Errorf("len = %d, want %d", len(got), runtime.StderrTailLimit)
	}
	if got := runtime.Tail([]byte("short\n")); got != "short" {
		t.Errorf("got %q", got)
	}
}

func TestTailKeepsRunes(t *testing.T) {
	got := runtime.Tail([]byte("x" + strings.Repeat("─", runtime.StderrTailLimit)))
	if !utf8.ValidString(got) {
		t.Errorf("Tail split a rune: %q", got[:8])
	}
}

func TestExitErrorKeepsStderrCause(t *testing.T) {
	ee := &runtime.ExitError{Argv: []string{"hc", "run", strings.Repeat("p", 5000)}, Code: 2, StderrTail: "the cause"}
	if got := ee.Error(); len(got) > 400 || !strings.HasSuffix(got, "the cause") {
		t.Errorf("Error() = %q, want short argv then the cause", got)
	}
}

func TestCmdCheckDirNamesTheMissingDirectory(t *testing.T) {
	missing := t.TempDir() + "/gone"
	for name, tc := range map[string]struct {
		dir     string
		wantErr bool
	}{
		"unset_dir_is_fine":    {dir: ""},
		"existing_dir_is_fine": {dir: t.TempDir()},
		"missing_dir_is_named": {dir: missing, wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			err := runtime.Cmd{Argv: []string{"git"}, Dir: tc.dir}.CheckDir()
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("CheckDir = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, runtime.ErrDirMissing) || !strings.Contains(err.Error(), missing) ||
				strings.Contains(err.Error(), "git") {
				t.Fatalf("CheckDir = %v, want ErrDirMissing naming %s and not the program", err, missing)
			}
		})
	}
}
