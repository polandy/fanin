// Package github is the forge.Forge for GitHub. It calls gh and gh api through runtime.Runner; the forge's token,
// when set, reaches only these calls as GH_TOKEN, else gh uses its own login.
package github

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/runtime"
)

// Program is the gh binary, resolved on PATH.
const Program = "gh"

// TokenVar is the variable gh reads its token from.
const TokenVar = "GH_TOKEN"

// MergeRetryDelays are the waits before each retry of a squash merge that failed on the network (see SCENARIOS
// MG-6).
var MergeRetryDelays = []time.Duration{10 * time.Second, 30 * time.Second, 60 * time.Second}

const (
	secondaryMarker = "secondary rate limit"
	http429         = "HTTP 429"
)

// gh exits 1 for every failure, so its stderr is the only signal of the cause.
var (
	networkMarkers = []string{
		"error connecting to", "dial tcp", "i/o timeout", "connection reset", "connection refused",
		"TLS handshake timeout", "no such host", "HTTP 500", "HTTP 502", "HTTP 503", "HTTP 504",
		"Something went wrong while executing your query", "Bad Gateway", "Service Unavailable", "Gateway Timeout",
		"Gateway Time-out", "timed out",
	}
	// rateLimitMarkers are gh's answers to a primary or secondary limit; they win over the 403 of authMarkers.
	rateLimitMarkers = []string{"API rate limit", secondaryMarker, http429}
	// primaryMarkers are gh's wordings of the primary hourly quota.
	primaryMarkers  = []string{"API rate limit exceeded", "API rate limit already exceeded"}
	retryAfterRe    = regexp.MustCompile(`(?i)retry-after:?\s*(\d+)`)
	remainingZeroRe = regexp.MustCompile(`(?i)x-ratelimit-remaining:?\s*0\b`)
	resetRe         = regexp.MustCompile(`(?i)x-ratelimit-reset:?\s*(\d{9,})`)
	// authMarkers are gh's answers to a login or token the forge refuses.
	authMarkers = []string{"HTTP 401", "HTTP 403", "Bad credentials", "gh auth login"}
	// straightQuotes folds the typographic quotes of gh's answers, so that one marker spelling matches both.
	straightQuotes = strings.NewReplacer("\u2018", "'", "\u2019", "'", "\u201c", `"`, "\u201d", `"`)
	// headMovedMarkers are gh's answers to a merge whose --match-head-commit is no longer the head.
	headMovedMarkers = []string{"Head branch was modified", "xpected head sha didn't match"}
	// mergePolicyMarkers are gh's answers to a merge the base branch's protection refuses.
	mergePolicyMarkers = []string{"base branch policy prohibits the merge"}
	// tooLargeMarkers are gh's answers to a diff over GitHub's size limit.
	tooLargeMarkers = []string{"HTTP 406", "diff exceeded the maximum number of"}
	// tokenScopeMarkers are gh's answers to a call the token's scopes do not allow; they win over the 403 of authMarkers.
	tokenScopeMarkers = []string{"without `workflow` scope"}
	// notMergeableMarkers are gh's answers to a PR that no longer merges cleanly into its base.
	notMergeableMarkers = []string{"cannot be cleanly created", "is not mergeable", "Merge conflict", "merge conflict"}
	notFoundMarkers     = []string{
		"HTTP 404", "Could not resolve to a", "no pull requests found", "Reference does not exist",
	}
)

// Client talks to GitHub through gh.
type Client struct {
	runner runtime.Runner
	clock  clock.Clock
	log    *slog.Logger
	scrub  *forge.Scrubber
	token  forge.Secret
	// backoff is the account's shared rate-limit wait; every call of the client honours it.
	backoff forge.Backoff
	// pause is the account's secondary-limit wait: calls wait it out instead of failing (SCENARIOS GH-96).
	pause            forge.Backoff
	budget           budgetWatch
	limiter          *forge.Limiter
	secondaryRetries int
	jitter           func(limit time.Duration) time.Duration
	calls            callCounts
	cache            readCache
}

// Option configures New.
type Option func(*Client)

// WithScrubber sets the filter every PR text and status description passes before it is posted; the default is
// forge.DefaultScrubber.
func WithScrubber(s *forge.Scrubber) Option { return func(c *Client) { c.scrub = s } }

// WithToken gives every gh call the token as GH_TOKEN; an empty one leaves gh on its own login.
func WithToken(token forge.Secret) Option { return func(c *Client) { c.token = token } }

// WithLimiter makes every gh call of the client take a slot of l, which fanind shares across its forge clients
// (SCENARIOS GH-98).
func WithLimiter(l *forge.Limiter) Option { return func(c *Client) { c.limiter = l } }

// WithSecondaryRetries sets how often a secondary rate limit is retried before it surfaces (default
// forge.DefaultSecondaryRetries).
func WithSecondaryRetries(n int) Option { return func(c *Client) { c.secondaryRetries = max(n, 0) } }

