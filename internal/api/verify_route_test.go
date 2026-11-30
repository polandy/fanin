package api

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/verify"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// fakeVerifier answers every run with res or err and records the run and token it got.
type fakeVerifier struct {
	res        faninmcp.VerifyResult
	err        error
	run, token string
}

func (f *fakeVerifier) Run(_ context.Context, run model.RunID, token string) (faninmcp.VerifyResult, error) {
	f.run, f.token = string(run), token
	return f.res, f.err
}

func newVerifyServer(t *testing.T, v Verifier) string {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "fanin.db"), clock.NewManual(t0))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	reg := NewRegistry()
	RegisterBuiltins(reg)
	h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clock.NewManual(t0), Registry: reg,
		Projects: configured, Verify: v})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL
}

// TestVerifyRoute covers SCENARIOS AW-17, AW-20: POST /api/v1/runs/{id}/verify answers the compact result with
// the run token; a refusal maps to its status, a missing service to 500.
func TestVerifyRoute(t *testing.T) {
	ctx := context.Background()
	t.Run("AW-17_answers_the_result", func(t *testing.T) {
		want := faninmcp.VerifyResult{Outcome: faninmcp.OutcomeFail, Passed: []string{"lint"}, Step: "test",
			Detail: "exit 1", Log: "FAIL x"}
		v := &fakeVerifier{res: want}
		c, err := faninmcp.NewClient(newVerifyServer(t, v), "r2", runToken, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := c.Verify(ctx)
		if err != nil {
			t.Fatalf("Verify: %v", err)
		}
		if diff := cmp.Diff(want, got); diff != "" || v.run != "r2" || v.token != runToken {
			t.Errorf("run %q token %q, result (-want +got):\n%s", v.run, v.token, diff)
		}
	})
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"AW-20_no_verify_tier", fmt.Errorf("%w: project alpha", verify.ErrNotConfigured), http.StatusConflict,
			wire.CodeConflict},
		{"AW-20_no_worktree", verify.ErrNoWorktree, http.StatusConflict, wire.CodeConflict},
		{"AW-20_wrong_token", report.ErrToken, http.StatusUnauthorized, wire.CodeUnauthorized},
		{"AW-20_stale_run", report.ErrStaleRun, http.StatusConflict, wire.CodeConflict},
		{"AW-20_unknown_run", store.ErrNotFound, http.StatusNotFound, wire.CodeNotFound},
		{"AW-20_failure_is_never_a_result", fmt.Errorf("sh: fork failed"), http.StatusInternalServerError,
			wire.CodeInternal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := faninmcp.NewClient(newVerifyServer(t, &fakeVerifier{err: tc.err}), "r2", runToken, nil)
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.Verify(ctx)
			wantWorkerError(t, err, tc.status, tc.code)
		})
	}
	t.Run("AW-20_without_the_service", func(t *testing.T) {
		c, err := faninmcp.NewClient(newVerifyServer(t, nil), "r2", runToken, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Verify(ctx)
		wantWorkerError(t, err, http.StatusInternalServerError, wire.CodeInternal)
	})
}
