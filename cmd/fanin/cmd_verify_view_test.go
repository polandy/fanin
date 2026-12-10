package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
)

const (
	featBilling = "billing"
	featLogin   = "login"
	featSearch  = "search"
	headLogin   = "2222222bbbb"
)

var viewT0 = time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)

func viewProject() wire.VerifyProject {
	at := func(d time.Duration) time.Time { return viewT0.Add(-d) }
	return wire.VerifyProject{
		Project: projAlpha, Configured: true, Skill: "verify-web", Base: "main", BaseSHA: "abc1234def",
		Features: []wire.VerifyFeature{
			{Name: featBilling, Last: &wire.VerifyResult{Verdict: string(model.VerifyPass), Head: "1111111aaaa", Run: "r3", At: at(3 * time.Hour)}},
			{Name: featLogin, Last: &wire.VerifyResult{Verdict: string(model.VerifyFail), Head: headLogin, Run: "r6", At: at(26 * time.Hour)}},
			{Name: featSearch},
		},
		Gaps:    &wire.VerifyGaps{NeverVerified: []string{featSearch}, Unmapped: []string{"a.go", "b.go"}, UnmappedTotal: 2},
		LastRun: &wire.VerifyRunInfo{Run: "r6", Task: "t1", PR: 7, Head: headLogin, Verdict: string(model.VerifyFail), At: at(26 * time.Hour)},
	}
}

func viewHistory(feature string, regression bool, verdicts ...string) wire.VerifyHistory {
	h := wire.VerifyHistory{Project: projAlpha, Feature: feature, Configured: true, Regression: regression}
	for i := len(verdicts) - 1; i >= 0; i-- { // newest first
		h.Runs = append(h.Runs, wire.VerifyHistoryRun{Run: "r", Verdict: verdicts[i], Regression: regression && i == len(verdicts)-1})
	}
	return h
}

func viewTask(state string) wire.VerifyTask {
	switch state {
	case wire.VerifyStateNeverVerified:
		return wire.VerifyTask{TaskID: "t9", Project: projAlpha, Configured: true, State: state, Reasons: []string{}, Touched: []string{}, Driven: []wire.VerifyFeatureResult{}}
	case "swept":
		t := viewTask("run")
		t.Evidence = wire.VerifyEvidence{Swept: true, Files: []wire.EvidenceFile{}}
		return t
	}
	return wire.VerifyTask{
		TaskID: "t1", Project: projAlpha, Configured: true, State: wire.VerifyStateVerified, Mode: wire.VerifyModeRun,
		Run: "r6", PR: 7, Head: headLogin, MapSource: wire.VerifyMapBase, At: viewT0.Add(-26 * time.Hour), Verdict: string(model.VerifyFail),
		Reasons: []string{"login form rejects a valid password"},
		Touched: []string{featLogin, featBilling},
		Driven: []wire.VerifyFeatureResult{
			{Name: featLogin, Verdict: string(model.VerifyFail), Reasons: []string{"500 on submit"}},
			{Name: featBilling, Verdict: string(model.VerifyPass), Reasons: []string{}},
		},
		Evidence: wire.VerifyEvidence{Files: []wire.EvidenceFile{
			{Name: "login/shot.png", Kind: "screenshot", Feature: featLogin, URL: "/api/v1/verify/runs/r6/evidence/login/shot.png"},
			{Name: "cli.txt", Kind: "terminal", Feature: featBilling, URL: "/api/v1/verify/runs/r6/evidence/cli.txt"},
		}},
	}
}

