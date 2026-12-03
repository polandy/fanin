package report

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

const modelOpus = "claude-opus"

func (e *env) totals(t *testing.T) []model.TokenTotal {
	t.Helper()
	got, err := e.st.TokenTotals(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// withTranscript is a status-line reading that carries a transcript of one opus group.
func withTranscript(in, cr int64) model.Usage {
	return model.Usage{InputTokens: in + cr, OutputTokens: 7, ContextPct: 40, Transcript: &model.Transcript{
		Session: "sess", Groups: []model.TranscriptGroup{{Model: modelOpus, Calls: 2, LateCalls: 1,
			TokenCount: model.TokenCount{Input: in, CacheRead: cr, Output: 7}}}}}
}

func TestUsageTranscript(t *testing.T) {
	ctx := context.Background()
	t.Run("OB-8_the_transcript_books_the_cache_split_and_the_budget_still_counts", func(t *testing.T) {
		e := newEnv(t)
		for _, u := range []model.Usage{withTranscript(10, 1000), withTranscript(10, 1000)} {
			if err := e.svc.Usage(ctx, "r2", curToken, u); err != nil {
				t.Fatal(err)
			}
		}
		want := []model.TokenTotal{{Project: project, Shape: model.ShapePR, Model: modelOpus,
			Phase: model.PhaseImplementation, Calls: 1, ModelCalls: 2, LateCalls: 1,
			TokenCount: model.TokenCount{Input: 10, CacheRead: 1000, Output: 7}}}
		if d := cmp.Diff(want, e.totals(t)); d != "" {
			t.Errorf("totals (-want +got):\n%s", d)
		}
		if b := e.budget(t, "r2"); b.TotalTokens != 1017 || b.ContextPct != 40 || b.BillableTokens != 145 {
			t.Errorf("budget = %+v, want 1017 tokens, 145 billable-weighted and 40 %% as before", b)
		}
	})

	t.Run("AW-38_the_billable_budget_weighs_the_transcript_delta_not_the_cached_input", func(t *testing.T) {
		e := newEnv(t)
		for _, u := range []model.Usage{withTranscript(10, 1000), withTranscript(20, 3000)} {
			if err := e.svc.Usage(ctx, "r2", curToken, u); err != nil {
				t.Fatal(err)
			}
		}
		if b := e.budget(t, "r2"); b.TotalTokens != 4044 || b.BillableTokens != 355 {
			t.Errorf("budget = %+v, want 4044 tokens and 145 + 210 billable-weighted", b)
		}
	})

	t.Run("OB-8_an_unread_transcript_books_one_missing_reading", func(t *testing.T) {
		e := newEnv(t)
		u := model.Usage{InputTokens: 50, OutputTokens: 5, ContextPct: 3, TranscriptUnread: true}
		for range 2 {
			if err := e.svc.Usage(ctx, "r2", curToken, u); err != nil {
				t.Fatal(err)
			}
		}
		got := e.totals(t)
		if len(got) != 1 || got[0].Missing != 1 || got[0].Total() != 0 {
			t.Errorf("totals = %+v, want one missing reading and no guessed tokens", got)
		}
		if b := e.budget(t, "r2"); b.TotalTokens != 55 || b.BillableTokens != 75 {
			t.Errorf("budget = %+v, want 55 tokens and 75 billable-weighted", b)
		}
	})

	t.Run("OB-8_a_shrinking_transcript_is_refused_and_books_nothing", func(t *testing.T) {
		e := newEnv(t)
		if err := e.svc.Usage(ctx, "r2", curToken, withTranscript(10, 1000)); err != nil {
			t.Fatal(err)
		}
		err := e.svc.Usage(ctx, "r2", curToken, withTranscript(5, 2000))
		if err == nil {
			t.Fatal("Usage(shrunk transcript) = nil, want an error")
		}
		if b := e.budget(t, "r2"); b.TotalTokens != 1017 {
			t.Errorf("budget = %+v, want the first reading only", b)
		}
	})

	t.Run("OB-8_an_invalid_transcript_is_refused", func(t *testing.T) {
		e := newEnv(t)
		u := withTranscript(1, 1)
		u.Transcript.Session = ""
		if err := e.svc.Usage(ctx, "r2", curToken, u); !errors.Is(err, model.ErrInvalidUsage) {
			t.Fatalf("Usage = %v, want ErrInvalidUsage", err)
		}
		if got := e.totals(t); len(got) != 0 {
			t.Errorf("totals = %+v, want none", got)
		}
	})
}
