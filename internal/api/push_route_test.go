package api

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/sched"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	pushRouteBranch = "feat/875-push"
	pushRoutePRURL  = "https://github.com/acme/alpha/pull/12"
)

// tokenRuns accepts only runToken, as report.Service does, for the run on pushRouteBranch.
type tokenRuns struct{}

func (tokenRuns) Current(_ context.Context, id model.RunID, token string) (model.Run, model.Task, error) {
	if token != runToken {
		return model.Run{}, model.Task{}, fmt.Errorf("%w: run %q", report.ErrToken, id)
	}
	return model.Run{ID: id, TaskID: "t1", Branch: pushRouteBranch}, model.Task{ID: "t1", Project: "alpha"}, nil
}

// countingDeliverer counts deliveries and answers a PR or err.
type countingDeliverer struct {
	calls int
	err   error
}

func (d *countingDeliverer) Deliver(context.Context, sched.PushRequest) (faninmcp.PushAnswer, error) {
	d.calls++
	if d.err != nil {
		return faninmcp.PushAnswer{}, d.err
	}
	return faninmcp.PushAnswer{Pushed: "c0ffee", PR: 12, URL: pushRoutePRURL, Opened: true}, nil
}

// checkedOut is a worktree with the run's branch checked out.
type checkedOut struct{}

func (checkedOut) Head(context.Context, string) (string, error)       { return pushRouteBranch, nil }
func (checkedOut) HeadCommit(context.Context, string) (string, error) { return "c0ffee", nil }

// blockingGuard signals in as a tier starts and passes once release closes.
type blockingGuard struct{ in, release chan struct{} }

func (g blockingGuard) Check(context.Context, config.Project, model.RunID, string, string) (string, error) {
	g.in <- struct{}{}
	<-g.release
	return "", nil
}

// see SCENARIOS RH-22 and RP-20
func TestRH22PushTierIsCountedInTheDrain(t *testing.T) {
	ds := drain.New()
	g := blockingGuard{in: make(chan struct{}, 1), release: make(chan struct{})}
	d := &countingDeliverer{}
	url := newGuardedPushServer(t, d, g, ds)
	c, err := faninmcp.NewClient(url, "r2", runToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := c.Push(context.Background(), faninmcp.Push{Branch: pushRouteBranch})
		done <- err
	}()
	<-g.in
	if got := ds.Verifying(); len(got) != 1 || got[0] != "r2" {
		t.Errorf("RH-22: verifying = %v, want [r2]", got)
	}
	ds.Start()
	status, e := postPush(t, url, runToken, `{"branch":"`+pushRouteBranch+`"}`)
	if status != http.StatusServiceUnavailable || e.Code != wire.CodeDraining {
		t.Errorf("RH-22: push in drain = %d %+v, want 503 %s", status, e, wire.CodeDraining)
	}
	close(g.release)
	if err := <-done; err != nil {
		t.Fatalf("RH-22: push in flight = %v", err)
	}
	<-ds.VerifyIdle()
	if got := ds.Verifying(); len(got) != 0 || d.calls != 1 {
		t.Errorf("RH-22: verifying %v, %d deliveries; want none in flight and one delivery", got, d.calls)
	}
}

// guardAnswer is a push guard answering err.
type guardAnswer struct{ err error }

func (g guardAnswer) Check(context.Context, config.Project, model.RunID, string, string) (string, error) {
	return "", g.err
}

func newPushServer(t *testing.T, d sched.Deliverer) string {
	t.Helper()
	return newGuardedPushServer(t, d, guardAnswer{})
}

func newGuardedPushServer(t *testing.T, d sched.Deliverer, g sched.PushGuard, ds ...*drain.State) string {
	t.Helper()
	st := storetest.Open(t, clock.NewManual(t0))
	p, err := sched.NewPusher(sched.PusherDeps{Runs: tokenRuns{}, Store: st,
		Guard: g,
		Worktree: func(context.Context, config.Project, model.Task, string) (string, bool, error) {
			return "/srv/worktrees/alpha-t1", true, nil
		},
		Heads:     checkedOut{},
		HostHeads: func(string) (sched.PushHeads, error) { return checkedOut{}, nil },
		Config:    config.Config{Projects: []config.Project{{Name: "alpha", Base: "develop"}}}, Deliverer: d})
	if err != nil {
		t.Fatal(err)
	}
	reg := NewRegistry()
	RegisterBuiltins(reg)
	h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clock.NewManual(t0), Registry: reg,
		Projects: fixed(configured), Push: p, Drain: cmp.Or(ds...)})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL
}

func postPush(t *testing.T, base, token, body string) (int, wire.Error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+faninmcp.PushPath("r2"),
		bytes.NewReader([]byte(body)))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			t.Error(err)
		}
	}()
	var e struct {
		Error wire.Error `json:"error"`
	}
	if resp.StatusCode != http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(&e); err != nil {
			t.Fatalf("decode the error body: %v", err)
		}
	}
	return resp.StatusCode, e.Error
}

