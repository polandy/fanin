//go:build integration && linux

package exec_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/exec"
)

func TestStreamDeliversLinesThenCloses(t *testing.T) {
	lines, err := exec.Streamer{}.Stream(t.Context(), runtime.Cmd{Argv: []string{"sh", "-c", "echo one; echo two"}})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for l := range lines {
		got = append(got, l)
	}
	if diff := cmp.Diff([]string{"one", "two"}, got); diff != "" {
		t.Errorf("lines (-want +got):\n%s", diff)
	}
}

func TestStreamEndsWithCtx(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	lines, err := exec.Streamer{}.Stream(ctx, runtime.Cmd{Argv: []string{"sh", "-c", "echo up; exec sleep 600"}, Timeout: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if l := <-lines; l != "up" {
		t.Fatalf("first line = %q", l)
	}
	cancel()
	for range lines {
	}
}

func TestStreamRefusesBadCommands(t *testing.T) {
	if _, err := (exec.Streamer{}).Stream(t.Context(), runtime.Cmd{}); !errors.Is(err, runtime.ErrEmptyArgv) {
		t.Errorf("err = %v, want ErrEmptyArgv", err)
	}
	if _, err := (exec.Streamer{}).Stream(t.Context(), runtime.Cmd{Argv: []string{"/nonexistent/fanin-bin"}}); err == nil {
		t.Error("want start error")
	}
}
