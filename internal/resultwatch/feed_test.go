package resultwatch

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const runToken = "run-secret"

var t0 = time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)

type feedEnv struct {
	st   *store.Store
	clk  *signalClock
	feed *Feeder
	runs string
	log  *bytes.Buffer
}

// newFeedEnv stores task t1 with run r1 in state, and a feeder over a fresh runs directory.
func newFeedEnv(t *testing.T, state model.RunState) *feedEnv {
	t.Helper()
	ctx := context.Background()
	clk := &signalClock{Manual: clock.NewManual(t0), waiting: make(chan struct{})}
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "fanin.db"), clk)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	err = st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: "alpha", Title: "build", Shape: model.ShapePR}); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t1", Number: 1, Token: runToken, State: state})
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	runs := t.TempDir()
	if err := os.Mkdir(filepath.Join(runs, "r1"), 0o700); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	return &feedEnv{st: st, clk: clk, runs: runs, log: &buf,
		feed: &Feeder{Store: st, Reports: report.New(st, clk, log), Clock: clk, Log: log, RunsDir: runs}}
}

func (e *feedEnv) dir() string { return filepath.Join(e.runs, "r1") }

func (e *feedEnv) result(t *testing.T) *model.Result {
	t.Helper()
	run, err := e.st.Run(context.Background(), "r1")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return run.Result
}

func (e *feedEnv) fileLeft() bool {
	_, err := os.Stat(filepath.Join(e.dir(), faninmcp.ResultFileName))
	return err == nil
}

func TestFeedReportsResultFile(t *testing.T) {
	t.Run("AW-42 a working run's result.json is its report", func(t *testing.T) {
		e := newFeedEnv(t, model.RunWorking)
		write(t, e.dir(), `{"token":"`+runToken+`","kind":"done_pr","pr":7}`)
		if err := e.feed.Feed(context.Background()); err != nil {
			t.Fatalf("Feed: %v", err)
		}
		want := &model.Result{Kind: model.ResultDonePR, PR: 7}
		if diff := cmp.Diff(want, e.result(t)); diff != "" {
			t.Errorf("run result (-want +got):\n%s", diff)
		}
		if e.fileLeft() {
			t.Error("result.json is still there; a stored report removes it")
		}
	})
	t.Run("AW-42 a stalled run reports too", func(t *testing.T) {
		e := newFeedEnv(t, model.RunStalled)
		write(t, e.dir(), `{"token":"`+runToken+`","kind":"nothing","text":"already fixed"}`)
		if err := e.feed.Feed(context.Background()); err != nil {
			t.Fatalf("Feed: %v", err)
		}
		if got := e.result(t); got == nil || got.Kind != model.ResultNothing {
			t.Errorf("run result = %+v, want nothing", got)
		}
	})
}

func TestFeedRefusesBadFiles(t *testing.T) {
	cases := []struct {
		name, data, warn string
	}{
		{"AW-42 wrong token", `{"token":"other","kind":"nothing","text":"x"}`, "wrong run token"},
		{"AW-42 unreadable", `{"token":"` + runToken + `","kind":"no`, "unreadable result.json"},
		{"AW-42 unknown kind", `{"token":"` + runToken + `","kind":"maybe"}`, "unknown"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newFeedEnv(t, model.RunWorking)
			write(t, e.dir(), tc.data)
			for range 2 {
				if err := e.feed.Feed(context.Background()); err != nil {
					t.Fatalf("Feed: %v", err)
				}
			}
			if got := e.result(t); got != nil {
				t.Errorf("run result = %+v, want none", got)
			}
			if !e.fileLeft() {
				t.Error("result.json is gone; a refused file stays for the worker to fix")
			}
			if n := strings.Count(e.log.String(), "resultwatch: result.json refused"); n != 1 {
				t.Errorf("%d refusal warnings over two passes, want 1:\n%s", n, e.log)
			}
			if !strings.Contains(e.log.String(), tc.warn) {
				t.Errorf("log lacks %q:\n%s", tc.warn, e.log)
			}
		})
	}
}

func TestFeedSkipsReportedRun(t *testing.T) {
	e := newFeedEnv(t, model.RunReported)
	write(t, e.dir(), `{"token":"`+runToken+`","kind":"nothing","text":"x"}`)
	if err := e.feed.Feed(context.Background()); err != nil {
		t.Fatalf("Feed: %v", err)
	}
	if got := e.result(t); got != nil {
		t.Errorf("run result = %+v, want none", got)
	}
	if !e.fileLeft() {
		t.Error("result.json of a reported run was consumed")
	}
}

func TestFeedNoFile(t *testing.T) {
	e := newFeedEnv(t, model.RunWorking)
	if err := e.feed.Feed(context.Background()); err != nil {
		t.Fatalf("Feed: %v", err)
	}
	if got := e.result(t); got != nil {
		t.Errorf("run result = %+v, want none", got)
	}
}

type failingSource struct{}

var errStore = errors.New("store down")

func (failingSource) OpenTasks(context.Context) ([]model.Task, error) { return nil, errStore }
func (failingSource) Runs(context.Context, model.TaskID) ([]model.Run, error) {
	return nil, errStore
}

func TestFeedStoreError(t *testing.T) {
	f := &Feeder{Store: failingSource{}, RunsDir: t.TempDir()}
	if err := f.Feed(context.Background()); !errors.Is(err, errStore) {
		t.Errorf("Feed = %v, want the store error", err)
	}
}

func TestFeedRunPollsUntilTheFileAppears(t *testing.T) {
	e := newFeedEnv(t, model.RunWorking)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	safego.Go(ctx, slog.New(slog.DiscardHandler), func(ctx context.Context) {
		defer close(done)
		e.feed.Run(ctx)
	})
	<-e.clk.waiting
	write(t, e.dir(), `{"token":"`+runToken+`","kind":"done_pr","pr":9}`)
	e.clk.Advance(DefaultEvery)
	<-e.clk.waiting // the second pass is done
	cancel()
	<-done
	if got := e.result(t); got == nil || got.PR != 9 {
		t.Errorf("run result = %+v, want done_pr 9", got)
	}
}
