package github_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/github"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

const (
	primaryStderr   = "GraphQL: API rate limit already exceeded for user ID 1234."
	secondaryStderr = "gh: You have exceeded a secondary rate limit. (HTTP 403)\nretry-after: 90"
	resetStderr     = "gh: API rate limit exceeded (HTTP 403)\nx-ratelimit-remaining: 0\nx-ratelimit-reset: 1795600980"
)

func TestRateLimit(t *testing.T) {
	cases := []struct {
		name   string
		stderr string
		want   time.Duration
	}{
		{"GH-34_primary_limit_without_a_reset_waits_the_default", primaryStderr, forge.RateLimitDefaultWait},
		{"GH-34_secondary_limit_waits_retry_after", secondaryStderr, 90 * time.Second},
		{"GH-34_reset_header_sets_the_wait", resetStderr, time.Unix(1795600980, 0).Sub(start)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := testutil.NewRecordingRunner(t)
			t.Cleanup(r.Done)
			c := github.New(r, clock.NewManual(start), nil, github.WithSecondaryRetries(0))
			r.Expect(viewArgv, testutil.Reply{ExitCode: 1, Stderr: tc.stderr})
			_, err := c.PR(context.Background(), repo, number)
			if !errors.Is(err, forge.ErrRateLimited) || errors.Is(err, forge.ErrAuth) {
				t.Fatalf("error = %v, want the rate limit class and not auth", err)
			}
			until, ok := forge.RateLimitUntil(err)
			if !ok || !until.Equal(start.Add(min(tc.want, forge.RateLimitMaxWait))) {
				t.Errorf("until = %v (%v), want %v", until, ok, start.Add(min(tc.want, forge.RateLimitMaxWait)))
			}
			if got := err.Error(); strings.Contains(got, "gh auth status") {
				t.Errorf("error = %q, want no auth hint for a rate limit", got)
			}
		})
	}

	t.Run("GH-34_an_unbounded_reset_is_cut_to_the_maximum", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{ExitCode: 1, Stderr: "HTTP 429\nretry-after: 86400"})
		_, err := c.PR(context.Background(), repo, number)
		until, ok := forge.RateLimitUntil(err)
		if !ok || !until.Equal(start.Add(forge.RateLimitMaxWait)) {
			t.Errorf("until = %v (%v), want %v", until, ok, start.Add(forge.RateLimitMaxWait))
		}
	})

	t.Run("GH-34_an_auth_failure_keeps_the_gh_auth_hint", func(t *testing.T) {
		c, r := newClient(t)
		r.Expect(viewArgv, testutil.Reply{ExitCode: 1, Stderr: "HTTP 401: Bad credentials"})
		_, err := c.PR(context.Background(), repo, number)
		if !errors.Is(err, forge.ErrAuth) || errors.Is(err, forge.ErrRateLimited) || !strings.Contains(err.Error(), "gh auth status") {
			t.Errorf("error = %v, want auth with the hint", err)
		}
	})

	t.Run("GH-36_the_shared_backoff_blocks_the_next_call_until_the_reset", func(t *testing.T) {
		clk := clock.NewManual(start)
		r := testutil.NewRecordingRunner(t)
		t.Cleanup(r.Done)
		c := github.New(r, clk, nil)
		r.Expect(viewArgv, testutil.Reply{ExitCode: 1, Stderr: primaryStderr})
		if _, err := c.PR(context.Background(), repo, number); !errors.Is(err, forge.ErrRateLimited) {
			t.Fatalf("first call error = %v, want a rate limit", err)
		}
		if _, err := c.PR(context.Background(), repo, number); !errors.Is(err, forge.ErrRateLimited) {
			t.Errorf("second call error = %v, want the backoff's rate limit", err)
		}
		if got := len(r.Calls()); got != 1 {
			t.Errorf("gh calls = %d, want 1: the second call never ran", got)
		}
		until, ok := c.RateLimitedUntil()
		if !ok || !until.Equal(start.Add(forge.RateLimitDefaultWait)) {
			t.Errorf("RateLimitedUntil = %v (%v), want the reset", until, ok)
		}
		clk.Advance(forge.RateLimitDefaultWait)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		if _, err := c.PR(context.Background(), repo, number); err != nil {
			t.Errorf("call after the reset: %v", err)
		}
		if _, ok := c.RateLimitedUntil(); ok {
			t.Error("RateLimitedUntil is still set after the reset")
		}
	})
}

func TestBudgetReport(t *testing.T) {
	budgetArgv := []string{"gh", api, "rate_limit"}
	doc := `{"resources":{"core":{"limit":5000,"remaining":4200},"graphql":{"limit":5000,"remaining":40}}}`
	t.Run("GH-37_a_low_graphql_budget_is_logged_once_per_interval", func(t *testing.T) {
		clk := clock.NewManual(start)
		r := testutil.NewRecordingRunner(t)
		t.Cleanup(r.Done)
		var buf bytes.Buffer
		log := slog.New(slog.NewTextHandler(&buf, nil))
		c := github.New(r, clk, log, github.WithBudgetWatch())
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		r.Expect(budgetArgv, testutil.Reply{Stdout: doc})
		if _, err := c.PR(context.Background(), repo, number); err != nil {
			t.Fatal(err)
		}
		out := buf.String()
		if !strings.Contains(out, forge.BudgetLowLog) || !strings.Contains(out, "graphql") ||
			!strings.Contains(out, "remaining=40") || strings.Contains(out, "resource=core") {
			t.Errorf("log = %q, want one low-budget line for graphql only", out)
		}
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		if _, err := c.PR(context.Background(), repo, number); err != nil {
			t.Fatal(err)
		}
		clk.Advance(forge.BudgetCheckInterval)
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		r.Expect(budgetArgv, testutil.Reply{Stdout: doc})
		if _, err := c.PR(context.Background(), repo, number); err != nil {
			t.Fatal(err)
		}
	})
}
