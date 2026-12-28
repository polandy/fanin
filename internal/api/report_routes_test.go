package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	runToken    = "run-2-secret"
	oldRunToken = "run-1-secret"
	nothingBody = `{"kind":"nothing","text":"x"}`
)

type reportEnv struct {
	st  *store.Store
	url string
	svc *report.Service
}

// newReportEnv serves the API with the report service; task t1 of alpha has the rolled-over r1 and the working r2.
func newReportEnv(t *testing.T, withReports bool) *reportEnv {
	t.Helper()
	ctx := context.Background()
	st := storetest.Open(t, clock.NewManual(t0))
	err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: projAlpha, Title: "build", Shape: model.ShapePR}); err != nil {
			return err
		}
		if err := tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t1", Number: 1, Token: oldRunToken,
			State: model.RunRolledOver}); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: "r2", TaskID: "t1", Number: 2, Token: runToken, State: model.RunWorking})
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	reg := NewRegistry()
	RegisterBuiltins(reg)
	cfg := Config{Source: st, OwnerToken: ownerToken, Clock: clock.NewManual(t0), Registry: reg, Projects: fixed(configured)}
	var svc *report.Service
	if withReports {
		svc = report.New(st, clock.NewManual(t0), nil)
		cfg.Reports = svc
	}
	h, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &reportEnv{st: st, url: srv.URL, svc: svc}
}

func (e *reportEnv) client(t *testing.T, run, token string) *faninmcp.Client {
	t.Helper()
	c, err := faninmcp.NewClient(e.url, run, token, nil)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return c
}

func (e *reportEnv) reported(t *testing.T) []model.Event {
	t.Helper()
	evs, err := e.st.Events(context.Background(), "t1")
	if err != nil {
		t.Fatal(err)
	}
	var out []model.Event
	for _, ev := range evs {
		if ev.Type == model.EventResultReported || ev.Type == model.EventProgress {
			out = append(out, ev)
		}
	}
	return out
}

func wantWorkerError(t *testing.T, err error, status int, code string) {
	t.Helper()
	var ae *faninmcp.Error
	if !errors.As(err, &ae) || ae.Status != status || ae.Code != code {
		t.Fatalf("error = %v, want %d %s", err, status, code)
	}
}

func TestReportRoutes(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		run    string
		token  string
		report faninmcp.Report
		status int
		code   string
	}{
		{"AW-1_token_of_an_older_run_is_refused", "r2", oldRunToken,
			faninmcp.Report{Kind: faninmcp.KindNothing, Text: "x"}, http.StatusUnauthorized, wire.CodeUnauthorized},
		{"WD-10_handed_over_run_with_the_current_token_is_refused", "r1", runToken,
			faninmcp.Report{Kind: faninmcp.KindNothing, Text: "x"}, http.StatusUnauthorized, wire.CodeUnauthorized},
		{"owner_token_is_no_run_token", "r2", ownerToken,
			faninmcp.Report{Kind: faninmcp.KindNothing, Text: "x"}, http.StatusUnauthorized, wire.CodeUnauthorized},
		{"GH-14_done_pr_without_number_is_refused", "r2", runToken,
			faninmcp.Report{Kind: faninmcp.KindDonePR}, http.StatusBadRequest, wire.CodeBadRequest},
		{"unknown_kind_is_refused", "r2", runToken,
			faninmcp.Report{Kind: "finished", Text: "x"}, http.StatusBadRequest, wire.CodeBadRequest},
		{"BR-1_blocked_with_an_unknown_reason_is_refused", "r2", runToken,
			faninmcp.Report{Kind: faninmcp.KindBlocked, Reason: "tired", Text: "x"}, http.StatusBadRequest,
			wire.CodeBadRequest},
		{"BR-1_blocked_without_a_reason_is_refused", "r2", runToken,
			faninmcp.Report{Kind: faninmcp.KindBlocked, Text: "x"}, http.StatusBadRequest, wire.CodeBadRequest},
		{"unknown_run", "r9", runToken,
			faninmcp.Report{Kind: faninmcp.KindNothing, Text: "x"}, http.StatusNotFound, wire.CodeNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newReportEnv(t, true)
			wantWorkerError(t, e.client(t, tc.run, tc.token).Report(ctx, tc.report), tc.status, tc.code)
			if got := e.reported(t); len(got) != 0 {
				t.Errorf("events = %v, want none", got)
			}
		})
	}
	t.Run("OC-18_a_refused_committed_is_a_400_that_carries_the_hint", func(t *testing.T) {
		e := newReportEnv(t, true)
		e.svc.RefuseCommits(func(model.Task) (string, bool) { return "claude", false })
		err := e.client(t, "r2", runToken).Report(ctx, faninmcp.Report{Kind: faninmcp.KindCommitted, Branch: "feat/x"})
		wantWorkerError(t, err, http.StatusBadRequest, wire.CodeBadRequest)
		if err == nil || !strings.Contains(err.Error(), "report done_pr with its number") {
			t.Errorf("error = %v, want the hint to report done_pr", err)
		}
	})
	t.Run("AW-66_a_refused_done_pr_is_a_400_that_carries_the_list", func(t *testing.T) {
		e := newReportEnv(t, true)
		e.svc.CheckDescriptions(missingCheck{"keep the flag"})
		err := e.client(t, "r2", runToken).Report(ctx, faninmcp.Report{Kind: faninmcp.KindDonePR, PR: 42})
		wantWorkerError(t, err, http.StatusBadRequest, wire.CodeBadRequest)
		if err == nil || !strings.Contains(err.Error(), "keep the flag") {
			t.Errorf("error = %v, want the missing decision", err)
		}
	})
	t.Run("GH-14_AW-1_current_run_reports_its_PR", func(t *testing.T) {
		e := newReportEnv(t, true)
		c := e.client(t, "r2", runToken)
		if err := c.Report(ctx, faninmcp.Report{Kind: faninmcp.KindDonePR, PR: 42}); err != nil {
			t.Fatalf("Report: %v", err)
		}
		if err := c.Progress(ctx, faninmcp.Progress{Text: "tests green"}); err != nil {
			t.Fatalf("Progress: %v", err)
		}
		got := e.reported(t)
		if len(got) != 1 || got[0].Detail != string(model.ResultDonePR) {
			t.Fatalf("events = %+v, want result_reported done_pr and no progress event (OB-15)", got)
		}
		if p, ok, err := e.st.RunProgress(ctx, "r2"); err != nil || !ok || p.Note != "tests green" {
			t.Errorf("progress record = %+v, %t, %v; want the note", p, ok, err)
		}
		run, err := e.st.Run(ctx, "r2")
		if err != nil || run.Result == nil || run.Result.PR != 42 {
			t.Errorf("run = %+v, %v; want PR 42", run, err)
		}
	})
}

