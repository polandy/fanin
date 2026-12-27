package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/internal/verify"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	repeatText   = "fanind runs this again after the restart"
	repeatBranch = "feat/x"
	callVerify   = "verify"
	callPush     = "push"
)

// heldCall is one Hold the routes made.
type heldCall struct {
	run   model.RunID
	token string
	kind  store.RepeatKind
	push  *faninmcp.Push
	cut   bool
}

// fakeRepeats records Hold and Taken; err fails Hold.
type fakeRepeats struct {
	held  []heldCall
	taken []store.RepeatKind
	err   error
}

func (f *fakeRepeats) Hold(_ context.Context, id model.RunID, token string, kind store.RepeatKind, push *faninmcp.Push,
	cause error) (string, error) {
	f.held = append(f.held, heldCall{run: id, token: token, kind: kind, push: push, cut: errors.Is(cause, drain.ErrInterrupted)})
	return repeatText, f.err
}

func (f *fakeRepeats) Taken(_ context.Context, _ model.RunID, kind store.RepeatKind) error {
	f.taken = append(f.taken, kind)
	return nil
}

// stubVerifier answers every verify with res and err.
type stubVerifier struct {
	res faninmcp.VerifyResult
	err error
}

func (v stubVerifier) Run(context.Context, model.RunID, string) (faninmcp.VerifyResult, error) {
	return v.res, v.err
}

// stubPusher answers every push with ans and err.
type stubPusher struct {
	ans faninmcp.PushAnswer
	err error
}

func (p stubPusher) Push(context.Context, model.RunID, string, faninmcp.Push) (faninmcp.PushAnswer, error) {
	return p.ans, p.err
}

func newRepeatServer(t *testing.T, ds *drain.State, v Verifier, p Pusher, r Repeats) string {
	t.Helper()
	st := storetest.Open(t, clock.NewManual(t0))
	reg := NewRegistry()
	RegisterBuiltins(reg)
	h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clock.NewManual(t0), Registry: reg,
		Projects: fixed(configured), Verify: v, Push: p, Drain: ds, Repeats: r})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL
}

