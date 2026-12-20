package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/decide"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// fakeDecider answers every decide call with err or a fixed decision ID.
type fakeDecider struct{ err error }

func (f fakeDecider) Decide(context.Context, model.RunID, string, faninmcp.Decide) (faninmcp.DecideAnswer, error) {
	return faninmcp.DecideAnswer{DecisionID: "d1"}, f.err
}

type queuedFollowUps struct{}

func (queuedFollowUps) QueueFollowUp(context.Context, string, string) (model.TaskID, error) {
	return "alpha-2", nil
}

// newDecisionServer serves the decision routes over a real store with one open decision on a task whose run ended.
func newDecisionServer(t *testing.T, d Decider) (*client.Client, string, string) {
	t.Helper()
	st := storetest.Open(t, clock.NewManual(t0))
	svc := owner.New(st, &recordingDeliverer{}, nil)
	svc.SetFollowUps(queuedFollowUps{})
	var id string
	if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: projAlpha, Title: "compile", Shape: model.ShapePR}); err != nil {
			return err
		}
		var err error
		id, err = tx.AddDecision(ctx, model.Decision{TaskID: "t1", RunID: "r1", Project: projAlpha, Question: "parse or read?",
			Options: []model.Option{{Label: "parse"}, {Label: "read"}}, Chosen: 1, Why: "matches the package"})
		return err
	}); err != nil {
		t.Fatalf("AddDecision: %v", err)
	}
	reg := NewRegistry()
	RegisterBuiltins(reg)
	h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clock.NewManual(t0), Registry: reg,
		Projects: fixed(configured), Owner: svc, Decisions: svc, Decide: d})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return client.New(srv.URL, ownerToken, nil), srv.URL, id
}

// TestDecisionRoutes covers SCENARIOS OA-42..OA-44 over HTTP: list, confirm, overturn and their refusals.
func TestDecisionRoutes(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-42_list_shows_the_open_decision", func(t *testing.T) {
		c, _, _ := newDecisionServer(t, nil)
		ds, err := c.Decisions(ctx, true)
		if err != nil || len(ds.Decisions) != 1 || ds.Decisions[0].State != string(model.DecisionPending) || ds.Decisions[0].Chosen != 2 {
			t.Fatalf("Decisions = %+v, %v; want one open decision with option 2 chosen", ds, err)
		}
	})
	t.Run("OA-44_overturn_after_the_run_names_the_follow_up", func(t *testing.T) {
		c, _, id := newDecisionServer(t, nil)
		ack, err := c.OverturnDecision(ctx, id, "use read")
		if err != nil || !strings.Contains(ack.Detail, "alpha-2") {
			t.Fatalf("OverturnDecision = %+v, %v; want a detail naming alpha-2", ack, err)
		}
	})
	t.Run("OA-44_failures_are_400_and_404", func(t *testing.T) {
		c, _, id := newDecisionServer(t, nil)
		if _, err := c.OverturnDecision(ctx, id, " "); err == nil || !strings.Contains(err.Error(), "400") {
			t.Errorf("empty correction = %v, want 400", err)
		}
		if _, err := c.OverturnDecision(ctx, "nope", "x"); err == nil || !strings.Contains(err.Error(), "404") {
			t.Errorf("unknown decision = %v, want 404", err)
		}
	})
	t.Run("OA-42_without_the_review_the_routes_answer_500", func(t *testing.T) {
		st := storetest.Open(t, clock.NewManual(t0))
		reg := NewRegistry()
		RegisterBuiltins(reg)
		h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clock.NewManual(t0), Registry: reg, Projects: fixed(configured)})
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(h)
		t.Cleanup(srv.Close)
		if _, err := client.New(srv.URL, ownerToken, nil).Decisions(ctx, false); err == nil || !strings.Contains(err.Error(), "500") {
			t.Errorf("Decisions = %v, want 500", err)
		}
	})
}

