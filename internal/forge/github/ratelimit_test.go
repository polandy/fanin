package github_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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
	noneUsedUp      = `{"resources":{"core":{"remaining":4200},"graphql":{"remaining":40}}}`
	resetStderr     = "gh: API rate limit exceeded (HTTP 403)\nx-ratelimit-remaining: 0\nx-ratelimit-reset: 1795600980"
)

var rateLimitArgv = []string{"gh", api, "rate_limit"}

const resetNotRead = "forge: rate limit reset not read, waiting the default"

// usedUp is a rate_limit document; a resource with a zero reset has points left.
func usedUp(core, graphql time.Time) string {
	res := func(reset time.Time) string {
		if reset.IsZero() {
			return `{"limit":5000,"remaining":4200,"reset":1}`
		}
		return fmt.Sprintf(`{"limit":5000,"remaining":0,"reset":%d}`, reset.Unix())
	}
	return fmt.Sprintf(`{"resources":{"core":%s,"graphql":%s}}`, res(core), res(graphql))
}

// limitedCall fails one PR view with stderr; reads answer the rate_limit calls that follow it.
func limitedCall(t *testing.T, stderr string, reads ...testutil.Reply) (*github.Client, *bytes.Buffer, error) {
	t.Helper()
	r := testutil.NewRecordingRunner(t)
	t.Cleanup(r.Done)
	var buf bytes.Buffer
	c := github.New(r, clock.NewManual(start), slog.New(slog.NewTextHandler(&buf, nil)), github.WithSecondaryRetries(0))
	r.Expect(viewArgv, testutil.Reply{ExitCode: 1, Stderr: stderr})
	for _, read := range reads {
		r.Expect(rateLimitArgv, read)
	}
	_, err := c.PR(context.Background(), repo, number)
	return c, &buf, err
}

func wantReset(t *testing.T, err error, until time.Time, known bool) {
	t.Helper()
	got, ok := forge.RateLimitUntil(err)
	if !ok || !got.Equal(until) || forge.RateLimitKnown(err) != known {
		t.Errorf("until = %v (%v), known %v; want %v, known %v", got, ok, forge.RateLimitKnown(err), until, known)
	}
}