// WithJitter replaces the random jitter of the secondary backoff; f returns a duration in [0, limit).
func WithJitter(f func(limit time.Duration) time.Duration) Option {
	return func(c *Client) { c.jitter = f }
}

// randomJitter is a random duration in [0, limit).
func randomJitter(limit time.Duration) time.Duration {
	if limit <= 0 {
		return 0
	}
	return rand.N(limit)
}

// Authed adds a non-empty token to cmd as GH_TOKEN and lets it through the runner's secrets filter.
func Authed(cmd runtime.Cmd, token forge.Secret) runtime.Cmd {
	if token.Empty() {
		return cmd
	}
	cmd.Env = append(slices.Clone(cmd.Env), TokenVar+"="+token.Reveal())
	cmd.Secrets = append(slices.Clone(cmd.Secrets), TokenVar)
	return cmd
}

// Authed adds the client's token to a gh command of the caller's own, as WithToken does for the client's calls.
func (c *Client) Authed(cmd runtime.Cmd) runtime.Cmd { return Authed(cmd, c.token) }

var _ forge.Forge = (*Client)(nil)

// New returns a Client; a nil logger logs nowhere.
func New(runner runtime.Runner, clk clock.Clock, log *slog.Logger, opts ...Option) *Client {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	c := &Client{runner: runner, clock: clk, log: log, scrub: forge.DefaultScrubber(),
		secondaryRetries: forge.DefaultSecondaryRetries, jitter: randomJitter}
	for _, o := range opts {
		o(c)
	}
	return c
}

// gh runs one gh call and turns a failure into a redacted error wrapping a forge sentinel where one fits. A secondary
// rate limit is retried after its advised wait, else a jittered doubling backoff, up to the client's retries; a
// persisting one sets the account backoff and surfaces (SCENARIOS GH-96, GH-97).
func (c *Client) gh(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	argv := append([]string{Program}, args...)
	op := opName(argv)
	for attempt := 0; ; attempt++ {
		out, err := c.once(ctx, stdin, argv, op)
		var rl *forge.RateLimitedError
		if !errors.As(err, &rl) || !rl.Secondary {
			return out, err
		}
		wait := c.secondaryWait(rl.Detail, attempt)
		now := c.clock.Now()
		if attempt >= c.secondaryRetries || wait > forge.SecondaryMaxWait {
			rl.Until = now.Add(min(wait, forge.RateLimitMaxWait))
			c.backoff.Extend(rl.Until, false)
			c.log.WarnContext(ctx, "forge: secondary rate limit persists", "op", op, "retries", attempt, "until", rl.Until)
			return nil, rl
		}
		c.pause.Extend(now.Add(wait), false)
		c.log.WarnContext(ctx, "forge: secondary rate limit, retrying", "op", op, "attempt", attempt+1, "wait", wait)
		if err := c.wait(ctx, wait); err != nil {
			return nil, fmt.Errorf("forge: %s: %w", op, err)
		}
	}
}

// secondaryWait is retry-after when gh names it, else SecondaryBaseWait doubled per attempt plus jitter, capped at
// SecondaryMaxWait.
func (c *Client) secondaryWait(detail string, attempt int) time.Duration {
	if d, ok := retryAfter(detail); ok {
		return d
	}
	base := forge.SecondaryBaseWait << min(attempt, maxShift)
	return min(base+c.jitter(base/forge.SecondaryJitterDiv), forge.SecondaryMaxWait)
}

// maxShift bounds the doubling of the secondary backoff so it cannot overflow.
const maxShift = 16

// once runs gh a single time: it honours the account backoff and the secondary pause, takes a limiter slot, and
// classifies a failure.
func (c *Client) once(ctx context.Context, stdin []byte, argv []string, op string) ([]byte, error) {
	if until, known, ok := c.backoff.Until(c.clock.Now()); ok {
		return nil, &forge.RateLimitedError{Until: until, Known: known, Detail: op + " held back by the account's rate limit"}
	}
	if until, _, ok := c.pause.Until(c.clock.Now()); ok {
		if err := c.wait(ctx, until.Sub(c.clock.Now())); err != nil {
			return nil, fmt.Errorf("forge: %s: %w", op, err)
		}
	}
	release, err := c.limiter.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("forge: %s: %w", op, err)
	}
	c.calls.add(countKey(argv))
	res, err := c.runner.Run(ctx, Authed(runtime.Cmd{Argv: argv, Stdin: stdin, Timeout: runtime.ForgeTimeout}, c.token))
	release()
	if err == nil {
		c.watchBudget(ctx)
		return res.Stdout, nil
	}
	return nil, c.classify(ctx, op, err)
}

