package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/storetest"
)

// hexHead and parentHead are commits the review accepts as SHAs.
const (
	hexHead    = "abc1234def5678abc1234def5678abc1234def56"
	parentHead = "def5678abc1234def5678abc1234def5678abc12"
)

// ghLogin reads the login a review run posts as.
const ghLogin = "gh api user --jq .login"

// lostComments answers a review's commands; every comments read after the first meets a network failure.
type lostComments struct{ reads int }

func (l *lostComments) Run(_ context.Context, c runtime.Cmd) (runtime.Result, error) {
	argv := strings.Join(c.Argv, " ")
	switch {
	case argv == strings.Join(originArgv, " "):
		return runtime.Result{Stdout: []byte(origin.Stdout)}, nil
	case strings.HasPrefix(argv, "gh pr view"):
		return runtime.Result{Stdout: []byte(strings.Replace(ghView("SUCCESS"), `"abc123"`, `"`+hexHead+`"`, 1))}, nil
	case strings.HasPrefix(argv, "gh api graphql"):
		return runtime.Result{Stdout: []byte(ghStatuses)}, nil
	case argv == ghLogin:
		return runtime.Result{Stdout: []byte("octo\n")}, nil
	case strings.Contains(argv, "/comments"):
		l.reads++
		if l.reads == 1 {
			return runtime.Result{}, nil
		}
		return runtime.Result{}, &runtime.ExitError{Argv: c.Argv, Code: 1, StderrTail: ghBadGateway}
	case strings.Contains(argv, "rev-list --parents"):
		return runtime.Result{Stdout: []byte(hexHead + " " + parentHead + "\n")}, nil
	case slices.Contains(c.Argv, "merge-base"):
		return runtime.Result{Stdout: []byte(parentHead + "\n")}, nil
	case slices.Contains(c.Argv, "log"):
		return runtime.Result{Stdout: []byte("\x1e" + hexHead + "\n\nx.go\n")}, nil
	case c.Argv[0] == kindClaude:
		return runtime.Result{Stdout: []byte(`{"type":"result","subtype":"success","is_error":false,"result":"ok"}`)}, nil
	}
	return runtime.Result{}, nil
}

// endedClock records the waits asked for and ends each at once.
type endedClock struct {
	clock.Clock
	waits []time.Duration
}

func (c *endedClock) After(d time.Duration) <-chan time.Time {
	c.waits = append(c.waits, d)
	ch := make(chan time.Time, 1)
	ch <- c.Now()
	return ch
}

// see SCENARIOS GH-112
func TestDaemonReviewReReadsGH112(t *testing.T) {
	t.Run("GH-112_fanind_reads_the_comments_of_a_finished_review_again", func(t *testing.T) {
		cfg, err := config.Load(faninConfig(t))
		if err != nil {
			t.Fatal(err)
		}
		run := &lostComments{}
		f, err := newForges(cfg, run, func(string) string { return "" }, os.ReadFile, clock.NewManual(t0),
			slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		clk := &endedClock{Clock: clock.NewManual(t0)}
		rv := newReviews(f, run, clk, slog.New(slog.DiscardHandler), storetest.Open(t, clk), nil)

		_, err = rv.Review(t.Context(), betaOf(t, cfg), reviewRun, ghPRNumber, hexHead, "")

		if !errors.Is(err, forge.ErrNetwork) {
			t.Errorf("Review = %v, want forge.ErrNetwork", err)
		}
		if want := []time.Duration{10 * time.Second, 30 * time.Second, 60 * time.Second}; !slices.Equal(clk.waits, want) {
			t.Errorf("waits = %v, want %v", clk.waits, want)
		}
	})
}