const (
	decisionYes  = "yes"
	statePending = "pending"
	openTaskID   = "open"
	noDecisions  = "none"
	questionN    = "question %d?"
)

// TestConfirmRoutesGone covers SCENARIOS OA-56: both confirm routes answer 410 and name fanin-1063.
func TestConfirmRoutesGone(t *testing.T) {
	for _, path := range []string{"/api/v1/decisions/confirm", "/api/v1/decisions/d1/confirm"} {
		t.Run("OA-56_"+path, func(t *testing.T) {
			_, base, _ := newDecisionServer(t, nil)
			req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, base+path, strings.NewReader(`{"ids":["d1"]}`))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+ownerToken)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = resp.Body.Close() })
			var body wire.ErrorBody
			if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if resp.StatusCode != http.StatusGone || body.Error.Code != wire.CodeGone || !strings.Contains(body.Error.Message, "fanin-1063") {
				t.Errorf("%s = %d %+v, want 410 gone naming fanin-1063", path, resp.StatusCode, body)
			}
		})
	}
}

// getJSON reads path from the test server with the owner token and decodes a 200 into out; other statuses return their body.
func getJSON(t *testing.T, base, path string, out any) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, base+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+ownerToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(b, out); err != nil {
			t.Fatalf("decode %s: %v", b, err)
		}
	}
	return resp.StatusCode, string(b)
}

// newLogServer serves a store with five decisions, one second apart: q0 and q1 in alpha (q1 confirmed by merge),
// q2 and q3 in beta (q3 overturned), q4 in alpha, all on tasks t-alpha and t-beta.
func newLogServer(t *testing.T) (string, *store.Store) {
	t.Helper()
	clk := clock.NewManual(t0)
	st := storetest.Open(t, clk)
	svc := owner.New(st, &recordingDeliverer{}, nil)
	ids := make([]string, 5)
	projects := []string{projAlpha, projAlpha, projBeta, projBeta, projAlpha}
	for i := range 5 {
		task := model.TaskID("t-" + projects[i])
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			if _, err := tx.Task(ctx, task); err != nil {
				if err := tx.CreateTask(ctx, model.Task{ID: task, Project: projects[i], Title: "x", Shape: model.ShapePR}); err != nil {
					return err
				}
			}
			id, err := tx.AddDecision(ctx, model.Decision{TaskID: task, RunID: "r1", Project: projects[i],
				Question: fmt.Sprintf(questionN, i), Options: []model.Option{{Label: decisionYes}, {Label: fmt.Sprintf("choice%d", i)}},
				Chosen: 1, Why: "w"})
			ids[i] = id
			return err
		}); err != nil {
			t.Fatalf("AddDecision %d: %v", i, err)
		}
		clk.Advance(time.Second)
	}
	if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		if _, err := tx.ConfirmMergedDecisions(ctx, "t-"+projAlpha, 7); err != nil {
			return err
		}
		if err := tx.ResolveDecision(ctx, ids[3], model.DecisionOverturned, "other", ""); err != nil {
			return err
		}
		return tx.SetDecisionSpec(ctx, ids[0], "docs/dev/spec/ui.md", "decisions")
	}); err != nil {
		t.Fatal(err)
	}
	reg := NewRegistry()
	RegisterBuiltins(reg)
	h, err := New(Config{Source: st, OwnerToken: ownerToken, Clock: clk, Registry: reg, Projects: fixed(configured),
		Owner: svc, Decisions: svc})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL, st
}