// see SCENARIOS GH-103
func TestPrimaryReset(t *testing.T) {
	in := start.Add
	header := func(at time.Time) string {
		return fmt.Sprintf("gh: API rate limit exceeded (HTTP 403)\nx-ratelimit-remaining: 0\nx-ratelimit-reset: %d", at.Unix())
	}

	t.Run("GH-103_a_primary_limit_without_a_reset_takes_it_from_rate_limit", func(t *testing.T) {
		c, _, err := limitedCall(t, primaryStderr, testutil.Reply{Stdout: usedUp(time.Time{}, in(50*time.Minute))})
		wantReset(t, err, in(50*time.Minute), true)
		if until, ok := c.RateLimitedUntil(); !ok || !until.Equal(in(50*time.Minute)) {
			t.Errorf("RateLimitedUntil = %v (%v), want the reset", until, ok)
		}
	})

	t.Run("GH-103_both_resources_used_up_take_the_later_reset", func(t *testing.T) {
		for _, doc := range []string{
			usedUp(in(20*time.Minute), in(40*time.Minute)), usedUp(in(40*time.Minute), in(20*time.Minute)),
		} {
			_, _, err := limitedCall(t, primaryStderr, testutil.Reply{Stdout: doc})
			wantReset(t, err, in(40*time.Minute), true)
		}
	})

	t.Run("GH-103_a_known_reset_50_minutes_away_is_not_cut_to_15", func(t *testing.T) {
		_, _, err := limitedCall(t, header(in(50*time.Minute)))
		wantReset(t, err, in(50*time.Minute), true)
	})

	t.Run("GH-103_a_reset_past_the_cap_is_cut_to_one_hour_plus_margin", func(t *testing.T) {
		_, _, err := limitedCall(t, header(in(3*time.Hour)))
		wantReset(t, err, in(forge.PrimaryResetMaxWait), true)
		_, _, err = limitedCall(t, primaryStderr, testutil.Reply{Stdout: usedUp(in(3*time.Hour), time.Time{})})
		wantReset(t, err, in(forge.PrimaryResetMaxWait), true)
	})

	t.Run("GH-103_a_header_reset_that_is_not_ahead_is_read_from_rate_limit", func(t *testing.T) {
		_, _, err := limitedCall(t, header(start), testutil.Reply{Stdout: usedUp(in(30*time.Minute), time.Time{})})
		wantReset(t, err, in(30*time.Minute), true)
	})

	t.Run("GH-103_a_past_header_reset_without_a_read_one_waits_the_default", func(t *testing.T) {
		for name, read := range map[string]testutil.Reply{
			"call_fails":      {ExitCode: 1},
			"nothing_used_up": {Stdout: noneUsedUp},
		} {
			t.Run(name, func(t *testing.T) {
				c, _, err := limitedCall(t, header(in(-time.Minute)), read)
				wantReset(t, err, in(forge.RateLimitDefaultWait), false)
				if until, ok := c.RateLimitedUntil(); !ok || !until.Equal(in(forge.RateLimitDefaultWait)) {
					t.Errorf("RateLimitedUntil = %v (%v), want the backoff held for the default wait", until, ok)
				}
			})
		}
	})

	t.Run("GH-103_retry_after_is_a_guess_and_reads_nothing", func(t *testing.T) {
		_, _, err := limitedCall(t, "gh: API rate limit exceeded (HTTP 403)\nretry-after: 86400")
		wantReset(t, err, in(forge.RateLimitMaxWait), false)
	})

	t.Run("GH-103_a_failed_rate_limit_read_waits_the_default", func(t *testing.T) {
		for _, tc := range []struct {
			name, reason string
			reply        testutil.Reply
		}{
			{"call_fails", "code 1", testutil.Reply{ExitCode: 1}},
			{"bad_json", "invalid character", testutil.Reply{Stdout: "nope"}},
			{"nothing_used_up", "no resource is used up", testutil.Reply{Stdout: noneUsedUp}},
			{"reset_in_the_past", "not after now", testutil.Reply{Stdout: usedUp(start, in(-time.Minute))}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, buf, err := limitedCall(t, primaryStderr, tc.reply)
				wantReset(t, err, in(forge.RateLimitDefaultWait), false)
				out := buf.String()
				if strings.Count(out, resetNotRead) != 1 || !strings.Contains(out, tc.reason) {
					t.Errorf("log = %q, want one warning naming %q", out, tc.reason)
				}
			})
		}
	})

	t.Run("GH-103_a_call_held_back_by_the_backoff_keeps_known", func(t *testing.T) {
		for _, known := range []bool{true, false} {
			doc := noneUsedUp
			if known {
				doc = usedUp(time.Time{}, in(50*time.Minute))
			}
			c, _, first := limitedCall(t, primaryStderr, testutil.Reply{Stdout: doc})
			_, held := c.PR(context.Background(), repo, number)
			want, _ := forge.RateLimitUntil(first)
			wantReset(t, held, want, known)
		}
	})
}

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
			if tc.stderr == primaryStderr {
				r.Expect(rateLimitArgv, testutil.Reply{Stdout: noneUsedUp})
			}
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

	t.Run("GH-34_a_secondary_limit_with_a_past_reset_waits_the_default", func(t *testing.T) {
		past := fmt.Sprintf("HTTP 429\nx-ratelimit-reset: %d", start.Add(-time.Minute).Unix())
		c, _, err := limitedCall(t, past)
		var rl *forge.RateLimitedError
		if !errors.As(err, &rl) || !rl.Secondary {
			t.Fatalf("error = %v, want a secondary rate limit", err)
		}
		// With no retries left the client names its own wait, never one that is already over.
		if until, ok := c.RateLimitedUntil(); !ok || !until.After(start) {
			t.Errorf("RateLimitedUntil = %v (%v), want a wait after now", until, ok)
		}
	})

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
		r.Expect(rateLimitArgv, testutil.Reply{Stdout: noneUsedUp})
		if _, err := c.PR(context.Background(), repo, number); !errors.Is(err, forge.ErrRateLimited) {
			t.Fatalf("first call error = %v, want a rate limit", err)
		}
		if _, err := c.PR(context.Background(), repo, number); !errors.Is(err, forge.ErrRateLimited) {
			t.Errorf("second call error = %v, want the backoff's rate limit", err)
		}
		if got := len(r.Calls()); got != 2 {
			t.Errorf("gh calls = %d, want 2: the failed call and the reset read, not the second call", got)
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
	doc := `{"resources":{"core":{"limit":5000,"remaining":4200},"graphql":{"limit":5000,"remaining":40}}}`
	t.Run("GH-37_a_low_graphql_budget_is_logged_once_per_interval", func(t *testing.T) {
		clk := clock.NewManual(start)
		r := testutil.NewRecordingRunner(t)
		t.Cleanup(r.Done)
		var buf bytes.Buffer
		log := slog.New(slog.NewTextHandler(&buf, nil))
		c := github.New(r, clk, log, github.WithBudgetWatch())
		r.Expect(viewArgv, testutil.Reply{Stdout: marshal(t, prDoc())})
		r.Expect(rateLimitArgv, testutil.Reply{Stdout: doc})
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
		r.Expect(rateLimitArgv, testutil.Reply{Stdout: doc})
		if _, err := c.PR(context.Background(), repo, number); err != nil {
			t.Fatal(err)
		}
	})
}