// TestRH35PushRoute covers SCENARIOS RH-35 to RH-37 over HTTP: the PR on success, each refusal with its status, and
// no delivery for any refusal.
func TestRH35PushRoute(t *testing.T) {
	ok := `{"branch":"` + pushRouteBranch + `"}`
	t.Run("RH-37_answers_the_pr", func(t *testing.T) {
		d := &countingDeliverer{}
		url := newPushServer(t, d)
		c, err := faninmcp.NewClient(url, "r2", runToken, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := c.Push(t.Context(), faninmcp.Push{Branch: pushRouteBranch, Title: "feat: x"})
		if err != nil || got.URL != pushRoutePRURL || d.calls != 1 {
			t.Fatalf("Push = %+v, %v (%d deliveries); want the PR from one delivery", got, err, d.calls)
		}
	})
	cases := []struct {
		name, token, body string
		status            int
		code, mention     string
	}{
		{"RH-35_wrong_token_is_401", "not-the-run-token", ok, http.StatusUnauthorized, wire.CodeUnauthorized, "token"},
		{"RH-35_missing_token_is_401", "", ok, http.StatusUnauthorized, wire.CodeUnauthorized, ""},
		{"RH-36_other_branch_is_403", runToken, `{"branch":"feat/other"}`, http.StatusForbidden, wire.CodeForbidden,
			"feat/other"},
		{"RH-36_base_is_403", runToken, `{"branch":"develop"}`, http.StatusForbidden, wire.CodeForbidden, pushRouteBranch},
		{"RH-36_force_is_400", runToken, `{"branch":"` + pushRouteBranch + `","force":true}`, http.StatusBadRequest,
			wire.CodeBadRequest, "force"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := &countingDeliverer{}
			status, e := postPush(t, newPushServer(t, d), tc.token, tc.body)
			if status != tc.status || e.Code != tc.code || !strings.Contains(e.Message, tc.mention) {
				t.Errorf("POST push = %d %+v, want %d %s naming %q", status, e, tc.status, tc.code, tc.mention)
			}
			if d.calls != 0 {
				t.Errorf("Deliverer called %d times, want none", d.calls)
			}
		})
	}
	t.Run("RH-37_deliverer_error_is_502_never_success", func(t *testing.T) {
		d := &countingDeliverer{err: errors.New("fetch from host h1: ssh: connection refused")}
		status, e := postPush(t, newPushServer(t, d), runToken, ok)
		if status != http.StatusBadGateway || e.Code != wire.CodeDeliveryFailed || !strings.Contains(e.Message, "connection refused") {
			t.Errorf("POST push = %d %+v, want 502 delivery_failed with the cause", status, e)
		}
	})
	t.Run("RH-22_refusing_guard_is_403_with_the_outcome", func(t *testing.T) {
		d := &countingDeliverer{}
		refusal := fmt.Errorf("%w: verify fail at step test (exit 2)", faninmcp.ErrPushRefused)
		status, e := postPush(t, newGuardedPushServer(t, d, guardAnswer{refusal}), runToken, ok)
		if status != http.StatusForbidden || e.Code != wire.CodeForbidden || !strings.Contains(e.Message, "verify fail at step test") {
			t.Errorf("POST push = %d %+v, want 403 with the outcome", status, e)
		}
		if d.calls != 0 {
			t.Errorf("Deliverer called %d times, want none", d.calls)
		}
	})
	t.Run("RH-35_stale_run_is_409", func(t *testing.T) {
		status, e := servePushWith(t, fakePusher{err: report.ErrStaleRun})
		if status != http.StatusConflict || e.Code != wire.CodeConflict {
			t.Errorf("POST push = %d %+v, want 409 conflict", status, e)
		}
	})
	t.Run("RH-37_without_push_service_is_500", func(t *testing.T) {
		status, e := servePushWith(t, nil)
		if status != http.StatusInternalServerError || !strings.Contains(e.Message, "Push") {
			t.Errorf("POST push = %d %+v, want 500 naming api.Config Push", status, e)
		}
	})
}

// fakePusher answers every push with err.
type fakePusher struct{ err error }

func (f fakePusher) Push(context.Context, model.RunID, string, faninmcp.Push) (faninmcp.PushAnswer, error) {
	return faninmcp.PushAnswer{}, f.err
}

func servePushWith(t *testing.T, p Pusher) (int, wire.Error) {
	t.Helper()
	st := storetest.Open(t, clock.NewManual(t0))
	reg := NewRegistry()
	RegisterBuiltins(reg)
	h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clock.NewManual(t0), Registry: reg,
		Projects: fixed(configured), Push: p})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return postPush(t, srv.URL, runToken, `{"branch":"`+pushRouteBranch+`"}`)
}