// TestDecisionsLog covers SCENARIOS AC-35: GET /api/v1/decisions pages the log newest first and filters it.
func TestDecisionsLog(t *testing.T) {
	base, _ := newLogServer(t)
	questions := func(ds wire.Decisions) []string {
		var out []string
		for _, d := range ds.Decisions {
			out = append(out, d.Question)
		}
		return out
	}
	t.Run("AC-35_pages_newest_first_with_next_before_and_total", func(t *testing.T) {
		var p1, p2, p3 wire.Decisions
		if code, body := getJSON(t, base, "/api/v1/decisions?limit=2", &p1); code != 200 {
			t.Fatalf("page 1 = %d %s", code, body)
		}
		if diff := cmp.Diff([]string{fmt.Sprintf(questionN, 4), fmt.Sprintf(questionN, 3)}, questions(p1)); diff != "" || p1.Total != 5 || p1.NextBefore == "" {
			t.Fatalf("page 1 = %v total %d next %q\n%s", questions(p1), p1.Total, p1.NextBefore, diff)
		}
		getJSON(t, base, "/api/v1/decisions?limit=2&before="+url.QueryEscape(p1.NextBefore), &p2)
		getJSON(t, base, "/api/v1/decisions?limit=2&before="+url.QueryEscape(p2.NextBefore), &p3)
		if diff := cmp.Diff([]string{fmt.Sprintf(questionN, 2), fmt.Sprintf(questionN, 1)}, questions(p2)); diff != "" {
			t.Errorf("page 2 mismatch:\n%s", diff)
		}
		if diff := cmp.Diff([]string{fmt.Sprintf(questionN, 0)}, questions(p3)); diff != "" || p3.NextBefore != "" {
			t.Errorf("page 3 = %v next %q, want the last one without a cursor\n%s", questions(p3), p3.NextBefore, diff)
		}
	})
	t.Run("AC-35_default_limit_is_50", func(t *testing.T) {
		var all wire.Decisions
		getJSON(t, base, "/api/v1/decisions", &all)
		if len(all.Decisions) != 5 || all.Total != 5 {
			t.Errorf("default page = %d of %d, want all five", len(all.Decisions), all.Total)
		}
	})
	t.Run("AC-35_filters_project_state_and_text", func(t *testing.T) {
		cases := []struct {
			query string
			want  []string
		}{
			{"project=beta", []string{fmt.Sprintf(questionN, 3), fmt.Sprintf(questionN, 2)}},
			{"state=overturned", []string{"question 3?"}},
			{"state=pending", []string{fmt.Sprintf(questionN, 2)}},
			{"state=confirmed", []string{"question 4?", "question 1?", "question 0?"}},
			{"project=beta&state=confirmed", nil},
			{"q=choice1", []string{"question 1?"}},
			{"q=QUESTION+2", []string{"question 2?"}},
			{"q=t-beta", []string{"question 3?", "question 2?"}},
			{"q=%25", nil},
		}
		for _, tc := range cases {
			var got wire.Decisions
			if code, body := getJSON(t, base, "/api/v1/decisions?"+tc.query, &got); code != 200 {
				t.Fatalf("%s = %d %s", tc.query, code, body)
			}
			if diff := cmp.Diff(tc.want, questions(got)); diff != "" && (len(tc.want) > 0 || len(got.Decisions) > 0) {
				t.Errorf("%s mismatch (-want +got):\n%s", tc.query, diff)
			}
			if got.Total != len(tc.want) {
				t.Errorf("%s total = %d, want %d", tc.query, got.Total, len(tc.want))
			}
		}
	})
	t.Run("AC-35_bad_parameters_are_400_naming_the_value", func(t *testing.T) {
		for query, want := range map[string][]string{
			"state=bogus":  {`"bogus"`, statePending, "confirmed", "overturned", "void"},
			"limit=0":      {`"0"`, "1 to 200"},
			"limit=x":      {`"x"`},
			"before=zzz":   {`"zzz"`, "next_before"},
			"limit=100000": {`"100000"`},
		} {
			code, body := getJSON(t, base, "/api/v1/decisions?"+query, new(wire.Decisions))
			if code != http.StatusBadRequest {
				t.Errorf("%s = %d, want 400", query, code)
			}
			for _, w := range want {
				if !strings.Contains(body, strings.Trim(w, `"`)) {
					t.Errorf("%s body %s lacks %q", query, body, w)
				}
			}
		}
	})
}

