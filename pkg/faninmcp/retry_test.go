package faninmcp

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"syscall"
	"testing"
	"time"
)

// refusingTransport refuses the first refuse calls with ECONNREFUSED, then answers 200 with {}.
type refusingTransport struct {
	refuse, calls int
	err           error
}

func (rt *refusingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	rt.calls++
	if rt.calls <= rt.refuse {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: rt.err}
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
}

// instantClock fires every After at once and records the waits.
type instantClock struct{ waits []time.Duration }

func (c *instantClock) Now() time.Time { return time.Time{} }
func (c *instantClock) After(d time.Duration) <-chan time.Time {
	c.waits = append(c.waits, d)
	ch := make(chan time.Time, 1)
	ch <- time.Time{}
	return ch
}
func (c *instantClock) At(time.Time) <-chan time.Time { return c.After(0) }

func retryClient(t *testing.T, rt *refusingTransport, clk *instantClock) *Client {
	t.Helper()
	c, err := NewClient("http://127.0.0.1:7077", testRun, testToken, &http.Client{Transport: rt})
	if err != nil {
		t.Fatal(err)
	}
	return c.WithClock(clk)
}

func TestClientRetriesAnUnreachableDaemon(t *testing.T) {
	for _, errno := range []error{syscall.ECONNREFUSED, syscall.ECONNRESET} {
		t.Run("AW-44_succeeds_after_refused_attempts_"+errno.Error(), func(t *testing.T) {
			rt := &refusingTransport{refuse: 4, err: errno}
			clk := &instantClock{}
			c := retryClient(t, rt, clk)
			if err := c.Progress(context.Background(), Progress{}); err != nil {
				t.Fatalf("Progress = %v, want success after 4 refusals", err)
			}
			if rt.calls != 5 || len(clk.waits) != 4 {
				t.Errorf("calls = %d, waits = %v, want 5 calls and 4 waits", rt.calls, clk.waits)
			}
		})
	}
	t.Run("AW-45_gives_up_after_the_budget_naming_the_address", func(t *testing.T) {
		rt := &refusingTransport{refuse: 1 << 30, err: syscall.ECONNREFUSED}
		clk := &instantClock{}
		c := retryClient(t, rt, clk)
		err := c.Progress(context.Background(), Progress{})
		if !errors.Is(err, ErrUnreachable) {
			t.Fatalf("Progress = %v, want ErrUnreachable", err)
		}
		if !strings.Contains(err.Error(), "http://127.0.0.1:7077") || !strings.Contains(err.Error(), "whole") {
			t.Errorf("error = %q, want the daemon address and the whole window", err)
		}
		var total time.Duration
		for _, w := range clk.waits {
			total += w
		}
		if total != RetryBudget {
			t.Errorf("waited %v in total, want the budget %v", total, RetryBudget)
		}
	})
	t.Run("AW-45_any_other_transport_error_is_not_retried", func(t *testing.T) {
		rt := &refusingTransport{err: syscall.EPIPE}
		clk := &instantClock{}
		c := retryClient(t, rt, clk)
		rt.refuse = 1
		if err := c.Progress(context.Background(), Progress{}); err == nil || errors.Is(err, ErrUnreachable) {
			t.Errorf("Progress = %v, want the plain transport error", err)
		}
		if rt.calls != 1 || len(clk.waits) != 0 {
			t.Errorf("calls = %d, waits = %v, want one call, no wait", rt.calls, clk.waits)
		}
	})
}
