package faninmcp

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// drainingTransport answers 503 draining to the first drains calls of path, then 200 with ok; any other path, such as
// the progress route, answers 200 with {} and is counted on its own.
type drainingTransport struct {
	mu       sync.Mutex
	path     string
	drains   int
	code     string
	ok       string
	calls    int
	progress []string
}

func (dt *drainingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	dt.mu.Lock()
	defer dt.mu.Unlock()
	answer := func(status int, body string) *http.Response {
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Request: r}
	}
	if r.URL.Path != dt.path {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		dt.progress = append(dt.progress, r.URL.Path+" "+string(b))
		return answer(http.StatusOK, "{}"), nil
	}
	dt.calls++
	if dt.calls <= dt.drains {
		return answer(http.StatusServiceUnavailable, `{"error":{"code":"`+dt.code+`","message":"fanind is draining"}}`), nil
	}
	return answer(http.StatusOK, dt.ok), nil
}

// drainCall is one of the two calls that wait out a drain.
type drainCall struct {
	name string
	path string
	ok   string
	call func(ctx context.Context, c *Client) error
}

func drainCalls() []drainCall {
	return []drainCall{
		{name: "verify", path: VerifyPath(testRun), ok: `{"outcome":"pass"}`, call: func(ctx context.Context, c *Client) error {
			_, err := c.Verify(ctx)
			return err
		}},
		{name: "push", path: PushPath(testRun), ok: `{"pushed":"abc","pr":7,"url":"https://forge.test/pr/7"}`,
			call: func(ctx context.Context, c *Client) error {
				_, err := c.Push(ctx, Push{Branch: "wip/x"})
				return err
			}},
	}
}

func drainClient(t *testing.T, dt *drainingTransport, clk Timer) *Client {
	t.Helper()
	c, err := NewClient("http://127.0.0.1:7077", testRun, testToken, &http.Client{Transport: dt})
	if err != nil {
		t.Fatal(err)
	}
	if clk == nil {
		return c
	}
	return c.WithTimer(clk)
}

// TestAW75VerifyAndPushWaitOutADrain covers SCENARIOS AW-75: fanin_verify and fanin_push send again every
// DrainRound while fanind answers 503 draining, until another answer, the caller's end or DrainBudget.
func TestAW75VerifyAndPushWaitOutADrain(t *testing.T) {
	for _, dc := range drainCalls() {
		t.Run("AW-75_"+dc.name+"_answers_once_fanind_is_back", func(t *testing.T) {
			dt := &drainingTransport{path: dc.path, drains: 2, code: CodeDraining, ok: dc.ok}
			clk := &instantClock{}
			if err := dc.call(t.Context(), drainClient(t, dt, clk)); err != nil {
				t.Fatalf("call = %v, want the answer after two drain refusals", err)
			}
			if dt.calls != 3 || len(clk.waits) != 2 || clk.waits[0] != DrainRound || clk.waits[1] != DrainRound {
				t.Errorf("requests = %d, waits = %v; want 3 requests and 2 waits of %v", dt.calls, clk.waits, DrainRound)
			}
			if len(dt.progress) != 0 {
				t.Errorf("progress = %q, want none before the tenth round", dt.progress)
			}
		})
		t.Run("AW-75_"+dc.name+"_gives_the_503_back_after_the_budget", func(t *testing.T) {
			dt := &drainingTransport{path: dc.path, drains: 1 << 30, code: CodeDraining, ok: dc.ok}
			clk := &instantClock{}
			err := dc.call(t.Context(), drainClient(t, dt, clk))
			var apiErr *Error
			if !errors.As(err, &apiErr) || apiErr.Status != http.StatusServiceUnavailable || apiErr.Code != CodeDraining {
				t.Fatalf("call = %v, want the 503 draining after the budget", err)
			}
			rounds := int(DrainBudget / DrainRound)
			if len(clk.waits) != rounds || dt.calls != rounds+1 {
				t.Errorf("waits = %d, requests = %d; want %d waits and %d requests", len(clk.waits), dt.calls, rounds,
					rounds+1)
			}
			want := rounds / drainProgressEvery
			if len(dt.progress) != want || !strings.Contains(dt.progress[0], ProgressPath(testRun)) ||
				!strings.Contains(dt.progress[0], DrainWaitText) {
				t.Errorf("progress = %d notes, first %q; want %d notes %q", len(dt.progress), dt.progress, want,
					DrainWaitText)
			}
		})
		t.Run("AW-75_"+dc.name+"_other_503_or_no_timer_is_one_request", func(t *testing.T) {
			for _, tc := range []struct {
				name string
				code string
				clk  Timer
			}{{"busy", "busy", &instantClock{}}, {"no_timer", CodeDraining, nil}} {
				dt := &drainingTransport{path: dc.path, drains: 1, code: tc.code, ok: dc.ok}
				err := dc.call(t.Context(), drainClient(t, dt, tc.clk))
				var apiErr *Error
				if !errors.As(err, &apiErr) || apiErr.Code != tc.code || dt.calls != 1 {
					t.Errorf("%s: call = %v after %d requests, want the 503 %s after one", tc.name, err, dt.calls, tc.code)
				}
			}
		})
		t.Run("AW-75_"+dc.name+"_the_caller_ends_in_a_wait", func(t *testing.T) {
			dt := &drainingTransport{path: dc.path, drains: 1 << 30, code: CodeDraining, ok: dc.ok}
			ctx, cancel := context.WithCancel(t.Context())
			clk := &cancelingTimer{cancel: cancel}
			err := dc.call(ctx, drainClient(t, dt, clk))
			if !errors.Is(err, context.Canceled) || dt.calls != 1 {
				t.Errorf("call = %v after %d requests, want context.Canceled after one", err, dt.calls)
			}
		})
	}
	t.Run("AW-75_the_budget_is_the_deploy_drain_limit", func(t *testing.T) {
		if DrainBudget != time.Hour || DrainRound != 30*time.Second || CodeDraining != "draining" {
			t.Errorf("DrainBudget %v, DrainRound %v, CodeDraining %q; want 1h, 30s, draining", DrainBudget, DrainRound,
				CodeDraining)
		}
	})
}

// cancelingTimer ends the caller's context instead of firing.
type cancelingTimer struct{ cancel context.CancelFunc }

func (c *cancelingTimer) After(time.Duration) <-chan time.Time {
	c.cancel()
	return make(chan time.Time)
}
