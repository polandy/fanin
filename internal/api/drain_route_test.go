package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// tasksPath is the route that adds a task.
const tasksPath = "/api/v1/tasks"

// blockingVerifier counts each run in ds as verify.Service does, signals in and answers once release closes.
type blockingVerifier struct {
	ds      *drain.State
	in      chan struct{}
	release chan struct{}
}

func (v *blockingVerifier) Run(_ context.Context, id model.RunID, _ string) (faninmcp.VerifyResult, error) {
	end, err := v.ds.BeginVerify(string(id))
	if err != nil {
		return faninmcp.VerifyResult{}, fmt.Errorf("verify: %w", err)
	}
	defer end()
	v.in <- struct{}{}
	<-v.release
	return faninmcp.VerifyResult{Outcome: faninmcp.OutcomePass}, nil
}

func newDrainServer(t *testing.T, ds *drain.State, v Verifier) *httptest.Server {
	t.Helper()
	st := storetest.Open(t, clock.NewManual(t0))
	reg := NewRegistry()
	RegisterBuiltins(reg)
	h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clock.NewManual(t0), Registry: reg,
		Projects: fixed(configured), Verify: v, Drain: ds})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

// ownerCall sends method path with the owner token and decodes a JSON answer into out when it is not nil.
func ownerCall(t *testing.T, srv *httptest.Server, method, path, body string, out any) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+ownerToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("%s %s: decode: %v", method, path, err)
		}
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode
}

func snapshotOf(t *testing.T, srv *httptest.Server) wire.Snapshot {
	t.Helper()
	var snap wire.Snapshot
	if code := ownerCall(t, srv, http.MethodGet, "/api/v1/snapshot", "", &snap); code != http.StatusOK {
		t.Fatalf("snapshot = %d", code)
	}
	return snap
}

// see SCENARIOS RP-20
func TestDrainRoute(t *testing.T) {
	t.Run("RP-20_drain_switches_fanind_into_drain_and_reads_keep_serving", func(t *testing.T) {
		ds := drain.New()
		srv := newDrainServer(t, ds, nil)
		if snapshotOf(t, srv).Drain.Draining {
			t.Fatal("snapshot says draining before the drain")
		}
		var ack wire.Ack
		if code := ownerCall(t, srv, http.MethodPost, "/api/v1/drain", "", &ack); code != http.StatusOK ||
			ack.Status != wire.StatusOK {
			t.Fatalf("drain = %d %+v", code, ack)
		}
		if !ds.On() {
			t.Error("drain state is off after POST /api/v1/drain")
		}
		if !snapshotOf(t, srv).Drain.Draining {
			t.Error("snapshot does not say draining")
		}
		if code := ownerCall(t, srv, http.MethodPost, "/api/v1/drain", "", &ack); code != http.StatusOK {
			t.Errorf("second drain = %d, want 200", code)
		}
	})

	for _, tc := range []struct{ path, body string }{
		{"/api/v1/tasks/a1/go", ""},
		{"/api/v1/tasks/a1/resume", ""},
		{"/api/v1/tasks/a1/promote", ""},
		{"/api/v1/tasks/a1/repair", ""},
		{"/api/v1/projects/alpha/resume", ""},
		{tasksPath, `{"project": "alpha", "title": "x"}`},
		{"/api/v1/projects/alpha/verify/init", ""},
	} {
		t.Run("RP-20_in_drain_"+tc.path+"_answers_503", func(t *testing.T) {
			ds := drain.New()
			ds.Start()
			srv := newDrainServer(t, ds, nil)
			var e struct{ Error wire.Error }
			code := ownerCall(t, srv, http.MethodPost, tc.path, tc.body, &e)
			if code != http.StatusServiceUnavailable || e.Error.Code != wire.CodeDraining ||
				!strings.Contains(e.Error.Message, "draining") {
				t.Errorf("POST %s = %d %+v, want 503 %s", tc.path, code, e.Error, wire.CodeDraining)
			}
		})
	}

	t.Run("RP-20_a_verify_run_in_flight_is_listed_and_a_new_one_refused_in_drain", func(t *testing.T) {
		ds := drain.New()
		v := &blockingVerifier{ds: ds, in: make(chan struct{}, 1), release: make(chan struct{})}
		srv := newDrainServer(t, ds, v)
		c, err := faninmcp.NewClient(srv.URL, "r2", runToken, nil)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			_, err := c.Verify(context.Background())
			done <- err
		}()
		<-v.in
		if got := snapshotOf(t, srv).Drain.Verifying; len(got) != 1 || got[0] != "r2" {
			t.Errorf("verifying = %v, want [r2]", got)
		}
		if code := ownerCall(t, srv, http.MethodPost, "/api/v1/drain", "", nil); code != http.StatusOK {
			t.Fatalf("drain = %d, want 200", code)
		}
		c3, err := faninmcp.NewClient(srv.URL, "r3", runToken, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c3.Verify(context.Background()); err == nil || !strings.Contains(err.Error(), "draining") {
			t.Errorf("verify in drain = %v, want a draining refusal", err)
		}
		close(v.release)
		if err := <-done; err != nil {
			t.Fatalf("verify in flight = %v", err)
		}
		<-ds.VerifyIdle()
		if got := snapshotOf(t, srv).Drain.Verifying; len(got) != 0 {
			t.Errorf("verifying after the run = %v, want none", got)
		}
	})
}

