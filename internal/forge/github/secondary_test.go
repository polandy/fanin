package github_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	goruntime "runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/github"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	fieldCommits = "commits"
	oneCommit    = `{"commits":[{"messageHeadline":"a","messageBody":""}]}`
	twoCommits   = `{"commits":[{"messageHeadline":"a","messageBody":""},{"messageHeadline":"b","messageBody":""}]}`
	newHead      = "fff999"
	prURL        = "https://github.com/acme/widget/pull/42"
	flagState    = "--state"
	stateOpen    = "open"
	listFields   = "number,title,url,state,headRefName,headRefOid,baseRefName,isCrossRepository"

	secondaryNoWait = "gh: You have exceeded a secondary rate limit. (HTTP 403)"
	secondaryWait30 = "gh: You have exceeded a secondary rate limit. (HTTP 403)\nretry-after: 30"
)

var commitsArgv = []string{"gh", "pr", verbView, "42", flagRepo, repo, flagJSON, fieldCommits}

func noJitter(time.Duration) time.Duration { return 0 }

// awaitPending spins until n waits are armed on clk.
func awaitPending(clk *clock.Manual, n int) {
	for clk.Pending() < n {
		goruntime.Gosched()
	}
}

// prAsync runs c.PR in a goroutine and hands its error over.
func prAsync(c *github.Client) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := c.PR(context.Background(), repo, number)
		done <- err
	}()
	return done
}

func TestSecondaryRateLimit(t *testing.T) {
	t.Run("GH-96_a_secondary_limit_is_retried_after_retry_after", func(t *testing.T) {
		clk := clock.NewManual(start)
		r := testutil.NewRecordingRunner(t)
		t.Cleanup(r.Done)
		c := github.New(r, clk, nil, github.WithJitter(noJitter))
		r.Expect(viewArgv, testutil.Reply{ExitCode: 1, Stderr: secondaryWait30})
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		done := prAsync(c)
		awaitPending(clk, 1)
		clk.Advance(29 * time.Second)
		if got := len(r.Calls()); got != 1 {
			t.Fatalf("gh calls before retry-after = %d, want 1", got)
		}
		clk.Advance(time.Second)
		if err := <-done; err != nil {
			t.Fatalf("PR after the retry = %v, want success", err)
		}
		if got := len(r.Calls()); got != 2 {
			t.Errorf("gh calls = %d, want 2", got)
		}
		if _, ok := c.RateLimitedUntil(); ok {
			t.Error("a retried secondary limit left the account backoff set")
		}
	})

	t.Run("GH-96_without_retry_after_the_wait_doubles_with_jitter", func(t *testing.T) {
		clk := clock.NewManual(start)
		r := testutil.NewRecordingRunner(t)
		t.Cleanup(r.Done)
		jitter := func(max time.Duration) time.Duration { return max / 2 }
		c := github.New(r, clk, nil, github.WithJitter(jitter))
		r.Expect(viewArgv, testutil.Reply{ExitCode: 1, Stderr: secondaryNoWait})
		r.Expect(viewArgv, testutil.Reply{ExitCode: 1, Stderr: secondaryNoWait})
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		done := prAsync(c)
		first := forge.SecondaryBaseWait + jitter(forge.SecondaryBaseWait/forge.SecondaryJitterDiv)
		awaitPending(clk, 1)
		clk.Advance(first - time.Millisecond)
		if got := len(r.Calls()); got != 1 {
			t.Fatalf("gh calls before the first backoff ends = %d, want 1", got)
		}
		clk.Advance(time.Millisecond)
		second := min(2*forge.SecondaryBaseWait+jitter(2*forge.SecondaryBaseWait/forge.SecondaryJitterDiv),
			forge.SecondaryMaxWait)
		awaitPending(clk, 1)
		if got := len(r.Calls()); got != 2 {
			t.Fatalf("gh calls after the first backoff = %d, want 2", got)
		}
		clk.Advance(second)
		if err := <-done; err != nil {
			t.Fatalf("PR after two retries = %v, want success", err)
		}
	})

	t.Run("GH-97_a_persisting_secondary_limit_surfaces_after_the_retries", func(t *testing.T) {
		clk := clock.NewManual(start)
		r := testutil.NewRecordingRunner(t)
		t.Cleanup(r.Done)
		c := github.New(r, clk, nil, github.WithJitter(noJitter), github.WithSecondaryRetries(2))
		for range 3 {
			r.Expect(viewArgv, testutil.Reply{ExitCode: 1, Stderr: secondaryWait30})
		}
		done := prAsync(c)
		for range 2 {
			awaitPending(clk, 1)
			clk.Advance(30 * time.Second)
		}
		err := <-done
		if !errors.Is(err, forge.ErrRateLimited) || errors.Is(err, forge.ErrAuth) {
			t.Fatalf("error = %v, want the rate limit after the retries", err)
		}
		if got := len(r.Calls()); got != 3 {
			t.Errorf("gh calls = %d, want 1 try and 2 retries", got)
		}
		until, ok := c.RateLimitedUntil()
		if want := start.Add(90 * time.Second); !ok || !until.Equal(want) {
			t.Errorf("RateLimitedUntil = %v (%v), want the account held until %v", until, ok, want)
		}
	})

	t.Run("GH-97_a_wait_beyond_the_maximum_surfaces_at_once", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{ExitCode: 1, Stderr: "gh: You have exceeded a secondary rate limit.\nretry-after: 600"})
		_, err := c.PR(context.Background(), repo, number)
		if until, ok := forge.RateLimitUntil(err); !ok || !until.Equal(start.Add(600*time.Second)) {
			t.Errorf("until = %v (%v), want the advised wait without a retry", until, ok)
		}
	})

	t.Run("GH-96_other_calls_wait_out_the_pause_of_a_secondary_limit", func(t *testing.T) {
		clk := clock.NewManual(start)
		r := testutil.NewRecordingRunner(t)
		t.Cleanup(r.Done)
		c := github.New(r, clk, nil, github.WithJitter(noJitter))
		r.Expect(viewArgv, testutil.Reply{ExitCode: 1, Stderr: "HTTP 429\nretry-after: 20"})
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		first := prAsync(c)
		awaitPending(clk, 1)
		second := prAsync(c)
		awaitPending(clk, 2)
		if got := len(r.Calls()); got != 1 {
			t.Fatalf("gh calls during the pause = %d, want 1", got)
		}
		clk.Advance(20 * time.Second)
		for _, done := range []<-chan error{first, second} {
			if err := <-done; err != nil {
				t.Fatalf("call after the pause = %v", err)
			}
		}
	})

	t.Run("GH-34_a_primary_limit_is_not_retried", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{ExitCode: 1, Stderr: "gh: API rate limit exceeded (HTTP 403)\nretry-after: 30"})
		if _, err := c.PR(context.Background(), repo, number); !errors.Is(err, forge.ErrRateLimited) {
			t.Fatalf("error = %v, want the rate limit at once", err)
		}
	})
}