func TestReportRoutesRawRequests(t *testing.T) {
	cases := []struct {
		name    string
		path    string
		auth    string
		header  string
		body    string
		status  int
		code    string
		reports bool
	}{
		{"no_token", faninmcp.ReportPath("r2"), "", "", nothingBody,
			http.StatusUnauthorized, wire.CodeUnauthorized, true},
		{"empty_bearer", faninmcp.ReportPath("r2"), "Bearer ", "", nothingBody,
			http.StatusUnauthorized, wire.CodeUnauthorized, true},
		{"webhook_headers", faninmcp.ReportPath("r2"), "Bearer " + runToken, "X-GitHub-Event",
			nothingBody, http.StatusForbidden, wire.CodeForbidden, true},
		{"unknown_field", faninmcp.ReportPath("r2"), "Bearer " + runToken, "", `{"kind":"nothing","why":"x"}`,
			http.StatusBadRequest, wire.CodeBadRequest, true},
		{"trailing_data", faninmcp.ProgressPath("r2"), "Bearer " + runToken, "", `{"text":"a"} {}`,
			http.StatusBadRequest, wire.CodeBadRequest, true},
		{"too_large", faninmcp.ProgressPath("r2"), "Bearer " + runToken, "",
			`{"text":"` + strings.Repeat("a", MaxBodyBytes) + `"}`, http.StatusRequestEntityTooLarge, wire.CodeTooLarge, true},
		{"no_report_service", faninmcp.ReportPath("r2"), "Bearer " + runToken, "", nothingBody,
			http.StatusInternalServerError, wire.CodeInternal, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newReportEnv(t, tc.reports)
			req, err := http.NewRequest(http.MethodPost, e.url+tc.path, strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			if tc.header != "" {
				req.Header.Set(tc.header, "push")
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			var body wire.ErrorBody
			if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
				t.Fatalf("decode the answer: %v", err)
			}
			if resp.StatusCode != tc.status || body.Error.Code != tc.code {
				t.Errorf("answer = %d %s, want %d %s", resp.StatusCode, body.Error.Code, tc.status, tc.code)
			}
			if got := e.reported(t); len(got) != 0 {
				t.Errorf("events = %v, want none", got)
			}
		})
	}
}

func TestReportRouteStoreFailure(t *testing.T) {
	e := newReportEnv(t, true)
	c := e.client(t, "r2", runToken)
	if err := e.st.Close(); err != nil {
		t.Fatal(err)
	}
	wantWorkerError(t, c.Report(context.Background(), faninmcp.Report{Kind: faninmcp.KindNothing, Text: "x"}),
		http.StatusInternalServerError, wire.CodeInternal)
}