// classify turns a failed gh run into a redacted error wrapping a forge sentinel where one fits.
func (c *Client) classify(ctx context.Context, op string, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("forge: %s: %w", op, ctxErr)
	}
	var exit *runtime.ExitError
	if !errors.As(err, &exit) {
		return forge.RedactError(fmt.Errorf("forge: %s: %w", op, err))
	}
	// The ExitError is not wrapped: its argv and stderr would reach callers unredacted.
	tail := forge.BoundText(c.token.Scrub(exit.StderrTail))
	match := straightQuotes.Replace(tail)
	switch {
	case containsAny(match, rateLimitMarkers):
		detail := fmt.Sprintf("%s: exit %d: %s", op, exit.Code, tail)
		if secondaryLimit(match) {
			until := c.clock.Now().Add(rateLimitWait(match, c.clock.Now()))
			return &forge.RateLimitedError{Until: until, Detail: detail, Secondary: true}
		}
		until, known := c.primaryWait(ctx, match)
		c.backoff.Extend(until, known)
		c.log.WarnContext(ctx, "forge: rate limited", "op", op, "until", until, "reset_known", known)
		return &forge.RateLimitedError{Until: until, Known: known, Detail: detail}
	case exit.Code < 0:
		// A gh killed by a signal (a deploy restart) says nothing about the forge or the login.
		return fmt.Errorf("%w: %s: killed by a signal (exit %d): %s", forge.ErrNetwork, op, exit.Code, tail)
	case containsAny(match, networkMarkers):
		return fmt.Errorf("%w: %s: exit %d: %s", forge.ErrNetwork, op, exit.Code, tail)
	case containsAny(match, headMovedMarkers):
		return fmt.Errorf("%w: %s: exit %d: %s", forge.ErrHeadMoved, op, exit.Code, tail)
	case containsAny(match, tooLargeMarkers):
		return fmt.Errorf("%w: %s: exit %d: %s", forge.ErrTooLarge, op, exit.Code, tail)
	case containsAny(match, mergePolicyMarkers):
		return fmt.Errorf("%w: %s: exit %d: %s", forge.ErrMergePolicy, op, exit.Code, tail)
	case containsAny(match, tokenScopeMarkers):
		return fmt.Errorf("%w: %s: exit %d: %s; refresh the token with the workflow scope", forge.ErrTokenScope,
			op, exit.Code, tail)
	case containsAny(match, notMergeableMarkers):
		return fmt.Errorf("%w: %s: exit %d: %s; merge the base into the branch and push", forge.ErrNotMergeable, op, exit.Code, tail)
	case containsAny(match, notFoundMarkers):
		return fmt.Errorf("%w: %s: exit %d: %s", forge.ErrNotFound, op, exit.Code, tail)
	case containsAny(match, authMarkers):
		return fmt.Errorf("%w: %s: exit %d: %s; check that gh is authenticated (gh auth status)", forge.ErrAuth,
			op, exit.Code, tail)
	default:
		return fmt.Errorf("forge: %s: exit %d: %s", op, exit.Code, tail)
	}
}

// secondaryLimit reports a secondary (burst) limit: gh names it, or a 429 or retry-after without the primary
// wording or an exhausted x-ratelimit-remaining.
func secondaryLimit(tail string) bool {
	if strings.Contains(tail, secondaryMarker) {
		return true
	}
	if containsAny(tail, primaryMarkers) || remainingZeroRe.MatchString(tail) {
		return false
	}
	_, advised := retryAfter(tail)
	return advised || strings.Contains(tail, http429)
}

// retryAfter reads the retry-after wait in gh's answer.
func retryAfter(tail string) (time.Duration, bool) {
	m := retryAfterRe.FindStringSubmatch(tail)
	if m == nil {
		return 0, false
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return 0, false
	}
	return time.Duration(n) * time.Second, true
}

// RateLimitedUntil returns the reset of the account's active rate-limit backoff.
func (c *Client) RateLimitedUntil() (time.Time, bool) {
	until, _, ok := c.backoff.Until(c.clock.Now())
	return until, ok
}

// rateLimitWait reads the wait from retry-after or x-ratelimit-reset in gh's answer, else the default; it never
// passes forge.RateLimitMaxWait.
func rateLimitWait(stderr string, now time.Time) time.Duration {
	wait := forge.RateLimitDefaultWait
	if d, ok := retryAfter(stderr); ok {
		wait = d
	} else if at, ok := headerReset(stderr); ok {
		wait = at.Sub(now)
	}
	return min(max(wait, 0), forge.RateLimitMaxWait)
}

// headerReset reads x-ratelimit-reset in gh's answer.
func headerReset(stderr string) (time.Time, bool) {
	m := resetRe.FindStringSubmatch(stderr)
	if m == nil {
		return time.Time{}, false
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	return time.Unix(n, 0), true
}

// opName is the program and its subcommand words, without flags or free text such as a PR body.
func opName(argv []string) string {
	const words = 3
	n := min(len(argv), words)
	for i := 1; i < n; i++ {
		if strings.HasPrefix(argv[i], "-") {
			n = i
			break
		}
	}
	return strings.Join(argv[:n], " ")
}

func containsAny(s string, markers []string) bool {
	for _, m := range markers {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

// wait blocks for d on the injected clock, or until ctx ends.
func (c *Client) wait(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.clock.After(d):
		return nil
	}
}