// gatedRunner holds every call until release and records the most calls in flight at once.
type gatedRunner struct {
	mu       sync.Mutex
	inFlight int
	peak     int
	started  int
	release  chan struct{}
	reply    []byte
}

func (g *gatedRunner) Run(ctx context.Context, _ runtime.Cmd) (runtime.Result, error) {
	g.mu.Lock()
	g.inFlight++
	g.started++
	g.peak = max(g.peak, g.inFlight)
	g.mu.Unlock()
	select {
	case <-g.release:
	case <-ctx.Done():
	}
	g.mu.Lock()
	g.inFlight--
	g.mu.Unlock()
	return runtime.Result{Stdout: g.reply}, nil
}

func (g *gatedRunner) counts() (started, peak int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.started, g.peak
}

func TestCallLimiter(t *testing.T) {
	t.Run("GH-98_concurrent_gates_never_exceed_the_limiter", func(t *testing.T) {
		const gates, limit = 6, 2
		clk := clock.NewManual(start)
		g := &gatedRunner{release: make(chan struct{}), reply: []byte(oneCommit)}
		lim := forge.NewLimiter(clk, limit, 0)
		clients := []*github.Client{github.New(g, clk, nil, github.WithLimiter(lim)), github.New(g, clk, nil, github.WithLimiter(lim))}
		var wg sync.WaitGroup
		for i := range gates {
			wg.Go(func() {
				if _, err := clients[i%2].Commits(context.Background(), repo, number); err != nil {
					t.Errorf("Commits: %v", err)
				}
			})
		}
		for started, _ := g.counts(); started < limit; started, _ = g.counts() {
			goruntime.Gosched()
		}
		for range gates {
			g.release <- struct{}{}
		}
		wg.Wait()
		if started, peak := g.counts(); started != gates || peak > limit {
			t.Errorf("calls = %d with %d at once, want %d with at most %d", started, peak, gates, limit)
		}
	})

	t.Run("GH-98_calls_start_no_closer_than_the_minimum_spacing", func(t *testing.T) {
		clk := clock.NewManual(start)
		lim := forge.NewLimiter(clk, 4, time.Second)
		release, err := lim.Acquire(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		release()
		got := make(chan error, 1)
		go func() {
			rel, err := lim.Acquire(context.Background())
			if err == nil {
				rel()
			}
			got <- err
		}()
		awaitPending(clk, 1)
		select {
		case err := <-got:
			t.Fatalf("second call started before the spacing: %v", err)
		default:
		}
		clk.Advance(time.Second)
		if err := <-got; err != nil {
			t.Errorf("Acquire after the spacing: %v", err)
		}
	})

	t.Run("GH-98_a_cancelled_wait_returns_the_context_error", func(t *testing.T) {
		clk := clock.NewManual(start)
		lim := forge.NewLimiter(clk, 1, 0)
		release, err := lim.Acquire(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := lim.Acquire(ctx); !errors.Is(err, context.Canceled) {
			t.Errorf("Acquire on a full limiter with a cancelled ctx = %v, want context.Canceled", err)
		}
	})

	t.Run("GH-98_a_nil_limiter_lets_every_call_through", func(t *testing.T) {
		var lim *forge.Limiter
		release, err := lim.Acquire(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		release()
	})
}

// viewWithHead is the PR view answer with head sha.
func viewWithHead(t *testing.T, sha string) testutil.Reply {
	doc := prDoc()
	doc["headRefOid"] = sha
	return testutil.Reply{Stdout: marshal(t, doc)}
}

func TestReadCache(t *testing.T) {
	const ttl = 10 * time.Second
	newCached := func(t *testing.T) (*github.Client, *testutil.RecordingRunner, *clock.Manual) {
		t.Helper()
		clk := clock.NewManual(start)
		r := testutil.NewRecordingRunner(t)
		t.Cleanup(r.Done)
		return github.New(r, clk, nil, github.WithReadCache(ttl)), r, clk
	}
	ctx := context.Background()

	t.Run("GH-99_a_commits_read_of_an_unchanged_head_is_not_repeated", func(t *testing.T) {
		c, r, clk := newCached(t)
		r.Expect(viewArgv, viewWithHead(t, headSHA))
		r.Expect(commitsArgv, testutil.Reply{Stdout: twoCommits})
		if _, err := c.PR(ctx, repo, number); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			msgs, err := c.Commits(ctx, repo, number)
			if err != nil || len(msgs) != 2 {
				t.Fatalf("Commits = %v, %v", msgs, err)
			}
		}
		clk.Advance(ttl)
		r.Expect(viewArgv, viewWithHead(t, headSHA))
		if _, err := c.PR(ctx, repo, number); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Commits(ctx, repo, number); err != nil {
			t.Fatal(err)
		}
		if got := len(r.Calls()); got != 3 {
			t.Errorf("gh calls = %d, want 2 views and 1 commits read", got)
		}
	})

	t.Run("GH-99_a_new_head_reads_the_commits_again", func(t *testing.T) {
		c, r, clk := newCached(t)
		r.Expect(viewArgv, viewWithHead(t, headSHA))
		r.Expect(commitsArgv, testutil.Reply{Stdout: oneCommit})
		if _, err := c.PR(ctx, repo, number); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Commits(ctx, repo, number); err != nil {
			t.Fatal(err)
		}
		clk.Advance(ttl)
		r.Expect(viewArgv, viewWithHead(t, newHead))
		r.Expect(commitsArgv, testutil.Reply{Stdout: twoCommits})
		if _, err := c.PR(ctx, repo, number); err != nil {
			t.Fatal(err)
		}
		msgs, err := c.Commits(ctx, repo, number)
		if err != nil || len(msgs) != 2 {
			t.Errorf("Commits on the new head = %v, %v, want the fresh list", msgs, err)
		}
	})

	t.Run("GH-99_without_a_known_head_every_commits_read_runs", func(t *testing.T) {
		c, r, _ := newCached(t)
		for range 2 {
			r.Expect(commitsArgv, testutil.Reply{Stdout: oneCommit})
			if _, err := c.Commits(ctx, repo, number); err != nil {
				t.Fatal(err)
			}
		}
	})

	t.Run("GH-99_a_failed_read_is_not_cached", func(t *testing.T) {
		c, r, _ := newCached(t)
		r.Expect(viewArgv, viewWithHead(t, headSHA))
		r.Expect(commitsArgv, testutil.Reply{ExitCode: 1, Stderr: netStderr})
		r.Expect(commitsArgv, testutil.Reply{Stdout: oneCommit})
		if _, err := c.PR(ctx, repo, number); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Commits(ctx, repo, number); !errors.Is(err, forge.ErrNetwork) {
			t.Fatalf("Commits = %v, want the network error", err)
		}
		if _, err := c.Commits(ctx, repo, number); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("GH-99_a_pr_view_inside_the_ttl_is_not_repeated_until_a_write", func(t *testing.T) {
		c, r, _ := newCached(t)
		r.Expect(viewArgv, viewWithHead(t, headSHA))
		first, err := c.PR(ctx, repo, number)
		if err != nil {
			t.Fatal(err)
		}
		second, err := c.PR(ctx, repo, number)
		if err != nil || second.HeadSHA != first.HeadSHA || len(second.Checks) != len(first.Checks) {
			t.Fatalf("cached PR = %+v, %v", second, err)
		}
		second.Checks[0].Name = "changed"
		third, err := c.PR(ctx, repo, number)
		if err != nil {
			t.Fatal(err)
		}
		if third.Checks[0].Name == "changed" {
			t.Error("a caller's change reached the cached view")
		}
		r.Expect([]string{"gh", "pr", "edit", "42", flagRepo, repo, "--title", "new"}, testutil.Reply{})
		if err := c.SetTitle(ctx, repo, number, "new"); err != nil {
			t.Fatal(err)
		}
		r.Expect(viewArgv, viewWithHead(t, headSHA))
		if _, err := c.PR(ctx, repo, number); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("GH-99_a_listed_head_change_drops_the_cached_view", func(t *testing.T) {
		c, r, _ := newCached(t)
		r.Expect(viewArgv, viewWithHead(t, headSHA))
		if _, err := c.PR(ctx, repo, number); err != nil {
			t.Fatal(err)
		}
		list := []map[string]any{{"number": number, "title": title, "url": prURL,
			keyState: "OPEN", "headRefName": headBranch, "headRefOid": newHead, "baseRefName": baseBranch}}
		r.Expect([]string{"gh", "pr", verbList, flagRepo, repo, flagState, stateOpen, flagLimit, "1000", flagJSON,
			listFields}, testutil.Reply{Stdout: marshal(t, list)})
		if _, err := c.ListOpen(ctx, repo); err != nil {
			t.Fatal(err)
		}
		r.Expect(viewArgv, viewWithHead(t, newHead))
		pr, err := c.PR(ctx, repo, number)
		if err != nil || pr.HeadSHA != newHead {
			t.Errorf("PR after a listed head change = %v, %v, want a fresh read", pr.HeadSHA, err)
		}
	})
}

func TestCallCounts(t *testing.T) {
	t.Run("GH-37_the_budget_report_counts_calls_per_operation", func(t *testing.T) {
		clk := clock.NewManual(start)
		r := testutil.NewRecordingRunner(t)
		t.Cleanup(r.Done)
		var buf bytes.Buffer
		c := github.New(r, clk, slog.New(slog.NewTextHandler(&buf, nil)), github.WithBudgetWatch())
		doc := `{"resources":{"core":{"limit":5000,"remaining":2600,"reset":1795600980},"graphql":{"limit":5000,"remaining":4000}}}`
		r.Expect(viewArgv, viewWithHead(t, headSHA))
		r.Expect([]string{"gh", api, "rate_limit"}, testutil.Reply{Stdout: doc})
		r.Expect(headCompareArgv(headSHA), compareDoc("added:a.go"))
		if _, err := c.Files(context.Background(), repo, number); err != nil {
			t.Fatal(err)
		}
		out := buf.String()
		for _, want := range []string{"forge: API calls", "gh pr view", "core_remaining=2600"} {
			if !strings.Contains(out, want) {
				t.Errorf("log = %q, want %q", out, want)
			}
		}
	})
}

func TestForgeCallDefaultsMatchConfig(t *testing.T) {
	if config.DefaultForgeMaxConcurrent != forge.DefaultMaxConcurrent ||
		config.DefaultForgeMinSpacing != forge.DefaultMinSpacing ||
		config.DefaultForgeSecondaryRetries != forge.DefaultSecondaryRetries ||
		config.DefaultForgePRViewTTL != forge.DefaultPRViewTTL {
		t.Error("GH-98: forge_calls defaults in internal/config differ from the forge package's")
	}
}
