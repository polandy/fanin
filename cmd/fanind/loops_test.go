package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/safego"
)

// see SCENARIOS FP-17, FP-18: a panic in a loop stops fanind with the panic, logs its stack and health names the
// loop as not running.
func TestLoopsPanicStopsFanind(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	logs := &lockedBuffer{}
	l := newLoops(cancel, slog.New(slog.NewTextHandler(logs, nil)))
	<-l.Go(ctx, loopScheduler, func(context.Context) { panic("boom") })

	cause := context.Cause(ctx)
	if !errors.Is(cause, errLoopPanic) || !errors.Is(cause, safego.ErrPanic) || !strings.Contains(cause.Error(), "boom") {
		t.Errorf("cause = %v, want errLoopPanic naming the panic", cause)
	}
	for _, want := range []string{"loop=" + loopScheduler, "boom", "stack=", "loops_test.go"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("logs miss %q:\n%s", want, logs)
		}
	}
	if got := l.Problems(); len(got) != 1 || !strings.HasPrefix(got[0], loopScheduler+" loop is not running") {
		t.Errorf("Problems = %q, want the scheduler named as not running", got)
	}
}

// see SCENARIOS FP-18: a loop that ends on an error stops fanind with that error; one that ends cleanly does not.
func TestLoopsErrorAndCleanEnd(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	l := newLoops(cancel, slog.New(slog.DiscardHandler))
	<-l.Go(ctx, loopResultWatch, func(context.Context) {})
	if err := context.Cause(ctx); err != nil || len(l.Problems()) != 0 {
		t.Fatalf("clean end: cause %v, problems %q; want neither", err, l.Problems())
	}
	want := errors.New("store gone")
	<-l.GoErr(ctx, loopScheduler, func(context.Context) error { return want })
	if cause := context.Cause(ctx); !errors.Is(cause, want) {
		t.Errorf("cause = %v, want %v", cause, want)
	}
	if diff := cmp.Diff([]string{loopScheduler + " loop is not running: store gone"}, l.Problems()); diff != "" {
		t.Errorf("Problems (-want +got):\n%s", diff)
	}
}

// quietLoops are loops whose stop fails t: a loop under test must neither panic nor end on an error.
func quietLoops(t *testing.T) *loops {
	t.Helper()
	return newLoops(func(err error) { t.Errorf("a loop stopped fanind: %v", err) }, slog.New(slog.DiscardHandler))
}

// see SCENARIOS FP-19: fanind's long-lived loops start through loops; safego.Go is left to the guard itself and
// to serve's short-lived goroutines.
func TestLoopsGuardEveryLoopFP19(t *testing.T) {
	allowed := map[string]int{"loops.go": 1, "main.go": 2}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		body, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(string(body), "safego.Go("); n != allowed[f] {
			t.Errorf("%s starts %d goroutines through safego.Go, want %d: start a long-lived loop through loops.Go", f, n, allowed[f])
		}
	}
}