// UI-R08: a snapshot change that appends no event (drain) changes the ETag, so a stale If-None-Match gets 200.
func TestUIR08SnapshotETagCoversDrain(t *testing.T) {
	ds := drain.New()
	srv := newDrainServer(t, ds, nil)
	snap := func(tag string) (int, string) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/api/v1/snapshot", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+ownerToken)
		if tag != "" {
			req.Header.Set(headerIfNoneMatch, tag)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = resp.Body.Close() })
		return resp.StatusCode, resp.Header.Get("ETag")
	}
	code, tag := snap("")
	if code != http.StatusOK || tag == "" {
		t.Fatalf("first snapshot = %d ETag %q", code, tag)
	}
	if code, _ := snap(tag); code != http.StatusNotModified {
		t.Fatalf("unchanged snapshot = %d, want 304", code)
	}
	ds.Start()
	if code, next := snap(tag); code != http.StatusOK || next == tag {
		t.Errorf("after drain = %d ETag %q (was %q), want 200 and a new ETag", code, next, tag)
	}
}

// see SCENARIOS DP-13
func TestDrainCancelRoute(t *testing.T) {
	const path = "/api/v1/drain/cancel"
	t.Run("DP-13_cancel_ends_the_drain_and_commands_start_work_again", func(t *testing.T) {
		ds := drain.New()
		ds.Start()
		srv := newDrainServer(t, ds, nil)
		var ack wire.Ack
		if code := ownerCall(t, srv, http.MethodPost, path, "", &ack); code != http.StatusOK ||
			ack.Status != wire.StatusOK || ack.Detail != DetailDrainCanceled {
			t.Fatalf("cancel = %d %+v", code, ack)
		}
		if ds.On() || snapshotOf(t, srv).Drain.Draining {
			t.Error("fanind still drains after the cancel")
		}
		var e struct{ Error wire.Error }
		if code := ownerCall(t, srv, http.MethodPost, "/api/v1/projects/alpha/verify/init", "", &e); code == http.StatusServiceUnavailable {
			t.Errorf("verify init after the cancel = %d %+v, want it served", code, e.Error)
		}
	})
	t.Run("DP-13_cancel_when_not_draining_is_a_no_op_200", func(t *testing.T) {
		ds := drain.New()
		srv := newDrainServer(t, ds, nil)
		var ack wire.Ack
		if code := ownerCall(t, srv, http.MethodPost, path, "", &ack); code != http.StatusOK ||
			ack.Status != wire.StatusOK || ack.Detail != DetailNotDraining {
			t.Fatalf("cancel = %d %+v", code, ack)
		}
	})
	t.Run("DP-13_cancel_of_a_stop_answers_409", func(t *testing.T) {
		ds := drain.New()
		ds.Stop()
		srv := newDrainServer(t, ds, nil)
		var e struct{ Error wire.Error }
		if code := ownerCall(t, srv, http.MethodPost, path, "", &e); code != http.StatusConflict || e.Error.Code != wire.CodeConflict {
			t.Errorf("cancel of a stop = %d %+v, want 409 %s", code, e.Error, wire.CodeConflict)
		}
	})
	t.Run("DP-13_cancel_without_a_drain_switch_answers_500", func(t *testing.T) {
		srv := newDrainServer(t, nil, nil)
		if code := ownerCall(t, srv, http.MethodPost, path, "", nil); code != http.StatusInternalServerError {
			t.Errorf("cancel without a switch = %d, want 500", code)
		}
	})
}