// TestTaskReadDecisions covers SCENARIOS AC-36: the task read carries decisions[] with the spec fields, the PR of a
// pending one and spec_missing while the review blocks the PR.
func TestTaskReadDecisions(t *testing.T) {
	base, st := newLogServer(t)
	t.Run("AC-36_every_state_oldest_first_with_spec_fields", func(t *testing.T) {
		var d wire.TaskDetail
		if code, body := getJSON(t, base, "/api/v1/tasks/t-"+projAlpha, &d); code != 200 {
			t.Fatalf("task read = %d %s", code, body)
		}
		if len(d.Decisions) != 3 || d.Decisions[0].Question != "question 0?" || d.Decisions[2].Question != "question 4?" {
			t.Fatalf("decisions = %+v, want three, oldest first", d.Decisions)
		}
		first := d.Decisions[0]
		if first.State != string(model.DecisionConfirmed) || first.PR != 7 || first.ResolvedBy != model.ResolvedByMerge ||
			first.SpecPath != "docs/dev/spec/ui.md" || first.SpecAnchor != "decisions" {
			t.Errorf("first = %+v, want confirmed by merge #7 with its spec path", first)
		}
	})
	t.Run("AC-36_a_task_without_decisions_reads_an_empty_array", func(t *testing.T) {
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "plain", Project: projAlpha, Title: "x", Shape: model.ShapePR})
		}); err != nil {
			t.Fatal(err)
		}
		_, body := getJSON(t, base, "/api/v1/tasks/plain", new(wire.TaskDetail))
		if !strings.Contains(body, `"decisions":[]`) {
			t.Errorf("task read %s lacks \"decisions\":[]", body)
		}
	})
	t.Run("AC-36_pending_decision_carries_the_open_pr_and_spec_missing", func(t *testing.T) {
		var d wire.TaskDetail
		if err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: openTaskID, Project: projAlpha, Title: "x", Shape: model.ShapePR}); err != nil {
				return err
			}
			if err := tx.SetTaskPR(ctx, "open", 12); err != nil {
				return err
			}
			if _, err := tx.AddDecision(ctx, model.Decision{TaskID: openTaskID, RunID: "r9", Project: projAlpha, Question: "p?",
				Options: []model.Option{{Label: "a"}, {Label: "b"}}, Chosen: 0, Why: "w"}); err != nil {
				return err
			}
			parent, err := tx.Task(ctx, "open")
			if err != nil {
				return err
			}
			_, err = tx.SaveBlockers(ctx, parent, 12, []model.Blocker{{ID: model.BlockerDecisionSpec, Class: model.BlockerMustFix,
				Summary: "s", Status: model.BlockerOpen}}, nil, model.BlockerProgress{})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if code, body := getJSON(t, base, "/api/v1/tasks/open", &d); code != 200 || len(d.Decisions) != 1 {
			t.Fatalf("task read = %d %s", code, body)
		}
		if got := d.Decisions[0]; got.PR != 12 || !got.SpecMissing || got.State != string(model.DecisionPending) {
			t.Errorf("decision = %+v, want pending, PR 12, spec_missing", got)
		}
	})
}

