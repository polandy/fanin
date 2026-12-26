package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// runCall posts body to path of run r3 with the run token and returns the status and the error body.
func runCall(t *testing.T, base, path, body string) (int, wire.Error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+"/api/v1/runs/r3/"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+runToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var e struct{ Error wire.Error }
	if err := errors.Join(json.NewDecoder(resp.Body).Decode(&e), resp.Body.Close()); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, e.Error
}

// see SCENARIOS RP-53, RP-54
func TestVerifyHoldRoutes(t *testing.T) {
	t.Run("RP-53_the_snapshot_and_the_ack_say_the_hold_then_the_full_drain", func(t *testing.T) {
		ds := drain.New()
		srv := newDrainServer(t, ds, nil)
		end, err := ds.BeginVerify("r2")
		if err != nil {
			t.Fatal(err)
		}
		if got := snapshotOf(t, srv).Drain; got.Stage != "" || got.Draining {
			t.Errorf("drain before = %+v, want no stage", got)
		}
		var ack wire.Ack
		if code := ownerCall(t, srv, http.MethodPost, "/api/v1/drain", "", &ack); code != http.StatusOK || ack.Detail != HoldNotice {
			t.Errorf("drain = %d %+v, want 200 with %q", code, ack, HoldNotice)
		}
		want := wire.Drain{Draining: true, Stage: string(drain.StageVerifyHold), Verifying: []string{"r2"}}
		if diff := cmp.Diff(want, snapshotOf(t, srv).Drain); diff != "" {
			t.Errorf("drain in the hold (-want +got):\n%s", diff)
		}
		end()
		want = wire.Drain{Draining: true, Stage: string(drain.StageDraining), Verifying: []string{}}
		if diff := cmp.Diff(want, snapshotOf(t, srv).Drain); diff != "" {
			t.Errorf("drain after the verify (-want +got):\n%s", diff)
		}
		if code := ownerCall(t, srv, http.MethodPost, "/api/v1/drain", "", &ack); code != http.StatusOK || ack.Detail != DrainNotice {
			t.Errorf("drain again = %d %+v, want 200 with %q", code, ack, DrainNotice)
		}
	})

	t.Run("RP-53_commands_that_start_work_are_served_in_the_hold_and_refused_after_it", func(t *testing.T) {
		ds := drain.New()
		srv := newDrainServer(t, ds, nil)
		end, err := ds.BeginVerify("r2")
		if err != nil {
			t.Fatal(err)
		}
		ds.Start()
		const path = "/api/v1/tasks/a1/go"
		if code := ownerCall(t, srv, http.MethodPost, path, "", nil); code == http.StatusServiceUnavailable {
			t.Error("go in the hold = 503, want it served")
		}
		end()
		if code := ownerCall(t, srv, http.MethodPost, path, "", nil); code != http.StatusServiceUnavailable {
			t.Errorf("go in the full drain = %d, want 503", code)
		}
	})

	t.Run("RP-53_a_new_verify_answers_503_in_the_hold", func(t *testing.T) {
		ds := drain.New()
		srv := newDrainServer(t, ds, &blockingVerifier{ds: ds})
		if _, err := ds.BeginVerify("r2"); err != nil {
			t.Fatal(err)
		}
		ds.Start()
		if code, e := runCall(t, srv.URL, "verify", "{}"); code != http.StatusServiceUnavailable || e.Code != wire.CodeDraining {
			t.Errorf("verify in the hold = %d %+v, want 503 %s", code, e, wire.CodeDraining)
		}
	})

	t.Run("RP-53_a_new_push_answers_503_in_the_hold", func(t *testing.T) {
		ds := drain.New()
		d := &countingDeliverer{}
		url := newGuardedPushServer(t, d, guardAnswer{}, ds)
		if _, err := ds.BeginVerify("r2"); err != nil {
			t.Fatal(err)
		}
		ds.Start()
		status, e := postPush(t, url, runToken, `{"branch":"`+pushRouteBranch+`"}`)
		if status != http.StatusServiceUnavailable || e.Code != wire.CodeDraining || d.calls != 0 {
			t.Errorf("push in the hold = %d %+v, %d deliveries; want 503 %s and none", status, e, d.calls, wire.CodeDraining)
		}
	})

	t.Run("RP-53_a_push_whose_tier_the_drain_refuses_answers_503_not_403", func(t *testing.T) {
		d := &countingDeliverer{}
		refused := fmt.Errorf("%w: the verify tier could not run: %w", faninmcp.ErrPushRefused, drain.ErrDraining)
		url := newGuardedPushServer(t, d, guardAnswer{err: refused}, drain.New())
		status, e := postPush(t, url, runToken, `{"branch":"`+pushRouteBranch+`"}`)
		if status != http.StatusServiceUnavailable || e.Code != wire.CodeDraining || d.calls != 0 {
			t.Errorf("push = %d %+v, %d deliveries; want 503 %s and none", status, e, d.calls, wire.CodeDraining)
		}
	})
}
