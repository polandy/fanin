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
	"github.com/polandy/fanin/pkg/faninmcp"
)

// fakeAsker answers every question with res or err and records what it got.
type fakeAsker struct {
	res        faninmcp.AskAnswer
	err        error
	run, token string
	in         faninmcp.Ask
}

func (f *fakeAsker) Ask(_ context.Context, run model.RunID, token string, in faninmcp.Ask) (faninmcp.AskAnswer, error) {
	f.run, f.token, f.in = string(run), token, in
	return f.res, f.err
}

func newAskServer(t *testing.T, a Asker) string {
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
		Projects: configured, Ask: a})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL
}

// TestAskRoute covers SCENARIOS AW-21, AW-25: POST /api/v1/runs/{id}/ask answers the owner's answer with the run
// token; a refusal maps to its status, a missing service to 500.
func TestAskRoute(t *testing.T) {
	ctx := context.Background()
	in := faninmcp.Ask{Question: "ship?", Recommended: 1, Options: []faninmcp.AskOption{{Label: "merge"}, {Label: "hold"}}}
	t.Run("AW-21_answers_the_owner_answer", func(t *testing.T) {
		want := faninmcp.AskAnswer{QuestionID: "q1", Answer: "hold", Option: 2, Owner: true}
		a := &fakeAsker{res: want}
		c, err := faninmcp.NewClient(newAskServer(t, a), "r2", runToken, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := c.Ask(ctx, in)
		if err != nil {
			t.Fatalf("Ask: %v", err)
		}
		if diff := cmp.Diff(want, got); diff != "" || a.run != "r2" || a.token != runToken {
			t.Errorf("run %q token %q, answer (-want +got):\n%s", a.run, a.token, diff)
		}
		if diff := cmp.Diff(in, a.in); diff != "" {
			t.Errorf("question (-want +got):\n%s", diff)
		}
	})
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"AW-25_invalid_question", fmt.Errorf("%w: 1 options", model.ErrInvalidQuestion), http.StatusBadRequest,
			wire.CodeBadRequest},
		{"AW-25_wrong_token", report.ErrToken, http.StatusUnauthorized, wire.CodeUnauthorized},
		{"AW-24_stale_run", report.ErrStaleRun, http.StatusConflict, wire.CodeConflict},
		{"AW-25_unknown_run", store.ErrNotFound, http.StatusNotFound, wire.CodeNotFound},
		{"AW-25_unreadable_store_is_never_an_answer", fmt.Errorf("disk I/O error"), http.StatusInternalServerError,
			wire.CodeInternal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := faninmcp.NewClient(newAskServer(t, &fakeAsker{err: tc.err}), "r2", runToken, nil)
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.Ask(ctx, in)
			wantWorkerError(t, err, tc.status, tc.code)
		})
	}
	t.Run("AW-25_without_the_service", func(t *testing.T) {
		c, err := faninmcp.NewClient(newAskServer(t, nil), "r2", runToken, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Ask(ctx, in)
		wantWorkerError(t, err, http.StatusInternalServerError, wire.CodeInternal)
	})
}
