package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/safego"
)

// heldSource holds each build at its first store read until release, and fails it while fail is set.
type heldSource struct {
	*buildCounter
	entered chan struct{}
	release chan struct{}
}

func (h *heldSource) OpenTasks(ctx context.Context) ([]model.Task, error) {
	h.entered <- struct{}{}
	<-h.release
	return h.buildCounter.OpenTasks(ctx)
}

const concurrent = 8

// flightEnv is a server whose snapshot builds are held; joined gets one signal per request that waits on a build.
type flightEnv struct {
	*env
	src    *heldSource
	joined chan struct{}
}

func newFlightEnv(t *testing.T) *flightEnv {
	t.Helper()
	f := &flightEnv{joined: make(chan struct{}, concurrent)}
	f.env = newEnvConfig(t, func(cfg *Config) {
		f.src = &heldSource{buildCounter: &buildCounter{Source: cfg.Source},
			entered: make(chan struct{}, concurrent), release: make(chan struct{})}
		cfg.Source = f.src
		cfg.onSnapshotJoin = func() { f.joined <- struct{}{} }
	})
	seedTasks(t, f.env, "t1")
	return f
}

// all runs concurrent snapshot requests, releases the one build once the others wait on it, and returns the answers.
func (f *flightEnv) all(t *testing.T) []reply {
	t.Helper()
	replies := make(chan reply, concurrent)
	for range concurrent {
		safego.Go(context.Background(), slog.Default(), func(context.Context) {
			replies <- f.do(t, http.MethodGet, snapshotPath, ownerToken, nil)
		})
	}
	<-f.src.entered
	for range concurrent - 1 {
		<-f.joined
	}
	f.src.release <- struct{}{}
	out := make([]reply, 0, concurrent)
	for range concurrent {
		out = append(out, <-replies)
	}
	return out
}

// see SCENARIOS AC-39: concurrent requests of one key share one build and its answer.
func TestAC39ConcurrentRequestsBuildOnce(t *testing.T) {
	f := newFlightEnv(t)
	got := f.all(t)
	for _, r := range got {
		if r.StatusCode != http.StatusOK || string(r.Body) != string(got[0].Body) || r.Header.Get("ETag") != got[0].Header.Get("ETag") {
			t.Errorf("answer = %d %s, want 200 and the first answer", r.StatusCode, r.Body)
		}
	}
	if n := f.src.builds.Load(); n != 1 {
		t.Errorf("builds = %d, want 1", n)
	}
}

// see SCENARIOS AC-39: a failing build answers every waiter with its error, is not cached, and the next request builds.
func TestAC39FailedBuildReachesEveryWaiter(t *testing.T) {
	f := newFlightEnv(t)
	f.src.fail.Store(true)
	got := f.all(t)
	for _, r := range got {
		if r.StatusCode != http.StatusInternalServerError || string(r.Body) != string(got[0].Body) {
			t.Errorf("answer = %d %s, want 500 with the build's error", r.StatusCode, r.Body)
		}
	}
	f.src.fail.Store(false)
	close(f.src.release)
	next := f.do(t, http.MethodGet, snapshotPath, ownerToken, nil)
	if next.StatusCode != http.StatusOK || f.src.builds.Load() != 2 {
		t.Errorf("next request = %d with %d builds, want 200 and 2", next.StatusCode, f.src.builds.Load())
	}
}

// see SCENARIOS AC-39: a waiter whose context ends returns while the build still runs.
func TestAC39WaiterLeavesWithItsContext(t *testing.T) {
	var c snapCache
	key := snapKey{seq: 1}
	release, started := make(chan struct{}), make(chan struct{})
	built := make(chan error, 1)
	safego.Go(context.Background(), slog.Default(), func(ctx context.Context) {
		_, err := c.load(ctx, key, time.Time{}, func(context.Context) (snapEntry, error) {
			close(started)
			<-release
			return snapEntry{key: key}, nil
		})
		built <- err
	})
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.load(ctx, key, time.Time{}, func(context.Context) (snapEntry, error) {
		t.Error("the waiter built")
		return snapEntry{}, nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("waiter = %v, want context.Canceled", err)
	}
	close(release)
	if err := <-built; err != nil {
		t.Errorf("build = %v", err)
	}
}

// see SCENARIOS AC-39: the build does not end with the request that started it, and its waiters get the entry.
func TestAC39BuildOutlivesTheRequestThatStartedIt(t *testing.T) {
	joined := make(chan struct{})
	c := snapCache{joined: func() { close(joined) }}
	key := snapKey{seq: 1}
	release, started := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var buildErr error
	built := make(chan error, 1)
	safego.Go(context.Background(), slog.Default(), func(context.Context) {
		_, err := c.load(ctx, key, time.Time{}, func(ctx context.Context) (snapEntry, error) {
			close(started)
			<-release
			buildErr = ctx.Err()
			return snapEntry{key: key, tag: "built"}, ctx.Err()
		})
		built <- err
	})
	<-started
	var got snapEntry
	waited := make(chan error, 1)
	safego.Go(context.Background(), slog.Default(), func(context.Context) {
		var err error
		got, err = c.load(context.Background(), key, time.Time{}, func(context.Context) (snapEntry, error) {
			return snapEntry{}, errors.New("the waiter built")
		})
		waited <- err
	})
	<-joined
	cancel()
	close(release)
	if err := <-waited; err != nil || got.tag != "built" {
		t.Errorf("waiter = %q, %v, want the built entry", got.tag, err)
	}
	if err := <-built; err != nil || buildErr != nil {
		t.Errorf("build = %v, its context = %v, want both live", err, buildErr)
	}
}