// see SCENARIOS RP-60: a verify or push the drain refuses or cuts is stored as a repeat and the 503 says so; a call
// that answers takes the repeat over; a repeat that cannot be stored answers the plain drain text.
func TestRP60RefusedCallsAreRepeated(t *testing.T) {
	push := `{"branch":"` + repeatBranch + `","title":"T","body":"B"}`
	t.Run("verify_refused", func(t *testing.T) {
		rep := &fakeRepeats{}
		url := newRepeatServer(t, drain.New(), stubVerifier{err: drain.ErrDraining}, nil, rep)
		code, e := runCall(t, url, callVerify, "{}")
		if code != http.StatusServiceUnavailable || e.Code != wire.CodeDraining || e.Message != repeatText {
			t.Errorf("verify = %d %+v, want 503 with the repeat text", code, e)
		}
		want := []heldCall{{run: "r3", token: runToken, kind: store.RepeatVerify}}
		if diff := cmp.Diff(want, rep.held, cmp.AllowUnexported(heldCall{})); diff != "" {
			t.Errorf("held (-want +got):\n%s", diff)
		}
	})
	t.Run("verify_cut", func(t *testing.T) {
		rep := &fakeRepeats{}
		url := newRepeatServer(t, drain.New(), stubVerifier{err: drain.ErrInterrupted}, nil, rep)
		if code, _ := runCall(t, url, callVerify, "{}"); code != http.StatusServiceUnavailable || len(rep.held) != 1 ||
			!rep.held[0].cut {
			t.Errorf("cut verify = %d, held %+v; want 503 and a hold of the cut run", code, rep.held)
		}
	})
	t.Run("verify_answers", func(t *testing.T) {
		rep := &fakeRepeats{}
		url := newRepeatServer(t, drain.New(), stubVerifier{res: faninmcp.VerifyResult{Outcome: faninmcp.OutcomePass}},
			nil, rep)
		if code, _ := runCall(t, url, callVerify, "{}"); code != http.StatusOK || len(rep.held) != 0 ||
			!cmp.Equal(rep.taken, []store.RepeatKind{store.RepeatVerify}) {
			t.Errorf("verify = %d, held %+v, taken %v; want 200 and the repeat taken", code, rep.held, rep.taken)
		}
	})
	t.Run("push_refused_in_the_drain", func(t *testing.T) {
		rep, ds := &fakeRepeats{}, drain.New()
		ds.Start()
		url := newRepeatServer(t, ds, nil, stubPusher{}, rep)
		code, e := runCall(t, url, callPush, push)
		want := &faninmcp.Push{Branch: repeatBranch, Title: "T", Body: "B"}
		if code != http.StatusServiceUnavailable || e.Message != repeatText || len(rep.held) != 1 ||
			rep.held[0].kind != store.RepeatPush || !cmp.Equal(rep.held[0].push, want) {
			t.Errorf("push = %d %+v, held %+v; want 503 and the push stored with its text", code, e, rep.held)
		}
	})
	t.Run("push_whose_tier_was_cut", func(t *testing.T) {
		rep := &fakeRepeats{}
		url := newRepeatServer(t, drain.New(), nil, stubPusher{err: errors.Join(faninmcp.ErrPushRefused,
			drain.ErrInterrupted)}, rep)
		if code, _ := runCall(t, url, callPush, push); code != http.StatusServiceUnavailable || len(rep.held) != 1 ||
			!rep.held[0].cut {
			t.Errorf("push = %d, held %+v; want 503 and the cut push stored", code, rep.held)
		}
	})
	t.Run("push_answers", func(t *testing.T) {
		rep := &fakeRepeats{}
		url := newRepeatServer(t, drain.New(), nil, stubPusher{ans: faninmcp.PushAnswer{PR: 1, URL: "u"}}, rep)
		if code, _ := runCall(t, url, callPush, push); code != http.StatusOK ||
			!cmp.Equal(rep.taken, []store.RepeatKind{store.RepeatPush}) {
			t.Errorf("push = %d, taken %v; want 200 and the repeat taken", code, rep.taken)
		}
	})
	t.Run("answered_with_a_refusal", func(t *testing.T) {
		for _, c := range []struct {
			name string
			v    Verifier
			p    Pusher
			tool string
			kind store.RepeatKind
		}{
			{"verify_not_configured", stubVerifier{err: verify.ErrNotConfigured}, nil, callVerify, store.RepeatVerify},
			{"push_refused", nil, stubPusher{err: faninmcp.ErrPushRefused}, callPush, store.RepeatPush},
			{"push_not_delivered", nil, stubPusher{err: faninmcp.ErrPushNotDelivered}, callPush, store.RepeatPush},
		} {
			t.Run(c.name, func(t *testing.T) {
				rep := &fakeRepeats{}
				url := newRepeatServer(t, drain.New(), c.v, c.p, rep)
				body := "{}"
				if c.tool == callPush {
					body = push
				}
				if code, _ := runCall(t, url, c.tool, body); code < 400 || code == http.StatusServiceUnavailable ||
					!cmp.Equal(rep.taken, []store.RepeatKind{c.kind}) {
					t.Errorf("%s = %d, taken %v; want its refusal and the repeat taken", c.tool, code, rep.taken)
				}
			})
		}
	})
	t.Run("store_fails", func(t *testing.T) {
		rep := &fakeRepeats{err: errors.New("disk full")}
		url := newRepeatServer(t, drain.New(), stubVerifier{err: drain.ErrDraining}, nil, rep)
		if code, e := runCall(t, url, callVerify, "{}"); code != http.StatusServiceUnavailable ||
			e.Message != drain.ErrDraining.Error() {
			t.Errorf("verify = %d %+v, want 503 with the plain drain text", code, e)
		}
	})
}