func serveVerify(t *testing.T) string {
	t.Helper()
	mux := http.NewServeMux()
	write := func(w http.ResponseWriter, v any) {
		if err := json.NewEncoder(w).Encode(v); err != nil {
			t.Errorf("encode: %v", err)
		}
	}
	mux.HandleFunc("GET /api/v1/projects/{p}/verify", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("p") == projGamma {
			write(w, wire.VerifyProject{Project: projGamma, Message: wire.VerifyNotConfigured})
			return
		}
		write(w, viewProject())
	})
	hist := map[string]wire.VerifyHistory{
		featBilling: viewHistory(featBilling, false, string(model.VerifyPass), string(model.VerifyPass)),
		featLogin:   viewHistory(featLogin, true, string(model.VerifyPass), string(model.VerifyPass), string(model.VerifyFail)),
	}
	mux.HandleFunc("GET /api/v1/projects/{p}/verify/features/{name}/history", func(w http.ResponseWriter, r *http.Request) {
		h, ok := hist[r.PathValue("name")]
		if !ok || r.URL.Query().Get("limit") == "" {
			t.Errorf("history of %q with limit %q", r.PathValue("name"), r.URL.Query().Get("limit"))
		}
		write(w, h)
	})
	mux.HandleFunc("GET /api/v1/snapshot", func(w http.ResponseWriter, _ *http.Request) {
		write(w, wire.Snapshot{Projects: []string{projAlpha, projGamma}})
	})
	mux.HandleFunc("GET /api/v1/tasks/{id}/verify", func(w http.ResponseWriter, r *http.Request) {
		switch r.PathValue("id") {
		case "t9":
			write(w, viewTask(wire.VerifyStateNeverVerified))
		case "t2":
			write(w, viewTask("swept"))
		default:
			write(w, viewTask("run"))
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

func runVerifyView(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	old := verifyClock
	verifyClock = clock.NewManual(viewT0)
	t.Cleanup(func() { verifyClock = old })
	return runArgs(t, defaultRegistry, map[string]string{envURL: serveVerify(t)}, append([]string{verifyCmd}, args...)...)
}

func checkGolden(t *testing.T, name, got string) {
	t.Helper()
	golden := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(golden, []byte(got), 0o600); err != nil {
			t.Fatalf("write golden: %v", err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden (run go test ./cmd/fanin -update): %v", err)
	}
	if diff := cmp.Diff(string(want), got); diff != "" {
		t.Errorf("%s (-want +got):\n%s", name, diff)
	}
}

// see SCENARIOS VF-54: one line per feature with a regression, a pass and a never-verified feature.
func TestVF54VerifyStatus(t *testing.T) {
	t.Run("golden", func(t *testing.T) {
		code, out, errOut := runVerifyView(t, "status", projAlpha)
		if code != 0 || errOut != "" {
			t.Fatalf("exit %d, stderr %q", code, errOut)
		}
		checkGolden(t, "verify-status.golden", out)
	})
	t.Run("not configured prints the message", func(t *testing.T) {
		code, out, _ := runVerifyView(t, "status", projGamma)
		if code != 0 || !strings.Contains(out, wire.VerifyNotConfigured) {
			t.Errorf("exit %d, stdout %q", code, out)
		}
	})
	t.Run("json is the wire types", func(t *testing.T) {
		code, out, _ := runVerifyView(t, "status", projAlpha, "--json")
		var got struct {
			wire.VerifyProject
			History map[string]wire.VerifyHistory `json:"history"`
		}
		if err := json.Unmarshal([]byte(out), &got); err != nil || code != 0 {
			t.Fatalf("exit %d, decode: %v, stdout %q", code, err, out)
		}
		if diff := cmp.Diff(viewProject(), got.VerifyProject); diff != "" {
			t.Errorf("project (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff(viewHistory(featLogin, true, string(model.VerifyPass), string(model.VerifyPass), string(model.VerifyFail)), got.History[featLogin]); diff != "" {
			t.Errorf("history (-want +got):\n%s", diff)
		}
		if _, ok := got.History[featSearch]; ok {
			t.Errorf("a never-verified feature has no history call")
		}
	})
	t.Run("no project reads every project", func(t *testing.T) {
		code, out, _ := runVerifyView(t, "status")
		if code != 0 || !strings.Contains(out, featBilling) || !strings.Contains(out, wire.VerifyNotConfigured) {
			t.Errorf("exit %d, stdout %q", code, out)
		}
	})
	t.Run("usage", func(t *testing.T) {
		if code, _, _ := runVerifyView(t, "status", projAlpha, projGamma); code != 2 {
			t.Errorf("exit %d, want usage", code)
		}
	})
}

// see SCENARIOS VF-55: verify show for a run, a never-verified task and a swept run.
func TestVF55VerifyShow(t *testing.T) {
	for _, tc := range []struct{ name, task, golden string }{
		{"run", "t1", "verify-show.golden"},
		{"never verified", "t9", "verify-show-never.golden"},
		{"swept", "t2", "verify-show-swept.golden"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, errOut := runVerifyView(t, "show", tc.task)
			if code != 0 || errOut != "" {
				t.Fatalf("exit %d, stderr %q", code, errOut)
			}
			checkGolden(t, tc.golden, out)
		})
	}
	t.Run("json is the wire type", func(t *testing.T) {
		code, out, _ := runVerifyView(t, "show", "t1", "--json")
		var got wire.VerifyTask
		if err := json.Unmarshal([]byte(out), &got); err != nil || code != 0 {
			t.Fatalf("exit %d, decode: %v", code, err)
		}
		if diff := cmp.Diff(viewTask("run"), got); diff != "" {
			t.Errorf("(-want +got):\n%s", diff)
		}
	})
	t.Run("usage", func(t *testing.T) {
		if code, _, _ := runVerifyView(t, "show"); code != 2 {
			t.Errorf("exit %d, want usage", code)
		}
	})
}