func TestUsageRoute(t *testing.T) {
	ctx := context.Background()
	usage := faninmcp.Usage{InputTokens: 1000, OutputTokens: 100, ContextPct: 80}
	t.Run("AW-14_current_run_sends_its_usage", func(t *testing.T) {
		e := newReportEnv(t, true)
		if err := e.client(t, "r2", runToken).Usage(ctx, usage); err != nil {
			t.Fatalf("Usage: %v", err)
		}
		run, err := e.st.Run(ctx, "r2")
		if err != nil || run.Budget.TotalTokens != 1100 || run.Budget.ContextPct != 80 {
			t.Errorf("budget = %+v, %v; want 1100 tokens at 80%%", run.Budget, err)
		}
	})
	cases := []struct {
		name   string
		run    string
		token  string
		usage  faninmcp.Usage
		status int
		code   string
	}{
		{"AW-14_token_of_an_older_run_is_refused", "r2", oldRunToken, usage, http.StatusUnauthorized,
			wire.CodeUnauthorized},
		{"AW-14_older_run_is_refused", "r1", oldRunToken, usage, http.StatusConflict, wire.CodeConflict},
		{"AW-14_share_over_100_is_refused", "r2", runToken, faninmcp.Usage{ContextPct: 101},
			http.StatusBadRequest, wire.CodeBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newReportEnv(t, true)
			wantWorkerError(t, e.client(t, tc.run, tc.token).Usage(ctx, tc.usage), tc.status, tc.code)
			run, err := e.st.Run(ctx, "r2")
			if err != nil || run.Budget != (model.Budget{}) {
				t.Errorf("budget = %+v, %v; want it untouched", run.Budget, err)
			}
		})
	}
}

// postReport sends body as a report of run r2 and returns the status and the decoded answer.
func (e *reportEnv) postReport(t *testing.T, body string) (int, wire.Ack) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, e.url+"/api/v1/runs/r2/report",
		strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+runToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var ack wire.Ack
	_ = json.NewDecoder(resp.Body).Decode(&ack)
	return resp.StatusCode, ack
}

// TestReportUnchangedRoute covers SCENARIOS WD-18 and WD-21 on the wire.
func TestReportUnchangedRoute(t *testing.T) {
	ctx := context.Background()
	const body = `{"kind":"done_pr","pr":42}`
	hold := func(t *testing.T, e *reportEnv) {
		t.Helper()
		if code, _ := e.postReport(t, body); code != http.StatusOK {
			t.Fatalf("first report = %d, want 200", code)
		}
		err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskState(ctx, "t1", model.TaskRunning, ""); err != nil {
				return err
			}
			if err := tx.SetTaskState(ctx, "t1", model.TaskGating, ""); err != nil {
				return err
			}
			return tx.SetRunState(ctx, "r2", model.RunReported, "")
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Run("WD-18_an_identical_repeat_is_200_unchanged_with_one_event", func(t *testing.T) {
		e := newReportEnv(t, true)
		hold(t, e)
		code, ack := e.postReport(t, `{"kind":"done_pr","pr":42}`)
		if code != http.StatusOK || ack.Status != wire.StatusUnchanged {
			t.Fatalf("repeat = %d %+v, want 200 %q", code, ack, wire.StatusUnchanged)
		}
		if got := e.reported(t); len(got) != 1 {
			t.Errorf("result events = %v, want one", got)
		}
	})
	t.Run("WD-21_a_store_error_is_a_5xx_never_unchanged", func(t *testing.T) {
		e := newReportEnv(t, true)
		hold(t, e)
		if err := e.st.Close(); err != nil {
			t.Fatal(err)
		}
		code, ack := e.postReport(t, body)
		if code < 500 || ack.Status == wire.StatusUnchanged {
			t.Errorf("report = %d %+v, want a 5xx", code, ack)
		}
	})
}

// TestReportRouteTakesTheAttachmentLimit covers SCENARIOS AF-5: a report of the most files of the largest size passes the body cap.
func TestReportRouteTakesTheAttachmentLimit(t *testing.T) {
	e := newReportEnv(t, true)
	in := faninmcp.Report{Kind: faninmcp.KindDonePR, PR: 42}
	for i := range model.MaxAttachments {
		in.Attachments = append(in.Attachments, faninmcp.Attachment{
			File: fmt.Sprintf("shot%d.png", i), Content: bytes.Repeat([]byte{byte(i)}, model.MaxResultFileBytes)})
	}
	body, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	if status, ack := e.postReport(t, string(body)); status != http.StatusOK {
		t.Fatalf("status = %d (%+v), want 200 for %d files of %d bytes", status, ack, model.MaxAttachments, model.MaxResultFileBytes)
	}
	over := slices.Clone(in.Attachments)
	over[0].Content = bytes.Repeat([]byte{1}, MaxReportBodyBytes)
	in.Attachments = over
	if body, err = json.Marshal(in); err != nil {
		t.Fatal(err)
	}
	if status, _ := e.postReport(t, string(body)); status != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want 413 for a body over %d bytes", status, MaxReportBodyBytes)
	}
}

// missingCheck is a description check that always misses the same items.
type missingCheck []string

func (m missingCheck) Missing(context.Context, model.Run, int) (model.DescriptionRead, error) {
	return model.DescriptionRead{Head: "h1", Missing: m}, nil
}
