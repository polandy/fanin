package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/verify"
)

// flakyReadForge fails the PR read with errs in order, then answers the view.
type flakyReadForge struct {
	*statusForge
	errs []error
}

func (f *flakyReadForge) PR(ctx context.Context, repo string, n int) (forge.PR, error) {
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		f.reads++
		return forge.PR{}, err
	}
	return f.statusForge.PR(ctx, repo, n)
}

func (f *flakyReadForge) RequiredChecks(context.Context, string, string) ([]string, error) {
	return nil, nil
}

// stepClock advances the manual clock by every wait asked of it, as a wake-up on time.
type stepClock struct {
	*clock.Manual
	waits []time.Duration
}

func (c *stepClock) After(d time.Duration) <-chan time.Time {
	c.waits = append(c.waits, d)
	ch := c.Manual.After(d)
	c.Manual.Advance(d)
	return ch
}

func verifyReadRig(t *testing.T, f *flakyReadForge) (*forges, *stepClock, config.Project) {
	t.Helper()
	res, err := forge.NewResolver(map[string]forge.Named{"f": {Kind: forge.KindGitHub, Client: f}},
		map[string]string{project: "f"})
	if err != nil {
		t.Fatal(err)
	}
	r := testutil.NewRecordingRunner(t)
	t.Cleanup(r.Done)
	r.Expect([]string{gitBin, "-C", readsDir, gitRemote, gitGetURL, gitOrigin}, testutil.Reply{Stdout: "git@github.com:o/r.git\n"})
	clk := &stepClock{Manual: clock.NewManual(time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC))}
	book := verify.NewBook()
	book.Record(project, vsHead, passed("lint"))
	p := config.Project{Name: project, Path: readsDir, Base: "main"}
	return &forges{res: res, runner: r, clock: clk, book: book}, clk, p
}

func graphQLDown() error {
	return fmt.Errorf("gh pr view: exit 1: GraphQL: Something went wrong while executing your query: %w", forge.ErrNetwork)
}

// see SCENARIOS GT-17
func TestVerifyStatusReadRetryGT17(t *testing.T) {
	ctx := context.Background()
	t.Run("GT-17_a_transient_read_is_retried_with_backoff_and_then_posts", func(t *testing.T) {
		f := &flakyReadForge{statusForge: &statusForge{view: vsView()}, errs: []error{graphQLDown(), graphQLDown()}}
		fs, clk, p := verifyReadRig(t, f)
		if _, _, err := fs.For(ctx, p, vsPR); err != nil {
			t.Fatalf("For: %v", err)
		}
		if f.reads != 3 {
			t.Errorf("reads = %d, want 3 (two retried)", f.reads)
		}
		if len(clk.waits) != 2 || clk.waits[0] >= clk.waits[1] {
			t.Errorf("waits = %v, want two growing waits on the injected clock", clk.waits)
		}
		if len(f.posted) != 1 {
			t.Errorf("posted = %v, want the verify status", f.posted)
		}
	})
	t.Run("GT-17_an_exhausted_retry_says_it_was_retried", func(t *testing.T) {
		errs := make([]error, 10)
		for i := range errs {
			errs[i] = graphQLDown()
		}
		f := &flakyReadForge{statusForge: &statusForge{view: vsView()}, errs: errs}
		fs, clk, p := verifyReadRig(t, f)
		_, _, err := fs.For(ctx, p, vsPR)
		if !forge.Transient(err) || !strings.Contains(err.Error(), "retried") {
			t.Fatalf("err = %v, want a transient error saying it was retried", err)
		}
		if f.reads != len(clk.waits)+1 || len(clk.waits) == 0 {
			t.Errorf("reads = %d, waits = %v, want one more read than waits", f.reads, clk.waits)
		}
	})
	t.Run("GT-17_a_permanent_error_is_not_retried", func(t *testing.T) {
		f := &flakyReadForge{statusForge: &statusForge{view: vsView()}, errs: []error{forge.ErrNotFound}}
		fs, clk, p := verifyReadRig(t, f)
		_, _, err := fs.For(ctx, p, vsPR)
		if !errors.Is(err, forge.ErrNotFound) || f.reads != 1 || len(clk.waits) != 0 {
			t.Errorf("err = %v, reads = %d, waits = %v, want one read and no wait", err, f.reads, clk.waits)
		}
	})
}