// TestDecideRoute covers SCENARIOS OA-40, OA-41: POST /api/v1/runs/{id}/decide with the run token.
func TestDecideRoute(t *testing.T) {
	ctx := context.Background()
	in := faninmcp.Decide{Question: "parse or read?", Chosen: 1, Why: "matches the package", Routine: true,
		Options: []faninmcp.AskOption{{Label: "parse"}, {Label: "read"}}}
	t.Run("OA-40_answers_the_decision_id", func(t *testing.T) {
		_, url, _ := newDecisionServer(t, fakeDecider{})
		c, err := faninmcp.NewClient(url, "r2", runToken, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := c.Decide(ctx, in)
		if err != nil || got.DecisionID != "d1" {
			t.Fatalf("Decide = %+v, %v; want d1", got, err)
		}
	})
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"OA-41_high_impact_is_409", fmt.Errorf("%w: label security", decide.ErrHighImpact), http.StatusConflict, wire.CodeConflict},
		{"OA-41_not_routine_is_400", decide.ErrNotRoutine, http.StatusBadRequest, wire.CodeBadRequest},
		{"OA-41_invalid_is_400", model.ErrInvalidDecision, http.StatusBadRequest, wire.CodeBadRequest},
		{"OA-41_wrong_token", report.ErrToken, http.StatusUnauthorized, wire.CodeUnauthorized},
		{"OA-41_unreadable_store_is_never_a_decision", errors.New("disk I/O error"), http.StatusInternalServerError, wire.CodeInternal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, url, _ := newDecisionServer(t, fakeDecider{err: tc.err})
			c, err := faninmcp.NewClient(url, "r2", runToken, nil)
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.Decide(ctx, in)
			wantWorkerError(t, err, tc.status, tc.code)
		})
	}
	t.Run("OA-40_without_the_service", func(t *testing.T) {
		_, url, _ := newDecisionServer(t, nil)
		c, err := faninmcp.NewClient(url, "r2", runToken, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Decide(ctx, in)
		wantWorkerError(t, err, http.StatusInternalServerError, wire.CodeInternal)
	})
}

// TestWebHasNoAcceptAll checks the embedded web tree no longer carries the Accept all action (SCENARIOS OA-57); the
// browser test is scripts/render/decisions.test.js.
func TestWebHasNoAcceptAll(t *testing.T) {
	t.Run("OA-57_the_embedded_web_never_posts_a_decision_confirm", func(t *testing.T) {
		for _, f := range []string{"web/actions.js", "web/app.js", "web/index.html"} {
			b, err := webFS.ReadFile(f)
			if err != nil {
				t.Fatalf("read embedded %s: %v", f, err)
			}
			for _, bad := range []string{"Accept all", "/decisions/confirm", "actionConfirmDecision"} {
				if strings.Contains(string(b), bad) {
					t.Errorf("embedded %s still holds %q", f, bad)
				}
			}
		}
	})
}

// TestDecisionsSummary covers SCENARIOS AC-36: the one-line summary of the task read.
func TestDecisionsSummary(t *testing.T) {
	d := func(state string, pr int, missing bool) wire.Decision {
		return wire.Decision{State: state, PR: pr, SpecMissing: missing}
	}
	for name, tc := range map[string]struct {
		in   []wire.Decision
		want string
	}{
		noDecisions:       {nil, ""},
		"two confirmed":   {[]wire.Decision{d("confirmed", 812, false), d("confirmed", 812, false)}, "2 decided · in the spec · confirmed on merge #812"},
		statePending:      {[]wire.Decision{d(statePending, 9, false)}, "1 decided · in the spec · confirmed when PR #9 merges"},
		"pending missing": {[]wire.Decision{d("pending", 9, true)}, "1 decided · not in the spec yet · confirmed when PR #9 merges"},
		"void":            {[]wire.Decision{d("void", 0, false)}, "1 decided · void"},
		"mixed":           {[]wire.Decision{d("confirmed", 5, false), d("overturned", 0, false)}, "2 decided · in the spec · 1 confirmed on merge #5 · 1 overturned"},
		"legacy open":     {[]wire.Decision{d("open", 0, false)}, "1 decided · in the spec · pending"},
		"confirmed no PR": {[]wire.Decision{d("confirmed", 0, false)}, "1 decided · in the spec · confirmed on merge"},
	} {
		t.Run("AC-36_summary_"+name, func(t *testing.T) {
			if got := decisionsSummary(tc.in); got != tc.want {
				t.Errorf("decisionsSummary = %q, want %q", got, tc.want)
			}
		})
	}
}
