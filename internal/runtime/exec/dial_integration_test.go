//go:build integration && linux

package exec_test

import (
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
)

func TestDialEchoesLinesThenCloses(t *testing.T) {
	c, err := exec.Dialer{}.Dial(t.Context(), runtime.Cmd{Argv: []string{"sh", "-c", "read l; echo got $l"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Send([]byte("one")); err != nil {
		t.Fatal(err)
	}
	if l := <-c.Lines(); l != "got one" {
		t.Errorf("line = %q, want %q", l, "got one")
	}
	if _, ok := <-c.Lines(); ok {
		t.Error("lines still open after the process ended")
	}
}

func TestDialCloseEndsTheProcess(t *testing.T) {
	c, err := exec.Dialer{}.Dial(t.Context(), runtime.Cmd{Argv: []string{"sh", "-c", "echo up; exec sleep 600"}})
	if err != nil {
		t.Fatal(err)
	}
	if l := <-c.Lines(); l != "up" {
		t.Fatalf("first line = %q", l)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	for range c.Lines() {
	}
}

// TestDialRefusesBadCommands covers SCENARIOS HC-19: a missing program is ErrProgramMissing, never a retry.
func TestDialRefusesBadCommands(t *testing.T) {
	if _, err := (exec.Dialer{}).Dial(t.Context(), runtime.Cmd{}); !errors.Is(err, runtime.ErrEmptyArgv) {
		t.Errorf("err = %v, want ErrEmptyArgv", err)
	}
	if _, err := (exec.Dialer{}).Dial(t.Context(), runtime.Cmd{Argv: []string{"fanin-no-such-bin"}}); !errors.Is(err, runtime.ErrProgramMissing) {
		t.Errorf("err = %v, want ErrProgramMissing", err)
	}
}
